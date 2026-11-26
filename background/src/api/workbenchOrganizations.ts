import { get, patch, post, type ApiResponse } from '../utils/request';

export type WorkbenchStatus = 'active' | 'unauthorized' | 'not_started' | 'expired' | 'organization_disabled' | 'member_disabled' | 'account_banned';

export interface WorkbenchAuthorization {
    allowed: boolean;
    status: WorkbenchStatus;
    message: string;
    organization_id?: number;
    organization_name?: string;
    starts_at?: string;
    expires_at?: string;
    member_enabled?: boolean;
    seat_limit: number;
    unlimited_seats: boolean;
}

export interface WorkbenchOrganization {
    id: number;
    name: string;
    enabled: boolean;
    starts_at: string;
    expires_at: string;
    note: string;
    seat_limit: number;
    purchased_seats: number;
    used_seats: number;
    remaining_seats: number;
    unlimited_seats: boolean;
    status: 'active' | 'not_started' | 'expired' | 'disabled';
    created_at: string;
    updated_at: string;
}

export interface WorkbenchOrganizationMember {
    user_id: number;
    nickname: string;
    username: string;
    phone_masked: string;
    enabled: boolean;
    created_at: string;
    updated_at: string;
    authorization: WorkbenchAuthorization;
}

export interface OrganizationInput {
    name: string;
    enabled: boolean;
    starts_at: string;
    expires_at: string;
    note: string;
}

export interface OrganizationList {
    list: WorkbenchOrganization[];
    total: number;
    page: number;
    page_size: number;
}

export interface OrganizationDetail {
    organization: WorkbenchOrganization;
    members: WorkbenchOrganizationMember[];
    seat_changes?: WorkbenchSeatChange[];
}

export interface WorkbenchSeatChange {
    previous_purchased_seats: number;
    purchased_seats: number;
    operator_user_id: number;
    created_at: string;
}

export interface PurchasedSeatsInput {
    purchased_seats: number;
    expected_purchased_seats: number;
}

const base = '/api/v1/management/workbench-organizations';
const dataOf = <T>(response: ApiResponse<T>): T => {
    if (response.data == null) throw new Error('服务未返回完整数据，请刷新后重试');
    return response.data;
};

export const getWorkbenchOrganizations = async (params: { keyword?: string; status?: string; page?: number; page_size?: number } = {}): Promise<OrganizationList> =>
    dataOf(await get<OrganizationList>(base, params));

export const getWorkbenchOrganization = async (id: number): Promise<OrganizationDetail> =>
    dataOf(await get<OrganizationDetail>(`${base}/${id}`));

export const createWorkbenchOrganization = async (input: OrganizationInput): Promise<WorkbenchOrganization> =>
    dataOf(await post<WorkbenchOrganization>(base, input));

export const updateWorkbenchOrganization = async (id: number, input: Partial<OrganizationInput>): Promise<WorkbenchOrganization> =>
    dataOf(await patch<WorkbenchOrganization>(`${base}/${id}`, input));

export const updateWorkbenchPurchasedSeats = async (id: number, input: PurchasedSeatsInput): Promise<void> => {
    await patch(`${base}/${id}/purchased-seats`, input);
};

export const addWorkbenchMember = async (organizationId: number, userId: number): Promise<void> => {
    await post(`${base}/${organizationId}/members`, { user_id: userId });
};

export const setWorkbenchMemberEnabled = async (organizationId: number, userId: number, enabled: boolean): Promise<void> => {
    await patch(`${base}/${organizationId}/members/${userId}`, { enabled });
};

export const getUserWorkbenchAuthorization = async (userId: number): Promise<WorkbenchAuthorization> =>
    dataOf(await get<WorkbenchAuthorization>(`/api/v1/management/users/${userId}/workbench-authorization`));
