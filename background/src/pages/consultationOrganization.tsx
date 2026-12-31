import { useEffect, useRef, useState } from 'react';
import { getOrganizationGovernanceDetail, type OrganizationGovernanceDetail } from '../api/organizationGovernance';
import type { ConsultationOrganizationInput } from '../api/consultationRequests';

interface Props {
    number: string;
    receptionist?: string;
    disabled: boolean;
    onConfirm: (input: ConsultationOrganizationInput) => void;
}

export function ConsultationOrganization({ number, receptionist, disabled, onConfirm }: Props) {
    const [id, setId] = useState('');
    const [detail, setDetail] = useState<OrganizationGovernanceDetail | null>(null);
    const [group, setGroup] = useState('');
    const [reason, setReason] = useState('');
    const [loading, setLoading] = useState(false);
    const [error, setError] = useState('');
    const revision = useRef(0);
    useEffect(() => () => { revision.current++; }, []);

    const orgId = Number(id);
    const valid = Number.isSafeInteger(orgId) && orgId > 0 && String(orgId) === id;
    const reset = () => {
        revision.current++;
        setDetail(null);
        setGroup('');
        setReason('');
        setError('');
        setLoading(false);
    };
    const lookup = async () => {
        if (!valid || disabled || loading) return;
        reset();
        const current = revision.current;
        setLoading(true);
        try {
            const result = await getOrganizationGovernanceDetail(orgId);
            if (current !== revision.current) return;
            const org = result.organization;
            if (org.id !== orgId || !org.enabled || org.status !== 'active' || org.migration_status !== 'ready'
                || !result.owner || !result.policy.owner_permissions.includes('view')
                || !result.policy.owner_permissions.includes('assign') || !(org.governance_version > 0)) {
                setError('请先核实机构有效期、迁移状态和负责人的分配权限。');
                return;
            }
            setDetail(result);
        } catch {
            if (current === revision.current) setError('无法读取机构，请检查编号及访问权限后重试。');
        } finally {
            if (current === revision.current) setLoading(false);
        }
    };
    const groups = detail?.groups.filter(row => row.organization_id === orgId && row.enabled === true) || [];
    const selected = groups.find(row => String(row.id) === group);
    const confirm = () => {
        if (disabled || !detail || !selected || !reason.trim() || reason.length > 200) return;
        if (!window.confirm(`确认将咨询 ${number} 交由${detail.organization.name}（#${orgId}）的${selected.name}受理？\n同步后由机构负责人分配客户，咨询接待人保持不变。`)) return;
        onConfirm({ organization_id: orgId, group_id: selected.id, expected_organization_version: detail.organization.governance_version,
            reason: reason.trim() });
    };
    return <section className="consultation-section consultation-organization">
        <h3>核实受理机构</h3>
        <p className="consultation-hint">请按核实记录填写机构编号。客户同步后由机构负责人分配，咨询接待人保持不变。</p>
        <div className="consultation-form-grid">
            <label>机构编号<input inputMode="numeric" maxLength={16} disabled={disabled} value={id}
                onChange={e => { reset(); setId(e.target.value.trim()); }} /></label>
            <button type="button" className="btn-secondary" disabled={!valid || disabled || loading} onClick={lookup}>
                {loading ? '正在核对…' : '核对机构'}</button>
        </div>
        {error && <p className="consultation-error" role="alert">{error}</p>}
        {detail && <>
            <p role="status">{detail.organization.name} · 编号 {orgId}</p>
            {groups.length === 0 ? <p className="consultation-warning">该机构暂无可受理的组，请先核实组织架构。</p>
                : <div className="consultation-form-grid">
                    <label>受理组<select value={group} disabled={disabled} onChange={e => setGroup(e.target.value)}>
                        <option value="">请选择受理组</option>
                        {groups.map(row => <option key={row.id} value={row.id}>{row.name}</option>)}
                    </select></label>
                    <label>核实依据<input value={reason} maxLength={200} disabled={disabled} placeholder="填写核实记录，请勿填写联系方式"
                        onChange={e => setReason(e.target.value)} /></label>
                    {selected && <div role="status" className="consultation-organization-preview">
                        <span>原接待人 · {receptionist || '保持不变'}</span>
                        <strong>本次受理组 · {detail.organization.name} / {selected.name}</strong>
                        <span>同步后由机构负责人分配客户，接待人不变。</span>
                    </div>}
                    <button type="button" className="btn-primary" onClick={confirm}
                        aria-label={selected ? '确认受理机构，交由' + selected.name + '受理' : undefined}
                        disabled={disabled || !selected || !reason.trim()}>确认受理机构</button>
                </div>}
        </>}
    </section>;
}
