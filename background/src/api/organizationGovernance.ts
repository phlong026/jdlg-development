import { get, patch, post, put, type ApiResponse } from '../utils/request';

export type OrganizationStatus = 'active' | 'not_started' | 'expired' | 'disabled';
export type OrganizationCapacity = '' | 'available' | 'full' | 'unlimited';
export type ManagementPermission = 'view' | 'approve' | 'assign' | 'remind' | 'transfer' | 'handover' | 'organization_manage';
export type GrantablePermission = 'approve' | 'assign' | 'remind' | 'transfer';
export type PreviewVersion = string | number;

export interface OrganizationOwner {
    user_id: number;
    nickname: string;
    phone_masked: string;
    title: string;
}

export interface OrganizationGovernanceSummary {
    id: number;
    name: string;
    enabled: boolean;
    starts_at: string;
    expires_at: string;
    note: string;
    status: OrganizationStatus;
    seat_limit: number;
    purchased_seats: number;
    used_seats: number;
    remaining_seats: number;
    unlimited_seats: boolean;
    actual_people: number;
    governance_version: number;
    migration_status: string;
    owner: OrganizationOwner | null;
}

export interface OrganizationCounts {
    all: number;
    active: number;
    not_started: number;
    expired: number;
    disabled: number;
    full: number;
    unlimited: number;
    available?: number;
}

export interface OrganizationGovernanceList {
    list: OrganizationGovernanceSummary[];
    total: number;
    page: number;
    page_size: number;
    counts: OrganizationCounts;
}

export interface OrganizationPolicy {
    organization_id?: number;
    version: number;
    owner_permissions: ManagementPermission[];
    supervisor_permissions: GrantablePermission[];
    organization_management: boolean;
    updated_at?: string;
}

export interface OrganizationGroup {
    enabled?: boolean;
    id: number;
    organization_id: number;
    name: string;
    version: number;
    member_count: number;
}

export interface OrganizationGovernanceDetail {
    organization: OrganizationGovernanceSummary;
    owner: OrganizationOwner | null;
    policy: OrganizationPolicy;
    groups: OrganizationGroup[];
    roster_summary: OrganizationRosterSummary;
    inflight_consultations: number;
    migration: {
        status: string;
        conflicts?: string[];
    };
}

export interface OrganizationCandidate {
    user_id: number;
    nickname: string;
    phone_masked: string;
    title: string;
    certified: boolean;
    user_type: string;
    status: string;
    can_manage_only: boolean;
    can_dual: boolean;
    conflict_reason: string;
    current_affiliations: Array<{
        organization_id: number;
        organization_name: string;
        kind: 'seat' | 'management' | 'employment';
    }>;
    version: number;
}

export interface OrganizationOnboardingInput {
    name: string;
    starts_at: string;
    expires_at: string;
    note: string;
    owner_user_id: number;
    management_mode: 'management_only' | 'dual';
    policy: OrganizationPolicy;
    operation_id?: string;
    preview_token?: string;
}

export interface OrganizationOnboardingPreview {
    preview_token: string;
    preview_version: PreviewVersion;
    organization: Partial<OrganizationGovernanceSummary>;
    owner: OrganizationCandidate;
    policy: OrganizationPolicy;
    management_mode: 'management_only' | 'dual';
    seat_effect: {
        used_before: number;
        used_after: number;
        limit: number;
        occupies_seat: boolean;
    };
    can_commit: boolean;
    reasons: string[];
}

export interface OrganizationOnboardingResult {
    organization_id: number;
    appointment_id?: number;
    business_no: string;
    operation_id: string;
    result?: Record<string, unknown>;
}

export interface OrganizationPermissionAffect {
    user_id: number;
    nickname: string;
    group_id?: number | null;
    group_name?: string;
    permission?: GrantablePermission;
    version: number;
}

export interface OrganizationPermissionPreview {
    permission: GrantablePermission;
    policy_version: number;
    preview_version: PreviewVersion;
    affected: OrganizationPermissionAffect[];
}

export interface OrganizationOwnerChangePreview {
    preview_version: PreviewVersion;
    expected_organization_version: number;
    old_owner: OrganizationOwner | null;
    new_owner: OrganizationCandidate;
    conflict_type: '' | 'supervisor_role';
    required_replacement_supervisor: boolean;
    can_commit: boolean;
    reasons: string[];
    impact: {
        old_owner_keeps_seat: boolean;
        old_owner_keeps_group: boolean;
        old_owner_keeps_customers: boolean;
        new_owner_occupies_seat: boolean;
    };
}

export interface OrganizationStatusPreview {
    enabled: boolean;
    expected_organization_version: number;
    preview_version: PreviewVersion;
    impact: {
        active_people: number;
        enabled_seats: number;
        inflight_consultations: number;
        active_roles: number;
    };
    eligible_on_resume: Array<OrganizationStatusImpactPerson>;
    exclusions: Array<OrganizationStatusImpactPerson>;
}

export interface OrganizationStatusImpactPerson {
    user_id: number | null;
    nickname: string;
    role: string;
    role_label: string;
    reason: string;
}

export interface OrganizationAuthorizationPreview {
    expected_organization_version: number;
    preview_version: PreviewVersion;
    previous: {
        starts_at: string;
        expires_at: string;
        purchased_seats: number;
        seat_limit: number;
    };
    next: {
        starts_at: string;
        expires_at: string;
        purchased_seats: number;
        seat_limit: number;
    };
    used_seats: number;
    remaining_seats: number;
    capacity_delta: number;
    expired_independent_roles_stay_expired: boolean;
}

export interface OrganizationRosterSummary {
    active_people: number;
    enabled_seats: number;
    seat_limit: number;
    remaining_seats: number;
    advisor_ready: number;
    pending_binding: number;
    disabled_people: number;
}

export interface OrganizationAppointment {
    id: number;
    role: 'boss' | 'supervisor' | string;
    group_id: number | null;
    group_name: string;
    permissions: string[];
    version: number;
    expires_at: string;
    reason: string;
}

export interface OrganizationRosterItem {
    user_id: number;
    nickname: string;
    phone_masked: string;
    title: string;
    employment_status: 'active' | 'disabled' | 'legacy';
    seat_enabled: boolean;
    group: { id: number; name: string } | null;
    roles: string[];
    appointment: OrganizationAppointment | null;
    certified: boolean;
    personal_crm_requested: boolean;
    personal_crm_eligible: boolean;
    personal_crm_reason: string;
    evidence_management_user_id?: number;
    evidence_verified: boolean;
    evidence_source_type: string;
    evidence_source_id: string;
    bound_management_user_id: number | null;
    pending_binding: boolean;
    version: number;
}

export interface OrganizationRosterPage {
    summary: OrganizationRosterSummary;
    list: OrganizationRosterItem[];
    total: number;
    page: number;
    page_size: number;
    counts: {
        all: number;
        active: number;
        disabled: number;
        pending_binding: number;
    };
}

export interface OrganizationOperation {
    operation_id: string;
    organization_id: number;
    action: string;
    status: 'processing' | 'succeeded' | 'failed' | string;
    business_no: string;
    result?: Record<string, unknown>;
    error?: string;
    created_at: string;
    updated_at: string;
}

export interface OrganizationEvent {
    id: number;
    organization_id: number;
    business_no: string;
    operation_id: string;
    event_type: string;
    actor_id: number;
    actor_name: string;
    actor_type: 'platform' | 'organization' | 'system';
    target_type: string;
    target_id: string;
    target_user_id: number | null;
    reason: string;
    before?: unknown;
    after?: unknown;
    result: string;
    source: string;
    created_at: string;
}

export interface OrganizationEventPage {
    list: OrganizationEvent[];
    total: number;
    page: number;
    page_size: number;
}

export interface OrganizationListQuery {
    id?: string;
    keyword?: string;
    owner?: string;
    status?: string;
    capacity?: string;
    page?: number;
    page_size?: number;
}

const base = '/api/v1/management/organization-governance';

const dataOf = <T>(response: ApiResponse<T>): T => {
    if (response.data == null) throw new Error('服务未返回完整数据，请刷新后重试');
    return response.data;
};

type JsonRecord = Record<string, any>;
const asRecord = (value: unknown): JsonRecord =>
    value && typeof value === 'object' && !Array.isArray(value) ? value as JsonRecord : {};
const asArray = <T = unknown>(value: unknown): T[] => Array.isArray(value) ? value as T[] : [];
const numberOf = (value: unknown, fallback = 0): number => {
    const parsed = Number(value);
    return Number.isFinite(parsed) ? parsed : fallback;
};
const textOf = (value: unknown, fallback = ''): string =>
    value == null ? fallback : String(value);
const MANAGEMENT_PERMISSIONS = new Set<ManagementPermission>([
    'view', 'approve', 'assign', 'remind', 'transfer', 'handover', 'organization_manage',
]);
const GRANTABLE_PERMISSIONS = new Set<GrantablePermission>(['approve', 'assign', 'remind', 'transfer']);

function normalizeOwner(value: unknown): OrganizationOwner | null {
    const raw = asRecord(value);
    if (!Object.keys(raw).length) return null;
    return {
        user_id: numberOf(raw.user_id),
        nickname: textOf(raw.nickname),
        phone_masked: textOf(raw.phone_masked),
        title: textOf(raw.title),
    };
}

function normalizeSummary(value: unknown): OrganizationGovernanceSummary {
    const raw = asRecord(value);
    const migrationState = textOf(raw.migration_status) || textOf(raw.governance_state);
    return {
        id: numberOf(raw.id),
        name: textOf(raw.name),
        enabled: Boolean(raw.enabled),
        starts_at: textOf(raw.starts_at),
        expires_at: textOf(raw.expires_at),
        note: textOf(raw.note),
        status: (textOf(raw.status, 'active') as OrganizationStatus),
        seat_limit: numberOf(raw.seat_limit),
        purchased_seats: numberOf(raw.purchased_seats),
        used_seats: numberOf(raw.used_seats),
        remaining_seats: numberOf(raw.remaining_seats),
        unlimited_seats: Boolean(raw.unlimited_seats),
        actual_people: numberOf(raw.actual_people, numberOf(raw.used_seats)),
        governance_version: numberOf(raw.governance_version, 1),
        migration_status: migrationState === 'canonical' ? 'ready' : migrationState,
        owner: normalizeOwner(raw.owner),
    };
}

function normalizePolicy(value: unknown): OrganizationPolicy {
    const raw = asRecord(value);
    const owner = asArray<unknown>(raw.owner_permissions)
        .map(item => textOf(item) as ManagementPermission)
        .filter((item, index, list) => MANAGEMENT_PERMISSIONS.has(item) && list.indexOf(item) === index);
    const supervisor = asArray<unknown>(raw.supervisor_permissions)
        .map(item => textOf(item) as GrantablePermission)
        .filter((item, index, list) => GRANTABLE_PERMISSIONS.has(item) && list.indexOf(item) === index);
    return {
        organization_id: raw.organization_id == null ? undefined : numberOf(raw.organization_id),
        version: numberOf(raw.version, 0),
        owner_permissions: owner,
        supervisor_permissions: supervisor,
        organization_management: raw.organization_management == null
            ? owner.includes('organization_manage')
            : Boolean(raw.organization_management),
        updated_at: raw.updated_at == null ? undefined : textOf(raw.updated_at),
    };
}

function normalizeGroup(value: unknown): OrganizationGroup {
    const raw = asRecord(value);
    return {
        ...raw,
        id: numberOf(raw.id ?? raw.group_id),
        organization_id: numberOf(raw.organization_id),
        name: textOf(raw.name),
        version: numberOf(raw.version, 1),
        member_count: numberOf(raw.member_count),
    };
}

function normalizeCandidate(value: unknown): OrganizationCandidate {
    const raw = asRecord(value);
    const canManageOnly = raw.can_manage_only ?? raw.can_management_only;
    return {
        ...raw,
        user_id: numberOf(raw.user_id),
        nickname: textOf(raw.nickname),
        phone_masked: textOf(raw.phone_masked),
        title: textOf(raw.title),
        certified: Boolean(raw.certified),
        user_type: textOf(raw.user_type),
        status: textOf(raw.status),
        can_manage_only: canManageOnly == null ? true : Boolean(canManageOnly),
        can_dual: Boolean(raw.can_dual),
        conflict_reason: textOf(raw.conflict_reason),
        current_affiliations: asArray<unknown>(raw.current_affiliations).map(item => {
            const affiliation = asRecord(item);
            return {
                organization_id: numberOf(affiliation.organization_id),
                organization_name: textOf(affiliation.organization_name),
                kind: textOf(affiliation.kind, 'employment') as 'seat' | 'management' | 'employment',
            };
        }),
        version: numberOf(raw.version),
    };
}

function normalizeMigration(value: unknown): OrganizationGovernanceDetail['migration'] {
    const raw = asRecord(value);
    const fromState = textOf(raw.status) || textOf(raw.from_state);
    const status = fromState === 'canonical' || fromState === 'ready'
        ? 'ready'
        : fromState || (raw.can_apply ? 'pending' : 'ready');
    const conflicts = asArray<unknown>(raw.conflicts).map(item => {
        if (typeof item === 'string') return item;
        const conflict = asRecord(item);
        return textOf(conflict.message) || textOf(conflict.type) || '存量数据存在冲突';
    });
    return { status, conflicts };
}

function normalizeRosterSummary(value: unknown): OrganizationRosterSummary {
    const raw = asRecord(value);
    return {
        active_people: numberOf(raw.active_people),
        enabled_seats: numberOf(raw.enabled_seats),
        seat_limit: numberOf(raw.seat_limit),
        remaining_seats: numberOf(raw.remaining_seats),
        advisor_ready: numberOf(raw.advisor_ready),
        pending_binding: numberOf(raw.pending_binding),
        disabled_people: numberOf(raw.disabled_people),
    };
}

function normalizeRosterItem(value: unknown): OrganizationRosterItem {
    const raw = asRecord(value);
    const personal = asRecord(raw.personal_crm);
    const eligible = raw.personal_crm_eligible == null
        ? Boolean(personal.eligible)
        : Boolean(raw.personal_crm_eligible);
    const boundIdRaw = raw.bound_management_user_id ?? personal.binding_management_user_id;
    const bound = Boolean(boundIdRaw);
    const employment = textOf(raw.employment_status, 'legacy');
    const appointmentRaw = asRecord(raw.appointment);
    const appointmentId = numberOf(appointmentRaw.id);
    return {
        user_id: numberOf(raw.user_id),
        nickname: textOf(raw.nickname),
        phone_masked: textOf(raw.phone_masked),
        title: textOf(raw.title),
        employment_status: employment === 'active' || employment === 'disabled' ? employment : 'legacy',
        seat_enabled: Boolean(raw.seat_enabled),
        group: raw.group && typeof raw.group === 'object'
            ? { id: numberOf(asRecord(raw.group).id), name: textOf(asRecord(raw.group).name) }
            : null,
        roles: asArray<unknown>(raw.roles).map(item => textOf(item)).filter(Boolean),
        appointment: appointmentId > 0 ? {
            id: appointmentId,
            role: textOf(appointmentRaw.role),
            group_id: appointmentRaw.group_id == null ? null : numberOf(appointmentRaw.group_id),
            group_name: textOf(appointmentRaw.group_name),
            permissions: asArray<unknown>(appointmentRaw.permissions).map(item => textOf(item)).filter(Boolean),
            version: numberOf(appointmentRaw.version),
            expires_at: textOf(appointmentRaw.expires_at),
            reason: textOf(appointmentRaw.reason),
        } : null,
        certified: Boolean(raw.certified),
        personal_crm_requested: raw.personal_crm_requested == null
            ? Boolean(personal.requested)
            : Boolean(raw.personal_crm_requested),
        personal_crm_eligible: eligible,
        personal_crm_reason: textOf(raw.personal_crm_reason ?? personal.reason),
        evidence_management_user_id: numberOf(raw.evidence_management_user_id ?? personal.evidence_management_user_id),
        evidence_verified: raw.evidence_verified == null
            ? Boolean(personal.evidence_verified)
            : Boolean(raw.evidence_verified),
        evidence_source_type: textOf(raw.evidence_source_type ?? personal.evidence_source_type),
        evidence_source_id: textOf(raw.evidence_source_id ?? personal.evidence_source_id),
        bound_management_user_id: boundIdRaw == null ? null : numberOf(boundIdRaw),
        pending_binding: raw.pending_binding == null
            ? eligible && !bound
            : Boolean(raw.pending_binding),
        version: numberOf(raw.version),
    };
}

function unwrapOperation(value: unknown): JsonRecord {
    const raw = asRecord(value);
    let nested = asRecord(raw.data);
    if (!Object.keys(nested).length && raw.result != null) {
        if (typeof raw.result === 'string') {
            try {
                nested = asRecord(JSON.parse(raw.result));
            } catch {
                nested = {};
            }
        } else {
            nested = asRecord(raw.result);
        }
    }
    return Object.keys(nested).length ? { ...raw, ...nested } : raw;
}

function normalizeOperationResult(value: unknown): JsonRecord {
    const raw = unwrapOperation(value);
    return {
        ...raw,
        operation_id: textOf(raw.operation_id),
        business_no: textOf(raw.business_no),
    };
}

function parseJsonValue(value: unknown): unknown {
    if (typeof value !== 'string') return value;
    const trimmed = value.trim();
    if (!trimmed) return undefined;
    try {
        return JSON.parse(trimmed);
    } catch {
        return value;
    }
}

function hasStructuredValue(value: unknown): boolean {
    if (value == null) return false;
    if (Array.isArray(value)) return value.length > 0;
    if (typeof value === 'object') return Object.keys(value as JsonRecord).length > 0;
    return String(value).trim().length > 0;
}

const EVENT_TYPE_LABELS: Record<string, string> = {
    designer: '设计师',
    member: '设计师',
    supervisor: '小组主管',
    boss: '机构负责人',
    manager: '有效成员',
    employment_disabled: '人员停用',
    expired_or_no_grant: '个人授权失效',
    organization_expired: '机构期限',
    excluded: '除外项',
};

function normalizeStatusPeople(value: unknown, eligible: boolean): OrganizationStatusImpactPerson[] {
    return asArray<unknown>(value).map(item => {
        const raw = asRecord(item);
        const role = textOf(raw.role) || textOf(raw.type) || (eligible
            ? (raw.seat_enabled ? 'designer' : 'manager')
            : 'excluded');
        const fallbackLabel = eligible
            ? (raw.seat_enabled ? '有效席位' : '有效管理角色')
            : (EVENT_TYPE_LABELS[role] || '除外项');
        const userId = numberOf(raw.user_id, 0);
        return {
            user_id: userId > 0 ? userId : null,
            nickname: textOf(raw.nickname),
            role,
            role_label: textOf(raw.role_label) || EVENT_TYPE_LABELS[role] || fallbackLabel,
            reason: textOf(raw.reason) || textOf(raw.message)
                || (eligible ? '仍具备有效席位或任命' : '不在本次恢复范围'),
        };
    });
}

function normalizeOperation(value: unknown): OrganizationOperation {
    const raw = asRecord(value);
    return {
        operation_id: textOf(raw.operation_id),
        organization_id: numberOf(raw.organization_id),
        action: textOf(raw.action),
        status: textOf(raw.status) || textOf(raw.state, 'processing'),
        business_no: textOf(raw.business_no),
        result: hasStructuredValue(parseJsonValue(raw.result))
            ? parseJsonValue(raw.result) as Record<string, unknown>
            : hasStructuredValue(raw.data) ? raw.data as Record<string, unknown> : undefined,
        error: raw.error == null ? undefined : textOf(raw.error),
        created_at: textOf(raw.created_at),
        updated_at: textOf(raw.updated_at),
    };
}

function normalizeEventPage(value: unknown): OrganizationEventPage {
    const raw = asRecord(value);
    const list = asArray<unknown>(raw.list).map(item => {
        const event = asRecord(item);
        const before = parseJsonValue(event.before);
        const after = parseJsonValue(event.after);
        const actorType = textOf(event.actor_type, 'platform');
        return {
            id: numberOf(event.id),
            organization_id: numberOf(event.organization_id),
            business_no: textOf(event.business_no),
            operation_id: textOf(event.operation_id),
            event_type: textOf(event.event_type) || textOf(event.action_type),
            actor_id: numberOf(event.actor_id),
            actor_name: textOf(event.actor_name) || textOf(event.operator_name),
            actor_type: (actorType === 'organization' || actorType === 'system' ? actorType : 'platform') as OrganizationEvent['actor_type'],
            target_type: textOf(event.target_type),
            target_id: textOf(event.target_id),
            target_user_id: numberOf(event.target_user_id, 0) > 0 ? numberOf(event.target_user_id) : null,
            reason: textOf(event.reason),
            before: hasStructuredValue(before) ? before : undefined,
            after: hasStructuredValue(after) ? after : undefined,
            result: textOf(event.result, 'success'),
            source: textOf(event.source) || actorType || 'platform',
            created_at: textOf(event.created_at),
        };
    });
    return {
        list,
        total: numberOf(raw.total, list.length),
        page: numberOf(raw.page, 1),
        page_size: numberOf(raw.page_size, 20),
    };
}

const EVENT_FILTER_ALIASES: Record<string, string> = {
    onboarding: 'organization_onboard',
    owner_change: 'organization_owner_change',
    policy: 'organization_policy_update',
    permission_revoke: 'organization_permission_revoke',
    authorization: 'organization_authorization_change',
};

function dateBoundary(value: string | undefined, endExclusive: boolean): string | undefined {
    if (!value || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return value;
    const timestamp = Date.parse(`${value}T00:00:00Z`);
    if (!Number.isFinite(timestamp) || new Date(timestamp).toISOString().slice(0, 10) !== value) return value;
    const day = endExclusive ? new Date(timestamp + 86400000).toISOString().slice(0, 10) : value;
    return `${day}T00:00:00+08:00`;
}

function eventQuery(params: {
    organization_id?: string;
    page?: number;
    page_size?: number;
    from?: string;
    to?: string;
    business_no?: string;
    actor_id?: string;
    event_type?: string;
}): Record<string, unknown> {
    const query: Record<string, unknown> = {};
    if (params.organization_id) query.organization_id = params.organization_id;
    if (params.page !== undefined) query.page = params.page;
    if (params.page_size !== undefined) query.page_size = params.page_size;
    if (params.from) query.from = dateBoundary(params.from, false);
    if (params.to) query.to = dateBoundary(params.to, true);
    if (params.business_no) query.business_no = params.business_no;
    if (params.actor_id) query.actor_id = params.actor_id;
    if (params.event_type) {
        query.event_type = params.event_type;
        query.type = EVENT_FILTER_ALIASES[params.event_type] || params.event_type;
    }
    return query;
}

function normalizeOnboardingPreview(value: unknown): OrganizationOnboardingPreview {
    const raw = asRecord(value);
    const organization = normalizeSummary(raw.organization);
    const rawSeat = raw.seat_effect;
    let seatEffect: OrganizationOnboardingPreview['seat_effect'];
    if (rawSeat && typeof rawSeat === 'object' && !Array.isArray(rawSeat)) {
        const seat = asRecord(rawSeat);
        const usedBefore = numberOf(seat.used_before);
        const usedAfter = numberOf(seat.used_after);
        seatEffect = {
            used_before: usedBefore,
            used_after: usedAfter,
            limit: numberOf(seat.limit, organization.seat_limit || 10),
            occupies_seat: seat.occupies_seat == null ? usedAfter > usedBefore : Boolean(seat.occupies_seat),
        };
    } else {
        const usedAfter = numberOf(rawSeat ?? raw.used_seats);
        const limit = numberOf(raw.seat_limit, organization.seat_limit || 10);
        seatEffect = {
            used_before: 0,
            used_after: usedAfter,
            limit,
            occupies_seat: usedAfter > 0,
        };
    }
    return {
        preview_token: textOf(raw.preview_token),
        preview_version: (raw.preview_version ?? '') as PreviewVersion,
        organization,
        owner: normalizeCandidate(raw.owner),
        policy: normalizePolicy(raw.policy),
        management_mode: textOf(raw.management_mode, 'management_only') === 'dual' ? 'dual' : 'management_only',
        seat_effect: seatEffect,
        can_commit: Boolean(raw.can_commit),
        reasons: asArray<unknown>(raw.reasons).map(item => textOf(item)).filter(Boolean),
    };
}

function normalizePermissionPreview(value: unknown): OrganizationPermissionPreview {
    const raw = asRecord(value);
    const permission = textOf(raw.permission) as GrantablePermission;
    return {
        permission,
        policy_version: numberOf(raw.policy_version),
        preview_version: (raw.preview_version ?? '') as PreviewVersion,
        affected: asArray<unknown>(raw.affected).map(item => {
            const row = asRecord(item);
            return {
                user_id: numberOf(row.user_id),
                nickname: textOf(row.nickname),
                group_id: row.group_id == null ? null : numberOf(row.group_id),
                group_name: textOf(row.group_name),
                permission: GRANTABLE_PERMISSIONS.has(textOf(row.permission) as GrantablePermission)
                    ? textOf(row.permission) as GrantablePermission
                    : permission,
                version: numberOf(row.version),
            };
        }),
    };
}

function normalizeOwnerChangePreview(
    value: unknown,
    input: { replacement_supervisor_user_id?: number },
): OrganizationOwnerChangePreview {
    const raw = asRecord(value);
    const conflictType = textOf(raw.conflict_type) === 'supervisor_role' ? 'supervisor_role' : '';
    const requiredReplacement = Boolean(raw.required_replacement_supervisor ?? raw.requires_replacement_supervisor)
        || conflictType === 'supervisor_role';
    const impact = asRecord(raw.impact);
    return {
        preview_version: (raw.preview_version ?? '') as PreviewVersion,
        expected_organization_version: numberOf(
            raw.expected_organization_version,
            numberOf(raw.organization_version),
        ),
        old_owner: normalizeOwner(raw.old_owner),
        new_owner: normalizeCandidate(raw.new_owner),
        conflict_type: conflictType,
        required_replacement_supervisor: requiredReplacement,
        can_commit: Boolean(raw.can_commit)
            && (!requiredReplacement || numberOf(input.replacement_supervisor_user_id) > 0),
        reasons: asArray<unknown>(raw.reasons).map(item => textOf(item)).filter(Boolean),
        impact: {
            old_owner_keeps_seat: impact.old_owner_keeps_seat == null
                ? !impact.seat_changed
                : Boolean(impact.old_owner_keeps_seat),
            old_owner_keeps_group: impact.old_owner_keeps_group == null
                ? impact.personal_group_preserved == null
                    ? Boolean(impact.old_owner_keeps_personal_business)
                    : Boolean(impact.personal_group_preserved)
                : Boolean(impact.old_owner_keeps_group),
            old_owner_keeps_customers: impact.old_owner_keeps_customers == null
                ? !impact.customer_owner_changed
                : Boolean(impact.old_owner_keeps_customers),
            new_owner_occupies_seat: Boolean(impact.new_owner_occupies_seat),
        },
    };
}

function normalizeStatusPreview(value: unknown): OrganizationStatusPreview {
    const raw = asRecord(value);
    const impact = asRecord(raw.impact);
    return {
        enabled: Boolean(raw.enabled),
        expected_organization_version: numberOf(raw.expected_organization_version),
        preview_version: (raw.preview_version ?? '') as PreviewVersion,
        impact: {
            active_people: numberOf(impact.active_people),
            enabled_seats: numberOf(impact.enabled_seats),
            inflight_consultations: numberOf(impact.inflight_consultations),
            active_roles: numberOf(impact.active_roles ?? impact.appointments),
        },
        eligible_on_resume: normalizeStatusPeople(raw.eligible_on_resume, true),
        exclusions: normalizeStatusPeople(raw.exclusions, false),
    };
}

function normalizeAuthorizationPreview(value: unknown): OrganizationAuthorizationPreview {
    const raw = asRecord(value);
    const previous = normalizeSummary(raw.previous);
    const next = normalizeSummary(raw.next);
    return {
        expected_organization_version: numberOf(raw.expected_organization_version),
        preview_version: (raw.preview_version ?? '') as PreviewVersion,
        previous: {
            starts_at: previous.starts_at,
            expires_at: previous.expires_at,
            purchased_seats: previous.purchased_seats,
            seat_limit: previous.seat_limit,
        },
        next: {
            starts_at: next.starts_at,
            expires_at: next.expires_at,
            purchased_seats: next.purchased_seats,
            seat_limit: next.seat_limit,
        },
        used_seats: numberOf(raw.used_seats, previous.used_seats),
        remaining_seats: numberOf(raw.remaining_seats, next.remaining_seats),
        capacity_delta: numberOf(raw.capacity_delta ?? raw.purchased_delta, next.purchased_seats - previous.purchased_seats),
        expired_independent_roles_stay_expired: Boolean(raw.expired_independent_roles_stay_expired ?? raw.expired_roles_stay_expired ?? true),
    };
}

function normalizeRosterPage(value: unknown): OrganizationRosterPage {
    const raw = asRecord(value);
    const summary = normalizeRosterSummary(raw.summary);
    const list = asArray<unknown>(raw.list).map(normalizeRosterItem);
    const counts = asRecord(raw.counts);
    return {
        summary,
        list,
        total: numberOf(raw.total, list.length),
        page: numberOf(raw.page, 1),
        page_size: numberOf(raw.page_size, 20),
        counts: {
            all: numberOf(counts.all),
            active: numberOf(counts.active),
            disabled: numberOf(counts.disabled),
            pending_binding: numberOf(counts.pending_binding),
        },
    };
}

let fallbackSequence = 0;

/** Stable per draft/retry. Repeated clicks reuse the same key; editing creates a new one. */
export function newOrganizationOperationId(prefix = 'org'): string {
    const cryptoValue = globalThis.crypto?.randomUUID?.();
    if (cryptoValue) return `${prefix}-${cryptoValue}`.slice(0, 64);
    fallbackSequence += 1;
    return `${prefix}-${Date.now().toString(36)}-${fallbackSequence.toString(36)}`.slice(0, 64);
}

export const getOrganizationGovernanceList = async (params: OrganizationListQuery = {}): Promise<OrganizationGovernanceList> => {
    const raw = asRecord(dataOf(await get<unknown>(`${base}/organizations`, params)));
    const list = asArray<unknown>(raw.list).map(normalizeSummary);
    const counts = asRecord(raw.counts);
    return {
        list,
        total: numberOf(raw.total),
        page: numberOf(raw.page, 1),
        page_size: numberOf(raw.page_size, 20),
        counts: {
            all: numberOf(counts.all),
            active: numberOf(counts.active),
            not_started: numberOf(counts.not_started),
            expired: numberOf(counts.expired),
            disabled: numberOf(counts.disabled),
            full: numberOf(counts.full),
            unlimited: numberOf(counts.unlimited),
            available: counts.available == null ? undefined : numberOf(counts.available),
        },
    };
};

export const getOrganizationGovernanceDetail = async (id: number): Promise<OrganizationGovernanceDetail> => {
    const raw = asRecord(dataOf(await get<unknown>(`${base}/organizations/${id}`)));
    const organization = normalizeSummary(raw.organization);
    return {
        organization,
        owner: normalizeOwner(raw.owner ?? organization.owner),
        policy: normalizePolicy(raw.policy),
        groups: asArray<unknown>(raw.groups).map(normalizeGroup),
        roster_summary: normalizeRosterSummary(raw.roster_summary),
        inflight_consultations: numberOf(raw.inflight_consultations),
        migration: normalizeMigration(raw.migration),
    };
};

export const getOrganizationCandidate = async (userId: number): Promise<OrganizationCandidate> =>
    normalizeCandidate(dataOf(await get<unknown>(`${base}/users/${userId}/candidate`)));

export const previewOrganizationOnboarding = async (input: OrganizationOnboardingInput): Promise<OrganizationOnboardingPreview> =>
    normalizeOnboardingPreview(dataOf(await post<unknown>(`${base}/onboarding/preview`, input)));

export const commitOrganizationOnboarding = async (input: OrganizationOnboardingInput): Promise<OrganizationOnboardingResult> => {
    const raw = normalizeOperationResult(dataOf(await post<unknown>(`${base}/onboarding/commit`, input)));
    return {
        organization_id: numberOf(raw.organization_id),
        appointment_id: raw.appointment_id == null ? undefined : numberOf(raw.appointment_id),
        business_no: textOf(raw.business_no),
        operation_id: textOf(raw.operation_id) || textOf(input.operation_id),
        result: raw,
    };
};

export const getOrganizationPolicy = async (organizationId: number): Promise<OrganizationPolicy> =>
    normalizePolicy(dataOf(await get<unknown>(`${base}/organizations/${organizationId}/policy`)));

export const updateOrganizationPolicy = async (
    organizationId: number,
    input: {
        expected_version: number;
        owner_permissions: ManagementPermission[];
        supervisor_permissions: GrantablePermission[];
        organization_management: boolean;
        reason: string;
        operation_id: string;
    },
): Promise<{ policy: OrganizationPolicy; affected_supervisors: OrganizationPermissionAffect[] }> => {
    const raw = unwrapOperation(dataOf(await put<unknown>(`${base}/organizations/${organizationId}/policy`, input)));
    const affected = Array.isArray(raw.affected_supervisors)
        ? raw.affected_supervisors as OrganizationPermissionAffect[]
        : asArray<unknown>(raw.affected_supervisor_user_ids).map(item => ({
            user_id: numberOf(item),
            nickname: '',
            version: 0,
        }));
    return { policy: normalizePolicy(raw.policy), affected_supervisors: affected };
};

export const previewOrganizationPermissionRevoke = async (
    organizationId: number,
    permission: GrantablePermission,
    expectedPolicyVersion: number,
): Promise<OrganizationPermissionPreview> =>
    normalizePermissionPreview(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/permissions/preview-revoke`, {
        permission, expected_policy_version: expectedPolicyVersion,
    })));

export const revokeOrganizationPermission = async (
    organizationId: number,
    input: {
        permission: GrantablePermission;
        expected_policy_version: number;
        preview_version: PreviewVersion;
        reason: string;
        operation_id: string;
    },
): Promise<{ policy: OrganizationPolicy; revoked_count: number; affected_user_ids: number[] }> => {
    const raw = unwrapOperation(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/permissions/revoke`, input)));
    return {
        policy: normalizePolicy(raw.policy),
        revoked_count: numberOf(raw.revoked_count, asArray(raw.affected_user_ids).length),
        affected_user_ids: asArray<unknown>(raw.affected_user_ids).map(item => numberOf(item)),
    };
};

export const previewOrganizationOwnerChange = async (
    organizationId: number,
    input: { new_owner_user_id: number; expected_organization_version: number; replacement_supervisor_user_id?: number },
): Promise<OrganizationOwnerChangePreview> =>
    normalizeOwnerChangePreview(
        dataOf(await post<unknown>(`${base}/organizations/${organizationId}/owner/change/preview`, input)),
        input,
    );

export const changeOrganizationOwner = async (
    organizationId: number,
    input: {
        new_owner_user_id: number;
        expected_organization_version: number;
        preview_version: PreviewVersion;
        replacement_supervisor_user_id?: number;
        reason: string;
        operation_id: string;
    },
): Promise<{ organization_version: number; operation_id: string; business_no: string }> => {
    const raw = normalizeOperationResult(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/owner/change`, input)));
    return {
        organization_version: numberOf(raw.organization_version, input.expected_organization_version + 1),
        operation_id: textOf(raw.operation_id) || input.operation_id,
        business_no: textOf(raw.business_no),
    };
};

export const previewOrganizationStatusChange = async (
    organizationId: number,
    enabled: boolean,
): Promise<OrganizationStatusPreview> =>
    normalizeStatusPreview(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/status/preview`, { enabled })));

export const changeOrganizationStatus = async (
    organizationId: number,
    input: {
        enabled: boolean;
        expected_organization_version: number;
        preview_version: PreviewVersion;
        reason: string;
        operation_id: string;
    },
): Promise<{ organization_version: number; operation_id: string; business_no: string }> => {
    const raw = normalizeOperationResult(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/status`, input)));
    return {
        organization_version: numberOf(raw.organization_version, input.expected_organization_version + 1),
        operation_id: textOf(raw.operation_id) || input.operation_id,
        business_no: textOf(raw.business_no),
    };
};

export const previewOrganizationAuthorization = async (
    organizationId: number,
    input: {
        starts_at: string;
        expires_at: string;
        purchased_seats?: number;
        expected_purchased_seats?: number;
        reason: string;
    },
): Promise<OrganizationAuthorizationPreview> =>
    normalizeAuthorizationPreview(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/authorization/preview`, input)));

export const commitOrganizationAuthorization = async (
    organizationId: number,
    input: {
        starts_at: string;
        expires_at: string;
        purchased_seats?: number;
        expected_purchased_seats?: number;
        expected_organization_version: number;
        preview_version: PreviewVersion;
        reason: string;
        operation_id: string;
    },
): Promise<{ organization: OrganizationGovernanceSummary; operation_id: string; business_no: string }> => {
    const raw = normalizeOperationResult(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/authorization/commit`, input)));
    return {
        organization: normalizeSummary(raw.organization ?? raw.next),
        operation_id: textOf(raw.operation_id) || input.operation_id,
        business_no: textOf(raw.business_no),
    };
};

export const getOrganizationRoster = async (
    organizationId: number,
    params: {
        page?: number;
        page_size?: number;
        group_id?: number | '';
        role?: string;
        pending_binding?: boolean;
        employment_status?: string;
    } = {},
): Promise<OrganizationRosterPage> => {
    const request = { ...params };
    if (request.role === 'designer') request.role = 'member';
    return normalizeRosterPage(dataOf(await get<unknown>(
        `${base}/organizations/${organizationId}/roster`, request,
    )));
};

export const setOrganizationMemberSeat = async (
    organizationId: number,
    userId: number,
    input: { enabled: boolean; expected_version: number; reason: string; operation_id: string },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/members/${userId}/seat`, input,
    ))) as { operation_id: string; business_no: string };

export const setOrganizationMemberEmployment = async (
    organizationId: number,
    userId: number,
    input: { status: 'active' | 'disabled'; expected_version: number; reason: string; operation_id: string },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/members/${userId}/employment`, input,
    ))) as { operation_id: string; business_no: string };

export const setOrganizationMemberGroup = async (
    organizationId: number,
    userId: number,
    input: { group_id: number | null; expected_version: number; reason: string; operation_id: string },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/members/${userId}/group`, input,
    ))) as { operation_id: string; business_no: string };

export const setOrganizationAppointment = async (
    organizationId: number,
    input: {
        user_id: number;
        role: 'supervisor';
        group_id: number;
        permissions: GrantablePermission[];
        expires_at: string;
        expected_version: number;
        reason: string;
        operation_id: string;
    },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/appointments`, input,
    ))) as { operation_id: string; business_no: string };

export const revokeOrganizationAppointment = async (
    organizationId: number,
    appointmentId: number,
    input: {
        expected_appointment_version: number;
        expected_organization_version: number;
        reason: string;
        operation_id: string;
    },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/appointments/${appointmentId}/revoke`, input,
    ))) as { operation_id: string; business_no: string };

export const saveOrganizationAdvisorEvidence = async (
    organizationId: number,
    input: {
        user_id: number;
        management_user_id: number;
        source_type: string;
        source_id: string;
        reason: string;
        operation_id: string;
    },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/organizations/${organizationId}/advisor-evidence`, input,
    ))) as { operation_id: string; business_no: string };

export const setOrganizationPersonalCRMConsent = async (
    userId: number,
    input: { requested: boolean; reason: string; operation_id: string },
): Promise<{ operation_id: string; business_no: string }> =>
    normalizeOperationResult(dataOf(await post<unknown>(
        `${base}/users/${userId}/personal-crm-consent`, input,
    ))) as { operation_id: string; business_no: string };

export const createOrganizationGroup = async (
    organizationId: number,
    input: { name: string; reason: string; operation_id: string },
): Promise<OrganizationGroup> => {
    const raw = unwrapOperation(dataOf(await post<unknown>(`${base}/organizations/${organizationId}/groups`, input)));
    const group = normalizeGroup(raw.group && typeof raw.group === 'object' ? raw.group : raw);
    return {
        ...group,
        organization_id: group.organization_id || organizationId,
        name: group.name || input.name,
        version: group.version || 1,
    };
};

export const updateOrganizationGroup = async (
    organizationId: number,
    groupId: number,
    input: { name: string; expected_version: number; reason: string; operation_id: string },
): Promise<OrganizationGroup> => {
    const raw = unwrapOperation(dataOf(await patch<unknown>(`${base}/organizations/${organizationId}/groups/${groupId}`, input)));
    return normalizeGroup({
        ...raw,
        id: raw.id ?? raw.group_id ?? groupId,
        organization_id: raw.organization_id ?? organizationId,
        name: raw.name ?? input.name,
        version: raw.version ?? input.expected_version + 1,
    });
};

export const getOrganizationEvents = async (
    organizationId: number,
    params: {
        page?: number;
        page_size?: number;
        from?: string;
        to?: string;
        business_no?: string;
        actor_id?: string;
        event_type?: string;
    } = {},
): Promise<OrganizationEventPage> =>
    normalizeEventPage(dataOf(await get<unknown>(`${base}/organizations/${organizationId}/events`, eventQuery(params))));

export const getAllOrganizationEvents = async (params: {
    organization_id?: string;
    page?: number;
    page_size?: number;
    from?: string;
    to?: string;
    business_no?: string;
    actor_id?: string;
    event_type?: string;
} = {}): Promise<OrganizationEventPage> =>
    normalizeEventPage(dataOf(await get<unknown>(`${base}/events`, eventQuery(params))));

export const getOrganizationOperation = async (operationId: string): Promise<OrganizationOperation> =>
    normalizeOperation(dataOf(await get<unknown>(`${base}/operations/${encodeURIComponent(operationId)}`)));

export interface OrganizationMigrationConflict {
    type: string;
    message: string;
    user_ids?: number[];
    group_names?: string[];
    binding_ids?: string[];
}

export interface OrganizationMigrationPreview {
    organization_id: number;
    from_state: string;
    can_apply: boolean;
    active_people: number;
    enabled_seats: number;
    groups: Array<{ name: string; member_ids: number[]; supervisor_id: number }>;
    conflicts: OrganizationMigrationConflict[];
    first_owner_changes: number;
    binding_changes: number;
    preview_hash: string;
    diff: string[];
}

export const previewOrganizationMigration = async (organizationId: number): Promise<OrganizationMigrationPreview> => {
    const raw = asRecord(dataOf(await get<unknown>(`${base}/migrations/organizations/${organizationId}/preview`)));
    return {
        organization_id: numberOf(raw.organization_id, organizationId),
        from_state: textOf(raw.from_state),
        can_apply: Boolean(raw.can_apply),
        active_people: numberOf(raw.active_people),
        enabled_seats: numberOf(raw.enabled_seats),
        groups: asArray<unknown>(raw.groups).map(item => {
            const group = asRecord(item);
            return {
                name: textOf(group.name),
                member_ids: asArray<unknown>(group.member_ids).map(member => numberOf(member)),
                supervisor_id: numberOf(group.supervisor_id),
            };
        }),
        conflicts: asArray<unknown>(raw.conflicts).map(item => {
            const conflict = asRecord(item);
            return {
                type: textOf(conflict.type),
                message: textOf(conflict.message),
                user_ids: asArray<unknown>(conflict.user_ids).map(member => numberOf(member)),
                group_names: asArray<unknown>(conflict.group_names).map(name => textOf(name)),
                binding_ids: asArray<unknown>(conflict.binding_ids).map(id => textOf(id)),
            };
        }),
        first_owner_changes: numberOf(raw.first_owner_changes),
        binding_changes: numberOf(raw.binding_changes),
        preview_hash: textOf(raw.preview_hash),
        diff: asArray<unknown>(raw.diff).map(item => textOf(item)),
    };
};

export const applyOrganizationMigration = async (organizationId: number): Promise<OrganizationMigrationPreview> => {
    const response = await post<unknown>(`${base}/migrations/organizations/${organizationId}/apply`);
    return previewOrganizationMigrationFromData(response.data, organizationId);
};

function previewOrganizationMigrationFromData(value: unknown, organizationId: number): OrganizationMigrationPreview {
    const raw = asRecord(value);
    return {
        organization_id: numberOf(raw.organization_id, organizationId),
        from_state: textOf(raw.from_state),
        can_apply: Boolean(raw.can_apply),
        active_people: numberOf(raw.active_people),
        enabled_seats: numberOf(raw.enabled_seats),
        groups: asArray<unknown>(raw.groups).map(item => {
            const group = asRecord(item);
            return {
                name: textOf(group.name),
                member_ids: asArray<unknown>(group.member_ids).map(member => numberOf(member)),
                supervisor_id: numberOf(group.supervisor_id),
            };
        }),
        conflicts: asArray<unknown>(raw.conflicts).map(item => {
            const conflict = asRecord(item);
            return {
                type: textOf(conflict.type),
                message: textOf(conflict.message),
                user_ids: asArray<unknown>(conflict.user_ids).map(member => numberOf(member)),
                group_names: asArray<unknown>(conflict.group_names).map(name => textOf(name)),
                binding_ids: asArray<unknown>(conflict.binding_ids).map(id => textOf(id)),
            };
        }),
        first_owner_changes: numberOf(raw.first_owner_changes),
        binding_changes: numberOf(raw.binding_changes),
        preview_hash: textOf(raw.preview_hash),
        diff: asArray<unknown>(raw.diff).map(item => textOf(item)),
    };
}
