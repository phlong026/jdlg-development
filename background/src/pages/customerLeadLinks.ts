export const CUSTOMER_ARCHIVE = '/customer-management?tab=customers';

/**
 * 「去客户档案跟进」的落地地址。
 * 线索已同步到客户档案时带 customer 参数直达详情；尚未同步（或未启用客户管理）
 * 时回退到客户列表，保持原行为而不是给一个死链。
 */
export function customerArchiveHref(lead: { customer_id?: string | null } | null | undefined): string {
    const id = typeof lead?.customer_id === 'string' ? lead.customer_id.trim() : '';
    return id ? `${CUSTOMER_ARCHIVE}&customer=${encodeURIComponent(id)}&from=customer-leads` : CUSTOMER_ARCHIVE;
}

// CRM 接管后仍按线索接口原字段筛选，不能把旧记录当作档案的实时待办。
const snapshotLabels: Record<string,string> = {
    todo: '原待处理', high: '原高意向待跟进', overdue: '原计划逾期', unassigned: '原归属为空',
    partner: '原合作线索', identity_pending: '原身份待核实',
};
export function displayLeadQueues(queues: import('../component/navConfig').NavQueue[], snapshot: boolean) {
    if (!snapshot) return queues;
    return queues.map(item => ({
        ...item, label: snapshotLabels[item.key] || item.label, alert: false,
        help: '按原线索记录统计，当前归属及跟进以客户档案为准',
    }));
}
