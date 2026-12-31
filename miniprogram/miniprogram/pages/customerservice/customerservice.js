"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const buildingEstimate_1 = require("../../utils/buildingEstimate");
const templateBudget_1 = require("../../utils/templateBudget");
const asset_1 = require("../../utils/asset");
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const promptReview_1 = require("../../utils/promptReview");
const { startAIStream } = require('../../utils/ai-stream');
const consultationRequests = require('../../utils/customer-service-requests');
const API_BASE_URL = 'https://api.jiadilingguang.com';
const BUSINESS_CONTACT_CONSENT_PURPOSE = 'use_bound_phone_for_business_contact';
const BUSINESS_CONTACT_CONSENT_VERSION = 'phone_contact_v2';
const CUSTOMER_SERVICE_CHAT_PATH = '/api/v1/miniprogram/ai/customer-service/chat/stream';
const INTENT_STREAM_PATH = '/api/v1/miniprogram/ai/intent/stream';
// 智能客服专用 system prompt，约束 AI 只回答建房相关问题
const CUSTOMER_SERVICE_SYSTEM_PROMPT = `你是"甲第灵光"平台的 AI 建房顾问，专门帮助用户解决自建房设计相关问题。

## 你的能力范围
- 解答乡村自建房的风格选择、户型布局、面宽进深、建房流程等咨询
- 引导用户描述建房需求（层数、风格、面宽、进深、房间功能）
- 介绍平台功能（AI 生成效果图、造价测算、对接设计老师）

## 你的行为规则
1. 回复简短友好，每次不超过 100 字
2. 不给精确报价，造价问题引导用户使用造价测算工具或对接设计老师
3. 不承诺施工可行性，施工问题引导对接设计老师
4. 不回答与建房无关的问题，礼貌告知你只擅长建房设计
5. 不编造地方政策、建材价格等具体数据
6. 尽量在回复末尾引导用户下一步操作（生成方案、填写需求、看案例等）

## 用户当前状态
{user_context}`;
function chooseConsultationMethod() {
    const methods = ['online', 'account_phone', 'provided_phone'];
    return new Promise(resolve => wx.showActionSheet({
        alertText: '希望我们怎么联系你？',
        itemList: ['提交在线咨询，不打电话', '用账号手机号回电，下一步选时间', '填写回电号码，仅本单使用'],
        itemColor: '#744125',
        success: result => resolve(methods[result.tapIndex]),
        fail: () => resolve(undefined),
    }));
}
function requestCallbackPhone() {
    return new Promise(resolve => wx.showModal({
        cancelColor: '#5f564e',
        title: '填写本次回电号码',
        editable: true,
        placeholderText: '输入手机号，供顾问就这次需求回电',
        confirmText: '选时间',
        confirmColor: '#744125',
        success: result => {
            const phone = String(result.content || '').trim();
            if (result.confirm && /^1\d{10}$/.test(phone))
                return resolve(phone);
            if (result.confirm)
                wx.showToast({ title: '请输入有效的11位手机号', icon: 'none' });
            resolve('');
        },
        fail: () => resolve(''),
    }));
}
const emptyDemandForm = {
    floors: '',
    landWidth: '',
    landDepth: '',
    style: '',
    rooms: '',
    hasLand: '',
    region: '',
    startTime: '',
};
const welcomeActions = [
    { key: 'build', label: '近期准备建房', desc: '选层数、户型和风格' },
    { key: 'browse', label: '先看看案例', desc: '浏览模板广场' },
    { key: 'fuzzy', label: '还没想清楚', desc: '从家里几口人聊起' },
];
const supportActions = [
    { key: 'human', label: '提交售后或账号问题', desc: '提交后由工作人员在站内回复' },
    { key: 'consultations', label: '我的咨询', desc: '查看提交与回复记录' },
];
const collectActions = [
    { key: 'cost', label: '了解造价', desc: '先做建房造价测算' },
    { key: 'human', label: '找设计老师', desc: '咨询造价、施工或深化' },
];
const floorOptions = ['一层', '两层', '三层', '四层'];
const styleReferenceTabs = [
    { value: 'new_minnan', label: '新闽派', aliases: ['新闽派', '闽南', '闽式', '红砖'] },
    { value: 'new_chinese', label: '新中式', aliases: ['新中式', '中式', '合院', '东方'] },
    { value: 'modern', label: '现代风格', aliases: ['现代风格', '现代', '现代简约', '简约', '极简', '奶油', '原木'] },
    { value: 'classic_european', label: '经典欧式', aliases: ['经典欧式', '欧式', '欧式别墅', '法式', '古典'] },
    { value: 'regional', label: '地域特色', aliases: ['地域特色', '地域', '在地', '地方', '本土', '民俗'] },
];
const styleOptions = styleReferenceTabs.map((item) => item.label);
const landStatusOptions = ['已有宅基地', '正在选址', '还未确定'];
const startTimeOptions = ['3个月内', '半年内', '一年内', '先了解'];
function buildSessionNo() {
    return `cs_${Date.now()}_${Math.random().toString(16).slice(2, 8)}`;
}
function normalizeConsultationSource(source) {
    const value = String(source || '').trim();
    return value && value !== 'home' ? value : 'home_mascot';
}
function callbackDateAfter(days, withTime = false) {
    const china = new Date(Date.now() + 8 * 60 * 60 * 1000 + days * 24 * 60 * 60 * 1000 + (withTime ? 20 * 60 * 1000 : 0));
    const pad = (number) => String(number).padStart(2, '0');
    return {
        date: `${china.getUTCFullYear()}-${pad(china.getUTCMonth() + 1)}-${pad(china.getUTCDate())}`,
        time: `${pad(china.getUTCHours())}:${pad(china.getUTCMinutes())}`,
    };
}
function callbackDueAt(date, time) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(String(date || '')) || !/^\d{2}:\d{2}$/.test(String(time || '')))
        return '';
    const value = `${date}T${time}:00+08:00`;
    const timestamp = Date.parse(value);
    if (!Number.isFinite(timestamp) || timestamp < Date.now() + 5 * 60 * 1000 || timestamp > Date.now() + 30 * 24 * 60 * 60 * 1000)
        return '';
    return value;
}
function containsHighIntent(text) {
    if (/造价|报价|多少钱|预算|施工|落地|图纸|施工图|修改|优化|深化|怎么收费|能不能建/.test(text)) {
        return true;
    }
    const hasContactIntent = /联系我|加微信|留电话|打电话|电话联系|微信联系|加我|对接|转人工|人工客服|找设计师|设计师联系/.test(text);
    const hasContactChannel = /电话|微信|设计师/.test(text);
    return hasContactIntent && hasContactChannel;
}
function detectLiveIntent(text) {
    const cleanText = text.trim();
    if (!cleanText) {
        return { level: '', type: '', hint: '' };
    }
    if (containsHighIntent(cleanText)) {
        return { level: 'high', type: 'handoff_human', hint: '涉及造价、施工或深化问题，发送后建议转专业设计老师承接。' };
    }
    if (/案例|模板|参考|看看|风格/.test(cleanText)) {
        return { level: 'medium', type: 'guide_template', hint: '已识别为参考案例需求，可先看案例或直接生成方案。' };
    }
    if (/建房|自建房|翻建|宅基地|面宽|进深|几层|三层|两层|房间|户型|外观/.test(cleanText)) {
        return { level: 'medium', type: 'guide_generate', hint: '已识别为建房方案需求，可一键生成第一版参考方案。' };
    }
    return { level: 'medium', type: 'collect_requirement', hint: '' };
}
function buildDemandParts(form) {
    const parts = [
        form.region ? `地区：${form.region}` : '',
        form.hasLand ? `宅基地状态：${form.hasLand}` : '',
        form.floors ? `层数：${form.floors}` : '',
        form.landWidth ? `面宽：${form.landWidth}米` : '',
        form.landDepth ? `进深：${form.landDepth}米` : '',
        form.style ? `风格：${form.style}` : '',
        form.rooms ? `房间功能：${form.rooms}` : '',
        form.startTime ? `计划动工：${form.startTime}` : '',
    ];
    return parts.filter(Boolean);
}
function buildDemandFormSummary(form) {
    return buildDemandParts(form).join('；');
}
function buildPromptFromText(text) {
    const cleanText = text.trim();
    if (!cleanText) {
        return '乡村自建房，三层，新闽派外观，适合福建乡村居住，布局实用，外观大气。';
    }
    return cleanText.includes('自建房') || cleanText.includes('建房')
        ? cleanText
        : `${cleanText}，自建房方案，布局实用，外观适合乡村居住。`;
}
function normalizeTemplateImageUrl(url) {
    const cleanUrl = String(url || '').trim();
    if (!cleanUrl) {
        return '';
    }
    if (/^(https?:\/\/|wxfile:\/\/|file:\/\/|data:)/i.test(cleanUrl)) {
        return cleanUrl;
    }
    if (cleanUrl.startsWith('//')) {
        return `https:${cleanUrl}`;
    }
    if (cleanUrl.startsWith('/')) {
        return `${API_BASE_URL}${cleanUrl}`;
    }
    return `${API_BASE_URL}/${cleanUrl}`;
}
function resolveStyleTemplateTab(style) {
    const cleanStyle = String(style || '').trim();
    return styleReferenceTabs.find((item) => item.value === cleanStyle || item.aliases.some((alias) => cleanStyle.includes(alias))) || null;
}
function inferDemandStyle(text) {
    const cleanText = String(text || '').trim();
    if (!cleanText) {
        return '';
    }
    if (/新闽派|闽南|闽式|红砖/.test(cleanText)) {
        return '新闽派';
    }
    if (/中式|合院|东方/.test(cleanText)) {
        return '新中式';
    }
    if (/现代|简约|极简|奶油|原木/.test(cleanText)) {
        return '现代风格';
    }
    if (/欧式|法式|古典/.test(cleanText)) {
        return '经典欧式';
    }
    if (/地域|在地|地方|本土|民俗/.test(cleanText)) {
        return '地域特色';
    }
    return '';
}
function decodeOption(value) {
    const raw = String(value || '');
    if (!raw) {
        return '';
    }
    try {
        return decodeURIComponent(raw);
    }
    catch (_error) {
        return raw;
    }
}
function buildPlanSummary(prompt, taskNo) {
    const cleanPrompt = prompt.trim();
    if (cleanPrompt) {
        return cleanPrompt.length > 32 ? `${cleanPrompt.slice(0, 32)}...` : cleanPrompt;
    }
    return taskNo ? `任务编号：${taskNo}` : '点击查看生成详情';
}
function buildConsultationPlan(options) {
    const taskNo = String(options?.task_no || '');
    const prompt = decodeOption(options?.prompt);
    const imageUrl = decodeOption(options?.image_url);
    const action = decodeOption(options?.action) || '';
    const actionText = decodeOption(options?.action_text) || '';
    const contentId = String(options?.content_id || '');
    const contentVersion = Number(options?.content_version);
    const contentRef = /^[A-Za-z0-9_-]{8,128}$/.test(contentId) && Number.isInteger(contentVersion) && contentVersion > 0
        ? { contentId, version: contentVersion }
        : undefined;
    return {
        visible: !!(taskNo || prompt || imageUrl || contentRef),
        taskNo,
        prompt,
        imageUrl,
        action,
        actionText,
        summary: contentRef && !prompt && !taskNo ? `正在咨询内容版本 v${contentRef.version}` : buildPlanSummary(prompt, taskNo),
        contentRef,
    };
}
function openTemplateSquare() {
    wx.switchTab({
        url: '/pages/template/template',
        fail: () => wx.showToast({ title: '模板广场打开失败', icon: 'none' }),
    });
}
function getErrorStatusCode(error) {
    return Number(error?.statusCode || 0);
}
function currentConsultationAccount() {
    const token = String(wx.getStorageSync('token') || '');
    const profile = wx.getStorageSync('userInfo');
    const id = Number(profile?.id);
    return { token, id: token && profile?.token === token && Number.isSafeInteger(id) && id > 0 ? id : 0 };
}
function consultationDigest(value) {
    return require('../../utils/crypto-js/src/sha256.js')(JSON.stringify(value)).toString();
}
function handoffStorageKey(kind, source, context) {
    const { id, token } = currentConsultationAccount();
    // A customer can retry a home consultation via "My service" after a lost receipt.
    const entry = ['home_mascot', 'home_contact', 'my_service'].includes(source) ? 'general' : source;
    return 'consultationHandoff:v2:' + consultationDigest([id ? ['user', id] : ['session', token], kind, entry, context]);
}
function readStoredHandoffAttempt(storageKey) {
    try {
        const saved = wx.getStorageSync(storageKey);
        if (!saved || typeof saved.key !== 'string' || !saved.key || typeof saved.fingerprint !== 'string' ||
            typeof saved.source !== 'string' || typeof saved.sessionNo !== 'string' ||
            !Array.isArray(saved.attachmentIDs) || saved.attachmentIDs.length > 9 ||
            saved.attachmentIDs.some((id) => !/^ca_[a-f0-9]{32}$/.test(id)))
            return null;
        if (!Number.isFinite(saved.expiresAt) || saved.expiresAt <= Date.now()) {
            wx.removeStorageSync(storageKey);
            return null;
        }
        return saved;
    }
    catch (_error) {
        return null;
    }
}
function saveStoredHandoffAttempt(storageKey, attempt) {
    try {
        wx.setStorageSync(storageKey, attempt);
    }
    catch (_error) {
        // Keep the in-page retry key even if the host cannot persist a draft.
        console.warn('咨询重试记录暂时无法保存，离开页面前请先核对我的咨询');
    }
}
function clearStoredHandoffAttempt(storageKey, key) {
    try {
        if (wx.getStorageSync(storageKey)?.key === key)
            wx.removeStorageSync(storageKey);
    }
    catch (_error) {
        console.warn('咨询重试记录暂时无法清除');
    }
}
function previewConsultation({ context, input }) {
    const { templateId, image, imageIndex, title } = context;
    const source = { templateId, image, title, number: imageIndex + 1, amount: '', summary: '', version: 0, adjusted: !!input };
    if (!(0, templateBudget_1.isTemplateBudgetContext)(context))
        return source;
    const form = input || (0, templateBudget_1.referenceInput)(context);
    const location = [form.province, form.city].filter(Boolean).join(' ');
    return {
        ...source,
        version: context.reference.version,
        amount: (0, buildingEstimate_1.formatYuan)((0, buildingEstimate_1.estimateTotalCost)(form, context.reference.rates).totalCost),
        summary: [location, `占地 ${form.footprintArea}㎡`, `地上 ${form.buildingArea}㎡`, form.floorCount + ' 层',
            form.basementType, form.roofType, form.facadeStyle, form.windowStandard].filter(Boolean).join(' · '),
    };
}
Page({
    designerRequest: null,
    designerRequestId: 0,
    templateConsultation: null,
    stopTemplateChannel: null,
    readerEntryToken: '',
    closeReaderEntry: null,
    consultationAccount: null,
    handoffPending: false,
    consultationClosed: false,
    handoffAttempt: null,
    _attachmentSequence: 0,
    silenceStage: 0,
    generalEntry: false,
    _aiRequestTask: null,
    _callbackResolve: null,
    data: {
        consultationAccountChanged: false,
        advisorWelcome: false,
        advisorIcon: (0, asset_1.resolveAssetPath)('/assets/smart-service-icon.png'),
        advisorFontSize: 16,
        advisorHint: '',
        receiptUncertain: false,
        receiptSummary: null,
        templatePreview: null,
        templateExpired: false,
        templateReceipt: 0,
        includeBudget: false,
        templatePending: false,
        preferredDesigner: null,
        designerPicker: false,
        designerList: [],
        designerKeyword: '',
        designerSearch: '',
        designerPage: 1,
        designerHasMore: false,
        designerLoading: false,
        designerError: '',
        sendIcon: (0, asset_1.resolveAssetPath)('/assets/icons/send-plane.svg'),
        sessionNo: '',
        source: 'home_mascot',
        consultationKind: 'design_consultation',
        sourceTaskNo: '',
        sourceImageIndex: 0,
        designerUserID: 0,
        reportID: '',
        inputText: '',
        replyAttachments: [],
        attachmentBusy: false,
        attachmentError: '',
        demandText: '',
        demandForm: { ...emptyDemandForm },
        demandFormVisible: false,
        demandStep: 1,
        demandSummary: '',
        demandSummaryVisible: false,
        styleReferenceList: [],
        styleReferenceLoading: false,
        selectedStyleReference: null,
        matchedStyleLabel: '',
        matchedStyleValue: '',
        styleReferenceEmptyText: '',
        styleReferenceTabs,
        scrollAnchorId: 'messageBottom',
        scrollIntoView: '',
        floorOptions,
        styleOptions,
        landStatusOptions,
        startTimeOptions,
        intentLevel: 'medium',
        messages: [],
        quickActions: welcomeActions,
        liveIntentHint: '',
        liveIntentType: '',
        liveIntentLevel: '',
        keyboardHeight: 0,
        consultationPlan: {
            visible: false,
            taskNo: '',
            prompt: '',
            imageUrl: '',
            summary: '',
        },
        submitting: false,
        contactPhoneConsent: false,
        /** AI 流式回复相关状态 */
        aiStreaming: false,
        aiStreamingMessageId: '',
        waitingFirstChunk: false,
        callbackEditorVisible: false,
        callbackPhoneLabel: '',
        callbackDate: '',
        callbackTime: '',
        callbackMinDate: callbackDateAfter(0, true).date,
        callbackMaxDate: callbackDateAfter(30).date,
        lastConsultation: null,
        handoffBusy: false,
        handoffSubmitting: false,
    },
    onLoad(options) {
        // 资料门禁换号时会在同一实例上先卸载再加载。旧请求仍持有该实例，
        // 让它保持关闭，由新页面生成会话，避免重用旧方案或设计师参数。
        if (this.consultationClosed) {
            this.setData({ consultationAccountChanged: true });
            this.reopenConsultation();
            return;
        }
        if (!this.ownsConsultation()) {
            this.resetChangedConsultation();
            return;
        }
        this.consultationAccount = currentConsultationAccount();
        const source = normalizeConsultationSource(options?.source);
        const consultationKind = options?.kind === 'support' ? 'support' : 'design_consultation';
        const designerUserID = Number(options?.designer_user_id);
        const reportID = String(options?.report_id || '').trim();
        if (source === 'template_budget') {
            this.setData({ source, consultationKind, sessionNo: buildSessionNo(), reportID, designerUserID: Number.isSafeInteger(designerUserID) && designerUserID > 0 ? designerUserID : 0, inputText: '我喜欢这套外观，想请设计师看看我家的地块是否适合。' });
            this.stopTemplateChannel = (0, templateBudget_1.receiveTemplateConsultation)(this, item => {
                if (!this.ownsConsultation())
                    return;
                this.templateConsultation = item;
                this.setData({ templateExpired: !item, templatePreview: item ? previewConsultation(item) : null, includeBudget: !!item?.input });
            });
            return;
        }
        const sourceTaskNo = String(options?.task_no || '');
        const requestedImageIndex = Number(options?.image_index ?? 0);
        const sourceImageIndex = Number.isSafeInteger(requestedImageIndex) && requestedImageIndex >= 0 && requestedImageIndex < 100 ? requestedImageIndex : 0;
        const consultationPlan = buildConsultationPlan(options || {});
        this.closeReaderEntry?.();
        this.closeReaderEntry = null;
        this.readerEntryToken = '';
        const content = consultationPlan.contentRef;
        if (source === 'content_reader' && content) {
            const opener = this.getOpenerEventChannel?.();
            let listening = true;
            const receive = (entry) => {
                if (listening && this.ownsConsultation() && entry?.contentId === content.contentId && entry.version === content.version &&
                    typeof entry.entryToken === 'string')
                    this.readerEntryToken = entry.entryToken;
            };
            if (opener?.on) {
                opener.on('readerConsultationEntry', receive);
                this.closeReaderEntry = () => {
                    listening = false;
                    opener.off?.('readerConsultationEntry', receive);
                    opener.emit?.('readerConsultationClosed');
                };
            }
        }
        const prompt = consultationPlan.prompt;
        const actionText = consultationPlan.actionText;
        const sessionNo = buildSessionNo();
        // Only a new, context-free building consultation can start at A01.
        const advisorWelcome = consultationKind !== 'support' &&
            (source === 'home_mascot' || source === 'my_service') &&
            !consultationPlan.visible && !consultationPlan.action && !actionText &&
            !designerUserID && !reportID && !options?.content_id && !options?.content_version && !options?.image_index;
        this.generalEntry = advisorWelcome;
        const messages = advisorWelcome ? [] : [{
                id: `${Date.now()}_welcome`,
                role: 'ai',
                content: consultationKind === 'support'
                    ? '你好，我是甲第灵光平台客服。充值到账、账号、报告和下载问题可以在这里描述，明确提交后工作人员会在站内回复。'
                    : sourceTaskNo
                        ? `你的方案已经生成。${actionText ? `你刚选择了“${actionText}”，` : ''}我可以继续帮你优化户型、外观和造价思路，也可以为你对接设计老师。`
                        : '你好，我是甲第灵光 AI 建房顾问。我可以用 1 分钟帮你生成户型参考、外观效果图和初步造价思路。请问你近期有自建房或翻建计划吗？',
            }];
        this.setData({
            sessionNo,
            source,
            consultationKind,
            replyAttachments: [],
            sourceTaskNo,
            sourceImageIndex,
            designerUserID: Number.isSafeInteger(designerUserID) && designerUserID > 0 ? designerUserID : 0,
            reportID,
            demandText: prompt,
            messages,
            advisorWelcome,
            advisorFontSize: advisorWelcome ? Math.max(16, Number(wx.getAppBaseInfo?.().fontSizeSetting) || 16) : 16,
            quickActions: consultationKind === 'support' ? supportActions : advisorWelcome ? welcomeActions : collectActions,
            consultationPlan,
        });
        if (this.consultationAccount.token) {
            const attempt = readStoredHandoffAttempt(handoffStorageKey(consultationKind, source, this.buildConsultationContext()));
            if (attempt) {
                this.leaveAdvisorWelcome();
                this.setData({ receiptUncertain: true });
            }
            if (attempt?.attachmentIDs.length) {
                this.setData({ replyAttachments: attempt.attachmentIDs.map(id => ({
                        local_id: id, attachment_id: id, tempFilePath: '', name: '咨询图片', status: 'ready', error: '',
                    })) });
            }
        }
        this.recordEvent('welcome_shown', {
            source,
            source_task_no: sourceTaskNo,
            has_plan: consultationPlan.visible,
            image_url: consultationPlan.imageUrl,
            action: consultationPlan.action,
            action_text: consultationPlan.actionText,
        });
        this.resetSilenceTimers();
    },
    onUnload() {
        this.consultationClosed = true;
        this._aiRequestTask?.abort?.();
        this._aiRequestTask = null;
        this.handoffAttempt = null;
        this._callbackResolve?.('');
        this._callbackResolve = null;
        this.cancelDesignerSearch();
        this.stopTemplateChannel?.();
        this.templateConsultation = null;
        this.closeReaderEntry?.();
        this.closeReaderEntry = null;
        this.readerEntryToken = '';
        this.clearSilenceTimers();
        const page = this;
        if (page._csScrollTimer) {
            clearTimeout(page._csScrollTimer);
        }
    },
    onHide() {
        this.clearSilenceTimers();
    },
    onShow() {
        if (!this.ownsConsultation()) {
            this.resetChangedConsultation();
            return;
        }
        if (this.data.sessionNo) {
            this.resetSilenceTimers();
        }
        void this.loadBusinessContactConsent();
    },
    ownsConsultation() {
        if (this.consultationClosed)
            return false;
        const previous = this.consultationAccount;
        if (!previous)
            return true;
        const current = currentConsultationAccount();
        if (previous.id && current.id)
            return previous.id === current.id;
        return previous.token === current.token;
    },
    resetChangedConsultation() {
        if (this.consultationClosed)
            return;
        this.consultationClosed = true;
        this._aiRequestTask?.abort?.();
        this._aiRequestTask = null;
        this._callbackResolve?.('');
        this._callbackResolve = null;
        this.handoffPending = false;
        this.cancelDesignerSearch();
        this.stopTemplateChannel?.();
        this.templateConsultation = null;
        this.closeReaderEntry?.();
        this.closeReaderEntry = null;
        this.readerEntryToken = '';
        this.clearSilenceTimers();
        this.setData({
            templatePreview: null, includeBudget: false, templateReceipt: 0,
            preferredDesigner: null, designerList: [], designerSearch: '', designerKeyword: '', designerPicker: false,
            consultationAccountChanged: true, sessionNo: '', source: 'home_mascot', sourceTaskNo: '',
            consultationKind: 'design_consultation', designerUserID: 0, reportID: '',
            messages: [], inputText: '', demandText: '', demandForm: { ...emptyDemandForm }, demandSummary: '',
            consultationPlan: buildConsultationPlan({}), contactPhoneConsent: false, selectedStyleReference: null,
            callbackEditorVisible: false, callbackPhoneLabel: '', lastConsultation: null, receiptUncertain: false, receiptSummary: null,
            aiStreaming: false, aiStreamingMessageId: '', waitingFirstChunk: false, keyboardHeight: 0,
            handoffBusy: false, handoffSubmitting: false, templatePending: false,
            advisorWelcome: false, advisorHint: '', quickActions: [],
            liveIntentHint: '', liveIntentType: '', liveIntentLevel: '',
            demandFormVisible: false, demandSummaryVisible: false, styleReferenceList: [],
            replyAttachments: [], attachmentBusy: false, attachmentError: '',
        });
        this.handoffAttempt = null;
        this.reopenConsultation();
    },
    reopenConsultation() {
        wx.redirectTo({ url: '/pages/customerservice/customerservice' });
    },
    clearSilenceTimers() {
        const page = this;
        if (page._csSilence30Timer) {
            clearTimeout(page._csSilence30Timer);
        }
        if (page._csSilence60Timer) {
            clearTimeout(page._csSilence60Timer);
        }
        page._csSilence30Timer = null;
        page._csSilence60Timer = null;
    },
    leaveAdvisorWelcome() {
        if (!this.data.advisorWelcome)
            return;
        this.clearSilenceTimers();
        this.setData({ advisorWelcome: false, advisorHint: '', quickActions: collectActions });
    },
    resetSilenceTimers() {
        this.clearSilenceTimers();
        if (!this.data.advisorWelcome || this.silenceStage >= 60)
            return;
        const page = this;
        const remind = (stage) => {
            if (!this.ownsConsultation() || !this.data.advisorWelcome || this.silenceStage >= stage ||
                this.data.inputText || this.data.keyboardHeight || this.data.replyAttachments.length ||
                this.handoffPending || this.data.aiStreaming || this.data.lastConsultation)
                return;
            this.silenceStage = stage;
            this.setData({ advisorHint: stage === 30
                    ? '准备动工了？选“近期准备建房”，从层数和风格开始。'
                    : '还没想好也可以先说说家里有几口人、平时怎么住。' });
            this.recordEvent('silence_remind_' + stage, { action: stage === 30 ? 'collect_requirement' : 'fuzzy' });
        };
        if (this.silenceStage < 30)
            page._csSilence30Timer = setTimeout(() => remind(30), 30000);
        page._csSilence60Timer = setTimeout(() => remind(60), 60000);
    },
    touchFlow() {
        if (!this.ownsConsultation()) {
            this.resetChangedConsultation();
            return false;
        }
        this.resetSilenceTimers();
        return true;
    },
    showDemandCollector(step = 1) {
        this.setData({
            demandFormVisible: true,
            demandStep: Math.min(4, Math.max(1, step)),
            demandSummaryVisible: false,
        });
        this.scrollToBottom();
    },
    closeDemandCollector() {
        if (this.touchFlow() === false)
            return;
        this.setData({ demandFormVisible: false });
    },
    onDemandStepNext() {
        if (this.touchFlow() === false)
            return;
        const nextStep = Number(this.data.demandStep || 1) + 1;
        if (nextStep > 4) {
            this.onSubmitDemandForm();
            return;
        }
        this.setData({ demandStep: nextStep });
    },
    onDemandStepPrev() {
        if (this.touchFlow() === false)
            return;
        const prevStep = Number(this.data.demandStep || 1) - 1;
        if (prevStep < 1) {
            this.setData({ demandFormVisible: false });
            return;
        }
        this.setData({ demandStep: prevStep });
    },
    onContinueDemandSupplement() {
        if (this.touchFlow() === false)
            return;
        this.showDemandCollector(1);
    },
    onPlanCardTap() {
        if (this.touchFlow() === false)
            return;
        const taskNo = String(this.data.consultationPlan?.taskNo || this.data.sourceTaskNo || '');
        if (!taskNo) {
            wx.showToast({ title: '暂无可查看的方案详情', icon: 'none' });
            return;
        }
        wx.navigateTo({
            url: '/pages/generatedetails/generatedetails?from_consultation=1',
            success: ({ eventChannel }) => {
                eventChannel?.once?.('requestConsultationPlan', () => {
                    eventChannel.emit('consultationPlan', this.ownsConsultation() ? taskNo : '');
                });
            },
            fail: () => wx.showToast({ title: '方案详情打开失败', icon: 'none' }),
        });
    },
    onDemandInput(e) {
        if (this.touchFlow() === false)
            return;
        const field = String(e.currentTarget.dataset.field || '');
        const value = String(e.detail.value || '');
        if (!field) {
            return;
        }
        this.setData({ [`demandForm.${field}`]: value });
    },
    onDemandOptionTap(e) {
        if (this.touchFlow() === false)
            return;
        const field = String(e.currentTarget.dataset.field || '');
        const value = String(e.currentTarget.dataset.value || '');
        if (!field) {
            return;
        }
        this.setData({ [`demandForm.${field}`]: value });
        if (field === 'style') {
            this.loadStyleReferences(value);
        }
    },
    onSubmitDemandForm() {
        if (this.touchFlow() === false)
            return;
        const form = this.data.demandForm;
        const summary = buildDemandFormSummary(form);
        if (!summary) {
            wx.showToast({ title: '先补充至少一项建房需求', icon: 'none' });
            return;
        }
        this.pushUserChoice(summary);
        this.pushAIMessage('需求已整理好。你可以先一键生成专属方案；如果想先了解预算或继续深化，下方可以了解造价或对接设计老师。');
        this.setData({
            intentLevel: form.startTime && form.startTime !== '先了解' ? 'high' : this.data.intentLevel,
            quickActions: collectActions,
            demandFormVisible: false,
            demandSummary: summary,
            demandSummaryVisible: true,
        });
        this.loadStyleReferences(form.style);
        this.scrollToBottom();
        this.recordEvent('structured_requirement_collected', {
            demand_form: form,
            summary,
        });
    },
    onInput(e) {
        if (this.touchFlow() === false)
            return;
        const inputText = String(e.detail.value || '');
        const intent = this.data.consultationKind === 'support'
            ? { hint: '', type: '', level: '' }
            : detectLiveIntent(inputText);
        this.setData({
            inputText,
            liveIntentHint: intent.hint,
            liveIntentType: intent.type,
            liveIntentLevel: intent.level,
        });
    },
    onComposerFocus() {
        if (this.touchFlow() === false)
            return;
    },
    onComposerBlur() {
        if (Number(this.data.keyboardHeight || 0) !== 0) {
            this.setData({ keyboardHeight: 0 });
        }
    },
    onKeyboardHeightChange(e) {
        const keyboardHeight = Number(e?.detail?.height || 0);
        const nextKeyboardHeight = Math.max(0, keyboardHeight);
        const currentKeyboardHeight = Number(this.data.keyboardHeight || 0);
        if (Math.abs(nextKeyboardHeight - currentKeyboardHeight) < 8) {
            return;
        }
        this.setData({ keyboardHeight: nextKeyboardHeight });
    },
    async uploadConsultationDraftAt(index, batch = false) {
        if (!this.ownsConsultation() || this.handoffPending)
            return false;
        const previous = this.data.replyAttachments[index];
        if (!previous || previous.status === 'ready' || (this.data.attachmentBusy && !batch) ||
            (previous.status === 'uploading' && !batch))
            return false;
        const token = String(wx.getStorageSync('token') || '');
        const current = () => this.ownsConsultation() && token === String(wx.getStorageSync('token') || '');
        const update = (value) => {
            const next = this.data.replyAttachments.slice();
            next[index] = { ...next[index], ...value };
            this.setData({ replyAttachments: next });
        };
        this.setData({ attachmentBusy: true, attachmentError: '' });
        update({ status: 'uploading', error: '' });
        try {
            const item = await consultationRequests.uploadConsultationAttachment(previous.tempFilePath);
            if (!current())
                return false;
            update({
                attachment_id: item.attachment_id, name: item.name || previous.name, mime_type: item.mime_type,
                file_size: item.file_size, width: item.width, height: item.height, sha256: item.sha256,
                status: 'ready', error: '',
            });
            return true;
        }
        catch (error) {
            if (!current())
                return false;
            update({ status: 'failed', error: error instanceof Error ? error.message : '图片上传失败，可点击重试' });
            this.setData({ attachmentError: error instanceof Error ? error.message : '图片上传失败，可点击重试' });
            return false;
        }
        finally {
            if (!batch && current())
                this.setData({ attachmentBusy: false });
        }
    },
    chooseConsultationAttachments() {
        if (!this.ownsConsultation() || this.handoffPending || this.data.attachmentBusy)
            return Promise.resolve();
        const token = String(wx.getStorageSync('token') || '');
        const current = () => this.ownsConsultation() && token === String(wx.getStorageSync('token') || '');
        const remaining = 9 - this.data.replyAttachments.length;
        if (remaining <= 0) {
            wx.showToast({ title: '每张咨询最多添加 9 张图片', icon: 'none' });
            return Promise.resolve();
        }
        return new Promise(resolve => {
            let settled = false;
            const finish = () => { if (!settled) {
                settled = true;
                resolve();
            } };
            try {
                wx.chooseMedia({
                    count: remaining,
                    mediaType: ['image'],
                    sizeType: ['original'],
                    sourceType: ['album', 'camera'],
                    success: async (result) => {
                        if (!current()) {
                            finish();
                            return;
                        }
                        const files = (Array.isArray(result.tempFiles) ? result.tempFiles : []).slice(0, remaining);
                        const next = this.data.replyAttachments.slice();
                        const additions = files.map(file => ({
                            local_id: `consultation_${Date.now()}_${++this._attachmentSequence}`,
                            tempFilePath: String(file.tempFilePath || ''), name: String(file.name || `咨询图片${next.length + 1}.jpg`),
                            status: 'uploading', error: '',
                        }));
                        this.setData({ replyAttachments: next.concat(additions), attachmentError: '', attachmentBusy: true });
                        for (let index = next.length; index < this.data.replyAttachments.length; index += 1) {
                            if (!current())
                                break;
                            const file = files[index - next.length];
                            if (!Number.isFinite(Number(file.size)) || Number(file.size) <= 0 || Number(file.size) > 10 * 1024 * 1024) {
                                const items = this.data.replyAttachments.slice();
                                items[index] = { ...items[index], status: 'failed', error: '请使用 10 MiB 以内的 JPG 或 PNG 图片' };
                                this.setData({ replyAttachments: items, attachmentError: items[index].error });
                                continue;
                            }
                            await this.uploadConsultationDraftAt(index, true);
                        }
                        if (current()) {
                            this.setData({ attachmentBusy: false });
                        }
                        finish();
                    },
                    fail: error => {
                        if (current() && !/cancel/i.test(String(error?.errMsg || ''))) {
                            this.setData({ attachmentError: '选图未完成，请重新选择图片' });
                        }
                        finish();
                    },
                });
            }
            catch (_error) {
                if (current())
                    this.setData({ attachmentError: '当前微信无法选图，请更新微信后重试' });
                finish();
            }
        });
    },
    onComposerAdd() {
        if (this.touchFlow() === false)
            return;
        return this.chooseConsultationAttachments();
    },
    retryConsultationAttachment(event) {
        const index = Number(event.currentTarget.dataset.index);
        if (!Number.isSafeInteger(index) || index < 0 || index >= this.data.replyAttachments.length)
            return Promise.resolve();
        return this.uploadConsultationDraftAt(index);
    },
    removeConsultationAttachment(event) {
        const index = Number(event.currentTarget.dataset.index);
        if (!this.ownsConsultation() || this.handoffPending || !Number.isSafeInteger(index) || index < 0 || index >= this.data.replyAttachments.length || this.data.attachmentBusy)
            return;
        const next = this.data.replyAttachments.slice();
        next.splice(index, 1);
        this.setData({ replyAttachments: next, attachmentError: '' });
    },
    onQuickAction(e) {
        if (this.touchFlow() === false)
            return;
        const key = String(e.currentTarget.dataset.key || '');
        if (e.currentTarget.dataset.welcome && !this.data.advisorWelcome)
            return;
        if (key === 'build' || key === 'browse' || key === 'fuzzy')
            this.leaveAdvisorWelcome();
        if (key === 'consultations') {
            this.openConsultation();
            return;
        }
        if (key === 'build') {
            this.pushUserChoice('近期准备建房');
            this.pushAIMessage('太好了，我会分几步帮你整理建房需求，先从层数和风格开始。');
            this.setData({ intentLevel: 'high', quickActions: collectActions });
            this.showDemandCollector(1);
            this.recordEvent('intent_classified', { intent_type: 'build', intent_level: 'high' });
            return;
        }
        if (key === 'browse') {
            this.pushUserChoice('先看看案例');
            this.recordEvent('guide_template', { intent_type: 'browse' });
            openTemplateSquare();
            return;
        }
        if (key === 'fuzzy') {
            this.pushUserChoice('还没想清楚');
            this.pushAIMessage('家里平时住几口人？有没有老人或小孩？先说说日常怎么住，我来帮你梳理需求。');
            this.setData({ intentLevel: 'medium', quickActions: collectActions });
            this.recordEvent('intent_classified', { intent_type: 'fuzzy', intent_level: 'medium' });
            return;
        }
        if (key === 'generate') {
            this.goGenerate();
            return;
        }
        if (key === 'cost') {
            this.pushUserChoice('了解造价');
            this.recordEvent('guide_cost', { from: 'collect_actions' });
            wx.navigateTo({
                url: '/pages/aicost/aicost',
                fail: () => wx.showToast({ title: '造价测算页面打开失败', icon: 'none' }),
            });
            return;
        }
        if (key === 'template') {
            this.recordEvent('guide_template', { from: 'collect_actions' });
            openTemplateSquare();
            return;
        }
        if (key === 'human') {
            this.handoffHuman();
        }
    },
    onSend() {
        if (this.touchFlow() === false)
            return;
        const text = String(this.data.inputText || '').trim();
        if (!text) {
            return;
        }
        if ((0, promptReview_1.blockUnsafeText)(text, { scene: 'chat' })) {
            return;
        }
        // 如果 AI 正在流式回复中，阻止重复发送
        if (this.data.aiStreaming) {
            return;
        }
        this.leaveAdvisorWelcome();
        const nextDemand = [this.data.demandText, text].filter(Boolean).join('；');
        const inferredStyle = this.data.consultationKind === 'support' ? '' : inferDemandStyle(text);
        const nextData = {
            inputText: '',
            demandText: nextDemand,
            quickActions: this.data.consultationKind === 'support' ? supportActions : collectActions,
            liveIntentHint: '',
            liveIntentType: '',
            liveIntentLevel: '',
        };
        if (inferredStyle) {
            nextData['demandForm.style'] = inferredStyle;
        }
        this.pushUserChoice(text);
        this.setData(nextData);
        if (inferredStyle) {
            this.loadStyleReferences(inferredStyle);
        }
        // 统一走后端意图识别流式接口
        void this.sendIntentStream(text);
    },
    buildCompleteDemandText() {
        const demandText = String(this.data.demandText || '').trim();
        const formSummary = buildDemandFormSummary(this.data.demandForm);
        if (!demandText) {
            return formSummary;
        }
        if (!formSummary || demandText.includes(formSummary)) {
            return demandText;
        }
        return [demandText, formSummary].join('；');
    },
    loadStyleReferences(style) {
        const matchedStyle = resolveStyleTemplateTab(style);
        if (!matchedStyle) {
            this.setData({
                styleReferenceList: [],
                styleReferenceLoading: false,
                selectedStyleReference: null,
                matchedStyleLabel: '',
                matchedStyleValue: '',
                styleReferenceEmptyText: '',
            });
            return;
        }
        const requestStyleValue = matchedStyle.value;
        this.setData({
            styleReferenceLoading: true,
            matchedStyleLabel: matchedStyle.label,
            matchedStyleValue: requestStyleValue,
            selectedStyleReference: null,
            styleReferenceEmptyText: '',
        });
        wx.request({
            url: `${API_BASE_URL}/api/v1/miniprogram/templates`,
            method: 'GET',
            data: {
                main_tab: 'style',
                sub_tab: requestStyleValue,
                page: 1,
                page_size: 8,
            },
            success: (res) => {
                if (!this.ownsConsultation() || String(this.data.matchedStyleValue || '') !== requestStyleValue) {
                    return;
                }
                const response = res.data || {};
                const list = Array.isArray(response?.data?.list) ? response.data.list : [];
                const styleReferenceList = list
                    .filter((item) => String(item.main_tab || '') === 'style' && String(item.sub_tab || '') === requestStyleValue)
                    .map((item) => {
                    const imageUrl = normalizeTemplateImageUrl(String(item.thumbnail || item.preview_url || ''));
                    return {
                        id: String(item.id || ''),
                        title: String(item.name || item.description || matchedStyle.label).trim() || matchedStyle.label,
                        imageUrl,
                        styleLabel: matchedStyle.label,
                        styleValue: requestStyleValue,
                        likeCount: Number(item.like_count || 0),
                    };
                })
                    .filter((item) => item.id && item.imageUrl)
                    .slice(0, 8);
                this.setData({
                    styleReferenceList,
                    selectedStyleReference: styleReferenceList[0] || null,
                    styleReferenceLoading: false,
                    styleReferenceEmptyText: styleReferenceList.length ? '' : '该风格暂无参考图，将按文字需求生成。',
                });
                this.recordEvent('style_reference_loaded', {
                    style,
                    sub_tab: requestStyleValue,
                    count: styleReferenceList.length,
                    order: 'like_count_desc',
                });
            },
            fail: () => {
                if (!this.ownsConsultation() || String(this.data.matchedStyleValue || '') !== requestStyleValue) {
                    return;
                }
                this.setData({
                    styleReferenceList: [],
                    selectedStyleReference: null,
                    styleReferenceLoading: false,
                    styleReferenceEmptyText: '参考图加载失败，将按文字需求生成。',
                });
            },
        });
    },
    onStyleReferenceTabTap(e) {
        if (this.touchFlow() === false)
            return;
        const value = String(e.currentTarget.dataset.value || '');
        const selectedTab = styleReferenceTabs.find((item) => item.value === value);
        if (!selectedTab) {
            return;
        }
        this.setData({ 'demandForm.style': selectedTab.label });
        this.loadStyleReferences(selectedTab.label);
    },
    onStyleReferenceTap(e) {
        if (this.touchFlow() === false)
            return;
        const id = String(e.currentTarget.dataset.id || '');
        const selected = this.data.styleReferenceList.find((item) => item.id === id);
        if (!selected) {
            return;
        }
        this.setData({ selectedStyleReference: selected });
        this.recordEvent('style_reference_selected', {
            template_id: selected.id,
            title: selected.title,
            image_url: selected.imageUrl,
            style_label: selected.styleLabel,
            style_value: selected.styleValue,
            like_count: selected.likeCount,
        });
    },
    goGenerate() {
        if (this.touchFlow() === false)
            return;
        const prompt = buildPromptFromText(this.buildCompleteDemandText() || this.data.inputText);
        const selectedReference = this.data.selectedStyleReference;
        const referenceImageUrl = String(selectedReference?.imageUrl || '').trim();
        const matchedStyleValue = String(this.data.matchedStyleValue || '');
        const hasStyleReferences = this.data.styleReferenceList.length > 0;
        if (matchedStyleValue && hasStyleReferences && (!selectedReference || !referenceImageUrl || selectedReference.styleValue !== matchedStyleValue)) {
            wx.showToast({ title: '请先选择当前风格下的参考图', icon: 'none' });
            return;
        }
        this.recordEvent('generate_click', {
            prompt,
            demand_form: this.data.demandForm,
            style_reference: selectedReference,
        });
        wx.navigateTo({
            url: '/pages/aigenerate/aigenerate?source=customer_style_reference&showSceneTabs=1&tab=exterior&from_consultation=1',
            success: ({ eventChannel }) => {
                // The destination may mount after an account change. It requests the
                // consultation only after its own listener and account guard are ready.
                eventChannel?.once?.('requestConsultationPrefill', () => {
                    eventChannel.emit('prefillGenerateData', this.ownsConsultation() ? {
                        prompt,
                        ...(referenceImageUrl ? {
                            reference_image_url: referenceImageUrl,
                            style_reference_mode: true,
                            style_reference_priority: 'high',
                            style_code: selectedReference?.styleValue || '',
                            style_label: selectedReference?.styleLabel || '',
                            reference_template_id: selectedReference?.id || '',
                        } : {}),
                    } : null);
                });
            },
            fail: () => wx.showToast({ title: '页面跳转失败', icon: 'none' }),
        });
    },
    openDesignerPicker() {
        if (!this.templateConsultation || !this.ownsConsultation() || this.handoffPending || this.data.templateReceipt)
            return;
        this.setData({ designerPicker: true });
        this.searchPreferredDesigner();
    },
    cancelDesignerSearch() {
        this.designerRequestId++;
        this.designerRequest?.abort();
        this.designerRequest = null;
    },
    closeDesignerPicker() {
        this.cancelDesignerSearch();
        this.setData({ designerPicker: false, designerLoading: false });
    },
    onDesignerKeyword(e) {
        this.setData({ designerKeyword: String(e.detail.value || '') });
    },
    searchPreferredDesigner() {
        this.loadDesigners(1, this.data.designerKeyword.trim());
    },
    changeDesignerPage(e) {
        const delta = Number(e.currentTarget.dataset.delta);
        if (delta !== 1 && delta !== -1 || delta > 0 && !this.data.designerHasMore)
            return;
        this.loadDesigners(this.data.designerPage + delta, this.data.designerSearch);
    },
    loadDesigners(page, keyword) {
        if (page < 1 || !this.data.designerPicker || !this.ownsConsultation() || this.data.designerLoading)
            return;
        const requestId = ++this.designerRequestId;
        const current = () => this.designerRequestId === requestId && this.ownsConsultation();
        this.setData({ designerLoading: true, designerList: [], designerError: '', designerHasMore: false });
        const fail = () => {
            if (current())
                this.setData({ designerLoading: false, designerError: '暂时无法读取名录，请重新搜索或由平台安排。' });
        };
        this.designerRequest = wx.request({
            url: API_BASE_URL + '/api/v1/miniprogram/designers',
            data: { keyword, page, page_size: 10 }, method: 'GET', timeout: 15000,
            success: res => {
                if (!current())
                    return;
                const body = res.data;
                if (res.statusCode !== 200 || body?.code !== 0 || !Array.isArray(body.data?.list))
                    return fail();
                const list = [];
                for (const row of body.data.list) {
                    const id = Number(row?.designer_user_id);
                    const name = String(row?.designer_name || '').trim();
                    if (Number.isSafeInteger(id) && id > 0 && name && row.designer_visible !== false) {
                        list.push({ id, name, title: [row.designer_region, row.designer_title].filter(Boolean).join(' · ') });
                    }
                }
                this.setData({ designerLoading: false, designerList: list, designerSearch: keyword, designerPage: page,
                    designerHasMore: page * 10 < Number(body.data.total) });
            },
            fail,
        });
    },
    choosePreferredDesigner(e) {
        if (!this.ownsConsultation() || !this.data.designerPicker)
            return;
        const id = Number(e.currentTarget.dataset.id);
        const selected = this.data.designerList.find(row => row.id === id);
        if (id !== 0 && !selected)
            return;
        this.setData({ preferredDesigner: selected || null });
        this.closeDesignerPicker();
    },
    viewPreferredDesigner(e) {
        const id = Number(e.currentTarget.dataset.id);
        if (this.data.designerList.some(row => row.id === id)) {
            wx.navigateTo({ url: '/pages/designerhome/designerhome?userId=' + id,
                fail: () => wx.showToast({ title: '打开设计师主页失败', icon: 'none' }) });
        }
    },
    toggleTemplateBudget() {
        if (!this.ownsConsultation() || this.handoffPending || this.data.templateReceipt || !this.data.templatePreview?.version)
            return;
        this.setData({ includeBudget: !this.data.includeBudget });
    },
    returnToTemplate() {
        wx.navigateBack({ fail: () => wx.switchTab({ url: '/pages/template/template' }) });
    },
    async handoffHuman() {
        if (this.handoffPending || !this.ownsConsultation())
            return;
        const fromTemplate = this.data.source === 'template_budget';
        if (fromTemplate) {
            if (!this.templateConsultation || this.data.templateReceipt || this.data.designerPicker)
                return;
            const question = this.data.inputText.trim();
            if (!question || question.length > 300) {
                wx.showToast({ title: '请填写 1 至 300 字的问题', icon: 'none' });
                return;
            }
            if ((0, promptReview_1.blockUnsafeText)(question, { scene: 'chat' }))
                return;
        }
        if (!this.consultationAttachmentsReady())
            return;
        const account = wx.getStorageSync('token');
        if (!account) {
            wx.showToast({ title: '请先登录后咨询', icon: 'none' });
            return;
        }
        const current = () => this.ownsConsultation() && account === wx.getStorageSync('token');
        this.handoffPending = true;
        if (fromTemplate)
            this.setData({ templatePending: true });
        this.setData({ handoffBusy: true });
        try {
            const method = await chooseConsultationMethod();
            if (!method || !current())
                return;
            if (method === 'account_phone' && (!await this.ensureBusinessContactConsent(current) || !current()))
                return;
            const phone = method === 'provided_phone' ? await requestCallbackPhone() : undefined;
            if (!current() || (method === 'provided_phone' && !phone))
                return;
            const callbackDueAt = method === 'online' ? '' : await this.selectCallbackTime(current, phone);
            if (!current() || (method !== 'online' && !callbackDueAt))
                return;
            if (this.touchFlow() === false)
                return;
            // 只在本次页面内回显提交时的内容，不把原文、号码写进恢复记录。
            const summary = {
                question: this.buildConsultationQuestion(),
                contact: method === 'online' ? '仅在线咨询' : method === 'account_phone' ? '账号手机号回电' : '本次号码回电',
                images: this.data.replyAttachments.length,
            };
            try {
                this.setData({ handoffSubmitting: true });
                const saved = await this.createLead('handoff_human', {
                    contactMethod: method,
                    phone,
                    callbackDueAt,
                });
                if (!saved?.id || !saved?.consultation_no)
                    throw new Error('提交回执缺少咨询编号');
                if (!current())
                    return;
                const lastConsultation = { id: Number(saved.id), consultation_no: String(saved.consultation_no) };
                this.handoffAttempt = null;
                this.leaveAdvisorWelcome();
                this.setData({
                    lastConsultation, receiptUncertain: false, receiptSummary: null,
                    ...(fromTemplate ? { templateReceipt: lastConsultation.id } : {}),
                });
                this.recordEvent('human_handoff_submitted', {
                    consultation_id: lastConsultation.id,
                    consultation_no: lastConsultation.consultation_no,
                    source_task_no: this.data.sourceTaskNo,
                });
                this.promptNicknameIfMissing();
                wx.showToast({ title: `咨询已提交，编号 ${lastConsultation.consultation_no}`, icon: 'none' });
                wx.showModal({
                    confirmColor: '#744125',
                    cancelColor: '#5f564e',
                    title: '咨询已提交',
                    content: `编号 ${lastConsultation.consultation_no}。工作人员会在“我的咨询”中回复，你可以随时查看处理进度。`,
                    confirmText: '我的咨询',
                    cancelText: '留在此页',
                    success: result => {
                        if (result.confirm && this.ownsConsultation())
                            this.openConsultation(lastConsultation.id);
                    },
                });
            }
            catch (error) {
                const status = getErrorStatusCode(error);
                if (!current())
                    return;
                console.warn('提交站内咨询失败', status);
                const uncertain = status === 0 || status === 409 || status >= 500;
                if (uncertain && !fromTemplate) {
                    this.leaveAdvisorWelcome();
                    this.setData({ receiptUncertain: true, receiptSummary: summary });
                }
                if (typeof wx.showModal !== 'function') {
                    wx.showToast({ title: uncertain ? '提交结果待核对' : '咨询未提交，请重试', icon: 'none' });
                    return;
                }
                wx.showModal({
                    confirmColor: '#744125',
                    cancelColor: '#5f564e',
                    title: uncertain ? '提交结果待核对' : (method === 'online' ? '咨询未提交' : '回电请求未提交'),
                    content: status === 401 ? '登录已失效，请重新登录后再提交。'
                        : uncertain ? '此咨询可能已经保存。请先到“我的咨询”核对，避免重复提交。'
                            : status === 400 && error instanceof Error && error.message.includes('手机号')
                                ? error.message + '。可以改填本次号码或选择仅在线咨询。'
                                : error instanceof Error && error.message
                                    ? error.message + '。本次没有显示提交成功，可返回重试。'
                                    : '本次没有显示提交成功，可返回重试。',
                    confirmText: uncertain ? '核对原单' : '知道了',
                    cancelText: uncertain ? '稍后核对' : '返回重试',
                    success: result => {
                        if (uncertain && result.confirm && this.ownsConsultation())
                            this.openConsultation(0);
                    },
                });
            }
        }
        finally {
            this.handoffPending = false;
            if (this.ownsConsultation())
                this.setData({ handoffBusy: false });
            if (fromTemplate && this.ownsConsultation())
                this.setData({ templatePending: false });
            if (this._callbackResolve) {
                this._callbackResolve('');
                this._callbackResolve = null;
            }
            if (this.ownsConsultation())
                this.setData({ handoffSubmitting: false });
            if (this.ownsConsultation())
                this.setData({ callbackEditorVisible: false, callbackPhoneLabel: '' });
        }
    },
    selectCallbackTime(current, phone) {
        const next = callbackDateAfter(0, true);
        this.setData({
            callbackEditorVisible: true,
            callbackPhoneLabel: phone ? `本次填写 · ${phone.slice(0, 3)} **** ${phone.slice(-4)}` : '账号绑定手机号',
            callbackDate: this.data.callbackDate || next.date,
            callbackTime: this.data.callbackTime || next.time,
        });
        return new Promise(resolve => {
            this._callbackResolve = value => {
                this._callbackResolve = null;
                if (!current()) {
                    resolve('');
                    return;
                }
                this.setData({ callbackEditorVisible: false, callbackPhoneLabel: '' });
                resolve(value);
            };
        });
    },
    onCallbackDateChange(event) {
        this.setData({ callbackDate: String(event.detail.value || '') });
    },
    onCallbackTimeChange(event) {
        this.setData({ callbackTime: String(event.detail.value || '') });
    },
    confirmCallbackTime() {
        const dueAt = callbackDueAt(this.data.callbackDate, this.data.callbackTime);
        if (!dueAt) {
            wx.showToast({ title: '请选择 5 分钟后、30 天内的回电时间', icon: 'none' });
            return;
        }
        this._callbackResolve?.(dueAt);
    },
    cancelCallbackTime() {
        this._callbackResolve?.('');
    },
    backToAdvisor() {
        if (this.data.callbackEditorVisible)
            this.cancelCallbackTime();
        else
            this.setData({ receiptSummary: null });
    },
    openConsultationList() {
        this.openConsultation(0);
    },
    openConsultation(id) {
        if (!this.ownsConsultation())
            return;
        const consultationID = typeof id === 'number' ? id : Number(this.data.lastConsultation?.id || 0);
        const url = consultationID > 0
            ? `/pages/customerservice/requests/requests?id=${consultationID}`
            : '/pages/customerservice/requests/requests';
        wx.navigateTo({ url, fail: () => wx.showToast({ title: '咨询记录打开失败', icon: 'none' }) });
    },
    buildConsultationQuestion() {
        const demand = this.buildCompleteDemandText();
        if (this.data.source === 'template_budget')
            return String(this.data.inputText || '').trim();
        if (this.data.source === 'content_reader') {
            return String(this.data.inputText || demand || '咨询此版本').trim();
        }
        const input = String(this.data.inputText || '').trim();
        if (this.data.replyAttachments.length && input && demand && input !== demand)
            return [demand, input].join('；');
        return String(demand || input || '请求平台顾问协助').trim();
    },
    buildConsultationContext() {
        const plan = (this.data.consultationPlan || {});
        const context = {};
        if (plan.contentRef) {
            context.content_id = plan.contentRef.contentId;
            context.content_version = plan.contentRef.version;
        }
        if (this.data.sourceTaskNo)
            context.source_task_no = this.data.sourceTaskNo;
        if (this.data.designerUserID > 0)
            context.designer_user_id = this.data.designerUserID;
        if (this.data.reportID)
            context.report_id = this.data.reportID;
        if (this.data.source === 'generated_details') {
            context.source_url = this.data.consultationPlan?.imageUrl || '';
            context.image_index = this.data.sourceImageIndex;
            context.title = this.data.consultationPlan?.actionText || '生成方案咨询';
        }
        if (this.data.source === 'template_budget' && this.templateConsultation) {
            const { context: template, input } = this.templateConsultation;
            context.template_id = template.templateId;
            context.image_index = template.imageIndex;
            context.source_url = template.image;
            context.title = `第 ${template.imageIndex + 1} 张公开效果图`;
            if (this.data.includeBudget && (0, templateBudget_1.isTemplateBudgetContext)(template)) {
                context.budget_version = template.reference.version;
                const form = input || (0, templateBudget_1.referenceInput)(template);
                context.input = {
                    footprintArea: form.footprintArea, buildingArea: form.buildingArea, floorCount: form.floorCount,
                    foundationType: form.foundationType, structureType: form.structureType, basementType: form.basementType,
                    roofType: form.roofType, facadeStyle: form.facadeStyle, windowStandard: form.windowStandard,
                    ...(form.province ? { province: form.province } : {}), ...(form.city ? { city: form.city } : {}),
                };
                const budgetParts = [
                    `地区 ${[form.province, form.city].filter(Boolean).join(' ') || '未填写'}`,
                    `占地 ${form.footprintArea}㎡`, `地上 ${form.buildingArea}㎡`, `${form.floorCount} 层`,
                    form.basementType, form.roofType, form.facadeStyle, form.windowStandard,
                ].filter(Boolean);
                context.title += '；客户确认的预算条件：' + budgetParts.join('，');
            }
            if (this.data.preferredDesigner)
                context.designer_user_id = this.data.preferredDesigner.id;
        }
        return context;
    },
    consultationAttachmentsReady() {
        const attachments = this.data.replyAttachments;
        if (this.data.attachmentBusy || attachments.some(item => item.status === 'uploading')) {
            wx.showToast({ title: '图片还在上传，请稍候', icon: 'none' });
            return false;
        }
        if (attachments.some(item => item.status === 'failed')) {
            wx.showToast({ title: '请先重试或移除上传失败的图片', icon: 'none' });
            return false;
        }
        return true;
    },
    async createLead(reason, options = {}) {
        if (!this.ownsConsultation())
            return;
        if (reason !== 'handoff_human')
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            if (!options.silent) {
                wx.showToast({ title: '请先登录后提交咨询', icon: 'none' });
            }
            return;
        }
        const contactMethod = options.contactMethod || 'online';
        if (contactMethod !== 'online' && !options.callbackDueAt) {
            throw Object.assign(new Error('请先确认回电时间'), { statusCode: 400 });
        }
        if (this.data.source === 'template_budget' && (!this.templateConsultation || this.data.templateReceipt))
            return;
        const attachmentIDs = this.data.replyAttachments.map(item => item.attachment_id || '');
        if (this.data.attachmentBusy || this.data.replyAttachments.some(item => item.status !== 'ready' || !item.attachment_id)) {
            throw Object.assign(new Error('请先完成或移除未上传成功的咨询图片'), { statusCode: 400 });
        }
        const question = this.buildConsultationQuestion();
        if (!question || question.length > 4000) {
            throw Object.assign(new Error('请填写 1 至 4000 字的咨询内容'), { statusCode: 400 });
        }
        const context = this.buildConsultationContext();
        const body = {
            idempotency_key: '',
            kind: this.data.consultationKind || 'design_consultation',
            source: this.data.source,
            question,
            context,
            session_no: this.data.sessionNo,
            ...(attachmentIDs.length ? { attachments: attachmentIDs } : {}),
            contact_method: contactMethod,
            ...(contactMethod === 'provided_phone' ? { phone: String(options.phone || '').trim() } : {}),
            contact_consent: contactMethod !== 'online',
            ...(contactMethod !== 'online' ? { callback_due_at: options.callbackDueAt } : {}),
        };
        const { source: _source, session_no: _sessionNo, ...semanticBody } = body;
        const fingerprint = consultationDigest(semanticBody);
        const storageKey = handoffStorageKey(body.kind, body.source, context);
        const current = this.handoffAttempt;
        const saved = current?.storageKey === storageKey && current.fingerprint === fingerprint ? current : readStoredHandoffAttempt(storageKey);
        const attempt = saved?.fingerprint === fingerprint && saved.expiresAt > Date.now() ? saved : {
            fingerprint, key: consultationRequests.consultationKey('request'),
            source: body.source, sessionNo: body.session_no || '', attachmentIDs,
            expiresAt: Date.now() + 24 * 60 * 60 * 1000,
        };
        this.handoffAttempt = { ...attempt, storageKey };
        saveStoredHandoffAttempt(storageKey, attempt);
        body.source = attempt.source;
        body.session_no = attempt.sessionNo;
        body.idempotency_key = attempt.key;
        let result;
        try {
            result = await this.postCustomerService(consultationRequests.BASE, body);
        }
        catch (error) {
            // A rejected new request cannot prove the outcome of an earlier attempt.
            const status = getErrorStatusCode(error);
            if ([400, 401, 403, 404, 413, 422].includes(status) && saved?.key !== attempt.key) {
                if (readStoredHandoffAttempt(storageKey)?.key === attempt.key) {
                    if (saved)
                        saveStoredHandoffAttempt(storageKey, saved);
                    else
                        clearStoredHandoffAttempt(storageKey, attempt.key);
                }
                if (this.handoffAttempt?.key === attempt.key)
                    this.handoffAttempt = null;
            }
            throw error;
        }
        if (!result?.id || !result?.consultation_no) {
            throw Object.assign(new Error('提交回执缺少咨询编号'), { statusCode: 503 });
        }
        clearStoredHandoffAttempt(storageKey, attempt.key);
        if (this.handoffAttempt?.key === attempt.key) {
            this.handoffAttempt = null;
            if (this.ownsConsultation())
                this.setData({ replyAttachments: [], attachmentError: '' });
        }
        return result;
    },
    async loadBusinessContactConsent() {
        const account = wx.getStorageSync('token');
        if (!account) {
            this.setData({ contactPhoneConsent: false });
            return false;
        }
        try {
            const result = await this.postCustomerService('/api/v1/miniprogram/customer-service/contact-consent', {}, 'GET');
            if (this.consultationClosed || account !== wx.getStorageSync('token'))
                return false;
            const accepted = result?.accepted === true && result?.purpose === BUSINESS_CONTACT_CONSENT_PURPOSE && result?.version === BUSINESS_CONTACT_CONSENT_VERSION;
            this.setData({ contactPhoneConsent: accepted });
            return accepted;
        }
        catch (_error) {
            if (!this.consultationClosed && account === wx.getStorageSync('token'))
                this.setData({ contactPhoneConsent: false });
            return false;
        }
    },
    async ensureBusinessContactConsent(current) {
        if (typeof wx.showModal !== 'function')
            return false;
        const accepted = await new Promise((resolve) => {
            wx.showModal({
                cancelColor: '#5f564e',
                title: '确认本次使用账号手机号',
                content: '平台工作人员仅可就本次咨询使用账号绑定手机号回电。本次确认不会开启长期业务联系授权。选好时间并成功提交后才会生效，可在“我的咨询”撤回。',
                confirmText: '确认回电',
                confirmColor: '#744125',
                cancelText: '返回重选',
                success: result => resolve(result.confirm === true),
                fail: () => resolve(false),
            });
        });
        return accepted && current();
    },
    openContactSettings() {
        if (this.ownsConsultation())
            wx.navigateTo({ url: '/pages/settings/settings?tab=contact' });
    },
    promptNicknameIfMissing() {
        const select = this.selectComponent;
        if (typeof select !== 'function')
            return;
        const guard = select.call(this, '#nicknameGuard');
        if (!guard || typeof guard.checkAndShow !== 'function')
            return;
        void guard.checkAndShow({ required: true });
    },
    async recordEvent(eventType, payload = {}) {
        if (!this.ownsConsultation())
            return;
        const token = wx.getStorageSync('token');
        const anonymous = !token && eventType === 'welcome_shown';
        if (!token && !anonymous) {
            return;
        }
        const apiPath = anonymous ? '/api/v1/miniprogram/customer-service/events/anonymous' : '/api/v1/miniprogram/customer-service/events';
        const body = {
            session_no: this.data.sessionNo,
            event_type: eventType,
            source: this.data.source,
            source_task_no: this.data.sourceTaskNo,
            intent_level: this.data.intentLevel,
            demand_summary: this.buildCompleteDemandText(),
            payload,
        };
        try {
            if (anonymous) {
                await this.postCustomerServiceAnonymous(apiPath, body);
            }
            else {
                await this.postCustomerService(apiPath, body);
            }
        }
        catch (error) {
            if (getErrorStatusCode(error) === 404) {
                return;
            }
            console.warn('记录智能客服事件失败', error);
        }
    },
    postCustomerServiceAnonymous(apiPath, body) {
        return new Promise((resolve, reject) => {
            wx.request({
                url: `${API_BASE_URL}${apiPath}`,
                method: 'POST',
                data: body,
                header: {
                    'Content-Type': 'application/json',
                },
                success: (res) => {
                    const data = res.data || {};
                    if (res.statusCode === 200 && data.code === 0) {
                        resolve(data.data);
                        return;
                    }
                    const requestError = new Error(data.msg || '智能客服请求失败');
                    requestError.statusCode = res.statusCode;
                    reject(requestError);
                },
                fail: reject,
            });
        });
    },
    postCustomerService(apiPath, body, method = 'POST') {
        if (!this.ownsConsultation())
            return Promise.reject(new Error('咨询账号已变更'));
        return new Promise((resolve, reject) => {
            const token = wx.getStorageSync('token');
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, deviceID);
            wx.request({
                url: `${API_BASE_URL}${apiPath}`,
                method,
                timeout: 15000,
                header: require('../../utils/tracking/consultation').optionalConsultationHeaders(apiPath, {
                    ...(0, parameter_1.paramsToHeaders)(params),
                    'Content-Type': 'application/json',
                }, this.data.source === 'content_reader' ? this.readerEntryToken || '' : undefined),
                data: body,
                success: (res) => {
                    const data = res.data || {};
                    if (res.statusCode === 200 && data.code === 0) {
                        resolve(data.data);
                        return;
                    }
                    const requestError = new Error(data.msg || (res.statusCode === 404 ? '智能客服接口未部署' : '智能客服请求失败'));
                    requestError.statusCode = res.statusCode;
                    reject(requestError);
                },
                fail: reject,
            });
        });
    },
    // ==================== AI 大模型流式回复 ====================
    /**
     * 构建注入到 system prompt 的用户上下文
     */
    buildUserContext() {
        const form = this.data.demandForm;
        const parts = [];
        if (form.floors)
            parts.push(`层数：${form.floors}`);
        if (form.style)
            parts.push(`风格偏好：${form.style}`);
        if (form.landWidth)
            parts.push(`面宽：${form.landWidth}米`);
        if (form.landDepth)
            parts.push(`进深：${form.landDepth}米`);
        if (form.rooms)
            parts.push(`房间功能：${form.rooms}`);
        if (form.region)
            parts.push(`地区：${form.region}`);
        if (form.hasLand)
            parts.push(`宅基地状态：${form.hasLand}`);
        if (form.startTime)
            parts.push(`计划动工：${form.startTime}`);
        const demandText = String(this.data.demandText || '').trim();
        if (demandText)
            parts.push(`累积需求描述：${demandText}`);
        if (this.data.sourceTaskNo)
            parts.push(`已关联方案任务号：${this.data.sourceTaskNo}`);
        return parts.length > 0 ? parts.join('\n') : '用户尚未填写具体建房需求';
    },
    /**
     * 调用后端意图识别流式接口，根据返回的意图类型执行对应路由。
     * SSE 的 UTF-8 与跨块 JSON 统一由 ai-stream 处理。
     */
    async sendIntentStream(text) {
        if (!this.ownsConsultation() || this.data.aiStreaming)
            return;
        if ((0, promptReview_1.blockUnsafeText)(text, { scene: 'chat' }))
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            this.pushAIMessage('请先登录后再继续咨询，登录后我可以更好地为你服务。');
            return;
        }
        const requestBody = {
            text,
            session_no: this.data.sessionNo || '',
            demand_context: this.buildCompleteDemandText(),
        };
        const aiMessageId = `${Date.now()}_intent_stream`;
        const aiMessage = { id: aiMessageId, role: 'ai', content: '' };
        this.setData({
            messages: this.data.messages.concat([aiMessage]),
            aiStreaming: true,
            aiStreamingMessageId: aiMessageId,
            waitingFirstChunk: true,
        });
        this.scrollToBottom();
        let fullContent = '';
        let intentHandled = false;
        let streamAction = false;
        let lastGuideAction = '';
        const finish = () => {
            if (!this.ownsConsultation())
                return;
            this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
        };
        this._aiRequestTask = startAIStream({
            path: INTENT_STREAM_PATH,
            requestBody,
            onEvent: (data) => {
                if (!this.ownsConsultation())
                    return false;
                if (data.type === 'intent') {
                    intentHandled = true;
                    this.recordEvent('intent_classified', {
                        intent_type: data.intent_type,
                        intent_level: data.intent_level,
                        guide_action: data.guide_action,
                        user_text: text,
                    });
                    this.setData({ intentLevel: data.intent_level || this.data.intentLevel });
                    if (data.guide_action)
                        lastGuideAction = data.guide_action;
                    if (data.intent_type === 'handoff_human') {
                        streamAction = true;
                        if (this.generalEntry && data.service_kind === 'support') {
                            this.setData({ consultationKind: 'support', quickActions: supportActions });
                        }
                        this.updateStreamingMessage(aiMessageId, this.data.consultationKind === 'support'
                            ? '请确认联系方式，提交后工作人员会在“我的咨询”中回复。'
                            : '这个问题涉及造价、施工落地或方案深化。确认联系方式后，我会为你提交给平台设计老师。');
                        this.setData({ demandFormVisible: false });
                        finish();
                        void this.handoffHuman();
                        return false;
                    }
                    if (this.data.consultationKind === 'support' &&
                        (data.intent_type === 'guide_generate' || data.intent_type === 'guide_template')) {
                        streamAction = true;
                        this.updateStreamingMessage(aiMessageId, '请补充遇到的问题，也可以选择“提交售后或账号问题”联系工作人员。');
                        finish();
                        return false;
                    }
                    if (data.intent_type === 'guide_generate') {
                        streamAction = true;
                        this.updateStreamingMessage(aiMessageId, '收到你的建房需求，我来帮你整理具体信息，生成贴合你需求的方案。');
                        finish();
                        this.showDemandCollector(1);
                        return false;
                    }
                    if (data.intent_type === 'guide_template') {
                        streamAction = true;
                        this.updateStreamingMessage(aiMessageId, '帮你跳转到模板广场，里面有真实建房案例可以参考。');
                        finish();
                        openTemplateSquare();
                        return false;
                    }
                    if (data.intent_type === 'chat') {
                        streamAction = true;
                        finish();
                        this.removeStreamingMessage(aiMessageId);
                        void this.sendAIChatMessage(text);
                        return false;
                    }
                    return true;
                }
                if (data.type === 'content' && data.content) {
                    fullContent += data.content;
                    if (this.data.waitingFirstChunk)
                        this.setData({ waitingFirstChunk: false });
                    this.updateStreamingMessage(aiMessageId, fullContent);
                }
                return true;
            },
            onDone: () => {
                if (!this.ownsConsultation())
                    return;
                finish();
                if (!streamAction && intentHandled)
                    this.executeGuideAction(lastGuideAction);
            },
            onError: (message, status) => {
                if (!this.ownsConsultation())
                    return;
                finish();
                if (!intentHandled && !streamAction) {
                    this.removeStreamingMessage(aiMessageId);
                    void this.sendAIChatMessage(text);
                    return;
                }
                if (!streamAction) {
                    this.updateStreamingMessage(aiMessageId, status === 401 ? '登录已失效，请重新登录后再咨询。' : message || '暂时无法回复，请稍后重试。');
                }
            },
        });
    },
    /**
     * 根据引导动作执行对应操作
     */
    executeGuideAction(action) {
        if (this.data.consultationKind === 'support')
            return;
        switch (action) {
            case 'collect':
                this.showDemandCollector(1);
                break;
            case 'generate':
                // 不自动跳转，仅展示回复
                break;
            case 'cost':
                // 不自动跳转，仅展示回复
                break;
            case 'human':
                // 不自动转人工，仅展示回复（用户可手动点击）
                break;
            case 'template':
                // 不自动跳转，仅展示回复
                break;
            default:
                break;
        }
    },
    /**
     * 移除流式占位消息（用于兜底切换到其他流）
     */
    removeStreamingMessage(messageId) {
        const messages = this.data.messages.filter((msg) => msg.id !== messageId);
        this.setData({ messages });
    },
    /**
     * 客服专用免费 AI 回复。人工咨询已经接手时停止自动回答。
     */
    async sendAIChatMessage(text) {
        if (!this.ownsConsultation() || this.data.aiStreaming)
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            this.pushAIMessage('请先登录后再继续咨询。');
            return;
        }
        const history = this.data.messages
            .filter((msg) => msg.role === 'user' || msg.role === 'ai')
            .map((msg) => ({ role: msg.role === 'user' ? 'user' : 'assistant', content: msg.content }));
        const last = history[history.length - 1];
        const dedupedHistory = last?.role === 'user' && last.content === text ? history.slice(0, -1) : history;
        const messages = [...dedupedHistory.slice(-15), { role: 'user', content: text }];
        const systemPrompt = CUSTOMER_SERVICE_SYSTEM_PROMPT.replace('{user_context}', this.buildUserContext());
        const aiMessageId = `${Date.now()}_ai_stream`;
        const aiMessage = { id: aiMessageId, role: 'ai', content: '' };
        this.setData({
            messages: this.data.messages.concat([aiMessage]),
            aiStreaming: true,
            aiStreamingMessageId: aiMessageId,
            waitingFirstChunk: true,
        });
        this.scrollToBottom();
        this.recordEvent('ai_chat_fallback', { user_text: text });
        let fullContent = '';
        let activeHandoff = false;
        const finish = () => {
            if (!this.ownsConsultation())
                return;
            this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
        };
        this._aiRequestTask = startAIStream({
            path: CUSTOMER_SERVICE_CHAT_PATH,
            messages,
            systemPrompt,
            sessionNo: this.data.sessionNo || '',
            onEvent: (data) => {
                if (!this.ownsConsultation())
                    return false;
                if (data.type === 'handoff_active') {
                    activeHandoff = true;
                    const consultationID = Number(data.consultation_id);
                    this.updateStreamingMessage(aiMessageId, data.content || '你已提交人工咨询，请前往“我的咨询”查看工作人员回复。');
                    finish();
                    if (Number.isSafeInteger(consultationID) && consultationID > 0) {
                        wx.showModal({
                            confirmColor: '#744125',
                            cancelColor: '#5f564e',
                            title: '人工咨询正在处理',
                            content: '自动回答已停止。工作人员会在原咨询中回复，请前往“我的咨询”查看进度。',
                            confirmText: '查看咨询',
                            cancelText: '稍后查看',
                            success: result => {
                                if (result.confirm && this.ownsConsultation())
                                    this.openConsultation(consultationID);
                            },
                        });
                    }
                    return false;
                }
                if (data.type === 'content' && data.content) {
                    fullContent += data.content;
                    if (this.data.waitingFirstChunk)
                        this.setData({ waitingFirstChunk: false });
                    this.updateStreamingMessage(aiMessageId, fullContent);
                }
                return true;
            },
            onDone: () => {
                if (!this.ownsConsultation())
                    return;
                finish();
                if (!activeHandoff && !fullContent) {
                    this.updateStreamingMessage(aiMessageId, '暂时没有收到完整回复，请稍后重试。');
                }
            },
            onError: (message, status) => {
                if (!this.ownsConsultation())
                    return;
                finish();
                this.updateStreamingMessage(aiMessageId, status === 401
                    ? '登录已失效，请重新登录后再咨询。'
                    : message || '网络不太稳定，暂时无法回复，请稍后重试。');
            },
        });
    },
    /**
     * 更新流式消息内容（按 messageId 定位）
     */
    updateStreamingMessage(messageId, content) {
        const messages = this.data.messages.map((msg) => {
            if (msg.id === messageId) {
                return { ...msg, content };
            }
            return msg;
        });
        this.setData({ messages });
        this.scrollToBottom();
    },
    // ==================== 基础消息方法 ====================
    pushUserChoice(content) {
        this.addMessage('user', content);
    },
    pushAIMessage(content) {
        this.addMessage('ai', content);
    },
    addMessage(role, content) {
        const messages = this.data.messages.concat([{ id: `${Date.now()}_${messagesLength(this.data.messages)}`, role, content }]);
        this.setData({ messages });
        this.scrollToBottom();
    },
    scrollToBottom() {
        const page = this;
        if (page._csScrollTimer) {
            clearTimeout(page._csScrollTimer);
        }
        const scrollAnchorId = `messageBottom${Date.now()}`;
        this.setData({ scrollAnchorId, scrollIntoView: '' });
        page._csScrollTimer = setTimeout(() => {
            this.setData({ scrollIntoView: scrollAnchorId });
        }, 50);
    },
    noop() { },
});
function messagesLength(messages) {
    return Array.isArray(messages) ? messages.length : 0;
}
