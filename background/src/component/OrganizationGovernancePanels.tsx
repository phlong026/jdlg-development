import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { FiCheck, FiRefreshCw, FiSearch, FiX } from 'react-icons/fi';
import { crm, type Account } from '../api/wecomCustomers';
import {
    changeOrganizationOwner,
    changeOrganizationStatus,
    commitOrganizationAuthorization,
    createOrganizationGroup,
    getAllOrganizationEvents,
    getOrganizationCandidate,
    getOrganizationEvents,
    getOrganizationOperation,
    getOrganizationRoster,
    newOrganizationOperationId,
    previewOrganizationAuthorization,
    previewOrganizationOwnerChange,
    previewOrganizationPermissionRevoke,
    previewOrganizationStatusChange,
    revokeOrganizationAppointment,
    revokeOrganizationPermission,
    saveOrganizationAdvisorEvidence,
    setOrganizationAppointment,
    setOrganizationMemberEmployment,
    setOrganizationMemberGroup,
    setOrganizationMemberSeat,
    setOrganizationPersonalCRMConsent,
    updateOrganizationPolicy,
    type GrantablePermission,
    type ManagementPermission,
    type OrganizationAuthorizationPreview,
    type OrganizationCandidate,
    type OrganizationEvent,
    type OrganizationGovernanceDetail,
    type OrganizationGovernanceSummary,
    type OrganizationGroup,
    type OrganizationOperation,
    type OrganizationOwnerChangePreview,
    type OrganizationPermissionPreview,
    type OrganizationPolicy,
    type OrganizationRosterItem,
    type OrganizationRosterPage,
    type OrganizationStatusPreview,
} from '../api/organizationGovernance';
import { authorizationDate, authorizationDatePayload, authorizationDateRange } from '../utils/workbenchAuthorization';
import OrganizationAuthorizationMatrix, { normalizeOrganizationPolicy } from './OrganizationAuthorizationMatrix';
import './workbenchAuthorization.scss';

const formatDateTime = (value?: string): string => {
    if (!value) return '时间未知';
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false });
};
const errorText = (cause: unknown, fallback: string) => {
    const message = cause && typeof cause === 'object' && 'message' in cause
        ? String((cause as { message?: unknown }).message || '').trim()
        : typeof cause === 'string' ? cause.trim() : '';
    return message || fallback;
};
const permissionNames: Record<string, string> = {
    view: '查看客户',
    approve: '成交与归档审批',
    assign: '分配客户',
    remind: '催办',
    transfer: '转交客户',
    handover: '离职交接',
    organization_manage: '组织管理',
};
const roleNames: Record<string, string> = {
    boss: '机构负责人',
    supervisor: '小组主管',
    member: '设计师',
    designer: '设计师',
};

const beijingDateTimeInput = (value?: string): string => {
    if (!value) return '';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return '';
    const beijing = new Date(date.getTime() + 8 * 60 * 60 * 1000);
    return beijing.toISOString().slice(0, 16);
};

const beijingDateTimePayload = (value: string): string => {
    const trimmed = value.trim();
    if (!trimmed) return '';
    return /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(trimmed) ? `${trimmed}:00+08:00` : trimmed;
};

function OperationFailure({ message, operationId, onQuery }: { message: string; operationId?: string; onQuery?: () => void }) {
    return <div className="org-error" role="alert">
        <span>{message}</span>{operationId && <small> 操作编号：{operationId}</small>}
        {onQuery && <button type="button" className="org-link" onClick={onQuery}>刷新核对结果</button>}
    </div>;
}

export function OrganizationPolicyPanel({
    organizationId,
    initialPolicy,
    onSaved,
}: {
    organizationId: number;
    initialPolicy: OrganizationPolicy;
    onSaved: (policy: OrganizationPolicy) => void;
}) {
    const [policy, setPolicy] = useState(() => normalizeOrganizationPolicy(initialPolicy));
    const [reason, setReason] = useState('');
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [busy, setBusy] = useState(false);
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId('policy'));
    const [permission, setPermission] = useState<GrantablePermission | ''>('');
    const [permissionPreview, setPermissionPreview] = useState<OrganizationPermissionPreview | null>(null);
    const [revokeReason, setRevokeReason] = useState('');
    const [revokeOperationId, setRevokeOperationId] = useState(() => newOrganizationOperationId('revoke'));
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        return () => { alive.current = false; };
    }, []);
    useEffect(() => {
        setPolicy(normalizeOrganizationPolicy(initialPolicy));
    }, [initialPolicy.version]);

    const savePolicy = async () => {
        if (inFlight.current || !reason.trim()) {
            if (!reason.trim()) setError('请填写本次权限调整原因');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        setNotice('');
        try {
            const normalized = normalizeOrganizationPolicy(policy);
            const result = await updateOrganizationPolicy(organizationId, {
                expected_version: normalized.version,
                owner_permissions: normalized.owner_permissions,
                supervisor_permissions: normalized.supervisor_permissions,
                organization_management: normalized.organization_management,
                reason: reason.trim(),
                operation_id: operationId,
            });
            if (!alive.current) return;
            setPolicy(result.policy);
            setPermissionPreview(null);
            setOperationId(newOrganizationOperationId('policy'));
            setReason('');
            setNotice('授权范围已保存，变更将在下一次请求按新版本生效。');
            onSaved(result.policy);
        } catch (cause) {
            if (alive.current) setError(errorText(cause, '权限保存未确认，请按操作编号核对后重试'));
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };

    const previewRevoke = async () => {
        if (inFlight.current || !permission) return;
        inFlight.current = true;
        setBusy(true);
        setError('');
        setNotice('');
        try {
            const value = await previewOrganizationPermissionRevoke(organizationId, permission, policy.version);
            if (alive.current) {
                setPermissionPreview(value);
                setRevokeOperationId(newOrganizationOperationId('revoke'));
            }
        } catch (cause) {
            if (alive.current) setError(errorText(cause, '无法生成回收影响清单'));
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };

    const revoke = async () => {
        if (inFlight.current || !permissionPreview || !revokeReason.trim()) {
            if (!revokeReason.trim()) setError('请填写回收权限的原因');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        setNotice('');
        try {
            const result = await revokeOrganizationPermission(organizationId, {
                permission: permissionPreview.permission,
                expected_policy_version: permissionPreview.policy_version,
                preview_version: permissionPreview.preview_version,
                reason: revokeReason.trim(),
                operation_id: revokeOperationId,
            });
            if (!alive.current) return;
            setPolicy(result.policy);
            setPermissionPreview(null);
            setPermission('');
            setRevokeReason('');
            setReason('');
            setRevokeOperationId(newOrganizationOperationId('revoke'));
            setNotice(`已回收 ${permissionNames[permissionPreview.permission] || permissionPreview.permission}，影响 ${result.revoked_count} 位主管。重新开放上限不会自动恢复这些个人权限。`);
            onSaved(result.policy);
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '权限回收未确认，请重新生成影响清单')}。操作编号：${revokeOperationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };

    return <section className="org-card" aria-label="两级授权矩阵">
        <div className="org-card-title"><div><h3>机构授权范围</h3><p className="org-help">负责人可管理全机构；主管固定只看本组，个人动作必须落在机构允许范围内。当前策略版本 {policy.version}。</p></div><span className="org-status active">两级权限</span></div>
        <OrganizationAuthorizationMatrix policy={policy} disabled={busy} onChange={next => {
            setPolicy(normalizeOrganizationPolicy(next));
            setPermissionPreview(null);
            setOperationId(newOrganizationOperationId('policy'));
            setError('');
            setNotice('');
        }} />
        <div className="org-reason-row">
            <label>本次调整原因<input disabled={busy} maxLength={500} value={reason} placeholder="例如：平台核对后开放转交" onChange={event => { setReason(event.target.value); setOperationId(newOrganizationOperationId('policy')); setError(''); }} /></label>
            <button type="button" className="org-button primary" disabled={busy || !reason.trim()} onClick={() => void savePolicy()}>{busy ? '保存中…' : '保存授权范围'}</button>
        </div>
        <div className="org-revoke-box">
            <div><h4>收回已下放的动作</h4><p className="org-help">收回会同时清除每位已获该权主管的个人授权。先预览受影响名单，旧预览在范围变化后不能提交。</p></div>
            <div className="org-actions">
                <label>要收回的主管动作<select disabled={busy} value={permission} onChange={event => {
                    setPermission(event.target.value as GrantablePermission | '');
                    setPermissionPreview(null);
                    setRevokeReason('');
                    setRevokeOperationId(newOrganizationOperationId('revoke'));
                    setError('');
                    setNotice('');
                }}>
                    <option value="">请选择</option>
                    {(['approve', 'assign', 'remind', 'transfer'] as GrantablePermission[]).map(value => <option key={value} value={value}>{permissionNames[value]}</option>)}
                </select></label>
                <button type="button" className="org-button" disabled={busy || !permission} onClick={() => void previewRevoke()}><FiSearch />预览影响</button>
            </div>
            {permissionPreview && <div className="org-selection-summary" aria-label="权限回收影响清单">
                <strong>{permissionNames[permissionPreview.permission]} · 影响 {permissionPreview.affected.length} 位主管</strong>
                {permissionPreview.affected.length === 0 ? <span>当前没有主管持有该动作。</span> : <ul>{permissionPreview.affected.map(item => <li key={item.user_id}>{item.nickname || `用户 ${item.user_id}`}（ID {item.user_id}）· {item.group_name || (item.group_id ? `小组 ${item.group_id}` : '小组信息未返回')}</li>)}</ul>}
                <label>回收原因<input disabled={busy} maxLength={500} value={revokeReason} placeholder="必须填写可追溯原因" onChange={event => { setRevokeReason(event.target.value); setRevokeOperationId(newOrganizationOperationId('revoke')); }} /></label>
                <div className="org-actions"><button type="button" className="org-button danger" disabled={busy || !revokeReason.trim()} onClick={() => void revoke()}>确认收回并失效旧预览</button></div>
            </div>}
        </div>
        {notice && <p className="org-notice" role="status">{notice}</p>}
        {error && <OperationFailure message={error} onQuery={() => window.location.reload()} />}
    </section>;
}

export function OrganizationOwnerChangeDrawer({
    organizationId,
    expectedVersion,
    currentOwner,
    onClose,
    onSaved,
}: {
    organizationId: number;
    expectedVersion: number;
    currentOwner: OrganizationGovernanceDetail['owner'];
    onClose: () => void;
    onSaved: () => void;
}) {
    const [ownerId, setOwnerId] = useState('');
    const [replacementId, setReplacementId] = useState('');
    const [preview, setPreview] = useState<OrganizationOwnerChangePreview | null>(null);
    const [needsReplacement, setNeedsReplacement] = useState(false);
    const [reason, setReason] = useState('');
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId('owner'));
    const serial = useRef(0);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; serial.current += 1; }; }, []);
    const parsedOwner = /^[1-9]\d*$/.test(ownerId.trim()) ? Number(ownerId) : 0;
    const parsedReplacement = /^[1-9]\d*$/.test(replacementId.trim()) ? Number(replacementId) : 0;

    const change = (setter: (value: string) => void, value: string, resetConflict = false) => {
        serial.current += 1;
        setter(value);
        setPreview(null);
        setOperationId(newOrganizationOperationId('owner'));
        if (resetConflict) setNeedsReplacement(false);
        setError('');
    };
    const inspect = async () => {
        if (inFlight.current || !parsedOwner) {
            if (!parsedOwner) setError('请输入有效的新负责人小程序用户 ID');
            return;
        }
        const token = ++serial.current;
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            const value = await previewOrganizationOwnerChange(organizationId, {
                new_owner_user_id: parsedOwner,
                expected_organization_version: expectedVersion,
                replacement_supervisor_user_id: parsedReplacement || undefined,
            });
            if (alive.current && token === serial.current) {
                setPreview(value);
                setNeedsReplacement(value.conflict_type === 'supervisor_role');
                setOperationId(newOrganizationOperationId('owner'));
            }
        } catch (cause) {
            if (alive.current && token === serial.current) setError(errorText(cause, '无法生成改任预览，请刷新机构版本后重试'));
        } finally {
            inFlight.current = false;
            if (alive.current && token === serial.current) setBusy(false);
        }
    };
    const commit = async () => {
        const replacementRequired = needsReplacement || preview?.conflict_type === 'supervisor_role'
            || Boolean(preview?.required_replacement_supervisor);
        if (inFlight.current || !preview || !preview.can_commit || !reason.trim()
            || (replacementRequired && !parsedReplacement)) {
            if (!reason.trim()) setError('请填写改任原因');
            else if (replacementRequired && !parsedReplacement) setError('请先指定接任主管的小程序用户 ID');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            await changeOrganizationOwner(organizationId, {
                new_owner_user_id: parsedOwner,
                expected_organization_version: expectedVersion,
                preview_version: preview.preview_version,
                replacement_supervisor_user_id: parsedReplacement || undefined,
                reason: reason.trim(),
                operation_id: operationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '改任结果未确认，请刷新核对现任负责人')}。操作编号：${operationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };

    return <div className="org-overlay" onClick={() => { if (!inFlight.current) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label="改任机构负责人" onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head"><div><h2>改任机构负责人</h2><p className="org-help">只切换机构管理权，不转客户，不修改双方姓名、职务、认证或原负责人个人业务。</p></div><button type="button" className="org-icon-button" aria-label="关闭窗口" disabled={busy} onClick={onClose}><FiX /></button></header>
            <div className="org-drawer-body">
                <div className="org-selection-summary"><strong>现任负责人</strong><span>{currentOwner ? `${currentOwner.nickname || '未设置昵称'} · ID ${currentOwner.user_id}` : '当前无有效负责人'}</span></div>
                <label>新负责人小程序用户 ID<input inputMode="numeric" autoComplete="off" disabled={busy} value={ownerId} placeholder="可直接指定任意有效注册账号" onChange={event => change(setOwnerId, event.target.value, true)} /></label>
                <button type="button" className="org-button" disabled={busy || !parsedOwner} onClick={() => void inspect()}><FiSearch />核对并预览影响</button>
                {preview && <div className="org-review-grid" aria-label="负责人改任预览">
                    <div><span>新任负责人</span><strong>{preview.new_owner.nickname || '未设置昵称'} · ID {preview.new_owner.user_id}</strong><small>认证：{preview.new_owner.certified ? '已认证' : '未认证'}；{preview.impact.new_owner_occupies_seat ? '兼任设计师并占席' : preview.new_owner.certified ? '不新增设计席位' : '仅机构管理，不占席'}</small></div>
                    <div><span>原负责人</span><strong>{preview.old_owner?.nickname || '无'} {preview.old_owner ? `· ID ${preview.old_owner.user_id}` : ''}</strong><small>个人席位：{preview.impact.old_owner_keeps_seat ? '保留' : '不涉及'}；业务组：{preview.impact.old_owner_keeps_group ? '保留' : '不涉及'}；客户：{preview.impact.old_owner_keeps_customers ? '不转给新负责人' : '不涉及'}</small></div>
                </div>}
                {(preview?.conflict_type === 'supervisor_role' || needsReplacement) && <>
                    <div className="org-notice">候选人在本机构还担任小组主管。平台需先指定本组接任主管，不能同时保留两个互斥管理角色。其设计师业务组和席位会保留。</div>
                    <label>接任主管用户 ID<input inputMode="numeric" disabled={busy} value={replacementId} placeholder="必须是同机构有效成员" onChange={event => change(setReplacementId, event.target.value)} /></label>
                    <button type="button" className="org-button" disabled={busy || !parsedReplacement} onClick={() => void inspect()}>按接任主管重新预览</button>
                </>}
                {preview && !preview.can_commit && <div className="org-error" role="alert">{preview.reasons?.join('；') || '当前不能改任'}</div>}
                {preview && <label>改任原因<input maxLength={500} disabled={busy} value={reason} placeholder="例如：原负责人工作调整" onChange={event => { setReason(event.target.value); setOperationId(newOrganizationOperationId('owner')); }} /></label>}
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={onClose}>取消</button><button type="button" className="org-button primary" disabled={busy || !preview?.can_commit || !reason.trim() || ((needsReplacement || preview?.conflict_type === 'supervisor_role' || Boolean(preview?.required_replacement_supervisor)) && !parsedReplacement)} onClick={() => void commit()}>{busy ? '提交中…' : '确认改任'}</button></footer>
        </section>
    </div>;
}

export function OrganizationStatusDrawer({
    organizationId,
    expectedVersion,
    enabled,
    organizationName,
    onClose,
    onSaved,
}: {
    organizationId: number;
    expectedVersion: number;
    enabled: boolean;
    organizationName: string;
    onClose: () => void;
    onSaved: () => void;
}) {
    const [preview, setPreview] = useState<OrganizationStatusPreview | null>(null);
    const [reason, setReason] = useState('');
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId(enabled ? 'resume' : 'pause'));
    const [previewReload, setPreviewReload] = useState(0);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        let current = true;
        setPreview(null);
        setError('');
        void previewOrganizationStatusChange(organizationId, enabled)
            .then(value => { if (alive.current && current) setPreview(value); })
            .catch(cause => { if (alive.current && current) setError(errorText(cause, '影响范围尚未加载，暂不能提交')); });
        return () => { current = false; };
    }, [organizationId, enabled, previewReload]);
    useEffect(() => {
        alive.current = true;
        return () => { alive.current = false; };
    }, []);
    const commit = async () => {
        if (inFlight.current || !preview || !reason.trim()) {
            if (!reason.trim()) setError('请填写暂停或恢复原因');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            await changeOrganizationStatus(organizationId, {
                enabled,
                expected_organization_version: expectedVersion,
                preview_version: preview.preview_version,
                reason: reason.trim(),
                operation_id: operationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '状态变更结果未确认，请刷新机构状态')}。操作编号：${operationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };
    return <div className="org-overlay" onClick={() => { if (!inFlight.current) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label={enabled ? '恢复机构' : '暂停机构'} onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head"><div><h2>{enabled ? '恢复机构' : '暂停机构'}</h2><p className="org-help">{organizationName}</p></div><button type="button" className="org-icon-button" aria-label="关闭窗口" disabled={busy} onClick={onClose}><FiX /></button></header>
            <div className="org-drawer-body">
                <p className="org-notice">{enabled ? '恢复只重新评估当前仍有效的成员与授权，不延长机构期限，也不复活已停用成员、已撤销主管或过期绑定。' : '暂停后所有机构角色与成员都无法进入机构业务。平台仍可核对待回复咨询，名额和历史关系不会删除。'}</p>
                {!preview && !error && <p role="status">正在计算影响范围…</p>}
                {preview && <>
                    <div className="org-review-grid">
                        <div><span>在职人员</span><strong>{preview.impact.active_people} 人</strong></div>
                        <div><span>启用席位</span><strong>{preview.impact.enabled_seats} 个</strong><small>暂停不释放</small></div>
                        <div><span>待回复咨询</span><strong>{preview.impact.inflight_consultations} 条</strong><small>平台保留核对入口</small></div>
                        <div><span>有效管理角色</span><strong>{preview.impact.active_roles} 个</strong></div>
                    </div>
                    {enabled && <>
                        <h4>可恢复（{preview.eligible_on_resume.length}）</h4>
                        {preview.eligible_on_resume.length === 0 ? <p className="org-help">当前没有可恢复的成员或角色。</p> : <ul>{preview.eligible_on_resume.map((item, index) => <li key={`${item.role}-${item.user_id ?? index}`}>{item.user_id ? `ID ${item.user_id} · ` : ''}{item.role_label || roleNames[item.role] || item.role} · {item.reason}</li>)}</ul>}
                        <h4>恢复后仍停用（{preview.exclusions.length}）</h4>
                        {preview.exclusions.length === 0 ? <p className="org-help">没有额外除外项。</p> : <ul>{preview.exclusions.map((item, index) => <li key={`${item.role}-${item.user_id ?? index}`}>{item.user_id ? `ID ${item.user_id} · ` : ''}{item.role_label || roleNames[item.role] || item.role} · {item.reason}</li>)}</ul>}
                    </>}
                    <label>原因<input maxLength={500} disabled={busy} value={reason} placeholder="填写可追溯原因" onChange={event => { setReason(event.target.value); setOperationId(newOrganizationOperationId(enabled ? 'resume' : 'pause')); }} /></label>
                </>}
                {error && <p className="org-error" role="alert">{error}{!preview && <button type="button" className="org-link" onClick={() => setPreviewReload(value => value + 1)}>重新计算影响</button>}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={onClose}>取消</button><button type="button" className={`org-button ${enabled ? 'primary' : 'danger'}`} disabled={busy || !preview || !reason.trim()} onClick={() => void commit()}>{busy ? '提交中…' : enabled ? '确认恢复' : '确认暂停'}</button></footer>
        </section>
    </div>;
}

const MAX_TOTAL_SEATS = 2_147_483_647;

export function OrganizationAuthorizationDrawer({
    organization,
    expectedOrganizationVersion,
    onClose,
    onSaved,
}: {
    organization: OrganizationGovernanceSummary;
    expectedOrganizationVersion: number;
    onClose: () => void;
    onSaved: () => void;
}) {
    const [start, setStart] = useState(authorizationDate(organization.starts_at));
    const [end, setEnd] = useState(authorizationDate(organization.expires_at, true));
    const [totalSeats, setTotalSeats] = useState(organization.unlimited_seats ? '' : String(organization.seat_limit));
    const [reason, setReason] = useState('');
    const [preview, setPreview] = useState<OrganizationAuthorizationPreview | null>(null);
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId('authorization'));
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    const parsedTotal = organization.unlimited_seats ? 0 : /^\d+$/.test(totalSeats) ? Number(totalSeats) : Number.NaN;
    const capacityValid = organization.unlimited_seats || (Number.isSafeInteger(parsedTotal) && parsedTotal >= 10 && parsedTotal <= MAX_TOTAL_SEATS && parsedTotal >= organization.used_seats);
    const payloadFor = () => {
        const dates = authorizationDatePayload(start, end);
        if (organization.unlimited_seats) return { ...dates, reason: reason.trim() };
        const purchased = parsedTotal - 10;
        return {
            ...dates,
            purchased_seats: purchased,
            expected_purchased_seats: organization.purchased_seats,
            reason: reason.trim(),
        };
    };
    const invalidate = () => {
        setPreview(null);
        setOperationId(newOrganizationOperationId('authorization'));
        setError('');
    };
    const runPreview = async () => {
        if (inFlight.current || !reason.trim() || !capacityValid) {
            if (!reason.trim()) setError('请填写续期或容量调整原因');
            else if (!capacityValid) setError(`总上限不能低于基础 10 个或当前已用 ${organization.used_seats} 个`);
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            const value = await previewOrganizationAuthorization(organization.id, payloadFor());
            if (alive.current) {
                setPreview(value);
                setOperationId(newOrganizationOperationId('authorization'));
            }
        } catch (cause) {
            if (alive.current) setError(errorText(cause, '无法生成授权变更预览'));
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };
    const commit = async () => {
        if (inFlight.current || !preview) return;
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            await commitOrganizationAuthorization(organization.id, {
                ...payloadFor(),
                expected_organization_version: expectedOrganizationVersion,
                preview_version: preview.preview_version,
                operation_id: operationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '授权变更结果未确认，请刷新机构详情')}。操作编号：${operationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };
    return <div className="org-overlay" onClick={() => { if (!inFlight.current) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label="续期与容量调整" onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head"><div><h2>续期与容量调整</h2><p className="org-help">一次核对生效范围和加购总量，不发起付款。</p></div><button type="button" className="org-icon-button" aria-label="关闭窗口" disabled={busy} onClick={onClose}><FiX /></button></header>
            <div className="org-drawer-body">
                <div className="org-date-fields">
                    <label>开始日期<input type="date" disabled={busy} value={start} onChange={event => { setStart(event.target.value); invalidate(); }} /></label>
                    <label>截止日期<input type="date" disabled={busy} value={end} onChange={event => { setEnd(event.target.value); invalidate(); }} /></label>
                </div>
                <p className="org-help">北京时间，截止日包含全天。续期不会延长已到期的负责人或主管个人授权。</p>
                <label>总账号上限<input type="number" inputMode="numeric" disabled={busy || organization.unlimited_seats} value={organization.unlimited_seats ? '不限名额（存量）' : totalSeats} onChange={event => { setTotalSeats(event.target.value); invalidate(); }} /></label>
                {organization.unlimited_seats
                    ? <p className="org-help">存量不限规则不变：本次续期只调整有效期，不改变容量规则。</p>
                    : <p className="org-help">基础 10 个 + 加购 {Number.isFinite(parsedTotal) ? Math.max(0, parsedTotal - 10) : 0} 个 = 总量 {Number.isFinite(parsedTotal) ? parsedTotal : '—'} 个；当前已用 {organization.used_seats} 个。加购名额随机构到期。</p>}
                <label>变更原因<input disabled={busy} maxLength={500} value={reason} placeholder="例如：续期一年并加购 5 个名额" onChange={event => { setReason(event.target.value); invalidate(); }} /></label>
                <button type="button" className="org-button" disabled={busy || !capacityValid || !reason.trim()} onClick={() => void runPreview()}>生成变更预览</button>
                {preview && <div className="org-review-grid" aria-label="授权变更预览">
                    <div><span>有效期</span><strong>{authorizationDateRange(preview.previous.starts_at, preview.previous.expires_at)}</strong><small>改为 {authorizationDateRange(preview.next.starts_at, preview.next.expires_at)}</small></div>
                    <div><span>总量</span><strong>{organization.unlimited_seats ? '不限名额' : `${preview.previous.seat_limit} → ${preview.next.seat_limit}`}</strong><small>{organization.unlimited_seats ? '存量不限规则不变' : `加购 ${preview.previous.purchased_seats} → ${preview.next.purchased_seats}，变化 ${preview.capacity_delta >= 0 ? '+' : ''}${preview.capacity_delta}`}</small></div>
                    <div><span>当前已用 / 提交后余量</span><strong>{preview.used_seats} / {organization.unlimited_seats ? '不限' : preview.remaining_seats}</strong></div>
                    <div><span>个人授权</span><strong>不自动延期</strong><small>已失效的独立角色保持失效</small></div>
                </div>}
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={onClose}>取消</button><button type="button" className="org-button primary" disabled={busy || !preview} onClick={() => void commit()}>{busy ? '提交中…' : '确认变更'}</button></footer>
        </section>
    </div>;
}

export function OrganizationAddDesigner({ organizationId, expectedVersion, onSaved }: {
    organizationId: number;
    expectedVersion: number;
    onSaved: () => void;
}) {
    const [id, setId] = useState('');
    const [candidate, setCandidate] = useState<OrganizationCandidate | null>(null);
    const [reason, setReason] = useState('');
    const [operation, setOperation] = useState('');
    const [error, setError] = useState('');
    const [checking, setChecking] = useState(false);
    const [saving, setSaving] = useState(false);
    const request = useRef(0);
    const savingRef = useRef(false);
    useEffect(() => () => { request.current++; }, []);
    const userId = Number(id);
    const valid = Number.isSafeInteger(userId) && userId > 0 && String(userId) === id;
    const ready = valid && candidate?.user_id === userId && candidate.certified && candidate.can_dual && !candidate.conflict_reason;
    const check = async () => {
        if (!valid || savingRef.current) return;
        const token = ++request.current;
        setCandidate(null); setError(''); setChecking(true);
        try {
            const person = await getOrganizationCandidate(userId);
            if (token !== request.current) return;
            if (person.user_id !== userId) throw new Error('核对结果与输入账号不符，请重新核对');
            setCandidate(person);
            setOperation(newOrganizationOperationId('seat'));
        } catch (cause) {
            if (token === request.current) setError(errorText(cause, '账号核对失败'));
        } finally {
            if (token === request.current) setChecking(false);
        }
    };
    const save = async () => {
        if (!ready || !reason.trim() || savingRef.current) return;
        const token = request.current;
        savingRef.current = true;
        setSaving(true); setError('');
        try {
            await setOrganizationMemberSeat(organizationId, userId, {
                enabled: true, expected_version: expectedVersion, reason: reason.trim(), operation_id: operation,
            });
            if (token === request.current) {
                setCandidate(null); setId(''); setReason('');
                onSaved();
            }
        } catch (cause) {
            if (token === request.current) setError(errorText(cause, '请按操作编号核对结果') + '。操作编号 ' + operation);
        } finally {
            savingRef.current = false;
            if (token === request.current) setSaving(false);
        }
    };
    return <details className="org-group-create">
        <summary>新增设计师</summary>
        <p className="org-help">添加已认证的小程序账号并启用工作台。已有成员请在名册中调整，个人客户管理需另外核对顾问。</p>
        <div className="org-search-row">
            <label>设计师用户 ID<input inputMode="numeric" placeholder="已注册小程序用户 ID" disabled={saving} value={id} onChange={event => {
                request.current++; setId(event.target.value.trim()); setChecking(false);
                setCandidate(null); setReason(''); setError('');
            }} /></label>
            <button type="button" className="org-button" disabled={!valid || checking || saving} onClick={() => void check()}>核对设计师</button>
        </div>
        {candidate && <p className="org-notice">{candidate.nickname || '未设置昵称'} · ID {candidate.user_id} · {candidate.phone_masked || '未授权手机号'} · {candidate.conflict_reason || (ready ? '已通过设计师认证' : '尚未具备设计师资格')}</p>}
        <div className="org-search-row">
            <label>新增原因<input disabled={!ready || saving} maxLength={500} value={reason} placeholder="填写新增原因" onChange={event => { setReason(event.target.value); setOperation(newOrganizationOperationId('seat')); }} /></label>
            <button type="button" className="org-button primary" disabled={!ready || !reason.trim() || saving} onClick={() => void save()}>确认新增并占用 1 席</button>
        </div>
        {error && <p className="org-error" role="alert">{error}</p>}
    </details>;
}

export function OrganizationRosterPanel({
    organizationId,
    initialGroups,
    initialSummary,
    policy,
    organizationExpiresAt,
    expectedOrganizationVersion,
    onChanged,
}: {
    organizationId: number;
    initialGroups: OrganizationGroup[];
    initialSummary: OrganizationRosterPage['summary'];
    policy: OrganizationPolicy;
    organizationExpiresAt: string;
    expectedOrganizationVersion?: number;
    onChanged: () => void;
}) {
    const [params, setParams] = useSearchParams();
    const page = Math.max(1, Number(params.get('roster_page') || 1) || 1);
    const groupId = params.get('roster_group') || '';
    const role = params.get('roster_role') || '';
    const pending = params.get('roster_pending') === '1';
    const employment = params.get('roster_status') || '';
    const [draftGroup, setDraftGroup] = useState(groupId);
    const [draftRole, setDraftRole] = useState(role);
    const [draftPending, setDraftPending] = useState(pending);
    const [draftEmployment, setDraftEmployment] = useState(employment);
    const [groups, setGroups] = useState(initialGroups);
    const [result, setResult] = useState<OrganizationRosterPage | null>(null);
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(true);
    const [reload, setReload] = useState(0);
    const [actionMember, setActionMember] = useState<OrganizationRosterItem | null>(null);
    const [governanceMember, setGovernanceMember] = useState<OrganizationRosterItem | null>(null);
    const [newGroupName, setNewGroupName] = useState('');
    const [groupBusy, setGroupBusy] = useState(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    useEffect(() => { setGroups(initialGroups); }, [initialGroups]);
    useEffect(() => {
        let current = true;
        setLoading(true); setError('');
        getOrganizationRoster(organizationId, {
            page,
            page_size: 20,
            group_id: groupId ? Number(groupId) : '',
            role,
            pending_binding: pending,
            employment_status: employment,
        }).then(value => { if (current && alive.current) setResult(value); })
            .catch(cause => { if (current && alive.current) setError(errorText(cause, '成员名册加载失败')); })
            .finally(() => { if (current && alive.current) setLoading(false); });
        return () => { current = false; };
    }, [organizationId, page, groupId, role, pending, employment, reload]);
    const updateParams = (changes: Record<string, string | null>) => {
        const next = new URLSearchParams(params);
        Object.entries(changes).forEach(([key, value]) => {
            if (value == null || value === '') next.delete(key);
            else next.set(key, value);
        });
        setParams(next, { replace: true });
        setReload(value => value + 1);
    };
    const applyFilters = () => {
        updateParams({
            roster_page: '1',
            roster_group: draftGroup,
            roster_role: draftRole,
            roster_pending: draftPending ? '1' : '',
            roster_status: draftEmployment,
        });
    };
    const clearFilters = () => {
        setDraftGroup(''); setDraftRole(''); setDraftPending(false); setDraftEmployment('');
        updateParams({ roster_page: '1', roster_group: '', roster_role: '', roster_pending: '', roster_status: '' });
    };
    const currentQuery = params.toString();
    const summary = result?.summary || initialSummary;
    const createGroup = async () => {
        if (groupBusy || !newGroupName.trim()) return;
        setGroupBusy(true);
        setError('');
        try {
            const group = await createOrganizationGroup(organizationId, {
                name: newGroupName.trim(), reason: '平台创建机构业务小组', operation_id: newOrganizationOperationId('group'),
            });
            if (alive.current) {
                setGroups(list => [...list.filter(item => item.id !== group.id), group]);
                setNewGroupName('');
                onChanged();
            }
        } catch (cause) {
            if (alive.current) setError(errorText(cause, '小组创建失败'));
        } finally {
            if (alive.current) setGroupBusy(false);
        }
    };
    return <section className="org-card" aria-label="机构完整名册">
        <div className="org-card-title"><div><h3>机构成员名册</h3><p className="org-help">按小程序用户一人一行；在职、工作台席位、管理角色和顾问可接单独立统计。纯管理无需占席，也无需绑定顾问。</p></div><button type="button" className="org-button" onClick={() => onChanged()}><FiRefreshCw />刷新</button></div>
        <div className="org-roster-stats">
            <div><span>在职人员</span><strong>{summary.active_people}</strong></div>
            <div><span>启用席位</span><strong>{summary.enabled_seats}{summary.seat_limit ? ` / ${summary.seat_limit}` : ''}</strong></div>
            <div><span>可接单顾问</span><strong>{summary.advisor_ready}</strong></div>
            <div><span>待绑定</span><strong>{summary.pending_binding}</strong></div>
        </div>
        <div className="org-roster-filters">
            <label>业务组<select disabled={loading} value={draftGroup} onChange={event => setDraftGroup(event.target.value)}><option value="">全部小组</option>{groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}</select></label>
            <label>角色<select disabled={loading} value={draftRole} onChange={event => setDraftRole(event.target.value)}><option value="">全部角色</option><option value="boss">机构负责人</option><option value="supervisor">小组主管</option><option value="designer">设计师</option><option value="management_only">仅管理</option></select></label>
            <label>在职状态<select disabled={loading} value={draftEmployment} onChange={event => setDraftEmployment(event.target.value)}><option value="">全部</option><option value="active">在职</option><option value="disabled">已停用</option></select></label>
            <label className="org-check"><input type="checkbox" checked={draftPending} onChange={event => setDraftPending(event.target.checked)} />只看待绑定</label>
            <button type="button" className="org-button primary" disabled={loading} onClick={applyFilters}>筛选</button>
            <button type="button" className="org-button" disabled={loading} onClick={clearFilters}>清空筛选</button>
        </div>
        {expectedOrganizationVersion && <OrganizationAddDesigner organizationId={organizationId} expectedVersion={expectedOrganizationVersion} onSaved={() => { clearFilters(); onChanged(); }} />}
        <details className="org-group-create"><summary>新建业务小组</summary><div className="org-search-row"><input value={newGroupName} maxLength={64} disabled={groupBusy} placeholder="小组显示名称" onChange={event => setNewGroupName(event.target.value)} /><button type="button" className="org-button" disabled={groupBusy || !newGroupName.trim()} onClick={() => void createGroup()}>{groupBusy ? '创建中…' : '创建小组'}</button></div></details>
        {error ? <div className="org-error" role="alert">{error}<button type="button" className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div> : <div className="org-table-wrap"><table className="org-table org-roster-table"><thead><tr><th>成员</th><th>在职 / 席位</th><th>角色与小组</th><th>认证与个人 CRM</th><th>操作</th></tr></thead><tbody>
            {loading && !result ? <tr><td colSpan={5} className="org-empty">正在读取机构名册…</td></tr> : result?.list.length === 0 ? <tr><td colSpan={5} className="org-empty">当前筛选下没有成员。<button type="button" className="org-link" onClick={clearFilters}>清空筛选</button></td></tr> : result?.list.map(member => {
                const managementOnly = member.roles.some(value => ['boss', 'supervisor'].includes(value)) && !member.seat_enabled;
                const returnPath = `/organizations/${organizationId}${currentQuery ? `?${currentQuery}` : ''}`;
                const settingsPath = `/customer-settings?item=access&designerId=${member.user_id}&organizationId=${organizationId}&returnTo=${encodeURIComponent(returnPath)}`;
                return <tr key={member.user_id}>
                    <td><strong>{member.nickname || '未设置昵称'}</strong><small>用户 ID {member.user_id} · {member.phone_masked || '未授权手机号'}</small><small>展示职务：{member.title || '未填写'}</small></td>
                    <td><span className={`org-status ${member.employment_status === 'active' ? 'active' : 'neutral'}`}>{member.employment_status === 'active' ? '在职' : member.employment_status === 'legacy' ? '存量待核对' : '已停用'}</span><small>{member.seat_enabled ? '占用 1 个工作台席位' : managementOnly ? '纯管理：无需占席' : '未启用工作台席位'}</small></td>
                    <td>{member.roles.length ? [...new Set(member.roles)].map(value => <span key={value} className="org-status neutral">{roleNames[value] || value}</span>) : <span>普通成员</span>}<small>{member.group ? `${member.group.name}（小组 ID ${member.group.id}）` : '未分组'}</small></td>
                    <td><span>{member.certified ? '设计师已认证' : '未完成设计师认证'}</span><small>{member.pending_binding ? '待绑定顾问账号' : member.bound_management_user_id ? `已绑定顾问 ${member.bound_management_user_id}` : managementOnly ? '纯管理无需绑定' : '未绑定个人 CRM'}</small></td>
                    <td><div className="org-actions">
                        {(member.pending_binding || member.bound_management_user_id) && <Link className="org-button" to={settingsPath}>{member.bound_management_user_id ? '查看或解除绑定' : '核对并绑定顾问'}</Link>}
                        {member.employment_status === 'active' && <button type="button" className="org-link" onClick={() => setGovernanceMember(member)}>主管与顾问资格</button>}
                        <button type="button" className="org-link" onClick={() => setActionMember(member)}>调整成员</button>
                    </div></td>
                </tr>;
            })}
        </tbody></table></div>}
        {result && result.total > 20 && <div className="org-pagination"><span>共 {result.total} 人</span><button type="button" className="org-button" disabled={page <= 1} onClick={() => updateParams({ roster_page: String(page - 1) })}>上一页</button><span>{page} / {Math.max(1, Math.ceil(result.total / 20))}</span><button type="button" className="org-button" disabled={page * 20 >= result.total} onClick={() => updateParams({ roster_page: String(page + 1) })}>下一页</button></div>}
        {actionMember && <OrganizationMemberActionDrawer
            organizationId={organizationId}
            expectedOrganizationVersion={expectedOrganizationVersion}
            member={actionMember}
            groups={groups}
            onClose={() => setActionMember(null)}
            onSaved={() => { setActionMember(null); onChanged(); }}
        />}
        {governanceMember && <OrganizationMemberGovernanceDrawer
            organizationId={organizationId}
            expectedOrganizationVersion={expectedOrganizationVersion}
            member={governanceMember}
            policy={policy}
            groups={groups}
            organizationExpiresAt={organizationExpiresAt}
            onClose={() => setGovernanceMember(null)}
            onSaved={() => { setGovernanceMember(null); onChanged(); }}
        />}
    </section>;
}

export function OrganizationMemberActionDrawer({
    organizationId,
    expectedOrganizationVersion,
    member,
    groups,
    onClose,
    onSaved,
}: {
    organizationId: number;
    expectedOrganizationVersion?: number;
    member: OrganizationRosterItem;
    groups: OrganizationGroup[];
    onClose: () => void;
    onSaved: () => void;
}) {
    const [kind, setKind] = useState<'seat' | 'employment' | 'group'>('seat');
    const [enabled, setEnabled] = useState(kind === 'seat' ? !member.seat_enabled : true);
    const exitRequired = kind === 'employment' && member.employment_status !== 'disabled';
    const [groupId, setGroupId] = useState(member.group?.id ? String(member.group.id) : '');
    const [reason, setReason] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId('member'));
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
    const submit = async () => {
        if (exitRequired || inFlight.current || !reason.trim()) {
            if (!reason.trim()) setError('请填写调整原因');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            const expectedVersion = expectedOrganizationVersion ?? member.version;
            if (kind === 'seat') {
                await setOrganizationMemberSeat(organizationId, member.user_id, { enabled, expected_version: expectedVersion, reason: reason.trim(), operation_id: operationId });
            } else if (kind === 'employment') {
                await setOrganizationMemberEmployment(organizationId, member.user_id, { status: 'active', expected_version: expectedVersion, reason: reason.trim(), operation_id: operationId });
            } else {
                await setOrganizationMemberGroup(organizationId, member.user_id, { group_id: groupId ? Number(groupId) : null, expected_version: expectedVersion, reason: reason.trim(), operation_id: operationId });
            }
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '成员调整结果未确认，请刷新后核对')}。操作编号：${operationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };
    return <div className="org-overlay" onClick={() => { if (!inFlight.current) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label="调整机构成员" onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head"><div><h2>调整成员</h2><p className="org-help">{member.nickname || '未设置昵称'} · ID {member.user_id}</p></div><button type="button" className="org-icon-button" disabled={busy} aria-label="关闭窗口" onClick={onClose}><FiX /></button></header>
            <div className="org-drawer-body">
                <label>调整类型<select disabled={busy} value={kind} onChange={event => { const next = event.target.value as typeof kind; setKind(next); setOperationId(newOrganizationOperationId('member')); setError(''); }}>
                    <option value="seat">工作台设计席位</option><option value="employment" disabled={member.roles.includes('boss')}>{member.roles.includes('boss') ? '停用前请先改任负责人' : '在职 / 停用'}</option><option value="group">业务小组</option>
                </select></label>
                {kind === 'seat' && <label className="org-check"><input type="checkbox" checked={enabled} disabled={busy} onChange={event => { setEnabled(event.target.checked); setOperationId(newOrganizationOperationId('member')); }} />启用设计师工作台席位（占用 1 个名额）</label>}
                {kind === 'employment' && <p className="org-notice">{exitRequired
                    ? '请由获授权的机构负责人在小程序「机构管理 → 成员详情」办理离职交接。请先安排主管接任，再核对客户、待办、咨询、工单和回电。交接完成前保留席位。'
                    : '确认该账号重新在职。设计席位及管理角色需另行授予，已交接的客户仍由接收人跟进。'}</p>}
                {kind === 'group' && <label>业务小组<select disabled={busy} value={groupId} onChange={event => { setGroupId(event.target.value); setOperationId(newOrganizationOperationId('member')); }}><option value="">未分组 / 移出小组</option>{groups.map(group => <option key={group.id} value={group.id}>{group.name}（ID {group.id}）</option>)}</select></label>}
                {kind === 'group' && <p className="org-help">小组编号保持稳定。调整后该成员仍是原客户的负责人，不按单客转交。</p>}
                {!exitRequired && <label>原因<input disabled={busy} maxLength={500} value={reason} placeholder="填写可追溯原因" onChange={event => { setReason(event.target.value); setOperationId(newOrganizationOperationId('member')); setError(''); }} /></label>}
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={busy} onClick={onClose}>取消</button><button type="button" className="org-button primary" disabled={exitRequired || busy || !reason.trim()} onClick={() => void submit()}>{busy ? '提交中…' : '确认调整'}</button></footer>
        </section>
    </div>;
}

export function OrganizationMemberGovernanceDrawer({
    organizationId,
    expectedOrganizationVersion,
    member,
    policy,
    groups,
    organizationExpiresAt,
    onClose,
    onSaved,
}: {
    organizationId: number;
    expectedOrganizationVersion?: number;
    member: OrganizationRosterItem;
    policy: OrganizationPolicy;
    groups: OrganizationGroup[];
    organizationExpiresAt: string;
    onClose: () => void;
    onSaved: () => void;
}) {
    const existingSupervisor = member.appointment?.role === 'supervisor' ? member.appointment : null;
    const grantable = policy.supervisor_permissions.filter((value): value is GrantablePermission =>
        ['approve', 'assign', 'remind', 'transfer'].includes(value));
    const [groupId, setGroupId] = useState(existingSupervisor?.group_id
        ? String(existingSupervisor.group_id)
        : member.group?.id ? String(member.group.id) : '');
    const [expiresAt, setExpiresAt] = useState(() => beijingDateTimeInput(existingSupervisor?.expires_at || organizationExpiresAt));
    const [permissions, setPermissions] = useState<GrantablePermission[]>(() =>
        existingSupervisor?.permissions.filter((value): value is GrantablePermission =>
            ['approve', 'assign', 'remind', 'transfer'].includes(value) && grantable.includes(value as GrantablePermission)) ?? []);
    const [appointmentReason, setAppointmentReason] = useState('');
    const [appointmentOperationId, setAppointmentOperationId] = useState(() => newOrganizationOperationId('appointment'));
    const [advisorId, setAdvisorId] = useState(String(member.evidence_management_user_id || member.bound_management_user_id || ''));
    const validAdvisor = Number.isSafeInteger(Number(advisorId)) && Number(advisorId) > 0 && String(Number(advisorId)) === advisorId;
    const [evidenceSourceType, setEvidenceSourceType] = useState(member.evidence_source_type || '');
    const [evidenceSourceId, setEvidenceSourceId] = useState(member.evidence_source_id || '');
    const [evidenceReason, setEvidenceReason] = useState('');
    const [evidenceOperationId, setEvidenceOperationId] = useState(() => newOrganizationOperationId('evidence'));
    const [requested, setRequested] = useState(member.personal_crm_requested);
    const [consentReason, setConsentReason] = useState('');
    const [consentOperationId, setConsentOperationId] = useState(() => newOrganizationOperationId('consent'));
    const [busy, setBusy] = useState<'' | 'appointment' | 'revoke' | 'evidence' | 'consent'>('');
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        return () => { alive.current = false; };
    }, []);
    const expectedVersion = expectedOrganizationVersion ?? member.version;
    const active = member.employment_status === 'active';
    const canHaveSupervisor = active && member.appointment?.role !== 'boss';
    const canVerifyEvidence = active && member.certified;
    const togglePermission = (permission: GrantablePermission, checked: boolean) => {
        setPermissions(current => checked
            ? [...current.filter(value => value !== permission), permission]
            : current.filter(value => value !== permission));
        setAppointmentOperationId(newOrganizationOperationId('appointment'));
        setError('');
    };
    const submitAppointment = async () => {
        if (inFlight.current || !groupId || !expiresAt || !appointmentReason.trim()) {
            if (!groupId) setError('请选择有效业务小组');
            else if (!expiresAt) setError('请选择主管个人授权截止时间');
            else if (!appointmentReason.trim()) setError('请填写任命或更新主管的原因');
            return;
        }
        inFlight.current = true;
        setBusy('appointment');
        setError('');
        setNotice('');
        try {
            await setOrganizationAppointment(organizationId, {
                user_id: member.user_id,
                role: 'supervisor',
                group_id: Number(groupId),
                permissions,
                expires_at: beijingDateTimePayload(expiresAt),
                expected_version: expectedVersion,
                reason: appointmentReason.trim(),
                operation_id: appointmentOperationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '主管授权结果未确认，请按操作编号核对')}。操作编号：${appointmentOperationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy('');
        }
    };
    const revokeAppointment = async () => {
        if (inFlight.current || !existingSupervisor || !appointmentReason.trim()) {
            if (!appointmentReason.trim()) setError('撤销主管前请填写原因');
            return;
        }
        inFlight.current = true;
        setBusy('revoke');
        setError('');
        setNotice('');
        try {
            await revokeOrganizationAppointment(organizationId, existingSupervisor.id, {
                expected_appointment_version: existingSupervisor.version,
                expected_organization_version: expectedVersion,
                reason: appointmentReason.trim(),
                operation_id: appointmentOperationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '撤销主管结果未确认，请按操作编号核对')}。操作编号：${appointmentOperationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy('');
        }
    };
    const saveEvidence = async () => {
        if (inFlight.current || !validAdvisor || !evidenceSourceType.trim() || !evidenceSourceId.trim() || !evidenceReason.trim()) {
            if (!evidenceSourceType.trim() || !evidenceSourceId.trim()) setError('请填写可追溯的顾问归属依据类型和单号');
            else setError('请填写归属依据核对原因');
            return;
        }
        inFlight.current = true;
        setBusy('evidence');
        setError('');
        setNotice('');
        try {
            await saveOrganizationAdvisorEvidence(organizationId, {
                user_id: member.user_id,
                management_user_id: Number(advisorId),
                source_type: evidenceSourceType.trim(),
                source_id: evidenceSourceId.trim(),
                reason: evidenceReason.trim(),
                operation_id: evidenceOperationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '顾问归属依据保存未确认，请按操作编号核对')}。操作编号：${evidenceOperationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy('');
        }
    };
    const saveConsent = async () => {
        if (inFlight.current || !consentReason.trim()) {
            if (!consentReason.trim()) setError('请填写个人客户管理开通意愿的调整原因');
            return;
        }
        inFlight.current = true;
        setBusy('consent');
        setError('');
        setNotice('');
        try {
            await setOrganizationPersonalCRMConsent(member.user_id, {
                requested,
                reason: consentReason.trim(),
                operation_id: consentOperationId,
            });
            if (alive.current) onSaved();
        } catch (cause) {
            if (alive.current) setError(`${errorText(cause, '个人客户管理意愿保存未确认，请按操作编号核对')}。操作编号：${consentOperationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy('');
        }
    };
    return <div className="org-overlay" onClick={() => { if (!inFlight.current) onClose(); }}>
        <section className="org-drawer" role="dialog" aria-modal="true" aria-label="主管与顾问资格" onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head">
                <div><h2>主管与顾问资格</h2><p className="org-help">{member.nickname || '未设置昵称'} · ID {member.user_id} · 治理版本 {expectedVersion}</p></div>
                <button type="button" className="org-icon-button" disabled={!!busy} aria-label="关闭窗口" onClick={onClose}><FiX /></button>
            </header>
            <div className="org-drawer-body">
                <div className="org-selection-summary">
                    <strong>{[...new Set(member.roles.map(value => roleNames[value] || value))].join('、') || '普通成员'}</strong>
                    <span>{member.certified ? '已认证设计师' : '未完成设计师认证'} · {member.seat_enabled ? '已占设计席位' : '未占设计席位'} · {groups.find(item => item.id === member.group?.id)?.name || member.group?.name || '未分组'}</span>
                    <span>{member.personal_crm_eligible ? `个人 CRM 资格已具备 · ${member.personal_crm_requested ? '已请求开通' : '未请求开通'}` : `个人 CRM 尚无资格：${member.personal_crm_reason || '待核对'}`}</span>
                    <small>主管与顾问资格分开保存。任命和撤销不改变个人客户、席位、认证或顾问绑定。</small>
                </div>
                {canHaveSupervisor ? <section aria-label="小组主管任命">
                    <h3>{existingSupervisor ? '更新小组主管' : '任命小组主管'}</h3>
                    <p className="org-help">主管仅可查看本组，权限同时受机构授权上限约束；同一账号不能同时担任机构负责人和小组主管。</p>
                    <label>主管业务小组<select disabled={!!busy} value={groupId} onChange={event => { setGroupId(event.target.value); setAppointmentOperationId(newOrganizationOperationId('appointment')); setError(''); }}>
                        <option value="">请选择</option>{groups.map(group => <option key={group.id} value={group.id}>{group.name}（ID {group.id}）</option>)}
                    </select></label>
                    <label>主管授权截止时间（北京时间）<input type="datetime-local" disabled={!!busy} value={expiresAt} onChange={event => { setExpiresAt(event.target.value); setAppointmentOperationId(newOrganizationOperationId('appointment')); setError(''); }} /></label>
                    <fieldset className="org-actions"><legend>本组主管动作</legend>
                        {grantable.length === 0 ? <span className="org-help">当前机构上限未开放任何主管动作，仅保留本组查看。</span> : grantable.map(permission =>
                            <label key={permission} className="org-check"><input type="checkbox" disabled={!!busy} checked={permissions.includes(permission)} onChange={event => togglePermission(permission, event.target.checked)} />{permissionNames[permission] || permission}</label>)}
                    </fieldset>
                    <label>主管任命或更新原因<input disabled={!!busy} maxLength={500} value={appointmentReason} placeholder="填写可追溯原因" onChange={event => { setAppointmentReason(event.target.value); setAppointmentOperationId(newOrganizationOperationId('appointment')); setError(''); }} /></label>
                    <div className="org-actions">
                        <button type="button" className="org-button primary" disabled={!!busy || !groupId || !expiresAt || !appointmentReason.trim()} onClick={() => void submitAppointment()}>{busy === 'appointment' ? '提交中…' : existingSupervisor ? '更新主管授权' : '确认任命主管'}</button>
                        {existingSupervisor && <button type="button" className="org-button danger" disabled={!!busy || !appointmentReason.trim()} onClick={() => void revokeAppointment()}>{busy === 'revoke' ? '撤销中…' : '撤销小组主管'}</button>}
                    </div>
                </section> : <p className="org-notice">{member.appointment?.role === 'boss' ? '机构负责人由页面顶部“改任负责人”单独办理。此处只管理顾问归属依据与个人开办意愿。' : '仅在职成员可以任命为小组主管；停用、离职或历史成员需先恢复在职。'}</p>}
                <section aria-label="顾问归属依据">
                    <h3>顾问归属依据</h3>
                    <p className="org-help">请按合同或名册核实设计师与顾问账号属于同一机构。保存依据不会开通个人 CRM 或转移客户。{member.evidence_verified ? `当前已核实：${member.evidence_source_type || '已记录类型'} / ${member.evidence_source_id || '已记录单号'}` : '当前尚未核实机构归属。'}</p>
                    {canVerifyEvidence ? <>
                        <label>顾问管理账号 ID<input inputMode="numeric" disabled={!!busy || !!member.bound_management_user_id} value={advisorId} placeholder="客户设置中的管理用户 ID" onChange={event => { setAdvisorId(event.target.value.trim()); setEvidenceOperationId(newOrganizationOperationId('evidence')); setError(''); }} /></label>
                        <label>依据类型<input disabled={!!busy} maxLength={32} value={evidenceSourceType} placeholder="例如：劳动合同、平台批次" onChange={event => { setEvidenceSourceType(event.target.value); setEvidenceOperationId(newOrganizationOperationId('evidence')); setError(''); }} /></label>
                        <label>依据单号<input disabled={!!busy} maxLength={128} value={evidenceSourceId} placeholder="填写内部可追溯编号" onChange={event => { setEvidenceSourceId(event.target.value); setEvidenceOperationId(newOrganizationOperationId('evidence')); setError(''); }} /></label>
                        <label>核对说明<input disabled={!!busy} maxLength={500} value={evidenceReason} placeholder="说明核对来源与范围" onChange={event => { setEvidenceReason(event.target.value); setEvidenceOperationId(newOrganizationOperationId('evidence')); setError(''); }} /></label>
                        <button type="button" className="org-button" disabled={!!busy || !validAdvisor || !evidenceSourceType.trim() || !evidenceSourceId.trim() || !evidenceReason.trim()} onClick={() => void saveEvidence()}>{busy === 'evidence' ? '保存中…' : '保存归属依据'}</button>
                    </> : <p className="org-notice">仅在职且已通过设计师认证的成员可保存归属依据。认证或在职状态须先在原流程处理。</p>}
                </section>
                <section aria-label="个人客户管理开通意愿">
                    <h3>个人客户管理开通意愿</h3>
                    <p className="org-help">意愿与资格分开。关闭后只关闭个人 CRM 入口，不撤销设计席位、管理角色、已有客户或跟进记录。</p>
                    <label className="org-check"><input type="checkbox" disabled={!!busy || !active} checked={requested} onChange={event => { setRequested(event.target.checked); setConsentOperationId(newOrganizationOperationId('consent')); setError(''); }} />已请求开通个人客户管理</label>
                    {active ? <>
                        <label>意愿调整原因<input disabled={!!busy} maxLength={500} value={consentReason} placeholder="填写本人意愿或核对记录" onChange={event => { setConsentReason(event.target.value); setConsentOperationId(newOrganizationOperationId('consent')); setError(''); }} /></label>
                        <button type="button" className="org-button" disabled={!!busy || !consentReason.trim()} onClick={() => void saveConsent()}>{busy === 'consent' ? '保存中…' : '保存开通意愿'}</button>
                    </> : <p className="org-notice">停用成员保留历史意愿，重新在职后再调整。</p>}
                </section>
                {notice && <p className="org-notice" role="status">{notice}</p>}
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer"><button type="button" className="org-button" disabled={!!busy} onClick={onClose}>关闭</button></footer>
        </section>
    </div>;
}

export function OrganizationOperationLookup({ initialOperationId = '' }: { initialOperationId?: string }) {
    const [operationId, setOperationId] = useState(initialOperationId);
    const [operation, setOperation] = useState<OrganizationOperation | null>(null);
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        return () => { alive.current = false; };
    }, []);
    const query = async (value = operationId) => {
        const normalized = value.trim();
        if (!normalized) {
            setError('请输入原操作编号');
            return;
        }
        setLoading(true);
        setError('');
        setOperation(null);
        try {
            const result = await getOrganizationOperation(normalized);
            if (alive.current) setOperation(result);
        } catch (cause) {
            if (alive.current) setError(errorText(cause, '操作结果读取失败，请稍后按原操作编号重试'));
        } finally {
            if (alive.current) setLoading(false);
        }
    };
    useEffect(() => {
        if (initialOperationId.trim()) void query(initialOperationId);
        // The caller supplies a durable operation number from the failed
        // request. Re-query only when that external value changes.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [initialOperationId]);
    const statusLabel = operation?.status === 'succeeded'
        ? '已成功'
        : operation?.status === 'failed' ? '已失败' : operation?.status === 'processing' ? '处理中' : operation?.status || '';
    return <section className="org-card" aria-label="按操作编号查询结果">
        <div className="org-card-title">
            <div><h3>按操作编号核对结果</h3><p className="org-help">请求超时、响应丢失或状态未知时，输入原操作编号查询，不会生成新操作。原编号可在失败提示和授权流水中找到。</p></div>
        </div>
        <div className="org-reason-row">
            <label>原操作编号<input value={operationId} maxLength={64} placeholder="例如：onboard-…" onChange={event => { setOperationId(event.target.value); setError(''); }} /></label>
            <button type="button" className="org-button primary" disabled={loading} onClick={() => void query()}><FiSearch />{loading ? '查询中…' : '查询结果'}</button>
        </div>
        {error && <p className="org-error" role="alert">{error}</p>}
        {operation && <div className="org-selection-summary" role="status">
            <strong>{operation.operation_id} · {statusLabel}</strong>
            <span>动作：{operation.action || '未记录'} · 机构 ID：{operation.organization_id || '未关联'}</span>
            <span>业务编号：{operation.business_no || '尚未生成'} · 创建 {formatDateTime(operation.created_at)} · 更新 {formatDateTime(operation.updated_at)}</span>
            {operation.error && <span>失败原因：{operation.error}</span>}
            {operation.result && <details><summary>查看处理结果</summary><pre>{JSON.stringify(operation.result, null, 2)}</pre></details>}
        </div>}
    </section>;
}

export function OrganizationEventPanel({ organizationId }: { organizationId?: number }) {
    const [draft, setDraft] = useState({ from: '', to: '', business_no: '', actor_id: '', event_type: '' });
    const [filters, setFilters] = useState(draft);
    const [page, setPage] = useState(1);
    const [data, setData] = useState<{ list: OrganizationEvent[]; total: number } | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    useEffect(() => {
        let current = true;
        setLoading(true); setError('');
        const query = {
            page, page_size: 20,
            from: filters.from,
            to: filters.to,
            business_no: filters.business_no.trim(),
            actor_id: filters.actor_id.trim(),
            event_type: filters.event_type.trim(),
        };
        const request = organizationId !== undefined ? getOrganizationEvents(organizationId, query) : getAllOrganizationEvents(query);
        request.then(value => { if (current) setData(value); })
            .catch(cause => { if (current) setError(errorText(cause, '授权流水加载失败')); })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [organizationId, page, filters.from, filters.to, filters.business_no, filters.actor_id, filters.event_type, reload]);
    const search = () => { setPage(1); setFilters({ ...draft }); };
    const reset = () => {
        const empty = { from: '', to: '', business_no: '', actor_id: '', event_type: '' };
        setDraft(empty); setFilters(empty); setPage(1);
    };
    return <section className="org-card" aria-label="机构授权流水">
        <div className="org-card-title"><div><h3>统一授权流水</h3><p className="org-help">名额、角色、小组、策略、绑定与交接事件统一检索。按业务编号可回查同一次操作。</p></div><button type="button" className="org-button" onClick={() => setReload(value => value + 1)}><FiRefreshCw />刷新</button></div>
        <div className="org-event-filters">
            <label>开始日期<input type="date" value={draft.from} onChange={event => setDraft(value => ({ ...value, from: event.target.value }))} /></label>
            <label>结束日期<input type="date" value={draft.to} onChange={event => setDraft(value => ({ ...value, to: event.target.value }))} /></label>
            <label>业务编号<input value={draft.business_no} placeholder="完整业务编号" onChange={event => setDraft(value => ({ ...value, business_no: event.target.value }))} /></label>
            <label>操作人 ID<input inputMode="numeric" value={draft.actor_id} onChange={event => setDraft(value => ({ ...value, actor_id: event.target.value }))} /></label>
            <label>变更类型<select value={draft.event_type} onChange={event => setDraft(value => ({ ...value, event_type: event.target.value }))}><option value="">全部类型</option><option value="onboarding">机构开通</option><option value="owner_change">负责人改任</option><option value="policy">权限范围</option><option value="permission_revoke">权限回收</option><option value="status">暂停恢复</option><option value="authorization">续期与容量</option><option value="member">成员与小组</option><option value="binding">顾问绑定</option><option value="handover">离职交接</option></select></label>
            <button type="button" className="org-button primary" onClick={search}><FiSearch />查询</button>
            <button type="button" className="org-button" onClick={reset}>清空筛选</button>
        </div>
        {error ? <div className="org-error" role="alert">{error}<button type="button" className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div> : <div className="org-table-wrap"><table className="org-table"><thead><tr><th>时间 / 编号</th><th>来源与操作人</th><th>对象与类型</th><th>原因与前后差异</th><th>结果</th></tr></thead><tbody>
            {loading && !data ? <tr><td colSpan={5} className="org-empty">正在读取授权流水…</td></tr> : data?.list.length === 0 ? <tr><td colSpan={5} className="org-empty">暂无符合条件的授权记录。<button type="button" className="org-link" onClick={reset}>清空筛选</button></td></tr> : data?.list.map(event => <tr key={event.id}>
                <td><strong>{formatDateTime(event.created_at)}</strong><small>{event.business_no}</small><small>操作编号 {event.operation_id}</small></td>
                <td><span className="org-status neutral">{event.actor_type === 'platform' ? '平台' : event.actor_type === 'organization' ? '本机构' : '系统'}</span><small>{event.actor_name || `用户 ${event.actor_id}`}</small><small>来源：{event.source || event.actor_type}</small></td>
                <td><strong>{event.target_type}</strong><small>对象 {event.target_id}{event.target_user_id ? ` · 用户 ${event.target_user_id}` : ''}</small><small>类型：{event.event_type}</small></td>
                <td><span>{event.reason || '未填写原因'}</span>{event.before || event.after ? <details><summary>查看前后差异</summary><pre>{JSON.stringify({ before: event.before, after: event.after }, null, 2)}</pre></details> : null}</td>
                <td><span className={`org-status ${event.result === 'success' ? 'active' : 'neutral'}`}>{event.result === 'success' ? '成功' : event.result}</span></td>
            </tr>)}
        </tbody></table></div>}
        {data && data.total > 20 && <div className="org-pagination"><span>共 {data.total} 条</span><button type="button" className="org-button" disabled={page <= 1} onClick={() => setPage(value => value - 1)}>上一页</button><span>{page} / {Math.max(1, Math.ceil(data.total / 20))}</span><button type="button" className="org-button" disabled={page * 20 >= data.total} onClick={() => setPage(value => value + 1)}>下一页</button></div>}
    </section>;
}

type CRMAccountRow = { userId: number; username: string; scope: string; enabled: boolean; crmEnabled: boolean; state: string; version: number };
type BindingProfile = { designerUserId: number; nickname: string; organizationId: number; organizationName: string; linkVersion?: number; bindingId?: string };

export function OrganizationBindingLauncher({
    designerId,
    organizationId,
    returnTo,
}: {
    designerId: number;
    organizationId: number;
    returnTo?: string;
}) {
    const [data, setData] = useState<{ users: CRMAccountRow[]; accounts: Account[] } | null>(null);
    const [selected, setSelected] = useState('');
    const [binding, setBinding] = useState<BindingProfile | null | undefined>(undefined);
    const [preview, setPreview] = useState<BindingProfile | null>(null);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const [busy, setBusy] = useState(false);
    const serial = useRef(0);
    const inFlight = useRef(false);
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        crm<{ users: CRMAccountRow[]; accounts: Account[] }>('/access')
            .then(value => { if (alive.current) setData(value); })
            .catch(cause => { if (alive.current) setError(errorText(cause, '无法读取客户管理账号')); });
        return () => { alive.current = false; serial.current += 1; };
    }, []);
    const eligible = useMemo(() => {
        if (!data) return [] as Array<{ user: CRMAccountRow; account: Account }>;
        return data.users.flatMap(user => {
            if (!(user.enabled && user.crmEnabled && user.scope === 'crm_only' && user.state === 'active')) return [];
            const account = data.accounts.find(item => item.managementUserId === user.userId);
            return account?.enabled && account.role === 'staff' ? [{ user, account }] : [];
        });
    }, [data]);
    const targetUserId = Number(selected);
    const loadBinding = async (id: number, options: { preserveNotice?: boolean } = {}): Promise<boolean> => {
        if (!Number.isSafeInteger(id) || id <= 0) return false;
        const token = ++serial.current;
        inFlight.current = true;
        setBusy(true); setError('');
        if (!options.preserveNotice) setNotice('');
        setBinding(undefined); setPreview(null);
        try {
            const result = await crm<{ binding: BindingProfile | null }>(`/access/designers/${id}`);
            if (alive.current && token === serial.current) setBinding(result.binding);
            return alive.current && token === serial.current;
        } catch (cause) {
            if (alive.current && token === serial.current) setError(errorText(cause, '无法读取现有顾问绑定'));
            return false;
        } finally {
            inFlight.current = false;
            if (alive.current && token === serial.current) setBusy(false);
        }
    };
    const inspect = async () => {
        if (inFlight.current || !targetUserId || binding !== null) return;
        const token = ++serial.current;
        inFlight.current = true;
        setBusy(true); setError(''); setNotice(''); setPreview(null);
        try {
            const value = await crm<BindingProfile>(`/access/designers/${targetUserId}/preview/${designerId}`);
            if (!alive.current || token !== serial.current) return;
            if (value.designerUserId !== designerId || value.organizationId !== organizationId) throw new Error('候选人或机构归属不一致，请重新核对');
            if (value.linkVersion && value.linkVersion !== eligible.find(item => item.user.userId === targetUserId)?.user.version) {
                throw new Error('顾问权限版本已变化，请刷新后重新核对');
            }
            setPreview(value);
        } catch (cause) {
            if (alive.current && token === serial.current) setError(errorText(cause, '无法确认顾问权限、机构归属或证据'));
        } finally {
            inFlight.current = false;
            if (alive.current && token === serial.current) setBusy(false);
        }
    };
    const bind = async () => {
        if (inFlight.current || !preview || binding) return;
        const operation = ++serial.current;
        inFlight.current = true;
        setBusy(true); setError(''); setNotice('');
        try {
            await crm('/access/designers', { method: 'POST', body: {
                action: 'bind', userId: targetUserId, version: eligible.find(item => item.user.userId === targetUserId)?.user.version,
                designerUserId: designerId, organizationId,
            } });
            if (!alive.current || operation !== serial.current) return;
            const reloaded = await loadBinding(targetUserId, { preserveNotice: true });
            if (alive.current && reloaded) setNotice('顾问已绑定并刷新资格。绑定不转移客户；设计师刷新个人客户管理后生效。');
        } catch (cause) {
            if (alive.current && operation === serial.current) setError(errorText(cause, '绑定结果未确认，请重新读取绑定状态'));
        } finally {
            inFlight.current = false;
            if (alive.current && operation === serial.current) setBusy(false);
        }
    };
    const unbind = async () => {
        if (inFlight.current || !binding || binding.designerUserId !== designerId || binding.organizationId !== organizationId) return;
        const operation = ++serial.current;
        inFlight.current = true;
        setBusy(true); setError(''); setNotice('');
        try {
            await crm('/access/designers', { method: 'POST', body: {
                action: 'unbind', userId: targetUserId, version: binding.linkVersion,
                designerUserId: binding.designerUserId, organizationId: binding.organizationId, bindingId: binding.bindingId,
            } });
            if (!alive.current || operation !== serial.current) return;
            setNotice('绑定已解除，个人客户和跟进记录保留；设计师个人 CRM 访问已关闭。');
            setBinding(null);
        } catch (cause) {
            if (alive.current && operation === serial.current) setError(errorText(cause, '解绑结果未确认，请重新读取'));
        } finally {
            inFlight.current = false;
            if (alive.current && operation === serial.current) setBusy(false);
        }
    };
    const selectedAccount = eligible.find(item => item.user.userId === targetUserId);
    return <section className="org-card" aria-label="从机构成员绑定顾问">
        <div className="org-card-title"><div><h3>机构成员 · 顾问账号绑定</h3><p className="org-help">带入选中的设计师 ID {designerId} 与机构 {organizationId}。仅同机构证据、设计师认证、有效席位和顾问权限都有效时才可绑定。</p></div>{returnTo && <Link className="org-button" to={returnTo}>返回机构名册</Link>}</div>
        {!data && !error && <p role="status">正在读取可绑定的客户管理账号…</p>}
        {data && eligible.length === 0 && <p className="org-notice">当前没有同时具备「仅客户管理、后台启用、客户访问、顾问角色」的有效账号，请先在下方“账号与权限”中完成配置。</p>}
        {eligible.length > 0 && <div className="org-reason-row">
            <label>绑定到哪个顾问账号<select disabled={busy} value={selected} onChange={event => { setSelected(event.target.value); setBinding(undefined); setPreview(null); setError(''); setNotice(''); }}>
                <option value="">请选择</option>{eligible.map(item => <option key={item.user.userId} value={item.user.userId}>{item.account.displayName || item.user.username} · 管理用户 ID {item.user.userId}</option>)}
            </select></label>
            <button type="button" className="org-button" disabled={busy || !targetUserId} onClick={() => void loadBinding(targetUserId)}>读取绑定</button>
            <button type="button" className="org-button" disabled={busy || !targetUserId || binding !== null} onClick={() => void inspect()}><FiSearch />核对候选顾问</button>
        </div>}
        {binding && <div className="org-selection-summary">
            <strong>已绑定：{binding.nickname || '未设置昵称'} · ID {binding.designerUserId}</strong>
            <span>机构：{binding.organizationName}（ID {binding.organizationId}） · 绑定版本 {binding.linkVersion}</span>
            {binding.designerUserId !== designerId && <span>当前顾问账号已绑定另一位设计师，不能覆盖；请先明确解绑。</span>}
            {binding.designerUserId === designerId && binding.organizationId === organizationId && <div className="org-actions"><button type="button" className="org-button danger" disabled={busy} onClick={() => void unbind()}>解除当前绑定</button></div>}
        </div>}
        {preview && !binding && <div className="org-selection-summary">
            <strong>待确认：{preview.nickname || '未设置昵称'} · ID {preview.designerUserId}</strong>
            <span>同机构：{preview.organizationName}（ID {preview.organizationId}） · 顾问权限版本 {selectedAccount?.user.version}</span>
            <p className="org-help">绑定只开启该顾问负责客户的个人视图，不转移客户、不改变名额、不建立企业微信关系。</p>
            <div className="org-actions"><button type="button" className="org-button primary" disabled={busy} onClick={() => void bind()}>确认绑定</button></div>
        </div>}
        {binding === null && !preview && <p className="org-help">该顾问账号当前未绑定。先“核对候选顾问”，再确认绑定。</p>}
        {notice && <p className="org-notice" role="status">{notice}</p>}
        {error && <p className="org-error" role="alert">{error}</p>}
    </section>;
}
