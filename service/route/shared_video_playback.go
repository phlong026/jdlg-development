package route

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"service/tracking"
)

const (
	sharedVideoPlaybackTTL        = 10 * time.Minute
	sharedVideoPlaybackMaxTickets = 4096
)

var errSharedVideoPlaybackFull = errors.New("shared video playback ticket capacity reached")

type sharedVideoKind string

const (
	sharedVideoNote           sharedVideoKind = "note"
	sharedVideoMember         sharedVideoKind = "member"
	sharedVideoPackage        sharedVideoKind = "package"
	sharedVideoPublished      sharedVideoKind = "published"
	sharedVideoWorkbench      sharedVideoKind = "workbench"
	sharedVideoCollection     sharedVideoKind = "collection"
	sharedVideoTeamCollection sharedVideoKind = "team-collection"
)

type sharedVideoPlaybackGrant struct {
	Kind        sharedVideoKind
	ProjectID   string
	ShareToken  string
	Actor       int64
	VersionID   string
	OperationID string
	AssetID     string
	ExpiresAt   time.Time
	fastStart   *fastStartVideoRepresentation
	collection  collectionPlaybackEntry
}

var sharedVideoPlaybackGrants = struct {
	sync.Mutex
	items map[[sha256.Size]byte]sharedVideoPlaybackGrant
}{items: map[[sha256.Size]byte]sharedVideoPlaybackGrant{}}

func issueSharedVideoPlayback(grant sharedVideoPlaybackGrant) (string, time.Time, error) {
	expiresAt := time.Now().Add(sharedVideoPlaybackTTL).UTC()
	path, err := issueSharedPlaybackAt(grant, expiresAt, "/api/v1/shared-video/")
	return path, expiresAt, err
}

func issueSharedVideoPlaybackAt(grant sharedVideoPlaybackGrant, expiresAt time.Time) (string, error) {
	return issueSharedPlaybackAt(grant, expiresAt, "/api/v1/shared-video/")
}

func issueSharedImagePlayback(grant sharedVideoPlaybackGrant) (string, time.Time, error) {
	expiresAt := time.Now().Add(sharedVideoPlaybackTTL).UTC()
	path, err := issueSharedPlaybackAt(grant, expiresAt, "/api/v1/shared-image/")
	return path, expiresAt, err
}

func issueSharedPlaybackAt(grant sharedVideoPlaybackGrant, expiresAt time.Time, prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	ticket := hex.EncodeToString(raw[:])
	grant.ExpiresAt = expiresAt.UTC()
	key := sha256.Sum256([]byte(ticket))
	now := time.Now()
	sharedVideoPlaybackGrants.Lock()
	for existingKey, existing := range sharedVideoPlaybackGrants.items {
		if !existing.ExpiresAt.After(now) {
			delete(sharedVideoPlaybackGrants.items, existingKey)
		}
	}
	if len(sharedVideoPlaybackGrants.items) >= sharedVideoPlaybackMaxTickets {
		sharedVideoPlaybackGrants.Unlock()
		return "", errSharedVideoPlaybackFull
	}
	sharedVideoPlaybackGrants.items[key] = grant
	sharedVideoPlaybackGrants.Unlock()
	expires := grant.ExpiresAt.Unix()
	path := prefix + ticket + "?exp=" + strconv.FormatInt(expires, 10) + "&sig=" + trackingMediaSignature(ticket, expires)
	return path, nil
}

func sharedVideoPlaybackGrantFor(ticket, expiresRaw, signature string) (sharedVideoPlaybackGrant, bool) {
	if !validTrackingMediaID(ticket) || !trackingMediaSignatureValid(ticket, expiresRaw, signature) {
		return sharedVideoPlaybackGrant{}, false
	}
	expires, err := strconv.ParseInt(expiresRaw, 10, 64)
	if err != nil {
		return sharedVideoPlaybackGrant{}, false
	}
	key := sha256.Sum256([]byte(ticket))
	sharedVideoPlaybackGrants.Lock()
	grant, ok := sharedVideoPlaybackGrants.items[key]
	if !ok || grant.ExpiresAt.Unix() != expires || !grant.ExpiresAt.After(time.Now()) {
		delete(sharedVideoPlaybackGrants.items, key)
		ok = false
	}
	sharedVideoPlaybackGrants.Unlock()
	return grant, ok
}

func registerSharedVideoPlaybackRoutes(v1 *gin.RouterGroup, svc *tracking.Service, verifyActor func(context.Context, int64, sharedVideoKind) error, workbenchScope func(context.Context, int64) (tracking.Scope, error)) {
	readImage := func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if verifyActor == nil {
			trackingResponse(c, nil, tracking.ErrUnavailable)
			return
		}
		grant, ok := sharedVideoPlaybackGrantFor(c.Param("ticket"), c.Query("exp"), c.Query("sig"))
		if !ok || grant.Kind != sharedVideoPublished || !svc.Config.ContentEnabled {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "图片凭证无效或已过期"})
			return
		}
		validationContext, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		if err := verifyActor(validationContext, grant.Actor, grant.Kind); err != nil {
			trackingResponse(c, nil, err)
			return
		}
		asset, err := svc.Media(validationContext, nil, grant.AssetID)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if asset.ID != grant.AssetID || asset.Kind != "image" || !strings.HasPrefix(asset.MIME, "image/") {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "图片不可访问"})
			return
		}
		if strings.HasSuffix(c.FullPath(), readerImagePreviewSuffix) {
			if !readerImageEligible(asset) {
				c.Status(http.StatusUnprocessableEntity)
				return
			}
			serveSharedReaderPreview(c, svc, asset, readerImageSpec, func(ctx context.Context) ([]byte, error) {
				return readContentCoverSource(ctx, svc, asset)
			})
			return
		}
		if c.Query("variant") == "preview" {
			serveProjectNoteMedia(c, svc, asset)
			return
		}
		serveContentMediaBytes(c, svc, asset)
	}
	readVideo := func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if verifyActor == nil {
			trackingResponse(c, nil, tracking.ErrUnavailable)
			return
		}
		grant, ok := sharedVideoPlaybackGrantFor(c.Param("ticket"), c.Query("exp"), c.Query("sig"))
		if !ok {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "播放凭证无效或已过期"})
			return
		}
		switch grant.Kind {
		case sharedVideoNote, sharedVideoPackage, sharedVideoMember:
			if !projectNotesEnabled() {
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "私人项目笔记暂未开通"})
				return
			}
		case sharedVideoPublished, sharedVideoCollection, sharedVideoTeamCollection:
			if grant.Kind == sharedVideoTeamCollection && !workbenchEnabled() {
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "手机内容制作暂未开通"})
				return
			}
			if !svc.Config.ContentEnabled || !svc.Config.VideoEnabled {
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "内容视频暂未开通"})
				return
			}
		case sharedVideoWorkbench:
			if !workbenchEnabled() {
				trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "手机内容制作暂未开通"})
				return
			}
		default:
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "播放凭证无效或已过期"})
			return
		}
		asset, err := func() (tracking.Asset, error) {
			validationContext, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			defer cancel()
			if err := verifyActor(validationContext, grant.Actor, grant.Kind); err != nil {
				return tracking.Asset{}, err
			}
			switch grant.Kind {
			case sharedVideoMember:
				return svc.ProjectNoteMemberMedia(validationContext, grant.Actor, grant.ProjectID, grant.VersionID, grant.AssetID)
			case sharedVideoNote:
				expectedVersion := grant.VersionID
				var identity *tracking.ProjectNoteInteractionIdentity
				if expectedVersion != "" {
					identity = &tracking.ProjectNoteInteractionIdentity{ActorID: grant.Actor, OperationID: grant.OperationID}
				}
				expected := &expectedVersion
				if expectedVersion == "" {
					expected = nil
				}
				return svc.ProjectNoteReadShareMediaWithIdentity(validationContext, grant.ShareToken, grant.Actor, grant.AssetID, expected, identity)
			case sharedVideoPackage:
				return svc.ProjectPackageReadVersionMedia(validationContext, grant.ShareToken, grant.Actor, grant.VersionID, grant.AssetID)
			case sharedVideoPublished:
				return svc.Media(validationContext, nil, grant.AssetID)
			case sharedVideoCollection:
				entry := grant.collection
				return svc.ReadBoundProjectCollectionItemMedia(validationContext, entry.id, entry.version, entry.position, entry.contentID, entry.contentVersion, grant.AssetID)
			case sharedVideoWorkbench, sharedVideoTeamCollection:
				if workbenchScope == nil {
					return tracking.Asset{}, tracking.ErrUnavailable
				}
				scope, err := workbenchScope(validationContext, grant.Actor)
				if err != nil {
					return tracking.Asset{}, err
				}
				if !scope.Manage || scope.Actor != grant.Actor {
					return tracking.Asset{}, &tracking.Error{Status: http.StatusNotFound, Message: "视频不可访问"}
				}
				if grant.Kind == sharedVideoTeamCollection {
					entry := grant.collection
					return svc.TeamProjectCollectionItemMedia(validationContext, scope, entry.id, entry.folder, entry.contentID, entry.contentVersion, grant.AssetID)
				}
				return svc.Media(validationContext, &scope, grant.AssetID)
			default:
				return tracking.Asset{}, &tracking.Error{Status: http.StatusForbidden, Message: "播放凭证无效或已过期"}
			}
		}()
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if asset.ID != grant.AssetID || asset.Kind != "video" || asset.MIME != "video/mp4" {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusNotFound, Message: "视频不可访问"})
			return
		}
		if strings.HasSuffix(c.FullPath(), readerVideoPosterSuffix) {
			if grant.Kind != sharedVideoPublished {
				c.Status(http.StatusNotFound)
				return
			}
			serveSharedReaderPreview(c, svc, asset, readerPosterSpec, func(ctx context.Context) ([]byte, error) {
				return readerPosterSource(ctx, svc, asset)
			})
			return
		}
		if grant.fastStart != nil {
			serveFastStartVideo(c, svc, grant.fastStart, asset.ID)
			return
		}
		serveContentMediaBytes(c, svc, asset)
	}
	methods := []string{http.MethodGet, http.MethodHead}
	v1.Match(methods, "/shared-image/:ticket", readImage)
	v1.Match(methods, "/shared-video/:ticket", readVideo)
	// A distinct sub-path makes an older media replica fail closed. An
	// unknown query on its ordinary route would stream a large photo/MP4.
	// Both sub-paths deliberately reuse exactly the ordinary ticket checks.
	v1.Match(methods, "/shared-image/:ticket"+readerImagePreviewSuffix, readImage)
	v1.Match(methods, "/shared-video/:ticket"+readerVideoPosterSuffix, readVideo)
}

func sharedVideoPlaybackResponseWithFastStart(c *gin.Context, svc *tracking.Service, grant sharedVideoPlaybackGrant) {
	grant.fastStart = selectFastStartVideo(svc.Config.Tenant, grant.AssetID)
	sharedVideoPlaybackResponse(c, grant)
}

func sharedVideoPlaybackResponse(c *gin.Context, grant sharedVideoPlaybackGrant) {
	path, expiresAt, err := issueSharedVideoPlayback(grant)
	if err != nil {
		if errors.Is(err, errSharedVideoPlaybackFull) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "播放请求较多，请稍后重试"})
			return
		}
		trackingResponse(c, nil, tracking.ErrUnavailable)
		return
	}
	// The opaque URL contains only a short-lived bearer ticket. Share and account
	// credentials remain server-side and are revalidated on every media request.
	trackingResponse(c, gin.H{"url": path, "expires_at": expiresAt}, nil)
}

func sharedImagePlaybackResponse(c *gin.Context, grant sharedVideoPlaybackGrant) {
	path, expiresAt, err := issueSharedImagePlayback(grant)
	if err != nil {
		if errors.Is(err, errSharedVideoPlaybackFull) {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "图片请求较多，请稍后重试"})
			return
		}
		trackingResponse(c, nil, tracking.ErrUnavailable)
		return
	}
	trackingResponse(c, gin.H{"url": path, "expires_at": expiresAt}, nil)
}

func requireSharedVideo(asset tracking.Asset) error {
	if asset.Kind != "video" || asset.MIME != "video/mp4" {
		return &tracking.Error{Status: http.StatusNotFound, Message: "视频不可访问"}
	}
	return nil
}
