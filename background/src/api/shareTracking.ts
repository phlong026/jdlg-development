import { captureTrackingAccessBoundary, notifyTrackingAccessDenied } from '../pages/shareTracking/access';
import { request } from '../utils/request';
import { API_BASE_URL } from '../config/api';
import { expireSession } from '../utils/session';

export const TRACKING_API = '/api/v1/management/tracking';
export type Intent = 'high' | 'medium' | 'low' | 'unknown';
export interface Snapshot { as_of: string; metric_version: string; }
export interface Page<T> extends Snapshot { profile_revision?: string; omitted_page_count?: number; items: T[]; first_cursor?: string; next_cursor?: string; identified_count: number; anonymous_count: number; }
export interface IntentRuleParameters { window_days: number; medium_sessions: number; medium_favorites: number; high_business_results: number; daily_session_cap: number; daily_action_cap: number; }
export interface IntentRuleConfiguration extends IntentRuleParameters { rule_version: string; revision: number; owner_id: string; effective_at: string; actor: number | string; reason: string; timezone: string; participating_metrics: string[]; exclusions: string[]; }
export interface IntentRecomputeResult { rule_version: string; evaluated_count: number; changed_count: number; as_of: string; }
export interface IntentRulesResult { current: IntentRuleConfiguration; history: IntentRuleConfiguration[]; recomputed?: IntentRecomputeResult; }
export interface IntentRuleInput extends IntentRuleParameters { expected_rule_version: string; reason: string; }
export interface IntentRecordEvidence { kind: 'page_view' | 'business'; record_id: string; session_id?: string; page_view_id?: string; action?: string; occurred_at: string; content_id?: string; content_version?: number; }
export interface IntentEvidence { metrics?: { sessions: number; favorites: number; business_results: number }; thresholds?: IntentRuleParameters; exclusions?: string[]; participating_metrics?: string[]; timezone?: string; override_state?: 'none' | 'active' | 'expired'; scope_required?: boolean; evidence?: IntentRecordEvidence[]; evidence_truncated?: boolean; level: Intent; reasons: string[]; rule_version: string; window_start: string; window_end: string; calculated_at?: string; manual_note?: string; /** 意向窗口内客户域浏览时长占比（0~1，客户+B端为分母，中性页不计）；灰区转化门控依据 */ customer_share?: number; original_rule?: IntentEvidence; override?: { level: Intent; reason: string; actor?: number | string; created_at?: string; expires_at: string }; }
export interface CRMTarget { target_kind: 'customer'; customer_id: string; business_number: string; owner_id: string; }
export interface LatestVisit { page_view_id: string; started_at: string; visible_ms: number; content_id?: string; content_version?: number; }
export interface Visitor { latest_visit?: LatestVisit; visitor_key: string; nickname?: string; avatar_url?: string; identity_state: 'identified' | 'anonymous' | 'deleted'; /** 账号自选身份（乡墅业主/设计师/施工队/建材商/机构用户），空=尚未确认；用于精准客户门控展示 */ identity_type?: string; crm_label?: string; last_visit: string; page_views: number; /** 当前筛选范围内主动发起转发的次数（不含后台生成的码/链接；微信不回传是否送达） */ share_count: number; /** 近7天浏览/转发小计；缺失表示筛选范围未覆盖近7天，显示“—”而非 0 */ recent_page_views?: number; recent_share_count?: number; visible_ms: number; session_count: number; intent: IntentEvidence; /** 风控联动：已识别访客的风险标签（同设备多账号/近期换绑/任务失败异常/支付异常） */ risk_tags?: string[]; }
/** 客户查看时间线的一张卡：同一会话内对同一素材的浏览合并为一次访问 */
type SourceVisitor = Pick<Visitor, 'visitor_key' | 'nickname' | 'identity_state'>;
export interface VisitSource {
    kind: 'share' | 'code_link' | 'direct' | 'unknown';
    channel?: string;
    reason?: string;
    /** 当前权限内已核实的入口分享人。 */
    sharer?: SourceVisitor;
    /** 仅在能够识别为转发时返回。 */
    forwarder?: SourceVisitor;
}
/** 视频：去重完成度（封顶100%）与完整重播遍数；文章：最深滚动位置；无数据时整体省略 */
export interface VisitProgress { kind: 'video' | 'article'; percent: number; plays?: number; }
export interface VisitMaterial { content: { content_id: string; content_version: number; title: string; type: string; status: string; cover?: Asset; route_key?: string; content_accessible: boolean }; started_at: string; ended_at: string; visible_ms: number; page_views: number; progress?: VisitProgress; engaged: boolean; }
export interface Visit { visit_id: string; started_at: string; /** 30 分钟批次/按天卡片的最后活动时间；旧会话卡片省略 */ ended_at?: string; visible_ms: number; visitor: Visitor; content: { content_id: string; content_version: number; title: string; type: string; status: string; cover?: Asset; route_key?: string; content_accessible: boolean }; /** 批次内的全部素材；旧会话卡片省略，按单素材回退 */ materials?: VisitMaterial[]; source: VisitSource; progress?: VisitProgress; /** 进度事件读取超限后显式省略，与真实无进度数据区分 */ progress_omitted?: boolean; /** 此人在筛选范围内看这些素材的总次数 */ content_page_views: number; /** 批次内不同会话数；旧会话卡片省略 */ visit_count?: number; /** 看得认真：本次≥60秒、本素材累计≥3次或视频≥80% */ engaged: boolean; /** batch=30分钟合并，day=按天汇总，旧会话卡片省略 */ group?: 'batch' | 'day'; /** 按天卡片的北京时间日期 */ date?: string; }
export interface Asset { media_id: string; kind: 'image' | 'video'; url: string; width: number; height: number; mime: string; title?: string; }
export interface ArticleStyle { align?: 'left' | 'center' | 'right'; font_size?: 'small' | 'normal' | 'large'; spacing_before?: number; spacing_after?: number; border?: 'none' | 'left' | 'box'; }
export interface ArticleBlock { kind: 'paragraph' | 'heading' | 'image' | 'video' | 'list' | 'quote'; text?: string; level?: 2 | 3; items?: string[]; ordered?: boolean; media_id?: string; caption?: string; style?: ArticleStyle; }
export interface ArticleDocument { schema: 1; presentation?: 'article' | 'gallery' | 'video'; video_layout?: 'channels' | 'douyin'; share_copy?: string; moments_copy?: string; draft_only?: boolean; layout_html?: string; blocks: ArticleBlock[]; }
export interface VisitorContent { latest_visit?: LatestVisit; content_id: string; content_version: number; title: string; type: string; status: string; cover?: Asset; page_views: number; visible_ms: number; /** 筛选范围内视频去重观看毫秒数与媒体总时长；进度按 min(100, 去重/时长) 封顶计算 */ video_unique_ms?: number; video_duration_ms?: number; last_visit: string; route_key?: string; content_accessible: boolean; }
/** 访客发起的一次转发：素材、渠道与它带回来的下游流量（自访/预览/测试不计） */
export interface VisitorShare { share_id: string; occurred_at: string; route_key?: string; content_id?: string; content_version?: number; title: string; type?: string; status?: string; /** app_message=聊天私发，timeline=朋友圈；为目标渠道，非送达凭证 */ channel?: string; brought_visitors: number; brought_views: number; }
export interface Content { identified_count?: number; anonymous_count?: number;  read_only?: boolean; route_key?: string; version_mode?: string; content_id: string; version: number; revision: number; title: string; type: string; presentation?: 'article' | 'gallery' | 'video'; status: 'draft' | 'published' | 'revoked'; cover?: Asset; media: Asset[]; body: string; body_format?: 'plain' | 'rich_text' | 'article_v2'; source_url?: string; source_note?: string; rights: 'own' | 'authorized'; owner_id?: string; page_views: number; /** 筛选范围内被客户主动转发的次数（不含后台生成的码/链接） */ share_count?: number; visible_ms: number; last_visit?: string; published_at?: string; }
export interface PageView { page_view_id: string; route_key: string; title?: string; content_id?: string; content_version?: number; previous_page_view_id?: string; share_id?: string; started_at: string; ended_at?: string; visible_ms: number; quality_flags: string[]; }
export interface Session { session_id: string; started_at: string; last_active_at: string; entry_share_id?: string; source: string; page_views: PageView[]; }
export interface VisitorSessions extends Page<Session> { contact_status?: 'ready' | 'not_ready'; }
/** 渠道视角：历史线索数只表示下游账号曾产生过线索，不表示本渠道新增或成交。 */
export interface ChannelSummary { visitor_key: string; nickname?: string; identity_type?: string; share_count: number; brought_visitors: number; brought_identified: number; brought_high: number; converted_leads: number | null; lead_history_available?: boolean; }
export interface TrackingEvent { event_id: string; event_type: string; occurred_at: string; received_at: string; content_version?: number; target_content_id?: string; visible_delta_ms?: number; scroll_depth?: number; current_time_ms?: number; video_watch_ms?: number; unique_played_ms?: number; video_duration_ms?: number; quality_flags: string[]; }
export interface Context { can_view: boolean; can_manage: boolean; can_crm?: boolean; can_rules?: boolean; can_delete?: boolean; owners: { id: string; name: string }[]; share_methods?: string[]; mp_sync?: boolean; }
export interface MPSyncCounts { fetched: number; created: number; updated: number; unchanged: number; skipped: number; conflicts: number; failed: number; images_imported: number; image_failures: number; }
export interface MPSyncProblem { ref: string; reason: string; }
export interface MPSyncRun { started_at: string; finished_at: string; counts: MPSyncCounts; problems: MPSyncProblem[]; }
export interface MPSyncLastRun extends MPSyncRun { ok: boolean; error?: string; wechat_errcode?: number; }
export interface MPSyncInfo { enabled: boolean; problems?: string[]; owner_id?: string; rights?: 'own' | 'authorized'; max_articles?: number; import_images?: boolean; interval_minutes?: number; publishes?: boolean; last_run?: MPSyncLastRun; }
export interface DraftInput { title: string; body: string; body_format?: 'plain' | 'rich_text' | 'article_v2'; source_url: string; source_note: string; rights: 'own' | 'authorized'; owner_id: string; cover_media_id: string; media_ids: string[]; expected_revision?: number; }
export interface ShareMethods { message?: string; miniprogram_code_url?: string; url_link?: string; expires_at?: string; }
export interface PublishResult { content: Content; share_methods: ShareMethods; }
export async function trackingRequest<T>(resource: string, options: { signal?: AbortSignal; params?: Record<string, unknown>; method?: string; body?: unknown; timeoutMs?: number } = {}): Promise<T> {
    const started = captureTrackingAccessBoundary();
    const controller = new AbortController(); let timedOut = false;
    const abort = () => controller.abort();
    if (options.signal?.aborted) controller.abort();
    options.signal?.addEventListener('abort', abort, { once: true });
    const timeout = setTimeout(() => { timedOut = true; controller.abort(); }, options.timeoutMs ?? 20000);
    try {
        const result = await request<T>(TRACKING_API + resource, { method: options.method || 'GET', cache: 'no-store', signal: controller.signal, shouldExpireSession: () => started === captureTrackingAccessBoundary() && !controller.signal.aborted, params: options.params, headers: { 'X-Tracking-Request': '1' }, body: options.body === undefined ? undefined : JSON.stringify(options.body) });
        if (result.data === undefined || result.data === null) throw new Error('服务未返回有效数据，请重试');
        return result.data;
    } catch (error) {
        if (resource !== '/context') notifyTrackingAccessDenied(error, started, options.signal);
        if (timedOut) throw new Error(options.method && options.method !== 'GET' ? '请求超时，操作结果尚未确认。请保留草稿并核对状态后重试' : '读取超时，请重试');
        throw error;
    } finally { clearTimeout(timeout); options.signal?.removeEventListener('abort', abort); }
}
export const tracking = {
    intentRules: (owner: string, signal?: AbortSignal) => trackingRequest<IntentRulesResult>('/intent-rules', { params: { owner }, signal }),
    saveIntentRules: (body: IntentRuleInput, owner: string) => trackingRequest<IntentRulesResult>('/intent-rules', { method: 'POST', body, params: { owner } }),
    recomputeIntent: (body: { request_id: string; reason: string; rule_version: string }, owner: string) => trackingRequest<IntentRecomputeResult>('/intent-rules/recompute', { method: 'POST', body, params: { owner } }),
    linkCRM: (body: { visitor_key: string; customer_id: string; business_number: string; basis: string }, owner: string) => trackingRequest<{ linked: boolean }>('/identity-links', { method: 'POST', body, params: { owner } }),
    unlinkCRM: (visitor: string, owner: string) => trackingRequest<{ unlinked: boolean }>(`/identity-links/${encodeURIComponent(visitor)}`, { method: 'DELETE', params: { owner } }),
    overrideIntent: (body: { visitor_key: string; level: Intent; reason: string; expires_at: string }, owner: string) => trackingRequest<{ updated: boolean }>('/intent-overrides', { method: 'POST', body, params: { owner } }),
    deleteVisitor: (body: { visitor_key: string; reason: string }) => trackingRequest<{ status: string }>('/deletions', { method: 'POST', body }),
    /** 访客意向→销售线索转化：仅乡墅业主放行；已有未关闭线索时追加证据不重复建（existed=true） */
    convertLead: (visitor: string) => trackingRequest<{ lead_id: number; existed: boolean; lead_type?: 'sales' | 'partner' | 'identity_pending'; intent_level: Intent | ''; demand_summary: string; crm?: boolean }>(`/visitors/${encodeURIComponent(visitor)}/lead`, { method: 'POST' }),
    crmTarget: (visitor: string, owner?: string, signal?: AbortSignal) => trackingRequest<CRMTarget>(`/visitors/${encodeURIComponent(visitor)}/crm-target`, { params: owner ? { owner } : {}, signal }),
    context: (signal?: AbortSignal) => trackingRequest<Context>('/context', { signal }),
    mpSyncInfo: (signal?: AbortSignal) => trackingRequest<MPSyncInfo>('/mp-sync', { signal }),
    mpSyncRun: () => trackingRequest<MPSyncRun>('/mp-sync', { method: 'POST', timeoutMs: 330000 }),
    visitors: (params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<Visitor>>('/visitors', { params, signal }),
    visits: (params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<Visit>>('/visits', { params, signal }),
    contents: (params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<Content>>('/contents', { params, signal }),
    content: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Content & Snapshot>(`/contents/${encodeURIComponent(id)}`, { params, signal }),
    contentVisitors: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<Visitor>>(`/contents/${encodeURIComponent(id)}/visitors`, { params, signal }),
    visitorContents: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<VisitorContent>>(`/visitors/${encodeURIComponent(id)}/contents`, { params, signal }),
    sessions: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<VisitorSessions>(`/visitors/${encodeURIComponent(id)}/sessions`, { params, signal }),
    visitorShares: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<VisitorShare>>(`/visitors/${encodeURIComponent(id)}/shares`, { params, signal }),
    channels: (params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<ChannelSummary>>('/channels', { params, signal }),
    events: (id: string, params: Record<string, unknown>, signal?: AbortSignal) => trackingRequest<Page<TrackingEvent>>(`/page-views/${encodeURIComponent(id)}/events`, { params, signal }),
    media: (signal?: AbortSignal, cursor?: string) => trackingRequest<Page<Asset>>('/media', { signal, params: { cursor, limit: 20 } }),
    upload: async (file: File, rights: 'own' | 'authorized', owner: string): Promise<Asset> => {
        const started = captureTrackingAccessBoundary();
        const body = new FormData(); body.append('file', file); body.append('rights', rights); body.append('owner_id', owner);
        const signal = AbortSignal.timeout(120000);
        const response = await fetch(API_BASE_URL + TRACKING_API + '/media', { method: 'POST', cache: 'no-store', credentials: 'include', headers: { 'X-Tracking-Request': '1' }, body, signal });
        if (response.status === 401 && started === captureTrackingAccessBoundary() && !signal.aborted) expireSession();
        const result = await response.json().catch(() => null);
        if (!response.ok || !result || ![0, 200].includes(result.code) || !result.data) {
            const error = Object.assign(new Error(result?.msg || result?.message || `上传失败（HTTP ${response.status}）`), { status: response.status });
            notifyTrackingAccessDenied(error, started, signal);
            throw error;
        }
        return result.data;
    },
    save: (body: DraftInput, id?: string) => trackingRequest<Content>(id ? `/contents/${encodeURIComponent(id)}` : '/contents', { method: id ? 'PATCH' : 'POST', body }),
    preview: (id: string, revision: number) => trackingRequest<{ content: Content; preview_token: string }>(`/contents/${encodeURIComponent(id)}/preview`, { method: 'POST', body: { expected_revision: revision } }),
    publish: (id: string, revision: number, previewToken: string, key: string) => trackingRequest<PublishResult>(`/contents/${encodeURIComponent(id)}/publish`, { method: 'POST', body: { expected_revision: revision, preview_token: previewToken, idempotency_key: key } }),
    revoke: (id: string, revision: number, reason: string, key: string) => trackingRequest<Content>(`/contents/${encodeURIComponent(id)}/revoke`, { method: 'POST', body: { expected_revision: revision, reason, idempotency_key: key } }),
};
