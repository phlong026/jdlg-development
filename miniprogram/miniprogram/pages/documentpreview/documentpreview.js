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
        this._resume = null;
        this._scrollTop = 0;
        this._contentID = String(options && options.id || '').trim();
        this._visible = true;
    },
    onShow() {
        wx.hideShareMenu();
        const token = String(wx.getStorageSync('token') || '');
        if (!token) {
            this._resume = null;
            this._token = token;
            this._epoch = (this._epoch || 0) + 1;
            this.clearProtected();
            this.setData({ loading: false, loginRequired: true });
            return Promise.resolve();
        }
        if (token !== this._token) {
            this._token = token;
            this._resume = null;
            this.clearProtected();
        }
        this._visible = true;
        if (this.data.pages.length || this.data.loadingPage || this._loadingPreview)
            return Promise.resolve();
        return this.loadPreview();
    },
    onPageScroll(event) {
        if (this._visible && this.data.pages.length)
            this._scrollTop = Math.max(0, event.scrollTop);
    },
    onHide() {
        // Keep only temp paths in this page instance. Never mount them without
        // a fresh authorization for the same owner and the exact saved revision.
        if (this.current(this._epoch) && this.data.revision > 0 && this.data.pages.length) {
            this._resume = { id: this._contentID, revision: this.data.revision, version: this.data.version,
                owner: this.data.ownerID, pages: this.data.pages.slice(), scrollTop: this._scrollTop };
        }
        this._visible = false;
        this._epoch = (this._epoch || 0) + 1;
        this.clearProtected();
    },
    onUnload() {
        this._unloaded = true;
        this._resume = null;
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
        return [401, 403, 404, 410, 428].includes(Number(previewError(error).statusCode || 0));
    },
    clearAfterAccessFailure(error, fallback) {
        this._resume = null;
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
            const saved = this._resume;
            this._resume = null;
            const id = this._contentID;
            let first = null;
            if (!saved && api.getDocumentFirstPage) {
                const handoff = require('../../utils/document-preview-prefetch').take?.(id);
                first = await (handoff || api.getDocumentFirstPage(id));
                // A prefetch can expire or lose its session while navigation is in
                // flight. Preserve the original load path with one fresh authorized
                // attempt instead of showing an empty preview.
                if (!first && handoff)
                    first = await api.getDocumentFirstPage(id);
            }
            if (!this.current(epoch))
                return;
            const preview = first?.metadata || await api.getDocumentPreview(id);
            if (!this.current(epoch))
                return;
            const modern = preview?.content_id === id && typeof preview.read_only === 'boolean';
            if (preview?.content_id && preview.content_id !== id)
                throw Object.assign(new Error('文档已失效'), { statusCode: 404 });
            // Old services do not return the workbench controls with a preview.
            const content = modern ? preview : await api.getContent(id).catch((error) => {
                // An authorized legacy preview can be read without authoring controls.
                if (this.accessFailure(error))
                    throw error;
                return { content_id: id, type: 'document', body_format: 'document_v1', read_only: true };
            });
            if (!this.current(epoch))
                return;
            if (!content || content.content_id !== id || !modern && (content.type !== 'document' || content.body_format !== 'document_v1')) {
                throw Object.assign(new Error('文档已失效，请返回后重试'), { statusCode: 404 });
            }
            const totalPages = Number(preview?.total_pages || 0);
            if (!Number.isSafeInteger(totalPages) || totalPages < 1)
                throw new Error('该文档暂时没有可预览的页面');
            const controls = content.read_only ? {} : { ownerID: String(content.owner_id || ''), status: String(content.status || 'draft'),
                revision: Number(content.revision || 0), version: Number(content.version || 0) };
            const canResume = saved && saved.id === id && saved.owner === controls.ownerID &&
                saved.revision === controls.revision && saved.version === controls.version;
            const pages = canResume ? saved.pages.slice(0, totalPages) : [];
            this._scrollTop = canResume ? saved.scrollTop : 0;
            const state = { ...controls, title: String(preview.title || '文档预览'), totalPages, loading: false };
            if (pages.length) {
                this.setData({ ...state, pages, hasMore: pages.length < totalPages }, () => {
                    if (this.current(epoch) && saved.scrollTop)
                        wx.pageScrollTo?.({ scrollTop: saved.scrollTop, duration: 0 });
                });
            }
            else if (first?.localPath) {
                this.setData({ ...state, hasMore: totalPages > 1, pages: [{ page: 1, local_path: first.localPath, error: '',
                            width: Number(preview.width || 0), height: Number(preview.height || 0) }] });
            }
            else {
                this.setData({ ...state, hasMore: true });
                await this.loadNextPage(epoch);
            }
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
    pageImageLoaded(event) {
        if (event && this.current(this._epoch)) {
            const index = Number(event.currentTarget.dataset.page) - 1;
            const page = this.data.pages[index];
            if (page && !page.width && page.local_path === event.currentTarget.dataset.src) {
                this.setData({ ['pages[' + index + '].width']: event.detail.width, ['pages[' + index + '].height']: event.detail.height });
            }
        }
        return this.ensureScrollable();
    },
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
        if (this.current(this._epoch) && index >= 0 && this.data.pages[index].local_path === event.currentTarget.dataset.src) {
            this.setData({ ['pages[' + index + '].error']: '该页显示失败' });
        }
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
                this.setData({ ['pages[' + index + ']']: { ...this.data.pages[index], local_path: localPath, error: '' }, loadingPage: false });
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
        const attempt = this._originalAttempt = (this._originalAttempt || 0) + 1;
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
                    if (this.current(epoch) && this._originalAttempt === attempt)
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
    onProfileAccessBlocked() { this._resume = null; this._epoch = (this._epoch || 0) + 1; this.clearProtected(); this.setData({ loading: false, loginRequired: true }); },
});
