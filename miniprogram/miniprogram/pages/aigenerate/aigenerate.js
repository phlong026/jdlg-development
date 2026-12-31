"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/aigenerate/aigenerate.ts
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const asset_1 = require("../../utils/asset");
const aiError_1 = require("../../utils/aiError");
const promptReview_1 = require("../../utils/promptReview");
const aiImageDimensions_1 = require("../../utils/aiImageDimensions");
// API基础地址
const API_BASE_URL = 'https://api.jiadilingguang.com';
const DEFAULT_SERVICE_TYPE = 'normal';
const DEFAULT_SERVICE = 'normal_style_change';
const DEFAULT_SERVICE_LABEL = '效果图';
const DEFAULT_DRAW_SINGLE_COST = 0;
const DEFAULT_DRAW_MULTI_COST = 0;
const DEFAULT_VIDEO_COST = 30;
const DEFAULT_SELECTED_GENERATE_COUNT = 1;
const MAX_REFERENCE_IMAGE_COUNT = 6;
const FIXED_ORIGINAL_IMAGE_COUNT = 2;
const MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT = 4;
const GENERATE_DRAFT_STORAGE_KEY = 'jdlg_ai_generate_local_draft_v1';
const FOLLOW_SOURCE_CANVAS = 'source';
const DEFAULT_TEXT_CANVAS = '16:9';
function getTaskStatusPollDelay(attempt) {
    if (attempt < 2) {
        return 3000;
    }
    if (attempt < 6) {
        return 4000;
    }
    return 5000;
}
const EXTERIOR_STYLE_OPTIONS = [
    { name: '新闽派', subtitle: '地域外立面', accent: '#c88d67' },
    { name: '新中式', subtitle: '东方雅致', accent: '#b77c54' },
    { name: '现代简约', subtitle: '利落克制', accent: '#8d7b70' },
    { name: '海派', subtitle: '都市融合', accent: '#b56f5a' },
    { name: '欧式', subtitle: '经典庄重', accent: '#9e8360' },
    { name: '地域特色', subtitle: '本土表达', accent: '#a77a54' },
];
const INTERIOR_STYLE_OPTIONS = [
    { name: '新中式', subtitle: '东方意境', accent: '#b67b53' },
    { name: '现代简约', subtitle: '纯净留白', accent: '#8c7c72' },
    { name: '轻奢', subtitle: '精致质感', accent: '#b59273' },
    { name: '奶油', subtitle: '柔和温润', accent: '#d0ad89' },
    { name: '工业', subtitle: '个性结构', accent: '#7d756e' },
    { name: '侘寂', subtitle: '安静自然', accent: '#95856f' },
    { name: '原木', subtitle: '温暖天然', accent: '#aa845c' },
    { name: '中古', subtitle: '复古格调', accent: '#8f6c55' },
    { name: '日式', subtitle: '简净松弛', accent: '#b79a78' },
    { name: '欧式', subtitle: '典雅层次', accent: '#a38764' },
    { name: '意式', subtitle: '现代艺术', accent: '#8d6b58' },
    { name: '法式', subtitle: '浪漫优雅', accent: '#be8a74' },
    { name: '自然', subtitle: '松弛通透', accent: '#90a07e' },
];
function sanitizeIncomingPrompt(rawPrompt) {
    const text = String(rawPrompt || '').trim();
    if (!text) {
        return '';
    }
    return text
        .replace(/请帮我生成图片，如果用户上传了参考图，同时你自己的库里面也有用户上传的类似地标，或建筑，或什么别的东西的图，以用户上传的为主/g, '')
        .replace(/，?生成方向：[^，。；;]+/g, '')
        .replace(/，?画面风格：[^，。；;]+/g, '')
        .replace(/，?画面清晰度：[^，。；;]+/g, '')
        .replace(/，?画布大小：[^，。；;]+/g, '')
        .replace(/[，。；;\s]+$/g, '')
        .replace(/^[，。；;\s]+/g, '')
        .replace(/[，。；;]{2,}/g, '，')
        .trim();
}
function normalizeImageUrls(values, maxCount = MAX_REFERENCE_IMAGE_COUNT) {
    return values
        .map((item) => (typeof item === 'string' ? item.trim() : ''))
        .filter((item, index, array) => {
        if (!item) {
            return false;
        }
        if (!item.startsWith('http://') && !item.startsWith('https://')) {
            return false;
        }
        return array.indexOf(item) === index;
    })
        .slice(0, maxCount);
}
function normalizeReferenceImageUrls(values, maxCount = MAX_REFERENCE_IMAGE_COUNT) {
    return normalizeImageUrls(values, maxCount);
}
function normalizeOriginalImageUrls(values) {
    return normalizeImageUrls(values, FIXED_ORIGINAL_IMAGE_COUNT);
}
function buildOriginalImageSlots(values) {
    const slots = new Array(FIXED_ORIGINAL_IMAGE_COUNT).fill('');
    values.slice(0, FIXED_ORIGINAL_IMAGE_COUNT).forEach((value, index) => {
        const url = normalizeOriginalImageUrls([value])[0];
        if (url && !slots.includes(url)) {
            slots[index] = url;
        }
    });
    return slots;
}
function resolveMainImageUrl(useFixedSlots, originals, uploads, referenceOnly) {
    return useFixedSlots ? (originals[0] || '') : (uploads.find(url => !referenceOnly.includes(url)) || '');
}
function buildOrderedImageUrls(originalImages, referenceImages) {
    return normalizeImageUrls([
        ...normalizeOriginalImageUrls(originalImages),
        ...normalizeReferenceImageUrls(referenceImages, MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT),
    ], MAX_REFERENCE_IMAGE_COUNT);
}
function extractImageSlotsPrefill(source = {}) {
    const originalImages = buildOriginalImageSlots(Array.isArray(source.original_image_urls) ? source.original_image_urls : []);
    const orderedImages = normalizeImageUrls([
        ...(Array.isArray(source.ordered_image_urls) ? source.ordered_image_urls : []),
        ...(Array.isArray(source.image_urls) ? source.image_urls : []),
        ...(Array.isArray(source.reference_image_urls) ? source.reference_image_urls : []),
        source.reference_image_url,
    ]);
    const fallbackReferenceImages = orderedImages.filter((item) => originalImages.indexOf(item) === -1);
    const referenceImages = normalizeReferenceImageUrls(Array.isArray(source.reference_image_urls) && source.reference_image_urls.length > 0
        ? source.reference_image_urls
        : fallbackReferenceImages, MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT);
    return {
        originalImages,
        referenceImages,
        orderedImages: buildOrderedImageUrls(originalImages, referenceImages).length > 0
            ? buildOrderedImageUrls(originalImages, referenceImages)
            : orderedImages,
    };
}
function parseIncomingReferenceImageUrls(options) {
    const values = [];
    if (options.reference_image_urls) {
        try {
            const parsed = JSON.parse(decodeURIComponent(options.reference_image_urls));
            if (Array.isArray(parsed)) {
                values.push(...parsed);
            }
        }
        catch (error) {
            console.warn('解析 reference_image_urls 失败:', error);
        }
    }
    if (options.reference_image_url) {
        try {
            values.push(decodeURIComponent(options.reference_image_url));
        }
        catch (error) {
            console.warn('解析 reference_image_url 失败:', error);
        }
    }
    return normalizeReferenceImageUrls(values);
}
function mergeReferenceImageUrls(...groups) {
    const merged = [];
    groups.forEach((group) => {
        if (Array.isArray(group)) {
            merged.push(...group);
        }
    });
    return normalizeReferenceImageUrls(merged);
}
function isReferencePrioritySource(source) {
    return source === 'customer_style_reference';
}
function pickPreferredPrompt(currentPrompt, incomingPrompt) {
    const current = sanitizeIncomingPrompt(currentPrompt);
    const incoming = sanitizeIncomingPrompt(incomingPrompt);
    if (!incoming) {
        return current;
    }
    if (!current) {
        return incoming;
    }
    return incoming.length >= current.length ? incoming : current;
}
function moveImageItem(list, fromIndex, toIndex) {
    const nextList = [...list];
    if (fromIndex === toIndex || fromIndex < 0 || toIndex < 0 || fromIndex >= nextList.length || toIndex >= nextList.length) {
        return nextList;
    }
    const [target] = nextList.splice(fromIndex, 1);
    nextList.splice(toIndex, 0, target);
    return nextList;
}
function drawIntentKey(account, scene, payload) {
    if (!account)
        throw new Error('请重新登录后再提交');
    const { sm3 } = require('../../utils/miniprogram-sm-crypto/index.js');
    return `draw_intent:${account}:${sm3(JSON.stringify({ scene, payload }))}`;
}
function drawIntent(key, total, lowBalance, checkExisting) {
    const saved = wx.getStorageSync(key);
    if (saved) {
        if (typeof saved.idempotency_key !== 'string' || !saved.idempotency_key ||
            !Number.isSafeInteger(saved.expected_price) || saved.expected_price < 0) {
            throw new Error('请先在任务记录核对上次提交');
        }
        // Keep the key even after an explicit rejection. A delayed submit from
        // another page must conflict with this decision rather than charge twice.
        if (!lowBalance && saved.price_rejected === true) {
            wx.setStorageSync(key, { idempotency_key: saved.idempotency_key, expected_price: total });
            return { key, idempotency_key: saved.idempotency_key, expected_price: total, replay_only: false };
        }
        return { key, idempotency_key: saved.idempotency_key, expected_price: saved.expected_price,
            replay_only: checkExisting || lowBalance || saved.expected_price !== total };
    }
    if (lowBalance)
        return null;
    const idempotency_key = require('../../utils/agent-api').newClientRequestID();
    wx.setStorageSync(key, { idempotency_key, expected_price: total });
    if (wx.getStorageSync(key)?.idempotency_key !== idempotency_key)
        throw new Error('请检查本机存储后重试');
    return { key, idempotency_key, expected_price: total, replay_only: false };
}
function forgetDrawIntent(intent) {
    if (wx.getStorageSync(intent.key)?.idempotency_key === intent.idempotency_key) {
        wx.removeStorageSync(intent.key);
    }
}
Page({
    data: {
        selectedType: DEFAULT_SERVICE_TYPE,
        selectedService: DEFAULT_SERVICE,
        styleOptions: EXTERIOR_STYLE_OPTIONS,
        selectedStyle: '',
        qualityOptions: [
            { label: '2K', value: 'hd', desc: '适合展示' },
            { label: '4K', value: 'uhd', desc: '适合打印' }
        ],
        selectedQuality: 'uhd',
        canvasOptions: [
            { size: '16:9', value: '16:9', desc: '横屏' },
            { size: '1:1', value: '1:1', desc: '方图' },
            { size: '9:16', value: '9:16', desc: '竖屏' },
        ],
        selectedCanvas: FOLLOW_SOURCE_CANVAS,
        mainImageUrl: '',
        uploadedImages: [],
        referenceOnlyImages: [],
        originalImages: buildOriginalImageSlots([]),
        referenceImages: [],
        useFixedSlots: false,
        originalSlotIndices: [0, 1],
        originalSlotLabels: ['原1', '原2'],
        referenceSlotIndices: [0, 1, 2, 3],
        referenceSlotLabels: ['参1', '参2', '参3', '参4'],
        uploadingRefs: false,
        draggingImageIndex: -1,
        dragOverImageIndex: -1,
        promptText: '',
        promptDirty: false,
        optimizingPrompt: false,
        templateId: 0,
        navSafeTop: 0,
        navBarHeight: 96,
        navContentHeight: 44,
        navSideWidth: 88,
        entrySource: '',
        showSceneTabs: false,
        selectedSceneTab: 'exterior',
        generating: false,
        drawSingleCost: DEFAULT_DRAW_SINGLE_COST,
        drawMultiCost: DEFAULT_DRAW_MULTI_COST,
        videoCost: DEFAULT_VIDEO_COST,
        currentUnitCost: DEFAULT_DRAW_SINGLE_COST,
        pricingLoaded: false,
        selectedGenerateCount: DEFAULT_SELECTED_GENERATE_COUNT,
        generateCountOptions: [1, 2, 3],
        currentCost: DEFAULT_DRAW_SINGLE_COST * DEFAULT_SELECTED_GENERATE_COUNT,
        hasShownGenerateTip: false,
        showResultModal: false,
        resultImageUrl: '',
        resultTaskNo: '',
        showProgressModal: false,
        progressPercent: 0,
        uploadCardImage: (0, asset_1.resolveAssetPath)('/assets/aigenerate/拍照上传.png'),
        styleCardImage: (0, asset_1.resolveAssetPath)('/assets/aigenerate/选个风格.png'),
    },
    drawAttempt: null,
    drawHidden: false,
    pollingTimer: null,
    consultationAccount: null,
    cancelConsultationPrefill: null,
    pollingAttempt: 0,
    progressTimer: null,
    lastPreviewTapAt: 0,
    lastPreviewTapIndex: -1,
    lastPreviewTapScope: 'uploaded',
    imageDragActive: false,
    localUploads: null,
    imageDragStartIndex: -1,
    imageGridRect: null,
    imageItemRect: null,
    // EventChannel、生成历史草稿和生成详情重开都沿用原咨询账号。
    // 同账号续签可继续，资料缺少令牌时也要核对草稿所属用户。
    bindConsultationAccount(ownerKey) {
        const { captureConsultationAccount } = require('../../utils/consultation-navigation');
        const account = captureConsultationAccount();
        this.consultationAccount = {
            current: () => account.current() && ownerKey === this.getGenerateDraftStorageKey(),
            leave: account.leave,
        };
        return this.consultationAccount;
    },
    async onLoad(options) {
        this.drawHidden = false;
        this.cancelConsultationPrefill?.();
        this.consultationAccount = null;
        this.initNavLayout();
        this.loadAIPricing();
        const source = options.from_consultation === '1' ? 'customer_style_reference' : String(options.source || '');
        const useFixedSlots = source === 'make_same';
        const referencePriorityMode = isReferencePrioritySource(source);
        const showSceneTabs = source === 'rural_villa'
            ? true
            : source === 'index' || source === 'urban_renewal'
                ? false
                : options.showSceneTabs === '1';
        const selectedSceneTab = options.tab === 'interior' ? 'interior' : 'exterior';
        this.setData({
            entrySource: source,
            showSceneTabs,
            selectedSceneTab,
            useFixedSlots,
            originalImages: buildOriginalImageSlots([]),
            referenceImages: [],
            uploadedImages: [],
            referenceOnlyImages: [],
            mainImageUrl: '',
        }, () => this.syncStyleOptions());
        const eventChannel = this.getOpenerEventChannel?.();
        if (options.from_consultation === '1') {
            const { requestConsultationData } = require('../../utils/consultation-navigation');
            const account = this.bindConsultationAccount(this.getGenerateDraftStorageKey());
            this.cancelConsultationPrefill = requestConsultationData(eventChannel, 'requestConsultationPrefill', 'prefillGenerateData', (prefill) => {
                if (prefill && account.current())
                    this.applyPrefillData(prefill);
                else
                    account.leave();
            });
            return;
        }
        const token = String(wx.getStorageSync('token') || '');
        const templateId = Number(options.templateId || 0);
        const usesTemplate = Number.isSafeInteger(templateId) && templateId > 0;
        const requestsPrivateState = options.draft === '1' || Number(options.taskId || 0) > 0 || usesTemplate;
        if (requestsPrivateState && !token)
            this.ensureAIAccount('登录后可恢复你的 AI 草稿或任务');
        if (token && options.draft === '1' && this.restoreGenerateDraft()) {
            return;
        }
        if (referencePriorityMode)
            this.bindConsultationAccount(this.getGenerateDraftStorageKey());
        eventChannel?.on?.('prefillGenerateData', (prefill) => {
            this.applyPrefillData(prefill);
        });
        if (options.prompt && !this.data.promptDirty) {
            this.setData({
                promptText: pickPreferredPrompt(this.data.promptText, decodeURIComponent(options.prompt))
            }, () => this.saveGenerateDraft());
        }
        const incomingReferenceImages = parseIncomingReferenceImageUrls(options);
        if (incomingReferenceImages.length > 0) {
            this.applyPrefillData({
                reference_image_url: incomingReferenceImages[0] || '',
                reference_image_urls: incomingReferenceImages,
                style_reference_mode: referencePriorityMode,
                style_reference_priority: referencePriorityMode ? 'high' : '',
            });
        }
        if (usesTemplate) {
            this.setData({ templateId });
            if (token && options.templateReferenceOnly !== '1')
                await this.loadTemplateOriginalTask(templateId);
        }
        if (token && options.taskId) {
            const taskId = parseInt(options.taskId);
            if (taskId > 0) {
                await this.loadTaskInfo(taskId);
            }
        }
    },
    onShow() {
        if (this.drawHidden) {
            this.drawHidden = false;
            this.resumeDraw();
        }
        if (this.consultationAccount && !this.consultationAccount.current()) {
            this.setData({ promptText: '', originalImages: [], referenceImages: [], uploadedImages: [], referenceOnlyImages: [], mainImageUrl: '' });
            this.consultationAccount.leave();
        }
    },
    onHide() { this.suspendDraw(); },
    onUnload() {
        this.suspendDraw();
        this.drawAttempt = null;
        this.cancelConsultationPrefill?.();
    },
    suspendDraw() {
        this.drawHidden = true;
        const attempt = this.drawAttempt;
        if (!attempt)
            return;
        if (attempt.loading)
            wx.hideLoading();
        attempt.loading = false;
        attempt.interrupted = true;
        // 余额和尺寸检查尚未完成时不再提交。已发送的请求仅等回执，不重复创建。
        if (!attempt.sent)
            this.drawAttempt = null;
    },
    resumeDraw() {
        const attempt = this.drawAttempt;
        if (attempt && attempt.token === wx.getStorageSync('token')) {
            if (!attempt.notice)
                return;
            wx.showToast({ title: attempt.notice, icon: 'none' });
        }
        this.drawAttempt = null;
        if (this.data.generating)
            this.setData({ generating: false });
    },
    buildGenerateDraftData() {
        return {
            updated_at: new Date().toISOString(),
            source: String(this.data.entrySource || ''),
            showSceneTabs: !!this.data.showSceneTabs,
            selectedSceneTab: this.data.selectedSceneTab === 'interior' ? 'interior' : 'exterior',
            selectedType: String(this.data.selectedType || DEFAULT_SERVICE_TYPE),
            selectedService: String(this.data.selectedService || DEFAULT_SERVICE),
            selectedStyle: String(this.data.selectedStyle || ''),
            selectedQuality: String(this.data.selectedQuality || 'uhd'),
            selectedCanvas: this.data.selectedCanvas,
            selectedGenerateCount: this.getCurrentGenerateCount(),
            promptText: String(this.data.promptText || '').trim(),
            useFixedSlots: !!this.data.useFixedSlots,
            originalImages: buildOriginalImageSlots(this.data.originalImages || []),
            referenceImages: normalizeReferenceImageUrls(this.data.referenceImages || [], this.data.useFixedSlots ? MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT : MAX_REFERENCE_IMAGE_COUNT),
            uploadedImages: normalizeReferenceImageUrls(this.data.uploadedImages || []),
            referenceOnlyImages: normalizeReferenceImageUrls(this.data.referenceOnlyImages || []),
            templateId: Number(this.data.templateId || 0),
        };
    },
    hasGenerateDraftContent(draft) {
        const hasImages = [
            ...draft.originalImages,
            ...draft.referenceImages,
            ...draft.uploadedImages,
        ].some((item) => typeof item === 'string' && item.trim() !== '');
        return !!draft.promptText
            || hasImages
            || !!draft.selectedStyle
            || draft.selectedQuality !== 'uhd'
            || (draft.selectedCanvas !== FOLLOW_SOURCE_CANVAS && draft.selectedCanvas !== DEFAULT_TEXT_CANVAS)
            || draft.selectedGenerateCount !== DEFAULT_SELECTED_GENERATE_COUNT
            || draft.useFixedSlots
            || draft.templateId > 0;
    },
    saveGenerateDraft() {
        if (this.data.generating || this.consultationAccount?.current() === false) {
            return;
        }
        const storageKey = this.getGenerateDraftStorageKey();
        if (!storageKey)
            return;
        const draft = this.buildGenerateDraftData();
        if (!this.hasGenerateDraftContent(draft)) {
            wx.removeStorageSync(storageKey);
            return;
        }
        wx.setStorageSync(storageKey, draft);
    },
    clearGenerateDraft() {
        if (this.consultationAccount?.current() === false)
            return;
        const storageKey = this.getGenerateDraftStorageKey();
        if (storageKey)
            wx.removeStorageSync(storageKey);
    },
    restoreGenerateDraft() {
        const storageKey = this.getGenerateDraftStorageKey();
        const rawDraft = storageKey ? wx.getStorageSync(storageKey) : null;
        if (!rawDraft || typeof rawDraft !== 'object') {
            wx.showToast({ title: '暂无可恢复草稿', icon: 'none' });
            return false;
        }
        const useFixedSlots = !!rawDraft.useFixedSlots;
        const originalImages = buildOriginalImageSlots(rawDraft.originalImages || []);
        const referenceImages = normalizeReferenceImageUrls(rawDraft.referenceImages || [], useFixedSlots ? MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT : MAX_REFERENCE_IMAGE_COUNT);
        const uploadedImages = useFixedSlots
            ? buildOrderedImageUrls(originalImages, referenceImages)
            : normalizeReferenceImageUrls(rawDraft.uploadedImages || rawDraft.referenceImages || []);
        const source = String(rawDraft.source || '');
        if (isReferencePrioritySource(source)) {
            const account = this.bindConsultationAccount(storageKey);
            if (!account.current()) {
                account.leave();
                return false;
            }
        }
        const legacyReferences = source === 'scene_template' || isReferencePrioritySource(source) ? uploadedImages : [];
        const referenceOnlyImages = normalizeReferenceImageUrls(rawDraft.referenceOnlyImages ?? legacyReferences);
        this.setData({
            entrySource: source,
            showSceneTabs: !!rawDraft.showSceneTabs,
            selectedSceneTab: rawDraft.selectedSceneTab === 'interior' ? 'interior' : 'exterior',
            selectedType: String(rawDraft.selectedType || DEFAULT_SERVICE_TYPE),
            selectedService: String(rawDraft.selectedService || DEFAULT_SERVICE),
            selectedStyle: String(rawDraft.selectedStyle || ''),
            selectedQuality: String(rawDraft.selectedQuality || 'uhd'),
            selectedCanvas: String(rawDraft.selectedCanvas || FOLLOW_SOURCE_CANVAS),
            mainImageUrl: resolveMainImageUrl(useFixedSlots, originalImages, uploadedImages, referenceOnlyImages),
            selectedGenerateCount: Math.min(3, Math.max(1, Math.floor(Number(rawDraft.selectedGenerateCount || DEFAULT_SELECTED_GENERATE_COUNT)))),
            promptText: String(rawDraft.promptText || ''),
            promptDirty: !!String(rawDraft.promptText || '').trim(),
            useFixedSlots,
            originalImages,
            referenceImages,
            uploadedImages,
            referenceOnlyImages,
            templateId: Number(rawDraft.templateId || 0),
        }, () => {
            this.syncStyleOptions();
            this.syncCurrentCost();
        });
        return true;
    },
    getGenerateDraftStorageKey() {
        const token = String(wx.getStorageSync('token') || '');
        const userInfo = wx.getStorageSync('userInfo') || {};
        const userID = Number(userInfo.id || 0);
        const profileToken = String(userInfo.token || '');
        return token && (!profileToken || profileToken === token) && Number.isSafeInteger(userID) && userID > 0
            ? `${GENERATE_DRAFT_STORAGE_KEY}:${userID}` : '';
    },
    ensureAIAccount(message = '登录后可继续使用 AI 生成功能') {
        if (this.consultationAccount?.current() === false) {
            this.onShow();
            return '';
        }
        const token = String(wx.getStorageSync('token') || '');
        if (token)
            return token;
        wx.showModal({
            title: '提示',
            content: message,
            confirmText: '去登录',
            success: (res) => {
                if (res.confirm)
                    wx.navigateTo({ url: '/pages/login/login?from=ai-action' });
            },
        });
        return '';
    },
    getOrderedImages() {
        if (this.data.useFixedSlots) {
            return buildOrderedImageUrls(this.data.originalImages, this.data.referenceImages);
        }
        return normalizeReferenceImageUrls(this.data.uploadedImages);
    },
    async getMainImageDimensions(url) {
        const localPath = this.localUploads?.get(url);
        const localDimensions = localPath ? await (0, aiImageDimensions_1.readImageDimensions)(localPath) : null;
        return localDimensions ?? await (0, aiImageDimensions_1.readImageDimensions)(url);
    },
    applyImageCollectionState(nextValues, callback) {
        const nextUseFixedSlots = typeof nextValues.useFixedSlots === 'boolean'
            ? nextValues.useFixedSlots
            : this.data.useFixedSlots;
        const nextOriginalImages = nextUseFixedSlots
            ? buildOriginalImageSlots(nextValues.originalImages ?? this.data.originalImages)
            : buildOriginalImageSlots([]);
        const nextReferenceImages = nextUseFixedSlots
            ? normalizeReferenceImageUrls(nextValues.referenceImages ?? this.data.referenceImages, MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT)
            : normalizeReferenceImageUrls(nextValues.referenceImages ?? nextValues.uploadedImages ?? this.data.uploadedImages);
        const nextUploadedImages = nextUseFixedSlots
            ? buildOrderedImageUrls(nextOriginalImages, nextReferenceImages)
            : normalizeReferenceImageUrls(nextValues.uploadedImages ?? nextReferenceImages);
        const referenceOnlyImages = (nextValues.referenceOnlyImages ?? this.data.referenceOnlyImages)
            .filter(url => nextUploadedImages.includes(url));
        const mainImageUrl = resolveMainImageUrl(nextUseFixedSlots, nextOriginalImages, nextUploadedImages, referenceOnlyImages);
        this.localUploads?.forEach((_, url, localUploads) => {
            if (!nextUploadedImages.includes(url))
                localUploads.delete(url);
        });
        this.setData({
            ...nextValues,
            useFixedSlots: nextUseFixedSlots,
            originalImages: nextOriginalImages,
            referenceImages: nextReferenceImages,
            uploadedImages: nextUploadedImages,
            referenceOnlyImages,
            mainImageUrl,
            ...(!this.data.mainImageUrl && mainImageUrl ? { selectedCanvas: FOLLOW_SOURCE_CANVAS } : {}),
        }, () => {
            this.syncCurrentCost();
            this.saveGenerateDraft();
            if (callback) {
                callback();
            }
        });
    },
    applyPrefillData(prefill = {}, restoringTask = false) {
        if (this.consultationAccount?.current() === false)
            return;
        const nextData = {};
        const prompt = typeof prefill.prompt === 'string' ? sanitizeIncomingPrompt(prefill.prompt) : '';
        if (prompt && !this.data.promptDirty) {
            nextData.promptText = pickPreferredPrompt(this.data.promptText, prompt);
        }
        if (this.data.useFixedSlots) {
            const slots = extractImageSlotsPrefill(prefill);
            const mergedOriginalImages = buildOriginalImageSlots(slots.originalImages.map((url, index) => this.data.originalImages[index] || url));
            const mergedReferenceImages = normalizeReferenceImageUrls([
                ...(Array.isArray(this.data.referenceImages) ? this.data.referenceImages : []),
                ...slots.referenceImages,
            ], MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT);
            this.applyImageCollectionState({
                ...nextData,
                originalImages: mergedOriginalImages,
                referenceImages: mergedReferenceImages,
            });
            return;
        }
        const explicitOriginals = normalizeOriginalImageUrls([
            prefill.original_image_url,
            ...(Array.isArray(prefill.original_image_urls) ? prefill.original_image_urls : []),
        ]);
        const incomingImages = normalizeReferenceImageUrls([
            ...explicitOriginals,
            ...(Array.isArray(prefill.ordered_image_urls) ? prefill.ordered_image_urls : []),
            ...(Array.isArray(prefill.image_urls) ? prefill.image_urls : []),
            ...(Array.isArray(prefill.reference_image_urls) ? prefill.reference_image_urls : []),
            prefill.reference_image_url,
        ]);
        if (incomingImages.length > 0) {
            const source = this.data.entrySource;
            const styleReferenceMode = prefill.style_reference_mode || isReferencePrioritySource(source);
            const legacyOriginals = restoringTask && !styleReferenceMode && source !== 'scene_template' && !this.data.templateId
                && explicitOriginals.length === 0 ? incomingImages : [];
            const knownOriginals = [...explicitOriginals, ...legacyOriginals];
            const newReferences = incomingImages.filter(url => !knownOriginals.includes(url) && !this.data.uploadedImages.includes(url));
            nextData.referenceOnlyImages = mergeReferenceImageUrls(this.data.referenceOnlyImages, newReferences)
                .filter(url => !knownOriginals.includes(url));
            if (styleReferenceMode) {
                nextData.referenceImages = mergeReferenceImageUrls(this.data.referenceImages, incomingImages);
                nextData.uploadedImages = mergeReferenceImageUrls(this.data.uploadedImages, incomingImages);
            }
            else {
                nextData.uploadedImages = mergeReferenceImageUrls(this.data.uploadedImages, incomingImages);
            }
        }
        if (Object.keys(nextData).length > 0) {
            this.applyImageCollectionState(nextData);
        }
    },
    initNavLayout() {
        try {
            const systemInfo = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
            const menuRect = typeof wx.getMenuButtonBoundingClientRect === 'function'
                ? wx.getMenuButtonBoundingClientRect()
                : null;
            const safeTop = Number(systemInfo.statusBarHeight || systemInfo.safeArea?.top || 0);
            if (menuRect) {
                const navBarHeight = Number(menuRect.bottom + menuRect.top - safeTop);
                const navContentHeight = Number(menuRect.height);
                const navSideWidth = Number(systemInfo.windowWidth - menuRect.left);
                this.setData({
                    navSafeTop: safeTop,
                    navBarHeight,
                    navContentHeight,
                    navSideWidth,
                });
                return;
            }
            this.setData({
                navSafeTop: safeTop,
                navBarHeight: safeTop + 44,
                navContentHeight: 44,
                navSideWidth: 96,
            });
        }
        catch (error) {
            this.setData({
                navSafeTop: 20,
                navBarHeight: 64,
                navContentHeight: 44,
                navSideWidth: 96,
            });
        }
    },
    getCurrentGenerateCount() {
        const currentValue = Number(this.data.selectedGenerateCount);
        if (!Number.isFinite(currentValue) || currentValue <= 0) {
            return DEFAULT_SELECTED_GENERATE_COUNT;
        }
        return Math.min(3, Math.max(1, Math.floor(currentValue)));
    },
    getAvailableStyleOptions(source, sceneTab) {
        const currentSource = String(source || this.data.entrySource || '').trim();
        const currentSceneTab = sceneTab || this.data.selectedSceneTab || 'exterior';
        if (currentSource === 'rural_villa' && currentSceneTab === 'interior') {
            return INTERIOR_STYLE_OPTIONS;
        }
        return EXTERIOR_STYLE_OPTIONS;
    },
    syncStyleOptions(source, sceneTab) {
        const options = this.getAvailableStyleOptions(source, sceneTab);
        const selectedStyle = options.some((item) => item.name === this.data.selectedStyle)
            ? this.data.selectedStyle
            : '';
        this.setData({
            styleOptions: options,
            selectedStyle,
        });
    },
    getCurrentSceneUnitCost() {
        const uploadedCount = (this.data.uploadedImages || []).length;
        return uploadedCount > 1 ? this.data.drawMultiCost : this.data.drawSingleCost;
    },
    getCurrentSceneCost() {
        return this.getCurrentSceneUnitCost() * this.getCurrentGenerateCount();
    },
    syncCurrentCost() {
        const nextGenerateCount = this.getCurrentGenerateCount();
        const nextUnitCost = this.getCurrentSceneUnitCost();
        const nextCost = this.getCurrentSceneCost();
        if (nextCost !== this.data.currentCost || nextUnitCost !== this.data.currentUnitCost || nextGenerateCount !== this.data.selectedGenerateCount) {
            this.setData({
                selectedGenerateCount: nextGenerateCount,
                currentUnitCost: nextUnitCost,
                currentCost: nextCost,
            });
        }
    },
    async loadAIPricing() {
        try {
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/ai/pricing?scenes=ai_draw_single,ai_draw_multi,ai_video_1`,
                    timeout: 15000,
                    method: 'GET',
                    success: (requestRes) => {
                        if (requestRes.statusCode === 200 && requestRes.data) {
                            const data = requestRes.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                            }
                            else {
                                reject(new Error(data.msg || '获取 AI 计费失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${requestRes.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            const prices = res?.prices || {};
            const nextSingleCost = prices.ai_draw_single;
            const nextMultiCost = prices.ai_draw_multi;
            const nextVideoCost = Number(prices.ai_video_1);
            this.setData({
                drawSingleCost: Number.isSafeInteger(nextSingleCost) && nextSingleCost >= 0 ? nextSingleCost : DEFAULT_DRAW_SINGLE_COST,
                drawMultiCost: Number.isSafeInteger(nextMultiCost) && nextMultiCost >= 0 ? nextMultiCost : DEFAULT_DRAW_MULTI_COST,
                videoCost: Number.isFinite(nextVideoCost) && nextVideoCost > 0 ? nextVideoCost : DEFAULT_VIDEO_COST,
                pricingLoaded: Number.isSafeInteger(nextSingleCost) && nextSingleCost >= 0 && Number.isSafeInteger(nextMultiCost) && nextMultiCost >= 0,
            }, () => this.syncCurrentCost());
        }
        catch (error) {
            this.setData({ pricingLoaded: false });
            this.syncCurrentCost();
        }
    },
    onSelectStyle(e) {
        const style = String(e.currentTarget.dataset.style || '');
        this.setData({
            selectedStyle: style
        }, () => this.saveGenerateDraft());
    },
    onSelectQuality(e) {
        const value = e.currentTarget.dataset.value;
        this.setData({
            selectedQuality: value
        }, () => this.saveGenerateDraft());
    },
    onSelectCanvas(e) {
        const value = String(e.currentTarget.dataset.value || '');
        if (value === FOLLOW_SOURCE_CANVAS) {
            if (!this.data.mainImageUrl) {
                wx.showToast({ title: '请先上传主图', icon: 'none' });
                return;
            }
        }
        else if (!this.data.canvasOptions.some(item => item.value === value)) {
            return;
        }
        this.setData({
            selectedCanvas: value
        }, () => this.saveGenerateDraft());
    },
    onSelectGenerateCount(e) {
        const value = Number(e.currentTarget.dataset.count);
        if (!Number.isFinite(value) || value <= 0) {
            return;
        }
        const nextGenerateCount = Math.min(3, Math.max(1, Math.floor(value)));
        if (nextGenerateCount === this.data.selectedGenerateCount) {
            return;
        }
        this.setData({
            selectedGenerateCount: nextGenerateCount,
        }, () => {
            this.syncCurrentCost();
            this.saveGenerateDraft();
        });
    },
    onSelectSceneTab(e) {
        const value = e.currentTarget.dataset.tab === 'interior' ? 'interior' : 'exterior';
        this.setData({
            selectedSceneTab: value,
        }, () => {
            this.syncStyleOptions(undefined, value);
            this.saveGenerateDraft();
        });
    },
    onOpenVideoPage() {
        const prompt = (this.data.promptText || '').trim();
        if (prompt && (0, promptReview_1.blockUnsafeText)(prompt, { scene: 'prompt' })) {
            return;
        }
        const url = prompt
            ? `/pages/aivideo/aivideo?prompt=${encodeURIComponent(prompt)}`
            : '/pages/aivideo/aivideo';
        wx.navigateTo({
            url,
            fail: () => {
                wx.showToast({
                    title: '跳转失败',
                    icon: 'none'
                });
            }
        });
    },
    async uploadReferenceImage(tempFilePath) {
        const token = wx.getStorageSync('token');
        if (!token)
            throw new Error('未登录');
        const apiPath = '/api/v1/miniprogram/ai/upload-reference-image';
        const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
        const params = (0, parameter_1.generateRequestParams)(token, '{}', apiPath, deviceID);
        const headers = (0, parameter_1.paramsToHeaders)(params);
        return new Promise((resolve, reject) => {
            wx.uploadFile({
                url: `${API_BASE_URL}${apiPath}`,
                filePath: tempFilePath,
                name: 'file',
                header: headers,
                success: (res) => {
                    if (res.statusCode !== 200) {
                        reject(new Error(`上传失败: ${res.statusCode}`));
                        return;
                    }
                    try {
                        const data = JSON.parse(res.data);
                        if (data.code === 0 && data.data && data.data.url) {
                            resolve(data.data.url);
                        }
                        else {
                            reject(new Error(data.msg || '上传失败'));
                        }
                    }
                    catch (e) {
                        reject(new Error('解析响应失败'));
                    }
                },
                fail: (err) => reject(err),
            });
        });
    },
    onUploadImage() {
        this.onUploadReferenceImage();
    },
    onUploadReferenceImage() {
        const maxCount = this.data.useFixedSlots ? MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT : MAX_REFERENCE_IMAGE_COUNT;
        const currentCount = this.data.useFixedSlots
            ? (this.data.referenceImages || []).length
            : (this.data.uploadedImages || []).length;
        const left = maxCount - currentCount;
        if (left <= 0) {
            wx.showToast({ title: `最多只能上传${maxCount}张图片`, icon: 'none' });
            return;
        }
        this.doUploadImages(left, 'reference');
    },
    onUploadOriginalImage(e) {
        const index = Number(e.currentTarget.dataset.index);
        if (!this.data.useFixedSlots || !Number.isFinite(index) || index < 0 || index >= FIXED_ORIGINAL_IMAGE_COUNT) {
            return;
        }
        this.doUploadImages(1, 'original', index);
    },
    onOriginalSlotTap(e) {
        const index = Number(e.currentTarget.dataset.index);
        if (!Number.isFinite(index) || index < 0 || index >= FIXED_ORIGINAL_IMAGE_COUNT) {
            return;
        }
        if (String((this.data.originalImages || [])[index] || '').trim()) {
            this.onPreviewImageTap({
                currentTarget: {
                    dataset: {
                        index,
                        scope: 'original',
                    }
                }
            });
            return;
        }
        this.onUploadOriginalImage(e);
    },
    onReferenceSlotTap(e) {
        const index = Number(e.currentTarget.dataset.index);
        if (!Number.isFinite(index) || index < 0) {
            return;
        }
        if (String((this.data.referenceImages || [])[index] || '').trim()) {
            this.onPreviewImageTap({
                currentTarget: {
                    dataset: {
                        index,
                        scope: 'reference',
                        type: 'reference',
                    }
                }
            });
            return;
        }
        this.onUploadReferenceImage();
    },
    async doUploadImages(maxCount, target = 'reference', slotIndex = -1) {
        if (!this.ensureAIAccount('登录后可上传 AI 参考图'))
            return;
        wx.chooseMedia({
            count: target === 'original' ? 1 : maxCount,
            mediaType: ['image'],
            sourceType: ['camera', 'album'],
            success: async (res) => {
                if (this.consultationAccount?.current() === false)
                    return;
                const tempFiles = res.tempFiles;
                const pickedFiles = tempFiles.slice(0, target === 'original' ? 1 : maxCount);
                this.setData({
                    uploadingRefs: true,
                });
                wx.showLoading({ title: target === 'original' ? '上传原始图中...' : '上传参考图中...', mask: true });
                const urls = [];
                for (let i = 0; i < pickedFiles.length; i++) {
                    try {
                        const localPath = pickedFiles[i].tempFilePath;
                        const url = await this.uploadReferenceImage(localPath);
                        if (this.consultationAccount?.current() === false)
                            break;
                        if (!this.localUploads)
                            this.localUploads = new Map();
                        this.localUploads.set(url, localPath);
                        urls.push(url);
                    }
                    catch (e) {
                        console.error('参考图上传失败', e);
                        wx.showToast({ title: e.message || '上传失败', icon: 'none' });
                        break;
                    }
                }
                wx.hideLoading();
                if (this.consultationAccount?.current() === false)
                    return;
                if (urls.length > 0) {
                    if (target === 'original' && this.data.useFixedSlots) {
                        const nextOriginalImages = buildOriginalImageSlots(this.data.originalImages);
                        if (slotIndex >= 0 && slotIndex < FIXED_ORIGINAL_IMAGE_COUNT) {
                            nextOriginalImages[slotIndex] = urls[0];
                        }
                        this.applyImageCollectionState({
                            originalImages: nextOriginalImages,
                            uploadingRefs: false,
                        });
                        return;
                    }
                    if (this.data.useFixedSlots) {
                        const nextReferenceImages = normalizeReferenceImageUrls([
                            ...(this.data.referenceImages || []),
                            ...urls,
                        ], MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT);
                        this.applyImageCollectionState({
                            referenceImages: nextReferenceImages,
                            uploadingRefs: false,
                        });
                        return;
                    }
                    const newImages = normalizeReferenceImageUrls([
                        ...(this.data.uploadedImages || []),
                        ...urls,
                    ]);
                    this.applyImageCollectionState({
                        uploadedImages: newImages,
                        uploadingRefs: false,
                    });
                }
                else {
                    this.setData({ uploadingRefs: false });
                }
            },
            fail: (err) => {
                console.error('选择图片失败', err);
                wx.showToast({ title: '选择图片失败', icon: 'none' });
            },
        });
    },
    measureUploadedImageGrid() {
        const gridSelector = this.data.useFixedSlots ? '.reference-uploaded-images' : '.uploaded-images';
        const itemSelector = `${gridSelector} .image-item`;
        return new Promise((resolve) => {
            wx.createSelectorQuery()
                .in(this)
                .select(gridSelector)
                .boundingClientRect()
                .select(itemSelector)
                .boundingClientRect()
                .exec((result) => {
                resolve({
                    gridRect: (result?.[0] || null),
                    itemRect: (result?.[1] || null),
                });
            });
        });
    },
    getDragTouchPoint(e) {
        return (e?.touches && e.touches[0]) || (e?.changedTouches && e.changedTouches[0]) || null;
    },
    resolveDragTargetIndex(touch) {
        const images = this.data.useFixedSlots ? (this.data.referenceImages || []) : (this.data.uploadedImages || []);
        const gridRect = this.imageGridRect;
        const itemRect = this.imageItemRect;
        if (!touch || !gridRect || !itemRect || !images.length) {
            return this.imageDragStartIndex;
        }
        const pointX = Number(touch.pageX ?? touch.clientX ?? 0);
        const pointY = Number(touch.pageY ?? touch.clientY ?? 0);
        const relativeX = Math.max(0, pointX - Number(gridRect.left || 0));
        const relativeY = Math.max(0, pointY - Number(gridRect.top || 0));
        const columnWidth = Math.max(Number(itemRect.width || 0), Number(gridRect.width || 0) / 3 || 1);
        const rowHeight = Math.max(Number(itemRect.height || 0) + 14, 1);
        const col = Math.max(0, Math.min(2, Math.floor(relativeX / columnWidth)));
        const row = Math.max(0, Math.floor(relativeY / rowHeight));
        return Math.max(0, Math.min(images.length - 1, row * 3 + col));
    },
    resetImageDragState() {
        this.imageDragActive = false;
        this.imageDragStartIndex = -1;
        this.imageGridRect = null;
        this.imageItemRect = null;
        if (this.data.draggingImageIndex !== -1 || this.data.dragOverImageIndex !== -1) {
            this.setData({
                draggingImageIndex: -1,
                dragOverImageIndex: -1,
            });
        }
    },
    async onImageLongPress(e) {
        const index = Number(e.currentTarget.dataset.index);
        const type = String(e.currentTarget.dataset.type || (this.data.useFixedSlots ? 'reference' : 'uploaded'));
        if (!Number.isFinite(index) || index < 0 || this.data.uploadingRefs) {
            return;
        }
        if (type === 'reference' && !String((this.data.referenceImages || [])[index] || '').trim()) {
            return;
        }
        if (this.data.useFixedSlots && type !== 'reference') {
            return;
        }
        const rects = await this.measureUploadedImageGrid();
        if (!rects.gridRect || !rects.itemRect) {
            return;
        }
        this.imageDragActive = true;
        this.imageDragStartIndex = index;
        this.imageGridRect = rects.gridRect;
        this.imageItemRect = rects.itemRect;
        this.setData({
            draggingImageIndex: index,
            dragOverImageIndex: index,
        });
        if (typeof wx.vibrateShort === 'function') {
            wx.vibrateShort({ type: 'light' });
        }
    },
    onImageDragMove(e) {
        if (!this.imageDragActive) {
            return;
        }
        const targetIndex = this.resolveDragTargetIndex(this.getDragTouchPoint(e));
        if (targetIndex !== this.data.dragOverImageIndex && Number.isFinite(targetIndex) && targetIndex >= 0) {
            this.setData({
                dragOverImageIndex: targetIndex,
            });
        }
    },
    onImageDragEnd() {
        if (!this.imageDragActive) {
            return;
        }
        const fromIndex = this.imageDragStartIndex;
        const toIndex = Number(this.data.dragOverImageIndex);
        if (Number.isFinite(fromIndex) && Number.isFinite(toIndex) && fromIndex >= 0 && toIndex >= 0 && fromIndex !== toIndex) {
            if (this.data.useFixedSlots) {
                this.applyImageCollectionState({
                    referenceImages: moveImageItem(this.data.referenceImages || [], fromIndex, toIndex),
                }, () => this.resetImageDragState());
                return;
            }
            this.applyImageCollectionState({
                uploadedImages: moveImageItem(this.data.uploadedImages || [], fromIndex, toIndex),
            }, () => this.resetImageDragState());
            return;
        }
        this.resetImageDragState();
    },
    onDeleteImage(e) {
        const index = Number(e.currentTarget.dataset.index);
        const type = String(e.currentTarget.dataset.type || (this.data.useFixedSlots ? 'reference' : 'uploaded'));
        if (!Number.isFinite(index) || index < 0) {
            return;
        }
        if (this.data.useFixedSlots && type === 'reference') {
            const images = [...(this.data.referenceImages || [])];
            images.splice(index, 1);
            this.applyImageCollectionState({ referenceImages: images });
            return;
        }
        const images = [...(this.data.uploadedImages || [])];
        images.splice(index, 1);
        this.applyImageCollectionState({ uploadedImages: images });
    },
    onPreviewImageTap(e) {
        const index = Number(e.currentTarget.dataset.index);
        const scope = String(e.currentTarget.dataset.scope || e.currentTarget.dataset.type || (this.data.useFixedSlots ? 'reference' : 'uploaded'));
        if (!Number.isFinite(index) || index < 0) {
            return;
        }
        const now = Date.now();
        if (this.lastPreviewTapScope === scope && this.lastPreviewTapIndex === index && now - this.lastPreviewTapAt <= 320) {
            this.lastPreviewTapAt = 0;
            this.lastPreviewTapIndex = -1;
            this.lastPreviewTapScope = 'uploaded';
            this.openImagePreview(index, scope);
            return;
        }
        this.lastPreviewTapAt = now;
        this.lastPreviewTapIndex = index;
        this.lastPreviewTapScope = scope;
    },
    openImagePreview(index, scope = 'uploaded') {
        let urls = [];
        let currentIndex = index;
        if (scope === 'original') {
            const slotImages = Array.isArray(this.data.originalImages) ? this.data.originalImages : [];
            urls = normalizeOriginalImageUrls(slotImages);
            if (index >= 0) {
                currentIndex = Math.max(0, slotImages.slice(0, index + 1).filter((item) => typeof item === 'string' && item.trim() !== '').length - 1);
            }
        }
        else if (scope === 'reference') {
            urls = normalizeReferenceImageUrls(this.data.referenceImages || [], MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT);
        }
        else {
            urls = normalizeReferenceImageUrls(this.data.uploadedImages || []);
        }
        if (!urls.length || currentIndex < 0 || currentIndex >= urls.length) {
            return;
        }
        wx.previewImage({
            current: urls[currentIndex],
            urls,
            fail: () => {
                wx.showToast({
                    title: '预览失败',
                    icon: 'none'
                });
            }
        });
    },
    onPromptInput(e) {
        this.setData({
            promptText: e.detail.value,
            promptDirty: true
        }, () => this.saveGenerateDraft());
    },
    async onOptimizePrompt() {
        if (this.data.optimizingPrompt)
            return;
        const rawPrompt = (this.data.promptText || '').trim();
        if (!rawPrompt) {
            wx.showToast({ title: '请先输入提示词', icon: 'none' });
            return;
        }
        if (!this.ensureAIAccount('登录后可使用 AI 提示词优化'))
            return;
        this.setData({ optimizingPrompt: true });
        const { optimizePrompt } = require('../../utils/promptOptimize');
        const scene = this.data.selectedSceneTab === 'interior' ? 'interior' : 'architecture';
        const result = await optimizePrompt(rawPrompt, scene);
        if (this.consultationAccount?.current() === false)
            return;
        this.setData({ optimizingPrompt: false });
        if (result.success && result.optimizedPrompt) {
            this.setData({ promptText: result.optimizedPrompt, promptDirty: true }, () => this.saveGenerateDraft());
            wx.showToast({ title: '优化完成', icon: 'success' });
        }
        else {
            if (result.needMembership) {
                wx.showModal({ title: '会员专属', content: result.error || '请开通会员后使用AI优化', confirmText: '去开通', success: (res) => { if (res.confirm)
                        wx.navigateTo({ url: '/pages/topupcenter/topupcenter' }); } });
            }
            else {
                wx.showToast({ title: result.error || '优化失败', icon: 'none' });
            }
        }
    },
    async onGenerate() {
        if (this.drawHidden || this.data.generating || this.data.uploadingRefs) {
            return;
        }
        const promptText = String(this.data.promptText || '').trim();
        if (promptText && (0, promptReview_1.blockUnsafeText)(promptText, { scene: 'prompt' })) {
            return;
        }
        if (this.consultationAccount && Number(this.data.templateId || 0) !== 0) {
            wx.showToast({ title: '生成来源异常，请从顾问重新进入', icon: 'none' });
            return;
        }
        if (!this.data.selectedService) {
            wx.showToast({ title: '生成服务异常', icon: 'none' });
            return;
        }
        if (!this.data.pricingLoaded || !Number.isSafeInteger(this.data.currentUnitCost) || this.data.currentUnitCost < 0 ||
            !Number.isSafeInteger(this.data.currentCost) || this.data.currentCost < 0) {
            wx.showToast({ title: '计费信息加载中，请稍后再试', icon: 'none' });
            this.loadAIPricing();
            return;
        }
        const token = this.ensureAIAccount();
        if (!token) {
            return;
        }
        if (this.data.useFixedSlots && !this.data.mainImageUrl) {
            wx.showToast({ title: '请先上传原1', icon: 'none' });
            return;
        }
        const attempt = { token, loading: false, sent: false, interrupted: false };
        this.drawAttempt = attempt;
        const current = () => {
            if (this.drawAttempt !== attempt)
                return false;
            if (token === wx.getStorageSync('token'))
                return true;
            this.drawAttempt = null;
            if (attempt.loading)
                wx.hideLoading();
            if (!this.drawHidden)
                this.setData({ generating: false });
            return false;
        };
        const deferred = (notice) => {
            if (!current())
                return true;
            if (!attempt.interrupted)
                return false;
            attempt.notice = notice;
            if (!this.drawHidden)
                this.resumeDraw();
            return true;
        };
        const templateId = Number(this.data.templateId || 0);
        const quotedTotal = this.data.currentCost;
        const quotedCount = this.getCurrentGenerateCount();
        const advisor = !!this.consultationAccount;
        // 换图、编辑文案等操作可能不改变报价，仍须按更新后的内容重新确认。
        const quoteInput = () => JSON.stringify({ ...this.buildGenerateDraftData(), updated_at: '' });
        const quotedInput = advisor ? quoteInput() : '';
        const sameQuote = () => this.data.pricingLoaded && this.data.currentCost === quotedTotal
            && this.getCurrentGenerateCount() === quotedCount && this.getCurrentSceneCost() === quotedTotal
            && !this.data.uploadingRefs && quoteInput() === quotedInput
            && this.consultationAccount?.current() !== false && !this.drawHidden;
        const account = templateId > 0 || advisor ? this.getGenerateDraftStorageKey() : '';
        let lowBalance = false;
        const showLowBalance = (balance) => {
            this.drawAttempt = null;
            this.setData({ generating: false });
            wx.showModal({
                title: '余额不足',
                content: `当前余额：${balance}灵石，需要：${quotedTotal}灵石`,
                confirmText: '去充值',
                success: (res) => { if (res.confirm && !this.drawHidden && token === wx.getStorageSync('token'))
                    wx.navigateTo({ url: '/pages/topupcenter/topupcenter' }); },
            });
        };
        let balance = 0;
        this.setData({ generating: true });
        try {
            const stonesRes = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/stones`,
                    timeout: 15000,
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
                    fail: reject,
                });
            });
            if (!current())
                return;
            if (templateId !== Number(this.data.templateId || 0)
                || (templateId > 0 && (this.data.currentCost !== quotedTotal || !Number.isSafeInteger(quotedTotal)))) {
                this.drawAttempt = null;
                this.setData({ generating: false });
                wx.showToast({ title: '账号、模板或价格已更新，请重新确认', icon: 'none' });
                return;
            }
            balance = Number(stonesRes.stones);
            if (!Number.isFinite(balance) || balance < 0)
                throw new Error('无效的余额');
            lowBalance = balance < (templateId > 0 ? quotedTotal : this.data.currentCost);
            if (lowBalance && !templateId && !advisor) {
                showLowBalance(balance);
                return;
            }
        }
        catch (error) {
            if (!current())
                return;
            this.drawAttempt = null;
            console.error('检查余额失败:', error);
            wx.showToast({ title: '检查余额失败', icon: 'none' });
            this.setData({ generating: false });
            return;
        }
        if (!advisor) {
            attempt.loading = true;
            wx.showLoading({ title: '生成中...', mask: true });
        }
        try {
            const mainImageUrl = this.data.mainImageUrl;
            const canvasChoice = this.data.selectedCanvas;
            const followsSource = canvasChoice === FOLLOW_SOURCE_CANVAS && !!mainImageUrl;
            const sourceDimensions = followsSource ? await this.getMainImageDimensions(mainImageUrl) : null;
            if (!current())
                return;
            if (this.data.uploadingRefs || this.data.selectedCanvas !== canvasChoice
                || this.data.mainImageUrl !== mainImageUrl) {
                if (attempt.loading)
                    wx.hideLoading();
                this.setData({ generating: false }, () => this.saveGenerateDraft());
                wx.showToast({ title: '图片或比例已变更，请重新生成', icon: 'none' });
                return;
            }
            if (followsSource && !sourceDimensions) {
                if (attempt.loading)
                    wx.hideLoading();
                this.setData({ generating: false });
                wx.showToast({ title: '无法读取原图尺寸，请手动选择比例', icon: 'none' });
                return;
            }
            const originalImageUrls = this.data.useFixedSlots
                ? normalizeOriginalImageUrls(this.data.originalImages || [])
                : mainImageUrl ? [mainImageUrl] : [];
            const referencePriorityMode = isReferencePrioritySource(String(this.data.entrySource || ''));
            const referenceImageUrls = normalizeReferenceImageUrls(this.data.useFixedSlots || referencePriorityMode ? this.data.referenceImages || [] : this.data.uploadedImages || [], this.data.useFixedSlots ? MAX_MAKE_SAME_REFERENCE_IMAGE_COUNT : MAX_REFERENCE_IMAGE_COUNT);
            if (this.data.useFixedSlots && !mainImageUrl) {
                if (attempt.loading)
                    wx.hideLoading();
                this.setData({ generating: false });
                wx.showToast({ title: '请先上传原1', icon: 'none' });
                return;
            }
            const orderedImageUrls = this.data.useFixedSlots
                ? buildOrderedImageUrls(originalImageUrls, referenceImageUrls)
                : mainImageUrl ? normalizeImageUrls([mainImageUrl, ...referenceImageUrls]) : referenceImageUrls;
            const referenceOnlyImageUrls = referenceImageUrls.filter(url => !originalImageUrls.includes(url));
            const generateCount = this.getCurrentGenerateCount();
            const selectedStyle = String(this.data.selectedStyle || '').trim();
            const sceneLabel = this.data.selectedSceneTab === 'interior' ? '室内' : '外立面';
            const defaultServiceLabel = this.data.showSceneTabs ? `${sceneLabel}${DEFAULT_SERVICE_LABEL}` : DEFAULT_SERVICE_LABEL;
            const isTemplateFlow = Number(this.data.templateId || 0) > 0;
            const userPrompt = isTemplateFlow
                ? String(this.data.promptText || '').trim()
                : ((advisor ? promptText : this.data.promptText) || `生成${defaultServiceLabel}`);
            const referencePriorityInstruction = '以参考图的建筑风格、屋顶形式、立面比例、材质色彩、门窗关系为最高优先级；文字需求仅用于层数、尺寸、功能和居住需求补充。若文字与参考图冲突，以参考图为准。';
            const finalUserPrompt = referencePriorityMode && userPrompt
                ? `${userPrompt}，${referencePriorityInstruction}`
                : userPrompt;
            const payload = {
                service_type: this.data.selectedType,
                service: this.data.selectedService,
                quality: this.data.selectedQuality,
                canvas: followsSource ? FOLLOW_SOURCE_CANVAS : canvasChoice === FOLLOW_SOURCE_CANVAS ? DEFAULT_TEXT_CANVAS : canvasChoice,
                generate_count: generateCount,
            };
            if (mainImageUrl) {
                payload.original_image_url = mainImageUrl;
            }
            if (sourceDimensions) {
                payload.source_width = sourceDimensions.width;
                payload.source_height = sourceDimensions.height;
            }
            if (isTemplateFlow) {
                payload.template_id = Number(this.data.templateId || 0);
                payload.user_prompt = finalUserPrompt;
            }
            else {
                payload.prompt = finalUserPrompt;
                payload.user_prompt = finalUserPrompt;
            }
            if (this.data.showSceneTabs) {
                payload.scene_direction = sceneLabel;
            }
            if (selectedStyle) {
                payload.style = selectedStyle;
            }
            if (orderedImageUrls.length > 0) {
                if (orderedImageUrls.length === 1) {
                    payload.image_url = orderedImageUrls[0];
                }
                payload.images = orderedImageUrls;
            }
            if (this.data.useFixedSlots || referencePriorityMode || mainImageUrl) {
                payload.original_image_urls = originalImageUrls;
                payload.reference_image_urls = referenceOnlyImageUrls;
                payload.ordered_image_urls = orderedImageUrls;
            }
            if (referencePriorityMode) {
                payload.style_reference_mode = true;
                payload.style_reference_priority = 'high';
                payload.reference_priority_instruction = referencePriorityInstruction;
            }
            if (this.consultationAccount && (!sameQuote() || quotedTotal !== generateCount *
                (orderedImageUrls.length > 1 ? this.data.drawMultiCost : this.data.drawSingleCost))) {
                throw new Error('账号或价格已更新，请重新确认');
            }
            if (!this.data.hasShownGenerateTip && !this.consultationAccount) {
                this.setData({ hasShownGenerateTip: true });
                wx.showModal({
                    title: '提示',
                    content: 'AI 正在生成作品，通常需要几秒钟。生成完成后会自动弹出预览弹窗，你可以在里面重新生成、保存为模板或保存到相册。',
                    showCancel: false,
                });
            }
            const scene = orderedImageUrls.length > 1 ? 'ai_draw_multi' : 'ai_draw_single';
            if (templateId !== Number(this.data.templateId || 0)
                || (isTemplateFlow && (quotedTotal !== this.data.currentCost || account !== this.getGenerateDraftStorageKey()))) {
                throw new Error('模板或价格已变更，请重新确认');
            }
            if (advisor && !account)
                throw new Error('请重新登录后再提交');
            const key = isTemplateFlow || advisor ? drawIntentKey(advisor ? 'advisor:' + account : account, scene, payload) : '';
            if (advisor) {
                if (account !== this.getGenerateDraftStorageKey())
                    throw new Error('请重新登录后再提交');
                // 前一次没有确切回执时，只允许按原号查询。查不到也必须另行确认，禁止自动补发。
                const saved = wx.getStorageSync(key);
                const lookup = !!saved && !saved.price_rejected;
                if (lowBalance && !lookup) {
                    showLowBalance(balance);
                    return;
                }
                const confirmed = await new Promise(resolve => {
                    wx.showModal({
                        title: lookup ? '核对上次生成' : '确认生成',
                        content: lookup ? '上次提交结果未确认，本次只查询原任务，不会再次扣费。'
                            : `本次生成 ${quotedCount} 张，预计消耗 ${quotedTotal} 灵石。确认后提交，取消不扣费。`,
                        confirmText: lookup ? '核对原单' : '确认生成', cancelText: '取消',
                        success: res => resolve(res.confirm === true), fail: () => resolve(false),
                    });
                });
                if (!current())
                    return;
                const latest = wx.getStorageSync(key);
                if (!confirmed || !sameQuote() || account !== this.getGenerateDraftStorageKey()
                    || latest?.idempotency_key !== saved?.idempotency_key || latest?.price_rejected !== saved?.price_rejected
                    || latest?.expected_price !== saved?.expected_price || Number(this.data.templateId || 0) !== 0) {
                    this.setData({ generating: false });
                    if (confirmed)
                        wx.showToast({ title: '账号、价格或原单已更新，请重新确认', icon: 'none' });
                    return;
                }
                attempt.loading = true;
                wx.showLoading({ title: lookup ? '核对原单中...' : '生成中...', mask: true });
            }
            const intent = key ? drawIntent(key, quotedTotal, lowBalance, advisor) : null;
            if (lowBalance && !intent?.replay_only) {
                wx.hideLoading();
                showLowBalance(balance);
                return;
            }
            const requestBody = intent ? {
                scene, payload, idempotency_key: intent.idempotency_key, expected_price: intent.expected_price,
                ...(advisor ? { consultation_draw: true } : {}),
                ...(intent.replay_only ? { replay_only: true } : {}),
            } : { scene, payload };
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const apiPath = '/api/v1/miniprogram/ai/draw';
            const params = (0, parameter_1.generateRequestParams)(token, requestBody, apiPath, deviceID);
            const headers = (0, parameter_1.paramsToHeaders)(params);
            attempt.sent = true;
            const response = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'POST',
                    timeout: 30000,
                    header: {
                        ...headers,
                        'Content-Type': 'application/json',
                    },
                    data: requestBody,
                    success: resolve,
                    fail: reject,
                });
            });
            if (advisor && (response.statusCode >= 500 || !response.data
                || (response.statusCode === 200 && response.data.code === 0 && (typeof response.data.data?.task_no !== 'string' || !response.data.data.task_no.trim())))) {
                throw new Error('提交未确认，请核对生成记录');
            }
            if (deferred(response.statusCode === 200 && response.data?.code === 0 && response.data?.data?.task_no
                ? '任务已提交，请到生成记录查看' : '提交未确认，请核对生成记录'))
                return;
            if (this.consultationAccount?.current() === false || token !== wx.getStorageSync('token')
                || (intent && (account !== this.getGenerateDraftStorageKey() || templateId !== Number(this.data.templateId || 0)))) {
                wx.hideLoading();
                this.setData({ generating: false });
                return;
            }
            if (intent && response.statusCode === 409) {
                attempt.sent = false;
                const reason = response.data?.data?.reason;
                const stored = wx.getStorageSync(intent.key);
                const sameRequest = stored?.idempotency_key === intent.idempotency_key
                    && stored.expected_price === intent.expected_price;
                if (reason === 'price_changed') {
                    if (advisor)
                        this.setData({ pricingLoaded: false });
                    if (sameRequest)
                        wx.setStorageSync(intent.key, { ...stored, price_rejected: true });
                    void this.loadAIPricing();
                    throw new Error('价格已更新，请重新确认');
                }
                if (reason === 'receipt_not_found' && intent.replay_only) {
                    if (sameRequest && advisor) {
                        wx.setStorageSync(intent.key, { ...stored, price_rejected: true });
                    }
                    else if (sameRequest && intent.expected_price !== quotedTotal) {
                        wx.setStorageSync(intent.key, { idempotency_key: intent.idempotency_key, expected_price: quotedTotal });
                    }
                    throw new Error(lowBalance ? '未查到原单，请核对余额与任务记录' : '未查到原单，请重新确认价格');
                }
                throw new Error('请核对上次提交的任务，避免重复扣款');
            }
            if (response.statusCode !== 200 || !response.data)
                throw new Error(`请求失败: ${response.statusCode}`);
            if (response.data.code !== 0)
                throw new Error(response.data.msg || '生成失败');
            const res = response.data.data;
            if (typeof res?.task_no === 'string' && res.task_no.trim()) {
                if (intent)
                    forgetDrawIntent(intent);
                wx.hideLoading();
                this.clearGenerateDraft();
                this.setData({ generating: false });
                const sourceQuery = this.data.entrySource
                    ? `&source=${encodeURIComponent(this.data.entrySource)}`
                    : '';
                const taskNo = encodeURIComponent(res.task_no);
                const promptText = String(this.data.promptText || '').trim();
                const promptQuery = promptText ? `&prompt=${encodeURIComponent(promptText)}` : '';
                wx.navigateTo({
                    url: `/pages/generatedetails/generatedetails?task_no=${taskNo}&tab=${this.data.selectedSceneTab}&showSceneTabs=${this.data.showSceneTabs ? 1 : 0}${sourceQuery}${promptQuery}${orderedImageUrls[0] ? `&reference_image_url=${encodeURIComponent(orderedImageUrls[0])}` : ''}`,
                    success: (navRes) => {
                        navRes.eventChannel.emit('taskData', {
                            id: 0,
                            task_no: res.task_no,
                            scene,
                            status: 'pending',
                            requested_count: generateCount,
                            generated_count: 0,
                            stones_used: intent?.expected_price ?? this.data.currentCost,
                            result: {},
                            error_message: '',
                            created_at: new Date().toISOString(),
                            updated_at: new Date().toISOString(),
                            task_type: 'ai_draw',
                            prompt: promptText,
                            user_prompt: promptText,
                            reference_image_url: referenceOnlyImageUrls[0] || '',
                            reference_image_urls: referenceOnlyImageUrls,
                            original_image_urls: originalImageUrls,
                            ordered_image_urls: orderedImageUrls,
                        });
                    },
                    fail: () => {
                        wx.showToast({ title: '页面跳转失败', icon: 'none' });
                    }
                });
            }
            else {
                wx.hideLoading();
                this.setData({ generating: false });
                this.stopProgress();
                wx.showToast({ title: '生成失败', icon: 'none' });
            }
        }
        catch (error) {
            if (deferred('提交未确认，请核对生成记录'))
                return;
            if (attempt.loading)
                wx.hideLoading();
            console.warn('生成请求未完成');
            wx.showToast({
                title: this.consultationAccount && attempt.sent
                    ? '提交未确认，请核对生成记录，勿重复提交'
                    : (0, aiError_1.sanitizeAIGenerationErrorMessage)(error.message || '生成失败'),
                icon: 'none',
                duration: 2000
            });
            this.stopProgress();
            this.setData({ generating: false });
        }
        finally {
            if (this.drawAttempt === attempt && !attempt.interrupted)
                this.drawAttempt = null;
        }
    },
    startTaskPolling(taskNo) {
        this.stopTaskPolling();
        this.pollingAttempt = 0;
        this.scheduleNextTaskPoll(taskNo);
    },
    scheduleNextTaskPoll(taskNo) {
        this.stopTaskPolling();
        const delay = getTaskStatusPollDelay(this.pollingAttempt);
        this.pollingAttempt += 1;
        this.pollingTimer = setTimeout(() => {
            this.checkTaskStatus(taskNo);
        }, delay);
    },
    stopTaskPolling() {
        if (this.pollingTimer) {
            clearTimeout(this.pollingTimer);
            this.pollingTimer = null;
        }
    },
    startProgress() {
        this.stopProgress();
        this.setData({
            showProgressModal: true,
            progressPercent: 0,
        });
        this.progressTimer = setInterval(() => {
            const p = this.data.progressPercent;
            if (p >= 90) {
                return;
            }
            const inc = p < 50 ? 5 : 2;
            const next = Math.min(90, p + inc);
            this.setData({ progressPercent: next });
        }, 400);
    },
    stopProgress() {
        if (this.progressTimer) {
            clearInterval(this.progressTimer);
            this.progressTimer = null;
        }
        if (!this.data.showProgressModal)
            return;
        this.setData({ progressPercent: 100 });
        setTimeout(() => {
            this.setData({
                showProgressModal: false,
                progressPercent: 0,
            });
        }, 300);
    },
    async checkTaskStatus(taskNo) {
        const token = wx.getStorageSync('token');
        if (!token) {
            this.stopTaskPolling();
            wx.hideLoading();
            this.stopProgress();
            this.setData({ generating: false });
            return;
        }
        try {
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const apiPath = '/api/v1/miniprogram/ai/task/status';
            const body = {
                task_no: taskNo,
                task_type: 'ai_draw',
            };
            const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, deviceID);
            const headers = (0, parameter_1.paramsToHeaders)(params);
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'POST',
                    header: {
                        ...headers,
                        'Content-Type': 'application/json',
                    },
                    data: body,
                    success: (requestRes) => {
                        if (requestRes.statusCode === 200 && requestRes.data) {
                            const data = requestRes.data;
                            if (data.code === 0) {
                                resolve(data.data);
                            }
                            else {
                                reject(new Error(data.msg || '查询任务失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${requestRes.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            if (!res || !res.status) {
                return;
            }
            if (res.status === 'pending' || res.status === 'processing') {
                this.scheduleNextTaskPoll(taskNo);
                return;
            }
            this.stopTaskPolling();
            wx.hideLoading();
            this.stopProgress();
            this.setData({ generating: false });
            if (res.status === 'failed') {
                wx.showToast({
                    title: (0, aiError_1.sanitizeAIGenerationErrorMessage)(res.error_message),
                    icon: 'none',
                });
                return;
            }
            const result = res.result || {};
            const imageUrl = result.url_raw || result.url || result.image_url || (Array.isArray(result.images) && result.images.length > 0 ? result.images[0] : '');
            if (!imageUrl) {
                wx.showToast({ title: '未获取到生成图片', icon: 'none' });
                return;
            }
            this.setData({
                showResultModal: true,
                resultImageUrl: imageUrl,
                resultTaskNo: taskNo,
            });
        }
        catch (err) {
            console.error('查询任务状态失败:', err);
            this.stopTaskPolling();
            wx.hideLoading();
            this.stopProgress();
            this.setData({ generating: false });
            wx.showToast({
                title: (0, aiError_1.sanitizeAIGenerationErrorMessage)(err.message || '查询任务失败'),
                icon: 'none',
            });
        }
    },
    closeResultModal() {
        this.setData({
            showResultModal: false,
        });
    },
    async onResultRegenerate() {
        this.setData({
            showResultModal: false,
        });
        await this.onGenerate();
    },
    onResultSaveAlbum() {
        const taskNo = this.data.resultTaskNo;
        if (taskNo) {
            this.setData({ showResultModal: false });
            const sourceQuery = this.data.entrySource
                ? `&source=${encodeURIComponent(this.data.entrySource)}`
                : '';
            wx.navigateTo({
                url: `/pages/generatedetails/generatedetails?task_no=${encodeURIComponent(taskNo)}&tab=${this.data.selectedSceneTab}&showSceneTabs=${this.data.showSceneTabs ? 1 : 0}${sourceQuery}`,
                fail: () => {
                    wx.showToast({ title: '跳转失败', icon: 'none' });
                },
            });
            return;
        }
        wx.showModal({
            title: '下载保存需验证',
            content: '生成结果默认仅支持查看，下载保存需先添加企业微信并留下电话号码。',
            showCancel: false,
        });
    },
    onResultSaveTemplate() {
        const taskNo = this.data.resultTaskNo;
        if (!taskNo) {
            wx.showToast({ title: '任务信息缺失', icon: 'none' });
            return;
        }
        this.setData({ showResultModal: false });
        const sourceQuery = this.data.entrySource
            ? `&source=${encodeURIComponent(this.data.entrySource)}`
            : '';
        wx.navigateTo({
            url: `/pages/generatedetails/generatedetails?task_no=${encodeURIComponent(taskNo)}&tab=${this.data.selectedSceneTab}&showSceneTabs=${this.data.showSceneTabs ? 1 : 0}${sourceQuery}`,
            fail: () => {
                wx.showToast({ title: '跳转失败', icon: 'none' });
            },
        });
    },
    async loadTemplateOriginalTask(templateId) {
        try {
            const token = wx.getStorageSync('token');
            if (!token) {
                wx.showToast({ title: '请先登录', icon: 'none' });
                return;
            }
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const apiPath = `/api/v1/miniprogram/templates/${templateId}/original-task`;
            const params = (0, parameter_1.generateRequestParams)(token, {}, apiPath, deviceID);
            const headers = (0, parameter_1.paramsToHeaders)(params);
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (requestRes) => {
                        if (requestRes.statusCode === 200 && requestRes.data) {
                            const data = requestRes.data;
                            if (data.code === 0) {
                                resolve(data.data);
                            }
                            else {
                                reject(new Error(data.msg || '获取失败'));
                            }
                        }
                        else if (requestRes.statusCode === 404) {
                            resolve({});
                        }
                        else {
                            reject(new Error(`请求失败: ${requestRes.statusCode}`));
                        }
                    },
                    fail: reject
                });
            });
            this.applyPrefillData(res);
        }
        catch (error) {
            console.error('加载模板原始任务失败:', error);
        }
    },
    async loadTaskInfo(taskId) {
        try {
            const token = wx.getStorageSync('token');
            if (!token) {
                wx.showToast({ title: '请先登录', icon: 'none' });
                return;
            }
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const apiPath = `/api/v1/miniprogram/ai/task/${taskId}/info`;
            const params = (0, parameter_1.generateRequestParams)(token, {}, apiPath, deviceID);
            const headers = (0, parameter_1.paramsToHeaders)(params);
            const res = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (requestRes) => {
                        if (requestRes.statusCode === 200 && requestRes.data) {
                            const data = requestRes.data;
                            if (data.code === 0) {
                                resolve(data.data);
                            }
                            else {
                                reject(new Error(data.msg || '获取失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${requestRes.statusCode}`));
                        }
                    },
                    fail: reject
                });
            });
            this.applyPrefillData(res, true);
        }
        catch (error) {
            console.error('加载任务信息失败:', error);
            wx.showToast({ title: error.message || '加载失败', icon: 'none' });
        }
    },
    onShareAppMessage() {
        return {
            title: '生成效果图',
            path: '/pages/aigenerate/aigenerate'
        };
    }
});
