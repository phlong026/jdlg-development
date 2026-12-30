"use strict";
// pages/template/template.ts
Object.defineProperty(exports, "__esModule", { value: true });
const asset_1 = require("../../utils/asset");
const perf_1 = require("../../utils/perf");
const shareImage_1 = require("../../utils/shareImage");
const { hasCompleteProfile } = require('../../components/nickname-guard/profile-validation');
const templateBudget_1 = require("../../utils/templateBudget");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const TEMPLATE_CARD_COLUMN_WIDTH_RPX = 347;
const DEFAULT_CARD_MEDIA_HEIGHT_RPX = 320;
function templateSquareTimelineShare() {
    return { title: '模板广场', imageUrl: (0, shareImage_1.contentShareFallbackImage)(true) };
}
function hasRegisteredSession() {
    if (typeof wx.getStorageSync !== 'function')
        return false;
    const token = String(wx.getStorageSync('token') || '');
    if (!token)
        return false;
    const profile = wx.getStorageSync('userInfo') || {};
    return (!profile.token || String(profile.token) === token) && hasCompleteProfile(profile);
}
const storedThumbRoot = 'https://static.jiadilingguang.com/ai_assets/derived_images/templates/';
// Only the public 480px transformations and generated list assets are bounded.
// Leave originals, arbitrary hosts and URLs bearing credentials to the native view.
function isListThumbnail(src) {
    const prefix = 'https://static.jiadilingguang.com/';
    if (!src.startsWith(prefix) || src.includes('#') || src.includes('..'))
        return false;
    const query = src.indexOf('?');
    if (query >= 0)
        return src.slice(query) === '?imageView2/2/w/480/format/jpg/q/74';
    if (src.startsWith(prefix + 'derived_images/templates/'))
        return src.endsWith('_list_thumb.jpg');
    // The production COS object root precedes the namespace and 40-digit asset key.
    return src.startsWith(storedThumbRoot) && /^[A-Za-z0-9_-]+\/[a-f0-9]{40}_list_thumb\.jpg$/.test(src.slice(storedThumbRoot.length));
}
const TEMPLATE_DETAIL_CACHE_TTL = 2 * 60 * 1000;
const AI_TOOLS_MAIN_TAB = { label: '工具', value: 'ai_tools' };
const NEW_MINNAN_TOOL_MAIN_TAB = { label: '新闽派工具', value: 'new_minnan_tool' };
const TEMPLATE_MAIN_TABS = [
    { label: '场景', value: 'scene' },
    { label: '风格', value: 'style' },
    { label: '灵感', value: 'inspiration' },
    NEW_MINNAN_TOOL_MAIN_TAB,
    AI_TOOLS_MAIN_TAB,
];
const TEMPLATE_SUB_TAB_MAP = {
    scene: [
        { label: '乡墅外观', value: 'villa_exterior', parent: 'scene', keywords: ['乡墅', '别墅', '外观', '外立面', '门头', '立面'] },
        { label: '室内空间', value: 'interior_space', parent: 'scene', keywords: ['室内', '空间', '客厅', '卧室', '餐厅', '书房', '茶室', '门厅', '玄关'] },
        { label: '花园庭院', value: 'garden_courtyard', parent: 'scene', keywords: ['花园', '庭院', '景观', '院子', '露台', '庭景'] },
        { label: '改造翻新', value: 'renovation', parent: 'scene', keywords: ['改造', '翻新', '更新', '焕新', '旧房', '旧改'] },
        { label: '商业空间', value: 'commercial_space', parent: 'scene', keywords: ['商业', '民宿', '酒店', '餐饮', '咖啡', '展厅', '办公', '会所', '店铺'] },
        { label: '设计辅助', value: 'design_assist', parent: 'scene', keywords: ['设计辅助', '辅助', '分析', '方案', '提示词', '草图', '布局', '概念'] },
    ],
    style: [
        { label: '新闽派', value: 'new_minnan', parent: 'style', keywords: ['新闽派', '闽南', '闽式', '红砖'] },
        { label: '新中式', value: 'new_chinese', parent: 'style', keywords: ['新中式', '中式', '东方'] },
        { label: '现代风格', value: 'modern', parent: 'style', keywords: ['现代', '极简', '奶油', '侘寂', '原木', '简约'] },
        { label: '经典欧式', value: 'classic_european', parent: 'style', keywords: ['欧式', '法式', '复古', '古典'] },
        { label: '地域特色', value: 'regional', parent: 'style', keywords: ['地域', '在地', '地方', '本土', '民俗', '文化特色'] },
    ],
    inspiration: [
        { label: '乡建趋势', value: 'rural_trend', parent: 'inspiration', keywords: ['乡建', '趋势', '乡村振兴', '乡村建设'] },
        { label: '生活方式', value: 'lifestyle', parent: 'inspiration', keywords: ['生活方式', '适老', '养老', '长者', '老年', '无障碍', '儿童', '亲子', '成长', '陪伴', '家庭互动'] },
        { label: '地域文化', value: 'regional_culture', parent: 'inspiration', keywords: ['地域文化', '文化', '非遗', '在地'] },
        { label: '功能创新', value: 'function_innovation', parent: 'inspiration', keywords: ['功能创新', '创新', '收纳', '模块', '多功能'] },
        { label: '案例精选', value: 'selected_cases', parent: 'inspiration', keywords: ['案例', '精选', '合集', '样板', '实景'] },
    ],
};
function normalizeMainTabs(list) {
    const normalized = (Array.isArray(list) ? list : [])
        .map((item) => ({
        label: String(item?.label || '').trim(),
        value: String(item?.value || '').trim(),
    }))
        .filter((item) => item.label && item.value);
    const result = normalized.length ? normalized : TEMPLATE_MAIN_TABS.slice();
    const hasAIToolsTab = result.some((item) => item.value === AI_TOOLS_MAIN_TAB.value);
    if (!hasAIToolsTab) {
        const inspirationIndex = result.findIndex((item) => item.value === 'inspiration');
        if (inspirationIndex >= 0) {
            result.splice(inspirationIndex + 1, 0, AI_TOOLS_MAIN_TAB);
        }
        else {
            result.push(AI_TOOLS_MAIN_TAB);
        }
    }
    const hasNewMinnanToolTab = result.some((item) => item.value === NEW_MINNAN_TOOL_MAIN_TAB.value || item.label === NEW_MINNAN_TOOL_MAIN_TAB.label);
    if (!hasNewMinnanToolTab) {
        const aiToolsIndex = result.findIndex((item) => item.value === AI_TOOLS_MAIN_TAB.value);
        if (aiToolsIndex >= 0) {
            result.splice(aiToolsIndex, 0, NEW_MINNAN_TOOL_MAIN_TAB);
        }
        else {
            result.push(NEW_MINNAN_TOOL_MAIN_TAB);
        }
    }
    return result;
}
function normalizeSubTabs(list, mainTabs) {
    const mainValues = new Set(mainTabs.map((item) => item.value));
    const tabs = (Array.isArray(list) ? list : [])
        .map((item) => ({
        label: String(item?.label || '').trim(),
        value: String(item?.value || '').trim(),
        parent: String(item?.parent || '').trim(),
    }))
        .filter((item) => item.label && item.value && item.parent && mainValues.has(item.parent));
    // 运营可调整标签名称和编号。线上 villa_exterior 已表示展板设计，不能当作乡墅入口。
    const members = ['设计辅助', '文创产品', '展板设计']
        .map(label => tabs.find(tab => tab.parent === 'scene' && tab.label === label)?.value)
        .filter((value) => !!value);
    if (members.length) {
        tabs.push({ label: '综合设计', value: '__home_design__', parent: 'scene', memberValues: members });
    }
    return tabs;
}
function truncate(str, maxLen) {
    if (!str || typeof str !== 'string')
        return '';
    const cleanText = str.replace(/\s+/g, ' ').trim();
    if (cleanText.length <= maxLen)
        return cleanText;
    return `${cleanText.slice(0, maxLen)}...`;
}
function inferStyleTag(name, fallback) {
    if (name.includes('闽'))
        return '新闽派';
    if (name.includes('欧'))
        return '欧式';
    if (name.includes('中式'))
        return '新中式';
    if (name.includes('现代'))
        return '现代';
    return fallback;
}
function cleanDescription(description) {
    return String(description || '')
        .replace(/提示词[:：][\s\S]*/g, '')
        .replace(/\s+/g, ' ')
        .trim();
}
function normalizeImageUrl(url) {
    const cleanUrl = String(url || '').trim();
    if (!cleanUrl) {
        return (0, asset_1.resolveAssetPath)('/assets/images/home.jpg');
    }
    if (/^https?:\/\//i.test(cleanUrl)) {
        return (0, asset_1.normalizeCosUrl)(cleanUrl);
    }
    if (cleanUrl.startsWith('//')) {
        return (0, asset_1.normalizeCosUrl)(`https:${cleanUrl}`);
    }
    if (cleanUrl.startsWith('/')) {
        return `${API_BASE_URL}${cleanUrl}`;
    }
    return `${API_BASE_URL}/${cleanUrl}`;
}
function normalizePositiveNumber(value) {
    const num = Number(value);
    if (!Number.isFinite(num) || num <= 0) {
        return 0;
    }
    return Math.round(num);
}
function computeCardMediaHeightRpx(width, height) {
    const normalizedWidth = normalizePositiveNumber(width);
    const normalizedHeight = normalizePositiveNumber(height);
    if (!normalizedWidth || !normalizedHeight) {
        return DEFAULT_CARD_MEDIA_HEIGHT_RPX;
    }
    return Math.max(1, Math.round(TEMPLATE_CARD_COLUMN_WIDTH_RPX * normalizedHeight / normalizedWidth));
}
function withCardImageSize(card, width, height) {
    const imageWidth = normalizePositiveNumber(width || card.imageWidth);
    const imageHeight = normalizePositiveNumber(height || card.imageHeight);
    return {
        ...card,
        imageWidth: imageWidth || undefined,
        imageHeight: imageHeight || undefined,
        mediaHeightRpx: computeCardMediaHeightRpx(imageWidth, imageHeight),
    };
}
function requestListApi(path, data) {
    return new Promise((resolve) => {
        wx.request({
            url: `${API_BASE_URL}${path}`,
            method: 'GET',
            timeout: 15000,
            data,
            success: (res) => {
                const response = (res.data || {});
                if (res.statusCode === 409 && response.code === 409 && data?.square_exact && data.snapshot_id) {
                    resolve({ expired: true });
                    return;
                }
                if (res.statusCode !== 200 || !res.data || response.code !== 0) {
                    resolve(null);
                    return;
                }
                resolve(response.data && Array.isArray(response.data.list) ? response.data : null);
            },
            fail: () => {
                resolve(null);
            },
        });
    });
}
function requestTabConfig(withFirstPage) {
    return new Promise((resolve) => {
        wx.request({
            url: `${API_BASE_URL}/api/v1/miniprogram/templates/tab-config`,
            method: 'GET',
            timeout: 15000,
            data: withFirstPage ? { first_cards: 1 } : undefined,
            success: (res) => {
                const response = (res.data || {});
                if (res.statusCode !== 200 || !res.data || response.code !== 0) {
                    resolve(null);
                    return;
                }
                resolve(response.data || {});
            },
            fail: () => {
                resolve(null);
            },
        });
    });
}
function ensureAllTabPrefix(tabs, parent) {
    const hasAll = tabs.some((item) => !String(item.value || '').trim());
    if (hasAll) {
        return tabs;
    }
    return [{ label: '全部', value: '', parent }, ...tabs];
}
function getSubTabsByMainTab(mainTabValue, allSubTabs) {
    const currentParent = String(mainTabValue || '').trim();
    if (!currentParent || !Array.isArray(allSubTabs) || allSubTabs.length === 0) {
        return [];
    }
    const matched = allSubTabs.filter((item) => String(item.parent || '').trim() === currentParent);
    if (!matched.length) {
        return [];
    }
    return ensureAllTabPrefix(matched, currentParent);
}
function isRenovationTab(tab) {
    return tab.parent === 'scene' && ['改造翻新', '城市更新'].includes(tab.label);
}
function homeSelection(topic, mainTabs, allSubTabs) {
    const villa = topic === 'villa';
    const villaIndex = villa ? mainTabs.findIndex(tab => ['乡墅', '乡村别墅'].includes(tab.label)) : -1;
    const index = villaIndex >= 0 ? villaIndex : mainTabs.findIndex(tab => tab.value === 'scene');
    if (index < 0)
        return null;
    const subTabs = getSubTabsByMainTab(mainTabs[index].value, allSubTabs);
    if (villaIndex >= 0)
        return { index, subTabs, subIndex: subTabs.length ? 0 : -1 };
    const subIndex = subTabs.findIndex(tab => {
        if (villa)
            return ['乡墅外观', '乡村别墅', '乡墅'].includes(tab.label);
        if (topic === 'renovation')
            return isRenovationTab(tab);
        return topic === 'design' && !!tab.memberValues;
    });
    return subIndex >= 0 ? { index, subTabs, subIndex } : null;
}
function normalizeThirdTabs(list, subTabs) {
    const subValues = new Set(subTabs.map((item) => item.value));
    return (Array.isArray(list) ? list : [])
        .map((item) => ({
        label: String(item?.label || '').trim(),
        value: String(item?.value || '').trim(),
        parent: String(item?.parent || '').trim(),
    }))
        .filter((item) => item.label && item.value && item.parent && subValues.has(item.parent));
}
function getThirdTabsBySubTab(subTabValue, allThirdTabs) {
    const currentParent = String(subTabValue || '').trim();
    if (!currentParent || !Array.isArray(allThirdTabs) || allThirdTabs.length === 0) {
        return [];
    }
    const matched = allThirdTabs.filter((item) => String(item.parent || '').trim() === currentParent);
    if (!matched.length) {
        return [];
    }
    return [{ label: '全部', value: '', parent: currentParent }, ...matched];
}
function getTemplateFilterText(item) {
    return [
        String(item?.name || ''),
        String(item?.category || ''),
        String(item?.sub_tab || ''),
        String(item?.third_tab || ''),
        String(item?.main_tab || ''),
        cleanDescription(String(item?.description || '')),
    ].join(' ').toLowerCase();
}
function getInspirationFilterText(item) {
    const tags = Array.isArray(item?.tags) ? item.tags.join(' ') : '';
    return [
        String(item?.title || ''),
        cleanDescription(String(item?.description || '')),
        String(item?.scene || ''),
        String(item?.style || ''),
        String(item?.topic || ''),
        tags,
    ].join(' ').toLowerCase();
}
function matchesMainTabKeywords(text, mainTab) {
    const keywordMap = {
        scene: ['scene', '场景', '室内', '庭院', '花园', '改造', '商业', '设计辅助'],
        style: ['style', '风格', '闽', '中式', '现代', '欧式', '法式', '地域'],
        inspiration: ['inspiration', '灵感', '趋势', '生活方式', '文化', '创新', '案例'],
    };
    const baseKeywords = keywordMap[String(mainTab.value || '').trim()] || [];
    const dynamicKeywords = [String(mainTab.label || '').trim(), String(mainTab.value || '').trim()].filter(Boolean);
    return [...baseKeywords, ...dynamicKeywords].some((keyword) => text.includes(keyword.toLowerCase()));
}
function matchesSubTabKeywords(text, subTab) {
    if (!subTab || !String(subTab.value || '').trim()) {
        return true;
    }
    const keywords = (Array.isArray(subTab.keywords) ? subTab.keywords : []).concat([subTab.label, subTab.value]);
    return keywords.some((keyword) => String(keyword || '').trim() && text.includes(String(keyword).toLowerCase()));
}
function matchesThirdTab(item, thirdTab) {
    if (!thirdTab || !String(thirdTab.value || '').trim()) {
        return true;
    }
    return String(item?.third_tab || '').trim() === String(thirdTab.value || '').trim();
}
void TEMPLATE_SUB_TAB_MAP;
void getTemplateFilterText;
void matchesMainTabKeywords;
void matchesThirdTab;
function isInspirationMainTab(mainTab) {
    if (!mainTab) {
        return false;
    }
    const value = String(mainTab.value || '').trim().toLowerCase();
    const label = String(mainTab.label || '').trim();
    return value === 'inspiration' || label === '灵感';
}
function buildTags(item, currentMainLabel, currentSubLabel) {
    const name = String(item?.name || '').trim();
    const category = String(item?.category || '').trim();
    const subTab = String(item?.sub_tab || '').trim();
    const styleTag = inferStyleTag(name, '');
    return [currentMainLabel, currentSubLabel, styleTag, category, subTab]
        .map((tag) => truncate(String(tag || '').trim(), 6))
        .filter((tag, index, list) => Boolean(tag) && tag !== '全部' && list.indexOf(tag) === index)
        .slice(0, 3);
}
function buildInspirationTags(item, currentSubLabel) {
    const tags = Array.isArray(item?.tags) ? item.tags : [];
    return [currentSubLabel, String(item?.scene || ''), String(item?.style || ''), ...tags]
        .map((tag) => truncate(String(tag || '').trim(), 6))
        .filter((tag, index, list) => Boolean(tag) && tag !== '全部' && list.indexOf(tag) === index)
        .slice(0, 4);
}
function buildEmptyTip(mainLabel, subLabel = '') {
    const suffix = mainLabel === '灵感' ? '暂无灵感内容' : '暂无模板内容';
    return (!subLabel || subLabel === '全部') ? `${mainLabel} ${suffix}` : `${subLabel} ${suffix}`;
}
function buildSearchEmptyTip(mainLabel, keyword) {
    return mainLabel === '灵感' ? `未找到与“${keyword}”相关的灵感` : `未找到与“${keyword}”相关的模板`;
}
function buildSummaryText(mainLabel, subLabel, keyword) {
    if (keyword) {
        return `搜索“${keyword}” · ${subLabel === '全部' ? mainLabel : subLabel}`;
    }
    return subLabel === '全部' ? mainLabel : `${mainLabel} · ${subLabel}`;
}
function buildTemplateCard(item, currentMainLabel, currentSubLabel, index) {
    const title = String(item?.name || `模板方案 ${index + 1}`);
    const id = Number(item?.id) || index + 1;
    return withCardImageSize({
        id,
        image: normalizeImageUrl(String(item?.thumbnail || item?.preview_url || '')),
        displayTitle: truncate(title, 14),
        budget: item.budget_reference ? (0, templateBudget_1.budgetBadge)(item.budget_reference) : null,
        tags: buildTags(item, currentMainLabel, currentSubLabel),
        targetType: 'template',
        cardKey: `template-${id}-${index}`,
        mediaHeightRpx: DEFAULT_CARD_MEDIA_HEIGHT_RPX,
    }, Number(item?.image_width || 0), Number(item?.image_height || 0));
}
function buildInspirationCard(item, currentSubLabel, index) {
    const id = Number(item?.id) || index + 1;
    return withCardImageSize({
        id,
        image: normalizeImageUrl(String(item?.cover_image || item?.images?.[0] || '')),
        displayTitle: truncate(String(item?.title || `灵感内容 ${index + 1}`), 14),
        tags: buildInspirationTags(item, currentSubLabel),
        targetType: 'inspiration',
        cardKey: `inspiration-${id}-${index}`,
        mediaHeightRpx: DEFAULT_CARD_MEDIA_HEIGHT_RPX,
    }, Number(item?.image_width || 0), Number(item?.image_height || 0));
}
function matchesTemplateSelection(item, mainTab, subTab, thirdTab) {
    const itemMainTab = String(item?.main_tab || '').trim();
    const itemSubTab = String(item?.sub_tab || '').trim();
    const itemThirdTab = String(item?.third_tab || '').trim();
    if (itemMainTab !== String(mainTab.value || '').trim()) {
        return false;
    }
    if (subTab?.memberValues) {
        return subTab.memberValues.includes(itemSubTab);
    }
    if (subTab && String(subTab.value || '').trim() && itemSubTab !== String(subTab.value || '').trim()) {
        return false;
    }
    if (thirdTab && String(thirdTab.value || '').trim() && itemThirdTab !== String(thirdTab.value || '').trim()) {
        return false;
    }
    return true;
}
const TEMPLATE_FETCH_BATCH_SIZE = 500;
function paginateTemplateItems(items, page, pageSize) {
    const start = Math.max(page - 1, 0) * pageSize;
    return items.slice(start, start + pageSize);
}
async function requestTemplateListByMainTab(mainTab, subTab, thirdTab, keyword, page, pageSize, exact, snapshot, current, cards, first) {
    const path = keyword ? '/api/v1/miniprogram/templates/search' : '/api/v1/miniprogram/templates';
    const matches = (item) => matchesTemplateSelection(item, mainTab, subTab, thirdTab);
    if (exact && !subTab?.memberValues) {
        if (snapshot === '0')
            return { list: [], hasMore: false, snapshot };
        const useFirst = first && page === 1 && !snapshot && !keyword && !subTab?.value && !thirdTab?.value &&
            first.view === 'cards' && first.page === 1 && first.page_size === pageSize && first.main_tab === mainTab.value &&
            Array.isArray(first.list) && first.list.length <= pageSize && first.list.every(matches) &&
            typeof first.has_more === 'boolean' && Number.isSafeInteger(first.total) && first.total >= first.list.length &&
            typeof first.snapshot_id === 'string' && /^(0|[1-9][0-9]*)$/.test(first.snapshot_id) &&
            (first.snapshot_id !== '0' || (first.total === 0 && !first.has_more));
        const result = useFirst ? first : await requestListApi(path, {
            main_tab: mainTab.value, sub_tab: subTab?.value || '', third_tab: thirdTab?.value || '',
            ...(cards ? { view: 'cards' } : {}), square_exact: 1, page, page_size: pageSize, ...(keyword ? { keyword } : {}), ...(snapshot ? { snapshot_id: snapshot } : {}),
        });
        if (result?.expired)
            return { list: [], hasMore: false, expired: true };
        if (!result?.list || !result.list.every(matches) || !Number.isSafeInteger(result.total) || result.total < 0 ||
            typeof result.snapshot_id !== 'string' || !/^(0|[1-9][0-9]*)$/.test(result.snapshot_id) ||
            (snapshot && snapshot !== result.snapshot_id) || (result.total > 0 && result.snapshot_id === '0'))
            return null;
        const hasMore = typeof result.has_more === 'boolean' ? result.has_more : result.total > page * pageSize;
        return { list: result.list, hasMore, snapshot: result.snapshot_id, nextPage: page + 1 };
    }
    // 专题分组按各自的服务端页码交错展示，避免取整个场景库再截断到前 500 条。
    if (subTab && ((exact && subTab.memberValues) ||
        (!exact && !keyword && !thirdTab?.value && (subTab.memberValues || isRenovationTab(subTab))))) {
        const values = subTab.memberValues || [subTab.value];
        const size = Math.ceil(pageSize / values.length);
        // 后端只接收真实的二级分类。每组有自己的排名，不能向服务端提交虚拟标签或混用快照。
        const snapshots = snapshot ? snapshot.split(',') : [];
        if (snapshot && snapshots.length !== values.length)
            return { list: [], hasMore: false, expired: true };
        const pages = await Promise.all(values.map(async (value, i) => {
            if (exact) {
                return requestTemplateListByMainTab(mainTab, { ...subTab, value, memberValues: undefined }, thirdTab, keyword, page, size, true, snapshots[i] || '', current, cards);
            }
            const result = await requestListApi('/api/v1/miniprogram/templates', {
                ...(cards ? { view: 'cards' } : {}), main_tab: mainTab.value, sub_tab: value, page, page_size: size,
            });
            if (!result)
                return null;
            // 旧接口还会返回没有二级标签的模板，避免这些模板混入不同专题。
            const rows = result.list || [];
            return {
                list: rows.filter(item => item.main_tab === mainTab.value && item.sub_tab === value),
                hasMore: result.total === undefined ? rows.length === size : result.total > page * size,
            };
        }));
        if (pages.some(group => group?.expired))
            return { list: [], hasMore: false, expired: true };
        if (pages.some(group => !group))
            return null;
        const list = [];
        for (let i = 0; i < size; i++) {
            for (const group of pages) {
                if (group?.list[i])
                    list.push(group.list[i]);
            }
        }
        return {
            list,
            hasMore: pages.some(group => group?.hasMore),
            snapshot: exact ? pages.map(group => group?.hasMore ? group.snapshot : '0').join(',') : '',
        };
    }
    if (cards) {
        const result = await requestListApi(path, {
            view: 'cards',
            main_tab: mainTab.value,
            ...(subTab?.value ? { sub_tab: subTab.value } : {}),
            ...(thirdTab?.value ? { third_tab: thirdTab.value } : {}),
            ...(keyword ? { keyword } : {}),
            page,
            page_size: pageSize,
        });
        if (!result)
            return null;
        // Older servers include untagged descendants and ignore search filters.
        const rows = result.list || [];
        return {
            list: rows.filter(item => matchesTemplateSelection(item, mainTab, subTab, thirdTab)),
            hasMore: result.total === undefined ? rows.length === pageSize : result.total > page * pageSize,
        };
    }
    // Servers predating exact tag pagination still supply complete unfiltered
    // pages. Continue until one extra match proves there is another local page.
    if (!keyword && !isInspirationMainTab(mainTab) && !subTab?.value && !thirdTab?.value) {
        const result = await requestListApi(path, { main_tab: mainTab.value, page, page_size: pageSize });
        if (!result?.list)
            return null;
        return { list: result.list.filter(matches), hasMore: result.total === undefined ? result.list.length === pageSize : result.total > page * pageSize };
    }
    const filtered = [];
    const seen = new Set();
    for (let batch = 1; current(); batch++) {
        const result = await requestListApi(path, {
            ...(keyword ? { keyword } : { main_tab: mainTab.value }), page: batch, page_size: TEMPLATE_FETCH_BATCH_SIZE,
        });
        if (!result?.list || !current())
            return null;
        const before = seen.size;
        for (const item of result.list) {
            const id = String(item.id ?? '');
            if (!id)
                return null;
            if (seen.has(id))
                continue;
            seen.add(id);
            if (matches(item))
                filtered.push(item);
            if (filtered.length > page * pageSize)
                return { list: paginateTemplateItems(filtered, page, pageSize), hasMore: true };
        }
        const more = result.total === undefined ? result.list.length === TEMPLATE_FETCH_BATCH_SIZE : result.total > batch * TEMPLATE_FETCH_BATCH_SIZE;
        if (!more)
            return { list: paginateTemplateItems(filtered, page, pageSize), hasMore: false };
        if (seen.size === before)
            return null;
    }
    return null;
}
async function requestInspirationListBySubTab(keyword, page, pageSize, subTab) {
    const result = await requestListApi('/api/v1/miniprogram/inspirations', {
        keyword,
        page,
        page_size: pageSize,
    });
    if (!result) {
        return null;
    }
    const rows = result.list || [];
    const list = rows.filter(item => matchesSubTabKeywords(getInspirationFilterText(item), subTab));
    return {
        list,
        hasMore: result.total === undefined ? rows.length === pageSize : result.total > page * pageSize,
    };
}
function splitWaterfallColumns(cards, left, right) {
    const leftColumnCards = [];
    const rightColumnCards = [];
    let leftWeight = left.reduce((sum, item) => sum + Number(item.mediaHeightRpx || DEFAULT_CARD_MEDIA_HEIGHT_RPX) + (item.budget ? 112 : 0) + 18, 0);
    let rightWeight = right.reduce((sum, item) => sum + Number(item.mediaHeightRpx || DEFAULT_CARD_MEDIA_HEIGHT_RPX) + (item.budget ? 112 : 0) + 18, 0);
    cards.forEach((item, index) => {
        const weight = Number(item.mediaHeightRpx || DEFAULT_CARD_MEDIA_HEIGHT_RPX) + (item.budget ? 112 : 0) + 18 + item.displayTitle.length * 1.6 + item.tags.length * 4 + (index % 3) * 8;
        if (leftWeight <= rightWeight) {
            leftColumnCards.push(item);
            leftWeight += weight;
            return;
        }
        rightColumnCards.push(item);
        rightWeight += weight;
    });
    return {
        leftColumnCards,
        rightColumnCards,
    };
}
function getNavLayout() {
    try {
        const systemInfo = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
        const menuRect = typeof wx.getMenuButtonBoundingClientRect === 'function' ? wx.getMenuButtonBoundingClientRect() : null;
        const safeTop = Number(systemInfo.statusBarHeight || systemInfo.safeArea?.top || 0);
        if (menuRect) {
            return {
                navSafeTop: safeTop,
                navBarHeight: Number(menuRect.bottom + menuRect.top - safeTop),
                navContentHeight: Number(menuRect.height),
                navSideWidth: Number(systemInfo.windowWidth - menuRect.left),
            };
        }
        return {
            navSafeTop: 20,
            navBarHeight: 64,
            navContentHeight: 44,
            navSideWidth: 96,
        };
    }
    catch (error) {
        return {
            navSafeTop: 20,
            navBarHeight: 64,
            navContentHeight: 44,
            navSideWidth: 96,
        };
    }
}
function buildTemplateCacheKey(mainTabValue, subTabValue, thirdTabValue, keyword) {
    return [String(mainTabValue || '').trim(), String(subTabValue || '').trim(), String(thirdTabValue || '').trim(), String(keyword || '').trim().toLowerCase()].join('::');
}
function buildDetailCacheKey(targetType, id) {
    return targetType === 'template' ? `template-detail:public:${Number(id || 0)}` : `inspiration-detail:${Number(id || 0)}`;
}
Page({
    __tabScrollTop: 0,
    exactPaging: false,
    templateSnapshot: '',
    templateFirstPageCache: {},
    requestSerial: 0,
    pendingHomeTopic: '',
    loadingTabConfig: false,
    hasTopicConfig: false,
    cardsProjection: false,
    thumbHidden: false,
    thumbWeakNetwork: true,
    networkCheck: 0,
    firstThumbReady: false,
    startNextThumbs: undefined,
    cancelThumbs: undefined,
    usingInspirationFeed: false,
    imageSizeCache: {},
    data: {
        contentReady: false,
        navSafeTop: 0,
        navBarHeight: 96,
        navContentHeight: 44,
        navSideWidth: 88,
        mainTabs: [],
        allSubTabs: [],
        subTabs: [],
        allThirdTabs: [],
        thirdTabs: [],
        currentMainTabIndex: -1,
        currentSubTabIndex: -1,
        currentThirdTabIndex: -1,
        searchInputValue: '',
        searchKeyword: '',
        resultSummaryText: buildSummaryText('场景', '乡墅外观', ''),
        hasBuildingBudget: false,
        displayCards: [],
        leftColumnCards: [],
        rightColumnCards: [],
        skeletonCards: [0, 1, 2, 3],
        loading: true,
        initialLoadPending: true,
        page: 1,
        pageSize: 12,
        hasMore: true,
        listRetryMode: '',
        emptyTipText: buildEmptyTip('场景', '乡墅外观'),
    },
    onPageScroll(event) {
        this.__tabScrollTop = event.scrollTop;
    },
    syncTabBar() {
        const tabBar = typeof this.getTabBar === 'function' ? this.getTabBar() : null;
        if (tabBar && typeof tabBar.setCurrent === 'function') {
            tabBar.setCurrent(1);
        }
    },
    onLoad() {
        this.setData(getNavLayout());
        this.initializePage();
    },
    onShow() {
        this.thumbHidden = false;
        // Missing or unresolved network information never opts into extra traffic.
        this.thumbWeakNetwork = true;
        const check = ++this.networkCheck;
        if (wx.getNetworkType) {
            wx.getNetworkType({ success: (network) => {
                    if (check !== this.networkCheck || this.thumbHidden)
                        return;
                    this.thumbWeakNetwork = !!network.weakNet ||
                        !['wifi', '4g', '5g'].includes(network.networkType);
                    if (!this.thumbWeakNetwork)
                        this.promoteMountedThumbnails();
                } });
        }
        this.syncTabBar();
        const global = getApp().globalData;
        if (global?.homeTemplateEntry) {
            this.pendingHomeTopic = global.homeTemplateEntry.topic;
            delete global.homeTemplateEntry;
            delete global.designerTemplateEntry;
        }
        else if (global?.designerTemplateEntry) {
            this.pendingHomeTopic = '';
        }
        if (this.loadingTabConfig)
            return;
        if (this.data.listRetryMode === 'config' || (this.pendingHomeTopic && !this.hasTopicConfig)) {
            void this.initializePage();
            return;
        }
        if (!this.consumeHomeEntry())
            this.consumeDesignerEntry();
    },
    consumeHomeEntry() {
        if (!this.pendingHomeTopic || !this.data.mainTabs.length)
            return false;
        const target = homeSelection(this.pendingHomeTopic, this.data.mainTabs, this.data.allSubTabs);
        this.pendingHomeTopic = '';
        if (!target) {
            wx.showToast({ title: '该专题暂未配置，已打开模板广场', icon: 'none' });
        }
        const { index, subIndex, subTabs } = target || {
            index: 0, subIndex: 0, subTabs: getSubTabsByMainTab(this.data.mainTabs[0].value, this.data.allSubTabs),
        };
        this.openTemplateSelection(index, subTabs, subIndex);
        return true;
    },
    onHide() {
        this.thumbHidden = true;
        this.cancelThumbs?.(true);
    },
    onUnload() {
        this.thumbHidden = true;
        this.cancelThumbs?.(false);
        this.requestSerial++;
    },
    consumeDesignerEntry() {
        const app = getApp();
        const entry = app.globalData?.designerTemplateEntry;
        if (!entry || this.loadingTabConfig || !this.data.mainTabs.length)
            return false;
        delete app.globalData.designerTemplateEntry;
        const index = this.data.mainTabs.findIndex(tab => tab.value === entry);
        if (index < 0) {
            wx.showToast({ title: '该专题暂未配置', icon: 'none' });
            return false;
        }
        this.__tabScrollTop = 0;
        const tab = this.data.mainTabs[index];
        const subTabs = getSubTabsByMainTab(tab.value, this.data.allSubTabs || []);
        const preferred = entry === 'inspiration' ? subTabs.findIndex(tab => tab.value === 'selected_cases') : 0;
        const subIndex = preferred < 0 ? 0 : preferred;
        this.openTemplateSelection(index, subTabs, subIndex);
        return true;
    },
    openTemplateSelection(index, subTabs, subIndex) {
        const thirdTabs = getThirdTabsBySubTab(subTabs[subIndex]?.value || '', this.data.allThirdTabs);
        // 从其他页进入时替换正在加载的旧列表，loadTemplates 用 requestSerial 丢弃迟到响应。
        this.setData({
            currentMainTabIndex: index, subTabs, currentSubTabIndex: subIndex,
            thirdTabs, currentThirdTabIndex: thirdTabs.length ? 0 : -1,
            searchKeyword: '', searchInputValue: '', page: 1, hasMore: true, loading: false,
            displayCards: [], leftColumnCards: [], rightColumnCards: [], hasBuildingBudget: false,
        });
        wx.pageScrollTo?.({ scrollTop: 0, duration: 0 });
        void this.loadTemplates(true);
    },
    async onPullDownRefresh() {
        try {
            if (!this.data.mainTabs.length || this.data.loading)
                return;
            this.templateFirstPageCache = {};
            for (const card of this.data.displayCards) {
                if (card.targetType !== 'template')
                    continue;
                const key = buildDetailCacheKey('template', card.id);
                (0, perf_1.clearPageCache)(key);
                (0, perf_1.clearPageCache)(key + ':pending');
            }
            await this.loadTemplates(true);
        }
        finally {
            wx.stopPullDownRefresh();
        }
    },
    async onReachBottom() {
        if (this.data.hasMore && !this.data.loading && !this.data.listRetryMode) {
            await this.loadTemplates(false);
        }
    },
    async retryTemplateList() {
        if (this.data.listRetryMode === 'config') {
            await this.initializePage();
            return;
        }
        if (this.data.listRetryMode && !this.data.loading) {
            await this.loadTemplates(this.data.listRetryMode === 'first');
        }
    },
    showTemplateListFailure(reset, message) {
        if (reset) {
            this.syncWaterfallCards([]);
        }
        this.setData({
            loading: false,
            contentReady: !reset,
            listRetryMode: reset ? 'first' : 'more',
            resultSummaryText: message,
        });
    },
    onShareAppMessage() {
        return {
            title: '模板广场',
            path: '/pages/template/template',
            imageUrl: (0, shareImage_1.contentShareFallbackImage)(),
        };
    },
    getTimelineSharePayload: templateSquareTimelineShare,
    onShareTimeline: templateSquareTimelineShare,
    getCurrentMainTab() {
        return this.data.mainTabs[this.data.currentMainTabIndex] || this.data.mainTabs[0] || TEMPLATE_MAIN_TABS[0];
    },
    getCurrentSubTab() {
        return this.data.subTabs[this.data.currentSubTabIndex] || this.data.subTabs[0];
    },
    getCurrentThirdTab() {
        return this.data.thirdTabs[this.data.currentThirdTabIndex];
    },
    syncWaterfallCards(cards, append = false) {
        const displayCards = cards.map(card => {
            if (card.imageWidth && card.imageHeight)
                return withCardImageSize(card);
            const size = this.imageSizeCache[card.image];
            return withCardImageSize(card, size?.width, size?.height);
        });
        this.cancelThumbs?.(append);
        if (!append)
            this.firstThumbReady = false;
        const columns = splitWaterfallColumns(displayCards, append ? this.data.leftColumnCards : [], append ? this.data.rightColumnCards : []);
        // Render three rows directly. For the following three, give the visible
        // cards a head start and use a single owner for each network transfer.
        const pending = [];
        if (!this.thumbHidden && !this.thumbWeakNetwork && typeof wx !== 'undefined' && typeof wx.getImageInfo === 'function') {
            const visible = new Set([...columns.leftColumnCards.slice(0, 3), ...columns.rightColumnCards.slice(0, 3)].map(card => card.image));
            for (const column of ['leftColumnCards', 'rightColumnCards']) {
                const start = append ? this.data[column].length : 0;
                const cards = columns[column];
                for (let i = 3; i < Math.min(6, cards.length); i++) {
                    const card = cards[i];
                    if (card.targetType !== 'template' || visible.has(card.image) || !isListThumbnail(card.image))
                        continue;
                    cards[i] = { ...card, thumbPending: true };
                    pending.push({ column, index: start + i, card });
                }
            }
        }
        const hasBuildingBudget = displayCards.some(item => item.budget?.label === '参考价');
        if (!append) {
            this.setData({ displayCards, ...columns, hasBuildingBudget });
            this.prepareThumbnails(pending, 'mount');
            return;
        }
        // Keep every existing card in its original column, including after an image load.
        const patch = {};
        if (hasBuildingBudget && !this.data.hasBuildingBudget)
            patch.hasBuildingBudget = true;
        const additions = { displayCards, ...columns };
        for (const field of ['displayCards', 'leftColumnCards', 'rightColumnCards']) {
            const start = this.data[field].length;
            additions[field].forEach((card, index) => { patch[`${field}[${start + index}]`] = card; });
        }
        if (displayCards.length)
            this.setData(patch);
        this.prepareThumbnails(pending);
    },
    // Network detection can finish after the first cards were mounted. Only
    // change lazy-load in place: remounting or probing could duplicate a request.
    promoteMountedThumbnails() {
        const { displayCards, pageSize, leftColumnCards, rightColumnCards } = this.data;
        if (!displayCards.length || displayCards.length > pageSize || this.cancelThumbs)
            return;
        const counts = new Map();
        for (const card of [...leftColumnCards, ...rightColumnCards]) {
            counts.set(card.image, (counts.get(card.image) || 0) + 1);
        }
        const slots = [];
        for (const column of ['leftColumnCards', 'rightColumnCards']) {
            this.data[column].slice(3, 6).forEach((card, offset) => {
                if (card.targetType !== 'template' || counts.get(card.image) !== 1 || !isListThumbnail(card.image) ||
                    card.thumbPending || card.thumbEager || card.thumbRetry || card.thumbPath)
                    return;
                slots.push({ column, index: offset + 3, card });
            });
        }
        this.prepareThumbnails(slots, 'promote');
    },
    prepareThumbnails(slots, phase = 'append') {
        if (!slots.length)
            return;
        const firstPage = phase !== 'append';
        const active = new Set(slots);
        const release = (restore) => {
            clearTimeout(launch);
            clearTimeout(expiry);
            this.startNextThumbs = undefined;
            const patch = {};
            if (restore && phase !== 'promote')
                active.forEach(({ column, index }) => {
                    patch[`${column}[${index}].thumbPending`] = false;
                });
            active.clear();
            this.cancelThumbs = undefined;
            if (Object.keys(patch).length)
                this.setData(patch);
        };
        const finish = (group, path, eager = false) => {
            const patch = {};
            for (const slot of group) {
                if (!active.delete(slot))
                    continue;
                const { column, index, card } = slot;
                const current = this.data[column][index];
                if (current?.cardKey !== card.cardKey || current.image !== card.image)
                    continue;
                const field = `${column}[${index}]`;
                if (phase !== 'promote')
                    patch[field + '.thumbPending'] = false;
                if (path)
                    patch[field + '.thumbPath'] = path;
                if (eager)
                    patch[field + '.thumbEager'] = true;
            }
            if (!active.size && this.cancelThumbs === release)
                release(false);
            if (Object.keys(patch).length)
                this.setData(patch);
        };
        // Give the first three rows a head start on the shared connection. A
        // cached first image can release the queue immediately, even with known dimensions.
        const start = () => {
            clearTimeout(launch);
            this.startNextThumbs = undefined;
            if (this.thumbWeakNetwork || this.thumbHidden)
                return release(true);
            const byUrl = new Map();
            for (const slot of slots) {
                const url = slot.card.image;
                const group = byUrl.get(url);
                if (group)
                    group.push(slot);
                else
                    byUrl.set(url, [slot]);
            }
            const direct = [];
            byUrl.forEach((group, src) => {
                if (firstPage && group.length === 1) {
                    direct.push(group[0]);
                    return;
                }
                const ready = (path) => finish(group, path);
                try {
                    wx.getImageInfo({ src, success: info => ready(info.path), fail: () => ready() });
                }
                catch {
                    ready();
                }
            });
            if (direct.length)
                finish(direct, undefined, true);
        };
        // Keep the existing next-tick path for legacy cards and small on-demand
        // renditions. Newly recognised COS album thumbnails can saturate the link.
        const hold = firstPage && !this.firstThumbReady && slots.some(slot => slot.card.image.startsWith(storedThumbRoot));
        const launch = setTimeout(start, hold ? 72 : 0);
        if (hold)
            this.startNextThumbs = start;
        // Some clients never report a failed image. Native lazy loading is the fallback.
        const expiry = setTimeout(() => release(true), 800);
        this.cancelThumbs = release;
    },
    onThumbnailError(event) {
        const { column, index, key, src, local, eager } = event.currentTarget.dataset;
        if (column !== 'leftColumnCards' && column !== 'rightColumnCards')
            return;
        const card = this.data[column][Number(index)];
        if (!card || card.cardKey !== key || card.image !== src)
            return;
        const field = `${column}[${Number(index)}]`;
        if (local && card.thumbPath === local) {
            this.setData({ [field + '.thumbPath']: '' });
        }
        else if (eager && card.thumbEager) {
            // The lazy branch creates a fresh node, so the unchanged URL gets one retry.
            this.setData({ [field + '.thumbEager']: false, [field + '.thumbRetry']: true });
        }
    },
    onCardImageLoad(event) {
        const { column, index, key, src } = event.currentTarget.dataset;
        if (column !== 'leftColumnCards' && column !== 'rightColumnCards')
            return;
        const card = this.data[column][Number(index)];
        if (!card || card.cardKey !== key || card.image !== src)
            return;
        if (Number(index) < 3) {
            this.firstThumbReady = true;
            this.startNextThumbs?.();
        }
        if (card.imageWidth && card.imageHeight)
            return;
        const width = normalizePositiveNumber(event.detail.width);
        const height = normalizePositiveNumber(event.detail.height);
        if (!width || !height)
            return;
        this.imageSizeCache[card.image] = { width, height };
        const mediaHeight = computeCardMediaHeightRpx(width, height);
        if (mediaHeight !== card.mediaHeightRpx)
            this.setData({ [`${column}[${index}].mediaHeightRpx`]: mediaHeight });
    },
    prefetchCardDetail(card) {
        if (!hasRegisteredSession()) {
            return;
        }
        if (!card || !Number(card.id) || (card.targetType !== 'template' && card.targetType !== 'inspiration')) {
            return;
        }
        const targetType = card.targetType === 'inspiration' ? 'inspiration' : 'template';
        const cacheKey = buildDetailCacheKey(targetType, Number(card.id));
        const pendingKey = cacheKey + ':pending';
        if ((0, perf_1.getPageCache)(cacheKey) || (0, perf_1.getPageCache)(pendingKey))
            return;
        // Share only the public JSON. An explicit refresh or eviction must also
        // invalidate the result of a prefetch that has not returned yet.
        let resolvePending;
        const pending = new Promise((resolve) => { resolvePending = resolve; });
        (0, perf_1.setPageCache)(pendingKey, pending, 11000);
        const finish = (result) => {
            if ((0, perf_1.getPageCache)(pendingKey) !== pending) {
                resolvePending(null);
                return;
            }
            (0, perf_1.clearPageCache)(pendingKey);
            if (result)
                (0, perf_1.setPageCache)(cacheKey, result, TEMPLATE_DETAIL_CACHE_TTL);
            resolvePending(result);
        };
        wx.request({
            url: targetType === 'template'
                ? `${API_BASE_URL}/api/v1/miniprogram/templates/${Number(card.id)}`
                : `${API_BASE_URL}/api/v1/miniprogram/inspirations/${Number(card.id)}`,
            method: 'GET',
            timeout: 10000,
            success: (res) => {
                const response = (res.data || {});
                const valid = res.statusCode === 200 && response.code === 0 && response.data
                    && (targetType !== 'template' || Number(response.data.id) === Number(card.id));
                finish(valid ? response.data : null);
            },
            fail: () => finish(null),
        });
    },
    warmLeadingCards(cards, count = 2) {
        const nextCards = Array.isArray(cards) ? cards.filter((item) => item) : [];
        if (!nextCards.length) {
            return;
        }
        if (!this.cardsProjection)
            void (0, perf_1.prefetchImages)(nextCards.map((item) => item.image), count);
        nextCards.slice(0, count).forEach((item) => this.prefetchCardDetail(item));
    },
    async initializePage() {
        if (this.loadingTabConfig)
            return;
        this.loadingTabConfig = true;
        const serial = ++this.requestSerial;
        if (this.data.listRetryMode || this.data.displayCards.length) {
            this.setData({ loading: true, listRetryMode: '', displayCards: [], leftColumnCards: [], rightColumnCards: [], hasBuildingBudget: false });
        }
        const global = getApp().globalData;
        const entry = this.pendingHomeTopic || global?.homeTemplateEntry || global?.designerTemplateEntry;
        const tabConfig = await requestTabConfig(!entry);
        if (serial !== this.requestSerial)
            return;
        this.cardsProjection = tabConfig?.square_exact === true || tabConfig?.cards === true;
        this.loadingTabConfig = false;
        this.hasTopicConfig = !!(tabConfig?.main_tabs?.length && tabConfig?.sub_tabs?.length);
        if (!this.hasTopicConfig && this.pendingHomeTopic) {
            this.setData({ loading: false, hasMore: false, listRetryMode: 'config', resultSummaryText: '模板分类加载失败，请重试' });
            return;
        }
        this.exactPaging = tabConfig?.square_exact === true;
        const mainTabs = normalizeMainTabs(tabConfig?.main_tabs);
        if (!mainTabs.length) {
            this.syncWaterfallCards([]);
            this.setData({
                mainTabs: [],
                allSubTabs: [],
                allThirdTabs: [],
                subTabs: [],
                thirdTabs: [],
                currentMainTabIndex: -1,
                currentSubTabIndex: -1,
                currentThirdTabIndex: -1,
                loading: false,
                hasMore: false,
                resultSummaryText: '模板广场分类配置不可用',
                emptyTipText: '请先在管理端配置一级、二级、三级标签',
            });
            return;
        }
        const allSubTabs = normalizeSubTabs(tabConfig?.sub_tabs, mainTabs);
        const allThirdTabs = normalizeThirdTabs(tabConfig?.third_tabs, allSubTabs);
        const firstMain = mainTabs[0];
        const subTabs = getSubTabsByMainTab(firstMain?.value || '', allSubTabs);
        const firstSub = subTabs[0];
        const thirdTabs = getThirdTabsBySubTab(firstSub?.value || '', allThirdTabs);
        this.setData({
            mainTabs,
            allSubTabs,
            allThirdTabs,
            subTabs,
            thirdTabs,
            currentMainTabIndex: 0,
            currentSubTabIndex: firstSub ? 0 : -1,
            currentThirdTabIndex: thirdTabs.length ? 0 : -1,
            resultSummaryText: buildSummaryText(firstMain?.label || '模板广场', firstSub?.label || firstMain?.label || '模板广场', ''),
            emptyTipText: buildEmptyTip(firstMain?.label || '模板广场', firstSub?.label || ''),
        });
        this.setData({ loading: false });
        if (this.consumeHomeEntry() || this.consumeDesignerEntry())
            return;
        // A failed embedded read is an actual service failure. Keep the tabs and
        // offer retry instead of immediately repeating the expensive query.
        if (!entry && this.exactPaging && tabConfig?.first_cards_error) {
            this.showTemplateListFailure(true, tabConfig.first_cards_error === 503 ? '查询较多，请稍后重试' : '模板加载失败');
            return;
        }
        await this.loadTemplates(true, entry ? undefined : tabConfig?.first_cards);
    },
    async onMainTabTap(e) {
        if (this.data.loading)
            return;
        const index = Number(e.currentTarget.dataset.index);
        const tab = this.data.mainTabs[index];
        if (Number.isNaN(index) || index === this.data.currentMainTabIndex || !tab) {
            return;
        }
        if (tab.value === NEW_MINNAN_TOOL_MAIN_TAB.value || tab.label === NEW_MINNAN_TOOL_MAIN_TAB.label) {
            this.onNewMinnanToolTap();
            return;
        }
        if (tab.value === AI_TOOLS_MAIN_TAB.value) {
            wx.navigateTo({
                url: '/pages/aitools/aitools',
                fail: () => {
                    wx.showToast({
                        title: '页面跳转失败',
                        icon: 'none',
                    });
                },
            });
            return;
        }
        const nextSubTabs = getSubTabsByMainTab(tab.value, this.data.allSubTabs || []);
        const nextSubTab = nextSubTabs[0];
        const nextThirdTabs = getThirdTabsBySubTab(nextSubTab?.value || '', this.data.allThirdTabs || []);
        this.setData({
            currentMainTabIndex: index,
            subTabs: nextSubTabs,
            thirdTabs: nextThirdTabs,
            currentSubTabIndex: 0,
            currentThirdTabIndex: nextThirdTabs.length ? 0 : -1,
            page: 1,
            hasMore: true,
            resultSummaryText: buildSummaryText(tab.label, nextSubTab?.label || tab.label, this.data.searchKeyword),
            emptyTipText: buildEmptyTip(tab.label, nextSubTab?.label || ''),
        });
        this.loadTemplates(true);
    },
    async onSubTabTap(e) {
        if (this.data.loading)
            return;
        const index = Number(e.currentTarget.dataset.index);
        const subTab = this.data.subTabs[index];
        const currentMainTab = this.getCurrentMainTab();
        if (Number.isNaN(index) || index === this.data.currentSubTabIndex || !subTab) {
            return;
        }
        const nextThirdTabs = getThirdTabsBySubTab(subTab.value, this.data.allThirdTabs || []);
        this.setData({
            currentSubTabIndex: index,
            thirdTabs: nextThirdTabs,
            currentThirdTabIndex: nextThirdTabs.length ? 0 : -1,
            page: 1,
            hasMore: true,
            resultSummaryText: buildSummaryText(currentMainTab.label, subTab.label, this.data.searchKeyword),
            emptyTipText: buildEmptyTip(currentMainTab.label, subTab.label),
        });
        this.loadTemplates(true);
    },
    async onThirdTabTap(e) {
        if (this.data.loading)
            return;
        const index = Number(e.currentTarget.dataset.index);
        const thirdTab = this.data.thirdTabs[index];
        if (Number.isNaN(index) || index === this.data.currentThirdTabIndex || !thirdTab) {
            return;
        }
        this.setData({
            currentThirdTabIndex: index,
            page: 1,
            hasMore: true,
        });
        this.loadTemplates(true);
    },
    onNewMinnanToolTap() {
        wx.navigateTo({
            url: '/pages/newminnantool/newminnantool?code=new_minnan_tool',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onSearchInput(e) {
        this.setData({
            searchInputValue: String(e.detail.value || ''),
        });
    },
    onSearchConfirm() {
        if (this.data.loading)
            return;
        const keyword = String(this.data.searchInputValue || '').trim();
        const currentMainTab = this.getCurrentMainTab();
        if (!currentMainTab) {
            this.syncWaterfallCards([]);
            this.setData({
                loading: false,
                contentReady: false,
                hasMore: false,
                resultSummaryText: '模板广场分类配置不可用',
                emptyTipText: '请先在管理端配置一级、二级、三级标签',
            });
            return;
        }
        const currentSubTab = this.getCurrentSubTab();
        const currentThirdTab = this.getCurrentThirdTab();
        this.setData({
            searchKeyword: keyword,
            page: 1,
            hasMore: true,
            resultSummaryText: buildSummaryText(currentMainTab.label, (currentThirdTab && currentThirdTab.value ? currentThirdTab.label : '') || currentSubTab?.label || currentMainTab.label, keyword),
            emptyTipText: keyword ? buildSearchEmptyTip(currentMainTab.label, keyword) : buildEmptyTip(currentMainTab.label, currentSubTab?.label || ''),
        });
        this.loadTemplates(true);
    },
    onSearchClear() {
        if (this.data.loading)
            return;
        const currentMainTab = this.getCurrentMainTab();
        if (!currentMainTab) {
            return;
        }
        const currentSubTab = this.getCurrentSubTab();
        const currentThirdTab = this.getCurrentThirdTab();
        if (!this.data.searchKeyword && !this.data.searchInputValue) {
            return;
        }
        this.setData({
            searchInputValue: '',
            searchKeyword: '',
            page: 1,
            hasMore: true,
            resultSummaryText: buildSummaryText(currentMainTab.label, (currentThirdTab && currentThirdTab.value ? currentThirdTab.label : '') || currentSubTab?.label || currentMainTab.label, ''),
            emptyTipText: buildEmptyTip(currentMainTab.label, currentSubTab?.label || ''),
        });
        this.loadTemplates(true);
    },
    async loadTemplates(reset, first) {
        if (this.data.loading && !this.data.initialLoadPending) {
            return;
        }
        const currentMainTab = this.getCurrentMainTab();
        const currentSubTab = this.getCurrentSubTab();
        const currentThirdTab = this.getCurrentThirdTab();
        const currentMainLabel = currentMainTab.label;
        const currentSubLabel = currentSubTab?.label || currentMainLabel;
        const currentThirdLabel = currentThirdTab && String(currentThirdTab.value || '').trim() ? currentThirdTab.label : '';
        const keyword = String(this.data.searchKeyword || '').trim();
        let requestPage = reset ? 1 : this.data.page;
        // The snapshot is bound to the original keyword, all tags and page size.
        const currentCacheKey = this.exactPaging
            ? JSON.stringify([currentMainTab.value, currentSubTab?.value, currentSubTab?.memberValues,
                currentThirdTab?.value, keyword, this.data.pageSize])
            : buildTemplateCacheKey(currentMainTab.value, currentSubTab?.value || '', currentThirdTab?.value || '', keyword);
        const requestSerial = ++this.requestSerial;
        if (reset) {
            const cachedEntry = this.templateFirstPageCache[currentCacheKey];
            if (cachedEntry && (cachedEntry.expires > Date.now() || (!this.exactPaging && cachedEntry.expires === undefined)) && Array.isArray(cachedEntry.cards) && cachedEntry.cards.length > 0) {
                this.templateSnapshot = cachedEntry.snapshot || '';
                this.usingInspirationFeed = cachedEntry.cards[0].targetType === 'inspiration';
                this.syncWaterfallCards(cachedEntry.cards);
                this.warmLeadingCards(cachedEntry.cards, 2);
                this.setData({
                    loading: false,
                    contentReady: true,
                    listRetryMode: '',
                    page: cachedEntry.nextPage,
                    hasMore: cachedEntry.hasMore,
                    resultSummaryText: buildSummaryText(currentMainLabel, currentThirdLabel || currentSubLabel, keyword),
                    emptyTipText: keyword ? buildSearchEmptyTip(currentMainLabel, keyword) : buildEmptyTip(currentMainLabel, currentSubLabel),
                });
                return;
            }
        }
        this.setData({
            loading: true,
            initialLoadPending: false,
            contentReady: !reset,
            listRetryMode: '',
            resultSummaryText: buildSummaryText(currentMainLabel, currentThirdLabel || currentSubLabel, keyword),
            emptyTipText: keyword ? buildSearchEmptyTip(currentMainLabel, keyword) : buildEmptyTip(currentMainLabel, currentSubLabel),
        });
        let nextPage = requestPage + 1;
        const loadPage = async () => {
            let position = requestPage;
            let snapshot = reset ? '' : this.templateSnapshot;
            while (requestSerial === this.requestSerial) {
                const result = await requestTemplateListByMainTab(currentMainTab, currentSubTab, currentThirdTab, keyword, position, this.data.pageSize, this.exactPaging, snapshot, () => requestSerial === this.requestSerial, this.cardsProjection, first);
                if (requestSerial !== this.requestSerial)
                    return null;
                if (result?.expired) {
                    delete this.templateFirstPageCache[currentCacheKey];
                    this.showTemplateListFailure(true, '列表已过期，请刷新');
                    return result;
                }
                nextPage = result?.nextPage || position + 1;
                // Withdrawn cards keep their former slots. Cross an entirely withdrawn
                // page without switching to inspirations or losing the following page.
                if (!result?.hasMore || result.list.length)
                    return result;
                if (!this.exactPaging && (this.cardsProjection || position >= requestPage + 2))
                    return result;
                snapshot = result.snapshot || '';
                position = nextPage;
            }
            return null;
        };
        const inspiration = isInspirationMainTab(currentMainTab);
        const continuingFeed = inspiration && !reset && this.usingInspirationFeed;
        const result = continuingFeed ? null : await loadPage();
        if (requestSerial !== this.requestSerial || result?.expired)
            return;
        if (result)
            this.templateSnapshot = result.snapshot || '';
        // An older server searches across categories. A filtered page can be
        // empty even though the next page contains a matching template.
        const noTemplates = result ? !result.hasMore && !result.list.length : reset;
        const useFeed = continuingFeed || (inspiration && noTemplates && (reset || !this.data.displayCards.length));
        let mappedList;
        let nextHasMore;
        if (useFeed) {
            if (!continuingFeed)
                requestPage = 1;
            nextPage = requestPage + 1;
            const feed = await requestInspirationListBySubTab(keyword, requestPage, this.data.pageSize, currentSubTab);
            if (requestSerial !== this.requestSerial)
                return;
            if (!feed) {
                this.showTemplateListFailure(reset, '内容加载失败');
                return;
            }
            mappedList = feed.list.map((item, index) => buildInspirationCard(item, currentSubLabel, index));
            nextHasMore = feed.hasMore;
        }
        else if (result) {
            mappedList = result.list.map((item, index) => buildTemplateCard(item, currentMainLabel, currentSubLabel, index));
            nextHasMore = result.hasMore;
        }
        else {
            this.showTemplateListFailure(reset, '模板加载失败');
            return;
        }
        this.usingInspirationFeed = useFeed;
        this.syncWaterfallCards(mappedList, !reset);
        this.warmLeadingCards(mappedList, reset ? 2 : 1);
        if (reset) {
            this.templateFirstPageCache[currentCacheKey] = {
                snapshot: this.templateSnapshot,
                expires: Date.now() + 3 * 60 * 1000,
                cards: mappedList,
                hasMore: nextHasMore,
                nextPage,
            };
        }
        this.setData({
            loading: false,
            contentReady: true,
            page: nextPage,
            hasMore: nextHasMore,
            resultSummaryText: buildSummaryText(currentMainLabel, currentThirdLabel || currentSubLabel, keyword),
            emptyTipText: keyword ? buildSearchEmptyTip(currentMainLabel, keyword) : buildEmptyTip(currentMainLabel, currentSubLabel),
        });
    },
    showBudgetScope() {
        wx.showModal({
            title: '建房参考价包含哪些费用？',
            content: '按每套方案的默认面积和工艺，估算主体、屋顶、门窗、外墙、水电及选配地下室。桩基须按图纸核算，装修和庭院另计。图册精装交付价单列。点金额可查看明细、按自家需求调整。',
            showCancel: false, confirmText: '知道了',
        });
    },
    onBudgetTap(e) {
        const id = Number(e.currentTarget.dataset.id);
        if (this.data.displayCards.some(item => item.id === id && item.targetType === 'template' && item.budget)) {
            (0, templateBudget_1.openTemplateReference)(id);
        }
    },
    onCardTap(e) {
        const id = Number(e.currentTarget.dataset.id);
        const targetType = String(e.currentTarget.dataset.targetType || 'template');
        const localDemo = false;
        const targetCard = (this.data.displayCards || []).find((item) => Number(item.id) === id && item.targetType === targetType);
        if (localDemo) {
            wx.showToast({
                title: '当前为本地演示卡片，请等待模板接口恢复',
                icon: 'none',
            });
            return;
        }
        const detailUrl = targetType === 'inspiration'
            ? `/pages/inspirationdetail/inspirationdetail?id=${id}`
            : `/pages/templatesquaredetails/templatesquaredetails?id=${id}`;
        if (targetCard) {
            this.prefetchCardDetail(targetCard);
        }
        wx.navigateTo({
            url: detailUrl,
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onTabSwitch() { },
});
