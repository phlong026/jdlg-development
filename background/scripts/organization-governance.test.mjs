import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import React from 'react';
import ts from 'typescript';

const src = fileURLToPath(new URL('../src/', import.meta.url));
const settle = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => {
    let resolve, reject;
    const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
    return { promise, resolve, reject };
};
const nodes = node => Array.isArray(node) ? node.flatMap(nodes)
    : !node || typeof node !== 'object' ? [] : [node, ...nodes(node.props?.children)];
const textOf = node => Array.isArray(node) ? node.map(textOf).join('')
    : node == null || typeof node === 'boolean' ? ''
        : typeof node === 'object' ? textOf(node.props?.children) : String(node);

const organization = (id = 1, overrides = {}) => ({
    id, name: `甲机构 ${id}`, enabled: true, status: 'active',
    starts_at: '2026-12-01T00:00:00+08:00', expires_at: '2027-12-01T00:00:00+08:00',
    note: '', seat_limit: 15, purchased_seats: 5, used_seats: 8, remaining_seats: 7,
    unlimited_seats: false, actual_people: 10, governance_version: 7, migration_status: 'ready',
    owner: { user_id: 50, nickname: '周院长', phone_masked: '138****0000', title: '院长' },
    ...overrides,
});
const policy = (overrides = {}) => ({
    organization_id: 1, version: 4,
    owner_permissions: ['view', 'approve', 'assign', 'remind', 'transfer', 'handover', 'organization_manage'],
    supervisor_permissions: ['assign', 'remind'], organization_management: true,
    ...overrides,
});
const candidate = (id = 70, overrides = {}) => ({
    user_id: id, nickname: `候选人 ${id}`, phone_masked: '139****0000', title: '',
    certified: false, user_type: 'miniprogram', status: 'active',
    can_manage_only: true, can_dual: true, conflict_reason: '', current_affiliations: [], version: 2,
    ...overrides,
});
const rosterSummary = (overrides = {}) => ({
    active_people: 10, enabled_seats: 9, seat_limit: 10, remaining_seats: 1,
    advisor_ready: 7, pending_binding: 1, disabled_people: 2, ...overrides,
});
const rosterPage = (overrides = {}) => ({
    summary: rosterSummary(),
    list: [{
        user_id: 51, nickname: '未绑设计师', phone_masked: '138****5100', title: '设计师',
        employment_status: 'active', seat_enabled: true, group: { id: 11, name: '一组' },
        roles: ['designer'], appointment: null, certified: true, personal_crm_requested: true,
        personal_crm_eligible: true, personal_crm_reason: '', evidence_verified: true,
        evidence_source_type: 'contract', evidence_source_id: 'C-51',
        bound_management_user_id: null, pending_binding: true, version: 3,
    }, {
        user_id: 52, nickname: '纯管理院长', phone_masked: '138****5200', title: '运营专员',
        employment_status: 'active', seat_enabled: false, group: null,
        roles: ['boss'], appointment: {
            id: 501, role: 'boss', group_id: null, group_name: '', permissions: ['view', 'organization_manage'],
            version: 8, expires_at: '2027-12-01T00:00:00Z', reason: '新开通指定',
        }, certified: false, personal_crm_requested: false,
        personal_crm_eligible: false, personal_crm_reason: '个人未请求开通', evidence_verified: false,
        evidence_source_type: '', evidence_source_id: '', bound_management_user_id: null,
        pending_binding: false, version: 4,
    }],
    total: 2, page: 1, page_size: 20,
    counts: { all: 10, active: 8, disabled: 2, pending_binding: 1 },
    ...overrides,
});

function governanceApi(overrides = {}) {
    const api = {
        calls: [],
        getOrganizationGovernanceList: async params => {
            api.calls.push(['list', params]);
            return { list: [organization(15, { name: '同名机构' }), organization(8, { unlimited_seats: true, seat_limit: 0, purchased_seats: 0, used_seats: 15, remaining_seats: 0, owner: null })], total: 2, page: params.page || 1, page_size: 20, counts: { all: 2, active: 2, not_started: 0, expired: 0, disabled: 0, full: 0, unlimited: 1 } };
        },
        getOrganizationGovernanceDetail: async id => ({
            organization: organization(id), owner: organization(id).owner, policy: policy({ organization_id: id }),
            groups: [{ id: 11, organization_id: id, name: '一组', version: 1, member_count: 4 }],
            roster_summary: rosterSummary(), inflight_consultations: 3, migration: { status: 'ready' },
        }),
        getOrganizationCandidate: async id => { api.calls.push(['candidate', id]); return candidate(id); },
        previewOrganizationOnboarding: async input => {
            api.calls.push(['onboarding-preview', input]);
            return {
                preview_token: 'preview-context-1', preview_version: 9,
                organization: { name: input.name, starts_at: input.starts_at, expires_at: input.expires_at },
                owner: candidate(input.owner_user_id),
                policy: input.policy,
                management_mode: input.management_mode,
                seat_effect: { used_before: 0, used_after: input.management_mode === 'dual' ? 1 : 0, limit: 10, occupies_seat: input.management_mode === 'dual' },
                can_commit: true, reasons: [],
            };
        },
        commitOrganizationOnboarding: async input => {
            api.calls.push(['onboarding-commit', input]);
            return { organization_id: 91, appointment_id: 301, business_no: 'ORG-91-001', operation_id: input.operation_id };
        },
        updateOrganizationPolicy: async (id, input) => {
            api.calls.push(['policy-save', id, input]);
            return { policy: { ...input, organization_id: id, version: input.expected_version + 1 }, affected_supervisors: [] };
        },
        previewOrganizationPermissionRevoke: async (id, permission, version) => {
            api.calls.push(['revoke-preview', id, permission, version]);
            return { permission, policy_version: version, preview_version: 12, affected: [{ user_id: 71, nickname: '二组主管', group_id: 12, group_name: '二组', permission, version: 3 }] };
        },
        revokeOrganizationPermission: async (id, input) => {
            api.calls.push(['revoke-commit', id, input]);
            return { policy: policy({ organization_id: id, version: input.expected_policy_version + 1, supervisor_permissions: ['assign', 'remind'] }), revoked_count: 1, affected_user_ids: [71] };
        },
        previewOrganizationOwnerChange: async (id, input) => {
            api.calls.push(['owner-preview', id, input]);
            const conflict = input.new_owner_user_id === 70 && !input.replacement_supervisor_user_id;
            return {
                preview_version: conflict ? 21 : 22, expected_organization_version: input.expected_organization_version,
                old_owner: organization(id).owner, new_owner: candidate(input.new_owner_user_id, { certified: false }),
                conflict_type: conflict ? 'supervisor_role' : '',
                required_replacement_supervisor: conflict, can_commit: !conflict, reasons: conflict ? ['候选人在本组担任主管'] : [],
                impact: { old_owner_keeps_seat: true, old_owner_keeps_group: true, old_owner_keeps_customers: true, new_owner_occupies_seat: false },
            };
        },
        changeOrganizationOwner: async (id, input) => {
            api.calls.push(['owner-commit', id, input]);
            return { organization_version: input.expected_organization_version + 1, operation_id: input.operation_id, business_no: 'ORG-OWNER-1' };
        },
        previewOrganizationStatusChange: async (id, enabled) => {
            api.calls.push(['status-preview', id, enabled]);
            return {
                enabled, expected_organization_version: 7, preview_version: 31,
                impact: { active_people: 9, enabled_seats: 8, inflight_consultations: 2, active_roles: 3 },
                eligible_on_resume: [{ user_id: 51, role: 'designer', reason: '仍在职且席位未撤销' }],
                exclusions: [{ user_id: 52, role: 'supervisor', reason: '个人授权已撤销或到期' }],
            };
        },
        changeOrganizationStatus: async (id, input) => {
            api.calls.push(['status-commit', id, input]);
            return { organization_version: input.expected_organization_version + 1, operation_id: input.operation_id, business_no: 'ORG-STATUS-1' };
        },
        previewOrganizationAuthorization: async (id, input) => {
            api.calls.push(['authorization-preview', id, input]);
            const previousPurchased = input.expected_purchased_seats ?? 5;
            const purchased = input.purchased_seats ?? previousPurchased;
            return {
                expected_organization_version: 7, preview_version: 41,
                previous: { starts_at: '2026-12-01T00:00:00+08:00', expires_at: '2027-12-01T00:00:00+08:00', purchased_seats: previousPurchased, seat_limit: 10 + previousPurchased },
                next: { starts_at: input.starts_at, expires_at: input.expires_at, purchased_seats: purchased, seat_limit: purchased ? 10 + purchased : 0 },
                used_seats: 8, remaining_seats: purchased ? 10 + purchased - 8 : 0, capacity_delta: purchased - previousPurchased,
                expired_independent_roles_stay_expired: true,
            };
        },
        commitOrganizationAuthorization: async (id, input) => {
            api.calls.push(['authorization-commit', id, input]);
            return { organization: organization(id), operation_id: input.operation_id, business_no: 'ORG-AUTH-1' };
        },
        getOrganizationRoster: async (id, params) => {
            api.calls.push(['roster', id, params]);
            return rosterPage({ page: params.page || 1 });
        },
        createOrganizationGroup: async (id, input) => ({ id: 19, organization_id: id, name: input.name, version: 1, member_count: 0 }),
        setOrganizationMemberSeat: async (id, userId, input) => {
            api.calls.push(['member-seat', id, userId, input]);
            return { operation_id: 'seat-op', business_no: 'MEMBER-1' };
        },
        setOrganizationMemberEmployment: async (id, userId, input) => {
            api.calls.push(['member-employment', id, userId, input]);
            return { operation_id: 'employment-op', business_no: 'MEMBER-2' };
        },
        setOrganizationMemberGroup: async (id, userId, input) => {
            api.calls.push(['member-group', id, userId, input]);
            return { operation_id: 'group-op', business_no: 'MEMBER-3' };
        },
        setOrganizationAppointment: async (id, input) => {
            api.calls.push(['appointment-set', id, input]);
            return { operation_id: input.operation_id, business_no: 'APPOINTMENT-1' };
        },
        revokeOrganizationAppointment: async (id, appointmentId, input) => {
            api.calls.push(['appointment-revoke', id, appointmentId, input]);
            return { operation_id: input.operation_id, business_no: 'APPOINTMENT-2' };
        },
        saveOrganizationAdvisorEvidence: async (id, input) => {
            api.calls.push(['advisor-evidence', id, input]);
            return { operation_id: input.operation_id, business_no: 'EVIDENCE-1' };
        },
        setOrganizationPersonalCRMConsent: async (userId, input) => {
            api.calls.push(['personal-consent', userId, input]);
            return { operation_id: input.operation_id, business_no: 'CONSENT-1' };
        },
        getOrganizationOperation: async operationId => {
            api.calls.push(['operation', operationId]);
            return {
                operation_id: operationId, organization_id: 15, action: 'organization_onboard',
                status: operationId === 'missing' ? 'processing' : 'succeeded',
                business_no: 'ORG-15-001', result: { appointment_id: 501, organization_id: 15 },
                created_at: '2026-12-31T10:00:00+08:00', updated_at: '2026-12-31T10:00:01+08:00',
            };
        },
        getOrganizationEvents: async (id, params) => {
            api.calls.push(['events-org', id, params]);
            return {
                list: [{
                    id: 11, organization_id: id, business_no: 'ORG-REVOKE-11', operation_id: 'revoke-op-11',
                    event_type: 'permission_revoke', actor_id: 9, actor_name: '平台运营', actor_type: 'platform',
                    target_type: 'supervisor', target_id: '71', target_user_id: 71, reason: '岗位调整',
                    before: { permissions: ['view', 'transfer'] }, after: { permissions: ['view'] },
                    result: 'success', source: 'platform', created_at: '2026-12-31T10:00:00+08:00',
                }],
                total: 21, page: params.page || 1, page_size: 20,
            };
        },
        getAllOrganizationEvents: async params => {
            api.calls.push(['events-all', params]);
            return { list: [], total: 0, page: params.page || 1, page_size: 20 };
        },
        newOrganizationOperationId: prefix => `${prefix}-stable-op`,
        ...overrides,
    };
    return api;
}

function environment(apiOverrides = {}) {
    let active;
    const env = {
        afterUnmount: 0, navigations: [], paramCalls: [], confirmations: [], confirms: true,
        searchParams: new URLSearchParams(), routeParams: { id: '15' },
        gov: governanceApi(apiOverrides), crmCalls: [],
    };
    env.crm = async (url, options = {}) => {
        env.crmCalls.push([url, options]);
        if (url === '/access') return {
            users: [{ userId: 80, username: 'crm80', scope: 'crm_only', enabled: true, crmEnabled: true, state: 'active', version: 5 }],
            accounts: [{ username: 'crm80', displayName: '赵顾问', employeeId: 'wx80', role: 'staff', enabled: true, managementUserId: 80 }],
        };
        if (url === '/access/designers/80') return { binding: null };
        if (url === '/access/designers/80/preview/51') return { designerUserId: 51, nickname: '赵然', organizationId: 15, organizationName: '甲机构 15' };
        if (url === '/access/designers') return { saved: true };
        throw new Error(`Unexpected CRM request ${url}`);
    };
    const react = {
        ...React,
        useState(initial) {
            const h = active, index = h.cursor++;
            if (!(index in h.slots)) h.slots[index] = typeof initial === 'function' ? initial() : initial;
            return [h.slots[index], value => {
                if (h.unmounted) env.afterUnmount++;
                h.slots[index] = typeof value === 'function' ? value(h.slots[index]) : value;
            }];
        },
        useRef(initial) { const h = active, index = h.cursor++; if (!(index in h.slots)) h.slots[index] = { current: initial }; return h.slots[index]; },
        useEffect(effect, deps) {
            const h = active, index = h.cursor++, previous = h.slots[index];
            if (!previous || !deps || deps.some((value, i) => !Object.is(value, previous.deps[i]))) {
                h.slots[index] = { deps, cleanup: previous?.cleanup };
                h.pending.push(() => { h.slots[index].cleanup?.(); h.slots[index].cleanup = effect(); });
            }
        },
        useMemo(factory) { return factory(); },
    };
    const window = {
        location: { reload() {} },
        confirm(value) { env.confirmations.push(value); return env.confirms; },
    };
    const cache = new Map();
    env.load = filename => {
        if (cache.has(filename)) return cache.get(filename);
        const source = fs.readFileSync(path.join(src, filename), 'utf8');
        const code = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, jsx: ts.JsxEmit.React, esModuleInterop: true } }).outputText;
        const module = { exports: {} };
        vm.runInNewContext(code, { module, exports: module.exports, console, window, URLSearchParams, require(name) {
            if (name === 'react') return react;
            if (name === 'react-router-dom') return {
                Link: 'a',
                useNavigate: () => value => env.navigations.push(value),
                useParams: () => env.routeParams,
                useSearchParams: () => [env.searchParams, (next, options) => {
                    const copy = next instanceof URLSearchParams ? new URLSearchParams(next) : new URLSearchParams(next);
                    env.paramCalls.push({ value: copy.toString(), options });
                    env.searchParams = copy;
                }],
            };
            if (name === 'react-icons/fi') return new Proxy({}, { get: () => 'icon' });
            if (name === '../api/organizationGovernance') return env.gov;
            if (name === '../api/workbenchOrganizations') return {
                updateWorkbenchPurchasedSeats: async () => {},
            };
            if (name === '../api/wecomCustomers') return { crm: (...args) => env.crm(...args) };
            if (name === '../utils/workbenchAuthorization') return env.load('utils/workbenchAuthorization.ts');
            if (name === './OrganizationAuthorizationMatrix') return env.load('component/OrganizationAuthorizationMatrix.tsx');
            if (name === '../component/OrganizationAuthorizationMatrix') return env.load('component/OrganizationAuthorizationMatrix.tsx');
            if (name === './OrganizationGovernancePanels') return env.load('component/OrganizationGovernancePanels.tsx');
            if (name === '../component/OrganizationGovernancePanels') return env.load('component/OrganizationGovernancePanels.tsx');
            if (name === './OrganizationOnboardingDrawer') return env.load('component/OrganizationOnboardingDrawer.tsx');
            if (name === '../component/OrganizationOnboardingDrawer') return env.load('component/OrganizationOnboardingDrawer.tsx');
            if (name === '../component/CRMTeamAccess') return { __esModule: true, default: 'CRMTeamAccess' };
            if (name === './customerAdminPanels') return { SyncPanel: 'SyncPanel', AccessPanel: 'AccessPanel', BindingCheck: 'BindingCheck' };
            if (name === './customerWorkflow') return { PushStatus: 'PushStatus' };
            if (name === '../component/ManagementSession') return { useManagementSession: () => ({ user: { scope: 'platform_admin' } }) };
            if (name === '../component/PageTitle') return { __esModule: true, default: 'PageTitle' };
            if (name.endsWith('.scss')) return {};
            throw new Error(`Unexpected import ${name}`);
        } }, { filename });
        cache.set(filename, module.exports);
        return module.exports;
    };
    env.mount = (filename, exported = 'default', props = {}) => {
        const Component = env.load(filename)[exported];
        const h = { cursor: 0, slots: [], pending: [], props, tree: null };
        h.render = () => { active = h; h.cursor = 0; h.tree = Component(h.props); active = null; return h.tree; };
        h.flush = async () => {
            for (let i = 0; i < 5; i++) {
                h.render();
                h.pending.splice(0).forEach(effect => effect());
                await settle();
            }
            h.render();
        };
        h.all = predicate => nodes(h.tree).filter(predicate);
        h.find = predicate => { const value = h.all(predicate)[0]; assert.ok(value, 'Expected rendered node'); return value; };
        h.button = label => h.find(node => node.type === 'button' && textOf(node).trim() === label);
        h.text = () => textOf(h.tree);
        h.field = label => nodes(h.find(node => node.type === 'label' && textOf(node).startsWith(label)))
            .find(node => ['input', 'select', 'textarea'].includes(node.type));
        h.change = (label, value) => {
            const field = h.field(label);
            field.props.onChange({ target: { value, checked: value } });
            h.render();
        };
        h.unmount = () => { h.slots.forEach(slot => slot?.cleanup?.()); h.unmounted = true; };
        h.render();
        return h;
    };
    return env;
}

test('V018/V019 institution list applies ID, owner, status and capacity filters and resets pagination', async () => {
    const env = environment();
    const h = env.mount('pages/organizations.tsx');
    await h.flush();
    assert.match(h.text(), /8 \/ 15.*余 7 个.*基础 10 \+ 加购 5/);
    assert.match(h.text(), /已用 15 个.*不限名额/);
    assert.doesNotMatch(h.text(), /普通机构最多|最多 10/);
    h.change('机构 ID', '15');
    h.change('机构负责人', '周院长');
    h.change('授权状态', 'active');
    h.change('名额容量', 'available');
    await h.button('查询').props.onClick();
    await h.flush();
    const listCalls = env.gov.calls.filter(call => call[0] === 'list');
    assert.equal(listCalls.at(-1)[1].id, '15');
    assert.equal(listCalls.at(-1)[1].owner, '周院长');
    assert.equal(listCalls.at(-1)[1].status, 'active');
    assert.equal(listCalls.at(-1)[1].capacity, 'available');
    assert.equal(listCalls.at(-1)[1].page, 1);
    await h.button('清空筛选').props.onClick();
    await h.flush();
    const reset = env.gov.calls.filter(call => call[0] === 'list').at(-1)[1];
    assert.equal(reset.id, '');
    assert.equal(reset.owner, '');
    assert.equal(reset.status, '');
    assert.equal(reset.capacity, '');
});

test('V020/V021 onboarding preserves back data, ignores late candidate lookup and cancels without writes', async () => {
    const first = deferred(), second = deferred();
    let lookups = 0;
    const env = environment({
        getOrganizationCandidate: async id => {
            env.gov.calls.push(['candidate', id]);
            lookups += 1;
            return lookups === 1 ? first.promise : second.promise;
        },
    });
    let closed = 0;
    const h = env.mount('component/OrganizationOnboardingDrawer.tsx', 'default', { onClose: () => closed++, onSaved() {} });
    h.change('机构名称', '新乡墅机构');
    h.change('开始日期', '2027-01-01');
    h.change('截止日期', '2027-12-31');
    await h.button('下一步').props.onClick();
    h.render();
    h.change('机构负责人小程序用户 ID', '70');
    const oldLookup = h.button('核对账号').props.onClick();
    h.change('机构负责人小程序用户 ID', '71');
    assert.match(h.text(), /修改 ID 后原核对结果失效/);
    const currentLookup = h.button('核对账号').props.onClick();
    second.resolve(candidate(71, { nickname: '乙账号', certified: false, can_dual: false }));
    await currentLookup;
    await h.flush();
    assert.match(h.text(), /乙\*\*.*ID 71/);
    first.resolve(candidate(70, { nickname: '迟到甲账号' }));
    await oldLookup;
    await h.flush();
    assert.doesNotMatch(h.text(), /迟到甲账号/);
    assert.doesNotMatch(h.text(), /迟到甲\*\*/);
    assert.match(h.text(), /乙\*\*/);
    await h.button('下一步').props.onClick();
    h.render();
    await h.button('上一步').props.onClick();
    h.render();
    assert.equal(h.field('机构负责人小程序用户 ID').props.value, '71');
    await h.button('上一步').props.onClick();
    h.render();
    assert.equal(h.field('机构名称').props.value, '新乡墅机构');
    await h.button('取消').props.onClick();
    assert.equal(closed, 1);
    assert.equal(env.gov.calls.some(call => call[0] === 'onboarding-commit'), false);
});

test('V020 onboarding keeps an unusable candidate on the lookup step with its conflict reason', async () => {
    const env = environment({
        getOrganizationCandidate: async id => {
            env.gov.calls.push(['candidate', id]);
            return candidate(id, {
                can_manage_only: false, can_dual: false,
                conflict_reason: '只能选择正常、未合并的已注册小程序账号',
            });
        },
    });
    const h = env.mount('component/OrganizationOnboardingDrawer.tsx', 'default', { onClose() {}, onSaved() {} });
    h.change('机构名称', '冲突机构');
    h.change('开始日期', '2027-01-01');
    h.change('截止日期', '2027-12-31');
    await h.button('下一步').props.onClick();
    h.render();
    h.change('机构负责人小程序用户 ID', '71');
    await h.button('核对账号').props.onClick();
    await h.flush();
    assert.equal(h.button('下一步').props.disabled, true);
    await h.button('下一步').props.onClick();
    h.render();
    assert.match(h.text(), /只能选择正常、未合并的已注册小程序账号/);
    assert.ok(h.field('机构负责人小程序用户 ID'));
});

test('V022/V023 two-level matrix clears dependent supervisor permissions and never delegates handover or organization management', async () => {
    const env = environment();
    let current = policy({ owner_permissions: ['view', 'assign', 'remind'], supervisor_permissions: ['assign', 'remind'] });
    const h = env.mount('component/OrganizationAuthorizationMatrix.tsx', 'default', {
        policy: current,
        onChange: next => { current = next; h.props = { ...h.props, policy: current }; },
    });
    const findCheck = name => h.find(node => node.type === 'input' && node.props.name === name);
    assert.equal(findCheck('supervisor-assign').props.checked, true);
    assert.equal(findCheck('supervisor-approve').props.disabled, true);
    assert.equal(findCheck('supervisor-transfer').props.disabled, true);
    assert.equal(findCheck('supervisor-handover').props.disabled, true);
    assert.equal(findCheck('supervisor-organization_manage').props.disabled, true);
    findCheck('owner-assign').props.onChange({ target: { checked: false } });
    h.render();
    assert.equal(findCheck('supervisor-assign').props.checked, false);
    assert.equal(findCheck('supervisor-assign').props.disabled, true);
    assert.equal(current.supervisor_permissions.includes('assign'), false);
    assert.equal(current.supervisor_permissions.includes('handover'), false);
    assert.equal(current.supervisor_permissions.includes('organization_manage'), false);
    const ownerHandover = findCheck('owner-handover');
    ownerHandover.props.onChange({ target: { checked: true } });
    h.render();
    assert.equal(findCheck('supervisor-handover').props.disabled, true);
});

test('V024/V025 onboarding previews seat impact, reuses the operation id on unknown result and blocks a conflict preview', async () => {
    let commitAttempts = 0;
    const env = environment({
        commitOrganizationOnboarding: async input => {
            env.gov.calls.push(['onboarding-commit', input]);
            commitAttempts += 1;
            if (commitAttempts === 1) throw new Error('网关超时，结果未知');
            return { organization_id: 91, appointment_id: 301, business_no: 'ORG-91-001', operation_id: input.operation_id };
        },
    });
    let saved = null;
    const h = env.mount('component/OrganizationOnboardingDrawer.tsx', 'default', { onClose() {}, onSaved: value => { saved = value; } });
    h.change('机构名称', '次日生效机构');
    h.change('开始日期', '2027-01-02');
    h.change('截止日期', '2027-12-31');
    await h.button('下一步').props.onClick();
    h.render();
    h.change('机构负责人小程序用户 ID', '70');
    await h.button('核对账号').props.onClick();
    await h.flush();
    await h.button('下一步').props.onClick();
    h.render();
    await h.button('生成开通预览').props.onClick();
    await h.flush();
    assert.match(h.text(), /0 → 0 \/ 10/);
    assert.match(h.text(), /仅机构管理，无需占席/);
    assert.match(h.text(), /2027-01-02 至 2027-12-31/);
    await h.button('确认开通').props.onClick();
    await h.flush();
    assert.match(h.text(), /网关超时，结果未知.*操作编号/);
    const firstId = env.gov.calls.filter(call => call[0] === 'onboarding-commit')[0][1].operation_id;
    await h.button('确认开通').props.onClick();
    await h.flush();
    const secondId = env.gov.calls.filter(call => call[0] === 'onboarding-commit')[1][1].operation_id;
    assert.equal(firstId, secondId);
    assert.equal(saved.organization_id, 91);

    const conflictEnv = environment({
        previewOrganizationOnboarding: async input => ({
            preview_token: 'blocked', preview_version: 1, organization: {}, owner: candidate(input.owner_user_id),
            policy: input.policy, management_mode: input.management_mode,
            seat_effect: { used_before: 10, used_after: 10, limit: 10, occupies_seat: false },
            can_commit: false, reasons: ['该账号已在其他机构启用'],
        }),
    });
    const blocked = conflictEnv.mount('component/OrganizationOnboardingDrawer.tsx', 'default', { onClose() {}, onSaved() {} });
    blocked.change('机构名称', '冲突机构');
    blocked.change('开始日期', '2027-01-01');
    blocked.change('截止日期', '2027-12-31');
    await blocked.button('下一步').props.onClick();
    blocked.render();
    blocked.change('机构负责人小程序用户 ID', '70');
    await blocked.button('核对账号').props.onClick();
    await blocked.flush();
    await blocked.button('下一步').props.onClick();
    blocked.render();
    await blocked.button('生成开通预览').props.onClick();
    await blocked.flush();
    assert.match(blocked.text(), /该账号已在其他机构启用/);
    assert.equal(blocked.button('确认开通').props.disabled, true);
});

test('V026/V027 roster distinguishes management-only and pending binding, preserves filters in the return link and pages by stable user ID', async () => {
    const env = environment();
    env.searchParams = new URLSearchParams('roster_group=11&roster_role=designer&roster_pending=1');
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationRosterPanel', {
        organizationId: 15, initialGroups: [{ id: 11, organization_id: 15, name: '一组', version: 1, member_count: 4 }],
        initialSummary: rosterSummary(), policy: policy(),
        organizationExpiresAt: '2028-01-01T00:00:00+08:00', onChanged() {},
    });
    await h.flush();
    assert.match(h.text(), /纯管理：无需占席/);
    assert.match(h.text(), /纯管理无需绑定/);
    assert.match(h.text(), /待绑定顾问账号/);
    const link = h.find(node => node.type === 'a' && String(node.props.to || '').startsWith('/customer-settings'));
    assert.match(link.props.to, /designerId=51/);
    assert.match(link.props.to, /organizationId=15/);
    assert.match(decodeURIComponent(link.props.to), /roster_group=11.*roster_role=designer.*roster_pending=1/);
    h.change('业务组', '');
    h.change('角色', 'boss');
    h.change('只看待绑定', false);
    await h.button('筛选').props.onClick();
    assert.match(env.paramCalls.at(-1).value, /roster_role=boss/);
    assert.doesNotMatch(env.paramCalls.at(-1).value, /roster_pending/);
    const call = env.gov.calls.filter(item => item[0] === 'roster').at(-1);
    assert.equal(call[1], 15);
    assert.equal(call[2].pending_binding, true);
    assert.equal(call[2].group_id, 11);
});

test('V027 member adjustment uses the organization governance version instead of roster person version', async () => {
    const env = environment();
    const member = rosterPage().list[0];
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationMemberActionDrawer', {
        organizationId: 15, expectedOrganizationVersion: 7, member,
        groups: [{ id: 11, organization_id: 15, name: '一组', version: 1, member_count: 4 }],
        onClose() {}, onSaved() {},
    });
    h.render();
    h.change('原因', '恢复工作台席位');
    await h.button('确认调整').props.onClick();
    await h.flush();
    const call = env.gov.calls.find(item => item[0] === 'member-seat');
    assert.equal(call[1], 15);
    assert.equal(call[2], 51);
    assert.equal(call[3].expected_version, 7);
    assert.equal(member.version, 3);
    assert.equal(call[3].expected_version === 3, false);
});

test('T02/T03 member governance drawer appoints and revokes supervisors with policy-bound permissions and operation ids', async () => {
    const env = environment();
    const member = rosterPage().list[0];
    const groups = [{ id: 11, organization_id: 15, name: '一组', version: 1, member_count: 4 }];
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationMemberGovernanceDrawer', {
        organizationId: 15, expectedOrganizationVersion: 7, member, policy: policy(),
        groups, organizationExpiresAt: '2028-01-01T00:00:00+08:00', onClose() {}, onSaved() {},
    });
    h.change('主管业务小组', '11');
    h.change('主管授权截止时间（北京时间）', '2027-12-31T23:59');
    const assign = nodes(h.find(node => node.type === 'label' && textOf(node).includes('分配客户')))
        .find(node => node.type === 'input');
    assign.props.onChange({ target: { checked: true } });
    h.change('主管任命或更新原因', '平台按小组设置主管');
    await h.button('确认任命主管').props.onClick();
    await h.flush();
    const appointed = env.gov.calls.find(call => call[0] === 'appointment-set');
    assert.equal(appointed[1], 15);
    assert.equal(appointed[2].user_id, 51);
    assert.equal(appointed[2].expected_version, 7);
    assert.equal(appointed[2].expires_at, '2027-12-31T23:59:00+08:00');
    assert.deepEqual(Array.from(appointed[2].permissions), ['assign']);

    const supervisor = {
        ...member,
        roles: ['member', 'supervisor'],
        appointment: {
            id: 601, role: 'supervisor', group_id: 11, group_name: '一组',
            permissions: ['view', 'assign'], version: 3,
            expires_at: '2027-12-30T16:00:00Z', reason: '原任命',
        },
    };
    const revoke = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationMemberGovernanceDrawer', {
        organizationId: 15, expectedOrganizationVersion: 9, member: supervisor, policy: policy(),
        groups, organizationExpiresAt: '2028-01-01T00:00:00+08:00', onClose() {}, onSaved() {},
    });
    revoke.change('主管任命或更新原因', '改任前撤销原主管');
    await revoke.button('撤销小组主管').props.onClick();
    await revoke.flush();
    const revoked = env.gov.calls.find(call => call[0] === 'appointment-revoke');
    assert.equal(revoked[1], 15);
    assert.equal(revoked[2], 601);
    assert.equal(revoked[3].expected_appointment_version, 3);
    assert.equal(revoked[3].expected_organization_version, 9);
});

test('T07/T14 member governance drawer records advisor evidence and personal CRM consent separately', async () => {
    const env = environment();
    const saved = [];
    const member = rosterPage().list[0];
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationMemberGovernanceDrawer', {
        organizationId: 15, expectedOrganizationVersion: 7, member, policy: policy(),
        groups: [{ id: 11, organization_id: 15, name: '一组', version: 1, member_count: 4 }],
        organizationExpiresAt: '2028-01-01T00:00:00+08:00', onClose() {}, onSaved: () => saved.push('saved'),
    });
    h.change('顾问管理账号 ID', '80');
    h.change('依据类型', 'employment_contract');
    h.change('依据单号', 'EMP-2027-051');
    h.change('核对说明', '平台核对劳动合同与机构名册');
    await h.button('保存归属依据').props.onClick();
    await h.flush();
    const evidence = env.gov.calls.find(call => call[0] === 'advisor-evidence');
    assert.equal(evidence[1], 15);
    assert.equal(evidence[2].user_id, 51);
    assert.equal(evidence[2].management_user_id, 80);
    assert.equal(evidence[2].source_type, 'employment_contract');
    assert.equal(evidence[2].source_id, 'EMP-2027-051');

    h.change('已请求开通个人客户管理', false);
    h.change('意愿调整原因', '本人要求关闭个人 CRM');
    await h.button('保存开通意愿').props.onClick();
    await h.flush();
    const consent = env.gov.calls.find(call => call[0] === 'personal-consent');
    assert.equal(consent[1], 51);
    assert.equal(consent[2].requested, false);
    assert.match(h.text(), /不撤销设计席位、管理角色、已有客户或跟进记录/);
    assert.equal(saved.length >= 2, true);
});

test('V016 operation lookup resolves a timed-out command by its original operation id without issuing a new write', async () => {
    const env = environment();
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationOperationLookup', {
        initialOperationId: 'timeout-op-0001',
    });
    await h.flush();
    assert.equal(env.gov.calls.some(call => call[0] === 'operation' && call[1] === 'timeout-op-0001'), true);
    assert.match(h.text(), /timeout-op-0001.*已成功/);
    assert.match(h.text(), /ORG-15-001/);
    assert.match(h.text(), /appointment_id/);
    assert.equal(env.gov.calls.some(call => ['onboarding-commit', 'appointment-set', 'appointment-revoke'].includes(call[0])), false);
});

test('V028/V029 member entry reaches CRM binding with exact person and organization; version conflicts never overwrite', async () => {
    const env = environment();
    let boundProfile = null;
    env.crm = async (url, options = {}) => {
        env.crmCalls.push([url, options]);
        if (url === '/access') return {
            users: [{ userId: 80, username: 'crm80', scope: 'crm_only', enabled: true, crmEnabled: true, state: 'active', version: 5 }],
            accounts: [{ username: 'crm80', displayName: '赵顾问', employeeId: 'wx80', role: 'staff', enabled: true, managementUserId: 80 }],
        };
        if (url === '/access/designers/80') return { binding: boundProfile };
        if (url === '/access/designers/80/preview/51') return {
            designerUserId: 51, nickname: '赵然', organizationId: 15, organizationName: '甲机构 15',
        };
        if (url === '/access/designers' && options.method === 'POST') {
            boundProfile = {
                designerUserId: 51, nickname: '赵然', organizationId: 15, organizationName: '甲机构 15',
                bindingId: 'binding-51', linkVersion: 6,
            };
            return { saved: true };
        }
        throw new Error(`Unexpected CRM request ${url}`);
    };
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationBindingLauncher', {
        designerId: 51, organizationId: 15, returnTo: '/organizations/15?roster_pending=1',
    });
    await h.flush();
    assert.match(h.text(), /设计师 ID 51.*机构 15/);
    h.change('绑定到哪个顾问账号', '80');
    await h.button('读取绑定').props.onClick();
    await h.flush();
    await h.button('核对候选顾问').props.onClick();
    await h.flush();
    assert.match(h.text(), /待确认.*赵然.*ID 51.*甲机构 15/);
    await h.button('确认绑定').props.onClick();
    await h.flush();
    const write = env.crmCalls.find(item => item[0] === '/access/designers' && item[1].method === 'POST');
    assert.equal(write[1].body.action, 'bind');
    assert.equal(write[1].body.designerUserId, 51);
    assert.equal(write[1].body.organizationId, 15);
    assert.match(h.text(), /绑定不转移客户/);
    assert.match(h.text(), /顾问已绑定并刷新资格/);
    assert.match(h.text(), /已绑定：赵然 · ID 51/);

    const conflictEnv = environment({
        commitOrganizationOnboarding: async () => { throw new Error('unused'); },
    });
    conflictEnv.crm = async (url, options = {}) => {
        conflictEnv.crmCalls.push([url, options]);
        if (url === '/access') return {
            users: [{ userId: 80, username: 'crm80', scope: 'crm_only', enabled: true, crmEnabled: true, state: 'active', version: 5 }],
            accounts: [{ username: 'crm80', displayName: '赵顾问', employeeId: 'wx80', role: 'staff', enabled: true, managementUserId: 80 }],
        };
        if (url === '/access/designers/80') return { binding: null };
        if (url.endsWith('/preview/51')) return { designerUserId: 51, nickname: '赵然', organizationId: 15, organizationName: '甲机构 15' };
        if (url === '/access/designers') throw new Error('顾问权限版本已变化，请重新核对');
        throw new Error('unexpected');
    };
    const conflict = conflictEnv.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationBindingLauncher', { designerId: 51, organizationId: 15 });
    await conflict.flush();
    conflict.change('绑定到哪个顾问账号', '80');
    await conflict.button('读取绑定').props.onClick();
    await conflict.flush();
    await conflict.button('核对候选顾问').props.onClick();
    await conflict.flush();
    await conflict.button('确认绑定').props.onClick();
    await conflict.flush();
    assert.match(conflict.text(), /版本已变化|重新核对/);
});

test('V030/V031 renewal and capacity use one preview, inclusive Beijing dates and preserve conflict input', async () => {
    let attempts = 0;
    const env = environment({
        commitOrganizationAuthorization: async (id, input) => {
            env.gov.calls.push(['authorization-commit', id, input]);
            attempts += 1;
            if (attempts === 1) throw Object.assign(new Error('容量已被其他管理员调整'), { status: 409 });
            return { organization: organization(id), operation_id: input.operation_id, business_no: 'ORG-AUTH-1' };
        },
    });
    let saved = 0;
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationAuthorizationDrawer', {
        organization: organization(15, { purchased_seats: 0, seat_limit: 10, used_seats: 8, remaining_seats: 2 }),
        expectedOrganizationVersion: 7, onClose() {}, onSaved: () => saved++,
    });
    h.change('截止日期', '2027-12-31');
    h.change('总账号上限', '15');
    h.change('变更原因', '续期一年并加购');
    await h.button('生成变更预览').props.onClick();
    await h.flush();
    const preview = env.gov.calls.find(call => call[0] === 'authorization-preview')[2];
    assert.equal(preview.expires_at, '2028-01-01T00:00:00+08:00');
    assert.equal(preview.purchased_seats, 5);
    assert.equal(preview.expected_purchased_seats, 0);
    assert.match(h.text(), /10 → 15.*变化 \+5/);
    assert.match(h.text(), /已失效的独立角色保持失效/);
    await h.button('确认变更').props.onClick();
    await h.flush();
    assert.match(h.text(), /容量已被其他管理员调整.*操作编号/);
    assert.equal(h.field('总账号上限').props.value, '15');
    await h.button('确认变更').props.onClick();
    await h.flush();
    assert.equal(saved, 1);

    const unlimited = environment().mount('component/OrganizationGovernancePanels.tsx', 'OrganizationAuthorizationDrawer', {
        organization: organization(8, { unlimited_seats: true, seat_limit: 0, purchased_seats: 0, used_seats: 20, remaining_seats: 0 }),
        expectedOrganizationVersion: 7, onClose() {}, onSaved() {},
    });
    assert.equal(unlimited.field('总账号上限').props.disabled, true);
    assert.match(unlimited.text(), /存量不限规则不变/);
});

test('V032-V034 owner change previews supervisor conflict, requires replacement and preserves old personal scope', async () => {
    let attempts = 0;
    const env = environment({
        changeOrganizationOwner: async (id, input) => {
            env.gov.calls.push(['owner-commit', id, input]);
            attempts += 1;
            if (attempts === 1) throw new Error('并发改任冲突');
            return { organization_version: input.expected_organization_version + 1, operation_id: input.operation_id, business_no: 'OWNER-2' };
        },
    });
    let saved = 0;
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationOwnerChangeDrawer', {
        organizationId: 15, expectedVersion: 7, currentOwner: organization(15).owner,
        onClose() {}, onSaved: () => saved++,
    });
    h.change('新负责人小程序用户 ID', '70');
    await h.button('核对并预览影响').props.onClick();
    await h.flush();
    assert.match(h.text(), /候选人在本机构还担任小组主管/);
    assert.match(h.text(), /客户：不转给新负责人/);
    assert.match(h.text(), /接任主管用户 ID/);
    assert.equal(h.button('确认改任').props.disabled, true);
    h.change('接任主管用户 ID', '72');
    await h.button('按接任主管重新预览').props.onClick();
    await h.flush();
    h.change('改任原因', '原负责人工作调整');
    await h.button('确认改任').props.onClick();
    await h.flush();
    assert.match(h.text(), /并发改任冲突.*操作编号/);
    assert.equal(h.field('新负责人小程序用户 ID').props.value, '70');
    await h.button('确认改任').props.onClick();
    await h.flush();
    assert.equal(saved, 1);
    const commit = env.gov.calls.filter(call => call[0] === 'owner-commit').at(-1)[2];
    assert.equal(commit.expected_organization_version, 7);
    assert.equal(commit.replacement_supervisor_user_id, 72);
    assert.equal(commit.preview_version, 22);
});

test('V035/V036 pause and resume show in-flight impact and exclusions, never claim personal roles revive', async () => {
    const env = environment();
    let saved = 0;
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationStatusDrawer', {
        organizationId: 15, expectedVersion: 7, enabled: true, organizationName: '甲机构 15',
        onClose() {}, onSaved: () => saved++,
    });
    await h.flush();
    assert.match(h.text(), /待回复咨询.*2 条/);
    assert.match(h.text(), /可恢复（1）/);
    assert.match(h.text(), /恢复后仍停用（1）/);
    assert.match(h.text(), /个人授权已撤销或到期/);
    assert.match(h.text(), /不延长机构期限.*不复活/);
    h.change('原因', '整改完成恢复');
    await h.button('确认恢复').props.onClick();
    await h.flush();
    assert.equal(saved, 1);
    const commit = env.gov.calls.find(call => call[0] === 'status-commit')[2];
    assert.equal(commit.enabled, true);
    assert.equal(commit.preview_version, 31);
    assert.equal(commit.expected_organization_version, 7);
});

test('V037/V038 permission revoke lists only affected supervisors and reopening the policy is explicitly not automatic', async () => {
    const env = environment();
    let saved = null;
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationPolicyPanel', {
        organizationId: 15, initialPolicy: policy({ supervisor_permissions: ['assign', 'remind', 'transfer'] }),
        onSaved: value => { saved = value; },
    });
    h.change('要收回的主管动作', 'transfer');
    await h.button('预览影响').props.onClick();
    await h.flush();
    assert.match(h.text(), /催办|转交客户/);
    assert.match(h.text(), /影响 1 位主管/);
    assert.match(h.text(), /二组主管.*ID 71/);
    h.change('回收原因', '转交由负责人统一处理');
    await h.button('确认收回并失效旧预览').props.onClick();
    await h.flush();
    const commit = env.gov.calls.find(call => call[0] === 'revoke-commit')[2];
    assert.equal(commit.preview_version, 12);
    assert.equal(commit.expected_policy_version, 4);
    assert.match(h.text(), /重新开放上限不会自动恢复/);
    assert.equal(saved.version, 5);
});

test('V039/V040 authorization ledger supports business-number filtering, page 2, actor/source and before/after evidence', async () => {
    const env = environment();
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationEventPanel', { organizationId: 15 });
    await h.flush();
    assert.match(h.text(), /ORG-REVOKE-11/);
    assert.match(h.text(), /平台.*平台运营.*来源：platform/);
    assert.match(h.text(), /岗位调整/);
    assert.match(h.text(), /查看前后差异/);
    assert.match(h.text(), /共 21 条/);
    h.change('业务编号', 'ORG-REVOKE-11');
    h.change('操作人 ID', '9');
    h.change('变更类型', 'permission_revoke');
    await h.button('查询').props.onClick();
    await h.flush();
    const call = env.gov.calls.filter(item => item[0] === 'events-org').at(-1);
    assert.equal(call[1], 15);
    assert.equal(call[2].business_no, 'ORG-REVOKE-11');
    assert.equal(call[2].actor_id, '9');
    assert.equal(call[2].event_type, 'permission_revoke');
    assert.equal(call[2].page, 1);
    await h.button('下一页').props.onClick();
    await h.flush();
    assert.equal(env.gov.calls.filter(item => item[0] === 'events-org').at(-1)[2].page, 2);
});

test('Member entry into customer settings carries exact user, organization and safe return filter', async () => {
    const env = environment();
    env.searchParams = new URLSearchParams('item=access&designerId=51&organizationId=15&returnTo=%2Forganizations%2F15%3Froster_group%3D11');
    const h = env.mount('pages/customerSettings.tsx');
    await h.flush();
    const components = nodes(h.tree).filter(node => node.type?.name === 'OrganizationBindingLauncher');
    assert.equal(components.length, 1);
    assert.equal(components[0].props.designerId, 51);
    assert.equal(components[0].props.organizationId, 15);
    assert.match(components[0].props.returnTo, /roster_group=11/);
});

test('V026 新机构可核对首位设计师，修改 ID 后旧核对失效，明确占席后才写入', async () => {
    const first = deferred();
    const env = environment({ getOrganizationCandidate: async id => id === 70 ? first.promise : candidate(id, {certified: id === 72,can_dual:id===72}) });
    let saved = 0;
    const h = env.mount('component/OrganizationGovernancePanels.tsx', 'OrganizationAddDesigner', {
        organizationId: 15, expectedVersion: 7, onSaved() { saved++; },
    });
    h.change('设计师用户 ID', '70');
    h.button('核对设计师').props.onClick();
    h.change('设计师用户 ID', '71');
    h.button('核对设计师').props.onClick();
    await h.flush();
    first.resolve(candidate(70,{certified:true}));
    await h.flush();
    assert.doesNotMatch(h.text(), /候选人 70/);
    assert.equal(h.button('确认新增并占用 1 席').props.disabled, true);
    h.change('设计师用户 ID', '72');
    h.button('核对设计师').props.onClick();
    await h.flush();
    assert.match(h.text(), /候选人 72/);
    h.change('新增原因', '委托设计');
    assert.equal(h.button('确认新增并占用 1 席').props.disabled, false);
    h.button('确认新增并占用 1 席').props.onClick();
    await h.flush();
    const writes = env.gov.calls.filter(item => item[0] === 'member-seat');
    assert.equal(writes.length, 1);
    assert.deepEqual(writes[0].slice(1,3), [15,72]);
    assert.equal(writes[0][3].expected_version,7);
    assert.equal(saved,1);
});

test('V065 平台原停用入口指向负责人交接，不能直接关闭业务和席位',async()=>{
    const env=environment();
    const h=env.mount('component/OrganizationGovernancePanels.tsx','OrganizationMemberActionDrawer',{
        organizationId:15,expectedOrganizationVersion:7,member:rosterPage().list[0],groups:[],onClose(){},onSaved(){}
    });
    h.render();
    h.change('调整类型','employment');
    assert.match(h.text(),/机构负责人.*交接/);
    assert.match(h.text(),/回电/);
    assert.equal(h.button('确认调整').props.disabled,true);
    assert.equal(env.gov.calls.some(c=>c[0]==='member-employment'),false);
});
