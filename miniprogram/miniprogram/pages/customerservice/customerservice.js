"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const buildingEstimate_1 = require("../../utils/buildingEstimate");
const templateBudget_1 = require("../../utils/templateBudget");
const asset_1 = require("../../utils/asset");
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const promptReview_1 = require("../../utils/promptReview");
const enterpriseWechat_1 = require("../../utils/enterpriseWechat");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const BUSINESS_CONTACT_CONSENT_PURPOSE = 'use_bound_phone_for_business_contact';
const BUSINESS_CONTACT_CONSENT_VERSION = 'phone_contact_v1';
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
        itemList: ['提交需求，仅在线咨询', '使用账号手机号，请平台顾问回电', '填写本次回电号码'],
        success: result => resolve(methods[result.tapIndex]),
        fail: () => resolve(undefined),
    }));
}
function requestCallbackPhone() {
    return new Promise(resolve => wx.showModal({
        title: '留给平台顾问的回电号码',
        editable: true,
        placeholderText: '输入手机号，供顾问就这次需求回电',
        confirmText: '提交',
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
    { key: 'build', label: '近期准备建房', desc: '整理宅基地和风格需求' },
    { key: 'browse', label: '先看看案例', desc: '进入模板广场参考' },
    { key: 'fuzzy', label: '还没想清楚', desc: '先生成一套参考方案' },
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
function hasDemandFormValue(form) {
    return buildDemandParts(form).length > 0;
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
function buildLeadRemark(reason, form, actionText = '', contentRef) {
    const summary = buildDemandFormSummary(form);
    const content = contentRef ? `咨询内容：${contentRef.contentId} v${contentRef.version}` : '';
    return [reason, actionText ? `结果页诉求：${actionText}` : '', content, summary].filter(Boolean).join('；');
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
    data: {
        consultationAccountChanged: false,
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
        source: 'home',
        sourceTaskNo: '',
        inputText: '',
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
    },
    onLoad(options) {
        if (!this.ownsConsultation()) {
            this.resetChangedConsultation();
            return;
        }
        this.consultationAccount = currentConsultationAccount();
        const source = String(options?.source || 'home');
        if (source === 'template_budget') {
            this.setData({ source, sessionNo: buildSessionNo(), inputText: '我喜欢这套外观，想请设计师看看我家的地块是否适合。' });
            this.stopTemplateChannel = (0, templateBudget_1.receiveTemplateConsultation)(this, item => {
                if (!this.ownsConsultation())
                    return;
                this.templateConsultation = item;
                this.setData({ templateExpired: !item, templatePreview: item ? previewConsultation(item) : null, includeBudget: !!item?.input });
            });
            return;
        }
        const sourceTaskNo = String(options?.task_no || '');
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
        const messages = [{
                id: `${Date.now()}_welcome`,
                role: 'ai',
                content: sourceTaskNo
                    ? `你的方案已经生成。${actionText ? `你刚选择了“${actionText}”，` : ''}我可以继续帮你优化户型、外观和造价思路，也可以为你对接设计老师。`
                    : '你好，我是甲第灵光 AI 建房顾问。我可以用 1 分钟帮你生成户型参考、外观效果图和初步造价思路。请问你近期有自建房或翻建计划吗？',
            }];
        this.setData({
            sessionNo,
            source,
            sourceTaskNo,
            demandText: prompt,
            messages,
            quickActions: sourceTaskNo ? collectActions : welcomeActions,
            consultationPlan,
        });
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
            consultationAccountChanged: true, sessionNo: '', source: 'home', sourceTaskNo: '',
            messages: [], inputText: '', demandText: '', demandForm: { ...emptyDemandForm }, demandSummary: '',
            consultationPlan: buildConsultationPlan({}), contactPhoneConsent: false, selectedStyleReference: null,
        });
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
    resetSilenceTimers() {
        this.clearSilenceTimers();
        if (this.data.source === 'template_budget')
            return;
        const page = this;
        page._csSilence30Timer = setTimeout(() => {
            if (!this.ownsConsultation())
                return;
            this.pushAIMessage('如果你近期准备建房，可以点“近期准备建房”，我会分几步帮你整理需求。');
            this.recordEvent('silence_remind_30', { action: 'collect_requirement' });
        }, 30000);
        page._csSilence60Timer = setTimeout(() => {
            if (!this.ownsConsultation())
                return;
            this.pushAIMessage('如果暂时不确定，也可以先点击一键生成，先看第一版方案再调整。');
            this.setData({ quickActions: collectActions });
            this.recordEvent('silence_remind_60', { action: 'guide_generate' });
        }, 60000);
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
        this.createLead('structured_requirement', { silent: true }).catch((error) => {
            if (getErrorStatusCode(error) !== 404) {
                console.warn('创建结构化需求线索失败', error);
            }
        });
    },
    onInput(e) {
        if (this.touchFlow() === false)
            return;
        const inputText = String(e.detail.value || '');
        const intent = detectLiveIntent(inputText);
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
    onComposerAdd() {
        if (this.touchFlow() === false)
            return;
        wx.showToast({ title: '资料补充功能规划中', icon: 'none' });
    },
    onQuickAction(e) {
        if (this.touchFlow() === false)
            return;
        const key = String(e.currentTarget.dataset.key || '');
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
            this.pushAIMessage('很多业主一开始也不确定怎么建。可以先补充一两项基础信息，生成一套参考方案后再慢慢调整。');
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
        const nextDemand = [this.data.demandText, text].filter(Boolean).join('；');
        const inferredStyle = inferDemandStyle(text);
        const nextData = {
            inputText: '',
            demandText: nextDemand,
            quickActions: collectActions,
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
        this.createLead('generate_click', { silent: true }).catch((error) => {
            if (getErrorStatusCode(error) !== 404) {
                console.warn('创建生成点击线索失败', error);
            }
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
        const account = wx.getStorageSync('token');
        if (!account) {
            wx.showToast({ title: '请先登录后咨询', icon: 'none' });
            return;
        }
        const current = () => this.ownsConsultation() && account === wx.getStorageSync('token');
        this.handoffPending = true;
        if (fromTemplate)
            this.setData({ templatePending: true });
        try {
            const method = await chooseConsultationMethod();
            if (!method || !current())
                return;
            if (method === 'account_phone' && (!await this.ensureBusinessContactConsent(current) || !current()))
                return;
            const phone = method === 'provided_phone' ? await requestCallbackPhone() : undefined;
            if (!current() || (method === 'provided_phone' && !phone))
                return;
            if (this.touchFlow() === false)
                return;
            let leadSaved = false;
            let onlineFallback = false;
            let rejected = false;
            try {
                const saved = await this.createLead('handoff_human', { contactMethod: method, phone });
                leadSaved = !!saved?.id;
                if (fromTemplate && saved?.id && current())
                    this.setData({ templateReceipt: saved.id });
                onlineFallback = method === 'account_phone' && saved?.contact_method === 'online';
            }
            catch (error) {
                const status = getErrorStatusCode(error);
                rejected = [400, 401, 403, 404, 409, 422].includes(status);
                if (status !== 404)
                    console.warn('创建客服线索失败', status);
                if (fromTemplate && rejected && current()) {
                    wx.showModal({
                        title: '咨询未提交', showCancel: false,
                        content: status === 401 ? '请重新登录后再提交。'
                            : status === 409 ? '此咨询可能已保存。请先联系平台顾问核实，避免重复提交。'
                                : status === 400 && error instanceof Error && error.message.includes('意向设计师')
                                    ? '意向设计师已不可选，请重新选择或由平台安排。' : '请返回核对效果图和预算是否仍可用，再重新选择联系方式。',
                    });
                    return;
                }
            }
            if (!current())
                return;
            if (!leadSaved) {
                const title = rejected ? (method === 'online' ? '请求暂未保存' : '回电请求未保存') : '暂未收到提交确认';
                if (typeof wx.showModal !== 'function') {
                    wx.showToast({ title: title + '，请重试', icon: 'none' });
                    return;
                }
                const continueChat = await new Promise(resolve => wx.showModal({
                    title, content: '可返回重试，也可以先通过企业微信在线沟通。',
                    confirmText: '在线沟通', cancelText: '返回重试',
                    success: result => resolve(result.confirm), fail: () => resolve(false),
                }));
                if (!continueChat || !current())
                    return;
            }
            if (leadSaved && !fromTemplate) {
                this.recordEvent('human_handoff_triggered', {
                    source_task_no: this.data.sourceTaskNo,
                    demand_form: this.data.demandForm,
                });
            }
            if (onlineFallback) {
                const continueOnline = await new Promise(resolve => wx.showModal({
                    title: '已提交在线咨询',
                    content: '当前没有可用于回电的账号手机号。你可以在线沟通，也可返回后选择填写本次回电号码。',
                    confirmText: '在线沟通',
                    cancelText: '返回',
                    success: result => resolve(result.confirm),
                    fail: () => resolve(false),
                }));
                if (!continueOnline || !current())
                    return;
            }
            const result = await (0, enterpriseWechat_1.openEnterpriseCustomerServiceChat)({
                customerServiceCorpId: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_CORP_ID,
                customerServiceUrl: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_URL,
            });
            if (!result.opened && current()) {
                wx.showToast({ title: leadSaved ? '已为你记录需求，可在首页联系服务商继续沟通' : '会话打开失败，可返回重试', icon: 'none' });
            }
        }
        finally {
            this.handoffPending = false;
            if (fromTemplate && this.ownsConsultation())
                this.setData({ templatePending: false });
        }
    },
    async createLead(reason, options = {}) {
        if (!this.ownsConsultation())
            return;
        const demandForm = this.data.demandForm;
        const completeDemand = this.buildCompleteDemandText();
        const demandSummary = reason === 'handoff_human'
            ? (completeDemand || this.data.inputText || (this.data.source === 'content_reader' ? '咨询当前作品' : '请求平台顾问协助'))
            : buildPromptFromText(completeDemand || this.data.inputText);
        const consultationPlan = this.data.consultationPlan || {};
        const selectedStyleReference = this.data.selectedStyleReference;
        const token = wx.getStorageSync('token');
        if (!token) {
            if (!options.silent) {
                wx.showToast({ title: '请先登录后留资', icon: 'none' });
            }
            return;
        }
        const apiPath = reason === 'handoff_human' ? require('../../utils/tracking/consultation').REQUEST_PATH : '/api/v1/miniprogram/customer-service/leads';
        if (this.data.source === 'template_budget') {
            const item = this.templateConsultation;
            if (!item || reason !== 'handoff_human' || !options.contactMethod || this.data.templateReceipt)
                return;
            const { context, input } = item;
            const question = this.data.inputText.trim();
            if (!question || (this.data.includeBudget && !(0, templateBudget_1.isTemplateBudgetContext)(context)))
                return;
            const budget = this.data.includeBudget && (0, templateBudget_1.isTemplateBudgetContext)(context)
                ? { version: context.reference.version, input: input || (0, templateBudget_1.referenceInput)(context) } : {};
            return this.postCustomerService(apiPath, {
                session_no: this.data.sessionNo, source: 'template_budget', demand_summary: question,
                contact_method: options.contactMethod,
                ...(options.contactMethod === 'provided_phone' ? { phone: options.phone } : {}),
                payload: { template_budget: {
                        template_id: context.templateId, image_index: context.imageIndex, image_url: context.image, question, ...budget,
                        ...(this.data.preferredDesigner ? { preferred_designer_id: this.data.preferredDesigner.id } : {}),
                    } },
            });
        }
        const body = {
            ...(reason === 'handoff_human' ? { contact_method: options.contactMethod || 'online' } : {}),
            ...(reason === 'handoff_human' && options.contactMethod === 'provided_phone' ? { phone: options.phone } : {}),
            session_no: this.data.sessionNo,
            source: this.data.source,
            source_task_no: this.data.sourceTaskNo,
            demand_summary: demandSummary,
            house_floors: demandForm.floors,
            house_style: demandForm.style,
            land_width: demandForm.landWidth,
            land_depth: demandForm.landDepth,
            room_requirement: demandForm.rooms,
            intent_level: this.data.intentLevel || (hasDemandFormValue(demandForm) ? 'medium' : 'low'),
            status: 'new',
            remark: buildLeadRemark(reason, demandForm, String(consultationPlan.actionText || ''), consultationPlan.contentRef),
            payload: {
                reason,
                demand_form: demandForm,
                consultation_plan: consultationPlan,
                style_reference: selectedStyleReference,
            },
        };
        const result = await this.postCustomerService(apiPath, body);
        // 留资与转人工都汇聚到 createLead：提交成功即以强制模式引导补昵称（登录即完善，未登录自动跳过）。
        if (!this.consultationClosed && token === wx.getStorageSync('token'))
            this.promptNicknameIfMissing();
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
        if (this.data.contactPhoneConsent)
            return true;
        if (typeof wx.showModal !== 'function')
            return false;
        const accepted = await new Promise((resolve) => {
            wx.showModal({
                title: '开启账号手机号联系授权',
                content: '开启后，平台顾问可使用账号绑定的手机号跟进本次及后续需求，直到你在个人设置撤回。只需本次回电，可返回后选择“填写本次回电号码”。',
                confirmText: '开启授权',
                cancelText: '取消',
                success: result => resolve(result.confirm === true),
                fail: () => resolve(false),
            });
        });
        if (!accepted || !current())
            return false;
        try {
            await this.postCustomerService('/api/v1/miniprogram/customer-service/contact-consent', { accepted: true, purpose: BUSINESS_CONTACT_CONSENT_PURPOSE, version: BUSINESS_CONTACT_CONSENT_VERSION }, 'PUT');
            if (!current())
                return false;
            this.setData({ contactPhoneConsent: true });
            return true;
        }
        catch (_error) {
            if (current())
                wx.showToast({ title: '授权未保存，请重试或选择仅在线咨询', icon: 'none' });
            return false;
        }
    },
    async withdrawBusinessContactConsent() {
        if (!this.ownsConsultation())
            return;
        try {
            await this.postCustomerService('/api/v1/miniprogram/customer-service/contact-consent', { accepted: false, purpose: BUSINESS_CONTACT_CONSENT_PURPOSE, version: BUSINESS_CONTACT_CONSENT_VERSION }, 'PUT');
            if (!this.ownsConsultation())
                return;
            this.setData({ contactPhoneConsent: false });
            wx.showToast({ title: '已撤回手机号业务联系授权', icon: 'none' });
        }
        catch (_error) {
            if (this.ownsConsultation())
                wx.showToast({ title: '撤回失败，请稍后重试', icon: 'none' });
        }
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
     * 调用后端意图识别流式接口，根据返回的意图类型执行对应路由
     */
    async sendIntentStream(text) {
        if (!this.ownsConsultation())
            return;
        if ((0, promptReview_1.blockUnsafeText)(text, { scene: 'chat' })) {
            return;
        }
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
        const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
        const apiPath = '/api/v1/miniprogram/ai/intent/stream';
        const params = (0, parameter_1.generateRequestParams)(token, JSON.stringify(requestBody), apiPath, deviceID);
        const headers = (0, parameter_1.paramsToHeaders)(params);
        // 先添加一个空的 AI 消息占位，用于流式更新
        const aiMessageId = `${Date.now()}_intent_stream`;
        const aiMessage = {
            id: aiMessageId,
            role: 'ai',
            content: '',
        };
        this.setData({
            messages: this.data.messages.concat([aiMessage]),
            aiStreaming: true,
            aiStreamingMessageId: aiMessageId,
            waitingFirstChunk: true,
        });
        this.scrollToBottom();
        let fullContent = '';
        let intentHandled = false;
        let lastGuideAction = '';
        const that = this;
        const requestTask = wx.request({
            url: `${API_BASE_URL}${apiPath}`,
            method: 'POST',
            header: {
                ...headers,
                'Content-Type': 'application/json',
                'Accept': 'text/event-stream',
            },
            data: requestBody,
            enableChunked: true,
            success: (res) => {
                if (!that.ownsConsultation())
                    return;
                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                if (res.statusCode !== 200 && !intentHandled) {
                    that.updateStreamingMessage(aiMessageId, '抱歉，暂时无法回复。你可以点击"找设计老师"获取人工帮助。');
                }
            },
            fail: (_err) => {
                if (!that.ownsConsultation())
                    return;
                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                if (!intentHandled) {
                    // 接口失败，兜底走 AI 大模型
                    that.removeStreamingMessage(aiMessageId);
                    that.sendAIChatMessage(text);
                }
            },
        });
        requestTask.onChunkReceived((res) => {
            if (!that.ownsConsultation())
                return;
            try {
                const chunkText = that.arrayBufferToString(res.data);
                const lines = chunkText.split('\n');
                for (const line of lines) {
                    if (!line.startsWith('data: '))
                        continue;
                    const jsonStr = line.substring(6).trim();
                    if (!jsonStr || jsonStr === '[DONE]')
                        continue;
                    try {
                        const data = JSON.parse(jsonStr);
                        if (data.type === 'intent') {
                            intentHandled = true;
                            that.recordEvent('intent_classified', {
                                intent_type: data.intent_type,
                                intent_level: data.intent_level,
                                guide_action: data.guide_action,
                                user_text: text,
                            });
                            that.setData({ intentLevel: data.intent_level || that.data.intentLevel });
                            // 根据意图类型执行路由（非 knowledge_hit 和 chat 的直接动作）
                            if (data.intent_type === 'handoff_human') {
                                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                that.updateStreamingMessage(aiMessageId, '这个问题已经涉及造价、施工落地或方案深化。我马上为你对接专业设计老师一对一沟通。');
                                that.setData({ demandFormVisible: false });
                                that.handoffHuman();
                                return;
                            }
                            if (data.intent_type === 'guide_generate') {
                                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                that.updateStreamingMessage(aiMessageId, '收到你的建房需求，我来帮你整理一下具体信息，生成贴合你需求的方案。');
                                that.showDemandCollector(1);
                                return;
                            }
                            if (data.intent_type === 'guide_template') {
                                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                that.updateStreamingMessage(aiMessageId, '帮你跳转到模板广场，里面有大量真实建房案例可以参考。');
                                openTemplateSquare();
                                return;
                            }
                            if (data.intent_type === 'chat') {
                                // AI 兜底：移除占位消息，走正常 AI 聊天流
                                that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                that.removeStreamingMessage(aiMessageId);
                                that.sendAIChatMessage(text);
                                return;
                            }
                            // knowledge_hit：继续接收流式内容
                        }
                        else if (data.type === 'content' && data.content) {
                            if (that.data.waitingFirstChunk) {
                                that.setData({ waitingFirstChunk: false });
                            }
                            fullContent += data.content;
                            that.updateStreamingMessage(aiMessageId, fullContent);
                        }
                        else if (data.type === 'done') {
                            that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                            // 知识库命中后执行引导动作
                            if (intentHandled) {
                                that.executeGuideAction(lastGuideAction || '');
                            }
                        }
                        else if (data.type === 'error') {
                            that.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                            that.updateStreamingMessage(aiMessageId, `抱歉，${data.error || '发生错误'}。你可以换个方式描述你的需求。`);
                        }
                        // 记录 guide_action 供 done 时使用
                        if (data.type === 'intent' && data.guide_action) {
                            lastGuideAction = data.guide_action;
                        }
                    }
                    catch (_parseErr) {
                        // 忽略单行解析错误
                    }
                }
            }
            catch (_err) {
                // 忽略 chunk 解析错误
            }
        });
    },
    /**
     * 根据引导动作执行对应操作
     */
    executeGuideAction(action) {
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
     * 调用 AI 聊天接口获取流式回复（作为知识库未命中时的兜底）
     */
    async sendAIChatMessage(text) {
        if (!this.ownsConsultation())
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            this.pushAIMessage('请先登录后再继续咨询，登录后我可以更好地为你服务。');
            return;
        }
        // 构建聊天历史（最近 8 轮）
        const history = this.data.messages
            .filter((msg) => msg.role === 'user' || msg.role === 'ai')
            .map((msg) => ({
            role: msg.role === 'user' ? 'user' : 'assistant',
            content: msg.content,
        }));
        const last = history[history.length - 1];
        const dedupedHistory = last?.role === 'user' && last.content === text ? history.slice(0, -1) : history;
        const messages = [...dedupedHistory.slice(-15), { role: 'user', content: text }];
        // 注入用户上下文到 system prompt
        const systemPrompt = CUSTOMER_SERVICE_SYSTEM_PROMPT.replace('{user_context}', this.buildUserContext());
        const requestBody = {
            messages,
            system_prompt: systemPrompt,
        };
        const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
        const apiPath = '/api/v1/miniprogram/ai/chat/stream';
        const params = (0, parameter_1.generateRequestParams)(token, JSON.stringify(requestBody), apiPath, deviceID);
        const headers = (0, parameter_1.paramsToHeaders)(params);
        // 先添加一个空的 AI 消息占位，用于流式更新
        const aiMessageId = `${Date.now()}_ai_stream`;
        const aiMessage = {
            id: aiMessageId,
            role: 'ai',
            content: '',
        };
        this.setData({
            messages: this.data.messages.concat([aiMessage]),
            aiStreaming: true,
            aiStreamingMessageId: aiMessageId,
            waitingFirstChunk: true,
        });
        this.scrollToBottom();
        // 记录 AI 兜底回复事件
        this.recordEvent('ai_chat_fallback', { user_text: text });
        let fullContent = '';
        const requestTask = wx.request({
            url: `${API_BASE_URL}${apiPath}`,
            method: 'POST',
            header: {
                ...headers,
                'Content-Type': 'application/json',
                'Accept': 'text/event-stream',
            },
            data: requestBody,
            enableChunked: true,
            success: (res) => {
                if (!this.ownsConsultation())
                    return;
                this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                if (res.statusCode === 402) {
                    this.updateStreamingMessage(aiMessageId, '当前咨询服务暂时不可用，你可以直接点击下方"找设计老师"按钮联系人工客服。');
                    return;
                }
                // 非流式 fallback 响应
                if (res.statusCode === 200 && res.data) {
                    if (typeof res.data === 'object' && res.data.code !== undefined && res.data.code !== 0) {
                        this.updateStreamingMessage(aiMessageId, `抱歉，${res.data.msg || '请求失败'}。你可以点击下方按钮继续操作。`);
                    }
                }
                else if (res.statusCode !== 200) {
                    this.updateStreamingMessage(aiMessageId, '抱歉，暂时无法回复。你可以点击"找设计老师"获取人工帮助。');
                }
            },
            fail: (err) => {
                if (!this.ownsConsultation())
                    return;
                this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                console.error('[智能客服] AI 流式请求失败:', err);
                this.updateStreamingMessage(aiMessageId, '网络不太稳定，暂时无法回复。你可以稍后再试，或直接点击"找设计老师"联系人工客服。');
            },
        });
        // 监听分块数据（SSE 格式）
        requestTask.onChunkReceived((res) => {
            if (!this.ownsConsultation())
                return;
            try {
                const chunkText = this.arrayBufferToString(res.data);
                const lines = chunkText.split('\n');
                for (const line of lines) {
                    if (line.startsWith('data: ')) {
                        const jsonStr = line.substring(6).trim();
                        if (jsonStr && jsonStr !== '[DONE]') {
                            try {
                                const data = JSON.parse(jsonStr);
                                if (data.type === 'content' && data.content) {
                                    if (this.data.waitingFirstChunk) {
                                        this.setData({ waitingFirstChunk: false });
                                    }
                                    fullContent += data.content;
                                    this.updateStreamingMessage(aiMessageId, fullContent);
                                }
                                else if (data.type === 'done') {
                                    this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                }
                                else if (data.type === 'error') {
                                    this.setData({ waitingFirstChunk: false, aiStreaming: false, aiStreamingMessageId: '' });
                                    this.updateStreamingMessage(aiMessageId, `抱歉，${data.error || '发生错误'}。你可以换个方式描述你的需求。`);
                                }
                            }
                            catch (_parseErr) {
                                // 忽略单行解析错误
                            }
                        }
                    }
                }
            }
            catch (e) {
                console.error('[智能客服] 解析分块数据失败:', e);
            }
        });
    },
    /**
     * ArrayBuffer 转字符串（处理 UTF-8）
     */
    arrayBufferToString(buffer) {
        const uint8Array = new Uint8Array(buffer);
        let result = '';
        for (let i = 0; i < uint8Array.length; i++) {
            result += String.fromCharCode(uint8Array[i]);
        }
        try {
            return decodeURIComponent(escape(result));
        }
        catch (_e) {
            return result;
        }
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
});
function messagesLength(messages) {
    return Array.isArray(messages) ? messages.length : 0;
}
