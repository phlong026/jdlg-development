"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/myplan/myplan.ts
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const asset_1 = require("../../utils/asset");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const DEFAULT_PLAN_IMAGE = (0, asset_1.resolveAssetPath)('/assets/images/home.jpg');
function publicPlanShareId(id, status) {
    if (status !== 'published' || (typeof id !== 'number' && typeof id !== 'string'))
        return 0;
    const templateId = Number(id);
    return Number.isSafeInteger(templateId) && templateId > 0 ? templateId : 0;
}
function base64Encode(input) {
    const chars = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=';
    const str = encodeURIComponent(input).replace(/%([0-9A-F]{2})/g, (_, p1) => String.fromCharCode(parseInt(p1, 16)));
    let output = '';
    let i = 0;
    while (i < str.length) {
        const chr1 = str.charCodeAt(i++);
        const chr2 = str.charCodeAt(i++);
        const chr3 = str.charCodeAt(i++);
        const enc1 = chr1 >> 2;
        const enc2 = ((chr1 & 3) << 4) | (chr2 >> 4);
        let enc3 = ((chr2 & 15) << 2) | (chr3 >> 6);
        let enc4 = chr3 & 63;
        if (isNaN(chr2)) {
            enc3 = enc4 = 64;
        }
        else if (isNaN(chr3)) {
            enc4 = 64;
        }
        output +=
            chars.charAt(enc1) +
                chars.charAt(enc2) +
                chars.charAt(enc3) +
                chars.charAt(enc4);
    }
    return output;
}
Page({
    _closed: false, _returned: false, _summaryRead: 0, _listRead: 0, _listPending: false,
    _pendingFilter: 'all', _retryFilter: 'all', _retryReset: true,
    data: {
        token: '',
        deviceId: '',
        loading: true,
        loadingMore: false,
        summaryReady: false,
        summaryError: '',
        listError: '',
        // 统计
        totalPlans: null,
        totalViews: null,
        // 分类
        categories: [
            { label: '乡村别墅', value: 'villa' },
            { label: '城市焕新', value: 'urban' },
            { label: '亲子', value: 'family' },
            { label: '文创', value: 'culture' },
        ],
        currentCategory: 'all',
        // 分页
        page: 1,
        pageSize: 20,
        hasMore: true,
        // 数据（分组后的）
        groupedPlans: [],
        // 编辑弹窗
        showEditModal: false,
        editingPlanId: null,
        editForm: {
            name: '',
            description: '',
            isFree: true,
            price: 0,
        },
    },
    async onLoad() {
        this._returned = false;
        this._closed = false;
        wx.hideShareMenu();
        await this.initDeviceId();
        if (this._closed || this._returned)
            return;
        this.initToken();
        await Promise.all([this.loadSummary(), this.loadPlans(true)]);
    },
    onShow() {
        if (!this._returned || this._closed)
            return;
        this._returned = false;
        const token = String(wx.getStorageSync('token') || '');
        if (token !== this.data.token) {
            this._listPending = false;
            this.setData({ token, groupedPlans: [], showEditModal: false, editingPlanId: null, editForm: { name: '', description: '', isFree: true, price: 0 }, summaryReady: false, summaryError: '', listError: '', loading: false, loadingMore: false, page: 1, hasMore: true });
        }
        if (!token)
            return;
        void this.loadSummary();
        if (this._listPending) {
            // 返回时续读离页前的筛选或下一页，不让旧回包覆盖新的请求。
            const reset = !this.data.loadingMore;
            this._listPending = false;
            this.setData({ loadingMore: false });
            void this.loadPlans(reset, this._pendingFilter);
        }
        else if (this.data.page === 1 || this.data.loading) {
            void this.loadPlans(true);
        }
    },
    onHide() { this._returned = true; },
    onUnload() { this._closed = true; },
    sameAccount(token) {
        return !!token && !this._closed && token === this.data.token &&
            (!wx.getStorageSync || token === wx.getStorageSync('token'));
    },
    currentRead(token) {
        return !this._returned && this.sameAccount(token);
    },
    async initDeviceId() {
        let deviceId = (0, deviceFingerprint_1.getCachedDeviceFingerprint)();
        if (!deviceId) {
            try {
                deviceId = await (0, deviceFingerprint_1.generateDeviceFingerprint)();
                if (deviceId) {
                    (0, deviceFingerprint_1.cacheDeviceFingerprint)(deviceId);
                }
            }
            catch (e) {
                console.error('获取设备ID失败:', e);
            }
        }
        this.setData({ deviceId: deviceId || '' });
    },
    initToken() {
        const token = wx.getStorageSync('token');
        this.setData({ token: token || '' });
        if (!token) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
        }
    },
    getAuthHeaders(apiPath, body = {}) {
        const token = this.data.token;
        if (!token)
            return null;
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, this.data.deviceId);
        return {
            ...(0, parameter_1.paramsToHeaders)(params),
            'Content-Type': 'application/json',
        };
    },
    // 加载统计信息
    async loadSummary() {
        const token = this.data.token;
        if (!token)
            return;
        if (!this.currentRead(token))
            return;
        const request = this._summaryRead = (this._summaryRead || 0) + 1;
        const active = () => request === this._summaryRead && this.currentRead(token);
        this.setData({ summaryError: '' });
        try {
            const apiPath = '/api/v1/miniprogram/user/templates/summary';
            const headers = this.getAuthHeaders(apiPath, {});
            if (!headers)
                return;
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const d = res.data;
                            if (d.code === 0) {
                                resolve(d.data);
                            }
                            else {
                                reject(new Error(d.msg || '获取统计失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            if (!active())
                return;
            const count = (value) => Number.isSafeInteger(value) && value >= 0 ? value : null;
            const totalPlans = count(data.total_plans);
            const totalViews = count(data.total_views);
            if (totalPlans === null && totalViews === null)
                throw new Error('方案统计数据缺失');
            this.setData({ summaryReady: true, summaryError: '', totalPlans, totalViews });
        }
        catch (err) {
            if (!active())
                return;
            this.setData({ summaryReady: false, summaryError: '统计加载失败，点击重试' });
            console.error('获取方案统计失败:', err);
        }
    },
    // 加载方案列表
    async loadPlans(reset = false, requestedFilter) {
        const filter = requestedFilter || this.data.currentCategory;
        const token = this.data.token;
        if (!token) {
            this.setData({ loading: false });
            return;
        }
        if (!this.currentRead(token))
            return;
        if (!reset && (!this.data.hasMore || this.data.loading || this.data.loadingMore || this._listPending))
            return;
        const request = this._listRead = (this._listRead || 0) + 1;
        const active = () => request === this._listRead && this.currentRead(token);
        const page = reset ? 1 : this.data.page + 1;
        this._listPending = true;
        this._pendingFilter = filter;
        this.setData({ loading: reset && !this.data.groupedPlans.length, loadingMore: !reset, listError: '' });
        try {
            const apiPath = '/api/v1/miniprogram/user/templates';
            const body = {
                page,
                page_size: this.data.pageSize,
            };
            if (filter !== 'all') {
                body.category = filter;
            }
            const headers = this.getAuthHeaders(apiPath, body);
            if (!headers)
                return;
            const resp = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'POST',
                    header: headers,
                    data: body,
                    success: (res) => {
                        if ([401, 403, 428].includes(res.statusCode) || [401, 403, 428].includes(Number(res.data?.code))) {
                            reject(Object.assign(new Error('暂无访问权限'), { accessDenied: true }));
                            return;
                        }
                        if (res.statusCode === 200 && res.data) {
                            const d = res.data;
                            if (d.code === 0) {
                                resolve(d.data);
                            }
                            else {
                                reject(new Error(d.msg || '获取方案失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            if (!active())
                return;
            // 服务端的空 Go 切片会序列化为 null。缺失的列表或计数不能按空数据处理。
            const offset = (page - 1) * this.data.pageSize;
            const list = resp.list === null && offset >= resp.total ? [] : resp.list;
            if (!Array.isArray(list) || !Number.isSafeInteger(resp.total) || resp.total < 0 ||
                (!list.length && offset < resp.total))
                throw new Error('列表数据不完整');
            const mapped = list.map((item, index) => ({
                id: item.id || index,
                publicShareId: publicPlanShareId(item.id, item.status),
                name: item.name || '未命名方案',
                category: item.category || 'other',
                categoryName: this.getCategoryName(item.category),
                description: item.description || '',
                thumbnail: (0, asset_1.normalizeCosUrl)(String(item.thumbnail || item.preview_url || DEFAULT_PLAN_IMAGE)),
                preview_url: (0, asset_1.normalizeCosUrl)(String(item.preview_url || item.thumbnail || '')),
                download_count: item.download_count || 0,
                like_count: item.like_count || 0,
                status: item.status || 'draft',
                statusText: this.getStatusText(item.status),
                created_at: item.created_at || '',
                is_free: item.is_free,
                price: item.price,
            }));
            // 合并数据并重新分组
            const allPlans = reset ? mapped : this.getAllPlans().concat(mapped);
            const grouped = this.groupByCategory(allPlans);
            const hasMore = allPlans.length < resp.total;
            this.setData({
                groupedPlans: grouped,
                currentCategory: filter,
                page,
                hasMore,
            });
        }
        catch (err) {
            if (!active())
                return;
            this._retryFilter = filter;
            const denied = !!err?.accessDenied;
            this._retryReset = denied || reset;
            if (denied) {
                this.setData({ groupedPlans: [], showEditModal: false, editingPlanId: null, page: 1, hasMore: false, listError: '暂无访问权限，点击重试' });
            }
            else {
                this.setData({ listError: '列表加载失败，点击重试' });
            }
            console.error('获取方案列表失败:', err);
        }
        finally {
            if (active()) {
                this._listPending = false;
                this.setData({ loading: false, loadingMore: false });
                wx.stopPullDownRefresh();
            }
        }
    },
    retryList() { return this.loadPlans(this._retryReset, this._retryFilter); },
    // 获取所有方案（从分组数据中提取）
    getAllPlans() {
        const groups = this.data.groupedPlans;
        const all = [];
        groups.forEach((group) => {
            all.push(...group.plans);
        });
        return all;
    },
    // 按分类分组
    groupByCategory(plans) {
        const groups = {};
        plans.forEach((plan) => {
            if (!groups[plan.category]) {
                groups[plan.category] = [];
            }
            groups[plan.category].push(plan);
        });
        const result = [];
        Object.keys(groups).forEach((category) => {
            result.push({
                category,
                categoryName: this.getCategoryName(category),
                plans: groups[category],
            });
        });
        // 按分类名称排序
        result.sort((a, b) => a.categoryName.localeCompare(b.categoryName));
        return result;
    },
    getCategoryName(category) {
        const map = {
            villa: '乡村别墅',
            urban: '城市焕新',
            family: '亲子',
            culture: '文创',
            presentation: '演示文稿',
            poster: '海报',
            banner: '横幅',
            card: '卡片',
            other: '其他',
        };
        return map[category] || '其他';
    },
    getStatusText(status) {
        const map = {
            published: '已发布',
            pending: '审核中',
            draft: '草稿',
        };
        return map[status] || '未知';
    },
    onCategoryTap(e) {
        const category = e.currentTarget.dataset.category || 'all';
        if (category === (this._listPending ? this._pendingFilter : this.data.currentCategory))
            return;
        this.loadPlans(true, category);
    },
    onPullDownRefresh() {
        this.loadSummary();
        this.loadPlans(true);
    },
    onReachBottom() {
        this.loadPlans(false);
    },
    onViewPlan(e) {
        const id = e.currentTarget.dataset.id;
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
    onSharePlan(e) {
        const id = Number(e.currentTarget.dataset.id);
        if (!id || !this.getAllPlans().some(plan => plan.publicShareId === id))
            return;
        this.onViewPlan({ currentTarget: { dataset: { id } } });
    },
    onExportPlan(e) {
        const id = e.currentTarget.dataset.id;
        const plan = this.findPlanById(id);
        if (!plan)
            return;
        wx.showModal({
            title: '导出方案',
            content: `确定要导出方案"${plan.name}"吗？`,
            success: (res) => {
                if (res.confirm) {
                    // 导出功能：可以下载图片或生成分享链接
                    const imageUrl = (0, asset_1.normalizeCosUrl)(String(plan.preview_url || plan.thumbnail || ''));
                    if (imageUrl) {
                        wx.downloadFile({
                            url: imageUrl,
                            success: (downloadRes) => {
                                wx.saveImageToPhotosAlbum({
                                    filePath: downloadRes.tempFilePath,
                                    success: () => {
                                        wx.showToast({
                                            title: '已保存到相册',
                                            icon: 'success',
                                        });
                                    },
                                    fail: () => {
                                        wx.showToast({
                                            title: '保存失败，请检查权限',
                                            icon: 'none',
                                        });
                                    },
                                });
                            },
                            fail: () => {
                                wx.showToast({
                                    title: '下载失败',
                                    icon: 'none',
                                });
                            },
                        });
                    }
                    else {
                        wx.showToast({
                            title: '方案图片不存在',
                            icon: 'none',
                        });
                    }
                }
            },
        });
    },
    onEditPlan(e) {
        const id = e.currentTarget.dataset.id;
        const plan = this.findPlanById(id);
        if (!plan)
            return;
        const isFree = plan.is_free === 1 || plan.is_free === true || plan.is_free === undefined;
        const price = typeof plan.price === 'number' ? plan.price : 0;
        this.setData({
            showEditModal: true,
            editingPlanId: plan.id,
            editForm: {
                name: plan.name || '',
                description: plan.description || '',
                isFree,
                price: isFree ? 0 : (price > 0 ? price : 1),
            },
        });
    },
    onPreviewPlan(e) {
        const id = e.currentTarget.dataset.id;
        const plan = this.findPlanById(id);
        if (!plan)
            return;
        const userInfo = wx.getStorageSync('userInfo') || {};
        const payload = {
            title: this.data.editForm.name || plan.name || '未命名方案',
            description: this.data.editForm.description || plan.description || '',
            imageUrl: plan.preview_url || plan.thumbnail || '',
            userName: userInfo.username || userInfo.name || '预览用户',
            userAvatar: userInfo.avatar || '',
            createdAt: plan.created_at || '',
        };
        try {
            const json = JSON.stringify(payload);
            const b64 = base64Encode(json);
            wx.navigateTo({
                url: `/pages/templatepreview/templatepreview?data=${encodeURIComponent(b64)}`,
                events: {
                    previewConfirm: () => {
                        // 预览确认后保存编辑
                        this.submitEdit();
                    },
                },
            });
        }
        catch (err) {
            console.error('方案预览构造失败:', err);
            wx.showToast({
                title: '预览失败',
                icon: 'none',
            });
        }
    },
    closeEditModal() {
        this.setData({
            showEditModal: false,
            editingPlanId: null,
        });
    },
    onEditInput(e) {
        const field = e.currentTarget.dataset.field;
        const value = e.detail.value;
        if (!field)
            return;
        this.setData({
            [`editForm.${field}`]: value,
        });
    },
    onEditChargeTypeChange(e) {
        const free = e.currentTarget.dataset.free === 'true';
        const currentPrice = this.data.editForm.price || 0;
        this.setData({
            'editForm.isFree': free,
            'editForm.price': free ? 0 : (currentPrice > 0 ? currentPrice : 1),
        });
    },
    onEditPriceInput(e) {
        const v = parseInt(e.detail.value, 10);
        const price = isNaN(v) || v < 0 ? 0 : v;
        this.setData({
            'editForm.price': price,
        });
    },
    async submitEdit() {
        const { editingPlanId, editForm } = this.data;
        if (!editingPlanId)
            return;
        if (!editForm.name.trim()) {
            wx.showToast({
                title: '请输入方案名称',
                icon: 'none',
            });
            return;
        }
        wx.showLoading({ title: '保存中...' });
        try {
            const isFree = !!editForm.isFree;
            const price = isFree ? 0 : (editForm.price > 0 ? editForm.price : 1);
            const apiPath = `/api/v1/miniprogram/user/templates/${editingPlanId}`;
            const body = {
                name: editForm.name,
                description: editForm.description,
                is_free: isFree,
                price,
            };
            const headers = this.getAuthHeaders(apiPath, body);
            if (!headers) {
                wx.hideLoading();
                return;
            }
            await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'PUT',
                    header: headers,
                    data: body,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const d = res.data;
                            if (d.code === 0) {
                                resolve();
                            }
                            else {
                                reject(new Error(d.msg || '更新失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            wx.showToast({
                title: '保存成功',
                icon: 'success',
            });
            this.setData({
                showEditModal: false,
                editingPlanId: null,
            });
            // 重新加载数据，确保和模板广场同步
            this.loadSummary();
            this.loadPlans(true);
        }
        catch (err) {
            console.error('更新方案失败:', err);
            wx.showToast({
                title: '保存失败',
                icon: 'none',
            });
        }
        finally {
            wx.hideLoading();
        }
    },
    onDeletePlan(e) {
        const id = e.currentTarget.dataset.id;
        const plan = this.findPlanById(id);
        if (!plan)
            return;
        const token = this.data.token;
        wx.showModal({
            title: '删除方案',
            content: `确定要删除方案"${plan.name}"吗？删除后无法恢复。`,
            confirmColor: '#ef4444',
            success: async (res) => {
                if (res.confirm && this.currentRead(token)) {
                    await this.deletePlan(id);
                }
            },
        });
    },
    async deletePlan(id) {
        const token = this.data.token;
        if (!this.currentRead(token))
            return;
        try {
            const apiPath = `/api/v1/miniprogram/user/templates/${id}`;
            const headers = this.getAuthHeaders(apiPath, {});
            if (!headers)
                return;
            await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'DELETE',
                    header: headers,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const d = res.data;
                            if (d.code === 0) {
                                resolve(d.data);
                            }
                            else {
                                reject(new Error(d.msg || '删除失败'));
                            }
                        }
                        else {
                            reject(new Error(`请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: reject,
                });
            });
            if (!this.sameAccount(token))
                return;
            // 即使接下来的目录刷新失败，也不能再从原分组预览或分享已删除方案。
            const groupedPlans = this.groupByCategory(this.getAllPlans().filter(plan => plan.id !== id));
            const filter = this._listPending ? this._pendingFilter : this.data.currentCategory;
            this.setData({ groupedPlans, page: 1, hasMore: false, loadingMore: false });
            if (this._returned)
                return;
            wx.showToast({ title: '删除成功', icon: 'success' });
            void this.loadSummary();
            void this.loadPlans(true, filter);
        }
        catch (err) {
            if (!this.currentRead(token))
                return;
            console.error('删除方案失败:', err);
            wx.showToast({
                title: '删除失败',
                icon: 'none',
            });
        }
    },
    findPlanById(id) {
        const groups = this.data.groupedPlans;
        for (const group of groups) {
            const plan = group.plans.find((p) => p.id === id);
            if (plan)
                return plan;
        }
        return null;
    },
});
