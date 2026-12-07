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
        loading: true, loadingPage: false, originalAction: '', customerAction: '', savingPage: 0, loginRequired: false, accessDenied: false,
        title: '文档预览', ownerID: '', status: '', revision: 0, version: 0, totalPages: 0, pages: [], hasMore: false, error: '', pageError: '', originalError: '',
    },
    onLoad(options) {
        wx.hideShareMenu();
        this._unloaded = false;
        this._contentID = String(options && options.id || '').trim();
        this._visible = true;
    },
    onShow() {
        wx.hideShareMenu();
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
        this.setData({ loading: true, loadingPage: false, originalAction: '', customerAction: '', savingPage: 0, loginRequired: false, accessDenied: false, title: '文档预览', ownerID: '', status: '', revision: 0, version: 0, totalPages: 0, pages: [], hasMore: false, error: '', pageError: '', originalError: '' });
    },
    accessFailure(error) {
        return [401, 403, 404].includes(Number(previewError(error).statusCode || 0));
    },
    clearAfterAccessFailure(error, fallback) {
        const message = previewError(error).message || fallback;
        this._epoch = (this._epoch || 0) + 1;
        this.clearProtected();
        this.setData({ loading: false, accessDenied: true, error: message });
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
        this.setData({ loading: true, accessDenied: false, ownerID: '', status: '', revision: 0, version: 0, originalAction: '', error: '', pageError: '', originalError: '', pages: [], totalPages: 0, hasMore: false });
        try {
            const [metadata, details] = await Promise.allSettled([
                api.getDocumentPreview(this._contentID), api.getContent(this._contentID),
            ]);
            if (!this.current(epoch))
                return;
            if (metadata.status === 'rejected' && this.accessFailure(metadata.reason))
                throw metadata.reason;
            if (details.status === 'rejected' && this.accessFailure(details.reason))
                throw details.reason;
            if (details.status === 'fulfilled') {
                const content = details.value;
                if (!content || content.content_id !== this._contentID || content.type !== 'document' || content.body_format !== 'document_v1') {
                    throw Object.assign(new Error('文档已失效，请返回后重试'), { statusCode: 404 });
                }
                if (!content.read_only) {
                    this.setData({ ownerID: String(content.owner_id || ''), status: String(content.status || 'draft'),
                        revision: Number(content.revision || 0), version: Number(content.version || 0) });
                }
            }
            // 转换失败时，有文档访问权限的用户仍可查看原文件。
            if (metadata.status === 'rejected')
                throw metadata.reason;
            const preview = metadata.value;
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
    async shareDocumentWithCustomer() {
        const epoch = this._epoch;
        if (!this.current(epoch) || !this.data.ownerID || this.data.accessDenied || this.data.customerAction || this.data.originalAction || this.data.status === 'revoked')
            return;
        this.setData({ customerAction: 'share', originalError: '' });
        const sharing = require('../../utils/document-customer-share');
        if (this.data.status !== 'published') {
            const confirmed = await sharing.confirmDocumentCustomerShare(wx);
            if (!confirmed || !this.current(epoch)) {
                if (this.current(epoch))
                    this.setData({ customerAction: '' });
                return;
            }
        }
        try {
            const expected = { content_id: this._contentID, owner_id: this.data.ownerID, type: 'document', body_format: 'document_v1',
                status: this.data.status, revision: this.data.revision, version: this.data.version };
            const published = await sharing.ensureDocumentPublished(api, expected, () => this.current(epoch));
            if (!published || !this.current(epoch))
                return;
            this.setData({ status: published.status, revision: Number(published.revision), version: Number(published.version), customerAction: '' });
            wx.navigateTo({ url: sharing.documentReaderURL(published) });
        }
        catch (error) {
            if (this.current(epoch))
                this.setData({ customerAction: '', originalError: previewError(error).message || '文档分享准备失败，请重试' });
        }
    },
    async revokeCustomerAccess() {
        const epoch = this._epoch;
        if (!this.current(epoch) || this.data.customerAction || this.data.originalAction || this.data.status === 'revoked' || this.data.version < 1)
            return;
        this.setData({ customerAction: 'revoke-prompt' });
        const reason = await require('../../utils/document-customer-share').requestDocumentRevokeReason(wx);
        if (this.current(epoch))
            this.setData({ customerAction: '' });
        if (reason && this.current(epoch))
            void this.revokeDocument(reason, epoch);
    },
    async revokeDocument(reason, epoch) {
        if (this.data.customerAction || !this.current(epoch))
            return;
        this.setData({ customerAction: 'revoke', originalError: '' });
        try {
            const revoked = await api.revokeContent(this._contentID, this.data.revision, reason, api.mutationKey('revoke-document-share'));
            if (!this.current(epoch))
                return;
            this.setData({ status: revoked.status, revision: Number(revoked.revision), customerAction: '' });
            wx.showToast({ title: '已撤回客户访问', icon: 'success' });
        }
        catch (error) {
            if (this.current(epoch))
                this.setData({ customerAction: '', originalError: previewError(error).message || '撤回失败，请重试' });
        }
    },
    async openOriginal() {
        if (this.data.originalAction || this.data.customerAction || this.data.accessDenied || !this._contentID)
            return;
        const epoch = this._epoch;
        this.setData({ originalAction: 'open', originalError: '' });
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
            this.setData({ originalAction: '' });
            const type = fileType(asset);
            wx.openDocument({ filePath: localPath, showMenu: false, ...(type ? { fileType: type } : {}), fail: () => {
                    if (!this._unloaded && this._token === String(wx.getStorageSync('token') || ''))
                        this.setData({ originalError: '原文件无法打开，请稍后重试' });
                } });
        }
        catch (error) {
            if (this.current(epoch)) {
                if (this.accessFailure(error))
                    this.clearAfterAccessFailure(error, '文档已失效或无权查看');
                else
                    this.setData({ originalAction: '', originalError: previewError(error).message || '原文件加载失败' });
            }
        }
    },
    async savePageForMoments(event) {
        const page = Number(event.currentTarget.dataset.page);
        const epoch = this._epoch;
        if (!this.current(epoch) || this.data.originalAction || this.data.customerAction || this.data.savingPage
            || !this.data.pages.some(item => item.page === page && item.local_path && !item.error))
            return;
        this.setData({ savingPage: page });
        try {
            const confirmed = await new Promise((resolve, reject) => wx.showModal({
                title: '保存第 ' + page + ' 页图片',
                content: '图片会存入手机相册。请在微信朋友圈手动选择这张图片发布。',
                confirmText: '保存', success: result => resolve(result.confirm), fail: reject,
            }));
            if (!confirmed || !this.current(epoch))
                return;
            // 把私有页面带出小程序前按当前授权重新取图；权限失效会立刻清空受保护内容。
            const filePath = await api.downloadDocumentPreviewPage(this._contentID, page);
            if (!this.current(epoch))
                return;
            await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath, success: () => resolve(), fail: reject }));
            if (this.current(epoch))
                wx.showToast({ title: '已保存到相册', icon: 'success' });
        }
        catch (error) {
            if (!this.current(epoch) || previewError(error).errMsg?.includes('cancel'))
                return;
            if (this.accessFailure(error))
                this.clearAfterAccessFailure(error, '文档已失效或无权查看');
            else
                wx.showToast({ title: previewError(error).message || '保存失败，请检查相册权限', icon: 'none' });
        }
        finally {
            if (this.current(epoch))
                this.setData({ savingPage: 0 });
        }
    },
    onProfileAccessGranted() { return this.onShow(); },
    onProfileAccessBlocked() { this._epoch = (this._epoch || 0) + 1; this.clearProtected(); this.setData({ loading: false, loginRequired: true }); },
});
