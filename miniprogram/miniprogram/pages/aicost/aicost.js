"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/aicost/aicost.ts
const costEstimateShareImage_1 = require("../../utils/costEstimateShareImage");
const costRegions_1 = require("../../utils/costRegions");
const asset_1 = require("../../utils/asset");
const cloudImage_1 = require("../../utils/cloudImage");
const buildingEstimate_1 = require("../../utils/buildingEstimate");
const templateBudget_1 = require("../../utils/templateBudget");
const RESULT_STORAGE_KEY = 'aicostEstimateResult';
const BUDGET_TIMELINE_COVER = (0, asset_1.resolveAssetPath)('/assets/share/budget-timeline-v2.jpg');
const BUDGET_TIMELINE_TITLE = '10秒估算建房报价\n建别墅从这里开始';
function getCityOptions(province) {
    return costRegions_1.cityOptionsMap[province] || costRegions_1.cityOptionsMap.福建;
}
const provinceOptions = Object.keys(costRegions_1.cityOptionsMap);
const defaultCityOptions = getCityOptions('福建');
function toPositiveNumber(value) {
    const num = Number(String(value || '').trim());
    return Number.isFinite(num) && num > 0 ? num : 0;
}
function toPositiveInteger(value) {
    const num = Number(String(value || '').trim());
    return Number.isInteger(num) && num > 0 && num <= 20 ? num : 0;
}
function prepareBudgetFriendCover() {
    // The form has no estimate yet. Use an invitation without a report amount.
    return (0, costEstimateShareImage_1.prepareCostEstimateShareImage)({ city: '', buildingArea: '', structureType: '', windowStandard: '' });
}
function getTimelineSharePayload() {
    if (!this.data.budgetTimelineCover)
        return {};
    return {
        title: BUDGET_TIMELINE_TITLE,
        query: 'from=share',
        imageUrl: this.data.budgetTimelineCover,
    };
}
Page({
    shareCoverDestroyed: false,
    templateContext: null,
    cancelTemplateReceive: null,
    pendingGuestEstimate: null,
    data: {
        templateMode: false,
        templateUnavailable: false,
        templateTitle: '',
        templateImage: '',
        templateVersion: 0,
        templateCatalog: false,
        templatePreview: null,
        province: '福建',
        provinceIndex: 0,
        city: '泉州',
        cityIndex: 0,
        regionIndex: [0, 0],
        footprintArea: '',
        buildingArea: '',
        floorCount: '3',
        firstFloorHeight: '3.6',
        upperFloorHeight: '3.3',
        hasUpperFloorHeight: true,
        buildingStyle: '新闽派',
        buildingStyleIndex: 0,
        structureType: '框架结构',
        structureIndex: 1,
        roofType: '坡屋顶',
        roofIndex: 1,
        basementType: '无地下室',
        basementIndex: 0,
        decorationStyle: '标准型',
        decorationIndex: 1,
        facadeStyle: '真石漆',
        facadeIndex: 1,
        foundationType: '独立基础',
        foundationIndex: 0,
        windowStandard: '标准型',
        windowIndex: 1,
        windowOptions: ['经济型', '标准型', '品质型'],
        buildingStyleOptions: ['新闽派', '现代风格', '新中式', '欧式'],
        structureOptions: ['砖混结构', '框架结构', '钢结构'],
        provinceOptions,
        cityOptions: defaultCityOptions,
        regionOptions: [provinceOptions, defaultCityOptions],
        cityOptionsMap: costRegions_1.cityOptionsMap,
        roofOptions: ['平屋顶', '坡屋顶', '组合屋顶', '燕尾脊'],
        basementOptions: ['无地下室', '半地下室', '全地下室'],
        decorationOptions: ['经济型', '标准型', '品质型'],
        facadeOptions: ['涂料外墙', '真石漆', '陶瓷砖外墙', '石材外墙', '铝板/金属外立面'],
        foundationOptions: ['独立基础', '条形基础', '筏板基础', '桩基础'],
        budgetTimelineCover: '',
        budgetFriendCover: '',
        contentReady: true,
    },
    onLoad(options = {}) {
        this.shareCoverDestroyed = false;
        void this.prepareBudgetTimelineCover();
        void prepareBudgetFriendCover().then(budgetFriendCover => {
            if (!this.shareCoverDestroyed && budgetFriendCover)
                this.setData({ budgetFriendCover });
        });
        if (options.source === 'template_budget') {
            this.setData({ templateMode: true });
            // The profile guard may remount the page after login. The opener only
            // emits once, and its public configuration is safe to reuse.
            if (this.templateContext) {
                this.restoreGuestEstimate();
                this.applyTemplateEstimate((0, templateBudget_1.savedTemplateEstimate)(this.templateContext) || (0, templateBudget_1.referenceInput)(this.templateContext));
                return;
            }
            this.cancelTemplateReceive = (0, templateBudget_1.receiveTemplateBudget)(this, context => {
                if (this.shareCoverDestroyed)
                    return;
                if (!context) {
                    this.setData({ templateUnavailable: true });
                    return;
                }
                this.templateContext = context;
                this.applyTemplateEstimate((0, templateBudget_1.savedTemplateEstimate)(context) || (0, templateBudget_1.referenceInput)(context));
            });
            return;
        }
        this.templateContext = null;
        const updates = {};
        const provinceIndex = provinceOptions.indexOf(options.province || '');
        const cityOptions = provinceIndex >= 0 ? getCityOptions(provinceOptions[provinceIndex]) : [];
        const cityIndex = cityOptions.indexOf(options.city || '');
        if (provinceIndex >= 0 && cityIndex >= 0) {
            const province = provinceOptions[provinceIndex];
            updates.province = province;
            updates.provinceIndex = provinceIndex;
            updates.city = cityOptions[cityIndex];
            updates.cityIndex = cityIndex;
            updates.cityOptions = cityOptions;
            updates.regionOptions = [provinceOptions, cityOptions];
            updates.regionIndex = [provinceIndex, cityIndex];
        }
        const buildingArea = String(options.buildingArea || '').trim();
        if (toPositiveNumber(buildingArea)) {
            updates.buildingArea = buildingArea;
        }
        if (Object.keys(updates).length > 0) {
            this.setData(updates);
        }
    },
    onShow() {
        this.restoreGuestEstimate();
    },
    restoreGuestEstimate() {
        // Only an anonymous visitor who chose to consult or log in can carry
        // their draft through that navigation. Signed-in drafts stay account-bound.
        const input = this.pendingGuestEstimate;
        this.pendingGuestEstimate = null;
        if (input && this.templateContext && wx.getStorageSync('token')) {
            (0, templateBudget_1.rememberTemplateEstimate)(this.templateContext, input);
        }
    },
    applyTemplateEstimate(input, remember = false) {
        const context = this.templateContext;
        if (!context)
            return;
        const area = input.province && provinceOptions.includes(input.province) ? input.province : '福建';
        const cities = getCityOptions(area);
        const city = input.city && cities.includes(input.city) ? input.city : cities[0];
        const provinceIndex = provinceOptions.indexOf(area);
        const cityIndex = cities.indexOf(city);
        const floorCount = input.floorCount || context.reference.master.floorCount;
        const style = this.data.buildingStyleOptions.find(item => context.reference.master.name.includes(item) || context.title.includes(item)) || '待设计确认';
        this.setData({
            templateTitle: context.title || context.reference.master.name, templateImage: context.image,
            templateVersion: context.reference.version,
            templateCatalog: Boolean(context.reference.master.catalogPrice),
            province: area, provinceIndex, city, cityIndex, cityOptions: cities,
            regionOptions: [provinceOptions, cities], regionIndex: [provinceIndex, cityIndex],
            footprintArea: String(input.footprintArea), buildingArea: String(input.buildingArea),
            floorCount: String(floorCount), hasUpperFloorHeight: floorCount > 1,
            buildingStyle: style,
            foundationType: '桩基础', foundationIndex: this.data.foundationOptions.indexOf('桩基础'),
            structureType: '框架结构', structureIndex: this.data.structureOptions.indexOf('框架结构'),
            basementType: input.basementType, basementIndex: this.data.basementOptions.indexOf(input.basementType),
            roofType: input.roofType, roofIndex: this.data.roofOptions.indexOf(input.roofType),
            facadeStyle: input.facadeStyle, facadeIndex: this.data.facadeOptions.indexOf(input.facadeStyle),
            windowStandard: input.windowStandard, windowIndex: this.data.windowOptions.indexOf(input.windowStandard),
        });
        this.refreshTemplatePreview(remember);
    },
    onResetTemplate() {
        if (!this.templateContext)
            return;
        this.applyTemplateEstimate((0, templateBudget_1.referenceInput)(this.templateContext), true);
    },
    estimateInput() {
        const data = this.data;
        return {
            footprintArea: toPositiveNumber(data.footprintArea),
            buildingArea: toPositiveNumber(data.buildingArea),
            floorCount: toPositiveInteger(data.floorCount),
            city: data.city, province: data.province,
            foundationType: data.foundationType, basementType: data.basementType,
            structureType: data.structureType, roofType: data.roofType,
            facadeStyle: data.facadeStyle, windowStandard: data.windowStandard,
        };
    },
    refreshTemplatePreview(remember = true) {
        const context = this.templateContext;
        if (!context)
            return;
        const input = this.estimateInput();
        if (!(0, templateBudget_1.isTemplateEstimateInput)(input) || !input.floorCount) {
            this.setData({ templatePreview: null });
            return;
        }
        const preview = (0, buildingEstimate_1.estimateComparison)(input, (0, templateBudget_1.referenceInput)(context), context.reference.rates);
        this.setData({ templatePreview: preview });
        if (remember)
            (0, templateBudget_1.rememberTemplateEstimate)(context, input);
    },
    onTemplateConsult() {
        const context = this.templateContext;
        const input = this.estimateInput();
        if (!context || !input.floorCount || !(0, templateBudget_1.isTemplateEstimateInput)(input)) {
            wx.showToast({ title: '请核对面积和楼层参数', icon: 'none' });
            return;
        }
        if (!wx.getStorageSync('token'))
            this.pendingGuestEstimate = input;
        (0, templateBudget_1.consultTemplate)(context, input, this.data.province + ' · ' + this.data.city);
    },
    onUnload() {
        this.shareCoverDestroyed = true;
        this.cancelTemplateReceive?.();
        this.cancelTemplateReceive = null;
    },
    async prepareBudgetTimelineCover() {
        const budgetTimelineCover = await (0, cloudImage_1.prepareCloudImage)(BUDGET_TIMELINE_COVER, 'budget-timeline-v2.jpg');
        if (!this.shareCoverDestroyed && budgetTimelineCover) {
            this.setData({ budgetTimelineCover });
        }
    },
    getFriendSharePayload() {
        return {
            title: BUDGET_TIMELINE_TITLE,
            path: '/pages/aicost/aicost',
            imageUrl: this.data.budgetFriendCover || this.data.budgetTimelineCover || BUDGET_TIMELINE_COVER,
        };
    },
    onShareAppMessage() {
        const share = this.getFriendSharePayload();
        const prepared = this.data.budgetFriendCover;
        const cover = prepared ? Promise.resolve(prepared) : prepareBudgetFriendCover();
        return {
            ...share,
            promise: cover.then(imageUrl => imageUrl ? { ...share, imageUrl } : share),
        };
    },
    getTimelineSharePayload,
    onShareTimeline() { return getTimelineSharePayload.call(this); },
    onFootprintAreaInput(e) {
        this.setData({ footprintArea: e.detail.value });
        this.refreshTemplatePreview();
    },
    onBuildingAreaInput(e) {
        this.setData({ buildingArea: e.detail.value });
        this.refreshTemplatePreview();
    },
    onFloorCountInput(e) {
        const floorCount = String(e.detail.value || '');
        const count = toPositiveInteger(floorCount);
        this.setData({
            floorCount,
            hasUpperFloorHeight: count > 1,
        });
        this.refreshTemplatePreview();
    },
    onFirstFloorHeightInput(e) {
        this.setData({ firstFloorHeight: e.detail.value });
    },
    onUpperFloorHeightInput(e) {
        this.setData({ upperFloorHeight: e.detail.value });
    },
    onRegionColumnChange(e) {
        const options = this.data.provinceOptions;
        const column = Number(e.detail.column);
        const value = Number(e.detail.value);
        const regionIndex = [...this.data.regionIndex];
        regionIndex[column] = value;
        if (column !== 0) {
            this.setData({ regionIndex });
            return;
        }
        const province = options[value];
        if (!province) {
            return;
        }
        const cityOptions = getCityOptions(province);
        this.setData({
            cityOptions,
            regionOptions: [options, cityOptions],
            regionIndex: [value, 0],
        });
    },
    onRegionChange(e) {
        const options = this.data.provinceOptions;
        const regionIndex = (e.detail.value || [0, 0]);
        const provinceIndex = Number(regionIndex[0] || 0);
        const cityIndex = Number(regionIndex[1] || 0);
        const province = options[provinceIndex];
        if (!province) {
            return;
        }
        const cityOptions = getCityOptions(province);
        const city = cityOptions[cityIndex] || cityOptions[0];
        if (!city) {
            return;
        }
        this.setData({
            province,
            provinceIndex,
            city,
            cityIndex,
            cityOptions,
            regionOptions: [options, cityOptions],
            regionIndex: [provinceIndex, cityIndex],
        });
        this.refreshTemplatePreview();
    },
    onRegionCancel() {
        const cityOptions = getCityOptions(this.data.province);
        this.setData({
            cityOptions,
            regionOptions: [this.data.provinceOptions, cityOptions],
            regionIndex: [this.data.provinceIndex, this.data.cityIndex],
        });
    },
    onOptionChange(e) {
        const field = String(e.currentTarget.dataset.field || '');
        const optionsKey = String(e.currentTarget.dataset.options || '');
        const indexField = String(e.currentTarget.dataset.indexField || '');
        if (this.data.templateMode && (field === 'structureType' || field === 'foundationType'))
            return;
        const options = (this.data[optionsKey] || []);
        const selectedIndex = Number(e.detail.value);
        const selectedValue = options[selectedIndex];
        if (!field || !indexField || !selectedValue) {
            return;
        }
        this.setData({
            [field]: selectedValue,
            [indexField]: selectedIndex,
        });
        this.refreshTemplatePreview();
    },
    onEstimateCost() {
        const data = this.data;
        const context = this.templateContext;
        const input = this.estimateInput();
        const { footprintArea, buildingArea, floorCount } = input;
        const firstFloorHeight = toPositiveNumber(data.firstFloorHeight);
        const upperFloorHeight = toPositiveNumber(data.upperFloorHeight);
        let error = '';
        if (!data.province || !data.city)
            error = '请选择所在地区';
        else if (!footprintArea)
            error = '请填写建筑占地面积';
        else if (!buildingArea)
            error = '请填写总建筑面积';
        else if (buildingArea < footprintArea)
            error = '总建筑面积不能小于占地面积';
        else if (!floorCount)
            error = '楼层数请填写1至20的整数';
        else if (!context && !firstFloorHeight)
            error = '请填写首层高度';
        else if (!context && floorCount > 1 && !upperFloorHeight)
            error = '请填写其他楼层高度';
        else if (data.templateMode && (!context || !(0, templateBudget_1.isTemplateEstimateInput)(input)))
            error = '请核对模板与面积参数';
        else if (!(0, buildingEstimate_1.validEstimateOptions)(input))
            error = '请重新选择建筑参数';
        if (error) {
            wx.showToast({ title: error, icon: 'none' });
            return;
        }
        const token = String(wx.getStorageSync('token') || '');
        const userInfo = wx.getStorageSync('userInfo') || {};
        const userID = Number(userInfo.id || 0);
        const profileToken = String(userInfo.token || '');
        if (!token || (profileToken && profileToken !== token) || !Number.isInteger(userID) || userID <= 0) {
            wx.showModal({
                title: '提示',
                content: '登录后可保存本次测算结果',
                confirmText: '去登录',
                success: (res) => {
                    if (!res.confirm)
                        return;
                    if (context && !token)
                        this.pendingGuestEstimate = input;
                    wx.navigateTo({ url: '/pages/login/login?from=ai-action' });
                },
            });
            return;
        }
        const result = (0, buildingEstimate_1.estimateTotalCost)(input, context?.reference.rates);
        // 保存本次提交的信息快照，避免再次编辑表单后报告内容与金额不一致。
        const basicInfo = [
            { label: '所在地区', value: `${data.province} / ${data.city}`, fullWidth: true },
            { label: '建筑占地面积', value: `${footprintArea}㎡` },
            { label: '总建筑面积', value: `${buildingArea}㎡` },
            { label: '楼层数', value: `${floorCount}层` },
            { label: '首层高度', value: context ? '待设计确认' : `${firstFloorHeight}m` },
            { label: '其他楼层高度', value: floorCount > 1 ? (context ? '待设计确认' : `${upperFloorHeight}m`) : '不适用' },
            { label: '地下室形式', value: data.basementType },
            { label: '建筑风格', value: data.buildingStyle },
            { label: '结构形式', value: data.structureType },
            { label: '屋顶形式', value: data.roofType },
            { label: '外立面样式', value: data.facadeStyle },
            { label: '建筑基础', value: data.foundationType },
            { label: '装修标准', value: context ? '室内装修另计' : data.decorationStyle },
            { label: '门窗标准', value: data.windowStandard },
        ];
        try {
            wx.setStorageSync(`${RESULT_STORAGE_KEY}:${userID}`, {
                version: 4,
                ...(context ? { templateEstimate: { context, input } } : {}),
                estimatedTotalCost: (0, buildingEstimate_1.formatWan)(result.totalCost),
                estimatedUnitCost: `${result.unitCost}元/㎡`,
                totalLabel: result.totalLabel,
                unitLabel: result.unitLabel,
                basicInfo,
                costBreakdown: result.breakdown,
                dynamicNotes: context
                    ? [...result.dynamicNotes, '计价面积为地上建面。地下室单列，桩基待核，未含室内装修和庭院。']
                    : result.dynamicNotes,
            });
        }
        catch (error) {
            console.error('保存造价测算报告失败:', error);
            wx.showToast({ title: '报告保存失败，请重试', icon: 'none' });
            return;
        }
        wx.navigateTo({
            url: '/pages/aicostresult/aicostresult',
            fail: () => {
                wx.showToast({ title: '测算报告打开失败，请重试', icon: 'none' });
            },
        });
    },
});
