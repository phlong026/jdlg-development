"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.isTemplateEstimateInput = isTemplateEstimateInput;
exports.referenceInput = referenceInput;
exports.budgetBadge = budgetBadge;
exports.isTemplateBudgetContext = isTemplateBudgetContext;
exports.templateImageURL = templateImageURL;
exports.templateGallery = templateGallery;
exports.templateSource = templateSource;
exports.templateBudgetContext = templateBudgetContext;
exports.rememberTemplateEstimate = rememberTemplateEstimate;
exports.savedTemplateEstimate = savedTemplateEstimate;
exports.openTemplateReference = openTemplateReference;
exports.adjustTemplateBudget = adjustTemplateBudget;
exports.consultTemplate = consultTemplate;
exports.receiveTemplateBudget = receiveTemplateBudget;
exports.receiveTemplateConsultation = receiveTemplateConsultation;
const asset_1 = require("./asset");
const buildingEstimate_1 = require("./buildingEstimate");
const consultation_navigation_1 = require("./consultation-navigation");
function validAmount(n, max = 100000) {
    return Number.isFinite(n) && n > 0 && n <= max && Number(n.toFixed(2)) === n;
}
function isTemplateEstimateInput(value) {
    const v = value;
    return !!v && validAmount(v.footprintArea) && validAmount(v.buildingArea) && v.buildingArea >= v.footprintArea
        && Number.isInteger(v.floorCount) && Number(v.floorCount) >= 1 && Number(v.floorCount) <= 20
        && v.foundationType === '桩基础' && v.structureType === '框架结构'
        && [v.roofType, v.basementType, v.facadeStyle, v.windowStandard].every(item => typeof item === 'string')
        && [v.province, v.city].every(item => item === undefined || (typeof item === 'string' && item.length <= 40))
        && (0, buildingEstimate_1.validEstimateOptions)(v);
}
function masterInput(m) {
    return {
        floorCount: m.floorCount, footprintArea: m.footprintArea, buildingArea: m.buildingArea,
        foundationType: '桩基础', structureType: '框架结构', basementType: m.basementType,
        roofType: m.roofType, facadeStyle: m.facadeStyle, windowStandard: m.windowStandard,
    };
}
function referenceInput(context) {
    return masterInput(context.reference.master);
}
function isPublishedReference(value) {
    const ref = value;
    const m = ref?.master;
    return !!m && Number.isSafeInteger(ref.version) && ref.version > 0
        && typeof m.id === 'string' && !!m.id.trim() && typeof m.name === 'string' && !!m.name.trim()
        && isTemplateEstimateInput(masterInput(m)) && (m.catalogPrice === undefined || validAmount(m.catalogPrice, 1e9))
        && !!ref.rates && typeof ref.rates === 'object' && !Array.isArray(ref.rates)
        && Object.values(ref.rates).every(rate => validAmount(rate));
}
function budgetBadge(value) {
    if (!isPublishedReference(value))
        return null;
    const { master: m, rates } = value;
    const price = m.catalogPrice || (0, buildingEstimate_1.estimateTotalCost)(masterInput(m), rates).totalCost;
    if (price < 50)
        return null;
    return {
        amount: m.catalogPrice ? String(Number((price / 10000).toFixed(2))) : (price / 10000).toFixed(2),
        label: m.catalogPrice ? '图册价' : '参考价',
        hint: m.catalogPrice ? '精装交付' : '地上' + m.buildingArea + '㎡ · ' + m.basementType,
    };
}
function isSource(value) {
    const c = value;
    return !!c && Number.isSafeInteger(c.templateId) && c.templateId > 0 && typeof c.title === 'string'
        && typeof c.image === 'string' && !!c.image.trim() && Number.isSafeInteger(c.imageIndex) && c.imageIndex >= 0;
}
function isTemplateBudgetContext(value) {
    return isSource(value) && isPublishedReference(value.reference);
}
// Keep legacy media in the same order as templateConsultationImages on the server.
function templateImageURL(value) {
    if (typeof value !== 'string')
        return '';
    const raw = value.trim();
    if (!raw || raw.startsWith('///') || raw.startsWith('?') || raw.startsWith('#') || raw.includes('\\'))
        return '';
    if (Array.from(raw).some(ch => !ch.trim() || ch.charCodeAt(0) < 32 || ch.charCodeAt(0) === 127))
        return '';
    let url = raw.startsWith('//') ? 'https:' + raw : raw;
    const lower = url.toLowerCase();
    if (!lower.startsWith('https://') && !lower.startsWith('http://')) {
        if (url.split('/')[0].split('?')[0].includes(':'))
            return '';
        url = 'https://api.jiadilingguang.com' + (url.startsWith('/') ? '' : '/') + url;
    }
    const host = url.slice(url.indexOf('://') + 3).split('/')[0].split('?')[0].split('#')[0];
    if (!host || host.includes('@') || host.startsWith(':'))
        return '';
    return (0, asset_1.normalizeCosUrl)(url);
}
function templateGallery(detail) {
    const first = templateImageURL(detail.preview_url) || templateImageURL(detail.thumbnail);
    let images = detail.images;
    if (typeof images === 'string' && images) {
        try {
            images = JSON.parse(images);
        }
        catch {
            console.warn('模板图片列表解析失败，使用封面');
        }
    }
    const list = Array.isArray(images) ? images.map(img => typeof img === 'string' ? templateImageURL(img)
        : templateImageURL(img?.image) || templateImageURL(img?.url) || templateImageURL(img?.preview_url)) : [];
    return Array.from(new Set([first, ...list].filter(Boolean)));
}
function templateSource(detail, imageIndex) {
    if (!detail)
        return null;
    const source = { templateId: Number(detail.id), title: String(detail.name || '模板方案'),
        imageIndex, image: templateGallery(detail)[imageIndex] };
    if (!isSource(source))
        return null;
    return isPublishedReference(detail.budget_reference) ? { ...source, reference: detail.budget_reference } : source;
}
function templateBudgetContext(detail, imageIndex) {
    const source = templateSource(detail, imageIndex);
    return isTemplateBudgetContext(source) ? source : null;
}
const saved = new Map();
function rememberTemplateEstimate(context, input) {
    if (!isTemplateBudgetContext(context) || !isTemplateEstimateInput(input))
        return;
    saved.set(context.templateId, { owner: (0, consultation_navigation_1.captureConsultationAccount)(), version: context.reference.version, input: { ...input } });
}
function savedTemplateEstimate(context) {
    const last = saved.get(context.templateId);
    if (!last)
        return;
    if (!last.owner.current()) {
        saved.delete(context.templateId);
        return;
    }
    return last.version === context.reference.version ? { ...last.input } : undefined;
}
function openTemplateReference(id, imageIndex = 0) {
    wx.navigateTo({ url: `/pages/aicost/reference?id=${id}&imageIndex=${imageIndex}`,
        fail: () => wx.showToast({ title: '参考价暂时无法打开', icon: 'none' }) });
}
// Login can finish between navigating from a public page and mounting the
// protected destination. Never hand a signed-in user's draft to another account.
function openWithSource(route, event, data) {
    const owner = wx.getStorageSync('token') ? (0, consultation_navigation_1.captureConsultationAccount)() : null;
    wx.navigateTo({
        url: route + '?source=template_budget',
        success: ({ eventChannel }) => {
            eventChannel.once(event + 'Request', () => eventChannel.emit(event, !owner || owner.current() ? data : null));
        },
        fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }),
    });
}
function adjustTemplateBudget(context) {
    openWithSource('/pages/aicost/aicost', 'templateEstimate', { context });
}
function consultTemplate(context, input, _location) {
    openWithSource('/pages/customerservice/customerservice', 'templateConsultation', { context, input });
}
function receiveTemplateBudget(page, receive) {
    return (0, consultation_navigation_1.requestConsultationData)(page.getOpenerEventChannel?.(), 'templateEstimateRequest', 'templateEstimate', item => receive(isTemplateBudgetContext(item?.context) ? item.context : null));
}
function receiveTemplateConsultation(page, receive) {
    return (0, consultation_navigation_1.requestConsultationData)(page.getOpenerEventChannel?.(), 'templateConsultationRequest', 'templateConsultation', item => {
        if (!item || !isSource(item.context) || (item.input !== undefined &&
            (!isTemplateBudgetContext(item.context) || !isTemplateEstimateInput(item.input))))
            return receive(null);
        receive(item);
    });
}
