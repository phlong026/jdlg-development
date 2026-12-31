"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const asset_1 = require("../../utils/asset");
const enterpriseWechat_1 = require("../../utils/enterpriseWechat");
const favoriteApi_1 = require("../../utils/favoriteApi");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const consultationRequests = require('../../utils/customer-service-requests');
const DEFAULT_CONSULT_WECHAT_TIP = '扫码添加企业微信，备注“设计咨询”，即可继续沟通服务内容、合作方式和报价。';
const WORK_COLUMN_WIDTH_RPX = 347;
const INITIAL_VISIBLE_WORK_COUNT = 24;
const WORK_COUNT_STEP = 24;
const ALL_WORK_STYLES = { label: '全部风格', value: '' };
const WORK_STYLES = [
    { label: '新闽派', value: 'new_minnan' },
    { label: '新中式', value: 'new_chinese' },
    { label: '现代风格', value: 'modern' },
    { label: '经典欧式', value: 'classic_european' },
    { label: '地域特色', value: 'regional' },
];
function normalizeImageUrl(url, fallback = '') {
    const cleanUrl = String(url || '').trim();
    if (!cleanUrl) {
        return fallback;
    }
    if (/^(https?:\/\/|wxfile:\/\/|file:\/\/|data:)/i.test(cleanUrl)) {
        return /^https?:\/\//i.test(cleanUrl) ? (0, asset_1.normalizeCosUrl)(cleanUrl) : cleanUrl;
    }
    if (cleanUrl.startsWith('//')) {
        return (0, asset_1.normalizeCosUrl)(`https:${cleanUrl}`);
    }
    if (cleanUrl.startsWith('/')) {
        return `${API_BASE_URL}${cleanUrl}`;
    }
    return `${API_BASE_URL}/${cleanUrl}`;
}
function formatCompactCount(value) {
    const num = Number(value || 0);
    if (num >= 10000)
        return `${(num / 10000).toFixed(1).replace(/\.0$/, '')}W`;
    if (num >= 1000) {
        return `${(num / 1000).toFixed(1).replace(/\.0$/, '')}K`;
    }
    return String(num);
}
function formatDateText(value) {
    if (!value)
        return '--';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) {
        return String(value).slice(0, 10);
    }
    return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;
}
function getAvatarText(name) {
    const text = String(name || '').trim();
    return text ? text.slice(0, 1) : '设';
}
function mapCertStatusLabel(status) {
    const value = String(status || '').trim();
    if (value === 'approved')
        return '已认证';
    if (value === 'pending_review')
        return '审核中';
    if (value === 'pending_payment')
        return '待支付';
    if (value === 'rejected')
        return '未通过';
    return '';
}
function formatDesignerExperience(value) {
    const prefix = '设计经验：';
    const duration = (value.startsWith(prefix) ? value.slice(prefix.length) : value).trim();
    if (duration === '待完善')
        return '';
    const years = Number(duration.slice(0, -1));
    return duration.endsWith('年') && Number.isInteger(years) && years > 0
        ? `从业 ${years} 年`
        : duration;
}
function buildSpecialtyTags(value, fallbackTitle) {
    const cleanValue = String(value || '').replace(/^专业领域[:：]?/, '').trim();
    const source = cleanValue || fallbackTitle;
    return source
        .split(/[，,、\s/]+/)
        .map((item) => String(item || '').trim())
        .filter((item, index, list) => Boolean(item) && list.indexOf(item) === index)
        .slice(0, 4);
}
function buildServiceIntroBrief(value) {
    const cleanValue = String(value || '').replace(/\s+/g, ' ').trim();
    if (!cleanValue) {
        return '适合先沟通需求方向、空间风格和服务边界，再决定是否继续深入合作。';
    }
    return cleanValue.length > 34 ? `${cleanValue.slice(0, 34)}...` : cleanValue;
}
function buildCompactServiceType(value) {
    const cleanValue = String(value || '').trim();
    if (!cleanValue) {
        return '设计服务';
    }
    const normalized = cleanValue.replace(/(设计服务|设计师服务|设计师|服务)$/g, '').trim() || cleanValue;
    if (/(乡墅|乡村别墅)/.test(normalized) && /定制/.test(normalized)) {
        return '乡墅定制';
    }
    if (/别墅/.test(normalized) && /定制/.test(normalized)) {
        return '别墅定制';
    }
    if (/庭院/.test(normalized) && /(规划|设计|营造)/.test(normalized)) {
        return '庭院设计';
    }
    if (/室内/.test(normalized) && /软装/.test(normalized)) {
        return '室内软装';
    }
    if (/室内/.test(normalized) && /设计/.test(normalized)) {
        return '室内设计';
    }
    if (/建筑/.test(normalized) && /改造/.test(normalized)) {
        return '建筑改造';
    }
    return normalized.length > 6 ? `${normalized.slice(0, 6)}…` : normalized;
}
function mapDesignerReviews(reviews, works) {
    const workTitleIdMap = works.reduce((map, item) => {
        const title = String(item?.title || '').trim();
        if (title && !map[title]) {
            map[title] = Number(item.id) || 0;
        }
        return map;
    }, {});
    return reviews.map((item) => {
        const score = Math.max(0, Math.min(5, Number(item?.score) || 0));
        const relatedTitle = String(item?.related_title || '').trim();
        const relatedTemplateId = Number(item?.related_template_id) || 0;
        return {
            id: Number(item?.id) || 0,
            name: String(item?.name || '匿名用户'),
            avatar: normalizeImageUrl(String(item?.avatar || '')),
            avatarText: getAvatarText(String(item?.name || '')),
            content: String(item?.content || ''),
            dateText: formatDateText(String(item?.created_at || '')),
            sentiment: String(item?.sentiment || 'positive') === 'negative' ? 'negative' : 'positive',
            stars: [1, 2, 3, 4, 5].map((star) => star <= score),
            relatedLabel: String(item?.related_label || ''),
            relatedTitle,
            relatedWorkId: relatedTemplateId || workTitleIdMap[relatedTitle] || 0,
        };
    });
}
function requestDesignerData(path, token = '') {
    return new Promise((resolve, reject) => {
        wx.request({
            url: `${API_BASE_URL}${path}`,
            method: 'GET',
            header: token ? { token } : {},
            success: (res) => {
                const body = (res.data || {});
                if (res.statusCode === 200 && body.code === 0) {
                    resolve(body.data || {});
                    return;
                }
                reject(Object.assign(new Error(body.msg || `请求失败: ${res.statusCode}`), {
                    statusCode: Number(res.statusCode) || Number(body.code) || 0,
                }));
            },
            fail: reject,
        });
    });
}
function buildAvatarManageHint(isSelfHomepage, expanded) {
    if (!isSelfHomepage) {
        return '';
    }
    return expanded ? '再次点击头像可收起主页资料管理区' : '点击头像可展开主页资料管理区';
}
Page({
    allWorks: [],
    matchingWorks: [],
    consultationPending: false,
    consultationClosed: false,
    reviewPage: null,
    data: {
        contentReady: false,
        userId: 0,
        isSelfHomepage: false,
        isPreviewMode: false,
        loading: true,
        isFollowed: false,
        isFavorited: false,
        favoriteLoading: false,
        contactPopupVisible: false,
        supplierWechatQr: enterpriseWechat_1.DEFAULT_ENTERPRISE_WECHAT_QRCODE,
        supplierWechatQrAvailable: true,
        enterpriseWechatTip: DEFAULT_CONSULT_WECHAT_TIP,
        enterpriseWechatContact: '',
        supplierPhone: enterpriseWechat_1.DEFAULT_ENTERPRISE_SERVICE_PHONE,
        enterpriseWechatCustomerServiceCorpId: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_CORP_ID,
        enterpriseWechatCustomerServiceUrl: enterpriseWechat_1.DEFAULT_CUSTOMER_SERVICE_URL,
        enterpriseWechatConfigLoading: false,
        navSafeTop: 0,
        navBarHeight: 96,
        navContentHeight: 44,
        navSideWidth: 88,
        currentTopTab: 'works',
        currentReviewTab: 'positive',
        profile: {
            name: '设计师主页',
            avatar: '',
            avatarText: '设',
            title: '室内设计师',
            experienceText: '',
            bioText: '室内设计师',
            specialtiesText: '专业领域：室内设计，室外设计，庭院设计',
            region: '',
            certStatusLabel: '',
        },
        stats: {
            totalWorks: 0,
            totalOrders: 0,
            totalEarningsText: '0',
            monthOrders: 0,
        },
        serviceConfig: {
            serviceType: '设计服务',
            serviceTypeCompact: '设计服务',
            createdAtText: '--',
            totalEarningsText: '0 灵石',
            monthEarningsText: '0 灵石',
            totalOrders: 0,
            feeText: '免费',
            serviceIntro: '',
            serviceIntroBrief: '适合先沟通需求方向、空间风格和服务边界，再决定是否继续深入合作。',
            serviceEnabled: false,
        },
        reviewSummary: {
            positiveCount: 0,
            negativeCount: 0,
        },
        showProfileOverviewSections: false,
        avatarManageHint: '',
        specialtyTags: [],
        workColumns: [],
        worksRemaining: 0,
        hasWorks: false,
        workSort: 'latest',
        workStyles: [ALL_WORK_STYLES],
        workStyleIndex: 0,
        allReviews: [],
        filteredReviews: [],
        reviewsHasMore: false,
        reviewsLoading: false,
        reviewsUnavailable: false,
    },
    onLoad(options) {
        this.initNavLayout();
        const userId = Number(options?.userId || options?.id || 0);
        const currentUserId = this.getCurrentUserId();
        const isPreviewMode = String(options?.preview || '') === '1';
        if (!userId) {
            wx.showToast({
                title: '缺少设计师信息',
                icon: 'none',
            });
            this.setData({ loading: false });
            return;
        }
        this.setData({
            userId,
            isSelfHomepage: currentUserId > 0 && currentUserId === userId,
            isPreviewMode,
            isFollowed: false,
            showProfileOverviewSections: false,
            avatarManageHint: buildAvatarManageHint(currentUserId > 0 && currentUserId === userId, false),
        });
        this.loadDesignerHomepage().then(() => {
            if (String(options?.consult || '') === '1' && this.data.contentReady) {
                void this.onConsultDesigner();
            }
        });
        this.loadFollowState();
        this.loadFavoriteState();
    },
    onUnload() {
        this.consultationClosed = true;
        this.reviewPage = null;
    },
    onPullDownRefresh() {
        this.loadDesignerHomepage();
        this.loadFollowState();
        this.loadFavoriteState();
    },
    onWorkSortChange(event) {
        const { sort } = event.currentTarget.dataset;
        if ((sort !== 'latest' && sort !== 'popular') || sort === this.data.workSort)
            return;
        this.setData({ workSort: sort });
        this.showNextWorks(true);
    },
    onWorkStyleChange(event) {
        const index = Number(event.detail.value);
        if (!this.data.workStyles[index] || index === this.data.workStyleIndex)
            return;
        this.setData({ workStyleIndex: index });
        this.showNextWorks(true);
    },
    showNextWorks(reset = false) {
        if (reset) {
            const currentStyle = this.data.workStyles[this.data.workStyleIndex]?.value;
            const popular = this.data.workSort === 'popular';
            const works = this.allWorks;
            this.matchingWorks = works
                .filter(work => !currentStyle || work.style === currentStyle)
                .sort((a, b) => (popular ? b.likes - a.likes : 0) || b.createdAt - a.createdAt
                || (a.createdAt > 0 ? b.id - a.id : 0));
        }
        const columns = reset
            ? [{ side: 'left', works: [] }, { side: 'right', works: [] }]
            : this.data.workColumns.map(column => ({ ...column, works: column.works.slice() }));
        const count = columns[0].works.length + columns[1].works.length;
        const weight = (work) => (work.mediaHeight || WORK_COLUMN_WIDTH_RPX) + 110 + (work.tags.length ? 46 : 0);
        const heights = columns.map(column => column.works.reduce((sum, work) => sum + weight(work), 0));
        const next = this.matchingWorks.slice(count, count + (reset ? INITIAL_VISIBLE_WORK_COUNT : WORK_COUNT_STEP));
        for (const work of next) {
            const side = heights[0] <= heights[1] ? 0 : 1;
            columns[side].works.push(work);
            heights[side] += weight(work);
        }
        this.setData({ workColumns: columns, worksRemaining: this.matchingWorks.length - count - next.length });
    },
    onWorkImageLoad(event) {
        const { col, index, id } = event.currentTarget.dataset;
        const work = this.data.workColumns[col]?.works[index];
        const { width, height } = event.detail;
        if (work && work.id === Number(id) && !work.mediaHeight && width > 0 && height > 0) {
            // WidthFix has already sized the image. Use that measured height when adding the next page.
            this.setData({ [`workColumns[${col}].works[${index}].mediaHeight`]: Math.round(WORK_COLUMN_WIDTH_RPX * height / width) || 1 });
        }
    },
    applyReviewFilter(tab) {
        const activeTab = tab || this.data.currentReviewTab;
        const filteredReviews = (this.data.allReviews || []).filter((item) => item.sentiment === activeTab);
        this.setData({
            currentReviewTab: activeTab,
            filteredReviews,
        });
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
    getAuthToken() {
        return String(wx.getStorageSync('token') || '').trim();
    },
    getCurrentUserId() {
        const userInfo = wx.getStorageSync('userInfo') || {};
        return Number(userInfo.id || userInfo.userId || 0);
    },
    async loadFollowState() {
        const userId = Number(this.data.userId || 0);
        const token = this.getAuthToken();
        if (!userId || !token) {
            this.setData({ isFollowed: false });
            return;
        }
        try {
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/designers/${userId}/follow`,
                    method: 'GET',
                    header: { token },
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
            this.setData({
                isFollowed: data?.followed === true,
            });
        }
        catch (error) {
            console.error('加载关注状态失败:', error);
            this.setData({ isFollowed: false });
        }
    },
    async loadFavoriteState() {
        const userId = Number(this.data.userId || 0);
        if (!userId || this.data.isSelfHomepage) {
            this.setData({ isFavorited: false });
            return;
        }
        try {
            const data = await (0, favoriteApi_1.fetchFavoriteStatus)('designer', userId);
            this.setData({ isFavorited: data.favorited === true });
        }
        catch (error) {
            this.setData({ isFavorited: false });
        }
    },
    async loadDesignerHomepage() {
        const userId = Number(this.data.userId || 0);
        if (!userId) {
            wx.stopPullDownRefresh();
            return;
        }
        this.reviewPage = null;
        this.setData({ loading: true, contentReady: false, reviewsLoading: false, reviewsHasMore: false, reviewsUnavailable: false });
        try {
            const publicPath = `/api/v1/miniprogram/designers/${userId}/homepage`;
            let data;
            let reviewPath = publicPath;
            let reviewToken = '';
            const privateToken = this.getAuthToken();
            if (this.data.isSelfHomepage && privateToken) {
                try {
                    data = await requestDesignerData('/api/v1/miniprogram/user/designer-center', privateToken);
                    const sameRoute = this.data.isSelfHomepage && Number(this.data.userId || 0) === userId;
                    const sameAccount = this.getAuthToken() === privateToken;
                    const responseUserId = Number(data?.profile?.user_id || 0);
                    if (!sameRoute || !sameAccount || responseUserId !== userId) {
                        throw Object.assign(new Error('账号或设计师主页已变更，请重新进入'), { statusCode: 409 });
                    }
                    reviewPath = '/api/v1/miniprogram/user/designer-center';
                    reviewToken = privateToken;
                }
                catch (error) {
                    const statusCode = Number(error?.statusCode || 0);
                    const currentToken = this.getAuthToken();
                    const sessionExpired = statusCode === 401 && currentToken === '';
                    const sameAccount = currentToken === privateToken;
                    if ((sessionExpired || sameAccount) && [401, 403, 428].includes(statusCode)) {
                        data = await requestDesignerData(publicPath);
                    }
                    else {
                        throw error;
                    }
                }
            }
            else {
                data = await requestDesignerData(publicPath);
            }
            const works = Array.isArray(data.works) ? data.works : [];
            const mappedWorks = works.map((item) => ({
                id: Number(item?.id) || 0,
                title: String(item?.title || '未命名作品'),
                image: normalizeImageUrl(String(item?.image || '')),
                thumbnail: normalizeImageUrl(String(item?.thumbnail ?? item?.image ?? '')),
                mediaHeight: item?.image_width > 0 && item?.image_height > 0
                    ? Math.max(1, Math.round(WORK_COLUMN_WIDTH_RPX * item.image_height / item.image_width)) : 0,
                publishScope: String(item?.publish_scope || 'square'),
                tags: Array.isArray(item?.tags) ? item.tags.slice(0, 3).map((tag) => String(tag || '')) : [],
                viewsText: formatCompactCount(Number(item?.views) || 0),
                likesText: formatCompactCount(Number(item?.likes) || 0),
                likes: Number(item?.likes) || 0,
                createdAt: Date.parse(item?.created_at) || 0,
                style: WORK_STYLES.find(({ value }) => [item?.sub_tab, item?.third_tab, item?.category, item?.main_tab].includes(value))?.value || '',
            }));
            const mappedReviews = mapDesignerReviews(Array.isArray(data.reviews) ? data.reviews : [], mappedWorks);
            const positiveCount = Number(data?.review_summary?.positive_count) || 0;
            const negativeCount = Number(data?.review_summary?.negative_count) || 0;
            this.reviewPage = { path: reviewPath, token: reviewToken, offset: 0 };
            const biography = String(data?.profile?.bio_text || '室内设计师').trim();
            const bioPrefix = '个人信息：';
            this.setData({
                loading: false,
                contentReady: !!data.profile && typeof data.profile.name === 'string' && !!data.profile.name.trim(),
                profile: {
                    name: String(data?.profile?.name || '设计师主页'),
                    avatar: normalizeImageUrl(String(data?.profile?.avatar || '')),
                    avatarText: getAvatarText(String(data?.profile?.name || '设计师主页')),
                    title: String(data?.profile?.title || '室内设计师'),
                    experienceText: formatDesignerExperience(String(data?.profile?.experience_text || '')),
                    bioText: biography.startsWith(bioPrefix) ? biography.slice(bioPrefix.length).trim() : biography,
                    specialtiesText: String(data?.profile?.specialties_text || '专业领域：室内设计，室外设计，庭院设计'),
                    region: String(data?.profile?.designer_region || '').trim(),
                    certStatusLabel: mapCertStatusLabel(String(data?.profile?.cert_status || '')),
                },
                stats: {
                    totalWorks: Number(data?.stats?.total_works) || 0,
                    totalOrders: Number(data?.stats?.total_orders) || 0,
                    totalEarningsText: formatCompactCount(Number(data?.stats?.total_earnings) || 0),
                    monthOrders: Number(data?.stats?.month_orders) || 0,
                },
                serviceConfig: {
                    serviceType: String(data?.service_config?.service_type || '设计服务'),
                    serviceTypeCompact: buildCompactServiceType(String(data?.service_config?.service_type || '设计服务')),
                    createdAtText: String(data?.service_config?.created_at_text || '--'),
                    totalEarningsText: `${Number(data?.service_config?.total_earnings) || 0} 灵石`,
                    monthEarningsText: `${Number(data?.service_config?.month_earnings) || 0} 灵石`,
                    totalOrders: Number(data?.service_config?.total_orders) || 0,
                    feeText: Number(data?.service_config?.fee) > 0 ? `${Number(data?.service_config?.fee)} 灵石` : '免费',
                    serviceIntro: String(data?.service_config?.service_intro || ''),
                    serviceIntroBrief: buildServiceIntroBrief(String(data?.service_config?.service_intro || '')),
                    serviceEnabled: data?.service_config?.service_enabled === true,
                },
                reviewSummary: { positiveCount, negativeCount },
                reviewsHasMore: positiveCount + negativeCount > mappedReviews.length,
                specialtyTags: buildSpecialtyTags(String(data?.profile?.specialties_text || ''), String(data?.profile?.title || '设计师')),
                allReviews: mappedReviews,
            });
            this.allWorks = mappedWorks;
            const selectedStyle = this.data.workStyles[this.data.workStyleIndex]?.value;
            const stylesInUse = new Set(mappedWorks.map(work => work.style));
            const workStyles = [ALL_WORK_STYLES, ...WORK_STYLES.filter(({ value }) => stylesInUse.has(value))];
            this.setData({
                hasWorks: mappedWorks.length > 0,
                workStyles,
                workStyleIndex: Math.max(0, workStyles.findIndex(({ value }) => value === selectedStyle)),
            });
            this.showNextWorks(true);
            this.applyReviewFilter(this.data.currentReviewTab);
            if (this.data.currentTopTab === 'service')
                void this.onLoadMoreReviews();
        }
        catch (error) {
            this.setData({
                loading: false,
                workColumns: [],
                worksRemaining: 0,
                hasWorks: false,
                allReviews: [],
                filteredReviews: [],
            });
            wx.showToast({
                title: String(error?.message || '加载设计师主页失败，请下拉重试'),
                icon: 'none',
            });
        }
        finally {
            wx.stopPullDownRefresh();
        }
    },
    onTopTabTap(e) {
        const tab = String(e.currentTarget.dataset.tab || 'works');
        if (tab === this.data.currentTopTab) {
            return;
        }
        this.setData({ currentTopTab: tab });
        if (tab === 'service' && this.reviewPage?.offset === 0)
            void this.onLoadMoreReviews();
    },
    onViewWorksTab() {
        if (this.data.currentTopTab !== 'works') {
            this.setData({ currentTopTab: 'works' });
        }
    },
    onViewServiceTab() {
        this.onTopTabTap({ currentTarget: { dataset: { tab: 'service' } } });
    },
    onLoadMoreWorks() {
        if (this.data.worksRemaining > 0)
            this.showNextWorks();
    },
    async onLoadMoreReviews() {
        const page = this.reviewPage;
        if (!page || !this.data.reviewsHasMore || this.data.reviewsLoading || this.data.currentTopTab !== 'service')
            return;
        if (page.token && page.token !== this.getAuthToken())
            return;
        this.setData({ reviewsLoading: true });
        try {
            const data = await requestDesignerData(`${page.path}?review_offset=${page.offset}`, page.token);
            if (this.reviewPage !== page || (page.token && page.token !== this.getAuthToken()))
                return;
            if (!Array.isArray(data.reviews) || typeof data.has_more !== 'boolean') {
                // Older servers ignore the query parameter and return the original preview.
                this.setData({ reviewsHasMore: false, reviewsUnavailable: true });
                return;
            }
            const reviews = mapDesignerReviews(data.reviews, this.allWorks);
            const previous = page.offset === 0 ? [] : this.data.allReviews;
            const seen = new Set(previous.map(review => review.id));
            const allReviews = previous.concat(reviews.filter(review => {
                if (seen.has(review.id))
                    return false;
                seen.add(review.id);
                return true;
            }));
            page.offset += data.reviews.length;
            this.setData({ allReviews, reviewsHasMore: data.has_more && data.reviews.length > 0 });
            this.applyReviewFilter();
        }
        catch (error) {
            if (this.reviewPage !== page)
                return;
            console.warn('加载设计师评价失败', error);
            wx.showToast({ title: '评价加载失败，请重试', icon: 'none' });
        }
        finally {
            if (this.reviewPage === page)
                this.setData({ reviewsLoading: false });
        }
    },
    onGoToOrderReview() {
        wx.navigateTo({
            url: '/pages/ordermanagement/ordermanagement',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onReviewTabTap(e) {
        const tab = String(e.currentTarget.dataset.tab || 'positive');
        if (tab === this.data.currentReviewTab) {
            return;
        }
        this.applyReviewFilter(tab);
    },
    onWorkTap(e) {
        const id = Number(e.currentTarget.dataset.id);
        const publishScope = String(e.currentTarget.dataset.publishScope || 'square');
        const image = String(e.currentTarget.dataset.image || '');
        if (publishScope !== 'square') {
            if (image) {
                wx.previewImage({
                    current: image,
                    urls: [image],
                });
                return;
            }
            wx.showToast({
                title: '该作品仅在主页展示',
                icon: 'none',
            });
            return;
        }
        if (!id) {
            return;
        }
        wx.navigateTo({
            url: `/pages/templatesquaredetails/templatesquaredetails?id=${id}`,
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onReviewRelatedTap(e) {
        const id = Number(e.currentTarget.dataset.id || 0);
        const label = String(e.currentTarget.dataset.label || '');
        if (!id) {
            wx.showToast({
                title: label === '关联服务' ? '当前为服务评价，暂无详情页' : '暂未匹配到关联作品详情',
                icon: 'none',
            });
            return;
        }
        wx.navigateTo({
            url: `/pages/templatesquaredetails/templatesquaredetails?id=${id}`,
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onPreviewText(e) {
        const title = String(e.currentTarget.dataset.title || '完整内容').trim() || '完整内容';
        const content = String(e.currentTarget.dataset.content || '').trim();
        if (!content) {
            return;
        }
        wx.showModal({
            title,
            content,
            showCancel: false,
            confirmText: '知道了',
        });
    },
    onAvatarTap() {
        if (this.data.isSelfHomepage) {
            const nextExpanded = !this.data.showProfileOverviewSections;
            this.setData({
                showProfileOverviewSections: nextExpanded,
                avatarManageHint: buildAvatarManageHint(true, nextExpanded),
            });
            return;
        }
        if (this.data.profile.avatar) {
            wx.previewImage({
                current: this.data.profile.avatar,
                urls: [this.data.profile.avatar],
            });
        }
    },
    onProfileAvatarError() {
        if (this.data.profile.avatar) {
            this.setData({ 'profile.avatar': '' });
        }
    },
    onReviewAvatarError(e) {
        const index = Number(e.currentTarget?.dataset?.index);
        const reviewId = Number(e.currentTarget?.dataset?.id) || 0;
        const filteredReviews = Array.isArray(this.data.filteredReviews) ? this.data.filteredReviews : [];
        if (!Number.isInteger(index) || index < 0 || index >= filteredReviews.length) {
            return;
        }
        const target = filteredReviews[index];
        const nextFilteredReviews = filteredReviews.map((review, reviewIndex) => (reviewIndex === index ? { ...review, avatar: '' } : review));
        let cleared = false;
        const nextAllReviews = (Array.isArray(this.data.allReviews) ? this.data.allReviews : []).map((review) => {
            const matches = reviewId > 0
                ? Number(review.id) === reviewId
                : !cleared && review.avatar === target.avatar && review.name === target.name;
            if (!matches || cleared) {
                return review;
            }
            cleared = true;
            return { ...review, avatar: '' };
        });
        this.setData({
            filteredReviews: nextFilteredReviews,
            allReviews: nextAllReviews,
        });
    },
    async onToggleFollowDesigner() {
        const userId = Number(this.data.userId || 0);
        if (!userId) {
            return;
        }
        const token = this.getAuthToken();
        if (!token) {
            wx.showToast({
                title: '请先登录后再关注',
                icon: 'none',
            });
            return;
        }
        try {
            const nextFollowed = !this.data.isFollowed;
            const requestMethod = nextFollowed ? 'POST' : 'DELETE';
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/designers/${userId}/follow`,
                    method: requestMethod,
                    header: { token },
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
            this.setData({
                isFollowed: data?.followed === true,
            });
            wx.showToast({
                title: data?.followed === true ? '已关注设计师' : '已取消关注',
                icon: 'none',
            });
        }
        catch (error) {
            wx.showToast({
                title: error?.message || '操作失败',
                icon: 'none',
            });
        }
    },
    async toggleFavorite() {
        const userId = Number(this.data.userId || 0);
        if (!userId || this.data.isSelfHomepage || this.data.favoriteLoading) {
            return;
        }
        try {
            this.setData({ favoriteLoading: true });
            const data = await (0, favoriteApi_1.toggleFavorite)('designer', userId, this.data.isFavorited);
            this.setData({
                isFavorited: data.favorited === true,
                favoriteLoading: false,
            });
            wx.showToast({
                title: data.favorited === true ? '已收藏设计师' : '已取消收藏',
                icon: 'none',
            });
        }
        catch (error) {
            this.setData({ favoriteLoading: false });
            wx.showToast({
                title: error?.message || '收藏操作失败',
                icon: 'none',
            });
        }
    },
    onConsultDesigner() {
        const id = Number(this.data.userId);
        if (this.consultationClosed || this.consultationPending || !this.data.contentReady ||
            !Number.isSafeInteger(id) || id <= 0 || this.data.isSelfHomepage || this.data.isPreviewMode)
            return;
        const token = this.getAuthToken();
        if (!token) {
            // Visitors can still reach general support, without creating a request.
            wx.showToast({ title: '指定对接请先登录', icon: 'none' });
            this.showPlatformContact();
            return;
        }
        const current = () => !this.consultationClosed && this.getAuthToken() === token &&
            this.data.contentReady && !this.data.isSelfHomepage && Number(this.data.userId) === id;
        this.consultationPending = true;
        const finish = () => { this.consultationPending = false; };
        wx.showModal({
            title: '请平台对接设计师',
            content: '向平台提交对接“' + this.data.profile.name + '”的请求？仅在线沟通，不提供你的手机号。',
            confirmText: '提交请求',
            success: async (result) => {
                try {
                    if (!result.confirm || !current())
                        return;
                    const fingerprint = `${id}:${this.data.profile.name}:${token === this._consultationOwnerToken ? 'retry' : 'new'}`;
                    if (token !== this._consultationOwnerToken || fingerprint !== this._consultationFingerprint) {
                        this._consultationOwnerToken = token;
                        this._consultationFingerprint = fingerprint;
                        this._consultationKey = consultationRequests.consultationKey('designer');
                    }
                    const receipt = await consultationRequests.createConsultationRequest({
                        idempotency_key: this._consultationKey,
                        kind: 'design_consultation',
                        source: 'designer_home',
                        question: `请平台协助对接设计师“${this.data.profile.name}”`,
                        context: { designer_user_id: id },
                        contact_method: 'online',
                        session_no: `designer_home_${id}_${Date.now()}`,
                    });
                    if (!current())
                        return;
                    if (!(receipt?.id > 0) || Number(receipt.designer_user_id) !== id || !receipt.consultation_no) {
                        throw new Error('无法确认对接请求');
                    }
                    this._consultationFingerprint = '';
                    wx.showModal({
                        title: receipt.existed ? '该对接请求已提交' : '对接请求已提交',
                        content: `咨询编号 ${receipt.consultation_no}。平台协调结果和后续回复会保留在“我的咨询”。`,
                        confirmText: '查看咨询',
                        cancelText: '留在主页',
                        success: opened => {
                            if (opened.confirm && current()) {
                                wx.navigateTo({ url: '/pages/customerservice/requests/requests?id=' + receipt.id });
                            }
                        },
                    });
                }
                catch (error) {
                    const title = error?.statusCode === 401 ? '请先登录后再提交' :
                        error?.statusCode === 404 ? '该设计师暂不可对接' :
                            error?.statusCode === 409 ? '请求可能已提交，请先到我的咨询核对' : '提交未确认，请重试';
                    if (current())
                        wx.showToast({ title, icon: 'none' });
                }
                finally {
                    finish();
                }
            },
            fail: finish,
        });
    },
    showPlatformContact() {
        this.openStationCustomerService();
    },
    openStationCustomerService() {
        this.setData({ contactPopupVisible: false });
        const id = Number(this.data.userId || 0);
        const designer = Number.isSafeInteger(id) && id > 0 ? '&designer_user_id=' + id : '';
        wx.navigateTo({
            url: '/pages/customerservice/customerservice?source=designer_home&kind=design_consultation' + designer,
            fail: () => wx.showToast({ title: '站内客服打开失败', icon: 'none' }),
        });
    },
    onEditDesignerProfile() {
        wx.navigateTo({
            url: '/pages/myInformationmodification/myInformationmodification?section=designer&source=designerhome',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onEditDesignerService() {
        wx.navigateTo({
            url: '/pages/myInformationmodification/myInformationmodification?section=service&source=designerhome',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    onPreviewHomepage() {
        const userId = Number(this.data.userId || 0);
        if (!userId)
            return;
        wx.navigateTo({ url: `/pages/designerhome/designerhome?userId=${encodeURIComponent(String(userId))}&preview=1` });
    },
    onOpenDesignerCertification() {
        wx.navigateTo({
            url: '/pages/Identityauthen/Identityauthen',
            fail: () => {
                wx.showToast({
                    title: '页面跳转失败',
                    icon: 'none',
                });
            },
        });
    },
    closeContactPopup() {
        this.setData({
            contactPopupVisible: false,
        });
    },
    previewWechatQrcode() {
        if (!this.data.supplierWechatQrAvailable || !this.data.supplierWechatQr) {
            wx.showToast({
                title: '暂未配置企业微信二维码',
                icon: 'none',
            });
            return;
        }
        wx.previewImage({
            urls: [this.data.supplierWechatQr],
            current: this.data.supplierWechatQr,
        });
    },
    saveImageToAlbum(url, loadingTitle, successTitle) {
        wx.showLoading({ title: loadingTitle });
        wx.downloadFile({
            url,
            success: (res) => {
                if (res.statusCode !== 200) {
                    wx.hideLoading();
                    wx.showToast({ title: '保存失败', icon: 'none' });
                    return;
                }
                wx.saveImageToPhotosAlbum({
                    filePath: res.tempFilePath,
                    success: () => {
                        wx.hideLoading();
                        wx.showToast({ title: successTitle, icon: 'success' });
                    },
                    fail: (err) => {
                        wx.hideLoading();
                        if (err?.errMsg && err.errMsg.includes('auth deny')) {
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
            },
            fail: () => {
                wx.hideLoading();
                wx.showToast({ title: '保存失败', icon: 'none' });
            }
        });
    },
    saveSupplierWechatQrcode() {
        if (!this.data.supplierWechatQrAvailable || !this.data.supplierWechatQr) {
            wx.showToast({
                title: '暂未配置企业微信二维码',
                icon: 'none',
            });
            return;
        }
        this.saveImageToAlbum(this.data.supplierWechatQr, '保存二维码中...', '二维码已保存');
    },
    onManualServiceContact(_e) {
        this.setData({
            contactPopupVisible: false,
        });
    },
    async loadEnterpriseWechatServiceConfig(force = false) {
        if (this.data.enterpriseWechatConfigLoading && !force) {
            return;
        }
        const token = wx.getStorageSync('token');
        if (!token) {
            // 未登录时不阻断，使用默认 corpId/url 已在 data 中初始化
            this.setData({ enterpriseWechatConfigLoading: false });
            return;
        }
        this.setData({
            enterpriseWechatConfigLoading: true,
        });
        try {
            const configData = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}/api/v1/miniprogram/user/ai/download-config`,
                    method: 'GET',
                    header: {
                        token,
                    },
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
                qrcodeUrl: this.data.supplierWechatQr,
                tip: DEFAULT_CONSULT_WECHAT_TIP,
                contact: this.data.enterpriseWechatContact,
                servicePhone: this.data.supplierPhone,
                customerServiceCorpId: this.data.enterpriseWechatCustomerServiceCorpId,
                customerServiceUrl: this.data.enterpriseWechatCustomerServiceUrl,
            });
            this.setData({
                supplierWechatQr: serviceConfig.qrcodeUrl,
                supplierWechatQrAvailable: !!serviceConfig.qrcodeUrl,
                enterpriseWechatTip: serviceConfig.tip || DEFAULT_CONSULT_WECHAT_TIP,
                enterpriseWechatContact: serviceConfig.contact,
                supplierPhone: serviceConfig.servicePhone || enterpriseWechat_1.DEFAULT_ENTERPRISE_SERVICE_PHONE,
                enterpriseWechatCustomerServiceCorpId: serviceConfig.customerServiceCorpId,
                enterpriseWechatCustomerServiceUrl: serviceConfig.customerServiceUrl,
                enterpriseWechatConfigLoading: false,
            });
        }
        catch (error) {
            console.error('加载企业微信人工客服配置失败:', error);
            this.setData({
                enterpriseWechatConfigLoading: false,
            });
        }
    },
    getEnterpriseWechatServiceConfig() {
        return {
            qrcodeUrl: this.data.supplierWechatQr,
            tip: this.data.enterpriseWechatTip,
            contact: this.data.enterpriseWechatContact,
            servicePhone: this.data.supplierPhone,
            customerServiceCorpId: this.data.enterpriseWechatCustomerServiceCorpId,
            customerServiceUrl: this.data.enterpriseWechatCustomerServiceUrl,
        };
    },
    async onOpenEnterpriseCustomerService() {
        this.openStationCustomerService();
    },
    onCallSupplier() {
        if (!this.data.supplierPhone) {
            wx.showToast({ title: '暂未配置联系电话', icon: 'none' });
            return;
        }
        wx.makePhoneCall({
            phoneNumber: this.data.supplierPhone,
            fail: () => {
                wx.showToast({ title: '拨号失败，请稍后重试', icon: 'none' });
            },
        });
    },
    // 智能客服统一进入站内咨询，企业微信延期接入。
    async onSmartServiceTap() {
        this.openStationCustomerService();
    },
    onTabSwitch() {
    },
    onShareAppMessage() {
        return {
            title: `${this.data.profile.name || '设计师'}的主页`,
            path: `/pages/designerhome/designerhome?userId=${this.data.userId || 0}`,
        };
    },
});
