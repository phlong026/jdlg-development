import React, { useEffect, useRef, useState } from 'react';
import { FiAlertCircle, FiClock, FiFileText, FiRefreshCw, FiSearch, FiUser } from 'react-icons/fi';
import ManagementSearchPanel from '../component/managementSearchPanel';
import { useManagementSession } from '../component/ManagementSession';
import { useIsMobile } from '../component/useIsMobile';
import {
    assignConsultationCallback,
    claimConsultation,
    confirmConsultationOrganization,
    downloadConsultationAttachment,
    getConsultationDetail,
    getConsultationList,
    getConsultationOverview,
    getConsultationReceivers,
    replyConsultation,
    resolveConsultation,
    revealConsultationCallback,
    saveConsultationCallbackResult,
    scheduleConsultationCallback,
    transferConsultation,
    type CallbackOutcome,
    type ConsultationAttachment,
    type ConsultationOverview,
    type ConsultationReceiver,
    type ConsultationRequest,
} from '../api/consultationRequests';
import { reportPageLoadError, reportPageLoadRecovered } from '../utils/pageLoadError';
import {
    callbackOutcomeLabels,
    callbackStatusLabels,
    mayOpenConsultation,
    canMutateConsultation,
    canRouteToOrganization,
    consultationCallbackInput,
    consultationCallbackResult,
    consultationContextRows,
    consultationCustomerName,
    consultationEventRows,
    consultationTimelineAttachments,
    consultationKindLabels,
    consultationMutation,
    consultationQueueParams,
    consultationQueues,
    consultationPublicTimeline,
    consultationSourceLabels,
    consultationStaffName,
    consultationStatusLabels,
    consultationAttachmentStatus,
    formatConsultationAttachmentSize,
    formatConsultationTime,
    newConsultationKey,
    authorizedCallbackPhone,
    queueCount,
    splitConsultationMessages,
} from './consultationRequestLogic';
import { ConsultationOrganization } from './consultationOrganization';
import './consultationRequests.scss';

const SearchIcon = FiSearch as unknown as React.ComponentType<any>;
const RefreshIcon = FiRefreshCw as unknown as React.ComponentType<any>;
const UserIcon = FiUser as unknown as React.ComponentType<any>;
const ClockIcon = FiClock as unknown as React.ComponentType<any>;
const MessageIcon = FiFileText as unknown as React.ComponentType<any>;
const AlertIcon = FiAlertCircle as unknown as React.ComponentType<any>;

const pageSize = 20;
const errorMessage = (error: unknown, fallback: string) =>
    (error as { message?: string } | null)?.message || fallback;

const emptyDraft = () => ({
    publicReply: '', internalNote: '', transferReason: '', resolutionNote: '',
    callbackNote: '', scheduleNote: '', publicNote: '',
});

interface ConsultationAttachmentPreview {
    url: string;
    name: string;
    attachmentId: string;
}

const ConsultationRequests: React.FC = () => {
    const isMobile = useIsMobile();
    const { user } = useManagementSession();
    const [overview, setOverview] = useState<ConsultationOverview | null>(null);
    const [items, setItems] = useState<ConsultationRequest[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [queue, setQueue] = useState('pending');
    const [source, setSource] = useState('all');
    const [searchInput, setSearchInput] = useState('');
    const [keyword, setKeyword] = useState('');
    const [loading, setLoading] = useState(true);
    const [loadError, setLoadError] = useState('');
    const [notice, setNotice] = useState('');
    const [refreshKey, setRefreshKey] = useState(0);
    const [detail, setDetail] = useState<ConsultationRequest | null>(null);
    const [detailLoading, setDetailLoading] = useState(false);
    const [detailError, setDetailError] = useState('');
    const [detailOpen, setDetailOpen] = useState(false);
    const [receivers, setReceivers] = useState<ConsultationReceiver[]>([]);
    const [receiversError, setReceiversError] = useState('');
    const [receiversLoading, setReceiversLoading] = useState(false);
    const [targetReceiver, setTargetReceiver] = useState('');
    const [callbackRecipient, setCallbackRecipient] = useState('');
    const [callbackDueAt, setCallbackDueAt] = useState('');
    const [callbackPhone, setCallbackPhone] = useState('');
    const [callbackOutcome, setCallbackOutcome] = useState<CallbackOutcome>('connected');
    const [draft, setDraft] = useState(emptyDraft);
    const [busyAction, setBusyAction] = useState('');
    const [attachmentPreview, setAttachmentPreview] = useState<ConsultationAttachmentPreview | null>(null);
    const [attachmentPreviewLoading, setAttachmentPreviewLoading] = useState(false);
    const [attachmentPreviewError, setAttachmentPreviewError] = useState('');
    const mounted = useRef(true);
    const listRequest = useRef(0);
    const detailSession = useRef(0);
    const detailRequest = useRef(0);
    const detailTarget = useRef<number | null>(null);
    const actionLock = useRef('');
    const actionKeys = useRef(new Map<string, string>());
    const attachmentPreviewRequest = useRef(0);
    const attachmentObjectUrl = useRef('');
    const listLatest = useRef<() => Promise<void>>(async () => {});
    const queueParams = consultationQueueParams(queue);
    const scope = `${page}|${queue}|${source}|${keyword}|${refreshKey}`;
    const scopeRef = useRef(scope);
    scopeRef.current = scope;

    useEffect(() => {
        mounted.current = true;
        return () => {
            mounted.current = false;
            listRequest.current += 1;
            detailSession.current += 1;
            detailRequest.current += 1;
            attachmentPreviewRequest.current += 1;
            if (attachmentObjectUrl.current) URL.revokeObjectURL(attachmentObjectUrl.current);
        };
    }, []);

    const loadList = async () => {
        if (!mounted.current) return;
        const request = ++listRequest.current;
        const requestScope = scope;
        const current = () => mounted.current && request === listRequest.current && requestScope === scopeRef.current;
        setLoading(true);
        setLoadError('');
        try {
            const [nextOverview, nextList] = await Promise.all([
                getConsultationOverview(),
                getConsultationList({
                    page, page_size: pageSize, keyword, source, ...queueParams,
                }),
            ]);
            if (!current()) return;
            if (!Array.isArray(nextList.list) || !Number.isFinite(nextList.total) || nextList.total < 0) {
                throw new Error('咨询列表返回格式异常');
            }
            const lastPage = Math.max(1, Math.ceil(nextList.total / pageSize));
            if (page > lastPage) {
                setPage(lastPage);
                return;
            }
            setOverview(nextOverview);
            setItems(nextList.list || []);
            setTotal(nextList.total);
            reportPageLoadRecovered('加载咨询接待失败');
        } catch (error) {
            if (!current()) return;
            setItems([]);
            setOverview(null);
            setLoadError('咨询接待数据未能加载，请重试。');
            reportPageLoadError(error, '加载咨询接待失败');
        } finally {
            if (current()) setLoading(false);
        }
    };
    listLatest.current = loadList;

    useEffect(() => { void loadList(); }, [page, queue, source, keyword, refreshKey]);

    const changeFilter = (change: () => void) => {
        listRequest.current += 1;
        setItems([]);
        setLoading(true);
        setPage(1);
        change();
        setRefreshKey(value => value + 1);
    };

    const resetFilters = () => changeFilter(() => {
        setQueue('pending');
        setSource('all');
        setSearchInput('');
        setKeyword('');
    });

    const readDetail = async (id: number, session: number) => {
        if (!mounted.current || session !== detailSession.current || detailTarget.current !== id) return;
        const request = ++detailRequest.current;
        const current = () => mounted.current && session === detailSession.current
            && detailTarget.current === id && request === detailRequest.current;
        setDetailLoading(true);
        setDetailError('');
        setCallbackPhone('');
        try {
            const fresh = await getConsultationDetail(id);
            if (!current()) return;
            if (fresh.id !== id) throw new Error('返回的咨询与请求对象不一致');
            setDetail(fresh);
            setDetailError('');
            return fresh;
        } catch (error) {
            if (current()) setDetailError(`${errorMessage(error, '咨询详情暂不可用')}。已保存的操作不会撤回，请重新读取。`);
        } finally {
            if (current()) setDetailLoading(false);
        }
    };

    const loadReceivers = async () => {
        if (!mounted.current) return;
        setReceiversLoading(true);
        setReceiversError('');
        try {
            const next = await getConsultationReceivers();
            if (!mounted.current) return;
            setReceivers(next);
            setTargetReceiver(current => next.some(item => String(item.id) === current) ? current : '');
            setCallbackRecipient(current => next.some(item => String(item.id) === current) ? current : '');
        } catch (error) {
            if (mounted.current) setReceiversError(errorMessage(error, '接手人与回电接收人列表暂不可用'));
        } finally {
            if (mounted.current) setReceiversLoading(false);
        }
    };

    const openDetail = async (item: ConsultationRequest) => {
        if (!mounted.current || actionLock.current) return;
        if (!mayOpenConsultation(item, user?.id)) {
            setNotice(`咨询 ${item.consultation_no} 已由其他工作人员接手，请从队列查看本人负责的咨询。`);
            return;
        }
        closeAttachmentPreview();
        const session = ++detailSession.current;
        detailTarget.current = item.id;
        setDetail(item);
        setDraft(emptyDraft());
        setDetailOpen(true);
        setNotice('');
        await Promise.all([readDetail(item.id, session), loadReceivers()]);
    };

    const closeDetail = () => {
        if (actionLock.current) return;
        const hasDraft = Object.values(draft).some(Boolean) || targetReceiver || callbackDueAt;
        if (hasDraft && !window.confirm('还有未提交的接待内容，确定关闭吗？')) return;
        closeAttachmentPreview();
        detailSession.current += 1;
        detailRequest.current += 1;
        detailTarget.current = null;
        setDetailOpen(false);
        setDetail(null);
        setDetailError('');
        setCallbackPhone('');
        actionKeys.current.clear();
    };

    const closeAttachmentPreview = () => {
        attachmentPreviewRequest.current += 1;
        if (attachmentObjectUrl.current) {
            URL.revokeObjectURL(attachmentObjectUrl.current);
            attachmentObjectUrl.current = '';
        }
        setAttachmentPreview(null);
        setAttachmentPreviewLoading(false);
        setAttachmentPreviewError('');
    };

    const previewAttachment = async (attachment: ConsultationAttachment) => {
        if (!detail || !mounted.current || attachment.status !== 'bound') return;
        const request = ++attachmentPreviewRequest.current;
        const session = detailSession.current;
        const item = detail;
        if (attachmentObjectUrl.current) {
            URL.revokeObjectURL(attachmentObjectUrl.current);
            attachmentObjectUrl.current = '';
        }
        setAttachmentPreview(null);
        setAttachmentPreviewError('');
        setAttachmentPreviewLoading(true);
        const current = () => mounted.current && session === detailSession.current
            && detailTarget.current === item.id && request === attachmentPreviewRequest.current;
        try {
            const blob = await downloadConsultationAttachment(item.id, attachment, 'original');
            if (!current()) return;
            const url = URL.createObjectURL(blob);
            attachmentObjectUrl.current = url;
            setAttachmentPreview({ url, name: attachment.name, attachmentId: attachment.attachment_id });
        } catch (error) {
            if (current()) setAttachmentPreviewError(`${errorMessage(error, '原图暂不可用')}。请刷新详情确认附件状态后重试。`);
        } finally {
            if (current()) setAttachmentPreviewLoading(false);
        }
    };

    const actionKey = (action: string, version: number) => {
        const key = `${action}|${version}`;
        if (!actionKeys.current.has(key)) actionKeys.current.set(key, newConsultationKey(action));
        return actionKeys.current.get(key)!;
    };

    const mutate = async (action: string, run: (key: string, item: ConsultationRequest) => Promise<ConsultationRequest>,
        successMessage: string, clearField?: keyof ReturnType<typeof emptyDraft>, alsoClearField?: keyof ReturnType<typeof emptyDraft>) => {
        if (!mounted.current || !detail || actionLock.current || detailTarget.current !== detail.id
            || detailLoading || detailError || !canMutateConsultation(detail)) return;
        const session = detailSession.current;
        const item = detail;
        actionLock.current = action;
        setBusyAction(action);
        setNotice('');
        const submittedDraft = clearField ? draft[clearField] : '';
        const alsoSubmittedDraft = alsoClearField ? draft[alsoClearField] : '';
        try {
            const key = actionKey(action, item.version);
            const saved = await run(key, item);
            if (!mounted.current || session !== detailSession.current || detailTarget.current !== item.id) return;
            if (saved.id !== item.id) throw new Error('返回的咨询与操作对象不一致，请重新读取');
            actionKeys.current.delete(`${action}|${item.version}`);
            setDetail(saved);
            setNotice(`咨询 ${item.consultation_no}：${successMessage}`);
            if (clearField && draft[clearField] === submittedDraft) {
                setDraft(current => ({ ...current, [clearField]: '' }));
            }
            if (alsoClearField && draft[alsoClearField] === alsoSubmittedDraft) {
                setDraft(current => ({ ...current, [alsoClearField]: '' }));
            }
            if (action === 'transfer') setTargetReceiver('');
            if (action === 'transfer' || action === 'callback_result') setCallbackPhone('');
            if (action === 'callback') {
                setCallbackRecipient('');
                setCallbackDueAt('');
            }
            await readDetail(item.id, session);
            await listLatest.current();
        } catch (error) {
            if (!mounted.current || session !== detailSession.current) return;
            const message = errorMessage(error, '操作结果暂未确认');
            setNotice(`${message}。原输入已保留，请先刷新详情核对最新状态，再用同一内容重试。`);
            if ((error as { status?: number })?.status === 409) void readDetail(item.id, session);
        } finally {
            actionLock.current = '';
            if (mounted.current) setBusyAction('');
        }
    };

    const split = splitConsultationMessages(detail?.messages);
    const publicTimeline = detail ? consultationPublicTimeline(detail) : [];
    const visibilityMissing = (detail?.messages || []).some(message => message.visibility !== 'public' && message.visibility !== 'internal');
    const active = canMutateConsultation(detail || { status: 'cancelled' });
    const needsClaim = active && (detail?.status === 'pending' || detail?.status === 'manual_review' || !detail?.owner_id);
    const canServe = active && !!detail?.owner_id && detail.owner_id === user?.id;
    const returned = detail?.events?.slice().reverse().find(event => event.action === 'return_platform');
    const disabled = !!busyAction || detailLoading || !!detailError;
    const requiresFirstResponse = detail?.status === 'accepted' || !detail?.first_response_at;
    const callbackScheduled = !!detail?.callback_due_at && ['scheduled', 'in_progress'].includes(detail.callback_status || '');
    const hasCallbackTask = !!detail?.callback_due_at;
    const canCompleteCallback = !!detail && !!user?.id && user.id === detail.callback_recipient_id && !detail.callback_needs_seat;
    const scheduleRecipient = canServe ? callbackRecipient : canCompleteCallback ? String(user?.id) : '';
    const service = overview?.service;
    const firstResponseSeconds = service?.avg_first_response_seconds;
    const firstResponseLabel = typeof firstResponseSeconds !== 'number' || !Number.isFinite(firstResponseSeconds)
        ? '—'
        : firstResponseSeconds < 60
            ? `${Math.round(firstResponseSeconds)} 秒`
            : `${Math.floor(firstResponseSeconds / 60)} 分 ${Math.round(firstResponseSeconds % 60)} 秒`;

    const updateDraft = (field: keyof ReturnType<typeof emptyDraft>, value: string) =>
        setDraft(current => ({ ...current, [field]: value }));

    useEffect(() => {
        if (!callbackPhone || !detail?.callback_due_at) return;
        const clear = () => setCallbackPhone('');
        const id = detail.id;
        let stopped = false;
        const until = Date.parse(detail.callback_due_at) + 30 * 60 * 1000;
        const timeout = setTimeout(clear, Math.max(0, Math.min(15000, until - Date.now())));
        // Poll only while a revealed value is on screen. A failed recheck
        // closes the display instead of retaining an unverifiable number.
        let reading = false;
        const poll = setInterval(async () => {
            if (reading) return;
            reading = true;
            try {
                const current = await getConsultationDetail(id);
                if (!stopped && (current.id !== id || current.version !== detail.version ||
                    current.contact_revoked_at || current.callback_needs_seat ||
                    current.callback_recipient_id !== user?.id || current.callback_status !== 'in_progress')) clear();
            } catch { if (!stopped) clear(); }
            finally { reading = false; }
        }, 3000);
        document.addEventListener('visibilitychange', clear);
        window.addEventListener('blur', clear);
        return () => {
            stopped = true;
            clearInterval(poll);
            clearTimeout(timeout);
            document.removeEventListener('visibilitychange', clear);
            window.removeEventListener('blur', clear);
        };
    }, [callbackPhone, detail, user?.id]);

    const revealCallback = async () => {
        if (!detail || actionLock.current || !canCompleteCallback || !active
            || !['scheduled', 'in_progress'].includes(detail.callback_status || '') || !detail.callback_due_at) return;
        const session = detailSession.current;
        actionLock.current = 'callback_reveal';
        setBusyAction('callback_reveal');
        setCallbackPhone('');
        setNotice('');
        try {
            const dueVersion = new Date(detail.callback_due_at).getTime();
            const result = await revealConsultationCallback(detail.id, actionKey('callback_reveal', dueVersion));
            if (!mounted.current || session !== detailSession.current || detailTarget.current !== detail.id) return;
            const fresh = await readDetail(detail.id, session);
            if (!mounted.current || session !== detailSession.current || detailTarget.current !== detail.id || document.hidden) return;
            const phone = authorizedCallbackPhone(fresh, result, user?.id, Date.now());
            if (!phone) throw new Error('本次回电授权已失效，请刷新');
            setCallbackPhone(phone);
            setNotice(`咨询 ${detail.consultation_no}：号码最多显示 15 秒，离开窗口后隐藏，不会自动拨号。`);
            await listLatest.current();
        } catch (error) {
            if (mounted.current && session === detailSession.current) {
                setNotice(`${errorMessage(error, '取号结果暂未确认')}。请核对预约时段和接收人。`);
            }
        } finally {
            actionLock.current = '';
            if (mounted.current) setBusyAction('');
        }
    };

    return (
        <div className="consultation-page">
            <ManagementSearchPanel
                title="统一咨询接待"
                description="设计咨询、售后支持与预约回电都回到同一张咨询主单。首答只认首条成功公开回复。"
                actions={(
                    <>
                        <button type="button" className="btn-secondary" onClick={resetFilters}>重置筛选</button>
                        <button type="button" className="btn-secondary" onClick={() => void loadList()} disabled={loading}>
                            <RefreshIcon />{loading ? '刷新中…' : '刷新'}
                        </button>
                    </>
                )}
                controls={(
                    <>
                        <div className="management-search-searchbox">
                            <SearchIcon className="management-search-searchicon" />
                            <input
                                className="management-search-input"
                                value={searchInput}
                                placeholder="搜索咨询编号、原问题、昵称或人工登录名"
                                onChange={event => setSearchInput(event.target.value)}
                                onKeyDown={event => {
                                    if (event.key === 'Enter') changeFilter(() => setKeyword(searchInput.trim()));
                                }}
                            />
                        </div>
                        <select className="management-search-select" aria-label="来源" value={source}
                            onChange={event => changeFilter(() => setSource(event.target.value))}>
                            <option value="all">全部来源</option>
                            {Object.entries(consultationSourceLabels).map(([value, label]) =>
                                <option key={value} value={value}>{label}</option>)}
                        </select>
                    </>
                )}
                summary={loading ? '正在读取最新咨询…' : `当前条件共 ${total} 张咨询。接单、公开回复、转交和解决都会保留操作依据。`}
            />

            {overview && (
                <section className="consultation-metrics" aria-label="咨询概览">
                    {[
                        ['待分配', overview.pending, 'pending'],
                        ['待首答', overview.accepted, 'accepted'],
                        ['处理中', overview.processing, 'processing'],
                        ['待客户补充', overview.awaiting_customer, 'awaiting_customer'],
                        ['回电任务', queueCount(overview, 'callback'), 'callback'],
                        ['超过 48 小时', overview.overdue, 'overdue'],
                    ].map(([label, count, key]) => (
                        <button key={String(key)} type="button" className={`consultation-metric${queue === key ? ' is-active' : ''}`}
                            onClick={() => changeFilter(() => setQueue(String(key)))}>
                            <span>{label}</span><strong>{String(count)}</strong>
                        </button>
                    ))}
                </section>
            )}

            {service && (
                <section className="consultation-service-metrics" aria-label="服务效果">
                    <div><span>明确咨询</span><strong>{service.submitted}</strong></div>
                    <div><span>接单次数</span><strong>{service.accepted}</strong></div>
                    <div><span>公开回复</span><strong>{service.public_replied}</strong></div>
                    <div><span>平均首答</span><strong>{firstResponseLabel}</strong></div>
                    <div><span>回电完成 / 到期</span><strong>{service.callback_completed} / {service.callback_due}</strong></div>
                    <div><span>CRM 回执</span><strong>{service.crm_received}</strong></div>
                    {(service.source_distribution || []).length > 0 && (
                        <div className="consultation-source-distribution">
                            {(service.source_distribution || []).map(item => (
                                <span key={item.source}>{consultationSourceLabels[item.source] || item.source} {item.total}</span>
                            ))}
                        </div>
                    )}
                </section>
            )}

            <nav className="consultation-queues" aria-label="咨询队列">
                {consultationQueues.map(item => (
                    <button key={item.key} type="button" className={queue === item.key ? 'is-active' : ''}
                        aria-current={queue === item.key ? 'true' : undefined} title={item.hint}
                        onClick={() => changeFilter(() => setQueue(item.key))}>
                        {item.label}
                        {overview && item.key !== 'support' ? <span>{queueCount(overview, item.key)}</span> : null}
                    </button>
                ))}
            </nav>

            {notice && <div className={`consultation-notice${busyAction ? ' is-loading' : ''}`} role="status">
                <AlertIcon /><span>{notice}</span>
            </div>}

            <section className="consultation-list-panel" aria-label="咨询列表">
                {loading ? <div className="consultation-empty" role="status">正在加载咨询…</div> : loadError ? (
                    <div className="consultation-empty" role="alert">{loadError}<button type="button" className="btn-inline" onClick={() => void loadList()}>重试加载</button></div>
                ) : items.length === 0 ? <div className="consultation-empty">当前队列暂无咨询</div> : isMobile ? (
                    <div className="consultation-card-list">
                        {items.map(item => <ConsultationCard key={item.id} item={item}
                            disabled={!mayOpenConsultation(item, user?.id)} onOpen={() => void openDetail(item)} />)}
                    </div>
                ) : (
                    <div className="consultation-table-wrap">
                        <table className="consultation-table">
                            <thead><tr><th>咨询 / 原问题</th><th>客户</th><th>类型 / 来源</th><th>状态</th><th>负责人</th><th>首答 / 提交时间</th><th>操作</th></tr></thead>
                            <tbody>{items.map(item => (
                                <tr key={item.id}>
                                    <td><strong>{item.consultation_no}</strong><span className="consultation-question">{item.question}</span></td>
                                    <td>{consultationCustomerName(item)}<small>用户 #{item.user_id}</small></td>
                                    <td>{consultationKindLabels[item.kind] || item.kind}<small>{consultationSourceLabels[item.source] || item.source}</small></td>
                                    <td><StatusBadge item={item} /></td>
                                    <td>{consultationStaffName(item.owner_name)}</td>
                                    <td>{item.first_response_at ? formatConsultationTime(item.first_response_at) : '尚未首答'}<small>{formatConsultationTime(item.created_at)}</small></td>
                                    <td><button type="button" className="btn-inline" disabled={!mayOpenConsultation(item, user?.id)}
                                        onClick={() => void openDetail(item)}>{!mayOpenConsultation(item, user?.id) ? '他人接待中' : '接待详情'}</button></td>
                                </tr>
                            ))}</tbody>
                        </table>
                    </div>
                )}
                <div className="consultation-pagination">
                    <span>第 {page} / {Math.max(1, Math.ceil(total / pageSize))} 页</span>
                    <button type="button" className="btn-secondary" disabled={loading || page <= 1} onClick={() => setPage(value => value - 1)}>上一页</button>
                    <button type="button" className="btn-secondary" disabled={loading || page * pageSize >= total} onClick={() => setPage(value => value + 1)}>下一页</button>
                </div>
            </section>

            {detailOpen && (
                <div className="consultation-modal-overlay" onMouseDown={event => {
                    if (event.target === event.currentTarget) closeDetail();
                }}>
                    <section className="consultation-modal" role="dialog" aria-modal="true" aria-labelledby="consultation-detail-title">
                        <header className="consultation-modal-header">
                            <div><h2 id="consultation-detail-title">咨询接待详情</h2><span>{detail?.consultation_no} · 版本 {detail?.version}</span></div>
                            <button type="button" className="consultation-modal-close" aria-label="关闭咨询详情" onClick={closeDetail} disabled={!!busyAction}>关闭</button>
                        </header>
                        <div className="consultation-modal-body">
                            {detailLoading && <div className="consultation-loading" role="status">正在读取最新咨询…</div>}
                            {detailError && <div className="consultation-error" role="alert">
                                {detailError}<button type="button" className="btn-inline" onClick={() => detail && void readDetail(detail.id, detailSession.current)}>重新读取详情</button>
                            </div>}
                            {detail && (
                                <>
                                    <div className="consultation-detail-summary">
                                        <div><span>当前状态</span><strong><StatusBadge item={detail} /></strong></div>
                                        <div><span>咨询类型</span><strong>{consultationKindLabels[detail.kind] || detail.kind}</strong></div>
                                        <div><span>原单接待</span><strong>{consultationStaffName(detail.owner_name)}</strong></div>
                                        <div><span>责任类型</span><strong>{detail.owner_id ? (detail.platform_owner || detail.assigned_by ? '平台接待' : '专业处理') : '待平台接单'}</strong></div>
                                        <div><span>联系偏好</span><strong>{detail.contact_method === 'online' ? '仅在线' : detail.contact_method === 'account_phone' ? '账号绑定号码回电' : '本次填写号码回电'}</strong></div>
                                        <div><span>提交时间</span><strong>{formatConsultationTime(detail.created_at)}</strong></div>
                                        <div><span>首条公开回复</span><strong>{formatConsultationTime(detail.first_response_at)}</strong></div>
                                        <div><span>客户最近阅读</span><strong>{formatConsultationTime(detail.last_customer_read_at)}</strong></div>
                                        <div><span>解决时间</span><strong>{formatConsultationTime(detail.resolved_at)}</strong></div>
                                    </div>
                                    {returned && <p className="consultation-hint">设计师交回平台 · {formatConsultationTime(returned.created_at)} · {returned.note}</p>}
                                    {detail.routing_state === 'manual_review' && <div className="consultation-warning" role="alert">
                                        路由依据存在冲突，请先核对来源，不能自动归入机构。
                                    </div>}
                                    {notice && <p className="consultation-hint" role="status">{notice}</p>}
                                    {detail.organization_id ? <p className="consultation-hint">受理机构 #{detail.organization_id}
                                        {detail.organization_group_id && ` · 组标识 ${detail.organization_group_id}`}，客户负责人请以客户档案为准。</p> : null}
                                    {canRouteToOrganization(detail, user) && <ConsultationOrganization
                                        key={`${user?.id}:${detail.id}:${detail.version}`} number={detail.consultation_no} disabled={disabled}
                                        onConfirm={input => void mutate('organization',
                                            (key, item) => confirmConsultationOrganization(item.id, consultationMutation(item, key, { ...input })),
                                            '已确认受理机构，待同步后由机构负责人分配。咨询接待人保持不变。')} />}
                                    {needsClaim && <div className="consultation-action-bar">
                                        <button type="button" className="btn-primary" disabled={disabled} onClick={() => void mutate('claim',
                                            (key, item) => claimConsultation(item.id, consultationMutation(item, key)), '已接单，公开回复后才计算首答。')}>
                                            {busyAction === 'claim' ? '正在接单…' : '接单并开始接待'}
                                        </button>
                                    </div>}

                                    <section className="consultation-section">
                                        <h3><MessageIcon />客户原话与来源版本</h3>
                                        <blockquote>{detail.question}</blockquote>
                                        <div className="consultation-source-version">来源 {consultationSourceLabels[detail.source] || detail.source} · 素材版本 V{detail.source_version}</div>
                                        <dl className="consultation-context">
                                            {consultationContextRows(detail.context).map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
                                        </dl>
                                    </section>

                                    <section className="consultation-section">
                                        <h3><ClockIcon />客户可见时间线</h3>
                                        {visibilityMissing && <p className="consultation-warning">部分消息未返回可见性标记，已暂按内部记录处理。请更新接口后再公开，避免泄露内部备注。</p>}
                                        <ol className="consultation-timeline">
                                            {publicTimeline.map(entry => <li key={entry.key}>
                                                <span>{entry.label}</span>
                                                {entry.body && <p>{entry.body}</p>}
                                                {entry.attachments && entry.attachments.length > 0 && <ConsultationAttachmentGrid
                                                    requestId={detail.id} attachments={entry.attachments}
                                                    onOpen={attachment => void previewAttachment(attachment)} />}
                                                <time>{formatConsultationTime(entry.at)}</time>
                                                {entry.readAt && <small>客户已读 {formatConsultationTime(entry.readAt)}</small>}
                                            </li>)}
                                        </ol>
                                    </section>

                                    <section className="consultation-section consultation-event-history">
                                        <h3><ClockIcon />内部操作与回电审计</h3>
                                        <p>按服务端实际发生顺序展示。内部记录、取号和回电结果与客户可见时间线分开保存。</p>
                                        <ol className="consultation-timeline">
                                            {consultationEventRows(detail.events).map(event => <li key={event.id}>
                                                <span>{event.actor} · {event.label}</span>
                                                {event.note && <p>{event.note}</p>}
                                                <time>{formatConsultationTime(event.created_at)}</time>
                                            </li>)}
                                            {consultationEventRows(detail.events).length === 0 && <li><span>暂无操作事件</span></li>}
                                        </ol>
                                    </section>

                                    <section className="consultation-section consultation-public-compose">
                                        <h3>公开回复</h3>
                                        <p>回复会发送到客户“我的咨询”，首条成功公开回复才记为首答。</p>
                                        <textarea aria-label="公开回复内容" maxLength={4000} value={draft.publicReply}
                                            placeholder={requiresFirstResponse ? '针对原问题给出首条公开回复…' : '继续回复客户…'}
                                            onChange={event => updateDraft('publicReply', event.target.value)} disabled={disabled || !canServe} />
                                        <button type="button" className="btn-primary" disabled={disabled || !canServe || !draft.publicReply.trim()}
                                            onClick={() => void mutate('public_reply', (key, item) => replyConsultation(item.id,
                                                consultationMutation(item, key, { body: draft.publicReply, visibility: 'public' })),
                                            '公开回复已发送。', 'publicReply')}>
                                            {busyAction === 'public_reply' ? '正在发送…' : '发送公开回复'}
                                        </button>
                                    </section>

                                    <section className="consultation-section consultation-internal">
                                        <h3>内部记录</h3>
                                        <p>仅管理端可见，不计首答，不改变客户是否已解决。</p>
                                        <textarea aria-label="内部记录内容" maxLength={4000} value={draft.internalNote}
                                            placeholder="核对过程、责任说明或待办，客户不可见…"
                                            onChange={event => updateDraft('internalNote', event.target.value)} disabled={disabled || !canServe} />
                                        <button type="button" className="btn-secondary" disabled={disabled || !canServe || !draft.internalNote.trim()}
                                            onClick={() => void mutate('internal_note', (key, item) => replyConsultation(item.id,
                                                consultationMutation(item, key, { body: draft.internalNote, visibility: 'internal' })),
                                            '内部记录已保存，未计首答。', 'internalNote')}>
                                            {busyAction === 'internal_note' ? '正在保存…' : '保存内部记录'}
                                        </button>
                                        {split.internal.length > 0 && <ul className="consultation-internal-list">
                                            {split.internal.map(message => <li key={message.id}>
                                                <span>{consultationStaffName(message.sender_name)} · 内部记录</span>
                                                <p>{message.body}</p>
                                                {consultationTimelineAttachments(message).length > 0 && <ConsultationAttachmentGrid
                                                    requestId={detail.id} attachments={consultationTimelineAttachments(message)}
                                                    onOpen={attachment => void previewAttachment(attachment)} />}
                                                <time>{formatConsultationTime(message.created_at)}</time>
                                            </li>)}
                                        </ul>}
                                    </section>

                                    <section className="consultation-section">
                                        <h3>回电安排与结果</h3>
                                        <p>这里只登记站内回电任务，不会自动拨号，也不展示完整电话号码。客户撤回后不得继续联系。</p>
                                        <dl className="consultation-callback-status">
                                          <div><dt>任务状态</dt><dd>{callbackStatusLabels[detail.callback_status || 'none'] || '未安排'}</dd></div>
                                          <div><dt>计划时间</dt><dd>{formatConsultationTime(detail.callback_due_at)}</dd></div>
                                          <div><dt>接收人</dt><dd>{detail.callback_recipient_name?.trim() || '未指定'}</dd></div>
                                          <div><dt>回电结果</dt><dd>{detail.callback_result ? callbackOutcomeLabels[detail.callback_result] || detail.callback_result : '暂无'}</dd></div>
                                          <div><dt>结果说明</dt><dd>{detail.callback_result_note || '暂无'}</dd></div>
                                          <div><dt>完成时间</dt><dd>{formatConsultationTime(detail.callback_completed_at)}</dd></div>
                                        </dl>
                                        {hasCallbackTask && !canCompleteCallback && <p className="consultation-hint">只有指定回电接收人可以取号和登记结果。</p>}
                                        {hasCallbackTask && canCompleteCallback && ['scheduled', 'in_progress'].includes(detail.callback_status || '') && (
                                            <div className="consultation-reveal">
                                                <button type="button" className="btn-secondary" disabled={disabled} onClick={() => void revealCallback()}>
                                                    {busyAction === 'callback_reveal' ? '正在取号…' : '在预约时段内取号'}
                                                </button>
                                                {callbackPhone && <div><span>本次授权号码</span><strong>{callbackPhone}</strong></div>}
                                            </div>
                                        )}
                                        {detail.contact_method === 'online' && <p className="consultation-hint">客户当前仅授权在线联系，不能新建回电任务。</p>}
                                        {active && detail.callback_needs_seat && <div className="consultation-form-grid">
                                            <label>回电待补派<select value={callbackRecipient} onChange={event => setCallbackRecipient(event.target.value)} disabled={disabled || receiversLoading}>
                                                <option value="">请选择有效坐席</option>
                                                {receivers.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                                            </select></label>
                                            <button type="button" className="btn-secondary" disabled={disabled || !callbackRecipient || !!receiversError}
                                                onClick={() => void mutate('callback_assign', (key, item) => assignConsultationCallback(item.id,
                                                    consultationMutation(item, key, {recipient_id: Number(callbackRecipient)})), '回电已补派，原预约时间和接待人不变。')}>按原预约补派</button>
                                        </div>}
                                        {active && !detail.callback_needs_seat && (canServe || canCompleteCallback) && (callbackScheduled || detail.callback_status === 'no_answer') && detail.contact_method !== 'online' && <div className="consultation-form-grid">
                                            <label>回电接收人<select value={scheduleRecipient} onChange={event => setCallbackRecipient(event.target.value)} disabled={disabled || receiversLoading || !canServe}>
                                                <option value="">{receiversLoading ? '正在读取…' : '请选择'}</option>
                                                {receivers.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                                            </select></label>
                                            <label>计划回电时间<input type="datetime-local" value={callbackDueAt}
                                                onChange={event => setCallbackDueAt(event.target.value)} disabled={disabled} /></label>
                                            <label>改约依据<input value={draft.scheduleNote} maxLength={500}
                                                onChange={event => updateDraft('scheduleNote', event.target.value)} disabled={disabled} /></label>
                                            <button type="button" className="btn-secondary" disabled={disabled || !scheduleRecipient || !callbackDueAt || !draft.scheduleNote.trim() || !!receiversError}
                                                onClick={() => {
                                                    if (!detail) return;
                                                    try {
                                                        const input = consultationCallbackInput(detail, actionKey('callback', detail.version), {
                                                            due_at: new Date(callbackDueAt).toISOString(), recipient_id: Number(scheduleRecipient), note: draft.scheduleNote,
                                                        });
                                                        void mutate('callback', () => scheduleConsultationCallback(detail.id, input), '回电任务已安排。', 'scheduleNote');
                                                    } catch (error) { setNotice(errorMessage(error, '回电安排无效')); }
                                                }}>{busyAction === 'callback' ? '正在安排…' : callbackScheduled ? '修改回电安排' : '安排回电'}</button>
                                        </div>}
                                        {receiversError && <p className="consultation-error" role="alert">{receiversError}</p>}
                                        {active && callbackScheduled && canCompleteCallback && <div className="consultation-form-grid consultation-callback-result">
                                            <label>真实回电结果<select value={callbackOutcome} onChange={event => setCallbackOutcome(event.target.value as CallbackOutcome)} disabled={disabled}>
                                                {Object.entries(callbackOutcomeLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                                            </select></label>
                                            <label>结果说明<input value={draft.callbackNote} maxLength={1000} onChange={event => updateDraft('callbackNote', event.target.value)} disabled={disabled} /></label>
                                            {canServe && <label>客户可见结果（可选）<textarea maxLength={2000} value={draft.publicNote}
                                                onChange={event => updateDraft('publicNote', event.target.value)} disabled={disabled} /></label>}
                                            <button type="button" className="btn-secondary" disabled={disabled || !draft.callbackNote.trim()}
                                                onClick={() => {
                                                    if (!detail) return;
                                                    try {
                                                        const input = consultationCallbackResult(detail, actionKey('callback_result', detail.version), {
                                                            outcome: callbackOutcome, note: draft.callbackNote, public_note: canServe ? draft.publicNote : undefined,
                                                        });
                                                        void mutate('callback_result', () => saveConsultationCallbackResult(detail.id, input),
                                                            '回电结果已登记。', 'callbackNote', 'publicNote');
                                                    } catch (error) { setNotice(errorMessage(error, '回电结果无效')); }
                                                }}>{busyAction === 'callback_result' ? '正在保存…' : '登记回电结果'}</button>
                                        </div>}
                                    </section>

                                    {canServe && <section className="consultation-section">
                                        <h3>转交接待</h3>
                                        <div className="consultation-form-grid">
                                            <label>接手人<select value={targetReceiver} onChange={event => setTargetReceiver(event.target.value)} disabled={disabled || receiversLoading}>
                                                <option value="">{receiversLoading ? '正在读取…' : '请选择接手人'}</option>
                                                {receivers.filter(item => item.id !== detail.owner_id).map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
                                            </select></label>
                                            <label>转交原因<input value={draft.transferReason} maxLength={500} onChange={event => updateDraft('transferReason', event.target.value)} disabled={disabled} /></label>
                                            <button type="button" className="btn-secondary" disabled={disabled || !targetReceiver || !draft.transferReason.trim()}
                                                onClick={() => void mutate('transfer', (key, item) => transferConsultation(item.id, {
                                                    ...consultationMutation(item, key), target_user_id: Number(targetReceiver), reason: draft.transferReason,
                                                }), '咨询已转交，双方操作依据已保留。', 'transferReason')}>
                                                {busyAction === 'transfer' ? '正在转交…' : '确认转交'}
                                            </button>
                                        </div>
                                    </section>}

                                    {canServe && <section className="consultation-section consultation-resolve">
                                        <h3>提交处理结果</h3>
                                        <p>处理结果对客户可见。提交后请等待客户确认，客户重新打开时回到同一张咨询。</p>
                                        {callbackScheduled && <p className="consultation-warning">请先由指定坐席登记回电处置结果。</p>}
                                        <textarea aria-label="客户可见的处理结果" maxLength={2000} value={draft.resolutionNote}
                                            placeholder="说明已完成的处理和客户下一步…"
                                            onChange={event => updateDraft('resolutionNote', event.target.value)} disabled={disabled} />
                                        <button type="button" className="btn-primary" disabled={disabled || callbackScheduled || !draft.resolutionNote.trim()}
                                            onClick={() => void mutate('resolve', (key, item) => resolveConsultation(item.id,
                                                consultationMutation(item, key, { note: draft.resolutionNote })), '处理结果已提交，等待客户确认。', 'resolutionNote')}>
                                            {busyAction === 'resolve' ? '正在提交…' : '提交处理结果'}
                                        </button>
                                    </section>}
                                </>
                            )}
                        </div>
                    </section>
                </div>
            )}

            {(attachmentPreviewLoading || attachmentPreview || attachmentPreviewError) && (
                <div className="consultation-attachment-preview-overlay" onMouseDown={event => {
                    if (event.target === event.currentTarget) closeAttachmentPreview();
                }}>
                    <section className="consultation-attachment-preview" role="dialog" aria-modal="true" aria-label="咨询附件原图">
                        <header>
                            <div>
                                <strong>{attachmentPreview?.name || '咨询附件原图'}</strong>
                                <span>通过当前管理账号授权读取，仅用于本次接待。</span>
                            </div>
                            <button type="button" className="consultation-modal-close" onClick={closeAttachmentPreview}>关闭</button>
                        </header>
                        {attachmentPreviewLoading && <div className="consultation-attachment-preview-state" role="status">正在读取原图…</div>}
                        {attachmentPreviewError && <div className="consultation-attachment-preview-state is-error" role="alert">{attachmentPreviewError}</div>}
                        {attachmentPreview && <>
                            <img src={attachmentPreview.url} alt={attachmentPreview.name} />
                            <footer>
                                <a className="btn-primary" href={attachmentPreview.url} download={attachmentPreview.name}>下载原图</a>
                                <button type="button" className="btn-secondary" onClick={closeAttachmentPreview}>返回咨询详情</button>
                            </footer>
                        </>}
                    </section>
                </div>
            )}
        </div>
    );
};

const ConsultationAttachmentGrid: React.FC<{
    requestId: number;
    attachments: ConsultationAttachment[];
    onOpen: (attachment: ConsultationAttachment) => void;
}> = ({ requestId, attachments, onOpen }) => <div className="consultation-attachment-grid">
    {attachments.map(attachment => <ConsultationAttachmentCard
        key={attachment.attachment_id} requestId={requestId} attachment={attachment} onOpen={onOpen} />)}
</div>;

const ConsultationAttachmentCard: React.FC<{
    requestId: number;
    attachment: ConsultationAttachment;
    onOpen: (attachment: ConsultationAttachment) => void;
}> = ({ requestId, attachment, onOpen }) => {
    const [thumbnail, setThumbnail] = useState('');
    const [thumbnailError, setThumbnailError] = useState('');
    useEffect(() => {
        let active = true;
        let objectUrl = '';
        setThumbnail('');
        setThumbnailError('');
        const load = async () => {
            try {
                const blob = await downloadConsultationAttachment(requestId, attachment, 'thumbnail');
                if (!active) return;
                objectUrl = URL.createObjectURL(blob);
                setThumbnail(objectUrl);
            } catch (error) {
                if (active) setThumbnailError(`${(error as { message?: string } | null)?.message || '缩略图暂不可用'}，可点击重试原图。`);
            }
        };
        if (attachment.status === 'bound') void load();
        return () => {
            active = false;
            if (objectUrl) URL.revokeObjectURL(objectUrl);
        };
    }, [requestId, attachment.attachment_id, attachment.mime_type, attachment.status]);
    return <button type="button" className="consultation-attachment-card"
        onClick={() => onOpen(attachment)} disabled={attachment.status !== 'bound'}
        aria-label={`查看咨询附件原图：${attachment.name}`} title={attachment.name}>
        <span className="consultation-attachment-thumb">
            {thumbnail ? <img src={thumbnail} alt={attachment.name} onError={() => {
                URL.revokeObjectURL(thumbnail);
                setThumbnail('');
                setThumbnailError('缩略图无法显示，可重试原图。');
            }} /> : <MessageIcon />}
        </span>
        <span className="consultation-attachment-meta">
            <strong>{attachment.name}</strong>
            <small>{formatConsultationAttachmentSize(attachment.file_size)} · {attachment.width} × {attachment.height}</small>
            <small>{consultationAttachmentStatus(attachment.status)}</small>
            {thumbnailError && <small className="is-error" role="alert">{thumbnailError}</small>}
        </span>
    </button>;
};

const StatusBadge: React.FC<{ item: ConsultationRequest }> = ({ item }) => (
    <span className={`consultation-status is-${item.status}`}>
        {item.status === 'resolved' ? (item.resolution_confirmed_at ? '客户已确认解决' : '结果待确认') : consultationStatusLabels[item.status] || '待人工核对'}
    </span>
);

const ConsultationCard: React.FC<{ item: ConsultationRequest; onOpen: () => void; disabled?: boolean }> = ({ item, onOpen, disabled }) => (
    <article className="consultation-card">
        <header><strong>{item.consultation_no}</strong><StatusBadge item={item} /></header>
        <p>{item.question}</p>
        <div><UserIcon />{consultationCustomerName(item)}<small>用户 #{item.user_id}</small></div>
        <dl>
            <div><dt>来源</dt><dd>{consultationSourceLabels[item.source] || item.source}</dd></div>
            <div><dt>负责人</dt><dd>{consultationStaffName(item.owner_name)}</dd></div>
            <div><dt>提交时间</dt><dd>{formatConsultationTime(item.created_at)}</dd></div>
            <div><dt>首答</dt><dd>{formatConsultationTime(item.first_response_at)}</dd></div>
        </dl>
        <button type="button" className="btn-secondary" onClick={onOpen} disabled={disabled}>
            {disabled ? '他人接待中' : '接待详情'}
        </button>
    </article>
);

export default ConsultationRequests;
