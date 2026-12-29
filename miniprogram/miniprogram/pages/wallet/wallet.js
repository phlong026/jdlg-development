"use strict";
// pages/wallet/wallet.ts
const API_BASE_URL = 'https://api.jiadilingguang.com';
const EXCHANGE_RATIO = 10; // 10 灵石 = 1 人民币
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
const STONES_PATH = '/api/v1/miniprogram/user/stones';
function requestWallet(token, suffix, data, headers) {
    return new Promise((resolve, reject) => {
        wx.request({
            url: API_BASE_URL + STONES_PATH + suffix,
            method: suffix === '/details' ? 'POST' : 'GET',
            data,
            header: headers || { token, 'Content-Type': 'application/json' },
            timeout: suffix === '' && data ? 3000 : 8000,
            success: (res) => {
                const result = res.data;
                if ([401, 403, 428].includes(res.statusCode) || [401, 403, 428].includes(Number(result?.code))) {
                    reject(Object.assign(new Error('暂无访问权限'), { accessDenied: true }));
                }
                else if (res.statusCode === 200 && result?.code === 0) {
                    resolve(result.data);
                }
                else {
                    reject(new Error('钱包请求失败 ' + res.statusCode));
                }
            },
            fail: reject,
        });
    });
}
function balanceData(data) {
    const stones = data?.stones;
    if (!Number.isSafeInteger(stones))
        return null;
    return { stones, rmbAmount: (stones / EXCHANGE_RATIO).toFixed(2), balanceReady: true, balanceError: false };
}
function summaryData(data) {
    const recentGain = Number.isSafeInteger(data?.recent_gain) ? data.recent_gain : null;
    const recentConsume = Number.isSafeInteger(data?.recent_consume) ? data.recent_consume : null;
    if (recentGain === null && recentConsume === null)
        return null;
    return { recentGain, recentConsume, summaryReady: true, summaryError: false };
}
Page({
    _hidden: false, _closed: false, _read: 0,
    _balanceRead: 0, _summaryRead: 0, _recordsRead: 0,
    data: {
        token: '',
        loading: true,
        balanceReady: false, summaryReady: false, recordsReady: false,
        balanceError: false, summaryError: false, recordsError: false,
        // 余额与统计
        stones: 0,
        rmbAmount: '0.00',
        recentGain: null,
        recentConsume: null,
        // 最近灵石记录（所有用户可见）
        records: [],
    },
    async onLoad() {
        this._hidden = false;
        this._closed = false;
        this.initToken();
        await this.loadWalletData();
    },
    onShow() {
        if (!this._hidden || this._closed)
            return;
        this._hidden = false;
        const token = String(wx.getStorageSync('token') || '');
        if (token !== this.data.token) {
            this.setData({ token, loading: !!token, balanceReady: false, summaryReady: false, recordsReady: false,
                balanceError: false, summaryError: false, recordsError: false,
                stones: 0, rmbAmount: '0.00', recentGain: null, recentConsume: null, records: [] });
        }
        if (token)
            void this.loadWalletData();
    },
    onHide() { this._hidden = true; },
    onUnload() { this._closed = true; },
    currentWallet(token, request) {
        return !this._closed && !this._hidden && request === this._read && token === this.data.token && token === wx.getStorageSync('token');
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
    async loadWalletData() {
        const token = this.data.token;
        if (!token) {
            this.setData({ loading: false });
            return;
        }
        if (!this.currentWallet(token, this._read))
            return;
        const request = ++this._read;
        const balance = this._balanceRead, summary = this._summaryRead, records = this._recordsRead;
        this.setData({ loading: true, balanceError: false, summaryError: false, recordsError: false });
        try {
            let view;
            try {
                view = await requestWallet(token, '', { view: 'wallet' });
            }
            catch (err) {
                if (!this.currentWallet(token, request))
                    return;
                if (err?.accessDenied) {
                    this.clearDeniedWallet();
                    return;
                }
                console.warn('钱包首屏请求失败，分区重新加载', err);
            }
            if (!this.currentWallet(token, request))
                return;
            // 旧服务只返回余额。仅补读缺失的分区，保留单项重试的新结果。
            const patch = {};
            const retry = [];
            if (balance === this._balanceRead) {
                const data = balanceData(view);
                if (data)
                    Object.assign(patch, data);
                else
                    retry.push(this.loadStones());
            }
            if (summary === this._summaryRead) {
                const data = summaryData(view);
                if (data && data.recentGain !== null && data.recentConsume !== null)
                    Object.assign(patch, data);
                else
                    retry.push(this.loadSummary());
            }
            if (records === this._recordsRead) {
                const data = this.recordsData(view);
                if (data)
                    Object.assign(patch, data);
                else
                    retry.push(this.loadRecentRecords());
            }
            if (Object.keys(patch).length)
                this.setData(patch);
            await Promise.all(retry);
        }
        finally {
            if (this.currentWallet(token, request))
                this.setData({ loading: false });
        }
    },
    clearDeniedWallet() {
        ++this._read;
        this.setData({ loading: false, balanceReady: false, summaryReady: false, recordsReady: false,
            balanceError: true, summaryError: true, recordsError: true,
            stones: 0, rmbAmount: '0.00', recentGain: null, recentConsume: null, records: [] });
    },
    async loadStones() {
        const request = this._read;
        const token = this.data.token;
        if (!token || !this.currentWallet(token, request))
            return;
        const read = ++this._balanceRead;
        const active = () => read === this._balanceRead && this.currentWallet(token, request);
        try {
            const data = balanceData(await requestWallet(token, ''));
            if (!active())
                return;
            if (!data)
                throw new Error('余额不可用');
            this.setData(data);
        }
        catch (err) {
            if (!active())
                return;
            if (err?.accessDenied)
                return this.clearDeniedWallet();
            this.setData({ balanceReady: false, balanceError: true });
            console.error('获取钱包信息失败:', err);
        }
    },
    async loadSummary() {
        const request = this._read;
        const token = this.data.token;
        if (!token || !this.currentWallet(token, request))
            return;
        const read = ++this._summaryRead;
        const active = () => read === this._summaryRead && this.currentWallet(token, request);
        try {
            // The current endpoint uses token auth, so statistics do not wait for a
            // device fingerprint before the first wallet view can render.
            const headers = { token, 'Content-Type': 'application/json' };
            const data = summaryData(await requestWallet(token, '/summary', undefined, headers));
            if (!active())
                return;
            if (!data)
                throw new Error('灵石统计数据缺失');
            this.setData(data);
        }
        catch (err) {
            if (!active())
                return;
            if (err?.accessDenied)
                return this.clearDeniedWallet();
            this.setData({ summaryReady: false, summaryError: true });
            console.warn('获取灵石统计失败:', err);
        }
    },
    async loadRecentRecords() {
        const request = this._read;
        const token = this.data.token;
        if (!token || !this.currentWallet(token, request))
            return;
        const read = ++this._recordsRead;
        const active = () => read === this._recordsRead && this.currentWallet(token, request);
        try {
            const res = await requestWallet(token, '/details', { page: 1, page_size: 5 });
            if (!active())
                return;
            const data = this.recordsData(res);
            if (!data)
                throw new Error('明细数据不完整');
            this.setData(data);
        }
        catch (err) {
            if (!active())
                return;
            if (err?.accessDenied)
                return this.clearDeniedWallet();
            this.setData({ recordsError: true });
            console.error('获取最近灵石记录失败:', err);
        }
    },
    recordsData(res) {
        const list = res?.list === null && res.total === 0 ? [] : res?.list;
        if (!Array.isArray(list) || (!list.length && res.total > 0) ||
            list.some(item => !Number.isSafeInteger(item?.amount)))
            return null;
        const records = list.map((item, index) => {
            const amount = getSignedStoneAmount(item);
            return {
                id: item.id || index,
                type: item.type || 'consume',
                title: this.getTitleByType(item),
                desc: item.desc || item.scene_desc || '',
                amount,
                amountText: formatStoneAmount(amount),
                amountClass: amount > 0 ? 'plus' : 'minus',
                time: item.created_at || '',
            };
        });
        return { records, recordsReady: true, recordsError: false };
    },
    getTitleByType(item) {
        const type = item.type;
        if (type === 'refund_deduct')
            return '退款扣回';
        if (type === 'recharge')
            return '充值获得';
        if (type === 'checkin')
            return '签到奖励';
        if (type === 'invite')
            return '邀请注册奖励';
        if (type === 'invite_reward')
            return '邀请返利';
        if (type === 'manual_grant')
            return '管理员补发';
        if (type === 'manual_deduct')
            return '管理员扣减';
        if (type === 'withdraw')
            return '提现扣减';
        if (type === 'task')
            return item.title || '活动/任务奖励';
        if (item.scene === 'ai_draw_single' || item.scene === 'ai_draw_multi') {
            return 'AI绘图消耗';
        }
        if (item.scene && item.scene.indexOf('ai_chat') >= 0) {
            return 'AI聊天消耗';
        }
        return item.title || '灵石消耗';
    },
    onPullDownRefresh() {
        this.loadWalletData().finally(() => {
            wx.stopPullDownRefresh();
        });
    },
    goToTopupCenter() {
        if (!this.data.token) {
            wx.showToast({
                title: '请先登录',
                icon: 'none',
            });
            return;
        }
        wx.redirectTo({
            url: '/pages/topupcenter/topupcenter',
        });
    },
    goToStoneDetails() {
        if (this.data.token) {
            require('../../utils/wallet-details-prefetch').prefetchStoneDetails(this.data.token);
        }
        wx.navigateTo({
            url: '/pages/lingshidetails/lingshidetails',
        });
    },
    onShareAppMessage() {
        return {
            title: '我的钱包',
            path: '/pages/wallet/wallet',
        };
    },
});
