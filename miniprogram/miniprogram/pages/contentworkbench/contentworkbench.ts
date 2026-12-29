// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const organization = require('../../utils/workbench-organization');

const NATIVE_IMPORT_HINT = '这是微信小程序分享链接，当前暂不能直接提取原生短链。若为本站作品，请先在微信中打开作品，再通过“更多 → 创建副本”保存到内容创作（需管理权限）。';
function importLinkKind(text) {
  if (/#小程序:\/\/|weixin:\/\/|https?:\/\/(?:wxaurl\.cn|wxmpurl\.cn)\//i.test(text)) return 'native';
  return /https?:\/\/[^\s/?#]+\/share\/s\//i.test(text) ? 'own' : 'external';
}

const DEFAULT_SORT = 'created_at';
const DEFAULT_IMPORT_RIGHTS = 'authorized';
const COST_REPORT_ROUTE = 'pages/aicostshare/aicostshare';
const READER_ROUTE = 'pages/contentreader/contentreader';
const SOURCE_ROUTES = new Map([
  ['pages/aitooldetail/aitooldetail', 'id'],
  ['pages/aitoolworkbench/aitoolworkbench', 'id'],
  ['pages/inspirationdetail/inspirationdetail', 'id'],
  ['pages/utilitytooldetail/utilitytooldetail', 'id'],
  ['pages/templatesquaredetails/templatesquaredetails', 'id'],
  ['pages/designerhome/designerhome', 'userId'],
]);
const CONTENT_LABELS = { note: '项目笔记', document: '文件', gallery: '图集笔记', video: '视频笔记', article: '文章' };
const SOURCE_LABELS = { ai_tool: 'AI 工具', template: '模板', inspiration: '灵感', utility_tool: '实用工具', designer: '设计师主页', cost_snapshot: '造价报告' };
const DOCUMENT_LABELS = {
  'application/pdf': 'PDF',
  'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'Word',
  'application/vnd.openxmlformats-officedocument.presentationml.presentation': 'PPT',
};

function sourceContentURL(route, contentID) {
  const key = SOURCE_ROUTES.get(route);
  const sourceID = /^legacy:[a-f0-9]{1,8}:([1-9]\d{0,15})$/.exec(contentID)?.[1];
  if (!key || !sourceID || !Number.isSafeInteger(Number(sourceID))) return '';
  const { binding } = require('../../utils/tracking/routes');
  if (binding(route, { [key]: sourceID }).id !== contentID) return '';
  return '/' + route + '?' + key + '=' + sourceID;
}

function readerURL(id, version, previewMode = '') {
  return '/' + READER_ROUTE + '?' + (previewMode ? previewMode + '=1&' : '')
    + 'content_id=' + encodeURIComponent(id) + '&content_version=' + encodeURIComponent(String(version));
}
// Square server thumbnails fill one column: (750rpx - 64rpx page padding - 12rpx gap) / 2.
const WORKBENCH_COVER_EDGE_RPX = 337;
const FIRST_SCREEN_COVER_COUNT = 4;
const VIDEO_COVER_RETRY_DELAYS_MS = [1000, 2000, 3000];
const SORT_OPTIONS = [
  { key: DEFAULT_SORT, label: '创建时间' },
  { key: 'page_views', label: '查看次数' },
  { key: 'collection', label: '按合集' },
];
const pendingImport = status => status === 'queued' || status === 'resolving' || status === 'downloading';
const correctableImport = status => status === 'failed' || status === 'blocked';
const statusText = status => ({
  queued: '等待处理', resolving: '正在解析', downloading: '正在保存素材', ready: '草稿已生成',
  failed: '导入失败', uncertain: '结果待人工核对', blocked: '需要处理后重试',
  review: '历史任务待人工核对', reconciled: '已有内容，历史任务已核对', removed: '原内容已删除，历史任务已核对',
}[status] || '状态未知');
const platformText = platform => ({ wechat_article: '微信公众号', douyin: '抖音', xiaohongshu: '小红书', kuaishou: '快手', channels: '视频号' }[platform] || platform || '待识别');
const errorText = code => ({
  browser_required: '公众号文内视频采集服务尚未配置', requires_login: '视频号登录状态已失效', verification_required: '来源平台要求人工验证',
  rate_limited: '来源平台请求频繁，请稍后重试', unsupported_encryption: '该视频暂不支持安全导入', unsupported_embed: '正文含暂不支持的嵌入内容',
  media_source_expired: '媒体临时地址已失效或无法访问，可重新发起导入', unsupported_video: '该文章的视频格式暂不支持', article_too_large: '文章超出当前导入容量，请分篇处理', capture_timeout: '视频采集超时，可稍后重试', capture_failed: '视频采集失败，可稍后重试', risk_control: '来源平台限制了此次读取。可手动补充已获授权的正文和素材，原链接将保留',
  provider_not_configured: '该平台解析服务尚未配置', article_fetch_failed: '公众号文章暂时无法读取，请稍后重试', article_body_missing: '未取得文章正文，请更新完整文章链接或手动补充正文', invalid_link: '分享链接无法识别',
  invalid_native_id: '无法核验原作品标识，可手动补充已获授权的素材', provider_identity_mismatch: '返回的素材与原分享链接不一致，可手动补充已获授权的素材',
  private_storage_required: '素材存储私有访问验证未通过，请联系管理员', invalid_xhs_response: '公开页面未返回完整图文，请更新完整分享链接或手动上传素材', xhs_unknown_source: '该小红书内容类型暂不支持', xhs_gallery_incomplete: '图集中的图片未完整取得，请更新链接或手动上传', xhs_page_fetch_failed: '小红书页面暂时无法读取，请稍后重试',
  source_unavailable: '来源内容已删除或暂不可访问，可更换链接或补充已获授权的素材', download_failed: '素材下载失败，可按任务状态重试', draft_save_failed: '素材已解析，保存草稿失败，请重试', invalid_media: '素材文件格式校验未通过', invalid_document: '导入内容结构无法识别', invalid_draft: '导入草稿未通过校验', missing_video: '未能取得完整视频', media_too_large: '素材超过当前导入大小限制',
}[code] || '请稍后重试或联系管理员核对');
function decorateImport(item) {
  // 已结案记录可能保留原失败码，不能再提示重试。
  const closed = item.status === 'reconciled' || item.status === 'removed';
  let message = !closed && item.error_code ? errorText(item.error_code) : '';
  if (item.status === 'review') message = '已暂停处理，请勿重复提交';
  return { ...item, status_text: statusText(item.status), platform_text: platformText(item.platform), error_text: message };
}
function contentKind(item) {
  if (item.type === 'note' || item.type === 'project_note') return 'note';
  if (item.type === 'document') return 'document';
  if (item.presentation === 'gallery' || item.type === 'gallery') return 'gallery';
  if (item.presentation === 'video' || item.type === 'video') return 'video';
  return 'article';
}
function canShareContent(item) {
  return !item.read_only && item.status === 'published' && Number(item.version) > 0 && (!item.route_key || item.route_key === READER_ROUTE);
}
function canDuplicateContent(item) {
  return !item.read_only && ['gallery', 'video'].includes(item.kind || contentKind(item))
    && item.body_format === 'article_v2' && !!item.owner_id && (item.status === 'draft' || canShareContent(item));
}
function copyOperationStorageKey(account, item) {
  let hash = 2166136261;
  for (let index = 0; index < account.length; index += 1) hash = Math.imul(hash ^ account.charCodeAt(index), 16777619);
  return ['workbench-copy', (hash >>> 0).toString(16), item.owner_id, item.content_id, item.revision, item.version].join(':');
}
function firstContentImage(item, kind) {
  const images = (item.media || []).filter(asset => asset.kind === 'image' && asset.media_id);
  if (!images.length) return null;
  if ((kind === 'gallery' || item.body_format === 'article_v2') && item.body) {
    try {
      const blocks = JSON.parse(item.body).blocks;
      const first = Array.isArray(blocks) && blocks.find(block => block.kind === 'image' && block.media_id);
      if (first) return images.find(image => image.media_id === first.media_id) || images[0];
    } catch (_) { /* Older notes can store plain text alongside the image list. */ }
  }
  return images[0];
}

function resolveListCover(item, kind) {
  if (item.read_only) {
    if (item.cover?.kind !== 'image' || !item.cover.url) return null;
    const url = require('../../utils/asset').publicListThumbnail(item.cover.url);
    return url ? { kind: 'source', url } : null;
  }
  if (kind === 'document') {
    const asset = (item.media || []).find(media => media.kind === 'document' && media.media_id);
    return asset ? { kind: 'document', media_id: asset.media_id } : null;
  }
  const first = firstContentImage(item, kind);
  const validImageCover = item.cover?.kind === 'image' && item.cover.media_id;
  if (kind === 'video' && !validImageCover && !first) {
    return { kind: 'video-preview', media_id: item.content_id };
  }
  if (!validImageCover) return first || null;
  return {
    ...item.cover,
    fallback_id: first && first.media_id !== item.cover.media_id ? first.media_id : '',
  };
}

function previewSummary(item, kind) {
  if (kind !== 'article' || item.read_only) return '';
  if (typeof item.preview_summary === 'string') return item.preview_summary.slice(0, 70);
  const body = String(item.body || '');
  if (item.body_format !== 'article_v2') return body.trim().slice(0, 70);
  try {
    const first = JSON.parse(body).blocks?.find(block => block.kind === 'paragraph' && typeof block.text === 'string' && block.text.trim());
    return first ? first.text.trim().slice(0, 70) : '';
  } catch (_) { return ''; }
}

function contentRow(item, previous, canManage) {
  const kind = contentKind(item);
  const cover = resolveListCover(item, kind);
  const isShareable = canShareContent(item);
  const document = kind === 'document' ? (item.media || []).find(asset => asset.kind === 'document') : null;
  const label = item.read_only ? SOURCE_LABELS[item.type] || '原内容' : DOCUMENT_LABELS[document?.mime] || CONTENT_LABELS[kind];
  const existingCover = previous && previous.owner_id === (item.owner_id || '')
    && previous.revision === Number(item.revision || 0) && previous.version === Number(item.version || 0)
    && previous.cover?.kind === cover?.kind && previous.cover?.media_id === cover?.media_id
    && previous.cover?.fallback_id === cover?.fallback_id;
  const date = item.created_at ? new Date(item.created_at) : null;
  const source = item.source_platform || item.platform || item.source?.platform || '';
  return {
    content_id: item.content_id, title: item.title || '', type: item.type || '', presentation: item.presentation || '', body_format: item.body_format || '',
    status: item.status || 'draft', version: Number(item.version || 0), revision: Number(item.revision || 0),
    read_only: !!item.read_only, route_key: item.route_key || '', owner_id: item.owner_id || '',
    collection_id: item.collection_id || '', collection_title: item.collection_title || '', cover,
    cover_height_rpx: cover ? WORKBENCH_COVER_EDGE_RPX : kind === 'video' ? 220 : kind === 'document' || kind === 'note' ? 240 : 320,
    kind, preview_label: label, preview_summary: previewSummary(item, kind),
    source_label: source ? platformText(source) : '',
    status_label: { published: '已发布', revoked: '已撤回', draft: '草稿' }[item.status] || '草稿',
    action_label: item.route_key === COST_REPORT_ROUTE ? '查看报告' : item.read_only ? '查看原内容'
      : kind === 'document' ? '预览文档' : isShareable ? '预览' : item.status === 'draft' ? '继续编辑' : '查看内容',
    can_preview: !!canManage && isShareable, can_share: isShareable,
    can_edit_published_video: !!canManage && isShareable && kind === 'video' && item.body_format === 'article_v2',
    date_label: date && !Number.isNaN(date.getTime()) ? (date.getMonth() + 1) + '月' + date.getDate() + '日' : '',
    // Only public source snapshots can use a URL directly. Native uploads need an authorized thumbnail.
    cover_path: cover?.kind === 'source' ? cover.url : (existingCover ? previous.cover_path : '') || '',
    view_count: Number(item.page_views || 0),
    share_count: Number(item.share_count || 0),
    visitor_count: Number(item.identified_count || 0) + Number(item.anonymous_count || 0),
  };
}

Page({
  ...organization.methods,
  data: {
    ...organization.data,
    view: 'studio', keyword: '', searchTerm: '', category: 'all', visibleItems: [], contentGroups: [], ownerFilter: '',
    sort: DEFAULT_SORT, sortOptions: SORT_OPTIONS,
    categories: [{ key: 'all', label: '全部' }, { key: 'gallery', label: '图集' }, { key: 'video', label: '视频' }, { key: 'article', label: '文章' }, { key: 'note', label: '项目笔记' }, { key: 'document', label: '文件' }],
    loading: true, loadingMore: false, refreshing: false, error: '', denied: false, disabled: false, loginRequired: false, hasShareVisitAccess: false,
    authorization: null, authorizationLoading: true, authorizationMessage: '',
    context: null, items: [], next_cursor: '', snapshot: null,
    importServiceEnabled: false, importEnabled: false, importCapabilityLoading: true, importCapabilityReason: '', importPlatforms: [], importURL: '', importOwner: '', importOwnerIndex: 0,
    importRights: DEFAULT_IMPORT_RIGHTS, importBusy: false, importError: '', importHint: '', importCreatedID: '', contentReuseEnabled: false, importExternalAvailable: false, imports: [], importPolling: false, importSwipeID: '', createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false,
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
    this.resetOrganization?.();
    this._loaded = false;
    this._loadedPageCount = 0;
    this._pageCursors = new Set();
    this._deletedContentIDs = new Set();
    this._morePending = false;
    this.stopCoverObserver();
    this._refreshFailed = false;
    this._coverState = null;
    this._importActionActive = null;
    this._importTouch = null;
    this._importDeletePrompt = null;
    this._suppressImportTap = null;
    this._contentCopyActive = null;
    this._epoch = (this._epoch || 0) + 1;
    this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1;
    this.stopImportPoll();
    this.setData({
      context: null, authorization: null, authorizationLoading: false, authorizationMessage: '', items: [], visibleItems: [], contentGroups: [], next_cursor: '', snapshot: null, error: '', denied: false, disabled: false, hasShareVisitAccess: false,
      keyword: '', searchTerm: '', ownerFilter: '', category: 'all', sort: DEFAULT_SORT,
      loginRequired: false, loading: false, loadingMore: false, refreshing: false, importServiceEnabled: false, importEnabled: false, importCapabilityLoading: true, importCapabilityReason: '',
      importPlatforms: [], importURL: '', importOwner: '', importOwnerIndex: 0, importRights: DEFAULT_IMPORT_RIGHTS, importBusy: false,
      importError: '', importHint: '', importCreatedID: '', contentReuseEnabled: false, importExternalAvailable: false, imports: [], importPolling: false, importSwipeID: '', createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false,
      ...state,
    });
  },
  onHide() { this.closeOrganizationForHide?.(); this.stopCoverObserver(); this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1; this._visible = false; this._epoch = (this._epoch || 0) + 1; this.cancelImportSwipe(); this.setData({ createMenuOpen: false, createMoreOpen: false, moreFiltersOpen: false, importSwipeID: '' }); this.stopImportPoll(); },
  onUnload() { this.closeOrganizationForHide?.(); this.stopCoverObserver(); this._shareAccessRequestId = (this._shareAccessRequestId || 0) + 1; this._visible = false; this._epoch = (this._epoch || 0) + 1; this._importActionActive = null; this.setData({ hasShareVisitAccess: false, importBusy: false }); this.stopImportPoll(); },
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
    if (reset && this.data.organizing) this.cancelOrganization();
    if (!this._token) this._token = String(wx.getStorageSync('token') || '');
    if (!this._token || !reset && (this._morePending || this.data.loading || this.data.refreshing || !this.data.next_cursor)) return;
    const epoch = suppliedEpoch || (reset ? (this._epoch = (this._epoch || 0) + 1) : this._epoch);
    const requestID = this._listRequestID = (this._listRequestID || 0) + 1;
    const targetPages = reset && quiet ? Math.max(1, this._loadedPageCount || 1) : 1;
    this._refreshFailed = false;
    if (!reset) this._morePending = true;
    if (reset) {
      this.stopCoverObserver();
      this._morePending = false;
      this.setData({ authorizationLoading: true, authorization: null });
      this.setData(quiet
        ? { refreshing: true, loadingMore: false, error: '', denied: false, disabled: false }
        : { loading: true, loadingMore: false, refreshing: false, error: '', denied: false, disabled: false, items: [], visibleItems: [], contentGroups: [], next_cursor: '', snapshot: null });
      if (!quiet) this._loadedPageCount = 0;
    } else this.setData({ loadingMore: true, error: '' });
    try {
      const query = { limit: 20, sort: this.data.sort, cards: 1 };
      if (this.data.unassignedOnly) query.unassigned_only = true;
      if (this.data.tagFilter) query.tag_id = this.data.tagFilter;
      if (this.data.category !== 'all') query.type = this.data.category;
      if (this.data.searchTerm) query.content_q = this.data.searchTerm;
      if (this.data.ownerFilter) query.owner = this.data.ownerFilter;
      if (!reset && this.data.next_cursor) query.cursor = this.data.next_cursor;
      if (!reset && this.data.snapshot) {
        query.as_of = this.data.snapshot.as_of;
        query.metric_version = this.data.snapshot.metric_version;
      }
      let initialCards, initialError;
      let context = this.data.context;
      if (reset || !context) {
        const authorization = await api.workbenchAuthorization();
        if (!this.current(epoch)) return;
        if (!authorization.allowed) {
          this.resetPrivateState({ authorization, denied: true, authorizationMessage: authorization.message });
          return;
        }
        this.setData({ authorization });
        // Ask for the first window only after the current account passes its
        // grant check. A legacy service returns context alone; use /contents then.
        const windowPages = Math.min(5, targetPages);
        if (windowPages > 1 && this.data.items.length > query.limit) query.window_pages = windowPages;
        const reply = await api.workbenchContext(this.data.view === 'import' ? undefined : { ...query });
        if (!this.current(epoch)) return;
        const { first_cards, first_cards_error, ...metadata } = reply;
        initialError = first_cards_error;
        context = metadata;
        if (Array.isArray(first_cards?.items)) initialCards = first_cards;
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
      if (query.owner && Array.isArray(context.owners) && !owners.includes(query.owner)) {
        initialCards = undefined;
        delete query.owner;
        if (this.data.ownerFilter) this.setData({ ownerFilter: '' });
      }
      this.setData({ authorizationLoading: false });
      if (initialError) throw Object.assign(new Error(initialError.msg || '内容列表暂不可用'), { statusCode: initialError.code });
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
      let snapshot = reset ? null : this.data.snapshot;
      let nextCursor = '', pagesLoaded = 0;
      // On return, refresh the complete browsed window while old cards stay visible.
      // Each subsequent request uses the new first page's snapshot, never the old cursor.
      while (pagesLoaded < targetPages) {
        // Older services ignore window_pages. Count only the pages actually received.
        const batch = Math.min(5, targetPages - pagesLoaded);
        if (batch > 1 && this.data.items.length > query.limit) query.window_pages = batch;
        else delete query.window_pages;
        const cursor = query.cursor || '';
        const page = initialCards || await api.listContents({ ...query });
        initialCards = undefined;
        if (!this.current(epoch)) return;
        if ((query.unassigned_only && page.unassigned_only !== true) || (query.tag_id && page.tag_id !== query.tag_id)) {
          throw new Error('当前服务未返回所选分类，请刷新后重试');
        }
        cursors.add(cursor);
        nextCursor = page.next_cursor || '';
        if (nextCursor && cursors.has(nextCursor)) throw new Error('分页位置未更新，请重试加载');
        if (page.as_of) snapshot = { as_of: page.as_of, metric_version: page.metric_version };
        (page.items || []).forEach(item => {
          const row = contentRow(item, previousRows.get(item.content_id), context.can_manage === true);
          if (positions.has(row.content_id)) rows[positions.get(row.content_id)] = row;
          else { positions.set(row.content_id, rows.length); rows.push(row); }
        });
        pagesLoaded += Math.max(1, Math.ceil((page.items || []).length / query.limit));
        if (!nextCursor) break;
        query.cursor = nextCursor;
        if (snapshot) { query.as_of = snapshot.as_of; query.metric_version = snapshot.metric_version; }
      }
      // A delete may finish while this page (or a quiet refresh) is in flight.
      // Never reintroduce a successfully removed card from that older response.
      this._listUnassignedResult = !!query.unassigned_only;
      this._listTagResult = query.tag_id || '';
      this.updateListRows('items', rows.filter(item => !this._deletedContentIDs?.has(item.content_id)));
      this.setData({
        context, next_cursor: nextCursor, snapshot,
        importOwner: selectedOwner, importOwnerIndex: Math.max(0, owners.indexOf(selectedOwner)), loading: false, loadingMore: false, refreshing: false,
      });
      this._loaded = true;
      this._loadedPageCount = (reset ? 0 : this._loadedPageCount || 0) + pagesLoaded;
      this._pageCursors = cursors;
      this.filterItems(() => this.watchCovers(epoch));
      void this.loadOrganizationMetadata?.(epoch, reset);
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
    if (rows.length < existing.length) {
      // Replace a shortened visible list atomically while keeping large messages bounded.
      if (rows.length <= 100) { this.setData({ [field]: rows }); return; }
      this.setData({ [field]: rows.slice(0, 40) });
    }
    for (let offset = 0; offset < rows.length; offset += 40) {
      const patch = {};
      rows.slice(offset, offset + 40).forEach((row, index) => {
        const previous = this.data[field][offset + index];
        if (previous !== row && JSON.stringify(previous) !== JSON.stringify(row)) patch[field + '[' + (offset + index) + ']'] = row;
      });
      if (Object.keys(patch).length) this.setData(patch);
    }
  },
  filterItems(callback) {
    let visibleItems = this.data.items.filter(item => this.data.category === 'all' || item.kind === this.data.category);
    if (this.decorateOrganizationRows) visibleItems = this.decorateOrganizationRows(visibleItems);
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
    this.setData({ contentGroups: groups }, callback);
  },
  selectSort(event) {
    if (this.data.organizing) this.cancelOrganization();
    const sort = event.currentTarget.dataset.key;
    if (!SORT_OPTIONS.some(option => option.key === sort)) return;
    if (sort === this.data.sort) { this.closeMoreFilters(); return; }
    this.stopImportPoll();
    this.setData({ sort, moreFiltersOpen: false });
    return this.load(true);
  },
  setKeyword(event) { this.setData({ keyword: String(event.detail.value || '').slice(0, 30) }); },
  searchContents() { if (this.data.organizing) this.cancelOrganization(); this.stopImportPoll(); this.setData({ searchTerm: this.data.keyword.trim() }); return this.load(true); },
  clearSearch() { this.setData({ keyword: '', searchTerm: '' }); return this.load(true); },
  selectCategory(event) {
    if (this.data.organizing) this.cancelOrganization();
    const category = this.data.categories.find(item => item.key === event.currentTarget.dataset.key);
    if (!category) return;
    if (category.unavailable) { wx.showToast({ title: category.label + '资料尚未开通', icon: 'none' }); return; }
    if (category.key === this.data.category) { this.setData({ moreFiltersOpen: false }); return; }
    this.stopImportPoll();
    this.setData({ category: category.key, moreFiltersOpen: false });
    return this.load(true);
  },
  toggleMoreFilters() { this.setData({ moreFiltersOpen: !this.data.moreFiltersOpen }); },
  closeMoreFilters() { this.setData({ moreFiltersOpen: false }); },
  // B13 公司/个人空间 Tab：复用服务端 ?owner= 过滤（带权限交集校验），切换即整表重载。
  selectOwnerTab(event) {
    if (this.data.organizing) this.cancelOrganization();
    const ownerID = String(event.currentTarget.dataset.owner || '');
    if (ownerID === this.data.ownerFilter) return;
    const choices = (this.data.context && this.data.context.owner_choices) || [];
    if (ownerID && !choices.some(item => item.owner_id === ownerID)) return;
    this.setData({ ownerFilter: ownerID, items: [], visibleItems: [], next_cursor: '', snapshot: null });
    return this.load(true);
  },
  stopCoverObserver(cancelRetries = true) {
    if (cancelRetries && this._coverRetryTimers) {
      this._coverRetryTimers.forEach(timer => clearTimeout(timer));
      this._coverRetryTimers.clear();
    }
    if (this._coverObserver) this._coverObserver.disconnect();
    this._coverObserver = null;
  },
  watchCovers(epoch) {
    if (!this.current(epoch)) return;
    this.stopCoverObserver(false);
    const rows = this.data.visibleItems.filter(row => row.cover && row.cover.kind !== 'source' && !row.cover_path);
    if (!rows.length) return;
    if (!wx.createIntersectionObserver) {
      void this.loadCovers(epoch, rows);
      return;
    }
    const byID = new Map(rows.map(row => [row.content_id, row]));
    const observer = wx.createIntersectionObserver(this, { observeAll: true });
    const firstScreen = this.data.visibleItems.slice(0, FIRST_SCREEN_COVER_COUNT).filter(row => byID.has(row.content_id));
    this._coverObserver = observer;
    // Start the actual first-screen images now; the observer is only for later cards.
    void this.loadCovers(epoch, firstScreen);
    observer.relativeToViewport({ bottom: 180 }).observe('.content-card', entry => {
      if (entry.intersectionRatio <= 0 || this._coverObserver !== observer || !this.current(epoch)) return;
      // Some older runtimes omit the dataset for multi-target callbacks. Only that
      // defective-observer path falls back to the bounded two-worker catalog queue.
      if (!entry.dataset?.id) {
        observer.disconnect();
        if (this._coverObserver === observer) this._coverObserver = null;
        void this.loadCovers(epoch, rows);
        return;
      }
      const row = byID.get(entry.dataset.id);
      if (row) void this.loadCovers(epoch, [row]);
    });
  },
  applyCoverPath(epoch, item, local) {
    if (!local || !this.current(epoch)) return false;
    const index = this.data.items.findIndex(row => row.content_id === item.content_id);
    if (index < 0 || this.data.items[index].revision !== item.revision || this.data.items[index].version !== item.version
      || this.data.items[index].cover?.media_id !== item.cover.media_id) return false;
    const visible = this.data.visibleItems.findIndex(row => row.content_id === item.content_id);
    const patch = {};
    patch['items[' + index + '].cover_path'] = local;
    if (visible >= 0) patch['visibleItems[' + visible + '].cover_path'] = local;
    this.setData(patch);
    return true;
  },
  async retryVideoCover(epoch, item, attempt) {
    if (!this.current(epoch)) return;
    let result;
    try { result = await api.downloadWorkbenchContentPreviewCover?.(item.content_id, item.version, true); }
    catch (error) { if (this.current(epoch)) this.handleAuthorizationFailure(error); return; }
    if (!this.current(epoch)) return;
    if (result?.state === 'ready') {
      this.applyCoverPath(epoch, item, result.path);
      return;
    }
    if (result?.state !== 'pending' || attempt >= VIDEO_COVER_RETRY_DELAYS_MS.length) return;
    const delay = Math.max(Number(result.retryAfterMs) || 0, VIDEO_COVER_RETRY_DELAYS_MS[attempt]);
    const timer = setTimeout(() => {
      this._coverRetryTimers?.delete(timer);
      void this.retryVideoCover(epoch, item, attempt + 1);
    }, delay);
    (this._coverRetryTimers ||= new Set()).add(timer);
  },
  async loadCovers(epoch, rows) {
    if (!this._coverState || this._coverState.epoch !== epoch) this._coverState = { epoch, queue: [], seen: new Set(), running: false };
    const state = this._coverState;
    rows.filter(item => item.cover && item.cover.kind !== 'source').forEach(item => {
      const existing = this.data.items.find(row => row.content_id === item.content_id);
      if (!existing || existing.revision !== item.revision || existing.version !== item.version
        || existing.cover?.media_id !== item.cover.media_id || existing.cover_path) return;
      const key = [item.content_id, item.version, item.revision, item.cover.media_id].join(':');
      if (!state.seen.has(key)) { state.seen.add(key); state.queue.push(item); }
    });
    if (state.running || !state.queue.length) return;
    state.running = true;
    // Two workers share the queue across pages; full video files are never fetched as covers.
    const consume = async () => {
      while (state.queue.length && this.current(epoch)) {
        const item = state.queue.shift();
        if (item.cover.kind === 'video-preview') {
          await this.retryVideoCover(epoch, item, 0);
          continue;
        }
        let local = '';
        try {
          if (item.cover.kind === 'document') local = await api.downloadDocumentPreviewPage?.(item.content_id, 1, 'thumb');
          else local = await api.downloadWorkbenchCover?.(item.cover.media_id);
        } catch (error) {
          if (!this.current(epoch)) return;
          if (this.handleAuthorizationFailure(error)) return;
          // The preview still identifies the content if its image is unavailable.
        }
        if (!local && item.cover.fallback_id && this.current(epoch)) {
          try { local = await api.downloadWorkbenchCover?.(item.cover.fallback_id); } catch (error) { if (this.current(epoch) && this.handleAuthorizationFailure(error)) return; /* Keep the title preview. */ }
        }
        if (!this.current(epoch)) return;
        if (local) this.applyCoverPath(epoch, item, local);
      }
    };
    while (state.queue.length && this.current(epoch)) {
      await Promise.all([consume(), consume()]);
    }
    state.running = false;
  },
  onCoverError(event) {
    const { id, path } = event.currentTarget.dataset;
    const patch = {};
    for (const field of ['items', 'visibleItems']) {
      const index = this.data[field].findIndex(item => item.content_id === id && item.cover_path === path);
      if (index >= 0) {
        patch[field + '[' + index + '].cover_path'] = '';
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
  selectExistingDocument() {
    this.closeCreateMenu();
    this.stopImportPoll();
    this.setData({ keyword: '', searchTerm: '', category: 'document', moreFiltersOpen: false });
    return this.load(true);
  },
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
    const writeVersion = this._importWriteVersion || 0;
    try {
      const result = await api.listImports();
      if (!this.current(epoch) || writeVersion !== (this._importWriteVersion || 0)) return;
      const imports = (result.items || []).map(decorateImport);
      const importSwipeID = imports.some(item => item.import_id === this.data.importSwipeID) ? this.data.importSwipeID : '';
      this.setData({ imports, importSwipeID, importError: '', importPolling: false });
      this.syncImportPoll(epoch);
    } catch (error) {
      if (this.current(epoch) && writeVersion === (this._importWriteVersion || 0)) {
        if (this.handleAuthorizationFailure(error)) return;
        this.setData({ importError: error.message || '导入进度刷新失败', importPolling: false });
        if (error.statusCode !== 401 && error.statusCode !== 403) this.scheduleImportPoll(epoch);
      }
    } finally {
      if (this._importPollEpoch === epoch) {
        this._importPollEpoch = null;
        if (this.current(epoch) && this.data.importPolling) this.setData({ importPolling: false });
      }
    }
  },
  syncImportPoll(epoch) {
    if (this.data.imports.some(item => pendingImport(item.status))) this.scheduleImportPoll(epoch);
    else this.stopImportPoll();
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
      this.syncImportPoll(this._epoch);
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
    if (!current || !current.can_retry || !correctableImport(current.status) || this.data.importBusy) return;
    const action = this.beginImportAction();
    try {
      const job = await api.retryImport(id);
      if (!this.importActionCurrent(action)) return;
      this._importWriteVersion = (this._importWriteVersion || 0) + 1;
      this.finishImportAction(action, { imports: [decorateImport(job)].concat(this.data.imports.filter(item => item.import_id !== job.import_id)) });
      this.syncImportPoll(this._epoch);
    }
    catch (error) { if (this.importActionCurrent(action) && !this.handleAuthorizationFailure(error)) this.finishImportAction(action, { importError: error.message || '暂时无法重试' }); }
  },
  prepareReimport(event) {
    if (!this.current(this._epoch)) return;
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.imports.find(job => job.import_id === id);
    const owners = this.data.context && this.data.context.owners || [];
    if (!item || !correctableImport(item.status) || item.error_code !== 'media_source_expired' || !item.source_url || !owners.includes(item.owner_id)) return;
    this.resetImportKey();
    this.setData({
      importURL: item.source_url, importOwner: item.owner_id, importOwnerIndex: owners.indexOf(item.owner_id), importRights: '',
      importError: '已填入原链接，请确认素材权属后再次开始导入',
    });
  },
  manualImport(event) {
    if (!this.current(this._epoch)) return;
    const item = this.data.imports.find(job => job.import_id === String(event.currentTarget.dataset.id || ''));
    if (!item || !correctableImport(item.status)) return;
    const epoch = this._epoch;
    const open = kind => {
      if (!this.current(epoch) || !this.data.imports.some(job => job.import_id === item.import_id && correctableImport(job.status))) return;
      this.navigate('/pages/contentedit/contentedit?kind=' + kind + '&import_id=' + encodeURIComponent(item.import_id));
    };
    if (item.platform !== 'xiaohongshu') { open(item.platform === 'wechat_article' ? 'article' : 'video'); return; }
    if (['gallery', 'video'].includes(item.manual_kind)) { open(item.manual_kind); return; }
    if (item.error_code === 'xhs_gallery_incomplete') { open('gallery'); return; }
    if (['provider_not_configured', 'invalid_provider_response', 'provider_request', 'provider_failed', 'parse_failed', 'no_video'].includes(item.error_code)) { open('video'); return; }
    wx.showActionSheet({
      itemList: ['图文笔记', '视频笔记'],
      success: result => { if (result.tapIndex === 0 || result.tapIndex === 1) open(result.tapIndex === 0 ? 'gallery' : 'video'); },
    });
  },
  startImportSwipe(event) {
    const touch = event.touches?.length === 1 && event.touches[0];
    this._importTouch = touch && this.current(this._epoch)
      ? { id: event.currentTarget.dataset.id, touchID: touch.identifier, x: touch.clientX, y: touch.clientY } : null;
  },
  cancelImportSwipe() { this._importTouch = null; },
  endImportSwipe(event) {
    const start = this._importTouch;
    this.cancelImportSwipe();
    const id = event.currentTarget.dataset.id;
    const touch = start && event.changedTouches?.find(t => t.identifier === start.touchID);
    if (!touch || start.id !== id || !this.current(this._epoch)) return;
    const horizontal = touch.clientX - start.x;
    if (Math.abs(horizontal) < 40 || Math.abs(horizontal) < Math.abs(touch.clientY - start.y) * 1.5) return;
    this._suppressImportTap = { id, until: Date.now() + 400 };
    this.setData({ importSwipeID: horizontal < 0 ? id : '' });
  },
  confirmImportDelete(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const epoch = this._epoch;
    if (!this.current(epoch) || this.data.importBusy || this._importDeletePrompt || !this.data.imports.some(item => item.import_id === id)) return;
    this.cancelImportSwipe();
    this._suppressImportTap = { id, until: Date.now() + 400 };
    const prompt = {};
    this._importDeletePrompt = prompt;
    wx.showModal({
      title: '删除导入记录', content: '这条记录将从列表移除。已生成的草稿和素材会保留，进行中的任务会继续处理。',
      confirmText: '删除', confirmColor: '#c4543a',
      success: result => {
        if (this._importDeletePrompt !== prompt) return;
        this._importDeletePrompt = null;
        if (result.confirm && this.current(epoch)) void this.deleteImportRecord(id);
      },
      fail: () => { if (this._importDeletePrompt === prompt) this._importDeletePrompt = null; },
    });
  },
  async deleteImportRecord(id) {
    if (this.data.importBusy || !this.data.imports.some(item => item.import_id === id)) return;
    const action = this.beginImportAction();
    try {
      await api.deleteImport(id);
      if (!this.importActionCurrent(action)) return;
      this._importWriteVersion = (this._importWriteVersion || 0) + 1;
      const imports = this.data.imports.filter(item => item.import_id !== id);
      this.finishImportAction(action, { imports, importSwipeID: '', importPolling: false });
      if (this._visible !== false) {
        wx.showToast({ title: '导入记录已删除', icon: 'success' });
        this.syncImportPoll(this._epoch);
      }
    } catch (error) {
      if (this.importActionCurrent(action)) this.finishImportAction(action, { importError: error.message || '导入记录删除失败，请重试' });
    }
  },
  openImport(event) {
    if (!this.current(this._epoch)) return;
    const id = String(event.currentTarget.dataset.id || '');
    if (this._suppressImportTap?.id === id && Date.now() < this._suppressImportTap.until) return;
    if (this.data.importSwipeID) { this.setData({ importSwipeID: '' }); return; }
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
    if (this.data.organizing) { this.toggleOrganizationNote(event.currentTarget.dataset.id); return; }
    const data = event.currentTarget.dataset || {};
    const id = String(data.id || '');
    const version = Number(data.version || 0);
    if (!id) return;
    if (this._suppressOpenID === id) { this._suppressOpenID = ''; return; }
    if (data.route === COST_REPORT_ROUTE || id.startsWith('costsnapshot:')) {
      // The workbench ID identifies a tracking snapshot, not an editable content record.
      const reportID = /^costsnapshot:([A-Za-z0-9_-]{32})$/.exec(id)?.[1];
      if (reportID) this.navigate('/' + COST_REPORT_ROUTE + '?report_id=' + reportID);
      else wx.showToast({ title: '造价报告链接无效', icon: 'none' });
      return;
    }
    if (data.readOnly || id.startsWith('legacy:')) {
      const url = sourceContentURL(data.route, id);
      if (url) this.navigate(url);
      else wx.showToast({ title: '原内容已不可用', icon: 'none' });
      return;
    }
    if (data.kind === 'document') {
      // Start the protected first-page request before navigation. The preview
      // page consumes this same promise so a cold conversion overlaps the
      // page transition instead of beginning after it.
      try { require('../../utils/document-preview-prefetch').start(id, api.getDocumentFirstPage); } catch (_) { /* Older bundles can still navigate normally. */ }
      this.navigate('/pages/documentpreview/documentpreview?id=' + encodeURIComponent(id));
      return;
    }
    if (data.status === 'published' && version > 0 && (!data.route || data.route === READER_ROUTE)) {
      const item = this.data.items.find(row => row.content_id === id && row.version === version);
      let previewMode = '';
      if (item?.can_preview === true && item.status === 'published' && this.data.context?.can_manage === true && this.current(this._epoch)) {
        previewMode = ['article', 'gallery', 'video'].includes(item.kind) ? 'workbench_preview' : 'management_preview';
      }
      this.navigate(readerURL(id, version, previewMode));
      return;
    }
    this.navigate('/pages/contentedit/contentedit?id=' + encodeURIComponent(id));
  },
  openPublishedShare(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.items.find(row => row.content_id === id);
    if (!item || !canShareContent(item) || !this.current(this._epoch)) return;
    this.navigate(readerURL(id, item.version));
  },
  editContent(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (id) this.navigate('/pages/contentedit/contentedit?id=' + encodeURIComponent(id));
  },
  editPublishedVideo(event) {
    if (!this.current(this._epoch) || !this.data.context?.can_manage || this.data.organizing) return;
    const item = this.data.items.find(row => row.content_id === String(event.currentTarget.dataset.id || ''));
    if (item?.can_edit_published_video) this.editContent(event);
  },
  openContentMore(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.items.find(row => row.content_id === id);
    if (!item || item.read_only || !this.current(this._epoch)) return;
    const epoch = this._epoch, revision = Number(item.revision);
    const actions = [];
    if (item.kind === 'document') {
      actions.push(
        { label: '重命名', run: () => this.editDocumentTitle(item, epoch) },
        { label: '加入合集', run: () => this.openSingleNoteOrganization(item) },
      );
      if (item.status !== 'revoked') actions.splice(1, 0, { label: '分享给客户', run: () => void this.shareDocumentWithCustomer(item, epoch) });
      if (item.status !== 'revoked' && item.version > 0) actions.push({ label: '撤回客户访问', run: () => this.confirmDocumentRevoke(item, epoch) });
    } else {
      if (item.status === 'published' || canDuplicateContent(item)) actions.push({ label: '编辑内容', run: () => this.editContent(event) });
      if (canShareContent(item)) actions.push({
        label: '分享',
        run: () => this.openPublishedShare(event),
      });
      if (this.data.context?.can_manage && canDuplicateContent(item)) actions.push({ label: '创建副本', run: () => void this.duplicateContent(item, epoch) });
      if (this.data.context?.can_manage && item.status !== 'revoked') actions.push({
        label: '加入合集',
        run: () => this.openSingleNoteOrganization(item),
      });
    }
    actions.push({ label: '删除内容', run: () => this.confirmContentDelete(id, revision, epoch) });
    wx.showActionSheet({ itemList: actions.map(action => action.label), success: result => {
      const current = this.data.items.find(row => row.content_id === id);
      if (!this.current(epoch) || !current || current.read_only || Number(current.revision) !== revision || current.status !== item.status) return;
      actions[result.tapIndex]?.run();
    } });
  },
  editDocumentTitle(item, epoch) {
    wx.showModal({
      title: '重命名文档', editable: true, content: item.title, placeholderText: '请输入文档名称', confirmText: '保存',
      success: result => {
        if (!result.confirm || !this.current(epoch)) return;
        const title = String(result.content || '').trim();
        if (!title || Array.from(title).length > 80) {
          wx.showToast({ title: '文档名称须为 1 至 80 个字', icon: 'none' });
          return;
        }
        if (title !== item.title) void this.saveDocumentTitle(item, title, epoch);
      },
    });
  },
  async saveDocumentTitle(item, title, epoch) {
    try {
      const document = await api.getContent(item.content_id);
      if (!this.current(epoch)) return;
      if (document.content_id !== item.content_id || document.owner_id !== item.owner_id || document.type !== 'document' || document.read_only || Number(document.revision) !== Number(item.revision)) {
        throw Object.assign(new Error('文档已更新，请重新编辑'), { statusCode: 409 });
      }
      const saved = await api.saveContent({
        title, body: document.body, body_format: document.body_format, owner_id: document.owner_id, rights: document.rights,
        source_url: document.source_url || '', source_note: document.source_note || '', tags: document.tags,
        media_ids: (document.media || []).map(asset => asset.media_id), expected_revision: document.revision,
      }, document.content_id);
      if (!this.current(epoch)) return;
      this.setData({ items: this.data.items.map(row => row.content_id === saved.content_id ? {
        ...row, title: saved.title, revision: Number(saved.revision), version: Number(saved.version), status: saved.status,
        status_label: saved.status === 'published' ? '已发布' : saved.status === 'revoked' ? '已撤回' : '草稿',
        can_preview: saved.status === 'published' && Number(saved.version) > 0 && !!this.data.context?.can_manage,
        can_share: saved.status === 'published' && Number(saved.version) > 0,
        action_label: '预览文档',
      } : row) });
      this.filterItems();
      if (this.data.searchTerm) void this.load(true, undefined, true);
      wx.showToast({ title: '文档名称已保存', icon: 'success' });
    } catch (error) {
      if (!this.current(epoch)) return;
      wx.showToast({ title: error.statusCode === 409 ? '文档已更新，请重新编辑' : (error.message || '保存文档名称失败'), icon: 'none' });
      if (error.statusCode === 409) void this.load(true, undefined, true);
    }
  },
  async shareDocumentWithCustomer(item, epoch) {
    if (this._sharingDocument || !this.current(epoch) || item.read_only) return;
    this._sharingDocument = true;
    const sharing = require('../../utils/document-customer-share');
    if (item.status !== 'published') {
      const confirmed = await sharing.confirmDocumentCustomerShare(wx);
      if (!confirmed || !this.current(epoch)) { this._sharingDocument = false; return; }
    }
    try {
      const published = await sharing.ensureDocumentPublished(api, item, () => this.current(epoch));
      if (!published || !this.current(epoch)) return;
      this.setData({ items: this.data.items.map(row => row.content_id === published.content_id ? {
        ...row, status: published.status, status_label: '已发布', version: Number(published.version), revision: Number(published.revision),
        can_preview: !!this.data.context?.can_manage, can_share: true, action_label: '预览文档',
      } : row) });
      this.filterItems();
      this.navigate(sharing.documentReaderURL(published));
    } catch (error) {
      if (this.current(epoch)) wx.showToast({ title: error.message || '文档分享准备失败，请重试', icon: 'none' });
    } finally { this._sharingDocument = false; }
  },
  async confirmDocumentRevoke(item, epoch) {
    if (this._documentRevokePrompt || this._revokingDocument || !this.current(epoch)) return;
    this._documentRevokePrompt = true;
    const reason = await require('../../utils/document-customer-share').requestDocumentRevokeReason(wx);
    this._documentRevokePrompt = false;
    if (reason && this.current(epoch)) void this.revokeDocument(item, reason, epoch);
  },
  async revokeDocument(item, reason, epoch) {
    if (this._revokingDocument || !this.current(epoch)) return;
    this._revokingDocument = true;
    try {
      const revoked = await api.revokeContent(item.content_id, item.revision, reason, api.mutationKey('revoke-document-share'));
      if (!this.current(epoch)) return;
      this.setData({ items: this.data.items.map(row => row.content_id === revoked.content_id ? {
        ...row, status: revoked.status, status_label: '已撤回', revision: Number(revoked.revision), can_preview: false, can_share: false, action_label: '预览文档',
      } : row) });
      this.filterItems();
      wx.showToast({ title: '已撤回客户访问', icon: 'success' });
    } catch (error) {
      if (this.current(epoch)) wx.showToast({ title: error.message || '撤回失败，请重试', icon: 'none' });
    } finally { this._revokingDocument = false; }
  },
  async duplicateContent(item, epoch) {
    if (this._contentCopyActive || !this.current(epoch) || !this.data.context?.can_manage || !canDuplicateContent(item)) return;
    const sourceID = item.content_id;
    const version = Number(item.version) || 0;
    const operation = {};
    this._contentCopyActive = operation;
    try {
      const current = await api.getContent(sourceID);
      if (!this.current(epoch) || this._contentCopyActive !== operation) return;
      if (!current || current.content_id !== sourceID || current.owner_id !== item.owner_id || current.status !== item.status
        || Number(current.revision) !== Number(item.revision) || (Number(current.version) || 0) !== version || !canDuplicateContent(current)) {
        throw new Error('原内容已更新或不可访问，请刷新后重试');
      }
      const source = item.status === 'published' ? await api.getManagedContentVersion(sourceID, version) : current;
      if (!this.current(epoch) || this._contentCopyActive !== operation) return;
      if (!source || source.content_id !== sourceID || source.owner_id !== item.owner_id || !canDuplicateContent(source)
        || !['own', 'authorized'].includes(source.rights)) throw new Error('该内容暂时无法创建副本');
      const account = String(wx.getStorageSync('userInfo')?.id || this._token);
      const key = copyOperationStorageKey(account, item);
      let requestID = wx.getStorageSync(key);
      if (!requestID) {
        requestID = api.mutationKey('duplicate-content');
        // Keep only the operation identifier across navigation and uncertain HTTP responses.
        wx.setStorageSync(key, requestID);
      }
      const title = Array.from(String(source.title || '未命名')).slice(0, 76).join('');
      const duplicate = await api.saveContent({
        title: title + '（副本）', body: source.body, body_format: source.body_format,
        source_url: source.source_url || '', source_note: source.source_note || '',
        rights: source.rights, owner_id: source.owner_id,
        cover_media_id: source.cover?.media_id || '', media_ids: (source.media || []).map(asset => asset.media_id).filter(Boolean),
        tags: source.tags || [], idempotency_key: requestID,
      });
      if (!duplicate?.content_id) throw new Error('副本结果待确认，请重试');
      if (!this.current(epoch)) return;
      wx.navigateTo({
        url: '/pages/contentedit/contentedit?id=' + encodeURIComponent(duplicate.content_id),
        success: () => {
          try {
            if (wx.getStorageSync(key) === requestID) wx.removeStorageSync(key);
          } catch (_) {
            wx.showToast({ title: '副本已创建，请在我的内容中查看', icon: 'none' });
          }
        },
        fail: () => wx.showToast({ title: '副本已创建，请重试打开', icon: 'none' }),
      });
    } catch (error) {
      if (this.current(epoch)) wx.showToast({ title: error.message || '创建副本失败，请重试', icon: 'none' });
    } finally {
      if (this._contentCopyActive === operation) this._contentCopyActive = null;
    }
  },
  deleteContentMenu(event) {
    if (this.data.organizing) return;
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
    wx.showModal({ title: '删除内容', content: '删除后已发出的访问入口将失效。所在合集中的该条内容也会失效，素材与历史记录保留。', confirmText: '删除', confirmColor: '#c4543a', success: modal => {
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
