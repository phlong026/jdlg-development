"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/my/my.ts
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const asset_1 = require("../../utils/asset");
const avatar_review_1 = require("../../utils/avatar-review");
const shareMaterials = require('../../utils/tracking/materials');
const phase3API = require('../../utils/phase3-api');
// API基础地址
const API_BASE_URL = 'https://api.jiadilingguang.com'; // 根据实际情况修改
const PAGE_BACKGROUND_TOP = '#e6daca';
const PAGE_BACKGROUND_BOTTOM = '#ece4d9';
const CERTIFICATION_REFRESH_INTERVAL = 10000;
function admitsOrganizationManager(organization) {
    return organization?.allowed === true && organization.role === 'boss'
        && organization.organization_management === true && Number(organization.organization_id) > 0;
}
function hasCertifiedDesignerAccess(options) {
    return !!options.hasLoginToken
        && options.certStatus === 'approved'
        && (options.certDesignerAccess ?? (options.certType === 'designer' && options.certIdentityType === '设计师'));
}
// 格式化灵石显示：只保留前 6 位，后面加 ...
function formatStonesDisplay(stones) {
    const s = String(stones);
    if (s.length <= 6)
        return s;
    return s.slice(0, 6) + '...';
}
function getFirstDisplayValue(source, keys) {
    if (!source)
        return '';
    for (const key of keys) {
        const value = source[key];
        if (value !== undefined && value !== null && String(value).trim() !== '') {
            return String(value).trim();
        }
    }
    return '';
}
function buildDefaultVipDisplays(hasLoginToken) {
    if (hasLoginToken) {
        return {
            vipLevelShortDisplay: '普通',
            vipLevelText: '普通会员',
            vipLevelIsFallback: true,
        };
    }
    return {
        vipLevelShortDisplay: '--',
        vipLevelText: '非会员',
        vipLevelIsFallback: true,
    };
}
function resolveVipDisplays(hasLoginToken, ...sources) {
    let raw = '';
    for (const source of sources) {
        raw = getFirstDisplayValue(source, ['vip_level', 'vipLevel', 'member_level', 'memberLevel', 'level']);
        if (raw) {
            break;
        }
    }
    if (!raw || raw === '--') {
        return buildDefaultVipDisplays(hasLoginToken);
    }
    const shortDisplay = raw.replace(/[^0-9]/g, '') || raw;
    const fullDisplay = /^VIP/i.test(raw) ? raw : `VIP ${raw.includes('级') ? raw : `${raw}级`}`;
    return {
        vipLevelShortDisplay: shortDisplay,
        vipLevelText: fullDisplay,
        vipLevelIsFallback: false,
    };
}
function buildCommonMenuItems() {
    const items = [
        { action: 'favorite', label: '我的收藏', icon: 'star', meta: '已保存的内容' },
        { action: 'buildingCodeDocs', label: '规范资料', icon: 'file', meta: '全站问答' },
        { action: 'project', label: '生成记录', icon: 'file', meta: '各类AI成果' },
    ];
    return items;
}
function certificationMeta(hasLoginToken, certStatus = '') {
    if (!hasLoginToken)
        return '登录后查看';
    return {
        approved: '已通过', pending_review: '审核中', pending_payment: '待支付', rejected: '未通过',
        refund_review: '退款待复核', refund_resolved: '退款已结案', verification_required: '待核验',
    }[certStatus] || '可选认证';
}
function buildServiceMenuItems(options = {}) {
    return [
        { action: 'identity', label: '认证资料', icon: 'verified', meta: certificationMeta(!!options.hasLoginToken, String(options.certStatus || '')) },
        { action: 'bindPhone', label: '绑定手机', icon: 'mobile', meta: options.hasLoginToken ? '查看绑定状态' : '登录后查看' },
        { action: 'message', label: '消息中心', icon: 'notification', meta: '系统通知' },
        { action: 'consultations', label: '我的咨询', icon: 'comment-dots', meta: '客服回复与进度' },
        { action: 'settings', label: '设置', icon: 'setting', meta: '账号与隐私' },
        { action: 'adminLogin', label: '管理员登录', icon: 'user', meta: '进入管理后台' },
    ];
}
function buildWorkbenchMenuItems(options) {
    const hasContentAccess = !!options.hasContentWorkbenchAccess;
    const hasPersonalCRM = options.hasDesignerCRMAccess === true;
    const hasTeam = !!options.teamRole;
    // A pure institution manager keeps the original four labels. When the same
    // account also has a designer workbench or personal CRM, institution entries
    // get their own actions so they never hijack personal intents or customers.
    const combined = hasTeam && (hasContentAccess || hasPersonalCRM);
    if (!hasContentAccess) {
        if (hasTeam && !hasPersonalCRM)
            return [
                { action: 'customers', label: '客户意向', icon: 'user' },
                { action: 'customerManagement', label: '客户管理', icon: 'usergroup' },
                { action: 'unassigned', label: '待分配', icon: 'order-list' },
                { action: 'overview', label: '经营概览', icon: 'calculator' },
            ];
        const personalItems = hasPersonalCRM
            ? [{ action: 'customerManagement', label: '客户管理', icon: 'usergroup' }]
            : [];
        if (combined)
            personalItems.push({ action: 'teamIntents', label: '机构客户意向', icon: 'user' }, { action: 'teamCustomers', label: '机构客户管理', icon: 'usergroup' }, { action: 'unassigned', label: '待分配', icon: 'order-list' }, { action: 'overview', label: '经营概览', icon: 'calculator' });
        return personalItems;
    }
    const items = [
        { action: 'myProjects', label: '我的项目', icon: 'folder', description: '项目与方案', available: true },
        { action: 'contentWorkbench', label: '内容创作', icon: 'video', description: '作品与资料', available: true },
        { action: 'customers', label: '客户意向', icon: 'user', description: '浏览 · 意向 · 追踪', available: true },
    ];
    if (hasPersonalCRM) {
        items.push({ action: 'customerManagement', label: '客户管理', icon: 'usergroup', description: '客户档案与跟进', available: true });
    }
    if (combined) {
        items.push({ action: 'teamIntents', label: '机构客户意向', icon: 'user', description: '机构客户与分配', available: true }, { action: 'teamCustomers', label: '机构客户管理', icon: 'usergroup', description: '机构客户档案', available: true }, { action: 'unassigned', label: '待分配', icon: 'order-list', description: '等待分配的客户', available: true }, { action: 'overview', label: '经营概览', icon: 'calculator', description: '机构客户统计', available: true });
    }
    return items;
}
Page({
    ...shareMaterials.methods,
    /**
     * 页面的初始数据
     */
    data: {
        ...shareMaterials.data,
        token: '',
        userInfo: null,
        userProfile: {
            nickname: '',
            avatar: '',
            identityType: '',
        },
        defaultAvatarImage: (0, asset_1.resolveAssetPath)('/assets/images/home.jpg'),
        pageBgImage: (0, asset_1.resolveAssetPath)('/assets/my/页面背景.png'),
        projectMenuImage: (0, asset_1.resolveAssetPath)('/assets/my/我的项目.png'),
        accountMenuImage: (0, asset_1.resolveAssetPath)('/assets/my/账号设置.png'),
        commonMenuItems: buildCommonMenuItems(),
        workbenchMenuItems: buildWorkbenchMenuItems({}),
        serviceMenuItems: buildServiceMenuItems(),
        hasContentWorkbenchAccess: false,
        hasDesignerCRMAccess: false, teamRole: '', teamOrg: '', canManageOrganization: false, orgMoreOpen: false,
        showWorkbenchSection: false,
        workbenchAccessLoading: false,
        hasShareVisitAccess: false,
        shareVisitAccessLoading: false,
        workbenchSectionTitle: '设计师工作台',
        workbenchAuthorization: null,
        workbenchAuthorizationError: '',
        isApprovedDesigner: false,
        showShareMaterialsPanel: false,
        brandOrganization: '华匠邦',
        stones: null,
        stonesDisplay: '未载入',
        taskCount: 0,
        deviceId: '',
        hasLoginToken: false,
        // 认证相关
        certStatus: '', // pending_payment / pending_review / approved / rejected
        certStage: '', // 阶段文案
        certType: '', // designer / enterprise
        certIdentityType: '', // 设计师/施工队/企业主 等
        certDesignerAccess: null, // 旧版服务端没有独立的设计师资格字段
        certRealName: '', // 实名（个人：姓名，企业：企业名）
        certRealNameMasked: '', // 脱敏后的实名
        vipLevelShortDisplay: '--',
        vipLevelText: '非会员',
        vipLevelIsFallback: true,
        lastProfileRefreshTime: 0,
        lastProfileRefreshToken: '',
        lastProfileRefreshInterval: 60000, // 1分钟
        lastCertificationRefreshTime: 0,
        lastCertificationRefreshToken: '',
        certificationRefreshInterval: CERTIFICATION_REFRESH_INTERVAL,
    },
    /**
     * 生命周期函数--监听页面加载
     */
    onLoad() {
        this.initDeviceId();
    },
    /**
     * 生命周期函数--监听页面显示
     */
    onPageScroll(event) {
        this.__tabScrollTop = event.scrollTop;
    },
    syncTabBar() {
        const tabBar = typeof this.getTabBar === 'function' ? this.getTabBar() : null;
        if (tabBar && typeof tabBar.setCurrent === 'function') {
            tabBar.setCurrent(3);
        }
    },
    syncWindowBackground() {
        if (typeof wx.setBackgroundColor !== 'function') {
            return;
        }
        wx.setBackgroundColor({
            backgroundColor: PAGE_BACKGROUND_BOTTOM,
            backgroundColorTop: PAGE_BACKGROUND_TOP,
            backgroundColorBottom: PAGE_BACKGROUND_BOTTOM,
        });
    },
    cancelVisibleQueries() {
        this.__stonesRequestId = Number(this.__stonesRequestId || 0) + 1;
        this.__workbenchAccessRequestId = Number(this.__workbenchAccessRequestId || 0) + 1;
        this.__shareVisitAccessRequestId = Number(this.__shareVisitAccessRequestId || 0) + 1;
        this.__accessNeedsRefresh = true;
        this.setData({ orgMoreOpen: false, canManageOrganization: false });
        this.hideShareMaterials();
    },
    onHide() { this.cancelVisibleQueries(); },
    onUnload() {
        this.cancelVisibleQueries();
        this.__taskCountRequestId = Number(this.__taskCountRequestId || 0) + 1;
        this.__certificationRequestId = Number(this.__certificationRequestId || 0) + 1;
        this.__userProfileRequestId = Number(this.__userProfileRequestId || 0) + 1;
    },
    onShow() {
        this.syncWindowBackground();
        this.syncTabBar();
        this.loadUserData();
        if (this.isLoggedIn())
            void this.loadStones();
    },
    /**
     * 初始化设备ID
     */
    async initDeviceId() {
        let deviceId = (0, deviceFingerprint_1.getCachedDeviceFingerprint)();
        if (!deviceId) {
            try {
                deviceId = await (0, deviceFingerprint_1.generateDeviceFingerprint)();
                if (deviceId) {
                    (0, deviceFingerprint_1.cacheDeviceFingerprint)(deviceId);
                }
            }
            catch (e) {
                console.error('获取设备ID失败:', e);
            }
        }
        this.setData({ deviceId: deviceId || '' });
    },
    /**
     * 生成带签名的请求头
     */
    getAuthHeaders(apiPath, body = {}) {
        const token = this.data.token;
        if (!token) {
            return null;
        }
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, this.data.deviceId);
        return {
            ...(0, parameter_1.paramsToHeaders)(params),
            'Content-Type': 'application/json',
        };
    },
    isLoggedIn() {
        return !!(this.data.token || wx.getStorageSync('token'));
    },
    refreshWorkbenchMenuItems(overrides = {}) {
        const nextState = {
            hasLoginToken: this.data.hasLoginToken,
            certStatus: this.data.certStatus,
            certType: this.data.certType,
            certIdentityType: this.data.certIdentityType,
            certDesignerAccess: this.data.certDesignerAccess,
            hasContentWorkbenchAccess: this.data.hasContentWorkbenchAccess,
            hasDesignerCRMAccess: this.data.hasDesignerCRMAccess,
            teamRole: this.data.teamRole,
            hasShareVisitAccess: this.data.hasShareVisitAccess,
            workbenchAccessLoading: this.data.workbenchAccessLoading,
            ...overrides,
        };
        const isApprovedDesigner = hasCertifiedDesignerAccess(nextState);
        const hasContentWorkbenchAccess = !!nextState.hasContentWorkbenchAccess;
        const hasDesignerCRMAccess = nextState.hasDesignerCRMAccess === true;
        const hasTeamAccess = !!nextState.teamRole;
        // Organization administration does not grant access to customer data.
        // Retain the four slots if the team's CRM service is unavailable.
        const managementOnly = this.data.canManageOrganization && !hasTeamAccess && !hasContentWorkbenchAccess && !hasDesignerCRMAccess;
        const workbenchMenuItems = managementOnly
            ? buildWorkbenchMenuItems({ teamRole: 'boss' }).map(item => ({ ...item, available: false }))
            : buildWorkbenchMenuItems(nextState);
        this.setData({
            workbenchMenuItems,
            commonMenuItems: buildCommonMenuItems(),
            serviceMenuItems: buildServiceMenuItems(nextState),
            hasContentWorkbenchAccess,
            isApprovedDesigner,
            showWorkbenchSection: hasContentWorkbenchAccess || hasDesignerCRMAccess || hasTeamAccess || this.data.canManageOrganization,
            workbenchSectionTitle: hasContentWorkbenchAccess || hasDesignerCRMAccess
                ? '设计师工作台' : hasTeamAccess || managementOnly ? '机构工作台' : '设计师工作台',
        });
    },
    async loadWorkbenchAccess() {
        const token = String(this.data.token || wx.getStorageSync('token') || '');
        const requestId = Number(this.__workbenchAccessRequestId || 0) + 1;
        this.__workbenchAccessRequestId = requestId;
        // 每次复核都收起入口；认证结果或上一次授权不能代替当前服务端授权。
        this.setData({ showShareMaterialsPanel: false, workbenchAccessLoading: !!token,
            hasContentWorkbenchAccess: false, hasDesignerCRMAccess: false, teamRole: '', teamOrg: '', canManageOrganization: false, orgMoreOpen: false, workbenchAuthorization: null, workbenchAuthorizationError: '' });
        this.refreshWorkbenchMenuItems({ hasContentWorkbenchAccess: false });
        if (!token || token !== String(wx.getStorageSync('token') || '')) {
            this.setData({ workbenchAccessLoading: false });
            return;
        }
        const current = () => requestId === this.__workbenchAccessRequestId
            && token === String(this.data.token || '') && token === String(wx.getStorageSync('token') || '');
        if (typeof phase3API.getOrganizationControlAccess === 'function') {
            await this.loadOrganizationControlAccess(current);
            return;
        }
        await Promise.all([this.loadTeamAccess(current), this.loadContentAccess(current)]);
    },
    async loadOrganizationControlAccess(current) {
        try {
            const access = await phase3API.getOrganizationControlAccess();
            if (!current())
                return;
            const capabilities = access?.capabilities || {};
            const organization = capabilities.organization || {};
            const validTeam = capabilities.team === true && organization?.allowed === true
                && ['boss', 'supervisor'].includes(organization.role)
                && !!organization.organization_id
                && Array.isArray(organization.permissions) && organization.permissions.includes('view')
                && (organization.role !== 'supervisor' || !!organization.group_id);
            const hasWorkbenchCapability = capabilities.workbench === true;
            const hasDesignerCRMAccess = capabilities.designer_crm === true;
            this.setData({
                teamRole: validTeam ? organization.role : '',
                canManageOrganization: admitsOrganizationManager(organization),
                teamOrg: String(organization.organization_name || ''),
                hasContentWorkbenchAccess: false,
                hasDesignerCRMAccess,
                workbenchAccessLoading: hasWorkbenchCapability,
                workbenchAuthorization: null,
                workbenchAuthorizationError: '',
            });
            this.refreshWorkbenchMenuItems({ hasContentWorkbenchAccess: false });
            if (!hasWorkbenchCapability) {
                this.resetShareMaterials();
                this.setData({
                    workbenchAccessLoading: false,
                    workbenchAuthorizationError: '工作台服务暂未开通，请联系管理员。',
                });
                return;
            }
            await this.loadContentAccess(current, { verifiedDesignerCRM: true });
        }
        catch (error) {
            if (!current())
                return;
            console.warn('获取机构授权失败:', error);
            this.resetShareMaterials();
            this.setData({
                teamRole: '',
                teamOrg: '', canManageOrganization: false, orgMoreOpen: false,
                hasContentWorkbenchAccess: false,
                hasDesignerCRMAccess: false,
                workbenchAccessLoading: false,
                workbenchAuthorization: null,
                workbenchAuthorizationError: error?.message || '暂时无法确认授权，请检查网络后重试。',
            });
            this.refreshWorkbenchMenuItems({
                teamRole: '',
                hasContentWorkbenchAccess: false,
                hasDesignerCRMAccess: false,
            });
        }
    },
    async loadTeamAccess(current) {
        if (!phase3API.getTeamCRMAccess)
            return;
        try {
            const a = await phase3API.getTeamCRMAccess();
            if (!current() || a?.allowed !== true || !['boss', 'supervisor'].includes(a.role)
                || !a.organizationId || (a.role === 'supervisor' && !a.groupId)
                || !Array.isArray(a.permissions) || !a.permissions.includes('view'))
                return;
            this.setData({ teamRole: a.role, teamOrg: a.organizationName || '' });
            this.refreshWorkbenchMenuItems();
        }
        catch (e) {
            if (current())
                console.warn('机构客户权限暂不可用', e?.statusCode || 0);
        }
    },
    async loadContentAccess(current, options = {}) {
        try {
            const authorization = await phase3API.workbenchAuthorization();
            if (!current())
                return;
            this.setData({ workbenchAuthorization: authorization });
            if (!authorization.allowed) {
                this.setData({ workbenchAccessLoading: false });
                return;
            }
            const context = await phase3API.workbenchContext();
            if (!current())
                return;
            const hasContentWorkbenchAccess = context?.enabled !== false && context?.can_manage === true
                && Array.isArray(context?.owners) && context.owners.length > 0;
            this.setData({ hasContentWorkbenchAccess, workbenchAccessLoading: false,
                workbenchAuthorizationError: hasContentWorkbenchAccess ? '' : '工作台服务暂未开通，请联系管理员。' });
            this.refreshWorkbenchMenuItems({ hasContentWorkbenchAccess });
            if (!hasContentWorkbenchAccess) {
                this.resetShareMaterials();
                return;
            }
            this.refreshShareMaterials();
        }
        catch (error) {
            if (!current())
                return;
            console.warn('获取工作台授权失败:', error);
            this.resetShareMaterials();
            this.setData({ hasContentWorkbenchAccess: false, workbenchAccessLoading: false,
                workbenchAuthorization: null, workbenchAuthorizationError: error?.message || '暂时无法确认授权，请检查网络后重试。' });
            this.refreshWorkbenchMenuItems({ hasContentWorkbenchAccess: false });
            return;
        }
        if (options.verifiedDesignerCRM)
            return;
        // 机构成员可使用内容工作台，客户管理还需服务端单独核实设计师身份。
        if (typeof phase3API.getDesignerCRMAccess !== 'function')
            return;
        try {
            const access = await phase3API.getDesignerCRMAccess();
            if (!current() || access?.allowed !== true)
                return;
            this.setData({ hasDesignerCRMAccess: true });
            this.refreshWorkbenchMenuItems();
        }
        catch (error) {
            if (current())
                console.warn('客户管理权限核验未通过', error?.statusCode || 0);
        }
    },
    async loadShareVisitAccess() {
        const token = String(this.data.token || wx.getStorageSync('token') || '');
        const requestId = Number(this.__shareVisitAccessRequestId || 0) + 1;
        this.__shareVisitAccessRequestId = requestId;
        // Never keep a previously granted share-visit permission while a fresh
        // check is in flight or after it fails. Only a current success may show it.
        this.setData({ shareVisitAccessLoading: !!token, shareVisitAccessError: false, hasShareVisitAccess: false });
        this.refreshWorkbenchMenuItems({ hasShareVisitAccess: false });
        if (!token || token !== String(wx.getStorageSync('token') || '')) {
            this.setData({ hasShareVisitAccess: false, shareVisitAccessLoading: false });
            this.refreshWorkbenchMenuItems({ hasShareVisitAccess: false });
            return;
        }
        try {
            const context = await phase3API.mySharesContext();
            if (requestId !== this.__shareVisitAccessRequestId
                || token !== String(this.data.token || '')
                || token !== String(wx.getStorageSync('token') || ''))
                return;
            const hasShareVisitAccess = context?.can_view === true
                && Array.isArray(context?.owners)
                && context.owners.length > 0;
            this.setData({ hasShareVisitAccess, shareVisitAccessLoading: false });
            this.refreshWorkbenchMenuItems({ hasShareVisitAccess });
        }
        catch (error) {
            if (requestId !== this.__shareVisitAccessRequestId
                || token !== String(this.data.token || '')
                || token !== String(wx.getStorageSync('token') || ''))
                return;
            console.warn('获取分享访问权限失败:', error);
            const revoked = error?.statusCode === 401 || error?.statusCode === 403;
            this.setData({ hasShareVisitAccess: false, shareVisitAccessLoading: false, shareVisitAccessError: !revoked });
            this.refreshWorkbenchMenuItems({ hasShareVisitAccess: false });
        }
    },
    /**
     * 加载用户数据
     */
    loadUserData(forceRemote = false) {
        const token = wx.getStorageSync('token');
        if (this.__materialsAccount !== String(token || ''))
            this.resetShareMaterials();
        const cachedUserInfo = wx.getStorageSync('userInfo') || null;
        const userInfo = token && cachedUserInfo?.token === token ? cachedUserInfo : null;
        const accountChanged = String(this.data.token || '') !== String(token || '');
        const displayUserInfo = userInfo || (accountChanged ? null : this.data.userInfo);
        const vipDisplays = resolveVipDisplays(!!token, displayUserInfo);
        if (token) {
            const certStatus = accountChanged ? '' : this.data.certStatus;
            const certType = accountChanged ? '' : this.data.certType;
            const certIdentityType = accountChanged ? '' : this.data.certIdentityType;
            this.setData({
                token: token,
                userInfo: displayUserInfo,
                userProfile: accountChanged ? {
                    nickname: getFirstDisplayValue(displayUserInfo, ['nickname', 'username', 'name']),
                    avatar: getFirstDisplayValue(displayUserInfo, ['avatar', 'avatarUrl']),
                    identityType: '',
                } : this.data.userProfile,
                hasLoginToken: true,
                certStatus,
                certStage: accountChanged ? '' : this.data.certStage,
                certType,
                certIdentityType,
                certDesignerAccess: accountChanged ? null : this.data.certDesignerAccess,
                certRealName: accountChanged ? '' : this.data.certRealName,
                certRealNameMasked: accountChanged ? '' : this.data.certRealNameMasked,
                isApprovedDesigner: accountChanged ? false : this.data.isApprovedDesigner,
                workbenchAuthorization: accountChanged ? null : this.data.workbenchAuthorization,
                hasContentWorkbenchAccess: accountChanged ? false : this.data.hasContentWorkbenchAccess,
                hasDesignerCRMAccess: false, teamRole: '', teamOrg: '', canManageOrganization: false, orgMoreOpen: false,
                showWorkbenchSection: accountChanged ? false : this.data.showWorkbenchSection,
                hasShareVisitAccess: accountChanged ? false : this.data.hasShareVisitAccess,
                commonMenuItems: buildCommonMenuItems(),
                serviceMenuItems: buildServiceMenuItems({ hasLoginToken: true, certStatus }),
                workbenchMenuItems: buildWorkbenchMenuItems({
                    hasLoginToken: true,
                    certStatus,
                    certType,
                    certIdentityType,
                    hasContentWorkbenchAccess: accountChanged ? false : this.data.hasContentWorkbenchAccess,
                }),
                ...(accountChanged ? { stones: null, stonesDisplay: '未载入', taskCount: 0 } : {}),
                vipLevelShortDisplay: vipDisplays.vipLevelShortDisplay,
                vipLevelText: vipDisplays.vipLevelText,
                vipLevelIsFallback: vipDisplays.vipLevelIsFallback,
            });
            const recheck = accountChanged || this.__accessNeedsRefresh;
            this.__accessNeedsRefresh = false;
            if (recheck || !this.data.workbenchAccessLoading)
                void this.loadWorkbenchAccess();
            if (recheck || !this.data.shareVisitAccessLoading)
                void this.loadShareVisitAccess();
            const lastProfileRefreshTime = Number(this.data.lastProfileRefreshTime || 0);
            const refreshInterval = Number(this.data.lastProfileRefreshInterval || 60000);
            const shouldRefreshRemote = forceRemote || !userInfo || this.data.lastProfileRefreshToken !== token || Date.now() - lastProfileRefreshTime > refreshInterval;
            if (shouldRefreshRemote) {
                this.setData({
                    lastProfileRefreshTime: Date.now(),
                    lastProfileRefreshToken: token,
                });
                this.loadTaskHistory();
                this.loadUserProfile();
            }
            this.loadCertificationStatus(shouldRefreshRemote);
        }
        else {
            this.__stonesRequestId = Number(this.__stonesRequestId || 0) + 1;
            this.setData({
                token: '',
                userInfo: null,
                userProfile: { nickname: '', avatar: '', identityType: '' },
                hasLoginToken: false,
                stones: null,
                taskCount: 0,
                stonesDisplay: '未载入',
                certStatus: '',
                certStage: '',
                certType: '',
                certIdentityType: '',
                certDesignerAccess: null,
                certRealName: '',
                certRealNameMasked: '',
                commonMenuItems: buildCommonMenuItems(),
                workbenchMenuItems: buildWorkbenchMenuItems({ hasLoginToken: false }),
                serviceMenuItems: buildServiceMenuItems({ hasLoginToken: false }),
                vipLevelShortDisplay: '--',
                vipLevelText: '非会员',
                vipLevelIsFallback: true,
                lastProfileRefreshTime: 0,
                lastProfileRefreshToken: '',
                lastCertificationRefreshTime: 0,
                lastCertificationRefreshToken: '',
                hasContentWorkbenchAccess: false,
                hasDesignerCRMAccess: false, teamRole: '', teamOrg: '', canManageOrganization: false, orgMoreOpen: false,
                workbenchAuthorization: null,
                workbenchAuthorizationError: '',
                showWorkbenchSection: false,
                workbenchAccessLoading: false,
                hasShareVisitAccess: false,
                shareVisitAccessLoading: false,
                shareVisitAccessError: false,
                isApprovedDesigner: false,
            });
            this.__workbenchAccessRequestId = Number(this.__workbenchAccessRequestId || 0) + 1;
            this.__shareVisitAccessRequestId = Number(this.__shareVisitAccessRequestId || 0) + 1;
            this.__certificationRequestId = Number(this.__certificationRequestId || 0) + 1;
        }
    },
    /**
     * 加载认证状态与实名信息
     */
    async loadCertificationStatus(force = false) {
        const token = this.data.token;
        if (!token)
            return;
        const lastRefreshTime = Number(this.data.lastCertificationRefreshTime || 0);
        const refreshInterval = Number(this.data.certificationRefreshInterval || CERTIFICATION_REFRESH_INTERVAL);
        if (!force
            && this.data.lastCertificationRefreshToken === token
            && Date.now() - lastRefreshTime < refreshInterval) {
            return;
        }
        this.setData({
            lastCertificationRefreshTime: Date.now(),
            lastCertificationRefreshToken: token,
        });
        const requestId = Number(this.__certificationRequestId || 0) + 1;
        this.__certificationRequestId = requestId;
        try {
            const apiPath = '/api/v1/miniprogram/certification/status';
            const headers = this.getAuthHeaders(apiPath);
            if (!headers) {
                return;
            }
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (resp) => {
                        if (resp.statusCode === 200 && resp.data) {
                            const data = resp.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                            }
                            else {
                                reject(new Error(data.msg || '获取认证状态失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${resp.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            if (requestId !== this.__certificationRequestId
                || token !== String(this.data.token || '')
                || token !== String(wx.getStorageSync('token') || ''))
                return;
            this.setData({
                certStatus: res.status || '',
                certStage: res.stage || '',
                certType: res.cert_type || '',
                certIdentityType: res.identity_type || '',
                certDesignerAccess: res.can_use_designer === undefined ? null : res.can_use_designer === true,
                certRealName: res.real_name || '',
                certRealNameMasked: res.real_name_masked || '',
            });
            this.refreshWorkbenchMenuItems({
                hasLoginToken: true,
                certStatus: res.status || '',
                certType: res.cert_type || '',
                certIdentityType: res.identity_type || '',
            });
        }
        catch (e) {
            if (requestId !== this.__certificationRequestId
                || token !== String(this.data.token || '')
                || token !== String(wx.getStorageSync('token') || ''))
                return;
            console.warn('获取认证状态失败:', e);
            this.setData({
                certStatus: '',
                certStage: '',
                certType: '',
                certIdentityType: '',
                certDesignerAccess: null,
                certRealName: '',
                certRealNameMasked: '',
            });
            this.refreshWorkbenchMenuItems({
                hasLoginToken: this.data.hasLoginToken,
                certStatus: '',
                certType: '',
                certIdentityType: '',
            });
        }
    },
    /**
     * 加载用户资料
     */
    async loadUserProfile() {
        const token = this.data.token;
        if (!token || token !== wx.getStorageSync('token'))
            return;
        const requestId = Number(this.__userProfileRequestId || 0) + 1;
        this.__userProfileRequestId = requestId;
        const sameRequest = () => requestId === this.__userProfileRequestId;
        const current = () => sameRequest() && token === this.data.token && token === wx.getStorageSync('token');
        try {
            const apiPath = '/api/v1/miniprogram/profile';
            const headers = this.getAuthHeaders(apiPath);
            if (!headers) {
                return;
            }
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (res) => {
                        if (!current())
                            return resolve(null);
                        const data = (res.data || {});
                        if (res.statusCode === 200 && data.code === 0) {
                            resolve(data.data);
                            return;
                        }
                        // 401/404 或“用户不存在”视为登录失效，清 token 并跳转登录
                        if (res.statusCode === 401 || res.statusCode === 404 || (data.msg && (String(data.msg).includes('用户不存在') || String(data.msg).includes('请重新登录')))) {
                            wx.removeStorageSync('token');
                            wx.removeStorageSync('userInfo');
                            wx.showToast({ title: '登录已失效，请重新登录', icon: 'none', duration: 2000 });
                            setTimeout(() => {
                                if (sameRequest() && !wx.getStorageSync('token'))
                                    wx.reLaunch({ url: '/pages/login/login' });
                            }, 500);
                            reject(new Error(data.msg || '登录已失效，请重新登录'));
                            return;
                        }
                        reject(new Error(data.msg || `请求失败: ${res.statusCode}`));
                    },
                    fail: (err) => {
                        if (current())
                            reject(err);
                        else
                            resolve(null);
                    },
                });
            });
            if (!res || !current())
                return;
            const cachedUserInfo = (wx.getStorageSync('userInfo') || {});
            const sameAccount = (profile) => profile?.token === token && Number(profile.id) === Number(res.id);
            const mergedUserInfo = {
                ...(sameAccount(cachedUserInfo) ? cachedUserInfo : {}),
                ...(sameAccount(this.data.userInfo) ? this.data.userInfo : {}),
                ...res,
                token,
            };
            if (!mergedUserInfo.username && res.nickname) {
                mergedUserInfo.username = res.nickname;
            }
            if (!mergedUserInfo.name && res.nickname) {
                mergedUserInfo.name = res.nickname;
            }
            if (!mergedUserInfo.avatarUrl && res.avatar) {
                mergedUserInfo.avatarUrl = res.avatar;
            }
            wx.setStorageSync('userInfo', mergedUserInfo);
            this.setData({
                userInfo: mergedUserInfo,
                userProfile: {
                    nickname: res.nickname || mergedUserInfo.username || mergedUserInfo.name || '',
                    avatar: res.avatar || mergedUserInfo.avatar || mergedUserInfo.avatarUrl || '',
                    identityType: res.identity_type || mergedUserInfo.identity_type || '',
                },
                ...resolveVipDisplays(true, res, mergedUserInfo),
            });
            // 存量已登录用户昵称补检（登录流程已拦截新登录，这里兜底老用户）
            this.maybePromptNickname(res);
        }
        catch (error) {
            if (current())
                console.error('获取用户资料失败:', error);
        }
    },
    /**
     * 存量已登录用户昵称补检：昵称为空时强制完善（登录即完善，新老用户一致），
     * 不设每日频控，保存成功后组件自动关闭。
     */
    maybePromptNickname(profile) {
        const guard = this.selectComponent('#nicknameGuard');
        if (guard && typeof guard.showIfMissing === 'function')
            guard.showIfMissing(profile, true);
    },
    // 昵称弹窗保存成功后刷新资料展示
    onNicknameGuardCompleted() {
        void this.loadUserProfile();
    },
    // 官方头像填写能力：点头像即弹微信头像面板（默认预选微信头像），选完自动上传并保存。
    async onChooseAvatar(e) {
        const tempFilePath = e?.detail?.avatarUrl;
        if (!tempFilePath || this.__avatarUpdating)
            return;
        const account = (0, avatar_review_1.captureAvatarAccount)(key => wx.getStorageSync(key));
        if (!account.token) {
            wx.navigateTo({ url: '/pages/login/login' });
            return;
        }
        this.__avatarUpdating = true;
        wx.showLoading({ title: '正在审核头像', mask: true });
        let message = '';
        try {
            const avatarUrl = await this.uploadAvatarImage(tempFilePath);
            account.assertCurrent();
            await this.saveAvatarProfile(avatarUrl, account.assertCurrent);
            account.assertCurrent();
            this.__userProfileRequestId = Number(this.__userProfileRequestId || 0) + 1;
            this.setData({ 'userProfile.avatar': avatarUrl });
            const cached = wx.getStorageSync('userInfo') || {};
            wx.setStorageSync('userInfo', { ...cached, avatar: avatarUrl, avatarUrl });
        }
        catch (error) {
            message = error.message || '头像上传失败，请稍后重试';
        }
        finally {
            this.__avatarUpdating = false;
            wx.hideLoading();
        }
        if (message && account.token === wx.getStorageSync('token')) {
            wx.showToast({ title: message, icon: 'none' });
        }
    },
    // 头像按钮自身不冒泡到 user-profile 的跳资料页点击
    stopAvatarTap() { },
    uploadAvatarImage(tempFilePath) {
        const token = wx.getStorageSync('token');
        const apiPath = '/api/v1/miniprogram/ai/upload-reference-image';
        const params = (0, parameter_1.generateRequestParams)(token, '{}', apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
        const headers = (0, parameter_1.paramsToHeaders)(params);
        return new Promise((resolve, reject) => {
            wx.uploadFile({
                url: `${API_BASE_URL}${apiPath}`,
                filePath: tempFilePath,
                name: 'file',
                header: headers,
                timeout: 15000,
                success: (res) => {
                    if (res.statusCode !== 200) {
                        reject(new Error(`上传失败: ${res.statusCode}`));
                        return;
                    }
                    try {
                        const data = JSON.parse(res.data);
                        if (data.code === 0 && data.data?.url) {
                            resolve(String(data.data.url));
                            return;
                        }
                        reject(new Error(data.msg || '头像上传失败'));
                    }
                    catch (error) {
                        reject(new Error('头像上传响应解析失败'));
                    }
                },
                fail: (err) => reject(err),
            });
        });
    },
    saveAvatarProfile(avatarUrl, assertCurrent) {
        const apiPath = '/api/v1/miniprogram/profile/avatar';
        return (0, avatar_review_1.waitForAvatarReview)(avatarUrl, (body, timeout) => {
            const token = wx.getStorageSync('token');
            const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
            const header = { ...(0, parameter_1.paramsToHeaders)(params), 'Content-Type': 'application/json' };
            return new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'PUT',
                    header,
                    data: body,
                    timeout,
                    __profileAccessResponseMode: 'soft-full-profile',
                    success: (res) => resolve(res),
                    fail: reject,
                });
            });
        }, assertCurrent);
    },
    /**
     * 加载灵石余额
     */
    async loadStones() {
        // Balance is mutable independently of the profile's one-minute cache.
        const token = this.data.token;
        const requestId = Number(this.__stonesRequestId || 0) + 1;
        this.__stonesRequestId = requestId;
        const current = () => requestId === this.__stonesRequestId
            && token === this.data.token && token === wx.getStorageSync('token');
        if (!token || !current())
            return;
        this.setData({ stones: null, stonesDisplay: '加载中' });
        try {
            // 使用简化的token认证（只需要token header）
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/stones`,
                    method: 'GET',
                    header: {
                        'token': token,
                        'Content-Type': 'application/json',
                    },
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data);
                            }
                            else {
                                reject(new Error(data.msg || '获取余额失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: (err) => {
                        reject(err);
                    },
                });
            });
            if (!current())
                return;
            if (!Number.isSafeInteger(res?.stones))
                throw new Error('余额不可用');
            this.setData({
                stones: res.stones,
                stonesDisplay: formatStonesDisplay(res.stones),
            });
        }
        catch {
            if (current())
                this.setData({ stones: null, stonesDisplay: '未载入' });
        }
    },
    /**
     * 加载任务历史
     */
    async loadTaskHistory() {
        const token = this.data.token;
        if (!token || token !== wx.getStorageSync('token'))
            return;
        const requestId = Number(this.__taskCountRequestId || 0) + 1;
        this.__taskCountRequestId = requestId;
        try {
            // 使用简化的token认证（只需要token header）
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/tasks?page=1&page_size=1`,
                    method: 'GET',
                    header: {
                        'token': token,
                        'Content-Type': 'application/json',
                    },
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data);
                            }
                            else {
                                reject(new Error(data.msg || '获取任务历史失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: (err) => {
                        reject(err);
                    },
                });
            });
            if (requestId !== this.__taskCountRequestId || token !== this.data.token || token !== wx.getStorageSync('token'))
                return;
            this.setData({
                taskCount: res.total || 0,
            });
        }
        catch (error) {
            console.error('获取任务历史失败:', error);
            // 静默失败，不显示错误提示
        }
    },
    /**
     * 页面相关事件处理函数--监听用户下拉动作
     */
    onPullDownRefresh() {
        if (this.data.hasContentWorkbenchAccess)
            this.refreshShareMaterials();
        this.loadUserData();
        void this.loadStones();
        wx.stopPullDownRefresh();
    },
    /**
     * 用户点击右上角分享
     */
    onShareAppMessage() {
        return {
            title: '个人中心',
            path: '/pages/my/my'
        };
    },
    /**
     * 分享到朋友圈：与 onShareAppMessage 成对定义（微信要求先满足条件 1 才开放条件 2）。
     * 单页模式无 path 概念，仅标题。
     */
    onShareTimeline() {
        return {
            title: '个人中心'
        };
    },
    /**
     * 点击用户资料
     */
    onProfileTap() {
        if (!this.isLoggedIn()) {
            // 未登录，跳转到登录页
            wx.navigateTo({
                url: '/pages/login/login',
            });
        }
        else {
            // 已登录，跳转到个人信息修改页面
            wx.navigateTo({
                url: '/pages/myInformationmodification/myInformationmodification',
            });
        }
    },
    /**
     * 跳转到生成历史页面
     */
    goToGenerateHistory() {
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none'
            });
            return;
        }
        wx.navigateTo({
            url: '/pages/generatehistory/generatehistory',
        });
    },
    /**
     * 跳转到钱包页面
     */
    goToWallet() {
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: '/pages/wallet/wallet',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    /**
     * 点击收藏项
     */
    onFavoriteTap(e) {
        const type = e.currentTarget.dataset.type;
        console.log('点击收藏', type);
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: '/pages/myfavorites/myfavorites',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    /**
     * 点击发布项
     */
    onPostTap(e) {
        const type = e.currentTarget.dataset.type;
        console.log('点击发布', type);
        // 我的发布：跳转到我的发布页面
        if (type === 'publish') {
            if (!this.isLoggedIn()) {
                wx.showToast({
                    title: '请先登录',
                    icon: 'none',
                });
                return;
            }
            wx.navigateTo({
                url: '/pages/release/release',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        // 灵石明细：跳到灵石明细页面
        if (type === 'stones') {
            wx.navigateTo({
                url: '/pages/lingshidetails/lingshidetails',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        // 订单管理：跳转到订单管理页面
        if (type === 'orders') {
            if (!this.isLoggedIn()) {
                wx.showToast({
                    title: '请先登录',
                    icon: 'none',
                });
                return;
            }
            wx.navigateTo({
                url: '/pages/ordermanagement/ordermanagement',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
    },
    /**
     * 点击设置项
     */
    onSettingTap(e) {
        const type = e.currentTarget.dataset.type;
        console.log('点击设置', type);
        // 基础设置：跳转到基础设置页面
        if (type === 'identity') {
            if (!this.isLoggedIn()) {
                wx.showToast({
                    title: '请先登录',
                    icon: 'none',
                });
                return;
            }
            wx.navigateTo({
                url: '/pages/settings/settings',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        // 实用工具：跳转到实用工具页面
        if (type === 'tools2') {
            wx.navigateTo({
                url: '/pages/utilitytools/utilitytools',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        // 其他设置项暂时保持为提示
        const map = {
            service: '联系客服',
        };
        wx.showToast({
            title: map[type] || '设置',
            icon: 'none',
        });
    },
    onProjectMenuTap(e) {
        const action = e.currentTarget.dataset.action;
        if (action === 'shareVisits') {
            this.onWorkbenchMenuTap(e);
            return;
        }
        if (action === 'project') {
            this.goToGenerateHistory();
            return;
        }
        if (action === 'favorite') {
            this.onFavoriteTap({ currentTarget: { dataset: { type: 'favorite' } } });
            return;
        }
        if (action === 'buildingCodeDocs') {
            if (!this.isLoggedIn()) {
                wx.showToast({ title: '请先登录', icon: 'none' });
                return;
            }
            wx.navigateTo({
                url: '/pages/buildingcodedocs/buildingcodedocs',
                fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }),
            });
            return;
        }
        if (action === 'orders') {
            this.onPostTap({ currentTarget: { dataset: { type: 'orders' } } });
            return;
        }
        if (action === 'wallet') {
            this.goToTopupCenter();
            return;
        }
    },
    closeWorkbenchMore() {
        this.setData({ orgMoreOpen: false });
    },
    async onOrganizationManage() {
        const token = this.data.token;
        if (!this.data.canManageOrganization || !this.data.orgMoreOpen || !token)
            return;
        this.closeWorkbenchMore();
        const id = this.__workbenchAccessRequestId;
        const current = () => this.__workbenchAccessRequestId === id
            && this.data.token === token && token === wx.getStorageSync('token');
        if (!current())
            return;
        try {
            const access = await phase3API.getOrganizationControlAccess();
            if (!current())
                return;
            if (admitsOrganizationManager(access?.capabilities?.organization)) {
                wx.navigateTo({
                    url: '/pages/organization/manage?view=home',
                    fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }),
                });
                return;
            }
        }
        catch {
            if (!current())
                return;
        }
        wx.showToast({ title: '请重新核对管理权限', icon: 'none' });
        await this.loadWorkbenchAccess();
    },
    onWorkbenchMore() {
        if (this.data.canManageOrganization) {
            if (this.data.token && this.data.token === wx.getStorageSync('token'))
                this.setData({ orgMoreOpen: true });
            return;
        }
        if (!this.data.hasContentWorkbenchAccess)
            return;
        const choices = this.data.isApprovedDesigner
            ? [{ label: '作品发布', action: 'publish' }, { label: '可分享素材', action: 'shareMaterials' }]
            : [{ label: '可分享素材', action: 'shareMaterials' }];
        wx.showActionSheet({
            itemColor: '#744125',
            itemList: choices.map(item => item.label),
            success: result => {
                const choice = choices[result.tapIndex];
                if (choice)
                    this.onWorkbenchMenuTap({ currentTarget: { dataset: { action: choice.action } } });
            },
        });
    },
    onWorkbenchMenuTap(e) {
        if (this.data.orgMoreOpen)
            this.closeWorkbenchMore();
        const action = e.currentTarget.dataset.action;
        const selected = this.data.workbenchMenuItems.find((item) => item.action === action);
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        const storedToken = String(wx.getStorageSync('token') || '');
        if (!storedToken || storedToken !== String(this.data.token || '')) {
            wx.showToast({ title: '账号已切换，请重新加载', icon: 'none' });
            return;
        }
        if (this.data.canManageOrganization && !this.data.teamRole && selected?.available === false) {
            wx.showToast({ title: '团队客户服务暂不可用', icon: 'none' });
            return;
        }
        const teamOnly = !!this.data.teamRole && !this.data.hasContentWorkbenchAccess && !this.data.hasDesignerCRMAccess;
        if (teamOnly) {
            const view = action === 'customers' ? 'intents' : action === 'unassigned' ? 'customers&queue=unassigned'
                : action === 'overview' ? 'overview' : action === 'customerManagement' ? 'customers' : '';
            if (view) {
                wx.navigateTo({ url: '/pages/designercrm/team/team?view=' + view, fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
                return;
            }
        }
        const teamViews = {
            teamIntents: 'intents', teamCustomers: 'customers', unassigned: 'customers&queue=unassigned', overview: 'overview',
        };
        if (this.data.teamRole && teamViews[action]) {
            wx.navigateTo({ url: '/pages/designercrm/team/team?view=' + teamViews[action], fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'shareVisits' || action === 'customers') {
            if (this.data.shareVisitAccessLoading) {
                wx.showToast({ title: '正在核对分享访问权限', icon: 'none' });
                return;
            }
            if (this.data.shareVisitAccessError && !this.data.hasShareVisitAccess) {
                wx.showToast({ title: '分享访问权限核对失败，正在重试', icon: 'none' });
                return this.loadShareVisitAccess();
            }
            if (!this.data.hasContentWorkbenchAccess || !this.data.hasShareVisitAccess) {
                wx.showToast({ title: '当前账号无分享访问权限', icon: 'none' });
                return;
            }
        }
        const contentActions = ['myProjects', 'projectNotes', 'contentWorkbench', 'aiWriting', 'assetLibrary', 'shareMaterials', 'publish'];
        if (contentActions.includes(action)
            && (!this.data.hasContentWorkbenchAccess || !storedToken || storedToken !== String(this.data.token || ''))) {
            wx.showToast({ title: '当前账号无内容创作权限', icon: 'none' });
            return;
        }
        if (selected && selected.available === false) {
            wx.showToast({ title: selected.meta || '功能待开通', icon: 'none' });
            return;
        }
        if (action === 'aiVideoStudio') {
            if (!this.data.isApprovedDesigner) {
                wx.showToast({
                    title: '仅已认证设计师可用',
                    icon: 'none',
                });
                return;
            }
            wx.navigateTo({
                url: '/pages/aivideostudio/index',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        if (action === 'publish') {
            if (!this.data.isApprovedDesigner) {
                wx.showToast({ title: '仅已认证设计师可用', icon: 'none' });
                return;
            }
            this.onPostTap({ currentTarget: { dataset: { type: 'publish' } } });
            return;
        }
        if (action === 'project') {
            this.goToGenerateHistory();
            return;
        }
        if (action === 'myProjects') {
            wx.navigateTo({ url: '/pages/projectnotes/projectnotes', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'customerManagement') {
            if (!this.data.hasDesignerCRMAccess || !selected) {
                wx.showToast({ title: '当前账号无客户管理权限', icon: 'none' });
                return;
            }
            wx.navigateTo({ url: '/pages/designercrm/customers/customers', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'customers') {
            wx.navigateTo({ url: '/pages/sharevisits/sharevisits', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'projectNotes') {
            wx.navigateTo({ url: '/pages/projectnotes/projectnotes', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'aiWriting' || action === 'assetLibrary') {
            const url = action === 'aiWriting' ? '/pages/contentwriting/contentwriting' : '/pages/nativereferences/nativereferences';
            wx.navigateTo({ url, fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'contentWorkbench') {
            wx.navigateTo({ url: '/pages/contentworkbench/contentworkbench', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'shareVisits') {
            wx.navigateTo({ url: '/pages/sharevisits/sharevisits', fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }) });
            return;
        }
        if (action === 'shareMaterials') {
            this.setData({ showShareMaterialsPanel: true });
            setTimeout(() => wx.pageScrollTo({ selector: '#shareMaterialsPanel', duration: 240 }), 0);
            return;
        }
        if (action === 'settings') {
            this.goToSettings();
            return;
        }
        if (action === 'tools') {
            this.onSettingTap({ currentTarget: { dataset: { type: 'tools2' } } });
            return;
        }
    },
    onAccountMenuTap(e) {
        const action = e.currentTarget.dataset.action;
        if (action === 'consultations') {
            wx.navigateTo({
                url: '/pages/customerservice/requests/requests',
                fail: () => wx.showToast({ title: '咨询记录打开失败', icon: 'none' }),
            });
            return;
        }
        if (action === 'identity') {
            if (!this.isLoggedIn()) {
                wx.showToast({ title: '请先登录', icon: 'none' });
                return;
            }
            wx.navigateTo({
                url: '/pages/Identityauthen/Identityauthen',
                fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }),
            });
            return;
        }
        if (action === 'bindPhone') {
            if (!this.isLoggedIn()) {
                wx.showToast({ title: '请先登录', icon: 'none' });
                return;
            }
            wx.navigateTo({
                url: '/pages/phonebind/phonebind',
                fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }),
            });
            return;
        }
        if (action === 'message') {
            if (!this.isLoggedIn()) {
                wx.showToast({
                    title: '请先登录',
                    icon: 'none',
                });
                return;
            }
            wx.navigateTo({
                url: '/pages/messagecenter/messagecenter',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        if (action === 'adminLogin') {
            this.goToAdminLogin();
            return;
        }
        if (action === 'settings') {
            this.goToSettings();
            return;
        }
        if (action === 'tools') {
            this.onSettingTap({ currentTarget: { dataset: { type: 'tools2' } } });
            return;
        }
    },
    hideShareMaterialsPanel() {
        this.setData({ showShareMaterialsPanel: false });
    },
    goToSettings() {
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: '/pages/settings/settings',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    goToTopupCenter() {
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: '/pages/topupcenter/topupcenter',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    goToAdminLogin() {
        wx.navigateTo({
            url: '/pages/adminlogin/adminlogin',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onLogoutTap() {
        if (!this.isLoggedIn()) {
            wx.showToast({
                title: '当前未登录',
                icon: 'none',
            });
            return;
        }
        wx.showModal({
            confirmColor: '#744125',
            cancelColor: '#5f564e',
            title: '提示',
            content: '确认退出当前账号吗？',
            success: (res) => {
                if (!res.confirm) {
                    return;
                }
                wx.removeStorageSync('token');
                wx.removeStorageSync('userInfo');
                this.loadUserData();
                wx.showToast({
                    title: '已退出登录',
                    icon: 'none',
                });
            },
        });
    },
    /**
     * tabbar 切换
     */
    onTabSwitch(e) {
        console.log('切换 tab', e.detail);
    },
});
