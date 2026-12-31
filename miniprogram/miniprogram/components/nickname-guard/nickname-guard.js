"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
// components/nickname-guard/nickname-guard.ts
// 昵称完善提示：软模式可稍后填写（每日频控）；required 模式（登录即完善）必须填写完成才关闭。
// required 模式要求昵称和已保存头像，软模式保留头像选填。
// 用法：页面 wxml 放置 <nickname-guard id="nicknameGuard" bind:completed="onNicknameCompleted" />，
// 调用方通过 this.selectComponent('#nicknameGuard').show({ nickname, avatar, required }) 唤起。
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const promptReview_1 = require("../../utils/promptReview");
const avatar_review_1 = require("../../utils/avatar-review");
const profile_validation_1 = require("./profile-validation");
const API_BASE_URL = 'https://api.jiadilingguang.com';
// 与「我的」页共用同一个标记：同一自然日内两处合计最多提醒一次；保存成功后组件会清除它。
const NICKNAME_PROMPT_DAY_KEY = 'nickname_prompt_day:';
Component({
    properties: {
        agentTheme: { type: Boolean, value: false },
        // 登录入口复用当前场景，仅将资料表单放入原来的底部卡片。
        embedded: { type: Boolean, value: false },
        noteMode: { type: Boolean, value: false },
        usageText: { type: String, value: '' },
        confirmText: { type: String, value: '' },
    },
    data: {
        visible: false,
        required: false,
        missingAvatar: false,
        missingNickname: false,
        nickname: '',
        avatarUrl: '',
        avatarTemp: '',
        pendingAvatarUrl: '',
        uploading: false,
        saving: false,
        promptUserID: 0,
        promptToken: '',
    },
    methods: {
        show(options = {}) {
            this.setData({
                visible: true,
                required: !!options.required || !!this.data.noteMode,
                missingAvatar: !(0, profile_validation_1.hasSavedAvatar)(options.avatar),
                missingNickname: !(0, profile_validation_1.hasProfileNickname)(options.nickname),
                promptUserID: Number(options.userID || wx.getStorageSync('userInfo')?.id || 0),
                promptToken: wx.getStorageSync('token') || '',
                nickname: String(options.nickname || ''),
                avatarUrl: String(options.avatar || ''),
                avatarTemp: '',
                pendingAvatarUrl: '',
                uploading: false,
                saving: false,
            });
        },
        // 已登录用户的昵称补检：昵称为空时弹窗。软模式每个自然日最多提醒一次；
        // required 模式（登录即完善）不受每日频控约束，直到填写完成才放行。
        // 请求失败一律放行，且不占用当天的提醒次数，避免网络问题挡住用户。
        async checkAndShow(options = {}) {
            if (this.data.visible) {
                return false;
            }
            const apiPath = '/api/v1/miniprogram/profile';
            const headers = this.buildAuthHeaders(apiPath);
            if (!headers) {
                return false;
            }
            const tokenAtStart = wx.getStorageSync('token');
            try {
                const res = await new Promise((resolve, reject) => {
                    wx.request({ url: `${API_BASE_URL}${apiPath}`, method: 'GET', header: headers, timeout: 15000, success: resolve, fail: reject });
                });
                const body = res.data || {};
                if (tokenAtStart !== wx.getStorageSync('token') || res.statusCode !== 200 || body.code !== 0) {
                    return false;
                }
                return this.showIfMissing(body.data || {}, !!options.required);
            }
            catch (error) {
                console.error('昵称补检失败，放行:', error);
                return false;
            }
        },
        showIfMissing(profile, required = false) {
            const nickname = String(profile?.nickname || '').trim();
            const complete = (0, profile_validation_1.hasCompleteProfile)(profile);
            if (this.data.visible || (required ? complete : (0, profile_validation_1.hasProfileNickname)(nickname)))
                return false;
            const userID = Number(profile?.id || wx.getStorageSync('userInfo')?.id || 0);
            const now = new Date();
            const day = `${now.getFullYear()}-${now.getMonth() + 1}-${now.getDate()}`;
            if (!required && userID && wx.getStorageSync(NICKNAME_PROMPT_DAY_KEY + userID) === day)
                return false;
            this.show({ userID, nickname, avatar: String(profile?.avatar || ''), required });
            return true;
        },
        onSkip() {
            if (this.data.saving || this.data.required)
                return;
            const now = new Date();
            const day = `${now.getFullYear()}-${now.getMonth() + 1}-${now.getDate()}`;
            // Only an explicit postponement limits reminders, never merely showing one.
            if (this.data.promptUserID)
                wx.setStorageSync(NICKNAME_PROMPT_DAY_KEY + this.data.promptUserID, day);
            this.setData({ visible: false });
            this.triggerEvent('skipped');
        },
        stopPropagation() { },
        onNoteClose() {
            if (!this.data.noteMode || !this.data.visible || this.data.saving)
                return;
            this.setData({ visible: false, nickname: '', avatarTemp: '', pendingAvatarUrl: '' });
            this.triggerEvent('close');
        },
        // 微信官方头像填写能力：e.detail.avatarUrl 为微信头像临时文件
        onChooseAvatar(e) {
            if (this.data.uploading || this.data.saving) {
                return;
            }
            const tempFilePath = e?.detail?.avatarUrl;
            if (!tempFilePath) {
                return;
            }
            this.setData({ avatarTemp: tempFilePath, pendingAvatarUrl: '' });
            // 首次完善资料时，只预览选择；离开表单不会改变账号，下一张卡仍会要求补齐。
            if (!this.data.required)
                void this.uploadAvatar(tempFilePath);
        },
        assertCurrentAccount(token, userID) {
            const currentID = Number(wx.getStorageSync('userInfo')?.id || 0);
            if (!token || token !== wx.getStorageSync('token') || (this.data.promptToken && this.data.promptToken !== token) || (userID && currentID && userID !== currentID)) {
                throw new Error('账号已变化，请重新确认资料');
            }
        },
        async readSavedProfile(token, userID) {
            this.assertCurrentAccount(token, userID);
            const path = '/api/v1/miniprogram/profile';
            const headers = this.buildAuthHeaders(path);
            if (!headers)
                throw new Error('请重新登录');
            const res = await new Promise((resolve, reject) => {
                wx.request({ url: `${API_BASE_URL}${path}`, method: 'GET', header: headers, timeout: 15000, success: resolve, fail: reject, __profileAccessResponseHandled: true });
            });
            this.assertCurrentAccount(token, userID);
            if (res.statusCode === 401 || res.data?.code === 401)
                this.triggerEvent('authrequired');
            if (res.statusCode !== 200 || res.data?.code !== 0)
                throw new Error(res.data?.msg || '资料保存结果未确认，请重试');
            const profile = res.data.data || {};
            const id = Number(profile.id);
            if (!Number.isSafeInteger(id) || id <= 0 || (userID && userID !== id))
                throw new Error('账号资料不匹配');
            return profile;
        },
        async uploadAvatar(tempFilePath) {
            const token = wx.getStorageSync('token');
            const userID = Number(this.data.promptUserID || wx.getStorageSync('userInfo')?.id || 0);
            this.setData({ uploading: true });
            try {
                this.assertCurrentAccount(token, userID);
                const fileUrl = await this.uploadAvatarImage(tempFilePath);
                this.assertCurrentAccount(token, userID);
                if (!(0, profile_validation_1.hasSavedAvatar)(fileUrl))
                    throw new Error('头像上传结果无效，请重新选择');
                await this.saveAvatar(fileUrl);
                this.assertCurrentAccount(token, userID);
                const profile = await this.readSavedProfile(token, userID);
                if (String(profile.avatar || '').trim() !== fileUrl)
                    throw new Error('头像保存结果未确认，请重试');
                wx.setStorageSync('userInfo', { ...(wx.getStorageSync('userInfo') || {}), avatar: fileUrl });
                this.setData({ avatarUrl: fileUrl, avatarTemp: '' });
            }
            catch (error) {
                console.error('头像上传失败:', error);
                wx.showToast({ title: error.message || '头像上传失败，请重试', icon: 'none' });
            }
            finally {
                if (token === wx.getStorageSync('token'))
                    this.setData({ uploading: false, avatarTemp: '' });
            }
        },
        uploadAvatarImage(tempFilePath) {
            const token = wx.getStorageSync('token');
            if (!token) {
                return Promise.reject(new Error('请先登录'));
            }
            const apiPath = '/api/v1/miniprogram/ai/upload-reference-image';
            const deviceID = (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '';
            const params = (0, parameter_1.generateRequestParams)(token, '{}', apiPath, deviceID);
            const headers = (0, parameter_1.paramsToHeaders)(params);
            return new Promise((resolve, reject) => {
                wx.uploadFile({
                    url: `${API_BASE_URL}${apiPath}`,
                    filePath: tempFilePath,
                    name: 'file',
                    header: headers,
                    timeout: 15000,
                    success: (res) => {
                        if (res.statusCode !== 200) {
                            if (res.statusCode === 401 && token === wx.getStorageSync('token'))
                                this.triggerEvent('authrequired');
                            reject(new Error(`上传失败: ${res.statusCode}`));
                            return;
                        }
                        try {
                            const data = JSON.parse(res.data);
                            if (data.code === 0 && data.data?.url) {
                                resolve(String(data.data.url));
                                return;
                            }
                            reject(new Error(data.msg || '头像上传失败'));
                        }
                        catch (error) {
                            reject(new Error('头像上传响应解析失败'));
                        }
                    },
                    fail: (err) => reject(err),
                });
            });
        },
        saveAvatar(avatarUrl, checkOnly = false) {
            const token = wx.getStorageSync('token');
            const userID = Number(this.data.promptUserID || wx.getStorageSync('userInfo')?.id || 0);
            const apiPath = '/api/v1/miniprogram/profile/avatar';
            const assertCurrent = () => this.assertCurrentAccount(token, userID);
            return (0, avatar_review_1.waitForAvatarReview)(avatarUrl, (body, timeout) => {
                const headers = this.buildAuthHeaders(apiPath, body);
                if (!headers)
                    throw new Error('请重新登录');
                return new Promise((resolve, reject) => {
                    wx.request({
                        url: `${API_BASE_URL}${apiPath}`,
                        method: 'PUT',
                        header: headers,
                        data: body,
                        timeout,
                        __profileAccessResponseMode: 'soft-full-profile',
                        success: (res) => {
                            try {
                                assertCurrent();
                            }
                            catch (error) {
                                reject(error);
                                return;
                            }
                            if (res?.statusCode === 401 || res?.data?.code === 401)
                                this.triggerEvent('authrequired');
                            resolve(res);
                        },
                        fail: reject,
                    });
                });
            }, assertCurrent, checkOnly);
        },
        onNicknameInput(e) {
            this.setData({ nickname: e.detail.value });
        },
        async onConfirm(e) {
            if (this.data.saving || (this.data.noteMode && !this.data.visible)) {
                return;
            }
            // 只补头像时不重复写入已保存的昵称。昵称输入框存在时始终以微信校验后的表单值为准。
            const saveNickname = !this.data.noteMode || this.data.missingNickname;
            const nickname = String((saveNickname ? e.detail.value.nickname : this.data.nickname) || '').trim();
            if (!nickname) {
                wx.showToast({ title: '请填写昵称', icon: 'none' });
                return;
            }
            if (Array.from(nickname).length > 32) {
                wx.showToast({ title: '昵称最多 32 个字', icon: 'none' });
                return;
            }
            if (this.data.uploading) {
                wx.showToast({ title: '头像上传中，请稍候', icon: 'none' });
                return;
            }
            const pendingAvatar = this.data.required ? this.data.avatarTemp : '';
            const hadSavedAvatar = (0, profile_validation_1.hasSavedAvatar)(this.data.avatarUrl);
            const previouslySubmitted = this.data.pendingAvatarUrl;
            if (this.data.required && !pendingAvatar && !hadSavedAvatar) {
                wx.showToast({ title: '请选择并保存头像后继续', icon: 'none' });
                return;
            }
            if (saveNickname && (0, promptReview_1.blockUnsafeText)(nickname)) {
                return;
            }
            const tokenAtStart = wx.getStorageSync('token');
            const userID = Number(this.data.promptUserID || wx.getStorageSync('userInfo')?.id || 0);
            let confirmedAvatar = this.data.avatarUrl;
            this.setData({ saving: true });
            try {
                this.assertCurrentAccount(tokenAtStart, userID);
                if (pendingAvatar) {
                    confirmedAvatar = previouslySubmitted || await this.uploadAvatarImage(pendingAvatar);
                    this.assertCurrentAccount(tokenAtStart, userID);
                    if (!(0, profile_validation_1.hasSavedAvatar)(confirmedAvatar))
                        throw new Error('头像上传结果无效，请重新选择');
                    // 原先缺少的字段最后保存。任一步失败时，账号仍需完成资料登记。
                    if (hadSavedAvatar)
                        await this.saveAvatar(confirmedAvatar, !!previouslySubmitted);
                    this.assertCurrentAccount(tokenAtStart, userID);
                }
                if (saveNickname) {
                    const apiPath = '/api/v1/miniprogram/profile/nickname';
                    const body = { nickname };
                    const headers = this.buildAuthHeaders(apiPath, body);
                    if (!headers) {
                        throw new Error('生成请求头失败');
                    }
                    const res = await new Promise((resolve, reject) => {
                        wx.request({
                            url: `${API_BASE_URL}${apiPath}`,
                            method: 'PUT',
                            header: headers,
                            data: body,
                            timeout: 15000,
                            success: resolve,
                            fail: reject,
                        });
                    });
                    this.assertCurrentAccount(tokenAtStart, userID);
                    if (res.statusCode !== 200 || res.data?.code !== 0) {
                        if (res.statusCode === 401 || res.data?.code === 401)
                            this.triggerEvent('authrequired');
                        throw new Error(res.data?.msg || '保存失败');
                    }
                }
                if (pendingAvatar && !hadSavedAvatar)
                    await this.saveAvatar(confirmedAvatar, !!previouslySubmitted);
                const profile = await this.readSavedProfile(tokenAtStart, userID);
                if (String(profile.nickname || '').trim() !== nickname)
                    throw new Error('昵称保存结果未确认，请重试');
                if (this.data.required && (!(0, profile_validation_1.hasCompleteProfile)(profile) || String(profile.avatar).trim() !== confirmedAvatar)) {
                    throw new Error('头像保存结果未确认，请重新选择头像');
                }
                const cachedUserInfo = wx.getStorageSync('userInfo') || {};
                wx.setStorageSync('userInfo', { ...cachedUserInfo, id: Number(profile.id), nickname, avatar: String(profile.avatar || '') });
                wx.removeStorageSync(NICKNAME_PROMPT_DAY_KEY + profile.id);
                this.setData({ visible: false, saving: false, avatarUrl: String(profile.avatar || ''), avatarTemp: '', pendingAvatarUrl: '' });
                this.triggerEvent('completed', { nickname, avatar: profile.avatar, token: tokenAtStart, profile });
            }
            catch (error) {
                if (tokenAtStart === wx.getStorageSync('token')) {
                    wx.showToast({ title: error.message || '保存失败', icon: 'none' });
                    this.setData({
                        saving: false,
                        avatarTemp: error.name === 'AvatarReviewRejected' ? '' : this.data.avatarTemp,
                        pendingAvatarUrl: error.name === 'AvatarReviewPending' ? confirmedAvatar : '',
                    });
                }
            }
        },
        // 软模式可稍后继续；required 模式必须完成昵称和头像后才能关闭。
        onMaskTap() {
            wx.showToast({ title: this.data.required ? '请完善昵称和头像后继续' : '可选择稍后完善，继续浏览', icon: 'none' });
        },
        buildAuthHeaders(apiPath, body = {}) {
            const token = wx.getStorageSync('token');
            if (!token) {
                return null;
            }
            const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, (0, deviceFingerprint_1.getCachedDeviceFingerprint)() || '');
            return {
                ...(0, parameter_1.paramsToHeaders)(params),
                'Content-Type': 'application/json',
            };
        },
    },
});
