import { reportPageLoadError } from '../utils/pageLoadError';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { FiActivity, FiClock, FiFileText, FiRefreshCw, FiSearch, FiUserCheck, FiX } from 'react-icons/fi';
import {
    batchUpdateCustomerLeads,
    createCustomerLeadFollowup,
    getCustomerLeadDetail,
    getCustomerLeadList,
    getCustomerLeadOverview,
    getCustomerTemplateConsultations,
    updateCustomerLeadStatus,
    type CustomerLeadActionPayload,
    type CustomerLeadDetailResponse,
    type CustomerLeadFollowupItem,
    type CustomerLeadItem,
    type CustomerLeadOverview,
    type CustomerServiceEventItem,
} from '../api/customerLeads';
import { DEFAULT_LEAD_QUEUE, leadQueues } from '../component/navConfig';
import { getLeadOverviewSession, isLeadOverviewSessionCurrent, publishLeadOverview } from '../component/leadOverviewStore';
import MobileFold from '../component/MobileFold';
import { useIsMobile } from '../component/useIsMobile';
import CustomerLeadHub from './customerLeadHub';
import { useManagementSession } from '../component/ManagementSession';
import { CustomerLeadTrail } from './customerLeadTrail';
import { customerArchiveHref, displayLeadQueues } from './customerLeadLinks';
import { formatLeadSource } from '../utils/displayLabels';
import { resubmitHint } from './salesFormat';
import './customerLeads.scss';

const FiSearchIcon = FiSearch as unknown as React.ComponentType<any>;
const FiRefreshCwIcon = FiRefreshCw as unknown as React.ComponentType<any>;
const FiFileTextIcon = FiFileText as unknown as React.ComponentType<any>;
const FiUserCheckIcon = FiUserCheck as unknown as React.ComponentType<any>;
const FiXIcon = FiX as unknown as React.ComponentType<any>;
const FiClockIcon = FiClock as unknown as React.ComponentType<any>;
const FiActivityIcon = FiActivity as unknown as React.ComponentType<any>;
const HISTORY_PAGE_SIZE = 100;

const defaultOverview: CustomerLeadOverview = {
    total_count: 0,
    new_count: 0,
    contacted_count: 0,
    high_intent_count: 0,
    converted_count: 0,
    today_new_count: 0,
    todo_count: 0,
    overdue_count: 0,
};

const statusLabelMap: Record<string, string> = {
    new: '新线索',
    contacted: '已联系',
    converted: '已成交',
    invalid: '无效',
};

const intentLabelMap: Record<string, string> = {
    low: '低意向',
    medium: '中意向',
    high: '高意向',
};

const sourceLabel = formatLeadSource;

const PARTNER_IDENTITIES = ['设计师', '施工队', '建材商', '机构用户'];
const leadTypeOf = (item: CustomerLeadItem) => item.lead_type || (PARTNER_IDENTITIES.includes((item.identity_type || '').trim()) ? 'partner' : item.identity_type?.trim() === '乡墅业主' ? 'sales' : 'identity_pending');
const IdentityTag: React.FC<{ item: CustomerLeadItem }> = ({ item }) => {
    const type = leadTypeOf(item), identity = (item.identity_type || '').trim();
    return <span className={`identity-tag identity-${type === 'identity_pending' ? 'pending' : type}`}>{type === 'partner' ? `合作线索 · ${identity}` : type === 'identity_pending' ? '身份待确认' : '乡墅业主'}</span>;
};

const defaultAction = {
    status: 'contacted',
    assignedTo: '',
    nextFollowupAt: '',
    remark: '',
};

type ActionForm = typeof defaultAction;

const formatDateTime = (value?: string | null) => {
    if (!value) return '暂无';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return value;
    return date.toLocaleString('zh-CN', { hour12: false });
};

const publicTemplateImage = (value: unknown) => {
    if (typeof value !== 'string') return '';
    try {
        const url = new URL(value);
        if (url.protocol !== 'https:' || url.username || url.password) return '';
        return ['static.jiadilingguang.com', 'api.jiadilingguang.com', 'jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com'].includes(url.host)
            ? url.href : '';
    } catch { return ''; }
};

// 老客户可能复用同一条线索。时间线按时间和事件编号正序，只取本次留资，不套用旧图或当前单价。
function renderTemplateConsultation(lead: CustomerLeadItem, events: CustomerServiceEventItem[]) {
    if (lead.source !== 'template_budget') return null;
    const submit = events.slice().reverse().find(event => event.event_type === 'lead_submit');
    if (!submit || submit.source !== lead.source || submit.lead_id !== lead.id || submit.user_id !== lead.user_id ||
        (submit.session_no && lead.session_no && submit.session_no !== lead.session_no) ||
        (submit.demand_summary && lead.demand_summary && submit.demand_summary !== lead.demand_summary)) return null;
    return renderTemplateSnapshot(submit);
}

function renderTemplateSnapshot(submit: CustomerServiceEventItem) {
    const data = submit.payload?.template_budget;
    const text = (value: unknown): value is string => typeof value === 'string' && !!value.trim();
    const positive = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value) && value > 0;
    const yuan = (value: number) => value.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + ' 元';
    if (!data || !Number.isSafeInteger(data.template_id) || data.template_id <= 0 ||
        !Number.isSafeInteger(data.image_index) || data.image_index < 0 || !text(data.title) || !text(data.question)) return null;
    const image = publicTemplateImage(data.image_url);
    const preference = Number.isSafeInteger(data.preferred_designer_id) && data.preferred_designer_id > 0 && text(data.preferred_designer_name)
        ? `${data.preferred_designer_name.trim()}（#${data.preferred_designer_id}） · 待平台协调` : '平台安排';
    const input = data.input;
    const priced = Number.isSafeInteger(data.version) && data.version > 0 && text(data.master_name)
        && positive(data.reference_amount) && positive(data.estimate_amount) && !!input
        && positive(input.footprintArea) && positive(input.buildingArea) && positive(input.floorCount)
        && [input.basementType, input.roofType, input.facadeStyle, input.windowStandard].every(text);
    return <div className="customer-lead-template">
        {image && <img key={image} src={image} loading="lazy" alt={`${data.title}第 ${data.image_index + 1} 张效果图`}
            referrerPolicy="no-referrer" onError={event => { event.currentTarget.hidden = true; }} />}
        <div>
            <h4>{data.title} · #{data.template_id} · 第 {data.image_index + 1} 张</h4>
            <p>{data.question}</p>
            <p>意向设计师 {preference}</p>
            {priced && <>
                <p>主要工程参考价 <strong>{yuan(data.reference_amount)}</strong>　客户试算 <strong>{yuan(data.estimate_amount)}</strong>（不含桩基础）</p>
                {positive(data.catalog_price) && <p>图册精装交付价 <strong>{yuan(data.catalog_price)}</strong>，与主要工程分开计价</p>}
                <p>{[input.province, input.city].filter(text).join(' ')} 占地 {input.footprintArea} ㎡ · 地上建面 {input.buildingArea} ㎡ · {input.floorCount} 层</p>
                <p>{input.basementType} · {input.roofType} · {input.facadeStyle} · {input.windowStandard}门窗</p>
            </>}
            <small>{formatDateTime(submit.created_at)}{priced && ` · ${data.master_name} · 预算 v${data.version}`}</small>
        </div>
    </div>;
}

type ConsultationHistory = { items: CustomerServiceEventItem[]; cursor?: number; loading: boolean; error: string };

function checkConsultations(lead: CustomerLeadItem, page: Awaited<ReturnType<typeof getCustomerTemplateConsultations>>, before?: number) {
    const { list, next_before_id: next } = page;
    const valid = Array.isArray(list) && list.length <= 20 && list.every((item, index) =>
        item?.lead_id === lead.id && item.user_id === lead.user_id && item.source === 'template_budget' &&
        item.event_type === 'lead_submit' && Number.isSafeInteger(item.id) && item.id > 0 &&
        item.id < (index > 0 ? list[index - 1].id : before ?? Infinity));
    if (!valid || (next !== 0 && (!list.length || next !== list[list.length - 1].id))) {
        throw Error('看图咨询记录与当前线索或分页不符，请重新读取。');
    }
}

const formatDateInputValue = (value?: string | null) => {
    if (!value) return '';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return '';
    const pad = (num: number) => String(num).padStart(2, '0');
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
};

const getDisplayName = (item: CustomerLeadItem) => {
    return item.name?.trim() || (item.user_id ? `用户${item.user_id}` : '匿名用户');
};

const getContactText = (item: CustomerLeadItem) => {
    const contacts = [item.wechat, item.enterprise_wechat_contact, item.phone].filter(Boolean);
    return contacts.length > 0 ? contacts.join(' / ') : '未留联系方式';
};

const getQueueCount = (overview: CustomerLeadOverview, key: string) => {
    return Number((overview as any)[key] || 0);
};

const buildActionPayload = (form: ActionForm): CustomerLeadActionPayload => ({
    status: form.status,
    remark: form.remark.trim(),
    assigned_to: form.assignedTo.trim(),
    next_followup_at: form.nextFollowupAt ? new Date(form.nextFollowupAt).toISOString() : undefined,
});

const describeEvent = (item: CustomerServiceEventItem) => {
    const payload = item.payload || {};
    const styleReference = payload.style_reference as Record<string, any> | undefined;
    const summary = item.demand_summary || '';
    switch (item.event_type) {
        case 'welcome_shown':
            return '进入智能客服页';
        case 'structured_requirement_collected':
            return summary ? `提交了结构化建房需求：${summary}` : '提交了结构化建房需求';
        case 'generate_click':
            return '点击了一键生成方案';
        case 'human_handoff_triggered':
            return '触发人工承接';
        case 'style_reference_selected':
            return `选择了风格参考图${styleReference?.title ? `：${styleReference.title}` : ''}`;
        case 'knowledge_base_hit':
            return '命中知识库回答';
        case 'ai_chat_fallback':
            return '进入 AI 兜底回答';
        case 'lead_submit':
            return '系统生成或更新了客服线索';
        default:
            return item.event_type || '未知事件';
    }
};

const getNextActionText = (lead: CustomerLeadItem | null, snapshot: boolean) => {
    if (snapshot) return '当前归属和跟进以客户档案为准';
    if (!lead) return '先查看线索详情';
    if (lead.status === 'converted') return '已成交，补充成交备注即可';
    if (lead.status === 'invalid') return '已标记无效，无需继续跟进';
    if (leadTypeOf(lead) === 'partner') return '合作线索：由管理员确认合作方式后处理';
    if (leadTypeOf(lead) === 'identity_pending') return '先确认客户身份，再进入销售或合作队列';
    if (lead.intent_level === 'high') return '建议优先电话或微信联系';
    if (!lead.assigned_to) return '建议先分配负责人';
    return '按下次跟进时间继续推进';
};

// embedded：嵌在客户管理页的一个栏目里时，队列用页内卡片切换、不读写地址；
// 单独打开（/customer-leads）时队列由地址 ?queue= 决定，切换入口在顶部子导航条，?user_id= 可只看某个用户的线索。
const CustomerLeads: React.FC<{ readOnly?:boolean; embedded?:boolean }> = ({ readOnly=false, embedded=false }) => {
    const session = useManagementSession();
    // /me.crmEnabled is the global takeover switch, not this account's CRM access.
    // Missing/failed session checks must never reopen the legacy write endpoints.
    const sessionReady = !session.loading && !session.error && !!session.user;
    const canWrite = !readOnly && !session.crmLoading && sessionReady && session.user?.scope === 'platform_admin' && session.user.crmEnabled === false;
    const snapshot = session.user?.crmEnabled === true;
    const governance = session.user?.crmNative === true;
    const canOpenCustomers = sessionReady && !session.crmLoading && !!session.crmContext
        && (!governance || (session.user?.scope === 'platform_admin' && session.crmContext.account.role === 'admin'));
    const ownerLabel = (name?: string) => snapshot ? (name ? '原负责人 · ' + name : '原归属为空') : (name || '未分配');
    const archiveLabel = governance ? '核对客户归属' : '去客户档案跟进';
    // 交接态：CRM 已接管且本账号能进客户档案。线索在这里只读，跟进统一去客户档案，
    // 所以不再摆永远点不了的「跟进」按钮和勾选框，而是每条都给出去处。
    const handedOff = !canWrite && canOpenCustomers && snapshot;
    const writeAllowed = useRef(canWrite);
    writeAllowed.current = canWrite;
    const writeBlockedText = !sessionReady || session.user?.crmEnabled === undefined
        ? '会话或客户接入状态尚未确认，暂不能修改线索。请重新检查会话。'
        : session.user.crmEnabled
            ? '当前账号只可查看原线索，请联系有权限的人员核对客户档案。'
            : '当前页面仅可查看线索，暂不能修改跟进与归属。';
    const [params, setParams] = useSearchParams();
    const isMobile = useIsMobile();
    const [overview, setOverview] = useState<CustomerLeadOverview>(defaultOverview);
    const [updatedAt, setUpdatedAt] = useState<Date | null>(null);
    const [list, setList] = useState<CustomerLeadItem[]>([]);
    const [total, setTotal] = useState(0);
    const [page, setPage] = useState(1);
    const [pageSize] = useState(20);
    const [loading, setLoading] = useState(false);
    const [searchInput, setSearchInput] = useState('');
    const [keyword, setKeyword] = useState('');
    const [localQueue, setLocalQueue] = useState(DEFAULT_LEAD_QUEUE);
    const urlQueue = params.get('queue') || '';
    const queue = embedded ? localQueue : (leadQueues.some((item) => item.key === urlQueue) ? urlQueue : DEFAULT_LEAD_QUEUE);
    const userIdFilter = embedded ? 0 : Number(params.get('user_id')) || 0;
    const [statusFilter, setStatusFilter] = useState('all');
    const [intentFilter, setIntentFilter] = useState('all');
    const [assignedFilter, setAssignedFilter] = useState('all');
    const [sourceFilter, setSourceFilter] = useState('all');
    const [leadTypeFilter, setLeadTypeFilter] = useState('all');
    const [dedupe, setDedupe] = useState<'user' | 'all'>('user');
    const [history, setHistory] = useState<{ user: number; items: CustomerLeadItem[]; total: number; page: number; loading: boolean } | null>(null);
    const historyRequest = useRef(0);
    const historyPending = useRef('');
    const [selectedIds, setSelectedIds] = useState<number[]>([]);
    const [detail, setDetail] = useState<CustomerLeadDetailResponse | null>(null);
    const [detailLoading, setDetailLoading] = useState(false);
    const [consultations, setConsultations] = useState<ConsultationHistory | null>(null);
    const consultationRead = useRef<symbol | null>(null);
    const closeConsultations = () => {
        consultationRead.current = null;
        setConsultations(null);
    };
    const [actionTarget, setActionTarget] = useState<CustomerLeadItem | null>(null);
    const [batchMode, setBatchMode] = useState(false);
    const [actionForm, setActionForm] = useState<ActionForm>(defaultAction);
    const [savingAction, setSavingAction] = useState(false);
    const [loadError, setLoadError] = useState('');
    const [saveNotice, setSaveNotice] = useState('');
    const listRequest = useRef(0), detailRequest = useRef(0), actionSequence = useRef(0), saving = useRef(false);
    // 进单一用户详情时展开全部线索记录，否则按客户合并显示最近一条。
    const effectiveDedupe = dedupe === 'user' && !userIdFilter ? 'user' : 'all';
    const queryKey = JSON.stringify([page, pageSize, keyword, queue, userIdFilter, statusFilter, intentFilter, assignedFilter, sourceFilter, leadTypeFilter, effectiveDedupe, session.user?.id]);
    const queryIdentity = useRef(queryKey);
    // Invalidate old responses during render, before the replacement effect runs.
    if (queryIdentity.current !== queryKey) { queryIdentity.current = queryKey; listRequest.current++; }
    const latestLoad = useRef<(afterSave?: boolean) => Promise<boolean>>(async () => false);
    const actionEpoch = actionSequence.current;
    const alive = useRef(true);
    useEffect(() => { alive.current = true; return () => { alive.current = false; listRequest.current++; detailRequest.current++; historyRequest.current++; historyPending.current = ''; actionSequence.current++; }; }, []);

    useEffect(() => {
        actionSequence.current++;
        detailRequest.current++;
        closeConsultations();
        setActionTarget(null);
        setBatchMode(false);
        setActionForm(defaultAction);
        setSelectedIds([]);
    }, [canWrite, session.user?.id]);

    const selectedItems = useMemo(() => list.filter((item) => selectedIds.includes(item.id)), [list, selectedIds]);
    const activeLead = detail?.lead || null;
    const activeEvents = detail?.events || [];
    const activeFollowups = detail?.followups || [];
    const activeIntentAnalysis = detail?.intent_analysis || null;
    const totalPages = Math.max(1, Math.ceil(total / pageSize));

    const loadData = async (afterSave = false) => {
        if (queryIdentity.current !== queryKey) return false;
        const request = ++listRequest.current;
        const sessionTicket = getLeadOverviewSession();
        const current = () => alive.current && queryIdentity.current === queryKey && request === listRequest.current && isLeadOverviewSessionCurrent(sessionTicket);
        if (!current()) return false;
        setLoading(true);
        setLoadError('');
        try {
            const params = {
                page,
                page_size: pageSize,
                keyword,
                queue: queue === 'all' ? undefined : queue,
                user_id: userIdFilter || undefined,
                status: statusFilter === 'all' ? undefined : statusFilter,
                intent_level: intentFilter === 'all' ? undefined : intentFilter,
                assigned_to: assignedFilter === 'all' ? undefined : assignedFilter,
                source: sourceFilter === 'all' ? undefined : sourceFilter,
                lead_type: leadTypeFilter === 'all' ? undefined : leadTypeFilter,
                dedupe: effectiveDedupe,
            };
            const [overviewData, listData] = await Promise.all([
                getCustomerLeadOverview(),
                getCustomerLeadList(params),
            ]);
            if (!current()) return false;
            const nextOverview = { ...defaultOverview, ...overviewData };
            setOverview(nextOverview);
            setUpdatedAt(new Date());
            publishLeadOverview(nextOverview as unknown as Record<string, number>, sessionTicket);
            setList(listData.list || []);
            setTotal(listData.total || 0);
            setSelectedIds((ids) => ids.filter((id) => (listData.list || []).some((item) => item.id === id)));
            return true;
        } catch (error) {
            if (current()) {
                setLoadError(error instanceof Error ? error.message : '加载客服线索失败');
                if (!afterSave) reportPageLoadError(error, error instanceof Error ? error.message : '加载客服线索失败');
            }
            return false;
        } finally {
            if (current()) setLoading(false);
        }
    };

    latestLoad.current = loadData;

    useEffect(() => {
        latestLoad.current();
    }, [page, pageSize, keyword, queue, userIdFilter, statusFilter, intentFilter, assignedFilter, sourceFilter, leadTypeFilter, effectiveDedupe, session.user?.id]);

    // 切换队列 / 用户过滤时回到第一页并清空勾选
    useEffect(() => {
        setPage(1);
        setSelectedIds([]);
    }, [queue, userIdFilter]);

    const resetToFirstPage = () => {
        if (page === 1) {
            loadData();
        } else {
            setPage(1);
        }
    };

    const handleSearch = () => {
        setKeyword(searchInput.trim());
        setPage(1);
    };

    const handleQueueChange = (nextQueue: string) => {
        setLocalQueue(nextQueue);
        setPage(1);
        setSelectedIds([]);
    };

    const handleViewDetail = async (item: CustomerLeadItem) => {
        if (saving.current) return;
        const request = ++detailRequest.current;
        closeConsultations();
        setDetail(null);
        setDetailLoading(true);
        try {
            const data = await getCustomerLeadDetail(String(item.id));
            if (request === detailRequest.current) setDetail(data);
        } catch (error) {
            if (request === detailRequest.current) reportPageLoadError(error, error instanceof Error ? error.message : '加载客服线索详情失败');
        } finally {
            if (request === detailRequest.current) setDetailLoading(false);
        }
    };

    const loadConsultations = async () => {
        if (!activeLead || consultationRead.current || consultations?.cursor === 0) return;
        const previous = { items: consultations?.items ?? [], cursor: consultations?.cursor };
        const request = Symbol();
        const ticket = getLeadOverviewSession();
        const current = () => alive.current && consultationRead.current === request && isLeadOverviewSessionCurrent(ticket);
        consultationRead.current = request;
        setConsultations({ ...previous, loading: true, error: '' });
        try {
            const page = await getCustomerTemplateConsultations(String(activeLead.id), previous.cursor, current);
            if (!current()) return;
            checkConsultations(activeLead, page, previous.cursor);
            setConsultations({ items: [...previous.items, ...page.list], cursor: page.next_before_id, loading: false, error: '' });
        } catch (error) {
            if (current()) setConsultations({ ...previous, loading: false, error: error instanceof Error ? error.message : '读取历次看图咨询失败' });
        } finally {
            if (consultationRead.current === request) consultationRead.current = null;
        }
    };

    const loadHistoryPage = async (user: number, nextPage: number) => {
        const pendingKey = `${user}:${nextPage}`;
        if (historyPending.current === pendingKey) return;
        historyPending.current = pendingKey;
        const request = ++historyRequest.current;
        setHistory((current) => current?.user === user
            ? { ...current, loading: true }
            : { user, items: [], total: 0, page: nextPage, loading: true });
        try {
            const data = await getCustomerLeadList({ user_id: user, dedupe: 'all', page: nextPage, page_size: HISTORY_PAGE_SIZE });
            if (request === historyRequest.current) {
                const items = data.list || [];
                setHistory({ user, items, total: typeof data.total === 'number' ? data.total : items.length, page: nextPage, loading: false });
            }
        } catch (error) {
            if (request === historyRequest.current) {
                setHistory((current) => current?.user === user ? { ...current, loading: false } : null);
                reportPageLoadError(error, error instanceof Error ? error.message : '加载历史留资失败');
            }
        } finally {
            if (request === historyRequest.current) historyPending.current = '';
        }
    };

    const openHistory = (item: CustomerLeadItem) => {
        if (item.user_id) void loadHistoryPage(item.user_id, 1);
    };

    const closeHistory = () => {
        historyRequest.current++;
        historyPending.current = '';
        setHistory(null);
    };

    const handleCloseDetail = () => {
        if (saving.current) return;
        detailRequest.current++;
        closeConsultations();
        setDetailLoading(false);
        setDetail(null);
    };

    const openAction = (item?: CustomerLeadItem) => {
        if (!writeAllowed.current || saving.current) return;
        actionSequence.current++;
        setSaveNotice('');
        const lead = item || activeLead || null;
        setActionTarget(lead);
        setBatchMode(!lead);
        setActionForm({
            status: lead?.status === 'converted' || lead?.status === 'invalid' ? lead.status : 'contacted',
            assignedTo: lead?.assigned_to || '',
            nextFollowupAt: formatDateInputValue(lead?.next_followup_at || null),
            remark: '',
        });
    };

    const resetAction = () => {
        actionSequence.current++;
        setActionTarget(null);
        setBatchMode(false);
        setActionForm(defaultAction);
    };

    const closeAction = () => { if (!saving.current) resetAction(); };

    const saveAction = async () => {
        if (!writeAllowed.current || saving.current || actionEpoch !== actionSequence.current) return;
        if (!actionForm.remark.trim()) { window.alert('请填写本次跟进记录，方便后续同事接手'); return; }
        if (batchMode && selectedIds.length === 0) { window.alert('请先选择要批量处理的线索'); return; }
        if (!batchMode && !actionTarget && !activeLead) return;
        const payload = buildActionPayload(actionForm);
        const sessionTicket = getLeadOverviewSession();
        const detailEpoch = detailRequest.current;
        saving.current = true;
        setSavingAction(true);
        try {
            // Only a failed write leaves the editor open. A later read can never
            // turn an acknowledged write into another submit opportunity.
            if (batchMode) await batchUpdateCustomerLeads(selectedIds, payload);
            else if (actionTarget) await updateCustomerLeadStatus(String(actionTarget.id), payload);
            else if (activeLead) await createCustomerLeadFollowup(String(activeLead.id), payload);
        } catch (error) {
            if (actionEpoch === actionSequence.current && isLeadOverviewSessionCurrent(sessionTicket)) window.alert(error instanceof Error ? error.message : '保存客服线索跟进失败');
            saving.current = false;
            if (alive.current) setSavingAction(false);
            return;
        }
        if (!alive.current || !isLeadOverviewSessionCurrent(sessionTicket)) { saving.current = false; return; }
        if (actionEpoch === actionSequence.current) resetAction();
        setSelectedIds([]);
        setSaveNotice('跟进已保存，正在读取最新数据。');
        let detailRead = true;
        try {
            if (activeLead && (activeLead.id === actionTarget?.id || !actionTarget)) {
                const latest = await getCustomerLeadDetail(String(activeLead.id));
                if (detailEpoch === detailRequest.current && isLeadOverviewSessionCurrent(sessionTicket)) setDetail(latest);
            }
        } catch { detailRead = false; }
        if (!alive.current || !isLeadOverviewSessionCurrent(sessionTicket)) { saving.current = false; return; }
        const refreshedQuery = queryIdentity.current;
        const listRead = await latestLoad.current(true);
        if (alive.current && isLeadOverviewSessionCurrent(sessionTicket)) {
            setSaveNotice(detailRead && (listRead || refreshedQuery !== queryIdentity.current) ? '跟进已保存。' : '跟进已保存，但最新数据读取失败。请刷新读取，无需重复提交。');
            setSavingAction(false);
        }
        saving.current = false;
    };

    const toggleSelected = (id: number) => {
        if (!writeAllowed.current) return;
        setSelectedIds((ids) => ids.includes(id) ? ids.filter((item) => item !== id) : [...ids, id]);
    };

    const toggleSelectPage = () => {
        if (!writeAllowed.current) return;
        if (selectedIds.length === list.length) {
            setSelectedIds([]);
            return;
        }
        setSelectedIds(list.map((item) => item.id));
    };

    return (
        <>
            <div className="customer-lead-page">
                {snapshot && <p className="customer-lead-userfilter customer-lead-snapshot" role="status"><strong>历史只读</strong> 线索历史快照 · 队列与数量按原线索记录统计，当前归属及跟进以客户档案为准。</p>}
                {saveNotice && <section className="customer-lead-panel" role="status">{saveNotice}</section>}
                {loadError && <section className="customer-lead-panel" role="alert">读取失败：{loadError}。{updatedAt ? '当前显示上次成功读取的数据。' : '统计与列表尚未确认。'}<button type="button" disabled={loading} onClick={resetToFirstPage}>重新读取</button></section>}
                {!canWrite && !handedOff && <section className="customer-lead-panel" role="status">
                    <p>{writeBlockedText}</p>
                    {canOpenCustomers ? <Link className="customer-lead-btn" to="/customer-management?tab=customers">前往客户档案列表</Link> : <>
                        {session.user?.crmEnabled && <p>{session.crmError || '当前账号的客户访问尚未就绪，请重新检查；仍不可用时联系系统管理员。'}</p>}
                        <button type="button" className="customer-lead-btn secondary" disabled={session.loading || session.crmLoading} onClick={session.refresh}>重新检查会话与客户权限</button>
                    </>}
                </section>}
                {embedded ? (
                <>
                <div className="customer-lead-hero">
                    <div>
                        <h2>客服线索</h2>
                    </div>
                    <button type="button" className="customer-lead-btn secondary" onClick={resetToFirstPage} disabled={loading}>
                        <FiRefreshCwIcon />
                        刷新
                    </button>
                </div>

                {updatedAt ? <div className="customer-lead-stats">
                    <div className="customer-lead-stat">
                        <FiClockIcon />
                        <span>{snapshot ? '原待处理' : '待处理'}</span>
                        <strong>{overview.todo_count || 0}</strong>
                    </div>
                    <div className="customer-lead-stat">
                        <FiFileTextIcon />
                        <span>今日新增</span>
                        <strong>{overview.today_new_count || 0}</strong>
                    </div>
                    <div className="customer-lead-stat">
                        <FiUserCheckIcon />
                        <span>{snapshot ? '原高意向待跟进' : '待跟进高意向'}</span>
                        <strong>{overview.high_todo_count ?? '待确认'}</strong>
                    </div>
                    <div className={snapshot ? "customer-lead-stat" : "customer-lead-stat danger"}>
                        <FiActivityIcon />
                        <span>{snapshot ? '原计划逾期' : '超时未跟进'}</span>
                        <strong>{overview.overdue_count || 0}</strong>
                    </div>
                </div> : <p>{loading ? '正在读取线索统计…' : '线索统计尚未确认'}</p>}
                </>
                ) : updatedAt ? (
                    <CustomerLeadHub
                        snapshot={snapshot}
                        overview={overview}
                        loading={loading}
                        updatedAt={updatedAt}
                        onRefresh={resetToFirstPage}
                        activeQueue={queue}
                        queueHref={(key) => { const next = new URLSearchParams(params); next.set('queue', key); return `/customer-leads?${next.toString()}`; }}
                    />
                ) : <section className="customer-lead-panel">{loading ? '正在读取线索统计…' : '线索统计尚未确认'}<button type="button" disabled={loading} onClick={resetToFirstPage}>刷新</button></section>}

                {userIdFilter > 0 && (
                    <div className="customer-lead-userfilter" role="status">
                        <span>仅显示用户 ID <strong>{userIdFilter}</strong> 的线索（上方队列数字为全量）</span>
                        <Link to={`/user-workbench?userId=${userIdFilter}`}>查看用户账号</Link>
                        <button type="button" onClick={() => { const next = new URLSearchParams(params); next.delete('user_id'); setParams(next); }}>
                            <FiX />清除
                        </button>
                    </div>
                )}

                {embedded && (
                <section className="customer-lead-panel">
                    <div className="customer-lead-queues">
                        {displayLeadQueues(leadQueues, snapshot).map((item) => (
                            <button
                                key={item.key}
                                type="button"
                                className={`customer-lead-queue ${queue === item.key ? 'active' : ''}`}
                                onClick={() => handleQueueChange(item.key)}
                            >
                                <span>{item.label}</span>
                                <strong>{getQueueCount(overview, item.countKey)}</strong>
                                <small>{item.help}</small>
                            </button>
                        ))}
                    </div>
                </section>
                )}

                <section className="customer-lead-panel">
                    <div className="customer-lead-toolbar">
                        <div className="customer-lead-search">
                            <FiSearchIcon />
                            <input
                                value={searchInput}
                                onChange={(event) => setSearchInput(event.target.value)}
                                onKeyDown={(event) => {
                                    if (event.key === 'Enter') handleSearch();
                                }}
                                placeholder="搜索用户、需求、微信、电话"
                            />
                        </div>
                        <div className="customer-lead-dedupe" role="group" aria-label="线索合并方式">
                            <button type="button" aria-pressed={effectiveDedupe === 'user'} onClick={() => { setDedupe('user'); setPage(1); }}>按客户合并</button>
                            <button type="button" aria-pressed={effectiveDedupe === 'all'} onClick={() => { setDedupe('all'); setPage(1); }}>全部线索记录</button>
                        </div>
                        <MobileFold label="筛选" activeCount={(statusFilter !== 'all' ? 1 : 0) + (intentFilter !== 'all' ? 1 : 0) + (assignedFilter !== 'all' ? 1 : 0) + (sourceFilter !== 'all' ? 1 : 0) + (leadTypeFilter !== 'all' ? 1 : 0)}>
                        <select value={statusFilter} onChange={(event) => { setStatusFilter(event.target.value); setPage(1); }}>
                            <option value="all">{snapshot ? '全部原状态' : '全部状态'}</option>
                            <option value="new">新线索</option>
                            <option value="contacted">已联系</option>
                            <option value="converted">已成交</option>
                            <option value="invalid">无效</option>
                        </select>
                        <select value={intentFilter} onChange={(event) => { setIntentFilter(event.target.value); setPage(1); }}>
                            <option value="all">全部意向</option>
                            <option value="high">高意向</option>
                            <option value="medium">中意向</option>
                            <option value="low">低意向</option>
                        </select>
                        <select value={assignedFilter} onChange={(event) => { setAssignedFilter(event.target.value); setPage(1); }}>
                            <option value="all">{snapshot ? '全部原负责人' : '全部负责人'}</option>
                            <option value="unassigned">{snapshot ? '原归属为空' : '未分配'}</option>
                        </select>
                        <select aria-label="线索来源" value={sourceFilter} onChange={(event) => { setSourceFilter(event.target.value); setPage(1); }}>
                            <option value="all">全部来源</option>
                            <option value="share_tracking">分享意向</option>
                            <option value="template_budget">{sourceLabel('template_budget')}</option>
                        </select>
                        <select aria-label="线索类型" value={leadTypeFilter} onChange={(event) => { setLeadTypeFilter(event.target.value); setPage(1); }}>
                            <option value="all">全部类型</option><option value="sales">销售线索</option><option value="identity_pending">身份待确认</option><option value="partner">合作线索</option>
                        </select>
                        <button type="button" className="customer-lead-btn" onClick={handleSearch}>
                            <FiSearchIcon />
                            查询
                        </button>
                        </MobileFold>
                    </div>

                    {selectedIds.length > 0 ? (
                        <div className="customer-lead-batchbar">
                            <span>已选择 {selectedIds.length} 条线索</span>
                            <button type="button" className="customer-lead-btn" disabled={!canWrite} title={!canWrite ? writeBlockedText : undefined} onClick={() => openAction()}>
                                批量处理
                            </button>
                            <button type="button" className="customer-lead-btn secondary" onClick={() => setSelectedIds([])}>
                                取消选择
                            </button>
                        </div>
                    ) : null}

                    {isMobile ? (
                        /* 手机端：线索卡片。原表 8 列被响应式规则堆到每行 ~650px 高，卡片化后每条 3-4 行 */
                        <div className="customer-lead-cards">
                            {list.map((item) => (
                                <article key={item.id} className="customer-lead-card">
                                    <div className="customer-lead-card-head">
                                        {!handedOff && <label className="customer-lead-card-check">
                                            <input type="checkbox" disabled={!canWrite} checked={selectedIds.includes(item.id)} onChange={() => toggleSelected(item.id)} />
                                        </label>}
                                        <strong className="customer-lead-card-name">{getDisplayName(item)}</strong>
                                        <IdentityTag item={item} />
                                        {item.submission_count && item.submission_count > 1 ? <button type="button" className="customer-lead-history-link" onClick={() => void openHistory(item)} title="查看线索记录">{item.submission_count} 条线索记录</button> : null}
                                        <span className={`intent-tag intent-${item.intent_level}`}>{intentLabelMap[item.intent_level] || item.intent_level || '-'}</span>
                                        <span className={`status-tag status-${item.status}`}>{statusLabelMap[item.status] || item.status || '-'}</span>
                                    </div>
                                    <div className="customer-lead-card-demand">
                                        <strong>{item.demand_summary || '暂无需求摘要'}</strong>
                                        <span>{getContactText(item)}</span>
                                    </div>
                                    <div className="customer-lead-card-meta">
                                        <span>{sourceLabel(item.source)} · {ownerLabel(item.assigned_to)}</span>
                                        <time>{formatDateTime(item.created_at)}</time>
                                    </div>
                                    {resubmitHint(item) && <div className="customer-lead-card-next">{resubmitHint(item)}</div>}
                                    {/* 下次跟进单独一行：与来源挤在一行会被省略号截掉，销售看不到该何时联系 */}
                                    {item.next_followup_at && <div className="customer-lead-card-next">{snapshot ? '原跟进计划' : '下次跟进'} {formatDateTime(item.next_followup_at)}</div>}
                                    <div className="customer-lead-card-actions">
                                        {item.user_id > 0
                                            ? <Link className="customer-lead-userlink" to={`/user-workbench?userId=${item.user_id}`}>用户账号 ›</Link>
                                            : <span>未关联账号</span>}
                                        <button type="button" className="customer-lead-cardbtn" onClick={() => void handleViewDetail(item)}>详情</button>
                                        {handedOff
                                            ? <Link className="customer-lead-cardbtn primary" to={customerArchiveHref(item)}>{archiveLabel}</Link>
                                            : <button type="button" className="customer-lead-cardbtn primary" disabled={!canWrite} title={!canWrite ? writeBlockedText : undefined} onClick={() => openAction(item)}>跟进</button>}
                                    </div>
                                </article>
                            ))}
                            {!loading && list.length === 0 ? <div className="customer-lead-empty">暂无客服线索</div> : null}
                        </div>
                    ) : (
                    <div className="customer-lead-table-wrap">
                        <table className={`customer-lead-table${handedOff ? ' is-handoff' : ''}`}>
                            <thead>
                                <tr>
                                    {!handedOff && <th className="checkbox-cell">
                                        <input type="checkbox" disabled={!canWrite} checked={list.length > 0 && selectedIds.length === list.length} onChange={toggleSelectPage} />
                                    </th>}
                                    <th>用户</th>
                                    <th>需求与联系方式</th>
                                    <th>来源</th>
                                    <th>{snapshot ? '原负责人 / 原跟进计划' : '负责人 / 下次跟进'}</th>
                                    <th>意向</th>
                                    <th>{snapshot ? '原状态' : '状态'}</th>
                                    <th>操作</th>
                                </tr>
                            </thead>
                            <tbody>
                                {list.map((item) => (
                                    <tr key={item.id}>
                                        {!handedOff && <td className="checkbox-cell">
                                            <input type="checkbox" disabled={!canWrite} checked={selectedIds.includes(item.id)} onChange={() => toggleSelected(item.id)} />
                                        </td>}
                                        <td>
                                            <strong>{getDisplayName(item)}</strong>
                                            {item.submission_count && item.submission_count > 1 ? <button type="button" className="customer-lead-history-link" onClick={() => void openHistory(item)} title="查看线索记录">{item.submission_count} 条线索记录</button> : null}
                                            {item.user_id > 0
                                                ? <Link className="customer-lead-userlink" to={`/user-workbench?userId=${item.user_id}`}>查看用户账号 ›</Link>
                                                : <span>未关联用户账号</span>}
                                            <span>{formatDateTime(item.created_at)}</span>
                                            {resubmitHint(item) && <span className="customer-lead-resubmit">{resubmitHint(item)}</span>}
                                        </td>
                                        <td className="customer-lead-demand">
                                            <strong>{item.demand_summary || '暂无需求摘要'}</strong>
                                            <span>{getContactText(item)}</span>
                                        </td>
                                        {/* 会话号、任务号是内部编号，只留在详情里 */}
                                        <td>
                                            <strong>{sourceLabel(item.source)}</strong>
                                        </td>
                                        <td>
                                            <strong>{ownerLabel(item.assigned_to)}</strong>
                                            <span>{item.next_followup_at ? formatDateTime(item.next_followup_at) : snapshot ? '原计划未记录' : '未设置下次跟进'}</span>
                                        </td>
                                        <td>
                                            <span className={`intent-tag intent-${item.intent_level}`}>
                                                {intentLabelMap[item.intent_level] || item.intent_level || '-'}
                                            </span>
                                        </td>
                                        <td>
                                            <span className={`status-tag status-${item.status}`}>
                                                {statusLabelMap[item.status] || item.status || '-'}
                                            </span>
                                        </td>
                                        <td>
                                            <div className="customer-lead-actions">
                                                <button type="button" className="customer-lead-link" onClick={() => void handleViewDetail(item)}>
                                                    详情
                                                </button>
                                                {handedOff ? (
                                                    <Link className="customer-lead-link" to={customerArchiveHref(item)}>{archiveLabel}</Link>
                                                ) : (
                                                    <button type="button" className="customer-lead-link" disabled={!canWrite} title={!canWrite ? writeBlockedText : undefined} onClick={() => openAction(item)}>
                                                        跟进
                                                    </button>
                                                )}
                                            </div>
                                        </td>
                                    </tr>
                                ))}
                                {!loading && list.length === 0 ? (
                                    <tr>
                                        <td colSpan={handedOff ? 7 : 8} className="customer-lead-empty">暂无客服线索</td>
                                    </tr>
                                ) : null}
                            </tbody>
                        </table>
                    </div>
                    )}

                    <div className="customer-lead-pagination">
                        <span>共 {total} 条，第 {page} / {totalPages} 页</span>
                        <div>
                            <button type="button" className="customer-lead-btn secondary" disabled={page <= 1 || loading} onClick={() => setPage((value) => Math.max(1, value - 1))}>上一页</button>
                            <button type="button" className="customer-lead-btn secondary" disabled={page >= totalPages || loading} onClick={() => setPage((value) => Math.min(totalPages, value + 1))}>下一页</button>
                        </div>
                    </div>
                </section>

                {(activeLead || detailLoading) ? (
                    <div className="customer-lead-modal-overlay" onClick={handleCloseDetail}>
                        <div className="customer-lead-modal" onClick={(event) => event.stopPropagation()}>
                            <div className="customer-lead-modal-header">
                                <div>
                                    <h3>线索详情</h3>
                                    <p>{activeLead ? `${getDisplayName(activeLead)} · ${getNextActionText(activeLead, snapshot)}` : '正在加载线索详情'}</p>
                                </div>
                                <button type="button" className="customer-lead-modal-close" disabled={savingAction} aria-disabled={savingAction} onClick={handleCloseDetail}>
                                    <FiXIcon />
                                </button>
                            </div>
                            {detailLoading && !activeLead ? (
                                <div className="customer-lead-modal-empty">正在加载详情...</div>
                            ) : activeLead ? (
                                <div className="customer-lead-modal-body">
                                    <section className="customer-lead-detail-section priority">
                                        <h4>{snapshot ? '线索历史快照' : '下一步建议'}</h4>
                                        <div className="customer-lead-next-action">
                                            <strong>{getNextActionText(activeLead, snapshot)}</strong>
                                            <span>{detail?.summary || '暂无客户摘要。'}</span>
                                            {handedOff
                                                ? <Link className="customer-lead-btn" to={customerArchiveHref(activeLead)}>{archiveLabel}</Link>
                                                : <button type="button" className="customer-lead-btn" disabled={!canWrite} title={!canWrite ? writeBlockedText : undefined} onClick={() => openAction(activeLead)}>记录跟进</button>}
                                        </div>
                                        {renderTemplateConsultation(activeLead, activeEvents)}
                                        <div className="customer-lead-consultations">
                                            <button type="button" className="customer-lead-link" aria-expanded={!!consultations}
                                                onClick={consultations ? closeConsultations : loadConsultations}>
                                                {consultations ? '收起历次看图咨询' : '查看历次看图咨询'}
                                            </button>
                                            {consultations && <>
                                                <p>包含本线索的全部看图咨询，最近提交的排在前面。预算按历史版本复算，仅供沟通。</p>
                                                {consultations.items.map(item => <article key={item.id}>
                                                    {renderTemplateSnapshot(item) || <p>{formatDateTime(item.created_at)} · {item.demand_summary || '暂无咨询摘要'}</p>}
                                                </article>)}
                                                {consultations.loading ? <p role="status">正在读取看图咨询…</p> :
                                                    consultations.error ? <p role="alert">{consultations.error}
                                                        <button type="button" className="customer-lead-link" onClick={loadConsultations}>重新读取咨询</button>
                                                    </p> : consultations.cursor ? <button type="button" className="customer-lead-link" onClick={loadConsultations}>加载更早的咨询</button>
                                                        : <p>{consultations.items.length ? '已显示全部看图咨询' : '这条线索暂无看图咨询'}</p>}
                                            </>}
                                        </div>
                                    </section>

                                    <section className="customer-lead-detail-section">
                                        <h4>客户信息</h4>
                                        <div className="customer-lead-detail-grid">
                                            <div><span>用户</span><strong>{getDisplayName(activeLead)}</strong></div>
                                            <div><span>身份分流</span><strong><IdentityTag item={activeLead} /></strong></div>
                                            <div><span>用户账号</span><strong>{activeLead.user_id > 0 ? <Link className="customer-lead-userlink" to={`/user-workbench?userId=${activeLead.user_id}`}>ID {activeLead.user_id} ›</Link> : '未关联'}</strong></div>
                                            <div><span>联系方式</span><strong>{getContactText(activeLead)}</strong></div>
                                            <div><span>{snapshot ? '原负责人' : '负责人'}</span><strong>{activeLead.assigned_to || (snapshot ? '原归属为空' : '未分配')}</strong></div>
                                            <div><span>{snapshot ? '原跟进计划' : '下次跟进'}</span><strong>{formatDateTime(activeLead.next_followup_at)}</strong></div>
                                            <div><span>意向等级</span><strong>{intentLabelMap[activeLead.intent_level] || activeLead.intent_level || '-'}</strong></div>
                                        </div>
                                    </section>

                                    <section className="customer-lead-detail-section">
                                        <h4>建房需求</h4>
                                        <div className="customer-lead-detail-grid">
                                            <div className="wide"><span>需求摘要</span><strong>{activeLead.demand_summary || '暂无'}</strong></div>
                                            <div><span>层数</span><strong>{activeLead.house_floors || '-'}</strong></div>
                                            <div><span>风格</span><strong>{activeLead.house_style || '-'}</strong></div>
                                            <div><span>面宽</span><strong>{activeLead.land_width || '-'}</strong></div>
                                            <div><span>进深</span><strong>{activeLead.land_depth || '-'}</strong></div>
                                            <div><span>房间需求</span><strong>{activeLead.room_requirement || '-'}</strong></div>
                                        </div>
                                    </section>

                                    <section className="customer-lead-detail-section">
                                        <h4>来源追踪</h4>
                                        <div className="customer-lead-detail-grid">
                                            <div><span>来源</span><strong>{sourceLabel(activeLead.source)}</strong></div>
                                            <div><span>任务号</span><strong>{activeLead.source_task_no || '-'}</strong></div>
                                            <div><span>会话号</span><strong>{activeLead.session_no || '-'}</strong></div>
                                            <div><span>更新时间</span><strong>{formatDateTime(activeLead.updated_at)}</strong></div>
                                        </div>
                                    </section>

                                    <CustomerLeadTrail userId={activeLead.user_id} />

                                    <section className="customer-lead-detail-section">
                                        <h4>自动判断</h4>
                                        <div className="customer-lead-summary">
                                            {activeIntentAnalysis ? (
                                                <div>
                                                    <span className={`intent-tag intent-${activeIntentAnalysis.level}`}>
                                                        {intentLabelMap[activeIntentAnalysis.level] || activeIntentAnalysis.level}
                                                    </span>
                                                    <small>评分 {activeIntentAnalysis.score}：{activeIntentAnalysis.reasons.join('；')}</small>
                                                </div>
                                            ) : <p>暂无自动判断。</p>}
                                        </div>
                                    </section>

                                    <section className="customer-lead-detail-section">
                                        <h4>{snapshot ? '原线索跟进记录' : '跟进记录'}</h4>
                                        <div className="customer-lead-followup-list">
                                            {activeFollowups.length > 0 ? activeFollowups.map((item: CustomerLeadFollowupItem) => (
                                                <div className="customer-lead-followup-item" key={item.id}>
                                                    <div>
                                                        <strong>{statusLabelMap[item.status] || item.status}</strong>
                                                        <span>{formatDateTime(item.created_at)}</span>
                                                    </div>
                                                    <p>{item.remark}</p>
                                                    <small>{item.operator_name || '系统记录'}{item.assigned_to ? ` · ${snapshot ? '当时分配给' : '分配给'} ${item.assigned_to}` : ''}{item.next_followup_at ? ` · ${snapshot ? '原计划' : '下次'} ${formatDateTime(item.next_followup_at)}` : ''}</small>
                                                </div>
                                            )) : (
                                                <div className="customer-lead-modal-empty">暂无跟进记录</div>
                                            )}
                                        </div>
                                    </section>

                                    <section className="customer-lead-detail-section">
                                        <h4>客户行为时间线</h4>
                                        <div className="customer-lead-timeline">
                                            {activeEvents.length > 0 ? activeEvents.map((event) => (
                                                <div className="customer-lead-timeline-item" key={event.id}>
                                                    <div className="customer-lead-timeline-dot" />
                                                    <div>
                                                        <strong>{describeEvent(event)}</strong>
                                                        <span>{formatDateTime(event.created_at)}</span>
                                                        {event.demand_summary ? <p>{event.demand_summary}</p> : null}
                                                    </div>
                                                </div>
                                            )) : (
                                                <div className="customer-lead-modal-empty">暂无事件记录</div>
                                            )}
                                        </div>
                                    </section>
                                </div>
                            ) : null}
                        </div>
                    </div>
                ) : null}

                {canWrite && (actionTarget || batchMode) ? (
                    <div className="customer-lead-modal-overlay" onClick={closeAction}>
                        <div className="customer-lead-action-modal" onClick={(event) => event.stopPropagation()}>
                            <div className="customer-lead-modal-header">
                                <div>
                                    <h3>{batchMode ? `批量处理 ${selectedIds.length} 条线索` : `跟进 ${actionTarget ? getDisplayName(actionTarget) : ''}`}</h3>
                                </div>
                                <button type="button" className="customer-lead-modal-close" disabled={savingAction} aria-disabled={savingAction} onClick={closeAction}>
                                    <FiXIcon />
                                </button>
                            </div>
                            <div className="customer-lead-action-form">
                                {batchMode && selectedItems.length > 0 ? (
                                    <div className="customer-lead-selected-list">
                                        {selectedItems.slice(0, 5).map((item) => <span key={item.id}>{getDisplayName(item)}</span>)}
                                        {selectedItems.length > 5 ? <span>+{selectedItems.length - 5}</span> : null}
                                    </div>
                                ) : null}
                                <label>
                                    状态
                                    <select value={actionForm.status} onChange={(event) => setActionForm((form) => ({ ...form, status: event.target.value }))}>
                                        <option value="new">新线索</option>
                                        <option value="contacted">已联系</option>
                                        <option value="converted">已成交</option>
                                        <option value="invalid">无效</option>
                                    </select>
                                </label>
                                <label>
                                    负责人
                                    <input value={actionForm.assignedTo} onChange={(event) => setActionForm((form) => ({ ...form, assignedTo: event.target.value }))} placeholder="例如：张三 / 设计顾问A" />
                                </label>
                                <label>
                                    下次跟进时间
                                    <input type="datetime-local" value={actionForm.nextFollowupAt} onChange={(event) => setActionForm((form) => ({ ...form, nextFollowupAt: event.target.value }))} />
                                </label>
                                <label className="wide">
                                    本次跟进记录
                                    <textarea value={actionForm.remark} onChange={(event) => setActionForm((form) => ({ ...form, remark: event.target.value }))} rows={5} placeholder="例如：已电话沟通，用户关心三层新中式造价，约明天下午发初步预算。" />
                                </label>
                                <div className="customer-lead-action-footer">
                                    <button type="button" className="customer-lead-btn secondary" disabled={savingAction} onClick={closeAction}>取消</button>
                                    <button type="button" className="customer-lead-btn" disabled={savingAction} onClick={() => void saveAction()}>
                                        保存跟进
                                    </button>
                                </div>
                            </div>
                        </div>
                    </div>
                ) : null}
                {history ? (
                    <div className="customer-lead-modal-overlay" onClick={closeHistory}>
                        <div className="customer-lead-modal" onClick={(event) => event.stopPropagation()}>
                            <div className="customer-lead-modal-header">
                                <div>
                                    <h3>线索记录</h3>
                                    <p>{history.loading ? '正在读取线索记录…' : `用户${history.user} · 共 ${history.total} 条，第 ${history.page} / ${Math.max(1, Math.ceil(history.total / HISTORY_PAGE_SIZE))} 页`}</p>
                                </div>
                                <button type="button" className="customer-lead-modal-close" onClick={closeHistory}><FiXIcon /></button>
                            </div>
                            <div className="customer-lead-modal-body">
                                {history.loading ? (
                                    <div className="customer-lead-modal-empty">正在读取线索记录...</div>
                                ) : history.items.length > 0 ? (
                                    <>
                                        <div className="customer-lead-history-list">
                                            {history.items.map((lead) => (
                                                <article key={lead.id} className="customer-lead-history-item">
                                                    <div>
                                                        <strong>{formatDateTime(lead.last_submitted_at || lead.created_at)}</strong>
                                                        <span className={`status-tag status-${lead.status}`}>{statusLabelMap[lead.status] || lead.status || '-'}</span>
                                                    </div>
                                                    <p>{lead.demand_summary || '暂无需求摘要'}</p>
                                                    <small>{getContactText(lead)} · {sourceLabel(lead.source)} · {ownerLabel(lead.assigned_to)}</small>
                                                </article>
                                            ))}
                                        </div>
                                        <div className="customer-lead-pagination">
                                            <button type="button" className="customer-lead-btn secondary" disabled={history.page <= 1} onClick={() => void loadHistoryPage(history.user, history.page - 1)}>上一页</button>
                                            <button type="button" className="customer-lead-btn secondary" disabled={history.page >= Math.max(1, Math.ceil(history.total / HISTORY_PAGE_SIZE))} onClick={() => void loadHistoryPage(history.user, history.page + 1)}>下一页</button>
                                        </div>
                                    </>
                                ) : <div className="customer-lead-modal-empty">没有线索记录</div>}
                            </div>
                        </div>
                    </div>
                ) : null}
            </div>
        </>
    );
};

export default CustomerLeads;
