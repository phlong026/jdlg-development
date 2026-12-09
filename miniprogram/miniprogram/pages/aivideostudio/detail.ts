// @ts-nocheck
'use strict';
const api = require('../../utils/ai-video-studio-api');
const phase3 = require('../../utils/phase3-api');
const statusText = status => ({ queued: '等待处理', submitting: '提交中', submitted: '已受理', running: '生成中', processing: '生成中', partial_success: '部分完成', completed: '已完成', failed: '失败', uncertain: '待核对', cancelled: '已取消' }[status] || '状态待确认');
const modeText = mode => ({ text: '文生视频', first_frame: '首帧图生', first_last_frame: '首尾帧', reference: '参考生成' }[mode] || '视频创作');

const pad = value => String(value).padStart(2, '0');
const durationText = value => {
  const seconds = Math.floor(Number(value));
  return Number.isFinite(seconds) && seconds > 0 ? pad(Math.floor(seconds / 60)) + ':' + pad(seconds % 60) : '';
};
const timeText = value => {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  const time = pad(date.getHours()) + ':' + pad(date.getMinutes());
  return date.toDateString() === new Date().toDateString() ? '今天 ' + time : (date.getMonth() + 1) + '月' + date.getDate() + '日 ' + time;
};

Page({
  data: { loading: true, error: '', batch: null, snapshot: {}, frames: [], createdLabel: '', results: [], statusLabel: '', players: [], loadingPreviewID: '', previewError: null, adoptingResultID: '', cancelling: false, noteAdoptionOpen: false, adoptionStep: 'project', adoptionProjects: [], adoptionNotes: [], adoptionPositions: [], adoptionPosition: 0, adoptionCursor: '', adoptionLoading: false, adoptionError: '', adoptionProject: null, adoptionTarget: null, adoptionPending: false },
  onLoad(options) { this._sessionEpoch = (this._sessionEpoch || 0) + 1; this._unloaded = false; this._frameHydration = null; this._playbackAttempt = null; this.id = options.batch_id; this.resultID = options.result_id || ''; this._token = String(wx.getStorageSync('token') || ''); this._visible = true; this.setData({ cancelling: false, adoptingResultID: '', players: [], loadingPreviewID: '', previewError: null }); this.load(); },
  onShow() {
    const token = String(wx.getStorageSync('token') || '');
    if (token !== this._token) {
      this._videoShareSheet = null;
      this._frameHydration = null;
      this.stopPolling(); this.abortDownload(); this.closeNoteAdoption(); this.closeVideoPreview(); this._contentAdoptionAttempt = null;
      this._token = token; this._epoch = (this._epoch || 0) + 1; this._visible = true;
      this.setData({ batch: null, snapshot: {}, frames: [], createdLabel: '', results: [], loading: !!token, error: token ? '' : '请先登录', adoptingResultID: '', cancelling: false });
      if (token) return this.load();
      return;
    }
    if (this._visible === false) { this._visible = true; return this.load(true); }
  },
  onHide() { this._videoShareSheet = null; this.closeNoteAdoption(); this.closeVideoPreview(); this._contentAdoptionAttempt = null; this.setData({ adoptingResultID: '' }); this._visible = false; this._epoch = (this._epoch || 0) + 1; this.stopPolling(); this.abortDownload(); },
  onUnload() { this._unloaded = true; this.onHide(); },
  current(epoch) { return !this._unloaded && this._token === String(wx.getStorageSync('token') || '') && (epoch === undefined || epoch === this._epoch); },
  session() { return { epoch: this._sessionEpoch, token: this._token }; },
  ownsSession(session) { return !!session && session.epoch === this._sessionEpoch && session.token === this._token && this.current(); },
  abortDownload() {
    const task = this._downloadTask, loading = this._downloadAttempt?.loading;
    this._downloadTask = null; this._downloadAttempt = null;
    if (task?.abort) task.abort();
    if ((task || loading) && typeof wx.hideLoading === 'function') wx.hideLoading();
  },
  stopPolling() { if (this._pollTimer) clearTimeout(this._pollTimer); this._pollTimer = null; },
  schedulePoll() {
    this.stopPolling();
    if (!this.current() || !this._visible || ['completed', 'partial_success', 'failed', 'cancelled'].includes((this.data.batch || {}).status)) return;
    this._pollTimer = setTimeout(() => { this._pollTimer = null; return this.load(true); }, Math.min(30000, 3000 * Math.pow(2, this._pollFailures || 0)));
  },
  onPullDownRefresh() { this.load().finally(() => wx.stopPullDownRefresh()); },
  async load(silent) {
    if (this._visible === false || !this.current()) return;
    this.stopPolling();
    const epoch = this._epoch = (this._epoch || 0) + 1;
    if (!this.id) { this.setData({ loading: false, error: '任务标识无效' }); return; }
    const quiet = silent === true;
    this.setData(quiet ? { error: '' } : { loading: !this.data.batch, error: '' });
    try {
      const batch = await api.getBatch(this.id);
      if (!this.current(epoch)) return;
      this._pollFailures = 0;
      const input = batch.snapshot || {};
      const snapshot = Object.assign({}, input, {
        mode_label: modeText(input.mode || batch.mode),
        resolution: String(input.resolution || '').toUpperCase(),
      });
      const outputs = this.resultID ? (batch.results || []).filter(item => item.result_id === this.resultID) : batch.results || [];
      if (this.resultID && !outputs.length) {
        this.closeVideoPreview();
        this._frameHydration = null;
        this.setData({ loading: false, batch: null, frames: [], results: [], error: '所选成片已不可用，请返回创作记录' });
        return;
      }
      const results = outputs.map(item => {
        const status = item.status === 'succeeded' ? 'completed' : item.status;
        const previous = this.data.results.find(row => row.result_id === item.result_id);
        return Object.assign({}, item, {
          status, status_label: statusText(status), duration_label: durationText(item.output_seconds), playback_url: previous && previous.playback_url || '',
          retained: !!item.stable_media_id || ['retained', 'ready', 'completed'].includes(item.retention_status),
        });
      });
      const previewResultID = this._playbackAttempt?.resultID || this.data.players[0]?.resultID;
      if (previewResultID && !results.some(item => item.result_id === previewResultID && item.status === 'completed')) this.closeVideoPreview();
      this.setData({ loading: false, batch: Object.assign({}, batch, { charge: batch.charge || {} }), snapshot, results, createdLabel: timeText(batch.created_at), statusLabel: statusText(batch.status) });
      void this.loadFrames(snapshot, !quiet);
    } catch (error) {
      if (!this.current(epoch)) return;
      const message = error.message || '任务加载失败';
      if ([401, 403, 404].includes(Number(error.statusCode))) {
        this._frameHydration = null;
        this.closeVideoPreview();
        this.abortDownload();
        this.closeNoteAdoption();
        this.setData({ loading: false, batch: null, snapshot: {}, frames: [], createdLabel: '', results: [], statusLabel: '', error: message });
        return;
      }
      this._pollFailures = Math.min(4, (this._pollFailures || 0) + 1);
      this.setData({ loading: false, error: message });
    }
    if (this.current(epoch)) this.schedulePoll();
  },
  async loadFrames(snapshot, refresh) {
    const frames = [
      { id: 'first', label: '首帧图片', mediaID: snapshot.first_frame_media_id },
      { id: 'last', label: '尾帧图片', mediaID: snapshot.last_frame_media_id },
    ].filter(frame => frame.mediaID);
    const key = JSON.stringify([this.id, snapshot.first_frame_media_id, snapshot.last_frame_media_id]);
    const now = Date.now();
    // Input images use ten-minute signed URLs. Task polling reuses the page's current preview.
    const sameFrames = this._frameHydration?.key === key;
    if (!refresh && sameFrames && this._frameHydration.expiresAt > now) return;
    const pending = this._frameHydration = { key, expiresAt: now + 8 * 60 * 1000 };
    const session = this.session();
    if (!sameFrames) this.setData({ frames: frames.map(({ id, label }) => ({ id, label, url: '' })) });
    const requests = new Map();
    const resolved = await Promise.all(frames.map(async frame => {
      try {
        if (!requests.has(frame.mediaID)) requests.set(frame.mediaID, api.getMedia(frame.mediaID));
        const media = await requests.get(frame.mediaID);
        const url = String(media?.preview_url || media?.url || '');
        const kind = media?.media_type || media?.kind;
        return { id: frame.id, label: frame.label, url: kind === 'image' ? (url.startsWith('/') ? api.ORIGIN + url : url) : '' };
      } catch (error) {
        if (this._frameHydration === pending && this.ownsSession(session)) {
          console.warn('[AI 视频] 任务图片读取失败', frame.id, error?.statusCode || '');
        }
        return { id: frame.id, label: frame.label, url: '' };
      }
    }));
    if (this._frameHydration === pending && this.ownsSession(session)) this.setData({ frames: resolved });
  },
  onFrameImageError(event) {
    const { index, url } = event.currentTarget.dataset;
    const frame = this.data.frames[index];
    if (!frame || frame.url !== url) return;
    const frames = this.data.frames.slice();
    frames[index] = Object.assign({}, frame, { url: '' });
    this.setData({ frames });
  },
  async cancelQueued() {
    if (this.data.cancelling || !(this.data.batch || {}).can_cancel) return;
    const session = this.session();
    this.setData({ cancelling: true, error: '' });
    try {
      await api.cancelBatch(this.id);
      if (this.ownsSession(session)) await this.load(true);
    } catch (error) { if (this.ownsSession(session)) this.setData({ error: error.message || '取消失败，任务可能已开始，请刷新状态' }); }
    finally { if (this.ownsSession(session)) this.setData({ cancelling: false }); }
  },
  async play(event) {
    const item = this.data.results[Number(event.currentTarget.dataset.index)];
    if (item?.status !== 'completed' || !item.result_id || this._visible === false || !this.current()) return;
    const resultID = item.result_id;
    if (resultID === this._playbackAttempt?.resultID || resultID === this.data.players[0]?.resultID) return;
    const session = this.session();
    const key = this._playerKey = (this._playerKey || 0) + 1;
    const attempt = this._playbackAttempt = { resultID };
    const ownsAttempt = () => this.ownsSession(session) && this._playbackAttempt === attempt && this._visible !== false;
    this.pauseActiveVideo();
    this.setData({ players: [], loadingPreviewID: resultID, previewError: null });
    try {
      const value = await api.playback(resultID);
      if (!ownsAttempt()) return;
      const results = this.data.results.slice();
      const index = results.findIndex(row => row.result_id === resultID && row.status === 'completed');
      if (index < 0) return;
      const url = String(value?.url || value?.playback_url || '');
      if (!url) throw new Error('暂未取得播放地址，请重试');
      const src = url.startsWith('/') ? api.ORIGIN + url : url;
      results[index] = Object.assign({}, results[index], { playback_url: src });
      this.setData({ results, players: [{ key, resultID, src }] });
    } catch (error) {
      if (ownsAttempt()) this.setData({ previewError: { resultID, message: error.message || '播放地址获取失败' } });
    } finally {
      if (ownsAttempt()) {
        this._playbackAttempt = null;
        this.setData({ loadingPreviewID: '' });
      }
    }
  },
  pauseActiveVideo() {
    const player = this.data.players[0];
    if (player && typeof wx.createVideoContext === 'function') wx.createVideoContext('studio-detail-video-' + player.key)?.pause();
  },
  closeVideoPreview() {
    this._playbackAttempt = null;
    this.pauseActiveVideo();
    if (this.data.players.length || this.data.loadingPreviewID || this.data.previewError) {
      this.setData({ players: [], loadingPreviewID: '', previewError: null });
    }
  },
  onVideoPreviewError(event) {
    const player = this.data.players[0];
    if (!player || !this.current() || this._visible === false || String(player.key) !== String(event.currentTarget.dataset.playerKey)) return;
    this.closeVideoPreview();
    this.setData({ previewError: { resultID: player.resultID, message: '视频播放失败，请重新播放' } });
  },
  download(event) {
    const item = this.data.results[Number(event.currentTarget.dataset.index)];
    if (item?.result_id) return this.exportVideo(item.result_id, 'album');
  },
  openVideoShare(event) {
    const item = this.data.results[Number(event.currentTarget.dataset.index)];
    if (item?.status !== 'completed' || !this._token || !this.current() || this._visible === false || this._downloadAttempt || this._videoShareSheet) return;
    const session = this.session();
    const sheet = this._videoShareSheet = {};
    const actions = typeof wx.shareFileMessage === 'function'
      ? [{ label: '转发视频给好友或群聊', mode: 'chat' }, { label: '保存视频发朋友圈', mode: 'moments' }]
      : [{ label: '保存到相册后分享', mode: 'moments' }];
    wx.showActionSheet({
      itemList: actions.map(action => action.label),
      success: result => {
        if (this._videoShareSheet !== sheet) return;
        this._videoShareSheet = null;
        const action = actions[result.tapIndex];
        if (action && this.ownsSession(session) && this._visible !== false) void this.exportVideo(item.result_id, action.mode);
      },
      fail: () => { if (this._videoShareSheet === sheet) this._videoShareSheet = null; },
    });
  },
  async exportVideo(resultID, mode) {
    if (!this._token || !this.current() || this._visible === false || this._downloadAttempt ||
      !this.data.results.some(item => item.result_id === resultID && (item.status === 'completed' || mode === 'album' && item.playback_url))) return;
    const session = this.session();
    const attempt = this._downloadAttempt = { loading: true };
    const current = () => this._downloadAttempt === attempt && this.ownsSession(session) && this._visible !== false;
    this.setData({ error: '' });
    wx.showLoading({ title: '正在下载' });
    try {
      const value = await api.playback(resultID);
      if (!current()) return;
      const url = String(value?.url || value?.playback_url || '');
      if (!url || !this.data.results.some(item => item.result_id === resultID)) throw new Error('视频暂不可用，请刷新后重试');
      const filePath = await new Promise((resolve, reject) => {
        this._downloadTask = wx.downloadFile({
          url: url.startsWith('/') ? api.ORIGIN + url : url,
          timeout: 60000,
          success: response => {
            if (response.statusCode === 200 && response.tempFilePath) resolve(response.tempFilePath);
            else reject(new Error('视频下载失败，请重试'));
          },
          fail: error => {
            const blocked = value?.delivery_type === 'direct' && /domain.*list/i.test(String(error?.errMsg || ''));
            reject(new Error(blocked ? '请先保存到创作素材，再分享这条视频' : '网络下载失败，请重试'));
          },
        });
      });
      if (!current()) return;
      this._downloadTask = null; attempt.loading = false; wx.hideLoading();
      // Only the local MP4 reaches WeChat; the playback URL is scoped to this account.
      await new Promise((resolve, reject) => {
        if (mode === 'chat') wx.shareFileMessage({ filePath, fileName: 'AI 视频.mp4', success: resolve, fail: reject });
        else wx.saveVideoToPhotosAlbum({ filePath, success: resolve, fail: reject });
      });
      if (!current() || mode === 'chat') return;
      if (mode === 'moments') wx.showModal({ title: '视频已保存', content: '可在微信聊天中选择相册视频，或到朋友圈从相册选取该视频发布。', showCancel: false });
      else wx.showToast({ title: '已保存到相册', icon: 'success' });
    } catch (error) {
      if (!current() || String(error?.errMsg || '').includes('cancel')) return;
      const fallback = mode === 'chat' ? '转发失败，请重试' : '保存相册失败，请重试';
      this.setData({ error: /auth deny|authorize/i.test(String(error?.errMsg || '')) ? '未获得相册权限，请在设置中允许后重试' : error?.message || fallback });
    } finally {
      if (this._downloadAttempt === attempt) {
        this._downloadTask = null; this._downloadAttempt = null;
        if (attempt.loading) wx.hideLoading();
      }
    }
  },
  async retain(event) {
    const session = this.session();
    const item = this.data.results[Number(event.currentTarget.dataset.index)], resultID = item && item.result_id;
    if (!resultID || item.retained) return;
    try {
      const value = await api.retain(resultID);
      if (!this.ownsSession(session)) return;
      const results = this.data.results.slice(), index = results.findIndex(row => row.result_id === resultID);
      if (index < 0) return;
      results[index] = Object.assign({}, results[index], { retained: true, retention_status: 'retained', stable_media_id: value.media_id || results[index].stable_media_id });
      this.setData({ results, error: '' });
    } catch (error) { if (this.ownsSession(session)) this.setData({ error: error.message || '素材留存失败，可稍后重试' }); }
  },
  adoptionCurrent(epoch) { return this.current() && this._visible !== false && epoch === this._adoptionEpoch; },
  closeNoteAdoption() {
    this._adoptionEpoch = (this._adoptionEpoch || 0) + 1;
    this._adoptionInput = null; this._adoptionMediaID = '';
    this.setData({ noteAdoptionOpen: false, adoptionProjects: [], adoptionNotes: [], adoptionPositions: [], adoptionTarget: null, adoptionProject: null, adoptionLoading: false, adoptionError: '', adoptionPending: false });
  },
  async startNoteAdoption(event) {
    const item = this.data.results[Number(event.currentTarget.dataset.index)];
    if (!item || !item.stable_media_id || this.data.adoptingResultID) return;
    this.closeNoteAdoption();
    this._adoptionMediaID = item.stable_media_id;
    const epoch = this._adoptionEpoch;
    this.setData({ noteAdoptionOpen: true, adoptionStep: 'project', adoptionPosition: 0, adoptionCursor: '' });
    try {
      const pending = api.pendingAdoption('project-note', this._adoptionMediaID);
      if (pending) {
        const target = await api.getProjectNoteAdoptionTarget(pending.project_id, pending.note_id);
        if (!this.adoptionCurrent(epoch)) return;
        this._adoptionInput = pending;
        this.setData({ adoptionStep: 'position', adoptionTarget: target, adoptionPending: true, adoptionPosition: pending.insert_at, adoptionPositions: [{ label: '重试上次选定位置', value: pending.insert_at }] });
        return;
      }
      return this.loadAdoptionProjects();
    } catch (error) { if (this.adoptionCurrent(epoch)) this.setData({ adoptionError: error.message || '项目加载失败' }); }
  },
  async loadAdoptionProjects(event) {
    const append = !!(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.more), epoch = this._adoptionEpoch;
    if (append && !this.data.adoptionCursor) return;
    this.setData({ adoptionLoading: true, adoptionError: '' });
    try {
      const page = await phase3.listProjectNoteProjects({ limit: 30, cursor: append ? this.data.adoptionCursor : '' });
      if (!this.adoptionCurrent(epoch)) return;
      this.setData({ adoptionLoading: false, adoptionProjects: append ? this.data.adoptionProjects.concat(page.items || []) : page.items || [], adoptionCursor: page.next_cursor || '' });
    } catch (error) { if (this.adoptionCurrent(epoch)) this.setData({ adoptionLoading: false, adoptionError: error.message || '项目加载失败' }); }
  },
  selectAdoptionProject(event) {
    const project = this.data.adoptionProjects.find(item => item.project_id === String(event.currentTarget.dataset.id));
    if (!project || this.data.adoptionLoading) return;
    this.setData({ adoptionProject: project, adoptionStep: 'note', adoptionCursor: '', adoptionNotes: [] });
    return this.loadAdoptionNotes();
  },
  async loadAdoptionNotes(event) {
    const append = !!(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.more), epoch = this._adoptionEpoch;
    if (!this.data.adoptionProject || (append && !this.data.adoptionCursor)) return;
    this.setData({ adoptionLoading: true, adoptionError: '' });
    try {
      const page = await phase3.getProjectNoteHistory(this.data.adoptionProject.project_id, 'notes', { limit: 30, cursor: append ? this.data.adoptionCursor : '' });
      if (!this.adoptionCurrent(epoch)) return;
      this.setData({ adoptionLoading: false, adoptionNotes: append ? this.data.adoptionNotes.concat(page.items || []) : page.items || [], adoptionCursor: page.next_cursor || '' });
    } catch (error) { if (this.adoptionCurrent(epoch)) this.setData({ adoptionLoading: false, adoptionError: error.message || '笔记加载失败' }); }
  },
  async selectAdoptionNote(event) {
    if (this.data.adoptionLoading || !this.data.adoptionProject) return;
    const noteID = String(event.currentTarget.dataset.id || ''), epoch = this._adoptionEpoch;
    if (!this.data.adoptionNotes.some(item => item.note_id === noteID)) return;
    this.setData({ adoptionLoading: true, adoptionError: '' });
    try {
      const target = await api.getProjectNoteAdoptionTarget(this.data.adoptionProject.project_id, noteID);
      if (!this.adoptionCurrent(epoch)) return;
      const blocks = target.blocks || [], positions = [{ value: 0, label: '放在正文最前面' }];
      blocks.forEach((block, index) => positions.push({ value: index + 1, label: '放在第 ' + (index + 1) + ' 块后：' + (block.text ? String(block.text).slice(0, 24) : block.kind === 'image' ? '图片' : block.kind === 'video' ? '视频' : '原内容') }));
      this._adoptionInput = null;
      this.setData({ adoptionLoading: false, adoptionStep: 'position', adoptionTarget: target, adoptionPositions: positions, adoptionPosition: positions.length - 1, adoptionPending: false });
    } catch (error) { if (this.adoptionCurrent(epoch)) this.setData({ adoptionLoading: false, adoptionError: error.message || '笔记读取失败' }); }
  },
  setAdoptionPosition(event) { if (!this.data.adoptionPending && !this.data.adoptionLoading) this.setData({ adoptionPosition: Number(event.detail.value) || 0 }); },
  async confirmNoteAdoption() {
    const target = this.data.adoptionTarget, epoch = this._adoptionEpoch;
    if (!target || this.data.adoptionLoading || !this._adoptionMediaID) return;
    const position = this.data.adoptionPositions[this.data.adoptionPosition];
    const input = this._adoptionInput || { project_id: target.project_id, note_id: target.note_id, expected_revision: target.revision, insert_at: position ? position.value : 0 };
    this._adoptionInput = input;
    this.setData({ adoptionLoading: true, adoptionError: '' });
    try {
      const saved = await api.adoptProjectNote(this._adoptionMediaID, input);
      if (!this.adoptionCurrent(epoch)) return;
      this.closeNoteAdoption();
      wx.navigateTo({ url: '/pages/projectnotes/projectnotes?project_id=' + encodeURIComponent(input.project_id) + '&note_id=' + encodeURIComponent(saved.note_id || input.note_id) + '&view=editor' });
    } catch (error) {
      if (!this.adoptionCurrent(epoch)) return;
      this.setData({ adoptionLoading: false, adoptionError: error.message || '插入失败，可重试原位置' });
    }
  },
  async adoptContent(event) {
    const item = this.data.results[Number(event.currentTarget.dataset.index)];
    if (!item || !item.stable_media_id || this.data.adoptingResultID) return;
    const attempt = { token: this._token, session: this.session() };
    this._contentAdoptionAttempt = attempt;
    const ownsAttempt = () => this._contentAdoptionAttempt === attempt && this.ownsSession(attempt.session) && this._visible !== false;
    this.setData({ adoptingResultID: item.result_id, error: '' });
    try {
      // Recover the exact pending target even when its former owner is no
      // longer selectable. A definitive server refusal releases that attempt.
      let input = api.pendingAdoption('content', item.stable_media_id);
      if (!input) {
        const context = await phase3.workbenchContext();
        if (!ownsAttempt()) return;
        const owners = context.owner_choices || (context.owners || []).map(owner_id => ({ owner_id, display_name: owner_id }));
        if (!owners.length) throw new Error('当前账号没有可用的内容归属');
        let owner = owners[0];
        if (owners.length > 1) owner = await new Promise((resolve, reject) => wx.showActionSheet({ itemList: owners.map(row => row.display_name), success: result => resolve(owners[result.tapIndex]), fail: reject }));
        if (!ownsAttempt() || !owner) return;
        input = { draft_instance_id: api.idempotencyKey(), owner_id: owner.owner_id, title: String(this.data.snapshot.name || this.data.batch && this.data.batch.name || 'AI 视频创作').slice(0, 80) };
      }
      const saved = await api.adoptContent(item.stable_media_id, input);
      if (!ownsAttempt()) return;
      this._contentAdoptionAttempt = null;
      this.setData({ adoptingResultID: '' });
      wx.navigateTo({ url: '/pages/contentedit/contentedit?id=' + encodeURIComponent(saved.content_id) });
    } catch (error) { if (ownsAttempt()) { this._contentAdoptionAttempt = null; this.setData({ adoptingResultID: '', error: /cancel/i.test(String(error && error.errMsg || '')) ? '已取消选择，视频保持不变' : (error.message || '内容草稿创建失败') }); } }
  },
});
