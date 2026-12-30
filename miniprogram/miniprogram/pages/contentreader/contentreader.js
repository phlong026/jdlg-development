'use strict';
const tracking = require('../../utils/tracking/index');
const trackingApi = require('../../utils/tracking/api');
const workbenchApi = require('../../utils/phase3-api');
const { createVideoTracker } = require('../../utils/tracking/video');
const { buildContentPresentation, inferContentPresentation, galleryChangePatch } = require('../../utils/content-presentation');
const { resolveProtectedMediaURL: resolveReaderMediaURL } = require('../../utils/protected-media');
const noteActions = require('../../utils/note-reader-actions');
const noteInteractions = require('../../utils/note-interactions');
const ROUTE = 'pages/contentreader/contentreader';
// 留出时间让跟踪层生成分享归因令牌。
const SHARE_COVER_DOWNLOAD_TIMEOUT_MS = 5000;
const VIDEO_SHARE_COVER_DOWNLOAD_TIMEOUT_MS = 17000;
const SHARE_COVER_LOCAL_START_MS = 250;
const READER_EXTRAS_WAIT_MS = 1200;
const INVALID_ENTRY_ERRORS = new Set(['团队笔记入口不完整', '团队笔记已改变', '扫码入口无效', '扫码内容不可访问', '内容入口不完整', '合集入口不完整', '合集作品已改变']);
const SUPPORTED_BODY_FORMATS = new Set(['', 'plain', 'plain_text', 'rich_text', 'article_v2', 'document_v1']);
function readerActionKey(options = {}) {
    const id = String(options.content_id || ''), version = Number(options.content_version);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
        return '';
    return JSON.stringify([id, version, options.collection_id, options.collection_version, options.item_position, options.untracked_share]);
}
function readerGateKey(options = {}) {
    return JSON.stringify([String(options.content_id || ''), Number(options.content_version), String(options.collection_id || ''), Number(options.collection_version) || 0, options.item_position === undefined ? -1 : Number(options.item_position)]);
}
function readerContentEntry(options, managementPreview) {
    const id = String(options.content_id || ''), version = Number(options.content_version);
    if (options.team_root_id !== undefined) {
        const root = String(options.team_root_id || ''), folder = String(options.team_folder_id || '');
        if (![root, folder, id].every(value => /^[A-Za-z0-9_-]{8,128}$/.test(value)) || !/^\d+$/.test(String(options.content_version ?? '')) || !Number.isSafeInteger(version))
            throw new Error('团队笔记入口不完整');
        return { id, version, inCollection: false, contentPath: '', readPath: '', team: { root, folder, id, version } };
    }
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
        throw new Error('内容入口不完整');
    const collectionID = options.collection_id, collectionVersion = Number(options.collection_version), position = Number(options.item_position);
    const inCollection = collectionID !== undefined || options.collection_version !== undefined || options.item_position !== undefined;
    const contentPath = '/contents/' + encodeURIComponent(id) + '/versions/' + version;
    let readPath = contentPath;
    if (inCollection) {
        if (!/^[A-Za-z0-9_-]{8,128}$/.test(collectionID || '') || !Number.isSafeInteger(collectionVersion) || collectionVersion < 1 || options.item_position === undefined || !Number.isSafeInteger(position) || position < 0)
            throw new Error('合集入口不完整');
        if (managementPreview)
            throw new Error('合集请从合集管理页预览');
        readPath = '/project-collections/' + encodeURIComponent(collectionID) + '/versions/' + collectionVersion + '/items/' + position + '/content';
    }
    return { id, version, inCollection, contentPath, readPath };
}
async function readFixedContent(entry, workbench) {
    // Both preview flags are URL inputs. Management reads must authorize the exact version.
    if (entry.team) {
        const { root, folder, id, version } = entry.team;
        const teamApi = require('../../utils/project-collections-api');
        const content = await teamApi.readTeamCollectionContent(root, folder, id, version);
        if (content?.content_id !== id || content.version !== version || content.requires_login !== true || content.type === 'document' || content.body_format === 'document_v1')
            throw new Error('团队笔记已改变');
        return content;
    }
    const content = workbench
        ? await workbenchApi.request(workbenchApi.WORKBENCH + entry.contentPath)
        : await trackingApi.request(entry.readPath, 'GET', {}, undefined, true);
    if (entry.inCollection && (content?.content_id !== entry.id || Number(content.version) !== entry.version))
        throw new Error('合集作品已改变');
    return content;
}
function isIncomingNativeNote(options, id, version) {
    if (/^[A-Za-z0-9_-]{8,128}$/.test(String(options.st || '')))
        return true;
    try {
        // Old cards may not carry a share attribution token. The exact native
        // launch target still identifies an incoming card, not a workbench preview.
        const launch = wx.getEnterOptionsSync?.();
        return !!launch && [1007, 1008, 1154, 1155].includes(launch.scene) && launch.path === ROUTE &&
            launch.query?.content_id === id && Number(launch.query?.content_version) === version;
    }
    catch (_) {
        return false;
    }
}
function readerFriendPath(options) {
    return '/' + ROUTE + '?content_id=' + encodeURIComponent(options.content_id || '') + '&content_version=' + encodeURIComponent(options.content_version || '');
}
function readerErrorFields(error) { return error !== null && (typeof error === 'object' || typeof error === 'function') ? error : {}; }
function readerRequiresLogin(error) { const details = readerErrorFields(error), status = Number(details.statusCode), code = Number(details.code), operation = String(details.operation || ''); const readerGET = /^\/contents\/[A-Za-z0-9_-]+\/versions\/[1-9]\d*$/.test(operation) || /^\/project-collections\/[A-Za-z0-9_-]+\/versions\/[1-9]\d*\/items\/\d+\/content$/.test(operation); return details.requiresLogin === true || status === 428 || code === 428 || readerGET && (status === 401 || code === 401); }
function gateReaderContent(page, key) { page.releaseDirectReaderPoster?.(); page.setData({ loading: false, error: '', content: null, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', contentReady: false }); page.requestContentReaderLogin?.(key); }
function readerErrorMessage(error, fallback) { const message = readerErrorFields(error).message; return typeof message === 'string' && message.length > 0 ? message : fallback; }
function clearsVerifiedContent(error) { const details = readerErrorFields(error), status = Number(details.statusCode); return [401, 403, 404, 410].includes(status) || [401, 403, 404, 410].includes(Number(details.code)) || details.code === 'MEDIA_IDENTITY_CHANGED' || INVALID_ENTRY_ERRORS.has(String(details.message || '')); }
function readerMediaRequiresLogin(error) {
    const details = readerErrorFields(error);
    return [401, 428].includes(Number(details.statusCode)) || [401, 428].includes(Number(details.code));
}
function clearReaderMediaAccess(page, error = '内容暂不可访问，可能已撤回或无权限。请重试。') {
    page.releaseDirectReaderPoster?.();
    if (page.teamEntry) {
        page.pausePlayers();
        page.clearTeamDownloads();
    }
    page.setData({ loading: false, content: null, media: [], articleBlocks: [], presentationView: null, contentReady: false, error,
        isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '',
        mediaErrors: {}, videoSharePreparing: false, videoShareUnavailable: false, videoStarted: {}, videoLoading: {} });
}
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
function galleryPreviewURL(source) {
    const origin = String(trackingApi.ORIGIN || ''), root = String(trackingApi.ROOT || '');
    if (!origin || !root || (!source.startsWith(origin + root + '/') && !source.startsWith(origin + workbenchApi.WORKBENCH + '/media/') && !source.startsWith(origin + '/api/v1/shared-image/')))
        return source;
    return source + (source.includes('?') ? '&' : '?') + 'variant=preview';
}
function signedReaderVariant(source, kind) {
    const origin = String(trackingApi.ORIGIN || '');
    const prefix = origin + '/api/v1/shared-' + kind + '/';
    if (!origin || !source.startsWith(prefix))
        return '';
    const query = source.indexOf('?');
    const path = query < 0 ? source : source.slice(0, query), ticket = path.slice(prefix.length);
    if (!/^[A-Za-z0-9_-]+$/.test(ticket))
        return '';
    // A mixed-version media replica must never mistake a poster for the MP4
    // or a lightweight preview for the whole image during a rolling release.
    return path + '/' + (kind === 'image' ? 'reader-preview' : 'reader-poster') + (query < 0 ? '' : source.slice(query));
}
function workbenchGallerySource(source, mediaID) {
    const origin = String(trackingApi.ORIGIN || '');
    if (!origin || !trackingApi.ROOT || source !== origin + trackingApi.ROOT + '/media/' + encodeURIComponent(mediaID))
        return source;
    return origin + workbenchApi.WORKBENCH + '/media/' + encodeURIComponent(mediaID);
}
function protectedGalleryImage(asset) {
    return asset.contextual_image || asset.signed_gallery_image;
}
// 让头像中心与微信真实胶囊对齐，只使用胶囊左侧的可用宽度。
function noteNavigation(screen) {
    const width = screen.windowWidth || 375;
    let menu;
    try {
        menu = wx.getMenuButtonBoundingClientRect?.();
    }
    catch { /* 桌面端及早期基础库没有胶囊，按系统状态栏保留空间。 */ }
    const valid = menu && menu.left > 0 && menu.left < width && menu.height > 0 && menu.top > 0;
    const center = valid && menu ? menu.top + menu.height / 2 : (screen.statusBarHeight || 20) + 24;
    const row = Math.max(44, Math.min(50, Math.round(width * 88 / 750)));
    const top = Math.max(0, Math.round(center - row / 2));
    return { top, row, height: top + row + 9, right: valid && menu ? Math.ceil(width - menu.left) + 8 : 104 };
}
function noteViewerAvatar() {
    const info = wx.getStorageSync?.('userInfo') || {};
    const avatar = String(info.avatar || info.avatarUrl || info.avatar_url || '');
    return avatar.startsWith('https://') ? avatar : '';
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
function downloadNoteShareCover(id, version, timeline, video = false, isCurrent = () => true, attempt = 0) {
    if (!isCurrent() || !trackingApi.ORIGIN || !trackingApi.ROOT || typeof wx.downloadFile !== 'function' || !/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isSafeInteger(version) || version < 1)
        return Promise.resolve('');
    const format = timeline ? 'timeline-cover' : 'chat-cover';
    const url = trackingApi.ORIGIN + trackingApi.ROOT + '/contents/' + id + '/versions/' + version + '/share-cover?format=' + format + (video ? '&defer=1' : '');
    return new Promise(resolve => wx.downloadFile({
        url, timeout: video ? VIDEO_SHARE_COVER_DOWNLOAD_TIMEOUT_MS : SHARE_COVER_DOWNLOAD_TIMEOUT_MS,
        success: result => {
            if (result.statusCode === 200) {
                resolve(result.tempFilePath || '');
                return;
            }
            if (video && result.statusCode === 202 && attempt < 3 && isCurrent()) {
                const response = result, headers = response.header || response.headers || {}, seconds = Number(headers['Retry-After'] || headers['retry-after']) || 1;
                const delay = Math.max([1000, 2000, 3000][attempt], Math.min(3000, seconds * 1000));
                setTimeout(() => void downloadNoteShareCover(id, version, timeline, true, isCurrent, attempt + 1).then(resolve), delay);
                return;
            }
            resolve('');
        },
        fail: () => resolve(''),
    })).catch(() => '');
}
function downloadDirectReaderPoster(url) {
    if (!url || typeof wx.downloadFile !== 'function')
        return Promise.resolve({});
    return new Promise((resolve, reject) => wx.downloadFile({ url: url + (url.includes('?') ? '&' : '?') + 'prebuilt=1', timeout: SHARE_COVER_DOWNLOAD_TIMEOUT_MS,
        success: result => {
            if (result.statusCode === 200) {
                resolve({ path: result.tempFilePath });
                return;
            }
            forgetDirectReaderPoster(result.tempFilePath);
            // Only the new route produces 204 after successful media authorization.
            if (result.statusCode === 204) {
                resolve({ confirmedEmpty: true });
                return;
            }
            if ([401, 403, 404, 410, 428].includes(result.statusCode)) {
                reject(Object.assign(new Error('封面访问已失效'), { statusCode: result.statusCode }));
                return;
            }
            resolve({});
        }, fail: () => { resolve({}); } }));
}
function forgetDirectReaderPoster(filePath) { if (filePath)
    wx.getFileSystemManager?.()?.unlink({ filePath, fail: () => { } }); }
function prepareNoteShareCover(server, render, deferLocal) {
    if (deferLocal || typeof wx.createOffscreenCanvas !== 'function')
        return server.then(image => image || render());
    return new Promise(resolve => {
        let local;
        const fit = () => local ?? (local = Promise.resolve().then(render));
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
    data: { ...noteActions.data, ...noteInteractions.data,
        noteNav: { top: 20, row: 44, height: 73, right: 104 }, videoCommentsOpen: false, commentAvatar: '', commentEmojis: ['😊', '👍', '❤️', '👏', '😍', '🤝', '🎉', '😁'],
        loading: true, error: '', content: null, contentReady: false, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, videoStarted: {}, videoLoading: {}, videoCanFollow: false, videoFollowed: false, videoFollowBusy: false, consentNotice: '', consentAvailable: false, consentChoicePending: false, consented: false, mediaErrors: {}, sourceOpen: false, webLinkBusy: false, posterBusy: false, posterAvailable: false, managementPreview: false, teamReader: false },
    onLoad(options) { this.namedViewOpen = null; this.entryGeneration = (this.entryGeneration || 0) + 1; this.hasShown = false; this.pageVisible = true; this.managementPreview = options?.team_root_id !== undefined || String(options && options.management_preview || '') === '1'; if (options?.team_root_id !== undefined)
        wx.hideShareMenu?.({ menus: ['shareAppMessage', 'shareTimeline'] }); this.entryAttributionAllowed = !this.managementPreview; this.options = options || {}; this.galleryLoaded = new Set(); this.players = {}; this.playerVisible = {}; this.observers = []; this.setData({ managementPreview: this.managementPreview }); this.loadContent(); },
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
    suspendDocument() {
        if (!this.data.isDocument || !this.data.contentReady)
            return;
        const content = this.data.content;
        this.documentResume = content?.content_id && content.version && this.data.documentPages.length
            ? { key: readerGateKey(this.options), account: this.readerRenderedAccount, id: content.content_id, version: content.version,
                pages: this.data.documentPages.slice(), scrollTop: this.documentScrollTop || 0 }
            : null;
        this.noteShareImages = null;
        this.loadSequence += 1;
        this.setData({ content: null, contentReady: false, presentationView: null, isDocument: false, documentPages: [], documentTitle: '',
            documentTotalPages: 0, documentHasMore: false, documentLoadingPage: false, documentPageError: '', loading: true });
    },
    onHide() { this.suspendDocument(); this.cancelReaderStartup(); this.closeSharedGallery(); if (this.pendingReaderAction?.account)
        this.pendingReaderAction = null; this.pendingGalleryShare = null; this.entryGeneration = (this.entryGeneration || 0) + 1; this.entryAttributionAllowed = false; this.pageVisible = false; this._noteOrganizationProof = null; this.setData({ webLinkBusy: false, noteMenuOpen: false, noteActionBusy: false, noteOrganizationOpen: false, noteOrganizationItems: [] }); if (this.invalidateNoteInteractions)
        this.invalidateNoteInteractions(); this.syncPlayerVisibility(); this.pausePlayers(); if (this.teamEntry) {
        this.loadSequence += 1;
        this.clearTeamDownloads();
        this.setData({ content: null, media: [], articleBlocks: [], presentationView: null, contentReady: false });
    } },
    onUnload() { this.documentResume = null; this.releaseDirectReaderPoster(); this.cancelReaderStartup(); this.closeSharedGallery(); this.clearTeamDownloads(); this.closeReaderConsultation?.(); this.pendingReaderAction = null; this.pendingGalleryShare = null; if (this.invalidateNoteInteractions)
        this.invalidateNoteInteractions(); if (this.stopObservingTracking)
        this.stopObservingTracking(); this.loadSequence = (this.loadSequence || 0) + 1; this.posterCapabilitySequence = (this.posterCapabilitySequence || 0) + 1; this.posterOperation = (this.posterOperation || 0) + 1; this.posterCapability = null; this.pageVisible = false; this.pausePlayers(); this.observers.forEach((observer) => observer.disconnect()); this.observers = []; },
    acceptExternalEntry(options) {
        this.closeSharedGallery();
        this.closeReaderConsultation?.();
        this.documentResume = null;
        this.documentScrollTop = 0;
        this.namedViewOpen = null;
        this.pendingReaderAction = null;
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
    async loadContent(trigger) {
        this.cancelReaderStartup();
        this.closeSharedGallery();
        this.clearTeamDownloads();
        const sequence = (this.loadSequence || 0) + 1;
        this.loadSequence = sequence;
        const savedDocument = this.documentResume;
        this.documentResume = null;
        const accountAtLoad = String(wx.getStorageSync?.('token') || '');
        let accountAtRead = accountAtLoad;
        this.pendingGalleryShare = null;
        const posterCapabilitySequence = this.invalidatePosterAvailability();
        this._noteOrganizationProof = null;
        this.setData({ noteMenuOpen: false, noteActionBusy: false, noteOrganizationOpen: false, noteOrganizationItems: [] });
        if (this.invalidateNoteInteractions)
            this.invalidateNoteInteractions();
        const entryGeneration = this.entryGeneration, entryValid = tracking.captureEntryValidity ? tracking.captureEntryValidity() : () => true;
        const quiet = this.data.contentReady === true && !!this.data.content && accountAtLoad === this.readerRenderedAccount;
        // A cover retry after a failed refresh must keep sharing blocked until
        // the fixed version is readable again for this account.
        const retryCover = trigger === 'retry-video-cover' && quiet;
        this.pausePlayers();
        this.fullscreenMedia = '';
        this.playingVideoSource = '';
        const playback = { videoFrameReady: false, videoCommentsOpen: false, commentComposerOpen: false, commentReplyId: '', commentReplyName: '', commentAvatar: '', videoStarted: {}, videoLoading: {}, videoCanFollow: false, videoFollowed: false, videoFollowBusy: false };
        this.setData(quiet ? { error: retryCover ? this.data.error : '', ...playback } : { loading: true, error: '', content: null, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, ...playback, contentReady: false });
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
            const trackingOptions = { ...this.options };
            const applyAttribution = this.boundEntryGeneration !== entryGeneration;
            this.boundEntryGeneration = entryGeneration;
            // Only a newly observed external entry may supply attribution. Ordinary
            // foreground content revalidation must not replay a revoked/consumed token.
            this.options = { ...this.options };
            delete this.options.st;
            delete this.options.ht;
            delete this.options.scene;
            const entry = readerContentEntry(this.options, !!this.managementPreview);
            const { id, version, inCollection, team } = entry;
            this.teamEntry = team;
            const configurationPromise = preview ? Promise.resolve({ enabled: false }) : tracking.refreshConfig();
            accountAtRead = String(wx.getStorageSync?.('token') || '');
            if (quiet && !this.isCurrentReaderLoad(sequence, accountAtLoad))
                return;
            const response = await readFixedContent(entry, preview);
            if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                return;
            const { protected_reader_access_confirmed: readConfirmed, protected_reader_account_id: readAccountID, ...content } = response || {};
            const gateKey = readerGateKey(this.options);
            if (!preview && content.requires_login === true) {
                if (accountAtLoad !== accountAtRead) {
                    gateReaderContent(this, gateKey);
                    return;
                }
                let confirmed = this.hasConfirmedContentReaderAccess?.(gateKey) === true;
                // Only a success response from the exact direct, protected version GET
                // can upgrade the active reader without replaying the page lifecycle.
                if (!team && !inCollection && readConfirmed === true) {
                    if (content.content_id !== id || content.version !== version || !Number.isSafeInteger(readAccountID) || readAccountID <= 0)
                        throw Object.assign(invalidContent('内容或查看身份暂未确认，请重试。'), { statusCode: 403 });
                    if (entryGeneration !== this.entryGeneration)
                        return;
                    const confirmedFromRead = this.confirmContentReaderAccessFromRead?.(gateKey, accountAtRead, readAccountID) === true;
                    // A first mismatch can be stale local profile data; the legacy gate may
                    // recheck it. A mismatch after that recheck cannot display this response.
                    if (!confirmedFromRead && confirmed)
                        throw Object.assign(invalidContent('查看身份暂未确认，请重试。'), { statusCode: 403 });
                    confirmed = confirmedFromRead;
                }
                if (!confirmed) {
                    gateReaderContent(this, gateKey);
                    return;
                }
            }
            if (content?.requires_login === true)
                delete trackingOptions.untracked_share;
            if (entryGeneration !== this.entryGeneration || this.entryAttributionAllowed === false || !entryValid()) {
                delete trackingOptions.st;
                delete trackingOptions.ht;
            }
            if (!this.managementPreview)
                tracking.resolvePageOptions(this, trackingOptions, applyAttribution);
            // A refresh or a return from a child is still the same card open. Keep its
            // original share after the transient inbound options have been consumed.
            let namedView = null;
            if (!preview && content.requires_login === true) {
                if (this.namedViewOpen?.account !== accountAtLoad || this.namedViewOpen.contentKey !== gateKey) {
                    this.namedViewOpen = { account: accountAtLoad, contentKey: gateKey, options: trackingOptions, generation: entryGeneration, renderedSequence: 0 };
                }
                namedView = this.namedViewOpen;
            }
            const window = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
            const kind = inferContentPresentation(content);
            const gallery = kind === 'gallery';
            const sourceMedia = (content.media || []).filter((asset) => ['image', 'video'].includes(asset.kind));
            const teamArticle = !!team && kind === 'article';
            const readerLightID = !preview && !inCollection && !team && content.requires_login === true ? content.reader_preview_media_id : '';
            const readerArticle = kind === 'article' && !!readerLightID && content.body_format !== 'document_v1';
            const isDocument = content.type === 'document' && content.body_format === 'document_v1';
            const deferMedia = teamArticle || readerArticle || !gallery && !isDocument && sourceMedia.length > 0;
            if (!gallery && !deferMedia && !isDocument) {
                const configuration = await configurationPromise;
                if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                    return;
                this.applyReaderConfiguration(configuration, sequence);
            }
            const authorizedImage = !preview && content.requires_login === true;
            const contextualImage = inCollection && authorizedImage;
            const resolveImage = async (mediaID, source, small = false) => {
                if (team)
                    return this.downloadTeamReaderFile(mediaID, 'preview');
                if (contextualImage || preview && small && workbenchGallerySource(source, mediaID) !== source) {
                    const scoped = preview ? workbenchGallerySource(source, mediaID) : source;
                    return resolveReaderMediaURL(small ? galleryPreviewURL(scoped) : scoped, true);
                }
                if (authorizedImage) {
                    const signed = await trackingApi.signedMediaURL?.(mediaID) || '';
                    return small ? (mediaID === readerLightID ? signedReaderVariant(signed, 'image') || galleryPreviewURL(signed) : galleryPreviewURL(signed)) : signed;
                }
                return source ? await resolveReaderMediaURL(small ? galleryPreviewURL(source) : source) : '';
            };
            // The same image can be both the cover and a body block. Never retain an
            // authorization across a new read, a media source change or a different size.
            const previewReads = new Map();
            const imageURL = (mediaID, source, small = false) => {
                if (!small || !mediaID)
                    return resolveImage(mediaID, source, small);
                const key = JSON.stringify([mediaID, source]);
                const current = previewReads.get(key);
                if (current)
                    return current;
                const pending = resolveImage(mediaID, source, true);
                previewReads.set(key, pending);
                return pending;
            };
            const cover = content.cover;
            const coverSource = cover?.url ? trackingApi.mediaURL(cover.url) : '';
            const resolveCover = async () => {
                if (team && kind === 'video') {
                    try {
                        return { ...cover, url: await this.downloadTeamReaderFile('', 'cover') };
                    }
                    catch (error) {
                        if (readerMediaRequiresLogin(error) || Number(readerErrorFields(error).statusCode) === 403 || readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED')
                            throw error;
                        return cover ? { ...cover, url: '' } : undefined;
                    }
                }
                if (!cover || team)
                    return undefined;
                if (gallery && (authorizedImage || preview))
                    return { ...cover, url: '', signed_gallery_image: authorizedImage && !contextualImage };
                try {
                    const id = cover.media_id || cover.id;
                    const url = gallery ? galleryPreviewURL(coverSource) : await imageURL(id, coverSource, deferMedia);
                    return { ...cover, url: url || '' };
                }
                catch (error) {
                    if (readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED' || authorizedImage && (clearsVerifiedContent(error) || readerMediaRequiresLogin(error)))
                        throw error;
                    return { ...cover, url: '' };
                }
            };
            if (cover)
                content.cover = deferMedia || isDocument ? { ...cover, url: '' } : await resolveCover();
            if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                return;
            const resolveAsset = async (asset) => {
                const source = trackingApi.mediaURL(asset.url);
                if (!team && !/^https:\/\//.test(source || ''))
                    return { ...asset, url: '', preview_error: '素材地址不可用' };
                if (gallery && asset.kind === 'image') {
                    if (team)
                        return { ...asset, url: '', contextual_image: true, reader_url: '' };
                    if (contextualImage || preview)
                        return { ...asset, url: '', original_url: preview ? workbenchGallerySource(source, asset.media_id) : source, contextual_image: true, reader_url: '' };
                    if (authorizedImage)
                        return { ...asset, url: '', signed_gallery_image: true, reader_light_preview: asset.media_id === readerLightID, reader_url: '' };
                    return { ...asset, url: galleryPreviewURL(source), original_url: source, reader_url: '' };
                }
                try {
                    const url = asset.kind === 'image' ? await imageURL(asset.media_id, source, deferMedia) : await resolveReaderMediaURL(source);
                    // Only an authenticated download returns a local file.
                    const original = deferMedia && asset.kind === 'image' ? {
                        deferred_image: true, original_url: preview ? workbenchGallerySource(source, asset.media_id) : source,
                        contextual_image: contextualImage || preview, signed_gallery_image: authorizedImage && !contextualImage,
                    } : {};
                    return { ...asset, ...original, reader_light_preview: asset.media_id === readerLightID, url: url || '', local_path: url && !/^https:\/\//.test(url) ? url : undefined };
                }
                catch (error) {
                    if (readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED' || authorizedImage && (readerMediaRequiresLogin(error) || clearsVerifiedContent(error)) || team && (readerMediaRequiresLogin(error) || Number(readerErrorFields(error).statusCode) === 403))
                        throw error;
                    return { ...asset, url: '', preview_error: '素材加载失败' };
                }
            };
            const directProtectedVideo = !preview && !team && !inCollection && content.requires_login === true && kind === 'video';
            const media = deferMedia ? sourceMedia.map(asset => asset.kind === 'video'
                ? { ...asset, url: '', playback_source: directProtectedVideo ? 'tap-to-play' : team ? asset.url : trackingApi.mediaURL(asset.url) }
                : { ...asset, url: '', deferred_image: true, reader_light_preview: asset.media_id === readerLightID }) : await Promise.all(sourceMedia.map(resolveAsset));
            if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                return;
            let documentTitle = '', documentTotalPages = 0, documentPages = [], restoreTop = 0;
            if (isDocument) {
                if (content.content_id !== id || content.version !== version)
                    throw Object.assign(invalidContent('文档版本已失效'), { statusCode: 404 });
                const returning = savedDocument && savedDocument.key === gateKey && savedDocument.id === id && savedDocument.version === version &&
                    savedDocument.account === accountAtLoad && accountAtLoad === accountAtRead;
                const resume = returning || quiet && this.data.isDocument && this.data.content?.content_id === id && this.data.content?.version === version && this.data.documentPages.length;
                const first = !resume && trackingApi.getDocumentFirstPage ? await trackingApi.getDocumentFirstPage(id, version) : null;
                if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                    return;
                const metadata = first?.metadata || await trackingApi.getDocumentPreview(id, version);
                if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                    return;
                documentTitle = String(metadata?.title || content.title || '文档');
                documentTotalPages = Math.max(0, Number(metadata?.total_pages || 0));
                if (!Number.isSafeInteger(documentTotalPages) || documentTotalPages < 1)
                    throw invalidContent('该文档暂时没有可阅读的页面。');
                if (resume) {
                    documentPages = (returning ? savedDocument.pages : this.data.documentPages).slice(0, documentTotalPages);
                    if (returning)
                        restoreTop = savedDocument.scrollTop;
                }
                else {
                    this.documentScrollTop = 0;
                    const localPath = first?.localPath || await trackingApi.downloadDocumentPreviewPage(id, version, 1);
                    if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                        return;
                    documentPages = [{ page: 1, local_path: localPath, error: '', width: metadata?.width, height: metadata?.height }];
                }
            }
            const presentationView = isDocument ? { kind: 'document', title: documentTitle, media: [] } : buildContentPresentation(content, media, window, presentationOptions(window, this.data.presentationView && this.data.presentationView.galleryIndex, false));
            const firstGalleryImage = presentationView.kind === 'gallery' ? presentationView.media[presentationView.galleryIndex || 0] : undefined;
            if (firstGalleryImage) {
                firstGalleryImage.reader_url = firstGalleryImage.url;
                const source = media.find((item) => item.media_id === firstGalleryImage.media_id);
                if (source)
                    source.reader_url = source.url;
                if (!this.managementPreview && this.pageVisible !== false)
                    this.pendingGalleryShare = { content, media: presentationView.media, sequence, inCollection };
            }
            assertUsableContent(content, presentationView);
            const articleBlocks = isDocument ? [] : presentationView.blocks;
            const mediaErrors = {};
            presentationView.media.filter((item) => item.preview_error || !item.url && !protectedGalleryImage(item) && !item.playback_source && !item.deferred_image).forEach((item) => { mediaErrors[item.errorKey] = item.preview_error || '素材暂不可用，请重试。'; });
            const cachedShareImages = this.noteShareImages;
            if (cachedShareImages?.key !== noteShareImageKey(this.options, content, presentationView.media, isDocument ? documentPages : undefined))
                this.noteShareImages = null;
            const primaryVideo = presentationView.kind === 'video' ? presentationView.media[0] : undefined;
            const frameKey = !this.managementPreview && primaryVideo && !coverSource && !noteShareSources(content, media).length
                ? this.videoShareFrameKey(primaryVideo) : '';
            // Direct protected video shares show a lightweight poster or a play
            // placeholder. An untouched card must not assign a playable MP4 URL.
            const posterFirst = !preview && !team && !inCollection && content.requires_login === true && !!primaryVideo;
            const preparedVideoPoster = !!(posterFirst && primaryVideo && !coverSource && content.reader_poster_prebuilt === true && content.reader_poster_video_id === primaryVideo.media_id);
            const videoSharePreparing = Boolean(frameKey && (preparedVideoPoster || !posterFirst && this.videoShareFrame?.key !== frameKey));
            const autoStart = !posterFirst && !preview && !quiet && primaryVideo?.playback_source && !contextualImage;
            const prioritizeIncoming = !preview && !quiet && !inCollection && content.requires_login === true && isIncomingNativeNote(resolvedOptions, id, version);
            if (!this.isCurrentReaderLoad(sequence, accountAtRead) || namedView && namedView !== this.namedViewOpen)
                return;
            this.readerRenderedAccount = accountAtRead;
            if (gallery) {
                this.galleryRequests = new Set();
                if (!quiet)
                    this.galleryLoaded = new Set();
            }
            const recordNamedView = () => {
                if (namedView && namedView === this.namedViewOpen && namedView.renderedSequence === sequence && this.isCurrentReaderLoad(sequence, accountAtRead)) {
                    tracking.recordRequiredView?.(this, namedView.options, namedView.generation);
                }
            };
            if (team)
                Object.assign(presentationView, { teamVideoProgress: {} });
            this.setNoteNavigationTone(presentationView.kind === 'video');
            this.setData({ noteNav: noteNavigation(window), commentAvatar: noteViewerAvatar(), content, media, articleBlocks, presentationView, isDocument, teamReader: !!team, documentTitle, documentTotalPages, documentPages, documentHasMore: isDocument && documentPages.length < documentTotalPages, documentLoadingPage: false, documentPageError: '', mediaErrors, videoSharePreparing, videoShareUnavailable: false, workbenchPreview, loading: false, error: '', contentReady: true }, () => {
                if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                    return;
                if (isDocument && restoreTop)
                    wx.pageScrollTo?.({ scrollTop: restoreTop, duration: 0 });
                if (prioritizeIncoming && firstGalleryImage)
                    this.beginReaderStartup(sequence, accountAtRead, 'image', firstGalleryImage.media_id);
                else if (prioritizeIncoming && preparedVideoPoster && primaryVideo)
                    this.beginReaderStartup(sequence, accountAtRead, 'image', primaryVideo.media_id);
                else if (prioritizeIncoming && autoStart && primaryVideo)
                    this.beginReaderStartup(sequence, accountAtRead, 'video', primaryVideo.media_id);
                if (firstGalleryImage && protectedGalleryImage(firstGalleryImage))
                    void this.loadProtectedGalleryImage(firstGalleryImage, sequence);
                if (preparedVideoPoster && primaryVideo)
                    void this.loadDirectReaderPoster(primaryVideo, sequence, accountAtRead, frameKey);
                if (autoStart && primaryVideo)
                    void this.loadReaderVideo(primaryVideo);
                if (deferMedia)
                    void this.hydrateReaderImages(sourceMedia, resolveCover, resolveAsset, sequence, accountAtRead, inCollection, !!frameKey, teamArticle);
                if (gallery || deferMedia || isDocument) {
                    const applyConfiguration = (configuration) => {
                        if (this.isCurrentReaderLoad(sequence, accountAtRead))
                            this.applyReaderConfiguration(configuration, sequence);
                    };
                    void configurationPromise.then(applyConfiguration, () => applyConfiguration({ configError: true })).then(recordNamedView);
                }
                if (team) {
                    void this.loadNoteInteractions?.();
                    return;
                }
                if (this.managementPreview)
                    return;
                if (namedView) {
                    if (namedView !== this.namedViewOpen || accountAtLoad !== String(wx.getStorageSync?.('token') || ''))
                        return;
                    namedView.renderedSequence = sequence;
                    if (!gallery && !deferMedia && !isDocument)
                        recordNamedView();
                }
                this.observePlayers();
                this.afterReaderStartup(sequence, () => {
                    if (frameKey && primaryVideo && !posterFirst)
                        void this.prepareVideoShareFrame(frameKey, primaryVideo, sequence, inCollection, retryCover);
                    else if (firstGalleryImage) {
                        if (!firstGalleryImage.reader_url && !protectedGalleryImage(firstGalleryImage))
                            this.startGalleryShare();
                    }
                    else if (!deferMedia && (typeof wx.downloadFile === 'function' || typeof wx.createOffscreenCanvas === 'function'))
                        void this.prepareNoteShareImages(content, presentationView.media, sequence, inCollection);
                    void this.refreshPosterAvailability(content, sequence, posterCapabilitySequence);
                    if (presentationView.kind === 'video' || presentationView.kind === 'gallery')
                        this.refreshVideoAuthorFollow(sequence);
                });
                if (this.pendingReaderAction?.kind === 'consult')
                    this.resumeReaderAction();
                const loadInteractions = () => {
                    if (!isDocument && wx.nextTick)
                        wx.nextTick(async () => {
                            if (!this.isCurrentReaderLoad(sequence, accountAtRead) || !this.loadNoteInteractions)
                                return;
                            await this.loadNoteInteractions();
                            if (sequence === this.loadSequence && this.pendingReaderAction?.kind === 'favorite')
                                this.resumeReaderAction();
                        });
                };
                if (this.pendingReaderAction?.kind === 'favorite')
                    loadInteractions();
                else
                    this.afterReaderStartup(sequence, loadInteractions);
            });
        }
        catch (error) {
            if (!this.isCurrentReaderLoad(sequence, accountAtRead))
                return;
            if (!this.managementPreview && (readerRequiresLogin(error) || readerMediaRequiresLogin(error))) {
                gateReaderContent(this, readerGateKey(this.options));
                return;
            }
            if (this.pendingReaderAction?.account)
                this.pendingReaderAction = null;
            if (quiet && !clearsVerifiedContent(error)) {
                const videoShareUnavailable = this.data.videoSharePreparing || this.data.videoShareUnavailable;
                this.setData({ loading: false, videoSharePreparing: false, videoShareUnavailable, error: refreshErrorMessage(error) });
                return;
            }
            const details = readerErrorFields(error);
            this.setData({ loading: false, content: null, media: [], articleBlocks: [], presentationView: null, isDocument: false, documentTitle: '', documentTotalPages: 0, documentPages: [], documentHasMore: false, documentLoadingPage: false, documentPageError: '', videoSharePreparing: false, videoShareUnavailable: false, contentReady: false, error: details.code === 'CONTENT_INVALID' && typeof details.message === 'string' ? details.message : '内容暂不可访问，可能已撤回或无权限。请重试。' });
        }
    },
    isCurrentReaderLoad(sequence, account) {
        if (sequence !== this.loadSequence || this.pageVisible === false)
            return false;
        if (account === String(wx.getStorageSync?.('token') || ''))
            return true;
        // setData can already contain the old note before its native render
        // callback runs. A stale success or failure must not leave it mounted.
        const error = '账号已切换，请重试。';
        if (this.data.content?.requires_login === true && this.readerRenderedAccount === account) {
            this.loadSequence += 1;
            this.readerRenderedAccount = undefined;
            this.namedViewOpen = null;
            this.pendingReaderAction = null;
            this.pendingGalleryShare = null;
            this.noteShareImages = null;
            this.videoShareFrame = null;
            this.cancelReaderStartup();
            this.closeSharedGallery();
            this.closeReaderConsultation?.();
            this.invalidatePosterAvailability();
            if (!this.teamEntry)
                this.pausePlayers();
            this.invalidateNoteInteractions?.();
            this.setData({ ...noteActions.data, ...noteInteractions.data, sourceOpen: false, webLinkBusy: false, videoCanFollow: false, videoFollowed: false, videoFollowBusy: false });
            clearReaderMediaAccess(this, error);
        }
        else if (this.data.contentReady && this.data.videoSharePreparing && this.readerRenderedAccount === account) {
            // A public note may stay visible, but its pending cover belongs to the old account.
            this.noteShareImages = null;
            this.videoShareFrame = null;
            this.setData({ videoSharePreparing: false, videoShareUnavailable: true, error });
        }
        else if (this.data.loading && !this.data.contentReady)
            this.setData({ loading: false, error });
        return false;
    },
    beginReaderStartup(sequence, account, kind, mediaID) {
        // Keep authorization, layout and visit recording on their existing path;
        // give the first preview or video bytes a head start over optional work.
        const startup = { sequence, account, kind, mediaID, callbacks: [] };
        this.readerStartup = startup;
        startup.timer = setTimeout(() => this.releaseReaderStartup(startup), READER_EXTRAS_WAIT_MS);
    },
    cancelReaderStartup() {
        const startup = this.readerStartup;
        this.readerStartup = undefined;
        if (startup?.timer !== undefined)
            clearTimeout(startup.timer);
    },
    releaseReaderStartup(startup) {
        if (this.readerStartup !== startup)
            return;
        this.cancelReaderStartup();
        if (startup.sequence !== this.loadSequence || this.pageVisible === false || !this.data.contentReady ||
            startup.account !== String(wx.getStorageSync?.('token') || ''))
            return;
        for (const task of startup.callbacks)
            task();
    },
    finishReaderStartup(kind, mediaID) {
        const startup = this.readerStartup;
        if (startup?.kind === kind && startup.mediaID === mediaID)
            this.releaseReaderStartup(startup);
    },
    afterReaderStartup(sequence, task) {
        if (sequence !== this.loadSequence || this.pageVisible === false || !this.data.contentReady)
            return;
        const startup = this.readerStartup;
        if (startup?.sequence === sequence)
            startup.callbacks.push(task);
        else
            task();
    },
    async hydrateReaderImages(sourceMedia, resolveCover, resolveAsset, sequence, account, inCollection, videoFrame, teamArticle = false) {
        const current = () => this.data.contentReady && this.isCurrentReaderLoad(sequence, account);
        const fail = (error) => {
            if (!current())
                return;
            if (this.teamEntry)
                void this.handleGalleryMediaError(error, current);
            else if (readerMediaRequiresLogin(error))
                gateReaderContent(this, readerGateKey(this.options));
            else if (clearsVerifiedContent(error))
                clearReaderMediaAccess(this);
        };
        const redraw = () => { if (current())
            this.rebuildPresentation(0); };
        const images = sourceMedia.filter(asset => asset.kind === 'image');
        const article = this.data.presentationView?.kind === 'article';
        const plainBlocks = article && !this.data.articleBlocks.some((block) => block.kind === 'layout' || block.inlineLayout);
        // Imported asset order is not necessarily the order in which the reader sees the photos.
        if (article) {
            const order = new Map();
            for (const asset of this.renderedMedia())
                if (asset.kind === 'image' && !order.has(asset.media_id))
                    order.set(asset.media_id, order.size);
            images.sort((a, b) => (order.get(a.media_id) ?? order.size) - (order.get(b.media_id) ?? order.size));
        }
        const lightID = !teamArticle && this.data.content?.reader_preview_media_id;
        const lightIndex = lightID ? images.findIndex(asset => asset.media_id === lightID) : -1;
        if (lightIndex > 0)
            images.unshift(...images.splice(lightIndex, 1));
        const firstImage = images[0]?.media_id;
        let firstImageSettled = !firstImage, coverSettled = false, shareStarted = false;
        const share = () => {
            if (!shareStarted && current() && !this.managementPreview && !videoFrame && (this.data.content?.cover?.url || coverSettled && firstImageSettled) && (typeof wx.downloadFile === 'function' || typeof wx.createOffscreenCanvas === 'function')) {
                shareStarted = true;
                this.afterReaderStartup(sequence, () => { if (current())
                    void this.prepareNoteShareImages(this.data.content, this.renderedMedia(), sequence, inCollection); });
            }
        };
        const cover = resolveCover().then(cover => {
            coverSettled = true;
            if (cover && current()) {
                if (article)
                    this.setData({ 'content.cover': cover, 'presentationView.poster': cover.url || '', 'presentationView.nativePoster': cover.url?.startsWith('https://') ? cover.url : '' });
                else
                    this.setData({ content: { ...this.data.content, cover } }, redraw);
            }
            share();
        }, fail);
        const next = async (limit = images.length) => {
            while (current() && images.length && limit > 0) {
                limit -= 1;
                const asset = images.shift();
                try {
                    const ready = await resolveAsset(asset);
                    if (!current())
                        return;
                    if (plainBlocks && ready.url && !ready.preview_error)
                        this.patchArticleImage(ready);
                    else {
                        const media = this.data.media.map((item) => item.media_id === ready.media_id ? ready : item);
                        const mediaErrors = { ...this.data.mediaErrors };
                        const visible = this.renderedMedia().find((item) => item.media_id === ready.media_id);
                        if (visible && ready.preview_error)
                            mediaErrors[visible.errorKey] = ready.preview_error;
                        this.setData({ media, mediaErrors }, redraw);
                    }
                    if (ready.media_id === firstImage) {
                        firstImageSettled = true;
                        share();
                    }
                }
                catch (error) {
                    fail(error);
                }
            }
        };
        if (teamArticle) {
            // Render the text and first image immediately, then hydrate the rest once the reader scrolls.
            const first = next(1);
            // A native layout can place a background and its first foreground image together.
            const initialBackground = (this.data.articleBlocks || []).find((block) => block.kind === 'image' || block.regions?.some((region) => region.kind === 'background'))?.regions?.find((region) => region.kind === 'background');
            const backgroundIndex = initialBackground ? images.findIndex(asset => asset.media_id === initialBackground.media_id) : -1;
            if (backgroundIndex > 0)
                images.unshift(...images.splice(backgroundIndex, 1));
            const background = backgroundIndex >= 0 ? next(1) : Promise.resolve();
            this.resumeTeamArticle = () => {
                this.resumeTeamArticle = null;
                void Promise.all([first, background]).then(() => Promise.all([next(), next()]));
            };
            await Promise.all([cover, first, background]);
        }
        else if (this.readerStartup?.sequence === sequence && this.readerStartup.kind === 'video') {
            // The video poster is useful immediately; additional images are not.
            this.afterReaderStartup(sequence, () => { void Promise.all([next(), next()]); });
            await cover;
        }
        else {
            // Keep slow image authorizations from crowding the first playable video.
            await Promise.all([cover, next(), next()]);
        }
    },
    patchArticleImage(ready) {
        // Simple article blocks already carry their own display size, caption and
        // interaction keys. A layout background instead needs a full layout render.
        const patch = {};
        const update = (items, path) => {
            items.forEach((item, i) => {
                if (item.kind !== 'image' || item.media_id !== ready.media_id)
                    return;
                const target = path + '[' + i + ']';
                if (path === 'media') {
                    patch[target] = ready;
                    return;
                }
                for (const field of ['url', 'original_url', 'local_path', 'contextual_image', 'signed_gallery_image', 'reader_light_preview', 'deferred_image']) {
                    if (ready[field] !== undefined && ready[field] !== item[field])
                        patch[target + '.' + field] = ready[field];
                }
            });
        };
        update(this.data.media, 'media');
        update(this.renderedMedia(), 'presentationView.media');
        update(this.data.articleBlocks, 'presentationView.blocks');
        update(this.data.articleBlocks, 'articleBlocks');
        this.setData(patch);
    },
    handleDocumentAccessFailure(error) {
        const login = readerRequiresLogin(error) || readerMediaRequiresLogin(error);
        if (!login && !clearsVerifiedContent(error))
            return false;
        this.noteShareImages = null;
        if (login && !this.managementPreview)
            gateReaderContent(this, readerGateKey(this.options));
        else
            clearReaderMediaAccess(this);
        return true;
    },
    async loadNextDocumentPage() {
        if (this.pageVisible === false || !this.data.isDocument || !this.data.contentReady || this.data.documentLoadingPage || !this.data.documentHasMore)
            return;
        const sequence = this.loadSequence, account = this.readerRenderedAccount, id = String(this.options.content_id || ''), version = Number(this.options.content_version), page = this.data.documentPages.length + 1;
        this.setData({ documentLoadingPage: true, documentPageError: '' });
        try {
            const localPath = await trackingApi.downloadDocumentPreviewPage(id, version, page);
            if (!this.isCurrentReaderLoad(sequence, account) || !this.data.isDocument)
                return;
            const index = this.data.documentPages.length;
            this.setData({ ['documentPages[' + index + ']']: { page, local_path: localPath, error: '' }, documentHasMore: index + 1 < this.data.documentTotalPages, documentLoadingPage: false });
        }
        catch (error) {
            if (!this.isCurrentReaderLoad(sequence, account) || !this.data.isDocument)
                return;
            if (this.handleDocumentAccessFailure(error))
                return;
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
    documentImageLoaded(event) {
        const index = Number(event.currentTarget.dataset.page) - 1;
        const page = this.data.documentPages[index];
        if (!page || page.width || page.local_path !== event.currentTarget.dataset.src || !this.isCurrentReaderLoad(this.loadSequence, this.readerRenderedAccount))
            return;
        this.setData({ ['documentPages[' + index + '].width']: event.detail.width, ['documentPages[' + index + '].height']: event.detail.height });
    },
    documentImageError(event) {
        const index = Number(event.currentTarget.dataset.page) - 1;
        if (this.pageVisible && this.data.documentPages[index]?.local_path === event.currentTarget.dataset.src) {
            this.setData({ ['documentPages[' + index + '].error']: '图片加载失败' });
        }
    },
    async retryDocumentImage(event) {
        const index = Number(event.currentTarget.dataset.page) - 1;
        const sequence = this.loadSequence, account = this.readerRenderedAccount;
        if (!this.data.documentPages[index]?.error || this.data.documentLoadingPage || !this.isCurrentReaderLoad(sequence, account))
            return;
        this.setData({ documentLoadingPage: true });
        try {
            const path = await trackingApi.downloadDocumentPreviewPage(this.options.content_id, Number(this.options.content_version), index + 1);
            if (this.isCurrentReaderLoad(sequence, account))
                this.setData({ ['documentPages[' + index + ']']: { ...this.data.documentPages[index], local_path: path, error: '' } });
        }
        catch (error) {
            if (!this.isCurrentReaderLoad(sequence, account))
                return;
            if (this.handleDocumentAccessFailure(error))
                return;
            wx.showToast({ title: '该页加载失败，请重试', icon: 'none' });
        }
        finally {
            if (this.isCurrentReaderLoad(sequence, account))
                this.setData({ documentLoadingPage: false });
        }
    },
    retryDocumentPage() { return this.loadNextDocumentPage(); },
    onReachBottom() { if (this.data.isDocument)
        return this.loadNextDocumentPage(); },
    loadMoreNoteComments() { return this.loadNoteInteractions(true); },
    setNoteNavigationTone(dark) {
        wx.setNavigationBarColor?.({ frontColor: dark ? '#ffffff' : '#000000', backgroundColor: dark ? '#101010' : '#ffffff' });
    },
    noteBack() {
        if (this.data.commentComposerOpen) {
            this.closeCommentComposer();
            return;
        }
        if (this.data.videoCommentsOpen) {
            this.closeVideoComments();
            return;
        }
        wx.navigateBack({ fail: () => wx.switchTab({ url: '/pages/index/index' }) });
    },
    scrollToNoteComments() {
        if (this.data.presentationView?.kind === 'video') {
            if (this.managementPreview && !this.data.teamReader)
                return;
            this.setData({ videoCommentsOpen: true, noteMenuOpen: false });
            return;
        }
        wx.pageScrollTo({ selector: '#note-comments', offsetTop: this.data.presentationView?.kind === 'gallery' ? -this.data.noteNav.height : 0,
            duration: 200, fail: () => wx.showToast({ title: '请向下查看评论', icon: 'none' }) });
    },
    openNoteInput() {
        if (!wx.getStorageSync('token')) {
            wx.navigateTo({ url: '/pages/login/login' });
            return;
        }
        if (this.data.presentationView?.kind === 'video')
            this.scrollToNoteComments();
        this.openCommentComposer();
    },
    closeVideoComments() {
        if (this.data.commentSubmitting)
            return;
        this.setData({ videoCommentsOpen: false, commentComposerOpen: false, commentReplyId: '', commentReplyName: '' });
    },
    noteSheetTouchStart(event) {
        this.sheetStartY = event.touches[0]?.clientY;
    },
    noteSheetTouchEnd(event) {
        const start = this.sheetStartY;
        this.sheetStartY = undefined;
        if (typeof start === 'number' && event.changedTouches[0]?.clientY - start > 48)
            this.closeVideoComments();
    },
    addCommentSymbol(event) {
        if (this.data.commentSubmitting)
            return;
        const symbol = String(event.currentTarget.dataset.symbol || '');
        if (!symbol || !this.data.commentEmojis.includes(symbol) && symbol !== '@')
            return;
        if (!this.data.commentComposerOpen)
            this.openNoteInput();
        if (this.data.commentComposerOpen)
            this.setCommentText({ detail: { value: (this.data.commentText || '') + symbol } });
    },
    renderedMedia() { return this.data.presentationView && Array.isArray(this.data.presentationView.media) ? this.data.presentationView.media : []; },
    applyReaderConfiguration(configuration, sequence) {
        if (sequence !== this.loadSequence)
            return;
        const consentAvailable = configuration.enabled === true && !!configuration.consent_version && !!configuration.privacy_notice;
        if (consentAvailable && !consentState().resolved)
            tracking.ensureDefaultConsent();
        const choice = consentState();
        const consentUnavailable = configuration.configError === true || configuration.enabled === true;
        this.setData({ consentNotice: configuration.privacy_notice || '', consentAvailable, consentUnavailable: consentUnavailable && !consentAvailable, consentChoicePending: consentAvailable && !choice.resolved, consented: choice.accepted });
    },
    startGalleryShare() {
        const pending = this.pendingGalleryShare;
        this.pendingGalleryShare = null;
        if (pending && (typeof wx.downloadFile === 'function' || typeof wx.createOffscreenCanvas === 'function')) {
            void this.prepareNoteShareImages(pending.content, this.renderedMedia(), pending.sequence, pending.inCollection);
        }
    },
    readerPresentationPatch(media, galleryIndex) {
        const window = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
        const presentationView = buildContentPresentation(this.data.content, media, window, presentationOptions(window, galleryIndex, this.data.presentationView?.descriptionExpanded));
        if (this.teamEntry)
            presentationView.teamVideoProgress = this.data.presentationView?.teamVideoProgress;
        return { presentationView, articleBlocks: presentationView.blocks };
    },
    rebuildPresentation(galleryIndex) {
        if (!this.data.content || this.data.isDocument)
            return;
        this.setData(this.readerPresentationPatch(this.data.media, galleryIndex));
    },
    toggleContentDescription() { if (!this.data.presentationView || this.data.presentationView.kind !== 'video')
        return; this.setData({ 'presentationView.descriptionExpanded': !this.data.presentationView.descriptionExpanded }); },
    galleryImagePatch(id, url) {
        // 正文可能重复引用同一素材，视图顺序也可能与源列表不同。
        const patch = {};
        const update = (item, path) => {
            if (item.media_id !== id)
                return;
            if (item.url !== url)
                patch[path + '.url'] = url;
            if (item.reader_url !== url)
                patch[path + '.reader_url'] = url;
        };
        this.data.media.forEach((item, i) => update(item, 'media[' + i + ']'));
        this.renderedMedia().forEach((item, i) => update(item, 'presentationView.media[' + i + ']'));
        return patch;
    },
    prepareGalleryNeighbors(index) {
        const view = this.data.presentationView, sequence = this.loadSequence;
        if (this.pageVisible === false || this.sharedGallerySession || !this.data.contentReady || !wx.getNetworkType ||
            this.managementPreview || this.data.workbenchPreview || this.data.content?.requires_login || view?.kind !== 'gallery')
            return;
        const patch = {};
        for (const i of [index - 1, index + 1]) {
            const photo = view.media[i];
            // 仅允许服务端明确区分了预览的公开图。未知外链可能就是原图。
            if (!photo || photo.reader_url || protectedGalleryImage(photo) || !photo.original_url || !photo.url ||
                photo.original_url === photo.url || galleryPreviewURL(photo.original_url) !== photo.url)
                continue;
            Object.assign(patch, this.galleryImagePatch(photo.media_id, photo.url));
        }
        if (!Object.keys(patch).length)
            return;
        wx.getNetworkType({ success: (network) => {
                if (network.networkType !== 'wifi' || network.weakNet || this.sharedGallerySession ||
                    !this.data.contentReady || this.data.presentationView !== view || view.galleryIndex !== index ||
                    !this.isCurrentReaderLoad(sequence, this.readerRenderedAccount))
                    return;
                this.setData(patch);
            } });
    },
    onContentGalleryChange(event) {
        const view = this.data.presentationView;
        const patch = galleryChangePatch(view, event.detail);
        if (!patch || this.pageVisible === false || !this.data.contentReady)
            return;
        const index = Number(event.detail.current), sequence = this.loadSequence;
        const selected = view.media[index];
        if (this.readerStartup?.kind === 'image') {
            this.readerStartup.mediaID = selected.media_id;
            if (this.galleryLoaded?.has(selected.media_id))
                this.finishReaderStartup('image', selected.media_id);
        }
        if (!selected.reader_url && selected.url)
            Object.assign(patch, this.galleryImagePatch(selected.media_id, selected.url));
        this.setData(patch);
        if (protectedGalleryImage(selected) && !selected.reader_url)
            void this.loadProtectedGalleryImage(selected, sequence);
        if (eventTracks(event))
            this.recordGalleryView();
        if (this.galleryLoaded?.has(selected.media_id))
            this.prepareGalleryNeighbors(index);
    },
    async loadProtectedGalleryImage(selected, sequence) {
        const account = this.readerRenderedAccount, requests = this.galleryRequests;
        const current = () => this.data.contentReady && this.isCurrentReaderLoad(sequence, account);
        if (!current() || requests.has(selected.media_id))
            return;
        requests.add(selected.media_id);
        try {
            let url = '';
            if (this.teamEntry)
                url = await this.downloadTeamReaderFile(selected.media_id, 'preview');
            else {
                const original = selected.signed_gallery_image ? await trackingApi.signedMediaURL(selected.media_id) : selected.original_url;
                if (!current())
                    return;
                if (!original)
                    throw new Error('图片加载失败');
                const display = (selected.reader_light_preview && signedReaderVariant(original, 'image')) || galleryPreviewURL(original);
                url = selected.contextual_image ? await resolveReaderMediaURL(display, true) : display;
            }
            if (!current())
                return;
            if (!url)
                throw new Error('图片加载失败');
            this.setData(this.galleryImagePatch(selected.media_id, url));
        }
        catch (error) {
            if (!current())
                return;
            if (await this.handleGalleryMediaError(error, current) || !current())
                return;
            this.setData({ ['mediaErrors.' + selected.errorKey]: '图片加载失败，请重试。' });
            if (this.renderedMedia()[this.data.presentationView.galleryIndex]?.media_id === selected.media_id) {
                this.finishReaderStartup('image', selected.media_id);
                this.startGalleryShare();
            }
        }
        finally {
            requests.delete(selected.media_id);
        }
    },
    onContentVideoMetadata(event) {
        if (event.type === 'load' && this.data.presentationView?.kind === 'gallery') {
            const id = String(event.currentTarget.dataset.mediaId || ''), view = this.data.presentationView;
            if (!id || this.pageVisible === false || !this.data.contentReady)
                return;
            this.galleryLoaded?.add(id);
            // 相邻图只登记加载状态。切到该图时再记录阅读，不递归预取。
            if (view.media[view.galleryIndex]?.media_id !== id)
                return;
            if (eventTracks(event))
                this.recordGalleryView();
            this.finishReaderStartup('image', id);
            if (this.pendingGalleryShare)
                this.startGalleryShare();
            this.prepareGalleryNeighbors(view.galleryIndex);
            return;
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
    onResize() { this.setData({ noteNav: noteNavigation(wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync()) }); this.rebuildPresentation(this.data.presentationView && this.data.presentationView.galleryIndex); },
    acceptTracking() { if (tracking.setConsent(true)) {
        this.setData({ consented: true, consentChoicePending: false });
    } },
    declineTracking() { this.entryGeneration = (this.entryGeneration || 0) + 1; this.entryAttributionAllowed = false; const saved = tracking.setConsent(false); this.setData({ consented: false, consentChoicePending: false, webLinkBusy: false, consentNotice: saved ? this.data.consentNotice : this.data.consentNotice + '（关闭暂未保存成功，本次会话已停止记录）' }); },
    async openTrackingSettings() { await tracking.showConsentChoices(this); const choice = consentState(); this.setData({ consented: choice.accepted, consentChoicePending: this.data.consentAvailable && !choice.resolved }); },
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
        if (media.inlineArticle || this.mainVideo()?.domId === media.domId) {
            const player = this.selectComponent?.('#' + media.domId);
            player?.pause();
        }
        else
            wx.createVideoContext(media.domId, this).pause();
    },
    pausePlayers() { (this.renderedMedia ? this.renderedMedia() : (this.data.media || [])).filter((media) => media.kind === 'video').forEach((media) => { this.pauseRenderedVideo(media); const p = this.players[media.playerKey || media.media_id]; if (p)
        p.state('paused'); }); },
    playContentVideo(event) {
        const { domId, playerKey } = event?.currentTarget?.dataset || {};
        if (!domId || !playerKey)
            return;
        const media = this.renderedMedia().find((item) => item.playerKey === playerKey);
        if (media?.playback_source && !media.url)
            return this.loadReaderVideo(media);
        this.startReaderPlayer(String(domId), String(playerKey));
    },
    startReaderPlayer(domId, playerKey, ready = {}) {
        const sequence = this.loadSequence;
        this.setData({ ...ready, videoStarted: { ...this.data.videoStarted, [String(playerKey)]: true } }, () => {
            if (sequence !== this.loadSequence || this.pageVisible === false)
                return;
            if (this.data.content?.requires_login === true && !this.isCurrentReaderLoad(sequence, this.readerRenderedAccount))
                return;
            const player = this.selectComponent?.('#' + domId);
            player?.play();
        });
    },
    clearTeamDownloads() {
        const downloads = this.teamDownloads;
        this.teamDownloads = null;
        this.resumeTeamArticle = null;
        if (!downloads)
            return;
        for (const task of downloads.tasks)
            task.abort?.();
        const { removeTempFile } = require('../../utils/project-collections-api');
        for (const path of downloads.files)
            removeTempFile(path);
    },
    downloadTeamReaderFile(mediaID, variant, videoKey) {
        const entry = this.teamEntry;
        const teamApi = require('../../utils/project-collections-api');
        const download = this.teamDownloads ?? (this.teamDownloads = {
            files: new Set(), tasks: new Set(), pending: new Map(),
        });
        const key = JSON.stringify([mediaID, variant]), existing = download.pending.get(key);
        if (existing)
            return existing;
        const account = String(wx.getStorageSync?.('token') || '');
        const current = () => this.teamDownloads === download && account === String(wx.getStorageSync?.('token') || '') && this.pageVisible !== false;
        let task;
        const onTask = (value) => {
            task = value;
            if (!task)
                return;
            download.tasks.add(task);
            if (videoKey)
                task.onProgressUpdate?.(event => {
                    if (!current())
                        return;
                    const label = event.progress + '%';
                    if (this.data.presentationView?.teamVideoProgress?.[videoKey] !== label)
                        this.setData({ ['presentationView.teamVideoProgress.' + videoKey]: label });
                });
        };
        const request = variant === 'cover'
            ? teamApi.downloadTeamCollectionCover(entry.root, entry.folder, entry.id, entry.version, onTask)
            : teamApi.downloadTeamCollectionMedia(entry.root, entry.folder, entry.id, entry.version, mediaID, variant, onTask, videoKey ? { kind: 'video' } : undefined);
        const pending = request.then((path) => {
            if (!current()) {
                teamApi.removeTempFile(path);
                throw new Error('团队素材已过期');
            }
            download.files.add(path);
            return path;
        }).catch((error) => { download.pending.delete(key); throw error; })
            .finally(() => { if (task)
            download.tasks.delete(task); });
        download.pending.set(key, pending);
        return pending;
    },
    async readerVideoURL(video) {
        // Older servers do not advertise scoped playback. A denial from a capable
        // server must never fall through to a raw file or a standalone note ticket.
        if (this.data.content?.collection_video_playback === true && this.data.content?.requires_login === true) {
            const entry = readerContentEntry(this.options, !!this.managementPreview);
            let playback;
            if (entry.team) {
                const { root, folder, id, version } = entry.team;
                playback = await require('../../utils/project-collections-api').getTeamCollectionVideoPlayback(root, folder, id, version, video.media_id);
            }
            else if (entry.inCollection) {
                const path = entry.readPath.slice(0, -'/content'.length) + '/media/' + encodeURIComponent(video.media_id) + '/playback';
                playback = await trackingApi.request(path, 'POST', {}, undefined, true);
            }
            else
                throw new Error('合集入口不完整');
            const url = String(playback?.url || '');
            const ticket = url.startsWith('/') ? String(trackingApi.ORIGIN || '') + url : url;
            if (!signedReaderVariant(ticket, 'video'))
                throw new Error('视频凭证无效');
            return ticket;
        }
        if (this.teamEntry)
            return this.downloadTeamReaderFile(video.media_id, 'original', video.playerKey || video.media_id);
        if (this.managementPreview || this.data.workbenchPreview)
            return (await workbenchApi.workbenchVideoPlayback(video.media_id)).url;
        const source = video.playback_source || '';
        const origin = String(trackingApi.ORIGIN || '');
        const protectedContent = this.data.content?.requires_login === true;
        if (this.options?.collection_id !== undefined)
            return resolveReaderMediaURL(source, protectedContent);
        if (protectedContent || origin && source.startsWith(origin + trackingApi.ROOT + '/media/')) {
            const ticket = await trackingApi.signedMediaURL(video.media_id);
            if (!ticket || origin && !ticket.startsWith(origin + '/api/v1/shared-video/'))
                throw new Error('视频凭证无效');
            return ticket;
        }
        return resolveReaderMediaURL(source);
    },
    releaseDirectReaderPoster() { forgetDirectReaderPoster(this.directVideoPoster?.path); this.directVideoPoster = null; },
    directReaderPosterPath(video, sequence, account) {
        const value = this.directVideoPoster;
        return value && value.sequence === sequence && value.account === account && value.mediaID === video.media_id ? value.path : '';
    },
    async loadDirectReaderPoster(video, sequence, account, frameKey = '') {
        const current = () => this.isCurrentReaderLoad(sequence, account) && this.data.contentReady && this.data.content?.reader_poster_prebuilt === true && this.data.content?.reader_poster_video_id === video.media_id;
        if (!current())
            return;
        try {
            const ticket = await trackingApi.signedMediaURL(video.media_id);
            if (!current())
                return;
            // Download only the authorized derivative; card crops reuse its ephemeral path.
            const { path: poster, confirmedEmpty } = await downloadDirectReaderPoster(signedReaderVariant(ticket || '', 'video'));
            if (!current()) {
                forgetDirectReaderPoster(poster);
                return;
            }
            this.setData({ videoSharePreparing: false, videoShareUnavailable: !poster && !confirmedEmpty });
            if (poster) {
                this.releaseDirectReaderPoster();
                this.directVideoPoster = { path: poster, sequence, account, mediaID: video.media_id };
                const media = this.data.media.map((item) => item.media_id === video.media_id ? { ...item, reader_poster: poster } : item);
                this.setData({ media }, () => {
                    if (!current())
                        return;
                    this.rebuildPresentation(0);
                    this.finishReaderStartup('image', video.media_id);
                    const share = () => { if (current() && frameKey)
                        void this.prepareVideoShareFrame(frameKey, video, sequence, false, false); };
                    if (wx.nextTick)
                        wx.nextTick(share);
                    else
                        share();
                });
                return;
            }
        }
        catch (error) {
            if (!current())
                return;
            if (readerMediaRequiresLogin(error)) {
                this.cancelReaderStartup();
                gateReaderContent(this, readerGateKey(this.options));
                return;
            }
            if (clearsVerifiedContent(error)) {
                this.cancelReaderStartup();
                clearReaderMediaAccess(this);
                return;
            }
            this.setData({ videoSharePreparing: false, videoShareUnavailable: true });
        }
        if (current())
            this.finishReaderStartup('image', video.media_id);
    },
    async loadReaderVideo(video) {
        const key = video.playerKey || video.media_id;
        if (this.data.videoLoading[key] || !this.data.contentReady || this.pageVisible === false)
            return;
        const sequence = this.loadSequence, account = String(wx.getStorageSync?.('token') || '');
        if (this.data.content?.requires_login === true && !this.isCurrentReaderLoad(sequence, this.readerRenderedAccount))
            return;
        const current = () => this.data.contentReady && this.isCurrentReaderLoad(sequence, account);
        this.setData({ videoLoading: { ...this.data.videoLoading, [key]: true }, mediaErrors: { ...this.data.mediaErrors, [video.errorKey]: '' } });
        try {
            const url = await this.readerVideoURL(video);
            if (!current())
                return;
            if (!url)
                throw new Error('视频地址不可用');
            // Reuse the already issued playback URL for the lightweight poster.
            // This is distinct from preparing an image for a new forward/share.
            const readerPoster = !this.teamEntry && !this.managementPreview && !this.data.workbenchPreview &&
                this.data.content?.requires_login === true && this.data.content?.reader_poster_video_id === video.media_id ? signedReaderVariant(url, 'video') : '';
            const media = this.data.media.map((item) => item.media_id === video.media_id ? { ...item, url, reader_poster: item.reader_poster || (item.playback_source === 'tap-to-play' ? '' : readerPoster), local_path: /^https:\/\//.test(url) ? undefined : url } : item);
            // Commit the new URL, visible player and autoplay state together. A separate
            // render callback here would add a full bridge round trip before playback.
            this.startReaderPlayer(video.domId, key, { media, ...this.readerPresentationPatch(media, 0),
                videoLoading: { ...this.data.videoLoading, [key]: false } });
        }
        catch (error) {
            if (!current())
                return;
            if (this.teamEntry && await this.handleGalleryMediaError(error, current))
                return;
            const protectedShare = !this.managementPreview && !this.data.workbenchPreview && this.data.content?.requires_login === true;
            if (protectedShare && readerMediaRequiresLogin(error)) {
                gateReaderContent(this, readerGateKey(this.options));
                return;
            }
            if (readerErrorFields(error).code === 'MEDIA_IDENTITY_CHANGED' || protectedShare && clearsVerifiedContent(error)) {
                clearReaderMediaAccess(this);
                return;
            }
            this.setData({ mediaErrors: { ...this.data.mediaErrors, [video.errorKey]: '视频加载失败，请重试。' } });
            this.finishReaderStartup('video', video.media_id);
        }
        finally {
            if (current() && this.data.videoLoading[key])
                this.setData({ videoLoading: { ...this.data.videoLoading, [key]: false } });
        }
    },
    mainVideo() {
        return this.data.presentationView?.kind === 'video' ? this.data.presentationView.media?.[0] : undefined;
    },
    videoDesignerID() {
        const view = this.data.presentationView;
        return view?.kind === 'video' || view?.kind === 'gallery' ? view.author?.designerID || '' : '';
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
            console.warn('[content-reader] 笔记作者关注请求失败', method, readerErrorFields(error).statusCode || 'unavailable');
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
            if (event.type === 'play' && this.pageVisible === false) {
                this.pauseRenderedVideo(primary);
                return;
            }
            if (event.type === 'play')
                this.playingVideoSource = primary.url;
            else if (event.type === 'pause' || event.type === 'error' || event.type === 'ended')
                this.playingVideoSource = '';
        }
        if (event.type === 'play' && key && !this.data.videoStarted[key])
            this.setData({ videoStarted: { ...this.data.videoStarted, [key]: true } });
        if (event.type === 'error') {
            const videoStarted = { ...this.data.videoStarted };
            delete videoStarted[key];
            const mediaID = data.mediaId || primary?.media_id;
            const failed = this.data.media.find(item => item.media_id === mediaID);
            if (this.teamDownloads && failed?.local_path) {
                this.teamDownloads.pending.delete(JSON.stringify([mediaID, 'original']));
                this.teamDownloads.files.delete(failed.local_path);
                require('../../utils/project-collections-api').removeTempFile(failed.local_path);
            }
            const media = this.data.media.map((item) => item.playback_source && item.media_id === mediaID ? { ...item, url: '', local_path: undefined } : item);
            this.setData({ media, videoStarted, videoFrameReady: false, ['mediaErrors.' + data.errorKey]: '视频源不可播放，请稍后重试。' }, () => this.rebuildPresentation(0));
            if (mediaID)
                this.finishReaderStartup('video', String(mediaID));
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
        if (!eventTracks(event))
            return;
        this.fullscreenMedia = event.detail.fullScreen ? key : '';
        this.syncPlayerVisibility();
    },
    videoProgress(event) {
        const { playerKey, mediaId, source } = event.currentTarget.dataset, key = String(playerKey || mediaId || '');
        const primary = this.mainVideo();
        if (primary?.playerKey === key) {
            if (!primary.url || this.pageVisible === false || source && source !== primary.url)
                return;
            if (Number(event.detail.currentTime) > 0) {
                // Native play and metadata can precede decoding. Keep the existing poster
                // until this same player has started making progress, even when untracked.
                if (!this.data.videoFrameReady && this.playingVideoSource === primary.url)
                    this.setData({ videoFrameReady: true });
                this.finishReaderStartup('video', primary.media_id);
            }
        }
        if (!eventTracks(event))
            return;
        const p = this.players?.[key];
        if (p)
            p.progress(event.detail.currentTime, event.detail.duration);
    },
    videoRate(event) { if (!eventTracks(event))
        return; const key = (event.currentTarget.dataset.playerKey || event.currentTarget.dataset.mediaId); const p = this.players[key]; if (p)
        p.rate(event.detail.playbackRate); },
    openImage(event) {
        const dataset = event && event.currentTarget && event.currentTarget.dataset ? event.currentTarget.dataset : {};
        const detail = event && event.detail ? event.detail : {};
        const mediaId = String(detail.mediaId || dataset.mediaId || '');
        const media = this.renderedMedia().find((item) => item.media_id === mediaId);
        if (!media || media.kind !== 'image')
            return;
        if (this.data.content?.requires_login === true && !this.isCurrentReaderLoad(this.loadSequence, this.readerRenderedAccount))
            return;
        const shouldTrack = !this.managementPreview && !this.data.workbenchPreview && eventTracks(event);
        if (shouldTrack)
            tracking.emit(this, 'image_open', { media_id: media.media_id });
        if (this.needsSharedGallery()) {
            this.openSharedGallery(media, shouldTrack);
            return;
        }
        if (this.data.presentationView?.kind === 'gallery' || media.deferred_image)
            return this.openGalleryOriginal(media, shouldTrack);
        if (shouldTrack) {
            tracking.block(this, true);
            this.pausePlayers();
        }
        const urls = this.galleryImageSlots().map((item) => item.url);
        wx.previewImage({ urls, current: media.url, showmenu: false });
    },
    galleryImageSlots() {
        const seen = new Set(), slots = [];
        for (const item of this.renderedMedia()) {
            const id = String(item && item.media_id || '');
            if (!item || item.kind !== 'image' || !id || seen.has(id))
                continue;
            seen.add(id);
            slots.push(item);
        }
        return slots;
    },
    rawGallerySource(media) {
        if (!media)
            return '';
        const mediaID = String(media.media_id || '');
        const contentMedia = Array.isArray(this.data.content && this.data.content.media) ? this.data.content.media : [];
        const storedMedia = Array.isArray(this.data.media) ? this.data.media : [];
        const raw = contentMedia.find((item) => item.media_id === mediaID && item.kind === 'image') || storedMedia.find((item) => item.media_id === mediaID && item.kind === 'image');
        const storedURL = String(raw && raw.url || '');
        const source = storedURL ? trackingApi.mediaURL(storedURL) : '';
        return source || media.original_url || media.url || '';
    },
    needsSharedGallery() {
        if (this.data.content?.requires_login === true || this.data.workbenchPreview === true || this.managementPreview)
            return true;
        return this.galleryImageSlots().some((item) => protectedGalleryImage(item) || !(item.original_url || item.url || '').trim());
    },
    openSharedGallery(media, shouldTrack) {
        const sequence = this.loadSequence, slots = this.galleryImageSlots();
        const gallery = this.selectComponent?.('#noteImageGallery');
        if (!gallery || typeof gallery.open !== 'function') {
            wx.showToast({ title: '图片预览暂不可用，请重试', icon: 'none' });
            return;
        }
        this.closeSharedGallery();
        const account = String(wx.getStorageSync?.('token') || '');
        const key = readerGateKey(this.options);
        const session = {};
        this.sharedGallerySession = session;
        const current = () => this.sharedGallerySession === session && this.pageVisible !== false && this.data.contentReady
            && sequence === this.loadSequence && key === readerGateKey(this.options) && account === String(wx.getStorageSync?.('token') || '');
        const finish = () => {
            if (this.sharedGallerySession !== session)
                return;
            this.sharedGallerySession = null;
            this.sharedGalleryFinish = null;
            if (shouldTrack)
                tracking.block(this, false);
        };
        this.sharedGalleryFinish = finish;
        if (shouldTrack) {
            tracking.block(this, true);
            this.pausePlayers();
        }
        const images = slots.map((item) => ({ id: item.media_id, ...(item.reader_url ? { preview: item.reader_url } : {}) }));
        const previewFirst = this.data.presentationView?.kind === 'gallery' && this.data.content?.requires_login === true &&
            !this.managementPreview && !this.data.workbenchPreview &&
            !this.teamEntry && this.options?.collection_id === undefined;
        try {
            gallery.open({
                images,
                currentID: media.media_id,
                startOriginal: !previewFirst,
                originalOnZoom: previewFirst,
                load: (id, variant) => this.loadSharedGalleryImage(id, variant, slots, current),
                isCurrent: current,
                onClose: finish,
            });
        }
        catch (error) {
            finish();
            if (this.pageVisible !== false)
                wx.showToast({ title: '原图加载失败，请重试', icon: 'none' });
        }
    },
    closeSharedGallery() {
        const finish = this.sharedGalleryFinish;
        if (!finish)
            return;
        this.sharedGalleryFinish = null;
        const gallery = this.selectComponent?.('#noteImageGallery');
        try {
            gallery?.close?.();
        }
        catch (_) { /* 组件卸载不能阻断阅读器清理 */ }
        finish();
    },
    async loadSharedGalleryImage(mediaID, variant, slots, current) {
        if (!current())
            throw new Error('图片已过期');
        const preview = variant === 'preview';
        const slot = slots.find((item) => item.media_id === mediaID);
        if (!slot)
            throw new Error('图片不在这篇笔记中');
        const source = this.rawGallerySource(slot);
        const contextual = this.options?.collection_id !== undefined && this.data.content?.requires_login === true;
        try {
            let url = '';
            if (this.teamEntry) {
                url = await this.downloadTeamReaderFile(mediaID, variant);
            }
            else if (this.managementPreview || this.data.workbenchPreview) {
                if (!source)
                    throw new Error('图片地址不可用');
                const scoped = workbenchGallerySource(source, mediaID);
                url = await resolveReaderMediaURL(preview ? galleryPreviewURL(scoped) : scoped, true);
            }
            else if (contextual) {
                if (!source)
                    throw new Error('图片地址不可用');
                url = await resolveReaderMediaURL(preview ? galleryPreviewURL(source) : source, true);
            }
            else if (this.data.content?.requires_login === true) {
                const ticket = await trackingApi.signedMediaURL?.(mediaID) || '';
                if (!ticket)
                    throw new Error('图片地址不可用');
                url = preview ? galleryPreviewURL(ticket) : ticket;
            }
            else {
                if (!source)
                    throw new Error('图片地址不可用');
                url = await resolveReaderMediaURL(preview ? galleryPreviewURL(source) : source);
            }
            if (!current())
                throw new Error('图片已过期');
            return url;
        }
        catch (error) {
            if (current())
                await this.handleGalleryMediaError(error, current);
            throw error;
        }
    },
    async handleGalleryMediaError(error, current) {
        if (!current())
            return true;
        const details = readerErrorFields(error);
        const status = Number(details.statusCode), code = Number(details.code);
        if ([404, 410].includes(status) || [404, 410].includes(code)) {
            // A missing photo and a revoked collection both return 404. Check the same entry before clearing the note.
            try {
                const entry = readerContentEntry(this.options, !!this.managementPreview);
                await readFixedContent(entry, !!(this.managementPreview || this.data.workbenchPreview));
                return false;
            }
            catch (readError) {
                if (!current())
                    return true;
                error = readError;
            }
        }
        if (this.teamEntry && readerMediaRequiresLogin(error)) {
            this.closeSharedGallery();
            clearReaderMediaAccess(this);
            return true;
        }
        if (readerMediaRequiresLogin(error)) {
            this.closeSharedGallery();
            gateReaderContent(this, readerGateKey(this.options));
            return true;
        }
        if (clearsVerifiedContent(error)) {
            this.closeSharedGallery();
            clearReaderMediaAccess(this);
            return true;
        }
        return false;
    },
    async openGalleryOriginal(media, shouldTrack) {
        const sequence = this.loadSequence;
        const images = this.galleryImageSlots();
        const account = String(wx.getStorageSync?.('token') || '');
        const currentPage = () => sequence === this.loadSequence && this.pageVisible !== false && this.data.contentReady && account === String(wx.getStorageSync?.('token') || '');
        const showError = () => wx.showToast({ title: '原图加载失败，请重试', icon: 'none' });
        let current = '';
        try {
            if (media.signed_gallery_image)
                current = await trackingApi.signedMediaURL(media.media_id);
            else if (media.original_url || media.url)
                current = await resolveReaderMediaURL(media.original_url || media.url, !!media.contextual_image);
        }
        catch (error) {
            if (!currentPage())
                return;
            if (readerMediaRequiresLogin(error) && !this.managementPreview && !this.data.workbenchPreview)
                gateReaderContent(this, readerGateKey(this.options));
            else if (clearsVerifiedContent(error))
                clearReaderMediaAccess(this);
            else
                showError();
            return;
        }
        if (!currentPage())
            return;
        if (!current) {
            showError();
            return;
        }
        const urls = images.map((item) => item === media ? current : item.original_url || item.url).filter(Boolean);
        if (shouldTrack) {
            tracking.block(this, true);
            this.pausePlayers();
        }
        wx.previewImage({ urls, current, showmenu: false, fail: () => {
                if (sequence !== this.loadSequence)
                    return;
                if (shouldTrack)
                    tracking.block(this, false);
                if (this.pageVisible !== false)
                    showError();
            } });
    },
    retryMedia(event) {
        const id = event?.currentTarget?.dataset?.mediaId;
        const media = this.renderedMedia().find((item) => item.media_id === id);
        if (media?.playback_source)
            return this.loadReaderVideo(media);
        this.setData({ mediaErrors: {} });
        this.loadContent();
    },
    presentationAuthorAvatarError(event) { const failedAvatar = String(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.avatar || ''), author = this.data.presentationView && this.data.presentationView.author; if (!failedAvatar || !author || author.avatar !== failedAvatar)
        return; this.setData({ 'presentationView.author.avatar': '' }); },
    mediaError(event) {
        this.setData({ ['mediaErrors.' + event.currentTarget.dataset.errorKey]: '图片加载失败，请重试。' });
        if (event.currentTarget.dataset.gallerySource === 'preview') {
            this.finishReaderStartup('image', String(event.currentTarget.dataset.mediaId || ''));
            this.startGalleryShare();
        }
    },
    copySource() {
        const url = this.data.content && this.data.content.source_url;
        if (!url || !/^https:\/\//.test(url))
            return;
        tracking.emit(this, 'outbound_click', { action_key: 'copy_original_url' });
        this.pausePlayers();
        wx.setClipboardData({ data: url, success: () => { tracking.block(this, true); wx.showModal({ title: '原文链接已复制', content: '请在浏览器中打开原文。原文中的阅读、滚动和播放不在本系统记录范围内。', showCancel: false, complete: () => tracking.block(this, false) }); } });
    },
    copyVideoCopy() { if (this.data.noteMenuOpen)
        this.closeNoteMore(); const view = this.data.presentationView; if (!this.data.contentReady || !view || view.kind !== 'video')
        return; const text = String(view.shareCopy || view.bodyText || view.title || '').trim(); if (!text)
        return; wx.setClipboardData({ data: text, success: () => wx.showToast({ title: '视频文案已复制', icon: 'success' }) }); },
    invalidatePosterAvailability() { this.posterCapabilitySequence = (this.posterCapabilitySequence || 0) + 1; this.posterOperation = (this.posterOperation || 0) + 1; this.posterCapability = null; if (this.data.posterAvailable || this.data.posterBusy)
        this.setData({ posterAvailable: false, posterBusy: false }); return this.posterCapabilitySequence; },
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
            this.setData({ posterAvailable: available });
            return available;
        }
        catch (_) {
            if (current()) {
                this.posterCapability = null;
                this.setData({ posterAvailable: false });
            }
            return false;
        }
    },
    async copyWebLink() {
        if (this.data.webLinkBusy || !this.data.contentReady || !this.data.content || this.managementPreview)
            return;
        if (!tracking.consented()) {
            wx.showToast({ title: '访问分析未开启，暂无法生成分享链接', icon: 'none' });
            return;
        }
        const token = String(wx.getStorageSync('token') || '');
        const generation = this.entryGeneration;
        const contentID = String(this.options.content_id || ''), version = String(this.options.content_version || '');
        const currentContent = () => generation === this.entryGeneration && contentID === String(this.options.content_id || '') && version === String(this.options.content_version || '');
        if (!token) {
            wx.navigateTo({ url: '/pages/login/login' });
            return;
        }
        const current = () => currentContent() && token === String(wx.getStorageSync('token') || '') && tracking.consented();
        this.setData({ webLinkBusy: true });
        try {
            const original = { title: this.data.content.title, path: readerFriendPath(this.options) };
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
            if (currentContent())
                this.setData({ webLinkBusy: false });
        }
    },
    onPageScroll(event) {
        if (this.pageVisible && this.data.isDocument)
            this.documentScrollTop = Math.max(0, event.scrollTop);
        if (this.teamEntry && event.scrollTop > 8)
            this.resumeTeamArticle?.();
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
        if (this.data.noteMenuOpen)
            this.closeNoteMore();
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
        if (!this.data.videoShareUnavailable || !this.data.contentReady || this.managementPreview || this.pageVisible === false)
            return;
        const video = this.data.presentationView?.media[0];
        if (!video)
            return;
        this.setData({ videoSharePreparing: true, videoShareUnavailable: false });
        if (this.data.error || this.readerRenderedAccount !== String(wx.getStorageSync('token') || ''))
            return this.loadContent('retry-video-cover');
        this.pausePlayers();
        const frameKey = this.videoShareFrameKey(video);
        if (video.playback_source === 'tap-to-play' && this.data.content?.reader_poster_prebuilt === true)
            return this.loadDirectReaderPoster(video, this.loadSequence, String(wx.getStorageSync('token') || ''), frameKey);
        return this.prepareVideoShareFrame(frameKey, video, this.loadSequence, this.options.collection_id !== undefined, true);
    },
    async prepareVideoShareFrame(frameKey, video, sequence, inCollection, allowLocal = false) {
        const account = String(wx.getStorageSync('token') || '');
        const current = () => this.data.contentReady && !this.managementPreview && this.isCurrentReaderLoad(sequence, account);
        if (!current())
            return;
        const cached = this.videoShareFrame?.key === frameKey ? this.videoShareFrame : null;
        const id = String(this.options.content_id || ''), version = Number(this.options.content_version);
        const posterFirst = video.playback_source === 'tap-to-play';
        const serverFrame = cached || posterFirst || inCollection || !trackingApi.ORIGIN ? '' : await downloadNoteShareCover(id, version, false, true, current);
        if (!current())
            return;
        const shareImages = require('../../utils/shareImage');
        let chat = cached?.chat || serverFrame;
        let localFrame = '';
        // WeChat crops this authorized temp thumbnail without a persistent second copy.
        if (!chat && posterFirst)
            chat = this.directReaderPosterPath(video, sequence, String(account || ''));
        if (!chat && allowLocal && !posterFirst && typeof wx.createVideoDecoder === 'function' && typeof wx.createOffscreenCanvas === 'function') {
            try {
                const url = video.url || (video.playback_source ? await this.readerVideoURL(video) : '');
                if (!current())
                    return;
                if (url)
                    localFrame = await require('../../utils/video-share-frame').captureVideoFirstFrame({ ...video, url }, current);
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
            this.setData({ videoSharePreparing: false, videoShareUnavailable: !posterFirst });
            return;
        }
        const frame = this.videoShareFrame = { key: frameKey, chat, timeline: cached?.timeline || chat };
        const images = this.noteShareImages = {
            key: noteShareImageKey(this.options, this.data.content, this.data.presentationView?.media || []),
            chat, timeline: frame.timeline, chatPending: Promise.resolve(chat),
        };
        this.setData({ videoSharePreparing: false, videoShareUnavailable: false });
        const timelineCover = serverFrame ? downloadNoteShareCover(id, version, true, true, current)
            : localFrame ? shareImages.prepareContentShareImage([localFrame], true) : null;
        if (timelineCover)
            void timelineCover.then(timeline => {
                if (!timeline || !current() || this.noteShareImages !== images)
                    return;
                frame.timeline = images.timeline = timeline;
            });
    },
    async prepareNoteShareImages(content, media, sequence, inCollection = false) {
        if (sequence !== this.loadSequence || !this.data.contentReady || this.managementPreview)
            return;
        const documentPages = this.data.isDocument ? this.data.documentPages : undefined;
        const gallery = this.data.presentationView?.kind === 'gallery';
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
                : await prepareNoteShareCover(downloadNoteShareCover(id, version, timeline), render, gallery);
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
        const finishTimeline = async () => {
            if (images.timeline)
                return;
            const imageUrl = await safePrepare(true);
            if (this.noteShareImages !== images || sequence !== this.loadSequence || !this.data.contentReady || this.pageVisible === false || !imageUrl)
                return;
            images.timeline = imageUrl;
        };
        if (!gallery) {
            await Promise.all([images.chatPending.then(imageUrl => { images.chat = imageUrl; }), finishTimeline()]);
            return;
        }
        images.chat = await images.chatPending;
        if (this.noteShareImages !== images || sequence !== this.loadSequence || !this.data.contentReady || this.pageVisible === false)
            return;
        // Start the gallery's square cover after the friend cover is ready.
        await finishTimeline();
    },
    noteShareImage(timeline) {
        const ready = timeline ? this.noteShareImages?.timeline : this.noteShareImages?.chat;
        const documentPages = this.data.isDocument ? this.data.documentPages : undefined;
        const source = noteShareSources(this.data.content || {}, this.data.media || [], documentPages)[0];
        // WeChat can use this synchronous payload while the fitted image is still rendering.
        return ready || source || (documentPages ? '' : require('../../utils/shareImage').contentShareFallbackImage(timeline));
    },
    teamShareQuery() {
        const team = this.teamEntry;
        const options = this.options || {};
        const identity = String(wx.getStorageSync?.('token') || '');
        if (!team || this.pageVisible !== true || !this.data.contentReady || !identity || identity !== this.readerRenderedAccount
            || team.root !== options.team_root_id || team.folder !== options.team_folder_id || team.id !== options.content_id
            || team.version !== Number(options.content_version))
            return '';
        return 'team_root_id=' + encodeURIComponent(team.root) + '&team_folder_id=' + encodeURIComponent(team.folder)
            + '&content_id=' + encodeURIComponent(team.id) + '&content_version=' + team.version;
    },
    getTeamSharePayload(timeline, fallback = false) {
        const query = fallback ? '' : this.teamShareQuery();
        if (!query && !fallback)
            return {};
        // WeChat can show and forward the card before the recipient's team permission is verified.
        const title = '团队笔记', imageUrl = timeline ? '/pages/contentreader/assets/team-share/note-timeline.jpg' : '/pages/contentreader/assets/team-share/note-chat.jpg';
        return timeline ? { title, query, imageUrl } : { title, path: query ? '/' + ROUTE + '?' + query : '/pages/index/index', imageUrl };
    },
    directVideoShareAuthorized() {
        if (this.mainVideo()?.playback_source !== 'tap-to-play')
            return true;
        const account = String(wx.getStorageSync('token') || ''), options = this.options || {}, content = this.data.content;
        return this.pageVisible === true && !!account && account === this.readerRenderedAccount &&
            content?.content_id === options.content_id && content?.version === Number(options.content_version) &&
            this.hasConfirmedContentReaderAccess?.(readerGateKey(options)) === true;
    },
    getFriendSharePayload() {
        if (this.options?.team_root_id !== undefined)
            return this.getTeamSharePayload(false);
        if (this.managementPreview)
            return {};
        const content = this.data.content, view = this.data.presentationView;
        if (!this.data.contentReady || !content || !this.directVideoShareAuthorized() || this.data.videoSharePreparing || this.data.videoShareUnavailable)
            return {};
        const imageUrl = this.noteShareImage(false);
        if (!imageUrl)
            return {};
        return { title: nativeShareTitle(view && view.shareCopy, content.title), path: readerFriendPath(this.options), imageUrl };
    },
    onShareTimeline() { return this.getTimelineSharePayload(); },
    getTimelineSharePayload() {
        if (this.options?.team_root_id !== undefined)
            return this.getTeamSharePayload(true);
        const content = this.data.content, view = this.data.presentationView;
        if (this.managementPreview || !this.data.contentReady || !content || !this.directVideoShareAuthorized() || this.data.isDocument || this.data.videoSharePreparing || this.data.videoShareUnavailable)
            return {};
        return { title: nativeShareTitle(view && view.momentsCopy, content.title), query: 'content_id=' + encodeURIComponent(this.options.content_id || '') + '&content_version=' + encodeURIComponent(this.options.content_version || ''), imageUrl: this.noteShareImage(true) };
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
            const cover = content.cover, coverID = cover?.media_id || cover?.id;
            const coverURL = cover?.signed_gallery_image && coverID
                ? trackingApi.signedMediaURL(coverID).then(galleryPreviewURL).catch(() => '')
                : Promise.resolve(cover?.url);
            const [coverPath, qrPath] = await Promise.all([
                coverURL.then((url) => current() ? download(url, false) : ''),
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
