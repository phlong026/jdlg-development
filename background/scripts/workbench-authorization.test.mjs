// Exercise the production handlers with controlled API completions. No backend writes.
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
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; };
const nodes = node => Array.isArray(node) ? node.flatMap(nodes) : !node || typeof node !== 'object' ? [] : [node, ...nodes(node.props?.children)];
const text = node => Array.isArray(node) ? node.map(text).join('') : node == null || typeof node === 'boolean' ? '' : typeof node === 'object' ? text(node.props?.children) : String(node);
const organization = (id = 1, overrides = {}) => ({ id, name: `机构 ${id}`, enabled: true, status: 'active', starts_at: '2026-11-24T00:00:00+08:00', expires_at: '2027-11-24T00:00:00+08:00', note: '', seat_limit: 10, purchased_seats: 0, used_seats: 9, remaining_seats: 1, unlimited_seats: false, ...overrides });
const user = (id = 7, overrides = {}) => ({ id, nickname: `微信用户 ${id}`, user_type: 'miniprogram', status: 'active', workbench_authorization: { allowed: false, status: 'unauthorized', seat_limit: 10, unlimited_seats: false }, ...overrides });

function environment(overrides = {}) {
    let active;
    const env = { calls: [], afterUnmount: 0, navigations: [], params: { id: '1' } };
    env.api = {
        getWorkbenchOrganizations: async () => ({ list: [organization(1), organization(2)], total: 2, page: 1, page_size: 20 }),
        getWorkbenchOrganization: async id => ({ organization: organization(id), members: [] }),
        getUserList: async () => ({ list: [user()], total: 1 }),
        getUserWorkbenchAuthorization: async () => ({ allowed: false, status: 'unauthorized', message: '请联系管理员开通', seat_limit: 10, unlimited_seats: false }),
        addWorkbenchMember: async (...args) => { env.calls.push({ kind: 'grant', args }); },
        createWorkbenchOrganization: async input => { env.calls.push({ kind: 'create', input }); return organization(3, input); },
        updateWorkbenchOrganization: async (id, input) => { env.calls.push({ kind: 'update', id, input }); return organization(id, input); },
        updateWorkbenchPurchasedSeats: async (id, input) => { env.calls.push({ kind: 'purchased-seats', id, input }); },
        setWorkbenchMemberEnabled: async (...args) => { env.calls.push({ kind: 'member', args }); },
        ...overrides,
    };
    const governanceOrganization = item => ({ ...item, actual_people: item.used_seats, governance_version: 1, migration_status: 'ready', owner: null });
    env.governanceApi = {
        getOrganizationGovernanceList: async params => {
            const result = await env.api.getWorkbenchOrganizations(params);
            const list = result.list.map(governanceOrganization);
            return { ...result, list, counts: {
                all: list.length,
                active: list.filter(item => item.status === 'active').length,
                not_started: list.filter(item => item.status === 'not_started').length,
                expired: list.filter(item => item.status === 'expired').length,
                disabled: list.filter(item => item.status === 'disabled').length,
                full: list.filter(item => !item.unlimited_seats && item.remaining_seats === 0).length,
                unlimited: list.filter(item => item.unlimited_seats).length,
            } };
        },
        getOrganizationGovernanceDetail: async id => {
            const result = await env.api.getWorkbenchOrganization(id);
            const organization = governanceOrganization(result.organization);
            return {
                organization,
                owner: null,
                policy: { version: 1, owner_permissions: ['view', 'approve', 'organization_manage'], supervisor_permissions: ['approve'], organization_management: true },
                groups: [],
                roster_summary: { active_people: organization.actual_people, enabled_seats: organization.used_seats, seat_limit: organization.seat_limit, remaining_seats: organization.remaining_seats, advisor_ready: 0, pending_binding: 0, disabled_people: 0 },
                inflight_consultations: 0,
                migration: { status: 'ready' },
            };
        },
    };
    const react = {
        ...React,
        useState(initial) { const h = active, index = h.cursor++; if (!(index in h.slots)) h.slots[index] = typeof initial === 'function' ? initial() : initial; return [h.slots[index], value => { if (h.unmounted) env.afterUnmount++; h.slots[index] = typeof value === 'function' ? value(h.slots[index]) : value; }]; },
        useRef(initial) { const h = active, index = h.cursor++; if (!(index in h.slots)) h.slots[index] = { current: initial }; return h.slots[index]; },
        useEffect(effect, deps) { const h = active, index = h.cursor++, previous = h.slots[index]; if (!previous || !deps || deps.some((value, i) => !Object.is(value, previous.deps[i]))) { h.slots[index] = { deps, cleanup: previous?.cleanup }; h.pending.push(() => { h.slots[index].cleanup?.(); h.slots[index].cleanup = effect(); }); } },
    };
    const cache = new Map();
    env.load = filename => {
        if (cache.has(filename)) return cache.get(filename);
        const source = fs.readFileSync(path.join(src, filename), 'utf8');
        const code = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, jsx: ts.JsxEmit.React, esModuleInterop: true } }).outputText;
        const module = { exports: {} };
        vm.runInNewContext(code, { module, exports: module.exports, console, require(name) {
            if (name === 'react') return react;
            if (name === 'react-router-dom') return { Link: 'a', useNavigate: () => value => env.navigations.push(value), useParams: () => env.params, useSearchParams: () => [new URLSearchParams(), () => {}] };
            if (name === 'react-icons/fi') return new Proxy({}, { get: () => 'icon' });
            if (name === '../api/users' || name === '../api/workbenchOrganizations') return env.api;
            if (name === '../api/organizationGovernance') return env.governanceApi;
            if (name === '../component/CRMTeamAccess') return {__esModule:true,default:'CRMTeamAccess'};
            if (name === '../component/OrganizationOnboardingDrawer') return {__esModule:true,default:'OrganizationOnboardingDrawer'};
            if (name === '../component/OrganizationGovernancePanels') return { OrganizationPolicyPanel: 'OrganizationPolicyPanel', OrganizationRosterPanel: 'OrganizationRosterPanel', OrganizationEventPanel: 'OrganizationEventPanel', OrganizationAuthorizationDrawer: 'OrganizationAuthorizationDrawer', OrganizationStatusDrawer: 'OrganizationStatusDrawer', OrganizationOwnerChangeDrawer: 'OrganizationOwnerChangeDrawer' };
            if (name === '../component/WorkbenchAuthorization') return env.load('component/WorkbenchAuthorization.tsx');
            if (name === '../utils/displayName') return env.load('utils/displayName.ts');
            if (name === '../utils/workbenchAuthorization') return env.load('utils/workbenchAuthorization.ts');
            if (name.endsWith('.scss')) return {};
            throw new Error(`Unexpected import ${name}`);
        } }, { filename });
        cache.set(filename, module.exports);
        return module.exports;
    };
    env.mount = (filename, exported, props = {}) => {
        const Component = env.load(filename)[exported];
        const h = { cursor: 0, slots: [], pending: [], props, tree: null };
        h.render = () => { active = h; h.cursor = 0; h.tree = Component(h.props); active = null; };
        h.flush = async () => { for (let i = 0; i < 3; i++) { h.render(); h.pending.splice(0).forEach(effect => effect()); await settle(); } h.render(); };
        h.find = predicate => { const value = nodes(h.tree).find(predicate); assert.ok(value, 'Expected rendered node'); return value; };
        h.button = label => h.find(node => node.type === 'button' && text(node) === label);
        h.field = label => nodes(h.find(node => node.type === 'label' && text(node).startsWith(label))).find(node => ['input', 'textarea'].includes(node.type));
        h.change = (label, value) => { h.field(label).props.onChange({ target: { value } }); h.render(); };
        h.submit = () => h.find(node => node.type === 'form').props.onSubmit({ preventDefault() {} });
        h.pick = id => { const row = h.find(node => node.type === 'button' && node.key === String(id) && node.props.className?.includes('org-picker-row')); row.props.onClick(); h.render(); };
        h.unmount = () => { h.slots.forEach(slot => slot?.cleanup?.()); h.unmounted = true; };
        h.render();
        return h;
    };
    return env;
}

test('authorization dates round-trip inclusive Beijing dates, including leap day and year boundaries', () => {
    const api = environment().load('utils/workbenchAuthorization.ts');
    const value = api.authorizationDatePayload('2026-11-24', '2027-11-23');
    assert.equal(value.starts_at, '2026-11-24T00:00:00+08:00');
    assert.equal(value.expires_at, '2027-11-24T00:00:00+08:00');
    assert.equal(api.authorizationDate(value.expires_at, true), '2027-11-23');
    assert.equal(api.authorizationDate('2027-11-23T16:00:00Z', true), '2027-11-23');
    assert.equal(api.authorizationDatePayload('2028-02-29', '2028-02-29').expires_at, '2028-03-01T00:00:00+08:00');
    assert.equal(api.authorizationDatePayload('2026-12-31', '2026-12-31').expires_at, '2027-01-01T00:00:00+08:00');
    assert.throws(() => api.authorizationDatePayload('2026-02-29', '2026-03-01'), /有效/);
    assert.throws(() => api.authorizationDatePayload('2027-01-02', '2027-01-01'), /早于/);
});

test('institution details belong to the institution tab; CRM scopes and command search never expose a parameterized link', () => {
    const nav = environment().load('component/navConfig.ts');
    const where = nav.locate('/organizations/23');
    assert.equal(where.group.id, 'users');
    assert.equal(where.page.parentPath, '/organizations');
    assert.equal(nav.locate('/organizations/23/extra'), undefined);
    assert.equal(nav.locate('/organizations/23', nav.visibleGroups('crm_only', true)), undefined);
    assert.ok(nav.searchablePages(nav.navGroups).some(item => item.path === '/organizations'));
    assert.ok(nav.searchablePages(nav.navGroups).every(item => !item.path.includes(':')));
});

test('renewal sends exact day boundaries without overwriting enabled state; duplicate and stale close cannot unlock a pending save', async () => {
    const pending = deferred();
    const env = environment();
    env.api.updateWorkbenchOrganization = (id, input) => { env.calls.push({ id, input }); return pending.promise; };
    let closes = 0, saved = 0;
    const h = env.mount('component/WorkbenchAuthorization.tsx', 'OrganizationEditor', { organization: organization(), onClose: () => closes++, onSaved: () => saved++ });
    await h.flush();
    h.change('截止日期', '2028-01-31');
    const oldClose = h.tree.props.onClose;
    const submit = h.find(node => node.type === 'form').props.onSubmit;
    const first = submit({ preventDefault() {} });
    oldClose(); await submit({ preventDefault() {} }); h.render();
    assert.equal(closes, 0); assert.equal(env.calls.length, 1);
    assert.equal(env.calls[0].input.expires_at, '2028-02-01T00:00:00+08:00');
    assert.equal('enabled' in env.calls[0].input, false);
    assert.equal('purchased_seats' in env.calls[0].input, false);
    assert.equal(h.button('保存中…').props.disabled, true);
    pending.reject(new Error('fixture save failure')); await first; h.render();
    assert.match(text(h.tree), /fixture save failure/);
    assert.equal(h.field('截止日期').props.value, '2028-01-31');
    env.api.updateWorkbenchOrganization = async () => organization();
    await h.submit(); assert.equal(saved, 1);
});

test('grant blocks the next seat at the actual purchased limit and users with another enabled institution without issuing a write', async () => {
    const env = environment({ getWorkbenchOrganization: async id => ({ organization: organization(id, { purchased_seats: 2, seat_limit: 12, used_seats: 12, remaining_seats: 0 }), members: [] }) });
    let h = env.mount('component/WorkbenchAuthorization.tsx', 'AuthorizationGrantDrawer', { organization: organization(), onClose() {}, onSaved() {} });
    await h.flush(); h.pick(7);
    assert.equal(h.button('确认授权').props.disabled, true); await h.submit(); assert.equal(env.calls.length, 0);
    assert.match(text(h.tree), /12 个名额已满/);
    env.api.getWorkbenchOrganization = async id => ({ organization: organization(id), members: [] });
    h = env.mount('component/WorkbenchAuthorization.tsx', 'AuthorizationGrantDrawer', { user: user(7, { workbench_authorization: { status: 'organization_disabled', member_enabled: true, organization_id: 99, organization_name: '原机构' } }), onClose() {}, onSaved() {} });
    await h.flush(); h.pick(1); await h.flush();
    assert.match(text(h.tree), /先在原机构明确停用/);
    assert.equal(h.button('确认授权').props.disabled, true); await h.submit(); assert.equal(env.calls.length, 0);
});

test('legacy unlimited institution stays selectable and grantable while every capacity surface says unlimited', async () => {
    const legacy = organization(8, { name: '存量工作台授权', seat_limit: 0, used_seats: 15, remaining_seats: 0, unlimited_seats: true });
    const env = environment({
        getWorkbenchOrganizations: async () => ({ list: [legacy], total: 1, page: 1, page_size: 20 }),
        getWorkbenchOrganization: async () => ({ organization: legacy, members: [] }),
    });

    const grant = env.mount('component/WorkbenchAuthorization.tsx', 'AuthorizationGrantDrawer', { user: user(), onClose() {}, onSaved() {} });
    await grant.flush(); grant.pick(8); await grant.flush();
    assert.match(text(grant.tree), /不限名额/);
    assert.doesNotMatch(text(grant.tree), /名额已满|15\/0/);
    assert.equal(grant.button('确认授权').props.disabled, false);
    await grant.submit();
    assert.deepEqual(env.calls[0], { kind: 'grant', args: [8, 7] });

    const list = env.mount('pages/organizations.tsx', 'default');
    await list.flush();
    assert.match(text(list.tree), /已用 15 个.*不限名额/);
    assert.doesNotMatch(text(list.tree), /15 \/ 0|名额已满/);

    const detail = env.mount('pages/organizationDetail.tsx', 'OrganizationDetailContent', { id: 8 });
    await detail.flush();
    assert.match(text(detail.tree), /已用 15 个（不限）.*存量不限名额/);
    assert.doesNotMatch(text(detail.tree), /10 个名额已满/);
});

test('purchased-seat editor submits total seats with optimistic version, preserves conflicts, and stays hidden for unlimited institutions', async () => {
    const normal = organization(3, { purchased_seats: 2, seat_limit: 12, used_seats: 11, remaining_seats: 1 });
    const conflict = Object.assign(new Error('加购名额已由其他管理员修改'), { status: 409 });
    const env = environment({
        getWorkbenchOrganization: async () => ({
            organization: normal,
            members: [],
            seat_changes: [{ previous_purchased_seats: 1, purchased_seats: 2, operator_user_id: 9, created_at: '2026-11-27T10:00:00+08:00' }],
        }),
        updateWorkbenchPurchasedSeats: async (id, input) => { env.calls.push({ kind: 'purchased-seats', id, input }); throw conflict; },
    });
    const h = env.mount('pages/organizationDetail.tsx', 'OrganizationDetailContent', { id: 3 });
    await h.flush();
    assert.match(text(h.tree), /基础 10 \+ 加购 2，余 1 个/);
    assert.equal(h.button('续期与容量').props.disabled, undefined);
    const editor = env.mount('pages/organizationDetail.tsx', 'PurchasedSeatsEditor', { organization: normal, onClose() {}, onSaved() {} });
    assert.equal(editor.tree.type, 'form');
    assert.equal(editor.field('总账号上限').props.value, '12');
    assert.match(text(editor.tree), /基础 10 个.*加购 2 个/);
    editor.change('总账号上限', '10');
    assert.equal(editor.button('确认调整').props.disabled, true);
    assert.match(text(editor.tree), /不能低于已用账号/);
    editor.change('总账号上限', '13');
    await editor.submit(); editor.render();
    assert.equal(env.calls[0].kind, 'purchased-seats');
    assert.equal(env.calls[0].id, 3);
    assert.equal(env.calls[0].input.purchased_seats, 3);
    assert.equal(env.calls[0].input.expected_purchased_seats, 2);
    assert.match(text(editor.tree), /加购名额已由其他管理员修改.*当前输入已保留.*刷新机构详情后重试/);
    assert.equal(editor.field('总账号上限').props.value, '13');
    assert.equal(editor.button('确认调整').props.disabled, true);

    const fallbackEnv = environment({ updateWorkbenchPurchasedSeats: async () => { throw Object.assign(new Error(''), { status: 409 }); } });
    const fallbackEditor = fallbackEnv.mount('pages/organizationDetail.tsx', 'PurchasedSeatsEditor', { organization: normal, onClose() {}, onSaved() {} });
    fallbackEditor.change('总账号上限', '13');
    await fallbackEditor.submit(); fallbackEditor.render();
    assert.match(text(fallbackEditor.tree), /机构状态已变化，请刷新后重试.*当前输入已保留/);
    assert.equal(fallbackEditor.button('确认调整').props.disabled, true);

    const unlimitedEnv = environment({ getWorkbenchOrganization: async () => ({ organization: organization(8, { unlimited_seats: true, seat_limit: 0, purchased_seats: 0, used_seats: 20, remaining_seats: 0 }), members: [] }) });
    const unlimited = unlimitedEnv.mount('pages/organizationDetail.tsx', 'OrganizationDetailContent', { id: 8 });
    await unlimited.flush();
    assert.match(text(unlimited.tree), /已用 20 个（不限）.*存量不限名额/);
    assert.doesNotMatch(text(unlimited.tree), /基础 10 \+ 加购/);
});

test('late institution selection cannot replace the current target; only one grant submits and unmount ignores its result', async () => {
    const selectedA = deferred(), selectedB = deferred(), mutation = deferred();
    const env = environment({ getWorkbenchOrganization: id => id === 1 ? selectedA.promise : selectedB.promise });
    env.api.addWorkbenchMember = (...args) => { env.calls.push(args); return mutation.promise; };
    let saves = 0, closes = 0;
    const h = env.mount('component/WorkbenchAuthorization.tsx', 'AuthorizationGrantDrawer', { user: user(), onClose: () => closes++, onSaved: () => saves++ });
    await h.flush(); h.pick(1); h.pick(2);
    selectedB.resolve({ organization: organization(2), members: [] }); await h.flush();
    selectedA.resolve({ organization: organization(1), members: [] }); await h.flush();
    const summary = h.find(node => node.props.className === 'org-selection-summary' && text(node).includes('有效期'));
    assert.match(text(summary), /机构 2/); assert.doesNotMatch(text(summary), /机构 1/);
    const oldClose = h.tree.props.onClose;
    const first = h.submit(); oldClose(); await h.submit();
    assert.equal(closes, 0); assert.equal(env.calls.length, 1); assert.deepEqual(env.calls[0], [2, 7]);
    h.unmount(); mutation.resolve(); await first;
    assert.equal(saves, 0); assert.equal(env.afterUnmount, 0);
});

test('a capacity conflict refreshes the selected institution and prevents a blind retry', async () => {
    const env = environment();
    const h = env.mount('component/WorkbenchAuthorization.tsx', 'AuthorizationGrantDrawer', { user: user(), onClose() {}, onSaved() {} });
    await h.flush(); h.pick(1); await h.flush();
    env.api.addWorkbenchMember = async () => { throw new Error('机构名额已满'); };
    env.api.getWorkbenchOrganization = async id => ({ organization: organization(id, { used_seats: 10, remaining_seats: 0 }), members: [] });
    await h.submit(); h.render();
    assert.match(text(h.tree), /机构名额已满/);
    assert.equal(h.button('确认授权').props.disabled, true);
});

test('switching user ignores stale entitlement responses and loading errors do not become an unauthorized grant action', async () => {
    const first = deferred(), second = deferred();
    const env = environment({ getUserWorkbenchAuthorization: id => id === 1 ? first.promise : second.promise });
    const h = env.mount('component/WorkbenchAuthorization.tsx', 'UserWorkbenchAuthorizationCard', { user: user(1) });
    await h.flush(); h.props = { user: user(2) }; await h.flush();
    second.reject(new Error('fixture auth load failure')); await h.flush();
    first.resolve({ allowed: true, status: 'active', organization_id: 77, organization_name: '旧用户机构', member_enabled: true }); await h.flush();
    assert.match(text(h.tree), /fixture auth load failure/);
    assert.doesNotMatch(text(h.tree), /旧用户机构|开通工作台/);
});
