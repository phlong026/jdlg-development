package route

import (
	"context"
	"errors"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

// Management-side visitor→lead conversion: the only automated bridge from
// tracking intent to the customer-lead pipeline. Every conversion carries its
// evidence snapshot so a salesperson can audit why this visitor was surfaced.

const (
	trackingLeadSource       = "share_tracking"
	trackingMyLeadSource     = "share_tracking_my"
	trackingLeadEventType    = "share_intent_convert"
	trackingCustomerIdentity = "乡墅业主"
	trackingLeadEvidenceCap  = 20
	trackingLeadSummaryTopN  = 3
)

// This local lock avoids redundant work in one process. The model also locks
// the durable per-user consent row, which supplies cross-process serialization
// for consent, phone access, dedupe, lead write and evidence append.
var trackingLeadConversionLocks [64]sync.Mutex

func lockTrackingLeadConversion(userID int64) func() {
	lock := &trackingLeadConversionLocks[uint64(userID)%uint64(len(trackingLeadConversionLocks))]
	lock.Lock()
	return lock.Unlock
}

// B-side accounts distribute and consume tooling; they are channels, never
// house-building prospects. Fail closed on unknown identity values. The
// canonical list lives in the tracking package (tracking.BSideIdentities).

func trackingVisitorAccount(key string) (int64, bool) {
	if !strings.HasPrefix(key, "u:") {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(key, "u:"), 10, 64)
	// Canonical form only, mirroring tracking.visitorAccount: "u:01" must not
	// resolve to a different spelling of the same account.
	if err != nil || id <= 0 || key != "u:"+strconv.FormatInt(id, 10) {
		return 0, false
	}
	return id, true
}

// Identified owners become sales leads, B-side accounts become partner leads,
// while accounts without a selected identity enter a separate pending queue.
// Unknown identity values still fail closed.
func trackingLeadGate(state, identityType string) (string, *tracking.Error) {
	if state != "identified" {
		return "", &tracking.Error{Status: 422, Message: "匿名或已删除访客无法转化为线索，请先引导客户留资"}
	}
	identityType = strings.TrimSpace(identityType)
	switch {
	case identityType == "":
		return model.CustomerLeadTypeIdentityPending, nil
	case tracking.BSideIdentities[identityType]:
		return model.CustomerLeadTypePartner, nil
	case identityType == trackingCustomerIdentity:
		return model.CustomerLeadTypeSales, nil
	}
	return "", &tracking.Error{Status: 422, Message: "无法识别的访客身份：" + identityType}
}

// Placeholders leak no information and invite the salesperson to fill the
// real name during follow-up; an empty name beats a fabricated one.
func trackingLeadDisplayName(nickname string) string {
	nickname = strings.TrimSpace(nickname)
	if nickname == "" || nickname == "已识别账号" || strings.HasPrefix(nickname, "匿名访客") {
		return ""
	}
	return nickname
}

func trackingVisibleMinutes(visibleMS int64) int64 {
	if visibleMS <= 0 {
		return 0
	}
	minutes := visibleMS / 60000
	if minutes < 1 {
		return 1
	}
	return minutes
}

// buildTrackingLeadSummary renders the human-readable demand digest stored on
// the lead row. It must stay factual: metrics and content titles only.
func buildTrackingLeadSummary(v tracking.Visitor, contents []tracking.VisitorContent, source string) string {
	var b strings.Builder
	if source == trackingMyLeadSource {
		b.WriteString("筛选范围内到访 ")
	} else {
		b.WriteString("近30天到访 ")
	}
	b.WriteString(strconv.Itoa(v.Sessions))
	b.WriteString(" 次，累计浏览 ")
	b.WriteString(strconv.Itoa(v.Views))
	b.WriteString(" 个页面、可见时长约 ")
	b.WriteString(strconv.FormatInt(trackingVisibleMinutes(v.Visible), 10))
	b.WriteString(" 分钟")
	if len(contents) > 0 {
		b.WriteString("，重点查看《")
		b.WriteString(contents[0].Title)
		b.WriteString("》")
		if len(contents) > 1 {
			b.WriteString("等 ")
			b.WriteString(strconv.Itoa(len(contents)))
			b.WriteString(" 份素材")
		}
	} else {
		b.WriteString("，暂无素材浏览记录")
	}
	b.WriteString("；分享追踪判定意向：")
	b.WriteString(strings.TrimSpace(v.Intent.Level))
	if len(v.Intent.Reasons) > 0 && strings.TrimSpace(v.Intent.Reasons[0]) != "" {
		b.WriteString("（")
		b.WriteString(strings.TrimSpace(v.Intent.Reasons[0]))
		b.WriteString("）")
	}
	return b.String()
}

// buildTrackingLeadEvidence snapshots the conversion decision. The evidence
// travels with the lead event so deleting the visitor later keeps the lead's
// contact fields while removing this derived behavioural copy.
func buildTrackingLeadEvidence(v tracking.Visitor, contents []tracking.VisitorContent, actor int64, now time.Time) map[string]interface{} {
	evidence := make([]map[string]interface{}, 0, len(v.Intent.Evidence))
	for i, e := range v.Intent.Evidence {
		if i >= trackingLeadEvidenceCap {
			break
		}
		evidence = append(evidence, map[string]interface{}{
			"kind": e.Kind, "record_id": e.ID, "session_id": e.Session,
			"action": e.Action, "occurred_at": e.At.Format(time.RFC3339),
			"content_id": e.Content,
		})
	}
	top := make([]map[string]interface{}, 0, len(contents))
	for _, c := range contents {
		top = append(top, map[string]interface{}{
			"title": c.Title, "type": c.Type,
			"page_views": c.PageViews, "visible_ms": c.VisibleMS,
		})
	}
	return map[string]interface{}{
		"visitor_key":     v.Key,
		"intent_level":    strings.TrimSpace(v.Intent.Level),
		"intent_reasons":  v.Intent.Reasons,
		"intent_evidence": evidence,
		"metrics": map[string]interface{}{
			"sessions": v.Sessions, "page_views": v.Views, "visible_ms": v.Visible,
		},
		"top_contents": top,
		"converted_by": actor,
		"converted_at": now.Format(time.RFC3339),
	}
}

func registerTrackingLeadRoutes(group *gin.RouterGroup, svc *tracking.Service, leads *model.CustomerServiceModel, users *model.UserModel) {
	identities := model.NewUserIdentityModel(users.DB)
	startTrackingLeadAutomation(svc, leads, identities, users)
	group.POST("/visitors/:id/lead", func(c *gin.Context) {
		scope := c.MustGet("tracking.scope").(tracking.Scope)
		if !scope.CRM {
			trackingResponse(c, nil, &tracking.Error{Status: 403, Message: "无客户跟进权限"})
			return
		}
		// CRM 开启后线索只是一条"投递记录"：由 crm_sources 的 outbox 送进 CRM，
		// 线索工作台对它保持只读，销售的跟进统一在 CRM 客户档案里做。
		if leads == nil || leads.DB == nil {
			trackingResponse(c, nil, &tracking.Error{Status: 503, Message: "客服线索服务不可用"})
			return
		}
		outcome, err := convertVisitorToLead(c.Request.Context(), svc, leads, identities, scope, c.Param("id"), trackingLeadSource)
		trackingResponse(c, gin.H{"lead_id": outcome.LeadID, "existed": outcome.Existed, "lead_type": outcome.LeadType, "intent_level": outcome.IntentLevel, "demand_summary": outcome.DemandSummary, "crm": crmEnabled()}, err)
	})
}

// Reuse only the detail window. Ownership is always resolved by the current
// session; the UI cannot supply an owner, visitor override or page cursor.
func myTrackingLeadFilter(c *gin.Context, visitor string) (tracking.Filter, error) {
	q, err := trackingFilter(c)
	if err != nil {
		return tracking.Filter{}, err
	}
	return tracking.Filter{
		Visitor: strings.TrimSpace(visitor), Limit: 100, Channel: q.Channel,
		Start: q.Start, End: q.End, AsOf: q.AsOf, Content: q.Content, Route: q.Route, ContentVersion: q.ContentVersion,
	}, nil
}

// registerTrackingMyLeadRoute exposes conversion for customers reachable in the
// actor's workbench scope (since 2026-12-08 that is the content scope, matching
// the relationship verifier). It intentionally does not reuse the management
// visitor query.
func registerTrackingMyLeadRoute(pub *gin.RouterGroup, svc *tracking.Service, leads *model.CustomerServiceModel, users *model.UserModel, codes *model.CodeSessionRedisModel) {
	if os.Getenv("TRACKING_MY_CUSTOMER_VIEW_ENABLED") != "true" {
		return
	}
	visitors := pub.Group("/my-visitors", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
	identities := model.NewUserIdentityModel(users.DB)
	visitors.POST("/lead", func(c *gin.Context) {
		if leads == nil || leads.DB == nil {
			trackingResponse(c, nil, &tracking.Error{Status: 503, Message: "客服线索服务不可用"})
			return
		}
		var in struct {
			Visitor string `json:"visitor"`
		}
		if !trackingBind(c, &in) {
			return
		}
		current := c.MustGet("tracking.my.scope").(tracking.Scope)
		// 2026-12-08 用户拍板：转线索与展示同口径——我的内容的客户（含同事
		// 分享、直接打开）都可转；业务联系授权门禁照旧由服务端状态决定。
		filter, err := myTrackingLeadFilter(c, in.Visitor)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		detail, err := svc.MyVisitorEntries(c.Request.Context(), current, current.Actor, filter)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		outcome, err := convertVisitorSnapshotToLead(leads, identities, current.Actor, detail.Visitor, myVisitorLeadContents(detail.Items), trackingMyLeadSource, true)
		trackingResponse(c, myTrackingLeadResponse(outcome), err)
	})
}

func myTrackingLeadResponse(outcome trackingLeadOutcome) gin.H {
	leadID := outcome.LeadID
	if outcome.Existed {
		// An existing lead may have been created by another designer or channel.
		// Keep the idempotency signal, but never disclose that management-domain ID.
		leadID = 0
	}
	return gin.H{"lead_id": leadID, "existed": outcome.Existed, "converted": true, "lead_type": outcome.LeadType}
}

type trackingLeadOutcome struct {
	LeadID        int64
	Existed       bool
	LeadType      string
	IntentLevel   string
	DemandSummary string
}

type trackingLeadAtomicStore interface {
	ConvertTrackingLead(input *model.CustomerLeadCreateInput, event *model.CustomerServiceEventCreateInput, idempotent bool) (model.TrackingLeadConversionResult, error)
}

// convertVisitorToLead runs the shared gate → dedupe → convert pipeline for
// the manual management endpoint and the off-by-default auto converter. All
// decisions (identity gate, evidence snapshot, phone lookup) happen here so
// the two entry points can never drift apart.
func convertVisitorToLead(ctx context.Context, svc *tracking.Service, leads *model.CustomerServiceModel, identities *model.UserIdentityModel, scope tracking.Scope, key, source string) (trackingLeadOutcome, error) {
	list, e := svc.Visitors(ctx, scope, tracking.Filter{Visitor: key})
	if e != nil {
		return trackingLeadOutcome{}, e
	}
	items, _ := list.Items.([]tracking.Visitor)
	if len(items) == 0 {
		return trackingLeadOutcome{}, &tracking.Error{Status: 404, Message: "访客不存在或无权访问"}
	}
	visitor := items[0]
	// Content taste is enriching context, never a blocker: on failure the
	// snapshot simply carries no top contents and the summary says so.
	contents := []tracking.VisitorContent{}
	if cl, err := svc.VisitorContents(ctx, scope, key, tracking.Filter{Limit: trackingLeadSummaryTopN}); err != nil {
		log.Printf("[Tracking] lead conversion contents failed visitor=%s: %v", key, err)
	} else if cs, ok := cl.Items.([]tracking.VisitorContent); ok {
		contents = cs
	}
	return convertVisitorSnapshotToLead(leads, identities, scope.Actor, visitor, contents, source, false)
}

func convertVisitorSnapshotToLead(leads trackingLeadAtomicStore, _ *model.UserIdentityModel, actor int64, visitor tracking.Visitor, contents []tracking.VisitorContent, source string, idempotent bool) (trackingLeadOutcome, error) {
	userID, ok := trackingVisitorAccount(visitor.Key)
	if !ok {
		return trackingLeadOutcome{}, &tracking.Error{Status: 422, Message: "匿名访客无法转化为线索，请先引导客户留资"}
	}
	_, e := trackingLeadGate(visitor.State, visitor.IdentityType)
	if e != nil {
		return trackingLeadOutcome{}, e
	}
	if leads == nil {
		return trackingLeadOutcome{}, &tracking.Error{Status: 503, Message: "业务联系授权服务不可用"}
	}
	unlock := lockTrackingLeadConversion(userID)
	defer unlock()
	summary := buildTrackingLeadSummary(visitor, contents, source)
	intentLevel := strings.TrimSpace(visitor.Intent.Level)
	event := &model.CustomerServiceEventCreateInput{
		UserID:        userID,
		EventType:     trackingLeadEventType,
		Source:        source,
		IntentLevel:   intentLevel,
		DemandSummary: summary,
		Payload:       buildTrackingLeadEvidence(visitor, contents, actor, time.Now()),
	}
	result, err := leads.ConvertTrackingLead(&model.CustomerLeadCreateInput{
		UserID:        userID,
		Name:          trackingLeadDisplayName(visitor.Nickname),
		Source:        source,
		IntentLevel:   intentLevel,
		Status:        model.CustomerLeadStatusNew,
		DemandSummary: summary,
	}, event, idempotent)
	if err != nil {
		if errors.Is(err, model.ErrBusinessContactConsentRequired) {
			return trackingLeadOutcome{}, &tracking.Error{Status: 422, Message: "客户尚未同意使用账号手机号进行业务联系"}
		}
		if errors.Is(err, model.ErrBusinessContactPhoneUnavailable) {
			return trackingLeadOutcome{}, &tracking.Error{Status: 422, Message: "客户账号尚未绑定可用于业务联系的手机号"}
		}
		log.Printf("[Tracking] atomic lead conversion visitor=%s failed: %v", visitor.Key, err)
		return trackingLeadOutcome{}, &tracking.Error{Status: 500, Message: "创建线索失败，请稍后重试"}
	}
	return trackingLeadOutcome{LeadID: result.LeadID, Existed: result.Existed, LeadType: result.LeadType, IntentLevel: intentLevel, DemandSummary: summary}, nil
}

func myVisitorLeadContents(entries []tracking.MyVisitEntry) []tracking.VisitorContent {
	byKey := make(map[string]tracking.VisitorContent)
	for _, entry := range entries {
		key := entry.Route + "\x00" + entry.Content + ":" + strconv.Itoa(entry.Version)
		content := byKey[key]
		content.ID, content.Version, content.Route = entry.Content, entry.Version, entry.Route
		if strings.TrimSpace(entry.Title) != "" {
			content.Title = strings.TrimSpace(entry.Title)
		}
		content.PageViews++
		content.VisibleMS += entry.Visible
		if entry.Occurred.After(content.LastVisit) {
			content.LastVisit = entry.Occurred
		}
		byKey[key] = content
	}
	contents := make([]tracking.VisitorContent, 0, len(byKey))
	for _, content := range byKey {
		contents = append(contents, content)
	}
	sort.Slice(contents, func(i, j int) bool {
		if contents[i].PageViews != contents[j].PageViews {
			return contents[i].PageViews > contents[j].PageViews
		}
		if contents[i].VisibleMS != contents[j].VisibleMS {
			return contents[i].VisibleMS > contents[j].VisibleMS
		}
		return contents[i].Route+contents[i].ID < contents[j].Route+contents[j].ID
	})
	if len(contents) > trackingLeadSummaryTopN {
		contents = contents[:trackingLeadSummaryTopN]
	}
	return contents
}
