import React, { useEffect, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { FiPlus, FiSearch } from 'react-icons/fi';
import { getWorkbenchOrganizations, type WorkbenchOrganization } from '../api/workbenchOrganizations';
import { OrganizationEditor } from '../component/WorkbenchAuthorization';
import {
    authorizationDateRange, organizationDetailPath, organizationSeatAvailabilityLabel,
    organizationSeatCountLabel, ORGANIZATION_STATUS_LABELS,
} from '../utils/workbenchAuthorization';
import '../component/workbenchAuthorization.scss';

const PAGE_SIZE = 20;

export default function Organizations() {
    const navigate = useNavigate();
    const [input, setInput] = useState('');
    const [keyword, setKeyword] = useState('');
    const [status, setStatus] = useState('');
    const [page, setPage] = useState(1);
    const [rows, setRows] = useState<WorkbenchOrganization[]>([]);
    const [total, setTotal] = useState(0);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState('');
    const [reload, setReload] = useState(0);
    const [editor, setEditor] = useState<WorkbenchOrganization | 'new' | null>(null);
    useEffect(() => {
        let current = true;
        setLoading(true); setError(''); setRows([]);
        getWorkbenchOrganizations({ keyword, status, page, page_size: PAGE_SIZE })
            .then(result => { if (current) { setRows(result.list); setTotal(result.total); } })
            .catch(cause => { if (current) { setError(cause.message || '机构列表加载失败'); setTotal(0); } })
            .finally(() => { if (current) setLoading(false); });
        return () => { current = false; };
    }, [keyword, status, page, reload]);
    const search = () => { setPage(1); setKeyword(input.trim()); setReload(value => value + 1); };
    return <div className="org-page">
        <section className="org-card">
            <div className="org-card-title"><div><h2>机构授权管理</h2><p className="org-help">普通机构最多启用 10 个账号；存量工作台授权不限名额。统一按有效期使用设计师工作台。</p></div><button className="org-button primary" onClick={() => setEditor('new')}><FiPlus />新建机构</button></div>
            <div className="org-toolbar">
                <div className="org-search-row"><input aria-label="搜索机构名称" placeholder="搜索机构名称" value={input} onChange={event => setInput(event.target.value)} onKeyDown={event => { if (event.key === 'Enter') search(); }} /><button className="org-button" disabled={loading} onClick={search}><FiSearch />搜索</button></div>
                <div className="org-actions"><select aria-label="机构授权状态" value={status} onChange={event => { setStatus(event.target.value); setPage(1); }}><option value="">授权状态：全部</option>{Object.entries(ORGANIZATION_STATUS_LABELS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select><button className="org-button" disabled={loading} onClick={() => setReload(value => value + 1)}>刷新</button></div>
            </div>
        </section>
        <div className="org-notice">工作台包括我的项目、内容创作和客户跟踪。有效期内不另收取工作台功能费用；AI 视频使用独立入口和计费规则。</div>
        <section className="org-card">
            <div className="org-card-title"><h3>机构列表</h3><span className="org-help">共 {total} 家机构</span></div>
            {error ? <div className="org-error" role="alert">{error}<button className="org-link" onClick={() => setReload(value => value + 1)}>重新加载</button></div> : <div className="org-table-wrap"><table className="org-table"><thead><tr><th>机构名称</th><th>启用账号</th><th>有效期（北京时间）</th><th>授权状态</th><th>操作</th></tr></thead><tbody>
                {rows.length === 0 ? <tr><td colSpan={5} className="org-empty">{loading ? '正在加载机构…' : keyword || status ? '暂无符合筛选条件的机构' : '尚未创建机构。创建后可为已有微信用户分配账号。'}</td></tr> : rows.map(item => <tr key={item.id}>
                    <td><strong>{item.name}</strong><small>机构 ID {item.id}</small></td>
                    <td><strong>{organizationSeatCountLabel(item)}</strong><small>{organizationSeatAvailabilityLabel(item)}</small></td>
                    <td>{authorizationDateRange(item.starts_at, item.expires_at)}</td>
                    <td><span className={`org-status ${item.status === 'active' ? 'active' : item.status === 'not_started' ? 'pending' : 'neutral'}`}>{ORGANIZATION_STATUS_LABELS[item.status]}</span></td>
                    <td><div className="org-actions"><Link className="org-link" to={organizationDetailPath(item.id)}>管理账号</Link><button className="org-link" onClick={() => setEditor(item)}>编辑 / 续期</button></div></td>
                </tr>)}
            </tbody></table></div>}
            <div className="org-pagination"><span>每页 {PAGE_SIZE} 家</span><button className="org-button" disabled={loading || page <= 1} onClick={() => setPage(value => value - 1)}>上一页</button><span>{page} / {Math.max(1, Math.ceil(total / PAGE_SIZE))}</span><button className="org-button" disabled={loading || page * PAGE_SIZE >= total} onClick={() => setPage(value => value + 1)}>下一页</button></div>
        </section>
        {editor && <OrganizationEditor key={editor === 'new' ? 'new' : editor.id} organization={editor === 'new' ? undefined : editor} onClose={() => setEditor(null)} onSaved={saved => { setEditor(null); if (editor === 'new') navigate(organizationDetailPath(saved.id)); else setReload(value => value + 1); }} />}
    </div>;
}
