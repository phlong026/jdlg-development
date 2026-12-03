// @ts-nocheck
'use strict';
const api = require('../../utils/project-collections-api');
const tracking = require('../../utils/tracking/index');
const { resolveProtectedMediaURL, nativeListThumbnail, downloadNativeThumbnail } = require('../../utils/protected-media');
const PAGE_SIZE = 24;
const SORT_LABELS = ['合集顺序', '最新发布', '最早发布'];
const itemType = item => (item.presentation || item.type) === 'video' ? 'video' : (item.presentation || item.type) === 'document' ? 'document' : 'image';
const coverHeight = cover => cover && Number(cover.width) > 0 && Number(cover.height) > 0 ? Math.max(180, Math.min(360, Math.round(300 * cover.height / cover.width))) : 240;
const dateLabel = value => { const date = new Date(value || ''); return Number.isFinite(date.getTime()) ? date.getFullYear() + '.' + String(date.getMonth() + 1).padStart(2, '0') + '.' + String(date.getDate()).padStart(2, '0') : ''; };
const formatLabel = item => ({ gallery: '图集笔记', video: '视频笔记', article: '文章', note: '项目笔记', document: '文件' }[item.presentation || item.type] || '内容');
const accessError = error => [401, 403, 404, 410].includes(Number(error.statusCode));
function collectionErrorMessage(error) {
  const status = Number(error.statusCode);
  if ((status === 404 || status === 410) && (error.data?.reason === 'project_collection_withdrawn' || error.message === '合集已撤回')) {
    return '合集已撤回，请联系分享者获取新链接。';
  }
  if (status === 404 || status === 410) return '合集分享已失效，请联系分享者获取可用链接。';
  if (status === 401 || status === 403) return '当前无法访问此合集，请确认访问权限。';
  if (error.networkError) return '网络连接不稳定，请检查连接后重试。';
  return '合集加载失败，请稍后重试。';
}

function readableChapters(ranges, items) {
  const chapters = [];
  let nextStart = 0;
  for (const chapter of Array.isArray(ranges) ? ranges : []) {
    if (!chapter || typeof chapter.title !== 'string' || !chapter.title.trim()) continue;
    const { start, count, title } = chapter;
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(count) || start < nextStart || count < 1 || count > items.length - start) continue;
    nextStart = start + count;
    const availableCount = items.slice(start, nextStart).filter(item => item.available).length;
    if (availableCount) chapters.push({ title, start, count, availableCount });
  }
  return chapters;
}

Page({
  data: { friendShareState: 'pending', webLinkBusy: false, contentReady: false, loading: true, opening: -1, error: '', collection: null, items: [], chapters: [], chapterStart: -1, columns: [[], []], availableCount: 0, typeFilter: 'all', sortIndex: 0, sortLabels: SORT_LABELS, visibleLimit: PAGE_SIZE, matchingCount: 0, hasMore: false },
  onLoad(options) {
    this.options = options || {};
    this.loadSequence = (this.loadSequence || 0) + 1;
    this.hasShown = false;
    tracking.resolvePageOptions(this, this.options);
    if (this.stopFriendObserver) this.stopFriendObserver();
    this.stopFriendObserver = tracking.observe(this, () => {
      // The tracker calls observers during its own identity and consent transitions.
      if (this.friendRefreshQueued) return;
      this.friendRefreshQueued = true;
      Promise.resolve().then(() => {
        this.friendRefreshQueued = false;
        this.refreshFriendShare();
      });
    });
    this.loadCollection();
  },
  onShow() { this.visible = true; if (this.hasShown) this.loadCollection(); this.hasShown = true; this.refreshFriendShare(); },
  onHide() { this.visible = false; this.loadSequence += 1; this.friendAttempt = null; this.setData({ opening: -1, webLinkBusy: false, friendShareState: 'pending' }); },
  onUnload() { this.visible = false; this.loadSequence += 1; this.friendAttempt = null; if (this.stopFriendObserver) this.stopFriendObserver(); },
  async loadCollection(refreshPosition) {
    const id = String(this.options.collection_id || ''), version = Number(this.options.collection_version);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id) || !Number.isInteger(version) || version < 1) { this.setData({ loading: false, error: '合集入口不完整' }); return; }
    const sequence = ++this.loadSequence;
    const verifyingItem = Number.isInteger(refreshPosition) && this.data.contentReady;
    if (!verifyingItem) {
      wx.hideShareMenu();
      this.sourceItems = [];
      this.friendAttempt = null;
      this.setData({ friendShareState: 'pending', contentReady: false, loading: true, error: '', collection: null, items: [], chapters: [], columns: [[], []], availableCount: 0, opening: -1 });
    }
    try {
      const result = await api.readPublishedCollection(id, version);
      if (sequence !== this.loadSequence) return;
      if (result.collection_id !== id || Number(result.version) !== version) throw new Error('合集版本不匹配');
      // Keep immutable source positions even when the view is sorted or filtered.
      this.sourceItems = result.items || [];
      const items = this.sourceItems.map((item, index) => ({ index, available: item.available === true, title: item.available ? item.title : '', published_at: item.published_at, format_label: formatLabel(item), date_label: dateLabel(item.published_at), category: itemType(item), cover_height: coverHeight(item.cover), cover_url: item.available && item.cover?.url ? nativeListThumbnail(api.mediaURL(item.cover.url, 'cover')) : '' }));
      const chapterLayout = result.layout === 'chapters';
      const chapters = chapterLayout ? readableChapters(result.chapters, items) : [];
      const active = chapters.find(chapter => chapter.start === this.data.chapterStart) || chapters[0];
      const chapterStart = active?.start ?? -1;
      const availableCount = chapterLayout
        ? chapters.reduce((total, chapter) => total + chapter.availableCount, 0)
        : items.filter(item => item.available).length;
      const collection = Object.assign({}, result);
      delete collection.items;
      delete collection.chapters;
      if (collection.cover) collection.cover = Object.assign({}, collection.cover, { url: '' });
      this.coverQueue = { sequence, pending: [], active: 0, states: {}, retries: new Map(), heroRetry: false };
      this.setData({ collection, items, chapters, chapterStart, availableCount, contentReady: true, loading: false, opening: -1, error: '' });
      this.applyView();
      if (verifyingItem) {
        const title = items[refreshPosition]?.available ? '作品暂时无法打开，请重试' : '这条作品已失效';
        wx.showToast({ title, icon: 'none' });
      }
      this.refreshFriendShare();
      // An optional hero image must never delay or fail the whole collection.
      if (result.cover && result.cover.url) {
        const url = api.mediaURL(result.cover.url, 'cover');
        if (url) resolveProtectedMediaURL(url).then(resolved => {
          if (sequence !== this.loadSequence || !this.data.collection?.cover) return;
          this.setData({ 'collection.cover.url': resolved });
        }).catch(() => {});
      }
    } catch (error) {
      if (sequence !== this.loadSequence) return;
      // Older servers use the same 404 for an expired share and a missing item.
      // Keep the already loaded directory if its recheck fails temporarily.
      if (verifyingItem && !accessError(error)) {
        this.setData({ opening: -1 });
        wx.showToast({ title: '暂时无法确认这条作品，请稍后重试', icon: 'none' });
        return;
      }
      wx.hideShareMenu();
      this.sourceItems = [];
      this.setData({ contentReady: false, loading: false, collection: null, items: [], chapters: [], chapterStart: -1, columns: [[], []], availableCount: 0, opening: -1, error: collectionErrorMessage(error) });
    }
  },
  selectedChapter() {
    return this.data.chapters.find(chapter => chapter.start === this.data.chapterStart);
  },
  selectChapter(event) {
    if (!this.data.contentReady || this.data.opening >= 0) return;
    const chapterStart = Number(event.currentTarget.dataset.start);
    if (chapterStart === this.data.chapterStart || !this.data.chapters.some(chapter => chapter.start === chapterStart)) return;
    this.setData({ chapterStart, visibleLimit: PAGE_SIZE });
    this.applyView();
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
    let items = this.data.items;
    if (this.data.collection?.layout === 'chapters') {
      const chapter = this.selectedChapter();
      items = chapter ? items.slice(chapter.start, chapter.start + chapter.count) : [];
    }
    const filtered = items.filter(item => item.available && (this.data.typeFilter === 'all' || item.category === this.data.typeFilter));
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
    queue.pending = queue.pending.filter(index => { if (requested.has(index) || queue.retries.has(index)) return true; delete queue.states[index]; return false; });
    items.forEach(item => {
      const source = this.sourceItems[item.index];
      if (!item.available || item.cover_url || !source.cover || !source.cover.url || queue.states[item.index]) return;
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
        const retry = queue.retries.get(index);
        if (retry) return downloadNativeThumbnail(retry);
        const url = item.cover?.url && api.mediaURL(item.cover.url, 'cover');
        return url ? resolveProtectedMediaURL(url) : '';
      }).catch(() => '').then(url => {
        if (queue.sequence !== this.loadSequence || !this.data.items[index]?.available) return;
        const patch = { ['items[' + index + '].cover_url']: url };
        const slot = this.visiblePositions[index];
        if (slot) patch['columns[' + slot[0] + '][' + slot[1] + '].cover_url'] = url;
        this.setData(patch);
      }).finally(() => { queue.active -= 1; queue.states[index] = 'done'; this.pumpCovers(queue); });
    }
  },
  coverFailed(event) {
    const { index: itemIndex, src } = event.currentTarget.dataset;
    const index = Number(itemIndex), slot = this.visiblePositions[index], queue = this.coverQueue;
    if (!queue || queue.sequence !== this.loadSequence || this.data.items[index]?.cover_url !== src || !src) return;
    if (nativeListThumbnail(src) && !queue.retries.has(index)) {
      queue.retries.set(index, src);
      queue.pending.push(index);
      this.pumpCovers(queue);
      return;
    }
    if (queue.retries.get(index) === src) return; // The same remote error can arrive twice.
    const patch = { ['items[' + index + '].cover_url']: '' };
    if (slot) patch['columns[' + slot[0] + '][' + slot[1] + '].cover_url'] = '';
    this.setData(patch);
  },
  async heroFailed(event) {
    const src = event.currentTarget.dataset.src, queue = this.coverQueue;
    const current = () => queue && queue.sequence === this.loadSequence && this.data.collection?.cover?.url === src;
    if (!src || !current()) return;
    if (nativeListThumbnail(src)) {
      if (queue.heroRetry) return;
      queue.heroRetry = true;
      const url = await downloadNativeThumbnail(src);
      if (current()) this.setData({ 'collection.cover.url': url });
      return;
    }
    this.setData({ 'collection.cover.url': '' });
  },
  async openItem(event) {
    if (this.data.opening >= 0 || !this.data.collection) return;
    const position = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(position) || position < 0) return;
    const chapterLayout = this.data.collection.layout === 'chapters';
    if (chapterLayout) {
      const chapter = this.selectedChapter();
      if (!chapter || position < chapter.start || position >= chapter.start + chapter.count) return;
    }
    const item = this.data.items[position];
    if (!item || !item.available) return;
    const id = this.data.collection.collection_id, version = Number(this.data.collection.version);
    const sequence = this.loadSequence, sameIdentity = tracking.captureEntryValidity();
    this.setData({ opening: position, error: '' });
    try {
      const target = await api.openPublishedItem(id, version, position);
      if (sequence !== this.loadSequence) return;
      const parsed = tracking.splitPath(target.path, ''), query = parsed.query;
      const keys = ['content_id', 'content_version', 'collection_id', 'collection_version', 'item_position'];
      if (target.route_key !== 'pages/contentreader/contentreader' || parsed.route !== target.route_key || Object.keys(query).length !== keys.length || keys.some(key => query[key] === undefined) || !/^[A-Za-z0-9_-]{8,128}$/.test(query.content_id) || !/^[1-9]\d*$/.test(query.content_version) || query.collection_id !== id || Number(query.collection_version) !== version || Number(query.item_position) !== position) throw new Error('作品目标无效');
      let plain = String(this.options.untracked_share || '') === '1';
      while (!plain && sameIdentity() && await tracking.waitForCollectionEntry(this, id, version)) {
        if (sequence !== this.loadSequence) return;
        const choice = await new Promise((resolve, reject) => wx.showModal({
          title: '暂未确认分享来源', content: '可重试连接，或仅浏览这篇作品。仅浏览不会记录本次作品访问。',
          confirmText: '重试', cancelText: '仅浏览', success: resolve, fail: reject,
        }));
        if (sequence !== this.loadSequence) return;
        plain = choice.cancel === true;
        if (!plain && !choice.confirm) { this.setData({ opening: -1 }); return; }
      }
      if (sequence !== this.loadSequence) return;
      const token = plain || !sameIdentity() ? '' : tracking.collectionToken(this, id, version);
      const path = target.path + (plain ? '&untracked_share=1' : token ? '&st=' + encodeURIComponent(token) : '');
      this.setData({ opening: -1 });
      tracking.emit(this, 'content_click', { target_content_id: query.content_id, component_key: 'collection_item', action_key: 'open_content' });
      wx.navigateTo({ url: path, fail: () => this.setData({ error: '作品打开失败，请重试' }) });
    } catch (error) {
      if (sequence !== this.loadSequence) return;
      if (error.data?.reason === 'project_collection_item_unavailable') {
        if (chapterLayout) {
          await this.loadCollection(position);
          return;
        }
        const coverID = this.sourceItems[position]?.cover?.media_id;
        this.sourceItems[position] = { available: false };
        const patch = { opening: -1, ['items[' + position + ']']: { index: position, available: false, title: '', cover_url: '', cover_height: item.cover_height } };
        if (coverID && this.data.collection?.cover?.media_id === coverID) patch['collection.cover'] = null;
        patch.availableCount = this.data.items.filter((candidate, index) => index !== position && candidate.available).length;
        this.setData(patch);
        this.applyView();
        wx.showToast({ title: '这条作品已失效', icon: 'none' });
      } else if (accessError(error)) {
        await this.loadCollection(position);
      } else {
        this.setData({ opening: -1 });
        wx.showToast({ title: error.networkError ? '请检查网络后重试' : '作品打开失败，请重试', icon: 'none' });
      }
    }
  },
  shareableCollection() {
    const collection = this.data.collection;
    if (collection?.layout === 'chapters' && !this.data.chapters.length) return null;
    return collection;
  },
  async copyWebLink() {
    const collection = this.shareableCollection();
    if (this.data.webLinkBusy || !this.data.contentReady || !collection) return;
    const account = String(wx.getStorageSync('token') || '');
    const sequence = this.loadSequence;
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
  setFriendShareState(state) {
    if (this.data.friendShareState !== state) this.setData({ friendShareState: state });
  },
  refreshFriendShare() {
    const collection = this.shareableCollection();
    if (!this.visible || !this.data.contentReady || !collection) return;
    const account = String(wx.getStorageSync('token') || '');
    if (!account || this.options.untracked_share === '1' || !tracking.consented()) {
      this.friendAttempt = null;
      this.setFriendShareState('plain');
      return;
    }
    const payload = this.shareValue();
    const generation = tracking.observation(this)?.generation || '';
    if (tracking.collectionFriendShareReady(this, payload)) {
      this.setFriendShareState('ready');
      return;
    }
    const previous = this.friendAttempt;
    if (previous && previous.collection === collection && previous.account === account &&
        previous.generation === generation && this.data.friendShareState !== 'ready') return;
    const attempt = { collection, account, generation };
    this.friendAttempt = attempt;
    this.setFriendShareState('pending');
    tracking.preheatCollectionFriendShare(this, payload).then(() => {
      if (this.friendAttempt !== attempt || !this.visible || this.data.collection !== collection) return;
      this.setFriendShareState(tracking.collectionFriendShareReady(this, this.shareValue()) ? 'ready' : 'failed');
    });
  },
  retryFriendShare() {
    this.friendAttempt = null;
    this.refreshFriendShare();
  },
  onShareAppMessage(event) { return this.shareValue(event?.target?.dataset?.shareMode === 'plain'); },
  shareValue(ordinary = false) {
    const collection = this.shareableCollection();
    if (!collection) return {};
    const plain = ordinary || String(this.options.untracked_share || '') === '1' ? '&untracked_share=1' : '';
    return { title: collection.title, path: '/pages/collectionreader/collectionreader?collection_id=' + encodeURIComponent(collection.collection_id) + '&collection_version=' + collection.version + plain, imageUrl: collection.cover ? collection.cover.url : undefined };
  },
  onShareTimeline() { return this.getTimelineSharePayload(); },
  getTimelineSharePayload() {
    const collection = this.shareableCollection();
    if (!collection) return {};
    const plain = String(this.options.untracked_share || '') === '1' ? '&untracked_share=1' : '';
    return { title: collection.title, query: 'collection_id=' + encodeURIComponent(collection.collection_id) + '&collection_version=' + collection.version + plain, imageUrl: collection.cover ? collection.cover.url : undefined };
  },
});
export {};
