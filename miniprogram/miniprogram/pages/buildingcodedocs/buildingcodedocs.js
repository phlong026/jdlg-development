"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
const parameter_1 = require("../../utils/parameter");
const deviceFingerprint_1 = require("../../utils/deviceFingerprint");
const API_BASE_URL = 'https://api.jiadilingguang.com';
const DOCS_API_PATH = '/api/v1/miniprogram/building-code-documents';
const UPLOAD_API_PATH = '/api/v1/miniprogram/building-code-documents/upload';
function formatSize(size) {
    if (!size)
        return '0KB';
    if (size >= 1024 * 1024)
        return `${(size / 1024 / 1024).toFixed(1)}MB`;
    return `${Math.max(1, Math.round(size / 1024))}KB`;
}
function statusText(status) {
    const map = {
        uploaded: '已上传',
        indexing: '知识库导入中',
        ready: '已进入全站问答',
        failed: '导入失败',
    };
    return map[status] || '处理中';
}
Page({
    data: {
        docs: [],
        loading: false,
        uploading: false,
        deviceId: '',
        initialized: false,
    },
    // 轮询定时器（不放在 data 里，避免触发 setData）
    pollTimer: null,
    visible: false,
    epoch: 0,
    readRevision: 0,
    reading: false,
    upload: null,
    selection: null,
    onLoad() {
        this.visible = true;
    },
    async onShow() {
        this.visible = true;
        const epoch = ++this.epoch;
        const token = wx.getStorageSync('token');
        if (this.upload && this.upload.token !== token)
            this.upload = null;
        if (!this.upload && this.data.uploading)
            this.setData({ uploading: false });
        if (!this.data.initialized)
            await this.initDeviceId(epoch);
        if (!this.current(epoch, token))
            return;
        this.loadDocs();
        if (this.selection?.file)
            this.acceptSelection();
    },
    onHide() { this.suspendDocs(); },
    onUnload() {
        this.suspendDocs();
        this.upload = null;
        this.selection = null;
    },
    current(epoch, token) {
        return this.visible && this.epoch === epoch && token === wx.getStorageSync('token');
    },
    suspendDocs() {
        this.visible = false;
        this.epoch++;
        this.reading = false;
        this.stopPolling();
    },
    // 启动轮询：5 秒刷新一次列表，仅当存在 indexing/uploaded 状态时
    startPolling() {
        if (!this.visible || this.pollTimer)
            return;
        const epoch = this.epoch;
        const token = wx.getStorageSync('token');
        this.pollTimer = setInterval(() => {
            if (this.current(epoch, token))
                this.loadDocs();
        }, 5000);
    },
    stopPolling() {
        if (this.pollTimer) {
            clearInterval(this.pollTimer);
            this.pollTimer = null;
        }
    },
    getAuthHeaders(apiPath, body = {}) {
        const token = wx.getStorageSync('token');
        if (!token)
            return null;
        const params = (0, parameter_1.generateRequestParams)(token, body, apiPath, this.data.deviceId);
        return {
            ...(0, parameter_1.paramsToHeaders)(params),
            'Content-Type': 'application/json',
        };
    },
    async initDeviceId(epoch) {
        let deviceId = (0, deviceFingerprint_1.getCachedDeviceFingerprint)();
        if (!deviceId) {
            try {
                deviceId = await (0, deviceFingerprint_1.generateDeviceFingerprint)();
                if (deviceId) {
                    (0, deviceFingerprint_1.cacheDeviceFingerprint)(deviceId);
                }
            }
            catch (e) {
                deviceId = '';
            }
        }
        if (this.visible && epoch === this.epoch)
            this.setData({ deviceId: deviceId || '', initialized: true });
    },
    loadDocs(changed = false) {
        if (!this.visible || (this.reading && !changed))
            return;
        const epoch = this.epoch;
        const token = wx.getStorageSync('token');
        const revision = ++this.readRevision;
        const current = () => this.current(epoch, token) && revision === this.readRevision;
        const headers = this.getAuthHeaders(DOCS_API_PATH);
        if (!headers) {
            wx.showToast({ title: '请先登录', icon: 'none' });
            return;
        }
        this.reading = true;
        this.setData({ loading: true });
        wx.request({
            url: `${API_BASE_URL}${DOCS_API_PATH}`,
            method: 'GET',
            header: headers,
            success: (res) => {
                if (!current())
                    return;
                const body = res.data || {};
                if (res.statusCode === 200 && body.code === 0) {
                    const list = ((body.data || {}).list || []).map((item) => ({
                        ...item,
                        size_text: formatSize(Number(item.file_size || 0)),
                        status_text: statusText(String(item.index_status || '')),
                    }));
                    this.setData({ docs: list });
                    // 存在未完成索引的文档则启动轮询，全部完成则停止
                    const hasPending = list.some((item) => item.index_status === 'uploaded' || item.index_status === 'indexing');
                    if (hasPending) {
                        this.startPolling();
                    }
                    else {
                        this.stopPolling();
                    }
                    return;
                }
                wx.showToast({ title: body.msg || '加载失败', icon: 'none' });
            },
            fail: () => { if (current())
                wx.showToast({ title: '加载失败', icon: 'none' }); },
            complete: () => {
                if (!current())
                    return;
                this.reading = false;
                this.setData({ loading: false });
            },
        });
    },
    onChooseFile() {
        if (!this.visible || this.upload || this.selection)
            return;
        const token = wx.getStorageSync('token');
        if (!token) {
            wx.showToast({ title: '请先登录', icon: 'none' });
            return;
        }
        const selection = { token };
        this.selection = selection;
        wx.chooseMessageFile({
            count: 1,
            type: 'file',
            extension: ['pdf', 'docx', 'txt', 'md'],
            success: (res) => {
                if (this.selection !== selection)
                    return;
                selection.file = res.tempFiles?.[0];
                if (!selection.file || selection.token !== wx.getStorageSync('token'))
                    this.selection = null;
                else if (this.visible)
                    this.acceptSelection();
            },
            fail: () => { if (this.selection === selection)
                this.selection = null; },
        });
    },
    // 原生选择器可能先触发页面隐藏，回到同一账号后再消费一次选择结果。
    acceptSelection() {
        const selection = this.selection;
        this.selection = null;
        if (selection?.file && selection.token === wx.getStorageSync('token'))
            this.uploadFile(selection.file);
    },
    uploadFile(file) {
        const token = wx.getStorageSync('token');
        if (!token || !this.visible || this.upload)
            return;
        const upload = { token };
        this.upload = upload;
        const current = () => this.visible && this.upload === upload && token === wx.getStorageSync('token');
        const params = (0, parameter_1.generateRequestParams)(token, '{}', UPLOAD_API_PATH, this.data.deviceId);
        this.setData({ uploading: true });
        wx.uploadFile({
            url: `${API_BASE_URL}${UPLOAD_API_PATH}`,
            filePath: file.path,
            name: 'file',
            formData: {
                title: file.name || '',
            },
            header: (0, parameter_1.paramsToHeaders)(params),
            success: (res) => {
                if (!current())
                    return;
                let body = {};
                try {
                    body = JSON.parse(res.data || '{}');
                }
                catch (e) {
                    body = {};
                }
                if (res.statusCode === 200 && body.code === 0) {
                    wx.showToast({ title: '上传成功', icon: 'success' });
                    this.loadDocs(true);
                    return;
                }
                wx.showToast({ title: body.msg || '上传失败', icon: 'none' });
            },
            fail: () => { if (current())
                wx.showToast({ title: '上传失败', icon: 'none' }); },
            complete: () => {
                if (current())
                    this.setData({ uploading: false });
                if (this.upload === upload)
                    this.upload = null;
            },
        });
    },
    onDeleteTap(e) {
        const id = Number(e.currentTarget.dataset.id || 0);
        if (!id)
            return;
        const epoch = this.epoch;
        const token = wx.getStorageSync('token');
        wx.showModal({
            title: '删除资料',
            content: '删除后该资料不再显示，已进入知识库的内容需要后台同步处理。',
            success: (res) => {
                if (!res.confirm || !this.current(epoch, token))
                    return;
                this.deleteDoc(id);
            },
        });
    },
    deleteDoc(id) {
        const epoch = this.epoch;
        const token = wx.getStorageSync('token');
        const apiPath = `${DOCS_API_PATH}/${id}`;
        const headers = this.getAuthHeaders(apiPath);
        if (!headers)
            return;
        wx.request({
            url: `${API_BASE_URL}${apiPath}`,
            method: 'DELETE',
            header: headers,
            success: (res) => {
                if (!this.current(epoch, token))
                    return;
                const body = res.data || {};
                if (res.statusCode === 200 && body.code === 0) {
                    wx.showToast({ title: '已删除', icon: 'none' });
                    this.loadDocs(true);
                    return;
                }
                wx.showToast({ title: body.msg || '删除失败', icon: 'none' });
            },
            fail: () => { if (this.current(epoch, token))
                wx.showToast({ title: '删除失败', icon: 'none' }); },
        });
    },
});
