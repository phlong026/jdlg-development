// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { sendRenderedShareView, cancelRenderedShareView } = require('../../utils/private-share-view');
const { renderArticleDocument } = require('../../utils/article-document');
const { fitNoteMedia, fitNoteBlocks, groupNoteImages, noteVideoMetadata } = require('../../utils/project-note-media');
const { noteLayoutOf } = require('../../utils/project-note-layout');

// T7.8：按后端语义映射错误文案，不按状态码一刀切；不暴露设计师个人联系方式。
const SHARE_ERROR = {
  forbidden: '当前账号没有该项目的访问权限，请联系设计师。',
  changed: '分享内容已更新，请重新打开。',
  gone: '分享不存在或已失效，请让设计师重新分享。',
  projectGone: '该方案暂不可访问，请联系设计师。',
  media: '部分素材加载失败，可重试（分享本身有效）。',
  offline: '当前无网络，部分素材未加载；网络恢复后会自动重试。',
  network: '加载失败，请重试。',
};
const MEDIA_WORKERS = 4;
const OFFLINE_MEDIA_ERROR = '无网络，恢复后自动重试';
const MEDIA_VIEWPORT_MARGIN = 120;
const mediaFailureCount = media => (media || []).filter(item => item && !item.preview_pending && (item.preview_error || !item.local_path)).length;
const shareErrorOf = error => {
  const status = Number(error && error.statusCode);
  const message = String(error && (error.message || error.msg) || '');
  if (status === 401) return { loginRequired: true, text: '' };
  if (message.includes('分享已变更')) return { loginRequired: false, text: SHARE_ERROR.changed };
  if (message.includes('仅受邀') || status === 403) return { loginRequired: false, text: SHARE_ERROR.forbidden };
  if (message.includes('私人项目不可访问')) return { loginRequired: false, text: SHARE_ERROR.projectGone };
  if (message.includes('分享不存在')) return { loginRequired: false, text: SHARE_ERROR.gone };
  if (message.includes('媒体不可访问') || message.includes('素材不可访问')) return { loginRequired: false, text: SHARE_ERROR.media };
  return { loginRequired: false, text: SHARE_ERROR.network };
};
const satisfactionLabels = { very_satisfied: '非常满意', needs_adjustment: '基本满意，需要调整', unsatisfied: '不太满意' };
const viewEventID = () => 'project-note-view-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10);
const isVersionConflict = (error: any) => Number(error && error.statusCode) === 409 && String(error && error.message || '').includes('方案版本已更新');
const currentAccountID = () => {
  const user = wx.getStorageSync('userInfo') || {};
  return Number(user.id || user.actor_id || 0);
};
const operationAttemptID = prefix => prefix + '-' + Date.now() + '-' + Math.random().toString(36).slice(2, 12);
// 断网时给用户明确的说法；接口不可用或查询失败时按有网络处理。
const networkOffline = () => new Promise(resolve => {
  if (typeof wx.getNetworkType !== 'function') { resolve(false); return; }
  wx.getNetworkType({ success: result => resolve(!!result && result.networkType === 'none'), fail: () => resolve(false) });
});
const formatUpdatedAt = value => {
  const at = new Date(String(value || ''));
  if (!value || Number.isNaN(at.getTime())) return '';
  const pad = number => String(number).padStart(2, '0');
  return `${at.getFullYear()}年${pad(at.getMonth() + 1)}月${pad(at.getDate())}日 ${pad(at.getHours())}:${pad(at.getMinutes())}`;
};
const commentDate = value => { const at = new Date(String(value || '')); return !value || Number.isNaN(at.getTime()) ? null : at; };
// 评论时间按手机本地时区显示成「12-06 20:41」。
const commentTime = value => {
  const at = commentDate(value);
  if (!at) return '';
  const pad = number => String(number).padStart(2, '0');
  return `${pad(at.getMonth() + 1)}-${pad(at.getDate())} ${pad(at.getHours())}:${pad(at.getMinutes())}`;
};
// 服务端按时间倒序给评论；评论区照效果图按时间正序，早的在上，刚发出的排在最后。
const byCommentTime = (a, b) => (commentDate(a.created_at) || 0) - (commentDate(b.created_at) || 0)
  || (String(a.feedback_id) < String(b.feedback_id) ? -1 : String(a.feedback_id) > String(b.feedback_id) ? 1 : 0);
const feedbackRows = view => {
  const replies = new Map();
  for (const resolution of view && view.resolutions || []) replies.set(resolution.feedback_id, String(resolution.reply || ''));
  return (view && view.feedbacks || []).map(feedback => {
    const authorName = String(feedback.author && feedback.author.nickname || '').trim() || '微信用户';
    return Object.assign({}, feedback, {
      resolution_reply: feedback.reply || replies.get(feedback.feedback_id) || '',
      satisfaction_label: satisfactionLabels[feedback.satisfaction] || '',
      author_name: authorName,
      author_avatar: String(feedback.author && feedback.author.avatar || ''),
      author_initial: authorName.slice(0, 1),
      comment_time: commentTime(feedback.created_at),
    });
  }).sort(byCommentTime);
};
const designerPreview = view => {
  const user = wx.getStorageSync('userInfo') || {};
  const actorID = Number(user.id || user.actor_id || 0);
  return actorID > 0 && Number(view && view.share && view.share.sharer_id || 0) === actorID;
};
const loadSharedMedia = async (token, asset, identity, versionID) => {
  if (asset && asset.kind === 'video') {
    const playback = await api.getSharedProjectNoteMediaPlayback(token, asset.media_id, identity, versionID);
    const url = String(playback && playback.url || '');
    if (!url) throw new Error('视频播放地址获取失败');
    return Object.assign({}, asset, { local_path: url, playback_expires_at: playback.expires_at || '', preview_error: '', preview_pending: false });
  }
  return Object.assign({}, asset, { local_path: await api.downloadSharedProjectNoteMedia(token, asset.media_id, identity, versionID, asset.kind === 'image' ? 'preview' : undefined), preview_error: '', preview_pending: false });
};

Page({
  onNoteGalleryChange(event) {
    const gallery = event.currentTarget.dataset.key;
    const galleryPositions = { ...this.data.galleryPositions, [gallery]: Number(event.detail.current) || 0 };
    return new Promise(resolve => this.setData({ galleryPositions }, () => {
      // 本次触摸已经定位到可见图片，无需等 swiper 重新测量。
      if (event.detail.source === 'touch' && this.data.view) {
        resolve(this.queueReaderMedia(this.mediaForReaderProbe({ gallery })));
      } else resolve(this.measureReaderMedia(this._epoch));
    }));
  },
  onResize(event) {
    const windowInfo = event.size || {}, media = fitNoteMedia(this.data.media, windowInfo);
    this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks: fitNoteBlocks(this.data.articleBlocks, media, windowInfo) }, () => this.measureReaderMedia(this._epoch));
  },
  onPageScroll() {
    if (!this.data.view || this._readerScrollTimer) return;
    const epoch = this._epoch;
    this._readerScrollTimer = setTimeout(() => {
      this._readerScrollTimer = null;
      void this.measureReaderMedia(epoch);
    }, 80);
  },
  onNoteVideoMetadata(event) {
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const media = noteVideoMetadata(this.data.media, event, windowInfo);
    this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks: fitNoteBlocks(this.data.articleBlocks, media, windowInfo) });
  },
  onSharedNoteImageError(event) {
    const { id, src } = event.currentTarget.dataset || {};
    if (!this.data.view || !this.current(this._epoch) || !this._accessVerified || !src) return;
    const image = this.data.media.find(item => item.kind === 'image' && item.media_id === id && item.local_path === src);
    if (!image) return;
    const media = this.data.media.map(item => item === image ? { ...item, local_path: '', preview_pending: false, preview_error: '图片加载失败' } : item);
    this.setData({ ...this.readerMediaPatch(this.data.view, media), notice: SHARE_ERROR.media });
  },
  onSharedNoteVideoError(event) {
    const mediaID = String(event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.id || '');
    const failedURL = String(event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.src || '');
    const currentAsset = (this.data.media || []).find(item => item.media_id === mediaID && item.kind === 'video');
    if (!mediaID || !this.data.view || !this.current(this._epoch) || this._accessVerified === false || !currentAsset || (failedURL && failedURL !== currentAsset.local_path)) return;
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const media = fitNoteMedia((this.data.media || []).map(item => item.media_id === mediaID && item.kind === 'video'
      ? Object.assign({}, item, { local_path: '', playback_expires_at: '', preview_error: '视频播放失败' }) : item), windowInfo);
    const version = this.data.view.version || {};
    const articleBlocks = version.body_format === 'article_v2' ? fitNoteBlocks(renderArticleDocument(version.body, media, windowInfo.windowWidth * 636 / 750, 'private-note'), media, windowInfo) : [];
    this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks, mediaFailuresCount: mediaFailureCount(media), notice: '视频播放失败，请重新加载。' });
  },
  data: {
    loading: true, busy: false, loginRequired: false, error: '', notice: '', memberMode: false, memberDirectory: null, memberNextCursor: '',
    activityTypes: [{ key: 'feedbacks', label: '反馈意见' }, { key: 'resolutions', label: '处理记录' }, { key: 'confirmations', label: '确认记录' }], activityType: 'feedbacks', activityIndex: 0, activityItems: [], activityPage: 0, activityCursors: [''], activityNextCursor: '', activityLoaded: false, activityLoading: false,
    satisfaction: '', satisfactionOptions: [{ value: 'very_satisfied', label: '非常满意' }, { value: 'needs_adjustment', label: '需要调整' }, { value: 'unsatisfied', label: '不太满意' }],
    commentComposerOpen: false, composerKeyboardHeight: 0, likeBusy: false,
    updatedAtLabel: '', view: null, memberDirectory: null, articleBlocks: [], media: [], attachments: [], feedbackRows: [], feedbackText: '', canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false,
    mediaGroups: [], originalImages: [], galleryPositions: {}, galleryNote: false, readerPanel: '',
  },
  onLoad(options) {
    wx.hideShareMenu();
    this._shareToken = String(options && options.pns || '').trim();
    this._memberProjectID = String(options && options.project_id || '').trim();
    this.setData({ memberMode: !!this._memberProjectID });
    this._namedViewAttempt = null;
    this._visible = true; this._attachmentWanted = '';
    this.watchNetwork();
  },
  // 断网期间失败的素材，网络恢复后自动补一次，不用客户再去找重试按钮。
  watchNetwork() {
    if (typeof wx.onNetworkStatusChange !== 'function' || this._networkListener) return;
    this._networkListener = result => {
      if (result && result.isConnected && this._visible && this.data.mediaFailuresCount) void this.retryMediaDownloads();
    };
    wx.onNetworkStatusChange(this._networkListener);
  },
  unwatchNetwork() {
    if (!this._networkListener) return;
    if (typeof wx.offNetworkStatusChange === 'function') wx.offNetworkStatusChange(this._networkListener);
    this._networkListener = null;
  },
  onShow() {
    const token = String(wx.getStorageSync('token') || '');
    if (token !== this._accountToken) {
      cancelRenderedShareView(this._namedViewAttempt);
      this._accountToken = token; this._epoch = (this._epoch || 0) + 1;
      this._feedbackAttempt = null;
      this._namedViewAttempt = null;
      this.clearProtected();
    }
    this._visible = true;
    if (!token) { wx.hideShareMenu(); this.setData({ loading: false, loginRequired: true, error: '' }); return; }
    if (this._memberProjectID && !this._memberVersionID) return this.loadMemberDirectory();
    return this.data.view ? this.revalidateShared() : this.loadShared();
  },
  onHide() {
    cancelRenderedShareView(this._namedViewAttempt);
    this.pauseRenderedVideos();
    this.stopReaderMedia();
    this._visible = false; this._epoch = (this._epoch || 0) + 1; this._openingImage = null; this.releaseLifecycleBusy();
    this.closeProjectImageGallery();
    // 切后台后旧操作不会再写回，三个操作锁必须复位，避免返回时永久 loading。
    this.setData({ activityLoading: false, busy: false, likeBusy: false, composerKeyboardHeight: 0 });
    wx.hideShareMenu();
  },
  onUnload() { this.unwatchNetwork(); cancelRenderedShareView(this._namedViewAttempt); this._namedViewAttempt = null; this.pauseRenderedVideos(); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.releaseLifecycleBusy(); this.clearProtected(); },
  pauseRenderedVideos() {
    if (typeof wx.createVideoContext !== 'function') return;
    const version = this.data.view && this.data.view.version;
    const items = version?.body_format === 'article_v2' ? this.data.articleBlocks : this.data.media;
    for (const item of items || []) {
      if (item.kind === 'video' && item.local_path) wx.createVideoContext('note-video-' + item.key, this).pause();
    }
  },
  current(epoch) { return this._visible !== false && epoch === this._epoch && this._accountToken === String(wx.getStorageSync('token') || ''); },
  namedViewAttempt(view, epoch) {
    if (this._memberProjectID) {
      const userID = currentAccountID(), versionID = this._memberVersionID;
      if (!this.current(epoch) || !this._accessVerified || !this._accountToken || !Number.isSafeInteger(userID) || userID <= 0 ||
          !versionID || view?.project?.project_id !== this._memberProjectID || view?.version?.version_id !== versionID ||
          Number(view.project.designer_id) === userID) return null;
      const signature = ['member', this._accountToken, userID, this._memberProjectID, versionID].join('\n');
      if (this._namedViewAttempt?.signature !== signature) {
        this._namedViewAttempt = { signature, projectID: this._memberProjectID, eventID: viewEventID(), versionID, userID };
      }
      return this._namedViewAttempt;
    }
    if (!this.current(epoch) || this._memberProjectID || !this._shareToken || !view || !view.share || !view.version || designerPreview(view)) return null;
    const identity = this.__privateNoteIdentity;
    const user = wx.getStorageSync('userInfo') || {};
    const userID = Number(user.id || user.actor_id || 0);
    if (!identity || String(identity.shareToken || '') !== this._shareToken || String(identity.token || '') !== this._accountToken || Number(identity.userID || 0) !== userID || userID <= 0) return null;
    const shareID = String(view.share.share_id || ''), versionID = String(view.version.version_id || '');
    if (!shareID || !versionID) return null;
    const signature = [this._shareToken, this._accountToken, userID, shareID, versionID].join('\n');
    if (!this._namedViewAttempt || this._namedViewAttempt.signature !== signature) {
      this._namedViewAttempt = { signature, eventID: viewEventID(), versionID, userID };
    }
    return this._namedViewAttempt;
  },
  reportNamedView(epoch, view) {
    const attempt = this.namedViewAttempt(view, epoch);
    if (!attempt) return;
    return sendRenderedShareView(attempt,
      () => this.namedViewAttempt(this.data.view, epoch) === attempt,
      id => attempt.projectID
        ? require('../../utils/project-member-api').view(attempt.projectID, attempt.versionID, id, attempt.userID)
        : api.viewSharedProjectNote(this._shareToken, id, attempt.versionID, attempt.userID));
  },
  // 操作权限与阅读权限不同；素材缺失或无权确认时，先重验方案再决定是否清空。
  async readerFailure(error, fallback) {
    const status = Number(error && error.statusCode);
    if (status === 401) {
      this._epoch = (this._epoch || 0) + 1;
      wx.hideShareMenu(); this.clearProtected();
      this.setData({ loading: false, loginRequired: true, error: '' });
      return;
    }
    if (status === 403 || status === 404) {
      const pending = this.revalidateShared(), epoch = this._epoch;
      await pending;
      if (this.current(epoch) && this._accessVerified === true && this.data.view && !this.data.error) this.setData({ notice: (error && error.message) || fallback });
      return;
    }
    this.setData({ busy: false, activityLoading: false, notice: (error && error.message) || fallback });
  },
  clearProtected() {
    this._accessAttempt = null;
    this._accessVerified = false;
    this._attachmentWanted = ''; this._readerTimedOut = false;
    this.closeProjectImageGallery();
    this.stopReaderMedia();
    this.setData({ activityType: 'feedbacks', activityIndex: 0, activityItems: [], activityPage: 0, activityCursors: [''], activityNextCursor: '', activityLoaded: false, activityLoading: false, view: null, memberDirectory: null, articleBlocks: [], media: [], mediaGroups: [], originalImages: [], galleryPositions: {}, galleryNote: false, readerPanel: '', attachments: [], feedbackRows: [], canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false, feedbackText: '', satisfaction: '', commentComposerOpen: false, composerKeyboardHeight: 0, likeBusy: false, notice: '', busy: false });
  },
  releaseLifecycleBusy() {
    this._busyOwner = null;
    this._feedbackBusyAttempt = null;
    this._confirmBusyAttempt = null;
  },
  async loadMemberDirectory(event) {
    const append = !!(event && event.currentTarget);
    if (append && !this.data.memberNextCursor) return;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this.setData({ loading: true, error: '' });
    try {
      const directory = await require('../../utils/project-member-api').directory(this._memberProjectID, { limit: 30, cursor: append ? this.data.memberNextCursor : '' });
      if (!this.current(epoch)) return;
      const versions = append && this.data.memberDirectory ? this.data.memberDirectory.versions.concat(directory.versions || []) : directory.versions || [];
      this.setData({ loading: false, memberDirectory: Object.assign({}, directory, { versions }), memberNextCursor: directory.next_cursor || '' });
    } catch (error) {
      if (!this.current(epoch)) return;
      this.clearProtected(); this.setData({ loading: false, error: error.message || '项目暂不可访问', loginRequired: Number(error.statusCode) === 401 });
    }
  },
  openMemberVersion(event) {
    cancelRenderedShareView(this._namedViewAttempt);
    this._namedViewAttempt = null;
    this._memberVersionID = String(event.currentTarget.dataset.id || '');
    return this.loadShared();
  },
  backToMemberDirectory() { this._memberVersionID = ''; this.clearProtected(); return this.loadMemberDirectory(); },
  returnToEditor() { wx.navigateBack({ delta: 1 }); },
  readSharedView() {
    return this._memberProjectID
      ? require('../../utils/project-member-api').version(this._memberProjectID, this._memberVersionID)
      : api.getSharedProjectNote(this._shareToken);
  },
  sharedMediaIdentity(operationID) {
    const view = this.data.view || this._loadedView;
    const versionID = String(view && view.version && view.version.version_id || '');
    const actorID = currentAccountID();
    if (!versionID || actorID <= 0 || !operationID) return null;
    return { actor_id: actorID, operation_id: operationID };
  },
  // 原图与高清图不走预览变体，但同样带操作身份与展示版本，实时链接才知道该给哪一版的素材。
  loadSharedOriginal(mediaID, purpose) {
    const view = this.data.view || this._loadedView;
    const versionID = String(view && view.version && view.version.version_id || '');
    return api.downloadSharedProjectNoteMedia(this._shareToken, mediaID, this.sharedMediaIdentity(operationAttemptID(purpose)), versionID);
  },
  loadReaderOriginal(mediaID, purpose) {
    if (this._memberProjectID) return require('../../utils/project-member-api').download(this._memberProjectID, this._memberVersionID, mediaID);
    return this.loadSharedOriginal(mediaID, purpose);
  },
  async loadSharedAsset(asset, operationID) {
    if (!this._memberProjectID) {
      const view = this.data.view || this._loadedView;
      const versionID = String(view && view.version && view.version.version_id || '');
      return loadSharedMedia(this._shareToken, asset, this.sharedMediaIdentity(operationID), versionID);
    }
    const member = require('../../utils/project-member-api');
    if (asset.kind === 'video') {
      const playback = await member.playback(this._memberProjectID, this._memberVersionID, asset.media_id);
      if (!playback.url) throw new Error('视频播放地址获取失败');
      return Object.assign({}, asset, { local_path: playback.url, preview_error: '', preview_pending: false });
    }
    return Object.assign({}, asset, { local_path: await member.download(this._memberProjectID, this._memberVersionID, asset.media_id, asset.kind === 'image' ? 'preview' : undefined), preview_error: '', preview_pending: false });
  },
  stopReaderMedia() {
    clearTimeout(this._readerScrollTimer); this._readerScrollTimer = null;
    this._readerViewportRequest = (this._readerViewportRequest || 0) + 1;
    const context = this._readerMedia;
    this._readerMedia = null;
    if (!context) return;
    for (const item of context.waiting.values()) item.resolve();
    context.waiting.clear();
  },
  readerMediaPatch(view, assets) {
    const info = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const media = fitNoteMedia(assets, info), width = (info.windowWidth || 375) * 636 / 750;
    const articleBlocks = view.version.body_format === 'article_v2'
      ? fitNoteBlocks(renderArticleDocument(view.version.body, media, width, 'private-note'), media, info) : [];
    return { media, mediaGroups: groupNoteImages(media, media, info),
      originalImages: media.filter(item => item.kind === 'image').map(item => item.media_id), attachments: media.filter(item => item.kind !== 'image' && item.kind !== 'video'),
      articleBlocks, mediaFailuresCount: mediaFailureCount(media) };
  },
  sameReaderView(view, current) {
    const sameTarget = this._memberProjectID
      ? String(view && view.project && view.project.project_id || '') === this._memberProjectID
      : String(view && view.share && view.share.share_id || '') === String(current && current.share && current.share.share_id || '');
    return !!(sameTarget && view && view.version && current && current.version && view.version.version_id === current.version.version_id);
  },
  mediaForReaderProbe(dataset) {
    const groups = this.data.view.version.body_format === 'article_v2' ? this.data.articleBlocks : this.data.mediaGroups;
    if (dataset.gallery) {
      const gallery = groups.find(item => item.kind === 'gallery' && item.key === dataset.gallery);
      const slide = gallery && gallery.items[this.data.galleryPositions[dataset.gallery] || 0];
      return slide ? [slide.media_id] : [];
    }
    if (dataset.layout) {
      const block = this.data.articleBlocks.find(item => item.key === dataset.layout);
      return block && block.readerMediaIDs || [];
    }
    return dataset.id ? [dataset.id] : [];
  },
  measureReaderMedia(epoch, first = false) {
    if (!this.current(epoch) || !this._accessVerified || !this.data.view) return;
    const request = this._readerViewportRequest = (this._readerViewportRequest || 0) + 1;
    const current = () => this.current(epoch) && this._accessVerified && request === this._readerViewportRequest;
    const fallback = () => {
      if (!current()) return;
      // Some Android clients don't return geometry during the first render.
      // Every unloaded asset also has a tap action where geometry is unavailable.
      const blocks = this.data.articleBlocks.length ? this.data.articleBlocks : this.data.mediaGroups;
      const ids = blocks.flatMap(item => item.kind === 'gallery' ? this.mediaForReaderProbe({ gallery: item.key })
        : item.readerMediaIDs || (['image', 'video'].includes(item.kind) ? [item.media_id] : []));
      return this.loadVisibleReaderMedia(ids.slice(0, 2));
    };
    if (typeof wx.createSelectorQuery !== 'function') return first ? fallback() : undefined;
    return new Promise(resolve => {
      const timer = setTimeout(() => resolve(first ? fallback() : undefined), 220);
      const info = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
      wx.createSelectorQuery().selectAll('.reader-media-probe').fields({ rect: true, dataset: true }, rows => {
        clearTimeout(timer);
        if (!current()) { resolve(); return; }
        if (!rows || !rows.length) { resolve(first ? fallback() : undefined); return; }
        const visible = rows.filter(row => row.bottom >= -MEDIA_VIEWPORT_MARGIN && row.top <= (info.windowHeight || 667) + MEDIA_VIEWPORT_MARGIN);
        resolve(this.loadVisibleReaderMedia(visible.flatMap(row => {
          const dataset = row.dataset || {}, ids = this.mediaForReaderProbe(dataset);
          // Rich-text image boxes are not individually queryable. Load their visible
          // layout block in small steps, with an explicit action for the remainder.
          return dataset.layout ? ids.filter(id => this.data.media.some(item => item.media_id === id && !item.preview_error)).slice(0, 2) : ids;
        })));
      }).exec();
    });
  },
  loadVisibleReaderMedia(ids) {
    const waiting = this._readerMedia && this._readerMedia.waiting;
    const wanted = new Set(ids);
    for (const [id, job] of waiting || []) {
      if (!job.explicit && !wanted.has(id)) { waiting.delete(id); job.resolve(); }
    }
    return this.queueReaderMedia(ids);
  },
  // 视频笔记的封面不在正文里，只当视频的画面：正文里只有 1 个视频时（见 utils/project-note-media.js），
  // 排到这个视频就把封面一起排上，否则按需加载永远轮不到它。
  readerPosterIDs(ids) {
    const media = this.data.media || [], videos = media.filter(item => item.kind === 'video');
    const cover = media.find(item => item.note_role === 'cover' && item.kind === 'image');
    return cover && videos.length === 1 && ids.includes(videos[0].media_id) ? [cover.media_id] : [];
  },
  queueReaderMedia(ids, retry = false) {
    const epoch = this._epoch, view = this.data.view;
    if (!view || !this.current(epoch) || this._accessVerified === false) return Promise.resolve();
    ids = ids.concat(this.readerPosterIDs(ids));
    if (!this._readerMedia || this._readerMedia.epoch !== epoch) {
      this._readerMedia = { epoch, view, waiting: new Map(), active: new Map(), validity: null, reload: false };
    }
    const context = this._readerMedia;
    const requests = [];
    for (const id of new Set(ids)) {
      const pending = context.active.get(id) || context.waiting.get(id);
      if (pending) { pending.explicit = pending.explicit || retry; requests.push(pending.promise); continue; }
      const asset = this.data.media.find(item => item.media_id === id);
      if (!asset || asset.local_path || (asset.preview_error && !retry)) continue;
      const job = { asset, explicit: retry };
      job.promise = new Promise(resolve => { job.resolve = resolve; });
      context.waiting.set(id, job);
      requests.push(job.promise);
    }
    this.drainReaderMedia(context);
    return Promise.all(requests);
  },
  drainReaderMedia(context) {
    // 已经确定要整页重载：还在排队的不再发起，免得对旧版本的素材发必然失败的请求。
    if (context.reload) return;
    const current = () => this.current(context.epoch) && this._readerMedia === context && this._accessVerified !== false;
    const deny = error => {
      if (!current()) return;
      const copy = shareErrorOf(error);
      this._epoch = (this._epoch || 0) + 1;
      wx.hideShareMenu(); this.clearProtected();
      this.setData({ loading: false, loginRequired: copy.loginRequired, error: copy.text });
    };
    const run = async (id, job) => {
      let item, offline = false;
      try {
        const asset = await this.loadSharedAsset(job.asset, operationAttemptID('project-note-media-' + context.epoch));
        item = { ...asset, preview_pending: false };
        this._readerTimedOut = false;
      } catch (error) {
        if (!current()) return;
        const status = Number(error && error.statusCode);
        if ([401, 403].includes(status)) { deny(error); return; }
        // 实时链接跟着最新版本走：展示版本已更新时整页重新加载，而不是记成素材失败或分享已变更。
        if (status === 409) { context.reload = true; return; }
        if (status === 404) {
          context.validity = context.validity || this.readSharedView().finally(() => { context.validity = null; });
          const fresh = await context.validity;
          if (!this.sameReaderView(fresh, context.view)) {
            if (!this._memberProjectID && fresh.share && fresh.share.is_live) { context.reload = true; return; }
            deny(Object.assign(new Error('分享已变更'), { statusCode: 403 })); return;
          }
        }
        // 超时多半是弱网：之后新发起的下载改成逐个进行，免得几个请求互相抢带宽、一起超时。
        if (error && error.timedOut) this._readerTimedOut = true;
        offline = await networkOffline();
        if (!current()) return;
        item = { ...job.asset, local_path: '', preview_pending: false, preview_error: offline ? OFFLINE_MEDIA_ERROR : '素材加载失败' };
      }
      if (!current()) return;
      const patch = this.readerMediaPatch(this.data.view, this.data.media.map(asset => asset.media_id === id ? item : asset));
      const notice = patch.mediaFailuresCount ? (offline ? SHARE_ERROR.offline : SHARE_ERROR.media)
        : [SHARE_ERROR.media, SHARE_ERROR.offline].includes(this.data.notice) ? '' : this.data.notice;
      this.setData({ ...patch, notice });
    };
    while (current() && (this._readerActiveRequests || 0) < (this._readerTimedOut ? 1 : MEDIA_WORKERS) && context.waiting.size > 0) {
      const [id, job] = context.waiting.entries().next().value;
      context.waiting.delete(id);
      context.active.set(id, job);
      this._readerActiveRequests = (this._readerActiveRequests || 0) + 1;
      run(id, job).catch(deny).finally(() => {
        context.active.delete(id);
        this._readerActiveRequests -= 1;
        job.resolve();
        if (context.reload && this._readerMedia === context && current()) {
          // 等在途的素材请求收尾后再整页重载；还在排队的不再发起。
          for (const waiting of context.waiting.values()) waiting.resolve();
          context.waiting.clear();
          if (!context.active.size) { this._readerMedia = null; void this.loadShared(); }
          return;
        }
        if (this._readerMedia) this.drainReaderMedia(this._readerMedia);
      });
    }
  },
  loadReaderMediaItem(event) {
    const dataset = event.currentTarget.dataset || {};
    const ids = dataset.layout ? this.mediaForReaderProbe(dataset) : [String(dataset.id || '')];
    return this.queueReaderMedia(ids, true);
  },
  async loadShared() {
    const accountToken = String(wx.getStorageSync('token') || '');
    if (!accountToken) { this.clearProtected(); this.setData({ loading: false, loginRequired: true, error: '' }); return; }
    if (!this._memberProjectID && !/^[A-Za-z0-9_-]{8,256}$/.test(this._shareToken || '')) { this.clearProtected(); this.setData({ loading: false, loginRequired: false, error: SHARE_ERROR.gone }); return; }
    // 同一账号、同一分享的整页重载（实时链接跟进新版本）不丢客户正在写的反馈；换了账号或分享仍然清空。
    // 不看访问校验标记：切后台回来时，重验会先把它置为否定，再触发整页重载。
    const draft = this._accountToken === accountToken && this.data.view
      ? { shareID: String(this.data.view.share && this.data.view.share.share_id || ''), feedbackText: this.data.feedbackText, satisfaction: this.data.satisfaction }
      : null;
    this._accountToken = accountToken;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    // 切后台时记下的「待打开附件」不能被开头的清理冲掉：同账号、同分享时清理后放回。
    const wantedAttachment = draft ? this._attachmentWanted : '';
    wx.hideShareMenu(); this.clearProtected(); this._attachmentWanted = wantedAttachment; this.setData({ loading: true, loginRequired: false, error: '' });
    try {
      const view = await this.readSharedView();
      if (!this.current(epoch)) return;
      this._loadedView = view;
      if (!view || !view.version || (this._memberProjectID && (!view.project || view.project.project_id !== this._memberProjectID || view.version.version_id !== this._memberVersionID))) {
        throw Object.assign(new Error('分享已变更'), { statusCode: 403 });
      }
      const assets = [], seen = new Set();
      // 封面图打上标记：正文里只有 1 个视频时，渲染拿它作视频的画面（见 utils/project-note-media.js）。
      for (const asset of [{ ...view.version.cover, note_role: 'cover' }, ...(view.version.media || [])]) {
        if (!asset || !asset.media_id || seen.has(asset.media_id)) continue;
        seen.add(asset.media_id);
        assets.push({ ...asset, url: '', local_path: '', preview_pending: true });
      }
      this._accessVerified = true;
      // 仍是同一分享时，把没发出去的反馈放回去。
      const kept = draft && String(view.share && view.share.share_id || '') === draft.shareID ? { feedbackText: draft.feedbackText, satisfaction: draft.satisfaction } : {};
      await new Promise(resolve => this.setData({ view, updatedAtLabel: formatUpdatedAt(view.version.frozen_at), galleryPositions: {}, feedbackRows: feedbackRows(view), canConfirm: view.can_confirm === true,
        confirmed: !!view.confirmation, loading: false, notice: '', shareReady: !!view.share && !!this._shareToken,
        canReturnToEditor: designerPreview(view), galleryNote: noteLayoutOf(view.version, assets) === 'gallery',
        ...this.readerMediaPatch(view, assets), ...kept }, () => {
        if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
        void this.reportNamedView(epoch, view);
        this.resumeAttachment();
        resolve(this.measureReaderMedia(epoch, true));
      }));
    } catch (error) {
      if (!this.current(epoch)) return;
      const copy = shareErrorOf(error);
      wx.hideShareMenu(); this.clearProtected();
      this.setData({ loading: false, loginRequired: copy.loginRequired, error: copy.text });
    }
  },
  async revalidateShared() {
    const cached = this.data.view;
    if (!cached) return this.loadShared();
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this._accessVerified = false; this.closeProjectImageGallery(); this.stopReaderMedia();
    wx.hideShareMenu(); this.setData({ loading: true, loginRequired: false, error: '', notice: '' });
    try {
      const view = await this.readSharedView();
      if (!this.current(epoch)) return;
      const sameShare = this._memberProjectID
        ? String(view.project && view.project.project_id || '') === this._memberProjectID
        : String(view.share && view.share.share_id || '') === String(cached.share && cached.share.share_id || '');
      const sameVersion = String(view.version && view.version.version_id || '') === String(cached.version && cached.version.version_id || '');
      // 实时链接始终展示最新版本：版本变了就整页重新加载，而不是当作分享已变更。
      const live = !this._memberProjectID && !!(view.share && view.share.is_live);
      if (!sameShare || (!live && !sameVersion)) throw Object.assign(new Error('分享已变更'), { statusCode: 403 });
      if (!sameVersion) return this.loadShared();
      const sameRevision = String(view.version.revision || '') === String(cached.version.revision || '');
      if (!sameRevision) return this.loadShared();
      // Expired video credentials are renewed only when that video re-enters view.
      const media = this.data.media || [];
      const needsVideoRefresh = media.some(item => item.kind === 'video' && item.local_path);
      const patch = needsVideoRefresh ? this.readerMediaPatch(view, media.map(item => item.kind === 'video' && item.local_path
        ? { ...item, local_path: '', preview_pending: true } : item)) : { mediaFailuresCount: mediaFailureCount(media) };
      this._accessVerified = true;
      const displayedVersionID = String(this.data.view && this.data.view.version && this.data.view.version.version_id || '');
      if (!this.current(epoch) || displayedVersionID !== String(view.version.version_id || '')) return;
      const latestFeedback = this._lastFeedback;
      let displayedView = view;
      const feedbackIsCurrent = latestFeedback && latestFeedback.accountToken === this._accountToken && latestFeedback.actorID === currentAccountID() && latestFeedback.versionID === displayedVersionID;
      const feedbackApplied = !!(feedbackIsCurrent && latestFeedback.feedback && !(view.feedbacks || []).some(item => item.feedback_id === latestFeedback.feedback.feedback_id));
      if (feedbackApplied) displayedView = Object.assign({}, displayedView, { feedbacks: [...(displayedView.feedbacks || []), latestFeedback.feedback] });
      const latestConfirmation = this._lastConfirmation;
      const confirmationIsCurrent = latestConfirmation && latestConfirmation.accountToken === this._accountToken && latestConfirmation.actorID === currentAccountID() && latestConfirmation.versionID === displayedVersionID;
      const confirmationApplied = !!(confirmationIsCurrent && latestConfirmation.confirmation && !displayedView.confirmation);
      if (confirmationApplied) displayedView = Object.assign({}, displayedView, { confirmation: latestConfirmation.confirmation });
      const activeOwner = this._busyOwner && this._busyOwner.active && this._busyOwner.accountToken === this._accountToken && this._busyOwner.actorID === currentAccountID();
      const interactionApplied = feedbackApplied || confirmationApplied;
      await new Promise(resolve => this.setData({ view: displayedView, updatedAtLabel: formatUpdatedAt(displayedView.version && displayedView.version.frozen_at), feedbackRows: feedbackRows(displayedView), canConfirm: displayedView.can_confirm === true,
        confirmed: !!displayedView.confirmation, loading: false, activityLoading: false, busy: !!activeOwner,
        notice: activeOwner || interactionApplied ? this.data.notice : (patch.mediaFailuresCount ? SHARE_ERROR.media : ''), shareReady: !!displayedView.share && !!this._shareToken,
        canReturnToEditor: designerPreview(displayedView), ...patch }, () => {
        if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
        void this.reportNamedView(epoch, view);
        this.resumeAttachment();
        // 断网期间失败的素材，网络是在页面切到后台时恢复的（例如去系统设置开网络）：回到前台重验通过后补一次。
        if ((this.data.media || []).some(item => item.preview_error === OFFLINE_MEDIA_ERROR)) {
          void networkOffline().then(stillOffline => {
            if (!stillOffline && this.current(epoch) && this._accessVerified !== false) void this.retryMediaDownloads();
          });
        }
        resolve(this.measureReaderMedia(epoch, true));
      }));
    } catch (error) {
      if (!this.current(epoch)) return;
      const status = Number(error.statusCode);
      const copy = shareErrorOf(error);
      if ([401, 403, 404].includes(status) || copy.loginRequired) {
        wx.hideShareMenu(); this.clearProtected(); this.setData({ loading: false, loginRequired: copy.loginRequired, error: copy.loginRequired ? '' : copy.text });
        return;
      }
      this.setData({ loading: false, shareReady: false, canConfirm: false, error: copy.text });
    }
  },
  toggleReaderActivity() {
    if (!this._accessVerified || !this.data.shareReady || this.data.memberMode || this.data.canReturnToEditor) return;
    const readerPanel = this.data.readerPanel === 'activity' ? '' : 'activity';
    this.setData({ readerPanel });
    if (readerPanel === 'activity' && !this.data.activityLoaded) return this.loadActivityHistory();
  },
  async setActivityType(event) {
    const index = Number(event.detail.value), type = this.data.activityTypes[index]; if (!type) return;
    this._activityRequest = (this._activityRequest || 0) + 1;
    this.setData({ activityType: type.key, activityIndex: index, activityItems: [], activityPage: 0, activityCursors: [''], activityNextCursor: '', activityLoaded: false, activityLoading: false });
    await this.loadActivityHistory();
  },
  async loadActivityHistory(event) {
    if (!this.data.view || this.data.activityLoading || this._accessVerified === false) return;
    const direction = event && event.currentTarget && event.currentTarget.dataset.direction;
    let page = this.data.activityPage; const cursors = this.data.activityCursors.slice();
    if (direction === 'next') { if (!this.data.activityNextCursor) return; page++; cursors[page] = this.data.activityNextCursor; }
    if (direction === 'previous') { if (!page) return; page--; }
    const epoch = this._epoch, type = this.data.activityType, requestedVersionID = String(this.data.view.version.version_id || ''), request = this._activityRequest = (this._activityRequest || 0) + 1;
    this.setData({ activityLoading: true, notice: '' });
    try {
      const result = await api.getSharedProjectNoteHistory(this._shareToken, type, { limit: 30, cursor: cursors[page] || '', version_id: requestedVersionID });
      const displayedVersionID = String(this.data.view && this.data.view.version && this.data.view.version.version_id || '');
      if (!this.current(epoch) || request !== this._activityRequest || displayedVersionID !== requestedVersionID) return;
      const items = (result.items || []).map((item, index) => Object.assign({}, item, {
        key: item.feedback_id || item.resolution_id || item.confirmation_id || String(index),
        displayText: item.text || item.reply || '已确认此方案版本', satisfaction_label: satisfactionLabels[item.satisfaction] || '',
        displayTime: item.resolved_at || item.confirmed_at || item.created_at || '',
      }));
      this.setData({ activityItems: items, activityPage: page, activityCursors: cursors, activityNextCursor: result.next_cursor || '', activityLoaded: true, activityLoading: false });
    } catch (error) { if (this.current(epoch) && request === this._activityRequest) await this.readerFailure(error, '历史记录加载失败，可重试'); }
  },
  setFeedbackText(event) {
    const feedbackText = String(event.detail && event.detail.value || '');
    if (this._feedbackAttempt && this._feedbackAttempt.text !== feedbackText.trim()) this._feedbackAttempt = null;
    if (this._feedbackBusyAttempt) this._feedbackBusyAttempt.pendingText = feedbackText;
    this.setData({ feedbackText });
  },
  // 评论区、输入条和赞只给通过分享链接打开的客户：项目成员视图和设计师的发送预览不显示。
  // 分享没能重新核验时页面还留着正文，但互动要停：和底部栏的显示条件一致。
  canComment() { return !!this.data.shareReady && !!this.data.view && !this.data.memberMode && !this.data.canReturnToEditor; },
  openCommentComposer() { if (this.canComment()) this.setData({ commentComposerOpen: true }); },
  closeCommentComposer() { this.setData({ commentComposerOpen: false, composerKeyboardHeight: 0 }); },
  // 面板贴底固定，系统自带的键盘避让对它无效，按键盘高度自己抬。
  composerKeyboardChange(event) { this.setData({ composerKeyboardHeight: Number(event.detail && event.detail.height) || 0 }); },
  composerKeyboardClose() { this.setData({ composerKeyboardHeight: 0 }); },
  // 满意度选填：再点一次已选中的那档表示不选。
  pickSatisfaction(event) {
    const satisfaction = String(event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.value || '');
    if (!Object.prototype.hasOwnProperty.call(satisfactionLabels, satisfaction)) return;
    const next = this.data.satisfaction === satisfaction ? '' : satisfaction;
    if (this.data.satisfaction !== next) this._feedbackAttempt = null;
    if (this._feedbackBusyAttempt) this._feedbackBusyAttempt.pendingSatisfaction = next;
    this.setData({ satisfaction: next });
  },
  busyOwnerMatches(kind: string, attempt: unknown) {
    const owner = this._busyOwner;
    return !!(owner && owner.active && owner.kind === kind && owner.attempt === attempt && owner.accountToken === this._accountToken && owner.actorID === currentAccountID());
  },
  releaseBusyOwner(kind: string, attempt: unknown) {
    if (this.busyOwnerMatches(kind, attempt)) {
      this._busyOwner.active = false;
      this._busyOwner = null;
    }
  },
  async submitFeedback() {
    const text = this.data.feedbackText.trim();
    const satisfaction = this.data.satisfaction;
    if (!text || this.data.busy || !this.data.view || this._accessVerified === false) return;
    const shareID = String(this.data.view.share && this.data.view.share.share_id || '');
    let epoch = this._epoch; this.setData({ busy: true, notice: '', error: '' });
    try {
      let attempt = this._feedbackAttempt;
      for (let retry = 0; retry < 2; retry += 1) {
        const submittedVersionID = String(this.data.view.version.version_id || '');
        const signature = [shareID, submittedVersionID, text, satisfaction].join('\n');
        if (!attempt || attempt.signature !== signature) {
          attempt = { signature, text, key: api.mutationKey('project-note-feedback'), epoch, accountToken: this._accountToken, actorID: currentAccountID(), operationID: operationAttemptID('project-note-feedback'), versionID: submittedVersionID, pendingText: text, pendingSatisfaction: satisfaction };
          this._feedbackAttempt = attempt;
        }
        attempt.pendingText = text;
        attempt.pendingSatisfaction = satisfaction;
        this._feedbackBusyAttempt = attempt;
        this._busyOwner = { kind: 'feedback', attempt, accountToken: this._accountToken, actorID: currentAccountID(), active: true };
        this.setData({ busy: true });
        const feedback = await api.addSharedProjectNoteFeedback(this._shareToken, text, attempt.key, satisfaction, submittedVersionID, { actor_id: attempt.actorID, operation_id: attempt.operationID });
        const sameAttempt = this._feedbackAttempt === attempt;
        const sameIdentity = this._accountToken === attempt.accountToken && currentAccountID() === attempt.actorID && String(this.data.view && this.data.view.version && this.data.view.version.version_id || '') === attempt.versionID;
        const ownedBusy = this.busyOwnerMatches('feedback', attempt);
        // 账号或展示版本已经变了：这份回执不往当前页面上写，由各自的流程收尾。
        if (!sameIdentity) return;
        const view = Object.assign({}, this.data.view, { feedbacks: [...(this.data.view.feedbacks || []), feedback] });
        this._lastFeedback = { attempt, feedback, accountToken: attempt.accountToken, actorID: attempt.actorID, versionID: attempt.versionID };
        if (sameAttempt) this._feedbackAttempt = null;
        if (this._feedbackBusyAttempt === attempt) this._feedbackBusyAttempt = null;
        this.releaseBusyOwner('feedback', attempt);
        const patch: Record<string, unknown> = { view, feedbackRows: feedbackRows(view) };
        // 提交在途时客户继续输入或换了满意度：这条评论已经送达，照样进列表并提示，只是不清空正在输入的内容，输入面板也不收起。
        if (sameAttempt) Object.assign(patch, { feedbackText: '', satisfaction: '', commentComposerOpen: false, composerKeyboardHeight: 0 });
        if (ownedBusy) Object.assign(patch, { busy: false, notice: '评论已发送，设计师会看到。' });
        this.setData(patch);
        return;
      }
    } catch (error) {
      if (!this.current(epoch)) return;
      const attempt = this._feedbackAttempt || this._feedbackBusyAttempt;
      if (isVersionConflict(error)) {
        await this.revalidateShared();
        const stillOwned = attempt && this.busyOwnerMatches('feedback', attempt);
        this.releaseBusyOwner('feedback', attempt);
        if (stillOwned && this.data.view) this.setData({ feedbackText: attempt.pendingText || '', satisfaction: attempt.pendingSatisfaction || '', busy: false, notice: '方案已更新，请重新发送评论。' });
        return;
      }
      if ([401, 403, 404].includes(Number(error.statusCode))) {
        if (attempt && this._feedbackBusyAttempt === attempt) this._feedbackBusyAttempt = null;
        if (attempt) this.releaseBusyOwner('feedback', attempt);
        await this.readerFailure(error, '评论发送失败');
        return;
      }
      if (Number(error.statusCode) === 409) {
        if (attempt && this._feedbackBusyAttempt === attempt) this._feedbackBusyAttempt = null;
        if (attempt) this.releaseBusyOwner('feedback', attempt);
        await this.readerFailure(error, '评论发送失败');
        return;
      }
      if (attempt && this.busyOwnerMatches('feedback', attempt)) {
        this._feedbackBusyAttempt = null;
        this.releaseBusyOwner('feedback', attempt);
        this.setData({ busy: false, notice: ((error as Error & { message?: string }).message || '评论发送失败') + '，可重试' });
        return;
      }
      await this.readerFailure(error, '评论发送失败');
    }
  },
  // 赞不先在本地改：以接口返回的状态和计数为准，失败时界面不动。
  async toggleLike() {
    const view = this.data.view;
    if (!view || this.data.likeBusy || !this.canComment() || this._accessVerified === false) return;
    const displayedVersionID = String(view.version && view.version.version_id || ''), accountToken = this._accountToken, actorID = currentAccountID();
    const active = view.liked !== true;
    this.setData({ likeBusy: true });
    try {
      const state = await api.setSharedProjectNoteLike(this._shareToken, active, api.mutationKey('project-note-like'), displayedVersionID, { actor_id: actorID, operation_id: operationAttemptID('project-note-like') });
      // 回到前台会重新拉视图并换掉轮次，所以这里只认「页面还在、还是同一账号同一版本」。
      if (this._visible === false || this._accountToken !== accountToken || currentAccountID() !== actorID || String(this.data.view && this.data.view.version && this.data.view.version.version_id || '') !== displayedVersionID) return;
      this.setData({ view: Object.assign({}, this.data.view, { liked: state.active === true, like_count: Number(state.count) || 0 }), likeBusy: false });
    } catch (error) {
      if (this._visible === false) return;
      this.setData({ likeBusy: false });
      if ([401, 403, 404].includes(Number(error && error.statusCode))) { await this.readerFailure(error, '网络异常，请重试'); return; }
      if (isVersionConflict(error)) {
        // 版本变了会整页重载，没发出的评论草稿要留着。
        const draft = { feedbackText: this.data.feedbackText, satisfaction: this.data.satisfaction };
        await this.revalidateShared();
        if (this.data.view && !this.data.feedbackText && draft.feedbackText) this.setData(draft);
        return;
      }
      wx.showToast({ title: '网络异常，请重试', icon: 'none' });
    }
  },
  async confirmVersion() {
    if (!this.data.canConfirm || this.data.confirmed || this.data.busy || !this.data.view || this._accessVerified === false) return;
    let epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const attempt = { accountToken: this._accountToken, actorID: currentAccountID(), key: api.mutationKey('project-note-confirm'), operationID: operationAttemptID('project-note-confirm'), versionID: String(this.data.view.version.version_id || ''), epoch };
      this._confirmAttempt = attempt;
      this._confirmBusyAttempt = attempt;
      this._busyOwner = { kind: 'confirm', attempt, accountToken: this._accountToken, actorID: currentAccountID(), active: true };
      for (let retry = 0; retry < 2; retry += 1) {
        const confirmation = await api.confirmSharedProjectNote(this._shareToken, attempt.key, attempt.versionID, { actor_id: attempt.actorID, operation_id: attempt.operationID });
        const sameAttempt = this._confirmAttempt === attempt;
        const sameIdentity = this._accountToken === attempt.accountToken && currentAccountID() === attempt.actorID && String(this.data.view && this.data.view.version && this.data.view.version.version_id || '') === attempt.versionID;
        const ownedBusy = this.busyOwnerMatches('confirm', attempt);
        if (!sameAttempt || !sameIdentity) {
          if (sameIdentity && ownedBusy) {
            this._confirmBusyAttempt = null;
            this.releaseBusyOwner('confirm', attempt);
            this.setData({ busy: false });
          }
          return;
        }
        if (this._confirmBusyAttempt === attempt) this._confirmBusyAttempt = null;
        this.releaseBusyOwner('confirm', attempt);
        this._lastConfirmation = { attempt, confirmation, accountToken: attempt.accountToken, actorID: attempt.actorID, versionID: attempt.versionID };
        const patch: Record<string, unknown> = { view: Object.assign({}, this.data.view, { confirmation }), confirmed: true };
        if (ownedBusy) Object.assign(patch, { busy: false, notice: '已确认当前固定版本。设计师后续新版本需另行确认。' });
        this.setData(patch);
        return;
      }
    } catch (error) {
      if (!this.current(epoch)) return;
      const attempt = this._confirmBusyAttempt;
      if (isVersionConflict(error)) {
        await this.revalidateShared();
        const stillOwned = attempt && this.busyOwnerMatches('confirm', attempt) && this._confirmAttempt === attempt;
        this.releaseBusyOwner('confirm', attempt);
        if (stillOwned && this.data.view) this.setData({ busy: false, notice: '方案已更新，请重新确认最新版本。' });
        return;
      }
      if (Number(error.statusCode) === 409) {
        if (this._confirmBusyAttempt === attempt) this._confirmBusyAttempt = null;
        this.releaseBusyOwner('confirm', attempt);
        await this.readerFailure(error, '版本确认失败');
        return;
      }
      if ([401, 403, 404].includes(Number(error.statusCode))) {
        if (this._confirmBusyAttempt === attempt) this._confirmBusyAttempt = null;
        this.releaseBusyOwner('confirm', attempt);
        await this.readerFailure(error, '版本确认失败');
        return;
      }
      if (this.busyOwnerMatches('confirm', attempt)) {
        this._confirmBusyAttempt = null;
        this.releaseBusyOwner('confirm', attempt);
        this.setData({ busy: false, notice: ((error as Error & { message?: string }).message || '版本确认失败') + '，可重试' });
        return;
      }
      await this.readerFailure(error, '版本确认失败');
    }
  },
  async exportSharedProjectNoteWord() {
    if (!this.data.view || this.data.busy || this._accessVerified === false) return;
    const epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const filePath = await api.downloadSharedProjectNoteWord(this._shareToken);
      if (!this.current(epoch)) return;
      await new Promise((resolve, reject) => wx.openDocument({ filePath, fileType: 'docx', showMenu: false, success: resolve, fail: () => reject(new Error('Word 文件打开失败，请重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '已打开 Word 文件。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, 'Word 导出失败'); }
  },
  async saveOriginalImage(event) {
    if (!this.data.view || this.data.busy || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    if (!this.data.media.some(item => item.media_id === mediaID && item.kind === 'image')) return;
    const epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const filePath = await this.loadReaderOriginal(mediaID, 'project-note-save-original');
      if (!this.current(epoch)) return;
      await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath, success: resolve, fail: () => reject(new Error('原图未保存，请检查相册权限后重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '原图已保存到相册。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, '原图保存失败，请确认分享仍有效'); }
  },
  async openImage(event) {
    if (!this.current(this._epoch) || !this.data.view || this._accessVerified === false || this._openingImage) return;
    const dataset = event.currentTarget.dataset || {};
    const mediaID = String(dataset.id || '');
    if (!(this.data.media || []).some(item => item.media_id === mediaID && item.kind === 'image')) return;
    if (dataset.gallery) {
      const groups = this.data.view.version.body_format === 'article_v2' ? this.data.articleBlocks : this.data.mediaGroups;
      const group = groups.find(item => item.kind === 'gallery' && item.key === dataset.gallery);
      if (group) return this.openProjectImageGallery(group, mediaID, dataset.galleryItem);
    }
    const epoch = this._epoch, attempt = {};
    this._openingImage = attempt;
    this.setData({ notice: '正在加载高清图片…' });
    try {
      const filePath = await this.loadReaderOriginal(mediaID, 'project-note-open-image');
      if (!this.current(epoch) || this._accessVerified === false) return;
      this.setData({ notice: '' });
      wx.previewImage({ current: filePath, urls: [filePath], showmenu: false });
    } catch (error) {
      if (this.current(epoch)) await this.readerFailure(error, '高清图加载失败，请点击重试');
    } finally {
      if (this._openingImage === attempt) this._openingImage = null;
    }
  },
  async openProjectImageGallery(group, mediaID, slotID) {
    const gallery = this.selectComponent?.('#projectNoteImageGallery');
    if (!gallery || typeof gallery.open !== 'function') {
      this.setData({ notice: '全屏图片暂时无法打开，请重试。' });
      return;
    }
    const epoch = this._epoch, versionID = this.data.view.version.version_id;
    const current = () => this.current(epoch) && this._accessVerified === true && this.data.view?.version?.version_id === versionID;
    const images = group.items.map(item => ({ id: item.galleryItemKey, mediaID: item.media_id, preview: item.local_path }));
    const selected = images.find(item => item.id === slotID && item.mediaID === mediaID)
      || images.find(item => item.mediaID === mediaID);
    if (!selected) return;

    this.pauseRenderedVideos();
    return gallery.open({
      images,
      currentID: selected.id,
      startOriginal: true,
      isCurrent: current,
      load: async (id, variant) => {
        if (!current()) throw new Error('图片已过期');
        const slot = images.find(item => item.id === id);
        const asset = slot && this.data.media.find(item => item.media_id === slot.mediaID && item.kind === 'image');
        if (!asset) throw new Error('图片不可访问');
        try {
          const path = variant === 'original'
            ? await this.loadReaderOriginal(asset.media_id, 'project-note-open-image')
            : (await this.loadSharedAsset(asset, operationAttemptID('project-note-media-' + epoch))).local_path;
          if (!current()) throw new Error('图片已过期');
          return path;
        } catch (error) {
          if (current()) {
            const status = Number(error && error.statusCode);
            if (status === 409) await this.loadShared();
            else if ([401, 403, 404].includes(status)) await this.readerFailure(error, '图片加载失败，请重试');
          }
          throw error;
        }
      },
    });
  },
  closeProjectImageGallery() {
    this.selectComponent?.('#projectNoteImageGallery')?.close?.();
  },
  async openAttachment(event) {
    const epoch = this._epoch;
    if (!this.current(epoch) || !this.data.view || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    let asset = this.data.media.find(item => item.media_id === mediaID);
    if (!asset || asset.kind === 'image' || asset.kind === 'video') return;
    if (!asset.local_path) await this.queueReaderMedia([mediaID], true);
    if (!this.current(epoch)) {
      // 下载途中页面代际变了（切后台被微信中断，或实时链接跟进新版本后的整页重载）：记住这次点击，
      // 等回到前台、重载完成后接着下载并打开。
      this._attachmentWanted = mediaID;
      // 页面其实已经回到前台（例如切走又回来、重验完成后这次下载才被判定中断）：立刻接着来，
      // 不把这次点击留到下一次回前台才冒出来。重验或重载还在进行时，resumeAttachment 会留着它等完成回调。
      if (this._visible !== false) this.resumeAttachment();
      return;
    }
    if (!this.data.view || this._accessVerified === false) return;
    asset = this.data.media.find(item => item.media_id === mediaID);
    if (asset && asset.local_path) {
      // 下载得到的临时路径不一定带后缀，按素材的 MIME 指明文档类型；MIME 未知时不指定，交给微信按文件名判断。
      const fileType = asset.mime === 'application/pdf' ? 'pdf'
        : asset.mime === 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' ? 'docx'
        : asset.mime === 'application/vnd.openxmlformats-officedocument.presentationml.presentation' ? 'pptx' : '';
      wx.openDocument(Object.assign({ filePath: asset.local_path, showMenu: false, fail: () => wx.showToast({ title: '附件暂无法打开', icon: 'none' }) }, fileType ? { fileType } : {}));
    }
  },
  // 被打断的附件下载在页面重新可用后继续：回前台的重验与整页重载完成时各调用一次。
  resumeAttachment() {
    const mediaID = this._attachmentWanted;
    if (!mediaID || !this.current(this._epoch) || !this.data.view || this._accessVerified === false) return;
    this._attachmentWanted = '';
    void this.openAttachment({ currentTarget: { dataset: { id: mediaID } } });
  },
  goLogin() {
    if (!this._memberProjectID && /^[A-Za-z0-9_-]{8,256}$/.test(this._shareToken || '') && typeof this.requestPrivateNoteLogin === 'function' && this.requestPrivateNoteLogin() === true) return;
    wx.navigateTo({ url: '/pages/login/login?from=share-view' });
  },
  // T7.8 / P9：错误区联系客服跳平台客服页，不暴露设计师个人联系方式。
  openCustomerService() { wx.navigateTo({ url: '/pages/customerservice/customerservice' }); },
  retry() { return this._memberProjectID && !this._memberVersionID ? this.loadMemberDirectory() : this.data.view ? this.revalidateShared() : this.loadShared(); },
  // 失败项重试也进入同一个下载队列，避免与滚动加载占用两套并发。
  async retryMediaDownloads() {
    const epoch = this._epoch;
    const failed = (this.data.media || []).filter(item => item && !item.preview_pending && (item.preview_error || !item.local_path));
    if (!failed.length || !this.data.view || !this.current(epoch) || this._accessVerified === false) return;
    this.setData({ notice: '正在重新加载素材…' });
    await this.queueReaderMedia(failed.map(item => item.media_id), true);
    if (this.current(epoch) && this.data.view && this._accessVerified !== false) {
      this.setData({ notice: this.data.mediaFailuresCount ? SHARE_ERROR.media : '素材已重新加载。' });
    }
  },
  onShareAppMessage() {
    if (!this.data.shareReady || !this.data.view || !this._shareToken || this._accessVerified === false) return {};
    const version = this.data.view.version;
    const { contentShareFallbackImage } = require('../../utils/shareImage');
    return { imageUrl: contentShareFallbackImage(), title: version.title || '项目方案', path: '/pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(this._shareToken) };
  },
});
