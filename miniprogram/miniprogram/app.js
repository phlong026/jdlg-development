"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// Unified fail-open tracking; feature flag and independent consent default off.
require('./utils/profile-request-guard').install();
require('./utils/profile-access').install();
require('./utils/tracking/index').install();
// app.ts
const promptReview_1 = require("./utils/promptReview");
const homeAssets_1 = require("./utils/homeAssets");
const pendingInvite = require('./utils/pending-invite');
const TABBAR_IMAGE_PATHS = [
    homeAssets_1.HOME_ASSETS.defaultTabbar,
    homeAssets_1.HOME_ASSETS.homeTabbar,
    homeAssets_1.HOME_ASSETS.templateTabbar,
    homeAssets_1.HOME_ASSETS.designerTabbar,
    homeAssets_1.HOME_ASSETS.myTabbar,
];
// getImageInfo 即使异步返回，发起调用也占用逻辑线程。逐次让出时间片，
// 不等网络回调，避免某张图迟迟不返回时阻塞其余预热。
function preheatTabBar(index = 0) {
    if (index >= TABBAR_IMAGE_PATHS.length)
        return;
    let started = false;
    const load = () => {
        if (started)
            return;
        started = true;
        try {
            wx.getImageInfo({
                src: TABBAR_IMAGE_PATHS[index],
                fail: () => console.warn('底栏图片预热未完成', index),
            });
        }
        catch (_) {
            console.warn('底栏图片预热调用失败', index);
        }
        preheatTabBar(index + 1);
    };
    if (typeof wx.nextTick === 'function') {
        try {
            wx.nextTick(load);
            return;
        }
        catch (_) {
            console.warn('底栏图片调度暂不可用', index);
        }
    }
    load();
}
// 服务端邀请码固定 6 位字母数字。options.scene 是微信启动场景值（1007/1047 等），不是邀请码，
// 小程序码携带的参数在 options.query.scene 里。格式不符一律忽略，避免把无关数字绑成邀请人。
const INVITE_CODE_PATTERN = /^[A-Za-z0-9]{6}$/;
function captureInviteCode(options) {
    if (options?.path === 'pages/contentreader/contentreader')
        return;
    const query = options?.query || {};
    let code = String(query.invite_code || query.scene || '');
    try {
        code = decodeURIComponent(code);
    }
    catch (e) { /* 保留原值，交给格式校验 */ }
    if (INVITE_CODE_PATTERN.test(code)) {
        pendingInvite.remember(code.toUpperCase());
    }
}
let interceptModalHost = null;
App({
    globalData: {
        blockUnsafeText: promptReview_1.blockUnsafeText,
    },
    registerInterceptModal(host) {
        interceptModalHost = host;
    },
    unregisterInterceptModal(host) {
        if (interceptModalHost === host) {
            interceptModalHost = null;
        }
    },
    showInterceptModal(payload) {
        const host = interceptModalHost;
        if (host && typeof host.show === 'function') {
            host.show(payload);
            return true;
        }
        return false;
    },
    // 热启动（小程序在后台时点分享卡片）不会触发 onLaunch
    onShow(options) {
        captureInviteCode(options);
    },
    onLaunch(options) {
        try {
            void require('./utils/agent-preview-files').sweep();
        }
        catch (_) {
            console.warn('资料预览清理暂不可用');
        }
        // 诊断历史和用户会话互不依赖。保留异常原值，写入失败不阻断业务。
        try {
            const logs = wx.getStorageSync('logs') || [];
            if (Array.isArray(logs)) {
                logs.unshift(Date.now());
                wx.setStorageSync('logs', logs);
            }
            else {
                console.warn('启动记录格式异常');
            }
        }
        catch (_) {
            console.warn('启动记录暂不可用');
        }
        captureInviteCode(options);
        preheatTabBar();
        // 本地审核无需初始化，保留空调用兼容旧缓存
        void (0, promptReview_1.initPromptReview)();
    },
});
