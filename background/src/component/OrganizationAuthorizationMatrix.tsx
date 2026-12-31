import React from 'react';
import type {
    GrantablePermission,
    ManagementPermission,
    OrganizationPolicy,
} from '../api/organizationGovernance';

export const OWNER_ACTIONS: Array<{ key: ManagementPermission; label: string; description: string }> = [
    { key: 'approve', label: '成交与归档审批', description: '审核本机构的成交、归档申请' },
    { key: 'assign', label: '分配客户', description: '向本组或本机构设计师分配客户' },
    { key: 'remind', label: '催办', description: '提醒负责人处理待跟进客户' },
    { key: 'transfer', label: '转交客户', description: '在授权范围内调整客户负责人' },
    { key: 'handover', label: '离职交接', description: '核对并交接离职人员的客户、任务和咨询' },
    { key: 'organization_manage', label: '组织管理', description: '设置本机构小组、成员与角色' },
];

export const GRANTABLE_ACTIONS: Array<{ key: GrantablePermission; label: string }> = [
    { key: 'approve', label: '成交与归档审批' },
    { key: 'assign', label: '分配客户' },
    { key: 'remind', label: '催办' },
    { key: 'transfer', label: '转交客户' },
];

const ORDER: ManagementPermission[] = ['view', ...OWNER_ACTIONS.map(item => item.key)];
const GRANTABLE = new Set<GrantablePermission>(GRANTABLE_ACTIONS.map(item => item.key));

export function normalizeOrganizationPolicy(policy: OrganizationPolicy): OrganizationPolicy {
    const requestedOwner = new Set(policy.owner_permissions || []);
    const owner = ORDER.filter(permission => permission === 'view' || requestedOwner.has(permission));
    if (!owner.includes('view')) owner.unshift('view');
    if (!policy.organization_management) {
        const index = owner.indexOf('organization_manage');
        if (index >= 0) owner.splice(index, 1);
    }
    const ownerSet = new Set(owner);
    const supervisor = GRANTABLE_ACTIONS
        .map(item => item.key)
        .filter(permission => ownerSet.has(permission) && (policy.supervisor_permissions || []).includes(permission));
    return {
        ...policy,
        owner_permissions: owner,
        supervisor_permissions: supervisor,
        organization_management: !!policy.organization_management && ownerSet.has('organization_manage'),
    };
}

export function setOwnerAction(policy: OrganizationPolicy, action: ManagementPermission, enabled: boolean): OrganizationPolicy {
    const current = normalizeOrganizationPolicy(policy);
    const owner = new Set(current.owner_permissions);
    owner.add('view');
    if (action === 'organization_manage') {
        current.organization_management = enabled;
        if (enabled) owner.add(action);
        else owner.delete(action);
    } else if (action !== 'view') {
        if (enabled) owner.add(action);
        else owner.delete(action);
    }
    return normalizeOrganizationPolicy({
        ...current,
        owner_permissions: ORDER.filter(permission => owner.has(permission)),
    });
}

export function setSupervisorAction(policy: OrganizationPolicy, action: GrantablePermission, enabled: boolean): OrganizationPolicy {
    const current = normalizeOrganizationPolicy(policy);
    if (!GRANTABLE.has(action) || !current.owner_permissions.includes(action)) return current;
    const next = new Set(current.supervisor_permissions);
    if (enabled) next.add(action);
    else next.delete(action);
    return normalizeOrganizationPolicy({
        ...current,
        supervisor_permissions: GRANTABLE_ACTIONS.map(item => item.key).filter(key => next.has(key)),
    });
}

export default function OrganizationAuthorizationMatrix({
    policy,
    onChange,
    disabled = false,
}: {
    policy: OrganizationPolicy;
    onChange: (next: OrganizationPolicy) => void;
    disabled?: boolean;
}) {
    const current = normalizeOrganizationPolicy(policy);
    const ownerSet = new Set(current.owner_permissions);
    const supervisorSet = new Set(current.supervisor_permissions);

    return <div className="org-matrix-wrap">
        <table className="org-table org-matrix" aria-label="机构两级授权矩阵">
            <thead><tr><th>能力</th><th>负责人可用</th><th>可授予本组主管</th><th>范围与说明</th></tr></thead>
            <tbody>
                <tr>
                    <td><strong>查看客户</strong><small>固定能力</small></td>
                    <td><label className="org-check"><input type="checkbox" checked readOnly disabled aria-label="负责人查看客户" />已启用</label></td>
                    <td><label className="org-check"><input type="checkbox" checked readOnly disabled aria-label="主管查看客户" />仅本组</label></td>
                    <td>负责人查看全机构，主管固定查看本组；不能关闭，也不能扩大主管范围。</td>
                </tr>
                {OWNER_ACTIONS.map(action => {
                    const ownerAllowed = ownerSet.has(action.key);
                    const grantable = GRANTABLE.has(action.key as GrantablePermission);
                    return <tr key={action.key}>
                        <td><strong>{action.label}</strong><small>{action.key}</small></td>
                        <td><label className="org-check">
                            <input
                                type="checkbox"
                                aria-label={`允许负责人${action.label}`}
                                name={`owner-${action.key}`}
                                checked={ownerAllowed}
                                disabled={disabled}
                                onChange={event => onChange(setOwnerAction(current, action.key, event.target.checked))}
                            />允许
                        </label></td>
                        <td><label className="org-check">
                            <input
                                type="checkbox"
                                aria-label={`允许主管${action.label}`}
                                name={`supervisor-${action.key}`}
                                checked={grantable && supervisorSet.has(action.key as GrantablePermission)}
                                disabled={disabled || !grantable || !ownerAllowed}
                                onChange={event => onChange(setSupervisorAction(current, action.key as GrantablePermission, event.target.checked))}
                            />{grantable ? (ownerAllowed ? '可授予' : '负责人未开放') : '不可下放'}
                        </label></td>
                        <td>{action.description}{!grantable && <small>{action.key === 'handover' ? '离职交接只保留在机构负责人' : '组织管理只保留在机构负责人'}</small>}</td>
                    </tr>;
                })}
            </tbody>
        </table>
        <p className="org-help">主管最终权限取“机构可授予范围、负责人允许范围、主管个人授权”三者的交集。移除负责人能力时，界面会同步清除依赖它的主管勾选；保存时服务端仍会再次核对。</p>
    </div>;
}
