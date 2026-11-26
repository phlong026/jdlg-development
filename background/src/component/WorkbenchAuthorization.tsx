import React, { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { FiX, FiSearch, FiShield } from 'react-icons/fi';
import { getUserList, type User } from '../api/users';
import {
    addWorkbenchMember, createWorkbenchOrganization, getUserWorkbenchAuthorization,
    getWorkbenchOrganization, getWorkbenchOrganizations, updateWorkbenchOrganization,
    type WorkbenchAuthorization, type WorkbenchOrganization,
} from '../api/workbenchOrganizations';
import { formatUserName } from '../utils/displayName';
import {
    authorizationDate, authorizationDatePayload, authorizationDateRange,
    organizationDetailPath, organizationHasAvailableSeat, organizationSeatAvailabilityLabel,
    organizationSeatCountLabel, ORGANIZATION_STATUS_LABELS, WORKBENCH_STATUS_LABELS,
} from '../utils/workbenchAuthorization';
import './workbenchAuthorization.scss';

export function WorkbenchAuthorizationStatus({ value }: { value?: WorkbenchAuthorization }) {
    if (!value) return <span className="org-status neutral">未加载</span>;
    return <span className={`org-status ${value.status === 'active' ? 'active' : value.status === 'not_started' ? 'pending' : 'neutral'}`} title={value.message}>
        {WORKBENCH_STATUS_LABELS[value.status] || '暂不可用'}
    </span>;
}

export function AuthorizationDrawer({ title, busy, onClose, children }: {
    title: string; busy: boolean; onClose: () => void; children: React.ReactNode;
}) {
    return <div className="org-overlay" onClick={() => { if (!busy) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label={title} onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head"><h2>{title}</h2><button type="button" className="org-icon-button org-drawer-close" aria-label="关闭窗口" disabled={busy} onClick={onClose}><FiX /></button></header>
            {children}
        </section>
    </div>;
}

export function OrganizationEditor({ organization, onClose, onSaved }: {
    organization?: WorkbenchOrganization; onClose: () => void; onSaved: (organization: WorkbenchOrganization) => void;
}) {
    const [name, setName] = useState(organization?.name || '');
    const [start, setStart] = useState(organization ? authorizationDate(organization.starts_at) : '');
    const [end, setEnd] = useState(organization ? authorizationDate(organization.expires_at, true) : '');
    const [note, setNote] = useState(organization?.note || '');
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    const close = () => { if (!inFlight.current) onClose(); };
    const save = async (event: React.FormEvent) => {
        event.preventDefault();
        if (inFlight.current || !alive.current) return;
        setError('');
        if (!name.trim()) { setError('请填写机构名称'); return; }
        let dates;
        try { dates = authorizationDatePayload(start, end); } catch (cause) { setError((cause as Error).message); return; }
        inFlight.current = true;
        setBusy(true);
        try {
            const input = { name: name.trim(), ...dates, note: note.trim() };
            // 续期不覆盖其他管理员刚修改的启用状态；机构停用由独立操作处理。
            const saved = organization ? await updateWorkbenchOrganization(organization.id, input) : await createWorkbenchOrganization({ ...input, enabled: true });
            if (alive.current) onSaved(saved);
        } catch (cause) {
            if (alive.current) setError((cause as Error).message || '保存失败，请重试');
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };
    return <AuthorizationDrawer title={organization ? '编辑机构与有效期' : '新建机构授权'} busy={busy} onClose={close}>
        <form onSubmit={save} className="org-form">
            <div className="org-drawer-body">
                <p className="org-help">账号按机构有效期使用设计师工作台。</p>
                <label>机构名称<input required maxLength={120} value={name} disabled={busy} onChange={event => { if (!inFlight.current) setName(event.target.value); }} placeholder="请输入公司或机构名称" /></label>
                <label>账号上限<input value={organization?.unlimited_seats ? '不限名额（存量授权）' : organization ? `${organization.seat_limit} 个启用账号（含加购 ${organization.purchased_seats} 个）` : '10 个基础账号'} readOnly /></label>
                <div className="org-date-fields">
                    <label>开始日期<input type="date" required value={start} disabled={busy} onChange={event => { if (!inFlight.current) setStart(event.target.value); }} /></label>
                    <label>截止日期<input type="date" required min={start || undefined} value={end} disabled={busy} onChange={event => { if (!inFlight.current) setEnd(event.target.value); }} /></label>
                </div>
                <p className="org-help">北京时间，包含截止日期当日。续期后，已启用成员按新的有效期使用。</p>
                <label>备注（选填）<textarea rows={3} maxLength={500} value={note} disabled={busy} onChange={event => { if (!inFlight.current) setNote(event.target.value); }} placeholder="机构授权的补充说明" /></label>
                <div className="org-notice">授权期内，设计师工作台内的功能不另收费。AI 视频为独立功能，单独计费。</div>
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={close}>取消</button><button type="submit" className="org-button primary" disabled={busy}>{busy ? '保存中…' : organization ? '保存修改' : '创建机构'}</button></footer>
        </form>
    </AuthorizationDrawer>;
}

// 一种固定对象：机构详情里选已有用户，用户详情里选机构。
// 服务端再次核对账号、机构状态、有效期与并发席位；界面的余量仅用于操作提示。
export function AuthorizationGrantDrawer({ organization: fixedOrganization, user: fixedUser, onClose, onSaved }: {
    organization?: WorkbenchOrganization; user?: User; onClose: () => void; onSaved: () => void;
}) {
    const [organization, setOrganization] = useState<WorkbenchOrganization | null>(null);
    const [user, setUser] = useState<User | null>(fixedUser || null);
    const [keyword, setKeyword] = useState('');
    const [query, setQuery] = useState('');
    const [page, setPage] = useState(1);
    const [total, setTotal] = useState(0);
    const [organizations, setOrganizations] = useState<WorkbenchOrganization[]>([]);
    const [users, setUsers] = useState<User[]>([]);
    const [loading, setLoading] = useState(true);
    const [organizationLoading, setOrganizationLoading] = useState(false);
    const [error, setError] = useState('');
    const [loadError, setLoadError] = useState('');
    const [reload, setReload] = useState(0);
    const [busy, setBusy] = useState(false);
    const inFlight = useRef(false);
    const alive = useRef(true);
    const selectionRequest = useRef(0);
    useEffect(() => { alive.current = true; return () => { alive.current = false; selectionRequest.current += 1; }; }, []);
    useEffect(() => {
        let current = true;
        setLoading(true); setLoadError(''); setUsers([]); setOrganizations([]);
        const load = async () => {
            try {
                if (fixedOrganization) {
                    const [detail, result] = await Promise.all([
                        getWorkbenchOrganization(fixedOrganization.id), getUserList({ keyword: query, page, page_size: 20 }),
                    ]);
                    if (current) { setOrganization(detail.organization); setUsers(result.list.filter(item => item.user_type === 'miniprogram')); setTotal(result.total); }
                } else {
                    const result = await getWorkbenchOrganizations({ keyword: query, page, page_size: 20 });
                    if (current) { setOrganizations(result.list); setTotal(result.total); }
                }
            } catch (cause) {
                if (current) { setLoadError((cause as Error).message || '候选数据加载失败'); if (fixedOrganization) setOrganization(null); }
            } finally { if (current) setLoading(false); }
        };
        void load();
        return () => { current = false; };
    }, [fixedOrganization?.id, query, page, reload]);

    const selectOrganization = async (item: WorkbenchOrganization) => {
        if (inFlight.current) return;
        const request = ++selectionRequest.current;
        setOrganization(null); setOrganizationLoading(true); setError('');
        try {
            const detail = await getWorkbenchOrganization(item.id);
            if (alive.current && request === selectionRequest.current) setOrganization(detail.organization);
        } catch (cause) {
            if (alive.current && request === selectionRequest.current) setError((cause as Error).message || '机构数据加载失败');
        } finally { if (alive.current && request === selectionRequest.current) setOrganizationLoading(false); }
    };
    const close = () => { if (!inFlight.current) onClose(); };
    const search = () => { if (!inFlight.current) { setQuery(keyword.trim()); setPage(1); setReload(value => value + 1); } };
    const currentGrant = user?.workbench_authorization;
    const existingCompany = currentGrant?.member_enabled && currentGrant.organization_id && currentGrant.organization_id !== organization?.id;
    const sameEnabledMember = currentGrant?.member_enabled && currentGrant.organization_id === organization?.id;
    const full = !!organization && !organizationHasAvailableSeat(organization) && !sameEnabledMember;
    const canSubmit = !!organization && !!user && user.user_type === 'miniprogram' && user.status !== 'banned' && !existingCompany && !full && !loading && !organizationLoading;
    const save = async (event: React.FormEvent) => {
        event.preventDefault();
        if (inFlight.current || !alive.current || !canSubmit || !organization || !user) return;
        inFlight.current = true; setBusy(true); setError('');
        try {
            await addWorkbenchMember(organization.id, user.id);
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) {
                setError((cause as Error).message || '授权失败，请重试');
                // 余量可能已被其他管理员使用，刷新后再决定是否能重试。
                setOrganization(null);
                try {
                    const fresh = await getWorkbenchOrganization(organization.id);
                    if (alive.current) setOrganization(fresh.organization);
                } catch {
                    if (alive.current) setLoadError('最新机构余量未加载，请重新加载后再授权');
                }
            }
        } finally { inFlight.current = false; if (alive.current) setBusy(false); }
    };
    return <AuthorizationDrawer title={fixedOrganization ? '添加授权账号' : '开通设计师工作台'} busy={busy} onClose={close}>
        <form onSubmit={save} className="org-form">
            <div className="org-drawer-body">
                {fixedUser && <div className="org-selection-summary"><strong>{formatUserName(fixedUser, fixedUser.id)}</strong><span>用户 ID {fixedUser.id} · 使用原微信账号登录</span></div>}
                <label>{fixedOrganization ? '选择已有微信用户' : '选择授权机构'}</label>
                <div className="org-search-row">
                    <input aria-label={fixedOrganization ? '搜索已有用户' : '搜索机构'} placeholder={fixedOrganization ? '搜索 ID / 昵称 / 手机号' : '搜索机构名称'} value={keyword} disabled={busy} onChange={event => { if (!inFlight.current) setKeyword(event.target.value); }} onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); search(); } }} />
                    <button type="button" className="org-button" disabled={busy || loading} onClick={search}><FiSearch />搜索</button>
                </div>
                {loadError ? <div className="org-error" role="alert">{loadError}<button type="button" className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div>
                    : loading ? <p className="org-help" role="status">正在加载…</p>
                        : <div className="org-picker-list">
                            {fixedOrganization ? users.map(item => <button key={item.id} type="button" className={`org-picker-row ${user?.id === item.id ? 'selected' : ''}`} disabled={busy || item.status === 'banned'} onClick={() => { if (!inFlight.current) { setUser(item); setError(''); } }}>
                                <span><strong>{formatUserName(item, item.id)}</strong><small>ID {item.id} · {item.phone || '未授权手机号'}</small></span><WorkbenchAuthorizationStatus value={item.workbench_authorization} />
                            </button>) : organizations.map(item => <button key={item.id} type="button" className={`org-picker-row ${organization?.id === item.id ? 'selected' : ''}`} disabled={busy} onClick={() => void selectOrganization(item)}>
                                <span><strong>{item.name}</strong><small>{ORGANIZATION_STATUS_LABELS[item.status]} · {organizationSeatCountLabel(item)}</small></span><span>{organizationSeatAvailabilityLabel(item)}</span>
                            </button>)}
                            {(fixedOrganization ? users : organizations).length === 0 && <p className="org-empty">暂无符合条件的{fixedOrganization ? '已有微信用户' : '机构'}。</p>}
                        </div>}
                {!loading && total > 20 && <div className="org-pagination"><button type="button" className="org-button" disabled={busy || page <= 1} onClick={() => setPage(value => value - 1)}>上一页</button><span>{page} / {Math.ceil(total / 20)}</span><button type="button" className="org-button" disabled={busy || page * 20 >= total} onClick={() => setPage(value => value + 1)}>下一页</button></div>}
                {organizationLoading && <p className="org-help">正在核对机构名额…</p>}
                {organization && <div className="org-selection-summary"><strong>{organization.name}</strong><span>{organizationSeatCountLabel(organization)} · {organizationSeatAvailabilityLabel(organization)}</span><span>有效期：{authorizationDateRange(organization.starts_at, organization.expires_at)}</span><span>机构状态：{ORGANIZATION_STATUS_LABELS[organization.status]}</span></div>}
                {fixedOrganization && user && <p className="org-help">将授权给 {formatUserName(user, user.id)}（ID {user.id}），{organization?.unlimited_seats ? '计入已用账号，不限制名额。' : '占用 1 个启用名额。'}</p>}
                {full && organization && <p className="org-error">该机构 {organization.seat_limit} 个名额已满，请先停用不再使用的成员。</p>}
                {existingCompany && <p className="org-error">该用户在「{currentGrant?.organization_name}」已有启用名额。请先在原机构明确停用，再重新授权。</p>}
                {organization && organization.status !== 'active' && <p className="org-notice">可以预先分配账号；只有机构启用且处于有效期内，成员才可使用工作台。</p>}
                <p className="org-help">授权沿用原微信账号及个人项目、内容和客户数据。AI 视频权限与计费独立。</p>
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={close}>取消</button><button type="submit" className="org-button primary" disabled={busy || !canSubmit}>{busy ? '授权中…' : '确认授权'}</button></footer>
        </form>
    </AuthorizationDrawer>;
}

export function UserWorkbenchAuthorizationCard({ user }: { user: User }) {
    const [authorization, setAuthorization] = useState<WorkbenchAuthorization | null>(null);
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(true);
    const [showGrant, setShowGrant] = useState(false);
    const [reload, setReload] = useState(0);
    useEffect(() => {
        let current = true;
        setAuthorization(null); setError(''); setLoading(true); setShowGrant(false);
        getUserWorkbenchAuthorization(user.id).then(value => { if (current) setAuthorization(value); })
            .catch(cause => { if (current) setError(cause.message || '授权状态加载失败'); })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [user.id, user.updated_at, reload]);
    return <section className="org-authorization-card">
        <div className="org-card-title"><h3><FiShield />设计师工作台授权</h3>{authorization && <WorkbenchAuthorizationStatus value={authorization} />}</div>
        {loading ? <p className="org-help">正在核对授权状态…</p> : error ? <div className="org-error" role="alert">{error}<button className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div> : authorization && <>
            <div className="org-card-body"><div><strong>{authorization.organization_name || '尚未分配授权机构'}</strong><p>{authorization.organization_id ? authorizationDateRange(authorization.starts_at, authorization.expires_at) : '设计师认证保留；工作台需单独授权。'}</p><p>{authorization.message}</p></div><div className="org-actions">
                {authorization.organization_id && <Link className="org-button" to={organizationDetailPath(authorization.organization_id)}>管理所属机构</Link>}
                {!authorization.member_enabled && user.user_type === 'miniprogram' && user.status !== 'banned' && <button className="org-button primary" onClick={() => setShowGrant(true)}>开通工作台</button>}
            </div></div>
            <p className="org-help">工作台授权、设计师认证、会员权益与账号状态分别管理。授权期内工作台功能不另收费，AI 视频单独计费。</p>
        </>}
        {showGrant && <AuthorizationGrantDrawer key={user.id} user={{ ...user, workbench_authorization: authorization || undefined }} onClose={() => setShowGrant(false)} onSaved={() => { setShowGrant(false); setReload(value => value + 1); }} />}
    </section>;
}
