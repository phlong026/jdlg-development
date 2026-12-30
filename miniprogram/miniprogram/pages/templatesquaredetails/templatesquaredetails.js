"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/templatesquaredetails/templatesquaredetails.ts
const parameter_1 = require("../../utils/parameter");
const content_moderation_message_1 = require("../../utils/content-moderation-message");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const asset_1 = require("../../utils/asset");
const perf_1 = require("../../utils/perf");
const shareImage_1 = require("../../utils/shareImage");
const favoriteApi_1 = require("../../utils/favoriteApi");
const templateBudget_1 = require("../../utils/templateBudget");
// API基础地址
const API_BASE_URL = 'https://api.jiadilingguang.com'; // 根据实际情况修改
const LOCAL_ENTERPRISE_WECHAT_QRCODE = (0, asset_1.resolveAssetPath)('/assets/企业微信二维码.png');
const PAGE_BACKGROUND_TOP = '#e6daca';
const PAGE_BACKGROUND_BOTTOM = '#fff8ef';
const TEMPLATE_DETAIL_CACHE_TTL = 3 * 60 * 1000;
const DEFAULT_HERO_HEIGHT_PX = 351;
const VIEWER_SOURCE_TTL = 30000;
const SWIPE_COVER_SETTLE_MS = 96;
const HERO_HEAD_START_MS = 96;
const VIEWER_COVER_RESUME_MS = 500;
// Bound the cover wait for callers that use the share callback directly.
const FRIEND_SHARE_IMAGE_WAIT_MS = 800;
function buildPublicTemplateDetailCacheKey(templateId) {
    return `template-detail:public:${Number(templateId || 0)}`;
}
function mapDesignerCertStatusLabel(status) {
    const value = String(status || '').trim();
    if (value === 'approved')
        return '平台认证';
    if (value === 'pending_review')
        return '审核中';
    if (value === 'pending_payment')
        return '待支付';
    if (value === 'rejected')
        return '未通过';
    return '';
}
function getTimelineSharePayload() {
    const shareSourceUrl = this.getPublicShareSourceUrl();
    const timelineImageUrl = this.getPreparedTimelineShareImageUrl(shareSourceUrl);
    if (!this.data.contentReady || !timelineImageUrl) {
        return {};
    }
    return {
        title: `${this.data.templateName || '甲第灵光 · 模板详情'}\n建别墅从这里开始`,
        query: this.buildTemplateShareQuery(shareSourceUrl),
        imageUrl: timelineImageUrl,
        success: () => {
            this.handleShareSuccess();
        },
    };
}
Page({
    /**
     * 页面的初始数据
     */
    data: {
        templateId: 0,
        template: null,
        budget: null,
        contentReady: false,
        timelineShareReady: false,
        publicShareImages: [],
        unlocked: false,
        token: '',
        loading: false,
        // 模板名称、描述、图片（与后端 detail 返回的 name/description/thumbnail/preview_url 对应）
        templateName: '',
        templateDesc: '',
        mainImage: '', // 主要内容区域的主图
        heroNeighborsReady: false,
        heroPreviousIndex: -1,
        heroNextIndex: -1,
        imageList: [], // 多图列表，用于滑动预览
        // UI相关数据
        userInfo: {
            name: '匿名',
            avatar: '',
            title: '设计师',
            userId: 0,
            avatarText: '设',
            certStatusLabel: '',
        },
        noteContent: '没有描述',
        postDate: '',
        commentCount: 0,
        likeCount: 0,
        shareCount: 0,
        shareCountReady: false,
        recentViewCount: null,
        recentViewsLoading: false,
        explicitLikeCount: null,
        favoriteCount: null,
        explicitLiked: null,
        explicitLikeSaving: false,
        isLiked: false,
        favoriteLoading: false,
        savingTemplateNote: false,
        usageCount: 0, // 使用人数
        // 是否有原始 AI 任务（管理员创建的展示模板一般没有）
        hasOriginalTask: true,
        hasMakeSamePrompt: false,
        startingMakeSame: false,
        isExhibitionTemplate: false,
        imageHeight: 500,
        imageHeights: [],
        currentImageIndex: 0,
        shareImageUrl: '',
        shareImageSourceUrl: '',
        timelineShareImageUrl: '',
        timelineShareImageSourceUrl: '',
        navTop: 0,
        navBarHeight: 72,
        heroHeight: DEFAULT_HERO_HEIGHT_PX,
        heroDefaultHeight: DEFAULT_HERO_HEIGHT_PX,
        price: 0,
        isFree: true,
        selectedAction: '',
        primaryActionText: '做同款',
        primaryActionHint: '直接按当前效果图快速生成相似风格',
        statusBadgeText: '免费模板',
        localComments: [],
        commentDraft: '',
        commentHasText: false,
        commentSubmitting: false,
        commentsLoading: false,
        commentsLoadFailed: false,
        commentsAccessStatus: '',
        previewShowMenu: false,
        canDownloadImages: false,
        accountEnhancementState: 'idle',
        accountEnhancementError: '',
        userPhoneVerified: false,
        userRechargeMember: false,
        downloadActionText: '登录后下载',
        downloadActionHint: '登录后可继续验证并下载当前模板图片',
        showEnterpriseWechatModal: false,
        enterpriseWechatQRCodeUrl: '',
        enterpriseWechatTip: '完成手机号授权验证后，可下载保存模板图片。',
        enterpriseWechatVerified: false,
        enterpriseWechatVerifiedAtText: '',
        enterpriseWechatContact: '',
        enterpriseWechatBindTicket: '',
        enterpriseWechatBindStatus: 'pending',
        enterpriseWechatConfigLoaded: false,
        enterpriseWechatConfigLoading: false,
        enterpriseWechatAutoChecking: false,
        enterpriseWechatAutoResumeInProgress: false,
        enterpriseWechatPhoneSubmitting: false,
        pendingDownloadImageIndex: -1,
    },
    enterpriseWechatAutoCheckTimer: null,
    favoriteRequestID: 0,
    explicitLikeRequestID: 0,
    shareCoverTimer: null,
    recentViewsTemplateID: 0,
    recentViewsRequest: null,
    templateNoteOperation: null,
    unlockOperation: null,
    // Keep the anonymous projection separate from the viewer's unlocked originals.
    publicTemplate: null,
    viewerSource: null,
    initialCover: null,
    viewerHidden: false,
    viewerBlocked: false,
    detailRequestID: 0,
    detailLoadedToken: '',
    detailNeedsRefreshOnShow: false,
    requestedShareImageRef: '',
    /**
     * 生命周期函数--监听页面加载
     */
    onLoad(options) {
        const token = wx.getStorageSync('token') || '';
        this.publicTemplate = null;
        this.requestedShareImageRef = String(options.image_ref || '').trim().slice(0, 64);
        this.setData({
            token,
            previewShowMenu: false,
            contentReady: false,
            timelineShareReady: false,
            publicShareImages: [],
            template: null,
            budget: null,
            templateName: '',
            mainImage: '',
            imageList: [],
            heroNeighborsReady: false,
            currentImageIndex: 0,
            shareImageUrl: '',
            shareImageSourceUrl: '',
            timelineShareImageUrl: '',
            timelineShareImageSourceUrl: '',
        });
        this.syncWindowBackground();
        this.initLayoutMetrics();
        this.initUIData();
        const id = options.id ? parseInt(options.id) : 0;
        if (id > 0) {
            this.setData({ templateId: id });
            const hasCachedDetail = Boolean((0, perf_1.getPageCache)(buildPublicTemplateDetailCacheKey(id)));
            void this.loadTemplateDetail(hasCachedDetail);
        }
    },
    /**
     * 生命周期函数--监听页面显示
     */
    onShow() {
        const returning = this.viewerHidden;
        this.viewerHidden = false;
        this.syncWindowBackground();
        const token = wx.getStorageSync('token') || '';
        const tokenChanged = token !== this.detailLoadedToken;
        if (token !== this.data.token) {
            this.finishInitialCover(false);
            this.viewerSource = null;
            this.favoriteRequestID += 1;
            this.explicitLikeRequestID += 1;
            this.stopUnlock();
            this.detailRequestID += 1;
            this.cancelShareCoverTimer();
            this.setData({
                token, unlocked: false, isLiked: false, favoriteLoading: false, savingTemplateNote: false,
                explicitLiked: null, explicitLikeSaving: false, loading: false, template: null, contentReady: false,
                canDownloadImages: false, userPhoneVerified: false, userRechargeMember: false, enterpriseWechatVerified: false,
                mainImage: '', imageList: [], currentImageIndex: 0, heroNeighborsReady: false, pendingDownloadImageIndex: -1,
                showEnterpriseWechatModal: false, accountEnhancementState: 'idle', accountEnhancementError: '',
            });
        }
        if (this.data.showEnterpriseWechatModal && Number(this.data.pendingDownloadImageIndex) >= 0) {
            this.startEnterpriseWechatAutoCheck();
        }
        if (this.data.templateId > 0 && (this.detailNeedsRefreshOnShow || tokenChanged || !this.data.template)) {
            this.detailNeedsRefreshOnShow = false;
            void this.loadTemplateDetail(!!this.data.template);
        }
        else if (returning) {
            this.finishInitialCover(true);
        }
    },
    /**
     * 生命周期函数--监听页面隐藏
     */
    onHide() {
        this.viewerHidden = true;
        if (this.initialCover)
            clearTimeout(this.initialCover.timer);
        this.viewerSource = null;
        if (this.unlockOperation?.loading)
            this.detailNeedsRefreshOnShow = true;
        this.stopUnlock();
        this.cancelShareCoverTimer();
        this.templateNoteOperation = null;
        if (this.data.savingTemplateNote)
            this.setData({ savingTemplateNote: false });
        this.stopEnterpriseWechatAutoCheck();
    },
    onUnload() {
        this.viewerHidden = true;
        this.finishInitialCover(false);
        this.viewerSource = null;
        this.detailRequestID += 1;
        this.stopUnlock();
        this.cancelShareCoverTimer();
        this.recentViewsRequest = null;
        this.explicitLikeRequestID += 1;
        this.favoriteRequestID += 1;
        this.templateNoteOperation = null;
        this.stopEnterpriseWechatAutoCheck();
    },
    async loadCreatorCertificationStatus(userId) {
        const safeUserId = Number(userId || 0);
        if (!safeUserId) {
            return;
        }
        try {
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/designers/${safeUserId}/homepage`,
                    method: 'GET',
                    success: (res) => {
                        const body = (res.data || {});
                        if (res.statusCode === 200 && body.code === 0) {
                            resolve(body.data || {});
                            return;
                        }
                        reject(new Error(body.msg || `请求失败: ${res.statusCode}`));
                    },
                    fail: reject,
                });
            });
            const certStatusLabel = mapDesignerCertStatusLabel(String(data?.profile?.cert_status || ''));
            this.setData({
                userInfo: {
                    ...(this.data.userInfo || {}),
                    certStatusLabel,
                },
            });
        }
        catch (error) {
            this.setData({
                userInfo: {
                    ...(this.data.userInfo || {}),
                    certStatusLabel: '',
                },
            });
        }
    },
    /**
     * 页面相关事件处理函数--监听用户下拉动作
     */
    onPullDownRefresh() {
        if (this.data.templateId > 0) {
            const key = buildPublicTemplateDetailCacheKey(this.data.templateId);
            (0, perf_1.clearPageCache)(key);
            (0, perf_1.clearPageCache)(key + ':pending');
            this.loadTemplateDetail().finally(() => wx.stopPullDownRefresh());
            return;
        }
        wx.stopPullDownRefresh();
    },
    /**
     * 页面上拉触底事件的处理函数
     */
    onReachBottom() {
    },
    initUIData() {
        this.setData({
            enterpriseWechatQRCodeUrl: this.resolveEnterpriseWechatQRCodeUrl(),
            enterpriseWechatVerifiedAtText: '',
            enterpriseWechatContact: '',
            enterpriseWechatBindTicket: '',
            enterpriseWechatBindStatus: 'pending',
            enterpriseWechatConfigLoaded: false,
            enterpriseWechatConfigLoading: false,
            enterpriseWechatAutoChecking: false,
            enterpriseWechatPhoneSubmitting: false,
            showEnterpriseWechatModal: false,
            pendingDownloadImageIndex: -1,
        });
        this.updatePrimaryActionState();
    },
    getFriendSharePayload() {
        if (!this.data.contentReady)
            return null;
        const shareSourceUrl = this.getPublicShareSourceUrl();
        const query = this.buildTemplateShareQuery(shareSourceUrl);
        return {
            title: this.data.templateName || '甲第灵光 · 模板详情',
            path: `/pages/templatesquaredetails/templatesquaredetails?${query}`,
            imageUrl: this.getPreparedShareImageUrl(shareSourceUrl),
            success: () => {
                this.handleShareSuccess();
            },
        };
    },
    onShareAppMessage() {
        const share = this.getFriendSharePayload();
        if (!share)
            return {};
        const shareSourceUrl = this.getPublicShareSourceUrl();
        if (!shareSourceUrl || (this.data.shareImageSourceUrl === shareSourceUrl && this.data.shareImageUrl)) {
            return share;
        }
        this.finishInitialCover(true);
        const promise = new Promise(resolve => {
            const timeout = setTimeout(() => resolve(share), FRIEND_SHARE_IMAGE_WAIT_MS);
            const finish = (imageUrl) => {
                clearTimeout(timeout);
                resolve(imageUrl ? { ...share, imageUrl } : share);
            };
            this.preparePublicShareImage(shareSourceUrl, false, this.shareImageSource(shareSourceUrl)).then(finish, () => finish(''));
        });
        return { ...share, promise };
    },
    getTimelineSharePayload,
    onShareTimeline() { return getTimelineSharePayload.call(this); },
    onCommentInput(e) {
        const commentDraft = String(e.detail.value || '');
        this.setData({
            commentDraft,
            commentHasText: !!commentDraft.trim(),
        });
    },
    onOpenCommentAccess() {
        this.detailNeedsRefreshOnShow = true;
        wx.navigateTo({
            url: this.data.commentsAccessStatus === 'profile'
                ? '/pages/myInformationmodification/myInformationmodification'
                : '/pages/login/login',
        });
    },
    async submitComment() {
        if (!this.data.template || !this.data.templateId || this.data.commentSubmitting || this.data.commentsLoading)
            return;
        const content = String(this.data.commentDraft || '').trim();
        if (!content) {
            wx.showToast({
                title: '请输入评论内容',
                icon: 'none',
            });
            return;
        }
        const token = wx.getStorageSync('token');
        if (!token) {
            wx.showToast({
                title: '请先登录后评论',
                icon: 'none',
            });
            return;
        }
        this.setData({ commentSubmitting: true });
        try {
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const apiPath = `/api/v1/miniprogram/templates/${this.data.templateId}/comments`;
            const requestBody = { content };
            const params = (0, parameter_1.generateRequestParams)(token, requestBody, apiPath, deviceID);
            const headers = {
                ...(0, parameter_1.paramsToHeaders)(params),
                'Content-Type': 'application/json',
            };
            const response = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    timeout: 30000,
                    method: 'POST',
                    header: headers,
                    data: requestBody,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '评论发布失败'));
                            return;
                        }
                        reject(new Error((0, content_moderation_message_1.contentModerationMessage)(res.statusCode) || `请求失败: ${res.statusCode}`));
                    },
                    fail: () => reject(new Error('评论结果未确认，请先刷新核对')),
                });
            });
            const nextComment = this.normalizeCommentItem(response);
            const nextComments = [nextComment, ...this.data.localComments.filter(item => item.id !== nextComment.id)];
            this.setData({
                localComments: nextComments,
                commentCount: Math.max(Number(response.comment_count || 0), nextComments.length),
                commentDraft: '',
                commentHasText: false,
                commentsAccessStatus: '',
            });
            wx.showToast({
                title: '评论已发布',
                icon: 'success',
            });
        }
        catch (error) {
            wx.showToast({
                title: error?.message || '评论发布失败',
                icon: 'none',
            });
        }
        finally {
            this.setData({ commentSubmitting: false });
        }
    },
    loadTemplateRecentViews(templateId) {
        if (!(templateId > 0) || templateId !== this.data.templateId || this.recentViewsRequest?.templateId === templateId)
            return;
        const request = { templateId };
        this.recentViewsRequest = request;
        const isNewTemplate = this.recentViewsTemplateID !== templateId;
        this.recentViewsTemplateID = templateId;
        this.setData({ recentViewsLoading: true, ...(isNewTemplate ? { recentViewCount: null } : {}) });
        const finish = (count) => {
            if (this.recentViewsRequest !== request || this.data.templateId !== templateId)
                return;
            this.recentViewsRequest = null;
            this.setData({ recentViewsLoading: false, recentViewCount: count });
        };
        wx.request({
            url: API_BASE_URL + '/api/v1/miniprogram/templates/' + encodeURIComponent(templateId) + '/views',
            method: 'GET',
            timeout: 2500,
            success: response => {
                const body = (response.data || {});
                const count = body.data?.view_count_30d;
                finish(response.statusCode === 200 && body.code === 0 && typeof count === 'number' && Number.isSafeInteger(count) && count >= 0 ? count : null);
            },
            fail: () => finish(null),
        });
    },
    async toggleTemplateExplicitLike() {
        const token = String(wx.getStorageSync('token') || '');
        if (!token) {
            wx.showToast({ title: '请先登录', icon: 'none' });
            return;
        }
        if (!this.data.contentReady || this.data.explicitLikeCount === null || this.data.explicitLiked === null || this.data.explicitLikeSaving)
            return;
        const templateId = this.data.templateId, requestId = ++this.explicitLikeRequestID;
        const current = () => this.explicitLikeRequestID === requestId && this.data.templateId === templateId
            && token === String(wx.getStorageSync('token') || '');
        const liked = !this.data.explicitLiked;
        this.setData({ explicitLikeSaving: true });
        try {
            const { request } = require('../../utils/phase3-api');
            const result = await request('/api/v1/miniprogram/templates/' + encodeURIComponent(templateId) + '/explicit-like', 'POST', { liked });
            if (!current())
                return;
            if (typeof result.explicit_liked !== 'boolean')
                throw new Error('点赞响应无效');
            this.setData({
                explicitLiked: result.explicit_liked,
                explicitLikeCount: Number.isInteger(result.explicit_like_count) ? result.explicit_like_count : null,
            });
        }
        catch (error) {
            if (current())
                wx.showToast({ title: error?.message || '点赞失败，请重试', icon: 'none' });
        }
        finally {
            if (current())
                this.setData({ explicitLikeSaving: false });
        }
    },
    promptTemplateNoteLogin() {
        wx.showModal({
            title: '登录后另存图文笔记',
            content: '登录后可将模板广场的作品存入自己的图文草稿。',
            confirmText: '去登录',
            success: (result) => {
                if (result.confirm)
                    wx.navigateTo({ url: '/pages/login/login' });
            },
        });
    },
    async saveTemplateNote() {
        const token = String(wx.getStorageSync('token') || '');
        const templateId = Number(this.data.templateId);
        if (this.data.savingTemplateNote || !this.data.contentReady || !(templateId > 0))
            return;
        if (!token) {
            this.promptTemplateNoteLogin();
            return;
        }
        const operation = {};
        this.templateNoteOperation = operation;
        const current = () => this.templateNoteOperation === operation
            && token === String(wx.getStorageSync('token') || '') && this.data.templateId === templateId;
        this.setData({ savingTemplateNote: true });
        try {
            const { request } = require('../../utils/phase3-api');
            const result = await request('/api/v1/miniprogram/workbench/contents/from-template', 'POST', { template_id: templateId }, {}, 50000);
            if (!current())
                return;
            if (!result.content_id)
                throw new Error('未取得图文笔记，请重试');
            wx.navigateTo({ url: '/pages/contentedit/contentedit?id=' + encodeURIComponent(result.content_id) });
        }
        catch (error) {
            if (!current())
                return;
            if (error?.statusCode === 401) {
                this.promptTemplateNoteLogin();
            }
            else if (error?.statusCode === 403 || error?.statusCode === 404) {
                const content = error.message === '该模板不可存为图文笔记'
                    ? '该模板可能已下架或暂时不可用。' : error.message;
                wx.showModal({ title: '暂时无法另存', content, showCancel: false });
            }
            else {
                wx.showToast({ title: error?.message || '保存图文笔记失败', icon: 'none' });
            }
        }
        finally {
            if (current())
                this.setData({ savingTemplateNote: false });
            if (this.templateNoteOperation === operation)
                this.templateNoteOperation = null;
        }
    },
    async onMakeSame() {
        if (this.data.startingMakeSame)
            return;
        this.setData({ selectedAction: 'make_same', startingMakeSame: true });
        try {
            await this.startUseTemplateFlow('make_same');
        }
        finally {
            this.setData({ startingMakeSame: false });
        }
    },
    clearActionSelection() {
        this.setData({ selectedAction: '' });
    },
    onTapShareTemplate() {
        this.clearActionSelection();
        this.retryTrackedSharing?.();
    },
    getSimpleToken() {
        const token = String(wx.getStorageSync('token') || '').trim();
        if (!token) {
            throw new Error('请先登录');
        }
        return token;
    },
    async readDownloadErrorMessage(tempFilePath, fallback) {
        if (!tempFilePath) {
            return fallback;
        }
        try {
            const fileContent = await new Promise((resolve, reject) => {
                wx.getFileSystemManager().readFile({
                    filePath: tempFilePath,
                    encoding: 'utf8',
                    success: (res) => resolve(String(res.data || '')),
                    fail: reject,
                });
            });
            const parsed = JSON.parse(fileContent || '{}');
            const message = String(parsed?.msg || parsed?.message || '').trim();
            return message || fallback;
        }
        catch (error) {
            return fallback;
        }
    },
    saveImageToAlbum(url, loadingTitle, successTitle, downloadHeader = {}) {
        if (!url) {
            wx.showToast({ title: '暂无可保存图片', icon: 'none' });
            return;
        }
        wx.showLoading({ title: loadingTitle });
        const saveResolvedFile = (filePath) => {
            wx.saveImageToPhotosAlbum({
                filePath,
                success: () => {
                    wx.hideLoading();
                    wx.showToast({ title: successTitle, icon: 'success' });
                },
                fail: (err) => {
                    wx.hideLoading();
                    if (String(err?.errMsg || '').includes('auth deny')) {
                        wx.showModal({
                            title: '提示',
                            content: '需要授权相册权限才能保存图片',
                            confirmText: '去设置',
                            success: (modalRes) => {
                                if (modalRes.confirm) {
                                    wx.openSetting();
                                }
                            }
                        });
                        return;
                    }
                    wx.showToast({ title: '保存失败', icon: 'none' });
                }
            });
        };
        if (!/^https?:\/\//i.test(url)) {
            wx.getImageInfo({
                src: url,
                success: (res) => saveResolvedFile(res.path),
                fail: () => {
                    wx.hideLoading();
                    wx.showToast({ title: '读取图片失败', icon: 'none' });
                }
            });
            return;
        }
        wx.downloadFile({
            url,
            header: downloadHeader,
            success: (res) => {
                if (res.statusCode === 200) {
                    saveResolvedFile(res.tempFilePath);
                    return;
                }
                this.readDownloadErrorMessage(res.tempFilePath, '下载失败').then((message) => {
                    wx.hideLoading();
                    wx.showToast({ title: message, icon: 'none' });
                });
            },
            fail: (err) => {
                wx.hideLoading();
                wx.showToast({ title: String(err?.errMsg || '下载失败').includes('domain list') ? '下载域名未配置' : '下载失败', icon: 'none' });
            },
        });
    },
    hasEnterpriseWechatDownloadAccess() {
        return !!this.data.enterpriseWechatVerified && !!String(this.data.enterpriseWechatContact || '').trim();
    },
    queuePendingTemplateDownload(imageIndex) {
        this.setData({
            pendingDownloadImageIndex: typeof imageIndex === 'number' ? Math.max(0, Number(imageIndex)) : Number(this.data.currentImageIndex || 0),
        });
    },
    clearPendingTemplateDownload() {
        this.stopEnterpriseWechatAutoCheck();
        this.setData({
            pendingDownloadImageIndex: -1,
            enterpriseWechatAutoChecking: false,
        });
    },
    startEnterpriseWechatAutoCheck() {
        if (!this.data.showEnterpriseWechatModal || Number(this.data.pendingDownloadImageIndex) < 0) {
            return;
        }
        if (this.enterpriseWechatAutoCheckTimer) {
            if (!this.data.enterpriseWechatAutoChecking) {
                this.setData({ enterpriseWechatAutoChecking: true });
            }
            return;
        }
        const tick = async () => {
            await this.loadEnterpriseWechatConfig(true);
            if (this.hasEnterpriseWechatDownloadAccess()) {
                this.stopEnterpriseWechatAutoCheck();
                await this.resumePendingTemplateDownload();
            }
        };
        this.setData({ enterpriseWechatAutoChecking: true });
        void tick();
        this.enterpriseWechatAutoCheckTimer = setInterval(() => {
            void tick();
        }, 2500);
    },
    stopEnterpriseWechatAutoCheck() {
        if (this.enterpriseWechatAutoCheckTimer) {
            clearInterval(this.enterpriseWechatAutoCheckTimer);
            this.enterpriseWechatAutoCheckTimer = null;
        }
        if (this.data.enterpriseWechatAutoChecking) {
            this.setData({ enterpriseWechatAutoChecking: false });
        }
    },
    resolveEnterpriseWechatQRCodeUrl(url) {
        const qrCodeUrl = String(url || '').trim();
        return qrCodeUrl || LOCAL_ENTERPRISE_WECHAT_QRCODE;
    },
    applyEnterpriseWechatConfig(configData = {}) {
        const verifiedAt = String(configData.enterprise_wechat_verified_at || '').trim();
        const qrcodeUrl = String(configData.enterprise_wechat_qrcode_url || '').trim() || String(this.data.enterpriseWechatQRCodeUrl || '').trim();
        const tipText = String(configData.enterprise_wechat_tip || '').trim() || this.data.enterpriseWechatTip;
        const contact = String(configData.enterprise_wechat_contact || '').trim() || String(this.data.enterpriseWechatContact || '').trim();
        const bindTicket = String(configData.enterprise_wechat_bind_ticket || '').trim() || String(this.data.enterpriseWechatBindTicket || '').trim();
        const bindStatus = String(configData.enterprise_wechat_bind_status || '').trim() || String(this.data.enterpriseWechatBindStatus || '').trim() || 'pending';
        const verified = !!configData.enterprise_wechat_verified && !!contact;
        this.setData({
            enterpriseWechatQRCodeUrl: this.resolveEnterpriseWechatQRCodeUrl(qrcodeUrl),
            enterpriseWechatTip: tipText,
            enterpriseWechatVerified: verified,
            enterpriseWechatVerifiedAtText: verifiedAt,
            enterpriseWechatContact: contact,
            enterpriseWechatBindTicket: bindTicket,
            enterpriseWechatBindStatus: bindStatus,
            userPhoneVerified: verified,
        });
    },
    async loadEnterpriseWechatConfig(force = false) {
        if ((this.data.enterpriseWechatConfigLoaded && !force) || this.data.enterpriseWechatConfigLoading) {
            return;
        }
        let token = '';
        try {
            token = this.getSimpleToken();
        }
        catch (error) {
            wx.showToast({ title: error.message || '请先登录', icon: 'none' });
            return;
        }
        this.setData({ enterpriseWechatConfigLoading: true });
        try {
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/ai/download-config`,
                    method: 'GET',
                    header: { token },
                    success: (requestRes) => {
                        if (requestRes.statusCode === 200 && requestRes.data) {
                            const data = requestRes.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '获取下载配置失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${requestRes.statusCode}`));
                    },
                    fail: reject,
                });
            });
            this.applyEnterpriseWechatConfig(res);
            this.setData({
                enterpriseWechatConfigLoaded: true,
                enterpriseWechatConfigLoading: false,
            });
        }
        catch (error) {
            this.setData({
                enterpriseWechatConfigLoaded: true,
                enterpriseWechatConfigLoading: false,
                enterpriseWechatQRCodeUrl: this.resolveEnterpriseWechatQRCodeUrl(),
                enterpriseWechatVerified: false,
                enterpriseWechatVerifiedAtText: '',
                enterpriseWechatContact: '',
                enterpriseWechatBindTicket: '',
                enterpriseWechatBindStatus: 'pending',
                enterpriseWechatTip: '添加企业微信并留下电话号码后即可下载保存，二维码已为你预置。',
            });
        }
    },
    async openEnterpriseWechatModal() {
        this.setData({ showEnterpriseWechatModal: true });
        await this.loadEnterpriseWechatConfig();
        if (!this.hasEnterpriseWechatDownloadAccess()) {
            this.startEnterpriseWechatAutoCheck();
        }
    },
    closeEnterpriseWechatModal() {
        this.stopEnterpriseWechatAutoCheck();
        this.setData({ showEnterpriseWechatModal: false });
    },
    onEnterpriseWechatContentTap() {
    },
    async verifyEnterpriseWechatPhoneCode(code) {
        const token = this.getSimpleToken();
        const result = await new Promise((resolve, reject) => {
            wx.request({
                url: `${API_BASE_URL}/api/v1/miniprogram/user/ai/wecom/verify-phone`,
                method: 'POST',
                header: {
                    token,
                    'Content-Type': 'application/json',
                },
                data: {
                    code,
                    ticket: String(this.data.enterpriseWechatBindTicket || '').trim(),
                },
                success: (res) => {
                    if (res.statusCode === 200 && res.data) {
                        const data = res.data;
                        if (data.code === 0) {
                            resolve(data.data || {});
                            return;
                        }
                        reject(new Error(data.msg || '手机号验证失败'));
                        return;
                    }
                    reject(new Error(`请求失败: ${res.statusCode}`));
                },
                fail: reject,
            });
        });
        this.applyEnterpriseWechatConfig(result);
        return result;
    },
    async onEnterpriseWechatPhoneAuth(e) {
        const phoneCode = String(e?.detail?.code || '').trim();
        const errorMessage = String(e?.detail?.errMsg || '').trim();
        if (!phoneCode) {
            if (errorMessage.includes('deny') || errorMessage.includes('cancel')) {
                wx.showToast({ title: '你已取消手机号授权', icon: 'none' });
                return;
            }
            wx.showToast({ title: '未获取到手机号授权', icon: 'none' });
            return;
        }
        if (this.data.enterpriseWechatPhoneSubmitting) {
            return;
        }
        this.setData({ enterpriseWechatPhoneSubmitting: true });
        wx.showLoading({ title: '验证中...' });
        try {
            await this.verifyEnterpriseWechatPhoneCode(phoneCode);
            wx.hideLoading();
            this.stopEnterpriseWechatAutoCheck();
            wx.showToast({ title: '验证成功，正在继续下载', icon: 'success' });
            await this.resumePendingTemplateDownload();
        }
        catch (error) {
            wx.hideLoading();
            wx.showToast({ title: String(error?.message || '手机号验证失败'), icon: 'none' });
        }
        finally {
            this.setData({ enterpriseWechatPhoneSubmitting: false });
        }
    },
    previewEnterpriseWechatQRCode() {
        const url = String(this.data.enterpriseWechatQRCodeUrl || '').trim();
        if (!url) {
            wx.showToast({ title: '暂未配置二维码', icon: 'none' });
            return;
        }
        wx.previewImage({
            current: url,
            urls: [url],
            showmenu: true,
        });
    },
    async refreshEnterpriseWechatVerification() {
        await this.loadEnterpriseWechatConfig(true);
        if (this.hasEnterpriseWechatDownloadAccess()) {
            wx.showToast({ title: '验证已完成，正在继续下载', icon: 'success' });
            await this.resumePendingTemplateDownload();
            return;
        }
        wx.showToast({ title: '暂未检测到验证完成', icon: 'none' });
        this.startEnterpriseWechatAutoCheck();
    },
    async continuePendingTemplateDownload() {
        if (Number(this.data.pendingDownloadImageIndex) < 0) {
            return;
        }
        await this.loadEnterpriseWechatConfig(true);
        if (!this.hasEnterpriseWechatDownloadAccess()) {
            this.setData({ showEnterpriseWechatModal: true });
            this.startEnterpriseWechatAutoCheck();
            return;
        }
        await this.resumePendingTemplateDownload();
    },
    async requestTemplateDownloadPayload() {
        const token = this.getSimpleToken();
        const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
        const apiPath = `/api/v1/miniprogram/templates/${this.data.templateId}/download`;
        const requestBody = {};
        const params = (0, parameter_1.generateRequestParams)(token, requestBody, apiPath, deviceID);
        const headers = {
            ...(0, parameter_1.paramsToHeaders)(params),
            'Content-Type': 'application/json',
        };
        const result = await new Promise((resolve, reject) => {
            wx.request({
                url: `${API_BASE_URL}${apiPath}`,
                method: 'POST',
                header: headers,
                data: requestBody,
                success: (requestRes) => {
                    if (requestRes.statusCode === 200 && requestRes.data) {
                        const data = requestRes.data;
                        if (data.code === 0) {
                            resolve(data.data || {});
                            return;
                        }
                        reject(new Error(data.msg || '获取下载地址失败'));
                        return;
                    }
                    reject(new Error(`请求失败: ${requestRes.statusCode}`));
                },
                fail: reject,
            });
        });
        return {
            imageUrls: Array.isArray(result.image_urls) ? result.image_urls.map((item) => String(item || '').trim()).filter(Boolean) : [],
            downloadUrls: Array.isArray(result.download_urls) ? result.download_urls.map((item) => String(item || '').trim()).filter(Boolean) : [],
        };
    },
    buildTemplateDownloadProxyRequest(imageIndex, token) {
        const safeIndex = Math.max(0, Number(imageIndex || 0));
        const apiPath = `/api/v1/miniprogram/templates/${this.data.templateId}/download-file?image_index=${safeIndex}`;
        const params = (0, parameter_1.generateRequestParams)(token, {}, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
        return {
            url: `${API_BASE_URL}${apiPath}`,
            headers: (0, parameter_1.paramsToHeaders)(params),
        };
    },
    async performAuthorizedTemplateDownload(imageIndex = 0) {
        try {
            this.setData({ showEnterpriseWechatModal: false });
            wx.showLoading({ title: '校验下载权限中...' });
            const token = this.getSimpleToken();
            const { imageUrls, downloadUrls } = await this.requestTemplateDownloadPayload();
            const currentImages = Array.isArray(this.data.imageList) ? this.data.imageList : [];
            const safeIndex = Math.max(0, Number(imageIndex || 0));
            const currentUrl = String(currentImages[safeIndex] || this.data.mainImage || '').trim();
            const matchedRawIndex = imageUrls.findIndex((item) => item === currentUrl);
            const targetIndex = matchedRawIndex >= 0 ? matchedRawIndex : safeIndex;
            const proxyRequest = this.buildTemplateDownloadProxyRequest(targetIndex, token);
            const proxyUrl = downloadUrls[targetIndex] || downloadUrls[0] || proxyRequest.url;
            const targetUrl = proxyUrl.startsWith('http://') || proxyUrl.startsWith('https://') ? proxyUrl : `${API_BASE_URL}${proxyUrl}`;
            wx.hideLoading();
            if (!targetUrl) {
                throw new Error('未获取到可下载图片');
            }
            this.clearPendingTemplateDownload();
            this.setData({
                canDownloadImages: true,
                userRechargeMember: true,
                userPhoneVerified: true,
                usageCount: Number(this.data.usageCount || 0) + 1,
                downloadActionText: '下载当前图片',
                downloadActionHint: '已开通下载资格，可保存当前模板图片到相册',
            });
            this.saveImageToAlbum(targetUrl, '保存图片中...', '图片已保存到相册', proxyRequest.headers);
        }
        catch (error) {
            wx.hideLoading();
            const message = String(error?.message || '图片下载失败');
            if (message.includes('手机号') || message.includes('企业微信') || message.includes('联系方式')) {
                this.setData({ showEnterpriseWechatModal: true });
                this.startEnterpriseWechatAutoCheck();
                return;
            }
            if (message.includes('充值')) {
                this.clearPendingTemplateDownload();
                this.promptRechargeAndGo();
                return;
            }
            this.clearPendingTemplateDownload();
            wx.showToast({ title: message, icon: 'none' });
        }
    },
    promptRechargeAndGo() {
        wx.showModal({
            title: '查看下载权益',
            content: '下载模板图片需要有效的下载权益。你可以到充值中心查看当前状态、有效期和可选档位。',
            confirmText: '查看权益',
            success: (res) => {
                if (res.confirm) {
                    this.detailNeedsRefreshOnShow = true;
                    wx.navigateTo({ url: '/pages/topupcenter/topupcenter' });
                }
            }
        });
    },
    onDownloadTemplateImage() {
        this.setData({ selectedAction: '' });
        const targetIndex = Number(this.data.currentImageIndex || 0);
        if (!(this.data.imageList || []).length && !this.data.mainImage) {
            wx.showToast({ title: '暂无可下载图片', icon: 'none' });
            return;
        }
        const token = String(wx.getStorageSync('token') || '').trim();
        if (!token) {
            wx.showModal({
                title: '登录后下载',
                content: '模板图片下载属于专属权益，请先登录后继续操作。',
                confirmText: '去登录',
                success: (res) => {
                    if (res.confirm) {
                        this.detailNeedsRefreshOnShow = true;
                        wx.navigateTo({ url: '/pages/login/login' });
                    }
                }
            });
            return;
        }
        this.queuePendingTemplateDownload(targetIndex);
        this.loadEnterpriseWechatConfig(true).then(async () => {
            if (!this.hasEnterpriseWechatDownloadAccess()) {
                this.setData({ showEnterpriseWechatModal: true });
                this.startEnterpriseWechatAutoCheck();
                return;
            }
            if (!this.data.userRechargeMember) {
                this.promptRechargeAndGo();
                return;
            }
            await this.performAuthorizedTemplateDownload(targetIndex);
        }).catch(() => {
            wx.showToast({ title: '获取下载资格失败', icon: 'none' });
        });
    },
    saveEnterpriseWechatQRCode() {
        const url = String(this.data.enterpriseWechatQRCodeUrl || '').trim();
        if (!url) {
            wx.showToast({ title: '暂未配置二维码', icon: 'none' });
            return;
        }
        this.saveImageToAlbum(url, '保存二维码中...', '二维码已保存');
    },
    async loadTemplateAccountEnhancement(expectedToken) {
        const token = String(expectedToken || '').trim();
        if (!token || token !== String(wx.getStorageSync('token') || '').trim())
            return;
        const requestID = this.detailRequestID;
        const apiPath = `/api/v1/miniprogram/templates/${this.data.templateId}/detail`;
        const params = (0, parameter_1.generateRequestParams)(token, {}, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
        const explicitLikeRequestID = this.explicitLikeRequestID;
        const favoriteRequestID = this.favoriteRequestID;
        this.setData({ accountEnhancementState: 'loading', accountEnhancementError: '' });
        try {
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    timeout: 15000,
                    header: { ...(0, parameter_1.paramsToHeaders)(params), 'Content-Type': 'application/json' },
                    data: {},
                    success: (requestRes) => {
                        const body = (requestRes.data || {});
                        if (requestRes.statusCode === 200 && body.code === 0) {
                            resolve(body.data || {});
                            return;
                        }
                        const requestError = new Error('账号权益请求失败');
                        requestError.statusCode = Number(requestRes.statusCode || 0);
                        requestError.responseCode = Number(body.code || 0);
                        requestError.errorType = 'http';
                        reject(requestError);
                    },
                    fail: () => {
                        const requestError = new Error('账号权益请求失败');
                        requestError.errorType = 'network';
                        reject(requestError);
                    },
                });
            });
            if (requestID !== this.detailRequestID || token !== String(wx.getStorageSync('token') || '').trim() || token !== String(this.data.token || '').trim())
                return;
            if (Number(res.id) !== this.data.templateId)
                throw new Error('模板标识不匹配');
            // 账号资料中的损坏响应仍需进入可重试状态，不能覆盖已加载的公开图。
            const images = typeof res.images === 'string' ? JSON.parse(res.images || '[]') : res.images;
            const imageList = (0, templateBudget_1.templateGallery)({ ...res, images });
            const mainImage = imageList[0] || this.data.mainImage || '';
            const currentImageIndex = Math.max(0, imageList.indexOf(this.getCurrentShareSourceUrl()));
            this.viewerBlocked = false;
            this.setData({
                template: res,
                explicitLiked: this.explicitLikeRequestID === explicitLikeRequestID && !this.data.explicitLikeSaving
                    ? (typeof res.explicit_liked === 'boolean' ? res.explicit_liked : null) : this.data.explicitLiked,
                explicitLikeCount: this.explicitLikeRequestID === explicitLikeRequestID && !this.data.explicitLikeSaving && Number.isInteger(res.explicit_like_count)
                    ? res.explicit_like_count : this.data.explicitLikeCount,
                favoriteCount: this.favoriteRequestID === favoriteRequestID && !this.data.favoriteLoading && Number.isInteger(res.favorite_count)
                    ? res.favorite_count : this.data.favoriteCount,
                unlocked: !!res.unlocked,
                mainImage,
                imageList,
                currentImageIndex,
                ...this.heroWindow(imageList, currentImageIndex),
                price: Number(res.price || 0),
                isFree: !!res.is_free,
                canDownloadImages: !!res.can_download_images,
                userPhoneVerified: !!res.user_phone_verified,
                userRechargeMember: !!res.user_recharge_member,
                downloadActionText: String(res.download_action_text || this.data.downloadActionText),
                downloadActionHint: String(res.download_action_hint || this.data.downloadActionHint),
                enterpriseWechatVerified: !!res.user_phone_verified,
                timelineShareReady: false,
                accountEnhancementState: 'ready',
                accountEnhancementError: '',
            });
            this.prepareHeroImageHeights(imageList, Number(res.image_width || 0), Number(res.image_height || 0));
            this.updatePrimaryActionState();
            void this.prepareCurrentShareImages();
        }
        catch (error) {
            if (requestID !== this.detailRequestID || token !== String(wx.getStorageSync('token') || '').trim())
                return;
            const statusCode = Number(error?.statusCode || 0);
            const responseCode = Number(error?.responseCode || 0);
            if ([statusCode, responseCode].some(code => code === 403 || code === 404 || code === 410)) {
                this.viewerBlocked = true;
                this.viewerSource = null;
                (0, perf_1.clearPageCache)(buildPublicTemplateDetailCacheKey(this.data.templateId));
            }
            if (statusCode === 401 || statusCode === 428 || responseCode === 401 || responseCode === 428) {
                // Native preview opens the whole gallery, including off-screen account-only images.
                if (this.data.imageList.some(url => !this.data.publicShareImages.includes(url))) {
                    this.viewerBlocked = true;
                    this.viewerSource = null;
                }
                this.setData({ accountEnhancementState: 'idle', accountEnhancementError: '' });
                return;
            }
            const errorType = String(error?.errorType || (error instanceof SyntaxError ? 'invalid_response' : 'unexpected'));
            console.error('模板账号权益同步失败', {
                templateId: Number(this.data.templateId || 0),
                statusCode,
                responseCode,
                errorType,
            });
            this.setData({
                accountEnhancementState: 'retryable',
                accountEnhancementError: '账号权益暂未同步，不影响浏览，可重试。',
            });
        }
    },
    retryTemplateAccountEnhancement() {
        const token = String(wx.getStorageSync('token') || '').trim();
        if (!token) {
            this.setData({ accountEnhancementState: 'idle', accountEnhancementError: '' });
            return Promise.resolve();
        }
        return this.loadTemplateAccountEnhancement(token);
    },
    requestPublicTemplateDetail() {
        return new Promise((resolve, reject) => {
            wx.request({
                url: `${API_BASE_URL}/api/v1/miniprogram/templates/${this.data.templateId}`,
                method: 'GET',
                timeout: 15000,
                header: {},
                data: {},
                success: (response) => {
                    const body = response.data;
                    if (response.statusCode === 200 && body?.code === 0) {
                        resolve(body.data);
                        return;
                    }
                    reject(new Error(body?.msg || '获取模板详情失败'));
                },
                fail: reject,
            });
        });
    },
    async loadTemplateDetail(silent = false) {
        if (this.data.loading && !silent)
            return;
        const requestID = ++this.detailRequestID;
        this.finishInitialCover(false);
        this.cancelShareCoverTimer();
        this.viewerSource = null;
        if (!silent) {
            this.setData({ loading: true });
        }
        this.setData({ contentReady: false, timelineShareReady: false });
        const token = this.data.token;
        const favoriteRequestID = this.favoriteRequestID;
        const explicitLikeRequestID = this.explicitLikeRequestID;
        try {
            const cacheKey = buildPublicTemplateDetailCacheKey(this.data.templateId);
            const cached = (0, perf_1.getPageCache)(cacheKey);
            const pending = !cached && (0, perf_1.getPageCache)(cacheKey + ':pending');
            const prefetched = pending ? await pending : null;
            if (requestID !== this.detailRequestID)
                return;
            const res = cached || prefetched || await this.requestPublicTemplateDetail();
            if (requestID !== this.detailRequestID)
                return;
            if (Number(res?.id) !== this.data.templateId)
                throw new Error('获取模板详情失败');
            if (!cached && !prefetched)
                (0, perf_1.setPageCache)(cacheKey, res, TEMPLATE_DETAIL_CACHE_TTL);
            const imageList = (0, templateBudget_1.templateGallery)(res);
            const publicThumbnail = (0, templateBudget_1.templateImageURL)(res.thumbnail);
            const mainImage = imageList[0] || '';
            const requestedImageRef = String(this.requestedShareImageRef || '').trim();
            const currentSourceUrl = this.getCurrentShareSourceUrl();
            let currentImageIndex = 0;
            if (requestedImageRef) {
                const matchedIndex = imageList.findIndex((imageUrl) => this.buildShareImageRef(imageUrl) === requestedImageRef);
                if (matchedIndex >= 0) {
                    currentImageIndex = matchedIndex;
                }
                else if (imageList.length) {
                    wx.showToast({
                        title: '分享图片已更新，已展示该模板最新图片',
                        icon: 'none',
                    });
                }
                this.requestedShareImageRef = '';
            }
            else if (silent && currentSourceUrl) {
                const retainedIndex = imageList.indexOf(currentSourceUrl);
                currentImageIndex = retainedIndex >= 0 ? retainedIndex : 0;
            }
            let userInfo = this.data.userInfo;
            if (res.creator_info) {
                userInfo = {
                    name: res.creator_info.name || '匿名',
                    avatar: res.creator_info.avatar || '',
                    title: res.creator_info.title || '设计师',
                    userId: Number(res.creator_info.user_id) || Number(res.creator_user_id) || 0,
                    avatarText: res.creator_info.name ? String(res.creator_info.name).slice(0, 1) : '设',
                    certStatusLabel: '',
                };
            }
            const hasOriginalTask = typeof res.has_original_task === 'boolean' ? res.has_original_task : false;
            const isAdminTemplate = res.creator === 'admin';
            const likeCount = this.favoriteRequestID === favoriteRequestID && !this.data.favoriteLoading
                ? Number(res.like_count || 0)
                : this.data.likeCount;
            this.publicTemplate = Number(res.id) === this.data.templateId ? res : null;
            this.viewerBlocked = false;
            this.setData({
                budget: this.publicTemplate?.budget_reference ? (0, templateBudget_1.budgetBadge)(res.budget_reference) : null,
                template: { ...res, like_count: likeCount },
                contentReady: Number(res.id) === this.data.templateId && this.data.templateId > 0,
                publicShareImages: Array.from(new Set([...imageList.map(asset_1.normalizeCosUrl), publicThumbnail].filter(Boolean))),
                unlocked: !!res.unlocked,
                loading: false,
                templateName: res.name || '',
                templateDesc: res.description || '',
                noteContent: res.description || this.data.noteContent,
                mainImage: mainImage || '',
                imageList,
                currentImageIndex,
                ...this.heroWindow(imageList, currentImageIndex),
                likeCount,
                commentCount: Number(res.comment_count || 0),
                shareCount: Number(res.share_count || 0),
                shareCountReady: Number.isInteger(res.share_count) && res.share_count >= 0,
                explicitLikeCount: this.explicitLikeRequestID === explicitLikeRequestID && !this.data.explicitLikeSaving
                    ? (Number.isInteger(res.explicit_like_count) ? res.explicit_like_count : null) : this.data.explicitLikeCount,
                favoriteCount: this.favoriteRequestID === favoriteRequestID && !this.data.favoriteLoading
                    ? (Number.isInteger(res.favorite_count) ? res.favorite_count : null) : this.data.favoriteCount,
                userInfo,
                usageCount: Number(res.download_count || res.usage_count || 0),
                hasOriginalTask,
                hasMakeSamePrompt: res.has_make_same_prompt === true,
                isExhibitionTemplate: !hasOriginalTask || isAdminTemplate,
                postDate: this.formatDateText(res.created_at),
                price: Number(res.price || 0),
                isFree: !!res.is_free,
                canDownloadImages: !!res.can_download_images,
                userPhoneVerified: !!res.user_phone_verified,
                userRechargeMember: !!res.user_recharge_member,
                downloadActionText: String(res.download_action_text || '登录后下载'),
                downloadActionHint: String(res.download_action_hint || '登录后可继续验证并下载当前模板图片'),
                enterpriseWechatVerified: !!res.user_phone_verified,
            });
            this.prepareHeroImageHeights(imageList, Number(res.image_width || 0), Number(res.image_height || 0));
            if (this.data.contentReady)
                this.loadTemplateRecentViews(Number(res.id));
            this.detailLoadedToken = String(token || '').trim();
            void this.loadComments();
            this.deferInitialCover();
            void this.prepareCurrentShareImages();
            if (Number(userInfo.userId) > 0) {
                void this.loadCreatorCertificationStatus(Number(userInfo.userId));
            }
            this.updatePrimaryActionState();
            void this.loadLikedState();
            if (token)
                void this.loadTemplateAccountEnhancement(token);
        }
        catch (error) {
            if (requestID !== this.detailRequestID)
                return;
            this.publicTemplate = null;
            console.error('加载模板详情失败:', error);
            if (!silent) {
                wx.showToast({ title: error.message || '加载失败', icon: 'none' });
            }
            this.setData({
                loading: false,
                contentReady: false,
                timelineShareReady: false,
                publicShareImages: [],
                template: null,
                budget: null,
                templateName: '',
                mainImage: '',
                imageList: [],
                currentImageIndex: 0,
                shareImageUrl: '',
                shareImageSourceUrl: '',
                timelineShareImageUrl: '',
                timelineShareImageSourceUrl: '',
            });
        }
    },
    /**
     * 收藏模板
     */
    async onLike() {
        const token = wx.getStorageSync('token');
        if (!token) {
            wx.showToast({ title: '请先登录', icon: 'none' });
            return;
        }
        const templateId = Number(this.data.templateId);
        if (!templateId || this.data.favoriteLoading || token !== this.data.token)
            return;
        const requestID = ++this.favoriteRequestID;
        const current = () => this.favoriteRequestID === requestID
            && token === wx.getStorageSync('token') && templateId === Number(this.data.templateId);
        const wasLiked = this.data.isLiked;
        const previousCount = this.data.likeCount;
        const previousFavorites = this.data.favoriteCount;
        const updateFavorite = (liked) => {
            const delta = liked === wasLiked ? 0 : (liked ? 1 : -1);
            const likeCount = Math.max(0, previousCount + delta);
            this.setData({ isLiked: liked, likeCount, 'template.like_count': likeCount,
                favoriteCount: previousFavorites === null ? null : Math.max(0, previousFavorites + delta),
            });
        };
        this.setData({ favoriteLoading: true });
        updateFavorite(!wasLiked);
        try {
            const result = await (0, favoriteApi_1.toggleFavorite)('template', templateId, wasLiked);
            if (!current())
                return;
            if (typeof result.favorited !== 'boolean')
                throw new Error('收藏响应无效');
            updateFavorite(result.favorited);
            wx.showToast({ title: result.favorited ? '已收藏' : '已取消收藏', icon: 'none' });
        }
        catch (error) {
            if (!current())
                return;
            updateFavorite(wasLiked);
            // The first write may have succeeded even if its response or legacy sync failed.
            try {
                const status = await (0, favoriteApi_1.fetchFavoriteStatus)('template', templateId);
                if (!current())
                    return;
                if (typeof status.favorited === 'boolean') {
                    updateFavorite(status.favorited);
                    if (status.favorited !== wasLiked)
                        return;
                }
            }
            catch (statusError) {
                if (current())
                    console.warn('确认模板收藏状态失败:', statusError);
            }
            if (current())
                wx.showToast({ title: error?.message || '收藏失败', icon: 'none' });
        }
        finally {
            if (this.favoriteRequestID === requestID)
                this.setData({ favoriteLoading: false });
        }
    },
    onDesignerTap() {
        const userId = Number(this.data.userInfo.userId || 0);
        if (!userId) {
            wx.showToast({
                title: '暂未获取到设计师信息',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: `/pages/designerhome/designerhome?userId=${userId}`,
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    canReuseViewerSource(url) {
        const detail = this.publicTemplate;
        return !this.viewerHidden && !this.viewerBlocked && this.data.contentReady && this.data.isFree &&
            detail?.is_free === true && detail.status === 'published' && detail.publish_scope === 'square' &&
            Number(detail.id) === this.data.templateId && this.data.publicShareImages.includes(url) &&
            this.data.imageList[this.data.currentImageIndex] === url &&
            url.startsWith('https://static.jiadilingguang.com/') && !url.includes('?') && !url.includes('#') &&
            !url.endsWith('_list_thumb.jpg') && !url.endsWith('_detail_preview.jpg') &&
            this.data.token === (wx.getStorageSync('token') || '');
    },
    // Reuse only the original input to the two covers, never their cropped canvas output.
    shareImageSource(url) {
        if (!this.canReuseViewerSource(url)) {
            this.viewerSource = null;
            return { url };
        }
        const previous = this.viewerSource;
        if (previous?.url === url && previous.request === this.detailRequestID && previous.expires > Date.now()) {
            return previous;
        }
        const source = {
            url, path: '', request: this.detailRequestID, expires: Date.now() + VIEWER_SOURCE_TTL,
            onInvalid: () => { source.path = ''; },
            onReady: (path) => {
                if (source !== this.viewerSource || source.request !== this.detailRequestID ||
                    !this.canReuseViewerSource(url) || typeof path !== 'string')
                    return;
                if (!path.startsWith('wxfile://tmp') && !path.startsWith('http://tmp/'))
                    return;
                source.path = path;
                source.expires = Date.now() + VIEWER_SOURCE_TTL;
            },
        };
        this.viewerSource = source;
        return source;
    },
    onPreviewImage(e) {
        const { index = 0, src } = e.currentTarget.dataset;
        const urls = this.data.imageList;
        const current = urls[index];
        if (!current || this.viewerHidden || this.viewerBlocked || (src && src !== current) ||
            (this.data.token && this.data.token !== wx.getStorageSync('token')))
            return;
        const source = this.viewerSource;
        if (!source?.path || source.url !== current || source.request !== this.detailRequestID ||
            source.expires <= Date.now() || !this.canReuseViewerSource(current)) {
            const cover = this.initialCover;
            if (cover?.url === current) {
                // The viewer always opens now. Only background work yields until return.
                clearTimeout(cover.timer);
                cover.previewing = true;
                const resume = () => {
                    if (cover === this.initialCover && timer === cover.timer && !this.viewerHidden)
                        this.finishInitialCover(true);
                };
                const timer = setTimeout(resume, VIEWER_COVER_RESUME_MS);
                cover.timer = timer;
                wx.previewImage({ current, urls, showmenu: false, fail: resume });
            }
            else {
                wx.previewImage({ current, urls, showmenu: false });
            }
            return;
        }
        const localUrls = urls.slice();
        localUrls[index] = source.path;
        wx.previewImage({
            current: source.path, urls: localUrls, showmenu: false,
            fail: () => {
                if (source !== this.viewerSource)
                    return;
                this.viewerSource = null;
                if (!this.canReuseViewerSource(current) || source.request !== this.detailRequestID ||
                    urls.length !== this.data.imageList.length || urls.some((url, i) => url !== this.data.imageList[i]))
                    return;
                wx.previewImage({ current, urls, showmenu: false });
            },
        });
    },
    initLayoutMetrics() {
        try {
            const menuRect = wx.getMenuButtonBoundingClientRect();
            const systemInfo = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
            const safeTop = Number(systemInfo.statusBarHeight || systemInfo.safeArea?.top || 20);
            // Square gallery inside the existing 24rpx side gutters; keep it stable when swiping.
            const heroHeight = Math.round((systemInfo.windowWidth || 375) * 702 / 750);
            this.setData({
                navTop: Math.max(safeTop + 4, Number(menuRect?.top || safeTop + 8) - 2),
                navBarHeight: Math.max(64, Number(menuRect?.height || 32) + 18),
                heroHeight,
                heroDefaultHeight: heroHeight,
            });
        }
        catch (error) {
            this.setData({
                navTop: 26,
                navBarHeight: 68,
                heroHeight: DEFAULT_HERO_HEIGHT_PX,
                heroDefaultHeight: DEFAULT_HERO_HEIGHT_PX,
            });
        }
    },
    prepareHeroImageHeights(urls, firstWidth, firstHeight) {
        const nextUrls = Array.isArray(urls) ? urls.filter((item) => String(item || '').trim()) : [];
        if (!nextUrls.length) {
            this.setData({
                imageHeights: [],
                heroHeight: Number(this.data.heroDefaultHeight || DEFAULT_HERO_HEIGHT_PX),
            });
            return;
        }
        const defaultHeight = Number(this.data.heroDefaultHeight || DEFAULT_HERO_HEIGHT_PX);
        const nextHeights = nextUrls.map(() => defaultHeight);
        void firstWidth;
        void firstHeight;
        this.setData({
            imageHeights: nextHeights,
            heroHeight: defaultHeight,
        });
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
    buildDisplayReferenceImages() {
        return [this.data.mainImage, ...(Array.isArray(this.data.imageList) ? this.data.imageList : [])]
            .map((item) => String(item || '').trim())
            .filter((item, index, array) => item && array.indexOf(item) === index)
            .slice(0, 6);
    },
    async navigateToDisplayGenerate(source) {
        const referenceImages = this.buildDisplayReferenceImages();
        const referenceImage = referenceImages[0] || '';
        const prefillData = {
            reference_image_url: referenceImage,
            reference_image_urls: referenceImages,
            original_image_urls: [],
            ordered_image_urls: referenceImages,
        };
        const query = [
            `source=${encodeURIComponent(source || 'make_same')}`,
        ];
        if (this.data.hasOriginalTask || this.data.hasMakeSamePrompt) {
            query.push(`templateId=${this.data.templateId || 0}`);
            if (!this.data.hasOriginalTask)
                query.push('templateReferenceOnly=1');
        }
        if (referenceImage) {
            query.push(`reference_image_url=${encodeURIComponent(referenceImage)}`);
        }
        wx.navigateTo({
            url: `/pages/aigenerate/aigenerate?${query.join('&')}`,
            success: (navRes) => {
                navRes.eventChannel.emit('prefillGenerateData', prefillData);
            },
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    async startUseTemplateFlow(source) {
        if (this.data.isExhibitionTemplate) {
            try {
                const detail = await this.requestPublicTemplateDetail();
                this.setData({ hasMakeSamePrompt: detail.has_make_same_prompt === true });
                this.updatePrimaryActionState();
            }
            catch (error) {
                console.warn('刷新做同款配置失败', { templateId: this.data.templateId });
            }
        }
        if (!this.data.isExhibitionTemplate || this.data.hasMakeSamePrompt) {
            const ready = await this.ensureTemplateUsable();
            if (!ready) {
                return;
            }
        }
        await this.recordTemplateUse();
        await this.navigateToDisplayGenerate(source || 'make_same');
        return;
        /*
        wx.navigateTo({
          url: `/pages/aigenerate/aigenerate?templateId=${this.data.templateId}&source=${source}${referenceImage ? `&reference_image_url=${encodeURIComponent(referenceImage)}` : ''}`,
          success: (navRes) => {
            navRes.eventChannel.emit('prefillGenerateData', prefillData);
          },
          fail: () => {
            wx.showToast({
              title: '页面跳转失败',
              icon: 'none',
            });
          },
        });
        */
    },
    stopUnlock() {
        if (this.unlockOperation?.loading)
            wx.hideLoading();
        this.unlockOperation = null;
    },
    async ensureTemplateUsable() {
        const { templateId, price, isFree, unlocked } = this.data;
        if (isFree)
            return true;
        const token = wx.getStorageSync('token');
        if (!token || token !== this.data.token) {
            wx.showToast({ title: '请先登录后解锁模板', icon: 'none' });
            return false;
        }
        if (unlocked)
            return true;
        if (this.unlockOperation)
            return false;
        if (!Number.isSafeInteger(price) || price < 0) {
            wx.showToast({ title: '模板价格异常，请刷新', icon: 'none' });
            return false;
        }
        const operation = { loading: false };
        this.unlockOperation = operation;
        const current = () => this.unlockOperation === operation
            && token === wx.getStorageSync('token') && token === this.data.token
            && templateId === this.data.templateId;
        try {
            const confirmed = await new Promise((resolve) => {
                wx.showModal({
                    title: '解锁模板',
                    content: `该模板需要 ${price} 灵石，确认解锁后立即使用吗？`,
                    confirmText: '确认解锁',
                    success: (res) => resolve(!!res.confirm),
                    fail: () => resolve(false),
                });
            });
            if (!confirmed || !current())
                return false;
            if (price !== this.data.price || this.data.isFree || this.data.unlocked) {
                wx.showToast({ title: '模板信息已更新，请重新确认', icon: 'none' });
                return false;
            }
            operation.loading = true;
            wx.showLoading({ title: '解锁中...' });
            const apiPath = `/api/v1/miniprogram/templates/${templateId}/unlock`;
            const requestBody = { expected_price: price };
            const params = (0, parameter_1.generateRequestParams)(token, requestBody, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
            const result = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'POST',
                    timeout: 15000,
                    header: { ...(0, parameter_1.paramsToHeaders)(params), 'Content-Type': 'application/json' },
                    data: requestBody,
                    success: resolve,
                    fail: reject,
                });
            });
            if (!current())
                return false;
            wx.hideLoading();
            operation.loading = false;
            const body = result.data;
            if (result.statusCode === 409 && body?.data?.reason === 'price_changed') {
                (0, perf_1.clearPageCache)(buildPublicTemplateDetailCacheKey(templateId));
                await this.loadTemplateDetail(true);
                if (current())
                    wx.showToast({ title: '价格已变更，请重新确认', icon: 'none' });
                return false;
            }
            if (result.statusCode !== 200 || body?.code !== 0 || body?.data?.unlocked !== true) {
                throw new Error(body?.msg || '解锁失败');
            }
            this.setData({ unlocked: true });
            this.updatePrimaryActionState();
            wx.showToast({ title: '解锁成功', icon: 'success' });
            return true;
        }
        catch (error) {
            if (current()) {
                if (operation.loading)
                    wx.hideLoading();
                operation.loading = false;
                wx.showToast({ title: error?.message || '解锁失败，请重试', icon: 'none' });
            }
            return false;
        }
        finally {
            if (this.unlockOperation === operation)
                this.stopUnlock();
        }
    },
    async recordTemplateUse() {
        if (!this.data.templateId) {
            return;
        }
        try {
            await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/templates/${this.data.templateId}/use`,
                    method: 'POST',
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const responseData = res.data;
                            if (responseData.code === 0) {
                                resolve(responseData.data || {});
                                return;
                            }
                            reject(new Error(responseData.msg || '更新使用次数失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${res.statusCode}`));
                    },
                    fail: reject,
                });
            });
            this.setData({
                usageCount: Number(this.data.usageCount || 0) + 1,
            });
        }
        catch (error) {
            console.error('更新使用次数失败:', error);
        }
    },
    // Give a cold hero priority over the optional canvas read. A missing bindload
    // must not keep the share promise pending, even if the viewer never hides us.
    deferInitialCover() {
        const url = this.getCurrentShareSourceUrl();
        if (this.data.heroNeighborsReady || typeof wx.createOffscreenCanvas !== 'function' || !this.canReuseViewerSource(url))
            return;
        let resolve;
        const ready = new Promise(resume => { resolve = resume; });
        this.initialCover = {
            url, request: this.detailRequestID, ready, resolve, previewing: false, heroLoaded: false,
            timer: setTimeout(() => this.finishInitialCover(true), HERO_HEAD_START_MS),
        };
    },
    finishInitialCover(start) {
        const cover = this.initialCover;
        if (!cover)
            return;
        this.initialCover = null;
        clearTimeout(cover.timer);
        const current = start && cover.request === this.detailRequestID && this.canReuseViewerSource(cover.url);
        if (current && cover.heroLoaded)
            this.enableHeroNeighbors();
        cover.resolve(current);
    },
    cancelShareCoverTimer() {
        if (this.shareCoverTimer !== null)
            clearTimeout(this.shareCoverTimer);
        this.shareCoverTimer = null;
    },
    heroWindow(images, index) {
        const ready = this.data.heroNeighborsReady && !!images[index] && images[index] === this.getCurrentShareSourceUrl();
        return {
            heroNeighborsReady: ready,
            heroPreviousIndex: -1,
            heroNextIndex: ready && images.length > 1 ? (index + 1) % images.length : -1,
        };
    },
    onHeroImageLoad(e) {
        const { index, src } = e.currentTarget.dataset;
        if (this.data.heroNeighborsReady || Number(index) !== this.data.currentImageIndex ||
            src !== this.data.imageList[this.data.currentImageIndex])
            return;
        const cover = this.initialCover;
        if (cover?.url === src) {
            cover.heroLoaded = true;
            if (!cover.previewing && !this.viewerHidden)
                this.finishInitialCover(true);
            return;
        }
        this.enableHeroNeighbors();
    },
    enableHeroNeighbors() {
        const count = this.data.imageList.length;
        this.setData({
            heroNeighborsReady: true,
            heroNextIndex: count > 1 ? (this.data.currentImageIndex + 1) % count : -1,
        });
    },
    onSwiperChange(e) {
        const current = Number(e.detail?.current);
        const count = this.data.imageList.length;
        const previous = this.data.currentImageIndex;
        if (!Number.isInteger(current) || current < 0 || current >= count || current === previous)
            return;
        const step = current === (previous - 1 + count) % count ? -1 : 1;
        this.setData({
            currentImageIndex: current,
            heroPreviousIndex: previous,
            heroNextIndex: (current + step + count) % count,
        });
        this.finishInitialCover(false);
        // During a burst, start at most one early read. Only the final slide needs covers.
        const firstSwipe = this.shareCoverTimer === null;
        this.cancelShareCoverTimer();
        if (firstSwipe) {
            const source = this.shareImageSource(this.data.imageList[current]);
            if (this.viewerSource)
                (0, shareImage_1.prefetchTemplateShareSource)(source);
        }
        this.shareCoverTimer = setTimeout(() => {
            this.shareCoverTimer = null;
            if (!this.viewerHidden && !this.viewerBlocked)
                void this.prepareCurrentShareImages();
        }, SWIPE_COVER_SETTLE_MS);
    },
    selectedPublicSource() {
        const detail = this.publicTemplate;
        if (!detail || Number(detail.id) !== this.data.templateId)
            return null;
        const index = (0, templateBudget_1.templateGallery)(detail).indexOf((0, templateBudget_1.templateImageURL)(this.getCurrentShareSourceUrl()));
        return index >= 0 ? (0, templateBudget_1.templateSource)(detail, index) : null;
    },
    onBudgetTap() {
        if (!this.data.budget)
            return;
        const source = this.selectedPublicSource();
        if (!source)
            wx.showToast({ title: '此视角未公开，展示公开封面', icon: 'none' });
        (0, templateBudget_1.openTemplateReference)(this.data.templateId, source?.imageIndex || 0);
    },
    onTemplateConsult() {
        const source = this.selectedPublicSource();
        if (source) {
            (0, templateBudget_1.consultTemplate)(source, (0, templateBudget_1.isTemplateBudgetContext)(source) ? (0, templateBudget_1.savedTemplateEstimate)(source) : undefined);
            return;
        }
        const detail = this.publicTemplate;
        const cover = detail && Number(detail.id) === this.data.templateId && (0, templateBudget_1.templateSource)(detail, 0);
        if (!cover) {
            wx.showToast({ title: '暂无可咨询的公开图片', icon: 'none' });
            return;
        }
        wx.showModal({
            title: '使用公开封面咨询？', content: '当前图片仅对你可见，可改用该模板的公开封面。',
            confirmText: '用封面', success: result => {
                if (result.confirm && detail === this.publicTemplate && cover.templateId === this.data.templateId)
                    (0, templateBudget_1.consultTemplate)(cover);
            },
        });
    },
    getCurrentShareSourceUrl() {
        const imageList = Array.isArray(this.data.imageList) ? this.data.imageList : [];
        const safeIndex = Math.max(0, Number(this.data.currentImageIndex || 0));
        return String(imageList[safeIndex] || this.data.mainImage || imageList[0] || '').trim();
    },
    getPublicShareSourceUrl() {
        // The account endpoint may replace the gallery with paid original images.
        const currentImage = (0, asset_1.normalizeCosUrl)(this.getCurrentShareSourceUrl());
        const publicImages = this.data.publicShareImages;
        return publicImages.includes(currentImage) ? currentImage : publicImages[0] || '';
    },
    buildShareImageRef(sourceUrl) {
        const normalizedUrl = (0, asset_1.normalizeCosUrl)(String(sourceUrl || '').trim());
        let hash = 2166136261;
        for (let index = 0; index < normalizedUrl.length; index += 1) {
            hash = Math.imul(hash ^ normalizedUrl.charCodeAt(index), 16777619);
        }
        return normalizedUrl ? (hash >>> 0).toString(36) : '';
    },
    buildTemplateShareQuery(sourceUrl) {
        const templateId = Number(this.data.templateId || 0);
        const imageRef = this.buildShareImageRef(sourceUrl);
        return `id=${templateId}${imageRef ? `&image_ref=${encodeURIComponent(imageRef)}` : ''}`;
    },
    getPreparedShareImageUrl(sourceUrl) {
        if (sourceUrl && this.data.shareImageSourceUrl === sourceUrl && this.data.shareImageUrl) {
            return this.data.shareImageUrl;
        }
        return sourceUrl || (0, shareImage_1.contentShareFallbackImage)();
    },
    getPreparedTimelineShareImageUrl(sourceUrl) {
        return this.data.timelineShareImageSourceUrl === sourceUrl && this.data.timelineShareImageUrl
            ? this.data.timelineShareImageUrl
            : sourceUrl;
    },
    async preparePublicShareImage(sourceUrl, timeline = false, source) {
        const prepare = timeline ? shareImage_1.prepareTimelineShareImage : shareImage_1.prepareShareCardImage;
        try {
            return await prepare(sourceUrl, timeline ? 'contain-soft' : 'cover', source);
        }
        catch (error) {
            console.warn('[template] 分享封面生成失败', error instanceof Error ? error.name : typeof error);
            return '';
        }
    },
    async prepareCurrentShareImages() {
        if (!this.data.contentReady)
            return;
        const shareSourceUrl = this.getPublicShareSourceUrl();
        const timelineShareReady = Boolean(shareSourceUrl);
        if (this.data.timelineShareReady !== timelineShareReady)
            this.setData({ timelineShareReady });
        if (!shareSourceUrl)
            return;
        const cover = this.initialCover;
        if (cover && cover.url !== shareSourceUrl)
            this.finishInitialCover(false);
        else if (cover && (!await cover.ready || cover.request !== this.detailRequestID || !this.canReuseViewerSource(shareSourceUrl)))
            return;
        const source = this.shareImageSource(shareSourceUrl);
        await Promise.all([
            this.prepareCurrentShareImage(shareSourceUrl, source),
            this.prepareCurrentTimelineShareImage(shareSourceUrl, source),
        ]);
    },
    async prepareCurrentShareImage(shareSourceUrl, source) {
        this.setData({ shareImageUrl: '', shareImageSourceUrl: shareSourceUrl });
        const shareImageUrl = await this.preparePublicShareImage(shareSourceUrl, false, source);
        if (shareImageUrl && this.data.contentReady && this.getPublicShareSourceUrl() === shareSourceUrl) {
            this.setData({ shareImageUrl, shareImageSourceUrl: shareSourceUrl });
        }
    },
    async prepareCurrentTimelineShareImage(shareSourceUrl, source) {
        this.setData({ timelineShareImageUrl: '', timelineShareImageSourceUrl: shareSourceUrl });
        const timelineShareImageUrl = await this.preparePublicShareImage(shareSourceUrl, true, source);
        if (timelineShareImageUrl && this.data.contentReady && this.getPublicShareSourceUrl() === shareSourceUrl) {
            this.setData({ timelineShareImageUrl, timelineShareImageSourceUrl: shareSourceUrl });
        }
    },
    formatDateText(value, fallback = '刚刚发布') {
        if (!value) {
            return fallback;
        }
        const date = new Date(value);
        if (Number.isNaN(date.getTime())) {
            return String(value);
        }
        const month = String(date.getMonth() + 1).padStart(2, '0');
        const day = String(date.getDate()).padStart(2, '0');
        return `${month}-${day}`;
    },
    normalizeCommentItem(item) {
        const userName = String(item?.author_name || item?.userName || '用户').trim() || '用户';
        const createdAt = String(item?.created_at || '');
        return {
            id: String(item?.id || Date.now()),
            userName,
            userAvatar: String(item?.author_avatar || item?.userAvatar || '').trim(),
            userAvatarText: userName.slice(0, 1) || '用',
            content: String(item?.content || '').trim(),
            // The create response may return Go's zero time until the database row is read back.
            createdAt: createdAt.startsWith('0001-01-01') ? '刚刚' : this.formatDateText(createdAt, '刚刚'),
        };
    },
    async loadComments() {
        if (!this.data.templateId || this.data.commentsLoading || this.data.commentSubmitting) {
            return;
        }
        this.setData({ commentsLoading: true, commentsLoadFailed: false, commentsAccessStatus: '' });
        try {
            const apiPath = `/api/v1/miniprogram/templates/${this.data.templateId}/comments?page=1&page_size=20`;
            const token = String(wx.getStorageSync('token') || '').trim();
            const header = token
                ? (0, parameter_1.paramsToHeaders)((0, parameter_1.generateRequestParams)(token, {}, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || ''))
                : {};
            const response = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header,
                    success: resolve,
                    fail: reject,
                });
            });
            const body = response.data;
            if (response.statusCode === 401 || response.statusCode === 428) {
                this.setData({
                    localComments: [],
                    commentsAccessStatus: response.statusCode === 401 ? 'login' : 'profile',
                });
                return;
            }
            if (response.statusCode !== 200 || body?.code !== 0) {
                throw new Error(body?.msg || `获取评论失败: ${response.statusCode}`);
            }
            const result = body.data || {};
            const list = Array.isArray(result.list) ? result.list.map((item) => this.normalizeCommentItem(item)) : [];
            this.setData({
                localComments: list,
                commentCount: Math.max(Number(result.total || 0), list.length),
            });
        }
        catch (error) {
            console.error('加载评论失败:', error);
            this.setData({ commentsLoadFailed: true });
        }
        finally {
            this.setData({ commentsLoading: false });
        }
    },
    async handleShareSuccess() {
        if (!this.data.templateId) {
            return;
        }
        try {
            const response = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/templates/${this.data.templateId}/share`,
                    method: 'POST',
                    header: {
                        'Content-Type': 'application/json',
                    },
                    data: {
                        channel: 'miniprogram_share',
                    },
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '记录分享失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${res.statusCode}`));
                    },
                    fail: reject,
                });
            });
            this.setData({
                shareCount: Number.isInteger(response.share_count) ? response.share_count : this.data.shareCount,
                shareCountReady: Number.isInteger(response.share_count) || this.data.shareCountReady,
            });
        }
        catch (error) {
            console.error('记录分享失败:', error);
        }
    },
    updatePrimaryActionState() {
        if (this.data.isExhibitionTemplate) {
            this.setData({
                statusBadgeText: '仅展示',
                primaryActionText: this.data.hasMakeSamePrompt && !this.data.isFree && !this.data.unlocked ? '解锁后做同款' : '做同款',
                primaryActionHint: '基于当前展示图与说明，继续生成相似风格方案',
            });
            return;
        }
        if (this.data.isFree || this.data.unlocked) {
            this.setData({
                statusBadgeText: this.data.isFree ? '免费模板' : '已解锁',
                primaryActionText: '做同款',
                primaryActionHint: '自动带入模板信息，直接开始生成你的同款效果图',
            });
            return;
        }
        this.setData({
            statusBadgeText: `${this.data.price || 0} 灵石`,
            primaryActionText: '解锁后做同款',
            primaryActionHint: '解锁后即可按当前效果图直接生成同款',
        });
    },
    async loadLikedState() {
        const token = this.data.token;
        const templateId = Number(this.data.templateId);
        if (!token || !templateId) {
            this.setData({ isLiked: false });
            return;
        }
        if (this.data.favoriteLoading)
            return;
        const requestID = this.favoriteRequestID;
        try {
            const result = await (0, favoriteApi_1.fetchFavoriteStatus)('template', templateId);
            if (requestID === this.favoriteRequestID && token === wx.getStorageSync('token')
                && templateId === Number(this.data.templateId)) {
                this.setData({ isLiked: result.favorited === true });
            }
        }
        catch (error) {
            console.error('获取收藏状态失败:', error);
        }
    },
});
