// @ts-nocheck
'use strict';
const api = require('../../utils/project-packages-api');
const { sendRenderedShareView, cancelRenderedShareView } = require('../../utils/private-share-view');
const { renderArticleDocument } = require('../../utils/article-document');
const { fitNoteMedia, fitNoteBlocks, groupNoteImages } = require('../../utils/project-note-media');

const labels = { very_satisfied: '非常满意', needs_adjustment: '基本满意，需要调整', unsatisfied: '不太满意' };
const eventID = () => 'package-read-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10);
const statusOf = error => Number(error && error.statusCode);
const privateFailure = status => [401, 403, 404, 428].includes(status);
const windowInfo = () => wx.getWindowInfo ? wx.getWindowInfo() : { windowWidth: 375, windowHeight: 667 };
const mediaClickID = event => String(event.currentTarget?.dataset?.id || '');
const fitPackageMedia = (media, window) => fitNoteMedia(media, window).map(item => {
  if (item.kind !== 'image') return item;
  const width = Math.max(1, Math.floor((Number(window.windowWidth) || 375) * 636 / 750));
  const maxHeight = Math.round((Number(window.windowHeight) || 667) * 0.62);
  const ratio = Number(item.width) > 0 && Number(item.height) > 0 ? Number(item.width) / Number(item.height) : 3 / 4;
  return { ...item, frameWidth: width, frameHeight: Math.max(1, Math.min(maxHeight, Math.round(width / ratio))) };
});
const frozenMedia = item => ({
  media_id: item.media_id, kind: item.kind, width: item.width, height: item.height,
  title: item.title, local_path: '',
});
const renderedMediaIDs = (blocks, positions) => (blocks || []).flatMap(block => {
  if (block.kind === 'gallery') return [block.items[positions[block.key] || 0]?.media_id].filter(Boolean);
  if (block.kind === 'layout') return block.packageRegions?.flatMap(region => region.previewIDs || []) || block.readerMediaIDs || [];
  return block.kind === 'image' || block.kind === 'video' ? [block.media_id] : [];
});

Page({
  onNoteGalleryChange(event) {
    const context = this._mediaScope;
    const dataset = event.currentTarget?.dataset || {}, key = dataset.key;
    const current = Number(event.detail?.current);
    const gallery = this.packageBlocks().find(item => item.kind === 'gallery' && item.key === key);
    if (!this.currentPackageMedia(context) || dataset.versionId !== context.versionID ||
        !gallery || !Number.isInteger(current) || current < 0 || current >= gallery.items.length) return;
    const previous = this.data.galleryPositions[key] || 0;
    this.setData({ galleryPositions: { ...this.data.galleryPositions, [key]: current } });
    if (event.detail?.source !== 'touch') {
      // A programmatic swiper update is not proof that its media is visible.
      if (previous !== current && context.selectedGallery === key) context.previewWanted = null;
      return;
    }
    context.selectedGallery = key;
    this.queuePackagePreviews(renderedMediaIDs([gallery], this.data.galleryPositions), key);
  },
  onResize(event) {
    const version = this.data.versionView?.version;
    if (version) this.setData(this.packagePresentation(version, this.data.media, event.size || {}));
  },
  onNoteVideoMetadata() {
    // Keep the frozen frame dimensions when the playable stream becomes available.
    // A device-probed stream ratio must not move the surrounding text.
  },
  onPackagePreviewError(event) {
    const id = mediaClickID(event), failed = String(event.currentTarget?.dataset?.src || '');
    const context = this._mediaScope, item = this.data.media.find(asset => asset.media_id === id && asset.kind === 'image');
    if (this.currentPackageMedia(context) && failed && item?.local_path === failed) this.patchPackageMedia(context, id, { local_path: '' });
  },
  onSharedNoteVideoError(event) {
    const id = mediaClickID(event), failed = String(event.currentTarget?.dataset?.src || '');
    const context = this._mediaScope, currentAsset = this.data.media.find(item => item.media_id === id && item.kind === 'video');
    if (!this.currentPackageMedia(context) || !currentAsset || (failed && failed !== currentAsset.local_path)) return;
    this.patchPackageMedia(context, id, { local_path: '', play_requested: false, preview_error: '视频播放失败' });
  },
  data: {
    loading: true, busy: false, loginRequired: false, error: '', notice: '', pageView: 'directory',
    directory: null, versionView: null, media: [], articleBlocks: [], feedbackText: '', satisfaction: '',
    mediaGroups: [], imageDownloads: [], galleryPositions: {},
    confirmed: false,
  },
  onLoad(options) {
    wx.hideShareMenu();
    this._packageToken = String(options && options.pps || '').trim();
    this._directoryView = null;
    this._packageViewAttempts = new Set();
    this._visible = true;
    this._confirmAttempts = new Map();
    this._feedbackDrafts = new Map(); this._feedbackAttempts = new Map(); this._feedbackDraftKey = '';
  },
  onShow() {
    const token = String(wx.getStorageSync('token') || '');
    const accountChanged = token !== this._accountToken;
    if (accountChanged) {
      this.cancelPackageViewRetries();
      this._packageViewAttempts = new Set();
      this._directoryView = null;
      this._accountToken = token; this._epoch = (this._epoch || 0) + 1;
      this._confirmAttempts = new Map();
    }
    if (!token) { this.clearProtected(); this.setData({ loading: false, loginRequired: true }); return; }
    this._visible = true;
    this.clearProtected(!accountChanged);
    return this.loadDirectory();
  },
  onHide() { this.cancelPackageViewRetries(); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.clearProtected(true); },
  onUnload() { this.cancelPackageViewRetries(); this._packageViewAttempts?.clear(); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.clearProtected(); },
  cancelPackageViewRetries() {
    for (const attempt of this._packageViewAttempts || []) cancelRenderedShareView(attempt);
  },
  feedbackDraftKey(versionView) {
    const version = versionView && versionView.version;
    if (!version || !version.version_id || !this._accountToken) return '';
    const delivery = versionView.package && versionView.package.delivery || this.data.directory && this.data.directory.delivery;
    return JSON.stringify([this._accountToken, this._packageToken, delivery && delivery.delivery_id || '', version.version_id]);
  },
  rememberFeedbackDraft() {
    const key = this._feedbackDraftKey;
    if (!key || key !== this.feedbackDraftKey(this.data.versionView) || this._accountToken !== String(wx.getStorageSync('token') || '')) return;
    if (!this.data.feedbackText && !this.data.satisfaction) this._feedbackDrafts.delete(key);
    else this._feedbackDrafts.set(key, { text: this.data.feedbackText, satisfaction: this.data.satisfaction });
  },
  clearProtected(preserveInput) {
    this._mediaScope = null;
    if (preserveInput) this.rememberFeedbackDraft();
    else { this._feedbackDrafts.clear(); this._feedbackAttempts.clear(); }
    this._versionRequest = (this._versionRequest || 0) + 1;
    this._feedbackDraftKey = '';
    this.setData({
      directory: null, versionView: null, media: [], mediaGroups: [], imageDownloads: [], galleryPositions: {}, articleBlocks: [], pageView: 'directory',
      feedbackText: '', satisfaction: '',
      confirmed: false, notice: '', error: '', loginRequired: false, loading: true, busy: false,
    });
  },
  current(epoch) { return this._visible && epoch === this._epoch && this._accountToken === String(wx.getStorageSync('token') || ''); },
  async loadDirectory() {
    if (!/^[A-Za-z0-9_-]{8,256}$/.test(this._packageToken)) { this.setData({ loading: false, error: '该分享资料暂不可访问。' }); return; }
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this._visible = true; this.setData({ loading: true, loginRequired: false, error: '' });
    try {
      const directory = await api.getSharedProjectPackage(this._packageToken);
      if (!this.current(epoch)) return;
      this._directoryView = this._directoryView || { eventID: eventID() };
      this._packageViewAttempts.add(this._directoryView);
      this.setData({ directory, loading: false, pageView: 'directory' }, () => {
        this.reportPackageView(directory, '', this._directoryView, epoch);
      });
    } catch (error) {
      if (this.current(epoch)) {
        if ([401, 403, 404].includes(Number(error.statusCode))) this.clearProtected();
        this.setData({ loading: false, loginRequired: Number(error.statusCode) === 401, error: Number(error.statusCode) === 401 ? '' : '该分享资料暂不可访问。' });
      }
    }
  },
  async openVersion(event) {
    const versionID = String(event.currentTarget.dataset.id || '');
    if (!versionID || this.data.busy) return;
    const epoch = this._epoch, request = this._versionRequest = (this._versionRequest || 0) + 1; this.setData({ busy: true, notice: '' });
    try {
      const versionView = await api.getSharedProjectPackageVersion(this._packageToken, versionID);
      if (!this.current(epoch) || request !== this._versionRequest) return;
      if (versionView?.version?.version_id !== versionID) throw new Error('方案版本与访问路径不一致');
      const cover = versionView.version.cover ? frozenMedia(versionView.version.cover) : null;
      const attachments = (versionView.version.media || []).map(frozenMedia);
      versionView.version = { ...versionView.version, cover, media: attachments };
      const assets = cover ? [{ ...cover, note_role: 'cover' }] : [];
      for (const asset of attachments) {
        if (!assets.some(item => item.media_id === asset.media_id)) assets.push(asset);
      }
      const presentation = this.packagePresentation(versionView.version, assets);
      const replies = new Map((versionView.resolutions || []).map(item => [item.feedback_id, item.reply || '']));
      versionView.feedbacks = (versionView.feedbacks || []).map(item => Object.assign({}, item, { resolution_reply: item.reply || replies.get(item.feedback_id) || '' }));
      const versionKey = String(versionView.version && versionView.version.version_id || versionID);
      this.rememberFeedbackDraft();
      this._feedbackDraftKey = this.feedbackDraftKey(versionView);
      const draft = this._feedbackDrafts.get(this._feedbackDraftKey) || { text: '', satisfaction: '' };
      const mediaContext = { epoch, request, versionID, token: this._packageToken, previews: new Map(), pending: new Set() };
      this._mediaScope = mediaContext;
      this.setData({ versionView, ...presentation, imageDownloads: presentation.media.filter(item => item.kind === 'image').map(item => item.media_id), galleryPositions: {}, pageView: 'version', feedbackText: draft.text, satisfaction: draft.satisfaction, busy: false, confirmed: !!versionView.confirmation }, () => {
        if (this.currentPackageMedia(mediaContext)) {
          if (versionKey === versionID) {
            const attempt = { eventID: eventID() };
            this._packageViewAttempts.add(attempt);
            this.reportPackageView(versionView.package, versionID, attempt, epoch);
          }
          this.loadFirstPackagePreviews(mediaContext);
        }
      });
    } catch (error) { if (this.current(epoch) && request === this._versionRequest) {
      if ([401, 403, 404].includes(Number(error.statusCode))) { this.clearProtected(); this.setData({ loading: false, error: error.message || '方案暂不可访问', loginRequired: Number(error.statusCode) === 401 }); }
      else this.setData({ busy: false, notice: error.message || '方案加载失败' });
    } }
  },
  reportPackageView(directory, versionID, attempt, epoch) {
    const delivery = directory && directory.delivery;
    if (!delivery || !delivery.delivery_id || !attempt) return;
    const isCurrent = () => {
      const userID = Number(wx.getStorageSync('userInfo')?.id || 0);
      const identity = this.__privateNoteIdentity;
      if (!this.current(epoch) || !identity || identity.shareToken !== this._packageToken ||
          identity.token !== this._accountToken || identity.userID !== userID || userID <= 0 ||
          userID === Number(delivery.sharer_id) || this.data.directory?.delivery?.delivery_id !== delivery.delivery_id) return false;
      return versionID ? this.data.pageView === 'version' && this.data.versionView?.version?.version_id === versionID
        : this.data.pageView === 'directory';
    };
    return sendRenderedShareView(attempt, isCurrent, id => api.viewSharedProjectPackage(this._packageToken, versionID, id));
  },
  handleBack() {
    this._mediaScope = null;
    this._versionRequest = (this._versionRequest || 0) + 1;
    if (this.data.pageView === 'version') {
      this.rememberFeedbackDraft(); this._feedbackDraftKey = '';
      this.setData({ pageView: 'directory', versionView: null, media: [], mediaGroups: [], imageDownloads: [], galleryPositions: {}, articleBlocks: [], feedbackText: '', satisfaction: '', notice: '', busy: false });
      return;
    }
    wx.navigateBack();
  },
  setFeedbackText(event) {
    if (!this.current(this._epoch) || !this._feedbackDraftKey || this._feedbackDraftKey !== this.feedbackDraftKey(this.data.versionView)) return;
    this.setData({ feedbackText: String(event.detail && event.detail.value || '') }); this.rememberFeedbackDraft();
  },
  setSatisfaction(event) {
    if (!this.current(this._epoch) || !this._feedbackDraftKey || this._feedbackDraftKey !== this.feedbackDraftKey(this.data.versionView)) return;
    const value = String(event.detail && event.detail.value || '');
    if (labels[value]) { this.setData({ satisfaction: value }); this.rememberFeedbackDraft(); }
  },
  async submitFeedback() {
    const text = this.data.feedbackText.trim(), version = this.data.versionView && this.data.versionView.version;
    const draftKey = this._feedbackDraftKey;
    if (!text || !version || this.data.busy || this.data.pageView !== 'version' || !this.current(this._epoch) || !draftKey || draftKey !== this.feedbackDraftKey(this.data.versionView)) return;
    const epoch = this._epoch, request = this._versionRequest;
    const satisfaction = this.data.satisfaction;
    const signature = JSON.stringify([text, satisfaction]);
    let attempt = this._feedbackAttempts.get(draftKey);
    if (!attempt || attempt.signature !== signature) {
      attempt = { signature, key: api.mutationKey('project-package-feedback'), text, satisfaction };
      this._feedbackAttempts.set(draftKey, attempt);
    }
    this.setData({ busy: true, notice: '' });
    try {
      const feedback = await api.addSharedProjectPackageFeedback(this._packageToken, version.version_id, attempt.text, attempt.satisfaction, attempt.key);
      if (!this.current(epoch) || request !== this._versionRequest || draftKey !== this._feedbackDraftKey || draftKey !== this.feedbackDraftKey(this.data.versionView)) return;
      const feedbacks = this.data.versionView.feedbacks || [];
      const versionView = Object.assign({}, this.data.versionView, { feedbacks: feedbacks.some(item => item.feedback_id === feedback.feedback_id) ? feedbacks : [...feedbacks, feedback] });
      if (this._feedbackAttempts.get(draftKey) === attempt) this._feedbackAttempts.delete(draftKey);
      const unchanged = this.data.feedbackText.trim() === attempt.text && this.data.satisfaction === attempt.satisfaction;
      this.setData({ versionView, feedbackText: unchanged ? '' : this.data.feedbackText, satisfaction: unchanged ? '' : this.data.satisfaction, busy: false, notice: '反馈已提交。' });
      this.rememberFeedbackDraft();
    } catch (error) { if (this.current(epoch) && request === this._versionRequest && draftKey === this._feedbackDraftKey && draftKey === this.feedbackDraftKey(this.data.versionView)) {
      if ([401, 403, 404].includes(Number(error.statusCode))) { this.clearProtected(); this.setData({ loading: false, loginRequired: Number(error.statusCode) === 401, error: error.message || '方案暂不可访问' }); }
      else this.setData({ busy: false, notice: error.message || '反馈提交失败' });
    } }
  },
  async confirmVersion() {
    const version = this.data.versionView && this.data.versionView.version;
    if (!version || !this.data.versionView.can_confirm || this.data.confirmed || this.data.busy) return;
    const epoch = this._epoch, request = this._versionRequest;
    const versionID = String(version.version_id || '');
    if (!this._confirmAttempts.has(versionID)) this._confirmAttempts.set(versionID, api.mutationKey('project-package-confirm'));
    const key = this._confirmAttempts.get(versionID);
    this.setData({ busy: true, notice: '' });
    try {
      const confirmation = await api.confirmSharedProjectPackageVersion(this._packageToken, versionID, key);
      if (!this.current(epoch) || request !== this._versionRequest) return;
      this._confirmAttempts.delete(versionID);
      this.setData({ versionView: Object.assign({}, this.data.versionView, { confirmation }), confirmed: true, busy: false, notice: '已确认当前固定版本。' });
    } catch (error) { if (this.current(epoch) && request === this._versionRequest) this.setData({ busy: false, notice: error.message || '版本确认失败' }); }
  },
  currentPackageMedia(context) {
    return !!context && this._mediaScope === context && this.current(context.epoch) && this._versionRequest === context.request &&
      this._packageToken === context.token && this.data.pageView === 'version' && this.data.versionView?.version?.version_id === context.versionID;
  },
  packagePresentation(version, list, window = windowInfo()) {
    const media = fitPackageMedia(list, window);
    const article = version.body_format === 'article_v2'
      ? renderArticleDocument(version.body, media, (window.windowWidth || 375) * 636 / 750, 'private-note', window.windowHeight, { nativeImages: true }) : [];
    const dimensions = new Map(media.map(item => [item.media_id, item]));
    const blocks = article.map(block => {
      const item = dimensions.get(block.media_id);
      if (item) return { ...block, frameWidth: block.inlineLayout ? block.width : item.frameWidth, frameHeight: block.inlineLayout ? block.height : item.frameHeight, play_requested: item.play_requested, preview_loading: item.preview_loading, preview_error: item.preview_error };
      if (block.kind !== 'layout' || !block.regions?.length) return block;
      // Keep the authored native region/overlay order. The compatibility HTML
      // cannot display a deferred foreground or dispatch its own original action.
      const packageRegions = block.regions.map(region => {
        if (region.kind !== 'background') return { key: region.key, html: region.html };
        const backgroundID = region.media_id;
        const previewIDs = [backgroundID, ...(region.foreground || [])
          .filter(segment => segment.kind === 'image').map(segment => segment.media_id)]
          .filter(id => dimensions.get(id)?.kind === 'image');
        return { key: region.key, backgroundID, previewIDs, part: { regions: [region] } };
      });
      return { kind: block.kind, key: block.key, packageRegions };
    });
    const groups = groupNoteImages(media, media, window);
    const applyPoster = items => {
      const cover = media.find(item => item.note_role === 'cover' && item.kind === 'image');
      return cover && items.filter(item => item.kind === 'video').length === 1
        ? items.map(item => item.kind === 'video' ? { ...item, poster: cover.local_path } : item) : items;
    };
    return { media, mediaGroups: applyPoster(groups), articleBlocks: fitNoteBlocks(blocks, media, window) };
  },
  packageBlocks() {
    return this.data.versionView?.version?.body_format === 'article_v2' ? this.data.articleBlocks : this.data.mediaGroups;
  },
  patchPackageMedia(context, id, patch) {
    if (!this.currentPackageMedia(context)) return;
    const media = this.data.media.map(item => item.media_id === id ? { ...item, ...patch } : item);
    this.setData(this.packagePresentation(this.data.versionView.version, media));
  },
  loadFirstPackagePreviews(context) {
    const queue = ids => { if (this.currentPackageMedia(context) && !context.selectedGallery) this.queuePackagePreviews(ids); };
    const fallback = () => queue(renderedMediaIDs(this.packageBlocks(), this.data.galleryPositions).slice(0, 2));
    if (!wx.createSelectorQuery) { fallback(); return; }
    let measured = false;
    const timer = setTimeout(() => { measured = true; fallback(); }, 200);
    wx.createSelectorQuery().selectAll('.package-media-probe').fields({ rect: true, dataset: true }, rows => {
      clearTimeout(timer);
      if (measured || !this.currentPackageMedia(context)) return;
      if (!rows || !rows.length) { fallback(); return; }
      const info = windowInfo(), positions = this.data.galleryPositions;
      const refs = rows.filter(box => box.bottom >= 0 && box.top <= (info.windowHeight || 667))
        .flatMap(box => {
          const dataset = box.dataset || {};
          if (dataset.id) return [dataset.id];
          if (dataset.region) {
            const region = this.packageBlocks().flatMap(block => block.packageRegions || []).find(item => item.key === dataset.region);
            return region?.previewIDs || [];
          }
          return renderedMediaIDs(this.packageBlocks().filter(item => item.key === (dataset.gallery || dataset.layout)), positions);
        });
      queue(refs.slice(0, 2));
    }).exec();
  },
  queuePackagePreviews(ids, galleryKey = '') {
    const context = this._mediaScope;
    if (!this.currentPackageMedia(context) || context.previewsUnavailable) return;
    // Store only the most recent measured/explicitly selected candidates, not
    // a backlog of slides the recipient has already passed.
    context.previewWanted = { ids, galleryKey, visible: !galleryKey || !wx.createSelectorQuery ? true : null };
    this.drainPackagePreviews(context);
  },
  drainPackagePreviews(context) {
    const wanted = context.previewWanted;
    if (!wanted || !this.currentPackageMedia(context) || context.previewsUnavailable || context.pending.size >= 2) return;
    const cover = this.data.media.find(item => item.kind === 'image' && item.note_role === 'cover');
    const videos = this.data.media.filter(item => item.kind === 'video');
    const candidates = wanted.ids.map(id => videos.length === 1 && videos[0].media_id === id && cover ? cover.media_id : id);
    const ready = new Set(candidates.filter(id => !context.previews.has(id) &&
      this.data.media.some(item => item.media_id === id && item.kind === 'image' && !item.local_path)));
    if (!ready.size || wanted.visible === false || wanted.measuring) return;
    if (wanted.visible === null) {
      // A queued swipe can scroll out of view while both slots are occupied.
      // Revalidate the actual gallery when starting, not when the swipe arrived.
      wanted.measuring = true;
      wx.createSelectorQuery().selectAll('.package-media-probe').fields({ rect: true, dataset: true }, rows => {
        if (!this.currentPackageMedia(context) || context.previewWanted !== wanted) return;
        wanted.measuring = false;
        wanted.visible = !!rows?.some(box => box.dataset?.gallery === wanted.galleryKey &&
          box.bottom > 0 && box.top < (windowInfo().windowHeight || 667));
        this.drainPackagePreviews(context);
      }).exec();
      return;
    }
    for (const id of ready) {
      if (context.pending.size >= 2) break;
      context.previews.set(id, true); context.pending.add(id);
      this.fetchPackagePreview(context, id);
    }
  },
  async fetchPackagePreview(context, id) {
    try {
      const path = await api.downloadSharedProjectPackageMediaPreview(context.token, context.versionID, id);
      if (path && this.currentPackageMedia(context)) this.patchPackageMedia(context, id, { local_path: path });
    } catch (error) {
      if (!this.currentPackageMedia(context)) return;
      const status = statusOf(error);
      if (status === 404) {
        // Old services do not register the dedicated small path. A new service can
        // also return 404 after revocation. Never replace it with a raw request.
        context.previewsUnavailable = true;
        context.versionVerification ||= api.getSharedProjectPackageVersion(context.token, context.versionID);
        try {
          const checked = await context.versionVerification;
          if (checked?.version?.version_id !== context.versionID) this.failPackageMediaAccess(context, 404);
        } catch (failure) {
          if (privateFailure(statusOf(failure))) this.failPackageMediaAccess(context, statusOf(failure));
        }
      } else if (privateFailure(status)) this.failPackageMediaAccess(context, status);
    } finally {
      context.pending.delete(id);
      this.drainPackagePreviews(context);
    }
  },
  failPackageMediaAccess(context, status) {
    if (!this.currentPackageMedia(context)) return;
    this.cancelPackageViewRetries();
    this.clearProtected();
    this.setData({ loading: false, loginRequired: status === 401, error: status === 401 ? '' : '方案暂不可访问。' });
  },
  async openImage(event, action = 'view') {
    const context = this._mediaScope;
    const asset = this.data.media.find(item => item.media_id === mediaClickID(event) && item.kind === 'image');
    if (!asset || !this.currentPackageMedia(context) || context.originalBusy) return;
    context.originalBusy = true;
    try {
      const original = await api.downloadSharedProjectPackageMedia(context.token, context.versionID, asset.media_id);
      if (!this.currentPackageMedia(context)) return;
      if (action === 'save') {
        try {
          await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath: original, success: resolve, fail: reject }));
          if (this.currentPackageMedia(context)) this.setData({ notice: '原图已保存。' });
        } catch (_) {
          if (this.currentPackageMedia(context)) this.setData({ notice: '保存失败，请检查相册权限。' });
        }
      } else wx.previewImage({ current: original, urls: [original], showmenu: false });
    } catch (error) {
      if (!this.currentPackageMedia(context)) return;
      if (privateFailure(statusOf(error))) this.failPackageMediaAccess(context, statusOf(error));
      else this.setData({ notice: '原图加载失败，请重试。' });
    } finally {
      context.originalBusy = false;
    }
  },
  saveImage(event) { return this.openImage(event, 'save'); },
  openPackageLayoutImage(event) {
    const context = this._mediaScope, dataset = event.currentTarget?.dataset || {};
    if (!this.currentPackageMedia(context) || dataset.versionId !== context.versionID) return;
    const id = String(dataset.id || event.detail?.mediaId || '');
    if (id) return this.openImage({ currentTarget: { dataset: { id } } });
  },
  async loadReaderMediaItem(event) {
    const context = this._mediaScope;
    if (!this.currentPackageMedia(context)) return;
    const layout = String(event.currentTarget?.dataset?.layout || '');
    if (layout) {
      const section = this.packageBlocks().find(item => item.key === layout);
      const id = (section?.readerMediaIDs || [])[0];
      if (id) return this.openImage({ currentTarget: { dataset: { id } } });
      return;
    }
    const id = mediaClickID(event), asset = this.data.media.find(item => item.media_id === id);
    if (!asset) return;
    if (asset.kind === 'image') return this.openImage(event);
    if (asset.kind !== 'video' || asset.preview_loading || asset.local_path) return;
    this.patchPackageMedia(context, id, { preview_loading: true, preview_error: '' });
    try {
      const playback = await api.getSharedProjectPackageMediaPlayback(context.token, context.versionID, id);
      const url = String(playback && playback.url || '');
      if (!url) throw new Error('视频播放地址获取失败');
      if (this.currentPackageMedia(context)) this.patchPackageMedia(context, id, { local_path: url, play_requested: true, preview_loading: false });
    } catch (error) {
      if (!this.currentPackageMedia(context)) return;
      if (privateFailure(statusOf(error))) this.failPackageMediaAccess(context, statusOf(error));
      else this.patchPackageMedia(context, id, { preview_loading: false, preview_error: '视频加载失败' });
    }
  },
  goLogin() { if (this.requestPrivateNoteLogin?.()) return; wx.navigateTo({ url: '/pages/login/login' }); },
  retry() { return this.data.pageView === 'version' && this.data.versionView ? null : this.loadDirectory(); },
});
