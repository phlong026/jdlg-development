import { reportPageLoadError, reportPageLoadRecovered } from '../utils/pageLoadError';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { FiClock, FiEye, FiRefreshCw, FiSearch } from 'react-icons/fi';
import ManagementSearchPanel from '../component/managementSearchPanel';
import { useManagementSession } from '../component/ManagementSession';
import {
    getCertificationList,
    getCertificationStats,
    getCertificationDetail,
    revealCertificationFields,
    reviewCertification,
    resolveCertificationRefund,
    type CertificationApplication,
    type CertificationDetailResponse,
    type CertificationRevealFields,
    type CertificationStats,
} from '../api/certification';
import './certification.scss';

const STATUS_MAP: Record<string, string> = {
    pending_payment: '待支付',
    pending_review: '待审核',
    approved: '已通过',
    rejected: '已拒绝',
};
const TYPE_MAP: Record<string, string> = {
    designer: '个人设计师',
    enterprise: '企业认证',
};

type QueueKey = 'pending' | 'overdue' | 'refund_review' | 'refund_resolved' | 'paywait' | 'approved' | 'rejected' | 'all';

const OVERDUE_MS = 48 * 60 * 60 * 1000;

const waitDuration = (createdAt: string) => {
    const created = new Date(createdAt).getTime();
    if (Number.isNaN(created)) return { text: '-', level: 'none' as const };
    const hours = Math.max(0, (Date.now() - created) / 3600000);
    if (hours >= 48) {
        const days = Math.floor(hours / 24);
        return { text: `${days} 天 ${Math.floor(hours % 24)} 小时`, level: 'bad' as const };
    }
    if (hours >= 24) return { text: `${Math.floor(hours)} 小时`, level: 'mid' as const };
    return { text: `${Math.floor(hours)} 小时`, level: 'ok' as const };
};

const Certification: React.FC = () => {
    const navigate = useNavigate();
    const session = useManagementSession();
    const refundAdmin = !session.loading && session.user?.scope === 'platform_admin' && session.user.id > 0;
    const [stats, setStats] = useState<CertificationStats | null>(null);
    const [list, setList] = useState<CertificationApplication[]>([]);
    const [total, setTotal] = useState(0);
    const [loading, setLoading] = useState(true);
    const [listError, setListError] = useState(false);
    const [keywordInput, setKeywordInput] = useState('');
    const [keyword, setKeyword] = useState('');
    const [queue, setQueue] = useState<QueueKey>('pending');
    const [page, setPage] = useState(1);
    const pageSize = 20;

    // 审核抽屉
    const [drawerApp, setDrawerApp] = useState<CertificationApplication | null>(null);
    const [detail, setDetail] = useState<CertificationDetailResponse | null>(null);
    const [detailLoading, setDetailLoading] = useState(false);
    const [detailError, setDetailError] = useState('');
    const [revealed, setRevealed] = useState<CertificationRevealFields | null>(null);
    const [revealing, setRevealing] = useState(false);
    const [revealError, setRevealError] = useState('');
    const [adminRemark, setAdminRemark] = useState('');
    const [resolutionNote, setResolutionNote] = useState('');
    const resolutionLength = Array.from(resolutionNote.trim()).length;
    const [reviewSubmitting, setReviewSubmitting] = useState<'approve' | 'reject' | 'resolve' | null>(null);
    const [reviewError, setReviewError] = useState('');
    const mounted = useRef(true);
    const listRequestId = useRef(0);
    const detailRequestId = useRef(0);
    const revealRequestId = useRef(0);
    const drawerTargetId = useRef<number | null>(null);
    const revealBusy = useRef(false);
    const reviewBusy = useRef(false);
    const renderedDetailRequestId = detailRequestId.current;

    useEffect(() => {
        mounted.current = true;
        return () => {
            mounted.current = false;
            detailRequestId.current += 1;
            revealRequestId.current += 1;
            drawerTargetId.current = null;
        };
    }, []);

    const isCurrentCertification = () => Boolean(
        mounted.current && drawerApp && detail && !detailLoading && !detailError
        && renderedDetailRequestId === detailRequestId.current
        && drawerTargetId.current === drawerApp.id
        && detail.application?.id === drawerApp.id
        && (!detail.user || detail.user.id === detail.application.user_id)
        && (!revealed || revealed.id === drawerApp.id)
    );

    const queueParams = useCallback((q: QueueKey): { status?: string; overdue?: boolean } => {
        switch (q) {
            case 'pending': return { status: 'pending_review' };
            case 'overdue': return { status: 'pending_review', overdue: true };
            case 'refund_review': return { status: 'refund_review' };
            case 'refund_resolved': return { status: 'refund_resolved' };
            case 'paywait': return { status: 'pending_payment' };
            case 'approved': return { status: 'approved' };
            case 'rejected': return { status: 'rejected' };
            default: return {};
        }
    }, []);

    const loadList = useCallback(async () => {
        const requestPage = window.location.pathname;
        const requestId = ++listRequestId.current;
        setLoading(true);
        setListError(false);
        try {
            const res = await getCertificationList({
                ...queueParams(queue),
                keyword: keyword || undefined,
                limit: pageSize,
                offset: (page - 1) * pageSize,
            });
            if (!mounted.current || requestId !== listRequestId.current) return;
            setList(res.list);
            setTotal(res.total);
            reportPageLoadRecovered('加载认证列表失败', requestPage);
        } catch (e) {
            if (!mounted.current || requestId !== listRequestId.current) return;
            setListError(true);
            console.error('加载列表失败:', e);
            reportPageLoadError(e, '加载认证列表失败');
        } finally {
            if (mounted.current && requestId === listRequestId.current) setLoading(false);
        }
    }, [queue, keyword, page, queueParams]);

    const loadStats = useCallback(async () => {
        try {
            setStats(await getCertificationStats());
        } catch (e) {
            console.error('加载认证统计失败:', e);
        }
    }, []);

    useEffect(() => {
        void loadList();
    }, [loadList]);

    useEffect(() => {
        void loadStats();
    }, [loadStats]);

    const refreshAll = () => {
        void loadList();
        void loadStats();
    };

    const handleSearch = () => {
        setPage(1);
        setKeyword(keywordInput.trim());
    };

    const switchQueue = (next: QueueKey) => {
        if (next !== queue) {
            setList([]);
            setTotal(0);
        }
        setQueue(next);
        setPage(1);
    };

    const openUserWorkbench = (userId: number) => {
        closeDrawer();
        navigate(`/user-workbench?userId=${userId}`);
    };

    const openDrawer = async (app: CertificationApplication) => {
        const requestPage = window.location.pathname;
        const requestId = ++detailRequestId.current;
        drawerTargetId.current = app.id;
        revealRequestId.current += 1;
        revealBusy.current = false;
        setDrawerApp(app);
        setDetail(null);
        setDetailError('');
        setRevealed(null);
        setRevealing(false);
        setRevealError('');
        setReviewError('');
        setAdminRemark('');
        setResolutionNote('');
        setDetailLoading(true);
        try {
            const data = await getCertificationDetail(String(app.id));
            if (!mounted.current || requestId !== detailRequestId.current || drawerTargetId.current !== app.id) return;
            if (!data || data.application?.id !== app.id || (data.user && data.user.id !== data.application.user_id)) {
                throw new Error('返回的认证材料与当前申请不一致，请重新加载');
            }
            if ((app.refund_review && !data.application.refund_review) ||
                (app.refund_resolved && !data.application.refund_resolved)) {
                throw new Error('退款复核状态已变化，请刷新认证列表后重新核对');
            }
            setDetail(data);
            setDrawerApp(data.application);
            reportPageLoadRecovered('加载认证详情失败', requestPage);
        } catch (e: any) {
            if (!mounted.current || requestId !== detailRequestId.current) return;
            console.error('加载详情失败:', e);
            setDetailError(e?.message || '加载认证详情失败，请重新加载');
        } finally {
            if (mounted.current && requestId === detailRequestId.current) setDetailLoading(false);
        }
    };

    const closeDrawer = () => {
        detailRequestId.current += 1;
        revealRequestId.current += 1;
        drawerTargetId.current = null;
        revealBusy.current = false;
        setDrawerApp(null);
        setDetail(null);
        setDetailLoading(false);
        setDetailError('');
        setRevealed(null);
        setRevealing(false);
        setRevealError('');
        setReviewError('');
        setAdminRemark('');
        setResolutionNote('');
    };

    useEffect(() => {
        if (drawerTargetId.current !== null) closeDrawer();
    }, [session.user?.id, session.user?.scope, session.loading]);

    const handleReveal = async () => {
        const requestPage = window.location.pathname;
        if (!isCurrentCertification() || revealBusy.current) return;
        const targetId = drawerApp!.id;
        const detailGeneration = detailRequestId.current;
        const requestId = ++revealRequestId.current;
        revealBusy.current = true;
        setRevealError('');
        setRevealing(true);
        try {
            const data = await revealCertificationFields(String(targetId));
            if (!mounted.current || detailGeneration !== detailRequestId.current || requestId !== revealRequestId.current || drawerTargetId.current !== targetId) return;
            if (!data || data.id !== targetId) throw new Error('返回的完整材料与当前申请不一致，请重试');
            setRevealed(data);
            reportPageLoadRecovered('查看完整材料失败', requestPage);
        } catch (e: any) {
            if (!mounted.current || detailGeneration !== detailRequestId.current || requestId !== revealRequestId.current) return;
            console.error('查看完整材料失败:', e);
            setRevealError(e?.message || '查看完整材料失败，请重试');
        } finally {
            if (mounted.current && requestId === revealRequestId.current) {
                revealBusy.current = false;
                setRevealing(false);
            }
        }
    };

    const submitReview = async (action: 'approve' | 'reject') => {
        const requestPage = window.location.pathname;
        if (!isCurrentCertification() || drawerApp?.status !== 'pending_review' || drawerApp.refund_review || reviewBusy.current) return;
        if (action === 'approve' && !drawerApp.aliyun_passed) return;
        if (action === 'reject' && !adminRemark.trim()) {
            return; // 拒绝必须填原因（按钮已禁用，双保险）
        }
        const targetId = drawerApp.id;
        const requestId = detailRequestId.current;
        reviewBusy.current = true;
        setReviewError('');
        setReviewSubmitting(action);
        try {
            await reviewCertification(String(targetId), action, adminRemark.trim() || undefined);
            if (!mounted.current) return;
            reportPageLoadRecovered('审核操作失败', requestPage);
            if (requestId === detailRequestId.current && drawerTargetId.current === targetId) closeDrawer();
            refreshAll();
        } catch (e: any) {
            if (!mounted.current || requestId !== detailRequestId.current || drawerTargetId.current !== targetId) return;
            console.error('审核失败:', e);
            if ([400, 404, 409].includes(e?.status)) {
                // A refund or another review may have committed since the drawer opened.
                detailRequestId.current += 1;
                setDetailError(e.message || '认证状态已变化，请重新核对');
                refreshAll();
                return;
            }
            setReviewError(e?.message || '审核操作失败，请重试');
        } finally {
            reviewBusy.current = false;
            if (mounted.current) setReviewSubmitting(null);
        }
    };

    const resolveRefund = async () => {
        const note = resolutionNote.trim();
        if (!refundAdmin || !drawerApp || !drawerApp.refund_review || drawerApp.refund_resolved !== false ||
            !isCurrentCertification() || reviewBusy.current || !note || resolutionLength > 500) return;
        if (!window.confirm(`确认将认证申请 #${drawerApp.id} 的退款复核结案？原资格仍冻结，不会再次扣款。`)) return;
        const requestId = detailRequestId.current;
        const current = () => mounted.current && requestId === detailRequestId.current && drawerTargetId.current === drawerApp.id;
        reviewBusy.current = true;
        setReviewSubmitting('resolve');
        try {
            await resolveCertificationRefund(String(drawerApp.id), note);
            if (!current()) return;
            refreshAll();
            // Reread both the audit trail and the effective eligibility after commit.
            void openDrawer({ ...drawerApp, refund_resolved: true });
        } catch (error: any) {
            if (!current()) return;
            // A lost response may already have committed. Never submit a stale decision twice.
            detailRequestId.current += 1;
            setDetailError(error?.message || '结案结果待确认，请重新加载核对');
        } finally {
            reviewBusy.current = false;
            if (mounted.current) setReviewSubmitting(null);
        }
    };

    const totalPages = Math.max(1, Math.ceil(total / pageSize));

    const queueTabs: { key: QueueKey; label: string; count?: number; alert?: boolean; hint?: string }[] = [
        { key: 'pending', label: '待审核', count: stats?.pending_review, alert: (stats?.pending_review ?? 0) > 0, hint: '需要人工处理' },
        { key: 'overdue', label: '超 48 小时', count: stats?.overdue_48h, alert: (stats?.overdue_48h ?? 0) > 0, hint: '优先清零' },
        { key: 'refund_review', label: '退款待复核', count: stats?.refund_review, alert: (stats?.refund_review ?? 0) > 0 },
        { key: 'refund_resolved', label: '退款已结案', count: stats?.refund_resolved },
        { key: 'paywait', label: '待支付', count: stats?.pending_payment },
        { key: 'approved', label: '已通过', count: stats?.approved },
        { key: 'rejected', label: '已拒绝', count: stats?.rejected },
        { key: 'all', label: '全部', count: stats?.total },
    ];

    const summaryCards = [
        {
            key: 'pendingReview',
            title: '待审核申请',
            value: stats?.pending_review ?? '—',
            desc: '全库口径；今日进入的申请会实时更新。',
            tone: 'warning',
        },
        {
            key: 'overdue',
            title: '超48小时未处理',
            value: stats?.overdue_48h ?? '—',
            desc: '已进入优先催处理区间的待审核申请。',
            tone: (stats?.overdue_48h ?? 0) > 0 ? 'danger' : 'neutral',
        },
        {
            key: 'total',
            title: '累计申请',
            value: stats?.total ?? '—',
            desc: `已通过 ${stats?.approved ?? 0} · 已拒绝 ${stats?.rejected ?? 0}`,
            tone: 'info',
        },
        {
            key: 'paywait',
            title: '待支付（个人设计师）',
            value: stats?.pending_payment ?? '—',
            desc: '付认证费后自动进入待审核队列。',
            tone: 'neutral',
        },
    ];

    return (
        <div className="certification-container">
            <ManagementSearchPanel
                title="认证审核队列"
                description="以下统计为全库真实口径。设计师认证与工作台授权分别管理；认证通过后仍需分配机构授权。"
                actions={(
                    <>
                        <button className="btn-secondary" onClick={refreshAll} disabled={loading}>
                            <FiRefreshCw size={14} />
                            {loading ? '刷新中...' : '刷新'}
                        </button>
                    </>
                )}
                controls={(
                    <>
                        <div className="management-search-searchbox">
                            <FiSearch size={14} className="management-search-searchicon" />
                            <input
                                type="text"
                                className="management-search-input"
                                placeholder="搜索姓名、企业名、证件号或统一社会信用代码"
                                value={keywordInput}
                                onChange={(e) => setKeywordInput(e.target.value)}
                                onKeyDown={(e) => {
                                    if (e.key === 'Enter') handleSearch();
                                }}
                            />
                        </div>
                        <button className="btn-primary" onClick={handleSearch}>搜索申请</button>
                    </>
                )}
                summary={(
                    <>
                        <div>
                            当前队列共 <strong>{total}</strong> 条申请
                            {keyword ? <span className="management-search-tag">关键词：{keyword}</span> : null}
                        </div>
                    </>
                )}
            />

            <div className="cert-summary-grid">
                {summaryCards.map((card) => (
                    <div key={card.key} className={`cert-summary-card section-card ${card.tone}`}>
                        <div className="cert-summary-title">{card.title}</div>
                        <div className="cert-summary-value">{card.value}</div>
                        <div className="cert-summary-desc">{card.desc}</div>
                    </div>
                ))}
            </div>

            <div className="cert-queues">
                {queueTabs.map((tab) => (
                    <button
                        key={tab.key}
                        className={`cert-queue-tab ${queue === tab.key ? 'on' : ''} ${tab.alert ? 'alert' : ''}`}
                        onClick={() => switchQueue(tab.key)}
                    >
                        {tab.label}
                        {tab.count != null && <span className="num">{tab.count}</span>}
                        {tab.hint && <span className="hint">{tab.hint}</span>}
                    </button>
                ))}
            </div>

            <div className="section-card">
                <div className="table-wrap">
                    {listError ? (
                        <div className="table-loading" role="alert">
                            认证列表未加载，请重试。
                            <button className="btn-secondary" onClick={() => void loadList()}>重新加载认证列表</button>
                        </div>
                    ) : loading && list.length === 0 ? (
                        <div className="table-loading">加载中...</div>
                    ) : (
                        <div className="admin-table-region"><table className="data-table">
                            <thead>
                                <tr>
                                    <th>申请</th>
                                    <th>申请人</th>
                                    <th>类型</th>
                                    <th>主体信息</th>
                                    <th>阿里云核验</th>
                                    <th>状态</th>
                                    <th><FiClock size={12} style={{ verticalAlign: '-2px' }} /> 等待时长</th>
                                    <th>申请时间</th>
                                    <th>操作</th>
                                </tr>
                            </thead>
                            <tbody>
                                {list.length === 0 ? (
                                    <tr>
                                        <td colSpan={9} className="empty-state">
                                            当前队列为空 🎉
                                        </td>
                                    </tr>
                                ) : (
                                    list.map((app) => {
                                        const wait = waitDuration(app.created_at);
                                        const overdueRow = app.status === 'pending_review' && !app.refund_review && wait.level === 'bad';
                                        const subject = app.type === 'enterprise'
                                            ? (app.company_name || '-')
                                            : (revealedSubject(app) || '-');
                                        const subjectSub = app.type === 'enterprise'
                                            ? (app.credit_code || '统一社会信用代码待补')
                                            : (app.id_card_no || '证件号待提交');
                                        return (
                                            <tr
                                                key={app.id}
                                                className={overdueRow ? 'row-overdue' : ''}
                                                onClick={() => openDrawer(app)}
                                                style={{ cursor: 'pointer' }}
                                            >
                                                <td><b>#{app.id}</b><div className="cell-sub">用户 {app.user_id}</div></td>
                                                <td className="cert-subject-cell">{subject}<div className="cell-sub">{subjectSub}</div></td>
                                                <td>
                                                    <span className={`type-badge ${app.type}`}>
                                                        {TYPE_MAP[app.type] || app.type}
                                                    </span>
                                                </td>
                                                <td>{app.identity_type || '-'}</td>
                                                <td>
                                                    {app.aliyun_passed
                                                        ? <span className="aliyun-badge ok">通过</span>
                                                        : app.id_card_no || app.credit_code
                                                            ? <span className="aliyun-badge bad">未通过</span>
                                                            : <span className="aliyun-badge none">待提交材料</span>}
                                                </td>
                                                <td>
                                                    <span className={`status-badge status-${app.status}`}>
                                                        {STATUS_MAP[app.status] || app.status}
                                                    </span>
                                                    {app.refund_review && <div className="aliyun-badge bad">{app.refund_resolved ? '退款已结案' : '退款待复核'}</div>}
                                                </td>
                                                <td><span className={`wait-${wait.level}`}>{wait.text}</span></td>
                                                <td className="time-cell">{new Date(app.created_at).toLocaleString('zh-CN')}</td>
                                                <td onClick={(e) => e.stopPropagation()}>
                                                    <div className="action-buttons">
                                                        <button
                                                            className="btn-action btn-view"
                                                            onClick={() => openDrawer(app)}
                                                            title={app.refund_review ? '查看退款复核资料' : '打开审核抽屉'}
                                                        >
                                                            <FiEye size={14} />
                                                        </button>
                                                        {app.status === 'pending_review' && (
                                                            <button
                                                                className="btn-action btn-enter-workbench"
                                                                onClick={() => openUserWorkbench(app.user_id)}
                                                                title="进入用户详情核查"
                                                            >
                                                                用户详情
                                                            </button>
                                                        )}
                                                    </div>
                                                </td>
                                            </tr>
                                        );
                                    })
                                )}
                            </tbody>
                        </table></div>
                    )}
                    {/* 移动端卡片视图：≤768 隐藏表格改用卡片（双 DOM 切换见 certification.scss） */}
                    {!listError && !(loading && list.length === 0) && (
                        <div className="cert-cards">
                            {list.length === 0 ? (
                                <div className="cert-cards-empty">当前队列为空 🎉</div>
                            ) : (
                                list.map((app) => {
                                    const wait = waitDuration(app.created_at);
                                    const overdueRow = app.status === 'pending_review' && !app.refund_review && wait.level === 'bad';
                                    const subject = app.type === 'enterprise'
                                        ? (app.company_name || '-')
                                        : (revealedSubject(app) || '-');
                                    const subjectSub = app.type === 'enterprise'
                                        ? (app.credit_code || '统一社会信用代码待补')
                                        : (app.id_card_no || '证件号待提交');
                                    return (
                                        <div
                                            key={app.id}
                                            className={`cert-card${overdueRow ? ' card-overdue' : ''}`}
                                            onClick={() => openDrawer(app)}
                                        >
                                            <div className="cert-card-head">
                                                <span className="cert-card-name">{subject}</span>
                                                <span className={`status-badge status-${app.status}`}>
                                                    {STATUS_MAP[app.status] || app.status}
                                                </span>
                                            </div>
                                            <div className="cert-card-sub">#{app.id} · 用户 {app.user_id} · {subjectSub}</div>
                                            <div className="cert-card-tags">
                                                {app.refund_review && <span className="aliyun-badge bad">{app.refund_resolved ? '退款已结案' : '退款待复核'}</span>}
                                                <span className={`type-badge ${app.type}`}>{TYPE_MAP[app.type] || app.type}</span>
                                                {app.identity_type ? <span className="cert-card-plain">{app.identity_type}</span> : null}
                                                {app.aliyun_passed
                                                    ? <span className="aliyun-badge ok">阿里云通过</span>
                                                    : app.id_card_no || app.credit_code
                                                        ? <span className="aliyun-badge bad">阿里云未通过</span>
                                                        : <span className="aliyun-badge none">待提交材料</span>}
                                            </div>
                                            <div className="cert-card-meta">
                                                <span className={`wait-${wait.level}`}>{wait.text}</span>
                                                <span>{new Date(app.created_at).toLocaleString('zh-CN')}</span>
                                            </div>
                                            <div className="cert-card-actions" onClick={(e) => e.stopPropagation()}>
                                                <button className="btn-action btn-view" onClick={() => openDrawer(app)}>{app.refund_review ? '查看资料' : '审核'}</button>
                                                {app.status === 'pending_review' && (
                                                    <button
                                                        className="btn-action btn-enter-workbench"
                                                        onClick={() => openUserWorkbench(app.user_id)}
                                                    >
                                                        用户详情
                                                    </button>
                                                )}
                                            </div>
                                        </div>
                                    );
                                })
                            )}
                        </div>
                    )}
                </div>

                {totalPages > 1 && (
                    <div className="pagination">
                        <button className="btn-page" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>
                            上一页
                        </button>
                        <span className="page-info">
                            第 {page} 页，共 {totalPages} 页
                        </span>
                        <button className="btn-page" disabled={page >= totalPages} onClick={() => setPage((p) => p + 1)}>
                            下一页
                        </button>
                    </div>
                )}
            </div>

            {/* 审核抽屉：材料、核验结果、用户信息、备注、通过/拒绝同屏 */}
            {drawerApp && (
                <>
                    <div className="cert-drawer-mask" onClick={closeDrawer} />
                    <aside className="cert-drawer">
                        <div className="cert-drawer-head">
                            <h3>认证申请 #{drawerApp.id}</h3>
                            <span className={`status-badge status-${drawerApp.status}`}>{STATUS_MAP[drawerApp.status]}</span>
                            {drawerApp.status === 'pending_review' && !drawerApp.refund_review && waitDuration(drawerApp.created_at).level === 'bad' && (
                                <span className="overdue-flag">超时 {waitDuration(drawerApp.created_at).text}</span>
                            )}
                            <button className="cert-drawer-close" onClick={closeDrawer}>✕</button>
                        </div>
                        <div className="cert-drawer-body">
                            {detailLoading ? (
                                <div className="table-loading" role="status">加载中...</div>
                            ) : detailError || !detail ? (
                                <div className="table-loading" role="alert">
                                    <p>加载认证详情失败：{detailError || '未取得当前申请材料'}</p>
                                    <button className="btn-secondary" onClick={() => void openDrawer(drawerApp)}>重新加载</button>
                                </div>
                            ) : (
                                <>
                                    {drawerApp.refund_review && (
                                        <div className="cert-sect" role="status">
                                            <h4>{drawerApp.refund_resolved ? '退款已结案' : '退款待复核'}</h4>
                                            <p>{drawerApp.refund_resolved
                                                ? '原资格仍冻结，其他有效资格不受影响。处理意见保存在原退款工单中。用户如有需要，可自行提交新申请。'
                                                : '本申请对应的资格已冻结，其他有效资格不受影响。请核对退款凭据与原审核记录。结案不恢复原资格，也不会发起新的付款。'}</p>
                                            <div className="kv"><span className="k">原审核状态</span><span className="v">{STATUS_MAP[drawerApp.status]}</span></div>
                                            {drawerApp.reviewed_by > 0 && <div className="kv"><span className="k">审核人</span><span className="v">ID {drawerApp.reviewed_by}</span></div>}
                                            {drawerApp.reviewed_at && <div className="kv"><span className="k">审核时间</span><span className="v">{new Date(drawerApp.reviewed_at).toLocaleString('zh-CN')}</span></div>}
                                            {drawerApp.admin_remark && <div className="prev-remark">历史备注：{drawerApp.admin_remark}</div>}
                                            {drawerApp.refund_resolved && drawerApp.refund_resolution_note && (
                                                <div className="prev-remark">处理意见：{drawerApp.refund_resolution_note}</div>
                                            )}
                                            {refundAdmin && drawerApp.refund_resolved === false && (
                                                <label>退款复核处理意见（{resolutionLength}/500 字）
                                                    <textarea className="cert-remark-input" rows={3} value={resolutionNote}
                                                        disabled={reviewSubmitting != null}
                                                        onChange={event => setResolutionNote(event.target.value)}
                                                        placeholder="请填写核对结果和处理意见，勿填写证件号等敏感信息" />
                                                </label>
                                            )}
                                        </div>
                                    )}
                                    <div className="cert-sect">
                                        <h4>主体信息（{TYPE_MAP[drawerApp.type] || drawerApp.type}）</h4>
                                        <div className="kv"><span className="k">姓名/法人</span><span className="v">{revealed?.real_name || revealed?.legal_person || (drawerApp.type === 'enterprise' ? drawerApp.legal_person : drawerApp.real_name) || '-'}</span></div>
                                        {drawerApp.type === 'enterprise' && (
                                            <div className="kv"><span className="k">企业名称</span><span className="v">{drawerApp.company_name || '-'}</span></div>
                                        )}
                                        <div className="kv">
                                            <span className="k">{drawerApp.type === 'enterprise' ? '信用代码' : '身份证号'}</span>
                                            <span className="v">
                                                {revealed?.id_card_no || revealed?.credit_code || (drawerApp.type === 'enterprise' ? drawerApp.credit_code : drawerApp.id_card_no) || '-'}
                                                <button className="reveal-link" onClick={handleReveal} disabled={revealing}>
                                                    {revealing ? '查询中...' : revealed ? '已展示完整' : '查看完整（记审计）'}
                                                </button>
                                            </span>
                                        </div>
                                        {revealError && <div role="alert">查看完整材料失败：{revealError}</div>}
                                        <div className="kv"><span className="k">申请身份</span><span className="v">{drawerApp.identity_type || '-'}</span></div>
                                        {drawerApp.extra_docs_remark && (
                                            <div className="kv"><span className="k">其他证件说明</span><span className="v">{drawerApp.extra_docs_remark}</span></div>
                                        )}
                                    </div>
                                    <div className="cert-sect">
                                        <h4>自动核验</h4>
                                        {drawerApp.aliyun_passed ? (
                                            <div className="aliyun-result ok">阿里云二要素核验通过{drawerApp.aliyun_msg ? `（${drawerApp.aliyun_msg}）` : ''}</div>
                                        ) : (drawerApp.id_card_no || drawerApp.credit_code) ? (
                                            <div className="aliyun-result bad">阿里云核验未通过{drawerApp.aliyun_msg ? `：${drawerApp.aliyun_msg}` : ''}。核验通过前不能批准申请。</div>
                                        ) : (
                                            <div className="aliyun-result none">尚无核验通过记录，不能批准申请。</div>
                                        )}
                                    </div>
                                    {detail?.user && (
                                        <div className="cert-sect">
                                            <h4>申请用户</h4>
                                            <div className="kv"><span className="k">用户</span><span className="v">ID {detail.user.id} · {detail.user.username}</span></div>
                                            <div className="kv"><span className="k">可提现</span><span className="v">{detail.user.can_withdraw ? '已开通' : '未开通'}</span></div>
                                            <div className="drawer-links">
                                                <button className="btn-secondary" onClick={() => openUserWorkbench(detail.user!.id)}>用户详情</button>
                                            </div>
                                        </div>
                                    )}
                                    {drawerApp.status === 'pending_review' && !drawerApp.refund_review && (
                                        <div className="cert-sect">
                                            <h4>审核备注</h4>
                                            <textarea
                                                className="cert-remark-input"
                                                rows={3}
                                                value={adminRemark}
                                                onChange={(e) => setAdminRemark(e.target.value)}
                                                placeholder={drawerApp.type === 'enterprise' ? '企业认证建议核对：执照与法人证件是否一致、信用代码格式' : '填写审核意见或拒绝原因（拒绝时将展示给申请人）'}
                                            />
                                            {drawerApp.admin_remark && (
                                                <div className="prev-remark">历史备注：{drawerApp.admin_remark}</div>
                                            )}
                                        </div>
                                    )}
                                </>
                            )}
                            {reviewError && <div role="alert">审核操作失败：{reviewError}</div>}
                        </div>
                        {refundAdmin && drawerApp.refund_review && drawerApp.refund_resolved === false && isCurrentCertification() && (
                            <div className="cert-drawer-foot">
                                <span className="foot-note">结案只记录处理结果，原资格仍冻结。</span>
                                <button className="btn-approve" onClick={resolveRefund}
                                    disabled={reviewSubmitting != null || !resolutionLength || resolutionLength > 500}>
                                    {reviewSubmitting === 'resolve' ? '提交中...' : '确认结案'}
                                </button>
                            </div>
                        )}
                        {drawerApp.status === 'pending_review' && !drawerApp.refund_review && (
                            <div className="cert-drawer-foot">
                                <span className="foot-note">通过后自动开通可提现，并同步设计师/企业主页；工作台需另行授权</span>
                                <button
                                    className="btn-reject"
                                    onClick={() => submitReview('reject')}
                                    disabled={!isCurrentCertification() || reviewSubmitting != null || !adminRemark.trim()}
                                    title={adminRemark.trim() ? '' : '拒绝必须填写原因'}
                                >
                                    拒绝
                                </button>
                                <button
                                    className="btn-approve"
                                    onClick={() => submitReview('approve')}
                                    disabled={!isCurrentCertification() || !drawerApp.aliyun_passed || reviewSubmitting != null}
                                >
                                    {reviewSubmitting === 'approve' ? '提交中...' : '通过认证'}
                                </button>
                            </div>
                        )}
                    </aside>
                </>
            )}
        </div>
    );
};

// 列表层不需要揭示值（默认脱敏展示），统一走后端返回的脱敏字段
const revealedSubject = (app: CertificationApplication) =>
    app.type === 'enterprise' ? (app.company_name || '') : (app.real_name || '');

export default Certification;
