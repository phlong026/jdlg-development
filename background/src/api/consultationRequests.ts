import { get, post } from '../utils/request';
import { API_BASE_URL } from '../config/api';
import { tokenUtils } from '../utils/token';
import { expireSession } from '../utils/session';

const BASE = '/api/v1/management/consultation-requests';

export type ConsultationKind = 'design_consultation' | 'support' | string;
export type ConsultationStatus = 'pending' | 'accepted' | 'processing' | 'awaiting_customer' |
    'resolved' | 'cancelled' | 'manual_review' | string;
export type CallbackStatus = 'none' | 'scheduled' | 'in_progress' | 'completed' | 'no_answer' |
    'cancelled' | string;
export type CallbackOutcome = 'connected' | 'no_answer' | 'invalid_number' | 'cancelled';

export interface ConsultationAttachment {
    attachment_id: string;
    name: string;
    mime_type: 'image/jpeg' | 'image/png' | string;
    file_size: number;
    width: number;
    height: number;
    sha256: string;
    status: string;
    created_at: string;
}

export interface ConsultationMessage {
    id: number;
    request_id: number;
    sender_type: 'customer' | 'staff' | string;
    /** 管理端必须返回。缺失时前端按内部待核对处理，不能误当公开回复。 */
    visibility?: 'public' | 'internal' | string;
    sender_id?: number;
    sender_name: string;
    body: string;
    attachments?: ConsultationAttachment[];
    source_version: number;
    created_at: string;
    read_at?: string | null;
}

export interface ConsultationRequest {
    id: number;
    consultation_no: string;
    user_id: number;
    kind: ConsultationKind;
    source: string;
    status: ConsultationStatus;
    routing_state: string;
    question: string;
    context?: Record<string, unknown>;
    source_version: number;
    contact_method: string;
    contact_revoked_at?: string | null;
    lead_id?: number;
    support_ticket_id?: number;
    organization_id?: number;
    organization_evidence?: string;
    organization_group_id?: string;
    designer_user_id?: number;
    owner_id?: number;
    owner_name?: string;
    assigned_by?: number;
    platform_owner?: boolean;
    callback_needs_seat?: boolean;
    accepted_at?: string | null;
    first_response_at?: string | null;
    last_staff_response_at?: string | null;
    last_customer_read_at?: string | null;
    resolution_note?: string;
    resolved_at?: string | null;
    resolved_by?: string;
    resolution_confirmed_at?: string | null;
    cancelled_at?: string | null;
    cancel_reason?: string;
    version: number;
    created_at: string;
    updated_at: string;
    nickname?: string;
    username?: string;
    messages?: ConsultationMessage[];
    events?: ConsultationEvent[];
    callback_status?: CallbackStatus;
    callback_due_at?: string | null;
    callback_recipient_id?: number;
    callback_recipient_name?: string;
    callback_result?: string;
    callback_result_note?: string;
    callback_completed_at?: string | null;
}

export interface ConsultationEvent {
    id: number;
    request_id: number;
    actor_id: number;
    actor_type: 'customer' | 'staff' | string;
    action: string;
    note: string;
    created_at: string;
}

export interface ConsultationOverview {
    total: number;
    pending: number;
    accepted: number;
    processing: number;
    awaiting_customer: number;
    resolved: number;
    cancelled: number;
    manual_review: number;
    overdue: number;
    callback?: number;
    service?: ConsultationServiceMetrics;
}

export interface ConsultationServiceMetrics {
    submitted: number;
    accepted: number;
    public_replied: number;
    resolved: number;
    resolution_confirmed: number;
    avg_first_response_seconds: number;
    callback_due: number;
    callback_completed: number;
    crm_received: number;
    source_distribution: Array<{ source: string; total: number }>;
}

export interface ConsultationCallbackReveal {
    request_id: number;
    phone: string;
    masked_phone: string;
    phone_source: string;
    consent_revision: number;
    due_at: string;
    expires_at: string;
    station_only: boolean;
}

export interface ConsultationListParams {
    status?: string;
    kind?: string;
    source?: string;
    keyword?: string;
    owner_id?: number;
    page?: number;
    page_size?: number;
}

export interface ConsultationReceiver {
    id: number;
    name: string;
}

export interface ConsultationMutation {
    idempotency_key: string;
    version: number;
}

const detail = async (id: number): Promise<ConsultationRequest> => {
    const response = await get<ConsultationRequest>(`${BASE}/${id}`);
    if (!response.data) throw new Error('咨询详情暂不可用');
    return response.data;
};

const attachmentMIMETypes = new Set(['image/jpeg', 'image/png']);
const consultationAttachmentMaxBytes = 10 * 1024 * 1024;

export const downloadConsultationAttachment = async (
    id: number,
    attachment: Pick<ConsultationAttachment, 'attachment_id' | 'mime_type' | 'status' | 'file_size'>,
    variant: 'thumbnail' | 'original',
): Promise<Blob> => {
    if (!Number.isSafeInteger(id) || id <= 0 || !/^ca_[a-f0-9]{32}$/.test(attachment.attachment_id)
        || !attachmentMIMETypes.has(attachment.mime_type) || (attachment.status && attachment.status !== 'bound')) {
        throw new Error('咨询附件记录无效或已失效');
    }
    const headers: Record<string, string> = { Accept: variant === 'thumbnail' ? 'image/jpeg, image/png' : attachment.mime_type };
    const token = tokenUtils.getToken();
    if (token && token !== 'session_active') headers.Authorization = `Bearer ${token}`;
    let response: Response;
    try {
        response = await fetch(`${API_BASE_URL}${BASE}/${id}/attachments/${encodeURIComponent(attachment.attachment_id)}?variant=${variant}`, {
            method: 'GET', headers, credentials: 'include', signal: AbortSignal.timeout(20000),
        });
    } catch (error) {
        if ((error as { name?: string } | null)?.name === 'TimeoutError') throw new Error('附件读取超时，请稍后重试');
        throw new Error('附件下载未完成，请检查网络后重试');
    }
    if (!response.ok) {
        if (response.status === 401) expireSession();
        const problem = await response.json().catch(() => null);
        throw new Error(problem?.message || problem?.msg || (response.status === 401 ? '未授权，请重新登录' : `附件下载失败（HTTP ${response.status}）`));
    }
    const blob = await response.blob();
    const mimeType = (blob.type || response.headers.get('Content-Type') || '').split(';')[0].trim().toLowerCase();
    if (!attachmentMIMETypes.has(mimeType)) throw new Error('附件图片响应格式无效');
    if (variant === 'thumbnail') {
        // A scaled preview may use a different allowed encoding from the original.
        if (blob.size <= 0 || blob.size > 128 * 1024) throw new Error('缩略图大小无效');
    } else {
        if (mimeType !== attachment.mime_type) throw new Error('附件图片响应与记录不一致');
        if (blob.size <= 0 || blob.size > consultationAttachmentMaxBytes || blob.size !== attachment.file_size) throw new Error('附件图片大小无效或与记录不一致');
    }
    return blob;
};

export const getConsultationOverview = async (): Promise<ConsultationOverview> => {
    const response = await get<ConsultationOverview>(`${BASE}/overview`);
    if (!response.data) throw new Error('咨询概览暂不可用');
    return response.data;
};

export const getConsultationList = async (params: ConsultationListParams) => {
    const response = await get<{ list: ConsultationRequest[]; total: number; page: number; page_size: number }>(BASE, params);
    if (!response.data) throw new Error('咨询列表暂不可用');
    return response.data;
};

export const getConsultationDetail = detail;

export const getConsultationReceivers = async (): Promise<ConsultationReceiver[]> => {
    const response = await get<ConsultationReceiver[]>(`${BASE}/receivers`);
    if (!Array.isArray(response.data)) throw new Error('接手人列表暂不可用');
    return response.data;
};

export const claimConsultation = async (id: number, input: ConsultationMutation): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/claim`, input);
    if (!response.data) throw new Error('接单结果暂未确认');
    return response.data;
};

export const replyConsultation = async (id: number, input: ConsultationMutation & {
    body: string;
    visibility: 'public' | 'internal';
}): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/messages`, input);
    if (!response.data) throw new Error('回复结果暂未确认');
    return response.data;
};

export interface ConsultationOrganizationInput {
    organization_id: number;
    group_id: number;
    expected_organization_version: number;
    reason: string;
}

export const confirmConsultationOrganization = async (
    id: number, input: ConsultationMutation & ConsultationOrganizationInput,
): Promise<ConsultationRequest> => {
    const { data } = await post<ConsultationRequest>(`${BASE}/${id}/organization`, input);
    if (!data || data.id !== id || data.organization_id !== input.organization_id
        || data.routing_state !== 'organization' || data.organization_evidence !== 'platform_review'
        || !data.organization_group_id?.trim() || !Number.isSafeInteger(data.version) || data.version <= input.version) {
        throw new Error('机构确认结果未知，请刷新核对原咨询');
    }
    return data;
};

export const transferConsultation = async (id: number, input: ConsultationMutation & {
    target_user_id: number;
    reason: string;
}): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/transfer`, input);
    if (!response.data) throw new Error('转交结果暂未确认');
    return response.data;
};

export const resolveConsultation = async (id: number, input: ConsultationMutation & { note: string }): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/resolve`, input);
    if (!response.data) throw new Error('处理结果暂未确认');
    return response.data;
};

export const assignConsultationCallback = async (id: number, input: ConsultationMutation & {recipient_id: number}) => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/callback/assign`, input);
    if (!response.data) throw new Error('回电补派结果待核对');
    return response.data;
};

export const scheduleConsultationCallback = async (id: number, input: ConsultationMutation & {
    due_at: string;
    recipient_id: number;
    note: string;
}): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/callback`, input);
    if (!response.data) throw new Error('回电安排暂未确认');
    return response.data;
};

export const saveConsultationCallbackResult = async (id: number, input: ConsultationMutation & {
    outcome: CallbackOutcome;
    note: string;
    public_note?: string;
}): Promise<ConsultationRequest> => {
    const response = await post<ConsultationRequest>(`${BASE}/${id}/callback/result`, input);
    if (!response.data) throw new Error('回电结果暂未确认');
    return response.data;
};

export const revealConsultationCallback = async (id: number, idempotencyKey: string): Promise<ConsultationCallbackReveal> => {
    const response = await post<ConsultationCallbackReveal>(`${BASE}/${id}/callback/reveal`, { idempotency_key: idempotencyKey });
    if (!response.data || response.data.request_id !== id) throw new Error('回电号码暂时无法读取');
    return response.data;
};
