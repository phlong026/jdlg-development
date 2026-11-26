import type { WorkbenchOrganization, WorkbenchStatus } from '../api/workbenchOrganizations';

export const WORKBENCH_STATUS_LABELS: Record<WorkbenchStatus, string> = {
    active: '已授权',
    unauthorized: '未授权',
    not_started: '待生效',
    expired: '已到期',
    organization_disabled: '机构已停用',
    member_disabled: '成员已停用',
    account_banned: '账号已封禁',
};

export const ORGANIZATION_STATUS_LABELS: Record<string, string> = {
    active: '生效中', not_started: '待生效', expired: '已到期', disabled: '已停用',
};

const DAY = 86400000;
const CST_OFFSET = 8 * 3600000;

// 授权日历按北京时间展示；服务端区间为 [starts_at, expires_at)。
// 不依赖管理员电脑的时区，截止日期包含选中日期的完整一天。
export function authorizationDate(value?: string, inclusiveEnd = false): string {
    if (!value) return '—';
    const timestamp = Date.parse(value);
    if (!Number.isFinite(timestamp)) return '—';
    return new Date(timestamp + CST_OFFSET - (inclusiveEnd ? 1 : 0)).toISOString().slice(0, 10);
}

export function authorizationDateRange(startsAt?: string, expiresAt?: string): string {
    return `${authorizationDate(startsAt)} 至 ${authorizationDate(expiresAt, true)}`;
}

export function authorizationDatePayload(start: string, inclusiveEnd: string): { starts_at: string; expires_at: string } {
    const valid = (value: string) => /^\d{4}-\d{2}-\d{2}$/.test(value) &&
        Number.isFinite(Date.parse(`${value}T00:00:00Z`)) && new Date(`${value}T00:00:00Z`).toISOString().slice(0, 10) === value;
    if (!valid(start) || !valid(inclusiveEnd)) throw new Error('请选择有效的授权开始日期和截止日期');
    if (start > inclusiveEnd) throw new Error('截止日期不能早于开始日期');
    const nextDay = new Date(Date.parse(`${inclusiveEnd}T00:00:00Z`) + DAY).toISOString().slice(0, 10);
    return { starts_at: `${start}T00:00:00+08:00`, expires_at: `${nextDay}T00:00:00+08:00` };
}

export function organizationDetailPath(id: number): string {
    return `/organizations/${id}`;
}

export function organizationHasAvailableSeat(organization: WorkbenchOrganization): boolean {
    return organization.unlimited_seats || organization.remaining_seats > 0;
}

export function organizationSeatCountLabel(organization: WorkbenchOrganization): string {
    return organization.unlimited_seats ? `已用 ${organization.used_seats} 个` : `${organization.used_seats} / ${organization.seat_limit}`;
}

export function organizationSeatAvailabilityLabel(organization: WorkbenchOrganization): string {
    if (organization.unlimited_seats) return '不限名额';
    return organization.remaining_seats > 0 ? `剩余 ${organization.remaining_seats} 个名额` : '名额已满';
}
