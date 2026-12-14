// @ts-nocheck
'use strict';
const { dropAt, collectionHierarchy } = require('../../utils/collection-touch-drag');
const api = require('../../utils/project-collections-api');
const { CollectionWorkPreviews } = require('../../utils/collection-work-preview');
const { getContent, getManagedContentVersion, downloadDocumentPreviewPage } = require('../../utils/phase3-api');
const { resolveProtectedMediaURL, nativeListThumbnail, downloadNativeThumbnail } = require('../../utils/protected-media');

const canPublishItem = item => item.available !== false && item.type !== 'document' && Number(item.content_version) > 0;
// readable_count is authoritative even when it is 0: only a missing field falls back to the archived
// summary, so a folder whose notes were all deleted never reappears as readable.
function serverCount(value) {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? Math.trunc(value) : null;
}
function archivedCount(row) {
  const total = Math.max(0, Number(row && row.total_count) || 0);
  if (total) return total;
  const refs = (row && (row.aggregate_items || row.items)) || [];
  return new Set(refs.map(ref => String(ref && ref.content_id || ''))).size;
}
function countLabel(readable, archived) {
  return readable === archived ? readable + '篇' : readable + '篇可读 · ' + archived + '项归档';
}
function readableCount(row, fallback) {
  const readable = serverCount(row && row.readable_count);
  return readable === null ? fallback : readable;
}
function collectionCounts(row) {
  const archived = archivedCount(row);
  const readable = readableCount(row, archived);
  return { archived_count: archived, readable_count: readable, count_label: countLabel(readable, archived) };
}
function managementTarget(folder, hierarchy) {
  const count = folder.status === 'revoked' ? 0 : (folder.items || []).filter(canPublishItem).length;
  const version = Number(folder.version);
  const publishedVersion = folder.status === 'published' && Number.isInteger(version) &&
    version > Math.max(0, Number(folder.revoked_through_version) || 0) ? version : 0;
  const path = (hierarchy.paths.get(folder.collection_id) || [folder]).map(row => row.title).join(' / ');
  const chapterOptions = [];
  for (const trail of hierarchy.paths.values()) {
    const at = trail.findIndex(row => row.collection_id === folder.collection_id);
    if (at < 0 || at === trail.length - 1) continue;
    const chapter = trail[trail.length - 1];
    const directCount = Number(chapter.direct_count) || (chapter.items || []).length;
    if (chapter.owner_id !== folder.owner_id || chapter.status === 'revoked' || !directCount) continue;
    chapterOptions.push({ id: chapter.collection_id, title: trail.slice(at + 1).map(row => row.title).join(' / '), directCount });
  }
  const counts = collectionCounts(folder);
  return {
    id: folder.collection_id, title: folder.title, path, count, directCount: (folder.items || []).length,
    status: folder.status || 'draft', publishedVersion, lastVersion: Number.isSafeInteger(version) && version > 0 ? version : 0,
    ...counts, countLabel: counts.count_label, readableCount: counts.readable_count,
    chapterOptions,
  };
}

const CANDIDATE_TYPES = ['全部类型', '图集笔记', '视频笔记', '文章', '项目笔记'];
const initialCandidates = () => ({
  candidates: [], candidateCursor: '', candidateSearchInput: '', candidateSearch: '',
  candidateLoading: false, candidateError: '', candidateTypeIndex: 0, candidateUnaddedOnly: false,
  candidateHasMatches: false, addedCount: 0,
});
const initialMovePicker = () => ({
  movePickerOpen: false, movePickerSourceID: '', movePickerSourceRevision: 0,
  movePickerSourceParentID: '', movePickerSourceTitle: '', movePickerTargets: [],
  movePickerSelectedID: null,
});

const initial = () => ({
  ...initialCandidates(),
  ...initialMovePicker(),
  loading: false, loadingMore: false, busy: false, loginRequired: false, denied: false, gestureHint: false,
  error: '', notice: '', collections: [], directoryRows: [], workTargets: [], workDragTargets: [], workPicker: null, filingWork: false, workDragKey: '', workTargetID: '', workDragTitle: '', nextCursor: '', editing: false, managing: false,
  collectionSearch: '', collectionSearchOpen: false, collectionFiltersOpen: false, collectionSortLabels: ['手动顺序', '最近更新'], collectionSortIndex: 0, withdrawnOnly: false, revokedCount: 0, expandedCollectionIDs: [], teamShareBusyID: '', managementCollection: null, managementChildren: [], managementFolderRows: [], managementSourceItems: [], managementItems: [], managementFilter: 'all', managementSearch: '',
  collectionTab: 'mine', discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverLoading: false,
  discoverOrganizationID: '', discoverMembers: [], discoverMemberChoices: allDiscoverMembers(), discoverMemberID: '', discoverMemberName: '全部成员', discoverMemberSelectorName: '全部成员',
  discoverMemberCursor: '', discoverMemberPickerOpen: false, discoverFiltersOpen: false, discoverMembersLoading: false, discoverMembersError: '',
  discoverError: '', discoverCopyError: '', copyingCollectionID: '', copyOwnerIndex: 0, copyRefreshNeeded: false,
  quickCreateOpen: false, quickTitle: '', quickParentID: '', quickParentTitle: '', quickBusy: false,
  tagManagerOpen: false, dragID: '', dragTarget: '', dragMode: '', dragTitle: '', dragY: 0, dragCanRoot: false, dragWrite: false,
  managementScopes: [], managementScopeIndex: 0, managementPublishTarget: null,
  publishRangeOpen: false, selectedChapterIDs: [],
  current: null, title: '', description: '', owners: [], ownerChoices: [], ownerIndex: 0,
  editorMode: '', candidateTypes: CANDIDATE_TYPES,
  selectedItems: [], unavailableCount: 0, pendingItem: null, preview: null, dirty: false, coverItemIndex: null, parentID: '',
  maxItems: api.MAX_ITEMS || 500,
});
const sourceKey = item => String(item.content_id) + ':' + Number(item.content_version || 0);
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
function listCover(item) {
  if (item.available === false || !item.cover?.url) return '';
  return api.mediaURL(item.cover.url, item.copied || item.version > 0 || item.content_version > 0 ? 'cover' : 'private-cover');
}
function selectionCoverKey(item) {
  if (item.type === 'document') return item.available === true && item.content_id ? sourceKey(item) + ':document-preview' : '';
  if (item.available === false || !item.content_id) return '';
  return sourceKey(item) + ':' + (item.cover?.url || 'work-preview');
}
// Direct counts follow the stored references; recursive counts follow distinct notes. A zero in a
// save reply is a legacy placeholder, so the returned reference list repairs it instead of hiding content.
const collectionSummary = item => {
  const refs = Array.isArray(item.items) ? item.items : null;
  const storedDirect = Math.max(0, Number(item.direct_count) || 0);
  const direct = refs && refs.length ? Math.max(storedDirect, refs.length) : storedDirect;
  const counts = collectionCounts({ ...item, items: refs, direct_count: direct });
  const summary = Object.assign({}, item, { parent_id: String(item.parent_id || ''), item_count: direct, direct_count: direct,
    total_count: counts.archived_count, ...counts, team_shared: item.team_shared === true, child_count: Number(item.child_count || 0) });
  delete summary.items;
  delete summary.aggregate_items;
  delete summary.cover_url;
  return summary;
};
const formatLabel = item => ({ gallery: '图集笔记', video: '视频笔记', article: '文章', note: '项目笔记', document: '文件' }[item.presentation || item.type] || '内容');
const collectionOrder = item => Number(item.sort_order) || (Date.parse(item.created_at) || 0) * 1000;
const newestCreated = (a, b) => collectionOrder(b) - collectionOrder(a) || String(a.collection_id).localeCompare(String(b.collection_id));
const newestUpdated = (a, b) => (Date.parse(b.updated_at) || 0) - (Date.parse(a.updated_at) || 0) || newestCreated(a, b);
const collectionStatusLabel = status => ({ draft: '草稿', published: '已发布', revoked: '已撤回' }[status || 'draft'] || '');
function collectionUpdatedLabel(value) {
  const date = new Date(value || '');
  if (!Number.isFinite(date.getTime())) return '';
  const pad = number => String(number).padStart(2, '0');
  return [date.getFullYear(), pad(date.getMonth() + 1), pad(date.getDate())].join('-') +
    ' ' + pad(date.getHours()) + ':' + pad(date.getMinutes());
}
function allDiscoverMembers() { return [{ member_id: '', display_name: '全部成员', selector_name: '全部成员' }]; }
function discoveryOrganizationID(page) {
  const id = String(page?.organization_id || '');
  if (!/^[1-9]\d*$/.test(id)) throw Object.assign(new Error('合集组织范围未确认，请更新服务后重试'), { unsafeDiscovery: true });
  return id;
}
function discoverySelectedMember(page, expectedID) {
  const id = String(page?.selected_member?.member_id || ''), name = String(page?.selected_member?.display_name || '').trim();
  return id === expectedID && /^[1-9]\d*$/.test(id) && name ? { member_id: id, display_name: name } : null;
}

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
      this.stopWorkPreviews();
      this._discoverRequest = null; this._discoverMemberRequest = null; this._copyRequest = null; this._copyAttempts = null; this._restoreAttempt = null; this._memberships = null; this._detailTrail = []; this._filing = null;
      this.setData({ ...initial(), ...this.finishAnyCollectionDrag() });
    }
    this.epoch = (this.epoch || 0) + 1;
    if (!token) { this.setData({ loginRequired: true, loading: false }); return; }
    if (this.data.editorMode === 'preview' && !this.data.preview) this.leaveEditor();
    if (this.data.collectionTab === 'others') return this.refreshDiscover();
    return this.loadHome(this.epoch);
  },
  onHide() {
    this.stopWorkPreviews();
    this._filing = null;
    this.cancelWorkDrag();
    const dragPatch = this.finishAnyCollectionDrag();
    this.cancelCollectionSwipe();
    this.visible = false; this.epoch = (this.epoch || 0) + 1;
    this._managementGeneration = (this._managementGeneration || 0) + 1;
    this._discoverRequest = null; this._discoverMemberRequest = null; this._copyRequest = null;
    this.setData({ workPicker: null, filingWork: false, loadingMore: false, busy: false, candidateLoading: false, quickBusy: false, discoverLoading: false, discoverMembersLoading: false, discoverMemberPickerOpen: false, copyingCollectionID: '', publishRangeOpen: false, selectedChapterIDs: [], ...initialMovePicker(), ...dragPatch });
  },
  onUnload() { this.stopWorkPreviews(); this.cancelWorkDrag(); const dragPatch = this.finishAnyCollectionDrag(); this.cancelCollectionSwipe(); this.visible = false; this.epoch = (this.epoch || 0) + 1; this._managementGeneration = (this._managementGeneration || 0) + 1; this.setData({ workPicker: null, filingWork: false, quickBusy: false, ...initialMovePicker(), ...dragPatch }); },
  currentRequest(epoch) { return this.visible && epoch === this.epoch && this.account === String(wx.getStorageSync('token') || ''); },
  authorizationFailure(error) {
    if (error.statusCode !== 401 && error.statusCode !== 403) return false;
    this.epoch = (this.epoch || 0) + 1; this._candidateRequest = (this._candidateRequest || 0) + 1;
    this.loaded = false; this.authorizationRecheck = true; this.publishKey = ''; this._previewSignature = '';
    this._managementGeneration = (this._managementGeneration || 0) + 1;
    this._discoverRequest = null; this._discoverMemberRequest = null; this._copyRequest = null;
    // 同账号未保存的编辑留在内存，门禁隐藏它们；授权恢复并核对原合集后才能继续。
    this.setData({ ...(this.data.editing && this.data.dirty ? {} : initial()),
      loading: false, loadingMore: false, busy: false, denied: error.statusCode === 403,
      loginRequired: error.statusCode === 401, error: error.message || '工作台授权已失效，请联系管理员后重试。',
      preview: null, candidates: [], candidateCursor: '', collections: [], nextCursor: '' });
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
    return Object.assign({}, reference, { source_key: sourceKey(reference), cover_url: cover, format_label: formatLabel(reference), status_text: reference.status === 'revoked' ? '已撤回' : reference.status === 'published' ? '已发布 V' + reference.version : '草稿' });
  },
  async resolveCovers(items) {
    const decorated = (items || []).map(item => this.decorate(item));
    let next = 0, authorizationLost = false;
    const worker = async () => {
      while (!authorizationLost && next < decorated.length) {
        const item = decorated[next++];
        if (!item.cover_url) continue;
        try { item.cover_url = await resolveProtectedMediaURL(item.cover_url); }
        catch (error) {
          if (error.statusCode === 401 || error.statusCode === 403) { authorizationLost = true; throw error; }
          item.cover_url = '';
        }
      }
    };
    await Promise.all(Array.from({ length: Math.min(4, decorated.length) }, worker));
    return decorated;
  },
  claimNativeCoverRetry(epoch, field, key, src) {
    const retries = this._nativeCoverRetries?.epoch === epoch ? this._nativeCoverRetries
      : (this._nativeCoverRetries = { epoch, urls: new Set() });
    const retryKey = JSON.stringify([field, key, src]);
    if (retries.urls.has(retryKey)) return false;
    retries.urls.add(retryKey);
    return true;
  },
  async collectionCoverFailed(event) {
    const { field, key, src } = event.currentTarget.dataset;
    const rows = () => field === 'preview' ? this.data.preview?.collection.items : this.data[field];
    const dataPath = field === 'preview' ? 'preview.collection.items' : field;
    const indexOfCover = () => (rows() || []).findIndex(item => item.source_key === key && item.cover_url === src && item.available !== false);
    const epoch = this.epoch;
    if (!src || indexOfCover() < 0) return;
    let url = '';
    if (nativeListThumbnail(src)) {
      if (!this.claimNativeCoverRetry(epoch, field, key, src)) return;
      url = await downloadNativeThumbnail(src);
    }
    if (!this.currentRequest(epoch)) return;
    const item = (rows() || [])[indexOfCover()];
    if (!url && item?.content_id && item.type !== 'document' && this.claimNativeCoverRetry(epoch, field, key, 'work-preview')) {
      url = await this.workPreview(item, () => this.currentRequest(epoch) && indexOfCover() >= 0);
    }
    if (!this.currentRequest(epoch)) return;
    const index = indexOfCover();
    if (index >= 0) {
      const patch = { [dataPath + '[' + index + '].cover_url']: url, [dataPath + '[' + index + '].preview_failed']: !url };
      if (field === 'managementItems') {
        const source = this.data.managementSourceItems.findIndex(row => row.source_key === key);
        if (source >= 0) {
          patch['managementSourceItems[' + source + '].cover_url'] = url;
          patch['managementSourceItems[' + source + '].preview_failed'] = !url;
        }
      }
      this.setData(patch);
    }
  },
  decorateCandidates(items) {
    const previous = new Map(this.data.candidates.map(item => [selectionCoverKey(item), item.cover_url]));
    return (items || []).map(item => {
      const row = this.decorate(item);
      row.cover_url = row.cover_url && (nativeListThumbnail(row.cover_url) || previous.get(selectionCoverKey(row))) || '';
      return row;
    });
  },
  hydrateCandidateCovers(epoch) {
    const editor = this._editorGeneration || 0;
    this.hydrateItems('candidates', this.data.candidates, () => this.currentRequest(epoch) && this.data.editing && editor === (this._editorGeneration || 0));
  },
  deferredItems(items, includePrivateDocuments = false) {
    const known = new Map(this.data.selectedItems.filter(ref => ref.cover_url).map(ref => [selectionCoverKey(ref), ref.cover_url]));
    return (items || []).map(item => {
      const decorated = this.decorate(item);
      const key = decorated.type !== 'document' || includePrivateDocuments ? selectionCoverKey(decorated) : '';
      decorated.cover_url = decorated.cover_url && nativeListThumbnail(decorated.cover_url) || key && known.get(key) || '';
      return decorated;
    });
  },
  hydrateItems(path, items, current) {
    const epoch = this.epoch, editor = this._editorGeneration || 0;
    if (path === 'selectedItems') current = () => this.currentRequest(epoch) && this.data.editing && editor === (this._editorGeneration || 0);
    if (!current()) return;
    const views = this._thumbnailViews || (this._thumbnailViews = new Map());
    const previous = views.get(path);
    if (path === 'selectedItems' && previous?.epoch === epoch && previous.editor === editor && previous.sync) {
      previous.sync(items);
      return;
    }
    previous?.observer?.disconnect();
    const view = { epoch, editor };
    views.set(path, view);
    const live = () => views.get(path) === view && current();
    const preview = path === 'preview.collection.items';
    const directory = path === 'directoryRows';
    const rows = () => (preview ? this.data.preview?.collection.items : this.data[path]) || [];
    const keyOf = directory ? item => item.collection_id : preview ? item => item.source_key : sourceKey;
    const eligible = directory ? item => item.cover_source && !item.cover_url && !item.cover_failed
      : item => !item.cover_url && selectionCoverKey(item) && !(preview && item.type === 'document');
    if (!items.some(eligible)) return;
    const missing = new Map();
    const visible = new Set(), scheduled = new Set(), waiting = [];
    let active = 0;
    const load = async (key, item) => {
      const needed = () => live() && visible.has(key);
      const resolved = await (directory ? resolveProtectedMediaURL(item.cover_source) : this.resolveItemPreview(item, needed)).catch(error => {
        if (live()) this.authorizationFailure(error);
        return '';
      });
      // A private workbench URL must resolve to a downloaded file before it reaches an image component.
      const url = directory && resolved === item.cover_source ? '' : resolved;
      if (!live()) return;
      if (!url && !visible.has(key)) { scheduled.delete(key); return; }
      const index = rows().findIndex(row => keyOf(row) === key && (directory ? eligible(row) : row.available !== false && !row.cover_url));
      if (index < 0) return;
      const failure = directory ? 'cover_failed' : 'preview_failed';
      const patch = { [path + '[' + index + '].' + (url ? 'cover_url' : failure)]: url || true };
      if (path === 'managementItems') {
        const source = this.data.managementSourceItems.findIndex(row => sourceKey(row) === key);
        if (source >= 0) patch['managementSourceItems[' + source + '].' + (url ? 'cover_url' : 'preview_failed')] = url || true;
      }
      this.setData(patch);
    };
    const pump = () => {
      while (live() && active < 4 && waiting.length) {
        const key = waiting.shift();
        if (!visible.has(key)) { scheduled.delete(key); continue; }
        active++;
        load(key, missing.get(key)).catch(() => {}).finally(() => { active--; pump(); });
      }
    };
    const enqueue = key => {
      if (!missing.has(key) || scheduled.has(key)) return;
      scheduled.add(key); waiting.push(key); pump();
    };
    for (const item of items) if (eligible(item)) missing.set(keyOf(item), item);
    if (wx.createIntersectionObserver) {
      const selectors = { directoryRows: '.tree-row', managementItems: '.management-row', selectedItems: '.selected-row', candidates: '.candidate-row', 'preview.collection.items': '.preview-row' };
      view.observer = wx.createIntersectionObserver(this, { observeAll: true });
      view.observer.relativeToViewport({ bottom: 160 }).observe(selectors[path], entry => {
        const key = entry.dataset?.key;
        if (!live() || !key) return;
        if (entry.intersectionRatio > 0) { visible.add(key); enqueue(key); } else visible.delete(key);
      });
    }
    // Old clients without an observer can tap additional missing work previews.
    // Small, already-backed image renditions in those clients keep their existing eager fallback.
    view.sync = incoming => incoming.forEach((item, index) => {
      if (!eligible(item)) return;
      const key = keyOf(item);
      missing.set(key, item);
      if (!directory && (index < 4 && path !== 'candidates' || !view.observer && (item.cover?.url || index < 4))) {
        visible.add(key); enqueue(key);
      }
    });
    view.sync(items);
  },
  hydrateDirectoryCovers() {
    const epoch = this.epoch;
    this.hydrateItems('directoryRows', this.data.directoryRows, () => this.currentRequest(epoch) &&
      this.data.collectionTab === 'mine' && !this.data.editing && !this.data.managing);
  },
  onCollectionListCoverError(event) {
    const { list, id, src } = event.currentTarget.dataset;
    if (!src || list !== this.data.collectionTab || !this.currentRequest(this.epoch)) return;
    const field = list === 'mine' ? 'directoryRows' : 'discoverItems';
    const index = this.data[field].findIndex(row => row.collection_id === id && row.cover_url === src);
    if (index < 0) return;
    const key = field + '[' + index + ']';
    this.setData({ [key + '.cover_url']: '', [key + '.cover_failed']: true });
  },
  async retryWorkPreview(event) {
    const { field, key } = event.currentTarget.dataset;
    const preview = field === 'preview.collection.items';
    if (!['managementItems', 'selectedItems', 'candidates', 'preview.collection.items'].includes(field)) return;
    const epoch = this.epoch, editor = this._editorGeneration || 0;
    const rows = () => (preview ? this.data.preview?.collection.items : this.data[field]) || [];
    const index = () => rows().findIndex(row => (preview ? row.source_key : sourceKey(row)) === key && row.available !== false && !row.cover_url);
    const current = () => this.currentRequest(epoch) && editor === (this._editorGeneration || 0) &&
      (field === 'managementItems' ? this.data.managing : this.data.editing) && index() >= 0;
    if (!current()) return;
    const item = rows()[index()];
    if (preview && item.type === 'document') return;
    const url = await (item.type === 'document' ? downloadDocumentPreviewPage(item.content_id, 1, 'thumb') :
      this.workPreview(item, current)).catch(error => { if (current()) this.authorizationFailure(error); return ''; });
    if (!current()) return;
    const patch = { [field + '[' + index() + '].cover_url']: url, [field + '[' + index() + '].preview_failed']: !url };
    if (field === 'managementItems') {
      const source = this.data.managementSourceItems.findIndex(row => sourceKey(row) === key);
      if (source >= 0) {
        patch['managementSourceItems[' + source + '].cover_url'] = url;
        patch['managementSourceItems[' + source + '].preview_failed'] = !url;
      }
    }
    this.setData(patch);
  },
  stopWorkPreviews() {
    for (const view of this._thumbnailViews?.values() || []) view.observer?.disconnect();
    this._thumbnailViews?.clear();
    this._coldPreviews?.close();
    this._coldPreviews = null;
  },
  workPreview(item, current) {
    if (!this._coldPreviews) this._coldPreviews = new CollectionWorkPreviews(api.downloadItemPreview);
    return this._coldPreviews.read(item, current);
  },
  async resolveItemPreview(item, current) {
    if (item.type === 'document') return downloadDocumentPreviewPage(item.content_id, 1, 'thumb');
    const url = listCover(item);
    if (url) {
      try {
        const resolved = await resolveProtectedMediaURL(url);
        if (resolved) return resolved;
      } catch (error) {
        // 封面拿不到仍可退回作品首图或视频首帧；但被拒（401/403）说明授权或访问范围变了，
        // 交回门控处理，不再退回首图。
        if (error && (error.statusCode === 401 || error.statusCode === 403)) throw error;
      }
    }
    return this.workPreview(item, current);
  },
  refreshManagementCovers() {
    const epoch = this.epoch, id = this.data.managementCollection?.collection_id;
    if (id) this.hydrateItems('managementItems', this.data.managementItems, () => this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === id);
  },
  hydrateSelection() {
    this.hydrateItems('selectedItems', this.data.selectedItems);
  },
  async loadHome(epoch) {
    const quiet = this.loaded === true && !this.data.copyRefreshNeeded;
    const operation = this._editorOperation || 0;
    this.setData({ loading: !quiet, loginRequired: false, denied: false, error: '', notice: this.data.copyRefreshNeeded ? this.data.notice : '' });
    try {
      const context = await api.workbenchContext();
      if (!this.currentRequest(epoch)) return;
      const owners = Array.isArray(context.owners) ? context.owners : [];
      const ownerChoices = Array.isArray(context.owner_choices) ? context.owner_choices : [];
      const actor = Number((wx.getStorageSync('userInfo') || {}).id);
      const copyOwner = this.data.ownerChoices[this.data.copyOwnerIndex]?.owner_id || (actor > 0 ? 'designer-' + actor : '');
      const copyOwnerIndex = Math.max(0, ownerChoices.findIndex(item => item.owner_id === copyOwner));
      const selectedChoice = this.data.ownerChoices[this.data.ownerIndex];
      const selectedOwner = this.data.current ? this.data.current.owner_id : selectedChoice && selectedChoice.owner_id;
      // A fresh scope must never reassign a retained draft to the next picker option.
      if (this.data.editing && selectedOwner && !owners.includes(selectedOwner)) throw Object.assign(new Error('原内容空间已无管理权限，请返回列表重新选择。'), { statusCode: 403 });
      const restoringDraft = this.authorizationRecheck && this.data.editing;
      if (this.data.owners.some(owner => !owners.includes(owner))) {
        this.setData({ owners, ownerChoices, ownerIndex: Math.max(0, ownerChoices.findIndex(item => item.owner_id === selectedOwner)), collections: [], nextCursor: '', loadingMore: false });
      }
      const page = await this.listAllCollections();
      if (!this.currentRequest(epoch)) return;
      if (restoringDraft && this.data.current) {
        await api.getCollection(this.data.current.collection_id);
        if (!this.currentRequest(epoch)) return;
      }
      const collections = this.folderSummaries(page.items || []);
      if (this.data.copyRefreshNeeded) this.setData({ copyRefreshNeeded: false, notice: '' });
      let pendingItem = this.data.pendingItem;
      if (pendingItem && !owners.includes(pendingItem.owner_id)) pendingItem = null;
      if (this.requestedDocumentID) {
        const id = this.requestedDocumentID;
        const document = await getContent(id);
        if (!this.currentRequest(epoch)) return;
        this.requestedDocumentID = '';
        if (document.content_id !== id || document.type !== 'document' || !['draft', 'published'].includes(document.status) || document.read_only || !owners.includes(document.owner_id)) {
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
      if (this.data.editing) {
        const editor = this._editorGeneration || 0;
        const current = () => this.currentRequest(epoch) && editor === (this._editorGeneration || 0);
        if (!['add', 'preview'].includes(this.data.editorMode)) this.hydrateItems('selectedItems', this.data.selectedItems, current);
        const preview = this.data.preview;
        if (preview) this.hydrateItems('preview.collection.items', preview.collection.items, () => current() && this.data.preview === preview);
        if (this.data.candidates.length) this.hydrateCandidateCovers(epoch);
        else if (this.data.editorMode !== 'preview' && operation === (this._editorOperation || 0)) await this.loadCandidates(false);
      } else if (this.data.managing && this.data.managementCollection) {
        // Returning to an open detail may follow a change made on another device: re-read it so a
        // deleted note, moved child or new count never lingers behind the refreshed directory.
        await this.reloadManagement({ quiet: true });
      }
      if (this.requestedID) { const id = this.requestedID; this.requestedID = ''; await this.openEditorByID(id, epoch); }
    } catch (error) {
      if (!this.currentRequest(epoch)) return;
      if (this.authorizationFailure(error)) return;
      this.setData({
        loading: false, denied: this.authorizationRecheck === true,
        error: error.message || '合集加载失败',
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
    this._discoverRequest = null; this._discoverMemberRequest = null; this._copyRequest = null;
    this.stopWorkPreviews();
    this.setData({ collectionTab: tab, discoverFiltersOpen: false, discoverLoading: false, copyingCollectionID: '', discoverCopyError: '' },
      tab === 'mine' ? () => this.hydrateDirectoryCovers() : undefined);
    if (tab === 'others') return this.refreshDiscover();
    this.refreshGestureHint();
  },
  discoveryReset(organizationID = '', preserveSelection = false, pickerOpen = false) {
    this._discoverRequest = null; this._discoverMemberRequest = null;
    this._retryDiscoverMore = false; this._retryDiscoverMembersMore = false;
    const memberID = preserveSelection ? this.data.discoverMemberID : '';
    const memberSelectorName = preserveSelection ? this.data.discoverMemberSelectorName : '全部成员';
    this.setData({ discoverOrganizationID: organizationID, discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverLoading: false,
      discoverError: '', discoverMembers: [], discoverMemberChoices: allDiscoverMembers(), discoverMemberCursor: '', discoverMemberPickerOpen: pickerOpen,
      discoverMembersLoading: false, discoverMembersError: '', discoverMemberID: memberID, discoverMemberSelectorName: memberSelectorName,
      discoverMemberName: memberID ? '正在确认…' : '全部成员', discoverCopyError: '', copyingCollectionID: '' });
  },
  refreshDiscover() {
    this.discoveryReset(this.data.discoverOrganizationID, true, false);
    return this.loadDiscover();
  },
  toggleDiscoverFilters() {
    if (!this.currentRequest(this.epoch) || this.data.collectionTab !== 'others' || this.data.pendingItem) return;
    this.setData({ discoverFiltersOpen: !this.data.discoverFiltersOpen });
  },
  clearDiscoverMemberFilter() {
    if (!this.currentRequest(this.epoch) || this.data.collectionTab !== 'others' || this._copyRequest || !this.data.discoverMemberID) return;
    this._discoverRequest = null;
    this.setData({ discoverMemberID: '', discoverMemberName: '全部成员', discoverMemberSelectorName: '全部成员',
      discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverError: '', discoverCopyError: '' });
    return this.loadDiscover();
  },
  openDiscoverMemberPicker() {
    if (!this.currentRequest(this.epoch) || this.data.collectionTab !== 'others' || this._copyRequest) return;
    this.discoveryReset(this.data.discoverOrganizationID, true, true);
    return this.loadDiscoverMembers();
  },
  closeDiscoverMemberPicker() {
    this._discoverMemberRequest = null;
    const shouldRestore = !this.data.discoverItems.length && !this.data.discoverLoading;
    this.setData({ discoverMemberPickerOpen: false, discoverMembersLoading: false, discoverMembersError: '',
      discoverMemberName: this.data.discoverMemberID ? this.data.discoverMemberSelectorName : '全部成员' });
    if (shouldRestore) return this.loadDiscover();
  },
  async loadDiscoverMembers(more = false) {
    const epoch = this.epoch, cursor = more ? this.data.discoverMemberCursor : '';
    if (!this.currentRequest(epoch) || this.data.collectionTab !== 'others' || !this.data.discoverMemberPickerOpen
      || this._discoverMemberRequest || (more && !cursor)) return;
    const request = this._discoverMemberRequest = {};
    const expectedOrganizationID = this.data.discoverOrganizationID;
    const current = () => this.currentRequest(epoch) && this.data.collectionTab === 'others' && this._discoverMemberRequest === request;
    this._retryDiscoverMembersMore = more;
    this.setData({ discoverMembersLoading: true, discoverMembersError: '' });
    try {
      const page = await api.discoverCollectionMembers({ cursor, limit: 50 });
      if (!current()) return;
      const organizationID = discoveryOrganizationID(page);
      const organizationChanged = !!expectedOrganizationID && organizationID !== expectedOrganizationID;
      if (organizationChanged) {
        this._discoverMemberRequest = null;
        this.discoveryReset(organizationID, false, true);
        if (more) return Promise.all([this.loadDiscoverMembers(), this.loadDiscover()]);
      }
      const append = more && !organizationChanged;
      const members = append ? this.data.discoverMembers.slice() : [], ids = new Set(members.map(item => item.member_id));
      for (const item of page.items || []) {
        const id = String(item?.member_id || ''), name = String(item?.display_name || '').trim();
        if (!/^[1-9]\d*$/.test(id) || !name || ids.has(id)) continue;
        ids.add(id); members.push({ member_id: id, display_name: name });
      }
      const next = String(page.next_cursor || '');
      if (next && next === cursor) throw new Error('成员列表分页异常，请重试');
      const nameCounts = members.reduce((counts, item) => counts.set(item.display_name, (counts.get(item.display_name) || 0) + 1), new Map());
      const choices = [{ member_id: '', display_name: '全部成员', selector_name: '全部成员' }, ...members.map(item => ({ ...item,
        selector_name: nameCounts.get(item.display_name) > 1 ? item.display_name + '（成员 #' + item.member_id + '）' : item.display_name }))];
      const selected = choices.find(item => item.member_id === this.data.discoverMemberID);
      const resetRemovedMember = !!this.data.discoverMemberID && !next && !selected;
      this.setData({ discoverOrganizationID: organizationID, discoverMembers: members, discoverMemberChoices: choices, discoverMemberCursor: next,
        discoverMemberID: resetRemovedMember ? '' : this.data.discoverMemberID,
        discoverMemberSelectorName: selected ? selected.selector_name : resetRemovedMember ? '全部成员' : this.data.discoverMemberSelectorName,
        discoverMemberName: selected ? selected.selector_name : resetRemovedMember ? '全部成员' : this.data.discoverMemberName,
        ...(resetRemovedMember ? { discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverError: '' } : {}) });
      if (!append || resetRemovedMember) {
        this._discoverRequest = null;
        await this.loadDiscover();
      }
    } catch (error) {
      if (current()) {
        if (error.statusCode === 401 || error.statusCode === 403 || error.unsafeDiscovery) this.discoveryReset('', false, true);
        else this._retryDiscoverMembersMore = more && !!this.data.discoverMemberCursor;
        this.setData({ discoverMembersError: error.message || '组织成员加载失败' });
      }
    } finally {
      if (current()) {
        this._discoverMemberRequest = null;
        this.setData({ discoverMembersLoading: false });
      }
    }
  },
  loadMoreDiscoverMembers() { return this.loadDiscoverMembers(true); },
  retryDiscoverMembers() { return this.loadDiscoverMembers(this._retryDiscoverMembersMore === true); },
  setDiscoverMember(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const choice = this.data.discoverMemberChoices.find(item => item.member_id === id);
    if (!choice || !this.currentRequest(this.epoch)) return;
    if (choice.member_id === this.data.discoverMemberID) { this.closeDiscoverMemberPicker(); return; }
    this._discoverRequest = null;
    this.setData({ discoverMemberPickerOpen: false, discoverMemberID: choice.member_id, discoverMemberName: choice.selector_name || choice.display_name,
      discoverMemberSelectorName: choice.selector_name || choice.display_name,
      discoverItems: [], discoverCursor: '', discoverLoaded: false, discoverLoading: false, discoverError: '', discoverCopyError: '' });
    return this.loadDiscover();
  },
  async loadDiscover(more = false) {
    const epoch = this.epoch, cursor = more ? this.data.discoverCursor : '';
    if (!this.currentRequest(epoch) || this.data.collectionTab !== 'others' || this._discoverRequest || (more && !cursor)) return;
    const request = this._discoverRequest = {};
    const memberID = this.data.discoverMemberID, expectedOrganizationID = this.data.discoverOrganizationID;
    const current = () => this.currentRequest(epoch) && this.data.collectionTab === 'others' && this._discoverRequest === request;
    this._retryDiscoverMore = more;
    this.setData({ discoverLoading: true, discoverError: '' });
    try {
      const teamDirectory = typeof api.listTeamCollections === 'function';
      const query = { cursor, limit: 20 };
      if (memberID) query.member_id = memberID;
      // Colleagues read the live team directory; older builds only ship the published discovery
      // endpoint, so their cards keep loading through it. listTeamCollections may also return
      // published snapshots, but only an explicit entry_kind 'published_snapshot' pins the card
      // to that original ID and version. A live team row keeps the team entry and copy path even
      // when it carries an old public version.
      if (teamDirectory) query.include_published = 1;
      const listCollectionsForColleagues = teamDirectory ? api.listTeamCollections : api.discoverCollections;
      const page = await listCollectionsForColleagues(query);
      if (!current()) return;
      if (page.scope !== 'organization') throw Object.assign(new Error('合集组织范围未确认，请更新服务后重试'), { unsafeDiscovery: true });
      const organizationID = discoveryOrganizationID(page);
      if (expectedOrganizationID && organizationID !== expectedOrganizationID) {
        this._discoverRequest = null;
        this.discoveryReset(organizationID, false, this.data.discoverMemberPickerOpen);
        return this.loadDiscover();
      }
      const selectedMember = memberID ? discoverySelectedMember(page, memberID) : null;
      if (memberID && !selectedMember) {
        this._discoverRequest = null;
        this.discoveryReset(organizationID, false, this.data.discoverMemberPickerOpen);
        return this.loadDiscover();
      }
      const seen = new Set((more ? this.data.discoverItems : []).map(item => item.collection_id));
      const incoming = [];
      for (const item of page.items || []) {
        const authorID = String(item?.author_id || ''), authorName = String(item?.author_name || '').trim();
        if (!item.collection_id || !/^[1-9]\d*$/.test(authorID) || !authorName || seen.has(item.collection_id)) continue;
        if (memberID && authorID !== memberID) throw Object.assign(new Error('发布人筛选结果异常，请重试'), { unsafeDiscovery: true });
        seen.add(item.collection_id);
        const cover = item.cover?.url ? nativeListThumbnail(api.mediaURL(item.cover.url, 'cover')) : '';
        const snapshot = item.entry_kind === 'published_snapshot';
        const rawVersion = Number(item.version);
        // A snapshot card is pinned to its published version. It is never a live team row, and a
        // contradictory or versionless row rejects the response instead of falling back to live.
        if (snapshot && (item.team_shared === true || !Number.isSafeInteger(rawVersion) || rawVersion <= 0)) {
          throw Object.assign(new Error('合集快照条目异常，请重新加载'), { unsafeDiscovery: true });
        }
        const itemVersion = snapshot ? rawVersion : Math.max(0, Math.trunc(rawVersion || 0));
        if (!snapshot && itemVersion > 0 && !Number.isSafeInteger(itemVersion)) throw new Error('合集版本异常，请重新加载');
        incoming.push({ ...item, author_id: authorID, author_name: authorName, version: itemVersion,
          isTeamCollection: teamDirectory && !snapshot, team_shared: snapshot ? false : item.team_shared,
          item_count: readableCount(item, Math.max(0, Number(item.item_count) || 0)),
          dateLabel: String(item.published_at || '').slice(0, 10), cover_url: cover });
      }
      const items = more ? this.data.discoverItems.concat(incoming) : incoming;
      const next = String(page.next_cursor || '');
      if (next && next === cursor) throw new Error('分页暂不可用，请重试');
      const verifiedSelectorName = selectedMember && this.data.discoverMemberSelectorName.startsWith(selectedMember.display_name + '（')
        ? this.data.discoverMemberSelectorName : selectedMember?.display_name;
      this.setData({ discoverOrganizationID: organizationID,
        ...(selectedMember ? { discoverMemberName: verifiedSelectorName, discoverMemberSelectorName: verifiedSelectorName } : {}),
        discoverItems: items, discoverCursor: next, discoverLoaded: true });
    } catch (error) {
      if (current()) {
        if (error.statusCode === 401 || error.statusCode === 403 || error.unsafeDiscovery) this.discoveryReset('', false, false);
        else if (!more) this.discoveryReset(expectedOrganizationID, true, false);
        else this._retryDiscoverMore = !!this.data.discoverCursor;
        this.setData({ discoverLoaded: false, discoverError: error.message || '同事合集加载失败' });
      }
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
    const epoch = this.epoch, id = String(event.currentTarget.dataset.id || '');
    const source = this.data.discoverItems.find(item => item.collection_id === id);
    const version = Number(source?.version) || 0;
    // A team row is addressed by its own ID even when it also has an old public version;
    // copying never selects that historical version.
    if (!this.currentRequest(epoch) || this.data.collectionTab !== 'others' || this._copyRequest || !source
      || Number(event.currentTarget.dataset.version || 0) !== version) return;
    const owner = this.data.ownerChoices[this.data.copyOwnerIndex];
    if (!owner?.owner_id) { this.setData({ discoverCopyError: '当前账号没有可用的内容归属' }); return; }
    const request = this._copyRequest = {};
    const current = () => this.currentRequest(epoch) && this.data.collectionTab === 'others' && this._copyRequest === request;
    this.setData({ copyingCollectionID: id, discoverCopyError: '' });
    try {
      const attempts = this._copyAttempts || (this._copyAttempts = new Map());
      const attempt = JSON.stringify([id, version, owner.owner_id]);
      if (!attempts.has(attempt)) attempts.set(attempt, api.mutationKey('collection-copy'));
      const input = { owner_id: owner.owner_id, idempotency_key: attempts.get(attempt) };
      const teamCollection = source.isTeamCollection === true || source.team_shared === true;
      let copied;
      if (teamCollection) {
        // A team root may also have an old public version. Its card always copies the live
        // directory, even when that historical version is still readable.
        if (typeof api.copyTeamCollection !== 'function') throw new Error('团队合集复制暂不可用，请更新后再试');
        copied = await api.copyTeamCollection(id, input);
      } else if (version > 0) {
        copied = await api.copyPublishedCollection(id, version, input);
      } else if (typeof api.copyTeamCollection === 'function') {
        copied = await api.copyTeamCollection(id, input);
      } else {
        throw new Error('该合集还没有可复制的版本，请更新后再试');
      }
      if (!current()) return;
      if (!copied.collection_id || copied.collection_id === id || copied.owner_id !== owner.owner_id || copied.status !== 'draft' || Number(copied.version) !== 0) {
        throw new Error('副本结果暂未确认，请重试');
      }
      attempts.delete(attempt);
      this._copyRequest = null;
      this._discoverRequest = null;
      const hasChildren = Number(copied.child_count) > 0;
      this.setData({ collectionTab: 'mine', discoverFiltersOpen: false, discoverLoading: false, copyingCollectionID: '',
        loading: hasChildren, error: '', notice: '已复制为草稿' });
      if (hasChildren) return this.openCopiedTree(copied, epoch);
      const collections = [collectionSummary(copied), ...this.data.collections.filter(item => item.collection_id !== copied.collection_id)];
      this.setData({ collections });
      this.rebuildCollectionTree();
      await this.openEditorByID(copied.collection_id, epoch);
      if (this.currentRequest(epoch) && this.data.current?.collection_id === copied.collection_id) {
        const count = archivedCount(copied);
        this.setData({ notice: count ? '已复制为草稿，仅包含可转存的作品' : '已复制为空合集草稿，没有可转存的作品' });
      }
    } catch (error) {
      if (current()) this.setData({ discoverCopyError: error.message || '合集复制失败，请重试' });
    } finally {
      if (current()) {
        this._copyRequest = null;
        this.setData({ copyingCollectionID: '' });
      }
    }
  },
  async openCopiedTree(copied, epoch) {
    // The copy reply contains only the root's direct works. Read the directory and aggregate
    // detail before opening it, so an empty root never hides populated subcollections.
    const id = copied.collection_id;
    try {
      const [page, detail] = await Promise.all([this.listAllCollections(), api.getCollection(id)]);
      if (!this.currentRequest(epoch)) return;
      const folders = page.items || [];
      const hierarchy = collectionHierarchy(folders);
      if (detail.collection_id !== id || detail.owner_id !== copied.owner_id || !hierarchy.paths.has(id)
        || (hierarchy.children.get(id) || []).length < copied.child_count) throw new Error('副本目录尚未加载完整');
      const expanded = new Set(this.data.expandedCollectionIDs);
      for (const [folderID, path] of hierarchy.paths) {
        if (path[0].collection_id === id && hierarchy.children.has(folderID)) expanded.add(folderID);
      }
      this._detailTrail = [];
      this.setData({ collections: this.folderSummaries(folders), nextCursor: '', loading: false,
        expandedCollectionIDs: Array.from(expanded), collectionSearch: '', withdrawnOnly: false,
        notice: archivedCount(copied) ? '已复制为草稿，保留原分类和可转存作品' : '已复制并保留分类，没有可转存的作品' });
      this.rebuildCollectionTree();
      return this.openManagement({ currentTarget: { dataset: { id } } }, detail);
    } catch (error) {
      if (!this.currentRequest(epoch)) return;
      if (this.authorizationFailure(error)) {
        wx.showToast({ title: '已复制为草稿，请恢复权限后查看', icon: 'none' });
        return;
      }
      this.setData({ loading: false, copyRefreshNeeded: true, notice: '已复制为草稿，请刷新合集查看分类', error: error.message || '分类加载失败' });
    }
  },
  openTeamCollection(event) {
    const id = String(event.currentTarget?.dataset?.id || '');
    if (!id || this.data.copyingCollectionID || !this.currentRequest(this.epoch)) return;
    const row = this.data.discoverItems.find(item => item.collection_id === id);
    if (!row || row.entry_kind === 'published_snapshot' || !(row.isTeamCollection || row.team_shared)) return;
    wx.navigateTo({ url: '/pages/teamcollection/teamcollection?collection_id=' + encodeURIComponent(id) });
  },
  folderSummaries(rows) {
    const memberships = new Map();
    for (const folder of rows) {
      if (folder.status === 'revoked') continue;
      for (const item of folder.items || []) {
        const key = sourceKey(item);
        if (!memberships.has(key)) memberships.set(key, []);
        memberships.get(key).push(folder.collection_id);
      }
    }
    this._memberships = memberships;
    return rows.map(collectionSummary);
  },
  updateMemberships(previous, saved) {
    const memberships = this._memberships || (this._memberships = new Map());
    for (const item of previous?.items || []) {
      const key = sourceKey(item);
      const remaining = (memberships.get(key) || []).filter(id => id !== saved.collection_id);
      if (remaining.length) memberships.set(key, remaining);
      else memberships.delete(key);
    }
    for (const item of saved.items || []) {
      const key = sourceKey(item);
      const ids = memberships.get(key) || [];
      if (!ids.includes(saved.collection_id)) memberships.set(key, ids.concat(saved.collection_id));
    }
  },
  // 纯计算目录行：拖拽写入收尾时与合集列表放在同一次 setData 里更新，列表不会先回到旧位置。
  directoryStateFor(collections) {
    const query = String(this.data.collectionSearch || '').trim().toLowerCase();
    const order = this.data.collectionSortIndex === 1 ? newestUpdated : newestCreated;
    const hierarchy = collectionHierarchy(collections.slice().sort(order));
    const oldRows = new Map(this.data.directoryRows.map(row => [row.collection_id, row]));
    const expanded = new Set(this.data.expandedCollectionIDs);
    const rows = [];
    const revokedCount = collections.filter(row => row.status === 'revoked').length;
    const withdrawnOnly = revokedCount > 0 && !this.data.pendingItem && this.data.withdrawnOnly;
    const filtering = withdrawnOnly || !!query;
    const matches = new Set();
    if (filtering) {
      for (const path of hierarchy.paths.values()) {
        if ((!withdrawnOnly || path[path.length - 1].status === 'revoked') &&
            (!query || path.some(item => String(item.title || '').toLowerCase().includes(query)))) {
          path.forEach(item => matches.add(item.collection_id));
        }
      }
    }
    const visit = (folder, depth) => {
      if (depth > 3 || filtering && !matches.has(folder.collection_id)) return;
      if (this.data.pendingItem && folder.owner_id !== this.data.pendingItem.owner_id) return;
      const children = hierarchy.children.get(folder.collection_id) || [];
      const canCreate = hierarchy.canCreate(folder);
      const open = filtering ? children.some(item => matches.has(item.collection_id)) : expanded.has(folder.collection_id);
      const source = folder.cover?.url ? api.mediaURL(folder.cover.url, 'private-cover') : '';
      const previous = oldRows.get(folder.collection_id);
      const sameCover = previous?.cover_source === source;
      const root = (hierarchy.paths.get(folder.collection_id) || [folder])[0];
      rows.push({
        ...folder, ...collectionCounts(folder), depth, expanded: open, can_create: canCreate, can_expand: canCreate || children.length > 0, child_count: children.length,
        statusLabel: collectionStatusLabel(folder.status), updatedLabel: collectionUpdatedLabel(folder.updated_at),
        team_shared: folder.team_shared === true,
        inherited_shared: depth > 1 && root.team_shared === true && folder.status !== 'revoked',
        cover_source: source, cover_url: sameCover ? previous.cover_url : nativeListThumbnail(source), cover_failed: sameCover && previous.cover_failed,
      });
      if (open) children.forEach(child => visit(child, depth + 1));
    };
    (hierarchy.children.get('') || []).forEach(folder => visit(folder, 1));
    return { directoryRows: rows, withdrawnOnly, revokedCount };
  },
  rebuildCollectionTree() {
    this.setData(this.directoryStateFor(this.data.collections), () => this.hydrateDirectoryCovers());
    this.refreshGestureHint();
  },
  changeCollectionSort(event) {
    const index = Number(event.detail.value);
    if (![0, 1].includes(index) || this.data.collectionSortIndex === index || this.drag || this.dragWrite) return;
    this.setData({ collectionSortIndex: index });
    this.rebuildCollectionTree();
  },
  toggleWithdrawnFolders() {
    this.setData({ withdrawnOnly: !this.data.withdrawnOnly });
    this.rebuildCollectionTree();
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
  toggleCollectionSearch() {
    const collectionSearchOpen = !this.data.collectionSearchOpen;
    const hadSearch = !!this.data.collectionSearch;
    this.setData({ collectionSearchOpen, ...(collectionSearchOpen ? {} : { collectionSearch: '' }) });
    if (!collectionSearchOpen && hadSearch) this.rebuildCollectionTree();
  },
  toggleCollectionFilters() { this.setData({ collectionFiltersOpen: !this.data.collectionFiltersOpen }); },
  async toggleTeamSharing(event) {
    const id = String(event.currentTarget?.dataset?.id || '');
    const row = this.data.collections.find(item => item.collection_id === id);
    const epoch = this.epoch;
    // Only a root owns the switch; every child inherits the parent's choice.
    if (!row || String(row.parent_id || '') || this.data.collectionTab !== 'mine' || this._teamShareRequest || this.data.busy || !this.currentRequest(epoch)) return;
    if (typeof api.setCollectionTeamSharing !== 'function') { this.setData({ error: '团队共享暂不可用，请更新后再试' }); return; }
    const desired = row.team_shared !== true;
    const request = this._teamShareRequest = { id };
    this.setData({ teamShareBusyID: id, error: '', notice: '' });
    try {
      const saved = await api.setCollectionTeamSharing(id, Number(row.revision), desired);
      if (!this.currentRequest(epoch) || this._teamShareRequest !== request) return;
      if (!saved || saved.collection_id !== id || saved.team_shared !== desired) throw new Error('团队共享结果暂未确认，请重试');
      const collections = this.data.collections.map(item => item.collection_id === id
        ? { ...item, revision: Number(saved.revision) || item.revision, team_shared: saved.team_shared === true } : item);
      this.setData({ collections, notice: desired ? '已开启团队共享' : '已关闭团队共享' });
      this.rebuildCollectionTree();
    } catch (error) {
      if (!this.currentRequest(epoch)) return;
      if (error.statusCode === 409) {
        try { await this.refreshList(epoch); } catch (_) { /* The row keeps its last confirmed choice. */ }
        if (this.currentRequest(epoch)) this.setData({ error: '合集已更新，请重新设置团队共享' });
      } else {
        this.setData({ error: error.message || '团队共享设置失败，请重试' });
        this.rebuildCollectionTree();
      }
    } finally {
      if (this._teamShareRequest === request) this._teamShareRequest = null;
      if (this.currentRequest(epoch)) this.setData({ teamShareBusyID: '' });
    }
  },
  async loadMore() {
    if (this.data.loadingMore || !this.data.nextCursor || this.data.denied || this.data.loginRequired) return;
    const epoch = this.epoch;
    this.setData({ loadingMore: true, error: '' });
    try {
      const page = await api.listCollections({ cursor: this.data.nextCursor, limit: 20 });
      if (!this.currentRequest(epoch)) return;
      const seen = new Set(this.data.collections.map(item => item.collection_id));
      const incoming = (page.items || []).filter(item => !seen.has(item.collection_id)).map(collectionSummary);
      this.setData({ collections: this.data.collections.concat(incoming), nextCursor: page.next_cursor || '', loadingMore: false });
    } catch (error) { if (this.currentRequest(epoch) && !this.authorizationFailure(error)) this.setData({ loadingMore: false, error: error.message || '加载失败' }); }
  },
  async startCreate() {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    this.createKey = this.createKey || api.mutationKey('collection-create');
    this.publishKey = '';
    const pending = this.data.pendingItem;
    const ownerIndex = pending ? this.data.ownerChoices.findIndex(item => item.owner_id === pending.owner_id) : 0;
    if (ownerIndex < 0) { this.setData({ error: '该内容的归属已不可用' }); return; }
    this.stopWorkPreviews();
    this.setData({ ...initialCandidates(), editing: true, managing: false, editorMode: '', workTargets: [], canCreateChild: false, current: null, title: '', description: '', selectedItems: pending ? [pending] : [], unavailableCount: 0, preview: null, error: '', notice: '', ownerIndex, coverItemIndex: null, parentID: '', dirty: true });
    this.hydrateSelection();
    await this.loadCandidates(false);
  },
  openEditor(event) { return this.openEditorByID(String(event.currentTarget.dataset.id || ''), this.epoch); },
  async openEditorByID(id, epoch = this.epoch, mode = '') {
    if (!id || this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck || !this.currentRequest(epoch)) return;
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    const current = this.editorRequest();
    this.setData({ busy: true, error: '', preview: null });
    try {
      const collection = await api.getCollection(id);
      if (!current()) return;
      if (collection.collection_id !== id) throw new Error('合集读取结果已变更，请重试');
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
      if (collection.status === 'revoked') {
        this.setData({ busy: false, editing: false, editorMode: '' });
        if (mode && this.data.managing) {
          await this.reloadManagement();
          return;
        }
        return this.openManagement({ currentTarget: { dataset: { id } } });
      }
      const added = !!pending && !selectedItems.some(item => sourceKey(item) === sourceKey(pending));
      if (added && selectedItems.length >= this.data.maxItems) {
        this.setData({ busy: false, error: '合集已满，请先移除部分内容' });
        return;
      }
      if (added) selectedItems.push(pending);
      this.stopWorkPreviews();
      const matchesCover = item => item && item.available !== false && collection.cover?.media_id && item.cover?.media_id === collection.cover.media_id;
      const preferredCoverIndex = collection.cover_item_index;
      const coverIndex = Number.isInteger(preferredCoverIndex) && matchesCover(selectedItems[preferredCoverIndex])
        ? preferredCoverIndex : selectedItems.findIndex(matchesCover);
      this.setData({
        ...initialCandidates(), editing: true, managing: false, editorMode: mode, current: collection, title: collection.title || '', description: collection.description || '', parentID: String(collection.parent_id || ''),
        selectedItems, unavailableCount: selectedItems.filter(item => item.available === false).length,
        coverItemIndex: coverIndex >= 0 ? coverIndex : null, ownerIndex, busy: false, workTargets: this.fileTargets(collection),
        canCreateChild: collectionHierarchy(this.data.collections).canCreate(collection),
        dirty: added, notice: pending ? (added ? '保存后将加入合集草稿' : '此内容已在合集中') : '',
      }, mode === 'add' ? () => wx.pageScrollTo?.({ scrollTop: 0, duration: 0 }) : undefined);
      if (mode !== 'add' && mode !== 'preview') this.hydrateItems('selectedItems', selectedItems, current);
      if (mode !== 'preview') await this.loadCandidates(false);
      return collection;
    } catch (error) { if (current() && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '合集不可访问' }); }
  },
  closeEditor() {
    if (this.data.busy || this.data.filingWork) return;
    const epoch = this.epoch;
    const editor = this._editorGeneration || 0;
    const close = () => {
      if (!this.currentRequest(epoch) || editor !== (this._editorGeneration || 0) || this.data.busy || this.data.filingWork) return;
      return this.leaveEditor({ refresh: this.data.editorMode === 'edit' });
    };
    if (!this.data.dirty) return close();
    wx.showModal({ title: '放弃未保存的修改？', confirmText: '放弃修改', cancelText: '继续编辑', success: result => { if (result.confirm) close(); } });
  },
  async leaveEditor({ refresh = false, notice = '', error = '' } = {}) {
    const managing = Boolean(this.data.editorMode && this.data.managementCollection);
    this.stopWorkPreviews();
    this._editorGeneration = (this._editorGeneration || 0) + 1;
    this.createKey = '';
    this.setData({ ...initialCandidates(), editing: false, editorMode: '', managing, current: null, preview: null,
      selectedItems: [], unavailableCount: 0, error, notice, dirty: false }, !managing ? () => this.hydrateDirectoryCovers() : undefined);
    if (managing && refresh) {
      const epoch = this.epoch;
      // A save reply only carries its own row; re-reading the directory keeps the parent and child
      // counts aligned. The detail below stays readable even when that refresh fails.
      await this.refreshList(epoch).catch(() => {});
      if (!this.currentRequest(epoch)) return;
      await this.reloadManagement();
      if (error && this.currentRequest(epoch) && !this.data.error) this.setData({ error });
      return;
    }
    if (managing) this.refreshManagementCovers();
  },
  goBack() {
    if (this.data.publishRangeOpen) return this.closePublishScope();
    if (this.data.workPicker) { this.closeWorkPicker(); return; }
    if (this.data.filingWork) return;
    if (this._workDrag) { this.cancelWorkDrag(); return; }
    if (this.drag || this.dragWrite) { this.cancelCollectionDrag(); return; }
    if (this.data.quickCreateOpen) { this.closeQuickCreate(); return; }
    if (this.data.preview) return this.closePreview();
    if (this.data.editing) return this.closeEditor();
    if (this.data.managing && this._detailTrail?.length && !this.data.busy) {
      return this.openManagement({ currentTarget: { dataset: { id: this._detailTrail.pop() } } });
    }
    if (this.data.managing && this.data.busy) return;
    if (this.data.managing) {
      this.stopWorkPreviews();
      this.setData({ managing: false, managementCollection: null, managementChildren: [], managementSourceItems: [], managementItems: [],
        managementFilter: 'all', managementSearch: '', error: '' }, () => this.hydrateDirectoryCovers());
      return;
    }
    wx.navigateBack({delta:1});
  },
  setTitle(event) { if (!this.data.filingWork) this.setData({ title: event.detail.value, dirty: true, preview: null }); },
  setDescription(event) { if (!this.data.filingWork) this.setData({ description: event.detail.value, dirty: true, preview: null }); },
  setOwner(event) {
    if (this.data.current || this.data.pendingItem || this.data.busy || this.data.filingWork) return;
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
    this.setData({ candidateSearch: query, candidates: [], candidateCursor: '', candidateError: '', candidateHasMatches: false });
    return this.loadCandidates(false);
  },
  clearCandidateSearch() {
    if (this.data.busy) return;
    this.setData({ candidateSearchInput: '' });
    return this.submitCandidateSearch();
  },
  pickCandidateType(event) {
    const index = Number(event.detail.value);
    if (this.data.busy || !CANDIDATE_TYPES[index]) return;
    this.setData({ candidateTypeIndex: index });
    this.displayCandidates(this.data.candidates);
  },
  toggleUnaddedCandidates() {
    if (this.data.busy) return;
    this.setData({ candidateUnaddedOnly: !this.data.candidateUnaddedOnly });
    this.displayCandidates(this.data.candidates);
  },
  displayCandidates(candidates, changes = {}) {
    const { candidateTypeIndex, candidateUnaddedOnly } = this.data;
    const rows = candidates.map(item => ({ ...item, hidden:
      (candidateTypeIndex > 0 && item.format_label !== CANDIDATE_TYPES[candidateTypeIndex]) ||
      (candidateUnaddedOnly && item.alreadyAdded) }));
    this.setData({ ...changes, candidates: rows, candidateHasMatches: rows.some(item => !item.hidden) });
    this.hydrateCandidateCovers(this.epoch);
  },
  async loadCandidates(more) {
    if (more && (this.data.busy || this.data.candidateLoading || !this.data.candidateCursor) || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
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
      const existing = new Set(this.data.editorMode === 'add' ? (this.data.current.items || []).map(sourceKey) : []);
      const base = more ? this.data.candidates : [];
      const seen = new Set(base.map(sourceKey));
      const incoming = this.decorateCandidates(page.items).filter(item => {
        const key = sourceKey(item);
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
      }).map(item => ({ ...item, selected: selected.has(sourceKey(item)), alreadyAdded: existing.has(sourceKey(item)) }));
      this.displayCandidates(base.concat(incoming), { candidateCursor: page.next_cursor || '', candidateLoading: false });
    } catch (error) {
      if (current() && !this.authorizationFailure(error)) this.setData({ candidateLoading: false, candidateError: error.message || '可选内容加载失败' });
    }
  },
  loadMoreCandidates() { return this.loadCandidates(true); },
  retryCandidates() { return this.loadCandidates(Boolean(this.data.candidateCursor)); },
  selectLoadedCandidates() {
    if (this.data.busy || this.data.filingWork) return;
    const selected = new Set(this.data.selectedItems.map(sourceKey));
    const additions = this.data.candidates.filter(item => !item.hidden && item.available !== false && !selected.has(sourceKey(item)));
    if (!additions.length) return;
    if (this.data.selectedItems.length + additions.length > this.data.maxItems) {
      this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请缩小搜索范围后重试' });
      return;
    }
    this.setSelectedItems(this.data.selectedItems.concat(additions));
  },
  deselectLoadedCandidates() {
    if (this.data.busy || this.data.filingWork) return;
    const loaded = new Set(this.data.candidates.filter(item => !item.hidden && !item.alreadyAdded && item.available !== false).map(sourceKey));
    const remaining = this.data.selectedItems.filter(item => !loaded.has(sourceKey(item)));
    if (remaining.length !== this.data.selectedItems.length) this.setSelectedItems(remaining);
  },
  toggleCandidate(event) {
    if (this.data.busy || this.data.filingWork) return;
    const id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    const key = id + ':' + version;
    const selected = this.data.selectedItems.slice();
    const index = selected.findIndex(item => sourceKey(item) === key);
    const source = this.data.candidates.find(item => sourceKey(item) === key);
    if (source?.alreadyAdded) { wx.showToast({ title: '该版本已在当前合集', icon: 'none' }); return; }
    if (source?.hidden) return;
    if (index >= 0) selected.splice(index, 1);
    else {
      if (source && source.available === false) { this.setData({ error: '该作品已失效，请选择其他已发布作品' }); return; }
      if (source && selected.length >= this.data.maxItems) { this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请先移除部分作品' }); return; }
      if (source) selected.push(source);
    }
    this.setSelectedItems(selected);
  },
  removeItem(event) {
    if (this.data.busy || this.data.filingWork) return;
    const index = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(index) || index < 0 || index >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice(); items.splice(index, 1);
    this.setSelectedItems(items);
  },
  removeUnavailableItems() {
    if (this.data.busy || this.data.filingWork) return;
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
    const previous = new Set(this.data.selectedItems.map(sourceKey));
    const keys = new Set(items.map(sourceKey));
    const addedCount = this.data.editorMode === 'add' ? this.countAdditions(items) : 0;
    this.setData({ selectedItems: items, addedCount, unavailableCount: items.filter(item => item.available === false).length, coverItemIndex: this.reindexCover(items), preview: null, dirty: this.data.editorMode !== 'add' || addedCount > 0, error: '', notice: '', candidates: this.data.candidates.map(item => ({ ...item, selected: keys.has(sourceKey(item)) })) });
    if (this.data.editorMode !== 'add' && items.some(item => !previous.has(sourceKey(item)))) this.hydrateSelection();
  },
  countAdditions(items, original = this.data.current) {
    const keys = new Set((original.items || []).map(sourceKey));
    return items.filter(item => !keys.has(sourceKey(item))).length;
  },
  moveItem(event) {
    if (this.data.busy || this.data.filingWork) return;
    const index = Number(event.currentTarget.dataset.index), direction = Number(event.currentTarget.dataset.direction);
    const target = index + direction;
    if (!Number.isInteger(index) || ![-1, 1].includes(direction) || target < 0 || target >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice();
    [items[index], items[target]] = [items[target], items[index]];
    this.setSelectedItems(items);
  },
  // B12 置顶：长列表省去逐级上移。条目重排后封面索引跟随条目走。
  topItem(event) {
    if (this.data.busy || this.data.filingWork) return;
    const index = Number(event.currentTarget.dataset.index);
    if (!Number.isInteger(index) || index <= 0 || index >= this.data.selectedItems.length) return;
    const items = this.data.selectedItems.slice();
    const [moved] = items.splice(index, 1);
    items.unshift(moved);
    this.setSelectedItems(items);
  },
  // B12 封面自选：记录所选条目当前序号；重排时同步平移，移除时清空回退首图。
  setCoverItem(event) {
    if (this.data.busy || this.data.filingWork) return;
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
    if (this.data.filingWork) return null;
    const result = await this.persistDraft();
    return result ? result.saved : null;
  },
  async saveManagedAdditions() {
    if (this.data.editorMode !== 'add' || !this.data.addedCount || this.data.filingWork) return;
    const epoch = this.epoch, original = this.data.current;
    const result = await this.persistDraft();
    if (!result) {
      if (this.currentRequest(epoch) && this.data.error) wx.showToast({ title: this.data.error, icon: 'none' });
      return;
    }
    const count = this.countAdditions(result.saved.items || [], original);
    const notice = (count ? '已添加 ' + count + ' 个作品' : '所选作品已不可用') +
      (result.removed ? '，' + cleanupNotice(result.removed) : '');
    return this.leaveEditor({ refresh: true, notice });
  },
  async persistDraft(removed = 0, retry = true) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return null;
    removed += this.pruneSelectedSources();
    const input = this.draftInput();
    if (!input.title) { this.setData({ error: '请填写合集名称' }); return null; }
    if (!input.owner_id) { this.setData({ error: '请选择内容归属' }); return null; }
    if (input.items.length > this.data.maxItems) { this.setData({ error: '每个合集最多 ' + this.data.maxItems + ' 个作品，请移除部分作品' }); return null; }
    const epoch = this.epoch, current = this.editorRequest(), original = this.data.current;
    const id = original?.collection_id;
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
      const row = collectionSummary(saved);
      const collections = [row].concat(this.data.collections.filter(item => item.collection_id !== saved.collection_id));
      this.updateMemberships(original, saved);
      this.setData(Object.assign({
        current: saved, collections, busy: false, preview: null,
        notice: (added ? '已加入合集草稿' : '已保存草稿') + (removed ? '，' + cleanupNotice(removed) : ''),
        dirty: changedDuringSave, pendingItem: added ? null : pending,
      }, changedDuringSave ? {} : { title: saved.title, description: saved.description || '', selectedItems, unavailableCount: selectedItems.filter(item => item.available === false).length }));
      this.rebuildCollectionTree();
      if (!changedDuringSave && this.data.editorMode !== 'add') this.hydrateItems('selectedItems', selectedItems, current);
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
  previewCurrent() { if (!this.data.filingWork) return this.previewDraft(); },
  async previewDraft(removed = 0, retry = true) {
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    removed += this.pruneSelectedSources();
    const hasPublicWorks = () => this.data.selectedItems.some(canPublishItem);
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
  closePreview() {
    if (this.data.busy) return;
    if (this.data.editorMode === 'preview') return this.leaveEditor({ refresh: Boolean(this.data.preview?.cleanup_notice) });
    this.setData({ preview: null });
    this._thumbnailViews?.get('preview.collection.items')?.observer?.disconnect();
    this._thumbnailViews?.delete('preview.collection.items');
    this._coldPreviews?.discardInactive();
  },
  async publishCurrent() {
    if (this.data.denied || this.data.loginRequired || this.authorizationRecheck) return;
    if (this.data.busy) return;
    const collection = this.data.current, preview = this.data.preview;
    if (!collection || !preview) return;
    const chapters = preview.layout === 'chapters';
    if (!chapters && this.data.selectedItems.some(item => item.available === false)) return this.refreshPublishPreview();
    const input = this.draftInput(), signature = JSON.stringify(input);
    if (this.data.dirty || this._previewSignature !== signature) return;
    this.publishKey = this.publishKey || api.mutationKey('collection-publish');
    const epoch = this.epoch, active = this.editorRequest();
    this.setData({ busy: true, error: '' });
    try {
      const publish = chapters ? api.publishCollectionChapters : api.publishCollection;
      const published = await publish(collection.collection_id, collection.revision, preview.preview_token, this.publishKey);
      if (!active()) return;
      if (chapters && (published.layout !== 'chapters' || published.collection_id !== collection.collection_id)) {
        throw new Error('整册发布结果暂未确认，请重试');
      }
      this.publishKey = '';
      const current = Object.assign({}, collection, published, { items: collection.items, cover_item_index: collection.cover_item_index },
        chapters ? { cover: collection.cover } : {});
      const notice = '已发布 V' + published.version;
      this.setData({ current, preview: null, busy: false, notice });
      if (this.data.editorMode === 'preview') {
        const collections = this.data.collections.map(item => item.collection_id === current.collection_id ? collectionSummary(current) : item);
        this.setData({ collections });
        this.rebuildCollectionTree();
        return this.leaveEditor({ refresh: true, notice });
      }
      await this.refreshList(epoch);
    } catch (error) {
      if (!active()) return;
      if (chapters && [400, 404, 409].includes(error.statusCode)) {
        this.publishKey = '';
        this.setData({ busy: false });
        return this.leaveEditor({ refresh: true, error: error.message || '章节已变更，请重新预览' });
      }
      const unavailable = unavailableSourceKeys(error, input.items);
      if (unavailable.size && signature === JSON.stringify(this.draftInput())) {
        const removed = this.pruneSelectedSources(unavailable);
        this.setData({ busy: false });
        // Publish requires confirmation of the revised set of works.
        return this.refreshPublishPreview(removed);
      }
      this.mutationError(error, unavailable, '发布失败');
    }
  },
  async refreshList(epoch, settlePatch = {}, drag = null) {
    try {
      const page = await this.listAllCollections();
      if (!this.currentRequest(epoch)) return;
      const collections = this.folderSummaries(page.items || []);
      // 目录与拖拽写入的收尾放在同一次更新里落地，列表不会先回到旧位置再跳到新位置。
      this.setData({ collections, nextCursor: '', ...this.directoryStateFor(collections), ...settlePatch }, () => this.hydrateDirectoryCovers());
      this.refreshGestureHint();
    } catch (error) {
      if (this.currentRequest(epoch) && !this.authorizationFailure(error)) this.setData({ error: error.message || '合集加载失败' });
    } finally {
      this.finishCollectionDrag(drag);
    }
  },
  // The row menu keeps the historical card actions and never grows past the native sheet limit.
  collectionRowActions(collection) {
    const version = Number(collection.version) || 0;
    const hierarchy = collectionHierarchy(this.data.collections);
    const actions = collection.status === 'revoked'
      ? ['恢复为草稿', '解散合集']
      : ['重命名', '移动到', '解散合集'];
    if (collection.status !== 'revoked' && hierarchy.canCreate(collection)) actions.push('新建子合集');
    if (collection.status !== 'revoked' && version > 0) actions.push('查看已发卡片');
    // wx.showActionSheet shows at most six rows, so the list above is capped instead of scrolling.
    return actions.slice(0, 6);
  },
  openCollectionMore(event) {
    if (this.data.busy || this.data.pendingItem || this.drag || this.dragWrite) return;
    const id = String(event.currentTarget?.dataset?.id || '');
    const collection = this.data.collections.find(item => item.collection_id === id);
    if (!collection || collection.status === 'deleted') return;
    const epoch = this.epoch;
    const actions = this.collectionRowActions(collection);
    if (!actions.length) return;
    wx.showActionSheet({
      itemList: actions,
      success: result => {
        if (!this.currentRequest(epoch) || this.data.busy) return;
        const current = this.data.collections.find(item => item.collection_id === id);
        if (!current || current.revision !== collection.revision || current.status !== collection.status) return;
        const action = actions[result.tapIndex];
        const target = { currentTarget: { dataset: { id } } };
        if (action === '恢复为草稿') this.restoreCollection(target);
        else if (action === '重命名') this.renameCollection(current);
        else if (action === '移动到') this.moveCollection(current);
        else if (action === '解散合集') this.confirmDissolve(current);
        else if (action === '新建子合集') this.openQuickCreate({ currentTarget: { dataset: { parent: id } } });
        else if (action === '查看已发卡片') this.openReader({ currentTarget: { dataset: { id, version: Number(current.version) } } });
      },
    });
  },
  // A right swipe on the row body is the only gesture that opens the text actions. Taps, vertical
  // scrolls, left swipes, short jitter and long-press drags keep their own behaviour.
  startCollectionSwipe(event) {
    const touch = event.touches?.length === 1 && event.touches[0];
    this._collectionSwipe = touch && this.currentRequest(this.epoch)
      ? { id: String(event.currentTarget.dataset.id || ''), touchID: touch.identifier, x: touch.clientX, y: touch.clientY } : null;
  },
  cancelCollectionSwipe() { this._collectionSwipe = null; },
  endCollectionSwipe(event) {
    const start = this._collectionSwipe;
    this.cancelCollectionSwipe();
    const id = String(event.currentTarget?.dataset?.id || '');
    const touch = start && event.changedTouches?.find(item => item.identifier === start.touchID);
    if (!touch || start.id !== id || !this.currentRequest(this.epoch)) return;
    if (this.drag || this.data.dragID || (this.lastDrop?.id === id && Date.now() - this.lastDrop.time < 400)) return;
    const horizontal = touch.clientX - start.x;
    if (horizontal < 40 || horizontal < Math.abs(touch.clientY - start.y) * 1.5) return;
    // The trailing tap of this gesture belongs to the menu, never to the row itself.
    this._collectionSwipeTap = { id, until: Date.now() + 400 };
    if (this.data.pendingItem || this.data.busy) return;
    this.openCollectionMore({ currentTarget: { dataset: { id } } });
    this.dismissGestureHint();
  },
  // The right swipe has no visual affordance, so a one-time hint carries the discovery.
  // Using the gesture or tapping the hint's close retires it for the account's device.
  gestureHintVisible() {
    if (String(wx.getStorageSync('collection_gesture_hint') || '') === 'dismissed') return false;
    return !this.data.dragID && this.data.collectionTab !== 'others' && !this.data.pendingItem &&
      !this.data.editing && !this.data.managing && (this.data.directoryRows || []).length > 0;
  },
  refreshGestureHint() { this.setData({ gestureHint: this.gestureHintVisible() }); },
  dismissGestureHint() {
    try { wx.setStorageSync('collection_gesture_hint', 'dismissed'); } catch (_) { /* 存储不可用时仅本次隐藏 */ }
    this.setData({ gestureHint: false });
  },
  startCollectionDrag(event) {
    const id = event.currentTarget.dataset.id;
    const point = event.touches?.[0] || event.changedTouches?.[0];
    const source = this.data.collections.find(row => row.collection_id === id);
    // A long press owns the gesture: it must never end in the swipe menu.
    this.cancelCollectionSwipe();
    if (!point || !source || source.status === 'revoked' || this.data.busy || this.data.pendingItem || this.drag || this.dragWrite) return;
    if (this.data.collectionSortIndex === 1) {
      wx.showToast({ title: '切回手动顺序可拖动', icon: 'none' });
      return;
    }
    const height = wx.getWindowInfo ? wx.getWindowInfo().windowHeight : wx.getSystemInfoSync().windowHeight;
    this.drag = { source, epoch: this.epoch, point, height, rects: [], scroll: 0, hierarchy: collectionHierarchy(this.data.collections) };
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
    const target = onRoot ? { id: '', mode: 'root' } : onTray ? null : dropAt(this.data.collections, drag.source, drag.rects, point, drag.hierarchy);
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
    if (!drag.moved || !target || this.data.busy || this.data.denied || this.data.loginRequired || !this.currentRequest(drag.epoch)) {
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
    if (this.data.busy) return;
    const epoch = this.epoch;
    this.setData({ busy: true, error: '', notice: '', ...(drag ? { dragWrite: true } : {}) });
    try {
      const collection = await api.getCollection(summary.collection_id);
      if (!this.currentRequest(epoch)) return;
      if (changes.parent_id !== undefined && (String(collection.parent_id || '') !== String(summary.parent_id || '') || Number(collection.revision) !== Number(summary.revision))) {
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
        // 拖拽落位：新位置与收尾提示在同一次更新里落地，拖动样式随之一并释放。
        const releasePatch = this.releaseCollectionDrag(drag);
        await this.refreshList(epoch, { busy: false, notice, ...releasePatch }, drag);
      } else {
        await this.refreshList(epoch);
        if (this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === summary.collection_id) {
          this.setData({ busy: false });
          await this.reloadManagement();
        }
        if (this.currentRequest(epoch)) this.setData({ notice });
      }
    } catch (error) {
      if (!this.currentRequest(epoch)) return;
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
    const hierarchy = collectionHierarchy(this.data.collections);
    const currentParentID = String(current.parent_id || '');
    const targets = this.data.collections.filter(item => hierarchy.canMove(current, item)).sort(newestCreated).map(item => {
      const path = hierarchy.paths.get(item.collection_id).map(folder => folder.title).join(' / ');
      return { key: item.collection_id, id: item.collection_id, title: item.title,
        description: path + ' · ' + collectionCounts(item).count_label };
    });
    if (hierarchy.canMove(current, null)) targets.unshift({ key: 'root', id: '', title: '根级', description: '作为主合集显示' });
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
    const target = targetID ? this.data.collections.find(item => item.collection_id === targetID) : null;
    if ((targetID && !target) || !collectionHierarchy(this.data.collections).canMove(source, target)) {
      this.closeMoveCollectionPicker();
      wx.showToast({ title: '目标位置已变更，请重新选择', icon: 'none' });
      return;
    }
    this.closeMoveCollectionPicker();
    this.changeCollection(source, { parent_id: targetID }, targetID ? '已移动为子合集' : '已移动到根级');
  },
  async reorderCollection(collection, direction, targetID, drag = null) {
    if (this.data.busy) return;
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
      if (!this.currentRequest(epoch)) return;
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
    const content = childCount ? '解散后，' + childCount + ' 个直属子合集将提升一级，原作品仍保留。' : '解散后已发出的合集将不可访问，原作品仍保留。';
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
  async restoreCollection(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const source = this.data.collections.find(row => row.collection_id === id);
    const epoch = this.epoch;
    if (!source || source.status !== 'revoked' || this.data.busy || this.data.denied || this.data.loginRequired || this.authorizationRecheck || !this.currentRequest(epoch)) return;
    const identity = JSON.stringify([this.account, id, source.revision]);
    if (this._restoreAttempt?.identity !== identity) this._restoreAttempt = { identity, key: api.mutationKey('collection-restore') };
    this.setData({ busy: true, error: '', notice: '' });
    let restored;
    try {
      restored = await api.restoreCollection(id, source.revision, this._restoreAttempt.key);
      if (!this.currentRequest(epoch)) return;
      if (restored.collection_id !== id || restored.status !== 'draft') throw new Error('恢复结果暂未确认，请重试');
      this._restoreAttempt = null;
      const collections = this.data.collections.map(row => row.collection_id === id ? collectionSummary(restored) : row);
      const target = managementTarget(restored, collectionHierarchy(collections));
      this.setData({ collections, busy: false, ...(this.data.managementCollection?.collection_id === id ? { managementCollection: restored, managementPublishTarget: target } : {}) });
      this.rebuildCollectionTree();
      await this.openEditorByID(id, epoch);
      if (this.currentRequest(epoch) && this.data.current?.collection_id === id) {
        this.setData({ notice: '已恢复为草稿。核对作品后可重新开启团队共享。' });
      }
    } catch (error) {
      if (!this.currentRequest(epoch) || this.authorizationFailure(error)) return;
      this.setData({ busy: false, error: error.message || '恢复失败，请重试' });
      if (error.statusCode === 409) {
        try {
          await this.refreshList(epoch);
          if (this.currentRequest(epoch) && this.data.managementCollection?.collection_id === id) await this.openManagement(event);
        } catch (refreshError) {
          if (this.currentRequest(epoch)) this.setData({ error: refreshError.message || '刷新合集失败，请重试' });
        }
      }
    }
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
    if (this.data.busy || this.data.filingWork || this.drag || this.dragWrite) return;
    const parentID = String(event.currentTarget?.dataset?.parent || '');
    const parent = parentID && this.data.collections.find(item => item.collection_id === parentID);
    if (parentID && !collectionHierarchy(this.data.collections).canCreate(parent)) { this.setData({ error: '该主合集已不可用，不能新建子合集' }); return; }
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
    if (this.data.quickParentID && !collectionHierarchy(this.data.collections).canCreate(parent)) { this.setData({ quickBusy: false, error: '该主合集已不可用，不能新建子合集' }); return; }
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
      const saved = await api.saveCollection({ title, owner_id: owner, parent_id: parentID, items: [], idempotency_key: this.quickCreateAttempt.key }, '');
      if (!this.currentRequest(epoch)) return;
      this.quickCreateAttempt = null;
      if (parentID && !this.data.expandedCollectionIDs.includes(parentID)) this.setData({ expandedCollectionIDs: this.data.expandedCollectionIDs.concat(parentID) });
      this.setData({ quickCreateOpen: false, quickTitle: '', quickParentID: '', quickParentTitle: '', quickBusy: false, notice: parentID ? '子合集已创建' : '合集已创建' });
      if (saved?.collection_id && !this.data.pendingItem && !this.data.editing && !this.data.managing) {
        const collections = [collectionSummary(saved)].concat(this.data.collections.filter(row => row.collection_id !== saved.collection_id));
        this.setData({ collections });
        this.rebuildCollectionTree();
        this._detailTrail = (collectionHierarchy(collections).paths.get(parentID) || []).map(row => row.collection_id);
        return this.openManagement({ currentTarget: { dataset: { id: saved.collection_id } } }, saved);
      }
      await this.refreshList(epoch);
      if (parentID && this.currentRequest(epoch) && this.data.editing && this.data.current?.collection_id === parentID) {
        this.setData({ workTargets: this.fileTargets(this.data.current) });
      }
      if (parentID && this.currentRequest(epoch) && this.data.managing && this.data.managementPublishTarget?.id === parentID) {
        await this.reloadManagement();
      }
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ quickBusy: false, error: error.message || '创建失败' }); }
  },
  async openChildFolder(event) {
    if (!this.data.managing || this.data.busy || this._workDrag) return;
    const parent = this.data.managementCollection;
    if (!parent) return;
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.data.managementFolderRows.some(row => row.collection_id === id)) return;
    const trail = this._detailTrail || [];
    await this.openManagement(event);
    if (this.data.managementCollection?.collection_id === id) this._detailTrail = trail.concat(parent.collection_id);
  },
  async openManagement(event, created, options = {}) {
    const id = String(event.currentTarget.dataset.id || '');
    const quiet = options.quiet === true;
    if (!id || (this.data.busy && !quiet)) return;
    const epoch = this.epoch;
    // Each detail read owns a generation: a foreground refresh that resolves late must never
    // replace the folder the user opened while it was still in flight.
    const generation = this._managementGeneration = (this._managementGeneration || 0) + 1;
    const active = () => this.currentRequest(epoch) && generation === this._managementGeneration;
    if (!quiet) this.setData({ busy: true, error: '' });
    try {
      const collection = created || await api.getCollection(id);
      if (!active()) return;
      if (collection.collection_id !== id) throw new Error('合集读取结果已变更，请重试');
      // Older APIs return only the exact version references. Deduplicate the overview without modifying them.
      const seen = new Set();
      const aggregateItems = collection.aggregate_items || (collection.items || []).filter(item => {
        if (seen.has(item.content_id)) return false;
        seen.add(item.content_id);
        return true;
      });
      const items = this.deferredItems(aggregateItems, true);
      this.stopWorkPreviews();
      this.cancelWorkDrag();
      const managementCollection = { ...collection, aggregate_items: aggregateItems, total_count: archivedCount({ ...collection, aggregate_items: aggregateItems }) };
      const managementChildren = this.data.collections.filter(item => item.parent_id === collection.collection_id).sort(newestCreated).map(item => ({ ...item, ...collectionCounts(item) }));
      const hierarchy = collectionHierarchy(this.data.collections.slice().sort(newestCreated));
      const managementScopes = [{ id: 'all', label: '全部笔记' }, { id: 'direct', label: '本级笔记' }];
      for (const path of hierarchy.paths.values()) {
        const at = path.findIndex(row => row.collection_id === id);
        if (at >= 0 && at < path.length - 1) {
          const folder = path[path.length - 1];
          managementScopes.push({ id: folder.collection_id, label: path.slice(at + 1).map(row => row.title).join(' / ') });
        }
      }
      this.setData({ managing: true, editing: false, workPicker: null, managementCollection, managementChildren, managementFolderRows: managementChildren, managementScopes, managementPublishTarget: managementTarget(collection, hierarchy), managementScopeIndex: 0, managementFilter: 'all', managementSearch: '', managementSourceItems: items, managementItems: items, ...(quiet ? {} : { busy: false }),
        workTargets: this.fileTargets(collection), canCreateChild: hierarchy.canCreate(collection) });
      this._scopeCollection = null;
      this.hydrateItems('managementItems', items, () => active() && this.data.managing && this.data.managementCollection?.collection_id === id);
    } catch (error) { if (active()) this.setData({ ...(quiet ? {} : { busy: false }), error: error.message || '合集不可访问' }); }
  },
  async reloadManagement(options = {}) {
    const { managementCollection, managementFilter } = this.data;
    if (!managementCollection) return;
    const epoch = this.epoch;
    await this.openManagement({ currentTarget: { dataset: { id: managementCollection.collection_id } } }, undefined, options);
    if (this.currentRequest(epoch) && this.data.managing && !this.data.error && managementFilter !== 'all') {
      await this.selectManagementFilter({ currentTarget: { dataset: { id: managementFilter } } });
    }
  },
  openCollection(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (this.drag || this.dragWrite || this.data.busy || (this.lastDrop?.id === id && Date.now() - this.lastDrop.time < 400)) return;
    // The tap that trails a right swipe already opened the row menu; it must not open the detail too.
    if (this._collectionSwipeTap?.id === id && Date.now() < this._collectionSwipeTap.until) return;
    this._detailTrail = [];
    return this.data.pendingItem ? this.openEditor(event) : this.openManagement(event);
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
  fileTargets(folder) {
    if (!folder || folder.status === 'revoked') return [];
    return this.data.collections.filter(row => row.parent_id === folder.collection_id && row.owner_id === folder.owner_id &&
      row.status !== 'revoked' && row.status !== 'deleted').sort(newestCreated).map(row => ({ ...row, ...collectionCounts(row) }));
  },
  fileLocations(item) {
    const current = this.data.editing ? this.data.current : this.data.managementCollection;
    if (!current || current.status === 'revoked' || item.available === false) return [];
    if (this.data.editing || this.data.managementFilter === 'direct') return [current];
    if (this.data.managementFilter !== 'all') {
      const scope = this._scopeCollection;
      return scope && scope.collection_id === this.data.managementFilter && scope.status !== 'revoked' ? [scope] : [];
    }
    const key = sourceKey(item);
    const ids = new Set(this._memberships?.get(key) || []);
    // This detail may be newer than the directory summary for its own direct contents.
    ids.delete(current.collection_id);
    if ((current.items || []).some(row => sourceKey(row) === key)) ids.add(current.collection_id);
    const hierarchy = collectionHierarchy(this.data.collections);
    return Array.from(ids).flatMap(id => {
      if (id === current.collection_id) return [current];
      const path = hierarchy.paths.get(id);
      if (!path?.some(row => row.collection_id === current.collection_id)) return [];
      const folder = path[path.length - 1];
      return folder.status === 'revoked' ? [] : [folder];
    });
  },
  workLocationChoices(item) {
    const locations = this.fileLocations(item);
    if (!locations.length) {
      wx.showToast({ title: '请先打开作品所属的合集', icon: 'none' });
      return null;
    }
    if (locations.length > 1) {
      const hierarchy = collectionHierarchy(this.data.collections.slice().sort(newestCreated));
      const rows = locations.map(folder => ({ collection_id: folder.collection_id,
        title: (hierarchy.paths.get(folder.collection_id) || [folder]).map(row => row.title).join(' / ') }));
      this.setData({ workPicker: { stage: 'source', key: sourceKey(item), title: item.title, rows } });
      return null;
    }
    const source = locations[0];
    const targets = this.fileTargets(source);
    if (!targets.length) { wx.showToast({ title: '该作品所在的合集没有可用子合集', icon: 'none' }); return null; }
    return { source, targets };
  },
  chooseWorkFolder(event) {
    const key = event.currentTarget.dataset.key;
    const item = this.workByKey(key);
    if (!item || item.available === false || this.data.busy || this.data.filingWork) return;
    const choice = this.workLocationChoices(item);
    if (choice) this.setData({ workPicker: { stage: 'target', key, title: item.title, sourceID: choice.source.collection_id,
      rows: choice.targets.map(folder => ({ collection_id: folder.collection_id, title: folder.title, revision: folder.revision })) } });
  },
  closeWorkPicker() { this.setData({ workPicker: null }); },
  async pickWorkLocation(event) {
    const picker = this.data.workPicker;
    if (!picker || this.data.busy || this.data.filingWork) return;
    const id = String(event.currentTarget.dataset.id || '');
    const row = picker.rows.find(option => option.collection_id === id);
    if (!row) return;
    const item = this.workByKey(picker.key);
    this.closeWorkPicker();
    if (!item) return;
    const sources = this.fileLocations(item);
    if (picker.stage === 'source') {
      if (!sources.some(folder => folder.collection_id === id)) return;
      const scope = id === this.data.managementCollection?.collection_id ? 'direct' : id;
      await this.selectManagementFilter({ currentTarget: { dataset: { id: scope } } });
      if (this.data.managing && this.data.managementFilter === scope) this.chooseWorkFolder({ currentTarget: { dataset: { key: picker.key } } });
      return;
    }
    if (sources.length === 1 && sources[0].collection_id === picker.sourceID) return this.fileWork(item, id, sources[0], row);
  },
  workByKey(key) {
    const rows = this.data.editing ? this.data.selectedItems : this.data.managementItems;
    return rows.find(item => sourceKey(item) === key);
  },
  startWorkDrag(event) {
    const key = event.currentTarget.dataset.key;
    const item = this.workByKey(key);
    if (!item || item.available === false || this.data.busy || this.data.filingWork || this._workDrag || this.data.workPicker) return;
    const choice = this.workLocationChoices(item);
    if (!choice) { this._lastWorkDrag = { key, time: Date.now() }; return; }
    const { source, targets } = choice;
    const drag = this._workDrag = { key, source, item, epoch: this.epoch, rects: [], targets,
      start: event.touches?.[0], moved: false };
    this.setData({ workDragKey: key, workDragTitle: item.title || '作品', workDragTargets: targets, workTargetID: '' }, () => {
      if (!wx.createSelectorQuery || this._workDrag !== drag) return;
      wx.createSelectorQuery().in(this).selectAll('.work-drop').boundingClientRect(rects => {
        if (this._workDrag === drag) drag.rects = rects || [];
      }).exec();
    });
  },
  workDropTarget(drag, point) {
    if (!point) return '';
    const boxes = drag.rects.filter(box => drag.targets.some(row => row.collection_id === box.dataset.id) && point.clientY >= box.top && point.clientY <= box.bottom &&
      point.clientX >= box.left && point.clientX <= box.right);
    return boxes.length ? boxes[boxes.length - 1].dataset.id : '';
  },
  moveWorkDrag(event) {
    const drag = this._workDrag, point = event.touches?.[0];
    if (!drag || !point) return;
    if (!drag.start || Math.max(Math.abs(point.clientX - drag.start.clientX), Math.abs(point.clientY - drag.start.clientY)) >= 8) drag.moved = true;
    const id = this.workDropTarget(drag, point);
    if (id !== this.data.workTargetID) this.setData({ workTargetID: id });
  },
  endWorkDrag(event) {
    const drag = this._workDrag;
    if (!drag) return;
    const id = this.workDropTarget(drag, event.changedTouches?.[0]);
    this.cancelWorkDrag();
    if (drag.moved && id && this.currentRequest(drag.epoch)) return this.fileWork(drag.item, id, drag.source, drag.targets.find(row => row.collection_id === id));
  },
  cancelWorkDrag() {
    if (!this._workDrag) return;
    this._lastWorkDrag = { key: this._workDrag.key, time: Date.now() };
    this._workDrag = null;
    this.setData({ workDragKey: '', workDragTitle: '', workDragTargets: [], workTargetID: '' });
  },
  async fileWork(item, targetID, source, shownTarget) {
    const editing = this.data.editing;
    const current = editing ? this.data.current : this.data.managementCollection;
    const epoch = this.epoch, filter = this.data.managementFilter;
    const active = () => this.currentRequest(epoch) && (editing ? this.data.editing && this.data.current : this.data.managing && this.data.managementCollection)?.collection_id === current.collection_id;
    if (!current || !source || this._filing || this.data.busy || !active() || item.available === false) return;
    const target = this.fileTargets(source).find(row => row.collection_id === targetID);
    if (!target || target.owner_id !== source.owner_id || source.status === 'revoked' ||
        shownTarget && shownTarget.revision !== target.revision) {
      this.setData({ error: '文件夹已变更，请重新选择' }); return;
    }
    if (targetID === source.collection_id) { wx.showToast({ title: '作品已在这个合集', icon: 'none' }); return; }
    const operation = this._filing = {};
    this.setData({ filingWork: true });
    try {
      if (editing && this.data.dirty) {
        const save = await new Promise(resolve => wx.showModal({ title: '保存后移动作品？',
          content: '先保存当前编辑，再将作品移入「' + target.title + '」。', confirmText: '保存移动', success: reply => resolve(reply.confirm), fail: () => resolve(false) }));
        if (!save || !active()) return;
        const result = await this.persistDraft();
        if (!active() || !result || this.data.dirty) return;
        source = result.saved;
        if (!(source.items || []).some(row => sourceKey(row) === sourceKey(item))) return;
      }
      this.setData({ busy: true, error: '', notice: '' });
      await api.moveCollectionItem(source.collection_id, { expected_revision: source.revision, target_id: targetID,
        target_revision: target.revision, content_id: item.content_id, content_version: Number(item.content_version || 0) });
      if (!active()) return;
      const message = '已移入「' + target.title + '」';
      try { await this.refreshList(epoch); }
      catch (refreshError) {
        if (active()) this.setData({ error: message + '，刷新目录失败，请重新打开合集', busy: false });
        return;
      }
      if (!active()) return;
      this.setData({ busy: false });
      if (editing) await this.openEditorByID(current.collection_id, epoch, this.data.editorMode);
      else {
        await this.openManagement({ currentTarget: { dataset: { id: current.collection_id } } });
        if (active() && filter !== 'all') await this.selectManagementFilter({ currentTarget: { dataset: { id: filter } } });
      }
      if (active()) this.setData({ notice: message });
    } catch (error) {
      if (!active()) return;
      this.setData({ busy: false, error: error.message || '移动失败，请重试' });
      if (error.statusCode === 409) {
        try {
          await this.refreshList(epoch);
          if (!active()) return;
          if (editing) await this.openEditorByID(current.collection_id, epoch, this.data.editorMode);
          else await this.openManagement({ currentTarget: { dataset: { id: current.collection_id } } });
          if (active()) this.setData({ error: '合集已更新，请核对后重新移动' });
        } catch (refreshError) {
          if (active()) this.setData({ error: refreshError.message || '刷新失败，请重试' });
        }
      }
    } finally {
      if (this._filing === operation) {
        this._filing = null;
        if (this.currentRequest(epoch)) this.setData({ filingWork: false, busy: false });
      }
    }
  },
  openManagementItem(event) {
    const key = String(event.currentTarget.dataset.key || '');
    if (this.data.workPicker || this._workDrag || (this._lastWorkDrag?.key === key && Date.now() - this._lastWorkDrag.time < 450)) return;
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
    if (!this.data.managing || !current || this.data.busy) return;
    this.cancelWorkDrag();
    if (id === 'all' || id === 'direct') {
      this._scopeCollection = null;
      const items = this.deferredItems(id === 'all' ? (current.aggregate_items || current.items) : current.items, true);
      const hierarchy = collectionHierarchy(this.data.collections.slice().sort(newestCreated));
      this.setData({ workPicker: null, managementFolderRows: this.data.managementChildren, workTargets: this.fileTargets(current), canCreateChild: hierarchy.canCreate(current), managementFilter: id, managementPublishTarget: managementTarget(current, hierarchy), managementScopeIndex: Math.max(0, this.data.managementScopes.findIndex(scope => scope.id === id)) });
      this.setManagementItems(items);
      this.hydrateItems('managementItems', items, () => this.data.managing && this.data.managementCollection?.collection_id === current.collection_id);
      return;
    }
    const index = this.data.managementScopes.findIndex(scope => scope.id === id);
    if (index < 0) return;
    const epoch = this.epoch;
    this._scopeCollection = null;
    this.setData({ busy: true, error: '', workPicker: null, managementFilter: id, managementScopeIndex: index,
      managementPublishTarget: { id, title: this.data.managementScopes[index].label, count: 0 },
      managementSourceItems: [], managementItems: [], managementFolderRows: [], workTargets: [], canCreateChild: false });
    try {
      const collection = await api.getCollection(id);
      if (!this.currentRequest(epoch) || this.data.managementCollection?.collection_id !== current.collection_id) return;
      if (collection.collection_id !== id) throw new Error('子合集读取结果已变更，请重试');
      this._scopeCollection = collection;
      const items = this.deferredItems(collection.items, true);
      const hierarchy = collectionHierarchy(this.data.collections.slice().sort(newestCreated));
      this.setData({ managementPublishTarget: managementTarget(collection, hierarchy), managementFolderRows: (hierarchy.children.get(id) || []).map(row => ({ ...row, ...collectionCounts(row) })),
        workTargets: this.fileTargets(collection), canCreateChild: hierarchy.canCreate(collection), busy: false });
      this.setManagementItems(items);
      this.hydrateItems('managementItems', items, () => this.currentRequest(epoch) && this.data.managing && this.data.managementCollection?.collection_id === current.collection_id);
    } catch (error) { if (this.currentRequest(epoch)) this.setData({ busy: false, error: error.message || '子合集不可访问' }); }
  },
  openManagedEditor(mode) {
    const target = this.data.managementPublishTarget;
    if (!this.data.managing || this.data.busy || this.data.filingWork || this.data.workPicker || this._workDrag ||
        !target?.status || target.status === 'revoked') return;
    return this.openEditorByID(target.id, this.epoch, mode);
  },
  editManagedCollection() { return this.openManagedEditor('edit'); },
  addManagedContent() { return this.openManagedEditor('add'); },
  shareManagedPublished() {
    const target = this.data.managementPublishTarget;
    if (!this.data.managing || this.data.busy || this.data.filingWork || !target?.publishedVersion) return;
    this.openReader({ currentTarget: { dataset: { id: target.id, version: target.publishedVersion } } });
  },
  openCollectionVisits() {
    const target = this.data.managementPublishTarget;
    if (!this.data.managing || this.data.busy || !target?.lastVersion) return;
    const version = target.publishedVersion ? '&collection_version=' + target.publishedVersion : '';
    wx.navigateTo({ url: '/pages/sharevisits/sharevisits?tab=materials&collection_id=' +
      encodeURIComponent(target.id) + version + '&title=' + encodeURIComponent(target.title) });
  },
  choosePublishScope() {
    const target = this.data.managementPublishTarget;
    if (!this.data.managing || this.data.busy || !target?.status || target.status === 'revoked') return;
    if (!target.chapterOptions.length) return this.previewManagedCollection();
    this.setData({ publishRangeOpen: true, selectedChapterIDs: [], error: '' });
  },
  closePublishScope() {
    this.setData({ publishRangeOpen: false, selectedChapterIDs: [] });
  },
  selectPublishChapters(event) {
    if (!this.data.publishRangeOpen) return;
    const checked = new Set(event.detail.value || []);
    const selectedChapterIDs = this.data.managementPublishTarget.chapterOptions.filter(row => checked.has(row.id)).map(row => row.id);
    this.setData({ selectedChapterIDs });
  },
  async previewManagedCollection() {
    if (!this.data.managementPublishTarget?.count) return;
    this.closePublishScope();
    const epoch = this.epoch;
    const opened = await this.openManagedEditor('preview');
    if (!opened || !this.currentRequest(epoch) || this.data.editorMode !== 'preview' || this.data.current?.collection_id !== opened.collection_id) return;
    return this.refreshPublishPreview();
  },
  async previewSelectedChapters() {
    if (!this.data.publishRangeOpen || !this.data.selectedChapterIDs.length) return;
    const ids = this.data.selectedChapterIDs.slice(), epoch = this.epoch;
    this.closePublishScope();
    const folder = await this.openManagedEditor('preview');
    if (!folder || !this.currentRequest(epoch) || this.data.editorMode !== 'preview') return;
    const active = this.editorRequest();
    this.setData({ busy: true, error: '' });
    try {
      const preview = await api.previewCollectionChapters(folder.collection_id, folder.revision, ids);
      if (!active()) return;
      const grouped = preview.chapters;
      if (preview.layout !== 'chapters' || preview.collection?.collection_id !== folder.collection_id ||
          !preview.preview_token || !Array.isArray(grouped) || grouped.length !== ids.length) {
        throw new Error('未取得当前整册的发布预览，请重试');
      }
      const [collection] = await this.resolveCovers([preview.collection]);
      if (!active()) return;
      const titles = new Map(grouped.map(chapter => [chapter.start, chapter.title]));
      const items = this.deferredItems(preview.collection.items).map((item, index) => ({
        ...item, source_key: item.source_key + ':' + index, chapterTitle: titles.get(index) || '',
      }));
      this._previewSignature = JSON.stringify(this.draftInput());
      const shown = { ...preview, collection: { ...collection, items } };
      this.setData({ preview: shown, busy: false, notice: '' });
      this.hydrateItems('preview.collection.items', items, () => active() && this.data.preview === shown);
    } catch (error) {
      if (!active()) return;
      this.setData({ busy: false });
      return this.leaveEditor({ refresh: true, error: error.message || '整册预览失败，请重试' });
    }
  },
  async refreshPublishPreview(removed = 0) {
    const epoch = this.epoch;
    await this.previewDraft(removed);
    if (this.currentRequest(epoch) && this.data.editorMode === 'preview' && !this.data.preview && !this.data.busy) {
      return this.leaveEditor({ refresh: true, error: this.data.error, notice: this.data.notice });
    }
  },
  openTagManager() {
    if (this.drag || this.dragWrite) return;
    this.setData({ tagManagerOpen: true });
  },
  closeTagManager() { this.setData({ tagManagerOpen: false }); },
  organizationRejected(event) {
    // 标签管理面板里的接口被登录或授权拒绝：收起面板，交回同一门控（清掉已缓存内容）。
    const detail = (event && event.detail) || {};
    this.closeTagManager();
    this.authorizationFailure({ statusCode: Number(detail.statusCode) || 403, message: String(detail.message || '') });
  },
  completeTagManager() { this.setData({ tagManagerOpen: false, notice: '标签已更新' }); },
  goContentWorkbench() {
    if (this.drag || this.dragWrite) return;
    wx.redirectTo({ url: '/pages/contentworkbench/contentworkbench', fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) });
  },
  goAssetLibrary() {
    if (this.drag || this.dragWrite) return;
    wx.redirectTo({ url: '/pages/nativereferences/nativereferences', fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) });
  },
  retry() { return this.onShow(); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
});
export {};
