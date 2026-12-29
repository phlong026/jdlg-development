"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/ordermanagement/ordermanagement.ts
const parameter_1 = require("../../utils/parameter");
const content_moderation_message_1 = require("../../utils/content-moderation-message");
const virtualpay_1 = require("../../utils/virtualpay");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const order_amount_1 = require("../../utils/order-amount");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const ORDER_DETAIL_SNAPSHOT_STORAGE_KEY = 'order_detail_snapshot';
const ORDER_SCENE_TITLE_MAP = {
    ai_draw_single: 'AI生成-单图效果图',
    ai_draw_multi: 'AI生成-多图效果图',
    ai_video: 'AI生成-视频',
    ai_cost_doc: 'AI生成-造价文档',
};
Page({
    _closed: false, _returned: false, _summaryRead: 0, _listRead: 0, _listPending: false,
    _pendingFilter: 'all', _retryFilter: 'all', _retryReset: true,
    data: {
        token: '',
        deviceId: '',
        loading: true,
        loadingMore: false,
        payLoading: false,
        summaryReady: false,
        summaryError: '',
        listError: '',
        // 统计
        totalOrders: null,
        totalAmount: null,
        monthOrders: null,
        monthAmount: null,
        // 筛选
        currentType: 'all',
        // 分页
        page: 1,
        pageSize: 20,
        hasMore: true,
        // 数据
        orders: [],
        showReviewModal: false,
        reviewSubmitting: false,
        reviewForm: {
            orderId: 0,
            orderTitle: '',
            rating: 5,
            content: '',
        },
    },
    async onLoad() {
        this._returned = false;
        this._closed = false;
        await this.initDeviceId();
        if (this._closed || this._returned)
            return;
        this.initToken();
        await Promise.all([this.loadSummary(), this.loadOrders(true)]);
    },
    onShow() {
        if (this._closed)
            return;
        const token = String(wx.getStorageSync('token') || '');
        if (!this._returned && (!this.data.token || this.data.token === token))
            return;
        this._returned = false;
        if (token !== this.data.token) {
            this._listRead++;
            this._summaryRead++;
            this._retryReset = true;
            this._retryFilter = this.data.currentType;
            this._listPending = false;
            this.setData({ token, orders: [], payLoading: false, totalOrders: null, totalAmount: null, monthOrders: null, monthAmount: null, showReviewModal: false, reviewSubmitting: false, reviewForm: { orderId: 0, orderTitle: '', rating: 5, content: '' }, summaryReady: false, summaryError: '', listError: '', loading: false, loadingMore: false, page: 1, hasMore: true });
        }
        if (!token)
            return;
        void this.loadSummary();
        if (this._listPending) {
            this.restartPendingOrders();
        }
        else if (this.data.page === 1 || this.data.loading) {
            void this.loadOrders(true);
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
    restartPendingOrders() {
        // 写入确认后，旧查询不能再覆盖本地结果。只续读被打断的筛选或下一页。
        if (!this._listPending || this._returned)
            return;
        const reset = !this.data.loadingMore;
        this._listPending = false;
        if (!reset)
            this.setData({ loadingMore: false });
        void this.loadOrders(reset, this._pendingFilter);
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
            const apiPath = '/api/v1/miniprogram/user/orders/summary';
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
            // 旧版只返回金额时也展示已知项，缺失值与真实零分开。
            const amount = (value) => Number.isFinite(value) ? (0, order_amount_1.formatOrderStones)(value) : null;
            const count = (value) => Number.isSafeInteger(value) && value >= 0 ? value : null;
            const totalOrders = count(data.total_orders);
            const monthOrders = count(data.month_orders);
            const totalAmount = amount(data.total_stones ?? data.total_amount);
            const monthAmount = amount(data.month_stones ?? data.month_amount);
            if ([totalOrders, monthOrders, totalAmount, monthAmount].every(value => value === null))
                throw new Error('订单统计数据缺失');
            this.setData({ summaryReady: true, summaryError: '', totalOrders, monthOrders, totalAmount, monthAmount });
        }
        catch (err) {
            if (!active())
                return;
            this.setData({ summaryReady: false, summaryError: '统计加载失败，点击重试' });
            console.error('获取订单统计失败:', err);
        }
    },
    // 加载订单列表
    async loadOrders(reset = false, requestedFilter) {
        const filter = requestedFilter || this.data.currentType;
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
        this.setData({ loading: reset && !this.data.orders.length, loadingMore: !reset, listError: '' });
        try {
            const apiPath = '/api/v1/miniprogram/user/orders';
            const body = {
                page,
                page_size: this.data.pageSize,
            };
            if (filter !== 'all') {
                body.type = filter;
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
                                reject(new Error(d.msg || '获取订单失败'));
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
            const mapped = list.map((item, index) => {
                const cert = item.type === 'certification' || item.order_category === 'certification';
                const value = item.amount_stones ?? item.amount;
                const amount = Number.isFinite(value) ? value : null;
                return {
                    id: Number(item.id) > 0 ? Number(item.id) : 0,
                    orderNo: item.order_no || item.orderNo || `ORDER${Date.now()}${index}`,
                    type: item.type || 'consume',
                    orderCategory: item.order_category || '',
                    designerUserId: Number(item.designer_user_id) || 0,
                    typeText: this.getTypeText(item.type),
                    title: this.formatOrderTitle(item.title || item.name || '订单', item.order_category || ''),
                    description: this.formatOrderDescription(item.description || item.desc || ''),
                    amount,
                    amountText: amount === null ? '—' : (0, order_amount_1.formatOrderStones)(amount),
                    amountFen: Number(item.amount_fen || 0),
                    certificationFee: cert ? (0, virtualpay_1.certificationAmount)(Number(item.amount_fen || 0)) : '',
                    status: item.status || 'success',
                    statusText: this.getStatusText(item.status),
                    reviewStatus: item.review_status || 'not_applicable',
                    reviewStatusText: this.getReviewStatusText(item.review_status || 'not_applicable'),
                    completedAt: this.formatOrderTime(item.completed_at || ''),
                    canReview: Number(item.id) > 0 && item.status === 'success' && item.review_status === 'pending_review' && Number(item.designer_user_id) > 0,
                    canCancel: item.can_cancel === true,
                    canContinuePay: cert && item.can_continue_pay === true && (item.status === 'pending' || item.status === 'failed'),
                    canDelete: item.can_delete === true,
                    time: this.formatOrderTime(item.created_at || item.time || ''),
                    canAction: Number(item.id) > 0,
                };
            });
            const newOrders = reset ? mapped : this.data.orders.concat(mapped);
            const hasMore = newOrders.length < resp.total;
            this.setData({
                orders: newOrders,
                currentType: filter,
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
                this.setData({ orders: [], showReviewModal: false, page: 1, hasMore: false, listError: '暂无访问权限，点击重试' });
            }
            else {
                this.setData({ listError: '列表加载失败，点击重试' });
            }
            console.error('获取订单列表失败:', err);
        }
        finally {
            if (active()) {
                this._listPending = false;
                this.setData({ loading: false, loadingMore: false });
                wx.stopPullDownRefresh();
            }
        }
    },
    retryList() { return this.loadOrders(this._retryReset, this._retryFilter); },
    getTypeText(type) {
        const map = {
            recharge: '充值',
            consume: '消费',
            culture: '文创',
            withdraw: '提现',
            certification: '认证',
        };
        return map[type] || '其他';
    },
    getStatusText(status) {
        const map = {
            success: '已完成',
            pending: '处理中',
            delivering: '支付结果待确认',
            payment_review: '支付待人工核对',
            payment_closed: '支付已关闭',
            refunding: '退款中',
            refunded: '已退款',
            failed: '失败',
            cancelled: '已取消',
        };
        return map[status] || '未知';
    },
    getReviewStatusText(status) {
        const map = {
            not_applicable: '无需评价',
            pending_review: '待评价',
            reviewed: '已评价',
        };
        return map[status] || '暂无';
    },
    formatOrderTitle(title, orderCategory) {
        const safeTitle = String(title || '').trim();
        if (!safeTitle) {
            return this.getOrderCategoryText(orderCategory);
        }
        if (safeTitle.includes('-')) {
            const lastPart = safeTitle.split('-').pop() || '';
            if (ORDER_SCENE_TITLE_MAP[lastPart]) {
                return ORDER_SCENE_TITLE_MAP[lastPart];
            }
        }
        return safeTitle;
    },
    formatOrderDescription(description) {
        const safeDescription = String(description || '').trim();
        if (safeDescription) {
            return safeDescription;
        }
        return '';
    },
    getOrderCategoryText(orderCategory) {
        const map = {
            template: '模板消费',
            service: '设计服务',
            recharge: '账户充值',
            ai: 'AI生成订单',
            withdraw: '提现申请',
            certification: '认证服务',
        };
        const key = String(orderCategory || '').trim();
        return map[key] || '订单详情';
    },
    formatOrderTime(timeValue) {
        if (!timeValue) {
            return '';
        }
        const date = new Date(timeValue);
        if (Number.isNaN(date.getTime())) {
            return timeValue;
        }
        const year = date.getFullYear();
        const month = String(date.getMonth() + 1).padStart(2, '0');
        const day = String(date.getDate()).padStart(2, '0');
        const hour = String(date.getHours()).padStart(2, '0');
        const minute = String(date.getMinutes()).padStart(2, '0');
        return `${year}-${month}-${day} ${hour}:${minute}`;
    },
    onFilterTap(e) {
        const type = e.currentTarget.dataset.type || 'all';
        if (type === (this._listPending ? this._pendingFilter : this.data.currentType))
            return;
        this.loadOrders(true, type);
    },
    onPullDownRefresh() {
        this.loadSummary();
        this.loadOrders(true);
    },
    onReachBottom() {
        this.loadOrders(false);
    },
    openReviewModal(e) {
        const id = Number(e.currentTarget.dataset.id) || 0;
        const title = String(e.currentTarget.dataset.title || '订单');
        if (!id) {
            wx.showToast({
                title: '订单信息异常',
                icon: 'none',
            });
            return;
        }
        this.setData({
            showReviewModal: true,
            reviewForm: {
                orderId: id,
                orderTitle: title,
                rating: 5,
                content: '',
            },
        });
    },
    closeReviewModal() {
        if (this.data.reviewSubmitting) {
            return;
        }
        this.setData({
            showReviewModal: false,
            reviewForm: {
                orderId: 0,
                orderTitle: '',
                rating: 5,
                content: '',
            },
        });
    },
    onReviewStarTap(e) {
        const rating = Number(e.currentTarget.dataset.rating) || 5;
        this.setData({
            'reviewForm.rating': rating,
        });
    },
    onReviewContentInput(e) {
        this.setData({
            'reviewForm.content': e.detail.value || '',
        });
    },
    onReviewModalContentTap() {
    },
    async submitReview() {
        const token = this.data.token;
        if (!this.currentRead(token) || this.data.reviewSubmitting)
            return;
        const orderId = Number(this.data.reviewForm.orderId) || 0;
        const rating = Number(this.data.reviewForm.rating) || 5;
        const content = String(this.data.reviewForm.content || '').trim();
        if (!orderId) {
            wx.showToast({
                title: '订单信息异常',
                icon: 'none',
            });
            return;
        }
        if (!content) {
            wx.showToast({
                title: '请填写评价内容',
                icon: 'none',
            });
            return;
        }
        this.setData({ reviewSubmitting: true });
        try {
            const apiPath = `/api/v1/miniprogram/user/orders/${orderId}/review`;
            const body = {
                rating,
                content,
            };
            const headers = this.getAuthHeaders(apiPath, body);
            if (!headers) {
                throw new Error('生成请求头失败');
            }
            const resp = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    timeout: 30000,
                    method: 'POST',
                    header: headers,
                    data: body,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const d = res.data;
                            if (d.code === 0) {
                                resolve(d.data || {});
                            }
                            else {
                                reject(new Error(d.msg || '评价失败'));
                            }
                        }
                        else {
                            reject(new Error((0, content_moderation_message_1.contentModerationMessage)(res.statusCode) || `请求失败: ${res.statusCode}`));
                        }
                    },
                    fail: () => reject(new Error('评价结果未确认，请先刷新核对')),
                });
            });
            if (!this.sameAccount(token))
                return;
            this.setData({
                orders: this.data.orders.map((item) => {
                    if (item.id !== orderId) {
                        return item;
                    }
                    return {
                        ...item,
                        reviewStatus: String(resp.review_status || 'reviewed'),
                        reviewStatusText: this.getReviewStatusText(String(resp.review_status || 'reviewed')),
                        canReview: false,
                    };
                }),
                showReviewModal: false,
                reviewForm: {
                    orderId: 0,
                    orderTitle: '',
                    rating: 5,
                    content: '',
                },
            });
            this.restartPendingOrders();
            if (this._returned)
                return;
            wx.showToast({
                title: '评价成功',
                icon: 'success',
            });
        }
        catch (err) {
            if (!this.currentRead(token))
                return;
            wx.showToast({
                title: err?.message || '评价失败',
                icon: 'none',
            });
        }
        finally {
            if (this.sameAccount(token))
                this.setData({ reviewSubmitting: false });
        }
    },
    onViewOrder(e) {
        const id = e.currentTarget.dataset.id;
        if (!id) {
            wx.showToast({
                title: '订单信息异常',
                icon: 'none',
            });
            return;
        }
        const currentOrder = (this.data.orders || []).find((item) => Number(item.id) === Number(id));
        if (currentOrder && currentOrder.type !== 'certification') {
            try {
                wx.setStorageSync(ORDER_DETAIL_SNAPSHOT_STORAGE_KEY, currentOrder);
            }
            catch (error) {
                console.warn('缓存订单详情快照失败:', error);
            }
        }
        wx.navigateTo({
            url: `/pages/orderdetail/orderdetail?id=${id}${currentOrder?.orderNo ? `&order_no=${encodeURIComponent(currentOrder.orderNo)}` : ''}`,
            success: (res) => {
                if (currentOrder) {
                    res.eventChannel.emit('orderData', currentOrder);
                }
            },
        });
    },
    async deleteOrderRecord(id) {
        const token = this.data.token;
        if (!this.currentRead(token))
            return;
        const apiPath = `/api/v1/miniprogram/user/orders/${id}`;
        const headers = this.getAuthHeaders(apiPath, {});
        if (!headers) {
            throw new Error('登录态已失效，请重新登录');
        }
        wx.showLoading({ title: '删除中...', mask: true });
        try {
            await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'DELETE',
                    header: headers,
                    success: (response) => {
                        if (response.statusCode === 200 && response.data) {
                            const data = response.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '删除订单失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${response.statusCode}`));
                    },
                    fail: reject,
                });
            });
            if (!this.sameAccount(token))
                return;
            const filter = this._listPending ? this._pendingFilter : this.data.currentType;
            // 删除会改变分页偏移。需要续读时从当前目标筛选的第一页重新核对。
            const refresh = this._listPending || this.data.hasMore;
            this.setData({ orders: this.data.orders.filter(item => item.id !== id), hasMore: false, loadingMore: false, page: 1 });
            if (this._returned)
                return;
            if (refresh)
                void this.loadOrders(true, filter);
            await this.loadSummary();
            if (!this.currentRead(token))
                return;
            wx.showToast({
                title: '已删除',
                icon: 'success',
            });
        }
        finally {
            wx.hideLoading();
        }
    },
    onOrderLongPress(e) {
        const id = Number(e.currentTarget.dataset.id) || 0;
        const title = String(e.currentTarget.dataset.title || '该订单');
        const canDelete = e.currentTarget.dataset.canDelete === true || e.currentTarget.dataset.canDelete === 'true';
        const canCancel = e.currentTarget.dataset.canCancel === true || e.currentTarget.dataset.canCancel === 'true';
        const canContinuePay = e.currentTarget.dataset.canContinuePay === true || e.currentTarget.dataset.canContinuePay === 'true';
        if (!id) {
            wx.showToast({
                title: '订单信息异常',
                icon: 'none',
            });
            return;
        }
        if (!canDelete) {
            let message = '当前订单暂不支持删除';
            if (canCancel) {
                message = '处理中订单请先取消后再删除';
            }
            else if (canContinuePay) {
                message = '可继续支付的订单暂不支持删除';
            }
            wx.showToast({
                title: message,
                icon: 'none',
            });
            return;
        }
        const token = this.data.token;
        wx.vibrateShort({ type: 'light' });
        wx.showModal({
            title: '删除订单记录',
            content: `确定删除“${title}”吗？删除后仅在你的订单列表中隐藏，不影响实际支付、对账和后台记录。`,
            confirmText: '删除',
            confirmColor: '#e34c4c',
            success: async (res) => {
                if (!res.confirm || !this.currentRead(token))
                    return;
                try {
                    await this.deleteOrderRecord(id);
                }
                catch (error) {
                    if (!this.currentRead(token))
                        return;
                    wx.showToast({
                        title: error?.message || '删除订单失败',
                        icon: 'none',
                    });
                }
            },
        });
    },
    async onContinueCertificationPay(e) {
        const { token, orders, payLoading } = this.data;
        if (!token || token !== wx.getStorageSync('token')) {
            wx.showToast({ title: '请重新登录后查看订单', icon: 'none' });
            return;
        }
        const id = Number(e.currentTarget.dataset.id);
        const orderNo = String(e.currentTarget.dataset.orderNo || e.currentTarget.dataset.orderno || '');
        const item = orders.find(row => row.id === id && row.orderNo === orderNo);
        if (payLoading || !item?.canContinuePay)
            return;
        this.setData({ payLoading: true });
        try {
            const result = await (0, virtualpay_1.certificationPayment)(token, { orderId: id, orderNo, amountFen: item.amountFen });
            if (token !== wx.getStorageSync('token'))
                return;
            (0, virtualpay_1.certificationPaymentMessage)(result);
            const status = result.state === 'REVIEW' ? 'payment_review' : result.state === 'PENDING' ? 'delivering' : '';
            this.setData({
                orders: this.data.orders.map(row => row.id === id ? {
                    ...row, canContinuePay: false,
                    ...(status ? { status, statusText: this.getStatusText(status) } : {}),
                } : row),
            });
            if (status)
                return;
            if (result.success)
                await this.loadSummary();
            if (token === wx.getStorageSync('token'))
                await this.loadOrders(true);
        }
        finally {
            if (this.data.token === token)
                this.setData({ payLoading: false });
        }
    },
    onCancelOrder(e) {
        const id = Number(e.currentTarget.dataset.id) || 0;
        if (!id) {
            wx.showToast({
                title: '订单信息异常',
                icon: 'none',
            });
            return;
        }
        const token = this.data.token;
        wx.showModal({
            title: '确认取消',
            content: '确定要取消这个充值订单吗？取消后需要重新发起支付。',
            success: async (res) => {
                if (res.confirm && this.currentRead(token)) {
                    try {
                        const apiPath = `/api/v1/miniprogram/user/orders/${id}/cancel`;
                        const headers = this.getAuthHeaders(apiPath, {});
                        if (!headers) {
                            throw new Error('登录态已失效，请重新登录');
                        }
                        await new Promise((resolve, reject) => {
                            wx.request({
                                url: `${API_BASE_URL}${apiPath}`,
                                method: 'POST',
                                header: headers,
                                data: {},
                                success: (response) => {
                                    if (response.statusCode === 200 && response.data) {
                                        const data = response.data;
                                        if (data.code === 0) {
                                            resolve(data.data || {});
                                            return;
                                        }
                                        reject(new Error(data.msg || '取消订单失败'));
                                        return;
                                    }
                                    reject(new Error(`请求失败: ${response.statusCode}`));
                                },
                                fail: reject,
                            });
                        });
                        if (!this.sameAccount(token))
                            return;
                        this.setData({
                            orders: this.data.orders.map((item) => {
                                if (item.id !== id) {
                                    return item;
                                }
                                return {
                                    ...item,
                                    status: 'cancelled',
                                    statusText: this.getStatusText('cancelled'),
                                    canCancel: false,
                                    canContinuePay: false,
                                    canDelete: true,
                                    canReview: false,
                                };
                            }),
                        });
                        this.restartPendingOrders();
                        if (this._returned)
                            return;
                        wx.showToast({
                            title: '订单已取消',
                            icon: 'success',
                        });
                    }
                    catch (error) {
                        if (!this.currentRead(token))
                            return;
                        wx.showToast({
                            title: error?.message || '取消订单失败',
                            icon: 'none',
                        });
                    }
                }
            },
        });
    },
    onShareAppMessage() {
        return {
            title: '订单管理',
            path: '/pages/ordermanagement/ordermanagement',
        };
    },
});
