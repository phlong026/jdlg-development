'use strict';

const api = require('../../../../utils/ai-video-studio-api');

const statuses = {
  queued: '等待处理', submitting: '提交中', submitted: '已受理', running: '生成中', processing: '生成中',
  partial_success: '部分完成', completed: '已完成', failed: '失败', uncertain: '待核对', cancelled: '已取消',
};
const terminal = status => ['completed', 'partial_success', 'failed', 'cancelled'].includes(status);
const state = () => ({ batch: null, results: [], statusLabel: '', loadError: '', actionError: '', loading: false, playingID: '', cancelling: false });
const token = () => String(wx.getStorageSync('token') || '');

Component({
  properties: {
    batchId: { type: String, value: '', observer() { if (this._attached) this.syncBatch(); } },
  },
  data: state(),
  lifetimes: {
    attached() {
      this._attached = this._visible = true;
      return this.syncBatch();
    },
    detached() {
      this._attached = this._visible = false;
      this.invalidate();
    },
  },
  pageLifetimes: {
    show() {
      if (this._visible) return;
      this._visible = true;
      return this.syncBatch();
    },
    hide() {
      this._visible = false;
      this.invalidate();
      // Stop playback and discard signed URLs when leaving the page.
      this.setData({ results: this.data.results.map(item => ({ ...item, playback_url: '' })), playingID: '', cancelling: false });
    },
  },
  methods: {
    stopPolling() {
      if (this._timer != null) clearTimeout(this._timer);
      this._timer = null;
    },
    invalidate() {
      this.stopPolling();
      this._request = null;
      this._action = null;
      this._cancel = null;
    },
    syncBatch(manual = false) {
      const batchID = this.data.batchId;
      const currentToken = token();
      if (batchID !== this._batchID) {
        this.invalidate();
        this._batchID = batchID;
        this._ownerToken = currentToken;
        this._failures = 0;
        this.setData(state());
      }
      if (!this._attached || !this._visible || !batchID) return;
      if (!currentToken || (this._ownerToken && this._ownerToken !== currentToken)) {
        this.invalidate();
        this.setData({ ...state(), loadError: currentToken ? '账号已切换，请重新进入' : '请先登录' });
        return;
      }
      this._ownerToken = currentToken;
      return this.loadBatch(manual);
    },
    current() {
      return this._attached && this._visible && !!this._batchID && this._ownerToken === token();
    },
    retry() { return this.syncBatch(true); },
    schedulePoll() {
      this.stopPolling();
      if (!this.current() || this._cancel || terminal(this.data.batch?.status)) return;
      const delay = Math.min(30000, 3000 * Math.pow(2, this._failures || 0));
      this._timer = setTimeout(() => { this._timer = null; return this.syncBatch(); }, delay);
    },
    async loadBatch(manual = false) {
      if (!this.current() || this._request || this._cancel) return;
      this.stopPolling();
      const request = this._request = {};
      const ownsRequest = () => this.current() && this._request === request;
      let retryable = true;
      this.setData({ loading: manual || (!this.data.batch && !this.data.loadError) });
      try {
        const batch = await api.getBatch(this._batchID);
        if (!ownsRequest()) return;
        if (!batch || !batch.status || (batch.batch_id && batch.batch_id !== this._batchID)) throw new Error('任务状态暂不可读，请重试');
        const previousURLs = new Map(this.data.results.map(item => [item.result_id, item.playback_url]));
        const results = (batch.results || []).map(item => {
          const status = item.status === 'succeeded' ? 'completed' : item.status;
          return {
            result_id: item.result_id, status, statusLabel: statuses[status] || '状态待确认',
            errorMessage: status === 'failed' ? (item.error_message || '此条视频生成失败') : '',
            playback_url: status === 'completed' ? (previousURLs.get(item.result_id) || '') : '',
          };
        });
        this._failures = 0;
        const charge = batch.charge || {};
        this.setData({
          loading: false, loadError: '', results, statusLabel: statuses[batch.status] || '状态待确认',
          batch: { status: batch.status, canCancel: !!batch.can_cancel, estimated: charge.quoted_stones || charge.total_stones || 0,
            settled: charge.settled_stones || 0, refunded: charge.released_stones || 0 },
        });
      } catch (error) {
        if (!ownsRequest()) return;
        this._failures = Math.min(4, (this._failures || 0) + 1);
        retryable = ![401, 403, 404].includes(Number(error.statusCode));
        this.setData(retryable ? { loading: false, loadError: error.message || '任务状态读取失败' }
          : { ...state(), loadError: error.message || '无法读取该任务' });
      } finally {
        if (ownsRequest()) {
          this._request = null;
          if (retryable) this.schedulePoll();
        }
      }
    },
    async cancelQueued() {
      if (!this.current() || this._cancel || !this.data.batch?.canCancel) return;
      this.stopPolling();
      const cancel = this._cancel = {};
      this.setData({ cancelling: true, actionError: '' });
      try {
        await api.cancelBatch(this._batchID);
      } catch (error) {
        if (this.current() && this._cancel === cancel) this.setData({ actionError: error.message || '取消失败，请核对任务状态' });
      } finally {
        if (this.current() && this._cancel === cancel) {
          this._cancel = null;
          // Read after cancellation so an older in-flight response cannot restore queue state.
          this._request = null;
          this.setData({ cancelling: false });
          await this.loadBatch();
        }
      }
    },
    async play(event) {
      const id = event.currentTarget.dataset.id;
      if (!this.current() || this._action || !this.data.results.some(item => item.result_id === id && item.status === 'completed')) return;
      const action = this._action = {};
      const ownsAction = () => this.current() && this._action === action;
      this.setData({ playingID: id, actionError: '' });
      try {
        const response = await api.playback(id);
        if (!ownsAction()) return;
        const path = String(response.url || response.playback_url || '');
        const url = /^\/[^/]/.test(path) ? api.ORIGIN + path : path;
        if (!url.startsWith('https://')) throw new Error('播放地址暂不可用，请重试');
        this.setData({ results: this.data.results.map(item => ({ ...item,
          playback_url: item.result_id === id && item.status === 'completed' ? url : '',
        })) });
      } catch (error) {
        if (ownsAction()) this.setData({ actionError: error.message || '播放地址获取失败，请重试' });
      } finally {
        if (ownsAction()) {
          this._action = null;
          this.setData({ playingID: '' });
        }
      }
    },
    playbackError(event) {
      if (!this.current()) return;
      const { id, url } = event.currentTarget.dataset;
      if (!this.data.results.some(item => item.result_id === id && item.playback_url === url)) return;
      this.setData({ actionError: '视频暂时无法播放，请重新获取播放地址',
        results: this.data.results.map(item => item.result_id === id ? { ...item, playback_url: '' } : item),
      });
    },
    close() {
      this._visible = false;
      this.invalidate();
      this.triggerEvent('close', { batchId: this.data.batchId });
    },
  },
});
