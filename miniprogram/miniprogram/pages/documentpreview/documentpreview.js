'use strict';
const api = require('../../utils/phase3-api');
const previewError = (error) => typeof error === 'object' && error !== null ? error : {};
const fileType = (asset) => {
    const match = String(asset && asset.title || '').toLowerCase().match(/\.(pdf|docx|pptx)$/);
    if (match)
        return match[1];
    return {
        'application/pdf': 'pdf',
        'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'docx',
        'application/vnd.openxmlformats-officedocument.presentationml.presentation': 'pptx',
    }[String(asset && asset.mime || '')] || '';
};
Page({
    data: {
        loading: true, loadingPage: false, openingOriginal: false, loginRequired: false,
        title: '文档预览', totalPages: 0, pages: [], hasMore: false, error: '', pageError: '', originalError: '',
    },
    onLoad(options) {
        wx.hideShareMenu();
        this._unloaded = false;
        this._contentID = String(options && options.id || '').trim();
        this._visible = true;
    },
    onShow() {
        const token = String(wx.getStorageSync('token') || '');
        if (!token) {
            this.clearProtected();
            this.setData({ loading: false, loginRequired: true });
            return Promise.resolve();
        }
        if (token !== this._token) {
            this._token = token;
            this.clearProtected();
        }
        this._visible = true;
        if (this.data.pages.length || this.data.loadingPage || this._loadingPreview)
            return Promise.resolve();
        return this.loadPreview();
    },
    onHide() {
        this._visible = false;
        this._epoch = (this._epoch || 0) + 1;
        this.clearProtected();
    },
    onUnload() {
        this._unloaded = true;
        this._visible = false;
        this._epoch = (this._epoch || 0) + 1;
        this.clearProtected();
    },
    current(epoch) {
        return !this._unloaded && this._visible && epoch === this._epoch && this._token === String(wx.getStorageSync('token') || '');
    },
    clearProtected() {
        this._loadingPreview = false;
        this.setData({ loading: true, loadingPage: false, openingOriginal: false, loginRequired: false, title: '文档预览', totalPages: 0, pages: [], hasMore: false, error: '', pageError: '', originalError: '' });
    },
    accessFailure(error) {
        return [401, 403, 404].includes(Number(previewError(error).statusCode || 0));
    },
    clearAfterAccessFailure(error, fallback) {
        const message = previewError(error).message || fallback;
        this._epoch = (this._epoch || 0) + 1;
        this.clearProtected();
        this.setData({ loading: false, error: message });
    },
    async loadPreview() {
        if (!this._contentID) {
            this.setData({ loading: false, error: '文档信息不完整，请返回后重试' });
            return;
        }
        if (this._loadingPreview)
            return;
        this._loadingPreview = true;
        const epoch = this._epoch = (this._epoch || 0) + 1;
        this.setData({ loading: true, error: '', pageError: '', originalError: '', pages: [], totalPages: 0, hasMore: false });
        try {
            const preview = await api.getDocumentPreview(this._contentID);
            if (!this.current(epoch))
                return;
            const totalPages = Math.max(0, Number(preview && preview.total_pages || 0));
            if (!totalPages)
                throw new Error('该文档暂时没有可预览的页面');
            this.setData({ title: String(preview.title || '文档预览'), totalPages, hasMore: true, loading: false });
            await this.loadNextPage(epoch);
        }
        catch (error) {
            if (this.current(epoch)) {
                if (this.accessFailure(error))
                    this.clearAfterAccessFailure(error, '文档已失效或无权查看');
                else
                    this.setData({ loading: false, error: previewError(error).message || '文档预览生成失败，请稍后重试' });
            }
        }
        finally {
            if (this._epoch === epoch)
                this._loadingPreview = false;
        }
    },
    async loadNextPage(existingEpoch) {
        if (this.data.loadingPage || !this.data.hasMore)
            return;
        const epoch = typeof existingEpoch === 'number' ? existingEpoch : this._epoch;
        const page = this.data.pages.length + 1;
        if (!this.current(epoch) || page > this.data.totalPages)
            return;
        this.setData({ loadingPage: true, pageError: '' });
        try {
            const localPath = await api.downloadDocumentPreviewPage(this._contentID, page);
            if (!this.current(epoch))
                return;
            const index = this.data.pages.length;
            this.setData({ ['pages[' + index + ']']: { page, local_path: localPath, error: '' }, hasMore: index + 1 < this.data.totalPages, loadingPage: false });
        }
        catch (error) {
            if (this.current(epoch)) {
                if (this.accessFailure(error))
                    this.clearAfterAccessFailure(error, '文档已失效或无权查看');
                else
                    this.setData({ loadingPage: false, pageError: previewError(error).message || '下一页加载失败，请重试' });
            }
        }
    },
    onReachBottom() { return this.loadNextPage(); },
    pageImageLoaded() { return this.ensureScrollable(); },
    ensureScrollable() {
        if (this.data.loadingPage || !this.data.hasMore || !this._visible)
            return Promise.resolve();
        return new Promise(resolve => {
            wx.createSelectorQuery().in(this).select('.preview-page').boundingClientRect(async (rect) => {
                const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
                if (rect && Number(rect.bottom || rect.height || 0) <= Number(windowInfo.windowHeight || 0) + 24)
                    await this.loadNextPage();
                resolve();
            }).exec();
        });
    },
    retry() { return this.loadPreview(); },
    retryNextPage() { return this.loadNextPage(); },
    previewPage(event) {
        const current = String(event.currentTarget.dataset.src || '');
        const urls = this.data.pages.map(item => item.local_path).filter(Boolean);
        if (current && urls.length)
            wx.previewImage({ current, urls, showmenu: false });
    },
    pageImageError(event) {
        const page = Number(event.currentTarget.dataset.page);
        const index = this.data.pages.findIndex(item => item.page === page);
        if (index >= 0)
            this.setData({ ['pages[' + index + '].error']: '该页显示失败' });
    },
    async retryPreviewPage(event) {
        const page = Number(event.currentTarget.dataset.page);
        const epoch = this._epoch;
        if (!page || this.data.loadingPage || !this.current(epoch))
            return;
        this.setData({ loadingPage: true, pageError: '' });
        try {
            const localPath = await api.downloadDocumentPreviewPage(this._contentID, page);
            if (!this.current(epoch))
                return;
            const index = this.data.pages.findIndex(item => item.page === page);
            if (index >= 0)
                this.setData({ ['pages[' + index + ']']: { page, local_path: localPath, error: '' }, loadingPage: false });
        }
        catch (error) {
            if (this.current(epoch)) {
                if (this.accessFailure(error))
                    this.clearAfterAccessFailure(error, '文档已失效或无权查看');
                else
                    this.setData({ loadingPage: false, pageError: previewError(error).message || '该页重新加载失败' });
            }
        }
    },
    onShareAppMessage() {
        const first = this.data.pages[0];
        if (!this.current(this._epoch) || first?.page !== 1 || !first.local_path || first.error)
            return {};
        return {
            title: this.data.title,
            imageUrl: first.local_path,
            path: '/pages/documentpreview/documentpreview?id=' + encodeURIComponent(this._contentID),
        };
    },
    async openOriginal() {
        if (this.data.openingOriginal || !this._contentID)
            return;
        const epoch = this._epoch;
        this.setData({ openingOriginal: true, originalError: '' });
        try {
            const content = await api.getContent(this._contentID);
            if (!this.current(epoch))
                return;
            const asset = (content.media || []).find((item) => item.kind === 'document');
            if (!asset || !asset.media_id)
                throw new Error('原文件暂不可用');
            const localPath = await api.downloadWorkbenchMedia(asset.media_id);
            if (!this.current(epoch))
                return;
            this.setData({ openingOriginal: false });
            const type = fileType(asset);
            wx.openDocument({ filePath: localPath, showMenu: true, ...(type ? { fileType: type } : {}), fail: () => {
                    if (!this._unloaded && this._token === String(wx.getStorageSync('token') || ''))
                        this.setData({ originalError: '原文件无法打开，请稍后重试' });
                } });
        }
        catch (error) {
            if (this.current(epoch)) {
                if (this.accessFailure(error))
                    this.clearAfterAccessFailure(error, '文档已失效或无权查看');
                else
                    this.setData({ openingOriginal: false, originalError: previewError(error).message || '原文件加载失败' });
            }
        }
    },
    onProfileAccessGranted() { return this.onShow(); },
    onProfileAccessBlocked() { this._epoch = (this._epoch || 0) + 1; this.clearProtected(); this.setData({ loading: false, loginRequired: true }); },
});
