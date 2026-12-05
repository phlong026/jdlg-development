// @ts-nocheck
'use strict';
const { dropAt } = require('../../utils/collection-touch-drag');
const api = require('../../utils/project-collections-api');
const { getContent, getManagedContentVersion, downloadDocumentPreviewPage } = require('../../utils/phase3-api');
const { resolveProtectedMediaURL, nativeListThumbnail, downloadNativeThumbnail } = require('../../utils/protected-media');

const initialCandidates = () => ({
  candidates: [], candidateCursor: '', candidateSearchInput: '', candidateSearch: '',
  candidateLoading: false, candidateError: '',
});
const initialMovePicker = () => ({
  movePickerOpen: false, movePickerSourceID: '', movePickerSourceRevision: 0,
  movePickerSourceParentID: '', movePickerSourceTitle: '', movePickerTargets: [],
  movePickerSelectedID: null,
});

const initial = () => ({
  ...initialCandidates(),
  ...initialMovePicker(),
  loading: false, loadingMore: false, busy: false, loginRequired: false, denied: false,
  error: '', notice: '', collections: [], collectionTree: [], nextCursor: '', editing: false, managing: false,
  collectionSearch: '', expandedCollectionIDs: [], managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '',
  collectionTab: 'mine', discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverLoading: false,
  discoverError: '', discoverCopyError: '', copyingCollectionID: '', copyOwnerIndex: 0,
  quickCreateOpen: false, quickTitle: '', quickParentID: '', quickParentTitle: '', quickBusy: false,
  tagManagerOpen: false, dragID: '', dragTarget: '', dragMode: '', dragTitle: '', dragY: 0, dragCanRoot: false, dragWrite: false,
  managementScopes: [], managementScopeIndex: 0,
  current: null, title: '', description: '', owners: [], ownerChoices: [], ownerIndex: 0,
  selectedItems: [], unavailableCount: 0, pendingItem: null, preview: null, dirty: false, coverItemIndex: null, parentID: '',
  maxItems: api.MAX_ITEMS || 500,
});
const sourceKey = item => String(item.content_id) + ':' + String(item.content_version);
const cleanupNotice = count => '已自动移除 ' + count + ' 个失效作品';
function unavailableSourceKeys(error, requestedItems) {
  const detail = error.data || {};
  if (error.statusCode !== 404 || detail.reason !== 'project_collection_sources_unavailable' || !Array.isArray(detail.unavailable_items)) return new Set();
  const requested = new Set(requestedItems.map(sourceKey));
  return new Set(detail.unavailable_items.filter(item => item && requested.has(sourceKey(item))).map(sourceKey));
}
function retainedCoverIndex(cover, items) {
  if (!cover) return null;
  const index = items.findIndex(item => sourceKey(item) === sourceKey(cover));
  return index >= 0 ? index : null;
}
const childCreationBlocked = parent => !parent || !!parent.parent_id || parent.status === 'revoked' || parent.status === 'deleted';
function listCover(item) {
  if (item.available === false || !item.cover?.url) return '';
  return api.mediaURL(item.cover.url, item.copied || item.version > 0 || item.content_version > 0 ? 'cover' : 'private-cover');
}
function loadListThumbnail(item) {
  const cover = listCover(item);
  if (cover) return resolveProtectedMediaURL(cover);
  return item.type === 'document' ? downloadDocumentPreviewPage(item.content_id, 1, 'thumb') : '';
}
function selectionCoverKey(item) {
  if (item.type === 'document') return item.available === true && item.content_id ? sourceKey(item) + ':document-preview' : '';
  if (item.available === false || !item.cover?.url) return '';
  return sourceKey(item) + ':' + item.cover.media_id + ':' + item.cover.url;
}
const collectionSummary = item => {
  const direct = Number.isFinite(Number(item.direct_count)) ? Number(item.direct_count) : (item.items || []).length;
  const total = Number.isFinite(Number(item.total_count)) ? Number(item.total_count) : direct;
  const summary = Object.assign({}, item, { parent_id: String(item.parent_id || ''), item_count: direct, direct_count: direct, total_count: total, child_count: Number(item.child_count || 0) });
  delete summary.items;
  delete summary.aggregate_items;
  return summary;
};
const formatLabel = item => ({ gallery: '图集笔记', video: '视频笔记', article: '文章', note: '项目笔记', document: '文件' }[item.presentation || item.type] || '内容');
const collectionOrder = item => Number(item.sort_order) || (Date.parse(item.created_at) || 0) * 1000;
const newestCreated = (a, b) => collectionOrder(b) - collectionOrder(a) || String(a.collection_id).localeCompare(String(b.collection_id));

Page({
  data: initial(),
  onLoad(options) {
    this.requestedID = String(options?.id || '');
    this.requestedDocumentID = String(options?.add_document_id || '');
    this.requestedContentID = String(options?.add_content_id || '');
    this.requestedContentVersion = Number(options?.add_content_version || 0);
  },
  onShow() {
    wx.hideShareMenu();
    this.visible = true;
    const token = String(wx.getStorageSync('token') || '');
    if (this.account !== token) {
      this.account = token; this.loaded = false; this.authorizationRecheck = false; this.createKey = ''; this.publishKey = '';
      this._discoverRequest = null; this._copyRequest = null; this._copyAttempts = null;
      this.setData({ ...initial(), ...this.finishAnyCollectionDrag() });
    }
    this.epoch = (this.epoch || 0) + 1;
    if (!token) { this.setData({ loginRequired: true, loading: false }); return; }
    if (this.data.collectionTab === 'others') return this.loadDiscover();
    return this.loadHome(this.epoch);
  },
  onHide() {
    this.stopManagementCoverObserver();
    const dragPatch = this.finishAnyCollectionDrag();
    this.visible = false; this.epoch = (this.epoch || 0) + 1;
    this._discoverRequest = null; this._copyRequest = null;
    this.setData({ loadingMore: false, busy: false, candidateLoading: false, quickBusy: false, discoverLoading: false, copyingCollectionID: '', ...initialMovePicker(), ...dragPatch });
  },
  onUnload() {
    this.stopManagementCoverObserver();
    const dragPatch = this.finishAnyCollectionDrag();
    this.visible = false; this.epoch = (this.epoch || 0) + 1;
    this.setData({ quickBusy: false, ...initialMovePicker(), ...dragPatch });
  },
  currentRequest(epoch) { return this.visible && epoch === this.epoch && this.account === String(wx.getStorageSync('token') || ''); },
  authorizationFailure(error) {
    if (error.statusCode !== 401 && error.statusCode !== 403) return false;
    this.stopManagementCoverObserver();
    const dragPatch = this.finishAnyCollectionDrag();
    this.epoch = (this.epoch || 0) + 1; this._candidateRequest = (this._candidateRequest || 0) + 1;
    this.loaded = false; this.authorizationRecheck = true; this.publishKey = ''; this._previewSignature = '';
    this.setData({ ...(this.data.editing && this.data.dirty ? {} : initial()), ...dragPatch,
      loading: false, loadingMore: false, busy: false, denied: error.statusCode === 403,
      loginRequired: error.statusCode === 401, error: error.message || '工作台授权已失效，请联系管理员后重试。',
      preview: null, candidates: [], candidateCursor: '', collections: [], collectionTree: [], nextCursor: '' });
    return true;
  },
  editorRequest() {
    const epoch = this.epoch, editor = this._editorGeneration || 0;
    const operation = this._editorOperation = (this._editorOperation || 0) + 1;
    return () => this.currentRequest(epoch) && editor === (this._editorGeneration || 0) && operation === this._editorOperation;
  },
  decorate(item) {
    const reference = item.type === 'document' ? { ...item, content_version: 0 } : item;
    const cover = listCover(reference);
    return Object.assign({}, reference, { source_key: sourceKey(reference), cover_url: cover, format_label: formatLabel(reference), status_text: reference.status === 'revoked' ? '已撤回' : reference.version > 0 ? '已发布 V' + reference.version : '草稿' });
  },
  async resolveCovers(items) {
    const decorated = (items || []).map(item => this.decorate(item));
    let next = 0;
    const worker = async () => {
      while (next < decorated.length) {
        const item = decorated[next++];
        if (!item.cover_url) continue;
        try { item.cover_url = await resolveProtectedMediaURL(item.cover_url); }
        catch (_) { item.cover_url = ''; }
      }
    };
    await Promise.all(Array.from({ length: Math.min(4, decorated.length) }, worker));
    return decorated;
  },
  async collectionCoverFailed(event) {
    const { field, key, src } = event.currentTarget.dataset;
    const rows = () => field === 'preview' ? this.data.preview?.collection.items : this.data[field];
    const dataPath = field === 'preview' ? 'preview.collection.items' : field;
    const indexOfCover = () => (rows() || []).findIndex(item => item.source_key === key && item.cover_url === src && item.available !== false);
    const epoch = this.epoch;
    if (!src || indexOfCover() < 0) return;
    const retries = this._nativeCoverRetries?.epoch === epoch ? this._nativeCoverRetries
      : (this._nativeCoverRetries = { epoch, urls: new Set() });
    let url = '';
    if (nativeListThumbnail(src)) {
      const retryKey = JSON.stringify([field, key, src]);
      if (retries.urls.has(retryKey)) return;
      retries.urls.add(retryKey);
      url = await downloadNativeThumbnail(src);
    }
    if (!this.currentRequest(epoch)) return;
    const index = indexOfCover();
    if (index >= 0) this.setData({ [dataPath + '[' + index + '].cover_url']: url });
  },
  listCoverKey(field, item) {
    const identity = field === 'collections' ? item.collection_id + ':' + item.revision : sourceKey(item);
    return JSON.stringify([identity, item.owner_id, item.cover?.media_id, item.cover?.url]);
  },
  decorateRows(field, items) {
    const previous = new Map(this.data[field].map(item => [this.listCoverKey(field, item), item.cover_url]));
    return (items || []).map(item => {
      const row = this.decorate(item);
      row.cover_url = row.cover_url && (nativeListThumbnail(row.cover_url) || previous.get(this.listCoverKey(field, row))) || '';
      return row;
    });
  },
  hydrateListCovers(field, epoch) {
    const editor = field === 'candidates' ? this._editorGeneration || 0 : null;
    const current = () => this.currentRequest(epoch) && (editor === null || editor === (this._editorGeneration || 0));
    const queues = this._listCoverQueues || (this._listCoverQueues = {});
    let queue = queues[field];
    if (!queue || queue.epoch !== epoch || queue.editor !== editor) {
      queue = queues[field] = { epoch, editor, active: 0, seen: new Set() };
    }
    const pump = () => {
      while (current() && queue.active < 4) {
        const item = this.data[field].find(row => row.available !== false && row.cover?.url
          && !row.cover_url && !queue.seen.has(this.listCoverKey(field, row)));
        if (!item) return;
        const key = this.listCoverKey(field, item);
        queue.seen.add(key); queue.active += 1;
        Promise.resolve().then(() => current() ? resolveProtectedMediaURL(listCover(item)) : '')
          .catch(() => '').then(url => {
            if (!url || !current()) return;
            const index = this.data[field].findIndex(row => row.available !== false && this.listCoverKey(field, row) === key);
            if (index >= 0) this.setData({ [field + '[' + index + '].cover_url']: url });
          }).finally(() => { queue.active -= 1; pump(); });
      }
    };
    pump();
  },
  deferredItems(items, includePrivateDocuments = false) {
    const known = new Map(this.data.selectedItems.filter(ref => ref.cover_url).map(ref => [selectionCoverKey(ref), ref.cover_url]));
    return (items || []).map(item => {
      const decorated = this.decorate(item);
      const eligible = decorated.type !== 'document' || includePrivateDocuments;
      const native = eligible && decorated.cover_url && nativeListThumbnail(decorated.cover_url);
      decorated.cover_url = native || eligible && known.get(selectionCoverKey(decorated)) || '';
      return decorated;
    });
  },
  hydrateItems(path, items, current) {
    if (path === 'selectedItems') { this.hydrateSelection(); return; }
    const management = path === 'managementItems';
    if (management) this.stopManagementCoverObserver();
    const needsCover = item => !item.cover_url && item.available !== false && (item.type === 'document' ? management && item.available : !!item.cover?.url);
    const remaining = new Map(items.filter(needsCover).map(item => [sourceKey(item), item]));
    if (!remaining.size) return;
    const queue = [];
    let running = 0, observer;
    const live = () => current() && (!observer || this._managementCoverObserver === observer);
    const load = async item => {
      const url = await loadListThumbnail(item);
      if (!live() || !url) return;
      const list = management ? this.data.managementItems : this.data.preview?.collection.items;
      if (!list) return;
      const matchingIndex = rows => rows.findIndex(ref => sourceKey(ref) === sourceKey(item) && ref.available !== false);
      const index = matchingIndex(list), patch = {};
      if (index >= 0) patch[path + '[' + index + '].cover_url'] = url;
      if (management) {
        const source = matchingIndex(this.data.managementSourceItems);
        if (source >= 0) patch['managementSourceItems[' + source + '].cover_url'] = url;
      }
      if (Object.keys(patch).length) this.setData(patch);
    };
    const pump = () => {
      while (live() && running < 4 && queue.length) {
        running++;
        load(queue.shift()).catch(() => {}).finally(() => { running--; pump(); });
      }
    };
    const enqueue = key => {
      if (remaining.has(key)) { queue.push(remaining.get(key)); remaining.delete(key); }
    };
    if (management && wx.createIntersectionObserver) {
      observer = this._managementCoverObserver = wx.createIntersectionObserver(this, { observeAll: true });
      observer.relativeToViewport({ bottom: 160 }).observe('.management-row', entry => {
        if (live() && entry.intersectionRatio > 0 && entry.dataset?.key) { enqueue(entry.dataset.key); pump(); }
      });
      this.data.managementItems.slice(0, 4).forEach(item => enqueue(sourceKey(item)));
    } else {
      for (const key of remaining.keys()) enqueue(key);
    }
    pump();
  },
  stopManagementCoverObserver() {
    if (this._managementCoverObserver) this._managementCoverObserver.disconnect();
    this._managementCoverObserver = null;
  },
  refreshManagementCovers() {
    const epoch = this.epoch, id = this.data.managementCollection?.collection_id;
    if (id) this.hydrateItems('managementItems', this.data.managementItems, () => this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === id);
  },
  hydrateSelection() {
    const epoch = this.epoch, editor = this._editorGeneration || 0;
    const current = () => this.currentRequest(epoch) && this.data.editing && editor === (this._editorGeneration || 0);
    if (!current()) return;
    let queue = this._selectedCovers;
    if (!queue || queue.epoch !== epoch || queue.editor !== editor) queue = this._selectedCovers = { epoch, editor, active: 0, seen: new Set() };
    const pump = () => {
      while (current() && queue.active < 4) {
        const item = this.data.selectedItems.find(ref => {
          const key = selectionCoverKey(ref);
          return key && !ref.cover_url && !queue.seen.has(key);
        });
        if (!item) return;
        const key = selectionCoverKey(item);
        queue.seen.add(key); queue.active += 1;
        Promise.resolve().then(() => {
          if (!current()) return '';
          return loadListThumbnail(item);
        }).catch(() => '').then(url => {
          if (!current() || !url) return;
          const index = this.data.selectedItems.findIndex(ref => selectionCoverKey(ref) === key);
          if (index >= 0) this.setData({ ['selectedItems[' + index + '].cover_url']: url });
        }).finally(() => { queue.active -= 1; pump(); });
      }
    };
    pump();
  },
  async loadHome(epoch) {
    const quiet = this.loaded === true;
    const operation = this._editorOperation || 0;
    this.setData({ loading: !quiet, loginRequired: false, denied: false, error: '', notice: '' });
    try {
      const [context, page] = await Promise.all([api.workbenchContext(), this.listAllCollections()]);
      if (!this.currentRequest(epoch)) return;
      const owners = Array.isArray(context.owners) ? context.owners : [];
      const ownerChoices = Array.isArray(context.owner_choices) ? context.owner_choices : [];
      const actor = Number((wx.getStorageSync('userInfo') || {}).id);
      const copyOwner = this.data.ownerChoices[this.data.copyOwnerIndex]?.owner_id || (actor > 0 ? 'designer-' + actor : '');
      const copyOwnerIndex = Math.max(0, ownerChoices.findIndex(item => item.owner_id === copyOwner));
      const selectedChoice = this.data.ownerChoices[this.data.ownerIndex];
      const selectedOwner = this.data.current ? this.data.current.owner_id : selectedChoice && selectedChoice.owner_id;
      if (this.data.editing && selectedOwner && !owners.includes(selectedOwner)) throw Object.assign(new Error('原内容空间已无管理权限，请返回列表重新选择。'), { statusCode: 403 });
      const restoringDraft = this.authorizationRecheck && this.data.editing;
      if (restoringDraft && this.data.current) {
        await api.getCollection(this.data.current.collection_id);
        if (!this.currentRequest(epoch)) return;
      }
      const collections = this.decorateRows('collections', (page.items || []).map(collectionSummary));
      let pendingItem = this.data.pendingItem;
      if (pendingItem && !owners.includes(pendingItem.owner_id)) pendingItem = null;
      if (this.requestedDocumentID) {
        const id = this.requestedDocumentID;
        const document = await getContent(id);
        if (!this.currentRequest(epoch)) return;
        this.requestedDocumentID = '';
        if (document.content_id !== id || document.type !== 'document' || document.status !== 'draft' || document.read_only || !owners.includes(document.owner_id)) {
          throw new Error('该文档已不可访问');
        }
        pendingItem = this.decorate({ content_id: id, title: document.title, owner_id: document.owner_id, type: 'document', available: true });
      } else if (this.requestedContentID) {
        const id = this.requestedContentID, version = this.requestedContentVersion;
        if (!Number.isSafeInteger(version) || version <= 0) throw new Error('作品版本无效');
        const work = await getManagedContentVersion(id, version);
        if (!this.currentRequest(epoch)) return;
        this.requestedContentID = '';
        if (work.content_id !== id || Number(work.version) !== version || work.status !== 'published' || work.read_only
          || work.type === 'document' || !owners.includes(work.owner_id)) {
          throw new Error('该作品版本已不可访问');
        }
        pendingItem = this.decorate({
          content_id: id, content_version: version, title: work.title, owner_id: work.owner_id, type: work.type,
          presentation: work.presentation, cover: work.cover, available: true,
        });
        pendingItem.cover_url = '';
      }
      this.setData({ owners, ownerChoices, copyOwnerIndex, maxItems: Number(page.max_items) > 0 ? Number(page.max_items) : this.data.maxItems, ownerIndex: Math.max(0, ownerChoices.findIndex(item => item.owner_id === selectedOwner)), ...(operation === (this._editorOperation || 0) ? { busy: false } : {}), collections, nextCursor: '', loading: false, pendingItem });
      this.rebuildCollectionTree();
      this.loaded = true;
      this.authorizationRecheck = false;
      this.hydrateListCovers('collections', epoch);
      if (this.data.editing) {
        const editor = this._editorGeneration || 0;
        const current = () => this.currentRequest(epoch) && editor === (this._editorGeneration || 0);
        this.hydrateItems('selectedItems', this.data.selectedItems, current);
        const preview = this.data.preview;
        if (preview) this.hydrateItems('preview.collection.items', preview.collection.items, () => current() && this.data.preview === preview);
        if (this.data.candidates.length) this.hydrateListCovers('candidates', epoch);
        else if (operation === (this._editorOperation || 0)) await this.loadCandidates(false);
      }
      if (this.requestedID) { const id = this.requestedID; this.requestedID = ''; await this.openEditorByID(id, epoch); }
    } catch (error) {
      if (!this.currentRequest(epoch)) return;
      if (this.authorizationFailure(error)) return;
      this.setData({
        loading: false, denied: this.authorizationRecheck === true, error: error.message || '合集加载失败',
      });
    }
  },
  async listAllCollections() {
    if (typeof api.listAllCollections === 'function') return api.listAllCollections();
    const items = [], seenIDs = new Set(), seenCursors = new Set();
    let cursor = '', maxItems = this.data.maxItems;
    for (let pageIndex = 0; pageIndex < 100; pageIndex += 1) {
      const page = await api.listCollections({ cursor, limit: 100 });
      maxItems = Number(page.max_items) > 0 ? Number(page.max_items) : maxItems;
      for (const item of page.items || []) {
        if (!item?.collection_id || seenIDs.has(item.collection_id)) continue;
        seenIDs.add(item.collection_id); items.push(item);
      }
      const next = String(page.next_cursor || '');
      if (!next) return { items, next_cursor: '', max_items: maxItems };
      if (seenCursors.has(next)) throw new Error('合集分页异常，请重新加载');
      seenCursors.add(next); cursor = next;
    }
    throw new Error('合集数量过多，请联系管理员整理后重试');
  },
  switchCollectionTab(event) {
    if (this.drag || this.dragWrite) return;
    const tab = event.currentTarget.dataset.tab;
    if (!['mine', 'others'].includes(tab) || tab === this.data.collectionTab || !this.currentRequest(this.epoch)
      || this.data.pendingItem || this.data.editing || this.data.managing || this.data.quickCreateOpen || this.data.tagManagerOpen) return;
    this._discoverRequest = null; this._copyRequest = null;
    this.setData({ collectionTab: tab, discoverLoading: false, copyingCollectionID: '', discoverCopyError: '' });
    if (tab === 'others' && !this.data.discoverLoaded) return this.loadDiscover();
  },
  async loadDiscover(more = false) {
    const epoch = this.epoch, cursor = more ? this.data.discoverCursor : '';
    if (!this.currentRequest(epoch) || this.data.collectionTab !== 'others' || this._discoverRequest || (more && !cursor)) return;
    const request = this._discoverRequest = {};
    const current = () => this.currentRequest(epoch) && this.data.collectionTab === 'others' && this._discoverRequest === request;
    this._retryDiscoverMore = more;
    this.setData({ discoverLoading: true, discoverError: '' });
    try {
      const page = await api.discoverCollections({ cursor, limit: 20 });
      if (!current()) return;
      const items = more ? this.data.discoverItems.slice() : [];
      const seen = new Set(items.map(item => item.collection_id));
      for (const item of page.items || []) {
        if (!item.collection_id || seen.has(item.collection_id)) continue;
        seen.add(item.collection_id);
        items.push({ ...item, dateLabel: String(item.published_at || '').slice(0, 10) });
      }
      const next = String(page.next_cursor || '');
      if (next && next === cursor) throw new Error('分页暂不可用，请重试');
      this.setData({ discoverItems: items, discoverCursor: next, discoverLoaded: true });
    } catch (error) {
      if (current()) this.setData({ discoverError: error.message || '公开合集加载失败' });
    } finally {
      if (current()) {
        this._discoverRequest = null;
        this.setData({ discoverLoading: false });
      }
    }
  },
  loadDiscoverMore() { return this.loadDiscover(true); },
  retryDiscover() { return this.loadDiscover(this._retryDiscoverMore === true); },
  setCopyOwner(event) {
    const copyOwnerIndex = Number(event.detail.value);
    if (!this._copyRequest && this.data.ownerChoices[copyOwnerIndex]) this.setData({ copyOwnerIndex, discoverCopyError: '' });
  },
  async copyDiscoveredCollection(event) {
    const epoch = this.epoch, id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    if (!this.currentRequest(epoch) || this.data.collectionTab !== 'others' || this._copyRequest || !Number.isSafeInteger(version) || version < 1
      || !this.data.discoverItems.some(item => item.collection_id === id && item.version === version)) return;
    const owner = this.data.ownerChoices[this.data.copyOwnerIndex];
    if (!owner?.owner_id) { this.setData({ discoverCopyError: '当前账号没有可用的内容归属' }); return; }
    const request = this._copyRequest = {};
    const current = () => this.currentRequest(epoch) && this.data.collectionTab === 'others' && this._copyRequest === request;
    this.setData({ copyingCollectionID: id, discoverCopyError: '' });
    try {
      const attempts = this._copyAttempts || (this._copyAttempts = new Map());
      const source = JSON.stringify([id, version, owner.owner_id]);
      if (!attempts.has(source)) attempts.set(source, api.mutationKey('collection-copy'));
      const copied = await api.copyPublishedCollection(id, version, { owner_id: owner.owner_id, idempotency_key: attempts.get(source) });
      if (!current()) return;
      if (!copied.collection_id || copied.collection_id === id || copied.owner_id !== owner.owner_id || copied.status !== 'draft' || Number(copied.version) !== 0) {
        throw new Error('副本结果暂未确认，请重试');
      }
      attempts.delete(source);
      this._copyRequest = null;
      this._discoverRequest = null;
      const collections = this.decorateRows('collections', [collectionSummary(copied), ...this.data.collections.filter(item => item.collection_id !== copied.collection_id)]);
      this.setData({ collections, collectionTab: 'mine', discoverLoading: false, copyingCollectionID: '' });
      this.rebuildCollectionTree();
      this.hydrateListCovers('collections', epoch);
      await this.openEditorByID(copied.collection_id, epoch);
    } catch (error) {
      if (current()) this.setData({ discoverCopyError: error.message || '合集复制失败，请重试' });
    } finally {
      if (current()) {
        this._copyRequest = null;
        this.setData({ copyingCollectionID: '' });
      }
    }
  },
  collectionTreeFor(collections) {
    const query = String(this.data.collectionSearch || '').trim().toLowerCase();
    const children = new Map();
    for (const item of collections.slice().sort(newestCreated)) {
      const parent = String(item.parent_id || '');
      if (!children.has(parent)) children.set(parent, []);
      children.get(parent).push(item);
    }
    const roots = (children.get('') || []).map(root => {
      const allChildren = children.get(root.collection_id) || [];
      const rootMatches = !query || String(root.title || '').toLowerCase().includes(query);
      const visibleChildren = query ? allChildren.filter(item => String(item.title || '').toLowerCase().includes(query)) : allChildren;
      if (!rootMatches && !visibleChildren.length) return null;
      const expanded = query ? visibleChildren.length > 0 : this.data.expandedCollectionIDs.includes(root.collection_id);
      return { ...root, children: rootMatches && query ? allChildren : visibleChildren, expanded };
    }).filter(Boolean);
    return roots;
  },
  rebuildCollectionTree() {
    this.setData({ collectionTree: this.collectionTreeFor(this.data.collections) });
  },
  setCollectionSearch(event) {
    if (this.drag || this.dragWrite) return;
    this.setData({ collectionSearch: String(event.detail.value || '') });
    this.rebuildCollectionTree();
  },
  clearCollectionSearch() {
    if (this.drag || this.dragWrite) return;
    this.setData({ collectionSearch: '' });
    this.rebuildCollectionTree();
  },
  toggleCollection(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!id || this.drag || this.dragWrite || this.data.busy) return;
    const expanded = new Set(this.data.expandedCollectionIDs);
    if (expanded.has(id)) expanded.delete(id); else expanded.add(id);
    this.setData({ expandedCollectionIDs: Array.from(expanded) });
    this.rebuildCollectionTree();
  },
  async loadMore() {
    if (this.data.loadingMore || !this.data.nextCursor) return;
    const epoch = this.epoch;
    this.setData({ loadingMore: true, error: '' });
    try {
      const page = await api.listCollections({ cursor: this.data.nextCursor, limit: 20 });
      if (!this.currentRequest(epoch)) return;
      const seen = new Set(this.data.collections.map(item => item.collection_id));
      const incoming = this.decorateRows('collections', (page.items || []).filter(item => !seen.has(item.collection_id)).map(collectionSummary));
      this.setData({ collections: this.data.collections.concat(incoming), nextCursor: page.next_cursor || '', loadingMore: false });
      this.hydrateListCovers('collections', epoch);
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ loadingMore: false, error: error.message || '加载失败' }); }
  },
  async startCreate() {
    if (this.data.busy) return;
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    this.createKey = this.createKey || api.mutationKey('collection-create');
    this.publishKey = '';
    const pending = this.data.pendingItem;
    const ownerIndex = pending ? this.data.ownerChoices.findIndex(item => item.owner_id === pending.owner_id) : 0;
    if (ownerIndex < 0) { this.setData({ error: '该内容的归属已不可用' }); return; }
    this.setData({ ...initialCandidates(), editing: true, managing: false, current: null, title: '', description: '', selectedItems: pending ? [pending] : [], unavailableCount: 0, preview: null, error: '', notice: '', ownerIndex, coverItemIndex: null, parentID: '', dirty: true });
    this.hydrateSelection();
    await this.loadCandidates(false);
  },
  openEditor(event) { return this.openEditorByID(String(event.currentTarget.dataset.id || ''), this.epoch); },
  async openEditorByID(id, epoch = this.epoch) {
    if (!id || this.data.busy || !this.currentRequest(epoch)) return;
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    const current = this.editorRequest();
    this.setData({ busy: true, error: '', preview: null });
    try {
      const collection = await api.getCollection(id);
      if (!current()) return;
      const ownerIndex = Math.max(0, this.data.ownerChoices.findIndex(item => item.owner_id === collection.owner_id));
      this.createKey = '';
      this.publishKey = '';
      const selectedItems = this.deferredItems(collection.items, true);
      if (!current()) return;
      const pending = this.data.pendingItem;
      if (pending && (pending.owner_id !== collection.owner_id || collection.status === 'revoked')) {
        this.setData({ busy: false, error: '请选择同一归属下可编辑的合集' });
        return;
      }
      const added = !!pending && !selectedItems.some(item => sourceKey(item) === sourceKey(pending));
      if (added && selectedItems.length >= this.data.maxItems) {
        this.setData({ busy: false, error: '合集已满，请先移除部分内容' });
        return;
      }
      if (added) selectedItems.push(pending);
      const matchesCover = item => item && item.available !== false && collection.cover?.media_id && item.cover?.media_id === collection.cover.media_id;
      const preferredCoverIndex = collection.cover_item_index;
      const coverIndex = Number.isInteger(preferredCoverIndex) && matchesCover(selectedItems[preferredCoverIndex])
        ? preferredCoverIndex : selectedItems.findIndex(matchesCover);
      this.setData({
        ...initialCandidates(), editing: true, managing: false, current: collection, title: collection.title || '', description: collection.description || '', parentID: String(collection.parent_id || ''),
        selectedItems, unavailableCount: selectedItems.filter(item => item.available === false).length,
        coverItemIndex: coverIndex >= 0 ? coverIndex : null, ownerIndex, busy: false,
        dirty: added, notice: pending ? (added ? '保存后将加入合集草稿' : '此内容已在合集中') : '',
      });
      this.hydrateItems('selectedItems', selectedItems, current);
      await this.loadCandidates(false);
    } catch (error) { if (current()) this.setData({ busy: false, error: error.message || '合集不可访问' }); }
  },
  closeEditor() {
    if (this.data.busy) return;
    const epoch = this.epoch;
    const editor = this._editorGeneration || 0;
    const close = () => { if (!this.currentRequest(epoch) || editor !== (this._editorGeneration || 0) || this.data.busy) return; this._editorGeneration = editor + 1; this.createKey = ''; this.setData({ ...initialCandidates(), editing: false, current: null, preview: null, selectedItems: [], unavailableCount: 0, error: '', notice: '', dirty: false }); };
    if (!this.data.dirty) { close(); return; }
    wx.showModal({ title: '放弃未保存的修改？', confirmText: '放弃修改', cancelText: '继续编辑', success: result => { if (result.confirm) close(); } });
  },
  goBack() {
    if (this.drag || this.dragWrite) { this.cancelCollectionDrag(); return; }
    if (this.data.quickCreateOpen) { this.closeQuickCreate(); return; }
    if (this.data.editing) { this.closeEditor(); return; }
    if (this.data.managing) { this.setData({ managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '', error: '' }); return; }
    wx.navigateBack({delta:1});
  },
  setTitle(event) { this.setData({ title: event.detail.value, dirty: true, preview: null }); },
  setDescription(event) { this.setData({ description: event.detail.value, dirty: true, preview: null }); },
  setOwner(event) {
    if (this.data.current || this.data.pendingItem || this.data.busy) return;
    const ownerIndex = Number(event.detail.value) || 0;
    if (ownerIndex === this.data.ownerIndex || !this.data.ownerChoices[ownerIndex]) return;
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    this.setData({ ...initialCandidates(), ownerIndex, selectedItems: [], unavailableCount: 0, coverItemIndex: null, dirty: true, preview: null });
    return this.loadCandidates(false);
  },
  setCandidateSearchInput(event) {
    this.setData({ candidateSearchInput: String(event.detail.value || '') });
  },
  submitCandidateSearch() {
    if (this.data.busy) return;
    const query = this.data.candidateSearchInput.trim();
    this.setData({ candidateSearch: query, candidates: [], candidateCursor: '', candidateError: '' });
    return this.loadCandidates(false);
  },
  clearCandidateSearch() {
    if (this.data.busy) return;
    this.setData({ candidateSearchInput: '' });
    return this.submitCandidateSearch();
  },
  async loadCandidates(more) {
    if (more && (this.data.busy || this.data.candidateLoading || !this.data.candidateCursor)) return;
    const cursor = more ? this.data.candidateCursor : '';
    const epoch = this.epoch, editor = this._editorGeneration || 0;
    const owner = this.data.current ? this.data.current.owner_id : (this.data.ownerChoices[this.data.ownerIndex] || {}).owner_id;
    const query = this.data.candidateSearch;
    const request = this._candidateRequest = (this._candidateRequest || 0) + 1;
    const current = () => this.currentRequest(epoch) && editor === (this._editorGeneration || 0) && request === this._candidateRequest;
    this.setData({ candidateLoading: true, candidateError: '' });
    try {
      const page = await api.listCandidates({ cursor, limit: 20, owner, q: query });
      if (!current()) return;
      const selected = new Set(this.data.selectedItems.map(sourceKey));
      const base = more ? this.data.candidates : [];
      const seen = new Set(base.map(sourceKey));
      const incoming = this.decorateRows('candidates', page.items).filter(item => {
        const key = sourceKey(item);
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
      }).map(item => ({ ...item, selected: selected.has(sourceKey(item)) }));
      this.setData({ candidates: base.concat(incoming), candidateCursor: page.next_cursor || '', candidateLoading: false });
      this.hydrateListCovers('candidates', epoch);
    } catch (error) {
      if (current()) this.setData({ candidateLoading: false, candidateError: error.message || '可选内容加载失败' });
    }
  },
  loadMoreCandidates() { return this.loadCandidates(true); },
  retryCandidates() { return this.loadCandidates(Boolean(this.data.candidateCursor)); },
  selectLoadedCandidates() {
    if (this.data.busy) return;
    const selected = new Set(this.data.selectedItems.map(sourceKey));
    const additions = this.data.candidates.filter(item => item.available !== false && !selected.has(sourceKey(item)));
    if (!additions.length) return;
    if (this.data.selectedItems.length + additions.length > this.data.maxItems) {
      this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请缩小搜索范围后重试' });
      return;
    }
    this.setSelectedItems(this.data.selectedItems.concat(additions));
  },
  deselectLoadedCandidates() {
    if (this.data.busy) return;
    const loaded = new Set(this.data.candidates.filter(item => item.available !== false).map(sourceKey));
    const remaining = this.data.selectedItems.filter(item => !loaded.has(sourceKey(item)));
    if (remaining.length !== this.data.selectedItems.length) this.setSelectedItems(remaining);
  },
  toggleCandidate(event) {
    if (this.data.busy) return;
    const id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    const key = id + ':' + version;
    const selected = this.data.selectedItems.slice();
    const index = selected.findIndex(item => sourceKey(item) === key);
    if (index >= 0) selected.splice(index, 1);
    else {
      const source = this.data.candidates.find(item => sourceKey(item) === key);
      if (source && source.available === false) { this.setData({ error: '该作品已失效，请选择其他已发布作品' }); return; }
      if (source && selected.length >= this.data.maxItems) { this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请先移除部分作品' }); return; }
      if (source) selected.push(source);
    }
    this.setSelectedItems(selected);
  },
  removeItem(event) {
    if (this.data.busy) return;
    const index = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(index) || index < 0 || index >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice(); items.splice(index, 1);
    this.setSelectedItems(items);
  },
  removeUnavailableItems() {
    if (this.data.busy) return;
    if (this.pruneSelectedSources()) this.setData({ notice: '已移除失效作品，请保存草稿' });
  },
  pruneSelectedSources(unavailable = new Set()) {
    const before = this.data.selectedItems;
    const staleKeys = new Set(unavailable);
    for (const item of before) {
      if (item.available === false) staleKeys.add(sourceKey(item));
    }
    const items = before.filter(item => !staleKeys.has(sourceKey(item)));
    const removed = before.length - items.length;
    if (!removed) return 0;
    this._previewSignature = '';
    this.publishKey = '';
    this.setSelectedItems(items);
    const pending = this.data.pendingItem;
    this.setData({
      candidates: this.data.candidates.map(item => staleKeys.has(sourceKey(item)) ? { ...item, available: false, cover_url: '' } : item),
      pendingItem: pending && staleKeys.has(sourceKey(pending)) ? null : pending,
    });
    return removed;
  },
  setSelectedItems(items) {
    const keys = new Set(items.map(sourceKey));
    this.setData({ selectedItems: items, unavailableCount: items.filter(item => item.available === false).length, coverItemIndex: this.reindexCover(items), preview: null, dirty: true, error: '', notice: '', candidates: this.data.candidates.map(item => ({ ...item, selected: keys.has(sourceKey(item)) })) });
  },
  moveItem(event) {
    if (this.data.busy) return;
    const index = Number(event.currentTarget.dataset.index), direction = Number(event.currentTarget.dataset.direction);
    const target = index + direction;
    if (!Number.isInteger(index) || ![-1, 1].includes(direction) || target < 0 || target >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice();
    [items[index], items[target]] = [items[target], items[index]];
    this.setSelectedItems(items);
  },
  // B12 置顶：长列表省去逐级上移。条目重排后封面索引跟随条目走。
  topItem(event) {
    if (this.data.busy) return;
    const index = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(index) || index <= 0 || index >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice();
    const [moved] = items.splice(index, 1);
    items.unshift(moved);
    this.setSelectedItems(items);
  },
  // B12 封面自选：记录所选条目当前序号；重排时同步平移，移除时清空回退首图。
  setCoverItem(event) {
    if (this.data.busy) return;
    const index = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(index) || index < 0 || index >= this.data.selectedItems.length || this.data.selectedItems[index].type === 'document' || this.data.selectedItems[index].available === false) return;
    this.setData({ coverItemIndex: this.data.coverItemIndex === index ? null : index, preview: null, dirty: true });
  },
  reindexCover(items) {
    return retainedCoverIndex(this.data.selectedItems[this.data.coverItemIndex], items);
  },
  mutationError(error, unavailable, fallback) {
    if (this.authorizationFailure(error)) return;
    if (!unavailable.size) { this.setData({ busy: false, error: error.message || fallback }); return; }
    const annotate = item => unavailable.has(sourceKey(item)) ? { ...item, available: false, cover_url: '' } : item;
    const selectedItems = this.data.selectedItems.map(annotate);
    const count = selectedItems.filter(item => item.available === false).length;
    const coverIndex = this.data.coverItemIndex;
    this._previewSignature = '';
    this.publishKey = '';
    this.setData({
      busy: false, selectedItems, unavailableCount: count, candidates: this.data.candidates.map(annotate), preview: null,
      coverItemIndex: coverIndex !== null && selectedItems[coverIndex] && selectedItems[coverIndex].available === false ? null : coverIndex,
      error: count ? '有 ' + count + ' 个作品已失效，下次操作时自动移除' : '请重新保存并预览',
    });
  },
  draftInput() {
    const choice = this.data.ownerChoices[this.data.ownerIndex];
    const owner = this.data.current ? this.data.current.owner_id : choice && choice.owner_id;
    const input = {
      title: String(this.data.title || '').trim(), description: String(this.data.description || '').trim(), owner_id: owner || '',
      expected_revision: this.data.current ? Number(this.data.current.revision) : 0,
      idempotency_key: this.data.current ? '' : this.createKey,
      items: this.data.selectedItems.map(item => ({ content_id: item.content_id, content_version: Number(item.content_version) })),
      collaborators: this.data.current && this.data.current.collaborators || [],
      parent_id: String(this.data.parentID || ''),
    };
    // B12 封面自选：显式指定时才提交索引，未指定保持服务端"第一个有封面条目"的历史行为。
    if (this.data.coverItemIndex !== null && this.data.coverItemIndex !== undefined) input.cover_item_index = Number(this.data.coverItemIndex);
    return input;
  },
  async saveDraft() {
    const result = await this.persistDraft();
    return result ? result.saved : null;
  },
  async persistDraft(removed = 0, retry = true) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return null;
    removed += this.pruneSelectedSources();
    const input = this.draftInput();
    if (!input.title) { this.setData({ error: '请填写合集名称' }); return null; }
    if (!input.owner_id) { this.setData({ error: '请选择内容归属' }); return null; }
    if (input.items.length > this.data.maxItems) { this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请移除部分作品' }); return null; }
    const epoch = this.epoch, current = this.editorRequest(), id = this.data.current && this.data.current.collection_id;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const saved = await api.saveCollection(input, id || '');
      if (!current()) return null;
      let changedDuringSave = JSON.stringify(this.draftInput()) !== JSON.stringify(input);
      const selectedItems = changedDuringSave ? [] : this.deferredItems(saved.items, true);
      if (!current()) return null;
      changedDuringSave = changedDuringSave || JSON.stringify(this.draftInput()) !== JSON.stringify(input);
      this.createKey = '';
      const pending = this.data.pendingItem;
      const added = pending && input.items.some(item => sourceKey(item) === sourceKey(pending));
      const row = this.decorate(collectionSummary(saved));
      const savedCover = selectedItems.find(item => saved.cover?.media_id && item.cover?.media_id === saved.cover.media_id
        && item.cover.url === saved.cover.url && item.available !== false && item.cover_url);
      row.cover_url = savedCover ? savedCover.cover_url : '';
      const collections = [row].concat(this.data.collections.filter(item => item.collection_id !== saved.collection_id));
      this.setData(Object.assign({
        current: saved, collections, busy: false, preview: null,
        notice: (added ? '已加入合集草稿' : '已保存草稿') + (removed ? '，' + cleanupNotice(removed) : ''),
        dirty: changedDuringSave, pendingItem: added ? null : pending,
      }, changedDuringSave ? {} : { title: saved.title, description: saved.description || '', selectedItems, unavailableCount: selectedItems.filter(item => item.available === false).length }));
      this.rebuildCollectionTree();
      if (row.cover?.url && !row.cover_url) {
        this.resolveCovers([row]).then(([resolved]) => {
          if (!this.currentRequest(epoch) || !resolved.cover_url) return;
          const index = this.data.collections.findIndex(item => item.collection_id === row.collection_id
            && item.revision === row.revision && item.cover?.url === row.cover.url && !item.cover_url);
          if (index >= 0) this.setData({ ['collections[' + index + '].cover_url']: resolved.cover_url });
        });
      }
      if (!changedDuringSave) this.hydrateItems('selectedItems', selectedItems, current);
      return { saved, removed };
    } catch (error) {
      if (!current()) return null;
      const unavailable = unavailableSourceKeys(error, input.items);
      if (retry && unavailable.size && JSON.stringify(this.draftInput()) === JSON.stringify(input)) {
        removed += this.pruneSelectedSources(unavailable);
        this.setData({ busy: false });
        return this.persistDraft(removed, false);
      }
      this.mutationError(error, unavailable, '保存失败');
      return null;
    }
  },
  openDocument(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (this.data.selectedItems.some(item => item.type === 'document' && item.available && item.content_id === id)) {
      wx.navigateTo({ url: '/pages/documentpreview/documentpreview?id=' + encodeURIComponent(id) });
    }
  },
  previewCurrent() { return this.previewDraft(); },
  async previewDraft(removed = 0, retry = true) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    removed += this.pruneSelectedSources();
    const hasPublicWorks = () => this.data.selectedItems.some(item => Number(item.content_version) > 0);
    const needsPublicWork = '请在本级合集添加至少一个可公开作品后再发布';
    if (!removed && !hasPublicWorks()) { this.setData({ error: needsPublicWork }); return; }
    let collection = this.data.current;
    if (!collection || this.data.dirty) {
      const result = await this.persistDraft(removed);
      if (!result) return;
      collection = result.saved;
      removed = result.removed;
    }
    if (this.data.busy || this.data.dirty) return;
    if (!hasPublicWorks()) { this.setData({ error: needsPublicWork }); return; }
    const current = this.editorRequest(), input = this.draftInput(), signature = JSON.stringify(input);
    this.setData({ busy: true, error: '' });
    try {
      const preview = await api.previewCollection(collection.collection_id, collection.revision);
      if (!current()) return;
      const collections = await this.resolveCovers([preview.collection]);
      const items = this.deferredItems(preview.collection.items);
      if (!current()) return;
      if (this.data.dirty || signature !== JSON.stringify(this.draftInput())) {
        this.setData({ preview: null, busy: false, notice: '内容已修改，请重新保存并预览' });
        return;
      }
      this._previewSignature = signature;
      const notice = removed ? cleanupNotice(removed) : '';
      this.setData({ preview: { ...preview, collection: { ...collections[0], items }, cleanup_notice: notice }, busy: false, notice });
      const shownPreview = this.data.preview;
      this.hydrateItems('preview.collection.items', items, () => current() && this.data.preview === shownPreview);
    } catch (error) {
      if (!current()) return;
      const unavailable = unavailableSourceKeys(error, input.items);
      if (retry && unavailable.size && signature === JSON.stringify(this.draftInput())) {
        removed += this.pruneSelectedSources(unavailable);
        this.setData({ busy: false });
        return this.previewDraft(removed, false);
      }
      this.mutationError(error, unavailable, '预览失败');
    }
  },
  closePreview() { if (!this.data.busy) this.setData({ preview: null }); },
  async publishCurrent() {
    if (this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    if (this.data.busy) return;
    const collection = this.data.current, preview = this.data.preview;
    if (!collection || !preview) return;
    if (this.data.selectedItems.some(item => item.available === false)) return this.previewDraft();
    const input = this.draftInput(), signature = JSON.stringify(input);
    if (this.data.dirty || this._previewSignature !== signature) return;
    this.publishKey = this.publishKey || api.mutationKey('collection-publish');
    const epoch = this.epoch, active = this.editorRequest();
    this.setData({ busy: true, error: '' });
    try {
      const published = await api.publishCollection(collection.collection_id, collection.revision, preview.preview_token, this.publishKey);
      if (!active()) return;
      this.publishKey = '';
      const current = Object.assign({}, collection, published, { items: collection.items, cover_item_index: collection.cover_item_index });
      this.setData({ current, preview: null, busy: false, notice: '已发布 V' + published.version });
      await this.refreshList(epoch);
    } catch (error) {
      if (!active()) return;
      const unavailable = unavailableSourceKeys(error, input.items);
      if (unavailable.size && signature === JSON.stringify(this.draftInput())) {
        const removed = this.pruneSelectedSources(unavailable);
        this.setData({ busy: false });
        // Publish requires confirmation of the revised set of works.
        return this.previewDraft(removed);
      }
      this.mutationError(error, unavailable, '发布失败');
    }
  },
  async refreshList(epoch, settlePatch = {}, drag = null) {
    try {
      const page = await this.listAllCollections();
      if (!this.currentRequest(epoch)) return;
      const collections = this.decorateRows('collections', (page.items || []).map(collectionSummary));
      const collectionTree = this.collectionTreeFor(collections);
      this.setData({ collections, nextCursor: '', collectionTree, ...settlePatch });
      this.finishCollectionDrag(drag);
      this.hydrateListCovers('collections', epoch);
    } catch (error) {
      if (this.currentRequest(epoch) && !this.authorizationFailure(error)) throw error;
    }
  },
  openCollectionMore(event) {
    if (this.data.busy || this.drag || this.dragWrite) return;
    const id = String(event.currentTarget.dataset.id || '');
    const collection = this.data.collections.find(item => item.collection_id === id);
    if (!collection || collection.status === 'deleted') return;
    const epoch = this.epoch;
    const actions = collection.status === 'revoked' ? ['解散合集'] : ['重命名', '移动到', '解散合集'];
    if (this.data.managing && !childCreationBlocked(collection)) actions.push('新建子合集');
    if (collection.status === 'published') actions.push('撤回发布');
    wx.showActionSheet({
      itemList: actions,
      success: result => {
        if (!this.currentRequest(epoch) || this.data.busy) return;
        const current = this.data.collections.find(item => item.collection_id === id);
        if (!current || current.revision !== collection.revision || current.status !== collection.status) return;
        const action = actions[result.tapIndex];
        if (action === '重命名') this.renameCollection(current);
        else if (action === '移动到') this.moveCollection(current);
        else if (action === '解散合集') this.confirmDissolve(current);
        else if (action === '撤回发布') this.revokePublished(event);
        else if (action === '新建子合集') this.openQuickCreate({ currentTarget: { dataset: { parent: id } } });
      },
    });
  },
  startCollectionDrag(event) {
    const id = event.currentTarget.dataset.id;
    const point = event.touches?.[0] || event.changedTouches?.[0];
    const source = this.data.collections.find(row => row.collection_id === id);
    if (!point || !source || this.data.busy || this.data.pendingItem || this.drag || this.dragWrite
        || this.data.denied || this.data.loginRequired || this.authorizationRecheck || !this.currentRequest(this.epoch)) return;
    const height = wx.getWindowInfo ? wx.getWindowInfo().windowHeight : wx.getSystemInfoSync().windowHeight;
    this.drag = { source, epoch: this.epoch, point, height, rects: [], scroll: 0 };
    const drag = this.drag;
    this.setData({ dragID: id, dragTitle: source.title, dragY: point.clientY, dragCanRoot: !!source.parent_id }, () => {
      if (this.drag === drag) this.measureDragRows(drag);
    });
  },
  measureDragRows(drag) {
    const query = wx.createSelectorQuery().in(this);
    query.selectAll('.tree-row').boundingClientRect();
    query.select('.drag-root').boundingClientRect();
    query.select('.drag-tray').boundingClientRect();
    query.selectViewport().scrollOffset();
    query.exec(results => {
      if (this.drag !== drag) return;
      drag.rects = results[0] || [];
      drag.root = results[1];
      drag.tray = results[2];
      drag.scroll = results[3]?.scrollTop || 0;
      this.updateDragTarget(drag);
    });
  },
  updateDragTarget(drag) {
    const { point, root } = drag;
    const onRoot = root && point.clientY >= root.top && point.clientY <= root.bottom && point.clientX >= root.left && point.clientX <= root.right;
    const onTray = drag.tray && point.clientY >= drag.tray.top;
    const target = onRoot ? { id: '', mode: 'root' } : onTray ? null : dropAt(this.data.collections, drag.source, drag.rects, point);
    this.setData({ dragTarget: target?.id || '', dragMode: target?.mode || '', dragY: point.clientY });
    return target;
  },
  moveCollectionDrag(event) {
    const drag = this.drag;
    if (!drag || !event.touches?.length) return;
    drag.moved = true;
    drag.point = event.touches[0];
    this.updateDragTarget(drag);
    this.scrollCollectionDrag(drag);
  },
  scrollCollectionDrag(drag) {
    if (this.drag !== drag || drag.timer) return;
    const y = drag.point.clientY;
    const step = y < 132 ? -36 : y > drag.height - 120 && y < drag.height - 45 ? 36 : 0;
    if (!step || (step < 0 && !drag.scroll)) return;
    wx.pageScrollTo({ scrollTop: Math.max(0, drag.scroll + step), duration: 0 });
    drag.timer = setTimeout(() => {
      if (this.drag !== drag) return;
      drag.timer = null;
      this.measureDragRows(drag);
      this.scrollCollectionDrag(drag);
    }, 80);
  },
  cancelCollectionDrag() {
    if (this.dragWrite) return;
    const patch = this.finishCollectionDrag(this.drag);
    if (Object.keys(patch).length) this.setData(patch);
  },
  beginCollectionDragWrite(drag) {
    if (!drag || this.drag !== drag || this.dragWrite) return;
    clearTimeout(drag.timer);
    drag.timer = null;
    this.drag = null;
    this.dragWrite = drag;
  },
  releaseCollectionDrag(drag) {
    if (!drag || drag !== this.dragWrite) return {};
    return { dragID: '', dragTarget: '', dragMode: '', dragTitle: '', dragCanRoot: false, dragWrite: false };
  },
  finishCollectionDrag(drag) {
    const active = drag === this.drag ? this.drag : drag === this.dragWrite ? this.dragWrite : null;
    if (!active) return {};
    this.lastDrop = { id: active.source.collection_id, time: Date.now() };
    clearTimeout(active.timer);
    active.timer = null;
    if (this.drag === active) this.drag = null;
    if (this.dragWrite === active) this.dragWrite = null;
    return { dragID: '', dragTarget: '', dragMode: '', dragTitle: '', dragCanRoot: false, dragWrite: false };
  },
  finishAnyCollectionDrag() {
    return this.finishCollectionDrag(this.drag || this.dragWrite);
  },
  endCollectionDrag(event) {
    const drag = this.drag;
    if (!drag) return;
    drag.point = event.changedTouches?.[0] || drag.point;
    const target = this.updateDragTarget(drag);
    if (!drag.moved || !target || this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck || !this.currentRequest(drag.epoch)) {
      this.cancelCollectionDrag();
      return;
    }
    const source = this.data.collections.find(row => row.collection_id === drag.source.collection_id);
    if (!source || source.revision !== drag.source.revision || source.parent_id !== drag.source.parent_id) {
      this.cancelCollectionDrag();
      return;
    }
    this.beginCollectionDragWrite(drag);
    if (target.mode === 'inside' || target.mode === 'root') {
      return this.changeCollection(source, { parent_id: target.id }, target.id ? '已移动为子合集' : '已移动到根级', drag);
    }
    return this.reorderCollection(source, target.mode === 'before' ? -1 : 1, target.id, drag);
  },
  collectionDraft(collection, changes, items) {
    return {
      title: changes.title ?? collection.title,
      description: collection.description || '', owner_id: collection.owner_id,
      parent_id: changes.parent_id ?? String(collection.parent_id || ''),
      ...(changes.sort_order === undefined ? {} : { sort_order: changes.sort_order }),
      items: items.map(item => ({ content_id: item.content_id, content_version: Number(item.content_version) })),
      cover_item_index: retainedCoverIndex((collection.items || [])[collection.cover_item_index], items),
      collaborators: collection.collaborators || [], expected_revision: Number(collection.revision),
    };
  },
  async changeCollection(summary, changes, successText, drag = null) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '', notice: '', ...(drag ? { dragWrite: true } : {}) });
    try {
      const collection = await api.getCollection(summary.collection_id);
      if (!this.currentRequest(epoch)) return;
      if (changes.parent_id !== undefined && String(collection.parent_id || '') !== String(summary.parent_id || '')) {
        const settled = this.releaseCollectionDrag(drag);
        await this.refreshList(epoch, {
          busy: false,
          error: '合集位置已变更，请重新选择移动位置',
          notice: '',
          ...settled,
        }, drag);
        return;
      }
      const original = collection.items || [];
      let items = original.filter(item => item.available !== false);
      const input = this.collectionDraft(collection, changes, items);
      try {
        await api.saveCollection(input, collection.collection_id);
      } catch (error) {
        if (!this.currentRequest(epoch)) return;
        const unavailable = unavailableSourceKeys(error, input.items);
        if (!unavailable.size) throw error;
        items = items.filter(item => !unavailable.has(sourceKey(item)));
        await api.saveCollection(this.collectionDraft(collection, changes, items), collection.collection_id);
      }
      if (!this.currentRequest(epoch)) return;
      const parentID = changes.parent_id;
      if (parentID && !this.data.expandedCollectionIDs.includes(parentID)) {
        this.setData({ expandedCollectionIDs: this.data.expandedCollectionIDs.concat(parentID) });
      }
      const removed = original.length - items.length;
      const notice = (successText || '合集已更新') + (removed ? '，' + cleanupNotice(removed) : '');
      if (drag && this.currentRequest(epoch)) {
        const releasePatch = this.releaseCollectionDrag(drag);
        await this.refreshList(epoch, { busy: false, notice, ...releasePatch }, drag);
      } else {
        await this.refreshList(epoch);
        if (this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === summary.collection_id) {
          const updated = this.data.collections.find(row => row.collection_id === summary.collection_id);
          if (updated) this.setData({ managementCollection: { ...this.data.managementCollection, ...updated } });
        }
        if (this.currentRequest(epoch)) this.setData({ notice });
      }
    } catch (error) {
      if (!this.currentRequest(epoch) || this.authorizationFailure(error)) return;
      const settled = this.releaseCollectionDrag(drag);
      this.setData({ busy: false, error: error.message || '合集更新失败，请重试', ...settled });
      this.finishCollectionDrag(drag);
    } finally {
      const settled = this.finishCollectionDrag(drag);
      if (this.currentRequest(epoch) && (Object.keys(settled).length || this.data.busy)) this.setData({ busy: false, ...settled });
      else if (Object.keys(settled).length) this.setData(settled);
    }
  },
  renameCollection(collection) {
    wx.showModal({ title: '重命名合集', editable: true, placeholderText: collection.title, content: collection.title, confirmText: '保存', success: result => {
      const title = String(result.content || '').trim();
      if (result.confirm && title && title !== collection.title) this.changeCollection(collection, { title }, '合集已重命名');
    } });
  },
  moveCollection(collection) {
    if (this.data.busy) return;
    const current = this.data.collections.find(item => item.collection_id === collection.collection_id);
    if (!current || Number(current.revision) !== Number(collection.revision)) {
      wx.showToast({ title: '合集已更新，请重试', icon: 'none' });
      return;
    }
    const children = this.data.collections.filter(item => String(item.parent_id || '') === current.collection_id && item.status !== 'deleted');
    if (!current.parent_id && children.length) {
      wx.showModal({
        title: '暂不能移动',
        content: '该主合集包含 ' + children.length + ' 个子合集。请先将子合集移出或解散，再把它移到其他主合集。',
        showCancel: false, confirmText: '知道了',
      });
      return;
    }
    const currentParentID = String(current.parent_id || '');
    const roots = this.data.collections
      .filter(item => !item.parent_id && item.collection_id !== current.collection_id && item.owner_id === current.owner_id && item.status !== 'deleted' && item.status !== 'revoked')
      .sort(newestCreated);
    const targets = [
      ...(currentParentID ? [{ key: 'root-level', id: '', title: '根级', description: '不作为任何合集的子合集' }] : []),
      ...roots.filter(item => item.collection_id !== currentParentID).map(item => ({
        key: item.collection_id, id: item.collection_id, title: item.title, description: '作为该主合集的子合集',
      })),
    ];
    if (!targets.length) { wx.showToast({ title: '暂无其他可移动位置', icon: 'none' }); return; }
    this.setData({
      movePickerOpen: true, movePickerSourceID: current.collection_id,
      movePickerSourceRevision: Number(current.revision), movePickerSourceParentID: currentParentID,
      movePickerSourceTitle: current.title, movePickerTargets: targets, movePickerSelectedID: null,
    });
  },
  closeMoveCollectionPicker() {
    this.setData(initialMovePicker());
  },
  selectMoveCollectionTarget(event) {
    if (this.data.busy) return;
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.data.movePickerTargets.some(item => item.id === id)) return;
    this.setData({ movePickerSelectedID: id });
  },
  confirmMoveCollection() {
    if (this.data.busy || this.data.movePickerSelectedID === null) return;
    const source = this.data.collections.find(item => item.collection_id === this.data.movePickerSourceID);
    const unchanged = source
      && Number(source.revision) === Number(this.data.movePickerSourceRevision)
      && String(source.parent_id || '') === this.data.movePickerSourceParentID;
    if (!unchanged) {
      this.closeMoveCollectionPicker();
      wx.showToast({ title: '合集已更新，请重新选择', icon: 'none' });
      return;
    }
    const targetID = String(this.data.movePickerSelectedID || '');
    const children = this.data.collections.filter(item => String(item.parent_id || '') === source.collection_id && item.status !== 'deleted');
    const target = targetID && this.data.collections.find(item => item.collection_id === targetID);
    const targetAllowed = targetID
      ? target && !target.parent_id && target.owner_id === source.owner_id && target.status !== 'deleted' && target.status !== 'revoked'
      : !!source.parent_id;
    if (children.length || !targetAllowed) {
      this.closeMoveCollectionPicker();
      wx.showToast({ title: '目标位置已变更，请重新选择', icon: 'none' });
      return;
    }
    this.closeMoveCollectionPicker();
    this.changeCollection(source, { parent_id: targetID }, targetID ? '已移动为子合集' : '已移动到根级');
  },
  async reorderCollection(collection, direction, targetID, drag = null) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '', notice: '', ...(drag ? { dragWrite: true } : {}) });
    try {
      await api.reorderCollection(collection.collection_id, collection.revision, direction, targetID);
      if (!this.currentRequest(epoch)) return;
      if (drag) {
        await this.refreshList(epoch, {
          busy: false,
          notice: '合集顺序已调整',
          ...this.releaseCollectionDrag(drag),
        }, drag);
      } else {
        await this.refreshList(epoch);
        if (this.currentRequest(epoch)) this.setData({ notice: '合集顺序已调整' });
      }
    } catch (error) {
      if (!this.currentRequest(epoch) || this.authorizationFailure(error)) return;
      if (error.statusCode === 409) {
        const settled = this.releaseCollectionDrag(drag);
        try {
          await this.refreshList(epoch, {
            busy: false,
            error: error.message || '合集排序失败，请重试',
            notice: '',
            ...settled,
          }, drag);
        }
        catch (refreshError) {
          const settled = this.releaseCollectionDrag(drag);
          if (this.currentRequest(epoch)) this.setData({ busy: false, error: refreshError.message || '刷新合集失败，请重试', notice: '', ...settled });
          this.finishCollectionDrag(drag);
          return;
        }
        return;
      }
      const settled = this.releaseCollectionDrag(drag);
      if (this.currentRequest(epoch)) this.setData({ busy: false, error: error.message || '合集排序失败，请重试', ...settled });
      this.finishCollectionDrag(drag);
    } finally {
      const settled = this.finishCollectionDrag(drag);
      if (this.currentRequest(epoch) && (Object.keys(settled).length || this.data.busy)) this.setData({ busy: false, ...settled });
      else if (Object.keys(settled).length) this.setData(settled);
    }
  },
  confirmDissolve(collection) {
    const childCount = this.data.collections.filter(item => item.parent_id === collection.collection_id).length;
    const content = childCount ? '解散后，' + childCount + ' 个子合集将移到根级；合集中的笔记不会被删除。' : '解散后已发出的合集将不可访问；合集中的笔记不会被删除。';
    wx.showModal({ title: '解散合集', content, confirmText: '解散', confirmColor: '#c4543a', success: result => { if (result.confirm) this.performDissolve(collection); } });
  },
  async performDissolve(collection) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '' });
    try {
      await api.dissolveCollection(collection.collection_id, collection.revision);
      if (!this.currentRequest(epoch)) return;
      await this.refreshList(epoch);
      if (this.data.managementCollection?.collection_id === collection.collection_id) this.setData({ managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '' });
      this.setData({ notice: '合集已解散，笔记仍保留' });
    } catch (error) {
      if (this.currentRequest(epoch) && !this.authorizationFailure(error)) { this.setData({ error: error.message || '解散失败，请重试' }); await this.refreshList(epoch).catch(() => {}); }
    } finally {
      if (this.currentRequest(epoch)) this.setData({ busy: false });
    }
  },
  deleteDraft(event) {
    const collection = this.data.collections.find(item => item.collection_id === String(event.currentTarget.dataset.id || ''));
    if (!collection || collection.version > 0 || this.data.busy) return;
    wx.showModal({ title: '删除草稿', content: '原作品不会被删除。', success: result => { if (result.confirm) this.performDelete(collection); } });
  },
  async performDelete(collection) {
    if (this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    if (Number(collection.child_count || 0) > 0 || this.data.collections.some(item => item.parent_id === collection.collection_id)) {
      this.setData({ error: '该主合集还有子合集，请先处理子合集' });
      return;
    }
    const epoch = this.epoch; this.setData({ busy: true, error: '' });
    try { await api.deleteCollection(collection.collection_id, collection.revision); if (this.currentRequest(epoch)) { const closesManagement = this.data.managementCollection?.collection_id === collection.collection_id; this.setData({ collections: this.data.collections.filter(item => item.collection_id !== collection.collection_id), busy: false, ...(closesManagement ? { managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '' } : {}) }); this.rebuildCollectionTree(); } }
    catch (error) { if (this.currentRequest(epoch) && !this.authorizationFailure(error)) { this.setData({ busy: false, error: error.message || '删除失败' }); if (error.statusCode === 409) this.refreshList(epoch); } }
  },
  revokePublished(event) {
    const collection = this.data.collections.find(item => item.collection_id === String(event.currentTarget.dataset.id || ''));
    if (!collection || collection.status !== 'published' || this.data.busy) return;
    wx.showModal({ title: '撤回合集', content: '撤回后已发出的合集将不可访问。', success: result => { if (result.confirm) this.performRevoke(collection); } });
  },
  async performRevoke(collection) {
    if (this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    const epoch = this.epoch, key = api.mutationKey('collection-revoke'); this.setData({ busy: true, error: '' });
    try { await api.revokeCollection(collection.collection_id, collection.revision, '创建者撤回', key); if (this.currentRequest(epoch)) { await this.refreshList(epoch); if (this.data.managementCollection?.collection_id === collection.collection_id) this.setData({ managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '' }); } }
    catch (error) { if (this.currentRequest(epoch) && !this.authorizationFailure(error)) this.setData({ error: error.message || '撤回失败' }); }
    finally { if (this.currentRequest(epoch)) this.setData({ busy: false }); }
  },
  openPublished() {
    const current = this.data.current;
    if (!current || this.data.dirty || current.status !== 'published' || Number(current.version) < 1) return;
    this.openReader({ currentTarget: { dataset: { id: current.collection_id, version: current.version } } });
  },
  openReader(event) {
    const id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    if (!id || !Number.isInteger(version) || version < 1) return;
    wx.navigateTo({ url: '/pages/collectionreader/collectionreader?collection_id=' + encodeURIComponent(id) + '&collection_version=' + version });
  },
  openQuickCreate(event) {
    if (this.data.busy || this.drag || this.dragWrite) return;
    const parentID = String(event.currentTarget?.dataset?.parent || '');
    const parent = parentID && this.data.collections.find(item => item.collection_id === parentID);
    if (parentID && childCreationBlocked(parent)) { this.setData({ error: '该主合集已不可用，不能新建子合集' }); return; }
    const ownerIndex = parent ? this.data.ownerChoices.findIndex(item => item.owner_id === parent.owner_id) : Math.max(0, this.data.ownerIndex);
    this.setData({ quickCreateOpen: true, quickTitle: '', quickParentID: parentID, quickParentTitle: parent?.title || '', ownerIndex: Math.max(0, ownerIndex), error: '' });
  },
  noop() {},
  closeQuickCreate() { if (!this.data.quickBusy) this.setData({ quickCreateOpen: false, quickTitle: '', quickParentID: '', quickParentTitle: '' }); },
  setQuickTitle(event) { this.setData({ quickTitle: String(event.detail.value || '') }); },
  setQuickOwner(event) {
    if (this.data.quickParentID || this.data.quickBusy) return;
    const ownerIndex = Number(event.detail.value) || 0;
    if (this.data.ownerChoices[ownerIndex]) this.setData({ ownerIndex });
  },
  async submitQuickCreate() {
    if (this.data.quickBusy) return;
    const title = String(this.data.quickTitle || '').trim();
    const choice = this.data.ownerChoices[this.data.ownerIndex];
    const parent = this.data.quickParentID && this.data.collections.find(item => item.collection_id === this.data.quickParentID);
    if (this.data.quickParentID && childCreationBlocked(parent)) { this.setData({ quickBusy: false, error: '该主合集已不可用，不能新建子合集' }); return; }
    const owner = parent ? parent.owner_id : choice?.owner_id;
    if (!title) { this.setData({ error: '请填写合集名称' }); return; }
    if (!owner) { this.setData({ error: '请选择内容归属' }); return; }
    const epoch = this.epoch, parentID = String(this.data.quickParentID || '');
    const identity = JSON.stringify([this.account, parentID, owner, title]);
    if (!this.quickCreateAttempt || this.quickCreateAttempt.identity !== identity) {
      this.quickCreateAttempt = { identity, key: api.mutationKey('collection-quick-create') };
    }
    this.setData({ quickBusy: true, error: '' });
    try {
      await api.saveCollection({ title, owner_id: owner, parent_id: parentID, items: [], idempotency_key: this.quickCreateAttempt.key }, '');
      if (!this.currentRequest(epoch)) return;
      this.quickCreateAttempt = null;
      if (parentID && !this.data.expandedCollectionIDs.includes(parentID)) this.setData({ expandedCollectionIDs: this.data.expandedCollectionIDs.concat(parentID) });
      this.setData({ quickCreateOpen: false, quickTitle: '', quickParentID: '', quickParentTitle: '', quickBusy: false, notice: parentID ? '子合集已创建' : '合集已创建' });
      await this.refreshList(epoch);
      if (parentID && this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === parentID) {
        await this.openManagement({ currentTarget: { dataset: { id: parentID } } });
      }
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ quickBusy: false, error: error.message || '创建失败' }); }
  },
  async openManagement(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!id || this.data.busy) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '' });
    try {
      const collection = await api.getCollection(id);
      if (!this.currentRequest(epoch)) return;
      // Older APIs return only the exact version references. Deduplicate the overview without modifying them.
      const seen = new Set();
      const aggregateItems = collection.aggregate_items || (collection.items || []).filter(item => {
        if (seen.has(item.content_id)) return false;
        seen.add(item.content_id);
        return true;
      });
      const items = this.deferredItems(aggregateItems, true);
      const managementCollection = { ...collection, aggregate_items: aggregateItems, total_count: collection.total_count ?? aggregateItems.length };
      const managementChildren = this.data.collections.filter(item => item.parent_id === collection.collection_id).sort(newestCreated);
      const managementScopes = [{ id: 'all', label: '全部笔记' }, { id: 'direct', label: '本级笔记' }, ...managementChildren.map(row => ({ id: row.collection_id, label: row.title }))];
      this.setData({ managing: true, editing: false, managementCollection, managementChildren, managementScopes, managementScopeIndex: 0, managementFilter: 'all', managementSearch: '', managementSourceItems: items, managementItems: items, busy: false });
      this.hydrateItems('managementItems', items, () => this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === id);
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ busy: false, error: error.message || '合集不可访问' }); }
  },
  openCollection(event) {
    if (this.drag || this.dragWrite || this.data.busy || (this.lastDrop?.id === event.currentTarget.dataset.id && Date.now() - this.lastDrop.time < 400)) return;
    return this.data.pendingItem ? this.openEditor(event) : this.openManagement(event);
  },
  managementChildren() {
    return this.data.managementChildren;
  },
  filterManagementItems(items, search = this.data.managementSearch) {
    const query = String(search || '').trim().toLowerCase();
    return query ? items.filter(item => String(item.title || '').toLowerCase().includes(query)) : items;
  },
  setManagementItems(items) {
    this.setData({ managementSourceItems: items, managementItems: this.filterManagementItems(items) });
  },
  setManagementSearch(event) {
    const managementSearch = String(event.detail.value || '');
    this.setData({ managementSearch, managementItems: this.filterManagementItems(this.data.managementSourceItems, managementSearch) }, () => this.refreshManagementCovers());
  },
  clearManagementSearch() { this.setData({ managementSearch: '', managementItems: this.data.managementSourceItems }, () => this.refreshManagementCovers()); },
  openManagementItem(event) {
    const key = String(event.currentTarget.dataset.key || '');
    const item = this.data.managementSourceItems.find(candidate => candidate.source_key === key);
    if (!item) return;
    if (item.available === false) { wx.showToast({ title: '该笔记已不可用', icon: 'none' }); return; }
    const id = encodeURIComponent(item.content_id);
    if (item.type === 'document') { wx.navigateTo({ url: '/pages/documentpreview/documentpreview?id=' + id }); return; }
    const version = Number(item.content_version);
    if (!Number.isInteger(version) || version < 1) { wx.navigateTo({ url: '/pages/contentedit/contentedit?id=' + id }); return; }
    const mode = item.copied === true ? '' : 'workbench_preview=1&';
    wx.navigateTo({ url: '/pages/contentreader/contentreader?' + mode + 'content_id=' + id + '&content_version=' + version });
  },
  pickManagementScope(event) {
    const scope = this.data.managementScopes[Number(event.detail.value)];
    if (scope) return this.selectManagementFilter({ currentTarget: { dataset: { id: scope.id } } });
  },
  async selectManagementFilter(event) {
    const id = String(event.currentTarget.dataset.id || 'all');
    const current = this.data.managementCollection;
    if (!current || this.data.busy) return;
    if (id === 'all' || id === 'direct') {
      const items = this.deferredItems(id === 'all' ? (current.aggregate_items || current.items) : current.items, true);
      this.setData({ managementFilter: id, managementScopeIndex: Math.max(0, this.data.managementScopes.findIndex(scope => scope.id === id)) });
      this.setManagementItems(items);
      this.hydrateItems('managementItems', items, () => this.data.managing && this.data.managementCollection?.collection_id === current.collection_id);
      return;
    }
    const child = this.managementChildren().find(item => item.collection_id === id);
    if (!child) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '' });
    try {
      const collection = await api.getCollection(id);
      if (!this.currentRequest(epoch) || this.data.managementCollection?.collection_id !== current.collection_id) return;
      const items = this.deferredItems(collection.items, true);
      this.setData({ managementFilter: id, managementScopeIndex: Math.max(0, this.data.managementScopes.findIndex(scope => scope.id === id)), busy: false });
      this.setManagementItems(items);
      this.hydrateItems('managementItems', items, () => this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === current.collection_id);
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ busy: false, error: error.message || '子合集不可访问' }); }
  },
  editManagedCollection() {
    const current = this.data.managementCollection;
    if (!current) return;
    this.setData({ managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '' });
    return this.openEditorByID(current.collection_id, this.epoch);
  },
  async previewManagedCollection() {
    await this.editManagedCollection();
    if (this.data.editing && !this.data.busy) return this.previewCurrent();
  },
  openTagManager() {
    if (this.drag || this.dragWrite) return;
    this.setData({ tagManagerOpen: true });
  },
  closeTagManager() { this.setData({ tagManagerOpen: false }); },
  completeTagManager() { this.setData({ tagManagerOpen: false, notice: '标签已更新' }); },
  goContentWorkbench() {
    if (this.drag || this.dragWrite) return;
    wx.redirectTo({ url: '/pages/contentworkbench/contentworkbench', fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) });
  },
  goAssetLibrary() {
    if (this.drag || this.dragWrite) return;
    wx.redirectTo({ url: '/pages/nativereferences/nativereferences', fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) });
  },
  retry() { this.onShow(); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
});
export {};
