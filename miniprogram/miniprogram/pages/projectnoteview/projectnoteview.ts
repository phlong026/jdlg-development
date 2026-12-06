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
const mediaFailureCount = media => (media || []).filter(item => item && (item.preview_error || !item.local_path)).length;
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
const isVersionConflict = (error: any) => Number(error && error.statusCode) === 409 && String(error && error.message || '').includes('方案版本已更新');
const eventID = () => 'project-note-open-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10);
const currentAccountID = () => {
  const user = wx.getStorageSync('userInfo') || {};
  return Number(user.id || user.actor_id || 0);
};
const operationAttemptID = prefix => prefix + '-' + Date.now() + '-' + Math.random().toString(36).slice(2, 12);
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
    return Object.assign({}, asset, { local_path: url, playback_expires_at: playback.expires_at || '', preview_error: '' });
  }
  return Object.assign({}, asset, { local_path: await api.downloadSharedProjectNoteMedia(token, asset.media_id, identity, versionID), preview_error: '' });
};

Page({
  onNoteGalleryChange(event) {
    this.setData({ galleryPositions: Object.assign({}, this.data.galleryPositions, { [event.currentTarget.dataset.key]: Number(event.detail.current) || 0 }) });
  },
  onResize(event) {
    const windowInfo = event.size || {}, media = fitNoteMedia(this.data.media, windowInfo);
    this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks: fitNoteBlocks(this.data.articleBlocks, media, windowInfo) });
  },
  onNoteVideoMetadata(event) {
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const media = noteVideoMetadata(this.data.media, event, windowInfo);
    this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks: fitNoteBlocks(this.data.articleBlocks, media, windowInfo) });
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
    satisfaction: '', satisfactionOptions: [{ value: 'very_satisfied', label: '非常满意' }, { value: 'needs_adjustment', label: '需要调整' }, { value: 'unsatisfied', label: '不太满意' }], readAcknowledged: false, acknowledgingRead: false,
    commentComposerOpen: false, composerKeyboardHeight: 0, likeBusy: false,
    updatedAtLabel: '', view: null, memberDirectory: null, articleBlocks: [], media: [], attachments: [], feedbackRows: [], feedbackText: '', canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false,
    mediaGroups: [], galleryPositions: {},
  },
  onLoad(options) {
    wx.hideShareMenu();
    this._shareToken = String(options && options.pns || '').trim();
    this._memberProjectID = String(options && options.project_id || '').trim();
    this.setData({ memberMode: !!this._memberProjectID });
    this._openEventID = eventID();
    this._openOperationID = operationAttemptID('project-note-open');
    this._openEventVersionID = '';
    this._openSentVersionID = '';
    this._openSent = false;
    this._visible = true;
  },
  onShow() {
    const token = String(wx.getStorageSync('token') || '');
    if (token !== this._accountToken) {
      this._accountToken = token; this._epoch = (this._epoch || 0) + 1;
      this._openEventID = eventID(); this._openOperationID = operationAttemptID('project-note-open'); this._openEventVersionID = ''; this._openSent = false; this._openSentVersionID = ''; this._openPending = null; this._feedbackAttempt = null;
      this.clearProtected();
    }
    this._visible = true;
    if (!token) { wx.hideShareMenu(); this.setData({ loading: false, loginRequired: true, error: '' }); return; }
    if (this._memberProjectID && !this._memberVersionID) return this.loadMemberDirectory();
    return this.data.view ? this.revalidateShared() : this.loadShared();
  },
  onHide() {
    this.pauseRenderedVideos();
    this._visible = false; this._epoch = (this._epoch || 0) + 1;
    this.releaseLifecycleBusy();
    // 切后台后旧操作不会再写回，操作锁必须复位，避免返回时永久 loading。
    this.setData({ acknowledgingRead: false, activityLoading: false, busy: false, likeBusy: false, composerKeyboardHeight: 0 });
    wx.hideShareMenu();
  },
  onUnload() { this.pauseRenderedVideos(); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.releaseLifecycleBusy(); this.clearProtected(); },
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
    this.setData({ activityType: 'feedbacks', activityIndex: 0, activityItems: [], activityPage: 0, activityCursors: [''], activityNextCursor: '', activityLoaded: false, activityLoading: false, view: null, memberDirectory: null, articleBlocks: [], media: [], mediaGroups: [], galleryPositions: {}, attachments: [], feedbackRows: [], canConfirm: false, confirmed: false, shareReady: false, canReturnToEditor: false, feedbackText: '', satisfaction: '', commentComposerOpen: false, composerKeyboardHeight: 0, likeBusy: false, readAcknowledged: false, acknowledgingRead: false, notice: '', busy: false });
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
      return Object.assign({}, asset, { local_path: playback.url, preview_error: '' });
    }
    return Object.assign({}, asset, { local_path: await member.download(this._memberProjectID, this._memberVersionID, asset.media_id), preview_error: '' });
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
      this._loadedView = view;
      const assets = [];
      // 封面图打上标记：正文里只有 1 个视频时，渲染拿它作视频的画面（见 utils/project-note-media.js）。
      if (view.version && view.version.cover) assets.push({ ...view.version.cover, note_role: 'cover' });
      for (const asset of view.version && view.version.media || []) if (!assets.some(item => item.media_id === asset.media_id)) assets.push(asset);
      // 分享读取与媒体下载分开：素材 404 只做素材级失败隔离，401/403 仍按撤权处理。
      // 媒体接口会先校验分享，404 也可能代表分享已失效：此时必须重新核验分享。
      let mediaFailed = false, shareValidity = null, shareReloadRequested = false;
      // T3.2：素材下载并发上限 4，避免弱网下同时发起过多请求。
      let media = new Array(assets.length);
      let mediaCursor = 0;
      const worker = async () => {
        while (mediaCursor < assets.length) {
          const index = mediaCursor++;
          const asset = assets[index];
          try { media[index] = await this.loadSharedAsset(asset, operationAttemptID('project-note-media-' + epoch)); continue; }
          catch (error) {
            const status = Number(error && error.statusCode);
            if ([401, 403].includes(status)) throw error;
            if (status === 404) {
              shareValidity = shareValidity || (async () => {
                try {
                  const fresh = await this.readSharedView();
                  const same = this._memberProjectID
                    ? !!(fresh && fresh.project && fresh.version && String(fresh.project.project_id || '') === this._memberProjectID && String(fresh.version.version_id || '') === this._memberVersionID)
                    : String(fresh.version && fresh.version.version_id || '') === String(view.version && view.version.version_id || '');
                  if (same) return { ok: true };
                  if (!this._memberProjectID && fresh.share && fresh.share.is_live) return { reload: true };
                  return { ok: false, error: Object.assign(new Error('分享内容已更新'), { statusCode: 403 }) };
                } catch (error) { return { ok: false, error }; }
              })();
              // 分享已失效：按真实错误语义清空受保护数据，不能继续展示正文/反馈。
              const verdict = await shareValidity;
              if (verdict.reload && !shareReloadRequested) {
                shareReloadRequested = true;
                return this.loadShared();
              }
              if (shareReloadRequested) return;
              if (!verdict.ok) throw verdict.error || Object.assign(new Error('分享不存在或已失效'), { statusCode: 404 });
            }
            mediaFailed = true;
            media[index] = Object.assign({}, asset, { local_path: '', preview_error: '素材加载失败' });
          }
        }
      };
      await Promise.all(Array.from({ length: Math.min(4, Math.max(1, assets.length)) }, () => worker()));
      if (!this.current(epoch)) return;
      const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
      media = fitNoteMedia(media, windowInfo);
      const width = windowInfo.windowWidth * 636 / 750;
      const articleBlocks = view.version.body_format === 'article_v2' ? fitNoteBlocks(renderArticleDocument(view.version.body, media, width, 'private-note'), media, windowInfo) : [];
      const attachments = media.filter(asset => asset.kind !== 'image' && asset.kind !== 'video');
      const canConfirm = view.can_confirm === true;
      const confirmed = !!view.confirmation;
      const updatedAtLabel = formatUpdatedAt(view.version && view.version.frozen_at);
      this._accessVerified = true;
      this.setData({ view, updatedAtLabel, media, mediaGroups: groupNoteImages(media, media, windowInfo), galleryPositions: {}, attachments, articleBlocks, feedbackRows: feedbackRows(view), canConfirm, confirmed, loading: false, notice: mediaFailed ? SHARE_ERROR.media : '', mediaFailuresCount: mediaFailureCount(media), shareReady: !!view.share && !!this._shareToken, canReturnToEditor: designerPreview(view) }, () => {
        if (!this.current(epoch)) return;
        if (!this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });

      });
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
    this._accessVerified = false;
    wx.hideShareMenu(); this.setData({ loading: true, loginRequired: false, error: '', notice: '' });
    try {
      const view = await this.readSharedView();
      if (!this.current(epoch)) return;
      const sameShare = this._memberProjectID
        ? String(view.project && view.project.project_id || '') === this._memberProjectID
        : String(view.share && view.share.share_id || '') === String(cached.share && cached.share.share_id || '');
      const sameVersion = String(view.version && view.version.version_id || '') === String(cached.version && cached.version.version_id || '');
      if (!sameShare || (!view.share.is_live && !sameVersion)) throw Object.assign(new Error('分享已变更'), { statusCode: 403 });
      if (!sameVersion) return this.loadShared();
      const unchanged = String(view.version && view.version.revision || '') === String(cached.version && cached.version.revision || '') && (this.data.media || []).length >= 0;
      const hasVideos = (this.data.media || []).some(item => item && item.kind === 'video');
      let media = this.data.media || [], articleBlocks = this.data.articleBlocks || [], videoRefreshFailed = false;
      if (hasVideos) {
        media = await Promise.all(media.map(async item => {
          if (!item || item.kind !== 'video') return item;
          try { return await this.loadSharedAsset(item, operationAttemptID('project-note-media-refresh-' + epoch)); }
          catch (error) {
            if ([401, 403].includes(Number(error && error.statusCode))) throw error;
            videoRefreshFailed = true;
            return Object.assign({}, item, { local_path: '', preview_error: '视频加载失败' });
          }
        }));
        if (!this.current(epoch)) return;
        const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
        media = fitNoteMedia(media, windowInfo);
        const width = windowInfo.windowWidth * 636 / 750;
        articleBlocks = view.version.body_format === 'article_v2' ? fitNoteBlocks(renderArticleDocument(view.version.body, media, width, 'private-note'), media, windowInfo) : [];
      }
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
      if (unchanged) {
        // 图片/文档复用本地文件；视频签名地址短时有效，每次回到页面单独刷新。
        const mediaFailures = media.some(item => item && (item.preview_error || !item.local_path));
        const mediaPatch = hasVideos ? { media, mediaGroups: groupNoteImages(media, media, wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync()), articleBlocks } : {};
        this.setData(Object.assign({ view: displayedView, updatedAtLabel: formatUpdatedAt(displayedView.version && displayedView.version.frozen_at), feedbackRows: feedbackRows(displayedView), canConfirm: displayedView.can_confirm === true, confirmed: !!displayedView.confirmation, loading: false, acknowledgingRead: false, activityLoading: false, busy: !!activeOwner, notice: activeOwner || interactionApplied ? this.data.notice : (mediaFailures || videoRefreshFailed ? SHARE_ERROR.media : ''), mediaFailuresCount: mediaFailureCount(media), shareReady: !!displayedView.share && !!this._shareToken, canReturnToEditor: designerPreview(displayedView) }, mediaPatch), () => {
          if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
        });
        return;
      }
      const pendingMediaFailures = media.some(item => item && (item.preview_error || !item.local_path));
      const mediaPatch = hasVideos ? { media, mediaGroups: groupNoteImages(media, media, wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync()), articleBlocks } : {};
      this.setData(Object.assign({ view: displayedView, updatedAtLabel: formatUpdatedAt(displayedView.version && displayedView.version.frozen_at), feedbackRows: feedbackRows(displayedView), canConfirm: displayedView.can_confirm === true, confirmed: !!displayedView.confirmation, loading: false, acknowledgingRead: false, activityLoading: false, busy: !!activeOwner, notice: activeOwner || interactionApplied ? this.data.notice : (pendingMediaFailures || videoRefreshFailed ? SHARE_ERROR.media : ''), mediaFailuresCount: mediaFailureCount(media), shareReady: !!displayedView.share && !!this._shareToken, canReturnToEditor: designerPreview(displayedView) }, mediaPatch), () => {
        if (this.current(epoch) && !this._memberProjectID && wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage'] });
      });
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
  async acknowledgeRead() {
    const displayedVersionID = String(this.data.view && this.data.view.version && this.data.view.version.version_id || '');
    if (!displayedVersionID || this.data.acknowledgingRead || this._openSent && this._openSentVersionID === displayedVersionID || this._accessVerified === false) return;
    const epoch = this._epoch;
    this.setData({ acknowledgingRead: true, notice: '' });
    await this.reportOpen();
    const readVersionID = String(this.data.view && this.data.view.version && this.data.view.version.version_id || '');
    const readAcknowledged = this._openSent && this._openSentVersionID === readVersionID;
    const sameAttempt = this._accountToken === String(wx.getStorageSync('token') || '') && this._openSent && this._openSentVersionID === readVersionID;
    if (this.current(epoch) || sameAttempt) this.setData({ acknowledgingRead: false, readAcknowledged, notice: readAcknowledged ? '已将当前账号的阅读回执发送给设计师。' : '回执发送失败，可重试；不影响继续查看方案。' });
  },
  async reportOpen() {
    if (!this.data.view || this._accessVerified === false || !this._accountToken || this._accountToken !== String(wx.getStorageSync('token') || '')) return;
    const accountToken = this._accountToken;
    const displayedVersionID = String(this.data.view.version.version_id || '');
    if (!displayedVersionID) return;
    if (this._openSent && this._openSentVersionID === displayedVersionID) return;
    if (this._openEventVersionID !== displayedVersionID) {
      this._openEventID = eventID();
      this._openOperationID = operationAttemptID('project-note-open');
      this._openEventVersionID = displayedVersionID;
      this._openSent = false;
      this._openSentVersionID = '';
    }
    const openEventID = this._openEventID;
    const actorID = currentAccountID();
    const operationID = this._openOperationID;
    if (this._openPending && this._openPending.accountToken === accountToken && this._openPending.actorID === actorID && this._openPending.eventID === openEventID && this._openPending.versionID === displayedVersionID) return this._openPending.promise;
    let epoch = this._epoch; const attempt = { accountToken, actorID, eventID: openEventID, operationID, versionID: displayedVersionID, promise: null };
    attempt.promise = (async () => {
      for (let retry = 0; retry < 2; retry += 1) {
        try {
          await api.openSharedProjectNote(this._shareToken, openEventID, displayedVersionID, { actor_id: actorID, operation_id: operationID });
          if (this._accountToken === accountToken && this._openEventID === openEventID && this._openOperationID === operationID && String(this.data.view && this.data.view.version && this.data.view.version.version_id || '') === displayedVersionID) {
            this._openSent = true;
            this._openSentVersionID = displayedVersionID;
          }
          return;
        } catch (error) {
          if (!this.current(epoch)) return;
          const status = Number(error && error.statusCode);
          if ([401, 403, 404].includes(status)) { await this.readerFailure(error, '回执发送失败，可重试'); return; }
          if (isVersionConflict(error)) { await this.revalidateShared(); return; }
          if (status === 409) { await this.readerFailure(error, '回执发送失败，可重试'); return; }
        }
      }
    })();
    this._openPending = attempt;
    try { await attempt.promise; } finally { if (this._openPending === attempt) this._openPending = null; }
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
        if (!sameAttempt || !sameIdentity) {
          if (sameIdentity && ownedBusy) {
            this._feedbackBusyAttempt = null;
            this.releaseBusyOwner('feedback', attempt);
            this.setData({ busy: false });
          }
          return;
        }
        const view = Object.assign({}, this.data.view, { feedbacks: [...(this.data.view.feedbacks || []), feedback] });
        this._lastFeedback = { attempt, feedback, accountToken: attempt.accountToken, actorID: attempt.actorID, versionID: attempt.versionID };
        if (sameAttempt) this._feedbackAttempt = null;
        if (this._feedbackBusyAttempt === attempt) this._feedbackBusyAttempt = null;
        this.releaseBusyOwner('feedback', attempt);
        const patch: Record<string, unknown> = { view, feedbackRows: feedbackRows(view), commentComposerOpen: false, composerKeyboardHeight: 0 };
        if (sameAttempt) Object.assign(patch, { feedbackText: '', satisfaction: '' });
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
      const media = this.data.media.find(item => item.media_id === mediaID && item.kind === 'image');
      const filePath = this._memberProjectID
        ? await require('../../utils/project-member-api').download(this._memberProjectID, this._memberVersionID, mediaID)
        : (await this.loadSharedAsset(media, operationAttemptID('project-note-save-original'))).local_path;
      if (!this.current(epoch)) return;
      await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath, success: resolve, fail: () => reject(new Error('原图未保存，请检查相册权限后重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '原图已保存到相册。' });
    } catch (error) { if (this.current(epoch)) await this.readerFailure(error, '原图保存失败，请确认分享仍有效'); }
  },
  openImage(event) {
    if (!this.current(this._epoch) || !this.data.view || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    const asset = this.data.media.find(item => item.media_id === mediaID && item.kind === 'image');
    if (asset && asset.local_path) wx.previewImage({ current: asset.local_path, urls: [asset.local_path], showmenu: false });
  },
  openAttachment(event) {
    if (!this.current(this._epoch) || !this.data.view || this._accessVerified === false) return;
    const mediaID = String(event.currentTarget.dataset.id || '');
    const asset = this.data.media.find(item => item.media_id === mediaID);
    if (asset && asset.local_path && asset.kind !== 'image' && asset.kind !== 'video') wx.openDocument({ filePath: asset.local_path, showMenu: false, fail: () => wx.showToast({ title: '附件暂无法打开', icon: 'none' }) });
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login?from=share-view' }); },
  // T7.8 / P9：错误区联系客服跳平台客服页，不暴露设计师个人联系方式。
  openCustomerService() { wx.navigateTo({ url: '/pages/customerservice/customerservice' }); },
  retry() { return this._memberProjectID && !this._memberVersionID ? this.loadMemberDirectory() : this.data.view ? this.revalidateShared() : this.loadShared(); },
  // D16：分享有效时定向重试失败素材，只重下失败项（并发上限 4）。
  async retryMediaDownloads() {
    if (!this.current(this._epoch) || !this.data.view || this._accessVerified === false) return;
    const failures = (this.data.media || []).filter(item => item && (item.preview_error || !item.local_path));
    if (!failures.length) return;
    const epoch = this._epoch;
    const expectedAccountToken = this._accountToken;
    const expectedActorID = currentAccountID();
    const expectedVersionID = String(this.data.view.version.version_id || '');
    const active = this._mediaRetryAttempt;
    if (active && active.active && active.accountToken === expectedAccountToken && active.actorID === expectedActorID && active.epoch === epoch && active.versionID === expectedVersionID && active.promise) return active.promise;
    const operationID = operationAttemptID('project-note-media-retry');
    const attempt: { accountToken: string; actorID: number; epoch: number; operationID: string; versionID: string; active: boolean; promise: Promise<void> | null } = { accountToken: expectedAccountToken, actorID: expectedActorID, epoch, operationID, versionID: expectedVersionID, active: true, promise: null };
    if (this._mediaRetryAttempt) this._mediaRetryAttempt.active = false;
    this._mediaRetryAttempt = attempt;
    this.setData({ notice: '正在重新加载素材…' });
    const updated = new Map();
    const ownsAttempt = () => this._mediaRetryAttempt === attempt && attempt.active && this._accountToken === attempt.accountToken && this._epoch === attempt.epoch && currentAccountID() === attempt.actorID;
    let reloadRequested = false;
    let cursor = 0, accessError, validity;
    const worker = async () => {
      while (ownsAttempt() && cursor < failures.length && !accessError) {
        const item = failures[cursor++];
        try { updated.set(item.media_id, await this.loadSharedAsset(item, attempt.operationID)); }
        catch (error) {
          if (!ownsAttempt()) return;
          if ([401, 403].includes(Number(error.statusCode))) {
            accessError = error;
            await this.readerFailure(error, '素材暂不可访问');
            return;
          }
          if (Number(error.statusCode) === 409) {
            reloadRequested = true;
            return;
          }
          if (Number(error.statusCode) === 404) {
            validity = validity || this.readSharedView();
            try {
              const fresh = await validity;
              const freshVersionID = String(fresh && fresh.version && fresh.version.version_id || '');
              if (freshVersionID && freshVersionID !== expectedVersionID && fresh.share && fresh.share.is_live) {
                reloadRequested = true;
                return;
              }
            }
            catch (failure) {
              if (!ownsAttempt()) return;
              accessError = failure;
              if ([401, 403, 404].includes(Number(failure.statusCode))) await this.readerFailure(failure, '素材暂不可访问');
            }
          }
        }
      }
    };
    attempt.promise = (async () => {
      await Promise.all([worker(), worker(), worker(), worker()]);
      if (reloadRequested && ownsAttempt()) {
        this._mediaRetryAttempt = null;
        return this.loadShared();
      }
      if (!ownsAttempt()) return;
      if (this._mediaRetryAttempt === attempt) this._mediaRetryAttempt = null;
      if (accessError) {
        this._epoch = (this._epoch || 0) + 1;
        wx.hideShareMenu(); this.clearProtected();
        this.setData({ loading: false, error: shareErrorOf(accessError).text });
        return;
      }
      const media = (this.data.media || []).map(item => updated.get(item.media_id) || item);
      const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
      const failuresLeft = mediaFailureCount(media);
      const version = this.data.view && this.data.view.version || {};
      const articleBlocks = version.body_format === 'article_v2' ? fitNoteBlocks(renderArticleDocument(version.body, media, windowInfo.windowWidth * 636 / 750, 'private-note'), media, windowInfo) : [];
      this.setData({ media, mediaGroups: groupNoteImages(media, media, windowInfo), articleBlocks, mediaFailuresCount: failuresLeft, notice: failuresLeft ? SHARE_ERROR.media : '素材已重新加载。' });
    })();
    return attempt.promise;
  },
  onShareAppMessage() {
    if (!this.data.shareReady || !this.data.view || !this._shareToken || this._accessVerified === false) return {};
    const version = this.data.view.version;
    const { contentShareFallbackImage } = require('../../utils/shareImage');
    return { imageUrl: contentShareFallbackImage(), title: version.title || '项目方案', path: '/pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(this._shareToken) };
  },
});
