"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const buildingEstimate_1 = require("../../utils/buildingEstimate");
const templateBudget_1 = require("../../utils/templateBudget");
const TEMPLATE_URL = 'https://api.jiadilingguang.com/api/v1/miniprogram/templates/';
const UNAVAILABLE = '当前模板暂无可用的建房参考价，请返回广场查看其他方案。';
const RETRY = '参考价暂时无法加载，请检查网络后重试。';
function referenceSummary(context) {
    const input = (0, templateBudget_1.referenceInput)(context);
    const { version, rates, master } = context.reference;
    const estimate = (0, buildingEstimate_1.estimateTotalCost)(input, rates);
    return {
        title: context.title || master.name, image: context.image, version,
        price: (0, buildingEstimate_1.formatWan)(estimate.totalCost), amount: (0, buildingEstimate_1.formatYuan)(estimate.totalCost),
        catalogPrice: master.catalogPrice ? (0, buildingEstimate_1.formatWan)(master.catalogPrice) : '',
        conditions: [
            { name: '占地面积', value: input.footprintArea + ' ㎡' },
            { name: '地上建面', value: input.buildingArea + ' ㎡ · ' + master.floorCount + ' 层' },
            { name: '主体与屋顶', value: input.structureType + ' · ' + input.roofType },
            { name: '地下室', value: input.basementType },
            { name: '外墙与门窗', value: input.facadeStyle + ' · ' + input.windowStandard },
        ],
        lines: estimate.breakdown.map(item => ({
            name: item.name,
            amountText: item.estimable ? (0, buildingEstimate_1.formatYuan)(item.amount) : '待核',
            estimable: item.estimable,
        })),
    };
}
Page({
    templateId: 0,
    imageIndex: 0,
    context: null,
    requestTask: null,
    requestId: 0,
    data: {
        loading: false,
        error: '',
        retryable: false,
        contentReady: false,
        title: '',
        image: '',
        version: 0,
        price: '',
        amount: '',
        catalogPrice: '',
        conditions: [],
        lines: [],
        showDetails: false,
        hasAdjustment: false,
    },
    onLoad(options = {}) {
        const id = Number(options.id);
        const index = Number(options.imageIndex || '0');
        if (!Number.isSafeInteger(id) || id <= 0 || !Number.isSafeInteger(index) || index < 0) {
            this.setData({ error: UNAVAILABLE });
            return;
        }
        this.templateId = id;
        this.imageIndex = index;
        this.loadReference();
    },
    onShow() {
        wx.hideShareMenu?.({ menus: ['shareAppMessage', 'shareTimeline'] });
        if (this.context)
            this.setData({ hasAdjustment: Boolean((0, templateBudget_1.savedTemplateEstimate)(this.context)) });
    },
    onUnload() {
        this.requestId++;
        this.context = null;
        this.requestTask?.abort();
        this.requestTask = null;
    },
    loadReference() {
        if (this.data.loading || !this.templateId)
            return;
        const requestId = ++this.requestId;
        this.setData({ loading: true, error: '', retryable: false });
        const fail = (retryable) => {
            if (requestId !== this.requestId)
                return;
            this.requestTask = null;
            this.setData({ loading: false, error: retryable ? RETRY : UNAVAILABLE, retryable });
        };
        // Re-read the public binding on entry. Never trust prices or areas in the URL.
        this.requestTask = wx.request({
            url: TEMPLATE_URL + this.templateId,
            method: 'GET',
            timeout: 8000,
            success: response => {
                if (requestId !== this.requestId)
                    return;
                const body = response.data;
                if (response.statusCode !== 200 || body?.code !== 0) {
                    fail(response.statusCode >= 500 || response.statusCode === 429);
                    return;
                }
                const context = (0, templateBudget_1.templateBudgetContext)(body.data, this.imageIndex);
                if (!context || context.templateId !== this.templateId) {
                    fail(false);
                    return;
                }
                this.context = context;
                this.requestTask = null;
                this.setData({
                    ...referenceSummary(context),
                    hasAdjustment: Boolean((0, templateBudget_1.savedTemplateEstimate)(context)),
                    loading: false, contentReady: true,
                });
            },
            fail: () => fail(true),
        });
    },
    onRetry() {
        if (this.data.retryable)
            this.loadReference();
    },
    onToggleDetails() {
        this.setData({ showDetails: !this.data.showDetails });
    },
    onAdjust() {
        if (this.context)
            (0, templateBudget_1.adjustTemplateBudget)(this.context);
    },
    onConsult() {
        if (!this.context)
            return;
        const input = (0, templateBudget_1.savedTemplateEstimate)(this.context) || (0, templateBudget_1.referenceInput)(this.context);
        (0, templateBudget_1.consultTemplate)(this.context, input, [input.province, input.city].filter(Boolean).join(' · '));
    },
});
