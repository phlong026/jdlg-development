import { formatUserName } from '../utils/displayName';
import type { CallbackOutcome, ConsultationCallbackReveal, ConsultationAttachment, ConsultationEvent, ConsultationMessage, ConsultationMutation, ConsultationOverview, ConsultationRequest } from '../api/consultationRequests';

export interface ConsultationQueue {
    key: string;
    label: string;
    status: string;
    kind?: string;
    hint: string;
}

export const consultationQueues: ConsultationQueue[] = [
    { key: 'pending', label: '待分配', status: 'pending', hint: '尚未明确接待负责人' },
    { key: 'all', label: '全部', status: 'all', hint: '所有可见咨询' },
    { key: 'accepted', label: '待首答', status: 'awaiting_first', hint: '已接单，首条公开回复尚未发出' },
    { key: 'processing', label: '处理中', status: 'processing', hint: '工作人员正在处理' },
    { key: 'awaiting_customer', label: '待补充', status: 'awaiting_customer', hint: '等待客户补充或确认' },
    { key: 'callback_unassigned', label: '回电待补派', status: 'callback_unassigned', hint: '回电坐席尚未指派或已失效，请保留原预约时间补派' },
    { key: 'callback', label: '回电', status: 'callback', hint: '已安排或正在处理的回电任务' },
    { key: 'overdue', label: '已逾期', status: 'overdue', hint: '超过 48 小时仍未完成接待' },
    { key: 'support', label: '支持队列', status: 'support_queue', hint: '账号、订单、任务与下载等售后支持' },
    { key: 'resolved', label: '已给结果', status: 'resolved', hint: '处理结果已提交' },
    { key: 'cancelled', label: '已取消', status: 'cancelled', hint: '客户主动取消' },
    { key: 'manual_review', label: '待人工核对', status: 'manual_review', hint: '路由信息冲突，需要人工判断' },
];

export const consultationQueueGroups = (mobile: boolean) => {
    const keys = mobile ? ['all', 'pending', 'accepted']
        : ['all', 'pending', 'accepted', 'processing', 'awaiting_customer', 'callback', 'overdue'];
    return {
        primary: keys.map(key => consultationQueues.find(item => item.key === key)!),
        more: consultationQueues.filter(item => !keys.includes(item.key)),
    };
};

export type ConsultationPane = 'conversation' | 'internal' | 'callback' | 'handoff' | 'profile';

export const consultationPane = (pane: ConsultationPane, canServe: boolean, mobile: boolean) =>
    (pane === 'handoff' && !canServe) || (pane === 'internal' && !mobile) ? 'conversation' : pane;

export const consultationContactLabel = (item: Pick<ConsultationRequest, 'contact_method' | 'contact_revoked_at'>) => {
    if (item.contact_revoked_at) return '回电授权已撤回';
    if (item.contact_method === 'online') return '仅在线';
    if (item.contact_method === 'account_phone') return '账号绑定号码回电';
    if (item.contact_method === 'provided_phone') return '本次填写号码回电';
    return '联系偏好待核对';
};

export const latestConsultationReply = (messages: ConsultationMessage[] = []) =>
    splitConsultationMessages(messages).public.reverse().find(message => message.sender_type === 'staff');

export const consultationStatusLabels: Record<string, string> = {
    pending: '待分配', accepted: '已接单', awaiting_first: '待首答', processing: '处理中', awaiting_customer: '待客户补充',
    resolved: '已解决', cancelled: '已取消', manual_review: '待人工核对',
};

// 与管理端 awaiting_first 队列条件一致。转交会把状态改回 accepted，首答时间仍保留。
export const awaitingFirstConsultationReply = (item: Pick<ConsultationRequest, 'status' | 'owner_id' | 'first_response_at'>) =>
    (item.owner_id ?? 0) > 0 && !item.first_response_at && ['accepted', 'processing'].includes(item.status);

export const hasRestrictedConsultation = (item: ConsultationRequest, actor?: number) =>
    !!item.owner_id && item.owner_id !== actor;

export const consultationBadge = (item: ConsultationRequest, restricted = false) => {
    if (item.callback_needs_seat) return { key: 'unassigned', label: '回电待补派' };
    if (restricted) return { key: 'restricted', label: '他人接待' };
    if (item.status === 'resolved') return { key: item.status, label: item.resolution_confirmed_at ? '客户已确认解决' : '结果待确认' };
    const key = awaitingFirstConsultationReply(item) ? 'awaiting_first' : item.status;
    return { key, label: consultationStatusLabels[key] || '待人工核对' };
};

export const consultationKindLabels: Record<string, string> = {
    design_consultation: '设计咨询', support: '售后支持',
};

export const consultationSourceLabels: Record<string, string> = {
    home_mascot: '首页顾问', home_contact: '首页联系客服', my_service: '我的服务',
    ai_result: 'AI 结果页', designer_home: '设计师主页', designer_list: '设计师名录',
    content_reader: '内容阅读', share_note: '分享笔记', template_budget: '模板预算',
    aicost: 'AI 造价', renovation_budget: '装修报价', generated_details: '生成详情',
    topup: '充值与到账', order: '订单', orders: '订单列表', withdrawal: '提现',
    certification: '认证', project: '项目资料', task: '任务', download: '下载',
    report: '报告交付', account: '账号', privacy: '隐私与授权',
};

export const callbackStatusLabels: Record<string, string> = {
    none: '未安排', scheduled: '待回电', in_progress: '回电处理中', completed: '回电已完成',
    no_answer: '未接通', invalid_number: '号码无效', cancelled: '回电已取消',
};

export const callbackOutcomeLabels: Record<string, string> = {
    connected: '已接通并完成说明', no_answer: '未接通', invalid_number: '号码无效或不可用', cancelled: '客户已取消',
};

export const consultationEventLabels: Record<string, string> = {
    submitted: '提交咨询', followup: '补充说明', claimed: '接单',
    public_reply: '公开回复', internal_note: '保存内部记录',
    organization_confirmed: '平台确认受理机构',
    transferred: '咨询转交', received_transfer: '接收转交', resolved: '提交处理结果',
    resolution_confirmed: '确认已解决', reopened: '重新打开咨询', cancelled: '取消咨询',
    contact_revoked: '撤回联系授权', callback_scheduled: '安排回电',
    return_platform: '设计师交回平台', suggest: '设计师提交内部建议', callback_assigned: '补派回电坐席',
    callback_access_denied: '取号未获授权', binding_changed: '换绑撤回原号码', callback_number_revealed: '预约时段内取号', callback_result: '登记回电结果',
};

export const consultationEventRows = (events: ConsultationEvent[] | undefined) =>
    (events || []).map(event => ({
        ...event,
        label: consultationEventLabels[event.action] || '操作记录',
        actor: event.actor_type === 'customer' ? '客户' : '工作人员',
    }));

export const consultationQueueParams = (key: string) => {
    const queue = consultationQueues.find(item => item.key === key) || consultationQueues[0];
    return { status: queue.status, ...(queue.kind ? { kind: queue.kind } : {}) };
};

export const queueCount = (overview: ConsultationOverview, key: string, firstReplyTotal?: number): number | undefined => {
    // 概览 accepted 只汇总当前已接单的状态，不能推算待首答的咨询量。
    if (key === 'accepted') return firstReplyTotal;
    const value = key === 'all' ? overview.total : key === 'callback'
        ? overview.callback ?? overview.service?.callback_due
        : (overview as unknown as Record<string, unknown>)[key];
    return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : 0;
};

export const splitConsultationMessages = (messages: ConsultationMessage[] | undefined) => {
    const publicMessages: ConsultationMessage[] = [];
    const internal: ConsultationMessage[] = [];
    for (const message of messages || []) {
        if (message.visibility === 'public') publicMessages.push(message);
        else internal.push(message);
    }
    return { public: publicMessages, internal };
};

export const publicTimelineText = (split: ReturnType<typeof splitConsultationMessages>) =>
    split.public.map(message => message.body).join('\n');

export const consultationTimelineAttachments = (message: ConsultationMessage): ConsultationAttachment[] =>
    (message.visibility === 'public' || message.visibility === 'internal') && Array.isArray(message.attachments)
        ? message.attachments
        : [];

export const consultationAttachmentStatus = (status?: string) => {
    if (status === 'bound') return '可查看原图';
    if (status === 'storing' || status === 'ready') return '上传处理中';
    if (status === 'expired' || status === 'failed') return '附件已失效';
    return '附件状态待核对';
};

export const formatConsultationAttachmentSize = (size: number) => {
    if (!Number.isFinite(size) || size <= 0) return '大小待核对';
    if (size < 1024) return `${size} B`;
    if (size < 1024 * 1024) return `${Number((size / 1024).toFixed(1))} KB`;
    return `${Number((size / (1024 * 1024)).toFixed(1))} MB`;
};

export const consultationPublicTimeline = (item: ConsultationRequest) => {
    const split = splitConsultationMessages(item.messages);
    const earliest = split.public.find(message => message.sender_type === 'customer');
    // 部分历史单只有补充消息，原问题在主单中。首条已有相同原话时保留消息及其附件即可。
    const firstCustomer = item.question?.trim() && earliest?.body?.trim() && earliest.body.trim() !== item.question.trim()
        ? undefined : earliest;
    const entries: Array<{
        key: string; label: string; at: string; body?: string; readAt?: string | null; order: number;
        attachments?: ConsultationAttachment[];
    }> = [];
    if (!firstCustomer) entries.push({ key: 'created', label: '客户提交咨询', at: item.created_at, body: item.question, order: 0 });
    split.public.forEach(message => entries.push({
        key: `message-${message.id}`,
        label: message.sender_type === 'customer' ? message === firstCustomer ? '客户提交咨询' : '客户补充' : `${consultationStaffName(message.sender_name)}公开回复`,
        at: message.created_at, body: message === firstCustomer && !message.body?.trim() ? item.question : message.body,
        readAt: message.read_at, attachments: consultationTimelineAttachments(message),
        order: message === firstCustomer ? 0 : message.sender_type === 'customer' ? 2 : 3,
    }));
    if (item.accepted_at) entries.push({ key: 'accepted', label: '工作人员接单', at: item.accepted_at, order: 1 });
    if (item.resolved_at) entries.push({ key: 'resolved', label: '提交处理结果', at: item.resolved_at, body: item.resolution_note, order: 4 });
    if (item.resolution_confirmed_at) entries.push({ key: 'confirmed', label: '客户确认已解决', at: item.resolution_confirmed_at, order: 5 });
    const timestamp = (value: string) => {
        const parsed = Date.parse(value);
        return Number.isFinite(parsed) ? parsed : 0;
    };
    return entries.sort((a, b) => timestamp(a.at) - timestamp(b.at) || a.order - b.order || a.key.localeCompare(b.key));
};

export const consultationMutation = <T extends Record<string, unknown>>(
    item: Pick<ConsultationRequest, 'version'>,
    idempotencyKey: string,
    values: T = {} as T,
): ConsultationMutation & T => ({
    idempotency_key: idempotencyKey,
    version: item.version,
    ...Object.fromEntries(Object.entries(values).map(([key, value]) => [key, typeof value === 'string' ? value.trim() : value])),
}) as ConsultationMutation & T;

export const canMutateConsultation = (item: Pick<ConsultationRequest, 'status'>) =>
    item.status !== 'resolved' && item.status !== 'cancelled';

export const consultationCallbackInput = (
    item: Pick<ConsultationRequest, 'version'>,
    idempotencyKey: string,
    input: { due_at: string; recipient_id: number; note: string },
) => {
    const dueAt = new Date(input.due_at);
    if (!Number.isSafeInteger(item.version) || item.version < 0 || !Number.isSafeInteger(input.recipient_id) || input.recipient_id <= 0
        || Number.isNaN(dueAt.getTime()) || dueAt.getTime() <= Date.now()
        || dueAt.getTime() > Date.now() + 30 * 24 * 60 * 60 * 1000 || !input.note.trim() || !idempotencyKey.trim()) {
        throw new Error('请填写改约依据，并选择有效的接收人和未来 30 天内时段');
    }
    return consultationMutation(item, idempotencyKey, {
        due_at: input.due_at, recipient_id: input.recipient_id, note: input.note,
    });
};

export const consultationCallbackResult = (
    item: Pick<ConsultationRequest, 'version'>,
    idempotencyKey: string,
    input: { outcome: CallbackOutcome; note: string; public_note?: string },
): ConsultationMutation & { outcome: CallbackOutcome; note: string } => {
    if (!Object.prototype.hasOwnProperty.call(callbackOutcomeLabels, input.outcome) || !input.note.trim()) {
        throw new Error('请选择真实回电结果并填写说明');
    }
    return consultationMutation(item, idempotencyKey, {
        outcome: input.outcome, note: input.note,
        ...(input.public_note?.trim() ? { public_note: input.public_note } : {}),
    });
};

export const consultationContextRows = (context?: Record<string, unknown>): Array<[string, string]> => {
    if (!context || typeof context !== 'object') return [];
    const labels: Record<string, string> = {
        content_id: '内容编号', content_version: '内容版本', source_task_no: '来源任务',
        order_no: '订单号', task_no: '任务号', template_id: '模板编号', budget_version: '预算版本',
        designer_user_id: '设计师编号', project_id: '项目编号', share_id: '分享编号',
        report_id: '报告编号', title: '来源标题',
    };
    return Object.entries(labels).flatMap(([key, label]) => {
        const value = context[key];
        if (value === undefined || value === null || String(value).trim() === '') return [];
        const text = key.endsWith('version') && typeof value === 'number' ? `V${value}` : String(value);
        return [[label, text] as [string, string]];
    });
};

export const consultationCustomerName = (item: Pick<ConsultationRequest, 'nickname' | 'username' | 'user_id'>) =>
    formatUserName(item, item.user_id);

export const consultationStaffName = (name?: string | null) => name?.trim() || '平台客服';

export const formatConsultationTime = (value?: string | null) => {
    if (!value) return '暂无';
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN', { hour12: false });
};

export const consultationProfileRows = (item: ConsultationRequest) => {
    const rows: Array<[string, string]> = [];
    if (item.consultation_no) rows.push(['咨询编号', item.consultation_no]);
    if (item.version > 0) rows.push(['咨询版本', String(item.version)]);
    if (item.created_at) rows.push(['提交时间', formatConsultationTime(item.created_at)]);
    if (item.first_response_at) rows.push(['首条公开回复', formatConsultationTime(item.first_response_at)]);
    if (item.last_customer_read_at) rows.push(['客户最近阅读', formatConsultationTime(item.last_customer_read_at)]);
    if (item.resolved_at) rows.push(['解决时间', formatConsultationTime(item.resolved_at)]);
    return rows.concat(consultationContextRows(item.context));
};

export const newConsultationKey = (prefix: string) => {
    const random = typeof crypto !== 'undefined' && 'randomUUID' in crypto
        ? crypto.randomUUID().replace(/-/g, '')
        : `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 12)}`;
    return `${prefix}-${random}`;
};

export const canRouteToOrganization = (item: ConsultationRequest, user?: { id: number; scope?: string } | null) =>
    user?.scope === 'platform_admin' && item.kind === 'design_consultation' && item.routing_state === 'platform'
    && !item.organization_id && !item.designer_user_id && (!item.owner_id || item.owner_id === user.id)
    && !item.organization_evidence && !item.organization_group_id
    && ['pending', 'accepted', 'processing', 'awaiting_customer'].includes(item.status);


export const mayOpenConsultation = (item: ConsultationRequest, actor?: number) =>
    !!actor && (!item.owner_id || item.owner_id === actor || item.callback_recipient_id === actor || item.callback_needs_seat === true);

// Never display a late reveal response on a stale drawer. Re-read the current
// appointment and its seat after the server has finished auditing the reveal.
export function authorizedCallbackPhone(
    item: ConsultationRequest | undefined, receipt: ConsultationCallbackReveal, seat: number | undefined, now: number,
): string {
    if (!item || !seat || item.callback_recipient_id !== seat || item.callback_needs_seat ||
        item.contact_revoked_at || item.contact_method === 'online' || item.callback_status !== 'in_progress' ||
        !canMutateConsultation(item) || !receipt.station_only || receipt.request_id !== item.id ||
        Date.parse(item.callback_due_at || '') !== Date.parse(receipt.due_at) ||
        !(Date.parse(receipt.expires_at) > now)) return '';
    return receipt.phone;
}
