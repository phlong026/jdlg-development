// Package tracking implements privacy-scoped facts. No inference of delivery or real-world identity.
package tracking

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const MetricVersion = "visible-v1"
const RuleVersion = "followup-v1"

var ErrUnavailable = errors.New("tracking unavailable")

type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string          { return e.Message }
func fail(status int, msg string) error { return &Error{status, msg} }
func opaque() string {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		panic("secure random unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func hash(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func marshal(v any) []byte { b, _ := json.Marshal(v); return b }
func validID(s string) bool {
	if len(s) < 8 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':') {
			return false
		}
	}
	return true
}
func safeURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

type Scope struct {
	Tenant string
	Actor  int64
	Owners []string
	// ContentOwners are the owners whose customer visits the actor may read no
	// matter how the customer arrived. Owners can also contain materials the
	// actor only distributed; those stay limited to the actor's own shares.
	// Nil means Owners is the content boundary.
	ContentOwners []string
	// Only borrowed material depends on the sharer's current institution.
	OrganizationID                   int64
	MultipleOrganizations            bool
	LegacyShareSince                 time.Time
	View, Manage, CRM, Delete, Rules bool
}

func (s Scope) Allows(owner string) bool {
	for _, o := range s.Owners {
		if o == owner {
			return true
		}
	}
	return false
}

type Config struct {
	Enabled, ContentEnabled, VideoEnabled, IntentEnabled bool
	// VisitFeedEventCap caps how many share events one 客户查看 read may scan
	// (newest first). 0 keeps the built-in default. Reserved for tuning huge
	// accounts; see TRACKING_VISIT_FEED_EVENT_CAP in LoadConfig.
	VisitFeedEventCap                                   int
	ProjectNoteLiveSharing                              *bool
	Tenant, DefaultOwner, ConsentVersion, PrivacyNotice string
	Routes                                              map[string]Route
	RawDays                                             int
	RetentionDays                                       int
	MediaHosts                                          []string
}
type Route struct {
	Title, Type string
	Public      bool
	// Audience labels the page's consumption domain for customer-vs-channel
	// gating: "customer" (house-building prospects), "bside" (designers,
	// builders, suppliers), "neutral" (shared plumbing). Empty or unknown
	// routes resolve to neutral; excluded pages carry no page_view data.
	Audience string
}

const (
	RouteAudienceCustomer = "customer"
	RouteAudienceBSide    = "bside"
	RouteAudienceNeutral  = "neutral"
)

// BSideIdentities are channel accounts (designers, builder crews, material
// suppliers, institutions). They distribute content; their own browsing never
// counts as customer intent, and lead conversion hard-blocks on them.
var BSideIdentities = map[string]bool{
	"设计师":  true,
	"施工队":  true,
	"建材商":  true,
	"机构用户": true,
}

type Record struct {
	Tenant, Kind, ID, Owner, Visitor, Session, Content, Share string
	At                                                        time.Time
	Payload                                                   json.RawMessage
}
type Asset struct {
	ID     string `json:"media_id"`
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	MIME   string `json:"mime"`
	Title  string `json:"title,omitempty"`
}
type ArticleStyle struct {
	Align         string `json:"align,omitempty"`
	FontSize      string `json:"font_size,omitempty"`
	SpacingBefore int    `json:"spacing_before,omitempty"`
	SpacingAfter  int    `json:"spacing_after,omitempty"`
	Border        string `json:"border,omitempty"`
}
type ArticleBlock struct {
	Kind    string       `json:"kind"`
	Text    string       `json:"text,omitempty"`
	Level   int          `json:"level,omitempty"`
	Items   []string     `json:"items,omitempty"`
	Ordered bool         `json:"ordered,omitempty"`
	MediaID string       `json:"media_id,omitempty"`
	Caption string       `json:"caption,omitempty"`
	Style   ArticleStyle `json:"style,omitempty"`
}
type ArticleDocument struct {
	VideoLayout  string         `json:"video_layout,omitempty"`
	ShareCopy    string         `json:"share_copy,omitempty"`
	MomentsCopy  string         `json:"moments_copy,omitempty"`
	DraftOnly    bool           `json:"draft_only,omitempty"`
	Schema       int            `json:"schema"`
	Presentation string         `json:"presentation,omitempty"`
	LayoutHTML   string         `json:"layout_html,omitempty"`
	Blocks       []ArticleBlock `json:"blocks"`
}
type ContentAuthor struct {
	DisplayName    string `json:"display_name"`
	Avatar         string `json:"avatar,omitempty"`
	DesignerUserID string `json:"designer_user_id,omitempty"`
}
type Content struct {
	Presentation string         `json:"presentation,omitempty"`
	ReadOnly     bool           `json:"read_only,omitempty"`
	Route        string         `json:"route_key,omitempty"`
	VersionMode  string         `json:"version_mode,omitempty"`
	ID           string         `json:"content_id"`
	Version      int            `json:"version"`
	Revision     int            `json:"revision"`
	Title        string         `json:"title"`
	Type         string         `json:"type"`
	Status       string         `json:"status"`
	Tags         []string       `json:"tags,omitempty"`
	Pinned       bool           `json:"pinned,omitempty"`
	Cover        *Asset         `json:"cover,omitempty"`
	Media        []Asset        `json:"media"`
	Body         string         `json:"body"`
	BodyFormat   string         `json:"body_format"`
	SourceURL    string         `json:"source_url,omitempty"`
	SourceNote   string         `json:"source_note,omitempty"`
	ProjectID    string         `json:"project_id,omitempty"`
	Rights       string         `json:"rights"`
	Owner        string         `json:"owner_id"`
	CreatedAt    *time.Time     `json:"created_at,omitempty"`
	PublishedAt  *time.Time     `json:"published_at,omitempty"`
	Identified   int            `json:"identified_count"`
	Anonymous    int            `json:"anonymous_count"`
	PageViews    int            `json:"page_views"`
	Shares       int            `json:"share_count"`
	VisibleMS    int64          `json:"visible_ms"`
	LastVisit    *time.Time     `json:"last_visit,omitempty"`
	Author       *ContentAuthor `json:"author,omitempty"`
	// RequiresLogin is derived from the server-owned ContentOrigin. Clients can
	// read the access requirement but cannot set or persist it directly.
	RequiresLogin bool `json:"requires_login,omitempty"`
	// CreatorID is persisted by the service but never serialized to clients.
	// Authorization continues to use Owner and Scope only.
	CreatorID int64 `json:"-"`
	// ContentOrigin is assigned only by trusted creation transports and is
	// persisted separately from the client-visible content document.
	ContentOrigin string `json:"-"`

	// Collection metadata is populated only in the workbench grouping response.
	CollectionID    string `json:"collection_id,omitempty"`
	CollectionTitle string `json:"collection_title,omitempty"`
}
type Draft struct {
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	BodyFormat string   `json:"body_format"`
	SourceURL  string   `json:"source_url"`
	SourceNote string   `json:"source_note"`
	ProjectID  string   `json:"project_id,omitempty"`
	Rights     string   `json:"rights"`
	Owner      string   `json:"owner_id"`
	CoverID    string   `json:"cover_media_id"`
	MediaIDs   []string `json:"media_ids"`
	Tags       []string `json:"tags,omitempty"`
	Pinned     *bool    `json:"pinned,omitempty"` // nil=不变，显式 true/false 覆盖
	Revision   int      `json:"expected_revision"`
	// IdempotencyKey is optional for backward-compatible general editing, but
	// callers that may retry a create should reuse it until success is known.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// LegacyArticleLayout is selected by the workbench transport, never by JSON.
	LegacyArticleLayout bool `json:"-"`
	// ContentOrigin is selected by a trusted server transport, never by JSON.
	ContentOrigin string `json:"-"`
}
type Share struct {
	issuedAt time.Time // Server creation time, attached only on workbench reads.
	// Missing on legacy cards. Zero records a known non-member at issuance.
	IssuerOrganizationID *int64 `json:"issuer_organization_id,omitempty"`

	Channel   string `json:"channel,omitempty"`
	Prepared  bool   `json:"prepared,omitempty"`
	ID        string `json:"share_id"`
	TokenHash string `json:"-"`
	Route     string `json:"route_key"`
	Content   string `json:"content_id,omitempty"`
	Version   int    `json:"content_version,omitempty"`
	Owner     string `json:"owner_id"`
	Sharer    string `json:"sharer_id"`
	Session   string `json:"session_id,omitempty"`
	Parent    string `json:"parent_share_id,omitempty"`
	// Origin is set by the server: "console" for codes/URL Links minted in the
	// management console, "miniprogram" for shares made inside the mini program.
	// Older rows have none; there a missing session marks a console share.
	Origin             string    `json:"origin,omitempty"`
	Expires            time.Time `json:"expires_at"`
	Revoked            bool      `json:"revoked"`
	HiddenFromMyShares bool      `json:"hidden_from_my_shares,omitempty"`
}
type EntryInput struct {
	Route             string `json:"route_key"`
	Content           string `json:"content_id"`
	Version           int    `json:"content_version"`
	CollectionID      string `json:"collection_id,omitempty"`
	CollectionVersion int    `json:"collection_version,omitempty"`
	ShareToken        string `json:"share_token"`
	Client            string `json:"client_instance"`
	Anonymous         string `json:"anonymous_id"`
	Consent           string `json:"consent_version"`
	Previous          string `json:"previous_entry_token"`
	// WechatIdentity is the handle from POST /tracking/identity. The server
	// replaces anonymous_id with its principal only for a signed-out entry.
	WechatIdentity string `json:"wechat_identity,omitempty"`
	HandoffToken   string `json:"handoff_token,omitempty"`
	WebSource      bool   `json:"-"`
}
type Entry struct {
	Attribution       string    `json:"attribution_status,omitempty"`
	Route             string    `json:"route_key"`
	Content           string    `json:"content_id,omitempty"`
	Version           int       `json:"content_version,omitempty"`
	CollectionID      string    `json:"collection_id,omitempty"`
	CollectionVersion int       `json:"collection_version,omitempty"`
	Session           string    `json:"session_id"`
	Token             string    `json:"entry_token,omitempty"`
	Visitor           string    `json:"visitor_key"`
	Anonymous         string    `json:"anonymous_id,omitempty"`
	Account           int64     `json:"account"`
	Client            string    `json:"client_instance"`
	Owner             string    `json:"owner_id"`
	Share             string    `json:"share_id,omitempty"`
	Started           time.Time `json:"started_at"`
	LastActive        time.Time `json:"last_active_at"`
	Expires           time.Time `json:"expires_at"`
	Accessible        bool      `json:"content_accessible"`
	OriginalVisitor   string    `json:"original_visitor_key,omitempty"`
	Preview           bool      `json:"is_preview,omitempty"`
	Self              bool      `json:"is_self_visit,omitempty"`
	HandoffKey        string    `json:"-"`
	WebSource         bool      `json:"-"`
	ConsentVersion    string    `json:"-"`
}
type Event struct {
	// The accepted page view pins the collection context before navigation
	// replaces the session's latest entry. Client values are never trusted.
	CollectionID      string `json:"collection_id,omitempty"`
	CollectionVersion int    `json:"collection_version,omitempty"`

	// Attribution is overwritten by the server from the signed entry context.
	Attribution   string     `json:"attribution_status,omitempty"`
	SourceChannel string     `json:"source_channel,omitempty"`
	Schema        int        `json:"schema_version"`
	ID            string     `json:"event_id"`
	Type          string     `json:"event_type"`
	SDK           string     `json:"sdk_version,omitempty"`
	Session       string     `json:"session_id"`
	View          string     `json:"page_view_id,omitempty"`
	Segment       string     `json:"segment_id,omitempty"`
	Seq           int        `json:"seq,omitempty"`
	Route         string     `json:"route_key"`
	Previous      string     `json:"previous_page_view_id,omitempty"`
	Share         string     `json:"share_id,omitempty"`
	Content       string     `json:"content_id,omitempty"`
	Version       int        `json:"content_version,omitempty"`
	Target        string     `json:"target_content_id,omitempty"`
	Media         string     `json:"media_id,omitempty"`
	GalleryTotal  int        `json:"gallery_total,omitempty"` // Derived from the published body when accepting a gallery view.
	Player        string     `json:"player_instance_id,omitempty"`
	Ranges        [][2]int64 `json:"played_ranges,omitempty"`
	Occurred      time.Time  `json:"occurred_at"`
	Received      time.Time  `json:"received_at"`
	Monotonic     int64      `json:"client_monotonic_ms"`
	Delta         int64      `json:"visible_delta_ms,omitempty"`
	AppState      string     `json:"app_state"`
	PageState     string     `json:"page_state"`
	Action        string     `json:"action_key,omitempty"`
	Component     string     `json:"component_key,omitempty"`
	Scroll        float64    `json:"scroll_depth,omitempty"`
	Position      int64      `json:"current_time_ms,omitempty"`
	Duration      int64      `json:"video_duration_ms,omitempty"`
	Watch         int64      `json:"video_watch_ms,omitempty"`
	Unique        int64      `json:"unique_played_ms,omitempty"`
	Rate          float64    `json:"playback_rate,omitempty"`
	PlayState     string     `json:"play_state,omitempty"`
	Flags         []string   `json:"quality_flags"`
	BusinessID    string     `json:"business_record_id,omitempty"`
}
type Result struct {
	ID     string `json:"event_id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}
type Filter struct {
	WorkbenchCards                                   bool `json:"-"` // Internal projection hint, never part of cursor identity.
	WorkbenchPages                                   int  `json:"-"` // Batch output only. Keep it out of the normal cursor identity.
	ReadPage                                         bool `json:",omitempty"`
	ReadSummary                                      bool `json:",omitempty"`
	RecentOnly                                       bool `json:",omitempty"` // First page of my-visits only, followed by a full request at the same snapshot.
	ContentVersion                                   int
	Start, End, AsOf                                 time.Time
	Content, Identity, Intent, Search, ContentSearch string
	Route                                            string `json:",omitempty"`
	MaterialKind                                     string `json:",omitempty"` // Projection for the personal material stats endpoint.
	VisitorSearch, Owner, Sort, Direction, Cursor    string
	// Visitor 精确过滤（风控台「查看访问记录」跳转用）：只看该 visitor_key 的记录。
	// 仅匹配解析后的已识别键（u:<id>）或原始匿名键，不做模糊搜索。
	Visitor string
	// Channel filters the visit timeline by source: app_message, timeline,
	// code_link or direct. Other lists ignore it.
	Channel string
	// Group controls visit timeline grouping: session (legacy, one session +
	// one material), batch (same visitor within 30 minutes, across materials)
	// or day (same visitor and Beijing calendar day). Empty means session.
	Group string
	Limit int
	// CreatedWindow 把时间窗应用到"分享创建时间"而非访问时间。仅本人分享列表
	// 使用（近3天/7天/30天 chips）；访问详情路径必须清零它，窗口语义不变。
	CreatedWindow bool
	// TypeFilter/ProjectID 供内容工作台列表做服务端过滤（仿真稿⑦的
	// 分类Tab与"进行中的单子"卡）：type ∈ 图文/笔记/视频/文档由路由层映射。
	TypeFilter     string
	UnassignedOnly bool   `json:",omitempty"`
	TagID          string `json:",omitempty"`
	ProjectID      string
	Related        bool

	excludeToolAndTemplateSnapshots bool
}
type Snapshot struct {
	AsOf   time.Time `json:"as_of"`
	Metric string    `json:"metric_version"`
}
type List struct {
	ReadPage            bool              `json:"read_page,omitempty"`
	ReadSummary         bool              `json:"read_summary,omitempty"`
	SummaryPending      bool              `json:"summary_pending,omitempty"`
	ForwardingToday     []DailyForwarding `json:"forwarding_today,omitempty"`
	ForwardingCustomers int               `json:"forwarding_customers,omitempty"`

	ProjectOnlyCount           int    `json:"project_only_count,omitempty"`
	ViewCount                  int    `json:"view_count,omitempty"`
	CollectionVersions         []int  `json:"collection_versions,omitempty"`
	UnassignedOnly             bool   `json:"unassigned_only,omitempty"`
	TagID                      string `json:"tag_id,omitempty"`
	ProjectActivitiesTruncated bool   `json:"project_activities_truncated,omitempty"`
	EventsTruncated            bool   `json:"events_truncated,omitempty"`
	IntentTruncated            bool   `json:"intent_truncated,omitempty"`
	IntentWindowDays           int    `json:"intent_window_days,omitempty"`
	FirstCursor                string `json:"first_cursor,omitempty"`
	ProfileRevision            string `json:"profile_revision,omitempty"`
	OmittedPageCount           int    `json:"omitted_page_count,omitempty"`
	Items                      any    `json:"items"`
	Cursor                     string `json:"next_cursor,omitempty"`
	Identified                 int    `json:"identified_count"`
	Anonymous                  int    `json:"anonymous_count"`
	Snapshot
}
type IntentRule struct {
	Level   string    `json:"level"`
	Reasons []string  `json:"reasons"`
	Rule    string    `json:"rule_version"`
	Start   time.Time `json:"window_start"`
	End     time.Time `json:"window_end"`
}
type IntentOverride struct {
	Created time.Time `json:"created_at"`
	Level   string    `json:"level"`
	Reason  string    `json:"reason"`
	Actor   int64     `json:"actor"`
	Expires time.Time `json:"expires_at"`
}
type Intent struct {
	Metrics              IntentMetrics    `json:"metrics"`
	Thresholds           RuleParameters   `json:"thresholds"`
	Exclusions           []string         `json:"exclusions"`
	ParticipatingMetrics []string         `json:"participating_metrics"`
	Evidence             []IntentEvidence `json:"evidence"`
	EvidenceTruncated    bool             `json:"evidence_truncated,omitempty"`
	ScopeRequired        bool             `json:"scope_required,omitempty"`
	Timezone             string           `json:"timezone"`
	OverrideState        string           `json:"override_state"`
	sourceFingerprint    string
	overrideRevision     int64

	OriginalRule *IntentRule     `json:"original_rule,omitempty"`
	Override     *IntentOverride `json:"override,omitempty"`
	Level        string          `json:"level"`
	Reasons      []string        `json:"reasons"`
	Rule         string          `json:"rule_version"`
	Start        time.Time       `json:"window_start"`
	// CustomerShare is the fraction of window visible time spent on
	// customer-domain pages over customer+bside pages (neutral excluded from
	// the denominator so shared tooling does not dilute the signal). It gates
	// gray-zone lead conversion for visitors without a declared identity.
	CustomerShare float64   `json:"customer_share,omitempty"`
	End           time.Time `json:"window_end"`
	Calculated    time.Time `json:"calculated_at"`
	Note          string    `json:"manual_note,omitempty"`
}

// LatestVisit describes one counted page view inside the active query scope.
// Visible is that view's deduplicated, window-clipped duration, not a total
// across visits. A nil projection means no page view started in the window;
// a present projection with zero Visible is still a real counted visit.
type LatestVisit struct {
	ID      string    `json:"page_view_id"`
	Started time.Time `json:"started_at"`
	Visible int64     `json:"visible_ms"`
	Content string    `json:"content_id,omitempty"`
	Version int       `json:"content_version,omitempty"`
}
type Visitor struct {
	Key          string    `json:"visitor_key"`
	Nickname     string    `json:"nickname"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	State        string    `json:"identity_state"`
	IdentityType string    `json:"identity_type,omitempty"`
	CRMLabel     string    `json:"crm_label,omitempty"`
	Last         time.Time `json:"last_visit"`
	Views        int       `json:"page_views"`
	Shares       int       `json:"share_count"`
	// RecentViews/RecentShares tally the trailing 7 days regardless of the
	// list filter. They are nil when the filter window does not reach the
	// recent days, so the client can render "not covered" instead of a
	// misleading zero.
	RecentViews  *int         `json:"recent_page_views,omitempty"`
	RecentShares *int         `json:"recent_share_count,omitempty"`
	Visible      int64        `json:"visible_ms"`
	LatestVisit  *LatestVisit `json:"latest_visit,omitempty"`
	Sessions     int          `json:"session_count"`
	Intent       Intent       `json:"intent"`
}
type PageView struct {
	Attribution string     `json:"attribution_status,omitempty"`
	ID          string     `json:"page_view_id"`
	Route       string     `json:"route_key"`
	Title       string     `json:"title"`
	Content     string     `json:"content_id,omitempty"`
	Version     int        `json:"content_version,omitempty"`
	Previous    string     `json:"previous_page_view_id,omitempty"`
	Share       string     `json:"share_id,omitempty"`
	Started     time.Time  `json:"started_at"`
	Ended       *time.Time `json:"ended_at,omitempty"`
	Visible     int64      `json:"visible_ms"`
	Flags       []string   `json:"quality_flags"`
}
type Session struct {
	ID      string     `json:"session_id"`
	Started time.Time  `json:"started_at"`
	Last    time.Time  `json:"last_active_at"`
	Share   string     `json:"entry_share_id,omitempty"`
	Source  string     `json:"source"`
	Views   []PageView `json:"page_views"`
}

func within(t time.Time, f Filter) bool {
	return !t.Before(f.Start) && t.Before(f.End) && !t.After(f.AsOf)
}
func contentKey(id string, version int) string { return fmt.Sprintf("%s:%d", id, version) }
func (c Config) validateRoute(route string) error {
	if _, ok := c.Routes[route]; !ok || !c.Routes[route].Public {
		return fail(404, "页面不在采集范围")
	}
	return nil
}
func trim(s string, n int) bool { return strings.TrimSpace(s) != "" && len([]rune(s)) <= n }
