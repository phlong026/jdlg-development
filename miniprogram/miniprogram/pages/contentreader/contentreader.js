'use strict';
const tracking = require('../../utils/tracking/index');
const trackingApi = require('../../utils/tracking/api');
const workbenchApi = require('../../utils/phase3-api');
const { createVideoTracker } = require('../../utils/tracking/video');
const { buildContentPresentation } = require('../../utils/content-presentation');
const { resolveProtectedMediaURL: resolveReaderMediaURL } = require('../../utils/protected-media');
const noteActions = require('../../utils/note-reader-actions');
const noteInteractions = require('../../utils/note-interactions');
const ROUTE = 'pages/contentreader/contentreader';
// 留出时间让跟踪层生成分享归因令牌。
const FRIEND_SHARE_IMAGE_WAIT_MS = 800;
const SHARE_COVER_DOWNLOAD_TIMEOUT_MS = 5000;
const VIDEO_SHARE_COVER_DOWNLOAD_TIMEOUT_MS = 17000;
const SHARE_COVER_LOCAL_START_MS = 250;
const INVALID_ENTRY_ERRORS = new Set(['扫码入口无效', '扫码内容不可访问', '内容入口不完整', '合集入口不完整', '合集作品已改变']);
const SUPPORTED_BODY_FORMATS = new Set(['', 'plain', 'plain_text', 'rich_text', 'article_v2', 'document_v1']);
function readerActionKey(options = {}) {
    const id = String(options.content_id || ''), version = Number(options.content_version);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
        return '';
    return JSON.stringify([id, version, options.collection_id, options.collection_version, options.item_position, options.untracked_share]);
}
function readerFriendPath(options) {
    return '/' + ROUTE + '?content_id=' + encodeURIComponent(options.content_id || '') + '&content_version=' + encodeURIComponent(options.content_version || '');
}
function readerErrorFields(error) { return error !== null && (typeof error === 'object' || typeof error === 'function') ? error : {}; }
function readerErrorMessage(error, fallback) { const message = readerErrorFields(error).message; return typeof message === 'string' && message.length > 0 ? message : fallback; }
function clearsVerifiedContent(error) { const details = readerErrorFields(error), status = Number(details.statusCode); return [401, 403, 404, 410].includes(status) || [401, 403, 404, 410].includes(Number(details.code)) || details.code === 'MEDIA_IDENTITY_CHANGED' || INVALID_ENTRY_ERRORS.has(String(details.message || '')); }
function refreshErrorMessage(error) { const details = readerErrorFields(error); if (details.code === 'CONTENT_INVALID' && typeof details.message === 'string')
    return details.message; if (details.code === 'MEDIA_DOWNLOAD_FAILED')
    return '素材刷新失败，请检查网络后重试。'; if (details.networkError)
    return '内容刷新失败，网络不可用，请检查连接后重试。'; if (Number(details.statusCode) >= 500)
    return '内容刷新失败，服务暂不可用，请稍后重试。'; return '内容刷新失败，请稍后重试。'; }
function eventTracks(event) { const value = event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.tracking; return value !== false && value !== 'false'; }
function invalidContent(message) { const error = new Error(message); error.code = 'CONTENT_INVALID'; return error; }
function assertUsableContent(content, view) {
    if (!content || typeof content !== 'object' || Array.isArray(content) || !String(content.title || '').trim())
        throw invalidContent('内容数据不完整，请重试。');
    if (!SUPPORTED_BODY_FORMATS.has(String(content.body_format || '')))
        throw invalidContent('该内容格式暂不支持，请重试。');
    if (String(content.body_format || '') === 'document_v1')
        return;
    if (!view || !['article', 'gallery', 'video'].includes(view.kind))
        throw invalidContent('该内容格式暂不支持，请重试。');
    if (view.kind === 'article' && (!Array.isArray(view.blocks) || !view.blocks.length))
        throw invalidContent('内容数据不完整，请重试。');
    if (view.kind !== 'article' && (!Array.isArray(view.media) || !view.media.length))
        throw invalidContent('内容素材不完整，请重试。');
}
function consentState() {
    if (tracking.consentChoice)
        return tracking.consentChoice();
    try {
        const choice = wx.getStorageSync('share_tracking_consent_choice_v1');
        return { resolved: !!(choice && choice.explicit === true), accepted: !!(choice && choice.explicit === true && choice.accepted === true) };
    }
    catch (_) {
        return { resolved: false, accepted: false };
    }
}
function readerMonotonicNow() {
    const performance = typeof wx.getPerformance === 'function' ? wx.getPerformance() : null;
    if (!performance || typeof performance !== 'object')
        return null;
    const now = performance.now;
    if (typeof now !== 'function')
        return null;
    const value = now.call(performance);
    return typeof value === 'number' && Number.isFinite(value) ? value : null;
}
function presentationOptions(window, galleryIndex, descriptionExpanded) { const safeBottom = window && window.safeArea && window.screenHeight ? Math.max(0, window.screenHeight - window.safeArea.bottom) : 0; return { prefix: 'reader', galleryIndex, descriptionExpanded, fullWidthGallery: true, fullWidthVideo: true, immersiveVideo: true, videoChromeHeight: (Number(window && window.statusBarHeight) || 20) + 44 + 76 + safeBottom }; }
function nativeShareTitle(value, fallback) { return String(value || fallback || '自有内容').replace(/\s+/g, ' ').trim().slice(0, 80); }
function noteShareSources(content, media, documentPages) {
    if (documentPages) {
        const page = documentPages[0];
        return page?.page === 1 && page.local_path && !page.error ? [page.local_path] : [];
    }
    const firstImage = media.find(asset => asset.kind === 'image' && asset.url);
    return [content.cover?.url || '', firstImage?.url || ''].filter(Boolean);
}
function noteShareImageKey(options, content, media, documentPages) {
    return JSON.stringify([options.content_id, options.content_version, options.collection_id, options.collection_version, options.item_position, content.title, noteShareSources(content, media, documentPages)]);
}
function downloadNoteShareCover(id, version, timeline, video = false) {
    if (!trackingApi.ORIGIN || !trackingApi.ROOT || typeof wx.downloadFile !== 'function' || !/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
        return Promise.resolve('');
    const format = timeline ? 'timeline-cover' : 'chat-cover';
    const url = trackingApi.ORIGIN + trackingApi.ROOT + '/contents/' + id + '/versions/' + version + '/share-cover?format=' + format;
    return new Promise(resolve => wx.downloadFile({
        url, timeout: video ? VIDEO_SHARE_COVER_DOWNLOAD_TIMEOUT_MS : SHARE_COVER_DOWNLOAD_TIMEOUT_MS,
        success: result => resolve(result.statusCode === 200 ? result.tempFilePath || '' : ''),
        fail: () => resolve(''),
    })).catch(() => '');
}
function prepareNoteShareCover(server, render) {
    if (typeof wx.createOffscreenCanvas !== 'function')
        return server.then(image => image || render());
    return new Promise(resolve => {
        let local;
        const fit = () => local ?? (local = Promise.resolve().then(render));
        // Give the cached derivative a head start, then allow the local render to win.
        const timer = setTimeout(() => {
            void fit().then(image => { if (image)
                resolve(image); }, () => { });
        }, SHARE_COVER_LOCAL_START_MS);
        const finish = (image) => { clearTimeout(timer); resolve(image || fit()); };
        void server.then(finish, () => finish(''));
    });
}
Page({
    ...noteActions.methods,
    ...noteInteractions.methods,
    data: { ...noteActions.data, ...noteInteractions.data, loading: true, error: '', content: null, contentReady: false, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, videoStarted: {}, videoNativeFullscreen: false, videoCanFollow: false, videoFollowed: false, videoFollowBusy: false, consentNotice: '', consentAvailable: false, consentChoicePending: false, consented: false, mediaErrors: {}, sourceOpen: false, readerShareControls: false, readerTrackingAllowed: false, readerShareStatus: '', webLinkBusy: false, posterBusy: false, posterAvailable: false, managementPreview: false },
    onLoad(options) { this.entryGeneration = (this.entryGeneration || 0) + 1; this.hasShown = false; this.managementPreview = String(options && options.management_preview || '') === '1'; this.entryAttributionAllowed = !this.managementPreview; this.options = options || {}; this.galleryLoaded = new Set(); this.players = {}; this.playerVisible = {}; this.observers = []; this.setData({ managementPreview: this.managementPreview }); this.loadContent(); },
    onShow() {
        this.closeReaderConsultation?.();
        this.pageVisible = true;
        const action = this.pendingReaderAction;
        if (action) {
            const account = String(wx.getStorageSync('token') || '');
            if (!account || (action.account && action.account !== account) || action.key !== readerActionKey(this.options))
                this.pendingReaderAction = null;
            else
                action.account = account;
        }
        if (!this.managementPreview)
            tracking.block(this, false);
        if (this.hasShown)
            this.loadContent();
        this.hasShown = true;
        this.syncPlayerVisibility();
    },
    onHide() { this.cancelReaderFriendPreparation?.(); if (this.pendingReaderAction?.account)
        this.pendingReaderAction = null; this.entryGeneration = (this.entryGeneration || 0) + 1; this.entryAttributionAllowed = false; this.pageVisible = false; this._noteOrganizationProof = null; this.setData({ webLinkBusy: false, noteMenuOpen: false, noteActionBusy: false, noteOrganizationOpen: false, noteOrganizationItems: [] }); if (this.invalidateNoteInteractions)
        this.invalidateNoteInteractions(); this.syncPlayerVisibility(); this.pausePlayers(); },
    onUnload() { this.cancelReaderFriendPreparation?.(); this.closeReaderConsultation?.(); this.pendingReaderAction = null; this.readerShareAttempt = null; if (this.invalidateNoteInteractions)
        this.invalidateNoteInteractions(); if (this.stopObservingTracking)
        this.stopObservingTracking(); this.loadSequence = (this.loadSequence || 0) + 1; this.posterCapabilitySequence = (this.posterCapabilitySequence || 0) + 1; this.posterOperation = (this.posterOperation || 0) + 1; this.posterCapability = null; this.pageVisible = false; this.pausePlayers(); this.observers.forEach((observer) => observer.disconnect()); this.observers = []; },
    acceptExternalEntry(options) {
        this.closeReaderConsultation?.();
        this.pendingReaderAction = null;
        this.readerShareAttempt = null;
        this.pausePlayers();
        this.entryGeneration = (this.entryGeneration || 0) + 1;
        this.entryAttributionAllowed = true;
        this.options = options || {};
        this.galleryLoaded = new Set();
        this.galleryVisible = false;
        this.invalidatePosterAvailability();
        this.setData({ content: null, contentReady: false, loading: true, presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, videoStarted: {} });
        this.loadContent();
    },
    async loadContent() {
        const sequence = (this.loadSequence || 0) + 1;
        this.loadSequence = sequence;
        const posterCapabilitySequence = this.invalidatePosterAvailability();
        this._noteOrganizationProof = null;
        this.setData({ noteMenuOpen: false, noteActionBusy: false, noteOrganizationOpen: false, noteOrganizationItems: [] });
        if (this.invalidateNoteInteractions)
            this.invalidateNoteInteractions();
        const entryGeneration = this.entryGeneration, entryValid = tracking.captureEntryValidity ? tracking.captureEntryValidity() : () => true;
        const quiet = this.data.contentReady === true && !!this.data.content;
        this.pausePlayers();
        this.fullscreenMedia = '';
        if (wx.hideShareMenu)
            wx.hideShareMenu();
        const playback = { videoStarted: {}, videoNativeFullscreen: false, videoCanFollow: false, videoFollowed: false, videoFollowBusy: false };
        this.setData(quiet ? { error: '', ...playback } : { loading: true, error: '', content: null, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, ...playback, contentReady: false });
        try {
            const workbenchPreview = String(this.options.workbench_preview || '') === '1';
            const preview = this.managementPreview || workbenchPreview;
            const resolvedOptions = preview ? this.options : await trackingApi.resolveReaderOptions(this.options);
            if (sequence !== this.loadSequence)
                return;
            this.options = { ...resolvedOptions };
            if (preview || entryGeneration !== this.entryGeneration || this.entryAttributionAllowed === false || !entryValid()) {
                delete this.options.st;
                delete this.options.ht;
            }
            if (!this.managementPreview)
                tracking.resolvePageOptions(this, this.options, this.boundEntryGeneration !== entryGeneration);
            this.boundEntryGeneration = entryGeneration;
            // Only a newly observed external entry may supply attribution. Ordinary
            // foreground content revalidation must not replay a revoked/consumed token.
            this.options = { ...this.options };
            delete this.options.st;
            delete this.options.ht;
            delete this.options.scene;
            const id = String(this.options.content_id || ''), version = Number(this.options.content_version);
            if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isInteger(version) || version < 1)
                throw new Error('内容入口不完整');
            const configurationPromise = preview ? Promise.resolve({ enabled: false }) : tracking.refreshConfig();
            // Public published content is independently readable, even when analytics is disabled or declined.
            let readPath = '/contents/' + encodeURIComponent(id) + '/versions/' + version;
            const collectionID = this.options.collection_id, collectionVersion = Number(this.options.collection_version), position = Number(this.options.item_position);
            const inCollection = collectionID !== undefined || this.options.collection_version !== undefined || this.options.item_position !== undefined;
            if (inCollection) {
                if (!/^[A-Za-z0-9_-]{8,128}$/.test(String(collectionID || '')) || !Number.isInteger(collectionVersion) || collectionVersion < 1 || this.options.item_position === undefined || !Number.isInteger(position) || position < 0)
                    throw new Error('合集入口不完整');
                readPath = '/project-collections/' + encodeURIComponent(collectionID) + '/versions/' + collectionVersion + '/items/' + position + '/content';
            }
            if (this.managementPreview && inCollection)
                throw new Error('合集请从合集管理页预览');
            const contentRequest = this.managementPreview ? workbenchApi.request(workbenchApi.WORKBENCH + '/contents/' + encodeURIComponent(id) + '/versions/' + version) : trackingApi.request(readPath, 'GET', {}, undefined, true);
            const [configuration, content] = await Promise.all([configurationPromise, contentRequest]);
            if (inCollection && (content.content_id !== id || Number(content.version) !== version))
                throw new Error('合集作品已改变');
            const consentAvailable = configuration.enabled === true && !!configuration.consent_version && !!configuration.privacy_notice;
            // T7.1：默认开启在 refreshConfig 内完成；若静默写入失败（例如存储异常），这里补一次，
            // 仍未决时才降级显示提示，避免静默失败。
            if (consentAvailable && !consentState().resolved)
                tracking.ensureDefaultConsent();
            const choice = consentState();
            // 服务明确关闭（enabled=false）不提示；配置未就绪或请求失败时给非阻塞提示，避免静默失败。
            const consentUnavailable = configuration.configError === true || configuration.enabled === true;
            this.setData({ consentNotice: configuration.privacy_notice || '', consentAvailable, consentUnavailable: consentUnavailable && !consentAvailable, consentChoicePending: consentAvailable && !choice.resolved, consented: choice.accepted });
            if (sequence !== this.loadSequence)
                return;
            const window = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
            // 封面与正文一起就绪后再渲染：视频走签名直链可立即流式播放，不再整段下载。
            if (content.cover) {
                const coverSource = trackingApi.mediaURL(content.cover.url);
                try {
                    content.cover = { ...content.cover, url: coverSource ? await resolveReaderMediaURL(coverSource) : '' };
                }
                catch (error) {
                    if (readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED')
                        throw error;
                    content.cover = { ...content.cover, url: '' };
                }
            }
            if (sequence !== this.loadSequence)
                return;
            const media = await Promise.all((content.media || []).filter((asset) => ['image', 'video'].includes(asset.kind)).map(async (asset) => {
                const source = trackingApi.mediaURL(asset.url);
                if (!/^https:\/\//.test(source || ''))
                    return { ...asset, url: '', preview_error: '素材地址不可用' };
                if (asset.kind === 'video') {
                    try {
                        const url = this.managementPreview && typeof workbenchApi.workbenchVideoPlayback === 'function'
                            ? (await workbenchApi.workbenchVideoPlayback(asset.media_id)).url
                            : await trackingApi.signedMediaURL?.(asset.media_id);
                        if (url)
                            return { ...asset, url };
                    }
                    catch (_) { }
                }
                try {
                    const url = await resolveReaderMediaURL(source);
                    // The layout renderer uses local_path only for files supplied by the protected-media downloader.
                    return url === source ? { ...asset, url } : { ...asset, url, local_path: url };
                }
                catch (error) {
                    if (readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED')
                        throw error;
                    return { ...asset, url: '', preview_error: '素材加载失败' };
                }
            }));
            if (sequence !== this.loadSequence)
                return;
            const isDocument = content.type === 'document' && content.body_format === 'document_v1';
            let documentTitle = '', documentTotalPages = 0, documentPages = [];
            if (isDocument) {
                const metadata = await trackingApi.getDocumentPreview(id, version);
                if (sequence !== this.loadSequence)
                    return;
                documentTitle = String(metadata?.title || content.title || '文档');
                documentTotalPages = Math.max(0, Number(metadata?.total_pages || 0));
                if (!Number.isSafeInteger(documentTotalPages) || documentTotalPages < 1)
                    throw invalidContent('该文档暂时没有可阅读的页面。');
                if (quiet && this.data.isDocument && this.data.content?.content_id === id && this.data.content?.version === version && this.data.documentPages.length) {
                    documentPages = this.data.documentPages.slice(0, documentTotalPages);
                }
                else {
                    const localPath = await trackingApi.downloadDocumentPreviewPage(id, version, 1);
                    if (sequence !== this.loadSequence)
                        return;
                    documentPages = [{ page: 1, local_path: localPath, error: '' }];
                }
            }
            const presentationView = isDocument ? { kind: 'document', title: documentTitle, media: [] } : buildContentPresentation(content, media, window, presentationOptions(window, this.data.presentationView && this.data.presentationView.galleryIndex, false));
            assertUsableContent(content, presentationView);
            const articleBlocks = isDocument ? [] : presentationView.blocks;
            const mediaErrors = {};
            presentationView.media.filter((item) => item.preview_error || !item.url).forEach((item) => { mediaErrors[item.errorKey] = item.preview_error || '素材暂不可用，请重试。'; });
            const cachedShareImages = this.noteShareImages;
            if (cachedShareImages?.key !== noteShareImageKey(this.options, content, presentationView.media, isDocument ? documentPages : undefined))
                this.noteShareImages = null;
            const primaryVideo = presentationView.kind === 'video' ? presentationView.media[0] : undefined;
            const frameKey = !this.managementPreview && primaryVideo && !noteShareSources(content, media).length
                ? this.videoShareFrameKey(primaryVideo) : '';
            const videoSharePreparing = Boolean(frameKey && this.videoShareFrame?.key !== frameKey);
            const autoStart = !preview && !quiet && this.pageVisible !== false && primaryVideo?.url && primaryVideo.playerKey;
            const videoStarted = autoStart ? { [autoStart]: true } : {};
            this.setData({ content, media, articleBlocks, presentationView, isDocument, documentTitle, documentTotalPages, documentPages, documentHasMore: isDocument && documentPages.length < documentTotalPages, documentLoadingPage: false, documentPageError: '', mediaErrors, videoStarted, videoSharePreparing, videoShareUnavailable: false, workbenchPreview, loading: false, contentReady: true }, () => {
                if (this.managementPreview)
                    return;
                this.observePlayers();
                if (frameKey && primaryVideo)
                    void this.prepareVideoShareFrame(frameKey, primaryVideo, sequence, inCollection);
                else {
                    if (typeof wx.downloadFile === 'function' || typeof wx.createOffscreenCanvas === 'function')
                        void this.prepareNoteShareImages(content, presentationView.media, sequence, inCollection);
                    if (this.pageVisible && wx.showShareMenu)
                        wx.showShareMenu({ menus: isDocument ? ['shareAppMessage'] : ['shareAppMessage', 'shareTimeline'] });
                    if (!isDocument && !workbenchPreview)
                        tracking.preheatTimelineShare(this, this.timelineShareValue());
                }
                this.refreshPosterAvailability(content, sequence, posterCapabilitySequence);
                if (presentationView.kind === 'video')
                    this.refreshVideoAuthorFollow(sequence);
                if (this.pendingReaderAction?.kind === 'consult')
                    this.resumeReaderAction();
                if (!isDocument && wx.nextTick)
                    wx.nextTick(async () => {
                        if (sequence !== this.loadSequence || this.pageVisible === false || !this.loadNoteInteractions)
                            return;
                        await this.loadNoteInteractions();
                        if (sequence === this.loadSequence && this.pendingReaderAction?.kind === 'favorite')
                            this.resumeReaderAction();
                    });
            });
        }
        catch (error) {
            if (sequence !== this.loadSequence)
                return;
            if (this.pendingReaderAction?.account)
                this.pendingReaderAction = null;
            if (quiet && !clearsVerifiedContent(error)) {
                const videoShareUnavailable = this.data.videoSharePreparing || this.data.videoShareUnavailable;
                this.setData({ loading: false, videoSharePreparing: false, videoShareUnavailable, error: refreshErrorMessage(error) });
                if (!this.managementPreview && !videoShareUnavailable && this.pageVisible && wx.showShareMenu)
                    wx.showShareMenu({ menus: this.data.isDocument ? ['shareAppMessage'] : ['shareAppMessage', 'shareTimeline'] });
                return;
            }
            const details = readerErrorFields(error);
            this.setData({ loading: false, content: null, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, contentReady: false, error: details.code === 'CONTENT_INVALID' && typeof details.message === 'string' ? details.message : '内容暂不可访问，可能已撤回或无权限。请重试。' });
        }
    },
    async loadNextDocumentPage() {
        if (!this.data.isDocument || !this.data.contentReady || this.data.documentLoadingPage || !this.data.documentHasMore)
            return;
        const sequence = this.loadSequence, id = String(this.options.content_id || ''), version = Number(this.options.content_version), page = this.data.documentPages.length + 1;
        this.setData({ documentLoadingPage: true, documentPageError: '' });
        try {
            const localPath = await trackingApi.downloadDocumentPreviewPage(id, version, page);
            if (sequence !== this.loadSequence || !this.data.isDocument)
                return;
            const index = this.data.documentPages.length;
            this.setData({ ['documentPages[' + index + ']']: { page, local_path: localPath, error: '' }, documentHasMore: index + 1 < this.data.documentTotalPages, documentLoadingPage: false });
        }
        catch (error) {
            if (sequence !== this.loadSequence || !this.data.isDocument)
                return;
            if (clearsVerifiedContent(error)) {
                if (wx.hideShareMenu)
                    wx.hideShareMenu();
                this.setData({ loading: false, content: null, contentReady: false, presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', error: '内容暂不可访问，可能已撤回或无权限。请重试。' });
                return;
            }
            this.setData({ documentLoadingPage: false, documentPageError: readerErrorMessage(error, '下一页加载失败，请重试。') });
        }
    },
    enlargeDocumentPage(event) {
        if (!this.pageVisible || !this.data.contentReady || !this.data.isDocument)
            return;
        const page = Number(event.currentTarget.dataset.page);
        const urls = this.data.documentPages.map((item) => item.local_path);
        const current = Number.isSafeInteger(page) && urls[page - 1];
        if (current)
            wx.previewImage({ current, urls, showmenu: false });
    },
    retryDocumentPage() { return this.loadNextDocumentPage(); },
    onReachBottom() { if (this.data.isDocument)
        return this.loadNextDocumentPage(); },
    loadMoreNoteComments() { return this.loadNoteInteractions(true); },
    scrollToNoteComments() { wx.pageScrollTo({ selector: '#note-comments', duration: 200, fail: () => wx.showToast({ title: '请向下查看评论', icon: 'none' }) }); },
    renderedMedia() { return this.data.presentationView && Array.isArray(this.data.presentationView.media) ? this.data.presentationView.media : []; },
    rebuildPresentation(galleryIndex) { if (!this.data.content || this.data.isDocument)
        return; const window = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync(); const presentationView = buildContentPresentation(this.data.content, this.data.media, window, presentationOptions(window, galleryIndex, this.data.presentationView && this.data.presentationView.descriptionExpanded)); this.setData({ presentationView, articleBlocks: presentationView.blocks }); },
    toggleContentDescription() { if (!this.data.presentationView || this.data.presentationView.kind !== 'video')
        return; this.setData({ 'presentationView.descriptionExpanded': !this.data.presentationView.descriptionExpanded }); },
    onContentGalleryChange(event) { const index = Math.max(0, Number(event.detail && event.detail.current) || 0); if (this.data.presentationView && index === this.data.presentationView.galleryIndex)
        return; this.rebuildPresentation(index); if (eventTracks(event))
        this.recordGalleryView(); },
    onContentVideoMetadata(event) {
        if (event.type === 'load' && this.data.presentationView?.kind === 'gallery' && eventTracks(event)) {
            this.galleryLoaded?.add(String(event.currentTarget.dataset.mediaId || ''));
            this.recordGalleryView();
        }
        const width = Number(event.detail && event.detail.width), height = Number(event.detail && event.detail.height), id = event.currentTarget.dataset.mediaId;
        if (!(width > 0 && height > 0 && id))
            return;
        let changed = false;
        const media = this.data.media.map((item) => { if (item.media_id !== id || item.width === width && item.height === height)
            return item; changed = true; return { ...item, width, height }; });
        if (!changed)
            return;
        this.setData({ media }, () => this.rebuildPresentation(this.data.presentationView && this.data.presentationView.galleryIndex));
    },
    onResize() { this.rebuildPresentation(this.data.presentationView && this.data.presentationView.galleryIndex); },
    acceptTracking() { if (tracking.setConsent(true)) {
        this.setData({ consented: true, consentChoicePending: false, readerTrackingAllowed: this.options.untracked_share !== '1' });
    } },
    declineTracking() { this.cancelReaderFriendPreparation?.(); this.entryGeneration = (this.entryGeneration || 0) + 1; this.entryAttributionAllowed = false; const saved = tracking.setConsent(false); this.setData({ consented: false, consentChoicePending: false, readerTrackingAllowed: false, consentNotice: saved ? this.data.consentNotice : this.data.consentNotice + '（关闭暂未保存成功，本次会话已停止记录）' }); },
    async openTrackingSettings() { await tracking.showConsentChoices(this); const choice = consentState(); if (!choice.accepted)
        this.cancelReaderFriendPreparation?.(); this.setData({ consented: choice.accepted, consentChoicePending: this.data.consentAvailable && !choice.resolved, readerTrackingAllowed: choice.accepted && this.options.untracked_share !== '1' }); },
    recordGalleryView(state) {
        if (this.managementPreview || this.data.workbenchPreview || !this.pageVisible || !this.galleryVisible || this.data.sourceOpen || this.data.loading || this.data.noteMenuOpen)
            return;
        const view = this.data.presentationView;
        if (!view || view.kind !== 'gallery')
            return;
        const photo = view.media[view.galleryIndex || 0];
        if (!photo?.url || !this.galleryLoaded?.has(photo.media_id))
            return;
        const observation = state || tracking.observation?.(this);
        if (!observation?.active || !observation.generation)
            return;
        if (this.galleryGeneration !== observation.generation) {
            this.galleryGeneration = observation.generation;
            this.gallerySeen = new Set();
        }
        if (this.gallerySeen.has(photo.media_id))
            return;
        this.gallerySeen.add(photo.media_id);
        tracking.emit(this, 'gallery_view', { media_id: photo.media_id });
    },
    observePlayers() {
        if (this.stopObservingTracking)
            this.stopObservingTracking();
        this.observers.forEach((observer) => observer.disconnect());
        this.observers = [];
        this.playerGeneration = (this.playerGeneration || 0) + 1;
        this.players = {};
        this.playerVisible = {};
        this.galleryVisible = false;
        if (this.data.presentationView?.kind === 'gallery' && this.createIntersectionObserver) {
            const generation = this.playerGeneration;
            const observer = this.createIntersectionObserver({ thresholds: [0, 0.01, 0.5, 1] });
            observer.relativeToViewport().observe('.presentation-gallery', (rect) => {
                if (this.playerGeneration !== generation)
                    return;
                this.galleryVisible = rect.intersectionRatio > 0;
                this.recordGalleryView();
            });
            this.observers.push(observer);
        }
        (this.renderedMedia ? this.renderedMedia() : (this.data.media || [])).filter((media) => media.kind === 'video').forEach((media) => {
            const playerKey = media.playerKey || media.media_id;
            const player = createVideoTracker({ mono: readerMonotonicNow, observation: () => tracking.observation ? tracking.observation(this) : null, emit: (type, extra) => tracking.emit(this, type, extra) }, media.media_id, media.domId + '-generation-' + this.playerGeneration);
            this.players[playerKey] = player;
            // If intersection observation is unsupported, playback remains usable but no claimed watch time.
            if (this.createIntersectionObserver) {
                const observer = this.createIntersectionObserver({ thresholds: [0, .5, 1] });
                observer.relativeToViewport().observe('#' + media.domId, (rect) => {
                    this.playerVisible[playerKey] = rect.intersectionRatio >= .5;
                    this.syncPlayerVisibility();
                    // A video note keeps playing while its reader scrolls through the description and comments.
                    if (this.data.presentationView?.kind !== 'video' && !this.playerVisible[playerKey] && this.fullscreenMedia !== playerKey)
                        this.pauseRenderedVideo(media);
                });
                this.observers.push(observer);
            }
        });
        // Subscribe at the SDK boundary so the global consent modal, withdrawal,
        // identity changes and new page views reset the same surviving players.
        if (tracking.observe)
            this.stopObservingTracking = tracking.observe(this, (state) => { Object.keys(this.players).forEach(id => this.players[id].observe(state)); this.recordGalleryView(state); });
    },
    syncPlayerVisibility() { Object.keys(this.players || {}).forEach(id => this.players[id].visible(!!this.pageVisible && (!!this.playerVisible[id] || this.fullscreenMedia === id) && !this.data.sourceOpen)); },
    pauseRenderedVideo(media) {
        if (media.inlineArticle) {
            const component = this.selectComponent?.('#' + media.domId);
            component?.pause?.();
        }
        else
            wx.createVideoContext(media.domId, this).pause();
    },
    pausePlayers() { (this.renderedMedia ? this.renderedMedia() : (this.data.media || [])).filter((media) => media.kind === 'video').forEach((media) => { this.pauseRenderedVideo(media); const p = this.players[media.playerKey || media.media_id]; if (p)
        p.state('paused'); }); },
    playContentVideo(event) { const data = event && event.currentTarget && event.currentTarget.dataset || {}, id = String(data.domId || ''), key = String(data.playerKey || ''); if (!id || !key)
        return; this.setData({ videoStarted: { ...this.data.videoStarted, [key]: true } }, () => wx.createVideoContext(id, this).play()); },
    mainVideo() {
        return this.data.presentationView?.kind === 'video' ? this.data.presentationView.media?.[0] : undefined;
    },
    videoDesignerID() {
        const view = this.data.presentationView;
        return view?.kind === 'video' ? view.author?.designerID || '' : '';
    },
    refreshVideoAuthorFollow(sequence) {
        const designerID = this.videoDesignerID(), user = wx.getStorageSync('userInfo') || {};
        if (!designerID || designerID === String(user.id || user.userId || user.actor_id || '') || this.pageVisible === false || sequence !== this.loadSequence)
            return;
        const token = String(wx.getStorageSync('token') || '');
        this.setData({ videoCanFollow: true, videoFollowBusy: !!token });
        if (token)
            void this.requestVideoAuthorFollow(designerID, token, sequence, 'GET');
    },
    toggleVideoAuthorFollow() {
        const designerID = this.videoDesignerID();
        if (!designerID || !this.data.videoCanFollow || this.data.videoFollowBusy || this.managementPreview)
            return;
        const token = String(wx.getStorageSync('token') || '');
        if (!token) {
            wx.navigateTo({ url: '/pages/login/login' });
            return;
        }
        this.setData({ videoFollowBusy: true });
        void this.requestVideoAuthorFollow(designerID, token, this.loadSequence, this.data.videoFollowed ? 'DELETE' : 'POST');
    },
    async requestVideoAuthorFollow(designerID, token, sequence, method) {
        const current = () => this.pageVisible !== false && this.data.contentReady && this.loadSequence === sequence && this.videoDesignerID() === designerID && token === String(wx.getStorageSync('token') || '');
        try {
            const response = await workbenchApi.request('/api/v1/miniprogram/user/designers/' + encodeURIComponent(designerID) + '/follow', method);
            if (current())
                this.setData({ videoFollowed: response.followed === true });
        }
        catch (error) {
            if (!current())
                return;
            console.warn('[content-reader] 视频作者关注请求失败', method, readerErrorFields(error).statusCode || 'unavailable');
            if (method !== 'GET')
                wx.showToast({ title: '操作失败，请重试', icon: 'none' });
        }
        finally {
            if (current())
                this.setData({ videoFollowBusy: false });
        }
    },
    videoState(event) {
        const data = event.currentTarget.dataset;
        const key = (data.playerKey || data.mediaId);
        const primary = this.mainVideo();
        if (primary && primary.playerKey === key) {
            if (data.source && primary.url !== data.source)
                return;
            if (event.type === 'play' && this.pageVisible === false)
                wx.createVideoContext(primary.domId, this).pause();
        }
        if (event.type === 'play' && key && !this.data.videoStarted[key])
            this.setData({ videoStarted: { ...this.data.videoStarted, [key]: true } });
        if (event.type === 'error') {
            const videoStarted = { ...this.data.videoStarted };
            delete videoStarted[key];
            this.setData({ videoStarted, videoNativeFullscreen: false, ['mediaErrors.' + data.errorKey]: '视频源不可播放，请稍后重试。' });
        }
        if (!eventTracks(event))
            return;
        const player = this.players?.[key];
        if (!player)
            return;
        const states = { play: 'playing', pause: 'paused', ended: 'ended', waiting: 'buffering', error: 'error' };
        player.state(states[event.type] || 'paused');
    },
    videoFullscreen(event) {
        const key = event.currentTarget.dataset.playerKey || event.currentTarget.dataset.mediaId;
        if (this.mainVideo()?.playerKey === key)
            this.setData({ videoNativeFullscreen: !!event.detail.fullScreen });
        if (!eventTracks(event))
            return;
        this.fullscreenMedia = event.detail.fullScreen ? key : '';
        this.syncPlayerVisibility();
    },
    videoProgress(event) { if (!eventTracks(event))
        return; const key = (event.currentTarget.dataset.playerKey || event.currentTarget.dataset.mediaId); const p = this.players[key]; if (p)
        p.progress(event.detail.currentTime, event.detail.duration); },
    videoRate(event) { if (!eventTracks(event))
        return; const key = (event.currentTarget.dataset.playerKey || event.currentTarget.dataset.mediaId); const p = this.players[key]; if (p)
        p.rate(event.detail.playbackRate); },
    openImage(event) {
        const media = this.renderedMedia().find((item) => item.media_id === event.currentTarget.dataset.mediaId);
        if (!media || media.kind !== 'image')
            return;
        if (eventTracks(event)) {
            tracking.emit(this, 'image_open', { media_id: media.media_id });
            tracking.block(this, true);
            this.pausePlayers();
        }
        const urls = this.renderedMedia().filter((item) => item.kind === 'image').map((item) => item.url);
        wx.previewImage({ urls, current: media.url, showmenu: false });
    },
    retryMedia() { this.setData({ mediaErrors: {} }); this.loadContent(); },
    presentationAuthorAvatarError(event) { const failedAvatar = String(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.avatar || ''), author = this.data.presentationView && this.data.presentationView.author; if (!failedAvatar || !author || author.avatar !== failedAvatar)
        return; this.setData({ 'presentationView.author.avatar': '' }); },
    mediaError(event) { this.setData({ ['mediaErrors.' + event.currentTarget.dataset.errorKey]: '图片加载失败，请重试。' }); },
    copySource() {
        const url = this.data.content && this.data.content.source_url;
        if (!url || !/^https:\/\//.test(url))
            return;
        tracking.emit(this, 'outbound_click', { action_key: 'copy_original_url' });
        this.pausePlayers();
        wx.setClipboardData({ data: url, success: () => { tracking.block(this, true); wx.showModal({ title: '原文链接已复制', content: '请在浏览器中打开原文。原文中的阅读、滚动和播放不在本系统记录范围内。', showCancel: false, complete: () => tracking.block(this, false) }); } });
    },
    copyVideoCopy() { const view = this.data.presentationView; if (!this.data.contentReady || !view || view.kind !== 'video')
        return; const text = String(view.shareCopy || view.bodyText || view.title || '').trim(); if (!text)
        return; wx.setClipboardData({ data: text, success: () => wx.showToast({ title: '视频文案已复制', icon: 'success' }) }); },
    invalidatePosterAvailability() { this.cancelReaderFriendPreparation?.(); this.posterCapabilitySequence = (this.posterCapabilitySequence || 0) + 1; this.posterOperation = (this.posterOperation || 0) + 1; this.posterCapability = null; this.readerShareAccount = ''; if (this.data.posterAvailable || this.data.posterBusy || this.data.readerShareControls)
        this.setData({ posterAvailable: false, posterBusy: false, readerShareControls: false, readerShareStatus: '' }); return this.posterCapabilitySequence; },
    posterAccessCurrent() {
        const proof = this.posterCapability, content = this.data.content || {};
        return this.data.posterAvailable === true && !!proof && proof.sequence === this.posterCapabilitySequence && proof.token === String(wx.getStorageSync('token') || '') && proof.contentID === String(this.options && this.options.content_id || '') && proof.version === String(this.options && this.options.content_version || '') && proof.owner === String(content.owner_id || content.owner || '');
    },
    async refreshPosterAvailability(content, loadSequence, capabilitySequence) {
        const token = String(wx.getStorageSync('token') || ''), contentID = String(this.options && this.options.content_id || ''), version = String(this.options && this.options.content_version || ''), owner = String(content && (content.owner_id || content.owner) || '');
        if (!token || !contentID || !version)
            return false;
        const current = () => loadSequence === this.loadSequence && capabilitySequence === this.posterCapabilitySequence && token === String(wx.getStorageSync('token') || '') && contentID === String(this.options && this.options.content_id || '') && version === String(this.options && this.options.content_version || '') && owner === String(this.data.content && (this.data.content.owner_id || this.data.content.owner) || '');
        try {
            const context = await require('../../utils/phase3-api').workbenchContext();
            if (!current())
                return false;
            const owners = Array.isArray(context && context.owners) ? context.owners.map(String) : [];
            const sender = context?.enabled === true && context.can_manage === true && owners.length > 0;
            const available = !!(sender && !this.data.isDocument && owner && owners.includes(owner));
            this.posterCapability = available ? { token, contentID, version, owner, sequence: capabilitySequence } : null;
            this.readerShareAccount = sender ? token : '';
            const attempt = this.readerShareAttempt;
            const status = sender && attempt?.account === token && attempt.key === readerActionKey(this.options) ? attempt.status : '';
            this.setData({ posterAvailable: available, readerShareControls: sender, readerShareStatus: status, readerTrackingAllowed: this.options.untracked_share !== '1' && tracking.consented?.() === true });
            return available;
        }
        catch (_) {
            if (current()) {
                this.posterCapability = null;
                this.readerShareAccount = '';
                this.setData({ posterAvailable: false, readerShareControls: false, readerShareStatus: '' });
            }
            return false;
        }
    },
    cancelReaderFriendPreparation() {
        this.readerFriendPreparation = null;
        if (this.readerFriendExpiryTimer != null) {
            clearTimeout(this.readerFriendExpiryTimer);
            this.readerFriendExpiryTimer = null;
        }
        tracking.cancelReaderFriendPreparation?.(this);
        if (this.data.readerShareStatus === 'ready' || this.data.readerShareStatus === 'preparing')
            this.setData({ readerShareStatus: '' });
    },
    async prepareReaderFriendCard() {
        if (this.data.readerShareStatus === 'preparing' || this.data.readerShareStatus === 'ready')
            return;
        this.cancelReaderFriendPreparation();
        const account = String(wx.getStorageSync('token') || ''), key = readerActionKey(this.options);
        const allowed = () => !!account && !!key && this.pageVisible === true && this.data.contentReady && !this.data.videoSharePreparing && !this.data.videoShareUnavailable && this.data.readerShareControls &&
            this.readerShareAccount === account && account === String(wx.getStorageSync('token') || '') && key === readerActionKey(this.options) &&
            this.options.untracked_share !== '1' && !this.managementPreview && this.data.readerTrackingAllowed && tracking.consented?.() === true;
        if (!allowed())
            return;
        const proof = { account, key };
        this.readerFriendPreparation = proof;
        this.readerShareAttempt = null;
        this.setData({ readerShareStatus: 'preparing' });
        const current = () => this.readerFriendPreparation === proof && allowed();
        let expires = 0;
        try {
            expires = await tracking.preheatReaderFriendShare(this, readerFriendPath(this.options), current);
        }
        catch (_) { /* A preparation failure leaves the ordinary share available. */ }
        if (this.readerFriendPreparation !== proof)
            return;
        if (!current() || !(expires > Date.now())) {
            this.cancelReaderFriendPreparation();
            if (allowed())
                this.setData({ readerShareStatus: 'failed' });
            return;
        }
        this.setData({ readerShareStatus: 'ready' });
        const checkExpiry = () => {
            if (this.readerFriendPreparation !== proof)
                return;
            const remaining = expires - Date.now();
            if (remaining <= 0 || !current()) {
                this.cancelReaderFriendPreparation();
                if (allowed())
                    this.setData({ readerShareStatus: 'expired' });
                return;
            }
            this.readerFriendExpiryTimer = setTimeout(checkExpiry, Math.min(remaining, 24 * 60 * 60 * 1000));
            this.readerFriendExpiryTimer?.unref?.();
        };
        checkExpiry();
    },
    beginReaderShareFeedback() {
        const account = String(wx.getStorageSync('token') || ''), key = readerActionKey(this.options);
        if (!this.data.readerShareControls || this.readerShareAccount !== account || !account || !key)
            return;
        const attempt = { account, key, status: 'pending' };
        this.readerShareAttempt = attempt;
        this.setData({ readerShareStatus: attempt.status });
        return (status) => {
            if (this.readerShareAttempt !== attempt || attempt.key !== readerActionKey(this.options) || account !== String(wx.getStorageSync('token') || ''))
                return;
            attempt.status = status;
            if (this.data.readerShareControls)
                this.setData({ readerShareStatus: status });
        };
    },
    async copyWebLink() {
        if (this.data.webLinkBusy || !this.data.contentReady || !this.data.content)
            return;
        const token = String(wx.getStorageSync('token') || '');
        const generation = this.entryGeneration;
        const contentID = String(this.options.content_id || ''), version = String(this.options.content_version || '');
        const currentContent = () => generation === this.entryGeneration && contentID === String(this.options.content_id || '') && version === String(this.options.content_version || '');
        const tracked = tracking.consented() && String(this.options.untracked_share || '') !== '1';
        if (tracked && !token) {
            wx.navigateTo({ url: '/pages/login/login' });
            return;
        }
        const current = () => currentContent() && (!tracked || token === String(wx.getStorageSync('token') || ''));
        this.setData({ webLinkBusy: true });
        try {
            if (!tracked) {
                const result = await require('../../utils/phase3-api').request('/api/v1/miniprogram/public-share-links', 'POST', { kind: 'content', id: contentID, version: Number(version) });
                if (!current())
                    return;
                if (!result.web_url || !String(result.web_url).startsWith('https://'))
                    throw new Error('普通分享链接暂未开通');
                await new Promise((resolve, reject) => wx.setClipboardData({ data: result.web_url, success: resolve, fail: () => reject(new Error('链接未能复制，请重试')) }));
                return;
            }
            const original = { title: this.data.content.title, path: '/' + ROUTE + '?content_id=' + encodeURIComponent(contentID) + '&content_version=' + encodeURIComponent(version) };
            const prepared = await tracking.prepareShare(this, original, 'app_message', 'web:' + contentID + ':' + version, false, current);
            if (!current())
                return;
            const st = prepared && prepared.path && tracking.splitPath(prepared.path, ROUTE).query.st;
            if (!st)
                throw new Error('跟踪入口暂时无法生成，请稍后重试');
            const result = await require('../../utils/phase3-api').request('/api/v1/miniprogram/tracking/share-entries', 'POST', { share_token: st });
            if (!current())
                return;
            if (!result.web_url || !String(result.web_url).startsWith('https://'))
                throw new Error('分享网页暂未开通');
            await new Promise((resolve, reject) => wx.setClipboardData({ data: result.web_url, success: () => { if (current())
                    tracking.confirmPreparedShare(this, 'web:' + contentID + ':' + version, 'app_message'); resolve(); }, fail: () => reject(new Error('链接未能复制，请重试')) }));
        }
        catch (error) {
            if (current())
                wx.showToast({ title: readerErrorMessage(error, '分享链接暂不可用'), icon: 'none' });
        }
        finally {
            if (current())
                this.setData({ webLinkBusy: false });
        }
    },
    onPageScroll(event) {
        if (this.managementPreview || this.data?.workbenchPreview)
            return;
        const now = Date.now();
        if (now - (this.lastScroll || 0) < 2000)
            return;
        this.lastScroll = now;
        wx.createSelectorQuery().in(this).select('.reader').boundingClientRect(rect => { if (!rect)
            return; const window = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync(); tracking.emit(this, 'scroll_depth', { scroll_depth: Math.min(100, Math.max(0, 100 * (event.scrollTop + window.windowHeight) / Math.max(1, rect.height))) }); }).exec();
    },
    goBack() { wx.navigateBack({ delta: 1, fail: () => wx.switchTab({ url: '/pages/index/index' }) }); },
    loginForReaderAction(kind) {
        const key = readerActionKey(this.options);
        if (!key || this.pageVisible === false || !this.data.contentReady || this.pendingReaderAction)
            return;
        const action = { kind, key, account: '' };
        this.pendingReaderAction = action;
        wx.navigateTo({ url: '/pages/login/login', fail: () => {
                if (this.pendingReaderAction !== action)
                    return;
                this.pendingReaderAction = null;
                wx.showToast({ title: '登录页未能打开，请重试', icon: 'none' });
            } });
    },
    toggleNoteFavorite() {
        if (this.pageVisible === false || !this.data.contentReady || !this.data.interactionAvailable)
            return;
        if (!wx.getStorageSync('token'))
            return this.loginForReaderAction('favorite');
        return noteInteractions.methods.toggleNoteFavorite.call(this);
    },
    requestReaderConsultation() {
        const key = readerActionKey(this.options), generation = this.entryGeneration, account = String(wx.getStorageSync('token') || '');
        if (!key || this.pageVisible === false || !this.data.contentReady || this.managementPreview || this.data.workbenchPreview)
            return;
        wx.showModal({ title: '咨询平台顾问', content: '平台建房顾问受理咨询。进入后可选择是否提交需求，以及是否允许使用账号手机号联系你。', confirmText: '进入咨询', cancelText: '继续阅读', success: result => {
                if (!result.confirm || this.pageVisible === false || generation !== this.entryGeneration || key !== readerActionKey(this.options) || account !== String(wx.getStorageSync('token') || ''))
                    return;
                if (!account)
                    this.loginForReaderAction('consult');
                else
                    this.openGuide();
            } });
    },
    resumeReaderAction() {
        const action = this.pendingReaderAction;
        if (!action?.account)
            return;
        this.pendingReaderAction = null;
        if (this.pageVisible === false || !this.data.contentReady || this.managementPreview || action.key !== readerActionKey(this.options) || action.account !== String(wx.getStorageSync('token') || ''))
            return;
        if (action.kind === 'consult') {
            this.openGuide();
            return;
        }
        // A guest's tap means save. Never remove an item the new account has already saved.
        if (!this.data.interactionAvailable || this.data.interactionError) {
            wx.showToast({ title: '未能确认收藏状态，请重试', icon: 'none' });
            return;
        }
        if (!this.data.favorited)
            return noteInteractions.methods.toggleNoteFavorite.call(this);
    },
    openGuide() {
        if (!this.data.contentReady || !this.data.content)
            return;
        const id = String(this.options.content_id || ''), version = Number(this.options.content_version);
        if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
            return;
        tracking.emit(this, 'content_click', { target_content_id: 'guide', component_key: 'reader_guide', action_key: 'guide_consult' });
        this.closeReaderConsultation?.();
        const reference = { contentId: id, version }, key = readerActionKey(this.options);
        // A replacement link can be queued by the profile gate before this hidden
        // reader receives its new onLoad options.
        const profileEntry = this.__accessEntrySignature;
        const sameReader = () => readerActionKey(this.options) === key && this.__accessEntrySignature === profileEntry;
        let entry = null, channel;
        const allowed = () => tracking.consented?.() && tracking.getSDK?.()?.diagnostics().enabled;
        try {
            if (this.options.untracked_share !== '1' && tracking.observation?.(this) && allowed()) {
                entry = tracking.getSDK().beginReaderConsultation(this, { id, version, collection_id: this.options.collection_id, collection_version: this.options.collection_version }, sameReader);
            }
        }
        catch { /* Consultation remains available while analytics is unavailable. */ }
        const close = () => {
            entry?.close();
            channel?.off?.('readerConsultationClosed', close);
            if (this.closeReaderConsultation === close)
                this.closeReaderConsultation = null;
        };
        if (entry)
            this.closeReaderConsultation = close;
        const token = () => {
            try {
                return this.closeReaderConsultation === close && allowed() ? entry?.token() || '' : '';
            }
            catch {
                return '';
            }
        };
        wx.navigateTo({
            url: '/pages/customerservice/customerservice?source=content_reader&content_id=' + encodeURIComponent(id) + '&content_version=' + version,
            success: ({ eventChannel }) => {
                if (!eventChannel) {
                    close();
                    return;
                }
                channel = eventChannel;
                if (this.closeReaderConsultation === close)
                    channel.on?.('readerConsultationClosed', close);
                const entryToken = token();
                channel.emit('readerConsultationEntry', entryToken ? { ...reference, entryToken } : reference);
                if (!entryToken && entry?.pending)
                    void entry.pending.then(() => {
                        const received = token();
                        if (received)
                            eventChannel.emit('readerConsultationEntry', { ...reference, entryToken: received });
                    });
            },
            fail: () => { close(); wx.showToast({ title: '咨询页未能打开，请重试', icon: 'none' }); }
        });
    },
    videoShareFrameKey(video) {
        const options = this.options || {};
        return JSON.stringify([options.content_id, options.content_version, options.collection_id, options.collection_version, options.item_position, video.media_id, wx.getStorageSync('token') || '']);
    },
    retryVideoShareCover() {
        if (!this.data.videoShareUnavailable || !this.data.contentReady || this.managementPreview)
            return;
        const video = this.data.presentationView?.media[0];
        if (!video)
            return;
        this.setData({ videoSharePreparing: true, videoShareUnavailable: false });
        return this.prepareVideoShareFrame(this.videoShareFrameKey(video), video, this.loadSequence, this.options.collection_id !== undefined);
    },
    async prepareVideoShareFrame(frameKey, video, sequence, inCollection) {
        const account = wx.getStorageSync('token');
        const current = () => sequence === this.loadSequence && this.data.contentReady && !this.managementPreview && account === wx.getStorageSync('token');
        if (!current())
            return;
        const cached = this.videoShareFrame?.key === frameKey ? this.videoShareFrame : null;
        const id = String(this.options.content_id || ''), version = Number(this.options.content_version);
        const serverFrame = cached || inCollection || !trackingApi.ORIGIN ? '' : await downloadNoteShareCover(id, version, false, true);
        if (!current())
            return;
        const shareImages = require('../../utils/shareImage');
        let chat = cached?.chat || serverFrame;
        let localFrame = '';
        if (!chat && video.url && typeof wx.createVideoDecoder === 'function' && typeof wx.createOffscreenCanvas === 'function') {
            try {
                localFrame = await require('../../utils/video-share-frame').captureVideoFirstFrame(video, current);
                if (!current())
                    return;
                if (localFrame)
                    chat = await shareImages.prepareContentShareImage([localFrame]) || localFrame;
            }
            catch (error) {
                console.warn('[contentreader] 视频分享封面生成失败', readerErrorFields(error).code || 'unknown');
            }
        }
        if (!current())
            return;
        chat = chat || localFrame;
        if (!chat) {
            this.setData({ videoSharePreparing: false, videoShareUnavailable: true });
            return;
        }
        const frame = this.videoShareFrame = { key: frameKey, chat, timeline: cached?.timeline || chat };
        const images = this.noteShareImages = {
            key: noteShareImageKey(this.options, this.data.content, this.data.presentationView?.media || []),
            chat, timeline: frame.timeline, chatPending: Promise.resolve(chat),
        };
        this.setData({ videoSharePreparing: false, videoShareUnavailable: false }, () => {
            if (!current() || this.pageVisible === false)
                return;
            if (wx.showShareMenu)
                wx.showShareMenu({ menus: ['shareAppMessage', 'shareTimeline'] });
            if (!this.data.workbenchPreview)
                tracking.preheatTimelineShare(this, this.timelineShareValue());
        });
        const timelineCover = serverFrame ? downloadNoteShareCover(id, version, true, true)
            : localFrame ? shareImages.prepareContentShareImage([localFrame], true) : null;
        if (timelineCover)
            void timelineCover.then(timeline => {
                if (!timeline || !current() || this.noteShareImages !== images)
                    return;
                frame.timeline = images.timeline = timeline;
                if (this.pageVisible !== false && !this.data.workbenchPreview)
                    tracking.preheatTimelineShare(this, this.timelineShareValue());
            });
    },
    async prepareNoteShareImages(content, media, sequence, inCollection = false) {
        if (sequence !== this.loadSequence || !this.data.contentReady || this.managementPreview)
            return;
        const documentPages = this.data.isDocument ? this.data.documentPages : undefined;
        const key = noteShareImageKey(this.options, content, media, documentPages);
        const previous = this.noteShareImages;
        const cached = previous?.key === key ? previous : null;
        if (cached?.chat && (documentPages || cached.timeline))
            return;
        const shareImages = require('../../utils/shareImage');
        const sources = noteShareSources(content, media, documentPages);
        const id = String(this.options.content_id || ''), version = Number(this.options.content_version);
        const title = nativeShareTitle(content.title, '');
        const prepare = async (timeline) => {
            if (documentPages) {
                const firstPage = sources[0];
                return firstPage ? await shareImages.prepareShareCardImage(firstPage, 'cover') || firstPage : '';
            }
            if (!sources.length)
                return shareImages.prepareShareTitleImage(title, timeline);
            const render = () => shareImages.prepareContentShareImage(sources, timeline);
            const image = inCollection || !trackingApi.ORIGIN
                ? await render()
                : await prepareNoteShareCover(downloadNoteShareCover(id, version, timeline), render);
            return image || await shareImages.prepareShareTitleImage(title, timeline);
        };
        const safePrepare = (timeline) => prepare(timeline).catch((error) => {
            console.warn('[contentreader] 分享封面生成失败', readerErrorFields(error).code || 'unknown');
            return '';
        });
        const images = {
            key, chat: cached?.chat, timeline: cached?.timeline,
            chatPending: cached?.chat ? Promise.resolve(cached.chat) : safePrepare(false)
        };
        this.noteShareImages = images;
        if (documentPages) {
            images.chat = await images.chatPending;
            return;
        }
        await Promise.all([
            images.chatPending.then(imageUrl => { images.chat = imageUrl; }),
            (images.timeline ? Promise.resolve(images.timeline) : safePrepare(true)).then(imageUrl => {
                if (this.noteShareImages !== images || sequence !== this.loadSequence || !this.data.contentReady || !imageUrl)
                    return;
                images.timeline = imageUrl;
                if (!this.data.isDocument && this.pageVisible !== false && !this.data.workbenchPreview)
                    tracking.preheatTimelineShare(this, this.timelineShareValue());
            }),
        ]);
    },
    noteShareImage(timeline) {
        const ready = timeline ? this.noteShareImages?.timeline : this.noteShareImages?.chat;
        const documentPages = this.data.isDocument ? this.data.documentPages : undefined;
        const source = noteShareSources(this.data.content || {}, this.data.media || [], documentPages)[0];
        // WeChat can use this synchronous payload while the fitted image is still rendering.
        return ready || source || (documentPages ? '' : require('../../utils/shareImage').contentShareFallbackImage(timeline));
    },
    onShareAppMessage(event) {
        if (this.managementPreview)
            return {};
        const content = this.data.content, view = this.data.presentationView;
        if (!this.data.contentReady || !content || this.data.videoSharePreparing || this.data.videoShareUnavailable)
            return {};
        const imageUrl = this.noteShareImage(false);
        if (!imageUrl)
            return {};
        const mode = event?.target?.dataset?.shareMode;
        let ordinary = mode === 'plain' || this.options.untracked_share === '1';
        if (mode === 'tracked' || mode === 'prepared') {
            if (!this.readerShareAccount || this.readerShareAccount !== String(wx.getStorageSync('token') || '')) {
                this.invalidatePosterAvailability();
                ordinary = true;
            }
            else if (!tracking.consented?.())
                ordinary = true;
        }
        const plain = ordinary ? '&untracked_share=1' : '';
        const share = { title: nativeShareTitle(view && view.shareCopy, content.title), path: readerFriendPath(this.options) + plain, imageUrl };
        const images = this.noteShareImages;
        if (!images || images.chat)
            return share;
        const promise = new Promise(resolve => {
            const timeout = setTimeout(() => resolve(share), FRIEND_SHARE_IMAGE_WAIT_MS);
            void images.chatPending.then(imageUrl => {
                clearTimeout(timeout);
                resolve(imageUrl ? { ...share, imageUrl } : share);
            });
        });
        return { ...share, promise };
    },
    onShareTimeline() { return this.managementPreview ? {} : this.timelineShareValue(); },
    // 与 onShareTimeline 同源取值：预热使用同一份分享参数。
    timelineShareValue() {
        const content = this.data.content, view = this.data.presentationView;
        if (!this.data.contentReady || !content || this.data.isDocument || this.data.videoSharePreparing || this.data.videoShareUnavailable)
            return {};
        const plain = String(this.options.untracked_share || '') === '1' ? '&untracked_share=1' : '';
        return { title: nativeShareTitle(view && view.momentsCopy, content.title), query: 'content_id=' + encodeURIComponent(this.options.content_id || '') + '&content_version=' + encodeURIComponent(this.options.content_version || '') + plain, imageUrl: this.noteShareImage(true) };
    },
    // B14: 生成分享海报——封面+标题+小程序码 canvas 合成保存相册
    async generatePoster() {
        if (this.data.posterBusy || !this.posterAccessCurrent())
            return;
        const content = this.data.content;
        if (!this.data.contentReady || !content)
            return;
        const proof = this.posterCapability, token = String(wx.getStorageSync('token') || ''), contentID = String(this.options.content_id || ''), version = String(this.options.content_version || ''), operation = (this.posterOperation || 0) + 1;
        this.posterOperation = operation;
        const current = () => operation === this.posterOperation && this.posterCapability === proof && token === String(wx.getStorageSync('token') || '') && contentID === String(this.options.content_id || '') && version === String(this.options.content_version || '') && this.posterAccessCurrent();
        const download = (url, required) => new Promise((resolve, reject) => {
            const source = String(url || '');
            if (!source) {
                if (required)
                    reject(new Error('海报码地址无效'));
                else
                    resolve('');
                return;
            }
            if (!/^https?:\/\//.test(source)) {
                resolve(source);
                return;
            }
            wx.downloadFile({ url: source, timeout: 60000, success: res => { if (res.statusCode === 200 && res.tempFilePath)
                    resolve(res.tempFilePath);
                else if (required)
                    reject(new Error('海报码下载失败，请重试'));
                else
                    resolve(''); }, fail: () => { if (required)
                    reject(new Error('海报码下载失败，请重试'));
                else
                    resolve(''); } });
        });
        this.setData({ posterBusy: true });
        try {
            const api = require('../../utils/phase3-api');
            const result = await api.request('/api/v1/miniprogram/workbench/content-poster', 'GET', {}, { content_id: contentID, content_version: version });
            if (!current())
                return;
            const posterURL = String(result && result.poster_url || '');
            if (!posterURL)
                throw new Error('海报码生成失败');
            const [coverPath, qrPath] = await Promise.all([
                download(content && content.cover && content.cover.url, false),
                download(posterURL, true),
            ]);
            if (!current())
                return;
            const canvas = await new Promise(resolve => { wx.createSelectorQuery().in(this).select('#posterCanvas').fields({ node: true, size: true }, res => resolve(res && res.node)).exec(); });
            if (!current())
                return;
            if (!canvas)
                throw new Error('画布不可用');
            const ctx = canvas.getContext('2d');
            const W = 750, H = 1000;
            canvas.width = W;
            canvas.height = H;
            // 背景
            ctx.fillStyle = '#fbfaf7';
            ctx.fillRect(0, 0, W, H);
            // 封面（上半区，保持比例）
            if (coverPath) {
                const img = canvas.createImage();
                await new Promise(resolve => { img.onload = resolve; img.onerror = resolve; img.src = coverPath; });
                if (!current())
                    return;
                if (img.width && img.height) {
                    const ratio = Math.min(W / img.width, (H * 0.5) / img.height);
                    const dw = img.width * ratio, dh = img.height * ratio;
                    ctx.drawImage(img, (W - dw) / 2, 40, dw, dh);
                }
                else {
                    ctx.fillStyle = '#eee9e2';
                    ctx.fillRect(40, 40, W - 80, H * 0.5);
                }
            }
            else {
                ctx.fillStyle = '#eee9e2';
                ctx.fillRect(40, 40, W - 80, H * 0.5);
            }
            // 标题（中部）
            ctx.fillStyle = '#2b211b';
            ctx.font = 'bold 36px sans-serif';
            ctx.textAlign = 'center';
            const title = String(content.title || '分享内容').slice(0, 24);
            ctx.fillText(title, W / 2, H * 0.58, W - 80);
            // 品牌行
            ctx.fillStyle = '#a87943';
            ctx.font = '28px sans-serif';
            ctx.fillText('甲第灵光 · 扫码查看完整内容', W / 2, H * 0.64);
            // 小程序码（底部居中）
            const qr = canvas.createImage();
            await new Promise((resolve, reject) => { qr.onload = resolve; qr.onerror = () => reject(new Error('海报码加载失败，请重试')); qr.src = qrPath; });
            if (!current())
                return;
            const qrSize = 280;
            ctx.drawImage(qr, (W - qrSize) / 2, H - qrSize - 80, qrSize, qrSize);
            // 导出保存
            const tempPath = await new Promise((resolve, reject) => { wx.canvasToTempFilePath({ canvas, success: res => resolve(res.tempFilePath), fail: reject }); });
            if (!current())
                return;
            await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath: tempPath, success: () => resolve(), fail: () => reject(new Error('保存失败，请授权相册')) }));
            if (current())
                wx.showToast({ title: '海报已保存到相册', icon: 'success' });
        }
        catch (error) {
            if (current())
                wx.showToast({ title: readerErrorMessage(error, '海报生成失败'), icon: 'none' });
        }
        finally {
            if (operation === this.posterOperation)
                this.setData({ posterBusy: false });
        }
    }
});
