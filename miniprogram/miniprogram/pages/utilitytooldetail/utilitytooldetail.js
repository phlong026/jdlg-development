"use strict";
// pages/utilitytooldetail/utilitytooldetail.ts
// API基础地址
const UTILITY_TOOL_DETAIL_API_BASE_URL = 'https://api.jiadilingguang.com';
Page({
    /**
     * 页面的初始数据
     */
    data: {
        toolId: 0,
        tool: null,
        loading: false,
    },
    _visible: false,
    _epoch: 0,
    _account: '',
    _requestTask: null,
    _download: null,
    _returnTimer: null,
    onLoad(options) {
        this._visible = true;
        this._account = String(wx.getStorageSync('token') || '');
        const id = options.id ? parseInt(options.id) : 0;
        if (id > 0) {
            this.setData({ toolId: id });
            this.loadToolDetail();
        }
        else {
            wx.showToast({ title: '参数错误', icon: 'none' });
            this._returnTimer = setTimeout(() => this.goBack(), 1500);
        }
    },
    onShow() {
        const token = String(wx.getStorageSync('token') || '');
        if (this._account !== token) {
            this.stopToolActions();
            this._account = token;
            this.setData({ tool: null });
        }
        this._visible = true;
        if (this.data.toolId && !this.data.tool && !this._requestTask)
            this.loadToolDetail();
    },
    onHide() { this.stopToolActions(); },
    onUnload() { this.stopToolActions(); },
    current(epoch) {
        return this._visible && this._epoch === epoch && this._account === String(wx.getStorageSync('token') || '');
    },
    stopToolActions() {
        if (!this._visible)
            return;
        this._visible = false;
        this._epoch++;
        if (this._returnTimer !== null)
            clearTimeout(this._returnTimer);
        this._returnTimer = null;
        this._requestTask?.abort();
        this._requestTask = null;
        // abort 可能同步回调 fail，先解绑旧任务，避免误关下一页的加载提示。
        const download = this._download;
        if (download) {
            this._download = null;
            download.task?.abort();
            wx.hideLoading();
        }
        if (this.data.tool?.category === 'video_tutorial' && this.data.tool.video_url) {
            wx.createVideoContext('utilityVideo', this).pause();
        }
    },
    async loadToolDetail() {
        const epoch = this._epoch;
        this.setData({ loading: true });
        try {
            const url = `${UTILITY_TOOL_DETAIL_API_BASE_URL}/api/v1/miniprogram/utility-tools/${this.data.toolId}`;
            const res = await new Promise((resolve, reject) => {
                this._requestTask = wx.request({
                    url,
                    method: 'GET',
                    header: { 'Content-Type': 'application/json' },
                    success: (res) => {
                        if (res.statusCode === 200 && res.data) {
                            const data = res.data;
                            if (data.code === 0)
                                resolve(data.data);
                            else
                                reject(new Error(data.msg || '加载失败'));
                        }
                        else {
                            reject(new Error('请求失败: ' + res.statusCode));
                        }
                    },
                    fail: reject,
                });
            });
            if (!this.current(epoch))
                return;
            if (res.updated_at) {
                const date = new Date(res.updated_at);
                res.updated_at = `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;
            }
            this.setData({ tool: res, loading: false });
        }
        catch (error) {
            if (!this.current(epoch))
                return;
            console.error('加载工具详情失败:', error);
            wx.showToast({ title: error.message || '加载失败', icon: 'none' });
            this.setData({ loading: false });
        }
        finally {
            if (this._epoch === epoch)
                this._requestTask = null;
        }
    },
    downloadFile() {
        const epoch = this._epoch;
        if (!this.current(epoch) || this._download)
            return;
        const fileUrl = this.data.tool?.file_url;
        if (!fileUrl) {
            wx.showToast({ title: '文件链接不存在', icon: 'none' });
            return;
        }
        const attempt = {};
        this._download = attempt;
        wx.showLoading({ title: '下载中...' });
        const finish = (filePath) => {
            if (this._download !== attempt)
                return;
            this._download = null;
            wx.hideLoading();
            if (!this.current(epoch) || this.data.tool?.file_url !== fileUrl)
                return;
            if (!filePath) {
                wx.showToast({ title: '下载失败', icon: 'none' });
                return;
            }
            wx.openDocument({
                filePath,
                fail: () => {
                    if (this.current(epoch))
                        wx.showToast({ title: '打开文件失败', icon: 'none' });
                },
            });
        };
        attempt.task = wx.downloadFile({
            url: fileUrl, timeout: 60000,
            success: res => finish(res.statusCode === 200 ? res.tempFilePath : undefined),
            fail: () => finish(),
        });
    },
    /**
     * 返回上一页
     */
    goBack() {
        wx.navigateBack({
            fail: () => {
                wx.switchTab({
                    url: '/pages/index/index',
                });
            },
        });
    },
    onShareAppMessage() {
        const title = this.data.tool?.title || '甲第灵光 · 工具详情';
        return {
            title,
            path: `/pages/utilitytooldetail/utilitytooldetail?id=${this.data.toolId || 0}`,
        };
    },
});
