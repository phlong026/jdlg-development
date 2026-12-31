import React, { useEffect, useMemo, useRef, useState } from 'react';
import { FiArrowLeft, FiChevronRight, FiSearch, FiX } from 'react-icons/fi';
import {
    commitOrganizationOnboarding,
    getOrganizationCandidate,
    newOrganizationOperationId,
    previewOrganizationOnboarding,
    type OrganizationCandidate,
    type OrganizationOnboardingPreview,
    type OrganizationOnboardingResult,
    type OrganizationPolicy,
} from '../api/organizationGovernance';
import { authorizationDatePayload } from '../utils/workbenchAuthorization';
import OrganizationAuthorizationMatrix from './OrganizationAuthorizationMatrix';
import './workbenchAuthorization.scss';

const STEP_LABELS = ['机构资料', '指定负责人', '授权范围', '核对开通'];
const PERMISSION_LABELS: Record<string, string> = {
    view: '查看客户',
    approve: '成交与归档审批',
    assign: '分配客户',
    remind: '催办',
    transfer: '转交客户',
    handover: '离职交接',
    organization_manage: '组织管理',
};

const initialPolicy = (): OrganizationPolicy => ({
    version: 0,
    owner_permissions: ['view', 'approve', 'assign', 'remind', 'transfer', 'handover', 'organization_manage'],
    supervisor_permissions: ['approve', 'remind'],
    organization_management: true,
});

function maskCandidateName(value: string, id: number): string {
    const label = (value || '').trim();
    if (!label) return `微信用户 #${id}`;
    if (/^wx_/i.test(label)) return `微信用户 #${id}`;
    if (label.includes('*')) return label;
    return `${Array.from(label)[0]}**`;
}

function errorText(cause: unknown, fallback: string): string {
    const message = cause && typeof cause === 'object' && 'message' in cause
        ? String((cause as { message?: unknown }).message || '').trim()
        : typeof cause === 'string' ? cause.trim() : '';
    return message || fallback;
}

export default function OrganizationOnboardingDrawer({
    onClose,
    onSaved,
}: {
    onClose: () => void;
    onSaved: (result: OrganizationOnboardingResult) => void;
}) {
    const [step, setStep] = useState(0);
    const [name, setName] = useState('');
    const [start, setStart] = useState('');
    const [end, setEnd] = useState('');
    const [note, setNote] = useState('');
    const [ownerId, setOwnerId] = useState('');
    const [candidate, setCandidate] = useState<OrganizationCandidate | null>(null);
    const [candidateId, setCandidateId] = useState<number | null>(null);
    const [mode, setMode] = useState<'management_only' | 'dual'>('management_only');
    const [policy, setPolicy] = useState<OrganizationPolicy>(initialPolicy);
    const [preview, setPreview] = useState<OrganizationOnboardingPreview | null>(null);
    const [operationId, setOperationId] = useState(() => newOrganizationOperationId('onboard'));
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const [checking, setChecking] = useState(false);
    const sequence = useRef(0);
    const alive = useRef(true);
    const inFlight = useRef(false);

    useEffect(() => {
        alive.current = true;
        return () => {
            alive.current = false;
            sequence.current += 1;
        };
    }, []);

    const parsedId = /^[1-9]\d*$/.test(ownerId.trim()) && Number.isSafeInteger(Number(ownerId))
        ? Number(ownerId)
        : 0;
    const verified = !!candidate && candidateId === parsedId && parsedId > 0;
    const accountReady = verified && !!candidate?.can_manage_only;
    const datePayload = useMemo(() => {
        try {
            if (!start || !end) return null;
            return authorizationDatePayload(start, end);
        } catch {
            return null;
        }
    }, [start, end]);

    const close = () => {
        if (!inFlight.current) onClose();
    };
    const invalidatePreview = () => {
        setPreview(null);
        setOperationId(newOrganizationOperationId('onboard'));
    };
    const changeOwnerId = (value: string) => {
        sequence.current += 1;
        setOwnerId(value);
        setCandidate(null);
        setCandidateId(null);
        setMode('management_only');
        setChecking(false);
        setError('');
        invalidatePreview();
    };
    const lookupOwner = async () => {
        if (!alive.current) return;
        if (!parsedId) {
            setChecking(false);
            setError('请输入有效的小程序用户 ID');
            return;
        }
        const token = ++sequence.current;
        setChecking(true);
        setError('');
        setCandidate(null);
        setCandidateId(null);
        try {
            const value = await getOrganizationCandidate(parsedId);
            if (!alive.current || token !== sequence.current) return;
            if (value.user_id !== parsedId) throw new Error('查回的用户与输入 ID 不一致，请重新核对');
            setCandidate(value);
            setCandidateId(parsedId);
            if (!value.can_dual) setMode('management_only');
        } catch (cause) {
            if (alive.current && token === sequence.current) setError(errorText(cause, '未能完成账号核对'));
        } finally {
            if (alive.current && token === sequence.current) setChecking(false);
        }
    };

    const validateBasics = (): boolean => {
        if (!name.trim()) {
            setError('请填写机构名称');
            return false;
        }
        if (!datePayload) {
            setError('请选择有效的开始和截止日期，截止日包含全天');
            return false;
        }
        setError('');
        return true;
    };
    const next = async () => {
        if (inFlight.current || !alive.current) return;
        setError('');
        if (step === 0) {
            if (validateBasics()) setStep(1);
            return;
        }
        if (step === 1) {
            if (!verified) {
                setError('修改用户 ID 后必须重新核对，未核对不能继续');
                return;
            }
            if (!accountReady) {
                setError(candidate?.conflict_reason || '该账号当前不能开通机构管理身份');
                return;
            }
            if (mode === 'dual' && !candidate?.can_dual) {
                setError(candidate?.conflict_reason || '该账号当前不能兼任设计师席位');
                return;
            }
            setStep(2);
            return;
        }
        if (step === 2) {
            if (!datePayload || !accountReady || !candidate) return;
            const token = ++sequence.current;
            inFlight.current = true;
            setBusy(true);
            setPreview(null);
            try {
                const value = await previewOrganizationOnboarding({
                    name: name.trim(),
                    ...datePayload,
                    note: note.trim(),
                    owner_user_id: parsedId,
                    management_mode: mode,
                    policy,
                });
                if (!alive.current || token !== sequence.current) return;
                setPreview(value);
                setOperationId(newOrganizationOperationId('onboard'));
                setStep(3);
            } catch (cause) {
                if (alive.current && token === sequence.current) setError(errorText(cause, '开通预览失败，请核对信息和名额'));
            } finally {
                inFlight.current = false;
                if (alive.current && token === sequence.current) setBusy(false);
            }
        }
    };
    const back = () => {
        if (inFlight.current) return;
        setError('');
        if (step === 3) invalidatePreview();
        setStep(value => Math.max(0, value - 1));
    };

    const submit = async () => {
        if (inFlight.current || !alive.current || !preview || !datePayload || !accountReady) return;
        if (!preview.can_commit) {
            setError(preview.reasons?.[0] || '当前预览存在冲突，不能提交');
            return;
        }
        inFlight.current = true;
        setBusy(true);
        setError('');
        try {
            const result = await commitOrganizationOnboarding({
                name: name.trim(),
                ...datePayload,
                note: note.trim(),
                owner_user_id: parsedId,
                management_mode: mode,
                policy,
                preview_token: preview.preview_token,
                operation_id: operationId,
            });
            if (alive.current) onSaved(result);
        } catch (cause) {
            // The same operation ID is retained. Unknown responses can be queried/replayed safely.
            if (alive.current) setError(`${errorText(cause, '提交结果尚未确认，请按原操作编号核对或重试')}。操作编号：${operationId}`);
        } finally {
            inFlight.current = false;
            if (alive.current) setBusy(false);
        }
    };

    return <div className="org-overlay" onClick={close}>
        <section className="org-drawer org-onboarding-drawer" role="dialog" aria-modal="true" aria-label="开通机构授权" onClick={event => event.stopPropagation()}>
            <header className="org-drawer-head">
                <div><h2>开通机构授权</h2><p className="org-help">四步核对后一次提交，确认前不会创建机构或任命。</p></div>
                <button type="button" className="org-icon-button org-drawer-close" aria-label="关闭窗口" disabled={busy} onClick={close}><FiX /></button>
            </header>
            <ol className="org-stepper" aria-label="开通步骤">
                {STEP_LABELS.map((label, index) => <li key={label} className={index === step ? 'active' : index < step ? 'done' : ''} aria-current={index === step ? 'step' : undefined}>
                    <span>{index + 1}</span>{label}
                </li>)}
            </ol>
            <div className="org-drawer-body">
                {step === 0 && <>
                    <section className="org-step-pane" aria-label="第一步：机构资料">
                        <label>机构名称<input required maxLength={120} disabled={busy} value={name} placeholder="公司或机构名称" onChange={event => { setName(event.target.value); setError(''); }} /></label>
                        <div className="org-date-fields">
                            <label>开始日期<input type="date" required disabled={busy} value={start} onChange={event => { setStart(event.target.value); setError(''); }} /></label>
                            <label>截止日期<input type="date" required min={start || undefined} disabled={busy} value={end} onChange={event => { setEnd(event.target.value); setError(''); }} /></label>
                        </div>
                        <p className="org-help">北京时间，截止日包含全天（次日 00:00 失效）。新机构默认基础名额 10 个，加购名额在开通后调整。</p>
                        <label>备注（选填）<textarea rows={3} maxLength={2000} disabled={busy} value={note} onChange={event => { setNote(event.target.value); setError(''); }} /></label>
                    </section>
                </>}
                {step === 1 && <>
                    <section className="org-step-pane" aria-label="第二步：指定负责人">
                        <label>机构负责人小程序用户 ID
                            <div className="org-search-row">
                                <input inputMode="numeric" autoComplete="off" disabled={busy} value={ownerId} placeholder="输入已注册小程序用户 ID" onChange={event => changeOwnerId(event.target.value)} />
                                <button type="button" className="org-button" aria-busy={checking} disabled={busy || !parsedId} onClick={() => void lookupOwner()}><FiSearch />核对账号</button>
                            </div>
                        </label>
                        <p className="org-help">平台直接指定负责人，不要求现实职务、设计师认证或顾问绑定。修改 ID 后原核对结果失效。{checking ? '正在核对最新输入的账号…' : ''}</p>
                        {candidate && verified && <div className="org-selection-summary" aria-label="负责人核对结果">
                            <strong>{maskCandidateName(candidate.nickname, candidate.user_id)} · ID {candidate.user_id}</strong>
                            <span>脱敏手机号：{candidate.phone_masked || '未授权或未设置'} · 展示职务：{candidate.title || '未填写'}</span>
                            <span>设计师认证：{candidate.certified ? '已认证' : '未认证'} · 账号状态：{candidate.status === 'active' ? '正常' : candidate.status}</span>
                            {candidate.current_affiliations?.length > 0 && <span>当前其他归属：{candidate.current_affiliations.map(item => `${item.organization_name}（${item.kind === 'management' ? '管理' : item.kind === 'seat' ? '席位' : '在职'}）`).join('、')}</span>}
                        </div>}
                        {candidate && verified && <fieldset className="org-choice-group" disabled={busy || !candidate.can_manage_only}>
                            <legend>本次开通身份</legend>
                            <label className="org-radio"><input type="radio" name="management-mode" checked={mode === 'management_only'} onChange={() => setMode('management_only')} />仅机构管理</label>
                            <label className="org-radio"><input type="radio" name="management-mode" checked={mode === 'dual'} disabled={!candidate.can_dual} onChange={() => setMode('dual')} />兼任设计师（占用 1 个席位）</label>
                            <p className="org-help">{candidate.can_dual ? '兼任不改变原有认证、个人客户或业务组。' : (candidate.conflict_reason || '当前账号不能同时开通设计席位')}</p>
                        </fieldset>}
                        {!candidate && <p className="org-empty">输入 ID 后点击“核对账号”，未完成核对不能进入授权范围。</p>}
                    </section>
                </>}
                {step === 2 && <>
                    <section className="org-step-pane" aria-label="第三步：授权范围">
                        <OrganizationAuthorizationMatrix policy={policy} disabled={busy} onChange={nextPolicy => { setPolicy(nextPolicy); invalidatePreview(); }} />
                    </section>
                </>}
                {step === 3 && preview && <>
                    <section className="org-step-pane" aria-label="第四步：核对开通">
                        <div className="org-review-grid">
                            <div><span>机构</span><strong>{name.trim()}</strong></div>
                            <div><span>负责人</span><strong>{candidate ? maskCandidateName(candidate.nickname, candidate.user_id) : `微信用户 #${parsedId}`} · ID {parsedId}</strong><small>{mode === 'dual' ? '兼任设计师，占 1 个席位' : '仅机构管理，无需占席'}</small></div>
                            <div><span>有效期</span><strong>{start} 至 {end}</strong><small>北京时间，包含截止日</small></div>
                            <div><span>名额</span><strong>{preview.seat_effect.used_before} → {preview.seat_effect.used_after} / {preview.seat_effect.limit}</strong><small>{preview.seat_effect.occupies_seat ? '本次占用 1 个席位' : '本次不占用设计席位'}</small></div>
                        </div>
                        <div className="org-notice">负责人可用：{preview.policy.owner_permissions.filter(item => item !== 'view').map(item => PERMISSION_LABELS[item] || item).join('、') || '仅查看'}。可授予主管：{preview.policy.supervisor_permissions.map(item => PERMISSION_LABELS[item] || item).join('、') || '无'}。组织管理和离职交接不会授予主管。</div>
                        {!preview.can_commit && <div className="org-error" role="alert">{preview.reasons?.join('；') || '当前条件存在冲突，请返回修改'}</div>}
                        <p className="org-help">提交编号：{operationId}。网络异常时保留该编号重试或查询，不会重复创建机构或席位。</p>
                    </section>
                </>}
                {error && <p className="org-error" role="alert">{error}</p>}
            </div>
            <footer className="org-drawer-footer">
                <button type="button" className="org-button" disabled={busy} onClick={close}>取消</button>
                {step > 0 && <button type="button" className="org-button" disabled={busy} onClick={back}><FiArrowLeft />上一步</button>}
                {step < 3
                    ? <button type="button" className="org-button primary" disabled={busy || (step === 0 && !name.trim()) || (step === 1 && !accountReady)} onClick={() => void next()}>{busy ? '正在核对…' : step === 2 ? '生成开通预览' : '下一步'}<FiChevronRight /></button>
                    : <button type="button" className="org-button primary" disabled={busy || !preview?.can_commit} onClick={() => void submit()}>{busy ? '正在提交…' : '确认开通'}</button>}
            </footer>
        </section>
    </div>;
}
