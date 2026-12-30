import { get, post, request } from '../utils/request';
import { API_ENDPOINTS } from '../config/api';

export interface CustomerLeadOverview {
    total_count: number;
    new_count: number;
    contacted_count: number;
    high_intent_count: number;
    converted_count: number;
    today_new_count?: number;
    todo_count?: number;
    overdue_count?: number;
    high_todo_count?: number;
    unassigned_count?: number;
    invalid_count?: number;
	partner_todo_count?: number;
	partner_count?: number;
	identity_pending_count?: number;
}

export type CustomerLeadType = 'sales' | 'partner' | 'identity_pending';

export interface CustomerLeadItem {
    id: number;
    user_id: number;
    name?: string;
    phone?: string;
    wechat?: string;
    enterprise_wechat_contact?: string;
    session_no: string;
    source: string;
    source_task_no?: string;
    demand_summary: string;
    house_floors?: string;
    house_style?: string;
    land_width?: string;
    land_depth?: string;
    room_requirement?: string;
    intent_level: 'low' | 'medium' | 'high' | string;
    status: 'new' | 'contacted' | 'converted' | 'invalid' | string;
    assigned_to?: string;
    next_followup_at?: string | null;
    remark?: string;
	identity_type?: string;
	lead_type?: CustomerLeadType | string;
    created_at: string;
    updated_at: string;
    /** 最近一次留资时间（仅列表返回）：老客户再次留资只更新旧线索，created_at 不变 */
    last_submitted_at?: string | null;
    /** 已同步到客户档案时的 CRM 客户 ID；未同步时为空 */
    customer_id?: string;
    /** dedupe=user 时同一小程序用户的合并线索记录条数，不是留资动作次数 */
    submission_count?: number;
}

export interface CustomerServiceEventItem {
    id: number;
    user_id: number;
    lead_id: number;
    session_no: string;
    event_type: string;
    source: string;
    source_task_no: string;
    intent_level: string;
    demand_summary: string;
    payload?: Record<string, any> | null;
    created_at: string;
}

export interface CustomerLeadFollowupItem {
    id: number;
    lead_id: number;
    status: string;
    remark: string;
    assigned_to?: string;
	source?: string;
	lead_type?: string;
    next_followup_at?: string | null;
    operator_id: number;
    operator_name: string;
    created_at: string;
}

export interface CustomerIntentAnalysis {
    level: string;
    score: number;
    reasons: string[];
}

export interface CustomerLeadListParams {
    keyword?: string;
    status?: string;
    source?: string;
    intent_level?: string;
    queue?: string;
    assigned_to?: string;
    user_id?: number;
    /** user=同一小程序用户只返回最近一条并带 submission_count；all=全部线索记录 */
    dedupe?: 'user' | 'all' | string;
    page?: number;
    page_size?: number;
}

export interface CustomerLeadListResponse {
    list: CustomerLeadItem[];
    total: number;
    page: number;
    page_size: number;
}

export interface CustomerLeadDetailResponse {
    lead: CustomerLeadItem;
    events: CustomerServiceEventItem[];
    followups: CustomerLeadFollowupItem[];
    summary: string;
    intent_analysis: CustomerIntentAnalysis;
}

export interface CustomerFunnelMetric { key: string; label: string; count: number; conversion_rate: number; anonymous_sessions?: number; }

export const getCustomerLeadFunnel = async (days = 30): Promise<CustomerFunnelMetric[]> => {
    const response = await get<{ metrics: CustomerFunnelMetric[] }>(`${API_ENDPOINTS.CUSTOMER_LEADS.FUNNEL}?days=${days}`);
    if (!response.data || !Array.isArray(response.data.metrics)) {
        throw new Error('获取客服漏斗失败');
    }
    return response.data.metrics;
};

export const getCustomerLeadOverview = async (): Promise<CustomerLeadOverview> => {
    const response = await get<CustomerLeadOverview>(API_ENDPOINTS.CUSTOMER_LEADS.OVERVIEW);
    if (!response.data) {
        throw new Error('获取客服线索概览失败');
    }
    return response.data;
};

export const getCustomerLeadList = async (params?: CustomerLeadListParams): Promise<CustomerLeadListResponse> => {
    const response = await get<CustomerLeadListResponse>(API_ENDPOINTS.CUSTOMER_LEADS.LIST, params as Record<string, any>);
    if (!response.data) {
        throw new Error('获取客服线索列表失败');
    }
    return response.data;
};

export const getCustomerLeadDetail = async (id: string): Promise<CustomerLeadDetailResponse> => {
    const response = await get<CustomerLeadDetailResponse>(API_ENDPOINTS.CUSTOMER_LEADS.DETAIL(id));
    if (!response.data) {
        throw new Error('获取客服线索详情失败');
    }
    return response.data;
};

export const getCustomerTemplateConsultations = async (id: string, beforeId?: number, current?: () => boolean) => {
    const response = await request<{ list: CustomerServiceEventItem[]; next_before_id: number }>(
        API_ENDPOINTS.CUSTOMER_LEADS.TEMPLATE_CONSULTATIONS(id), {
            method: 'GET', params: beforeId ? { before_id: beforeId } : undefined,
            signal: AbortSignal.timeout(15000), shouldExpireSession: current,
        });
    if (!response.data) throw new Error('获取历次看图咨询失败');
    return response.data;
};

export interface CustomerLeadActionPayload {
    status: string;
    remark: string;
    assigned_to?: string;
    next_followup_at?: string;
}

export const updateCustomerLeadStatus = async (id: string, payload: CustomerLeadActionPayload): Promise<void> => {
    await post(API_ENDPOINTS.CUSTOMER_LEADS.STATUS(id), payload);
};

export const createCustomerLeadFollowup = async (id: string, payload: CustomerLeadActionPayload): Promise<void> => {
    await post(API_ENDPOINTS.CUSTOMER_LEADS.FOLLOWUPS(id), payload);
};

export const batchUpdateCustomerLeads = async (ids: number[], payload: CustomerLeadActionPayload): Promise<void> => {
    await post(API_ENDPOINTS.CUSTOMER_LEADS.BATCH, { ids, ...payload });
};
