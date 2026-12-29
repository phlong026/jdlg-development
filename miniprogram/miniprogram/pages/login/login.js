"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/login/login.ts
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const parameter_1 = require("../../utils/parameter");
const sms_countdown_1 = require("../../utils/sms-countdown");
const asset_1 = require("../../utils/asset");
const wechat_login_agreement_1 = require("../../utils/wechat-login-agreement");
const profile_validation_1 = require("../../components/nickname-guard/profile-validation");
const { beginBusinessWechatLogin } = require('../../utils/tracking/index');
// API基础地址
const API_BASE_URL = 'https://api.jiadilingguang.com'; // 根据实际情况修改
const LOGIN_PRIVACY_AGREEMENT_STORAGE_KEY = 'login_privacy_agreement';
const USER_IDENTITY_OPTIONS = ['乡墅业主', '设计师', '施工队', '建材商', '机构用户'];
Page({
    /**
     * 页面的初始数据
     */
    data: {
        loginPanel: '',
        loginPanelTitle: '',
        loginSheetVisible: false,
        logoImage: (0, asset_1.resolveAssetPath)('/assets/home/intro-logo.png'),
        navSafeTop: 0,
        navBarHeight: 88,
        navContentHeight: 44,
        navSideWidth: 88,
        username: '',
        password: '',
        phone: '',
        smsCode: '',
        smsCountdown: 0,
        loading: false,
        completingProfile: false,
        profileError: '',
        inviteCode: '', // 邀请码（从分享链接或上一页传入，注册时填写可得双方奖励）
        agreedPrivacy: false,
        identityPopupVisible: false,
        identityOptions: USER_IDENTITY_OPTIONS,
        selectedIdentity: '',
        pendingLoginResult: null,
        accountOnly: false,
        shareView: false,
        noteMode: false,
        noteCover: '',
        noteAuthor: '',
        noteSharedByAuthor: false,
        noteAvatar: '',
        noteTitle: '',
        noteSummary: '',
        resumeNote: false,
    },
    /**
     * 生命周期函数--监听页面加载
     */
    onLoad(options) {
        this._authPageUnloaded = false;
        this._authPageEpoch = (this._authPageEpoch || 0) + 1;
        this._shareProfileConfirmationEmitted = false;
        this.initNavLayout();
        this.setData({
            accountOnly: options.from === 'ai-action',
            shareView: options.from === 'share-view',
        });
        if (this.data.shareView)
            this.loadNotePreview();
        // 检查是否已登录
        const token = wx.getStorageSync('token');
        const agreedPrivacy = wx.getStorageSync(LOGIN_PRIVACY_AGREEMENT_STORAGE_KEY) === true;
        const username = options.username || '';
        if (token) {
            // 组件在 onReady 才可用；有效登录也必须重新核验服务器资料。
            return;
        }
        // 邀请码：优先从本页参数，否则从全局缓存（分享进入首页后跳转登录时带过来）
        const inviteCode = options.invite_code || wx.getStorageSync('pending_invite_code') || '';
        if (options.invite_code) {
            wx.setStorageSync('pending_invite_code', inviteCode);
        }
        if (options.type === 'password') {
            this.setData({
                username: username || this.data.username,
                inviteCode: inviteCode || this.data.inviteCode,
                agreedPrivacy,
            });
            this.openLoginSheet('password', '账号登录');
        }
        else {
            this.setData({
                username: username || this.data.username,
                inviteCode: inviteCode || this.data.inviteCode,
                agreedPrivacy,
            });
        }
    },
    loadNotePreview() {
        // 只从阅读页取已解析的作品标识；卡片参数里的标题、作者、图片都不可信。
        const stack = getCurrentPages();
        const reader = stack[stack.length - 2];
        if (reader?.route !== 'pages/contentreader/contentreader')
            return;
        const entry = reader.options || {};
        if (entry.team_root_id !== undefined || entry.management_preview === '1' || entry.workbench_preview === '1')
            return;
        const id = String(entry.content_id || '');
        const version = Number(entry.content_version);
        if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
            return;
        const base = API_BASE_URL + '/api/v1/miniprogram/tracking/contents/' + id + '/versions/' + version;
        this.setData({ noteMode: true });
        // 登录页的通用分享卡不携带笔记上下文，转发入口保留在阅读页。
        wx.hideShareMenu?.({ menus: ['shareAppMessage', 'shareTimeline'] });
        // 阅读页会在解析分享后清除 options.st，原始入口仍由访问校验层持有。
        const shareToken = String(reader.__accessOptions?.st || entry.st || '');
        wx.request({
            url: base + '/share-preview', method: 'GET', timeout: 6000,
            header: /^[A-Za-z0-9_-]{8,128}$/.test(shareToken) ? { 'X-Share-Token': shareToken } : {},
            success: (response) => {
                if (this._authPageUnloaded)
                    return;
                const card = response.data?.data;
                if (response.statusCode !== 200 || response.data?.code !== 0 || card?.content_id !== id || card.version !== version)
                    return;
                this.setData({
                    noteAuthor: String(card.author?.display_name || '').trim(),
                    noteSharedByAuthor: card.shared_by_author === true,
                    noteAvatar: (0, profile_validation_1.hasSavedAvatar)(card.author?.avatar) ? card.author.avatar : '',
                    noteTitle: String(card.title || '').trim(),
                    noteSummary: String(card.summary || '').trim(),
                });
                // 关联项目和已撤回的作品没有公开预览，不能单独请求它们的封面。
                wx.downloadFile({
                    url: base + '/share-cover?format=timeline-cover', timeout: 8000,
                    success: result => {
                        if (!this._authPageUnloaded && result.statusCode === 200 && result.tempFilePath) {
                            this.setData({ noteCover: result.tempFilePath });
                        }
                    },
                    fail: () => {
                        if (!this._authPageUnloaded)
                            console.warn('笔记封面加载失败，使用默认图片');
                    },
                });
            },
            fail: () => {
                if (!this._authPageUnloaded)
                    console.warn('笔记预览暂不可用，保留登录入口');
            },
        });
    },
    onNoteCoverError() { this.setData({ noteCover: '' }); },
    onNoteAvatarError() { this.setData({ noteAvatar: '' }); },
    onCloseNoteProfile() {
        this.setData({ completingProfile: false, resumeNote: true, profileError: '' });
    },
    onNoteContinue() {
        if (this.data.loading)
            return;
        if (wx.getStorageSync('token'))
            return this.enterAppAfterLogin();
        return this.handleWechatLogin();
    },
    onReady() {
        if (wx.getStorageSync('token'))
            void this.enterAppAfterLogin();
    },
    initNavLayout() {
        try {
            const systemInfo = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
            const menuRect = typeof wx.getMenuButtonBoundingClientRect === 'function'
                ? wx.getMenuButtonBoundingClientRect()
                : null;
            const safeTop = Number(systemInfo.statusBarHeight || systemInfo.safeArea?.top || 0);
            if (menuRect && menuRect.bottom > 0) {
                const menuTop = Number(menuRect.top || safeTop);
                const menuHeight = Number(menuRect.height || 32);
                const contentHeight = Math.max(menuHeight, 36);
                const bottomGap = 8;
                this.setData({
                    navSafeTop: menuTop,
                    navBarHeight: Math.ceil(menuTop + contentHeight + bottomGap),
                    navContentHeight: contentHeight,
                    navSideWidth: Number(systemInfo.windowWidth - menuRect.left),
                });
                return;
            }
            this.setData({
                navSafeTop: safeTop,
                navBarHeight: safeTop + 52,
                navContentHeight: 44,
                navSideWidth: 96,
            });
        }
        catch (_error) {
            this.setData({
                navSafeTop: 20,
                navBarHeight: 64,
                navContentHeight: 44,
                navSideWidth: 96,
            });
        }
    },
    openLoginSheet(panel, title) {
        if (this._sheetCloseTimer) {
            clearTimeout(this._sheetCloseTimer);
            this._sheetCloseTimer = null;
        }
        this.setData({
            loginPanel: panel,
            loginPanelTitle: title,
            loginSheetVisible: false,
        });
        setTimeout(() => {
            if (this.data.loginPanel === panel) {
                this.setData({ loginSheetVisible: true });
            }
        }, 30);
    },
    openPhoneLogin() {
        if (!this.ensureAgreementAccepted()) {
            return;
        }
        this.openLoginSheet('phone', '手机登录');
    },
    openPasswordLogin() {
        if (!this.ensureAgreementAccepted()) {
            return;
        }
        this.openLoginSheet('password', '账号登录');
    },
    openEnterpriseLogin() {
        if (!this.ensureAgreementAccepted()) {
            return;
        }
        this.openLoginSheet('enterprise', '企业登录');
    },
    closeLoginPanel() {
        if (!this.data.loginPanel) {
            return;
        }
        this.setData({ loginSheetVisible: false });
        if (this._sheetCloseTimer) {
            clearTimeout(this._sheetCloseTimer);
        }
        this._sheetCloseTimer = setTimeout(() => {
            this.setData({
                loginPanel: '',
                loginPanelTitle: '',
            });
            this._sheetCloseTimer = null;
        }, 320);
    },
    goBack() {
        wx.navigateBack({
            delta: 1,
            fail: () => {
                wx.switchTab({
                    url: '/pages/index/index',
                    fail: () => {
                        wx.reLaunch({
                            url: '/pages/index/index',
                        });
                    },
                });
            },
        });
    },
    /**
     * 用户名输入
     */
    onUsernameInput(e) {
        this.setData({
            username: e.detail.value,
        });
    },
    /**
     * 密码输入
     */
    onPasswordInput(e) {
        this.setData({
            password: e.detail.value,
        });
    },
    goToPasswordRecovery() {
        const username = String(this.data.username || '').trim();
        const query = username ? `?username=${encodeURIComponent(username)}` : '';
        wx.navigateTo({
            url: `/pages/passwordrecovery/passwordrecovery${query}`,
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onPhoneInput(e) {
        this.setData({ phone: e.detail.value });
    },
    onSmsCodeInput(e) {
        this.setData({ smsCode: e.detail.value });
    },
    async sendSmsCode() {
        const phone = (this.data.phone || '').trim();
        if (!/^1\d{10}$/.test(phone)) {
            wx.showToast({ title: '请输入正确的11位手机号', icon: 'none' });
            return;
        }
        if (this.data.smsCountdown > 0)
            return;
        try {
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/sms/send`,
                    method: 'POST',
                    data: { phone },
                    header: { 'Content-Type': 'application/json' },
                    success: resolve,
                    fail: reject,
                });
            });
            const data = res.data;
            if (res.statusCode === 200 && data && data.code === 0) {
                wx.showToast({ title: '验证码已发送', icon: 'success' });
                this.startSmsCountdown();
            }
            else {
                wx.showToast({ title: (data && data.msg) || '发送失败', icon: 'none' });
            }
        }
        catch (err) {
            wx.showToast({ title: '发送失败', icon: 'none' });
        }
    },
    smsHidden: false,
    smsTimer: null,
    onShow() {
        this.smsHidden = false;
        this.smsTimer?.resume();
    },
    onHide() {
        this.smsHidden = true;
        this.smsTimer?.pause();
    },
    startSmsCountdown() {
        this.smsTimer?.pause();
        this.smsTimer = (0, sms_countdown_1.createSmsCountdown)(seconds => {
            if (this.data.smsCountdown !== seconds)
                this.setData({ smsCountdown: seconds });
        });
        if (!this.smsHidden)
            this.smsTimer.resume();
    },
    // 同一页面生命周期和同一账号才拥有异步结果的写回权。
    captureLoginContext() {
        return { token: wx.getStorageSync('token') || '', userID: Number(wx.getStorageSync('userInfo')?.id || 0), epoch: this._authPageEpoch || 0 };
    },
    isLoginContextCurrent(context) {
        return !this._authPageUnloaded
            && context.epoch === (this._authPageEpoch || 0)
            && context.token === (wx.getStorageSync('token') || '')
            && context.userID === Number(wx.getStorageSync('userInfo')?.id || 0);
    },
    shouldChooseIdentity(loginResult) {
        return loginResult?.is_new_user === true && !this.data.shareView;
    },
    async handlePhoneLogin() {
        if (this.data.loading)
            return;
        const phone = (this.data.phone || '').trim();
        const code = (this.data.smsCode || '').trim();
        if (!/^1\d{10}$/.test(phone)) {
            wx.showToast({ title: '请输入正确的11位手机号', icon: 'none' });
            return;
        }
        if (!code) {
            wx.showToast({ title: '请输入验证码', icon: 'none' });
            return;
        }
        if (!this.ensureAgreementAccepted())
            return;
        const context = this.captureLoginContext();
        if (!this.isLoginContextCurrent(context))
            return;
        this.setData({ loading: true });
        try {
            const deviceID = await this.ensureDeviceId();
            if (!this.isLoginContextCurrent(context))
                return;
            const inviteCode = this.data.inviteCode || '';
            const loginResult = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/login/phone`,
                    method: 'POST',
                    timeout: 15000,
                    data: {
                        phone,
                        code,
                        device_id: deviceID || '',
                        invite_code: inviteCode || undefined,
                    },
                    header: { 'Content-Type': 'application/json' },
                    success: (res) => {
                        const data = res.data;
                        if (res.statusCode === 200 && data && data.code === 0) {
                            resolve(data.data || {});
                        }
                        else {
                            reject(new Error((data && data.msg) || '登录失败'));
                        }
                    },
                    fail: reject,
                });
            });
            if (!this.isLoginContextCurrent(context))
                return;
            const token = loginResult.token;
            if (!token)
                throw new Error('登录结果缺少 token');
            if (inviteCode && wx.getStorageSync('pending_invite_code') === inviteCode) {
                wx.removeStorageSync('pending_invite_code');
            }
            wx.setStorageSync('token', token);
            wx.setStorageSync('userInfo', {
                id: loginResult.id,
                username: loginResult.username,
                token: loginResult.token,
                ...loginResult,
            });
            context.token = token;
            context.userID = Number(loginResult.id || 0);
            // 新用户弹出身份选择
            if (this.shouldChooseIdentity(loginResult)) {
                this.setData({ loading: false, identityPopupVisible: true, pendingLoginResult: loginResult });
                this.closeLoginPanel();
            }
            else {
                this.closeLoginPanel();
                await this.enterAppAfterLogin();
            }
        }
        catch (error) {
            if (!this.isLoginContextCurrent(context))
                return;
            console.error('手机登录失败:', error);
            wx.showToast({ title: error.message || '登录失败', icon: 'none', duration: 2000 });
            this.setData({ loading: false });
        }
    },
    async onIdentitySelect(e) {
        const identity = e.currentTarget.dataset.identity;
        const loginResult = this.data.pendingLoginResult;
        if (!USER_IDENTITY_OPTIONS.includes(identity)) {
            wx.showToast({ title: '请选择有效身份', icon: 'none' });
            return;
        }
        const context = this.captureLoginContext();
        if (!this.isLoginContextCurrent(context) || !context.token || (loginResult && (loginResult.token !== context.token || Number(loginResult.id) !== context.userID)))
            return;
        try {
            const token = context.token;
            const deviceID = await this.ensureDeviceId();
            if (!this.isLoginContextCurrent(context))
                return;
            const apiPath = '/api/v1/miniprogram/profile/identity';
            const body = { identity_type: identity };
            const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, deviceID);
            const headers = {
                ...(0, parameter_1.paramsToHeaders)(params),
                'Content-Type': 'application/json',
            };
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'PUT',
                    timeout: 15000,
                    data: body,
                    header: headers,
                    success: resolve,
                    fail: reject,
                });
            });
            if (!this.isLoginContextCurrent(context))
                return;
            const data = res.data || {};
            if (res.statusCode !== 200 || data.code !== 0) {
                throw new Error(data.msg || '身份保存失败');
            }
            wx.setStorageSync('userInfo', {
                ...(wx.getStorageSync('userInfo') || {}),
                ...(loginResult || {}),
                identity_type: identity,
            });
            this.setData({ identityPopupVisible: false, selectedIdentity: identity, pendingLoginResult: null });
        }
        catch (error) {
            if (!this.isLoginContextCurrent(context))
                return;
            wx.showToast({ title: error.message || '身份保存失败', icon: 'none' });
            return;
        }
        // 身份确认后继续核验资料，缺失项在当前登录卡内补充。
        if (this.isLoginContextCurrent(context))
            await this.enterAppAfterLogin();
    },
    skipIdentity() {
        wx.showToast({ title: '请选择身份后继续', icon: 'none' });
    },
    // 资料读取失败保持当前页；只使用同一有效登录的服务器回读结果。
    async enterAppAfterLogin() {
        const context = this.captureLoginContext();
        if (!this.isLoginContextCurrent(context))
            return false;
        const revision = (this._profileCheckRevision || 0) + 1;
        this._profileCheckRevision = revision;
        const current = () => this.isLoginContextCurrent(context) && this._profileCheckRevision === revision;
        this.setData({ loading: true, profileError: '' });
        try {
            if (this.data.accountOnly) {
                this.navigateToIndexAfterLogin(context.token);
                return true;
            }
            const { token, profile } = await this.fetchVerifiedProfile();
            if (!current())
                return false;
            if (!(0, profile_validation_1.hasCompleteProfile)(profile)) {
                const guard = this.selectComponent('#nicknameGuard');
                if (!guard || typeof guard.show !== 'function')
                    throw new Error('资料填写暂不可用，请重试');
                guard.show({ required: true, userID: Number(profile.id), nickname: String(profile.nickname || ''), avatar: String(profile.avatar || '') });
                this.setData({ completingProfile: true });
                return false;
            }
            wx.setStorageSync('userInfo', { ...(wx.getStorageSync('userInfo') || {}), ...profile, id: Number(profile.id), nickname: String(profile.nickname).trim(), avatar: String(profile.avatar).trim(), token });
            this.setData({ completingProfile: false });
            this.emitPrivateNoteProfileConfirmed(token, Number(profile.id));
            this.navigateToIndexAfterLogin(token);
            return true;
        }
        catch (error) {
            console.error('登录资料核验失败:', error);
            if (current()) {
                if (error.status === 401) {
                    wx.removeStorageSync('token');
                    wx.removeStorageSync('userInfo');
                    const guard = this.selectComponent('#nicknameGuard');
                    guard?.setData?.({ visible: false });
                    this.setData({ completingProfile: false, resumeNote: false });
                }
                this.setData({ loading: false, profileError: error.message || '个人资料读取失败，请重试' });
            }
            return false;
        }
        finally {
            if (current())
                this.setData({ loading: false });
        }
    },
    async fetchVerifiedProfile() {
        const context = this.captureLoginContext();
        const token = context.token;
        const accountID = context.userID;
        if (!this.isLoginContextCurrent(context))
            throw new Error('登录页面已关闭');
        if (!token)
            throw new Error('请先登录');
        const apiPath = '/api/v1/miniprogram/profile';
        const deviceID = await this.ensureDeviceId();
        if (!this.isLoginContextCurrent(context))
            throw new Error('账号或登录页面已变化，请重新检查资料');
        const headers = (0, parameter_1.paramsToHeaders)((0, parameter_1.generateRequestParams)(token, {}, apiPath, deviceID));
        const res = await new Promise((resolve, reject) => {
            wx.request({ url: `${API_BASE_URL}${apiPath}`, method: 'GET', header: headers, timeout: 15000, success: resolve, fail: reject, __profileAccessResponseHandled: true });
        });
        if (!this.isLoginContextCurrent(context))
            throw new Error('账号或登录页面已变化，请重新检查资料');
        if (res.statusCode === 401 || res.data?.code === 401) {
            const error = new Error('登录已过期，请重新登录');
            error.status = 401;
            throw error;
        }
        if (res.statusCode !== 200 || res.data?.code !== 0)
            throw new Error(res.data?.msg || '个人资料读取失败，请重试');
        const profile = res.data.data || {};
        const id = Number(profile.id);
        if (!Number.isSafeInteger(id) || id <= 0 || (accountID && id !== accountID))
            throw new Error('账号资料不匹配');
        return { token, profile };
    },
    navigateToIndexAfterLogin(token) {
        const context = this.captureLoginContext();
        if (!token || token !== context.token || !this.isLoginContextCurrent(context))
            return;
        wx.showToast({ title: '登录成功', icon: 'success', duration: 1000 });
        const goHome = () => {
            if (!this.isLoginContextCurrent(context))
                return;
            wx.switchTab({ url: '/pages/index/index', fail: () => {
                    if (this.isLoginContextCurrent(context))
                        wx.reLaunch({ url: '/pages/index/index' });
                } });
        };
        // 从分享内容进入完整登录页时返回原页，由原页再次核验后继续加载。
        if (typeof getCurrentPages === 'function' && getCurrentPages().length > 1) {
            wx.navigateBack({ delta: 1, fail: goHome });
        }
        else {
            goHome();
        }
    },
    emitPrivateNoteProfileConfirmed(token, userID) {
        if (!this.data.shareView || this._shareProfileConfirmationEmitted)
            return;
        const context = this.captureLoginContext();
        if (!token || token !== context.token || !Number.isSafeInteger(userID) || userID <= 0 || userID !== context.userID)
            return;
        const channel = this.getOpenerEventChannel?.();
        if (!channel || typeof channel.emit !== 'function')
            return;
        channel.emit('privateNoteProfileConfirmed', { token, userID });
        this._shareProfileConfirmationEmitted = true;
    },
    onNicknameSkipped() { return this.enterAppAfterLogin(); },
    onNicknameCompleted(event) {
        const detail = event?.detail || {};
        const context = this.captureLoginContext();
        if (this.data.shareView && (detail.token !== context.token || Number(detail.profile?.id) !== context.userID))
            return;
        return this.enterAppAfterLogin();
    },
    onProfileAuthRequired() { return this.enterAppAfterLogin(); },
    onRetryProfile() { return this.enterAppAfterLogin(); },
    toggleAgreement() {
        this.setAgreement(!this.data.agreedPrivacy);
    },
    setAgreement(agreedPrivacy) {
        wx.setStorageSync(LOGIN_PRIVACY_AGREEMENT_STORAGE_KEY, agreedPrivacy);
        this.setData({ agreedPrivacy });
    },
    openPrivacyPolicy() {
        wx.navigateTo({
            url: '/pages/privacy/privacy?from=login&type=privacy',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    openUserAgreement() {
        wx.navigateTo({
            url: '/pages/privacy/privacy?from=login&type=agreement',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    ensureAgreementAccepted() {
        if (this.data.agreedPrivacy) {
            return true;
        }
        wx.showToast({
            title: '请先阅读并同意用户协议和隐私政策',
            icon: 'none',
            duration: 2500,
        });
        return false;
    },
    async ensureDeviceId() {
        let deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)();
        if (!deviceID) {
            try {
                deviceID = await (0, deviceFingerprint_1.generateDeviceFingerprint)();
                if (deviceID) {
                    (0, deviceFingerprint_1.cacheDeviceFingerprint)(deviceID);
                }
            }
            catch (error) {
                console.error('生成设备指纹异常:', error);
            }
        }
        return deviceID || '';
    },
    /**
     * 微信登录
     */
    async handleWechatLogin() {
        if (this.data.loading) {
            return;
        }
        const context = this.captureLoginContext();
        if (!this.isLoginContextCurrent(context))
            return;
        this.setData({ loading: true });
        // 业务登录从 code 换取到 token 落盘全程持有保护，静默换码在此期间一律让路。
        const reservation = beginBusinessWechatLogin();
        this._cancelWechatLogin = () => {
            this._cancelWechatLogin = null;
            reservation.release();
        };
        try {
            if (!this.data.agreedPrivacy) {
                const agreed = await (0, wechat_login_agreement_1.confirmWechatLoginAgreement)();
                if (!agreed || !this.isLoginContextCurrent(context))
                    return;
                this.setAgreement(true);
            }
            // 1. 获取设备指纹（优先使用缓存的）
            let deviceID = await this.ensureDeviceId();
            if (!this.isLoginContextCurrent(context))
                return;
            if (!deviceID) {
                deviceID = 'temp_' + Date.now();
            }
            // 2. 已在途的静默换码先结束，再取业务登录 code：两次 wx.login 并发会刷新登录态，
            //    可能让用户随后依赖 session_key 的动作（如手机号解密）失败。
            await reservation.ready;
            if (!this.isLoginContextCurrent(context))
                return;
            const loginRes = await new Promise((resolve, reject) => {
                wx.login({
                    success: resolve,
                    fail: reject,
                });
            });
            if (!this.isLoginContextCurrent(context))
                return;
            if (!loginRes.code) {
                wx.showToast({
                    title: '获取登录code失败',
                    icon: 'none',
                });
                this.setData({ loading: false });
                return;
            }
            // 3. 调用后端登录API（携带邀请码时，新用户注册双方各得50灵石）
            const inviteCode = this.data.inviteCode || '';
            const loginResult = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/login`,
                    method: 'POST',
                    timeout: 15000,
                    data: {
                        code: loginRes.code,
                        device_id: deviceID,
                        invite_code: inviteCode || undefined,
                    },
                    header: {
                        'Content-Type': 'application/json',
                    },
                    success: (res) => {
                        const data = res.data;
                        if (res.statusCode === 200 && data.code === 0) {
                            resolve(data.data || {});
                        }
                        else {
                            reject(new Error(data.msg || '登录失败'));
                        }
                    },
                    fail: (err) => {
                        reject(err);
                    },
                });
            });
            // 4. 保存 token 和用户信息（兼容后端只返回 id/username/token）
            if (!this.isLoginContextCurrent(context))
                return;
            const token = loginResult.token;
            if (!token) {
                throw new Error('登录结果缺少 token');
            }
            if (inviteCode && wx.getStorageSync('pending_invite_code') === inviteCode) {
                wx.removeStorageSync('pending_invite_code');
            }
            wx.setStorageSync('token', token);
            wx.setStorageSync('userInfo', {
                id: loginResult.id,
                username: loginResult.username,
                token: loginResult.token,
                ...loginResult,
            });
            context.token = token;
            context.userID = Number(loginResult.id || 0);
            reservation.release();
            if (this.shouldChooseIdentity(loginResult)) {
                this.setData({ loading: false, identityPopupVisible: true, pendingLoginResult: loginResult });
                this.closeLoginPanel();
                return;
            }
            this.closeLoginPanel();
            // 5. 检查昵称是否完善（未完善则弹强制弹窗，完成后由 completed 事件继续跳转）
            await this.enterAppAfterLogin();
        }
        catch (error) {
            if (!this.isLoginContextCurrent(context))
                return;
            console.error('登录失败:', error);
            wx.showToast({
                title: error.message || '登录失败',
                icon: 'none',
                duration: 2000,
            });
            this.setData({ loading: false });
        }
        finally {
            reservation.release();
            if (this.isLoginContextCurrent(context))
                this.setData({ loading: false });
        }
    },
    /**
     * 账号密码登录
     */
    async handlePasswordLogin() {
        if (this.data.loading || !this.data.username || !this.data.password) {
            return;
        }
        if (!this.ensureAgreementAccepted()) {
            return;
        }
        const inviteCode = this.data.inviteCode;
        const context = this.captureLoginContext();
        if (!this.isLoginContextCurrent(context))
            return;
        this.setData({ loading: true });
        try {
            const deviceID = await this.ensureDeviceId();
            if (!this.isLoginContextCurrent(context))
                return;
            if (!deviceID) {
                throw new Error('获取设备信息失败，请稍后重试');
            }
            // 调用后端账号密码登录API
            const loginResult = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/login/password`,
                    method: 'POST',
                    timeout: 15000,
                    data: {
                        username: this.data.username,
                        password: this.data.password,
                        device_id: deviceID,
                    },
                    header: {
                        'Content-Type': 'application/json',
                    },
                    success: (res) => {
                        const data = res.data;
                        if (res.statusCode === 200 && data) {
                            if (data.code === 0) {
                                resolve(data.data);
                                return;
                            }
                            reject(new Error(data.msg || '登录失败'));
                            return;
                        }
                        reject(new Error(`登录请求失败: ${res.statusCode}`));
                    },
                    fail: (err) => {
                        reject(err);
                    },
                });
            });
            // 保存token和用户信息
            if (!this.isLoginContextCurrent(context))
                return;
            const token = loginResult.token;
            if (!token)
                throw new Error('登录结果缺少 token');
            if (inviteCode && wx.getStorageSync('pending_invite_code') === inviteCode) {
                wx.removeStorageSync('pending_invite_code');
            }
            wx.setStorageSync('token', token);
            wx.setStorageSync('userInfo', loginResult);
            context.token = token;
            context.userID = Number(loginResult.id || 0);
            // 新用户弹出身份选择
            if (this.shouldChooseIdentity(loginResult)) {
                this.setData({ loading: false, identityPopupVisible: true, pendingLoginResult: loginResult });
                this.closeLoginPanel();
                return;
            }
            this.closeLoginPanel();
            await this.enterAppAfterLogin();
        }
        catch (error) {
            if (!this.isLoginContextCurrent(context))
                return;
            console.error('登录失败:', error);
            wx.showToast({
                title: error.message || '登录失败',
                icon: 'none',
                duration: 2000,
            });
            this.setData({ loading: false });
        }
    },
    onUnload() {
        this._authPageUnloaded = true;
        this._cancelWechatLogin?.();
        this._authPageEpoch = (this._authPageEpoch || 0) + 1;
        this._profileCheckRevision = (this._profileCheckRevision || 0) + 1;
        this.smsHidden = true;
        this.smsTimer?.pause();
        if (this._sheetCloseTimer) {
            clearTimeout(this._sheetCloseTimer);
        }
    },
    onShareAppMessage() {
        return {
            title: '甲第灵光 · 登录',
            path: '/pages/login/login',
        };
    },
});
