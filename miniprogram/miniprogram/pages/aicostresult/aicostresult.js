"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/aicostresult/aicostresult.ts
const enterpriseWechat_1 = require("../../utils/enterpriseWechat");
const costEstimateShare_1 = require("../../utils/costEstimateShare");
const buildingEstimate_1 = require("../../utils/buildingEstimate");
const templateBudget_1 = require("../../utils/templateBudget");
const RESULT_STORAGE_KEY = 'aicostEstimateResult';
const API_BASE_URL = 'https://api.jiadilingguang.com';
const chartColors = ['#c39b65', '#ab8154', '#d0af7b', '#94704d', '#bc9362', '#d7b989'];
function withChartColors(items) {
    return items.map((item, index) => ({ ...item, color: chartColors[index % chartColors.length] }));
}
function findBasicInfoValue(items, label) {
    return items.find((item) => item.label === label)?.value || '';
}
function getCity(region) {
    const parts = String(region || '').split('/').map((part) => part.trim()).filter(Boolean);
    return parts[parts.length - 1] || '建房';
}
function getErrorMessage(error, fallback) {
    const message = String(error?.message || '').trim();
    return message || fallback;
}
Page({
    pageDestroyed: false,
    pageReady: false,
    requestedReportId: '',
    requestedShareToken: '',
    reportSnapshot: null,
    templateEstimate: null,
    data: {
        templatePreview: null,
        templateTitle: '',
        templateImage: '',
        templateVersion: 0,
        estimatedTotalCost: '',
        estimatedUnitCost: '',
        totalLabel: '参考总造价',
        unitLabel: '参考单价',
        basicInfo: [],
        costBreakdown: [],
        dynamicNotes: [],
        showCostDetails: false,
        enterpriseWechatCustomerServiceCorpId: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_CORP_ID,
        enterpriseWechatCustomerServiceUrl: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_URL,
        enterpriseWechatConfigLoading: false,
        reportLoading: false,
        reportError: '',
        sharePreparing: false,
        shareReady: false,
        shareReportId: '',
        shareChatImage: '',
        shareTimelineImage: '',
        contentReady: false,
    },
    onLoad(options = {}) {
        this.pageDestroyed = false;
        this.pageReady = false;
        const reportId = String(options.report_id || '').trim();
        if (Object.prototype.hasOwnProperty.call(options, 'report_id')) {
            this.requestedReportId = reportId;
            this.requestedShareToken = String(options.st || '');
            this.openPublicSnapshot();
            return;
        }
        const token = String(wx.getStorageSync('token') || '');
        const userInfo = wx.getStorageSync('userInfo') || {};
        const userID = Number(userInfo.id || 0);
        const profileToken = String(userInfo.token || '');
        let result;
        try {
            if (token && (!profileToken || profileToken === token) && Number.isInteger(userID) && userID > 0) {
                result = wx.getStorageSync(`${RESULT_STORAGE_KEY}:${userID}`);
            }
        }
        catch (error) {
            console.error('读取造价测算结果失败:', error);
        }
        if (!(0, costEstimateShare_1.isCostEstimateShareResult)(result)) {
            wx.showToast({ title: '测算数据已更新，请重新测算', icon: 'none' });
            setTimeout(() => wx.navigateBack(), 800);
            return;
        }
        // Only the local, account-scoped copy has a template and the selected image.
        const snapshot = result.templateEstimate;
        this.applyResult((0, costEstimateShare_1.sanitizeCostEstimateShareResult)(result));
        if (snapshot && (0, templateBudget_1.isTemplateBudgetContext)(snapshot.context) && (0, templateBudget_1.isTemplateEstimateInput)(snapshot.input)) {
            const { context, input } = snapshot;
            this.templateEstimate = snapshot;
            this.setData({
                templateTitle: context.title, templateImage: context.image, templateVersion: context.reference.version,
                templatePreview: (0, buildingEstimate_1.estimateComparison)(input, (0, templateBudget_1.referenceInput)(context), context.reference.rates),
            });
        }
        else {
            this.loadEnterpriseWechatServiceConfig();
        }
    },
    onReady() {
        this.pageReady = true;
        this.maybePrepareShareReport();
    },
    onShow() {
        this.maybePrepareShareReport();
    },
    onUnload() {
        this.pageDestroyed = true;
        this.templateEstimate = null;
        this.reportSnapshot = null;
    },
    applyResult(result) {
        this.reportSnapshot = result;
        this.setData({
            estimatedTotalCost: result.estimatedTotalCost,
            estimatedUnitCost: result.estimatedUnitCost,
            totalLabel: result.totalLabel,
            unitLabel: result.unitLabel,
            basicInfo: result.basicInfo,
            costBreakdown: withChartColors(result.costBreakdown),
            dynamicNotes: result.dynamicNotes,
            reportLoading: false,
            reportError: '',
        });
    },
    openPublicSnapshot() {
        const token = this.requestedShareToken ? `&st=${encodeURIComponent(this.requestedShareToken)}` : '';
        wx.redirectTo({ url: `/pages/aicostshare/aicostshare?report_id=${encodeURIComponent(this.requestedReportId)}${token}`,
            fail: () => this.setData({ reportLoading: false, reportError: '公开报告页面暂时无法打开，请重新进入分享链接。' }) });
    },
    onRetrySharedReport() { this.openPublicSnapshot(); },
    onRecalculate() {
        wx.redirectTo({ url: '/pages/aicost/aicost' });
    },
    getShareCard() {
        const city = getCity(findBasicInfoValue(this.data.basicInfo, '所在地区'));
        const buildingArea = findBasicInfoValue(this.data.basicInfo, '总建筑面积') || '--㎡';
        const structureType = findBasicInfoValue(this.data.basicInfo, '结构形式') || '建筑结构';
        const windowStandard = findBasicInfoValue(this.data.basicInfo, '门窗标准') || '标准型';
        const totalCost = this.data.estimatedTotalCost || '--万元';
        return { city, buildingArea, structureType, windowStandard, totalCost, totalLabel: this.data.totalLabel };
    },
    getShareTitle() {
        const card = this.getShareCard();
        const costLabel = this.data.totalLabel === '已测算部分合计' ? '建房已测算部分合计' : '建房参考造价';
        return `${card.city}${card.buildingArea}${costLabel}${card.totalCost.replace('元', '')}，查看测算报告`;
    },
    maybePrepareShareReport() {
        // Displaying or returning to a private result is never permission to publish.
    },
    requestFullProfileForShare() {
        const guard = this.selectComponent('#profileAccessGuard');
        if (!guard || typeof guard.check !== 'function') {
            wx.showToast({ title: '请先补充头像和昵称', icon: 'none' });
            return;
        }
        Promise.resolve(guard.check({ soft: true })).catch(() => {
            wx.showToast({ title: '资料填写暂不可用，请重试', icon: 'none' });
        });
    },
    async onPrepareShareReport() {
        if (this.data.sharePreparing || !this.reportSnapshot)
            return;
        if (!this.data.shareReportId && !wx.getStorageSync('token')) {
            wx.showToast({ title: '请先登录后公开分享', icon: 'none' });
            return;
        }
        const snapshot = this.reportSnapshot;
        this.setData({ sharePreparing: true });
        try {
            const identity = this.data.shareReportId
                ? { report_id: this.data.shareReportId }
                : await (0, costEstimateShare_1.createCostEstimateShare)(snapshot);
            if (this.pageDestroyed || this.reportSnapshot !== snapshot)
                return;
            this.setData({ shareReportId: identity.report_id, sharePreparing: false });
            wx.navigateTo({ url: `/pages/aicostshare/aicostshare?report_id=${encodeURIComponent(identity.report_id)}` });
        }
        catch (error) {
            if (this.pageDestroyed || this.reportSnapshot !== snapshot)
                return;
            this.setData({ sharePreparing: false });
            if (Number(error?.statusCode || error?.code || 0) === 428) {
                this.requestFullProfileForShare();
                return;
            }
            wx.showToast({ title: getErrorMessage(error, '公开分享失败，请重试'), icon: 'none' });
        }
    },
    onShareAppMessage() { return {}; },
    onShareTimeline() { return {}; },
    onViewCostDetails() {
        this.setData({ showCostDetails: !this.data.showCostDetails });
    },
    async loadEnterpriseWechatServiceConfig(force = false) {
        if (this.data.enterpriseWechatConfigLoading && !force)
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            this.setData({ enterpriseWechatConfigLoading: false });
            return;
        }
        this.setData({ enterpriseWechatConfigLoading: true });
        try {
            const configData = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/ai/download-config`,
                    method: 'GET',
                    header: { token },
                    timeout: 8000,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '获取企业微信配置失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${res.statusCode}`));
                    },
                    fail: reject,
                });
            });
            const serviceConfig = (0, enterpriseWechat_1.resolveEnterpriseWechatServiceConfig)(configData, {
                customerServiceCorpId: this.data.enterpriseWechatCustomerServiceCorpId,
                customerServiceUrl: this.data.enterpriseWechatCustomerServiceUrl,
            });
            this.setData({
                enterpriseWechatCustomerServiceCorpId: serviceConfig.customerServiceCorpId,
                enterpriseWechatCustomerServiceUrl: serviceConfig.customerServiceUrl,
                enterpriseWechatConfigLoading: false,
            });
        }
        catch (error) {
            console.error('加载企业微信人工客服配置失败:', error);
            this.setData({ enterpriseWechatConfigLoading: false });
        }
    },
    async onContactService() {
        if (this.templateEstimate) {
            const { context, input } = this.templateEstimate;
            (0, templateBudget_1.consultTemplate)(context, input, [input.province, input.city].filter(Boolean).join(' · '));
            return;
        }
        const opened = await (0, enterpriseWechat_1.tryOpenCustomerServiceDirect)({
            customerServiceCorpId: this.data.enterpriseWechatCustomerServiceCorpId,
            customerServiceUrl: this.data.enterpriseWechatCustomerServiceUrl,
        });
        if (opened)
            return;
        wx.navigateTo({
            url: '/pages/customerservice/customerservice?source=aicost',
            fail: () => wx.showToast({ title: '联系设计师入口打开失败', icon: 'none' }),
        });
    },
});
