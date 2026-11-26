import React, { useEffect, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { FiArrowLeft, FiPlus } from 'react-icons/fi';
import {
    getWorkbenchOrganization, setWorkbenchMemberEnabled, updateWorkbenchOrganization, updateWorkbenchPurchasedSeats,
    type OrganizationDetail, type WorkbenchOrganization, type WorkbenchOrganizationMember,
} from '../api/workbenchOrganizations';
import { AuthorizationDrawer, AuthorizationGrantDrawer, OrganizationEditor, WorkbenchAuthorizationStatus } from '../component/WorkbenchAuthorization';
import { formatUserName } from '../utils/displayName';
import {
    authorizationDateRange, organizationHasAvailableSeat, organizationSeatAvailabilityLabel,
    organizationSeatCountLabel, ORGANIZATION_STATUS_LABELS,
} from '../utils/workbenchAuthorization';
import '../component/workbenchAuthorization.scss';

type StateChange = { enabled: boolean; member?: WorkbenchOrganizationMember };
const BASE_SEATS = 10;
const MAX_TOTAL_SEATS = 2_147_483_647;

const formatDateTime = (value: string): string => {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? '时间未知' : date.toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai' });
};

export function PurchasedSeatsEditor({ organization, onClose, onSaved }: {
    organization: WorkbenchOrganization; onClose: () => void; onSaved: () => void;
}) {
    const [value, setValue] = useState(String(organization.seat_limit));
    const [error, setError] = useState('');
    const [conflict, setConflict] = useState(false);
    const [busy, setBusy] = useState(false);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    const totalSeats = /^\d+$/.test(value) ? Number(value) : Number.NaN;
    const validInteger = Number.isSafeInteger(totalSeats) && totalSeats <= MAX_TOTAL_SEATS;
    const belowBase = validInteger && totalSeats < BASE_SEATS;
    const belowUsed = validInteger && totalSeats < organization.used_seats;
    const unchanged = totalSeats === organization.seat_limit;
    const purchasedSeats = validInteger ? totalSeats - BASE_SEATS : Number.NaN;
    const canSubmit = validInteger && !belowBase && !belowUsed && !unchanged && !conflict;
    const close = () => { if (!inFlight.current) onClose(); };
    const save = async (event: React.FormEvent) => {
        event.preventDefault();
        if (inFlight.current || !alive.current || !canSubmit) return;
        inFlight.current = true; setBusy(true); setError('');
        try {
            await updateWorkbenchPurchasedSeats(organization.id, {
                purchased_seats: purchasedSeats,
                expected_purchased_seats: organization.purchased_seats,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) {
                const failure = cause as Error & { status?: number };
                if (failure.status === 409) {
                    setConflict(true);
                    const reason = failure.message.trim();
                    setError(reason ? `${reason}。当前输入已保留，请刷新机构详情后重试。` : '机构状态已变化，请刷新后重试。当前输入已保留。');
                } else setError(failure.message || '账号上限调整失败，请重试');
            }
        } finally { inFlight.current = false; if (alive.current) setBusy(false); }
    };
    return <form className="org-seat-editor" onSubmit={save}>
        <div className="org-actions">
            <label className="org-actions">
                总账号上限
                <input type="number" min={BASE_SEATS} max={MAX_TOTAL_SEATS} step="1" inputMode="numeric" autoFocus
                    value={value} disabled={busy || conflict}
                    onChange={event => { setValue(event.target.value); setError(''); }} />
            </label>
            <button type="submit" className="org-button primary" disabled={busy || !canSubmit}>{busy ? '保存中…' : '确认调整'}</button>
            <button type="button" className="org-button" disabled={busy} onClick={close}>取消</button>
        </div>
        {validInteger && !belowBase && <p className="org-help">基础 {BASE_SEATS} 个 + 加购 {purchasedSeats} 个。加购名额与机构同时到期。</p>}
        {!validInteger && <p className="org-error">请输入有效的整数上限。</p>}
        {belowBase && <p className="org-error">总账号上限不能低于基础名额 {BASE_SEATS} 个。</p>}
        {belowUsed && <p className="org-error">总账号上限不能低于已用账号 {organization.used_seats} 个。</p>}
        {error && <p className="org-error" role="alert">{error}</p>}
    </form>;
}

export function OrganizationDetailContent({ id }: { id: number }) {
    const [detail, setDetail] = useState<OrganizationDetail | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    const [edit, setEdit] = useState(false);
    const [editSeats, setEditSeats] = useState(false);
    const [grant, setGrant] = useState(false);
    const [change, setChange] = useState<StateChange | null>(null);
    const [changeError, setChangeError] = useState('');
    const [busy, setBusy] = useState(false);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    useEffect(() => {
        let current = true;
        setLoading(true); setError(''); setDetail(null);
        getWorkbenchOrganization(id)
            .then(value => { if (current) setDetail(value); })
            .catch(cause => { if (current) setError(cause.message || '机构详情加载失败'); })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [id, reload]);
    const openChange = (value: StateChange) => { if (inFlight.current) return; setChangeError(''); setChange(value); };
    const closeChange = () => { if (!inFlight.current) setChange(null); };
    const submitChange = async () => {
        if (inFlight.current || !alive.current || !change || !detail) return;
        inFlight.current = true; setBusy(true); setChangeError('');
        try {
            if (change.member) await setWorkbenchMemberEnabled(id, change.member.user_id, change.enabled);
            else await updateWorkbenchOrganization(id, { enabled: change.enabled });
            if (alive.current) { setChange(null); setReload(value => value + 1); }
        } catch (cause) {
            if (alive.current) setChangeError((cause as Error).message || '操作失败，请重试');
        } finally { inFlight.current = false; if (alive.current) setBusy(false); }
    };
    const organization = detail?.organization;
    const changeTitle = change ? `${change.enabled ? '启用' : '停用'}${change.member ? '成员账号' : '机构授权'}` : '';
    return <div className="org-page">
        <div><Link to="/organizations" className="org-link"><FiArrowLeft /> 返回机构列表</Link></div>
        {error ? <section className="org-card"><div className="org-error" role="alert">{error}<button className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div></section>
            : loading || !organization || !detail ? <section className="org-card org-empty" role="status">正在加载机构详情…</section>
                : <>
                    <section className="org-card">
                        <div className="org-card-title"><div><h2>{organization.name}<span className={`org-status ${organization.status === 'active' ? 'active' : organization.status === 'not_started' ? 'pending' : 'neutral'}`}>{ORGANIZATION_STATUS_LABELS[organization.status]}</span></h2><p className="org-help">机构 ID {organization.id}</p></div><div className="org-actions"><button className="org-button" onClick={() => setEdit(true)}>编辑 / 续期</button><button className={`org-button ${organization.enabled ? 'danger' : ''}`} onClick={() => openChange({ enabled: !organization.enabled })}>{organization.enabled ? '停用机构' : '启用机构'}</button></div></div>
                        <div className="org-card-meta">
                            <div>
                                <span>启用账号</span>
                                <div className="org-actions">
                                    <strong>{organizationSeatCountLabel(organization)}，{organizationSeatAvailabilityLabel(organization)}</strong>
                                    {!organization.unlimited_seats && !editSeats && <button type="button" className="org-link" onClick={() => setEditSeats(true)}>修改上限</button>}
                                </div>
                                {!organization.unlimited_seats && (editSeats
                                    ? <PurchasedSeatsEditor organization={organization} onClose={() => setEditSeats(false)}
                                        onSaved={() => { setEditSeats(false); setReload(value => value + 1); }} />
                                    : <span>基础名额 {BASE_SEATS} 个 · 加购名额 {organization.purchased_seats} 个 · 总上限 {organization.seat_limit} 个</span>)}
                            </div>
                            <div><span>有效期（北京时间）</span><strong>{authorizationDateRange(organization.starts_at, organization.expires_at)}</strong></div>
                        </div>
                        {organization.note && <p className="org-help">备注：{organization.note}</p>}
                    </section>
                    <div className="org-notice">只有机构已启用、处于有效期内且成员账号已启用，才能使用工作台。{organization.unlimited_seats ? '本机构不限名额，' : '停用成员会释放名额，'}历史记录和个人资料仍保留。AI 视频独立计费。</div>
                    <section className="org-card">
                        <div className="org-card-title"><div><h3>授权账号</h3><p className="org-help">已启用 {organization.used_seats} 个 · {organizationSeatAvailabilityLabel(organization)} · 历史记录 {detail.members.length} 条</p></div><div className="org-actions"><button className="org-button" onClick={() => setReload(value => value + 1)}>刷新</button><button className="org-button primary" disabled={!organizationHasAvailableSeat(organization)} onClick={() => setGrant(true)}><FiPlus />添加账号</button></div></div>
                        {!organizationHasAvailableSeat(organization) && <p className="org-help">{organization.seat_limit} 个名额已满。停用不再使用的账号，或修改账号上限后，可为其他用户授权。</p>}
                        <div className="org-table-wrap"><table className="org-table"><thead><tr><th>微信用户</th><th>手机号</th><th>成员账号</th><th>工作台状态</th><th>操作</th></tr></thead><tbody>
                            {detail.members.length === 0 ? <tr><td colSpan={5} className="org-empty">尚未添加账号。请从已注册的微信用户中选择。</td></tr> : detail.members.map(member => <tr key={member.user_id}>
                                <td><strong>{formatUserName({ nickname: member.nickname, phone: member.phone_masked, username: member.username }, member.user_id)}</strong><small>ID {member.user_id}</small></td>
                                <td>{member.phone_masked || '未授权手机号'}</td>
                                <td><span className={`org-status ${member.enabled ? 'active' : 'neutral'}`}>{member.enabled ? '已启用' : '已停用'}</span><small>{organization.unlimited_seats ? member.enabled ? '计入已用账号，不限名额' : '未计入已用账号' : member.enabled ? '占用 1 个名额' : '不占用名额'}</small></td>
                                <td><WorkbenchAuthorizationStatus value={member.authorization} /></td>
                                <td><div className="org-actions"><Link className="org-link" to={`/user-workbench?userId=${member.user_id}`}>用户详情</Link><button className="org-link" disabled={!member.enabled && !organizationHasAvailableSeat(organization)} onClick={() => openChange({ member, enabled: !member.enabled })}>{member.enabled ? '停用账号' : '启用账号'}</button></div></td>
                            </tr>)}
                        </tbody></table></div>
                    </section>
                    {edit && <OrganizationEditor organization={organization} onClose={() => setEdit(false)} onSaved={() => { setEdit(false); setReload(value => value + 1); }} />}
                    {grant && <AuthorizationGrantDrawer organization={organization} onClose={() => setGrant(false)} onSaved={() => { setGrant(false); setReload(value => value + 1); }} />}
                    {detail.seat_changes && detail.seat_changes.length > 0 && <section className="org-card"><div className="org-card-title"><div><h3>加购名额调整记录</h3><p className="org-help">最近 {detail.seat_changes.length} 条，按时间倒序</p></div></div><div className="org-table-wrap"><table className="org-table"><thead><tr><th>调整时间（北京时间）</th><th>加购名额</th><th>总上限</th><th>操作人</th></tr></thead><tbody>{detail.seat_changes.map((item, index) => <tr key={`${item.created_at}-${index}`}><td>{formatDateTime(item.created_at)}</td><td>{item.previous_purchased_seats} 个 → {item.purchased_seats} 个</td><td>{BASE_SEATS + item.purchased_seats} 个</td><td>管理员 ID {item.operator_user_id}</td></tr>)}</tbody></table></div></section>}
                </>}
        {change && detail && <AuthorizationDrawer title={changeTitle} busy={busy} onClose={closeChange}>
            <div className="org-drawer-body"><div className="org-selection-summary"><strong>{detail.organization.name}</strong>{change.member && <span>{formatUserName({ nickname: change.member.nickname, username: change.member.username, phone: change.member.phone_masked }, change.member.user_id)} · ID {change.member.user_id}</span>}</div>
                <p className="org-help">{change.member
                    ? change.enabled ? `启用后${detail.organization.unlimited_seats ? '计入已用账号' : '占用 1 个名额'}。工作台访问还取决于机构有效期、机构启用状态及账号状态。` : `停用后该用户的工作台访问权限将被撤销，${detail.organization.unlimited_seats ? '启用账号数减少 1 个' : '释放 1 个名额'}。`
                    : change.enabled ? '启用机构后，已启用成员可在有效期内使用工作台。' : '停用后，该机构所有成员将不能使用设计师工作台。成员名额和历史资料保留。'}</p>
                {changeError && <p className="org-error" role="alert">{changeError}</p>}
            </div><footer className="org-drawer-footer"><button className="org-button" disabled={busy} onClick={closeChange}>取消</button><button className={`org-button ${change.enabled ? 'primary' : 'danger'}`} disabled={busy} onClick={() => void submitChange()}>{busy ? '提交中…' : `确认${change.enabled ? '启用' : '停用'}`}</button></footer>
        </AuthorizationDrawer>}
    </div>;
}

export default function OrganizationDetailPage() {
    const { id: rawId } = useParams();
    const id = Number(rawId);
    if (!rawId || !/^\d+$/.test(rawId) || !Number.isSafeInteger(id) || id <= 0) return <div className="org-card org-empty">机构编号无效。<Link to="/organizations" className="org-link">返回机构列表</Link></div>;
    return <OrganizationDetailContent key={id} id={id} />;
}
