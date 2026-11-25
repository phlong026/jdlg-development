// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');

const NATIVE_IMPORT_HINT = '这是微信小程序分享链接，当前暂不能直接提取原生短链。若为本站作品，请先在微信中打开作品，再通过“更多 → 创建副本”保存到内容创作（需管理权限）。';
function importLinkKind(text) {
  if (/#小程序:\/\/|weixin:\/\/|https?:\/\/(?:wxaurl\.cn|wxmpurl\.cn)\//i.test(text)) return 'native';
  return /https?:\/\/[^\s/?#]+\/share\/s\//i.test(text) ? 'own' : 'external';
}

const DEFAULT_SORT = 'created_at';
const SORT_OPTIONS = [
  { key: DEFAULT_SORT, label: '创建时间' },
  { key: 'page_views', label: '查看次数' },
  { key: 'collection', label: '按合集' },
];
const pendingImport = status => status === 'queued' || status === 'resolving' || status === 'downloading';
const statusText = status => ({ queued: '等待处理', resolving: '正在解析', downloading: '正在保存素材', ready: '草稿已生成', failed: '导入失败', uncertain: '结果待人工核对', blocked: '需要处理后重试' }[status] || '状态未知');
const platformText = platform => ({ wechat_article: '微信公众号', douyin: '抖音', xiaohongshu: '小红书', kuaishou: '快手', channels: '视频号' }[platform] || platform || '待识别');
const errorText = code => ({
  browser_required: '公众号文内视频采集服务尚未配置', requires_login: '视频号登录状态已失效', verification_required: '来源平台要求人工验证',
  rate_limited: '来源平台请求频繁，请稍后重试', unsupported_encryption: '该视频暂不支持安全导入', unsupported_embed: '正文含暂不支持的嵌入内容',
  media_source_expired: '媒体临时地址已失效或无法访问，可重新发起导入', unsupported_video: '该文章的视频格式暂不支持', article_too_large: '文章超出当前导入容量，请分篇处理', capture_timeout: '视频采集超时，可稍后重试', capture_failed: '视频采集失败，可稍后重试', risk_control: '来源平台要求人工验证，请联系管理员',
  provider_not_configured: '该平台解析服务尚未配置', article_fetch_failed: '公众号文章暂时无法读取，请稍后重试', article_body_missing: '未取得文章正文，请更新完整文章链接或手动补充正文', invalid_link: '分享链接无法识别',
  private_storage_required: '素材存储私有访问验证未通过，请联系管理员', invalid_xhs_response: '公开页面未返回完整图文，请更新完整分享链接或手动上传素材', xhs_unknown_source: '该小红书内容类型暂不支持', xhs_gallery_incomplete: '图集中的图片未完整取得，请更新链接或手动上传', xhs_page_fetch_failed: '小红书页面暂时无法读取，请稍后重试',
  invalid_media: '素材文件格式校验未通过', invalid_document: '导入内容结构无法识别', invalid_draft: '导入草稿未通过校验', missing_video: '未能取得完整视频', media_too_large: '素材超过当前导入大小限制',
}[code] || '请稍后重试或联系管理员核对');
const decorateImport = item => Object.assign({}, item, { status_text: statusText(item.status), platform_text: platformText(item.platform), error_text: item.error_code ? errorText(item.error_code) : '' });
function contentKind(item) {
  if (item.type === 'note' || item.type === 'project_note') return 'note';
  if (item.type === 'document') return 'document';
  if (item.presentation === 'gallery' || item.type === 'gallery') return 'gallery';
  if (item.presentation === 'video' || item.type === 'video') return 'video';
  return 'article';
}
function contentRow(item, previous) {
  const kind = contentKind(item);
  const date = item.created_at ? new Date(item.created_at) : null;
  const source = item.source_platform || item.platform || item.source?.platform || '';
  const cover = item.cover ? { media_id: item.cover.media_id || '', kind: item.cover.kind || '', width: Number(item.cover.width) || 0, height: Number(item.cover.height) || 0 } : null;
  // A list card does not need article bodies, documents or every media asset.
  // Keeping those in setData made a few long articles exceed the native bridge limit.
  return {
    content_id: item.content_id, title: item.title || '', type: item.type || '', presentation: item.presentation || '',
    status: item.status || 'draft', version: Number(item.version || 0), revision: Number(item.revision || 0),
    read_only: !!item.read_only, route_key: item.route_key || '', owner_id: item.owner_id || '',
    collection_id: item.collection_id || '', collection_title: item.collection_title || '', cover,
    cover_height_rpx: cover && cover.width > 0 && cover.height > 0
      ? Math.max(200, Math.min(460, Math.round(337 * cover.height / cover.width)))
      : kind === 'video' ? 220 : kind === 'document' || kind === 'note' ? 240 : 320,
    kind, kind_label: { note: '项目笔记', document: '文件', gallery: '图集笔记', video: '视频笔记', article: '文章' }[kind],
    source_label: source ? platformText(source) : '',
    status_label: { published: '已发布', revoked: '已撤回', draft: '草稿' }[item.status] || '草稿',
    action_label: item.status === 'published' && Number(item.version) > 0 ? '分享' : item.status === 'draft' ? '继续编辑' : '查看内容',
    date_label: date && !Number.isNaN(date.getTime()) ? (date.getMonth() + 1) + '月' + date.getDate() + '日' : '',
    cover_path: previous && previous.cover_path && previous.version === Number(item.version || 0) && previous.cover?.media_id === cover?.media_id ? previous.cover_path : '', cover_error: false,
    view_count: Number(item.page_views || 0),
    share_count: Number(item.share_count || 0),
    visitor_count: Number(item.identified_count || 0) + Number(item.anonymous_count || 0),
  };
}

Page({
  data: {
    view: 'studio', keyword: '', searchTerm: '', category: 'all', visibleItems: [], contentGroups: [], ownerFilter: '',
    sort: DEFAULT_SORT, sortOptions: SORT_OPTIONS,
    categories: [{ key: 'all', label: '全部' }, { key: 'gallery', label: '图集' }, { key: 'video', label: '视频' }, { key: 'article', label: '文章' }, { key: 'note', label: '项目笔记' }, { key: 'document', label: '文件' }],
    loading: true, loadingMore: false, refreshing: false, error: '', denied: false, disabled: false, loginRequired: false, hasShareVisitAccess: false,
    authorization: null, authorizationLoading: true, authorizationMessage: '',
    context: null, items: [], next_cursor: '', snapshot: null,
    importServiceEnabled: false, importEnabled: false, importCapabilityLoading: true, importCapabilityReason: '', importPlatforms: [], importURL: '', importOwner: '', importOwnerIndex: 0,
    importRights: '', importBusy: false, importError: '', importHint: '', importCreatedID: '', contentReuseEnabled: false, importExternalAvailable: false, imports: [], importPolling: false, createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false,
  },
  onLoad(options) { this.setData({ view: options && options.view === 'import' ? 'import' : 'studio' }); },
  onShow() {
    wx.hideShareMenu();
    const token = String(wx.getStorageSync('token') || '');
    this.stopImportPoll();
    this._visible = true;
    // 同一账号已成功加载过：保留已渲染列表就地静默刷新，返回本页不再整页重载闪屏。
    const quiet = !!token && token === this._token && this._loaded === true;
    this._token = token; this._epoch = (this._epoch || 0) + 1; this._morePending = false;
    if (quiet) {
      this.setData({ loginRequired: false, loading: false, error: '' });
      void this.loadShareVisitAccess(token);
      this.load(true, this._epoch, true);
      return;
    }
    this.resetPrivateState({ loginRequired: !token, loading: !!token });
    if (token) {
      void this.loadShareVisitAccess(token);
      this.load(true, this._epoch);
    }
  },
  resetPrivateState(state = {}) {
    this._loaded = false;
    this._loadedPageCount = 0;
    this._pageCursors = new Set();
    this._deletedContentIDs = new Set();
    this._morePending = false;
    this._refreshFailed = false;
    this._coverState = null;
    this._importActionActive = null;
    this._epoch = (this._epoch || 0) + 1;
    this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1;
    this.stopImportPoll();
    this.setData({
      context: null, authorization: null, authorizationLoading: false, authorizationMessage: '', items: [], visibleItems: [], contentGroups: [], next_cursor: '', snapshot: null, error: '', denied: false, disabled: false, hasShareVisitAccess: false,
      keyword: '', searchTerm: '', ownerFilter: '', category: 'all', sort: DEFAULT_SORT,
      loginRequired: false, loading: false, loadingMore: false, refreshing: false, importServiceEnabled: false, importEnabled: false, importCapabilityLoading: true, importCapabilityReason: '',
      importPlatforms: [], importURL: '', importOwner: '', importOwnerIndex: 0, importRights: '', importBusy: false,
      importError: '', importHint: '', importCreatedID: '', contentReuseEnabled: false, importExternalAvailable: false, imports: [], importPolling: false, createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false,
      ...state,
    });
  },
  onHide() { this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1; this._visible = false; this._epoch = (this._epoch || 0) + 1; this.setData({ createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false }); this.stopImportPoll(); },
  onUnload() { this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1; this._visible = false; this._epoch = (this._epoch || 0) + 1; this._importActionActive = null; this.setData({ hasShareVisitAccess: false, importBusy: false }); this.stopImportPoll(); },
  current(epoch) { return this._visible !== false && epoch === this._epoch && this._token === String(wx.getStorageSync('token') || ''); },
  onPullDownRefresh() {
    this.stopImportPoll();
    const epoch = (this._epoch || 0) + 1; this._epoch = epoch; this._morePending = false;
    void this.loadShareVisitAccess(this._token);
    this.load(true, epoch).finally(() => wx.stopPullDownRefresh());
  },
  handleAuthorizationFailure(error) {
    if (![401, 403].includes(Number(error && error.statusCode)) || this._token !== String(wx.getStorageSync('token') || '')) return false;
    this.resetPrivateState({ denied: error.statusCode === 403, loginRequired: error.statusCode === 401, authorizationMessage: error.message || '工作台授权已失效，请联系管理员。' });
    return true;
  },
  async loadShareVisitAccess(token) {
    const requestId = (this._shareAccessRequestId || 0) + 1;
    this._shareAccessRequestId = requestId;
    const current = () => this._visible && requestId === this._shareAccessRequestId && token === this._token && token === String(wx.getStorageSync('token') || '');
    if (!token || token !== String(wx.getStorageSync('token') || '')) return;
    try {
      const context = await api.mySharesContext();
      if (!current()) return;
      const hasShareVisitAccess = context?.can_view === true && Array.isArray(context?.owners) && context.owners.length > 0;
      this.setData({ hasShareVisitAccess });
    } catch (error) {
      if (!current()) return;
      console.warn('获取分享访问权限失败:', error);
      if (error.statusCode === 401 || error.statusCode === 403) this.setData({ hasShareVisitAccess: false });
    }
  },
  async load(reset, suppliedEpoch, quiet) {
    if (!this._token) this._token = String(wx.getStorageSync('token') || '');
    if (!this._token || !reset && (this._morePending || this.data.loading || this.data.refreshing || !this.data.next_cursor)) return;
    const epoch = suppliedEpoch || (reset ? (this._epoch = (this._epoch || 0) + 1) : this._epoch);
    const requestID = this._listRequestID = (this._listRequestID || 0) + 1;
    const targetPages = reset && quiet ? Math.max(1, this._loadedPageCount || 1) : 1;
    this._refreshFailed = false;
    if (!reset) this._morePending = true;
    if (reset) {
      this._morePending = false;
      this.setData({ authorizationLoading: true, authorization: null });
      this.setData(quiet
        ? { refreshing: true, loadingMore: false, error: '', denied: false, disabled: false }
        : { loading: true, loadingMore: false, refreshing: false, error: '', denied: false, disabled: false, items: [], visibleItems: [], contentGroups: [], next_cursor: '', snapshot: null });
      if (!quiet) this._loadedPageCount = 0;
    } else this.setData({ loadingMore: true, error: '' });
    try {
      let context = this.data.context;
      if (reset || !context) {
        const authorization = await api.workbenchAuthorization();
        if (!this.current(epoch)) return;
        if (!authorization.allowed) {
          this.resetPrivateState({ authorization, denied: true, authorizationMessage: authorization.message });
          return;
        }
        this.setData({ authorization });
        context = await api.workbenchContext();
      }
      if (!this.current(epoch)) return;
      if (!context.enabled || context.can_manage === false) {
        this.resetPrivateState({ disabled: !context.enabled, denied: context.can_manage === false });
        return;
      }
      const owners = context.owners || [];
      // The renewed grant does not preserve a former owner's catalog. Discard
      // those cards before a quiet refresh can reveal them under the new scope.
      const previousOwners = this.data.context && this.data.context.owners || [];
      if (reset && previousOwners.some(owner => !owners.includes(owner))) {
        this._coverState = null;
        this.setData({ context, items: [], visibleItems: [], contentGroups: [], next_cursor: '', snapshot: null,
          ownerFilter: owners.includes(this.data.ownerFilter) ? this.data.ownerFilter : '' });
      }
      this.setData({ authorizationLoading: false });
      const query = { limit: 20, sort: this.data.sort };
      if (this.data.category !== 'all') query.type = this.data.category;
      if (this.data.searchTerm) query.content_q = this.data.searchTerm;
      if (this.data.ownerFilter) query.owner = this.data.ownerFilter;
      if (!reset && this.data.next_cursor) query.cursor = this.data.next_cursor;
      if (!reset && this.data.snapshot) {
        query.as_of = this.data.snapshot.as_of;
        query.metric_version = this.data.snapshot.metric_version;
      }
      const selectedOwner = owners.includes(this.data.importOwner) ? this.data.importOwner : (owners[0] || '');
      if (this.data.view === 'import') {
        this.setData({ context, importOwner: selectedOwner, importOwnerIndex: Math.max(0, owners.indexOf(selectedOwner)), loading: false, loadingMore: false });
        this._loaded = true;
        if (reset) await this.loadImports(epoch);
        return;
      }
      const previousRows = new Map(this.data.items.map(item => [item.content_id, item]));
      const rows = reset ? [] : this.data.items.slice();
      const positions = new Map(rows.map((item, index) => [item.content_id, index]));
      const cursors = reset ? new Set() : new Set(this._pageCursors || []);
      const coverRows = [];
      let snapshot = reset ? null : this.data.snapshot;
      let nextCursor = '', pagesLoaded = 0;
      // On return, refresh the complete browsed window while old cards stay visible.
      // Each subsequent request uses the new first page's snapshot, never the old cursor.
      for (let pageIndex = 0; pageIndex < targetPages; pageIndex += 1) {
        const cursor = query.cursor || '';
        const page = await api.listContents({ ...query });
        if (!this.current(epoch)) return;
        cursors.add(cursor);
        nextCursor = page.next_cursor || '';
        if (nextCursor && cursors.has(nextCursor)) throw new Error('分页位置未更新，请重试加载');
        if (page.as_of) snapshot = { as_of: page.as_of, metric_version: page.metric_version };
        (page.items || []).forEach(item => {
          const row = contentRow(item, previousRows.get(item.content_id));
          if (positions.has(row.content_id)) rows[positions.get(row.content_id)] = row;
          else { positions.set(row.content_id, rows.length); rows.push(row); }
          coverRows.push(row);
        });
        pagesLoaded += 1;
        if (!nextCursor) break;
        query.cursor = nextCursor;
        if (snapshot) { query.as_of = snapshot.as_of; query.metric_version = snapshot.metric_version; }
      }
      // A delete may finish while this page (or a quiet refresh) is in flight.
      // Never reintroduce a successfully removed card from that older response.
      this.updateListRows('items', rows.filter(item => !this._deletedContentIDs?.has(item.content_id)));
      this.setData({
        context, next_cursor: nextCursor, snapshot,
        importOwner: selectedOwner, importOwnerIndex: Math.max(0, owners.indexOf(selectedOwner)), loading: false, loadingMore: false, refreshing: false,
      });
      this._loaded = true;
      this._loadedPageCount = (reset ? 0 : this._loadedPageCount || 0) + pagesLoaded;
      this._pageCursors = cursors;
      this.filterItems();
      this.loadCovers(epoch, coverRows);
      if (reset) await this.loadImports(epoch);
    } catch (error) {
      if (!this.current(epoch)) return;
      if (!reset && (error.statusCode === 409 || error.statusCode === 400 && /游标/.test(error.message || ''))) return this.load(true, undefined, true);
      if (error.statusCode === 401 || error.statusCode === 403) {
        this.resetPrivateState({ denied: error.statusCode === 403, loginRequired: error.statusCode === 401, authorizationMessage: error.message || '请联系管理员重新授权。' });
      } else if (this.data.authorizationLoading) {
        this.resetPrivateState({ error: error.message || '暂时无法确认工作台授权，请重试。' });
      } else {
        this._refreshFailed = !!reset && !!quiet;
        this.setData({ error: error.message || '内容工作台加载失败', loading: false, loadingMore: false, refreshing: false });
      }
    } finally {
      // Import capability checks can finish after the next content page starts.
      if (this.current(epoch) && requestID === this._listRequestID) {
        this._morePending = false;
        this.setData({ loading: false, loadingMore: false, refreshing: false });
      }
    }
  },
  updateListRows(field, rows) {
    const existing = this.data[field];
    // A shorter refreshed catalog must discard stale tail entries. Normal appends
    // and same-size refreshes only send changed card indices, not the entire feed.
    if (rows.length < existing.length) this.setData({ [field]: [] });
    for (let offset = 0; offset < rows.length; offset += 40) {
      const patch = {};
      rows.slice(offset, offset + 40).forEach((row, index) => {
        const previous = this.data[field][offset + index];
        if (previous !== row && JSON.stringify(previous) !== JSON.stringify(row)) patch[field + '[' + (offset + index) + ']'] = row;
      });
      if (Object.keys(patch).length) this.setData(patch);
    }
  },
  filterItems() {
    let visibleItems = this.data.items.filter(item => this.data.category === 'all' || item.kind === this.data.category);
    if (this.data.sort === 'collection') {
      visibleItems = visibleItems.map((item, index, rows) => {
        const startsGroup = index === 0 || (item.collection_id || '') !== (rows[index - 1].collection_id || '');
        return { ...item, collection_heading: startsGroup ? item.collection_title || '未归入合集' : '' };
      });
    }
    this.updateListRows('visibleItems', visibleItems);
    const groups = [];
    let group, heights;
    visibleItems.forEach((item, index) => {
      if (!group || item.collection_heading) {
        group = { key: this.data.sort === 'collection' ? item.content_id : 'all', collection_heading: item.collection_heading || '', columns: [{ key: 'left', indexes: [] }, { key: 'right', indexes: [] }] };
        groups.push(group); heights = [0, 0];
      }
      const column = heights[0] <= heights[1] ? 0 : 1;
      group.columns[column].indexes.push(index);
      heights[column] += (item.cover_height_rpx || 320) + 210;
    });
    this.setData({ contentGroups: groups });
  },
  selectSort(event) {
    const sort = event.currentTarget.dataset.key;
    if (sort === this.data.sort || !SORT_OPTIONS.some(option => option.key === sort)) return;
    this.stopImportPoll();
    this.setData({ sort });
    return this.load(true);
  },
  setKeyword(event) { this.setData({ keyword: String(event.detail.value || '').slice(0, 30) }); },
  searchContents() { this.stopImportPoll(); this.setData({ searchTerm: this.data.keyword.trim() }); return this.load(true); },
  clearSearch() { this.setData({ keyword: '', searchTerm: '' }); return this.load(true); },
  selectCategory(event) {
    const category = this.data.categories.find(item => item.key === event.currentTarget.dataset.key);
    if (!category) return;
    if (category.unavailable) { wx.showToast({ title: category.label + '资料尚未开通', icon: 'none' }); return; }
    if (category.key === this.data.category) { this.setData({ moreFiltersOpen: false }); return; }
    this.stopImportPoll();
    this.setData({ category: category.key, moreFiltersOpen: false });
    return this.load(true);
  },
  toggleMoreFilters() { this.setData({ moreFiltersOpen: !this.data.moreFiltersOpen }); },
  // B13 公司/个人空间 Tab：复用服务端 ?owner= 过滤（带权限交集校验），切换即整表重载。
  selectOwnerTab(event) {
    const ownerID = String(event.currentTarget.dataset.owner || '');
    if (ownerID === this.data.ownerFilter) return;
    const choices = (this.data.context && this.data.context.owner_choices) || [];
    if (ownerID && !choices.some(item => item.owner_id === ownerID)) return;
    this.setData({ ownerFilter: ownerID, items: [], visibleItems: [], next_cursor: '', snapshot: null });
    return this.load(true);
  },
  async loadCovers(epoch, rows) {
    if (!api.downloadWorkbenchMedia) return;
    if (!this._coverState || this._coverState.epoch !== epoch) this._coverState = { epoch, queue: [], seen: new Set(), running: false };
    const state = this._coverState;
    const existingByID = new Map(this.data.items.map(row => [row.content_id, row]));
    rows.filter(item => item.cover && item.cover.kind === 'image').forEach(item => {
      const existing = existingByID.get(item.content_id);
      if (!existing || existing.version !== item.version || existing.cover?.media_id !== item.cover.media_id || existing.cover_path) return;
      const key = item.content_id + ':' + item.version + ':' + item.cover.media_id;
      if (!state.seen.has(key)) { state.seen.add(key); state.queue.push(item); }
    });
    if (state.running) return;
    state.running = true;
    // Two workers share the queue across pages; full video files are never fetched as covers.
    const consume = async () => {
      while (state.queue.length && this.current(epoch)) {
        const item = state.queue.shift();
        let local = '';
        try { local = await api.downloadWorkbenchMedia(item.cover.media_id); } catch (error) {
          if (!this.current(epoch)) return;
          if (this.handleAuthorizationFailure(error)) return;
          // A non-authorization cover failure keeps the content row usable.
        }
        if (!this.current(epoch)) return;
        const index = this.data.items.findIndex(row => row.content_id === item.content_id);
        if (index < 0 || this.data.items[index].version !== item.version || this.data.items[index].cover?.media_id !== item.cover.media_id) continue;
        const visible = this.data.visibleItems.findIndex(row => row.content_id === item.content_id);
        const patch = {};
        if (index >= 0) { patch['items[' + index + '].cover_path'] = local; patch['items[' + index + '].cover_error'] = !local; }
        if (visible >= 0) { patch['visibleItems[' + visible + '].cover_path'] = local; patch['visibleItems[' + visible + '].cover_error'] = !local; }
        this.setData(patch);
      }
    };
    await Promise.all([consume(), consume()]);
    state.running = false;
  },
  onCoverError(event) {
    const { id, path } = event.currentTarget.dataset;
    const patch = {};
    for (const field of ['items', 'visibleItems']) {
      const index = this.data[field].findIndex(item => item.content_id === id && item.cover_path === path);
      if (index >= 0) {
        patch[field + '[' + index + '].cover_path'] = '';
        patch[field + '[' + index + '].cover_error'] = true;
      }
    }
    if (Object.keys(patch).length) this.setData(patch);
  },
  navigate(url) { if (!this.data.authorization?.allowed || this.data.authorizationLoading || this._token !== String(wx.getStorageSync('token') || '')) return; wx.navigateTo({ url, fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) }); },
  backToContent() { wx.redirectTo({ url: '/pages/contentworkbench/contentworkbench', fail: () => wx.showToast({ title: '页面打开失败，请重试', icon: 'none' }) }); },
  openImportView() { this.navigate('/pages/contentworkbench/contentworkbench?view=import'); },
  openCollections() { this.navigate('/pages/projectcollections/projectcollections'); },
  openExistingAssets() { this.navigate('/pages/nativereferences/nativereferences'); },
  openShareVisits() {
    if (!this.data.hasShareVisitAccess || !this.current(this._epoch)) return;
    this.navigate('/pages/sharevisits/sharevisits?tab=shares');
  },
  openNotes() { this.navigate('/pages/projectnotes/projectnotes'); },
  openAIWriting() { this.navigate('/pages/contentwriting/contentwriting'); },
  noop() {},
  openCreateMenu() { if (!this.data.authorization?.allowed || this.data.authorizationLoading) return; this.setData({ createMenuOpen: true, createMoreOpen: false }); },
  closeCreateMenu() { this.setData({ createMenuOpen: false, createMoreOpen: false }); },
  openMoreCreateMenu() { this.setData({ createMoreOpen: !this.data.createMoreOpen }); },
  chooseCreate(event) {
    const route = String(event.currentTarget.dataset.route || '');
    if (!route) return;
    this.closeCreateMenu();
    this.navigate(route);
  },
  pasteImportLink() {
    const epoch = this._epoch;
    if (!this.current(epoch)) return;
    wx.getClipboardData({ success: result => { if (this.current(epoch)) this.setImportURL({ detail: { value: result.data } }); }, fail: () => { if (this.current(epoch)) wx.showToast({ title: '未能读取剪贴板，请手动粘贴', icon: 'none' }); } });
  },
  refreshImportList() { return this.loadImports(this._epoch); },
  async loadImports(epoch) {
    this.setData({ importCapabilityLoading: true, importCapabilityReason: '' });
    const reuseEnabled = !!(this.data.context && this.data.context.content_reuse_enabled);
    try {
      const capability = await api.importCapabilities();
      if (!this.current(epoch)) return;
      const platforms = (capability.platforms || []).map(item => Object.assign({}, item, { label: platformText(item.platform) }));
      const serviceEnabled = capability.enabled === true;
      const available = serviceEnabled && platforms.some(item => item.available);
      const platformReasons = [...new Set(platforms.map(item => String(item.reason || '').trim()).filter(Boolean))];
      const reason = capability.reason || (!available ? platformReasons.join('；') : '');
      this.setData({
        importServiceEnabled: serviceEnabled, importEnabled: available || reuseEnabled, contentReuseEnabled: reuseEnabled, importExternalAvailable: available, importCapabilityLoading: false,
        importCapabilityReason: reason || (!serviceEnabled ? '链接导入功能当前未开启' : ''),
        importPlatforms: platforms, importError: '', importPolling: false,
        ...(!serviceEnabled ? { imports: [] } : {}),
      });
      if (!serviceEnabled) { this.stopImportPoll(); return; }
      await this.refreshImports(epoch);
    } catch (error) {
      if (this.current(epoch)) {
        if (this.handleAuthorizationFailure(error)) return;
        this.stopImportPoll();
        this.setData({ importServiceEnabled: false, importEnabled: reuseEnabled, contentReuseEnabled: reuseEnabled, importExternalAvailable: false, importCapabilityLoading: false, importCapabilityReason: reuseEnabled ? '外部平台导入暂不可用，可导入本站作品链接' : '链接导入能力暂不可用', importError: '', importPolling: false });
      }
    }
  },
  async refreshImports(epoch) {
    if (!this.current(epoch) || !this.data.importServiceEnabled || this._importPollEpoch === epoch) return;
    this._importPollEpoch = epoch;
    this.setData({ importPolling: true });
    try {
      const writeVersion = this._importWriteVersion || 0;
      const result = await api.listImports();
      if (!this.current(epoch) || writeVersion !== (this._importWriteVersion || 0)) return;
      const imports = (result.items || []).map(decorateImport);
      this.setData({ imports, importError: '', importPolling: false });
      if (imports.some(item => pendingImport(item.status))) this.scheduleImportPoll(epoch);
    } catch (error) {
      if (this.current(epoch)) {
        if (this.handleAuthorizationFailure(error)) return;
        this.setData({ importError: error.message || '导入进度刷新失败', importPolling: false });
        if (error.statusCode !== 401 && error.statusCode !== 403) this.scheduleImportPoll(epoch);
      }
    } finally { if (this._importPollEpoch === epoch) this._importPollEpoch = null; }
  },
  scheduleImportPoll(epoch) {
    this.stopImportPoll();
    if (!this.current(epoch) || !this.data.importServiceEnabled) return;
    this._importTimer = setTimeout(() => { this._importTimer = null; this.refreshImports(epoch); }, 3000);
  },
  stopImportPoll() { if (this._importTimer) clearTimeout(this._importTimer); this._importTimer = null; },
  resetImportKey() { this._importSignature = ''; this._importKey = ''; },
  setImportURL(event) { const value = String(event.detail.value || ''); if (value !== this.data.importURL) this.resetImportKey(); this.setData({ importURL: value, importError: '', importCreatedID: '', importHint: importLinkKind(value) === 'native' ? NATIVE_IMPORT_HINT : '' }); },
  setImportOwner(event) {
    const index = Number(event.detail.value || 0); const choices = this.data.context && this.data.context.owner_choices || [];
    const owner = choices[index] && choices[index].owner_id || ''; if (owner !== this.data.importOwner) this.resetImportKey();
    this.setData({ importOwnerIndex: index, importOwner: owner, importError: '', importCreatedID: '' });
  },
  setImportRights(event) { const value = event.detail.value; if (value !== this.data.importRights) this.resetImportKey(); this.setData({ importRights: value, importError: '', importCreatedID: '' }); },
  importKey(signature) {
    if (signature !== this._importSignature) { this._importSignature = signature; this._importKey = api.mutationKey('content-import'); }
    return this._importKey;
  },
  beginImportAction() {
    const action = { operationID: `import-${Date.now()}-${this._importActionSequence = (this._importActionSequence || 0) + 1}`, token: this._token };
    this._importActionActive = action;
    this.setData({ importBusy: true, importError: '' });
    return action;
  },
  ownsImportAction(action) { return !!action && !!this._importActionActive && action.operationID === this._importActionActive.operationID; },
  importActionCurrent(action) {
    // 返回本页会更新 epoch；操作身份和账号不变时，仍应收尾这次导入。
    return this.ownsImportAction(action) && action.token === this._token && action.token === String(wx.getStorageSync('token') || '');
  },
  finishImportAction(action, state = {}) {
    if (!this.ownsImportAction(action)) return false;
    this._importActionActive = null;
    this.setData({ importBusy: false, ...state });
    return true;
  },
  async submitImport() {
    if (!this.current(this._epoch)) return;
    const sourceURL = String(this.data.importURL || '').trim();
    const owner = String(this.data.importOwner || '');
    const rights = String(this.data.importRights || '');
    const kind = importLinkKind(sourceURL);
    if (kind === 'native') { this.setData({ importHint: NATIVE_IMPORT_HINT, importError: '' }); return; }
    if (!this.data.importEnabled || !sourceURL || !owner || (rights !== 'own' && rights !== 'authorized') || this.data.importBusy) {
      this.setData({ importError: '请填写分享链接、内容归属并确认素材权属' }); return;
    }
    if (kind === 'own' && !this.data.contentReuseEnabled) { this.setData({ importError: '本站作品导入暂未开通，请打开作品后创建副本' }); return; }
    if (kind === 'external' && this.data.contentReuseEnabled && !this.data.importExternalAvailable) { this.setData({ importError: this.data.importCapabilityReason || '外部平台导入暂不可用，请使用本站作品分享链接' }); return; }
    const signature = [sourceURL, owner, rights].join('\n');
    const action = this.beginImportAction();
    try {
      const input = { source_url: sourceURL, owner_id: owner, rights, idempotency_key: this.importKey(signature) };
      const job = await (kind === 'own' ? api.reuseContent(input) : api.submitImport(input));
      if (!this.importActionCurrent(action)) return;
      if (signature !== [String(this.data.importURL || '').trim(), this.data.importOwner, this.data.importRights].join('\n')) { this.finishImportAction(action); return; }
      if (kind === 'own') {
        if (!job.content_id || job.status !== 'draft') throw new Error('未取得导入草稿，请重试');
        this.finishImportAction(action, { importCreatedID: job.content_id });
        if (this.current(this._epoch)) this.openReusedContent();
        return;
      }
      this._importWriteVersion = (this._importWriteVersion || 0) + 1;
      const decorated = decorateImport(job);
      this.finishImportAction(action, { imports: [decorated].concat(this.data.imports.filter(item => item.import_id !== job.import_id)) });
      if (pendingImport(job.status)) this.scheduleImportPoll(this._epoch);
    } catch (error) { if (this.importActionCurrent(action) && !this.handleAuthorizationFailure(error)) this.finishImportAction(action, { importError: error.message || '链接提交失败，请重试' }); }
  },
  openReusedContent() {
    if (!this.current(this._epoch) || !this.data.authorization?.allowed || this.data.authorizationLoading || !this.data.importCreatedID) return;
    const id = this.data.importCreatedID, token = this._token;
    wx.navigateTo({ url: '/pages/contentedit/contentedit?id=' + encodeURIComponent(id), fail: () => {
      if (this.current(this._epoch) && token === this._token && this.data.importCreatedID === id) this.setData({ importError: '草稿已保存，页面打开失败，可点击“打开已导入草稿”重试' });
    } });
  },
  async retryImport(event) {
    if (!this.current(this._epoch)) return;
    const id = String(event.currentTarget.dataset.id || '');
    const current = this.data.imports.find(item => item.import_id === id);
    if (!current || !current.can_retry || current.status === 'uncertain' || this.data.importBusy) return;
    const action = this.beginImportAction();
    try {
      const job = await api.retryImport(id);
      if (!this.importActionCurrent(action)) return;
      this._importWriteVersion = (this._importWriteVersion || 0) + 1;
      this.finishImportAction(action, { imports: [decorateImport(job)].concat(this.data.imports.filter(item => item.import_id !== job.import_id)) });
      if (pendingImport(job.status)) this.scheduleImportPoll(this._epoch);
    }
    catch (error) { if (this.importActionCurrent(action) && !this.handleAuthorizationFailure(error)) this.finishImportAction(action, { importError: error.message || '暂时无法重试' }); }
  },
  prepareReimport(event) {
    if (!this.current(this._epoch)) return;
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.imports.find(job => job.import_id === id);
    const owners = this.data.context && this.data.context.owners || [];
    if (!item || (item.status !== 'failed' && item.status !== 'blocked') || item.error_code !== 'media_source_expired' || !item.source_url || !owners.includes(item.owner_id)) return;
    this.resetImportKey();
    this.setData({
      importURL: item.source_url, importOwner: item.owner_id, importOwnerIndex: owners.indexOf(item.owner_id), importRights: '',
      importError: '已填入原链接，请确认素材权属后再次开始导入',
    });
  },
  manualImport(event) {
    if (!this.current(this._epoch)) return;
    const item = this.data.imports.find(job => job.import_id === String(event.currentTarget.dataset.id || ''));
    if (!item || (item.status !== 'failed' && item.status !== 'blocked')) return;
    const kind = item.platform === 'xiaohongshu' ? 'gallery' : ['douyin', 'channels', 'kuaishou'].includes(item.platform) ? 'video' : 'article';
    this.navigate('/pages/contentedit/contentedit?kind=' + kind);
  },
  openImport(event) {
    if (!this.current(this._epoch)) return;
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.imports.find(job => job.import_id === id);
    if (item && item.status === 'ready' && item.content_id) wx.navigateTo({ url: '/pages/contentedit/contentedit?id=' + encodeURIComponent(item.content_id) });
  },
  retry() { return this.load(true); },
  loadMore() { return this._refreshFailed ? this.load(true, undefined, true) : this.load(false, this._epoch); },
  onReachBottom() {
    if (this.data.view === 'studio' && !this.data.error) return this.loadMore();
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  createContent() { this.navigate('/pages/contentedit/contentedit'); },
  openContent(event) {
    const data = event.currentTarget.dataset || {};
    const id = String(data.id || '');
    const version = Number(data.version || 0);
    if (!id) return;
	if (this._suppressOpenID === id) { this._suppressOpenID = ''; return; }
    if (data.status === 'published' && version > 0 && !data.readOnly && (!data.route || data.route === 'pages/contentreader/contentreader')) {
      this.navigate('/pages/contentreader/contentreader?content_id=' + encodeURIComponent(id) + '&content_version=' + encodeURIComponent(String(version)));
      return;
    }
    this.navigate('/pages/contentedit/contentedit?id=' + encodeURIComponent(id));
  },
  editContent(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (id) this.navigate('/pages/contentedit/contentedit?id=' + encodeURIComponent(id));
  },
  openContentMore(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.items.find(row => row.content_id === id);
    if (!item || item.read_only || !this.current(this._epoch)) return;
    const actions = item.status === 'published' ? ['编辑内容', '删除内容'] : ['删除内容'];
    const epoch = this._epoch, revision = Number(item.revision);
    wx.showActionSheet({ itemList: actions, success: result => {
      if (!this.current(epoch)) return;
      if (item.status === 'published' && result.tapIndex === 0) { this.editContent({ currentTarget: { dataset: { id } } }); return; }
      const deleteIndex = item.status === 'published' ? 1 : 0;
      if (result.tapIndex === deleteIndex) this.confirmContentDelete(id, revision, epoch);
    } });
  },
  deleteContentMenu(event) {
	const id = String(event.currentTarget.dataset.id || '');
	const item = this.data.items.find(row => row.content_id === id);
	if (!item || item.read_only || !this.current(this._epoch)) return;
	this._suppressOpenID = id;
	setTimeout(() => { if (this._suppressOpenID === id) this._suppressOpenID = ''; }, 400);
	const epoch = this._epoch, revision = Number(item.revision);
	wx.showActionSheet({ itemList: ['删除内容'], success: result => {
		if (result.tapIndex !== 0 || !this.current(epoch)) return;
		this.confirmContentDelete(id, revision, epoch);
	} });
  },
  confirmContentDelete(id, revision, epoch) {
    const current = this.data.items.find(row => row.content_id === id);
    if (!current || Number(current.revision) !== revision || !this.current(epoch)) return;
    wx.showModal({ title: '删除内容', content: '删除后已发出的访问入口将失效，素材与历史记录保留。', confirmText: '删除', confirmColor: '#c4543a', success: modal => {
      if (modal.confirm) this.performContentDelete(id, revision, epoch);
    } });
  },
  async performContentDelete(id, revision, epoch) {
	if (!this.current(epoch)) return;
	const current = this.data.items.find(row => row.content_id === id);
	if (!current || Number(current.revision) !== revision) return;
	try {
		await api.deleteCreatedContent(id, revision);
		if (!this.current(epoch)) return;
		if (!this._deletedContentIDs) this._deletedContentIDs = new Set();
		this._deletedContentIDs.add(id);
		this.updateListRows('items', this.data.items.filter(row => row.content_id !== id));
		this.filterItems();
		wx.showToast({ title: '已删除', icon: 'success' });
	} catch (error) {
		if (!this.current(epoch)) return;
		if (this.handleAuthorizationFailure(error)) return;
		wx.showToast({ title: error.statusCode === 409 ? '内容已更新，请重试' : (error.message || '删除失败'), icon: 'none' });
		if (error.statusCode === 409) this.load(true);
	}
  },
});
