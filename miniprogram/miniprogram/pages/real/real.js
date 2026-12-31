"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// pages/real/real.ts
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const virtualpay_1 = require("../../utils/virtualpay");
const API_BASE_URL = 'https://api.jiadilingguang.com';
// 个人认证身份选项
const DESIGNER_IDENTITY_OPTIONS = ['设计师', '施工队', '其他'];
// 企业认证身份选项
const ENTERPRISE_IDENTITY_OPTIONS = ['企业主', '企业经办人', '其他'];
Page({
    _sessionToken: '',
    _statusVersion: 0,
    data: {
        tab: 'designer',
        // 个人
        realName: '',
        idCardNo: '',
        identityTypeIndex: 0,
        identityOptions: DESIGNER_IDENTITY_OPTIONS,
        // 企业
        companyName: '',
        creditCode: '',
        legalPerson: '',
        enterpriseIdentityIndex: 0,
        enterpriseIdentityOptions: ENTERPRISE_IDENTITY_OPTIONS,
        // 其他证件（选填）
        extraDocsRemark: '',
        // 状态
        status: '',
        applicationId: 0,
        pendingOrderId: 0,
        pendingOrderNo: '',
        pendingOrderStatus: '',
        pendingAmountFen: 0,
        pendingAmountText: '',
        stage: '',
        stageSystem: '',
        stageAdmin: '',
        canContinuePay: false,
        canReverify: false,
        canWithdraw: false,
        loading: false,
        statusReady: false,
        paymentBlocked: false,
        reviewNotice: '',
        feeHint: '提交核验后将显示本次认证费，确认后再支付。完成支付后进入管理员审核。',
    },
    onLoad(options) {
        const tab = (options && options.tab === 'enterprise') ? 'enterprise' : 'designer';
        const identityType = options && options.identityType ? String(options.identityType) : '';
        const identityTypeIndex = tab === 'designer' ? Math.max(DESIGNER_IDENTITY_OPTIONS.indexOf(identityType), 0) : 0;
        this.setData({
            tab,
            identityOptions: tab === 'designer' ? DESIGNER_IDENTITY_OPTIONS : ENTERPRISE_IDENTITY_OPTIONS,
            identityTypeIndex,
        });
        this.loadStatus();
    },
    onShow() {
        if (!this.data.loading || this._sessionToken !== wx.getStorageSync('token'))
            this.loadStatus();
    },
    onContactService() {
        wx.navigateTo({
            url: '/pages/customerservice/customerservice?source=certification&kind=support',
            fail: () => wx.showToast({ title: '站内客服打开失败', icon: 'none' }),
        });
    },
    switchTab(e) {
        if (this.data.loading || this.data.status === 'pending_payment' || this.data.paymentBlocked)
            return;
        const t = e.currentTarget.dataset.tab;
        this.setData({
            tab: t,
            identityOptions: t === 'designer' ? DESIGNER_IDENTITY_OPTIONS : ENTERPRISE_IDENTITY_OPTIONS,
        });
    },
    onRealNameInput(e) {
        this.setData({ realName: (e.detail && e.detail.value) || '' });
    },
    onIdCardNoInput(e) {
        this.setData({ idCardNo: (e.detail && e.detail.value) || '' });
    },
    onIdentityPickerChange(e) {
        this.setData({ identityTypeIndex: Number(e.detail.value) || 0 });
    },
    onCompanyNameInput(e) {
        this.setData({ companyName: (e.detail && e.detail.value) || '' });
    },
    onCreditCodeInput(e) {
        this.setData({ creditCode: (e.detail && e.detail.value) || '' });
    },
    onLegalPersonInput(e) {
        this.setData({ legalPerson: (e.detail && e.detail.value) || '' });
    },
    onEnterpriseIdentityPickerChange(e) {
        this.setData({ enterpriseIdentityIndex: Number(e.detail.value) || 0 });
    },
    onExtraDocsInput(e) {
        this.setData({ extraDocsRemark: (e.detail && e.detail.value) || '' });
    },
    loadStatus() {
        const token = String(wx.getStorageSync('token') || '');
        const version = ++this._statusVersion;
        if (this._sessionToken !== token) {
            this._sessionToken = token;
            this.setData({
                realName: '', idCardNo: '', companyName: '', creditCode: '', legalPerson: '', extraDocsRemark: '',
                status: '', applicationId: 0, pendingOrderId: 0, pendingOrderNo: '', pendingAmountText: '',
                pendingAmountFen: 0, pendingOrderStatus: '', canContinuePay: false, canReverify: false, paymentBlocked: false, reviewNotice: '',
                loading: false, canWithdraw: false, statusReady: false, stage: '', stageAdmin: '', stageSystem: '',
            });
        }
        if (!token)
            return;
        const apiPath = '/api/v1/miniprogram/certification/status';
        const params = (0, parameter_1.generateRequestParams)(token, {}, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
        const current = () => version === this._statusVersion && this.isCurrent(token);
        const unavailable = () => {
            if (current())
                this.setData({ statusReady: false, canContinuePay: false, canReverify: false });
        };
        wx.request({
            url: API_BASE_URL + apiPath, method: 'GET', header: (0, parameter_1.paramsToHeaders)(params), timeout: 30000,
            fail: unavailable,
            success: (res) => {
                if (!current())
                    return;
                const body = res.data;
                if (res.statusCode !== 200 || body?.code !== 0 || !body.data)
                    return unavailable();
                const d = body.data;
                const verificationRequired = d.status === 'verification_required';
                const pending = d.status === 'pending_payment';
                const refundHeld = d.status === 'refund_review' || (d.has_refund_review === true &&
                    !(pending && d.application_id > 0 && d.refund_application_id > 0 && d.application_id !== d.refund_application_id));
                const status = d.pending_order_status || '';
                const review = d.status === 'payment_review' || status === 'payment_review' ||
                    (pending && (status === 'success' || d.pending_pay_channel === 'wechatpay'));
                const unsettled = pending && status === 'delivering';
                const resumable = !status || status === 'pending' || status === 'failed';
                const validType = d.cert_type === 'designer' || d.cert_type === 'enterprise';
                const pendingAmountFen = Number(d.pending_amount_fen || 0);
                this.setData({
                    ...(pending && validType ? {
                        tab: d.cert_type, identityOptions: d.cert_type === 'designer' ? DESIGNER_IDENTITY_OPTIONS : ENTERPRISE_IDENTITY_OPTIONS,
                    } : {}),
                    statusReady: true, status: d.status || '', applicationId: Number(d.application_id || 0),
                    canReverify: verificationRequired && !refundHeld && !d.refund_review && !d.refund_resolved &&
                        Number.isSafeInteger(d.application_id) && d.application_id > 0,
                    pendingOrderId: Number(d.pending_order_id || 0), pendingOrderNo: d.pending_order_no || '',
                    pendingOrderStatus: status, pendingAmountFen, pendingAmountText: (0, virtualpay_1.certificationAmount)(pendingAmountFen),
                    stage: d.status === 'refund_resolved' ? '退款已结案' : d.status === 'refund_review' ? '退款待复核' :
                        verificationRequired ? d.stage || '历史认证资料待核验，请联系客服' :
                            review ? (0, virtualpay_1.certificationReview)().errMsg : unsettled ? '支付结果待确认' : d.stage || '',
                    stageSystem: d.stage_system === d.stage ? '' : d.stage_system || '', stageAdmin: d.stage_admin || '',
                    reviewNotice: verificationRequired ? '' : (0, virtualpay_1.certificationReviewNotice)(d),
                    paymentBlocked: refundHeld || verificationRequired || review || unsettled || d.status === 'pending_review',
                    canContinuePay: pending && !refundHeld && !review && resumable && validType && d.can_continue_pay === true,
                    canWithdraw: d.can_withdraw === true,
                });
            },
        });
    },
    isCurrent(token) {
        if (this._sessionToken !== token)
            return false;
        if (token === wx.getStorageSync('token'))
            return true;
        this.loadStatus();
        return false;
    },
    async reverify() {
        const token = this._sessionToken;
        const { canReverify, loading, statusReady, status, applicationId } = this.data;
        if (!token || !this.isCurrent(token) || loading || !statusReady || !canReverify ||
            status !== 'verification_required' || !Number.isSafeInteger(applicationId) || applicationId <= 0)
            return;
        const version = ++this._statusVersion;
        const current = () => this.isCurrent(token) && version === this._statusVersion &&
            this.data.applicationId === applicationId && this.data.canReverify;
        this.setData({ loading: true });
        const confirmed = await new Promise(resolve => wx.showModal({
            title: '重新核验认证资料',
            content: '是否同意使用原认证申请 #' + applicationId + ' 留存的身份材料重新进行实名核验？本次无需支付认证费，不会变更申请主体。',
            confirmText: '同意核验', cancelText: '暂不核验',
            success: res => resolve(res.confirm === true), fail: () => resolve(false),
        }));
        if (!current() || !confirmed) {
            if (this._sessionToken === token)
                this.setData({ loading: false });
            return;
        }
        // The server owns the original material. No client-edited fields may be sent.
        const apiPath = '/api/v1/miniprogram/certification/reverify';
        const body = { application_id: applicationId, consent: true };
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
        const finish = (message) => {
            if (!current())
                return;
            this.setData({ loading: false, canReverify: false, statusReady: false });
            wx.showToast({ title: message, icon: 'none' });
            this.loadStatus();
        };
        wx.request({
            url: API_BASE_URL + apiPath, method: 'POST', data: body, timeout: 30000,
            header: { ...(0, parameter_1.paramsToHeaders)(params), 'Content-Type': 'application/json' },
            success: res => {
                const reply = res.data;
                if (res.statusCode === 200 && reply?.code === 0)
                    return finish('核验已完成，请查看最新状态');
                if (res.statusCode === 503)
                    return finish('核验服务暂不可用，请稍后重试');
                if (res.statusCode === 400)
                    return finish('原资料核验未通过，请联系客服核对');
                finish('核验结果待确认，请刷新或联系客服核对');
            },
            fail: () => finish('核验结果待确认，请刷新核对'),
        });
    },
    finishPayment(token, result) {
        if (!this.isCurrent(token))
            return;
        this.setData({ loading: false });
        (0, virtualpay_1.certificationPaymentMessage)(result);
        if (result.state === 'REVIEW' || result.state === 'PENDING' || result.state === 'CONSENT_REQUIRED') {
            this.setData({
                canContinuePay: false, paymentBlocked: true,
                pendingOrderStatus: result.state === 'REVIEW' ? 'payment_review' : this.data.pendingOrderStatus,
                stage: result.errMsg || '支付结果待确认，请勿重复支付',
            });
            return;
        }
        this.setData({ canContinuePay: false, statusReady: false });
        this.loadStatus();
    },
    async continuePay() {
        const token = this._sessionToken;
        if (!token || token !== wx.getStorageSync('token'))
            return this.loadStatus();
        const d = this.data;
        if (d.loading || !d.statusReady || d.paymentBlocked || !d.canContinuePay || d.status !== 'pending_payment')
            return;
        ++this._statusVersion;
        this.setData({ loading: true });
        const result = await (0, virtualpay_1.certificationPayment)(token, {
            applicationId: d.applicationId, certType: d.tab, amountFen: d.pendingAmountFen,
            orderId: d.pendingOrderId, orderNo: d.pendingOrderNo,
        });
        this.finishPayment(token, result);
    },
    submit() {
        if (this.data.loading || this.data.paymentBlocked)
            return;
        const token = String(wx.getStorageSync('token') || '');
        if (!token) {
            wx.showToast({ title: '请先登录', icon: 'none' });
            return;
        }
        if (this._sessionToken !== token || !this.data.statusReady) {
            this.loadStatus();
            return;
        }
        if (this.data.status === 'pending_payment') {
            if (this.data.canContinuePay)
                void this.continuePay();
            else
                this.loadStatus();
            return;
        }
        const { tab, realName, idCardNo, identityTypeIndex, identityOptions, companyName, creditCode, legalPerson, enterpriseIdentityIndex, enterpriseIdentityOptions, extraDocsRemark } = this.data;
        if (!realName.trim() || !idCardNo.trim()) {
            wx.showToast({ title: '请填写姓名和身份证号', icon: 'none' });
            return;
        }
        if (tab === 'enterprise' && (!companyName.trim() || !creditCode.trim() || !legalPerson.trim())) {
            wx.showToast({ title: '请填写企业名称、统一社会信用代码、法人姓名', icon: 'none' });
            return;
        }
        const identityType = tab === 'designer' ? identityOptions[identityTypeIndex] : enterpriseIdentityOptions[enterpriseIdentityIndex];
        ++this._statusVersion;
        this.setData({ loading: true });
        const current = () => this.isCurrent(token);
        const failed = (errMsg) => this.finishPayment(token, { success: false, errMsg });
        wx.login({
            fail: () => failed('获取登录态失败'),
            success: login => {
                if (!current())
                    return;
                if (!login.code)
                    return failed('获取登录态失败');
                const body = {
                    code: login.code, virtual_only: true, type: tab, real_name: realName.trim(),
                    id_card_no: idCardNo.trim(), identity_type: identityType, extra_docs_remark: extraDocsRemark.trim(),
                    ...(tab === 'enterprise' ? {
                        company_name: companyName.trim(), credit_code: creditCode.trim(), legal_person: legalPerson.trim(),
                    } : {}),
                };
                const apiPath = '/api/v1/miniprogram/certification/apply';
                const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
                wx.request({
                    url: API_BASE_URL + apiPath, method: 'POST', timeout: 30000, data: body,
                    header: { ...(0, parameter_1.paramsToHeaders)(params), 'Content-Type': 'application/json' },
                    fail: () => failed('提交结果待确认，请刷新核对'),
                    success: async (res) => {
                        if (!current())
                            return;
                        const reply = res.data;
                        const data = reply?.data;
                        if (data?.state === 'REVIEW')
                            return this.finishPayment(token, (0, virtualpay_1.certificationReview)());
                        if (res.statusCode !== 200 || reply?.code !== 0 || !data)
                            return failed(reply?.msg || '提交失败');
                        if (data.application_id) {
                            this.setData({
                                status: 'pending_payment', applicationId: data.application_id,
                                pendingOrderId: Number(data.order_id || 0), pendingOrderNo: data.order_no || '',
                                pendingAmountFen: data.amount_fen, pendingAmountText: (0, virtualpay_1.certificationAmount)(data.amount_fen),
                                stage: '待确认认证费', stageAdmin: '', stageSystem: '系统核验已通过',
                            });
                        }
                        const result = await (0, virtualpay_1.certificationPayment)(token, { certType: tab }, data);
                        this.finishPayment(token, result);
                    },
                });
            },
        });
    },
    onShareAppMessage() {
        return {
            title: '甲第灵光 · 身份认证',
            path: '/pages/Identityauthen/Identityauthen',
        };
    },
});
