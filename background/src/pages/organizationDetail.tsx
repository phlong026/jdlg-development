import React, { useEffect, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { FiArrowLeft, FiPlus } from 'react-icons/fi';
import {
    getWorkbenchOrganization, setWorkbenchMemberEnabled, updateWorkbenchOrganization,
    type OrganizationDetail, type WorkbenchOrganizationMember,
} from '../api/workbenchOrganizations';
import { AuthorizationDrawer, AuthorizationGrantDrawer, OrganizationEditor, WorkbenchAuthorizationStatus } from '../component/WorkbenchAuthorization';
import { formatUserName } from '../utils/displayName';
import {
    authorizationDateRange, organizationHasAvailableSeat, organizationSeatAvailabilityLabel,
    organizationSeatCountLabel, ORGANIZATION_STATUS_LABELS,
} from '../utils/workbenchAuthorization';
import '../component/workbenchAuthorization.scss';

type StateChange = { enabled: boolean; member?: WorkbenchOrganizationMember };

export function OrganizationDetailContent({ id }: { id: number }) {
    const [detail, setDetail] = useState<OrganizationDetail | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    const [edit, setEdit] = useState(false);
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
                        <div className="org-card-meta"><div><span>启用账号</span><strong>{organizationSeatCountLabel(organization)}，{organizationSeatAvailabilityLabel(organization)}</strong></div><div><span>有效期（北京时间）</span><strong>{authorizationDateRange(organization.starts_at, organization.expires_at)}</strong></div></div>
                        {organization.note && <p className="org-help">备注：{organization.note}</p>}
                    </section>
                    <div className="org-notice">只有机构已启用、处于有效期内且成员账号已启用，才能使用工作台。{organization.unlimited_seats ? '存量工作台授权不限制名额；' : '停用成员会释放名额；'}历史记录和个人资料仍保留。AI 视频独立计费。</div>
                    <section className="org-card">
                        <div className="org-card-title"><div><h3>授权账号</h3><p className="org-help">已启用 {organization.used_seats} 个 · {organizationSeatAvailabilityLabel(organization)} · 历史记录 {detail.members.length} 条</p></div><div className="org-actions"><button className="org-button" onClick={() => setReload(value => value + 1)}>刷新</button><button className="org-button primary" disabled={!organizationHasAvailableSeat(organization)} onClick={() => setGrant(true)}><FiPlus />添加账号</button></div></div>
                        {!organizationHasAvailableSeat(organization) && <p className="org-help">10 个名额已满。停用不再使用的账号后，可为其他用户授权。</p>}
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
                </>}
        {change && detail && <AuthorizationDrawer title={changeTitle} busy={busy} onClose={closeChange}>
            <div className="org-drawer-body"><div className="org-selection-summary"><strong>{detail.organization.name}</strong>{change.member && <span>{formatUserName({ nickname: change.member.nickname, username: change.member.username, phone: change.member.phone_masked }, change.member.user_id)} · ID {change.member.user_id}</span>}</div>
                <p className="org-help">{change.member
                    ? change.enabled ? detail.organization.unlimited_seats ? '启用后计入已用账号，存量工作台授权不限制名额。用户能否使用工作台，还取决于机构有效期、机构启用状态及账号状态。' : '启用后占用 1 个名额。用户能否使用工作台，还取决于机构有效期、机构启用状态及账号状态。' : detail.organization.unlimited_seats ? '停用后该用户将不能使用设计师工作台，并从已用账号中移除。微信登录及原有资料保留。' : '停用后该用户将不能使用设计师工作台，并释放 1 个名额。微信登录及原有资料保留。'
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
