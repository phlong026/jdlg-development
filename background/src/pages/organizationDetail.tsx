import React, { useEffect, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { FiArrowLeft, FiEdit, FiRefreshCw, FiUserCheck } from 'react-icons/fi';
import {
    applyOrganizationMigration,
    getOrganizationGovernanceDetail,
    previewOrganizationMigration,
    type OrganizationGovernanceDetail,
    type OrganizationMigrationPreview,
} from '../api/organizationGovernance';
import { updateWorkbenchPurchasedSeats, type WorkbenchOrganization } from '../api/workbenchOrganizations';
import CRMTeamAccess from '../component/CRMTeamAccess';
import {
    OrganizationAuthorizationDrawer,
    OrganizationEventPanel,
    OrganizationOwnerChangeDrawer,
    OrganizationPolicyPanel,
    OrganizationRosterPanel,
    OrganizationStatusDrawer,
} from '../component/OrganizationGovernancePanels';
import { authorizationDateRange, ORGANIZATION_STATUS_LABELS } from '../utils/workbenchAuthorization';
import '../component/workbenchAuthorization.scss';

const BASE_SEATS = 10;
const MAX_TOTAL_SEATS = 2_147_483_647;
const permissionNames: Record<string, string> = {
    view: '查看',
    approve: '审批',
    assign: '分配',
    remind: '催办',
    transfer: '转交',
    handover: '离职交接',
    organization_manage: '组织管理',
};

/** Legacy editor kept for other modules and old API compatibility. New detail page uses the unified preview flow. */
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
    const [detail, setDetail] = useState<OrganizationGovernanceDetail | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    const [authorizationOpen, setAuthorizationOpen] = useState(false);
    const [statusEnabled, setStatusEnabled] = useState<boolean | null>(null);
    const [ownerOpen, setOwnerOpen] = useState(false);
    const [migrationPreview, setMigrationPreview] = useState<OrganizationMigrationPreview | null>(null);
    const [migrationBusy, setMigrationBusy] = useState(false);
    const [migrationError, setMigrationError] = useState('');

    useEffect(() => {
        let current = true;
        setLoading(true);
        setError('');
        getOrganizationGovernanceDetail(id)
            .then(value => { if (current) setDetail(value); })
            .catch(cause => { if (current) { setDetail(null); setError(cause instanceof Error ? cause.message : '机构详情加载失败'); } })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [id, reload]);

    const refresh = () => setReload(value => value + 1);
    const previewMigration = async () => {
        if (migrationBusy) return;
        setMigrationBusy(true);
        setMigrationError('');
        try {
            setMigrationPreview(await previewOrganizationMigration(id));
        } catch (cause) {
            setMigrationError(cause instanceof Error ? cause.message : '迁移预检失败');
        } finally {
            setMigrationBusy(false);
        }
    };
    const applyMigration = async () => {
        if (migrationBusy || !migrationPreview?.can_apply) return;
        setMigrationBusy(true);
        setMigrationError('');
        try {
            const result = await applyOrganizationMigration(id);
            setMigrationPreview(result);
            refresh();
        } catch (cause) {
            setMigrationError(cause instanceof Error ? cause.message : '迁移执行失败');
        } finally {
            setMigrationBusy(false);
        }
    };
    const organization = detail?.organization;
    return <div className="org-page org-governance-detail">
        <div className="org-detail-top"><Link to="/organizations" className="org-link"><FiArrowLeft />返回机构列表</Link><button type="button" className="org-button" disabled={loading} onClick={refresh}><FiRefreshCw />刷新</button></div>
        {error ? <section className="org-card"><div className="org-error" role="alert">{error}<button type="button" className="org-link" onClick={refresh}>重新加载</button></div></section>
            : loading && !detail ? <section className="org-card org-empty" role="status">正在加载机构治理信息…</section>
                : detail && organization ? <>
                    <section className="org-card">
                        <div className="org-card-title">
                            <div>
                                <h2>{organization.name}<span className={`org-status ${organization.status === 'active' ? 'active' : organization.status === 'not_started' ? 'pending' : 'neutral'}`}>{ORGANIZATION_STATUS_LABELS[organization.status] || organization.status}</span></h2>
                                <p className="org-help">机构 ID {organization.id} · 治理版本 {organization.governance_version}</p>
                            </div>
                            <div className="org-actions">
                                <button type="button" className="org-button" onClick={() => setAuthorizationOpen(true)}><FiEdit />续期与容量</button>
                                <button type="button" className="org-button" onClick={() => setOwnerOpen(true)}><FiUserCheck />改任负责人</button>
                                <button type="button" className={`org-button ${organization.enabled ? 'danger' : ''}`} onClick={() => setStatusEnabled(!organization.enabled)}>{organization.enabled ? '暂停机构' : '恢复机构'}</button>
                            </div>
                        </div>
                        <div className="org-card-meta">
                            <div><span>机构负责人</span>{detail.owner ? <><strong>{detail.owner.nickname || '未设置昵称'} · ID {detail.owner.user_id}</strong><small>{detail.owner.phone_masked || '未授权手机号'} · 展示职务 {detail.owner.title || '未填写'}</small></> : <strong>尚未指定负责人</strong>}<small>平台可直接指定；负责人不一定兼任设计师</small></div>
                            <div><span>实际人数 / 工作台席位</span><strong>在职 {detail.roster_summary.active_people} 人 · {organization.unlimited_seats ? `已用 ${organization.used_seats} 个（不限）` : `${organization.used_seats} / ${organization.seat_limit}`}</strong><small>{organization.unlimited_seats ? '存量不限名额' : `基础 10 + 加购 ${organization.purchased_seats}，余 ${organization.remaining_seats} 个`}</small><small>纯管理不占席；可接单顾问 {detail.roster_summary.advisor_ready} 人</small></div>
                            <div><span>授权有效期（北京时间）</span><strong>{authorizationDateRange(organization.starts_at, organization.expires_at)}</strong><small>包含截止日全天</small></div>
                            <div><span>在途咨询</span><strong>{detail.inflight_consultations} 条</strong><small>暂停机构时平台仍可核对</small></div>
                        </div>
                        {organization.note && <p className="org-help">平台备注：{organization.note}</p>}
                        <div className="org-notice">负责人当前可用：{detail.policy.owner_permissions.map(item => permissionNames[item] || item).join('、')}。可授予主管：{detail.policy.supervisor_permissions.map(item => permissionNames[item] || item).join('、') || '无'}。组织管理和离职交接不能下放。</div>
                    </section>
                    <OrganizationPolicyPanel
                        organizationId={id}
                        initialPolicy={detail.policy}
                        onSaved={policy => {
                            setDetail(current => current ? { ...current, policy } : current);
                            refresh();
                        }}
                    />
                    <OrganizationRosterPanel
                        key={`${id}-${organization.governance_version}-${detail.roster_summary.active_people}`}
                        organizationId={id}
                        initialGroups={detail.groups}
                        initialSummary={detail.roster_summary}
                        policy={detail.policy}
                        organizationExpiresAt={organization.expires_at}
                        expectedOrganizationVersion={organization.governance_version}
                        onChanged={refresh}
                    />
                    {detail.migration.status !== 'ready' && <section className="org-card">
                        <div className="org-card-title">
                            <div>
                                <h3>存量机构迁移</h3>
                                <p className="org-help">先预检成员、小组、席位和冲突，再显式迁移到稳定组织与授权主数据。重复执行不会重复写入。</p>
                            </div>
                            <button type="button" className="org-button" disabled={migrationBusy} onClick={() => void previewMigration()}>{migrationBusy ? '正在核对…' : '迁移预检'}</button>
                        </div>
                        {migrationError && <div className="org-error" role="alert">{migrationError}</div>}
                        {migrationPreview && <>
                            <div className="org-card-meta">
                                <div><span>在职人员</span><strong>{migrationPreview.active_people} 人</strong></div>
                                <div><span>启用席位</span><strong>{migrationPreview.enabled_seats} 个</strong></div>
                                <div><span>稳定小组</span><strong>{migrationPreview.groups.length} 个</strong></div>
                                <div><span>冲突</span><strong>{migrationPreview.conflicts.length} 项</strong></div>
                            </div>
                            {migrationPreview.conflicts.length > 0 && <div className="org-error" role="alert">
                                {migrationPreview.conflicts.map(item => <div key={`${item.type}-${item.message}`}>{item.message}{item.user_ids?.length ? `（用户 ${item.user_ids.join('、')}）` : ''}{item.group_names?.length ? `（小组 ${item.group_names.join('、')}）` : ''}</div>)}
                            </div>}
                            {migrationPreview.diff.length > 0 && <ul className="org-help">
                                {migrationPreview.diff.map(item => <li key={item}>{item}</li>)}
                            </ul>}
                            <div className="org-actions">
                                <button type="button" className="org-button primary" disabled={migrationBusy || !migrationPreview.can_apply || migrationPreview.from_state === 'canonical'} onClick={() => void applyMigration()}>{migrationBusy ? '正在迁移…' : migrationPreview.from_state === 'canonical' ? '已完成迁移' : '确认迁移'}</button>
                            </div>
                        </>}
                    </section>}
                    {detail.migration.status !== 'ready' && <details className="org-card org-legacy-tools">
                        <summary>历史团队权限与客户归属核对工具</summary>
                        <p className="org-help">保留原平台维护入口。机构策略与新角色仍统一由上方治理面板和 Go 服务校验。</p>
                        <CRMTeamAccess organization={organization as unknown as WorkbenchOrganization} />
                    </details>}
                    <OrganizationEventPanel organizationId={id} />
                    {detail.migration?.status && detail.migration.status !== 'ready' && <div className="org-notice">迁移状态：{detail.migration.status}。{detail.migration.conflicts?.join('；') || '存量组织需平台核对后再启用组织管理。'}</div>}
                    {authorizationOpen && <OrganizationAuthorizationDrawer
                        organization={organization}
                        expectedOrganizationVersion={organization.governance_version}
                        onClose={() => setAuthorizationOpen(false)}
                        onSaved={() => { setAuthorizationOpen(false); refresh(); }}
                    />}
                    {statusEnabled !== null && <OrganizationStatusDrawer
                        organizationId={id}
                        expectedVersion={organization.governance_version}
                        enabled={statusEnabled}
                        organizationName={organization.name}
                        onClose={() => setStatusEnabled(null)}
                        onSaved={() => { setStatusEnabled(null); refresh(); }}
                    />}
                    {ownerOpen && <OrganizationOwnerChangeDrawer
                        organizationId={id}
                        expectedVersion={organization.governance_version}
                        currentOwner={detail.owner}
                        onClose={() => setOwnerOpen(false)}
                        onSaved={() => { setOwnerOpen(false); refresh(); }}
                    />}
                </> : null}
    </div>;
}

export default function OrganizationDetailPage() {
    const { id: rawId } = useParams();
    const id = Number(rawId);
    if (!rawId || !/^\d+$/.test(rawId) || !Number.isSafeInteger(id) || id <= 0) {
        return <div className="org-card org-empty">机构编号无效。<Link to="/organizations" className="org-link">返回机构列表</Link></div>;
    }
    return <OrganizationDetailContent key={id} id={id} />;
}
