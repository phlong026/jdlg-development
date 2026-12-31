"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.confirmWechatLoginAgreement = confirmWechatLoginAgreement;
function confirmWechatLoginAgreement(buttonColor) {
    return new Promise((resolve, reject) => {
        wx.showModal({
            title: '登录协议确认',
            content: '请阅读《用户协议》和《隐私政策》。点击“同意登录”即表示同意两项协议，并继续微信登录。',
            confirmText: '同意登录',
            cancelText: '暂不同意',
            ...(buttonColor ? { confirmColor: buttonColor, cancelColor: buttonColor } : {}),
            success: result => resolve(result.confirm === true),
            fail: () => reject(new Error('协议确认未能打开，请重试')),
        });
    });
}
