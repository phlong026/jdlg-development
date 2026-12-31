// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const { formatNoteTime } = require('../../utils/note-time');
const { taskSummary, taskURL } = require('../../utils/agent-task-state');
const filters = [
  { key: 'all', label: '全部' }, { key: 'working', label: '进行中' }, { key: 'waiting', label: '待确认' },
  { key: 'attention', label: '需跟进' }, { key: 'ended', label: '已结束' },
];
function dayLabel(timeText) {
  const t = Date.parse(String(timeText || '').replace(' ', 'T'));
  if (!isFinite(t)) return '更早';
  const now = new Date();
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (t >= startOfToday) return '今天';
  if (t >= startOfToday - 86400000) return '昨天';
  return '更早';
}

function account() {
  const token = String(wx.getStorageSync('token') || ''), profile = wx.getStorageSync('userInfo') || {}, userID = Number(profile.id);
  return token && Number.isSafeInteger(userID) && userID > 0 && (!profile.token || profile.token === token) ? { token, userID } : null;
}

function readRow(item) {
  const task = taskSummary(item);
  if (!task) throw new Error('历史记录暂不可读取，请重试');
  const cover = item.cover_artifact || {}, url = cover.thumbnail_url || cover.preview_url || '';
  const at = item.last_message_at || item.created_at;
  const day = dayLabel(at), time = formatNoteTime(at);
  return { ...task, time: day === '更早' ? time : time.split(' ').pop(), day,
    cover_url: typeof url === 'string' && url.startsWith('https://') && url.length <= 8192 ? url : '', cover_failed: false };
}

Page({
  data: { items: [], filters, filter: 'all', loaded: 0, loading: true, loadingMore: false, refreshing: false, error: '', hasMore: false, windowed: false },
  resetAccount(identity) {
    this.stopWatching();
    this._identity = identity; this._visible = true; this._epoch = (this._epoch || 0) + 1;
    this._cursor = ''; this._rows = [];
    this.setData({ items: [], filter: 'all', loaded: 0, loadingMore: false, refreshing: false, hasMore: false, windowed: false });
    this.load(true);
  },
  onLoad() { this._destroyed = false; this.resetAccount(account()); },
  onShow() {
    const next = account();
    if (!this._identity || !next || next.token !== this._identity.token || next.userID !== this._identity.userID) {
      this.resetAccount(next); return;
    }
    if (!this._visible) { this._visible = true; this.load(true); }
  },
  stopWatching() {
    if (this._timer !== undefined) clearTimeout(this._timer);
    this._timer = undefined;
  },
  onHide() { this._visible = false; this._epoch += 1; this.stopWatching(); this.setData({ loading: false, loadingMore: false, refreshing: false }); },
  onUnload() { this._destroyed = true; this.onHide(); },
  current(epoch) {
    if (this._destroyed || !this._visible || (epoch !== undefined && epoch !== this._epoch)) return false;
    const now = account();
    if (now && this._identity && now.token === this._identity.token && now.userID === this._identity.userID) return true;
    // The request guard can invalidate a token before the next native onShow.
    this.stopWatching();
    this._epoch += 1;
    this._rows = []; this._cursor = ''; this._identity = null;
    this.setData({ items: [], filter: 'all', loaded: 0, hasMore: false, windowed: false, loading: false,
      loadingMore: false, refreshing: false, error: '请先登录后查看任务' });
    return false;
  },
  renderRows(filter, patch = {}) {
    let previous = '';
    // Only send a single copy of each visible signed preview to the native view.
    const items = this._rows.filter(row => filter === 'all' || row.filter === filter).map(row => {
      const first = previous !== row.day;
      previous = row.day;
      return { ...row, showDay: first };
    });
    this.setData({ ...patch, filter, items, loaded: this._rows.length });
  },
  filterTasks(event) {
    const key = event.currentTarget.dataset.key;
    if (!this.current() || !filters.some(f => f.key === key) || key === this.data.filter) return;
    this.renderRows(key);
  },
  async load(reset) {
    if (!this.current()) return;
    if (!reset && (this.data.loading || this.data.loadingMore || this.data.refreshing || !this.data.hasMore || !this._cursor)) return;
    this.stopWatching();
    const epoch = ++this._epoch, cursor = reset ? '' : this._cursor;
    this.setData({ loading: reset && !this._rows.length, loadingMore: !reset, refreshing: !!reset, error: '' });
    try {
      const page = await api.listConversations({ cursor, limit: 20 });
      if (!this.current(epoch)) return;
      if (!page || !Array.isArray(page.items) || page.items.length > 20 || typeof page.next_cursor !== 'string' || page.next_cursor.length > 2048
        || page.has_more && (!page.next_cursor || page.next_cursor === cursor)) throw new Error('历史记录暂不可读取，请重试');
      const rows = page.items.map(readRow);
      const old = reset ? [] : this._rows;
      const ids = new Set(old.map(row => row.conversation_id));
      const items = old.concat(rows.filter(row => {
        if (ids.has(row.conversation_id)) return false;
        ids.add(row.conversation_id); return true;
      }));
      const windowed = items.length > 80;
      this._rows = windowed ? rows : items;
      this._cursor = page.next_cursor;
      this.renderRows(this.data.filter, { hasMore: page.has_more === true && !!this._cursor, windowed: !reset && (this.data.windowed || windowed) });
      if (windowed && typeof wx.pageScrollTo === 'function') wx.pageScrollTo({ scrollTop: 0, duration: 0 });
      // Do not jump back to page one while the user is reading older tasks.
      if (reset && this._rows.some(item => item.task_state === 'working')) {
        this._timer = setTimeout(() => { if (this.current(epoch)) this.load(true); }, 15000);
        this._timer?.unref?.();
      }
    } catch (error) {
      if (!this.current(epoch)) return;
      if ([401, 403, 428].includes(error.statusCode)) {
        this._rows = []; this._cursor = '';
        this.renderRows('all', { hasMore: false, windowed: false, error: '请重新登录后查看任务' });
      } else this.setData({ error: '任务读取失败，请稍后重试' });
    } finally { if (this.current(epoch)) this.setData({ loading: false, loadingMore: false, refreshing: false }); }
  },
  refresh() { return this.load(true); },
  more() { return this.load(false); },
  onReachBottom() { this.more(); },
  onPullDownRefresh() { return this.load(true).finally(() => { if (this.current()) wx.stopPullDownRefresh(); }); },
  openConversation(event) {
    if (!this.current()) return;
    const item = this.data.items.find(row => row.conversation_id === event.currentTarget.dataset.id);
    if (!item) return;
    const epoch = this._epoch;
    wx.navigateTo({ url: taskURL(item),
      fail: () => { if (this.current(epoch)) wx.showToast({ title: '页面暂时无法打开，请重试', icon: 'none' }); } });
  },
  coverFailed(event) {
    if (!this.current()) return;
    const row = this._rows.find(item => item.conversation_id === event.currentTarget.dataset.id);
    if (!row || row.cover_failed || row.cover_url !== event.currentTarget.dataset.url) return;
    row.cover_failed = true;
    this.renderRows(this.data.filter);
  },
  goBack() { wx.navigateBack({delta:1, fail:()=>this.goHome()}); },
  goHome() { wx.switchTab({ url: '/pages/index/index' }); },
});
export {};
