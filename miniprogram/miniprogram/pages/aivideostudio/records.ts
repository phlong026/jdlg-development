// @ts-nocheck
'use strict';

const api = require('../../utils/ai-video-studio-api');

const pageSize = 20;
const modeLabels = { text: '文生视频', first_frame: '首帧图生', first_last_frame: '首尾帧', reference: '参考生成' };
const statusLabels = {
  draft: '草稿', queued: '等待处理', submitting: '提交中', submitted: '已受理',
  running: '生成中', processing: '生成中', partial_success: '部分完成', completed: '已完成',
  failed: '失败', uncertain: '待核对', cancelled: '已取消',
};
const activeStatuses = ['submitting', 'submitted', 'running', 'processing'];

function recordDate(value) {
  if (!value || String(value).startsWith('0001-01-01')) return null;
  const date = new Date(String(value).replace(' ', 'T'));
  return Number.isFinite(date.getTime()) ? date : null;
}

function dateKey(date) {
  return date ? [date.getFullYear(), date.getMonth() + 1, date.getDate()].join('-') : '';
}

function thumbnailURL(value) {
  if (typeof value !== 'string') return '';
  if (value.startsWith('https://')) return value;
  return value.startsWith('/') && !value.startsWith('//') && api.ORIGIN ? api.ORIGIN + value : '';
}

function toRecord(item, isDraft) {
  const status = item.status || (isDraft ? 'draft' : '');
  const date = recordDate(item.updated_at) || recordDate(item.created_at);
  const timeLabel = date ? [date.getHours(), date.getMinutes()].map(part => String(part).padStart(2, '0')).join(':') : '';
  return {
    id: String((isDraft ? item.draft_id : item.batch_id) || ''),
    name: item.name || '未命名创作',
    mode_label: modeLabels[item.mode] || '视频创作',
    status,
    status_label: statusLabels[status] || '状态待确认',
    working: activeStatuses.includes(status),
    date_key: dateKey(date),
    time_label: timeLabel,
    poster_url: thumbnailURL(item.poster_url),
  };
}

function mergeRecords(current, rows) {
  const seen = new Set();
  return current.concat(rows).filter(item => {
    if (!item.id || seen.has(item.id)) return false;
    seen.add(item.id);
    return true;
  });
}

function groupRecords(items) {
  const today = new Date();
  const yesterday = new Date(today.getTime());
  yesterday.setDate(yesterday.getDate() - 1);
  const todayKey = dateKey(today);
  const yesterdayKey = dateKey(yesterday);

  const groups = new Map();
  for (const item of items) {
    const key = item.date_key || 'unknown';
    if (!groups.has(key)) {
      let label = '日期未知';
      if (key === todayKey) label = '今天';
      else if (key === yesterdayKey) label = '昨天';
      else if (item.date_key) {
        const [year, month, day] = key.split('-');
        label = year + '年' + month + '月' + day + '日';
      }
      groups.set(key, { key, label, items: [] });
    }
    groups.get(key).items.push(item);
  }
  return Array.from(groups.values());
}

Page({
  data: { tab: 'batches', items: [], groups: [], page: 1, hasMore: false, loading: true, loadingMore: false, error: '', moreError: '' },
  onLoad(options = {}) {
    this._unloaded = false;
    this._token = String(wx.getStorageSync('token') || '');
    this._returnDraftID = String(options.return_draft_id || '');
    this.setData({ tab: options.tab === 'drafts' ? 'drafts' : 'batches' });
    return this.load();
  },
  onUnload() {
    this._unloaded = true;
    this._epoch = (this._epoch || 0) + 1;
  },
  current(epoch) {
    return !this._unloaded && this._token === String(wx.getStorageSync('token') || '') && (epoch === undefined || epoch === this._epoch);
  },
  onPullDownRefresh() {
    return this.load().finally(() => wx.stopPullDownRefresh());
  },
  switchTab(event) {
    const tab = event.currentTarget.dataset.tab;
    if (!this.current() || tab === this.data.tab || (tab !== 'drafts' && tab !== 'batches')) return;
    this.setData({ tab });
    return this.load();
  },
  async load(append) {
    if (!this.current()) return;
    const appendPage = append === true;
    const page = appendPage ? this.data.page + 1 : 1;
    const isDraft = this.data.tab === 'drafts';
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this.setData(appendPage
      ? { loadingMore: true, moreError: '' }
      : { loading: true, loadingMore: false, error: '', moreError: '', hasMore: false, items: [], groups: [] });

    try {
      const query = { page, page_size: pageSize };
      const value = isDraft ? await api.listDrafts({ ...query, status: 'draft' }) : await api.listBatches(query);
      if (!this.current(epoch)) return;
      const rows = (value.items || []).map(item => toRecord(item, isDraft));
      const items = mergeRecords(appendPage ? this.data.items : [], rows);
      this.setData({
        items, groups: groupRecords(items), page, loading: false, loadingMore: false,
        hasMore: value.has_more !== undefined ? !!value.has_more : page * pageSize < Number(value.total || 0),
      });
    } catch (error) {
      if (!this.current(epoch)) return;
      const message = error.message || '记录加载失败';
      this.setData(appendPage ? { loadingMore: false, moreError: message } : { loading: false, error: message });
    }
  },
  loadMore() {
    if (!this.data.loading && !this.data.loadingMore && this.data.hasMore) return this.load(true);
  },
  onPosterError(event) {
    if (!this.current()) return;
    const { id, groupIndex, itemIndex, url } = event.currentTarget.dataset;
    const item = this.data.groups[groupIndex]?.items[itemIndex];
    if (!item || item.id !== id || item.poster_url !== url) return;
    const index = this.data.items.findIndex(row => row.id === id);
    this.setData({
      ['items[' + index + '].poster_url']: '',
      ['groups[' + groupIndex + '].items[' + itemIndex + '].poster_url']: '',
    });
  },
  open(event) {
    if (!this.current()) return;
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.data.items.some(item => String(item.id) === id)) return;
    if (this.data.tab === 'drafts') {
      const url = '/pages/aivideostudio/generate?draft_id=' + encodeURIComponent(id);
      if (id === this._returnDraftID) return wx.navigateBack({ fail: () => wx.navigateTo({ url }) });
      return wx.navigateTo({ url });
    }
    return wx.navigateTo({ url: '/pages/aivideostudio/detail?batch_id=' + encodeURIComponent(id) });
  },
});
