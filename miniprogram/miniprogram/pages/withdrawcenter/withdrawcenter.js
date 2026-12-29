"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const virtualpay_1 = require("../../utils/virtualpay");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const EXCHANGE_RATIO = 10;
const WITHDRAW_PATH = '/api/v1/miniprogram/wechatpay/withdraw';
const activeWithdrawals = new Set();
let loadingOwner = 0;
// Older bundled typings predate the merchant transfer bridge. Its success
// callback acknowledges the native page only, never an account credit.
const wechat = wx;
function confirmationApp() {
    try {
        if (!wx.canIUse('requestMerchantTransfer') || typeof wechat.requestMerchantTransfer !== 'function')
            return '';
        const id = wx.getAccountInfoSync().miniProgram.appId;
        return typeof id === 'string' && id.trim() === id && id.length <= 32 ? id : '';
    }
    catch {
        return '';
    }
}
function openConfirmation(mchId, appId, pkg) {
    return new Promise(resolve => {
        // If the native page never returns, the next tap can still query the same bill.
        const timeout = setTimeout(() => resolve(false), 120000);
        const finish = (opened) => { clearTimeout(timeout); resolve(opened); };
        try {
            wechat.requestMerchantTransfer({
                mchId, appId, package: pkg,
                success: () => finish(true), fail: () => finish(false),
            });
        }
        catch {
            finish(false);
        }
    });
}
function newWithdrawalID() {
    return new Promise((resolve, reject) => {
        if (typeof wx.getRandomValues !== 'function')
            return reject(new Error('随机标识能力不可用'));
        wx.getRandomValues({
            length: 16, fail: reject,
            success: ({ randomValues }) => {
                const bytes = new Uint8Array(randomValues);
                if (bytes.length !== 16)
                    return reject(new Error('请求号生成失败'));
                resolve(Array.from(bytes, b => b.toString(16).padStart(2, '0')).join(''));
            },
        });
    });
}
Page({
    _statusVersion: 0,
    _balanceVersion: 0,
    _withdrawOwner: 0,
    _withdrawToken: '',
    data: {
        reviewNotice: '',
        token: '',
        deviceId: '',
        loading: true,
        canWithdraw: false,
        stones: 0,
        rmbAmount: '0.00',
        frozenAmount: '0.00',
        withdrawOptions: [10, 20, 50, 100, 200, 500],
        selectedWithdrawAmount: 100,
        withdrawRecords: [],
        withdrawRecordEmptyText: '暂时还没有提现记录',
    },
    async onLoad() {
        await this.initDeviceId();
        this.initToken();
        await this.initIdentityStatus();
        await this.loadStones();
        this.syncWithdrawRecordState();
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
    async initIdentityStatus() {
        const version = ++this._statusVersion;
        const token = this.data.token;
        this._withdrawOwner = 0;
        this._withdrawToken = '';
        const current = () => version === this._statusVersion && token === this.data.token && token === wx.getStorageSync('token');
        const apiPath = '/api/v1/miniprogram/certification/status';
        const headers = this.getAuthHeaders(apiPath);
        if (!headers || !current()) {
            this.setData({
                canWithdraw: false, reviewNotice: '',
            });
            return;
        }
        try {
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    timeout: 30000,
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
            if (!current())
                return;
            if (Number.isSafeInteger(data.user_id) && data.user_id > 0) {
                this._withdrawOwner = data.user_id;
                this._withdrawToken = token;
            }
            this.setData({
                canWithdraw: data.can_withdraw === true, reviewNotice: (0, virtualpay_1.certificationReviewNotice)(data),
            });
        }
        catch (error) {
            if (current())
                this.setData({ canWithdraw: false, reviewNotice: '' });
        }
    },
    async loadStones() {
        const token = this.data.token;
        const version = ++this._balanceVersion;
        const current = () => version === this._balanceVersion && token === this.data.token && token === wx.getStorageSync('token');
        const apiPath = '/api/v1/miniprogram/user/stones';
        const headers = this.getAuthHeaders(apiPath);
        if (!headers) {
            this.setData({ loading: false });
            return;
        }
        try {
            const data = await new Promise((resolve, reject) => {
                wx.request({
                    url: `${API_BASE_URL}${apiPath}`,
                    method: 'GET',
                    header: headers,
                    timeout: 30000,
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
            if (!current())
                return;
            const stones = Number(data.stones || 0);
            this.setData({
                stones,
                rmbAmount: (stones / EXCHANGE_RATIO).toFixed(2),
                loading: false,
            });
        }
        catch (error) {
            if (!current())
                return;
            this.setData({ loading: false });
            wx.showToast({
                title: error?.message || '加载余额失败',
                icon: 'none',
            });
        }
    },
    syncWithdrawRecordState() {
        this.setData({
            withdrawRecords: [],
            withdrawRecordEmptyText: this.data.canWithdraw
                ? '暂时还没有提现记录'
                : this.data.reviewNotice || '完成认证后即可使用提现功能',
        });
    },
    onSelectWithdrawAmount(e) {
        const amount = Number(e.currentTarget.dataset.amount || 0);
        if (!amount) {
            return;
        }
        this.setData({
            selectedWithdrawAmount: amount,
        });
    },
    onWithdraw() {
        // 阶段 5.3 / D3 决策：提现功能在虚拟支付迁移期间暂停。
        // 后端 /wechatpay/withdraw 在 VirtualPay.Enabled=true 时返回 403。
        // 前端先弹模态提示，避免用户走完整流程后再被服务端拒绝。
        // 资金路径调研落地（阶段 0.6）后，删除这段提示即可恢复旧链路。
        wx.showModal({
            title: '提现维护中',
            content: '受支付通道升级影响，提现功能暂时关闭，恢复时间将另行通知。',
            showCancel: false,
            confirmText: '我知道了',
        });
    },
    // 维护开关保持在 onWithdraw。仅在用户再次操作时查询结果，不做后台自动转账。
    async onWithdrawLegacy() {
        const token = this._withdrawToken;
        const owner = this._withdrawOwner;
        const current = () => {
            try {
                const cached = wx.getStorageSync('userInfo');
                return !!token && owner > 0 && token === this.data.token && token === wx.getStorageSync('token') &&
                    token === this._withdrawToken && owner === this._withdrawOwner &&
                    (!cached?.id || Number(cached.id) === owner);
            }
            catch {
                return false;
            }
        };
        const notice = (title) => { wx.showToast({ title, icon: 'none' }); };
        if (!current())
            return notice('请重新登录并核对提现资格');
        if (activeWithdrawals.has(owner))
            return;
        activeWithdrawals.add(owner);
        const key = 'withdrawal_v1:' + owner;
        const unknown = '提现结果待确认，请核对原单，勿重复发起';
        let sent = false;
        try {
            // Store the original quote and quota together. A failed local write must
            // never turn a previously submitted transfer into a fresh withdrawal.
            let saved = wx.getStorageSync(key);
            const ledger = saved ? JSON.parse(saved) : { owner, history: [] };
            const prior = ledger.pending;
            if (ledger.owner !== owner || !Array.isArray(ledger.history) ||
                (prior && (typeof prior.request_id !== 'string' || prior.request_id.length !== 32 ||
                    !Number.isSafeInteger(prior.amount_fen) || prior.amount_fen <= 0 ||
                    !Number.isSafeInteger(prior.expected_stones) || prior.expected_stones <= 0)) ||
                ((ledger.orderNo || ledger.billNo || ledger.merchant) && !prior))
                throw new Error('提现记录异常');
            const persist = () => {
                if (!current() || wx.getStorageSync(key) !== saved)
                    throw new Error('提现记录已变化');
                saved = JSON.stringify(ledger);
                wx.setStorageSync(key, saved);
                if (wx.getStorageSync(key) !== saved)
                    throw new Error('提现记录未保存');
            };
            const send = async (body, query) => {
                const path = query ? WITHDRAW_PATH + '/status?request_id=' + encodeURIComponent(body.request_id) : WITHDRAW_PATH;
                const header = this.getAuthHeaders(path, query ? {} : body);
                if (!header || !current())
                    throw new Error('账号已变化');
                wx.showLoading({ title: query ? '核对原提现...' : '发起提现中...', mask: true });
                loadingOwner = owner;
                try {
                    sent = true;
                    return await new Promise((resolve, reject) => {
                        wx.request({
                            url: API_BASE_URL + path, method: query ? 'GET' : 'POST', timeout: 30000, header,
                            ...(query ? {} : { data: body }),
                            success: resolve, fail: reject,
                        });
                    });
                }
                finally {
                    if (loadingOwner === owner) {
                        loadingOwner = 0;
                        wx.hideLoading();
                    }
                }
            };
            const processResult = async (request, response) => {
                const { statusCode } = response;
                const body = response.data;
                const data = body?.data;
                const priceChanged = statusCode === 409 && body?.code === 409 && data?.reason === 'consent_required';
                if (!prior && (priceChanged || (statusCode === 400 && body?.code === 400))) {
                    delete ledger.pending;
                    persist();
                    return notice(priceChanged ? '兑换价格已变化，请刷新后重新确认' : '提现申请未受理，请核对金额和限额');
                }
                if (data?.request_id !== request.request_id || data.amount_fen !== request.amount_fen ||
                    data.expected_stones !== request.expected_stones || typeof data.order_no !== 'string' || !data.order_no.trim() ||
                    (ledger.orderNo && data.order_no !== ledger.orderNo))
                    return notice(unknown);
                ledger.orderNo = data.order_no;
                const hasBill = typeof data.transfer_bill_no === 'string' && data.transfer_bill_no.trim().length > 0;
                if (ledger.billNo && hasBill && ledger.billNo !== data.transfer_bill_no)
                    return notice(unknown);
                if (hasBill)
                    ledger.billNo = data.transfer_bill_no;
                const accepted = statusCode === 200 && body.code === 0 && hasBill &&
                    ['SUCCESS', 'ACCEPTED', 'WAIT_USER_CONFIRM', 'PROCESSING', 'TRANSFERING'].includes(data.state);
                const failed = statusCode === 502 && body.code === 502 && hasBill &&
                    ['FAIL', 'CANCELLED'].includes(data.state);
                if (!accepted && !failed) {
                    persist();
                    wx.showModal({
                        title: '转账待核对', showCancel: false,
                        content: '请凭原提现单号 ' + data.order_no + ' 联系客服，请勿重复发起。',
                    });
                    return;
                }
                if (accepted && !ledger.history.some(item => item.request_id === request.request_id)) {
                    ledger.history.push({ ts: Date.now(), amount: request.amount_fen / 100, request_id: request.request_id });
                }
                if (failed)
                    ledger.history = ledger.history.filter(item => item.request_id !== request.request_id);
                if (failed || data.state === 'SUCCESS') {
                    delete ledger.pending;
                    delete ledger.orderNo;
                    delete ledger.billNo;
                    delete ledger.merchant;
                }
                if (data.state === 'WAIT_USER_CONFIRM') {
                    const appId = confirmationApp();
                    const { mch_id: merchant, package_info: pkg } = data;
                    if (!appId || data.app_id !== appId || typeof merchant !== 'string' || !merchant || merchant.trim() !== merchant ||
                        merchant.length > 32 || (ledger.merchant && ledger.merchant !== merchant) ||
                        typeof pkg !== 'string' || !pkg || pkg.trim() !== pkg || pkg.length > 1024) {
                        persist();
                        return notice(appId ? unknown : '请升级微信后核对原提现申请');
                    }
                    ledger.merchant = merchant;
                    persist();
                    // Never cache the bridge package. A retry asks the server for the
                    // original bill and confirms its identity before reopening WeChat.
                    const opened = await openConfirmation(merchant, appId, pkg);
                    if (!current() || wx.getStorageSync(key) !== saved)
                        return;
                    notice(opened ? '请再次查询原单核对到账结果' : '未确认收款，请核对原提现申请');
                }
                else {
                    persist();
                    notice(failed ? '转账失败，灵石已退回' : data.state === 'SUCCESS' ? '提现成功' : '提现处理中，请勿重复发起');
                }
                void this.loadStones();
                this.syncWithdrawRecordState();
            };
            if (prior) {
                // A status lookup cannot move funds. Balance and eligibility may have
                // changed since the first attempt, including after a successful debit.
                const result = await send(prior, true);
                if (!current())
                    return;
                if (result.statusCode !== 404 || result.data?.code !== 404 || ledger.orderNo) {
                    return await processResult(prior, result);
                }
            }
            const amount = this.data.selectedWithdrawAmount;
            const amountFen = amount * 100;
            const stones = amount * EXCHANGE_RATIO;
            if (prior && (prior.amount_fen !== amountFen || prior.expected_stones !== stones)) {
                return notice('请先核对原提现申请，不能更改金额或兑换比例');
            }
            const canSubmit = () => {
                if (!this.data.canWithdraw)
                    return '请先完成认证开通提现';
                if (!confirmationApp())
                    return '请升级微信后再确认收款';
                if (this.data.loading || !this.data.withdrawOptions.includes(amount) || amount !== this.data.selectedWithdrawAmount) {
                    return '提现金额已变化，请重新确认';
                }
                const balance = Number(this.data.rmbAmount);
                if (!Number.isFinite(balance) || amount > balance || !Number.isFinite(this.data.stones) || stones > this.data.stones) {
                    return '可提现金额不足';
                }
                // Existing pre-upgrade records still count until the hour has elapsed.
                const legacy = wx.getStorageSync('withdraw_history') || [];
                const since = Date.now() - 3600000;
                ledger.history = ledger.history.filter(item => item.ts >= since);
                const recent = ledger.history.concat(legacy);
                let total = amount;
                for (const item of recent) {
                    if (!Number.isFinite(item?.ts) || !Number.isFinite(item?.amount) || item.amount <= 0)
                        return '提现记录异常，请联系客服';
                    if (item.ts >= since)
                        total += item.amount;
                }
                return total > 1000 ? '1小时内累计提现不得超过1000元' : '';
            };
            const blocked = canSubmit();
            if (blocked)
                return notice(blocked);
            const confirmed = await new Promise(resolve => wx.showModal({
                title: prior ? '确认原提现申请' : '确认提现',
                content: '提现 ' + amount.toFixed(2) + ' 元，将扣除 ' + stones + ' 灵石。' + (prior ? '将沿用原请求号核对。' : ''),
                confirmText: '确认提现', success: result => resolve(result.confirm === true), fail: () => resolve(false),
            }));
            if (!confirmed || !current())
                return;
            const request = { request_id: prior?.request_id || await newWithdrawalID(), amount_fen: amountFen, expected_stones: stones };
            if (!current())
                return;
            const changed = canSubmit();
            if (changed)
                return notice(changed);
            ledger.pending = request;
            persist();
            const result = await send(request, false);
            if (current())
                await processResult(request, result);
        }
        catch {
            if (current())
                notice(sent ? unknown : '暂时无法安全保存提现申请，请稍后重试');
        }
        finally {
            activeWithdrawals.delete(owner);
        }
    },
    onWithdrawRules() {
        wx.showModal({
            title: '提现说明',
            content: '1. 仅认证设计师/机构可发起提现。\n2. 当前提现按 10 灵石折算 1 元人民币。\n3. 提现审核通过后预计 1-3 个工作日到账。',
            showCancel: false,
        });
    },
    goToCertification() {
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
    onShareAppMessage() {
        return {
            title: '提现中心',
            path: '/pages/withdrawcenter/withdrawcenter',
        };
    },
});
