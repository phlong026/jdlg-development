"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const parameter_1 = require("../../utils/parameter");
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
    data: {
        token: '',
        deviceId: '',
        loading: true,
        payLoading: false,
        orderId: 0,
        orderNo: '',
        order: null,
    },
    async onLoad(options) {
        await this.initDeviceId();
        this.initToken();
        const eventChannel = this.getOpenerEventChannel();
        eventChannel.on('orderData', (orderData) => {
            this.applyFallbackOrder(orderData);
        });
        let orderId = Number(options?.id || 0);
        const orderNo = String(options?.order_no || '').trim();
        if (!orderId && !orderNo) {
            wx.showToast({ title: '订单信息异常', icon: 'none' });
            this.setData({ loading: false });
            return;
        }
        this.setData({ orderId, orderNo });
        const snapshotOrder = this.getStoredOrderSnapshot(orderId, orderNo);
        if (snapshotOrder) {
            if (snapshotOrder.type === 'certification' || snapshotOrder.orderCategory === 'certification' || snapshotOrder.order_category === 'certification') {
                orderId = orderId || Number(snapshotOrder.id || 0);
                this.setData({ orderId });
            }
            else {
                this.applyFallbackOrder(snapshotOrder);
                return;
            }
        }
        if (orderId) {
            await this.loadOrderDetail(orderId);
            return;
        }
        this.setData({ loading: false });
    },
    onShow() {
        if (!this.data.token || this.data.token === wx.getStorageSync('token'))
            return;
        this.initToken();
        // An order number belongs to the previous account. A fresh selection is required.
        this.setData({ order: null, orderNo: '', orderId: 0, payLoading: false, loading: false });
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
            catch (error) {
                console.error('获取设备ID失败:', error);
            }
        }
        this.setData({ deviceId: deviceId || '' });
    },
    initToken() {
        const token = wx.getStorageSync('token');
        this.setData({ token: token || '' });
        if (!token) {
            wx.showToast({ title: '请先登录', icon: 'none' });
        }
    },
    getAuthHeaders(apiPath, body = {}) {
        const token = this.data.token;
        if (!token) {
            return null;
        }
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, this.data.deviceId);
        return {
            ...(0, parameter_1.paramsToHeaders)(params),
            'Content-Type': 'application/json',
        };
    },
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
    formatOrderDescription(description, orderCategory) {
        const safeDescription = String(description || '').trim();
        if (safeDescription) {
            return safeDescription;
        }
        return this.getOrderCategoryText(orderCategory);
    },
    formatOrderTime(timeValue) {
        if (!timeValue) {
            return '';
        }
        const normalizedValue = String(timeValue)
            .trim()
            .replace(/\./g, '-')
            .replace(/T/g, ' ');
        let candidate = normalizedValue;
        if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/.test(candidate)) {
            candidate = `${candidate}:00`;
        }
        const date = new Date(candidate.replace(/-/g, '/'));
        if (Number.isNaN(date.getTime())) {
            return normalizedValue;
        }
        const year = date.getFullYear();
        const month = String(date.getMonth() + 1).padStart(2, '0');
        const day = String(date.getDate()).padStart(2, '0');
        const hour = String(date.getHours()).padStart(2, '0');
        const minute = String(date.getMinutes()).padStart(2, '0');
        return `${year}-${month}-${day} ${hour}:${minute}`;
    },
    getStoredOrderSnapshot(orderId, orderNo) {
        try {
            const snapshot = wx.getStorageSync(ORDER_DETAIL_SNAPSHOT_STORAGE_KEY);
            if (!snapshot) {
                return null;
            }
            const snapshotId = Number(snapshot.id || 0);
            const snapshotOrderNo = String(snapshot.orderNo || snapshot.order_no || '').trim();
            if ((orderId > 0 && snapshotId === orderId) || (orderNo && snapshotOrderNo === orderNo)) {
                return snapshot;
            }
        }
        catch (error) {
            console.warn('读取订单详情快照失败:', error);
        }
        return null;
    },
    normalizeOrderDetail(detail) {
        const orderCategory = String(detail.order_category || detail.orderCategory || '').trim();
        const type = String(detail.type || 'consume');
        const cert = type === 'certification' || orderCategory === 'certification';
        const status = String(detail.status || 'success');
        const reviewStatus = String(detail.review_status || detail.reviewStatus || 'not_applicable');
        const amount = Number(detail.amount_stones ?? detail.amount) || 0;
        return {
            id: Number(detail.id || 0),
            orderNo: String(detail.order_no || detail.orderNo || this.data.orderNo || ''),
            type,
            typeText: this.getTypeText(type),
            orderCategory,
            orderCategoryText: this.getOrderCategoryText(orderCategory),
            designerUserId: Number(detail.designer_user_id || detail.designerUserId || 0),
            title: this.formatOrderTitle(String(detail.title || detail.name || ''), orderCategory),
            description: this.formatOrderDescription(String(detail.description || detail.desc || ''), orderCategory),
            amount,
            amountText: (0, order_amount_1.formatOrderStones)(amount),
            amountFen: Number(detail.amount_fen ?? detail.amountFen ?? 0),
            certificationFee: cert ? (0, virtualpay_1.certificationAmount)(Number(detail.amount_fen ?? detail.amountFen ?? 0)) : '',
            status,
            statusText: this.getStatusText(status),
            reviewStatus,
            reviewStatusText: this.getReviewStatusText(reviewStatus),
            completedAt: this.formatOrderTime(String(detail.completed_at || detail.completedAt || '')),
            createdAt: this.formatOrderTime(String(detail.created_at || detail.createdAt || detail.time || '')),
            canContinuePay: cert && detail.can_continue_pay === true && (status === 'pending' || status === 'failed'),
        };
    },
    applyFallbackOrder(orderData) {
        if (!orderData) {
            return;
        }
        // A cached row is for display only. Never derive payment permission from it.
        if (orderData.type === 'certification' || orderData.orderCategory === 'certification' || orderData.order_category === 'certification')
            return;
        const order = this.normalizeOrderDetail(orderData);
        this.setData({
            order,
            loading: false,
            orderId: order.id || this.data.orderId,
            orderNo: order.orderNo || this.data.orderNo,
        });
    },
    async loadOrderDetail(orderId) {
        const token = this.data.token;
        if (!token) {
            this.setData({ loading: false });
            return;
        }
        try {
            const apiPath = `/api/v1/miniprogram/user/orders/${orderId}`;
            const headers = this.getAuthHeaders(apiPath, {});
            if (!headers) {
                throw new Error('生成请求头失败');
            }
            const detail = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0) {
                                resolve(data.data || {});
                                return;
                            }
                            reject(new Error(data.msg || '获取订单详情失败'));
                            return;
                        }
                        reject(new Error(`请求失败: ${res.statusCode}`));
                    },
                    fail: reject,
                });
            });
            if (token !== this.data.token || (detail.type === 'certification' && token !== wx.getStorageSync('token')))
                return;
            const order = this.normalizeOrderDetail(detail);
            this.setData({ order, loading: false, orderNo: order.orderNo || this.data.orderNo });
        }
        catch (error) {
            if (token !== this.data.token)
                return;
            this.setData({ loading: false });
            if (this.data.order) {
                return;
            }
            console.error('获取订单详情失败:', error);
            wx.showToast({
                title: error?.message || '获取订单详情失败',
                icon: 'none',
            });
        }
    },
    async continuePay() {
        const { token, order, payLoading } = this.data;
        if (!token || token !== wx.getStorageSync('token')) {
            wx.showToast({ title: '请重新登录后查看订单', icon: 'none' });
            return;
        }
        if (payLoading || !order?.canContinuePay)
            return;
        this.setData({ payLoading: true });
        try {
            const result = await (0, virtualpay_1.certificationPayment)(token, {
                orderId: order.id, orderNo: order.orderNo, amountFen: order.amountFen,
            });
            if (token !== wx.getStorageSync('token') || this.data.order?.id !== order.id || this.data.order.orderNo !== order.orderNo)
                return;
            (0, virtualpay_1.certificationPaymentMessage)(result);
            if (result.state === 'REVIEW' || result.state === 'PENDING') {
                const status = result.state === 'REVIEW' ? 'payment_review' : 'delivering';
                this.setData({ order: { ...order, status, statusText: this.getStatusText(status), canContinuePay: false } });
                return;
            }
            this.setData({ order: { ...order, canContinuePay: false } });
            if (order.id > 0)
                await this.loadOrderDetail(order.id);
        }
        finally {
            if (this.data.token === token)
                this.setData({ payLoading: false });
        }
    },
    copyOrderNo() {
        const orderNo = this.data.order?.orderNo || '';
        if (!orderNo) {
            wx.showToast({ title: '暂无订单号', icon: 'none' });
            return;
        }
        wx.setClipboardData({
            data: orderNo,
            success: () => {
                wx.showToast({ title: '订单号已复制', icon: 'success' });
            },
        });
    },
});
