"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.waitForAvatarReview = waitForAvatarReview;
exports.captureAvatarAccount = captureAvatarAccount;
const REVIEW_WAIT_MS = 12000;
const REVIEW_POLL_MS = 2000;
const WECHAT_IDENTITY_ERROR = '暂时无法核验微信身份，请稍后重试';
async function waitForAvatarReview(avatar, request, assertCurrent, checkOnly = false) {
    const deadline = Date.now() + REVIEW_WAIT_MS;
    let attemptedWechatLogin = false;
    let wechatCode = '';
    while (Date.now() < deadline) {
        assertCurrent();
        const body = { avatar };
        if (checkOnly)
            body.check_only = true;
        else if (wechatCode)
            body.wechat_code = wechatCode;
        wechatCode = '';
        const response = await request(body, Math.max(1, deadline - Date.now()));
        assertCurrent();
        const code = response.data?.code;
        if (response.statusCode === 200 && code === 0)
            return;
        if (!checkOnly && response.statusCode === 428 && code === 428) {
            const remaining = deadline - Date.now();
            if (attemptedWechatLogin || remaining <= 0)
                throw new Error(WECHAT_IDENTITY_ERROR);
            attemptedWechatLogin = true;
            wechatCode = await getAvatarWechatCode(Math.min(4000, remaining));
            assertCurrent();
            if (!wechatCode || Date.now() >= deadline)
                throw new Error(WECHAT_IDENTITY_ERROR);
            continue;
        }
        if (response.statusCode === 422 || code === 422) {
            const error = new Error('头像图片含违规信息，请更换后重试');
            error.name = 'AvatarReviewRejected';
            throw error;
        }
        if (response.statusCode !== 202 || code !== 202) {
            throw new Error(response.data?.msg || '头像保存失败，请稍后重试');
        }
        checkOnly = true;
        const remaining = deadline - Date.now();
        if (remaining <= 0)
            break;
        await new Promise(resolve => setTimeout(resolve, Math.min(REVIEW_POLL_MS, remaining)));
    }
    assertCurrent();
    const error = new Error('头像审核中，请稍后查看');
    error.name = 'AvatarReviewPending';
    throw error;
}
function getAvatarWechatCode(timeout) {
    return new Promise(resolve => {
        try {
            wx.login({
                timeout,
                success: result => resolve(String(result?.code || '').trim()),
                fail: () => resolve(''),
            });
        }
        catch {
            resolve('');
        }
    });
}
function captureAvatarAccount(readStorage) {
    const token = readStorage('token');
    const userID = Number(readStorage('userInfo')?.id || 0);
    const isCurrent = () => Boolean(token)
        && token === readStorage('token')
        && (!userID || userID === Number(readStorage('userInfo')?.id || 0));
    return {
        token,
        userID,
        isCurrent,
        assertCurrent() {
            if (!isCurrent())
                throw new Error('账号已变化，请重新选择头像');
        },
    };
}
