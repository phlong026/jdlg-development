// @ts-nocheck
'use strict';
const api = require('../../utils/project-collections-api');

const TYPE_LABELS = { gallery: '图文', video: '视频', article: '文章', note: '笔记' };
const ACCESS_LOST = [401, 403, 404, 410];

function account() { return String(wx.getStorageSync('token') || ''); }
function validID(value) { return /^[A-Za-z0-9_-]{8,128}$/.test(String(value || '')); }
function formatDate(value) {
  const date = new Date(value || '');
  return Number.isFinite(date.getTime()) ? date.getFullYear() + '.' + String(date.getMonth() + 1).padStart(2, '0') + '.' + String(date.getDate()).padStart(2, '0') : '';
}
function itemLabel(item) { return TYPE_LABELS[item && (item.presentation || item.type)] || '内容'; }
// 每个目录显示其子树内去重后的可读笔记数；同一笔记在多个目录只计一次。
function directoryRows(folders, expanded) {
  const known = new Set();
  (folders || []).forEach(folder => { if (folder && validID(folder.collection_id)) known.add(folder.collection_id); });
  const byParent = new Map();
  (folders || []).forEach(folder => {
    if (!folder || !validID(folder.collection_id)) return;
    const parent = folder.parent_id && known.has(folder.parent_id) && folder.parent_id !== folder.collection_id ? folder.parent_id : '';
    if (!byParent.has(parent)) byParent.set(parent, []);
    byParent.get(parent).push(folder);
  });
  const counts = new Map(), counting = new Set();
  const countFor = folder => {
    if (!folder) return new Set();
    if (counts.has(folder.collection_id)) return counts.get(folder.collection_id);
    if (counting.has(folder.collection_id)) return new Set();
    counting.add(folder.collection_id);
    const ids = new Set();
    for (const item of Array.isArray(folder.items) ? folder.items : []) if (item && validID(item.content_id)) ids.add(item.content_id);
    for (const child of byParent.get(folder.collection_id) || []) for (const id of countFor(child)) ids.add(id);
    counting.delete(folder.collection_id);
    counts.set(folder.collection_id, ids);
    return ids;
  };
  const rows = [], visited = new Set();
  const walk = (parent, depth) => {
    for (const folder of byParent.get(parent) || []) {
      if (visited.has(folder.collection_id)) continue;
      visited.add(folder.collection_id);
      const children = byParent.get(folder.collection_id) || [];
      const items = Array.isArray(folder.items) ? folder.items : [];
      const open = expanded[folder.collection_id] === true;
      rows.push({
        kind: 'folder', key: 'folder:' + folder.collection_id, collection_id: folder.collection_id,
        title: String(folder.title || '未命名目录'), depth, item_count: countFor(folder).size,
        has_children: children.length > 0, expanded: open,
        empty: open && items.length === 0 && children.length === 0,
      });
      if (!open) continue;
      for (const item of items) {
        if (!item || !validID(item.content_id)) continue;
        const version = Number(item.content_version || 0);
        rows.push({
          kind: 'item', key: 'item:' + folder.collection_id + ':' + item.content_id + ':' + version,
          collection_id: folder.collection_id, content_id: item.content_id, content_version: version,
          title: String(item.title || '未命名笔记'), depth: depth + 1, type_label: itemLabel(item),
          published_label: formatDate(item.published_at), cover_path: '',
        });
      }
      walk(folder.collection_id, depth + 1);
    }
  };
  walk('', 1);
  return rows;
}

Page({
  data: { loading: true, error: '', denied: false, title: '', itemCount: 0, rows: [] },
  onLoad(options) {
    this.rootID = String(options?.collection_id || '');
    this.sessionAccount = account();
    this.request = 0;
    this.hasShown = false;
    this.folders = [];
    this.expanded = {};
    this.visible = true;
    this.coverTasks = new Set();
    this.coverFiles = new Map();
    wx.hideShareMenu?.({ menus: ['shareAppMessage', 'shareTimeline'] });
    if (validID(this.rootID)) this.loadDirectory();
    else this.setData({ loading: false, error: '团队合集入口不完整' });
  },
  onShow() {
    this.visible = true;
    const current = account();
    const changed = current !== this.sessionAccount;
    if (changed) {
      this.sessionAccount = current;
      this.clearDirectory();
    }
    if ((this.hasShown || changed) && validID(this.rootID)) this.loadDirectory();
    this.hasShown = true;
  },
  onHide() {
    this.visible = false;
    this.request += 1;
    this.clearCovers();
    if (this.data.rows.some(row => row.cover_path)) {
      this.setData({ rows: this.data.rows.map(row => row.cover_path ? { ...row, cover_path: '' } : row) });
    }
  },
  onUnload() {
    this.visible = false;
    this.request += 1;
    this.clearCovers();
  },
  stopCoverRequests() {
    this.coverView?.observer?.disconnect();
    for (const timer of this.coverView?.retryTimers || []) clearTimeout(timer);
    this.coverView = null;
    for (const task of this.coverTasks) task.abort?.();
    this.coverTasks.clear();
  },
  clearCovers() {
    this.stopCoverRequests();
    for (const path of this.coverFiles.values()) api.removeTempFile(path);
    this.coverFiles.clear();
  },
  clearDirectory() {
    this.clearCovers();
    this.folders = [];
    this.expanded = {};
    this.setData({ title: '', itemCount: 0, rows: [] });
  },
  async loadDirectory() {
    const request = ++this.request;
    const current = () => this.visible && request === this.request && account() === this.sessionAccount;
    this.setData({ loading: true, error: '', denied: false });
    try {
      const tree = await api.readTeamCollection(this.rootID);
      if (!current()) return;
      if (tree?.collection_id !== this.rootID || !Array.isArray(tree.folders)) throw new Error('团队合集目录不完整');
      this.clearCovers();
      if (!this.folders.length) this.expanded = { [this.rootID]: true };
      this.folders = tree.folders;
      this.setData({ title: String(tree.title || ''), itemCount: Number(tree.item_count) || 0, loading: false });
      this.renderRows();
    } catch (error) {
      if (!current()) return;
      const denied = ACCESS_LOST.includes(Number(error?.statusCode));
      if (denied) this.clearDirectory();
      this.setData({ loading: false, denied, error: denied ? '团队合集已不可访问。' : '团队合集加载失败，请重试。' });
    }
  },
  renderRows() {
    const rows = directoryRows(this.folders, this.expanded);
    for (const row of rows) row.cover_path = this.coverFiles.get(row.key) || '';
    this.setData({ rows }, () => this.observeCovers());
  },
  toggleFolder(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.folders.some(folder => folder.collection_id === id)) return;
    this.expanded[id] = this.expanded[id] !== true;
    this.renderRows();
  },
  observeCovers() {
    this.stopCoverRequests();
    const rows = this.data.rows.filter(row => row.kind === 'item' && !row.cover_path);
    if (!this.visible || !rows.length) return;
    const view = { observer: null, retryTimers: new Set() };
    this.coverView = view;
    const current = () => this.coverView === view && this.visible && account() === this.sessionAccount;
    const byKey = new Map(rows.map(row => [row.key, row]));
    const visible = new Set(), scheduled = new Set(), attempts = new Map(), queue = [];
    let active = 0;
    const load = async row => {
      let task;
      try {
        const path = await api.downloadTeamCollectionCover(this.rootID, row.collection_id, row.content_id, row.content_version, download => {
          task = download;
          if (task) this.coverTasks.add(task);
        });
        const index = this.data.rows.findIndex(item => item.key === row.key);
        if (!current() || index < 0) { api.removeTempFile(path); return; }
        this.coverFiles.set(row.key, path);
        this.setData({ ['rows[' + index + '].cover_path']: path });
      } catch (error) {
        if (!current()) return;
        const status = Number(error?.statusCode);
        if ([401, 403].includes(status)) {
          this.clearDirectory();
          this.setData({ denied: true, error: '团队合集已不可访问。' });
        } else if ([429, 503].includes(status) && (attempts.get(row.key) || 0) < 2) {
          const count = (attempts.get(row.key) || 0) + 1;
          attempts.set(row.key, count);
          const timer = setTimeout(() => {
            view.retryTimers.delete(timer);
            scheduled.delete(row.key);
            if (visible.has(row.key)) observe(row.key, true);
          }, count * 1500);
          view.retryTimers.add(timer);
        }
      } finally {
        this.coverTasks.delete(task);
      }
    };
    const pump = () => {
      while (current() && active < 2 && queue.length) {
        const key = queue.shift();
        if (!visible.has(key)) { scheduled.delete(key); continue; }
        active += 1;
        void load(byKey.get(key)).finally(() => { active -= 1; pump(); });
      }
    };
    const observe = (key, inView) => {
      if (!current() || !byKey.has(key)) return;
      if (!inView) { visible.delete(key); return; }
      visible.add(key);
      if (scheduled.has(key)) return;
      scheduled.add(key);
      queue.push(key);
      pump();
    };
    if (typeof wx.createIntersectionObserver === 'function') {
      view.observer = wx.createIntersectionObserver(this, { observeAll: true });
      view.observer.relativeToViewport({ bottom: 120 }).observe('.item-row', entry => observe(entry.dataset?.key, entry.intersectionRatio > 0));
    } else {
      for (const row of rows) observe(row.key, true);
    }
  },
  openItem(event) {
    const { folder, content, version } = event.currentTarget.dataset || {};
    if (!this.visible || this.data.loading || this.data.denied || account() !== this.sessionAccount) return;
    const row = this.data.rows.find(item => item.kind === 'item' && item.collection_id === folder
      && item.content_id === content && item.content_version === Number(version));
    if (!row) return;
    wx.navigateTo({
      url: '/pages/contentreader/contentreader?team_root_id=' + encodeURIComponent(this.rootID)
        + '&team_folder_id=' + encodeURIComponent(row.collection_id) + '&content_id=' + encodeURIComponent(row.content_id)
        + '&content_version=' + row.content_version,
    });
  },
  retry() { if (validID(this.rootID)) this.loadDirectory(); },
});
