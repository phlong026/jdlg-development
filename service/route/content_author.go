package route

import (
	"context"
	"database/sql"
	"log"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

func historicalPersonalContentCreator(owner string) int64 {
	const prefix = "designer-"
	if !strings.HasPrefix(owner, prefix) {
		return 0
	}
	raw := strings.TrimPrefix(owner, prefix)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || owner != prefix+strconv.FormatInt(id, 10) {
		return 0
	}
	return id
}

func presentContentAuthors(ctx context.Context, contents []tracking.Content, resolve projectNoteProfileResolver) ([]tracking.Content, error) {
	out := make([]tracking.Content, len(contents))
	copy(out, contents)
	ids := make([]int64, 0, len(out))
	seen := make(map[int64]bool, len(out))
	for _, content := range out {
		id := content.CreatorID
		if id == 0 {
			id = historicalPersonalContentCreator(content.Owner)
		}
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || resolve == nil {
		return out, nil
	}
	profiles, err := resolve(ctx, ids)
	if err != nil {
		log.Printf("[content-author] warn operation=resolve_profiles author_count=%d error_type=%T", len(ids), err)
		return out, nil
	}
	for i := range out {
		id := out[i].CreatorID
		if id == 0 {
			id = historicalPersonalContentCreator(out[i].Owner)
		}
		profile, ok := profiles[id]
		name := strings.TrimSpace(profile.Nickname)
		if !ok || name == "" {
			continue
		}
		author := &tracking.ContentAuthor{DisplayName: name, Avatar: sanitizePublicImageURL(profile.Avatar)}
		if profile.FollowableDesigner {
			author.DesignerUserID = strconv.FormatInt(id, 10)
		}
		out[i].Author = author
	}
	return out, nil
}

// Designer follow targets use the same public-homepage eligibility rule as the
// designer directory. A private or unknown account keeps its display credit.
func makeContentAuthorProfileResolver(db *sql.DB) projectNoteProfileResolver {
	base := makeProjectNoteProfileResolver(db)
	return func(ctx context.Context, ids []int64) (map[int64]model.UserProfilePresentation, error) {
		profiles, err := base(ctx, ids)
		if err != nil || len(profiles) == 0 {
			return profiles, err
		}
		query := tracking.SourceReadDB(ctx, db)
		followable, err := readFollowableContentAuthors(ctx, query, ids, profiles)
		if err != nil {
			log.Printf("[content-author] warn operation=resolve_followable_designers author_count=%d error_type=%T", len(ids), err)
			return profiles, nil
		}
		for _, id := range followable {
			profile := profiles[id]
			profile.FollowableDesigner = true
			profiles[id] = profile
		}
		return profiles, nil
	}
}

func readFollowableContentAuthors(ctx context.Context, query model.SQLProfileQueryer, ids []int64, profiles map[int64]model.UserProfilePresentation) ([]int64, error) {
	placeholders, args := legacyBatchArgs(ids)
	rows, err := query.QueryContext(ctx, `SELECT u.id, u.username, u.user_type, p.designer_visible,
		COALESCE(p.service_title, ''), COALESCE(p.designer_bio, ''), COALESCE(p.specialty_styles, ''),
		EXISTS(SELECT 1 FROM templates t WHERE t.creator_user_id = u.id AND t.status = 'published')
		FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	followable := make([]int64, 0, len(profiles))
	for rows.Next() {
		var user model.User
		var profile model.UserProfile
		var hasWorks int64
		if err := rows.Scan(&user.ID, &user.Username, &user.UserType, &profile.DesignerVisible,
			&profile.ServiceTitle, &profile.DesignerBio, &profile.SpecialtyStyles, &hasWorks); err != nil {
			return nil, err
		}
		author, ok := profiles[user.ID]
		if !ok {
			continue
		}
		profile.Nickname, profile.Avatar = author.Nickname, author.Avatar
		if isDesignerPublicVisible(&user, &profile, hasWorks) {
			followable = append(followable, user.ID)
		}
	}
	return followable, rows.Err()
}

func registerPublicContentReadHandler(group *gin.RouterGroup, svc *tracking.Service, profiles projectNoteProfileResolver) {
	registerPublicDocumentPreviewHandlers(group, svc)
	group.GET("/contents/:id/versions/:version/share-cover", func(c *gin.Context) { servePublicContentShareCover(c, svc) })
	group.GET("/contents/:id/versions/:version", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		version, err := strconv.Atoi(c.Param("version"))
		if err != nil || version < 1 {
			trackingResponse(c, nil, &tracking.Error{Status: 400, Message: "素材版本无效"})
			return
		}
		content, err := svc.ReadContent(c.Request.Context(), c.Param("id"), version)
		if err == nil {
			content, err = presentContentAuthor(c.Request.Context(), content, profiles)
			if err == nil && content.Type == "document" {
				trackingResponse(c, publicDocumentContent{
					ContentID: content.ID, ContentVersion: content.Version, Title: content.Title,
					Type: content.Type, Status: content.Status, BodyFormat: content.BodyFormat, Author: content.Author,
				}, nil)
				return
			}
		}
		miniprogramArticleLayoutResponse(c, content, err)
	})
}

type publicDocumentContent struct {
	ContentID      string                  `json:"content_id"`
	ContentVersion int                     `json:"version"`
	Title          string                  `json:"title"`
	Type           string                  `json:"type"`
	Status         string                  `json:"status"`
	BodyFormat     string                  `json:"body_format"`
	Author         *tracking.ContentAuthor `json:"author,omitempty"`
}

func presentContentAuthor(ctx context.Context, content tracking.Content, resolve projectNoteProfileResolver) (tracking.Content, error) {
	contents, err := presentContentAuthors(ctx, []tracking.Content{content}, resolve)
	if err != nil {
		return tracking.Content{}, err
	}
	return contents[0], nil
}

func presentContentList(ctx context.Context, list tracking.List, resolve projectNoteProfileResolver) (tracking.List, error) {
	contents, ok := list.Items.([]tracking.Content)
	if !ok {
		return list, tracking.ErrUnavailable
	}
	presented, err := presentContentAuthors(ctx, contents, resolve)
	if err != nil {
		return list, err
	}
	list.Items = presented
	return list, nil
}
