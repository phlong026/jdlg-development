import { reportPageLoadRecovered } from '../utils/pageLoadError';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
    FiAlertCircle,
    FiCheckCircle,
    FiChevronRight,
    FiClock,
    FiCopy,
    FiExternalLink,
    FiRefreshCw,
    FiSearch,
    FiShield,
    FiUser,
    FiZap,
} from 'react-icons/fi';
import {
    adjustUserStones,
    getUserDetail,
    getUserEnterpriseWechatVerification,
    getUserList,
    getUserWorkbenchSummary,
    setUserStones,
    updateUser,
    updateUserEnterpriseWechatVerification,
    type User as ApiUser,
    type UserWorkbenchSummary,
} from '../api/users';
import {
    getCertificationDetail,
    getCertificationList,
    reviewCertification,
    type CertificationApplication,
    type CertificationDetailResponse,
} from '../api/certification';
import { formatUserName, visibleUsername } from '../utils/displayName';
import { formatAiScene, shortCode } from '../utils/displayLabels';
import './userWorkbench.scss';
import MobileFold from '../component/MobileFold';
import { UserWorkbenchAuthorizationCard } from '../component/WorkbenchAuthorization';

interface RecentUserItem {
    id: string;
    username: string;
    /** 显示名；旧版本地记录没有该字段 */
    name?: string;
}

interface PendingItem {
    key: string;
    title: string;
    description: string;
    actionLabel: string;
    tone: 'warning' | 'danger' | 'normal';
    action: () => void;
}

type DetailTabKey = 'membership' | 'orders' | 'tasks' | 'stones' | 'risk';
type UserModuleKey = 'wechat' | 'certifications' | 'summary';
type ModuleLoadState = 'idle' | 'loading' | 'success' | 'error';
const USER_MODULE_LABELS: Record<UserModuleKey, string> = {
    wechat: '手机号授权与下载权限',
    certifications: '认证资料',
    summary: '会员、订单、任务、灵石流水与风险信息',
};

const RECENT_USERS_STORAGE_KEY = 'user-workbench-recent-users';

const USER_TYPE_MAP: Record<string, string> = {
    miniprogram: '小程序用户',
    management: '后台账号',
};

// 旧版本地记录只存了 username（可能是 wx_ 登录名），没有 name 时按同一口径兜底
const recentUserLabel = (item: RecentUserItem) => {
    const label = item.name || formatUserName({ username: item.username }, item.id);
    return label === formatUserName(null, item.id) ? label : `${label} · ${item.id}`;
};

const CERT_STATUS_MAP: Record<string, string> = {
    pending_payment: '待支付',
    pending_review: '待审核',
    approved: '已通过',
    rejected: '已拒绝',
};

const CERT_TYPE_MAP: Record<string, string> = {
    designer: '个人设计师',
    enterprise: '企业认证',
};

const ORDER_TYPE_MAP: Record<string, string> = {
    recharge: '充值',
    consume: 'AI消费',
    culture: '内容消费',
    certification: '认证费',
    withdraw: '提现',
};

const ORDER_STATUS_MAP: Record<string, string> = {
    pending: '待处理',
    payment_review: '支付待人工核对',
    payment_closed: '支付已关闭',
    refunding: '退款中',
    refunded: '已退款',
    success: '成功',
    failed: '失败',
    cancelled: '已取消',
};

const TASK_STATUS_MAP: Record<string, string> = {
    pending: '待处理',
    running: '处理中',
    processing: '处理中',
    success: '成功',
    failed: '失败',
};

const MEMBERSHIP_STATUS_MAP: Record<string, string> = {
    active: '生效中',
    expired: '已到期',
    inactive: '未开通',
};

const STONE_TYPE_MAP: Record<string, string> = {
    recharge: '充值',
    consume: '消耗',
    checkin: '签到',
    task: '任务奖励',
    invite: '邀请奖励',
    invite_reward: '邀请返利',
    manual_grant: '后台补发',
    manual_deduct: '后台扣减',
    withdraw: '提现',
};

const RISK_TAG_MAP: Record<string, string> = {
    no_password: '未设置密码',
    recent_device_change: '近7天换绑设备',
    same_device_multiple_accounts: '同设备多账号',
};

const RISK_LEVEL_MAP: Record<'low' | 'medium' | 'high', string> = {
    low: '低风险',
    medium: '中风险',
    high: '高风险',
};

const formatDateTime = (value?: string | null) => {
    if (!value) return '暂无';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return value;
    return date.toLocaleString('zh-CN');
};

const formatStoneRecordAmount = (item: { amount: number; type: string }) => {
    const amount = Math.abs(Number(item.amount || 0));
    const negativeTypes = new Set(['consume', 'manual_deduct', 'withdraw']);
    return `${negativeTypes.has(item.type) ? '-' : '+'}${amount}`;
};

const formatOrderAmount = (amount: number) => {
    if (amount > 0) return `+${amount}`;
    return `${amount}`;
};

const formatDeviceText = (value?: string | null) => {
    if (!value) return '暂无';
    if (value.length <= 16) return value;
    return `${value.slice(0, 6)}...${value.slice(-6)}`;
};

const getUserDisplayName = (user: ApiUser | null) => {
    if (!user) return '';
    return formatUserName(user, user.id);
};

const getUserAvatarText = (user: ApiUser | null) => {
    const name = getUserDisplayName(user);
    return name?.slice(0, 1).toUpperCase() || 'U';
};

const sortCertifications = (items: CertificationApplication[]) => {
    return [...items].sort((a, b) => {
        const priority = (status: string) => {
            if (status === 'approved') return 0;
            if (status === 'pending_review') return 1;
            if (status === 'pending_payment') return 2;
            return 3;
        };
        const priorityDiff = priority(a.status) - priority(b.status);
        if (priorityDiff !== 0) {
            return priorityDiff;
        }
        return new Date(b.created_at).getTime() - new Date(a.created_at).getTime();
    });
};

const UserWorkbench: React.FC = () => {
    const navigate = useNavigate();
    const initialUserId = new URLSearchParams(window.location.search).get('userId') || '';

    const [searchKeyword, setSearchKeyword] = useState(initialUserId);
    const [searching, setSearching] = useState(false);
    const [loading, setLoading] = useState(false);
    const [searchResults, setSearchResults] = useState<ApiUser[]>([]);
    const [selectedUser, setSelectedUser] = useState<ApiUser | null>(null);
    const [recentUsers, setRecentUsers] = useState<RecentUserItem[]>([]);
    const [certifications, setCertifications] = useState<CertificationApplication[]>([]);
    const [workbenchSummary, setWorkbenchSummary] = useState<UserWorkbenchSummary | null>(null);
    const [activeDetailTab, setActiveDetailTab] = useState<DetailTabKey>('orders');
    const [userLoadError, setUserLoadError] = useState('');
    const [moduleStates, setModuleStates] = useState<Record<UserModuleKey, ModuleLoadState>>({ wechat: 'idle', certifications: 'idle', summary: 'idle' });
    const userRequestId = useRef(0);
    const selectedUserIdRef = useRef('');
    const actionLocks = useRef(new Set<string>());
    const moduleRequestIds = useRef<Record<UserModuleKey, number>>({ wechat: 0, certifications: 0, summary: 0 });
    const userStonesKnown = typeof selectedUser?.stones === 'number' && Number.isFinite(selectedUser.stones);
    const isCurrentUser = (id: string, requestId = userRequestId.current) => selectedUserIdRef.current === id && userRequestId.current === requestId;

    useEffect(() => () => { userRequestId.current += 1; }, []);

    const [showStonesModal, setShowStonesModal] = useState(false);
    const [stonesMode, setStonesMode] = useState<'set' | 'adjust'>('adjust');
    const [stonesValue, setStonesValue] = useState('');
    const [stonesRemark, setStonesRemark] = useState('');
    const [stonesLoading, setStonesLoading] = useState(false);

    const [showEnterpriseWechatModal, setShowEnterpriseWechatModal] = useState(false);
    const [enterpriseWechatVerified, setEnterpriseWechatVerified] = useState(false);
    const [enterpriseWechatContact, setEnterpriseWechatContact] = useState('');
    const [enterpriseWechatVerifiedAtText, setEnterpriseWechatVerifiedAtText] = useState('');
    const [enterpriseWechatLoading, setEnterpriseWechatLoading] = useState(false);
    const [enterpriseWechatSaving, setEnterpriseWechatSaving] = useState(false);
    const [enterpriseWechatError, setEnterpriseWechatError] = useState('');
    const wechatDetailRequestId = useRef(0);

    const [showAccountSecurityModal, setShowAccountSecurityModal] = useState(false);
    const [accountUsername, setAccountUsername] = useState('');
    const [accountPassword, setAccountPassword] = useState('');
    const [accountPasswordConfirm, setAccountPasswordConfirm] = useState('');
    const [accountSecuritySaving, setAccountSecuritySaving] = useState(false);

    const [showCertificationDetailModal, setShowCertificationDetailModal] = useState(false);
    const [certificationDetail, setCertificationDetail] = useState<CertificationDetailResponse | null>(null);
    const [certificationDetailLoading, setCertificationDetailLoading] = useState(false);
    const [certificationDetailError, setCertificationDetailError] = useState('');
    const [certificationDetailTarget, setCertificationDetailTarget] = useState<CertificationApplication | null>(null);
    const certificationDetailRequestId = useRef(0);
    const renderedCertificationId = certificationDetailRequestId.current;

    const [showReviewModal, setShowReviewModal] = useState(false);
    const [reviewTarget, setReviewTarget] = useState<CertificationApplication | null>(null);
    const [reviewAction, setReviewAction] = useState<'approve' | 'reject'>('approve');
    const [adminRemark, setAdminRemark] = useState('');
    const [reviewSubmitting, setReviewSubmitting] = useState(false);

    useEffect(() => {
        try {
            const raw = localStorage.getItem(RECENT_USERS_STORAGE_KEY);
            if (raw) {
                const parsed = JSON.parse(raw) as RecentUserItem[];
                setRecentUsers(Array.isArray(parsed) ? parsed : []);
            }
        } catch (error) {
            console.error('读取最近访问用户失败:', error);
        }
    }, []);

    useEffect(() => {
        if (initialUserId) {
            void loadWorkbenchUser(initialUserId);
        }
    }, []);

    const currentCertification = useMemo(() => {
        return certifications[0] || null;
    }, [certifications]);

    const activeCertification = useMemo(() => {
        return certifications.find((item) => !item.refund_review && (
            (item.status === 'approved' && item.aliyun_passed) || item.status === 'pending_review' || item.status === 'pending_payment'
        )) || null;
    }, [certifications]);

    const refundReviews = useMemo(() => certifications.filter((item) => item.refund_review && !item.refund_resolved), [certifications]);
    const inactiveStatus = refundReviews.length > 0 ? '退款待复核'
        : currentCertification?.refund_resolved ? '退款已结案，原资格仍冻结'
        : currentCertification?.status === 'approved' ? '原审核已通过，资格待核验' : '暂无认证';

    const actionableCertification = useMemo(() => {
        if (activeCertification?.status === 'pending_review' || activeCertification?.status === 'pending_payment') {
            return activeCertification;
        }
        return null;
    }, [activeCertification]);

    const persistRecentUsers = (user: ApiUser) => {
        const next = [
            { id: String(user.id), username: user.username || '', name: getUserDisplayName(user) },
            ...recentUsers.filter((item) => item.id !== String(user.id)),
        ].slice(0, 6);
        setRecentUsers(next);
        localStorage.setItem(RECENT_USERS_STORAGE_KEY, JSON.stringify(next));
    };

    const loadUserModule = async (module: UserModuleKey, id = selectedUserIdRef.current, requestId = userRequestId.current) => {
        if (!id || !isCurrentUser(id, requestId)) return;
        const moduleRequestId = ++moduleRequestIds.current[module];
        const isCurrent = () => isCurrentUser(id, requestId) && moduleRequestIds.current[module] === moduleRequestId;
        setModuleStates((current) => ({ ...current, [module]: 'loading' }));
        try {
            if (module === 'wechat') {
                const result = await getUserEnterpriseWechatVerification(id);
                if (!isCurrent()) return;
                if (!result || String(result.user_id) !== id) throw new Error('未返回当前用户的手机号授权资料');
                setEnterpriseWechatVerified(!!result.enterprise_wechat_verified);
                setEnterpriseWechatContact(result.enterprise_wechat_contact || '');
                setEnterpriseWechatVerifiedAtText(result.enterprise_wechat_verified_at || '');
            } else if (module === 'certifications') {
                // Apply the user filter at the server before pagination. Never infer
                // absence of a qualification from a partial or changing set.
                const records = new Map<number, CertificationApplication>();
                let total: number | undefined;
                do {
                    const result = await getCertificationList({ user_id: id, limit: 100, offset: records.size });
                    if (!isCurrent()) return;
                    if (!Array.isArray(result?.list) || !Number.isSafeInteger(result.total) || result.total < 0 ||
                        (total !== undefined && total !== result.total)) throw new Error('认证资料总数异常，请重新加载');
                    total = result.total;
                    if (records.size < total && !result.list.length) throw new Error('认证资料未完整返回');
                    for (const item of result.list) {
                        if (records.has(item.id)) throw new Error('认证资料已变化，请重新加载');
                        records.set(item.id, item);
                    }
                    if (records.size > total) throw new Error('认证资料与总数不匹配');
                } while (records.size < total);
                setCertifications(sortCertifications([...records.values()].filter((item) => String(item.user_id) === id)));
            } else {
                const result = await getUserWorkbenchSummary(id);
                if (!isCurrent()) return;
                if (!result || !result.stone_summary || !result.device_risk || !Array.isArray(result.recent_orders) || !Array.isArray(result.recent_tasks) || !Array.isArray(result.stone_records)) throw new Error('未返回完整用户摘要');
                setWorkbenchSummary(result);
            }
            setModuleStates((current) => ({ ...current, [module]: 'success' }));
        } catch (error) {
            if (!isCurrent()) return;
            console.error(`加载${USER_MODULE_LABELS[module]}失败:`, error);
            setModuleStates((current) => ({ ...current, [module]: 'error' }));
        }
    };

    const loadWorkbenchUser = async (userId: string) => {
        const id = String(userId);
        const requestPage = window.location.pathname;
        const requestId = ++userRequestId.current;
        selectedUserIdRef.current = id;
        setLoading(true);
        setUserLoadError('');
        setSelectedUser(null);
        setWorkbenchSummary(null);
        setCertifications([]);
        setModuleStates({ wechat: 'idle', certifications: 'idle', summary: 'idle' });
        setShowStonesModal(false);
        setShowEnterpriseWechatModal(false);
        setShowAccountSecurityModal(false);
        certificationDetailRequestId.current += 1;
        setShowCertificationDetailModal(false);
        setShowReviewModal(false);
        setReviewTarget(null);
        setCertificationDetail(null);
        setStonesLoading(false);
        setEnterpriseWechatSaving(false);
        setAccountSecuritySaving(false);
        setReviewSubmitting(false);
        try {
            const detail = await getUserDetail(id);
            if (!isCurrentUser(id, requestId)) return;
            if (!detail || String(detail.id) !== id) throw new Error('未获取到所选用户资料');
            setSelectedUser(detail);
            setSearchResults([]);
            setSearchKeyword(id);
            setActiveDetailTab('orders');
            persistRecentUsers(detail);
            reportPageLoadRecovered('加载用户失败', requestPage);
            await Promise.all((['wechat', 'certifications', 'summary'] as UserModuleKey[]).map((module) => loadUserModule(module, id, requestId)));
        } catch (error: any) {
            if (!isCurrentUser(id, requestId)) return;
            console.error('加载用户详情失败:', error);
            setUserLoadError(`用户 ${id} 的资料未加载，请重试。`);
        } finally {
            if (isCurrentUser(id, requestId)) setLoading(false);
        }
    };

    const handleSearch = async () => {
        const keyword = searchKeyword.trim();
        if (!keyword) {
            alert('请输入用户ID、用户名或手机号');
            return;
        }
        setSearching(true);
        try {
            if (/^\d+$/.test(keyword)) {
                await loadWorkbenchUser(keyword);
                return;
            }
            const result = await getUserList({ keyword, page: 1, page_size: 8 });
            setSearchResults(result.list || []);
            if ((result.list || []).length === 0) {
                alert('没有搜索到匹配用户');
            }
        } catch (error: any) {
            console.error('搜索用户失败:', error);
            alert(error?.message || '搜索用户失败');
        } finally {
            setSearching(false);
        }
    };

    const handleRefresh = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        await loadWorkbenchUser(String(selectedUser.id));
    };

    const handleOpenRelatedUser = async (userId: number) => {
        await loadWorkbenchUser(String(userId));
    };

    const handleCopyUserId = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        try {
            await navigator.clipboard.writeText(String(selectedUser.id));
            alert('用户ID已复制');
        } catch (error) {
            console.error('复制用户ID失败:', error);
            alert('复制失败，请手动复制');
        }
    };

    const handleOpenStonesModal = () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id)) || !userStonesKnown) return;
        setStonesMode('adjust');
        setStonesValue('');
        setStonesRemark('');
        setShowStonesModal(true);
    };

    const handleQuickAdjust = (amount: number) => {
        setStonesMode('adjust');
        setStonesValue(String(amount));
    };

    const handleStonesSubmit = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        const requestId = userRequestId.current;
        const isCurrent = () => isCurrentUser(String(selectedUser.id), requestId);
        const value = parseInt(stonesValue, 10);
        if (Number.isNaN(value)) {
            alert('请输入有效数字');
            return;
        }
        if (stonesMode === 'set' && value < 0) {
            alert('新余额不能为负数');
            return;
        }
        if (stonesMode === 'adjust' && value === 0) {
            alert('调整数量不能为0');
            return;
        }
        const actionKey = 'handleStonesSubmit:' + selectedUser.id;
        if (actionLocks.current.has(actionKey)) return;
        actionLocks.current.add(actionKey);
        setStonesLoading(true);
        try {
            if (stonesMode === 'set') {
                await setUserStones(String(selectedUser.id), {
                    stones: value,
                    remark: stonesRemark.trim() || undefined,
                });
            } else {
                await adjustUserStones(String(selectedUser.id), {
                    amount: value,
                    remark: stonesRemark.trim() || undefined,
                });
            }
            if (!isCurrent()) return;
            alert('灵石已更新');
            setShowStonesModal(false);
            await loadWorkbenchUser(String(selectedUser.id));
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('更新灵石失败:', error);
            alert(error?.message || '更新灵石失败');
        } finally {
            actionLocks.current.delete(actionKey);
            if (isCurrent()) setStonesLoading(false);
        }
    };

    const handleOpenEnterpriseWechatModal = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        const id = String(selectedUser.id);
        const requestId = userRequestId.current;
        const detailRequestId = ++wechatDetailRequestId.current;
        moduleRequestIds.current.wechat += 1;
        setModuleStates((current) => ({ ...current, wechat: 'loading' }));
        const isCurrent = () => isCurrentUser(id, requestId) && wechatDetailRequestId.current === detailRequestId;
        setShowEnterpriseWechatModal(true);
        setEnterpriseWechatLoading(true);
        setEnterpriseWechatError('');
        try {
            const detail = await getUserEnterpriseWechatVerification(id);
            if (!isCurrent()) return;
            if (!detail || String(detail.user_id) !== id) throw new Error('授权资料与所选用户不一致');
            setEnterpriseWechatVerified(!!detail.enterprise_wechat_verified);
            setEnterpriseWechatContact(detail.enterprise_wechat_contact || '');
            setEnterpriseWechatVerifiedAtText(detail.enterprise_wechat_verified_at || '');
            setModuleStates((current) => ({ ...current, wechat: 'success' }));
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('获取手机号授权状态失败:', error);
            setEnterpriseWechatError('授权资料未加载，请重试后再修改。');
            setModuleStates((current) => ({ ...current, wechat: 'error' }));
        } finally {
            if (isCurrent()) setEnterpriseWechatLoading(false);
        }
    };

    const handleOpenAccountSecurityModal = () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        setAccountUsername(selectedUser.username || '');
        setAccountPassword('');
        setAccountPasswordConfirm('');
        setShowAccountSecurityModal(true);
    };

    const handleAccountSecuritySubmit = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        const requestId = userRequestId.current;
        const isCurrent = () => isCurrentUser(String(selectedUser.id), requestId);
        const username = accountUsername.trim();
        const password = accountPassword;
        const passwordConfirm = accountPasswordConfirm;
        if (!username) {
            alert('请输入登录用户名');
            return;
        }
        if (username.length < 4) {
            alert('登录用户名至少 4 位');
            return;
        }
        if (password || passwordConfirm) {
            if (password.length < 6) {
                alert('新密码至少 6 位');
                return;
            }
            if (password !== passwordConfirm) {
                alert('两次输入的新密码不一致');
                return;
            }
        }
        const usernameChanged = username !== (selectedUser.username || '');
        const passwordChanged = !!password;
        if (!usernameChanged && !passwordChanged) {
            alert('请至少修改用户名或输入新密码');
            return;
        }
        const actionKey = 'handleAccountSecuritySubmit:' + selectedUser.id;
        if (actionLocks.current.has(actionKey)) return;
        actionLocks.current.add(actionKey);
        setAccountSecuritySaving(true);
        try {
            await updateUser(String(selectedUser.id), {
                username,
                password: passwordChanged ? password : undefined,
            });
            if (!isCurrent()) return;
            alert(passwordChanged ? '账号信息和登录密码已更新' : '登录用户名已更新');
            setShowAccountSecurityModal(false);
            await loadWorkbenchUser(String(selectedUser.id));
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('更新账号与安全信息失败:', error);
            alert(error?.message || '更新账号与安全信息失败');
        } finally {
            actionLocks.current.delete(actionKey);
            if (isCurrent()) setAccountSecuritySaving(false);
        }
    };

    const handleEnterpriseWechatSubmit = async () => {
        if (!selectedUser || !isCurrentUser(String(selectedUser.id))) return;
        if (enterpriseWechatLoading || enterpriseWechatError) return;
        const requestId = userRequestId.current;
        const isCurrent = () => isCurrentUser(String(selectedUser.id), requestId);
        const contact = enterpriseWechatContact.trim();
        if (enterpriseWechatVerified && !contact) {
            alert('已授权状态必须填写手机号');
            return;
        }
        const actionKey = 'handleEnterpriseWechatSubmit:' + selectedUser.id;
        if (actionLocks.current.has(actionKey)) return;
        actionLocks.current.add(actionKey);
        setEnterpriseWechatSaving(true);
        try {
            await updateUserEnterpriseWechatVerification(String(selectedUser.id), {
                verified: enterpriseWechatVerified,
                contact,
            });
            if (!isCurrent()) return;
            alert('下载权限状态已更新');
            setShowEnterpriseWechatModal(false);
            await loadWorkbenchUser(String(selectedUser.id));
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('保存手机号授权状态失败:', error);
            alert(error?.message || '保存手机号授权状态失败');
        } finally {
            actionLocks.current.delete(actionKey);
            if (isCurrent()) setEnterpriseWechatSaving(false);
        }
    };

    const openCertificationDetail = async (application: CertificationApplication) => {
        const id = String(application.user_id);
        if (!isCurrentUser(id)) return;
        const requestId = userRequestId.current;
        const detailRequestId = ++certificationDetailRequestId.current;
        const isCurrent = () => isCurrentUser(id, requestId) && certificationDetailRequestId.current === detailRequestId;
        setCertificationDetailTarget(application);
        setCertificationDetailError('');
        setShowCertificationDetailModal(true);
        setCertificationDetailLoading(true);
        setCertificationDetail(null);
        try {
            const detail = await getCertificationDetail(String(application.id));
            if (!isCurrent()) return;
            if (!detail || String(detail.application.user_id) !== id || detail.application.id !== application.id) throw new Error('认证资料与所选用户不一致');
            if ((application.refund_review && !detail.application.refund_review) ||
                (application.refund_resolved && !detail.application.refund_resolved)) throw new Error('退款复核状态已变化');
            setCertificationDetail(detail);
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('获取认证详情失败:', error);
            setCertificationDetailError('认证详情未加载，请重试。');
        } finally {
            if (isCurrent()) setCertificationDetailLoading(false);
        }
    };

    const handleOpenCertification = async () => {
        if (moduleStates.certifications !== 'success') { void loadUserModule('certifications'); return; }
        if (activeCertification) {
            await openCertificationDetail(activeCertification);
            return;
        }
        if (currentCertification) {
            await openCertificationDetail(currentCertification);
            return;
        }
        navigate('/certification');
    };

    const canReviewApplication = (application: CertificationApplication, action: 'approve' | 'reject') =>
        renderedCertificationId === certificationDetailRequestId.current && showCertificationDetailModal &&
        certificationDetail?.application === application && String(application.user_id) === selectedUserIdRef.current &&
        !application.refund_review && application.status === 'pending_review' && (action !== 'approve' || application.aliyun_passed);

    const closeCertification = () => {
        certificationDetailRequestId.current += 1;
        setShowCertificationDetailModal(false);
        setShowReviewModal(false);
        setReviewTarget(null);
    };

    const handleOpenReview = (application: CertificationApplication, action: 'approve' | 'reject') => {
        if (!canReviewApplication(application, action)) return;
        setReviewTarget(application);
        setReviewAction(action);
        setAdminRemark('');
        setShowReviewModal(true);
    };

    const handleSubmitReview = async () => {
        if (!reviewTarget || !selectedUser || !isCurrentUser(String(selectedUser.id)) || String(reviewTarget.user_id) !== String(selectedUser.id)) return;
        if (!canReviewApplication(reviewTarget, reviewAction) || (reviewAction === 'reject' && !adminRemark.trim())) return;
        const requestId = userRequestId.current;
        const isCurrent = () => isCurrentUser(String(selectedUser.id), requestId);
        const actionKey = 'handleSubmitReview:' + selectedUser.id;
        if (actionLocks.current.has(actionKey)) return;
        actionLocks.current.add(actionKey);
        setReviewSubmitting(true);
        try {
            await reviewCertification(String(reviewTarget.id), reviewAction, adminRemark.trim() || undefined);
            if (!isCurrent()) return;
            alert(reviewAction === 'approve' ? '已通过认证' : '已拒绝认证');
            setShowReviewModal(false);
            setShowCertificationDetailModal(false);
            await loadWorkbenchUser(String(selectedUser.id));
        } catch (error: any) {
            if (!isCurrent()) return;
            console.error('提交审核失败:', error);
            alert(error?.message || '提交审核失败');
            if ([400, 404, 409].includes(error?.status)) {
                setShowReviewModal(false);
                setReviewTarget(null);
                void loadUserModule('certifications');
                void openCertificationDetail(reviewTarget);
            }
        } finally {
            actionLocks.current.delete(actionKey);
            if (isCurrent()) setReviewSubmitting(false);
        }
    };

    const pendingItems = useMemo<PendingItem[]>(() => {
        if (!selectedUser) return [];
        const items: PendingItem[] = [];
        if (moduleStates.wechat === 'success' && !enterpriseWechatVerified) {
            items.push({
                key: 'wechat',
                title: '下载权限待核验',
                description: '当前用户还未完成手机号授权验证，可能影响下载高清图。',
                actionLabel: '修正权限',
                tone: 'warning',
                action: () => {
                    void handleOpenEnterpriseWechatModal();
                },
            });
        }
        if (moduleStates.certifications === 'success') {
            for (const app of refundReviews) {
                items.push({
                    key: 'refund-review-' + app.id,
                    title: '认证退款待复核 #' + app.id,
                    description: '该申请对应的资格已冻结，原审核记录已保留。请核对退款凭据。',
                    actionLabel: '查看退款资料',
                    tone: 'danger',
                    action: () => { void openCertificationDetail(app); },
                });
            }
        }
        if (moduleStates.certifications === 'success' && actionableCertification) {
            items.push({
                key: 'certification',
                title: '认证申请待处理',
                description: `${CERT_TYPE_MAP[actionableCertification.type] || '资质认证'}${actionableCertification.status === 'pending_payment' ? '待支付确认。' : '正在等待审核。'}`,
                actionLabel: '去审核',
                tone: 'danger',
                action: () => {
                    void openCertificationDetail(actionableCertification);
                },
            });
        }
        if (userStonesKnown && selectedUser.stones <= 0) {
            items.push({
                key: 'stones',
                title: '灵石余额不足',
                description: '当前灵石余额为 0，若用户反馈无法继续生成，可优先核查充值或补发。',
                actionLabel: '调整灵石',
                tone: 'warning',
                action: handleOpenStonesModal,
            });
        }
        return items.slice(0, 3);
    }, [actionableCertification, refundReviews, enterpriseWechatVerified, selectedUser, moduleStates.wechat, moduleStates.certifications, userStonesKnown]);

    const summaryCards = useMemo(() => {
        if (moduleStates.summary !== 'success') {
            return ['任务摘要', '订单摘要', '会员摘要'].map((title) => ({
                key: title, title,
                value: moduleStates.summary === 'loading' ? '加载中…' : '未加载',
                description: '相关资料未加载，暂时无法判断当前状态。',
                actionLabel: '重新加载摘要',
                disabled: moduleStates.summary === 'loading',
                onClick: () => void loadUserModule('summary'),
            }));
        }
        const recentTasks = workbenchSummary?.recent_tasks || [];
        const recentOrders = workbenchSummary?.recent_orders || [];
        const stoneSummary = workbenchSummary?.stone_summary;
        const membership = workbenchSummary?.membership;
        const failedTaskCount = recentTasks.filter((item) => item.status === 'failed').length;
        const pendingOrderCount = recentOrders.filter((item) => item.status === 'pending').length;
        const latestTask = recentTasks[0];
        const latestOrder = recentOrders[0];
        return [
            {
                key: 'task',
                title: '任务摘要',
                value: failedTaskCount > 0 ? `失败${failedTaskCount}条` : recentTasks.length > 0 ? `最近${recentTasks.length}条` : '暂无任务',
                description: latestTask
                    ? `最近一条：${latestTask.task_type === 'video' ? '视频任务' : formatAiScene(latestTask.scene)} · ${TASK_STATUS_MAP[latestTask.status] || latestTask.status} · ${formatDateTime(latestTask.created_at)}`
                    : '当前用户暂无生成记录。',
                actionLabel: '查看AI任务中心',
                disabled: false,
                onClick: () => navigate('/ai-tasks'),
            },
            {
                key: 'order',
                title: '订单摘要',
                value: pendingOrderCount > 0 ? `待处理${pendingOrderCount}笔` : recentOrders.length > 0 ? `最近${recentOrders.length}笔` : '暂无订单',
                description: latestOrder
                    ? `最近一笔：${ORDER_TYPE_MAP[latestOrder.type] || latestOrder.type} · ${ORDER_STATUS_MAP[latestOrder.status] || latestOrder.status} · ${formatDateTime(latestOrder.created_at)}`
                    : '当前用户暂无订单记录。',
                actionLabel: '查看订单中心',
                disabled: false,
                onClick: () => navigate('/recharge'),
            },
            {
                key: 'membership',
                title: '会员摘要',
                value: membership?.plan_title || '未开通',
                description: membership
                    ? `${MEMBERSHIP_STATUS_MAP[membership.status] || membership.status} · ${membership.is_lifetime ? '长期有效' : `到期时间 ${formatDateTime(membership.expired_at)}`}`
                    : `近30天获得 ${stoneSummary?.recent_gain || 0} 灵石，消耗 ${stoneSummary?.recent_consume || 0} 灵石。`,
                actionLabel: '查看订单中心',
                disabled: false,
                onClick: () => navigate('/recharge'),
            },
        ];
    }, [navigate, workbenchSummary, moduleStates.summary]);

    return (
        <>
            <div className="user-workbench-page">
                <div className="workbench-breadcrumb-row">
                    <button className="link-button" onClick={() => navigate('/users')}>返回用户列表</button>
                    {selectedUser && (
                        <button className="link-button" onClick={() => navigate(`/customer-leads?queue=all&user_id=${selectedUser.id}`)}>
                            查看关联线索
                        </button>
                    )}
                    {selectedUser && (
                        <button className="link-button" onClick={handleCopyUserId}>
                            <FiCopy />
                            复制用户ID
                        </button>
                    )}
                </div>

                {userLoadError ? (
                    <div className="section-card empty-panel" role="alert">
                        <p>{userLoadError}</p>
                        <button className="btn-secondary" onClick={() => void loadWorkbenchUser(selectedUserIdRef.current)}>重新加载用户</button>
                    </div>
                ) : null}
                {!selectedUser && !loading && !userLoadError && (
                    <div className="section-card entry-guidance-card">
                        <div className="empty-hero-icon">
                            <FiUser />
                        </div>
                        <div className="entry-guidance-content">
                            <h3>选择用户</h3>
                            <div className="entry-guidance-actions">
                                <button className="btn-secondary" onClick={() => navigate('/dashboard')}>返回总控台</button>
                                <button className="btn-primary" onClick={() => navigate('/users')}>进入用户账号</button>
                            </div>
                        </div>
                    </div>
                )}

                <MobileFold label="切换用户" disabled={!selectedUser}>
                <div className="section-card search-panel">
                    <div className="section-head compact">
                        <div>
                            <h2>{selectedUser ? '切换用户' : '查找用户'}</h2>
                        </div>
                    </div>
                    <div className="search-row">
                        <div className="workbench-search-box">
                            <FiSearch className="search-icon" />
                            <input
                                value={searchKeyword}
                                onChange={(e) => setSearchKeyword(e.target.value)}
                                onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                        void handleSearch();
                                    }
                                }}
                                placeholder="手机号、用户名、昵称、企微或用户ID"
                                className="workbench-search-input"
                            />
                        </div>
                        <button className="btn-primary" onClick={() => void handleSearch()} disabled={searching}>
                            {searching ? '搜索中...' : '搜索'}
                        </button>
                    </div>
                    {recentUsers.length > 0 && (
                        <div className="recent-users-row">
                            <span className="recent-users-label">最近访问</span>
                            <div className="recent-users-list">
                                {recentUsers.map((item) => (
                                    <button
                                        key={item.id}
                                        className="recent-user-chip"
                                        onClick={() => void loadWorkbenchUser(item.id)}
                                    >
                                        {recentUserLabel(item)}
                                    </button>
                                ))}
                            </div>
                        </div>
                    )}
                    {searchResults.length > 0 && (
                        <div className="search-results-list">
                            {searchResults.map((user) => (
                                <button
                                    key={user.id}
                                    className="search-result-item"
                                    onClick={() => void loadWorkbenchUser(String(user.id))}
                                >
                                    <div className="search-result-main">
                                        <strong>{getUserDisplayName(user)}</strong>
                                        <span>ID {user.id}</span>
                                    </div>
                                    <div className="search-result-meta">
                                        <span>{visibleUsername(user.username)}</span>
                                        <FiChevronRight />
                                    </div>
                                </button>
                            ))}
                        </div>
                    )}
                </div>
                </MobileFold>

                {!selectedUser ? (
                    <div className="section-card empty-panel compact-empty-panel">
                        <h3>{loading ? '正在加载所选用户…' : userLoadError ? '用户资料未加载' : '尚未选择用户'}</h3>
                    </div>
                ) : (
                    <>
                        <div className="section-card user-main-card">
                            <div className="user-main-left">
                                <div className="user-avatar-large">
                                    {selectedUser.avatar ? <img src={selectedUser.avatar} alt={getUserDisplayName(selectedUser)} /> : getUserAvatarText(selectedUser)}
                                </div>
                                <div className="user-main-info">
                                    <div className="user-main-title-row">
                                        <h2>{getUserDisplayName(selectedUser)}</h2>
                                        <span className="user-main-id">ID {selectedUser.id}</span>
                                    </div>
                                    <div className="user-main-meta">
                                        <span>{USER_TYPE_MAP[selectedUser.user_type || ''] || '普通用户'}</span>
                                        <span>{formatDateTime(selectedUser.created_at)} 注册</span>
                                        <span>{formatDateTime(selectedUser.updated_at)} 最近更新</span>
                                    </div>
                                    <div className="status-tag-list">
                                        <span className="status-tag warm">
                                            <FiZap />
                                            灵石 {userStonesKnown ? selectedUser.stones : '未加载'}
                                        </span>
                                        <span className={`status-tag ${enterpriseWechatVerified ? 'success' : 'warning'}`}>
                                            {enterpriseWechatVerified ? <FiCheckCircle /> : <FiClock />}
                                            {moduleStates.wechat !== 'success' ? '下载权限未加载' : enterpriseWechatVerified ? '企微已验证' : '下载权限待核验'}
                                        </span>
                                        <span className={`status-tag ${activeCertification?.status === 'pending_review' || activeCertification?.status === 'pending_payment' ? 'danger' : activeCertification ? 'success' : 'neutral'}`}>
                                            {activeCertification?.status === 'pending_review' || activeCertification?.status === 'pending_payment' ? <FiAlertCircle /> : <FiShield />}
                                            {moduleStates.certifications !== 'success' ? '认证资料未加载' : activeCertification
                                                    ? CERT_STATUS_MAP[activeCertification.status] || activeCertification.status
                                                    : inactiveStatus}
                                        </span>
                                        {visibleUsername(selectedUser.username) ? (
                                            <span className="status-tag neutral">
                                                <FiUser />
                                                {selectedUser.username}
                                            </span>
                                        ) : null}
                                    </div>
                                </div>
                            </div>
                            <div className="user-main-right">
                                <button className="btn-secondary" onClick={() => void handleRefresh()} disabled={loading}>
                                    <FiRefreshCw />
                                    刷新数据
                                </button>
                            </div>
                        </div>

                        <UserWorkbenchAuthorizationCard key={selectedUser.id} user={selectedUser} />

                        {(['wechat', 'certifications', 'summary'] as UserModuleKey[]).filter((module) => moduleStates[module] === 'error').map((module) => (
                            <div key={module} className="section-card" role="alert">
                                <p>{USER_MODULE_LABELS[module]}未加载，暂时无法判断。其他已加载资料仍可查看。</p>
                                <button className="btn-secondary" onClick={() => void loadUserModule(module)}>重新加载{USER_MODULE_LABELS[module]}</button>
                            </div>
                        ))}
                        <div className="content-grid">
                            <div className="content-main">
                                <div className="section-card">
                                    <div className="section-head">
                                        <div>
                                            <h3>当前待处理事项</h3>
                                        </div>
                                    </div>
                                    {pendingItems.length === 0 ? (
                                        <div className="empty-inline success-state">
                                            <FiCheckCircle />
                                            {moduleStates.wechat === 'success' && moduleStates.certifications === 'success' && moduleStates.summary === 'success' && userStonesKnown ? '当前没有紧急待处理事项。' : '部分资料尚未加载，暂时无法判断全部待处理事项。'}
                                        </div>
                                    ) : (
                                        <div className="pending-list">
                                            {pendingItems.map((item, index) => (
                                                <div key={item.key} className={`pending-item ${item.tone}`}>
                                                    <div className="pending-item-index">{index + 1}</div>
                                                    <div className="pending-item-content">
                                                        <div className="pending-item-title">{item.title}</div>
                                                        <div className="pending-item-desc">{item.description}</div>
                                                    </div>
                                                    <button className="btn-inline" onClick={item.action}>
                                                        {item.actionLabel}
                                                    </button>
                                                </div>
                                            ))}
                                        </div>
                                    )}
                                </div>

                                <div className="summary-grid">
                                    {summaryCards.map((card) => (
                                        <div key={card.key} className="section-card summary-card">
                                            <div className="summary-card-title">{card.title}</div>
                                            <div className="summary-card-value">{card.value}</div>
                                            <div className="summary-card-desc">{card.description}</div>
                                            <button
                                                className="btn-link-action"
                                                onClick={card.onClick}
                                                disabled={card.disabled}
                                            >
                                                {card.actionLabel}
                                                {!card.disabled && <FiExternalLink />}
                                            </button>
                                        </div>
                                    ))}
                                </div>

                                <div className="detail-tab-row">
                                    <button className={`detail-tab-button ${activeDetailTab === 'membership' ? 'active' : ''}`} onClick={() => setActiveDetailTab('membership')}>会员信息</button>
                                    <button className={`detail-tab-button ${activeDetailTab === 'orders' ? 'active' : ''}`} onClick={() => setActiveDetailTab('orders')}>最近订单</button>
                                    <button className={`detail-tab-button ${activeDetailTab === 'tasks' ? 'active' : ''}`} onClick={() => setActiveDetailTab('tasks')}>最近任务</button>
                                    <button className={`detail-tab-button ${activeDetailTab === 'stones' ? 'active' : ''}`} onClick={() => setActiveDetailTab('stones')}>灵石流水</button>
                                    <button className={`detail-tab-button ${activeDetailTab === 'risk' ? 'active' : ''}`} onClick={() => setActiveDetailTab('risk')}>风险信息</button>
                                </div>

                                {moduleStates.summary !== 'success' ? (
                                    <div className="section-card detail-section-card">
                                        <p>{moduleStates.summary === 'loading' ? '相关资料加载中…' : '相关资料未加载，无法查看金额、灵石流水、会员权益或风险状态。'}</p>
                                        <button className="btn-secondary" disabled={moduleStates.summary === 'loading'} onClick={() => void loadUserModule('summary')}>重新加载详情资料</button>
                                    </div>
                                ) : <>
                                {activeDetailTab === 'membership' && (
                                    <div className="section-card detail-section-card">
                                        <div className="section-head compact">
                                            <div>
                                                <h3>会员信息</h3>
                                            </div>
                                        </div>
                                        {workbenchSummary?.membership ? (
                                            <div className="detail-list">
                                                <div className="detail-list-row"><span>会员计划</span><strong>{workbenchSummary.membership.plan_title}</strong></div>
                                                <div className="detail-list-row"><span>当前状态</span><strong>{MEMBERSHIP_STATUS_MAP[workbenchSummary.membership.status] || workbenchSummary.membership.status}</strong></div>
                                                <div className="detail-list-row"><span>下载权限</span><strong>{workbenchSummary.membership.template_download_enabled ? '已开启' : '未开启'}</strong></div>
                                                <div className="detail-list-row"><span>来源订单</span><strong>{workbenchSummary.membership.source_order_no || '暂无'}</strong></div>
                                                <div className="detail-list-row"><span>有效期</span><strong>{workbenchSummary.membership.is_lifetime ? '长期有效' : formatDateTime(workbenchSummary.membership.expired_at)}</strong></div>
                                            </div>
                                        ) : (
                                            <div className="empty-inline">当前用户还没有会员记录。</div>
                                        )}
                                    </div>
                                )}

                                {activeDetailTab === 'orders' && (
                                    <div className="section-card detail-section-card">
                                        <div className="section-head compact">
                                            <div>
                                                <h3>最近订单</h3>
                                            </div>
                                        </div>
                                        {(workbenchSummary?.recent_orders || []).length === 0 ? (
                                            <div className="empty-inline">当前用户暂无订单记录。</div>
                                        ) : (
                                            <div className="mini-record-list">
                                                {(workbenchSummary?.recent_orders || []).map((item) => (
                                                    <div key={item.id} className="mini-record-item">
                                                        <div className="mini-record-main">
                                                            <strong>{item.title || item.order_no}</strong>
                                                            <span>{ORDER_TYPE_MAP[item.type] || item.type} · {ORDER_STATUS_MAP[item.status] || item.status}</span>
                                                        </div>
                                                        <div className="mini-record-side">
                                                            <strong>{formatOrderAmount(item.amount)}</strong>
                                                            <span>{formatDateTime(item.created_at)}</span>
                                                        </div>
                                                    </div>
                                                ))}
                                            </div>
                                        )}
                                    </div>
                                )}

                                {activeDetailTab === 'tasks' && (
                                    <div className="section-card detail-section-card">
                                        <div className="section-head compact">
                                            <div>
                                                <h3>最近任务</h3>
                                            </div>
                                        </div>
                                        {(workbenchSummary?.recent_tasks || []).length === 0 ? (
                                            <div className="empty-inline">当前用户暂无任务记录。</div>
                                        ) : (
                                            <div className="mini-record-list">
                                                {(workbenchSummary?.recent_tasks || []).map((item) => (
                                                    <div key={item.task_no} className="mini-record-item">
                                                        <div className="mini-record-main">
                                                            <strong>{item.task_type === 'video' ? '视频任务' : formatAiScene(item.scene)}</strong>
                                                            <span title={item.task_no}>{TASK_STATUS_MAP[item.status] || item.status} · 任务 {shortCode(item.task_no)}</span>
                                                            {item.error_message ? <em>{item.error_message}</em> : null}
                                                        </div>
                                                        <div className="mini-record-side">
                                                            <strong>{item.stones_used} 灵石</strong>
                                                            <span>{formatDateTime(item.created_at)}</span>
                                                        </div>
                                                    </div>
                                                ))}
                                            </div>
                                        )}
                                    </div>
                                )}

                                {activeDetailTab === 'stones' && (
                                    <div className="section-card detail-section-card">
                                        <div className="section-head compact">
                                            <div>
                                                <h3>灵石流水</h3>
                                            </div>
                                        </div>
                                        <div className="stone-overview-grid">
                                            <div className="stone-overview-card"><span>当前灵石</span><strong>{workbenchSummary?.stone_summary.current_stones ?? selectedUser.stones ?? 0}</strong></div>
                                            <div className="stone-overview-card"><span>近30天获得</span><strong>{workbenchSummary?.stone_summary.recent_gain || 0}</strong></div>
                                            <div className="stone-overview-card"><span>近30天消耗</span><strong>{workbenchSummary?.stone_summary.recent_consume || 0}</strong></div>
                                            <div className="stone-overview-card"><span>累计签到获得</span><strong>{workbenchSummary?.stone_summary.checkin_total || 0}</strong></div>
                                        </div>
                                        {(workbenchSummary?.stone_records || []).length === 0 ? (
                                            <div className="empty-inline">当前用户暂无灵石流水。</div>
                                        ) : (
                                            <div className="mini-record-list compact">
                                                {(workbenchSummary?.stone_records || []).map((item) => (
                                                    <div key={item.id} className="mini-record-item">
                                                        <div className="mini-record-main">
                                                            <strong>{STONE_TYPE_MAP[item.type] || item.type}</strong>
                                                            <span>{item.scene_desc || item.remark || '暂无说明'}</span>
                                                        </div>
                                                        <div className="mini-record-side">
                                                            <strong>{formatStoneRecordAmount({ amount: item.amount, type: item.type })}</strong>
                                                            <span>{formatDateTime(item.created_at)}</span>
                                                        </div>
                                                    </div>
                                                ))}
                                            </div>
                                        )}
                                    </div>
                                )}

                                {activeDetailTab === 'risk' && (
                                    <div className="section-card detail-section-card">
                                        <div className="section-head compact">
                                            <div>
                                                <h3>设备与风险信息</h3>
                                            </div>
                                        </div>
                                        <div className="risk-card-header">
                                            <strong>当前风险等级</strong>
                                            <span className={`risk-level-pill ${workbenchSummary?.device_risk?.risk_level || 'low'}`}>
                                                {moduleStates.summary !== 'success' ? '风险信息未加载' : RISK_LEVEL_MAP[workbenchSummary?.device_risk?.risk_level || 'low']}
                                            </span>
                                        </div>
                                        {(workbenchSummary?.device_risk?.risk_tags || []).length > 0 ? (
                                            <div className="risk-tag-list">
                                                {(workbenchSummary?.device_risk?.risk_tags || []).map((tag) => (
                                                    <span key={tag} className="risk-tag">{RISK_TAG_MAP[tag] || tag}</span>
                                                ))}
                                            </div>
                                        ) : (
                                            <div className="empty-inline success-state">当前没有明显设备风险标签。</div>
                                        )}
                                        <div className="detail-list">
                                            <div className="detail-list-row"><span>设备标识</span><strong>{formatDeviceText(workbenchSummary?.device_risk?.device_id)}</strong></div>
                                            <div className="detail-list-row"><span>首次绑定时间</span><strong>{formatDateTime(workbenchSummary?.device_risk?.device_bind_time)}</strong></div>
                                            <div className="detail-list-row"><span>最近换绑时间</span><strong>{formatDateTime(workbenchSummary?.device_risk?.last_device_change_time)}</strong></div>
                                            <div className="detail-list-row"><span>同设备账号数</span><strong>{workbenchSummary?.device_risk?.same_device_account_count || 0}</strong></div>
                                            <div className="detail-list-row"><span>密码状态</span><strong>{moduleStates.summary !== 'success' ? '未加载' : workbenchSummary?.device_risk?.has_password ? '已设置' : '未设置'}</strong></div>
                                        </div>
                                        {(workbenchSummary?.device_risk?.same_device_other_users || []).length > 0 && (
                                            <div className="risk-peer-list">
                                                {(workbenchSummary?.device_risk?.same_device_other_users || []).map((item) => (
                                                    <div key={item.user_id} className="risk-peer-row">
                                                        <div className="risk-peer-main">
                                                            <strong>{formatUserName(item, item.user_id)}</strong>
                                                            <span>ID {item.user_id}{visibleUsername(item.username) ? ` · ${item.username}` : ''}</span>
                                                        </div>
                                                        <button className="btn-inline" onClick={() => void handleOpenRelatedUser(item.user_id)}>切到该用户</button>
                                                    </div>
                                                ))}
                                            </div>
                                        )}
                                        <div className="risk-action-row">
                                            <button className="btn-secondary" onClick={() => navigate('/risk-control')}>进入风控台</button>
                                        </div>
                                    </div>
                                )}
                                </>}
                            </div>

                            <div className="content-side">
                                <div className="section-card">
                                    <div className="section-head compact">
                                        <div>
                                            <h3>高频操作</h3>
                                        </div>
                                    </div>
                                    <div className="action-grid">
                                        <button className="action-button primary" onClick={handleOpenStonesModal} disabled={!userStonesKnown}>
                                            <FiZap />
                                            <span>调整灵石</span>
                                        </button>
                                        <button className="action-button" onClick={() => void handleOpenEnterpriseWechatModal()}>
                                            <FiShield />
                                            <span>修正下载权限</span>
                                        </button>
                                        <button className="action-button" onClick={() => void handleOpenCertification()}>
                                            <FiUser />
                                            <span>查看认证</span>
                                        </button>
                                        <button className="action-button" onClick={() => navigate('/recharge')}>
                                            <FiExternalLink />
                                            <span>查看订单中心</span>
                                        </button>
                                    </div>
                                </div>

                                <div className="section-card">
                                    <div className="section-head compact">
                                        <div>
                                            <h3>账号与安全</h3>
                                        </div>
                                    </div>
                                    <div className="account-security-list">
                                        <div className="account-security-row">
                                            <span>登录用户名</span>
                                            <strong>{selectedUser.username || '未设置'}</strong>
                                        </div>
                                        <div className="account-security-row">
                                            <span>登录密码</span>
                                            <strong>{moduleStates.summary !== 'success' ? '未加载' : workbenchSummary?.device_risk?.has_password ? '已设置' : '未设置'}</strong>
                                        </div>
                                        <div className="account-security-row">
                                            <span>手机号授权状态</span>
                                            <strong>{moduleStates.wechat !== 'success' ? '未加载' : enterpriseWechatVerified && enterpriseWechatContact ? `${enterpriseWechatContact}（已授权）` : '未授权'}</strong>
                                        </div>
                                        <div className="account-security-row align-start">
                                            <span>账号风险提示</span>
                                            <div className="account-security-risk-block">
                                                <span className={`risk-level-pill ${workbenchSummary?.device_risk?.risk_level || 'low'}`}>
                                                    {moduleStates.summary !== 'success' ? '风险信息未加载' : RISK_LEVEL_MAP[workbenchSummary?.device_risk?.risk_level || 'low']}
                                                </span>
                                                {(workbenchSummary?.device_risk?.risk_tags || []).length > 0 ? (
                                                    <div className="account-security-risk-tags">
                                                        {(workbenchSummary?.device_risk?.risk_tags || []).map((tag) => (
                                                            <span key={tag} className="risk-tag">{RISK_TAG_MAP[tag] || tag}</span>
                                                        ))}
                                                    </div>
                                                ) : (
                                                    <span className="account-security-risk-empty">{moduleStates.summary !== 'success' ? '风险信息未加载，暂时无法判断' : '当前没有明显风险标签'}</span>
                                                )}
                                            </div>
                                        </div>
                                    </div>
                                    <div className="account-security-actions">
                                        <button className="btn-primary" onClick={handleOpenAccountSecurityModal}>
                                            修改用户名 / 重置密码
                                        </button>
                                        <button className="btn-secondary" onClick={() => void handleOpenEnterpriseWechatModal()}>
                                            修正手机号授权
                                        </button>
                                        <button className="btn-secondary" onClick={() => setActiveDetailTab('risk')}>
                                            查看完整风险详情
                                        </button>
                                    </div>
                                </div>

                            </div>
                        </div>
                    </>
                )}

                {showAccountSecurityModal && selectedUser && (
                    <div className="modal-overlay" onClick={() => setShowAccountSecurityModal(false)}>
                        <div className="modal-content" onClick={(e) => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3>账号与安全</h3>
                                <button className="modal-close" onClick={() => setShowAccountSecurityModal(false)}>
                                    ✕
                                </button>
                            </div>
                            <div className="modal-body">
                                <div className="account-security-form">
                                    <div className="summary-banner">
                                        <div className="summary-banner-row">
                                            <span>用户：{getUserDisplayName(selectedUser)}</span>
                                            <span className={`risk-level-pill ${workbenchSummary?.device_risk?.risk_level || 'low'}`}>
                                                {moduleStates.summary !== 'success' ? '风险信息未加载' : RISK_LEVEL_MAP[workbenchSummary?.device_risk?.risk_level || 'low']}
                                            </span>
                                        </div>
                                        <div className="summary-banner-meta">用户ID：{selectedUser.id}</div>
                                        <div className="summary-banner-meta">手机号授权：{moduleStates.wechat !== 'success' ? '未加载' : enterpriseWechatVerified && enterpriseWechatContact ? enterpriseWechatContact : '未授权'}</div>
                                    </div>
                                    <div className="form-group">
                                        <label>登录用户名</label>
                                        <input
                                            className="form-input"
                                            value={accountUsername}
                                            onChange={(e) => setAccountUsername(e.target.value)}
                                            placeholder="请输入登录用户名"
                                        />
                                    </div>
                                    <div className="form-group">
                                        <label>新密码</label>
                                        <input
                                            type="password"
                                            className="form-input"
                                            value={accountPassword}
                                            onChange={(e) => setAccountPassword(e.target.value)}
                                            placeholder="留空则不修改密码"
                                        />
                                    </div>
                                    <div className="form-group">
                                        <label>确认新密码</label>
                                        <input
                                            type="password"
                                            className="form-input"
                                            value={accountPasswordConfirm}
                                            onChange={(e) => setAccountPasswordConfirm(e.target.value)}
                                            placeholder="再次输入新密码"
                                        />
                                    </div>
                                    <div className="account-security-hint">
                                        如只需修改用户名，可将新密码留空；如需重置登录密码，请输入两次一致的新密码。
                                    </div>
                                </div>
                            </div>
                            <div className="modal-footer">
                                <button className="btn-secondary" onClick={() => setShowAccountSecurityModal(false)}>
                                    取消
                                </button>
                                <button className="btn-primary" onClick={handleAccountSecuritySubmit} disabled={accountSecuritySaving}>
                                    {accountSecuritySaving ? '保存中...' : '保存账号与安全信息'}
                                </button>
                            </div>
                        </div>
                    </div>
                )}

                {showCertificationDetailModal && (
                    <div className="modal-overlay" onClick={closeCertification}>
                        <div className="modal-content detail-modal" onClick={(e) => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3>认证详情</h3>
                                <button className="modal-close" onClick={closeCertification}>
                                    ✕
                                </button>
                            </div>
                            <div className="modal-body">
                                {certificationDetailLoading ? (
                                    <div className="empty-inline">正在加载认证详情...</div>
                                ) : certificationDetailError ? (
                                    <div className="empty-inline" role="alert">
                                        <p>{certificationDetailError}</p>
                                        <button className="btn-secondary" onClick={() => certificationDetailTarget && void openCertificationDetail(certificationDetailTarget)}>重新加载认证详情</button>
                                    </div>
                                ) : certificationDetail ? (
                                    <div className="detail-info-list">
                                        <div className="info-row">
                                            <span className="info-label">认证类型</span>
                                            <span className="info-value">{CERT_TYPE_MAP[certificationDetail.application.type] || certificationDetail.application.type}</span>
                                        </div>
                                        <div className="info-row">
                                            <span className="info-label">状态</span>
                                            <span className={`status-pill ${certificationDetail.application.status}`}>
                                                {CERT_STATUS_MAP[certificationDetail.application.status] || certificationDetail.application.status}
                                            </span>
                                        </div>
                                        <div className="info-row">
                                            <span className="info-label">真实姓名</span>
                                            <span className="info-value">{certificationDetail.application.real_name || '-'}</span>
                                        </div>
                                        <div className="info-row">
                                            <span className="info-label">企业名称</span>
                                            <span className="info-value">{certificationDetail.application.company_name || '-'}</span>
                                        </div>
                                        <div className="info-row">
                                            <span className="info-label">阿里云核验</span>
                                            <span className="info-value">
                                                {certificationDetail.application.aliyun_passed ? '通过' : '未通过'}
                                                {certificationDetail.application.aliyun_msg ? `（${certificationDetail.application.aliyun_msg}）` : ''}
                                            </span>
                                        </div>
                                        <div className="info-row full">
                                            <span className="info-label">补充说明</span>
                                            <span className="info-value">{certificationDetail.application.extra_docs_remark || '暂无说明'}</span>
                                        </div>
                                        <div className="info-row">
                                            <span className="info-label">申请时间</span>
                                            <span className="info-value">{formatDateTime(certificationDetail.application.created_at)}</span>
                                        </div>
                                        {certificationDetail.application.admin_remark && (
                                            <div className="info-row full">
                                                <span className="info-label">审核备注</span>
                                                <span className="info-value">{certificationDetail.application.admin_remark}</span>
                                            </div>
                                        )}
                                        {certificationDetail.application.refund_review && (
                                            <div className="info-row full">
                                                <span className="info-label">{certificationDetail.application.refund_resolved ? '退款已结案' : '退款待复核'}</span>
                                                <span className="info-value">{certificationDetail.application.refund_resolved
                                                    ? '原资格仍冻结，其他有效资格不受影响。' + (certificationDetail.application.refund_resolution_note || '')
                                                    : '本申请对应的资格已冻结，其他有效资格不受影响。请在认证管理中核对原审批与退款凭据。'}</span>
                                            </div>
                                        )}
                                        {!certificationDetail.application.refund_review && certificationDetail.application.status === 'pending_review' && (
                                            <div className="detail-actions">
                                                <button
                                                    className="btn-primary"
                                                    onClick={() => handleOpenReview(certificationDetail.application, 'approve')}
                                                    disabled={!certificationDetail.application.aliyun_passed}
                                                >
                                                    通过认证
                                                </button>
                                                <button
                                                    className="btn-danger"
                                                    onClick={() => handleOpenReview(certificationDetail.application, 'reject')}
                                                >
                                                    拒绝认证
                                                </button>
                                            </div>
                                        )}
                                    </div>
                                ) : (
                                    <div className="empty-inline">暂无认证详情</div>
                                )}
                            </div>
                            <div className="modal-footer">
                                <button className="btn-secondary" onClick={closeCertification}>
                                    关闭
                                </button>
                            </div>
                        </div>
                    </div>
                )}

                {showReviewModal && reviewTarget && (
                    <div className="modal-overlay" onClick={() => setShowReviewModal(false)}>
                        <div className="modal-content" onClick={(e) => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3>{reviewAction === 'approve' ? '通过认证' : '拒绝认证'}</h3>
                                <button className="modal-close" onClick={() => setShowReviewModal(false)}>
                                    ✕
                                </button>
                            </div>
                            <div className="modal-body">
                                <p className="review-hint">
                                    当前处理：{CERT_TYPE_MAP[reviewTarget.type] || reviewTarget.type}（用户ID：{reviewTarget.user_id}）
                                </p>
                                <div className="form-group">
                                    <label>审核备注</label>
                                    <textarea
                                        className="form-input"
                                        rows={3}
                                        value={adminRemark}
                                        onChange={(e) => setAdminRemark(e.target.value)}
                                        placeholder="填写审核意见或拒绝原因"
                                    />
                                </div>
                            </div>
                            <div className="modal-footer">
                                <button className="btn-secondary" onClick={() => setShowReviewModal(false)}>
                                    取消
                                </button>
                                <button
                                    className={reviewAction === 'approve' ? 'btn-primary' : 'btn-danger'}
                                    onClick={handleSubmitReview}
                                    disabled={reviewSubmitting || (reviewAction === 'reject' && !adminRemark.trim())}
                                >
                                    {reviewSubmitting ? '提交中...' : reviewAction === 'approve' ? '通过' : '拒绝'}
                                </button>
                            </div>
                        </div>
                    </div>
                )}

                {showEnterpriseWechatModal && selectedUser && (
                    <div className="modal-overlay" onClick={() => setShowEnterpriseWechatModal(false)}>
                        <div className="modal-content" onClick={(e) => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3>修正下载权限</h3>
                                <button className="modal-close" onClick={() => setShowEnterpriseWechatModal(false)}>
                                    ✕
                                </button>
                            </div>
                            <div className="modal-body">
                                {enterpriseWechatLoading ? (
                                    <div className="empty-inline">正在加载授权状态...</div>
                                ) : enterpriseWechatError ? (
                                    <div className="empty-inline" role="alert">
                                        <p>{enterpriseWechatError}</p>
                                        <button className="btn-secondary" onClick={() => void handleOpenEnterpriseWechatModal()}>重新加载授权资料</button>
                                    </div>
                                ) : (
                                    <div className="enterprise-wechat-form">
                                        <div className="summary-banner">
                                            <div className="summary-banner-row">
                                                <span>用户：{getUserDisplayName(selectedUser)}</span>
                                                <span className={`status-pill ${enterpriseWechatVerified ? 'approved' : 'pending_review'}`}>
                                                    {enterpriseWechatVerified ? '已授权' : '待授权'}
                                                </span>
                                            </div>
                                            <div className="summary-banner-meta">用户ID：{selectedUser.id}</div>
                                            <div className="summary-banner-meta">授权时间：{enterpriseWechatVerifiedAtText || '暂无'}</div>
                                        </div>
                                        <div className="form-group">
                                            <label>授权状态</label>
                                            <div className="mode-toggle">
                                                <button
                                                    className={`mode-btn ${!enterpriseWechatVerified ? 'active' : ''}`}
                                                    onClick={() => setEnterpriseWechatVerified(false)}
                                                >
                                                    待授权
                                                </button>
                                                <button
                                                    className={`mode-btn ${enterpriseWechatVerified ? 'active' : ''}`}
                                                    onClick={() => setEnterpriseWechatVerified(true)}
                                                >
                                                    已授权
                                                </button>
                                            </div>
                                        </div>
                                        <div className="form-group">
                                            <label>授权手机号</label>
                                            <input
                                                className="form-input"
                                                value={enterpriseWechatContact}
                                                onChange={(e) => setEnterpriseWechatContact(e.target.value)}
                                                placeholder="请输入用户授权后的手机号"
                                            />
                                        </div>
                                    </div>
                                )}
                            </div>
                            <div className="modal-footer">
                                <button className="btn-secondary" onClick={() => setShowEnterpriseWechatModal(false)}>
                                    取消
                                </button>
                                <button
                                    className="btn-primary"
                                    onClick={handleEnterpriseWechatSubmit}
                                    disabled={enterpriseWechatLoading || enterpriseWechatSaving || !!enterpriseWechatError}
                                >
                                    {enterpriseWechatSaving ? '保存中...' : '保存权限状态'}
                                </button>
                            </div>
                        </div>
                    </div>
                )}

                {showStonesModal && selectedUser && (
                    <div className="modal-overlay" onClick={() => setShowStonesModal(false)}>
                        <div className="modal-content" onClick={(e) => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3>调整灵石</h3>
                                <button className="modal-close" onClick={() => setShowStonesModal(false)}>
                                    ✕
                                </button>
                            </div>
                            <div className="modal-body">
                                <div className="stones-form">
                                    <div className="summary-banner">
                                        <div className="summary-banner-row">
                                            <span>用户：{getUserDisplayName(selectedUser)}</span>
                                            <span className="highlight-number">当前灵石 {userStonesKnown ? selectedUser.stones : '未加载'}</span>
                                        </div>
                                    </div>
                                    <div className="form-group">
                                        <label>操作类型</label>
                                        <div className="mode-toggle">
                                            <button
                                                className={`mode-btn ${stonesMode === 'adjust' ? 'active' : ''}`}
                                                onClick={() => setStonesMode('adjust')}
                                            >
                                                增减灵石
                                            </button>
                                            <button
                                                className={`mode-btn ${stonesMode === 'set' ? 'active' : ''}`}
                                                onClick={() => setStonesMode('set')}
                                            >
                                                直接设置余额
                                            </button>
                                        </div>
                                    </div>
                                    {stonesMode === 'adjust' && (
                                        <div className="form-group">
                                            <label>快捷调整</label>
                                            <div className="quick-buttons">
                                                <button className="quick-btn add" onClick={() => handleQuickAdjust(100)}>+100</button>
                                                <button className="quick-btn add" onClick={() => handleQuickAdjust(500)}>+500</button>
                                                <button className="quick-btn add" onClick={() => handleQuickAdjust(1000)}>+1000</button>
                                                <button className="quick-btn minus" onClick={() => handleQuickAdjust(-100)}>-100</button>
                                                <button className="quick-btn minus" onClick={() => handleQuickAdjust(-500)}>-500</button>
                                            </div>
                                        </div>
                                    )}
                                    <div className="form-group">
                                        <label>
                                            {stonesMode === 'set' ? '新余额（上限 100000）' : '调整数量（正数增加，负数扣除；单次上限 10000）'}
                                        </label>
                                        <input
                                            type="number"
                                            className="form-input"
                                            value={stonesValue}
                                            onChange={(e) => setStonesValue(e.target.value)}
                                            placeholder={stonesMode === 'set' ? '请输入新的灵石余额' : '正数增加，负数扣除'}
                                        />
                                    </div>
                                    {stonesMode === 'adjust' && stonesValue && !Number.isNaN(parseInt(stonesValue, 10)) && (
                                        <div className="preview-result">
                                            预计修改后余额：
                                            <strong>{(selectedUser.stones || 0) + parseInt(stonesValue, 10)}</strong>
                                        </div>
                                    )}
                                    <div className="form-group">
                                        <label>备注</label>
                                        <input
                                            className="form-input"
                                            value={stonesRemark}
                                            onChange={(e) => setStonesRemark(e.target.value)}
                                            placeholder="请输入备注，例如补偿、活动奖励等"
                                        />
                                    </div>
                                </div>
                            </div>
                            <div className="modal-footer">
                                <button className="btn-secondary" onClick={() => setShowStonesModal(false)}>
                                    取消
                                </button>
                                <button className="btn-primary" onClick={handleStonesSubmit} disabled={stonesLoading || !stonesValue}>
                                    {stonesLoading ? '处理中...' : '确认修改'}
                                </button>
                            </div>
                        </div>
                    </div>
                )}
            </div>
        </>
    );
};

export default UserWorkbench;
