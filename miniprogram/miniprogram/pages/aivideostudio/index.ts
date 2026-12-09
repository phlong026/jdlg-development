// @ts-nocheck
'use strict';
const api = require('../../utils/ai-video-studio-api');
const modeLabel = mode => ({ text: '文生视频', first_frame: '首帧图生', first_last_frame: '首尾帧', reference: '参考生成' }[mode] || '视频创作');
const statusLabel = status => ({ queued: '等待处理', submitting: '提交中', submitted: '已受理', running: '生成中', processing: '生成中', partial_success: '部分完成', completed: '已完成', failed: '生成失败', uncertain: '待核对', cancelled: '已取消' }[status] || '状态待确认');
function timeLabel(value) {
  if (!value || String(value).startsWith('0001-01-01')) return '';
  const date = new Date(String(value).replace(' ', 'T'));
  if (!Number.isFinite(date.getTime())) return '';
  const time = [date.getHours(), date.getMinutes()].map(part => String(part).padStart(2, '0')).join(':');
  if (date.toDateString() === new Date().toDateString()) return '今天 ' + time;
  return (date.getMonth() + 1) + '月' + date.getDate() + '日 ' + time;
}

Page({
  data: { __profileAccessMounted: true, historyTab: 'batches', loading: true, error: '', capabilityError: '', draftsError: '', batchesError: '', capabilities: {}, drafts: [], batches: [] },
  onLoad() { this._unloaded=false;this._token=String(wx.getStorageSync('token')||'');this._skipNextShow=true;this.load(); },
  onShow(){if(this._skipNextShow){this._skipNextShow=false;return}this._token=String(wx.getStorageSync('token')||'');this.load()},
  onUnload(){this._unloaded=true;this._epoch=(this._epoch||0)+1},
  current(epoch){return!this._unloaded&&epoch===this._epoch&&this._token===String(wx.getStorageSync('token')||'')},
  onPullDownRefresh() { this.load().finally(() => wx.stopPullDownRefresh()); },
  async load() {
    const epoch=this._epoch=(this._epoch||0)+1;
    this.setData({ loading: true, error: '', capabilityError: '', draftsError: '', batchesError: '' });
    const values = await Promise.allSettled([api.capabilities(), api.listDrafts({ page: 1, page_size: 3, status: 'draft' }), api.listBatches({ page: 1, page_size: 3 })]);
    if(!this.current(epoch))return;
    const draftsError=values[1].status==='rejected'?((values[1].reason&&values[1].reason.message)||'草稿加载失败'):'',batchesError=values[2].status==='rejected'?((values[2].reason&&values[2].reason.message)||'创作记录加载失败'):'';
    if (values.every(item => item.status === 'rejected')) { this.setData({ loading: false, error: (values[0].reason&&values[0].reason.message) || '创作空间加载失败', draftsError, batchesError }); return; }
    const capabilities = values[0].status === 'fulfilled' ? values[0].value || {} : {};
    const capabilityError = typeof capabilities.enabled === 'boolean' ? '' : '暂时无法读取生成状态，可继续编辑草稿或查看记录';
    const drafts = values[1].status === 'fulfilled' ? (values[1].value.items || []).map(item => Object.assign({}, item, { mode_label: modeLabel(item.mode) })) : [];
    const batches = values[2].status === 'fulfilled' ? (values[2].value.items || []).map(item => Object.assign({}, item, { mode_label: modeLabel(item.mode), status_label: statusLabel(item.status), created_at_label: timeLabel(item.created_at) })) : [];
    this.setData({ loading: false, capabilities, capabilityError, drafts, batches, error: '', draftsError, batchesError });
  },
  switchHistoryTab(event) {
    const tab = event.currentTarget.dataset.tab;
    if (tab === 'drafts' || tab === 'batches') this.setData({ historyTab: tab });
  },
  onPosterError(event) {
    const { id, url } = event.currentTarget.dataset;
    const index = this.data.batches.findIndex(item => item.batch_id === id && item.poster_url === url);
    if (index >= 0) this.setData({ ['batches[' + index + '].poster_url']: '' });
  },
  newCreation(event) { wx.navigateTo({ url: '/pages/aivideostudio/generate?kind=' + encodeURIComponent(event.currentTarget.dataset.kind || 'standard') }); },
  navigate(event) { wx.navigateTo({ url: event.currentTarget.dataset.url }); },
  openDraft(event) { wx.navigateTo({ url: '/pages/aivideostudio/generate?draft_id=' + encodeURIComponent(event.currentTarget.dataset.id) }); },
  openBatch(event) { wx.navigateTo({ url: '/pages/aivideostudio/detail?batch_id=' + encodeURIComponent(event.currentTarget.dataset.id) }); },
});
