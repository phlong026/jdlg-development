// @ts-nocheck
'use strict';
const api = require('../../utils/project-collections-api');
const tracking = require('../../utils/tracking/index');
const { resolveProtectedMediaURL } = require('../../utils/protected-media');
const PAGE_SIZE = 24;
const SORT_LABELS = ['合集顺序', '最新发布', '最早发布'];
const itemType = item => (item.presentation || item.type) === 'video' ? 'video' : (item.presentation || item.type) === 'document' ? 'document' : 'image';
const coverHeight = cover => cover && Number(cover.width) > 0 && Number(cover.height) > 0 ? Math.max(200, Math.min(460, Math.round(336 * cover.height / cover.width))) : 280;
const dateLabel = value => { const date = new Date(value || ''); return Number.isFinite(date.getTime()) ? date.getFullYear() + '.' + String(date.getMonth() + 1).padStart(2, '0') + '.' + String(date.getDate()).padStart(2, '0') : ''; };
const formatLabel = item => ({ gallery: '图集笔记', video: '视频笔记', article: '文章', note: '项目笔记', document: '文件' }[item.presentation || item.type] || '内容');

Page({
  data: { webLinkBusy: false, contentReady: false, loading: true, opening: -1, error: '', collection: null, items: [], columns: [[], []], typeFilter: 'all', sortIndex: 0, sortLabels: SORT_LABELS, visibleLimit: PAGE_SIZE, matchingCount: 0, hasMore: false },
  onLoad(options) {
    this.options = options || {};
    this.loadSequence = (this.loadSequence || 0) + 1;
    this.hasShown = false;
    tracking.resolvePageOptions(this, this.options);
    this.loadCollection();
  },
  onShow() { this.visible = true; if (this.hasShown) this.loadCollection(); this.hasShown = true; },
  onHide() { this.visible = false; this.loadSequence += 1; this.setData({ opening: -1, webLinkBusy: false }); },
  onUnload() { this.visible = false; this.loadSequence += 1; },
  async loadCollection() {
    const id = String(this.options.collection_id || ''), version = Number(this.options.collection_version);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isInteger(version) || version < 1) { this.setData({ loading: false, error: '合集入口不完整' }); return; }
    const sequence = ++this.loadSequence;
    wx.hideShareMenu();
    this.coverQueue = { sequence, pending: [], active: 0, states: {} };
    this.setData({ contentReady: false, loading: true, error: '', collection: null, items: [], columns: [[], []], opening: -1 });
    try {
      const result = await api.readPublishedCollection(id, version);
      if (sequence !== this.loadSequence) return;
      if (result.collection_id !== id || Number(result.version) !== version) throw new Error('合集版本不匹配');
      // Keep immutable source positions even when the view is sorted or filtered.
      this.sourceItems = result.items || [];
      const items = this.sourceItems.map((item, index) => ({ index, available: item.available === true, title: item.available ? item.title : '', published_at: item.published_at, format_label: formatLabel(item), date_label: dateLabel(item.published_at), category: itemType(item), cover_height: coverHeight(item.cover), cover_url: '' }));
      const collection = Object.assign({}, result);
      delete collection.items;
      if (collection.cover) collection.cover = Object.assign({}, collection.cover, { url: '' });
      this.setData({ collection, items, contentReady: true, loading: false });
      this.applyView();
      tracking.preheatTimelineShare(this, this.timelineShareValue());
      if (wx.showShareMenu) wx.showShareMenu({ menus: ['shareAppMessage', 'shareTimeline'] });
      // An optional hero image must never delay or fail the whole collection.
      if (result.cover && result.cover.url) {
        const url = api.mediaURL(result.cover.url);
        if (url) resolveProtectedMediaURL(url).then(resolved => {
          if (sequence !== this.loadSequence) return;
          this.setData({ 'collection.cover.url': resolved });
          tracking.preheatTimelineShare(this, this.timelineShareValue());
        }).catch(() => {});
      }
    } catch (error) { if (sequence === this.loadSequence) this.setData({ contentReady: false, loading: false, error: '合集暂不可访问，可能已撤回或网络不可用。' }); }
  },
  setTypeFilter(event) {
    const typeFilter = String(event.currentTarget.dataset.type || 'all');
    if (!['all', 'image', 'video', 'document'].includes(typeFilter) || typeFilter === this.data.typeFilter) return;
    this.setData({ typeFilter, visibleLimit: PAGE_SIZE });
    this.applyView();
  },
  setSort(event) {
    const sortIndex = Number(event.detail.value);
    if (!Number.isInteger(sortIndex) || sortIndex < 0 || sortIndex >= SORT_LABELS.length) return;
    this.setData({ sortIndex, visibleLimit: PAGE_SIZE });
    this.applyView();
  },
  loadMoreItems() {
    if (!this.data.contentReady || !this.data.hasMore) return;
    this.setData({ visibleLimit: this.data.visibleLimit + PAGE_SIZE });
    this.applyView();
  },
  onReachBottom() { this.loadMoreItems(); },
  applyView() {
    const filtered = this.data.items.filter(item => this.data.typeFilter === 'all' || item.available && item.category === this.data.typeFilter);
    if (this.data.sortIndex) {
      const direction = this.data.sortIndex === 1 ? -1 : 1;
      filtered.sort((a, b) => {
        const left = Date.parse(a.published_at || ''), right = Date.parse(b.published_at || '');
        if (!Number.isFinite(left) || !Number.isFinite(right)) return Number.isFinite(left) ? -1 : Number.isFinite(right) ? 1 : a.index - b.index;
        return direction * (left - right) || a.index - b.index;
      });
    }
    const visible = filtered.slice(0, this.data.visibleLimit), columns = [[], []], heights = [0, 0];
    this.visiblePositions = {};
    visible.forEach(item => {
      const column = heights[0] <= heights[1] ? 0 : 1;
      this.visiblePositions[item.index] = [column, columns[column].length];
      // Card data excludes source assets and duplicate metadata in setData.
      columns[column].push({ index: item.index, title: item.title, available: item.available, format_label: item.format_label, date_label: item.date_label, cover_url: item.cover_url, cover_height: item.cover_height });
      heights[column] += item.cover_height + 142;
    });
    this.setData({ columns, matchingCount: filtered.length, hasMore: visible.length < filtered.length });
    this.queueCovers(visible);
  },
  queueCovers(items) {
    const queue = this.coverQueue;
    if (!queue || queue.sequence !== this.loadSequence) return;
    // Reprioritize the currently visible view when filters change.
    const requested = new Set(items.map(item => item.index));
    queue.pending = queue.pending.filter(index => { if (requested.has(index)) return true; delete queue.states[index]; return false; });
    items.forEach(item => {
      const source = this.sourceItems[item.index];
      if (!item.available || !source.cover || !source.cover.url || queue.states[item.index]) return;
      queue.states[item.index] = 'queued';
      queue.pending.push(item.index);
    });
    this.pumpCovers(queue);
  },
  pumpCovers(queue) {
    while (queue.sequence === this.loadSequence && queue.active < 4 && queue.pending.length) {
      const index = queue.pending.shift(), item = this.sourceItems[index];
      queue.active += 1;
      queue.states[index] = 'loading';
      Promise.resolve().then(() => {
        const url = api.mediaURL(item.cover.url);
        return url ? resolveProtectedMediaURL(url) : '';
      }).catch(() => '').then(url => {
        if (queue.sequence !== this.loadSequence) return;
        const patch = { ['items[' + index + '].cover_url']: url };
        const slot = this.visiblePositions[index];
        if (slot) patch['columns[' + slot[0] + '][' + slot[1] + '].cover_url'] = url;
        this.setData(patch);
      }).finally(() => { queue.active -= 1; queue.states[index] = 'done'; this.pumpCovers(queue); });
    }
  },
  coverFailed(event) {
    const index = Number(event.currentTarget.dataset.index), slot = this.visiblePositions[index];
    if (!this.data.items[index]) return;
    const patch = { ['items[' + index + '].cover_url']: '' };
    if (slot) patch['columns[' + slot[0] + '][' + slot[1] + '].cover_url'] = '';
    this.setData(patch);
  },
  heroFailed() { if (this.data.collection && this.data.collection.cover) this.setData({ 'collection.cover.url': '' }); },
  async openItem(event) {
    if (this.data.opening >= 0 || !this.data.collection) return;
    const position = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(position) || position < 0) return;
    const item = this.data.items[position];
    if (!item || !item.available) return;
    const id = this.data.collection.collection_id, version = Number(this.data.collection.version);
    const sequence = this.loadSequence;
    this.setData({ opening: position, error: '' });
    try {
      const target = await api.openPublishedItem(id, version, position);
      if (sequence !== this.loadSequence) return;
      const parsed = tracking.splitPath(target.path, ''), query = parsed.query;
      const keys = ['content_id', 'content_version', 'collection_id', 'collection_version', 'item_position'];
      if (target.route_key !== 'pages/contentreader/contentreader' || parsed.route !== target.route_key || Object.keys(query).length !== keys.length || keys.some(key => query[key] === undefined) || !/^[A-Za-z0-9_-]{8,128}$/.test(query.content_id) || !/^[1-9]\d*$/.test(query.content_version) || query.collection_id !== id || Number(query.collection_version) !== version || Number(query.item_position) !== position) throw new Error('作品目标无效');
      const plain = String(this.options.untracked_share || '') === '1';
      const token = plain ? '' : tracking.collectionToken(this);
      const path = target.path + (plain ? '&untracked_share=1' : token ? '&st=' + encodeURIComponent(token) : '');
      this.setData({ opening: -1 });
      tracking.emit(this, 'content_click', { target_content_id: query.content_id, component_key: 'collection_item', action_key: 'open_content' });
      wx.navigateTo({ url: path, fail: () => this.setData({ error: '作品打开失败，请重试' }) });
    } catch (error) {
      if (sequence !== this.loadSequence) return;
      this.setData({ opening: -1, error: '该作品已不可访问，请刷新合集。' });
      await this.loadCollection();
    }
  },
  async copyWebLink() {
    if (this.data.webLinkBusy || !this.data.contentReady || !this.data.collection) return;
    const account = String(wx.getStorageSync('token') || '');
    const collection = this.data.collection, sequence = this.loadSequence;
    const tracked = tracking.consented() && String(this.options.untracked_share || '') !== '1';
    if (tracked && !account) { wx.navigateTo({url:'/pages/login/login'}); return; }
    const current = () => sequence === this.loadSequence && (!tracked || account === String(wx.getStorageSync('token') || '')) && this.data.collection === collection;
    const key = 'web:collection:' + collection.collection_id + ':' + collection.version;
    this.setData({webLinkBusy:true});
    try {
      if (!tracked) {
        const result = await require('../../utils/phase3-api').request('/api/v1/miniprogram/public-share-links', 'POST', {kind:'collection',id:collection.collection_id,version:Number(collection.version)});
        if (!current()) return;
        if (!result.web_url || !String(result.web_url).startsWith('https://')) throw new Error('普通分享链接暂未开通');
        await new Promise((resolve,reject) => wx.setClipboardData({data:result.web_url,success:resolve,fail:()=>reject(new Error('链接未能复制，请重试'))}));
        return;
      }
      const prepared = await tracking.prepareShare(this, this.shareValue(), 'app_message', key, false, current);
      if (!current()) return;
      const token = prepared && prepared.path && tracking.splitPath(prepared.path, 'pages/collectionreader/collectionreader').query.st;
      if (!token) throw new Error('分享链接暂时无法生成，请重试');
      const result = await require('../../utils/phase3-api').request('/api/v1/miniprogram/tracking/share-entries', 'POST', {share_token:token});
      if (!current()) return;
      if (!result.web_url || !String(result.web_url).startsWith('https://')) throw new Error('分享网页暂未开通');
      await new Promise((resolve,reject) => wx.setClipboardData({data:result.web_url,success:()=>{if(current())tracking.confirmPreparedShare(this,key,'app_message');resolve();},fail:()=>reject(new Error('链接未能复制，请重试'))}));
    } catch (error) { if(current())wx.showToast({title:error.message || '分享链接暂不可用',icon:'none'}); }
    finally { if(current())this.setData({webLinkBusy:false}); }
  },
  goBack() { wx.navigateBack({ delta: 1, fail: () => wx.switchTab({ url: '/pages/index/index' }) }); },
  onShareAppMessage() { return this.shareValue(); },
  shareValue() {
    const collection = this.data.collection;
    if (!collection) return {};
    const plain = String(this.options.untracked_share || '') === '1' ? '&untracked_share=1' : '';
    return { title: collection.title, path: '/pages/collectionreader/collectionreader?collection_id=' + encodeURIComponent(collection.collection_id) + '&collection_version=' + collection.version + plain, imageUrl: collection.cover ? collection.cover.url : undefined };
  },
  onShareTimeline() { return this.timelineShareValue(); },
  timelineShareValue() {
    const collection = this.data.collection;
    if (!collection) return {};
    const plain = String(this.options.untracked_share || '') === '1' ? '&untracked_share=1' : '';
    return { title: collection.title, query: 'collection_id=' + encodeURIComponent(collection.collection_id) + '&collection_version=' + collection.version + plain, imageUrl: collection.cover ? collection.cover.url : undefined };
  },
});
export {};
