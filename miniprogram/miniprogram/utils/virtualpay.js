"use strict";
// 虚拟支付（小程序虚拟支付 / wx.requestVirtualPayment）统一调用工具。
//
// 设计取舍：
// - 与现有 wechatpay JSAPI 调用风格保持一致（generateRequestParams + paramsToHeaders）。
// - 暴露一个 requestVirtualPay 函数，覆盖三种业务：充值（recharge）、认证费（certification）。
// - 调用前必须做平台能力检测：wx.canIUse('requestVirtualPayment') 与微信版本（iOS ≥ 8.0.68）。
// - signData/paySig/signature 必须原样透传给 wx.requestVirtualPayment，前端不能 JSON.parse 后重组。
Object.defineProperty(exports, "__esModule", { value: true });
exports.requestVirtualPay = requestVirtualPay;
exports.ensureVirtualPaySupported = ensureVirtualPaySupported;
exports.certificationReview = certificationReview;
exports.certificationReviewNotice = certificationReviewNotice;
exports.certificationAmount = certificationAmount;
exports.certificationPaymentMessage = certificationPaymentMessage;
exports.certificationPayment = certificationPayment;
const parameter_1 = require("./parameter");
const deviceFingerprint_1 = require("./deviceFingerprint");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const PREPARE_PATH = '/api/v1/miniprogram/virtualpay/prepare';
const CONFIRM_PATH = '/api/v1/miniprogram/virtualpay/confirm';
const IOS_MIN_WECHAT_VERSION = '8.0.68';
/**
 * 发起虚拟支付。串联：能力检测 → wx.login 取 code → /prepare 拿签名 → wx.requestVirtualPayment → /confirm 主动确认。
 *
 * 任何一步失败都返回 { success:false, errMsg } 而不抛异常，便于业务层用 toast 直接展示。
 */
async function requestVirtualPay(opts) {
    const cert = opts.planType === 'certification';
    const guard = ensureVirtualPaySupported();
    if (!guard.ok) {
        return { success: false, errMsg: guard.msg };
    }
    const token = String(wx.getStorageSync('token') || '').trim();
    if (!token) {
        return { success: false, errMsg: '请先登录' };
    }
    const accountChanged = () => cert && (token !== opts.expectedToken || token !== wx.getStorageSync('token'));
    const changed = { success: false, errMsg: '登录账号已变化，请重新进入认证页' };
    if (accountChanged())
        return changed;
    if (cert && (!Number.isSafeInteger(opts.amountFen) || !opts.amountFen || opts.amountFen < 0 ||
        !Number.isSafeInteger(opts.applicationId) || !opts.applicationId || opts.applicationId < 0 ||
        !['cert_designer', 'cert_enterprise'].includes(opts.productId || '') || !opts.orderNo)) {
        return { success: false, errMsg: '认证订单信息不完整，请重新获取' };
    }
    // wx.login 每次支付前都重新取 code，避免 session_key 过期
    let code = '';
    try {
        const loginRes = await new Promise((resolve, reject) => {
            wx.login({ success: resolve, fail: reject });
        });
        code = loginRes.code || '';
    }
    catch (err) {
        return { success: false, errMsg: '获取登录态失败' };
    }
    if (!code) {
        return { success: false, errMsg: '获取登录态失败' };
    }
    if (accountChanged())
        return changed;
    const platform = detectPlatform();
    const prepareBody = {
        code,
        plan_type: opts.planType,
        amount_fen: opts.amountFen || 0,
        product_id: opts.productId || '',
        application_id: opts.applicationId || 0,
        ...(cert ? { order_no: opts.orderNo } : {}),
        ...(opts.planType === 'report' ? { report_id: opts.reportId || '' } : {}),
        platform,
        attach: opts.attach || '',
    };
    const prepareRes = await postSigned(PREPARE_PATH, prepareBody, token, cert);
    if (accountChanged())
        return changed;
    if (cert && prepareRes.data?.state === 'REVIEW') {
        if (prepareRes.data.reason === 'consent_required') {
            return { success: false, state: 'CONSENT_REQUIRED', errMsg: '请刷新或升级小程序后重新确认费用' };
        }
        return certificationReview();
    }
    if (!prepareRes.ok) {
        return { success: false, errMsg: prepareRes.errMsg };
    }
    const prepData = prepareRes.data;
    if (!prepData || !prepData.signData || !prepData.paySig || !prepData.signature) {
        return { success: false, errMsg: '准备支付失败' };
    }
    if (cert && !matchesCertificationQuote(prepData, opts, platform)) {
        return { success: false, errMsg: '认证金额或商品不一致，请刷新后重新确认' };
    }
    // 拉起虚拟支付。signData / paySig / signature 必须原样传，不要 JSON.parse 再 stringify。
    try {
        await new Promise((resolve, reject) => {
            // @ts-ignore wx 类型可能未声明 requestVirtualPayment
            wx.requestVirtualPayment({
                mode: prepData.mode,
                signData: prepData.signData,
                paySig: prepData.paySig,
                signature: prepData.signature,
                success: () => resolve(),
                fail: (err) => reject(err),
            });
        });
    }
    catch (err) {
        if (cert) {
            const code = Number(err?.errCode);
            if (code === -15002)
                return certificationReview();
            // A lost callback, unknown signing result (-5) or system error is not proof of nonpayment.
            if (!Number.isInteger(code) || code === -5 || code === -15003)
                return certificationPending(prepData.order_no);
        }
        const msg = (err && (err.errMsg || err.msg)) || '支付未完成';
        return { success: false, orderNo: prepData.order_no, errMsg: msg };
    }
    if (accountChanged())
        return changed;
    // 调用 confirm 主动核对（兜底：即使推送/补偿任务都掉链，这里也能让用户立即拿到发货结果）
    const confirmRes = await postSigned(CONFIRM_PATH, { order_no: prepData.order_no, platform }, token, cert);
    if (accountChanged())
        return changed;
    if (cert) {
        const state = confirmRes.data?.state;
        if (state === 'REVIEW')
            return certificationReview();
        if (!confirmRes.ok || state !== 'PAID') {
            return certificationPending(prepData.order_no);
        }
    }
    if (!confirmRes.ok) {
        // confirm 失败不算彻底失败：补偿任务会兜底；只是用户感知会稍慢
        return { success: true, orderNo: prepData.order_no, state: 'PENDING', errMsg: confirmRes.errMsg };
    }
    return { success: true, orderNo: prepData.order_no, state: confirmRes.data?.state || '' };
}
/**
 * 平台能力 + 微信版本检测。返回 ok=false 时附 msg 给业务层做兜底提示。
 */
function ensureVirtualPaySupported() {
    // @ts-ignore canIUse 字符串
    if (!wx.canIUse('requestVirtualPayment')) {
        return { ok: false, msg: '当前微信版本不支持虚拟支付，请升级到最新版本' };
    }
    const platform = detectPlatform();
    if (platform === 'ios') {
        const sysVersion = getWechatVersion();
        if (sysVersion && compareVersion(sysVersion, IOS_MIN_WECHAT_VERSION) < 0) {
            return { ok: false, msg: `iOS 端需将微信升级至 ${IOS_MIN_WECHAT_VERSION} 及以上版本` };
        }
    }
    return { ok: true };
}
function detectPlatform() {
    try {
        // @ts-ignore wx.getDeviceInfo 是新版本 API
        if (typeof wx.getDeviceInfo === 'function') {
            // @ts-ignore
            const info = wx.getDeviceInfo();
            const p = String(info?.platform || '').toLowerCase();
            if (p)
                return p;
        }
    }
    catch { }
    // 兼容老版本：getSystemInfoSync.platform 也提供同名字段
    try {
        const sys = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
        return String(sys.platform || '').toLowerCase();
    }
    catch { }
    return '';
}
function getWechatVersion() {
    try {
        const sys = (wx.getWindowInfo ? Object.assign({}, wx.getDeviceInfo && wx.getDeviceInfo(), wx.getWindowInfo(), wx.getAppBaseInfo && wx.getAppBaseInfo()) : wx.getSystemInfoSync());
        return String(sys.version || '');
    }
    catch {
        return '';
    }
}
/** 比较版本号（语义版本三段比较）。a < b 返回 -1, a > b 返回 1, 相等返回 0。 */
function compareVersion(a, b) {
    const pa = a.split('.');
    const pb = b.split('.');
    const len = Math.max(pa.length, pb.length);
    for (let i = 0; i < len; i++) {
        const na = parseInt(pa[i] || '0', 10);
        const nb = parseInt(pb[i] || '0', 10);
        if (na > nb)
            return 1;
        if (na < nb)
            return -1;
    }
    return 0;
}
async function postSigned(apiPath, body, token, certification = false) {
    try {
        const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, deviceID);
        const headers = (0, parameter_1.paramsToHeaders)(params);
        headers['Content-Type'] = 'application/json';
        const res = await new Promise((resolve, reject) => {
            wx.request({
                url: `${API_BASE_URL}${apiPath}`,
                method: 'POST',
                ...(certification ? { timeout: 30000 } : {}),
                data: body,
                header: headers,
                success: (r) => resolve(r),
                fail: reject,
            });
        });
        if (res.statusCode !== 200 || !res.data) {
            return { ok: false, data: res.data?.data, errMsg: (res.data && res.data.msg) || `HTTP ${res.statusCode}` };
        }
        if (res.data.code !== 0) {
            return { ok: false, data: res.data.data, errMsg: res.data.msg || '请求失败' };
        }
        return { ok: true, data: res.data.data };
    }
    catch (err) {
        return { ok: false, errMsg: (err && err.errMsg) || '网络错误' };
    }
}
// Inspect a copy only. The bridge must receive the original signed string.
function matchesCertificationQuote(data, opts, platform) {
    if (data.mode !== 'short_series_goods' || data.order_no !== opts.orderNo || typeof data.signData !== 'string')
        return false;
    try {
        const signed = JSON.parse(data.signData);
        return signed.outTradeNo === opts.orderNo && signed.productId === opts.productId &&
            signed.buyQuantity === 1 && signed.currencyType === 'CNY' && signed.goodsPrice === opts.amountFen &&
            (signed.activitySellingPrice === undefined || signed.activitySellingPrice === opts.amountFen) &&
            (signed.env === 0 || (platform !== 'ios' && signed.env === 1));
    }
    catch {
        return false;
    }
}
function certificationPending(orderNo) {
    return { success: false, state: 'PENDING', orderNo, errMsg: '支付结果待确认，请勿重复支付' };
}
function certificationReview() {
    return { success: false, state: 'REVIEW', errMsg: '支付待人工核对，请联系客服，勿重复支付' };
}
function certificationReviewNotice(data) {
    if (data.status === 'refund_resolved')
        return '退款复核已结案，原资格仍冻结。如需认证，可提交新申请。';
    if (data.status === 'refund_review' || data.has_refund_review === true) {
        const type = data.refund_cert_type === 'enterprise' ? '企业' : data.refund_cert_type === 'designer' ? '个人' : '';
        const id = data.refund_application_id ? ' #' + data.refund_application_id : '';
        const unaffected = data.can_withdraw === true ? '其他有效资格不受影响。' : '';
        return type + '认证工单' + id + '已退款，对应资格已冻结，正在人工复核。' + unaffected + '请联系客服，勿重复支付。';
    }
    if (data.status === 'verification_required')
        return '历史认证资料待核验，请联系客服。';
    return '';
}
function certificationAmount(amountFen) {
    return Number.isSafeInteger(amountFen) && amountFen > 0 ? (amountFen / 100).toFixed(2) : '';
}
function certificationPaymentMessage(result) {
    if (result.success && result.state === 'PAID') {
        wx.showToast({ title: '支付成功，请等待审核', icon: 'success' });
    }
    else {
        wx.showToast({ title: result.errMsg || '支付未完成', icon: 'none' });
    }
}
// Every resume starts with the original order or application, never a new
// application or a locally selected product. Only the server may replace a
// closed order after confirming its terminal state.
async function certificationPayment(token, selected, submitted) {
    const accountChanged = () => !token || token !== wx.getStorageSync('token');
    const changed = { success: false, errMsg: '登录账号已变化，请重新进入认证页' };
    const invalid = { success: false, errMsg: '认证订单信息已变化，请刷新核对' };
    if (accountChanged())
        return changed;
    let data = submitted;
    if (!data) {
        const { applicationId, orderId, orderNo } = selected;
        if (!applicationId && !orderId && !orderNo)
            return invalid;
        let code = '';
        try {
            code = await new Promise((resolve, reject) => wx.login({
                success: res => resolve(res.code), fail: reject,
            }));
        }
        catch {
            return { success: false, errMsg: '获取登录态失败' };
        }
        if (accountChanged())
            return changed;
        if (!code)
            return { success: false, errMsg: '获取登录态失败' };
        const response = await postSigned('/api/v1/miniprogram/certification/continue-pay', {
            code, virtual_only: true,
            ...(orderId ? { order_id: orderId } : {}),
            ...(orderNo ? { order_no: orderNo } : {}),
            ...(applicationId ? { application_id: applicationId } : {}),
        }, token, true);
        if (accountChanged())
            return changed;
        data = response.data;
        if (data?.state === 'REVIEW')
            return certificationReview();
        if (!response.ok)
            return { success: false, errMsg: response.errMsg || '继续支付失败' };
    }
    if (data?.state === 'REVIEW' || data?.pay_channel === 'wechatpay')
        return certificationReview();
    if (!data || !Number.isSafeInteger(data.application_id) || data.application_id <= 0 ||
        (selected.applicationId && data.application_id !== selected.applicationId))
        return invalid;
    const replaced = data.replaced_order_no != null || data.replaced_order_id != null;
    if (replaced && (submitted || !data.replaced_order_no || !data.replaced_order_id || !data.order_id ||
        data.order_id === data.replaced_order_id || data.order_no === data.replaced_order_no))
        return invalid;
    if ((selected.orderNo && selected.orderNo !== (replaced ? data.replaced_order_no : data.order_no)) ||
        (selected.orderId && selected.orderId !== (replaced ? data.replaced_order_id : data.order_id)))
        return invalid;
    const amount = certificationAmount(data.amount_fen);
    if (!amount || !data.order_no || data.pay_channel !== 'virtualpay' ||
        !['designer', 'enterprise'].includes(data.cert_type) || data.product_id !== 'cert_' + data.cert_type ||
        (selected.certType && data.cert_type !== selected.certType) ||
        (selected.amountFen && data.amount_fen !== selected.amountFen))
        return invalid;
    if (!submitted && !replaced && data.state === 'PAID' && data.need_payment === false) {
        return { success: true, state: 'PAID', orderNo: data.order_no };
    }
    if (data.state || data.need_payment !== true)
        return certificationPending(data.order_no);
    const confirmed = await new Promise(resolve => wx.showModal({
        title: '确认认证费',
        content: (data.cert_type === 'enterprise' ? '企业认证费 ' : '个人认证费 ') + amount + ' 元，确认支付吗？',
        confirmText: '确认支付',
        success: res => resolve(!!res.confirm),
        fail: () => resolve(false),
    }));
    if (accountChanged())
        return changed;
    if (!confirmed)
        return { success: false, errMsg: '已取消支付' };
    return requestVirtualPay({
        planType: 'certification', productId: data.product_id, applicationId: data.application_id,
        amountFen: data.amount_fen, orderNo: data.order_no, expectedToken: token,
    });
}
