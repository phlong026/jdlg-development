"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/lingshidetails/lingshidetails.ts
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const walletDetailsPrefetch = require('../../utils/wallet-details-prefetch');
function isPositiveStoneRecord(item) {
    const type = String(item?.type || '').toLowerCase();
    if (['recharge', 'checkin', 'invite', 'invite_reward', 'manual_grant'].includes(type)) {
        return true;
    }
    if (['consume', 'manual_deduct', 'withdraw', 'refund_deduct'].includes(type)) {
        return false;
    }
    const detailText = [item?.title, item?.desc, item?.scene_desc, item?.remark]
        .map((value) => String(value || '').toLowerCase())
        .join(' ');
    if (detailText.includes('退回') ||
        detailText.includes('退款') ||
        detailText.includes('奖励') ||
        detailText.includes('返利') ||
        detailText.includes('获得') ||
        detailText.includes('模板付费')) {
        return true;
    }
    if (detailText.includes('扣减') ||
        detailText.includes('扣费') ||
        detailText.includes('消耗') ||
        detailText.includes('提现') ||
        detailText.includes('支付') ||
        detailText.includes('购买')) {
        return false;
    }
    return Number(item?.amount || 0) >= 0;
}
function getSignedStoneAmount(item) {
    const amount = Math.abs(Number(item?.amount || 0));
    if (!amount) {
        return 0;
    }
    return isPositiveStoneRecord(item) ? amount : -amount;
}
function formatStoneAmount(amount) {
    return amount > 0 ? `+${amount}` : `${amount}`;
}
Page({
    // 资料门禁可能在同一个实例重新进入，序号不能随 data 重置。
    _recordsRead: 0, _summaryRead: 0, _lifetime: 0, _closed: false,
    data: {
        token: '',
        deviceId: '',
        loading: true,
        loadingMore: false,
        page: 1,
        pageSize: 20,
        hasMore: true,
        currentType: 'all',
        balance: 0,
        recentConsume: 0,
        recentGain: 0,
        checkinTotal: 0,
        records: [],
    },
    async onLoad() {
        this._closed = false;
        this._lifetime++;
        this.initToken();
        this.loadRecords(true);
        this.loadSummary();
        void this.initDeviceId();
    },
    onShow() {
        const token = String(wx.getStorageSync('token') || '');
        if (this._closed || token === this.data.token)
            return;
        // 同一用户续签时门禁只触发 onShow，原凭证的请求不能继续回填。
        this.setData({ token, balance: 0, recentConsume: 0, recentGain: 0, checkinTotal: 0,
            records: [], page: 1, loading: !!token, loadingMore: false, hasMore: true });
        if (token) {
            void this.loadRecords(true);
            void this.loadSummary();
        }
    },
    onUnload() {
        this._closed = true;
        this._recordsRead++;
        this._summaryRead++;
    },
    currentAccount(token) {
        return !this._closed && token === this.data.token && token === wx.getStorageSync('token');
    },
    async initDeviceId() {
        const lifetime = this._lifetime;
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
        if (this._closed || lifetime !== this._lifetime)
            return;
        this.setData({ deviceId: deviceId || '' });
    },
    initToken() {
        const token = wx.getStorageSync('token');
        if (!token) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
        }
        this.setData({ token: token || '' });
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
    // 顶部统计信息（当前余额 + 近30天统计）
    async loadSummary() {
        const token = this.data.token;
        if (!token || !this.currentAccount(token))
            return;
        const read = ++this._summaryRead;
        const current = () => read === this._summaryRead && this.currentAccount(token);
        try {
            const apiPath = '/api/v1/miniprogram/user/stones/summary';
            const headers = { token, 'Content-Type': 'application/json' };
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    timeout: 15000,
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
            if (!current())
                return;
            this.setData({
                balance: data.balance || 0,
                recentConsume: data.recent_consume || 0,
                recentGain: data.recent_gain || 0,
                checkinTotal: data.checkin_total || 0,
            });
        }
        catch (err) {
            if (current())
                console.error('获取灵石统计失败:', err);
        }
    },
    // 加载明细记录
    async loadRecords(reset = false) {
        const token = this.data.token;
        if (!token) {
            this.setData({ loading: false });
            return;
        }
        if (!this.currentAccount(token))
            return;
        if (reset) {
            this.setData({
                page: 1,
                hasMore: true,
                records: [],
            });
        }
        else {
            if (this.data.loading || !this.data.hasMore || this.data.loadingMore)
                return;
        }
        const read = ++this._recordsRead;
        const type = this.data.currentType;
        const current = () => read === this._recordsRead && type === this.data.currentType && this.currentAccount(token);
        const page = reset ? 1 : this.data.page + 1;
        this.setData({
            loading: reset,
            loadingMore: !reset,
        });
        try {
            const apiPath = '/api/v1/miniprogram/user/stones/details';
            const body = {
                page,
                page_size: this.data.pageSize,
                fast: true,
            };
            if (this.data.currentType !== 'all') {
                body.type = this.data.currentType;
            }
            let resp;
            const handoff = reset && page === 1 && this.data.currentType === 'all'
                && typeof walletDetailsPrefetch.takeStoneDetailsPrefetch === 'function'
                ? walletDetailsPrefetch.takeStoneDetailsPrefetch(token)
                : null;
            if (handoff) {
                try {
                    resp = await handoff;
                }
                catch (_) {
                    // A failed handoff is only an optimization failure. Retry through
                    // the normal signed request so the existing error and auth paths win.
                }
            }
            if (!current())
                return;
            if (!resp) {
                const headers = this.getAuthHeaders(apiPath, body);
                if (!headers)
                    return;
                resp = await new Promise((resolve, reject) => {
                    wx.request({
                        url: `${API_BASE_URL}${apiPath}`,
                        method: 'POST',
                        timeout: 15000,
                        header: headers,
                        data: body,
                        success: (res) => {
                            if (res.statusCode === 200 && res.data) {
                                const d = res.data;
                                if (d.code === 0) {
                                    resolve(d.data);
                                }
                                else {
                                    reject(new Error(d.msg || '获取明细失败'));
                                }
                            }
                            else {
                                reject(new Error(`请求失败: ${res.statusCode}`));
                            }
                        },
                        fail: reject,
                    });
                });
            }
            if (!current())
                return;
            const list = (resp.list || []);
            const mapped = list.map((item, index) => {
                const signedAmount = getSignedStoneAmount(item);
                return {
                    id: item.id || index,
                    type: item.type || 'consume',
                    title: this.getTitleByType(item),
                    desc: item.desc || item.scene_desc || '',
                    amount: signedAmount,
                    amountText: formatStoneAmount(signedAmount),
                    amountClass: signedAmount > 0 ? 'plus' : 'minus',
                    time: item.created_at || '',
                    remark: item.remark || '',
                };
            });
            const newRecords = reset ? mapped : this.data.records.concat(mapped);
            const hasMore = resp.has_more !== undefined
                ? !!resp.has_more
                : newRecords.length < (resp.total || 0);
            this.setData({
                records: newRecords,
                page,
                hasMore,
            });
        }
        catch (err) {
            if (!current())
                return;
            console.error('获取灵石明细失败:', err);
            wx.showToast({
                title: '加载失败',
                icon: 'none',
            });
        }
        finally {
            if (current()) {
                this.setData({ loading: false, loadingMore: false });
                wx.stopPullDownRefresh();
            }
        }
    },
    getTitleByType(item) {
        const type = item.type;
        if (type === 'refund_deduct')
            return '退款扣回';
        if (type === 'recharge')
            return '充值获得';
        if (type === 'checkin')
            return '签到奖励';
        if (type === 'task')
            return item.title || '活动/任务奖励';
        // 默认消耗
        if (item.scene === 'ai_draw_single' || item.scene === 'ai_draw_multi') {
            return 'AI绘图消耗';
        }
        if (item.scene && item.scene.indexOf('ai_chat') >= 0) {
            return 'AI聊天消耗';
        }
        return item.title || '灵石消耗';
    },
    onFilterTap(e) {
        const type = e.currentTarget.dataset.type || 'all';
        if (type === this.data.currentType)
            return;
        this.setData({ currentType: type });
        this.loadRecords(true);
    },
    onPullDownRefresh() {
        this.loadSummary();
        this.loadRecords(true);
    },
    onReachBottom() {
        this.loadRecords(false);
    },
    onShareAppMessage() {
        return {
            title: '灵石明细',
            path: '/pages/lingshidetails/lingshidetails',
        };
    },
});
