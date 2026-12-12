// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const { formatNoteTime } = require('../../utils/note-time');
const CONV = /^conv_[0-9a-f]{32}$/, RUN = /^run_[0-9a-f]{32}$/;
// This list only has the latest run status, not the overall project outcome.
const statuses = { queued: '等待执行', validating: '校验资料中', preparing_files: '读取资料中', understanding: '理解需求中', waiting_tool: '准备工具中', executing_tool: '使用工具中', waiting_child_task: '等待处理结果', finalizing: '整理结果中', retry_waiting: '稍后继续', cancel_requested: '取消中', completed: '本轮结束', failed: '未完成', cancelled: '已取消' };
function dayLabel(timeText) {
  const t = Date.parse(String(timeText || '').replace(' ', 'T'));
  if (!isFinite(t)) return '更早';
  const now = new Date();
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (t >= startOfToday) return '今天';
  if (t >= startOfToday - 86400000) return '昨天';
  return '更早';
}

function groupByDay(items) {
  const groups = [];
  for (const row of items) {
    const last = groups[groups.length - 1];
    if (last && last.label === row.day) last.items.push(row);
    else groups.push({ label: row.day, items: [row] });
  }
  return groups;
}

function account() {
  const token = String(wx.getStorageSync('token') || ''), profile = wx.getStorageSync('userInfo') || {}, userID = Number(profile.id);
  return token && Number.isSafeInteger(userID) && userID > 0 && (!profile.token || profile.token === token) ? { token, userID } : null;
}

Page({
  data: { items: [], groups: [], loading: true, loadingMore: false, refreshing: false, error: '', hasMore: false, windowed: false },
  onLoad() { this._identity = account(); this._visible = true; this._destroyed = false; this._epoch = (this._epoch || 0) + 1; this._cursor = ''; this.setData({ items: [], loadingMore: false, refreshing: false, hasMore: false, windowed: false }); this.load(true); },
  onShow() {
    const next = account();
    if (!this._identity || !next || next.token !== this._identity.token || next.userID !== this._identity.userID) {
      this._identity = next; this._epoch += 1; this._cursor = ''; this._visible = true;
      this.setData({ items: [], groups: [], hasMore: false, windowed: false }); this.load(true); return;
    }
    if (!this._visible) { this._visible = true; this.load(true); }
  },
  onHide() { this._visible = false; this._epoch += 1; this.setData({ loading: false, loadingMore: false, refreshing: false }); },
  onUnload() { this._destroyed = true; this.onHide(); },
  current(epoch) { const now = account(); return !this._destroyed && this._visible && !!now && !!this._identity && now.token === this._identity.token && now.userID === this._identity.userID && (epoch === undefined || epoch === this._epoch); },
  async load(reset) {
    if (!this.current()) { this.setData({ loading: false, loadingMore: false, error: '请先登录后查看历史记录' }); return; }
    if (!reset && (this.data.loading || this.data.loadingMore || this.data.refreshing || !this.data.hasMore || !this._cursor)) return;
    const epoch = ++this._epoch, cursor = reset ? '' : this._cursor;
    this.setData({ loading: reset && !this.data.items.length, loadingMore: !reset, refreshing: !!reset, error: '' });
    try {
      const page = await api.listConversations({ cursor, limit: 20 });
      if (!this.current(epoch)) return;
      if (!page || !Array.isArray(page.items) || page.items.length > 20 || typeof page.next_cursor !== 'string' || page.next_cursor.length > 1024) throw new Error('历史记录暂不可读取，请重试');
      const rows = page.items.map(item => {
        if (!item || !CONV.test(item.conversation_id) || !RUN.test(item.last_run_task_no) || !statuses[item.last_run_status]) throw new Error('历史记录暂不可读取，请重试');
        const cover = item.cover_artifact || {}, url = cover.thumbnail_url || cover.preview_url || '';
        return { conversation_id: item.conversation_id, title: String(item.title || '助手会话'), task_no: item.last_run_task_no,
          status: item.last_run_status, status_label: statuses[item.last_run_status], time: formatNoteTime(item.last_message_at || item.created_at),
          day: dayLabel(item.last_message_at || item.created_at),
          cover_url: /^https:\/\//.test(url) && url.length <= 8192 ? url : '', cover_failed: false };
      });
      const old = reset ? [] : this.data.items;
      let items = old.concat(rows.filter(row => !old.some(item => item.conversation_id === row.conversation_id)));
      // Keep the native page payload bounded even with maximum-length signed
      // preview URLs. Every older record remains reachable with the cursor.
      const windowed = items.length > 80;
      if (windowed) items = rows;
      this._cursor = page.next_cursor;
      this.setData({ items, groups: groupByDay(items), hasMore: page.has_more === true && !!this._cursor, windowed: reset ? false : this.data.windowed || windowed });
      if (windowed && typeof wx.pageScrollTo === 'function') wx.pageScrollTo({ scrollTop: 0, duration: 0 });
    } catch (error) {
      if (this.current(epoch)) this.setData(Object.assign({ error: error.message || '历史记录读取失败，请重试' }, [401, 403].includes(error.statusCode) ? { items: [], hasMore: false } : {}));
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
    wx.navigateTo({ url: '/pages/agentdetail/agentdetail?conversation_id=' + item.conversation_id + '&task_no=' + item.task_no,
      fail: () => { if (this.current(epoch)) wx.showToast({ title: '页面暂时无法打开，请重试', icon: 'none' }); } });
  },
  coverFailed(event) { const id = event.currentTarget.dataset.id; if (this.current()) this.setData({ items: this.data.items.map(item => item.conversation_id === id ? Object.assign({}, item, { cover_failed: true }) : item) }); },
  goHome() { wx.switchTab({ url: '/pages/index/index' }); },
});
export {};
