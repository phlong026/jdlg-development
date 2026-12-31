import React, { useEffect, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { FiPlus, FiSearch } from 'react-icons/fi';
import {
    getOrganizationGovernanceList,
    type OrganizationCounts,
    type OrganizationGovernanceSummary,
    type OrganizationListQuery,
} from '../api/organizationGovernance';
import OrganizationOnboardingDrawer from '../component/OrganizationOnboardingDrawer';
import { OrganizationOperationLookup } from '../component/OrganizationGovernancePanels';
import { authorizationDateRange, ORGANIZATION_STATUS_LABELS } from '../utils/workbenchAuthorization';
import '../component/workbenchAuthorization.scss';

const PAGE_SIZE = 20;
const EMPTY_COUNTS: OrganizationCounts = { all: 0, active: 0, not_started: 0, expired: 0, disabled: 0, full: 0, unlimited: 0 };
const initialFilters = {
    id: '', keyword: '', owner: '', status: '', capacity: '',
};

export default function Organizations() {
    const navigate = useNavigate();
    const [searchParams] = useSearchParams();
    const [draft, setDraft] = useState(initialFilters);
    const [filters, setFilters] = useState(initialFilters);
    const [page, setPage] = useState(1);
    const [rows, setRows] = useState<OrganizationGovernanceSummary[]>([]);
    const [total, setTotal] = useState(0);
    const [counts, setCounts] = useState<OrganizationCounts>(EMPTY_COUNTS);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    const [creating, setCreating] = useState(false);

    useEffect(() => {
        let current = true;
        setLoading(true);
        setError('');
        const query: OrganizationListQuery = { ...filters, page, page_size: PAGE_SIZE };
        getOrganizationGovernanceList(query)
            .then(result => {
                if (!current) return;
                setRows(result.list || []);
                setTotal(result.total || 0);
                setCounts(result.counts || EMPTY_COUNTS);
            })
            .catch(cause => {
                if (!current) return;
                setRows([]);
                setTotal(0);
                setError(cause instanceof Error ? cause.message : '机构列表加载失败');
            })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [filters, page, reload]);

    const search = () => {
        setPage(1);
        setFilters({ ...draft });
    };
    const reset = () => {
        setDraft(initialFilters);
        setFilters(initialFilters);
        setPage(1);
    };
    const quickStatus = (status: string) => {
        const next = { ...draft, status: draft.status === status ? '' : status };
        setDraft(next);
        setFilters(next);
        setPage(1);
    };
    const hasFilters = Object.values(filters).some(Boolean);

    return <div className="org-page">
        <section className="org-card">
            <div className="org-card-title">
                <div>
                    <h2>机构授权管理</h2>
                    <p className="org-help">按机构 ID、名称、负责人、状态和容量核对。机构负责人由平台直接指定，不依赖现实职务；普通机构为基础 10 个加加购名额。</p>
                </div>
                <button type="button" className="org-button primary" onClick={() => setCreating(true)}><FiPlus />新建机构</button>
            </div>
            <div className="org-filter-grid" aria-label="机构筛选">
                <label>机构 ID<input inputMode="numeric" value={draft.id} placeholder="精确匹配数字 ID" onChange={event => setDraft(value => ({ ...value, id: event.target.value.replace(/\D/g, '') }))} /></label>
                <label>机构名称<input value={draft.keyword} placeholder="输入名称关键词" onChange={event => setDraft(value => ({ ...value, keyword: event.target.value }))} /></label>
                <label>机构负责人<input value={draft.owner} placeholder="负责人姓名 / 用户 ID" onChange={event => setDraft(value => ({ ...value, owner: event.target.value }))} /></label>
                <label>授权状态<select value={draft.status} onChange={event => setDraft(value => ({ ...value, status: event.target.value }))}>
                    <option value="">全部状态</option>
                    {Object.entries(ORGANIZATION_STATUS_LABELS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                </select></label>
                <label>名额容量<select value={draft.capacity} onChange={event => setDraft(value => ({ ...value, capacity: event.target.value }))}>
                    <option value="">全部容量</option><option value="available">有余量</option><option value="full">已满</option><option value="unlimited">不限名额</option>
                </select></label>
            </div>
            <div className="org-toolbar">
                <div className="org-actions">
                    <button type="button" className="org-button primary" disabled={loading} onClick={search}><FiSearch />查询</button>
                    <button type="button" className="org-button" disabled={loading && !hasFilters} onClick={reset}>清空筛选</button>
                </div>
                <button type="button" className="org-button" disabled={loading} onClick={() => setReload(value => value + 1)}>刷新</button>
            </div>
            <div className="org-count-row" aria-label="机构状态统计">
                <button type="button" className={filters.status === '' ? 'active' : ''} onClick={() => quickStatus('')}>全部<strong>{counts.all}</strong></button>
                <button type="button" className={filters.status === 'active' ? 'active' : ''} onClick={() => quickStatus('active')}>生效中<strong>{counts.active}</strong></button>
                <button type="button" className={filters.status === 'not_started' ? 'active' : ''} onClick={() => quickStatus('not_started')}>待生效<strong>{counts.not_started}</strong></button>
                <button type="button" className={filters.status === 'expired' ? 'active' : ''} onClick={() => quickStatus('expired')}>已到期<strong>{counts.expired}</strong></button>
                <button type="button" className={filters.status === 'disabled' ? 'active' : ''} onClick={() => quickStatus('disabled')}>已暂停<strong>{counts.disabled}</strong></button>
                <span>已满 {counts.full} · 不限名额 {counts.unlimited}</span>
            </div>
        </section>
        <div className="org-notice">机构授权与设计师认证、个人 CRM 顾问绑定分别管理。纯机构负责人不需要设计师认证，也不占设计席位；兼任时才占一个席位。</div>
        <OrganizationOperationLookup initialOperationId={searchParams.get('operation') || ''} />
        <section className="org-card">
            <div className="org-card-title"><h3>机构列表</h3><span className="org-help">共 {total} 家机构</span></div>
            {error ? <div className="org-error" role="alert">{error}<button type="button" className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div>
                : <div className="org-table-wrap">
                    <table className="org-table">
                        <thead><tr><th>机构</th><th>机构负责人</th><th>实际人数 / 名额</th><th>有效期（北京时间）</th><th>状态</th><th>操作</th></tr></thead>
                        <tbody>
                            {rows.length === 0 ? <tr><td colSpan={6} className="org-empty">{loading ? '正在加载机构…' : hasFilters ? <>暂无符合筛选条件的机构。<button type="button" className="org-link" onClick={reset}>清空筛选</button></> : '尚未创建机构。'}</td></tr>
                                : rows.map(item => <tr key={item.id}>
                                    <td><strong>{item.name}</strong><small>机构 ID {item.id}</small>{item.migration_status && item.migration_status !== 'ready' && <small>迁移状态：{item.migration_status}</small>}</td>
                                    <td>{item.owner ? <><strong>{item.owner.nickname || '未设置昵称'}</strong><small>用户 ID {item.owner.user_id}</small><small>展示职务：{item.owner.title || '未填写'}</small></> : <span className="org-status pending">待指定负责人</span>}</td>
                                    <td><strong>{item.unlimited_seats ? `已用 ${item.used_seats} 个` : `${item.used_seats} / ${item.seat_limit}`}</strong><small>在职 {item.actual_people} 人 · {item.unlimited_seats ? '不限名额' : item.remaining_seats > 0 ? `余 ${item.remaining_seats} 个` : '已满'}</small>{!item.unlimited_seats && <small>基础 10 + 加购 {item.purchased_seats}</small>}</td>
                                    <td>{authorizationDateRange(item.starts_at, item.expires_at)}</td>
                                    <td><span className={`org-status ${item.status === 'active' ? 'active' : item.status === 'not_started' ? 'pending' : 'neutral'}`}>{ORGANIZATION_STATUS_LABELS[item.status] || item.status}</span></td>
                                    <td><Link className="org-link" to={`/organizations/${item.id}`}>查看与调整</Link></td>
                                </tr>)}
                        </tbody>
                    </table>
                </div>}
            <div className="org-pagination"><span>每页 {PAGE_SIZE} 家</span><button type="button" className="org-button" disabled={loading || page <= 1} onClick={() => setPage(value => value - 1)}>上一页</button><span>{page} / {Math.max(1, Math.ceil(total / PAGE_SIZE))}</span><button type="button" className="org-button" disabled={loading || page * PAGE_SIZE >= total} onClick={() => setPage(value => value + 1)}>下一页</button></div>
        </section>
        {creating && <OrganizationOnboardingDrawer
            onClose={() => setCreating(false)}
            onSaved={result => { setCreating(false); navigate(`/organizations/${result.organization_id}`); }}
        />}
    </div>;
}
