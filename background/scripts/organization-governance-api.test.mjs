import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';
import ts from 'typescript';

const sourcePath = fileURLToPath(new URL('../src/api/organizationGovernance.ts', import.meta.url));

function apiEnvironment() {
    const calls = [];
    const handlers = new Map();
    const key = (method, url) => `${method} ${url}`;
    const respond = async (method, url, payload) => {
        calls.push({ method, url, payload });
        const handler = handlers.get(key(method, url));
        if (!handler) throw new Error(`Unexpected request: ${method} ${url}`);
        const data = typeof handler === 'function' ? await handler(payload) : handler;
        return { code: 0, data };
    };
    const request = {
        get: (url, params) => respond('get', url, params),
        post: (url, body) => respond('post', url, body),
        put: (url, body) => respond('put', url, body),
        patch: (url, body) => respond('patch', url, body),
    };
    const source = fs.readFileSync(sourcePath, 'utf8');
    const code = ts.transpileModule(source, {
        compilerOptions: {
            module: ts.ModuleKind.CommonJS,
            target: ts.ScriptTarget.ES2020,
            esModuleInterop: true,
        },
    }).outputText;
    const module = { exports: {} };
    vm.runInNewContext(code, {
        module,
        exports: module.exports,
        console,
        URLSearchParams,
        require(name) {
            if (name === '../utils/request') return request;
            throw new Error(`Unexpected import ${name}`);
        },
    }, { filename: sourcePath });
    return {
        api: module.exports,
        calls,
        on(method, url, data) {
            handlers.set(key(method, url), data);
            return this;
        },
    };
}

const base = '/api/v1/management/organization-governance';
const owner = {
    user_id: 50, nickname: '周院长', phone_masked: '138****0000', title: '院长',
};
const summary = (overrides = {}) => ({
    id: 15, name: '甲机构', enabled: true,
    starts_at: '2026-12-01T00:00:00+08:00', expires_at: '2027-12-01T00:00:00+08:00',
    note: '平台备注', unlimited_seats: false, purchased_seats: 5, seat_limit: 15,
    used_seats: 8, remaining_seats: 7, actual_people: 10, status: 'active',
    governance_version: 7, governance_state: 'canonical', migration_status: 'canonical',
    owner, created_at: '2026-11-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
});

test('organization API normalizes list/detail/candidate and flat onboarding preview/commit responses', async () => {
    const env = apiEnvironment();
    env.on('get', `${base}/organizations`, {
        list: [summary()], total: 1, page: 1, page_size: 20,
        counts: { all: 1, active: 1, not_started: 0, expired: 0, disabled: 0, full: 0, unlimited: 0, available: 1 },
    });
    env.on('get', `${base}/organizations/15`, {
        organization: summary(),
        owner,
        policy: {
            organization_id: 15, version: 4,
            owner_permissions: ['view', 'approve', 'organization_manage'],
            supervisor_permissions: ['view', 'approve'], organization_management: true,
        },
        groups: [{ id: 11, organization_id: 15, name: '一组', version: 2, member_count: 4 }],
        roster_summary: {
            active_people: 10, enabled_seats: 8, seat_limit: 15, remaining_seats: 7,
            advisor_ready: 5, pending_binding: 1, disabled_people: 2, management_people: 3,
        },
        inflight_consultations: 3,
        migration: {
            from_state: 'legacy_review', can_apply: false,
            conflicts: [{ type: 'duplicate_owner', message: '重复负责人' }],
        },
    });
    env.on('get', `${base}/users/70/candidate`, {
        user_id: 70, nickname: '乙账号', phone_masked: '139****0000', title: '设计师',
        certified: true, user_type: 'miniprogram', status: 'active',
        can_management_only: true, can_dual: true, version: 2,
    });
    env.on('post', `${base}/onboarding/preview`, {
        preview_token: 'preview-token', preview_version: 'abcdef0123456789',
        organization: summary({ id: 0, name: '新机构', status: 'not_started', used_seats: 1, seat_limit: 10 }),
        owner: { user_id: 70, nickname: '乙账号', phone_masked: '139****0000', certified: true },
        policy: {
            version: 1, owner_permissions: ['view', 'remind', 'organization_manage'],
            supervisor_permissions: ['view', 'remind'], organization_management: true,
        },
        management_mode: 'dual', seat_effect: 1, used_seats: 1, seat_limit: 10,
        can_commit: true, reasons: [],
    });
    env.on('post', `${base}/onboarding/commit`, {
        operation_id: 'onboard-op-0001', organization_id: 91, state: 'succeeded',
        business_no: 'ORG-onboard-op-0001',
        data: { organization_id: 91, appointment_id: 301, operation_id: 'onboard-op-0001' },
    });

    const list = await env.api.getOrganizationGovernanceList({ id: '15', page: 1, page_size: 20 });
    assert.equal(list.list[0].migration_status, 'ready');
    assert.equal(list.list[0].owner.nickname, '周院长');
    assert.equal(list.counts.available, 1);

    const detail = await env.api.getOrganizationGovernanceDetail(15);
    assert.deepEqual(Array.from(detail.policy.supervisor_permissions), ['approve']);
    assert.equal(detail.migration.status, 'legacy_review');
    assert.deepEqual(Array.from(detail.migration.conflicts), ['重复负责人']);

    const candidate = await env.api.getOrganizationCandidate(70);
    assert.equal(candidate.current_affiliations.length, 0);
    assert.equal(candidate.can_manage_only, true);
    assert.equal(candidate.can_dual, true);

    const preview = await env.api.previewOrganizationOnboarding({
        name: '新机构', starts_at: '2027-01-01T00:00:00+08:00',
        expires_at: '2028-01-01T00:00:00+08:00', note: '', owner_user_id: 70,
        management_mode: 'dual',
        policy: { version: 0, owner_permissions: ['view', 'remind'], supervisor_permissions: ['remind'], organization_management: false },
    });
    assert.deepEqual({ ...preview.seat_effect }, { used_before: 0, used_after: 1, limit: 10, occupies_seat: true });
    assert.equal(preview.preview_version, 'abcdef0123456789');
    assert.deepEqual(Array.from(preview.policy.supervisor_permissions), ['remind']);

    const committed = await env.api.commitOrganizationOnboarding({
        name: '新机构', starts_at: '2027-01-01T00:00:00+08:00',
        expires_at: '2028-01-01T00:00:00+08:00', note: '', owner_user_id: 70,
        management_mode: 'dual',
        policy: { version: 0, owner_permissions: ['view'], supervisor_permissions: [], organization_management: false },
        preview_token: 'preview-token', operation_id: 'onboard-op-0001',
    });
    assert.equal(committed.organization_id, 91);
    assert.equal(committed.appointment_id, 301);
    assert.equal(committed.business_no, 'ORG-onboard-op-0001');
});

test('organization API unwraps operation envelopes and normalizes preview/commit impact fields', async () => {
    const env = apiEnvironment();
    env.on('put', `${base}/organizations/15/policy`, {
        operation_id: 'policy-op-01', organization_id: 15, state: 'succeeded', business_no: 'ORG-policy-op-01',
        data: {
            policy: {
                organization_id: 15, version: 5,
                owner_permissions: ['view', 'assign'],
                supervisor_permissions: ['view', 'assign'], organization_management: false,
            },
            affected_supervisor_user_ids: [71],
        },
    });
    env.on('post', `${base}/organizations/15/permissions/preview-revoke`, {
        permission: 'transfer', policy_version: 4, preview_version: 'revoke-preview-hash',
        affected: [{ user_id: 71, nickname: '二组主管', version: 3, kept_permissions: ['view', 'remind'] }],
    });
    env.on('post', `${base}/organizations/15/permissions/revoke`, {
        operation_id: 'revoke-op-01', organization_id: 15, state: 'succeeded', business_no: 'ORG-revoke-op-01',
        data: {
            policy: {
                organization_id: 15, version: 5,
                owner_permissions: ['view', 'assign'],
                supervisor_permissions: ['view'], organization_management: false,
            },
            revoked_count: 1, affected_user_ids: [71],
        },
    });
    env.on('post', `${base}/organizations/15/owner/change/preview`, body => ({
        expected_organization_version: 7, preview_version: 'owner-preview-hash',
        old_owner: owner,
        new_owner: { user_id: 70, nickname: '乙账号', certified: true, can_manage_only: true, can_dual: true, version: 2 },
        conflict_type: 'supervisor_role', conflict_group_id: 12, conflict_group_name: '二组',
        requires_replacement_supervisor: true, can_commit: true, reasons: [],
        impact: {
            customer_owner_changed: false, seat_changed: false, certification_changed: false,
            personal_group_preserved: true, old_owner_keeps_personal_business: true,
        },
        requested_replacement: body.replacement_supervisor_user_id || 0,
    }));
    env.on('post', `${base}/organizations/15/owner/change`, body => ({
        operation_id: 'owner-op-0001', organization_id: 15, state: 'succeeded',
        business_no: 'ORG-owner-op-0001',
        data: { organization_id: 15, new_owner_user_id: body.new_owner_user_id, operation_id: 'owner-op-0001' },
    }));
    env.on('post', `${base}/organizations/15/status/preview`, {
        enabled: true, expected_organization_version: 7, preview_version: 'status-preview-hash',
        impact: { active_people: 9, enabled_seats: 8, inflight_consultations: 2, appointments: 3 },
        eligible_on_resume: [{ user_id: 51, nickname: '赵然', seat_enabled: true, appointment_expires_at: '2027-12-01T00:00:00Z' }],
        exclusions: [
            { user_id: 52, nickname: '周主管', type: 'employment_disabled', message: '人员停用保持关闭' },
            { type: 'organization_expired', message: '机构期限未覆盖当前时间，恢复不延期' },
        ],
    });
    env.on('post', `${base}/organizations/15/status`, {
        operation_id: 'status-op-01', organization_id: 15, state: 'succeeded', business_no: 'ORG-status-op-01',
        data: { organization_id: 15, enabled: true, operation_id: 'status-op-01' },
    });
    env.on('post', `${base}/organizations/15/authorization/preview`, {
        expected_organization_version: 7, preview_version: 'auth-preview-hash',
        previous: summary({ purchased_seats: 0, seat_limit: 10, used_seats: 8, remaining_seats: 2 }),
        next: summary({ purchased_seats: 5, seat_limit: 15, used_seats: 8, remaining_seats: 7 }),
        used_seats: 8, purchased_delta: 5, seat_limit: 15, remaining_seats: 7,
        expired_roles_stay_expired: true,
    });
    env.on('post', `${base}/organizations/15/authorization/commit`, {
        operation_id: 'auth-op-0001', organization_id: 15, state: 'succeeded', business_no: 'ORG-auth-op-0001',
        data: {
            organization_id: 15, previous: summary(), next: summary({ purchased_seats: 10, seat_limit: 20 }),
            operation_id: 'auth-op-0001',
        },
    });
    env.on('post', `${base}/organizations/15/members/51/seat`, {
        operation_id: 'seat-op-0001', organization_id: 15, state: 'succeeded', business_no: 'ORG-seat-op-0001',
        data: { user_id: 51, seat_enabled: true, operation_id: 'seat-op-0001' },
    });
    env.on('post', `${base}/organizations/15/groups`, {
        operation_id: 'group-op-0001', organization_id: 15, state: 'succeeded', business_no: 'ORG-group-op-0001',
        data: {
            group: { id: 19, organization_id: 15, name: '三组', enabled: true, version: 1 },
            operation_id: 'group-op-0001',
        },
    });
    env.on('patch', `${base}/organizations/15/groups/19`, {
        operation_id: 'rename-op-0001', organization_id: 15, state: 'succeeded', business_no: 'ORG-rename-op-0001',
        data: { group_id: 19, name: '新三组', operation_id: 'rename-op-0001' },
    });

    const policyResult = await env.api.updateOrganizationPolicy(15, {
        expected_version: 4, owner_permissions: ['view', 'assign'],
        supervisor_permissions: ['assign'], organization_management: false,
        reason: '岗位调整', operation_id: 'policy-op-01',
    });
    assert.equal(policyResult.policy.version, 5);
    assert.deepEqual(Array.from(policyResult.policy.supervisor_permissions), ['assign']);
    assert.deepEqual(Array.from(policyResult.affected_supervisors, item => item.user_id), [71]);

    const revokePreview = await env.api.previewOrganizationPermissionRevoke(15, 'transfer', 4);
    assert.equal(revokePreview.preview_version, 'revoke-preview-hash');
    assert.equal(revokePreview.affected[0].group_id, null);
    assert.equal(revokePreview.affected[0].group_name, '');
    assert.equal(revokePreview.affected[0].permission, 'transfer');

    const revoked = await env.api.revokeOrganizationPermission(15, {
        permission: 'transfer', expected_policy_version: 4, preview_version: 'revoke-preview-hash',
        reason: '岗位调整', operation_id: 'revoke-op-01',
    });
    assert.equal(revoked.revoked_count, 1);
    assert.deepEqual(Array.from(revoked.affected_user_ids), [71]);
    assert.equal(revoked.policy.version, 5);

    const ownerConflict = await env.api.previewOrganizationOwnerChange(15, {
        new_owner_user_id: 70, expected_organization_version: 7,
    });
    assert.equal(ownerConflict.conflict_type, 'supervisor_role');
    assert.equal(ownerConflict.required_replacement_supervisor, true);
    assert.equal(ownerConflict.can_commit, false);
    assert.equal(ownerConflict.impact.old_owner_keeps_customers, true);
    assert.equal(ownerConflict.impact.old_owner_keeps_group, true);

    const ownerResolved = await env.api.previewOrganizationOwnerChange(15, {
        new_owner_user_id: 70, expected_organization_version: 7, replacement_supervisor_user_id: 72,
    });
    assert.equal(ownerResolved.can_commit, true);
    const ownerCommit = await env.api.changeOrganizationOwner(15, {
        new_owner_user_id: 70, expected_organization_version: 7, preview_version: 'owner-preview-hash',
        replacement_supervisor_user_id: 72, reason: '工作调整', operation_id: 'owner-op-0001',
    });
    assert.equal(ownerCommit.organization_version, 8);
    assert.equal(ownerCommit.business_no, 'ORG-owner-op-0001');

    const statusPreview = await env.api.previewOrganizationStatusChange(15, true);
    assert.equal(statusPreview.impact.active_roles, 3);
    assert.equal(statusPreview.eligible_on_resume[0].role_label, '设计师');
    assert.equal(statusPreview.exclusions[0].role_label, '人员停用');
    assert.equal(statusPreview.exclusions[1].user_id, null);
    assert.equal(statusPreview.exclusions[1].role_label, '机构期限');
    const statusCommit = await env.api.changeOrganizationStatus(15, {
        enabled: true, expected_organization_version: 7, preview_version: 'status-preview-hash',
        reason: '整改完成', operation_id: 'status-op-01',
    });
    assert.equal(statusCommit.operation_id, 'status-op-01');

    const authorizationPreview = await env.api.previewOrganizationAuthorization(15, {
        starts_at: '2027-01-01T00:00:00+08:00', expires_at: '2028-01-01T00:00:00+08:00',
        purchased_seats: 5, expected_purchased_seats: 0, reason: '续期加购',
    });
    assert.equal(authorizationPreview.capacity_delta, 5);
    assert.equal(authorizationPreview.expired_independent_roles_stay_expired, true);
    assert.equal(authorizationPreview.next.seat_limit, 15);
    const authorizationCommit = await env.api.commitOrganizationAuthorization(15, {
        starts_at: '2027-01-01T00:00:00+08:00', expires_at: '2028-01-01T00:00:00+08:00',
        purchased_seats: 5, expected_purchased_seats: 0, expected_organization_version: 7,
        preview_version: 'auth-preview-hash', reason: '续期加购', operation_id: 'auth-op-0001',
    });
    assert.equal(authorizationCommit.organization.seat_limit, 20);
    assert.equal(authorizationCommit.business_no, 'ORG-auth-op-0001');

    const seatResult = await env.api.setOrganizationMemberSeat(15, 51, {
        enabled: true, expected_version: 3, reason: '恢复席位', operation_id: 'seat-op-0001',
    });
    assert.equal(seatResult.operation_id, 'seat-op-0001');
    assert.equal(seatResult.business_no, 'ORG-seat-op-0001');

    const createdGroup = await env.api.createOrganizationGroup(15, {
        name: '三组', reason: '新增小组', operation_id: 'group-op-0001',
    });
    assert.equal(createdGroup.id, 19);
    assert.equal(createdGroup.name, '三组');
    const renamedGroup = await env.api.updateOrganizationGroup(15, 19, {
        name: '新三组', expected_version: 1, reason: '更名', operation_id: 'rename-op-0001',
    });
    assert.equal(renamedGroup.id, 19);
    assert.equal(renamedGroup.name, '新三组');
    assert.equal(renamedGroup.version, 2);
});

test('organization API honors Go can_management_only=false without losing candidate conflict details', async () => {
    const env = apiEnvironment();
    env.on('get', `${base}/users/71/candidate`, {
        user_id: 71, nickname: '停用账号', phone_masked: '138****0071', title: '',
        certified: false, user_type: 'miniprogram', status: 'disabled',
        can_management_only: false, can_dual: false,
        conflict_organization_id: 15, conflict_reason: '账号已停用或不可用', version: 3,
    });

    const candidate = await env.api.getOrganizationCandidate(71);
    assert.equal(candidate.can_manage_only, false);
    assert.equal(candidate.can_dual, false);
    assert.equal(candidate.conflict_reason, '账号已停用或不可用');
});

test('organization API flattens roster CRM state, translates event query filters and preserves platform evidence', async () => {
    const env = apiEnvironment();
    env.on('get', `${base}/organizations/15/roster`, {
        summary: {
            active_people: 10, enabled_seats: 8, seat_limit: 15, remaining_seats: 7,
            advisor_ready: 5, pending_binding: 1, disabled_people: 2, management_people: 3,
        },
        list: [{
            user_id: 51, nickname: '赵然', phone_masked: '138****5100', title: '设计师',
            employment_status: 'active', seat_enabled: true,
            group: { id: 11, organization_id: 15, name: '一组', version: 1, member_count: 4 },
            roles: ['member'], certified: true,
            appointment: {
                id: 601, role: 'supervisor', group_id: 11, group_name: '一组',
                permissions: ['view', 'assign'], version: 3,
                expires_at: '2027-12-30T16:00:00Z', reason: '本组任命',
            },
            personal_crm: {
                requested: true, eligible: true, bound: false, reason: '',
                evidence_verified: true, evidence_source_type: 'contract', evidence_source_id: 'C-51',
            },
            version: 3,
        }, {
            user_id: 52, nickname: '周主管', phone_masked: '138****5200', title: '主管',
            employment_status: 'active', seat_enabled: false, group: null,
            roles: ['supervisor'], certified: false,
            personal_crm: { requested: false, eligible: false, bound: false, reason: '无设计席位' },
            version: 4,
        }],
        total: 2, page: 1, page_size: 20,
    });
    env.on('get', `${base}/organizations/15/events`, {
        list: [{
            id: 11, organization_id: 15, operation_id: 'revoke-op-11', business_no: 'ORG-REVOKE-11',
            actor_id: 9, actor_type: 'platform', source: 'platform',
            action_type: 'permission_revoked', target_type: 'appointment', target_id: '71', target_user_id: 71,
            reason: '岗位调整', before: ['view', 'transfer'], after: ['view'], result: 'success',
            created_at: '2026-12-31T10:00:00+08:00',
        }, {
            id: 12, organization_id: 15, operation_id: '', business_no: 'ORG-EMPTY',
            actor_id: 0, actor_type: 'system', source: 'system',
            action_type: 'organization_migration', target_type: 'organization', target_id: '15', target_user_id: 0,
            reason: '存量迁移', before: {}, after: null, result: 'success',
            created_at: '2026-12-31T10:01:00+08:00',
        }],
        total: 2, page: 1, page_size: 20,
    });
    env.on('get', `${base}/events`, {
        list: [], total: 0, page: 1, page_size: 20,
    });
    env.on('get', `${base}/operations/onboard-op-0001`, {
        operation_id: 'onboard-op-0001', actor_id: 9, action: 'organization_onboard',
        organization_id: 91, state: 'succeeded', business_no: 'ORG-onboard-op-0001',
        result: '{"organization_id":91,"appointment_id":301}',
        created_at: '2026-12-31T09:00:00Z', updated_at: '2026-12-31T09:00:01Z',
    });

    const roster = await env.api.getOrganizationRoster(15, {
        page: 1, page_size: 20, group_id: 11, role: 'designer',
        pending_binding: true, employment_status: 'active',
    });
    const rosterCall = env.calls.find(call => call.method === 'get' && call.url.endsWith('/roster'));
    assert.equal(rosterCall.payload.role, 'member');
    assert.equal(rosterCall.payload.pending_binding, true);
    assert.equal(roster.list[0].pending_binding, true);
    assert.equal(roster.list[0].personal_crm_requested, true);
    assert.equal(roster.list[0].evidence_verified, true);
    assert.equal(roster.list[0].evidence_source_type, 'contract');
    assert.equal(roster.list[0].evidence_source_id, 'C-51');
    assert.equal(roster.list[0].appointment.id, 601);
    assert.equal(roster.list[0].appointment.role, 'supervisor');
    assert.deepEqual(Array.from(roster.list[0].appointment.permissions), ['view', 'assign']);
    assert.equal(roster.list[1].pending_binding, false);
    assert.equal(roster.list[1].employment_status, 'active');
    assert.equal(roster.counts.all, 0);

    const events = await env.api.getOrganizationEvents(15, {
        page: 1, page_size: 20, from: '2026-12-01', to: '2026-12-31',
        business_no: 'ORG-REVOKE-11', actor_id: '9', event_type: 'onboarding',
    });
    const eventCall = env.calls.find(call => call.method === 'get' && call.url.endsWith('/organizations/15/events'));
    assert.equal(eventCall.payload.from, '2026-12-01T00:00:00+08:00');
    assert.equal(eventCall.payload.to, '2027-01-01T00:00:00+08:00');
    assert.equal(eventCall.payload.event_type, 'onboarding');
    assert.equal(eventCall.payload.type, 'organization_onboard');
    assert.equal(eventCall.payload.actor_id, '9');
    assert.equal(events.list[0].event_type, 'permission_revoked');
    assert.deepEqual(Array.from(events.list[0].before), ['view', 'transfer']);
    assert.equal(events.list[0].before !== undefined, true);
    assert.equal(events.list[1].before, undefined);
    assert.equal(events.list[1].after, undefined);
    assert.equal(events.list[1].source, 'system');

    await env.api.getAllOrganizationEvents({
        organization_id: '15', from: '2026-12-01', to: '2026-12-31',
        event_type: 'status', actor_id: '9',
    });
    const allEventCall = env.calls.find(call => call.method === 'get' && call.url === `${base}/events`);
    assert.equal(allEventCall.payload.organization_id, '15');
    assert.equal(allEventCall.payload.event_type, 'status');
    assert.equal(allEventCall.payload.type, 'status');

    await env.api.getOrganizationEvents(15, { event_type: 'permission_revoke' });
    const revokeEventCall = env.calls.filter(call => call.method === 'get' && call.url.endsWith('/organizations/15/events')).at(-1);
    assert.equal(revokeEventCall.payload.event_type, 'permission_revoke');
    assert.equal(revokeEventCall.payload.type, 'organization_permission_revoke');

    const operation = await env.api.getOrganizationOperation('onboard-op-0001');
    assert.equal(operation.status, 'succeeded');
    assert.deepEqual({ ...operation.result }, { organization_id: 91, appointment_id: 301 });
});

test('organization API maps supervisor, advisor evidence and personal CRM operations with operation ids', async () => {
    const env = apiEnvironment();
    env.on('post', `${base}/organizations/15/appointments`, {
        operation_id: 'appointment-op', state: 'succeeded', business_no: 'ORG-APPOINT-1',
        data: { appointment_id: 701, user_id: 51 },
    });
    env.on('post', `${base}/organizations/15/appointments/701/revoke`, {
        operation_id: 'revoke-op', state: 'succeeded', business_no: 'ORG-APPOINT-2',
    });
    env.on('post', `${base}/organizations/15/advisor-evidence`, {
        operation_id: 'evidence-op', state: 'succeeded', business_no: 'ORG-EVIDENCE-1',
    });
    env.on('post', `${base}/users/51/personal-crm-consent`, {
        operation_id: 'consent-op', state: 'succeeded', business_no: 'ORG-CONSENT-1',
    });
    const origin = '2027-12-31T23:59:00+08:00';
    const appointed = await env.api.setOrganizationAppointment(15, {
        user_id: 51, role: 'supervisor', group_id: 11, permissions: ['assign'],
        expires_at: origin, expected_version: 7, reason: '设置一组主管', operation_id: 'appointment-op',
    });
    assert.equal(appointed.operation_id, 'appointment-op');
    assert.equal(appointed.business_no, 'ORG-APPOINT-1');
    assert.equal(env.calls[0].payload.role, 'supervisor');
    assert.equal(env.calls[0].payload.expires_at, origin);

    const revoked = await env.api.revokeOrganizationAppointment(15, 701, {
        expected_appointment_version: 3, expected_organization_version: 8,
        reason: '撤权', operation_id: 'revoke-op',
    });
    assert.equal(revoked.business_no, 'ORG-APPOINT-2');

    const evidence = await env.api.saveOrganizationAdvisorEvidence(15, {
        user_id: 51, source_type: 'contract', source_id: 'C-51',
        reason: '核对合同', operation_id: 'evidence-op',
    });
    assert.equal(evidence.operation_id, 'evidence-op');
    assert.equal(env.calls.at(-1).url, `${base}/organizations/15/advisor-evidence`);

    const consent = await env.api.setOrganizationPersonalCRMConsent(51, {
        requested: false, reason: '本人关闭', operation_id: 'consent-op',
    });
    assert.equal(consent.business_no, 'ORG-CONSENT-1');
    assert.equal(env.calls.at(-1).payload.requested, false);
});
