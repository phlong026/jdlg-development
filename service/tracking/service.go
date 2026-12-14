package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type DocumentPreviewReader interface {
	Count(context.Context, Asset) (int, error)
	Page(context.Context, Asset, int) ([]byte, int, error)
}

type Service struct {
	MediaObjects    MediaObjectStore
	CoverObjects    MediaObjectStore
	DocumentPreview DocumentPreviewReader
	// Projection participants run inside the tracking write transaction.
	OnNoticeEvent        func(context.Context, NoticeEvent) error
	OnRemoveNoticeEvents func(context.Context, []string) error
	OnContentRevoke      func(context.Context, string) error
	OnCollectionRevoke   func(context.Context, string) error
	VerifyBusiness       func(context.Context, BusinessProof) (bool, error)
	// Server-side, current account grant lookup. Never derived from client fields.
	IsContentOperator         func(context.Context, int64, string) (bool, error)
	ResolveLegacy             func(string, int64) (LegacyMetadata, error)
	ResolveLegacyContext      func(context.Context, string, int64) (LegacyMetadata, error)
	ResolveLegacyBatchContext func(context.Context, string, []string) (map[string]LegacyMetadata, error)
	ResolvePublicSnapshot     func(context.Context, string) (LegacyMetadata, error)
	VerifyCRM                 func(context.Context, Scope, string, string, string) error
	ResolveVisitorProfiles    VisitorProfileResolver
	ResolveColleagues         func(context.Context, int64, []int64) (map[int64]bool, error)
	// ModerateComment is checked before inserting a public or team comment.
	ModerateComment func(context.Context, int64, string) error
	// ModeratePublication checks the current draft before publishing an immutable version.
	ModeratePublication func(context.Context, Scope, Content) error
	// WechatIdentityKey signs silent-identity handles. Nil keeps the feature off
	// and makes every presented handle fall back to the device key.
	WechatIdentityKey []byte
	// Code2Session exchanges a wx.login code for its openid.
	Code2Session func(context.Context, string) (string, error)
	Store        Store
	Config       Config
	NoticeRules  NoticeRules
	Now          func() time.Time
	// Tests only: take the staged deletion path even when the atomic plan fits.
	forceStagedDeletion bool

	ResolveCollectionDiscoveryMembers      ProjectCollectionDiscoveryMemberResolver
	ResolveCollectionDiscoveryOrganization func(context.Context, int64) (int64, error)
}

func New(store Store, cfg Config) *Service {
	return &Service{Store: store, Config: cfg, Now: func() time.Time { return time.Now().UTC() }}
}
func (s *Service) transaction(ctx context.Context, fn func(Repository) error) error {
	if s.Store == nil || s.Config.Tenant == "" {
		return ErrUnavailable
	}
	return s.Store.Transaction(ctx, s.Config.Tenant, fn)
}
func (s *Service) authorized(scope Scope) error {
	if scope.Tenant != s.Config.Tenant || scope.Actor <= 0 || len(scope.Owners) == 0 {
		return fail(403, "未授权访问记录范围")
	}
	return nil
}
func (s *Service) entry(r Repository, token string) (Entry, error) {
	var en Entry
	if !validID(token) {
		return en, fail(401, "采集凭据无效")
	}
	en, e := decode[Entry](r, "entry", hash(token))
	if e != nil {
		if !errors.Is(e, ErrNotFound) {
			return en, e
		}
		return en, fail(401, "采集凭据已失效")
	}
	if !s.Now().Before(en.Expires) {
		return en, fail(401, "采集凭据已失效")
	}
	if _, e = r.Get("deletion_session", en.Session); e == nil {
		return en, fail(410, "访问记录已删除")
	} else if !errors.Is(e, ErrNotFound) {
		return en, e
	}
	if _, e = r.Get("deletion", en.Visitor); e == nil {
		return en, fail(410, "访问记录已删除")
	} else if !errors.Is(e, ErrNotFound) {
		return en, e
	}
	return en, nil
}
func (s *Service) available(ctx context.Context, r Repository, route, content string, version int) error {
	_, err := s.availableSnapshot(ctx, r, route, content, version)
	return err
}

// Native notes return their fixed version and effective access policy. Other
// pages use the same availability checks but have no native note snapshot.
func (s *Service) availableSnapshot(ctx context.Context, r Repository, route, content string, version int) (Content, error) {
	if e := s.Config.validateRoute(route); e != nil {
		return Content{}, e
	}
	if route == projectCollectionReaderRoute {
		_, err := s.projectCollectionVersion(r, content, version)
		return Content{}, err
	}
	if route != publishedReaderRoute {
		if LegacyRoute(route) {
			_, err := s.resolveLegacy(sourceReadContext(ctx, r), route, content)
			if err != nil {
				return Content{}, err
			}
			if version <= 0 {
				return Content{}, fail(404, "原内容版本无效")
			}
			return Content{}, nil
		}
		if content != "" {
			return Content{}, fail(400, "此页面不接受内容标识")
		}
		return Content{}, nil
	}
	_, snapshot, err := s.availablePublishedContent(r, content, version)
	return snapshot, err
}

// Callers that need the validated snapshot can reuse these reads within their transaction.
func (s *Service) availablePublishedContent(r Repository, id string, version int) (Content, Content, error) {
	master, err := decode[Content](r, "content", id)
	if err != nil || master.Status == "revoked" {
		return Content{}, Content{}, fail(404, "内容不可访问")
	}
	snapshot, err := s.availablePublishedVersion(r, master, version)
	return master, snapshot, err
}

// availablePublishedVersion is the half of availablePublishedContent that
// reuses a master record the caller has already read, so a list that checks
// many contents does not read each master twice.
func (s *Service) availablePublishedVersion(r Repository, master Content, version int) (Content, error) {
	empty := Content{}
	if !s.Config.ContentEnabled {
		return empty, fail(404, "内容不可访问")
	}
	id := master.ID
	if _, err := r.Get("content_revoked", id); err == nil {
		return empty, fail(404, "内容不可访问")
	} else if !errors.Is(err, ErrNotFound) {
		return empty, err
	}
	snapshot, err := decode[Content](r, "version", contentKey(id, version))
	if err != nil || snapshot.Status != "published" {
		return empty, fail(404, "内容不可访问")
	}
	requiresLogin, err := contentRequiresLoginIn(r, master)
	if err != nil {
		return empty, err
	}
	if requiresLogin {
		snapshot.ContentOrigin = ContentOriginWorkbench
		snapshot.RequiresLogin = true
	}
	return snapshot, nil
}
func audit(r Repository, owner, action string, actor int64, target string, now time.Time, detail any) error {
	return r.Insert(record("audit", opaque(), owner, now, map[string]any{"action": action, "actor": actor, "target": target, "detail": detail, "at": now}))
}

// MiniprogramPublicRoute permits public lists and AI forms to be browsed and
// tracked before login. AI execution keeps its independent account checks.
func MiniprogramPublicRoute(route string) bool {
	switch route {
	case "pages/index/index", "pages/template/template", "pages/templatesquaredetails/templatesquaredetails", "pages/distribution/distribution",
		"pages/contentreader/contentreader", "pages/collectionreader/collectionreader",
		"pages/designerhome/designerhome", "pages/inspirationdetail/inspirationdetail":
		return true
	case "pages/aitools/aitools", "pages/aitooldetail/aitooldetail", "pages/aitoolworkbench/aitoolworkbench",
		"pages/aigenerate/aigenerate", "pages/aivideo/aivideo", "pages/aicost/aicost", "pages/newminnantool/newminnantool", "pages/allrounddesign/allrounddesign":
		return true
	default:
		return false
	}
}

type MiniprogramProfileAccess struct {
	Complete bool
}

// The share-view form separately confirms disclosure of one named open. It
// does not grant permission to collect optional playback or browsing metrics.
const workbenchViewConsent = "workbench_view_v1"

func miniprogramProfileAccess(values []MiniprogramProfileAccess) MiniprogramProfileAccess {
	if len(values) == 0 {
		return MiniprogramProfileAccess{}
	}
	return values[0]
}

func requireMiniprogramTrackingProfile(route string, account int64, access MiniprogramProfileAccess) error {
	if account <= 0 || MiniprogramPublicRoute(route) {
		return nil
	}
	if !access.Complete {
		return fail(http.StatusPreconditionRequired, "请先补充头像和昵称")
	}
	return nil
}

func requireWorkbenchVisitor(note Content, account int64, profile MiniprogramProfileAccess) error {
	if !ContentRequiresLogin(note) {
		return nil
	}
	if account <= 0 {
		return fail(http.StatusUnauthorized, "请先登录")
	}
	if !profile.Complete {
		return fail(http.StatusPreconditionRequired, "请先补充头像和昵称")
	}
	return nil
}

// EnterMiniprogram preserves account-bound tracking while limiting a visitor
// without a verified account to the exact pages approved for public browsing.
func (s *Service) EnterMiniprogram(ctx context.Context, in EntryInput, account int64, access ...MiniprogramProfileAccess) (Entry, error) {
	if account <= 0 && !MiniprogramPublicRoute(in.Route) {
		return Entry{}, fail(401, "请先登录")
	}
	if err := requireMiniprogramTrackingProfile(in.Route, account, miniprogramProfileAccess(access)); err != nil {
		return Entry{}, err
	}
	return s.enter(ctx, in, account, miniprogramProfileAccess(access))
}

func (s *Service) Enter(ctx context.Context, in EntryInput, account int64) (Entry, error) {
	return s.enter(ctx, in, account, MiniprogramProfileAccess{})
}

func (s *Service) enter(ctx context.Context, in EntryInput, account int64, profile MiniprogramProfileAccess) (Entry, error) {
	var out Entry
	if !s.Config.Enabled {
		return out, fail(503, "采集未启用")
	}
	singleView := in.Consent == workbenchViewConsent
	if singleView && (in.Route != publishedReaderRoute || in.Previous != "" || in.Anonymous != "" || in.WechatIdentity != "" || in.WebSource) {
		return out, fail(http.StatusForbidden, "本次确认仅用于打开当前工作台笔记")
	}
	if !singleView && (in.Consent != s.Config.ConsentVersion || in.Consent == "") {
		return out, fail(403, "未同意访问记录告知")
	}
	if !validID(in.Client) {
		return out, fail(400, "客户端随机标识无效")
	}
	e := s.transaction(ctx, func(r Repository) error {
		var legacy Content
		if LegacyRoute(in.Route) {
			var err error
			legacy, err = s.resolveLegacy(sourceReadContext(ctx, r), in.Route, in.Content)
			if err != nil {
				return err
			}
			in.Version = legacy.Version
		}
		note, err := s.availableSnapshot(ctx, r, in.Route, in.Content, in.Version)
		if err != nil {
			return err
		}
		if singleView && !ContentRequiresLogin(note) {
			return fail(http.StatusForbidden, "本次确认仅用于打开当前工作台笔记")
		}
		if err = requireWorkbenchVisitor(note, account, profile); err != nil {
			return err
		}
		collectionOwner, sourceOwner, err := s.validateProjectCollectionEntryContext(ctx, r, in)
		if err != nil {
			return err
		}
		now := s.Now()
		owner := s.Config.DefaultOwner
		share := ""
		attribution := "unattributed"
		self := false
		if in.Route == publishedReaderRoute {
			owner = note.Owner
			if collectionOwner != "" {
				if sourceOwner != owner {
					return fail(404, "合集作品不可访问")
				}
				owner = collectionOwner
			}
			if account > 0 && s.IsContentOperator != nil {
				self, err = s.IsContentOperator(sourceReadContext(ctx, r), account, owner)
				if err != nil {
					return err
				}
			}
		} else if in.Route == projectCollectionReaderRoute {
			collection, err := s.projectCollectionVersion(r, in.Content, in.Version)
			if err != nil {
				return err
			}
			owner = collection.Owner
			if account > 0 && s.IsContentOperator != nil {
				self, err = s.IsContentOperator(sourceReadContext(ctx, r), account, owner)
				if err != nil {
					return err
				}
			}
		}
		if in.ShareToken != "" {
			sh, err := decode[Share](r, "share", hash(in.ShareToken))
			switch {
			case errors.Is(err, ErrNotFound):
				attribution = "invalid_share"
			case err != nil:
				return err // An unavailable repository is not proof of an invalid token.
			case sh.Revoked:
				attribution = "revoked_share"
			case !now.Before(sh.Expires):
				attribution = "expired_share"
			case sh.Owner != owner:
				attribution = "mismatched_share"
			case !collectionShareMatchesEntry(sh, in):
				attribution = "mismatched_share"
			default:
				attribution = "share"
				share, owner = sh.ID, sh.Owner
				self = self || account > 0 && sh.Sharer == "u:"+strconv.FormatInt(account, 10)
			}
		}
		if owner == "" {
			return fail(503, "访问归属未配置")
		}
		anon := in.Anonymous
		// "wx" names a WeChat principal below, so a client can never claim one by
		// sending it as its own device key. Installation keys are hex and never
		// start with it.
		if !validID(anon) || strings.HasPrefix(anon, "wx") {
			anon = opaque()
		}
		// A signed-out visitor who kept analytics on may present the handle from
		// a silent wx.login. An authentic, unexpired handle issued for this
		// client replaces the device key with a principal that survives a new
		// installation. Anything else keeps the device key.
		identified := false
		if account == 0 && in.WechatIdentity != "" {
			if principal, ok := s.parseWechatIdentity(in.WechatIdentity, in.Client); ok {
				anon, identified = principal, true
			}
		}
		visitor := "a:" + anon
		if account > 0 {
			visitor = "u:" + strconv.FormatInt(account, 10)
		}
		if _, e := r.Get("deletion", visitor); e == nil {
			return fail(410, "访问记录已删除")
		}
		out = Entry{Attribution: attribution, Route: in.Route, Content: in.Content, Version: in.Version, CollectionID: in.CollectionID, CollectionVersion: in.CollectionVersion, Session: opaque(), Visitor: visitor, Anonymous: anon, Account: account, Client: in.Client, Owner: owner, Share: share, Started: now, LastActive: now, Expires: now.Add(72 * time.Hour), Accessible: true, Self: self}
		out.WebSource, out.ConsentVersion = in.WebSource, in.Consent
		if in.Previous != "" && in.ShareToken == "" {
			old, err := s.entry(r, in.Previous)
			linked := false
			existing := map[string]string{}
			canContinue := true
			if err == nil {
				canContinue, err = canContinueProjectCollectionShare(r, old, in, now)
				if err != nil {
					return err
				}
				if old.ConsentVersion == workbenchViewConsent {
					canContinue = false
				}
				existingRecord, lookup := decode[map[string]string](r, "identity", old.Session)
				if lookup == nil {
					existing = existingRecord
					linked = true
					if existing["visitor_key"] != visitor {
						err = fail(409, "访问会话已关联其他身份")
					}
				} else if !errors.Is(lookup, ErrNotFound) {
					return lookup
				}
			}
			ownerBound := in.Route == publishedReaderRoute || in.Route == projectCollectionReaderRoute
			// One session keeps one visitor. It is continued only when both entries
			// resolved to the same key, when neither used a WeChat principal, or when
			// the session is already linked to the account that is now signed in.
			// A principal's signed-out session must never be absorbed by another
			// account logging in on the same client: only the verified openid may
			// fold it, and a wrong link here could never be corrected later.
			sameLinkedAccount := linked && existing["visitor_key"] == visitor
			oneVisitor := old.Visitor == visitor || sameLinkedAccount || !identified && !strings.HasPrefix(old.Anonymous, "wx")
			if err == nil && canContinue && old.Client == in.Client && now.Sub(old.LastActive) < 30*time.Minute && old.Account == account && oneVisitor && (!ownerBound || old.Owner == owner) {
				out.Session = old.Session
				out.Started = old.Started
				out.Share = old.Share
				out.Attribution = old.Attribution
				out.Owner = old.Owner
				out.Self = out.Self || old.Self
			} else if err == nil && canContinue && old.Client == in.Client && now.Sub(old.LastActive) < 30*time.Minute && old.Account == 0 && account > 0 && oneVisitor && (!ownerBound || old.Owner == owner) {
				out.Session = old.Session
				out.Started = old.Started
				out.Share = old.Share
				out.Attribution = old.Attribution
				out.Owner = old.Owner
				out.OriginalVisitor = old.Visitor
				if !linked {
					if e := r.Put(record("identity", old.Session, old.Owner, now, map[string]string{"visitor_key": visitor, "original_visitor_key": old.Visitor})); e != nil {
						return e
					}
					if e := audit(r, old.Owner, "identity_link", account, old.Session, now, map[string]string{"source": "verified_same_client_session"}); e != nil {
						return e
					}
				}
			}
		}
		if legacy.ID != "" {
			if err := saveLegacy(r, legacy, out.Owner, now); err != nil {
				return err
			}
		}
		if err := s.redeemShareHandoff(r, &out, in.HandoffToken); err != nil {
			return err
		}
		token := opaque()
		if e := r.Insert(record("entry", hash(token), out.Owner, now, persistedEntry(out))); e != nil {
			return e
		}
		session := record("session", out.Session, out.Owner, out.Started, persistedEntry(out))
		session.Visitor = out.Visitor
		session.Session = out.Session
		if e := r.Put(session); e != nil {
			return e
		}
		if out.OriginalVisitor != "" {
			if e := s.RebuildSessionSummaries(r, out.Session, now); e != nil {
				return e
			}
		}
		out.Token = token
		return nil
	})
	return out, e
}

type ShareInput struct {
	Prepared bool   `json:"prepared,omitempty"`
	Route    string `json:"route_key"`
	Content  string `json:"content_id"`
	Version  int    `json:"content_version"`
	Parent   string `json:"parent_share_id"`
	Channel  string `json:"channel"`
	Key      string `json:"idempotency_key"`
}

// CreateShare records a share made inside the mini program.
func (s *Service) CreateShare(ctx context.Context, in ShareInput, token string, account int64) (map[string]any, error) {
	return s.createShare(ctx, in, token, account, "miniprogram")
}

// CreateMiniprogramShare is the public HTTP boundary. Anonymous sharing may
// only originate from a page that is itself available without registration.
func (s *Service) CreateMiniprogramShare(ctx context.Context, in ShareInput, token string, account int64, access ...MiniprogramProfileAccess) (map[string]any, error) {
	if account <= 0 && !MiniprogramPublicRoute(in.Route) {
		return nil, fail(401, "请先登录")
	}
	if err := requireMiniprogramTrackingProfile(in.Route, account, miniprogramProfileAccess(access)); err != nil {
		return nil, err
	}
	return s.CreateShare(ctx, in, token, account)
}

// CreateConsoleShare records a code or URL Link minted by a management account.
func (s *Service) CreateConsoleShare(ctx context.Context, in ShareInput, actor int64) (map[string]any, error) {
	return s.createShare(ctx, in, "", actor, "console")
}

func (s *Service) createShare(ctx context.Context, in ShareInput, token string, account int64, origin string) (map[string]any, error) {
	var out map[string]any
	if !s.Config.Enabled {
		return out, fail(503, "采集未启用")
	}
	if in.Channel != "" && !validShareChannel(in.Channel) || origin == "console" && in.Channel != "" {
		return out, fail(400, "分享渠道无效")
	}
	if !validID(in.Key) {
		return out, fail(400, "缺少幂等标识")
	}
	e := s.transaction(ctx, func(r Repository) error {
		var legacy Content
		if LegacyRoute(in.Route) {
			var err error
			legacy, err = s.resolveLegacy(sourceReadContext(ctx, r), in.Route, in.Content)
			if err != nil {
				return err
			}
			if in.Version != legacy.Version {
				return fail(409, "原内容已更新，请重新进入页面后分享")
			}
		}
		if e := s.available(ctx, r, in.Route, in.Content, in.Version); e != nil {
			return e
		}
		now := s.Now()
		owner := s.Config.DefaultOwner
		visitor := ""
		parent := ""
		session := ""
		if en, e := s.entry(r, token); e == nil {
			if en.ConsentVersion == workbenchViewConsent {
				return fail(http.StatusForbidden, "单次查看确认不用于分享行为分析")
			}
			if en.Account != account {
				return fail(403, "分享账号与访问上下文不一致")
			}
			session = en.Session
			owner = en.Owner
			visitor = en.Visitor
			if in.Parent != "" && in.Parent == en.Share {
				parent = in.Parent
			}
		} else if origin == "miniprogram" || account <= 0 {
			return e
		}
		if account > 0 {
			visitor = "u:" + strconv.FormatInt(account, 10)
		}
		if _, err := r.Get("deletion", visitor); err == nil {
			return fail(410, "访问记录已删除")
		}
		if owner == "" {
			return fail(503, "归属未配置")
		}
		if in.Route == "pages/contentreader/contentreader" {
			c, _ := decode[Content](r, "content", in.Content)
			owner = c.Owner
		} else if in.Route == projectCollectionReaderRoute {
			collection, err := s.projectCollectionVersion(r, in.Content, in.Version)
			if err != nil {
				return err
			}
			owner = collection.Owner
		}
		if legacy.ID != "" {
			if err := saveLegacy(r, legacy, owner, now); err != nil {
				return err
			}
		}
		key := hash(visitor + ":" + in.Key)
		finger := hash(string(marshal(in)))
		if old, e := decode[map[string]any](r, "share_request", key); e == nil {
			if old["fingerprint"] != finger {
				return fail(409, "幂等请求内容冲突")
			}
			out = old
			delete(out, "fingerprint")
			return nil
		}
		tok := opaque()
		sh := Share{Channel: in.Channel, Prepared: in.Prepared, ID: opaque(), Route: in.Route, Content: in.Content, Version: in.Version, Owner: owner, Sharer: visitor, Session: session, Parent: parent, Origin: origin, Expires: now.Add(shareTokenLifetime)}
		if origin == "miniprogram" && account > 0 {
			// The membership at issuance is immutable, including on retries after a move.
			org, err := s.projectCollectionDiscoveryOrganization(ctx, r, account)
			if err != nil {
				var denied *Error
				if !errors.As(err, &denied) || denied.Status != http.StatusForbidden {
					return ErrUnavailable
				}
				// Ordinary customers can share, but cannot acquire those visits later.
				org = 0
			}
			sh.IssuerOrganizationID = &org
		}
		rec := record("share", hash(tok), owner, now, sh)
		rec.Share, rec.Visitor, rec.Session = sh.ID, sh.Sharer, sh.Session
		if e := r.Insert(rec); e != nil {
			return e
		}
		out = map[string]any{"share_id": sh.ID, "share_token": tok, "expires_at": sh.Expires, "fingerprint": finger}
		request := record("share_request", key, owner, now, out)
		request.Visitor, request.Session, request.Share = sh.Sharer, sh.Session, sh.ID
		if e := r.Insert(request); e != nil {
			return e
		}
		delete(out, "fingerprint")
		return nil
	})
	return out, e
}

// availabilityCheck is s.available with the answer remembered for one batch. The
// entry binds every accepted event to one route, content and version, and the
// tenant lock keeps availability fixed while the batch runs, so asking once is
// exact. For an original business page each ask queries the source tables.
type availabilityCheck func(route, content string, version int) error

func (s *Service) batchAvailability(ctx context.Context, r Repository, account int64, profile *MiniprogramProfileAccess) availabilityCheck {
	answers := map[string]error{}
	return func(route, content string, version int) error {
		key := route + "\x00" + content + "\x00" + strconv.Itoa(version)
		if err, ok := answers[key]; ok {
			return err
		}
		snapshot, err := s.availableSnapshot(ctx, r, route, content, version)
		if err == nil && profile != nil {
			err = requireWorkbenchVisitor(snapshot, account, *profile)
		}
		answers[key] = err
		return err
	}
}

func validShareChannel(channel string) bool { return channel == "app_message" || channel == "timeline" }

func (s *Service) validateEvent(ctx context.Context, r Repository, en Entry, e *Event, available availabilityCheck) error {
	now := s.Now()
	e.Attribution = en.Attribution
	e.CollectionID, e.CollectionVersion = "", 0
	if e.Type == "page_view" {
		e.CollectionID, e.CollectionVersion = en.CollectionID, en.CollectionVersion
	}
	if e.Schema != 1 || !validID(e.ID) || (e.Type != "share_intent" && !validID(e.View)) || e.Session != en.Session {
		return fail(400, "事件版本或上下文无效")
	}
	if e.Route != en.Route || e.Content != en.Content || e.Version != en.Version {
		return fail(400, "页面内容绑定不一致")
	}
	if en.CollectionID != "" {
		if _, err := s.projectCollectionChild(ctx, r, en.CollectionID, en.CollectionVersion, en.Route, en.Content, en.Version); err != nil {
			return err
		}
	}
	if err := available(e.Route, e.Content, e.Version); err != nil {
		return err
	}
	if e.Occurred.IsZero() || eventClockRejection(now, en.Started, e.Occurred) != "" {
		return fail(400, eventWindowMessage)
	}
	allowed := map[string]bool{"page_view": true, "page_end": true, "visible_segment": true, "share_intent": true, "content_click": true, "image_open": true, "gallery_view": true, "outbound_click": true, "scroll_depth": true, "video_state": true, "video_progress": true}
	if !allowed[e.Type] {
		return fail(400, "不支持的客户端事件")
	}
	if e.SourceChannel != "" && e.SourceChannel != "app_message" && e.SourceChannel != "timeline" {
		return fail(400, "来源渠道无效")
	}
	if e.Monotonic < 0 || e.Seq < 0 || len(e.Component) > 80 || len(e.Action) > 80 || len(e.Target) > 128 || len(e.Media) > 128 || len(e.SDK) > 40 {
		return fail(400, "事件字段超限")
	}
	if e.Type == "page_view" && (e.AppState != "foreground" || e.PageState != "visible") {
		return fail(400, "页面未可见")
	}
	e.GalleryTotal = 0
	if e.Type == "gallery_view" {
		if e.Route != publishedReaderRoute || e.AppState != "foreground" || e.PageState != "visible" || e.Media == "" {
			return fail(400, "图集浏览上下文无效")
		}
		content, err := decode[Content](r, "version", contentKey(e.Content, e.Version))
		if err != nil {
			return err
		}
		e.GalleryTotal = gallerySizeForMedia(content, e.Media)
		if e.GalleryTotal == 0 {
			return fail(400, "图片不属于当前版本图集")
		}
	}
	if e.Type == "visible_segment" {
		if !validID(e.Segment) || e.Seq <= 0 || e.Delta < 0 || e.Delta > 15000 || e.Monotonic < e.Delta {
			return fail(400, "可见分段无效")
		}
		if e.AppState != "foreground" || e.PageState != "visible" {
			return fail(400, "不可见事件不计时")
		}
	}
	if e.Type == "content_click" && e.Target == "" {
		return fail(400, "缺少点击目标")
	}
	if e.Scroll < 0 || e.Scroll > 100 {
		return fail(400, "滚动深度无效")
	}
	if strings.HasPrefix(e.Type, "video_") {
		if e.Seq <= 0 || len(e.Player) > 128 || e.Monotonic < e.Watch {
			return fail(400, "视频序号或计时无效")
		}
		if e.Route != "pages/contentreader/contentreader" {
			return fail(400, "视频未绑定自有阅读素材")
		}
		version, err := decode[Content](r, "version", contentKey(e.Content, e.Version))
		if err != nil {
			return fail(404, "视频内容不可访问")
		}
		found := false
		for _, m := range version.Media {
			if m.ID == e.Media && m.Kind == "video" {
				found = true
			}
		}
		if !found {
			return fail(404, "视频未属于该内容版本")
		}

		if !s.Config.VideoEnabled {
			return fail(403, "视频采集关闭")
		}
		if e.Media == "" || e.Player == "" || e.Position < 0 || e.Duration <= 0 || e.Position > e.Duration || e.Watch < 0 || e.Watch > 15000 || len(e.Ranges) > 256 || e.Rate < 0 || e.Rate > 4 {
			return fail(400, "视频事件无效")
		}
		if e.Watch > 0 && (e.PlayState != "playing" || e.AppState != "foreground" || e.PageState != "visible") {
			return fail(400, "无有效播放状态")
		}
		for _, rr := range e.Ranges {
			if rr[0] < 0 || rr[1] < rr[0] || rr[1] > e.Duration {
				return fail(400, "视频片段无效")
			}
		}
	}
	if e.Share != en.Share && e.Type != "share_intent" {
		return fail(400, "分享归因不一致")
	}
	if e.Type == "share_intent" && e.Share != "" {
		shares, err := scopedRecords(r, "share", RecordQuery{Owners: []string{en.Owner}, Shares: []string{e.Share}})
		if err != nil {
			return err
		}
		ok := false
		for _, sr := range shares {
			var sh Share
			_ = json.Unmarshal(sr.Payload, &sh)
			// The event belongs to its signed page context; the selected public
			// share target may be another page. Bind the action to this session.
			if sh.ID == e.Share && sh.Sharer == en.Visitor && (sh.Session == "" || sh.Session == en.Session) && sh.Owner == en.Owner && !sh.Revoked && now.Before(sh.Expires) && (sh.Channel == "" || sh.Channel == e.SourceChannel) {
				ok = true
			}
		}
		if !ok {
			return fail(400, "分享操作无有效分享标识")
		}
	}
	// Client-supplied diagnostic labels are whitelisted and never confer trusted privileges.
	flags := []string{}
	for _, f := range e.Flags {
		if f == "sampling_gap" || f == "inferred_seek" || f == "queue_loss" {
			flags = append(flags, f)
		}
	}
	if now.Sub(e.Occurred) > time.Minute {
		flags = append(flags, "late")
	}
	if en.Self {
		flags = append(flags, "self")
	}
	if en.Preview {
		flags = append(flags, "preview")
	}
	if strings.HasPrefix(e.Type, "video_") {
		intervals := []interval{}
		for _, rr := range e.Ranges {
			intervals, _ = addInterval(intervals, interval{rr[0], rr[1]})
		}
		e.Unique = 0
		for _, rr := range intervals {
			e.Unique += rr.hi - rr.lo
		}
		if e.Unique > e.Duration {
			return fail(400, "视频覆盖无效")
		}
	}
	e.Flags = flags
	e.Received = now
	return nil
}
func (s *Service) Accept(ctx context.Context, token string, events []Event) ([]Result, error) {
	return s.accept(ctx, token, events, nil, nil)
}

// AcceptForAccount requires an authenticated account to append events only to
// the entry token that the same account created.
func (s *Service) AcceptForAccount(ctx context.Context, token string, events []Event, account int64) ([]Result, error) {
	if account <= 0 {
		return nil, fail(401, "未登录")
	}
	return s.accept(ctx, token, events, nil, func(en Entry) error {
		if en.Account != account || en.Visitor != actorVisitorKey(account) {
			return fail(403, "采集凭据不属于当前账号")
		}
		return nil
	})
}

// AcceptMiniprogram accepts either the current account's entry token or an
// anonymous token issued for an approved public browse route.
func (s *Service) AcceptMiniprogram(ctx context.Context, token string, events []Event, account int64, access ...MiniprogramProfileAccess) ([]Result, error) {
	profile := miniprogramProfileAccess(access)
	if account > 0 {
		return s.accept(ctx, token, events, &profile, func(en Entry) error {
			if en.Account != account || en.Visitor != actorVisitorKey(account) {
				return fail(403, "采集凭据不属于当前账号")
			}
			return requireMiniprogramTrackingProfile(en.Route, account, profile)
		})
	}
	return s.accept(ctx, token, events, &profile, func(en Entry) error {
		if en.Account != 0 || !MiniprogramPublicRoute(en.Route) {
			return fail(403, "采集凭据不属于匿名公开访问")
		}
		return nil
	})
}

func (s *Service) accept(ctx context.Context, token string, events []Event, profile *MiniprogramProfileAccess, authorize func(Entry) error) ([]Result, error) {
	out := []Result{}
	if !s.Config.Enabled {
		return nil, fail(503, "采集关闭")
	}
	if len(events) == 0 || len(events) > 50 {
		return nil, fail(413, "批次最多50条")
	}
	err := s.transaction(ctx, func(r Repository) error {
		en, err := s.entry(r, token)
		if err != nil {
			return err
		}
		if authorize != nil {
			if err = authorize(en); err != nil {
				return err
			}
		}
		now := s.Now()
		// Transactional per-credential minute budget survives process restarts; duplicates still consume budget.
		bucket := hash(token) + ":" + now.Format("200601021504")
		n, _ := decode[int](r, "rate", bucket)
		if n+len(events) > 600 {
			return fail(429, "采集过于频繁")
		}
		if err = r.Put(record("rate", bucket, en.Owner, now, n+len(events))); err != nil {
			return err
		}
		clockRejected := map[string]int{}
		available := s.batchAvailability(ctx, r, en.Account, profile)
		for _, e := range events {
			res := Result{ID: e.ID, Status: "rejected"}
			if en.ConsentVersion == workbenchViewConsent {
				if e.Type != "page_view" || e.ID != en.Client || e.View != en.Client {
					res.Reason = "本次确认仅记录一次打开"
					out = append(out, res)
					continue
				}
				e = Event{Schema: e.Schema, ID: e.ID, Type: e.Type, View: e.View, Session: e.Session,
					Route: e.Route, Content: e.Content, Version: e.Version, Share: e.Share,
					Occurred: e.Occurred, AppState: e.AppState, PageState: e.PageState}
			}
			original := e
			original.Received = time.Time{}
			fingerprint := hash(string(marshal(original)))
			if prior, err := decode[map[string]string](r, "event_hash", e.ID); err == nil {
				if prior["fingerprint"] == fingerprint {
					res.Status = "duplicate"
				} else {
					res.Reason = "event_id_conflict"
				}
				out = append(out, res)
				continue
			}
			if err = s.validateEvent(ctx, r, en, &e, available); err != nil {
				res.Reason = err.Error()
				if reason := eventClockRejection(now, en.Started, e.Occurred); reason != "" && res.Reason == eventWindowMessage {
					clockRejected[reason]++
				}
				out = append(out, res)
				continue
			}
			if e.Previous != "" {
				prev, perr := decode[map[string]string](r, "view_binding", e.Previous)
				if !validID(e.Previous) || e.Previous == e.View || (perr == nil && prev["session"] != en.Session) || (perr != nil && !errors.Is(perr, ErrNotFound)) {
					res.Reason = "previous_page_view_invalid"
					out = append(out, res)
					continue
				}
			}
			if e.Type != "share_intent" {
				binding, err := decode[map[string]string](r, "view_binding", e.View)
				want := map[string]string{"session": en.Session, "route": e.Route, "content": e.Content, "version": strconv.Itoa(e.Version)}
				if err == nil && !maps.Equal(binding, want) {
					res.Reason = "page_view_binding_conflict"
					out = append(out, res)
					continue
				}
				if errors.Is(err, ErrNotFound) {
					if err = r.Insert(record("view_binding", e.View, en.Owner, e.Occurred, want)); err != nil {
						return err
					}
				} else if err != nil {
					return err
				} else if e.Type == "page_view" {
					// Older clients can send a segment before its opening, so a binding
					// alone isn't proof. Check only re-used IDs inside the tenant transaction.
					prior, err := scopedRecords(r, "event", RecordQuery{Owners: []string{en.Owner}, Sessions: []string{en.Session}, View: e.View, Types: []string{"page_view"}, Limit: 1})
					if err != nil {
						return err
					}
					if len(prior) > 0 {
						res.Status = "duplicate"
						out = append(out, res)
						continue
					}
				}
			}
			if e.Type == "visible_segment" || strings.HasPrefix(e.Type, "video_") && e.Seq > 0 {
				seqKey := hash(e.View + ":" + e.Segment + ":" + e.Player + ":" + strconv.Itoa(e.Seq))
				if old, err := decode[string](r, "sequence", seqKey); err == nil {
					if old == fingerprint {
						res.Status = "duplicate"
					} else {
						res.Reason = "sequence_conflict"
					}
					out = append(out, res)
					continue
				}
				if err = r.Insert(record("sequence", seqKey, en.Owner, e.Occurred, fingerprint)); err != nil {
					return err
				}
			}
			er := record("event", e.ID, en.Owner, e.Occurred, e)
			er.Visitor = en.Visitor
			er.Session = en.Session
			er.Content = e.Content
			er.Share = en.Share
			if err = r.Insert(er); err != nil {
				return err
			}
			if err = r.Insert(record("event_hash", e.ID, en.Owner, e.Occurred, map[string]string{"fingerprint": fingerprint})); err != nil {
				return err
			}
			notice, createNotice, err := browseNotice(r, en, e, s.NoticeRules)
			if err != nil {
				return err
			}
			if e.Type == "page_view" {
				createNotice, err = s.claimHandoffNotice(r, en, e, createNotice)
				if err != nil {
					return err
				}
			}
			if createNotice {
				nr := record("notice_event", notice.ID, en.Owner, notice.OccurredAt, notice)
				nr.Visitor, nr.Content, nr.Share, nr.Session = notice.VisitorKey, notice.ContentID, notice.ShareID, en.Session
				if err = r.Insert(nr); err != nil {
					return err
				}
				if s.OnNoticeEvent != nil {
					if err = s.OnNoticeEvent(sourceReadContext(ctx, r), notice); err != nil {
						return err
					}
				}
			}
			res.Status = "accepted"
			out = append(out, res)
		}
		if err = addRejectionCounts(r, en.Owner, now, clockRejected); err != nil {
			return err
		}
		if err = s.RebuildSessionSummaries(r, en.Session, now); err != nil {
			return err
		}
		en.LastActive = now
		if err = r.Put(record("entry", hash(token), en.Owner, now, persistedEntry(en))); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

// ConfirmBusiness is server-only. Call only after the underlying business record commits.
func (s *Service) ConfirmBusiness(ctx context.Context, session, action, businessID string) error {
	if !validID(businessID) || (action != "consultation" && action != "appointment" && action != "quote") {
		return fail(400, "业务结果无效")
	}
	return s.transaction(ctx, func(r Repository) error {
		en, e := decode[Entry](r, "session", session)
		if e != nil {
			return fail(404, "会话不可访问")
		}
		if _, e = r.Get("deletion_session", en.Session); e == nil {
			return fail(410, "访问记录已删除")
		}
		if _, e = r.Get("deletion", en.Visitor); e == nil {
			return fail(410, "访问记录已删除")
		}
		id := hash(action + ":" + businessID)
		if _, e = r.Get("business", id); e == nil {
			return nil
		}
		rec := record("business", id, en.Owner, s.Now(), map[string]string{"action": action, "session": session})
		rec.Visitor = en.Visitor
		rec.Session = session
		return r.Insert(rec)
	})
}
func sortEvents(events []Event) {
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Occurred.Equal(events[j].Occurred) {
			if events[i].Seq == events[j].Seq {
				return events[i].ID < events[j].ID
			}
			return events[i].Seq < events[j].Seq
		}
		return events[i].Occurred.Before(events[j].Occurred)
	})
}
func reasonError(err error) error {
	if err == nil {
		return nil
	}
	var known *Error
	if errors.As(err, &known) {
		return err
	}
	return fmt.Errorf("%w", ErrUnavailable)
}

// ResolveShare reveals only a public destination. It does not establish an analytics session.
func (s *Service) ResolveShare(ctx context.Context, token string) (map[string]any, error) {
	var out map[string]any
	if !validID(token) {
		return out, fail(404, "分享入口无效")
	}
	err := s.readTransaction(ctx, func(r Repository) error {
		sh, e := decode[Share](r, "share", hash(token))
		if e != nil || sh.Revoked || s.Now().After(sh.Expires) {
			return fail(404, "分享入口无效")
		}
		if e = s.available(ctx, r, sh.Route, sh.Content, sh.Version); e != nil {
			return e
		}
		if LegacyRoute(sh.Route) {
			current, err := s.resolveLegacy(sourceReadContext(ctx, r), sh.Route, sh.Content)
			if err != nil {
				return err
			}
			if current.Version != sh.Version {
				return fail(404, "原内容已更新，分享归因已失效")
			}
		}
		out = map[string]any{"route_key": sh.Route, "content_id": sh.Content, "content_version": sh.Version, "share_token": token}
		return nil
	})
	return out, err
}

// An out-of-order predecessor remains a hint until its same-session binding arrives.
func resolvedPrevious(r Repository, session, previous string) string {
	if previous == "" {
		return ""
	}
	binding, err := decode[map[string]string](r, "view_binding", previous)
	if err != nil || binding["session"] != session {
		return ""
	}
	return previous
}
