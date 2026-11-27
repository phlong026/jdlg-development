// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { renderArticleDocument } = require('../../utils/article-document');
const { fitNoteMedia, fitNoteBlocks, groupNoteImages, noteVideoMetadata } = require('../../utils/project-note-media');

// T7.8：按后端语义映射错误文案，不按状态码一刀切；不暴露设计师个人联系方式。
const SHARE_ERROR = {
  forbidden: '当前账号没有该项目的访问权限，请联系设计师。',
  changed: '分享内容已更新，请重新打开。',
  gone: '分享不存在或已失效，请让设计师重新分享。',
  projectGone: '该方案暂不可访问，请联系设计师。',
  media: '部分素材加载失败，可重试（分享本身有效）。',
  network: '加载失败，请重试。',
};
const MEDIA_WORKERS = 4;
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
const eventID = () => 'project-note-open-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10);
const feedbackRows = view => {
  const replies = new Map();
  for (const resolution of view && view.resolutions || []) replies.set(resolution.feedback_id, String(resolution.reply || ''));
  return (view && view.feedbacks || []).map(feedback => Object.assign({}, feedback, { resolution_reply: feedback.reply || replies.get(feedback.feedback_id) || '', satisfaction_label: satisfactionLabels[feedback.satisfaction] || '' }));
};
const designerPreview = view => {
  const user = wx.getStorageSync('userInfo') || {};
  const actorID = Number(user.id || user.actor_id || 0);
  return actorID > 0 && Number(view && view.share && view.share.sharer_id || 0) === actorID;
};
const loadSharedMedia = async (token, asset) => {
  if (asset && asset.kind === 'video') {
    const playback = await api.getSharedProjectNoteMediaPlayback(token, asset.media_id);
    const url = String(playback && playback.url || '');
    if (!url) throw new Error('视频播放地址获取失败');
    return Object.assign({}, asset, { local_path: url, playback_expires_at: playback.expires_at || '', preview_error: '', preview_pending: false });
  }
  return Object.assign({}, asset, { local_path: await api.downloadSharedProjectNoteMedia(token, asset.media_id, asset.kind === 'image' ? 'preview' : undefined), preview_error: '', preview_pending: false });
};

Page({
  onNoteGalleryChange(event) {
    const galleryPositions = { ...this.data.galleryPositions, [event.currentTarget.dataset.key]: Number(event.detail.current) || 0 };
    return new Promise(resolve => this.setData({ galleryPositions }, () => {
      if (typeof wx.createSelectorQuery !== 'function' && event.detail.source === 'touch' && this.data.view) {
        resolve(this.queueReaderMedia(this.mediaForReaderProbe({ gallery: event.currentTarget.dataset.key }), true));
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
    satisfaction: '', readAcknowledged: false, acknowledgingRead: false,
    view: null, memberDirectory: null, articleBlocks: [], media: [], attachments: [], feedbackRows: [], feedbackText: '', canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false,
    mediaGroups: [], galleryPositions: {},
  },
  onLoad(options) {
    wx.hideShareMenu();
    this._shareToken = String(options && options.pns || '').trim();
    this._memberProjectID = String(options && options.project_id || '').trim();
    this.setData({ memberMode: !!this._memberProjectID });
    this._openEventID = eventID();
    this._visible = true;
  },
  onShow() {
    const token = String(wx.getStorageSync('token') || '');
    if (token !== this._accountToken) {
      this._accountToken = token; this._epoch = (this._epoch || 0) + 1;
      this._openEventID = eventID(); this._openSent = false; this._openPending = null; this._feedbackAttempt = null;
      this.clearProtected();
    }
    this._visible = true;
    if (!token) { wx.hideShareMenu(); this.setData({ loading: false, loginRequired: true, error: '' }); return; }
    if (this._memberProjectID && !this._memberVersionID) return this.loadMemberDirectory();
    return this.data.view ? this.revalidateShared() : this.loadShared();
  },
  onHide() {
    this.pauseRenderedVideos();
    this.stopReaderMedia();
    this._visible = false; this._epoch = (this._epoch || 0) + 1; this._openingImage = null;
    // 切后台后旧操作不会再写回，三个操作锁必须复位，避免返回时永久 loading。
    this.setData({ acknowledgingRead: false, activityLoading: false, busy: false });
    wx.hideShareMenu();
  },
  onUnload() { this.pauseRenderedVideos(); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.clearProtected(); },
  pauseRenderedVideos() {
    if (typeof wx.createVideoContext !== 'function') return;
    const version = this.data.view && this.data.view.version;
    const items = version?.body_format === 'article_v2' ? this.data.articleBlocks : this.data.media;
    for (const item of items || []) {
      if (item.kind === 'video' && item.local_path) wx.createVideoContext('note-video-' + item.key, this).pause();
    }
  },
  current(epoch) { return this._visible !== false && epoch === this._epoch && this._accountToken === String(wx.getStorageSync('token') || ''); },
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
    this.stopReaderMedia();
    this.setData({ activityType: 'feedbacks', activityIndex: 0, activityItems: [], activityPage: 0, activityCursors: [''], activityNextCursor: '', activityLoaded: false, activityLoading: false, view: null, memberDirectory: null, articleBlocks: [], media: [], mediaGroups: [], galleryPositions: {}, attachments: [], feedbackRows: [], canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false, feedbackText: '', satisfaction: '', readAcknowledged: !!this._openSent, acknowledgingRead: false, notice: '', busy: false });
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
  async loadSharedAsset(asset) {
    if (!this._memberProjectID) return loadSharedMedia(this._shareToken, asset);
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
    return { media, mediaGroups: groupNoteImages(media, media, info), attachments: media.filter(item => item.kind !== 'image' && item.kind !== 'video'),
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
  queueReaderMedia(ids, retry = false) {
    const epoch = this._epoch, view = this.data.view;
    if (!view || !this.current(epoch) || this._accessVerified === false) return Promise.resolve();
    if (!this._readerMedia || this._readerMedia.epoch !== epoch) {
      this._readerMedia = { epoch, view, waiting: new Map(), active: new Map(), validity: null };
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
    const current = () => this.current(context.epoch) && this._readerMedia === context && this._accessVerified !== false;
    const deny = error => {
      if (!current()) return;
      const copy = shareErrorOf(error);
      this._epoch = (this._epoch || 0) + 1;
      wx.hideShareMenu(); this.clearProtected();
      this.setData({ loading: false, loginRequired: copy.loginRequired, error: copy.text });
    };
    const run = async (id, job) => {
      let item;
      try {
        const asset = await this.loadSharedAsset(job.asset);
        item = { ...asset, preview_pending: false };
      } catch (error) {
        if (!current()) return;
        const status = Number(error && error.statusCode);
        if ([401, 403].includes(status)) { deny(error); return; }
        if (status === 404) {
          context.validity = context.validity || this.readSharedView().finally(() => { context.validity = null; });
          const fresh = await context.validity;
          if (!this.sameReaderView(fresh, context.view)) { deny(Object.assign(new Error('分享已变更'), { statusCode: 403 })); return; }
        }
        item = { ...job.asset, local_path: '', preview_pending: false, preview_error: '素材加载失败' };
      }
      if (!current()) return;
      const patch = this.readerMediaPatch(this.data.view, this.data.media.map(asset => asset.media_id === id ? item : asset));
      const notice = patch.mediaFailuresCount ? SHARE_ERROR.media : this.data.notice === SHARE_ERROR.media ? '' : this.data.notice;
      this.setData({ ...patch, notice });
    };
    while (current() && (this._readerActiveRequests || 0) < MEDIA_WORKERS && context.waiting.size > 0) {
      const [id, job] = context.waiting.entries().next().value;
      context.waiting.delete(id);
      context.active.set(id, job);
      this._readerActiveRequests = (this._readerActiveRequests || 0) + 1;
      run(id, job).catch(deny).finally(() => {
        context.active.delete(id);
        this._readerActiveRequests -= 1;
        job.resolve();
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
    this._accountToken = accountToken;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    wx.hideShareMenu(); this.clearProtected(); this.setData({ loading: true, loginRequired: false, error: '' });
    try {
      const view = await this.readSharedView();
      if (!this.current(epoch)) return;
      if (!view || !view.version || (this._memberProjectID && (!view.project || view.project.project_id !== this._memberProjectID || view.version.version_id !== this._memberVersionID))) {
        throw Object.assign(new Error('分享已变更'), { statusCode: 403 });
      }
      const assets = [], seen = new Set();
      for (const asset of [view.version.cover, ...(view.version.media || [])]) {
        if (!asset || !asset.media_id || seen.has(asset.media_id)) continue;
        seen.add(asset.media_id);
        assets.push({ ...asset, url: '', local_path: '', preview_pending: true });
      }
      this._accessVerified = true;
      await new Promise(resolve => this.setData({ view, galleryPositions: {}, feedbackRows: feedbackRows(view), canConfirm: view.can_confirm === true,
        confirmed: !!view.confirmation, loading: false, notice: '', shareReady: !!view.share && !!this._shareToken,
        canReturnToEditor: designerPreview(view), ...this.readerMediaPatch(view, assets) }, () => {
        if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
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
    this._accessVerified = false; this.stopReaderMedia();
    wx.hideShareMenu(); this.setData({ loading: true, loginRequired: false, error: '', notice: '' });
    try {
      const view = await this.readSharedView();
      if (!this.current(epoch)) return;
      if (!this.sameReaderView(view, cached)) throw Object.assign(new Error('分享已变更'), { statusCode: 403 });
      const sameRevision = String(view.version.revision || '') === String(cached.version.revision || '');
      if (!sameRevision) return this.loadShared();
      // Expired video credentials are renewed only when that video re-enters view.
      const media = this.data.media || [];
      const needsVideoRefresh = media.some(item => item.kind === 'video' && item.local_path);
      const patch = needsVideoRefresh ? this.readerMediaPatch(view, media.map(item => item.kind === 'video' && item.local_path
        ? { ...item, local_path: '', preview_pending: true } : item)) : { mediaFailuresCount: mediaFailureCount(media) };
      this._accessVerified = true;
      await new Promise(resolve => this.setData({ view, feedbackRows: feedbackRows(view), canConfirm: view.can_confirm === true,
        confirmed: !!view.confirmation, loading: false, acknowledgingRead: false, activityLoading: false, busy: false,
        notice: patch.mediaFailuresCount ? SHARE_ERROR.media : '', shareReady: !!view.share && !!this._shareToken,
        canReturnToEditor: designerPreview(view), ...patch }, () => {
        if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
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
    const epoch = this._epoch, type = this.data.activityType, request = this._activityRequest = (this._activityRequest || 0) + 1;
    this.setData({ activityLoading: true, notice: '' });
    try {
      const result = await api.getSharedProjectNoteHistory(this._shareToken, type, { limit: 30, cursor: cursors[page] || '' });
      if (!this.current(epoch) || request !== this._activityRequest) return;
      const items = (result.items || []).map((item, index) => Object.assign({}, item, {
        key: item.feedback_id || item.resolution_id || item.confirmation_id || String(index),
        displayText: item.text || item.reply || '已确认此方案版本', satisfaction_label: satisfactionLabels[item.satisfaction] || '',
        displayTime: item.resolved_at || item.confirmed_at || item.created_at || '',
      }));
      this.setData({ activityItems: items, activityPage: page, activityCursors: cursors, activityNextCursor: result.next_cursor || '', activityLoaded: true, activityLoading: false });
    } catch (error) { if (this.current(epoch) && request === this._activityRequest) await this.readerFailure(error, '历史记录加载失败，可重试'); }
  },
  async acknowledgeRead() {
    if (!this.data.view || this.data.acknowledgingRead || this._openSent || this._accessVerified === false) return;
    const epoch = this._epoch;
    this.setData({ acknowledgingRead: true, notice: '' });
    await this.reportOpen();
    if (this.current(epoch)) this.setData({ acknowledgingRead: false, readAcknowledged: !!this._openSent, notice: this._openSent ? '已将当前账号的阅读回执发送给设计师。' : '回执发送失败，可重试；不影响继续查看方案。' });
  },
  async reportOpen() {
    if (this._openSent || !this.data.view || this._accessVerified === false || !this._accountToken || this._accountToken !== String(wx.getStorageSync('token') || '')) return;
    const accountToken = this._accountToken, openEventID = this._openEventID;
    if (this._openPending && this._openPending.accountToken === accountToken && this._openPending.eventID === openEventID) return this._openPending.promise;
    const epoch = this._epoch, attempt = { accountToken, eventID: openEventID, promise: null };
    attempt.promise = (async () => {
      for (let retry = 0; retry < 2; retry += 1) {
        try {
          await api.openSharedProjectNote(this._shareToken, openEventID);
          if (this.current(epoch) && this._accountToken === accountToken && this._openEventID === openEventID) this._openSent = true;
          return;
        } catch (error) {
          if (!this.current(epoch)) return;
          if ([401, 403, 404].includes(Number(error && error.statusCode))) { await this.readerFailure(error, '回执发送失败，可重试'); return; }
        }
      }
    })();
    this._openPending = attempt;
    try { await attempt.promise; } finally { if (this._openPending === attempt) this._openPending = null; }
  },
  setFeedbackText(event) {
    const feedbackText = String(event.detail && event.detail.value || '');
    if (this._feedbackAttempt && this._feedbackAttempt.text !== feedbackText.trim()) this._feedbackAttempt = null;
    this.setData({ feedbackText });
  },
  setSatisfaction(event) {
    const satisfaction = String(event.detail && event.detail.value || '');
    if (!Object.prototype.hasOwnProperty.call(satisfactionLabels, satisfaction)) return;
    if (this.data.satisfaction !== satisfaction) this._feedbackAttempt = null;
    this.setData({ satisfaction });
  },
  async submitFeedback() {
    const text = this.data.feedbackText.trim();
    if (!text || this.data.busy || !this.data.view || this._accessVerified === false) return;
    const shareID = String(this.data.view.share && this.data.view.share.share_id || '');
    const versionID = String(this.data.view.version && this.data.view.version.version_id || '');
    const signature = [shareID, versionID, text, this.data.satisfaction].join('\n');
    if (!this._feedbackAttempt || this._feedbackAttempt.signature !== signature) this._feedbackAttempt = { signature, text, key: api.mutationKey('project-note-feedback') };
    const attempt = this._feedbackAttempt;
    const epoch = this._epoch; this.setData({ busy: true, notice: '', error: '' });
    try {
      const feedback = await api.addSharedProjectNoteFeedback(this._shareToken, text, attempt.key, this.data.satisfaction);
      if (!this.current(epoch)) return;
      const view = Object.assign({}, this.data.view, { feedbacks: [...(this.data.view.feedbacks || []), feedback] });
      const sameAttempt = this._feedbackAttempt === attempt;
      if (sameAttempt) this._feedbackAttempt = null;
      this.setData(Object.assign({ view, feedbackRows: feedbackRows(view), busy: false, notice: '反馈已提交给设计师。' }, sameAttempt ? { feedbackText: '', satisfaction: '' } : {}));
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, '反馈提交失败'); }
  },
  async confirmVersion() {
    if (!this.data.canConfirm || this.data.confirmed || this.data.busy || !this.data.view || this._accessVerified === false) return;
    const epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const confirmation = await api.confirmSharedProjectNote(this._shareToken, api.mutationKey('project-note-confirm'));
      if (!this.current(epoch)) return;
      this.setData({ view: Object.assign({}, this.data.view, { confirmation }), confirmed: true, busy: false, notice: '已确认当前固定版本。设计师后续新版本需另行确认。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, '版本确认失败'); }
  },
  async exportSharedProjectNoteWord() {
    if (!this.data.view || this.data.busy || this._accessVerified === false) return;
    const epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const filePath = await api.downloadSharedProjectNoteWord(this._shareToken);
      if (!this.current(epoch)) return;
      await new Promise((resolve, reject) => wx.openDocument({ filePath, fileType: 'docx', showMenu: true, success: resolve, fail: () => reject(new Error('Word 文件打开失败，请重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '已打开当前固定版本的 Word 文件。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, 'Word 导出失败'); }
  },
  async saveOriginalImage(event) {
    if (!this.data.view || this.data.busy || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    if (!this.data.media.some(item => item.media_id === mediaID && item.kind === 'image')) return;
    const epoch = this._epoch; this.setData({ busy: true, notice: '' });
    try {
      const filePath = this._memberProjectID
        ? await require('../../utils/project-member-api').download(this._memberProjectID, this._memberVersionID, mediaID)
        : await api.downloadSharedProjectNoteMedia(this._shareToken, mediaID);
      if (!this.current(epoch)) return;
      await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath, success: resolve, fail: () => reject(new Error('原图未保存，请检查相册权限后重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '原图已保存到相册。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, '原图保存失败，请确认分享仍有效'); }
  },
  async openImage(event) {
    if (!this.current(this._epoch) || !this.data.view || this._accessVerified === false || this._openingImage) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    if (!(this.data.media || []).some(item => item.media_id === mediaID && item.kind === 'image')) return;
    const epoch = this._epoch, attempt = {};
    this._openingImage = attempt;
    this.setData({ notice: '正在加载高清图片…' });
    try {
      const filePath = this._memberProjectID
        ? await require('../../utils/project-member-api').download(this._memberProjectID, this._memberVersionID, mediaID)
        : await api.downloadSharedProjectNoteMedia(this._shareToken, mediaID);
      if (!this.current(epoch) || this._accessVerified === false) return;
      this.setData({ notice: '' });
      wx.previewImage({ current: filePath, urls: [filePath], showmenu: false });
    } catch (error) {
      if (this.current(epoch)) await this.readerFailure(error, '高清图加载失败，请点击重试');
    } finally {
      if (this._openingImage === attempt) this._openingImage = null;
    }
  },
  async openAttachment(event) {
    const epoch = this._epoch;
    if (!this.current(epoch) || !this.data.view || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    let asset = this.data.media.find(item => item.media_id === mediaID);
    if (!asset || asset.kind === 'image' || asset.kind === 'video') return;
    if (!asset.local_path) await this.queueReaderMedia([mediaID], true);
    if (!this.current(epoch) || !this.data.view || this._accessVerified === false) return;
    asset = this.data.media.find(item => item.media_id === mediaID);
    if (asset && asset.local_path) wx.openDocument({ filePath: asset.local_path, showMenu: false, fail: () => wx.showToast({ title: '附件暂无法打开', icon: 'none' }) });
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login?from=share-view' }); },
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
