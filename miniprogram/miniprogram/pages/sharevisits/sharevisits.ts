// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { visitorPresentation, displayTime, compactTime, visitDuration, visitEnvironmentNote } = require('./visitor-presentation');
function routeValue(value) { try { return decodeURIComponent(String(value || '')); } catch (_) { return String(value || ''); } }
const { resolveProtectedMediaURL } = require('../../utils/protected-media');
const visitChannels = ['', 'app_message', 'timeline', 'unknown', 'code_link', 'direct', 'project'];
const COLLECTION_READER = 'pages/collectionreader/collectionreader';
function publishedVersion(value) {
  const version = Number(value || 0);
  return Number.isSafeInteger(version) && version > 0 ? version : 0;
}

function resolveTrackingCover(asset) {
  if (!asset.url) return asset.media_id ? api.downloadWorkbenchMedia(asset.media_id) : '';
  const url = String(asset.url);
  if (url.startsWith('//')) throw Object.assign(new Error('素材地址无效'), { code: 'INVALID_MEDIA_URL' });
  return resolveProtectedMediaURL(url.startsWith('/') ? api.ORIGIN + url : url);
}

function displayVisitTime(value) { return displayTime(value).slice(5); }
function displayChannel(value) {
  if (value === 'app_message') return '微信好友';
  if (value === 'timeline') return '朋友圈';
  return '分享方式未记录';
}
function visitSourceText(source, shareID, sharedByMe, relation) {
  if (!source || source.kind === 'unknown') return '来源未确认';
  if (source.kind === 'direct') return '直接访问';
  if (['code_link', 'link', 'qrcode', 'qr_code'].includes(source.kind)) return '链接或扫码';
  if (source.kind !== 'share') return '来源未确认';
  const channel = { app_message: '微信分享', timeline: '朋友圈' }[source.channel];
  // 入场分享的记录已经读不到：分不清链接是我的还是同事的，如实说未确认。
  if (source.reason === 'share_unresolved') return channel ? channel + ' · 分享人未确认' : '分享人未确认';
  if (sharedByMe === false) {
    const label = relation === 'colleague' ? '同事分享' : '他人分享';
    return channel ? label + ' · ' + channel : label;
  }
  // /my-visits 回传我的内容的访问与我的分享带来的访问，按人汇总和项目动态不使用此判断。
  if ((sharedByMe === true || relation === 'self') && typeof shareID === 'string' && shareID.trim()) return channel ? '来自我的分享 · ' + channel : '来自我的分享';
  return channel ? channel + ' · 分享人未确认' : '分享人未确认';
}
function visitIntentText(level) { return { high: '高意向', medium: '中意向', low: '低意向', unknown: '待判断' }[level] || ''; }
function readKey(item) {
  return item.view_id ? (item.kind === 'note_view' ? 'project:' : 'public:') + item.view_id : '';
}
function visitSummaryFields(item, page) {
  const pending = page.read_page || page.summary_pending;
  const level = pending || page.intent_truncated ? '' : item.visitor?.intent?.level || '';
  const views = pending || item.kind === 'note_view' ? 0 : Number(item.content_page_views || 0);
  return {
    intent_level: level, intent_text: visitIntentText(level),
    views_short_text: views > 0 ? (page.events_truncated ? '已统计' : '累计') + views + '次' : '',
    views_text: views > 0 ? (page.events_truncated ? '已统计浏览' : '累计浏览') + views + '次' : '',
  };
}
function visitMedia(type, watch) {
  const normalized = String(type || '').trim().toLowerCase();
  if (watch > 0 || ['video', 'ai_video', 'shared_video', 'short_video'].includes(normalized) || normalized.startsWith('video/')) return { kind: 'video', icon: '▶' };
  if (['image', 'article', 'note', 'gallery', 'rich_text', 'picture', 'graphic'].includes(normalized) || normalized.startsWith('image/')) return { kind: 'image', icon: '▧' };
  return { kind: '', icon: '' };
}
function visitRange(days) {
  if (!days) return { start: '', end: '' };
  // Same half-open Beijing calendar days as the admin query, including today.
  const now = Date.now();
  return customRange(localDate(now - (days - 1) * 86400000), localDate(now));
}
function localDate(value) {
  const date = value ? new Date(value) : new Date();
  if (Number.isNaN(date.getTime())) return '';
  const beijing = new Date(date.getTime() + 8 * 3600000);
  const two = number => String(number).padStart(2, '0');
  return beijing.getUTCFullYear() + '-' + two(beijing.getUTCMonth() + 1) + '-' + two(beijing.getUTCDate());
}
function calendarDate(value) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value || '')) return null;
  const [year, month, day] = value.split('-').map(Number), date = new Date(Date.UTC(year, month - 1, day));
  if (date.getUTCFullYear() !== year || date.getUTCMonth() !== month - 1 || date.getUTCDate() !== day) return null;
  return { year, month, day };
}
function customRange(start, end) {
  const fromParts = calendarDate(start), endParts = calendarDate(end);
  if (!fromParts || !endParts || start > end) return null;
  const atBeijingMidnight = parts => Date.UTC(parts.year, parts.month - 1, parts.day) - 8 * 3600000;
  return { start: new Date(atBeijingMidnight(fromParts)).toISOString(), end: new Date(atBeijingMidnight(endParts) + 86400000).toISOString() };
}
function displayTitle(item) {
  const title = String(item.title || '').trim();
  if (title && !title.startsWith('pages/')) return title;
  const names = { 'pages/index/index': '首页', 'pages/template/template': '模板广场', 'pages/aigenerate/aigenerate': 'AI设计', 'pages/distribution/distribution': '设计师中心', 'pages/collectionreader/collectionreader': '项目合集' };
  return names[item.route_key || title] || '分享内容';
}
function displayStatus(item) {
  if (item.revoked) return '已撤回';
  const expires = new Date(item.expires_at || '');
  if (!Number.isNaN(expires.getTime()) && expires.getTime() <= Date.now()) return '分享已过期';
  if (item.status === 'expired') return '内容版本已失效';
  if (item.status === 'published') return '分享中';
  if (item.status === 'unavailable' || item.status === 'revoked') return '内容不可用';
  return '分享记录';
}


function todayForwarding(page) {
  if (page.events_truncated || !Array.isArray(page.forwarding_today)) return [];
  return page.forwarding_today.filter(row => row && /^u:[1-9]\d*$/.test(row.visitor_key) && row.view_count > 0)
    .slice(0, 20).map(row => {
      const { nickname } = visitorPresentation(row);
      const accounts = Number(row.identified_count || 0), anonymous = Number(row.anonymous_count || 0);
      const readers = [accounts ? accounts + ' 个账号' : '', anonymous ? anonymous + ' 个匿名访客' : ''].filter(Boolean);
      return { visitor_key: row.visitor_key, nickname, time: displayVisitTime(row.last_view).slice(-5),
        result: '带来 ' + readers.join('、') + '，查看 ' + row.view_count + ' 次' };
    });
}

const emptyStatus = { readPage: false, customerVisitMoreError: '', summaryPending: false, summaryError: '', intentTruncated: false, intentWindowDays: 0, eventsTruncated: false, projectActivitiesTruncated: false };
const emptyForwarding = { forwardingToday: [], forwardingCustomers: 0, forwardingExpanded: false };

Page({
  data: {
    visitEnvironmentNote: visitEnvironmentNote(wx),
    authorization: null, authorizationLoading: true, authorizationError: '',
    customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false,
    activeTab: 'customers', navigationTitle: '客户意向', contentFilter: '', contentVersion: 0, contentRoute: '', contentTitle: '', materialSummary: null,
    shareWindowCursor: '', shareWindowNext: '', shareWindowIndex: 0,
    rangeOptions: ['全部', '近3天', '近7天', '近30天', '自定义'], rangeIndex: 3, filterStart: '', filterEnd: '',
    customRangeOpen: false, customStartDate: '', customEndDate: '',
    intentOptions: ['全部意向', '高意向', '中意向', '低意向', '待判断'], intentIndex: 0,
    sourceOptions: ['全部来源', '微信分享', '朋友圈', '来源未确认', '链接或扫码', '直接访问', '专属项目'], sourceIndex: 0, customerChannel: '',
    sortOptions: ['最近访问', '浏览次数', '停留时长'], sortIndex: 0,
    customerViewMode: 'visits', customerVisits: [], customerVisitsCursor: '', customerVisitsAsOf: '', customerVisitLoading: true, customerVisitLoadingMore: false, customerVisitError: '',
    customers: [], customers_cursor: '', customers_as_of: '', customerQuery: '', customerIntent: '', customerLoading: true, customerLoadingMore: false, customerError: '',
    materials: [], materials_cursor: '', materials_as_of: '', materialQuery: '', materialLoading: false, materialLoadingMore: false, materialError: '', materialsLoaded: false,
    materialKind: 'content', collectionID: '', collectionTitle: '', collectionVersion: 0,
    collectionVersionValues: [0], collectionVersionLabels: ['全部版本'], collectionVersionIndex: 0,
    shareQuery: '', loading: false, loadingMore: false, error: '', denied: false, loginRequired: false,
    items: [], next_cursor: '', as_of: '', metric_version: '', sharesLoaded: false, shareSwipeID: '', deletingShareID: '',
  },
  onLoad(options) {
    this._tokenInitialized = false;
    const tab = ['customers', 'materials', 'shares'].includes(options && options.tab) ? options.tab : 'customers';
    const version = Number(options && options.content_version || 0);
    const collectionParam = routeValue(options && options.collection_id);
    const collectionID = tab === 'materials' && /^[a-zA-Z0-9_:-]{8,128}$/.test(collectionParam) ? collectionParam : '';
    const validDate = value => value && !Number.isNaN(new Date(routeValue(value)).getTime()) ? routeValue(value) : '';
    const hasRange = options && options.range_index !== undefined;
    const rangeIndex = hasRange ? Number(options.range_index) : this.data.rangeIndex;
    this._drillAsOf = validDate(options && options.as_of);
    this._windowAsOf = this._drillAsOf;
    const routedShareCursor = routeValue(options && options.share_cursor);
    this._shareWindows = [routedShareCursor];
    const routedStart = validDate(options && options.start), routedEnd = validDate(options && options.end);
    this._hasRoutedRange = Boolean(routedStart || routedEnd);
    const normalizedIndex = Number.isInteger(rangeIndex) && rangeIndex >= 0 && rangeIndex <= 4 ? rangeIndex : 3;
    const rollingRange = visitRange([0, 3, 7, 30][normalizedIndex]);
    this.setData({ rangeIndex: normalizedIndex, filterStart: routedStart || rollingRange.start, filterEnd: routedEnd || rollingRange.end, customStartDate: localDate(routedStart || rollingRange.start), customEndDate: localDate((routedEnd || rollingRange.end) ? Date.parse(routedEnd || rollingRange.end) - 1 : undefined) });
    const sourceIndex = visitChannels.indexOf(options && options.channel);
    if (sourceIndex > 0) this.setData({ sourceIndex, customerChannel: visitChannels[sourceIndex] });
    const routedMode = options && options.view_mode === 'people' ? 'people' : 'visits';
    this.setData({ activeTab: tab, navigationTitle: '客户意向', customerViewMode: routedMode, contentFilter: routeValue(options && options.content_id), contentVersion: Number.isInteger(version) && version > 0 ? version : 0, contentRoute: routeValue(options && options.route_key), contentTitle: routeValue(options && options.title), shareWindowCursor: routedShareCursor, shareWindowIndex: 0 });
    if (collectionID) {
      this.setData({ collectionID, collectionTitle: routeValue(options.title), materialKind: 'collection', navigationTitle: '合集访问', contentFilter: '', contentVersion: 0, contentRoute: '', contentTitle: '' });
      this.setCollectionVersions([], publishedVersion(options.collection_version));
    }
    const contextAccount = String(wx.getStorageSync('token') || '');
    const channel = this.getOpenerEventChannel && this.getOpenerEventChannel();
    if (channel && channel.on) channel.on('materialContext', summary => {
      if (this._materialContextClosed || this._visible === false || !contextAccount || contextAccount !== String(wx.getStorageSync('token') || '') || !this.matchesMaterialSummary(summary)) return;
      this._materialSummaryCoverRequest = null;
      this.setData({ materialSummary: { ...summary, countsCurrent: true } });
      void this.loadMaterialSummaryCover(contextAccount);
    });
  },
  closeMaterialContext() {
    this._materialContextClosed = true;
    this._materialSummaryCoverRequest = null;
    if (this.data.materialSummary || this.data.contentTitle) this.setData({ materialSummary: null, contentTitle: '' });
  },
  matchesMaterialSummary(summary) {
    return summary && summary.content_id === this.data.contentFilter
      && Number(summary.content_version) === this.data.contentVersion && summary.route_key === this.data.contentRoute
      && summary.summary_as_of === this._windowAsOf && summary.summary_start === this.data.filterStart && summary.summary_end === this.data.filterEnd;
  },
  async loadMaterialSummaryCover(account) {
    const summary = this.data.materialSummary;
    if (!account || this._visible === false || !summary?.countsCurrent || !this.matchesMaterialSummary(summary)
      || summary.cover || summary.coverError || summary.coverAsset?.kind !== 'image' || this._materialSummaryCoverRequest) return;
    const request = {};
    this._materialSummaryCoverRequest = request;
    try {
      const cover = await resolveTrackingCover(summary.coverAsset);
      const current = this.data.materialSummary;
      if (!cover || this._materialSummaryCoverRequest !== request || this._visible === false
        || account !== String(wx.getStorageSync('token') || '') || !current?.countsCurrent
        || !this.matchesMaterialSummary(summary) || current.cover) return;
      this.setData({ materialSummary: { ...current, cover } });
    } catch (error) {
      console.warn('[sharevisits] material summary cover resolve failed', { id: summary.content_id, status: error && (error.statusCode || error.code) || 'unknown' });
    } finally {
      if (this._materialSummaryCoverRequest === request) this._materialSummaryCoverRequest = null;
    }
  },
  tabTitle() { return '客户意向'; },
  goBack() { wx.navigateBack({ delta: 1, fail: () => wx.switchTab({ url: '/pages/index/index' }) }); },
  refreshRollingRange() {
    const days = [0, 3, 7, 30][this.data.rangeIndex];
    if (days === undefined) return;
    const range = visitRange(days);
    this.setData({ filterStart: range.start, filterEnd: range.end, customStartDate: localDate(range.start), customEndDate: localDate(range.end ? Date.parse(range.end) - 1 : undefined) });
  },
  refreshCurrentCustomerWindow() {
    const { shareWindowIndex, contentFilter, contentRoute } = this.data;
    if (shareWindowIndex > 0 || (this._shareWindows && this._shareWindows[0]) || this._drillAsOf || this._hasRoutedRange || contentFilter || contentRoute) return false;
    this.clearShareWindow();
    this.refreshRollingRange();
    // 素材跟踪共用分享窗口，返回客户查看时作废旧窗口的在途响应。
    this.bumpEpoch('materials');
    if (this._loadedTabs) this._loadedTabs.materials = false;
    return true;
  },
  filterQuery(includeContent = true) {
    return this.filterQueryForTab(this.data.activeTab, includeContent);
  },
  filterQueryForTab(tab, includeContent = true) {
    const query = {};
    if (this.data.shareWindowCursor && tab !== 'shares') query.share_cursor = this.data.shareWindowCursor;
    if (this.data.filterStart) query.start = this.data.filterStart;
    if (this.data.filterEnd) query.end = this.data.filterEnd;
    if (includeContent && this.data.contentFilter) {
      query.content_id = this.data.contentFilter;
      if (this.data.contentVersion) query.content_version = this.data.contentVersion;
    }
    if (includeContent && this.data.contentRoute) query.route_key = this.data.contentRoute;
    return query;
  },
  dashboardPrefetchQuery(tab) {
    if (tab === 'customers-people' || tab === 'customers-visits') {
      const query = { limit: 20, ...this.filterQueryForTab('customers'), as_of: this._windowAsOf || undefined };
      if (tab === 'customers-people') query.sort = ['last_visit', 'page_views', 'visible_ms'][this.data.sortIndex || 0];
      if (this.data.customerChannel) query.channel = this.data.customerChannel;
      if (this.data.customerIntent) query.intent = this.data.customerIntent;
      if (this.data.customerQuery) query.q = this.data.customerQuery;
      if (tab === 'customers-visits' && !query.q && !query.intent && !query.channel && !query.content_id && !query.route_key && !query.share_cursor) {
        query.preview = 1;
        query.read_page = 1;
      }
      return query;
    }
    if (tab === 'materials') {
      const { materialKind, collectionID, collectionVersion } = this.data;
      const query = { limit: 20, ...this.filterQueryForTab(tab, false), sort: 'visitor_count', material_kind: materialKind, as_of: this._windowAsOf || undefined };
      if (collectionID) {
        query.content_id = collectionID;
        if (collectionVersion) query.content_version = collectionVersion;
      }
      if (this.data.customerChannel && this.data.customerChannel !== 'project') query.channel = this.data.customerChannel;
      if (this.data.materialQuery) query.q = this.data.materialQuery;
      return query;
    }
    if (tab === 'shares') {
      const query = { limit: 20, ...this.filterQueryForTab(tab) };
      if (this._drillAsOf || this._windowAsOf) query.as_of = this._drillAsOf || this._windowAsOf;
      if (this.data.shareQuery) query.q = this.data.shareQuery;
      return query;
    }
    return null;
  },
  clearDashboardPrefetch() {
    this._dashboardPrefetch = new Map();
  },
  dashboardPrefetchKey(tab, query) {
    return JSON.stringify({ token: this._token, scope: this._authorizedScope || '', tab, query });
  },
  prefetchDashboardTab(event) {
    const tab = event?.currentTarget?.dataset?.tab;
    if (tab && tab !== this.data.activeTab && ['customers', 'materials', 'shares'].includes(tab)) {
      const target = tab === 'customers'
        ? (this.data.customerViewMode === 'people' ? 'customers-people' : 'customers-visits')
        : tab;
      this.startDashboardPrefetch(target);
    }
  },
  startDashboardPrefetch(tab) {
    if (!this._token || this._visible === false || !['customers-people', 'customers-visits', 'materials', 'shares'].includes(tab)) return;
    if (tab === 'materials' && this.data.contentFilter) return;
    const query = this.dashboardPrefetchQuery(tab);
    if (!query) return;
    const key = this.dashboardPrefetchKey(tab, query);
    this._dashboardPrefetch = this._dashboardPrefetch || new Map();
    const existing = this._dashboardPrefetch.get(key);
    if (existing && Date.now() - existing.startedAt < 5000) return existing.promise;
    const loader = tab === 'materials' ? api.listMyContentStats : tab === 'shares' ? api.listMyShares : tab === 'customers-people' ? api.listMyVisitors : api.listMyVisits;
    const request = api.presentWorkbenchAuthorization ? { ...query, with_authorization: 1 } : query;
    const token = this._token;
    const promise = Promise.resolve(loader(request)).then(page => {
      if (this._visible === false || token !== this._token || token !== String(wx.getStorageSync('token') || '')) return null;
      let grant = {};
      if (page?.workbench_authorization && api.presentWorkbenchAuthorization) {
        const authorization = api.presentWorkbenchAuthorization(page.workbench_authorization);
        if (!authorization.allowed) return null;
        const scope = JSON.stringify(authorization);
        if (this._authorizedScope && this._authorizedScope !== scope) return null;
        grant = { authorization, authorizationLoading: false };
      }
      return { page, grant };
    }).catch(() => null);
    this._dashboardPrefetch.set(key, { startedAt: Date.now(), tab, query, promise });
    return promise;
  },
  takeDashboardPrefetch(tab) {
    const query = this.dashboardPrefetchQuery(tab);
    if (!query || !this._dashboardPrefetch) return null;
    const key = this.dashboardPrefetchKey(tab, query);
    const entry = this._dashboardPrefetch.get(key);
    this._dashboardPrefetch.delete(key);
    if (!entry || Date.now() - entry.startedAt >= 5000) return null;
    return entry.promise;
  },
  narrowDates() { return this.selectRange({ detail: { value: 4 } }); },
  selectRange(event) {
    const index = Number(event.currentTarget && event.currentTarget.dataset.index !== undefined ? event.currentTarget.dataset.index : event.detail.value), days = [0, 3, 7, 30][index];
    if (index === 4) { this.setData({ rangeIndex: 4, customRangeOpen: true }); return; }
    if (days === undefined) return;
    this.invalidateMaterialSummary();
    this._hasRoutedRange = false;
    this._drillAsOf = ''; this.clearShareWindow();
    const range = visitRange(days);
    ['customers', 'materials', 'shares'].forEach(tab => this.bumpEpoch(tab));
    this._loadedTabs = {};
    this.setData({ rangeIndex: index, customRangeOpen: false, filterStart: range.start, filterEnd: range.end, customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false, customerVisits: [], customers: [], materials: [], items: [], customerVisitsCursor: '', customerVisitsAsOf: '', customers_cursor: '', customers_as_of: '', materials_cursor: '', materials_as_of: '', next_cursor: '', as_of: '', metric_version: '', customerVisitError: '', customerError: '', materialError: '', error: '' });
    return this.reloadActive();
  },
  setCustomStart(event) { this.setData({ customStartDate: event.detail.value }); },
  setCustomEnd(event) { this.setData({ customEndDate: event.detail.value }); },
  applyCustomRange() {
    const range = customRange(this.data.customStartDate, this.data.customEndDate);
    if (!range) { wx.showToast({ title: '请选择正确的起止日期', icon: 'none' }); return Promise.resolve(); }
    this.invalidateMaterialSummary();
    this._drillAsOf = ''; this.clearShareWindow(); ['customers', 'materials', 'shares'].forEach(tab => this.bumpEpoch(tab)); this._loadedTabs = {};
    this.setData({ rangeIndex: 4, customRangeOpen: false, filterStart: range.start, filterEnd: range.end, customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false, customerVisits: [], customers: [], materials: [], items: [], customerVisitsCursor: '', customerVisitsAsOf: '', customers_cursor: '', customers_as_of: '', materials_cursor: '', materials_as_of: '', next_cursor: '', as_of: '', metric_version: '', customerVisitError: '', customerError: '', materialError: '', error: '' });
    return this.reloadActive();
  },
  selectIntent(event) {
    const index = Number(event.detail.value), intent = ['', 'high', 'medium', 'low', 'unknown'][index];
    if (intent === undefined) return;
    this.setData({ intentIndex: index, customerIntent: intent });
    return this.reloadCustomerView();
  },
  selectSource(event) {
    const index = Number(event.detail.value), channel = visitChannels[index];
    if (channel === undefined) return;
    this.bumpEpoch('materials');
    if (this._loadedTabs) this._loadedTabs.materials = false;
    this.setData({ sourceIndex: index, customerChannel: channel, materials: [], materials_cursor: '', materials_as_of: '' });
    return this.reloadCustomerView();
  },
  selectSort(event) { const index = Number(event.detail.value); if (index < 0 || index > 2) return; this.setData({ sortIndex: index }); return this.loadCustomers(true); },
  setMaterialQuery(event) { this.setData({ materialQuery: event.detail.value }); },
  switchMaterialKind(event) {
    const kind = event.currentTarget.dataset.kind;
    if (this.data.collectionID || !['content', 'collection'].includes(kind) || kind === this.data.materialKind) return;
    this.setData({ materialKind: kind, materialQuery: '', materials: [] });
    return this.loadMaterials(true);
  },
  setCollectionVersions(versions, selected = this.data.collectionVersion) {
    const known = new Set(versions.map(publishedVersion).filter(Boolean));
    if (selected) known.add(selected);
    const values = [0, ...Array.from(known).sort((a, b) => b - a)];
    this.setData({ collectionVersion: selected, collectionVersionValues: values,
      collectionVersionLabels: values.map(version => version ? 'V' + version : '全部版本'),
      collectionVersionIndex: values.indexOf(selected) });
  },
  selectCollectionVersion(event) {
    const index = Number(event.detail.value);
    const version = this.data.collectionVersionValues[index];
    if (!this.data.collectionID || version === undefined || version === this.data.collectionVersion) return;
    this.setData({ collectionVersion: version, collectionVersionIndex: index, materials: [] });
    return this.loadMaterials(true);
  },
  goContents() { wx.navigateTo({ url: '/pages/contentworkbench/contentworkbench' }); },
  clearContentFilter() { this.clearShareWindow(); this.setData({ contentFilter: '', contentVersion: 0, contentRoute: '', contentTitle: '' }); return this.reloadActive(); },
  invalidateMaterialSummary() { if (this.data.materialSummary) this.setData({ materialSummary: { ...this.data.materialSummary, countsCurrent: false } }); },
  openMaterial(event) {
    const item = this.data.materials[Number(event.currentTarget.dataset.index)];
    if (!item || !item.content_id) return;
    if (item.route_key === COLLECTION_READER && !this.data.collectionID) {
      wx.navigateTo({ url: '/pages/sharevisits/sharevisits?tab=materials&collection_id=' + encodeURIComponent(item.content_id) + '&collection_version=' + item.content_version + '&title=' + encodeURIComponent(item.title) + this.materialWindowQuery() });
      return;
    }
    const account = String(wx.getStorageSync('token') || '');
    const summary = { ...item, partial: this.data.materialEventsTruncated, content_version: Number(item.content_version || 1), route_key: String(item.route_key || ''), summary_as_of: this.data.materials_as_of || this._windowAsOf || '', summary_start: this.data.filterStart, summary_end: this.data.filterEnd };
    wx.navigateTo({ url: this.materialDrillURL(item, 'customers'), success: result => { if (account === String(wx.getStorageSync('token') || '') && result.eventChannel && result.eventChannel.emit) result.eventChannel.emit('materialContext', summary); } });
  },
  openFilteredMaterialShares() {
    wx.navigateTo({ url: this.materialDrillURL({ content_id: this.data.contentFilter, content_version: this.data.contentVersion, route_key: this.data.contentRoute, title: this.data.contentTitle }, 'shares') });
  },
  openMaterialShares(event) { const item = this.data.materials[Number(event.currentTarget.dataset.index)]; if (item && item.content_id) wx.navigateTo({ url: this.materialDrillURL(item, 'shares') }); },
  materialDrillURL(item, tab) { return '/pages/sharevisits/sharevisits?tab=' + tab + '&view_mode=people&content_id=' + encodeURIComponent(item.content_id) + '&content_version=' + encodeURIComponent(String(item.content_version || 1)) + '&route_key=' + encodeURIComponent(item.route_key || '') + '&title=' + encodeURIComponent(item.title) + this.materialWindowQuery(); },
  shareWindowQuery() {
    return this.data.shareWindowCursor ? '&share_cursor=' + encodeURIComponent(this.data.shareWindowCursor) : '';
  },
  materialWindowQuery() {
    const channel = this.data.customerChannel;
    const source = channel && channel !== 'project' ? '&channel=' + encodeURIComponent(channel) : '';
    return source + '&range_index=' + this.data.rangeIndex + '&start=' + encodeURIComponent(this.data.filterStart || '') + '&end=' + encodeURIComponent(this.data.filterEnd || '') + '&as_of=' + encodeURIComponent(this.data.materials_as_of || this._windowAsOf || '') + this.shareWindowQuery(); },
  // 每个 Tab 独立 epoch：慢响应不会覆盖其它 Tab 的新响应，Tab 间互不作废。
  bumpEpoch(which) {
    if (which === 'customers') {
      this._readQuery = null;
      this._readSummary = null;
    }
    const key = { customers: '_epochCustomers', materials: '_epochMaterials', shares: '_epochShares' }[which];
    this[key] = (this[key] || 0) + 1;
    return this[key];
  },
  async onShow() {
    wx.hideShareMenu();
    this._visible = true;
    this.clearDashboardPrefetch();
    const requestId = this._authorizationRequest = (this._authorizationRequest || 0) + 1;
    this.setData({ authorization: null, authorizationLoading: true, authorizationError: '' });
    const token = String(wx.getStorageSync('token') || '');
    const tokenChanged = this._tokenInitialized === true && this._token !== token;
    // The opener's material summary is valid only on the first entry.
    // Even the same organization may have withdrawn a material grant since.
    if (this._tokenInitialized) this.closeMaterialContext();
    if (tokenChanged) {
      this.setData({ materialSummary: null, collectionTitle: '' });
      this.setCollectionVersions([], 0);
      this._drillAsOf = '';
      this.clearShareWindow();
    }
    if (tokenChanged) this.setData({ contentTitle: '', customerQuery: '', materialQuery: '', shareQuery: '', customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false, customerVisits: [], customers: [], materials: [], items: [], customerVisitsCursor: '', customerVisitsAsOf: '', customers_cursor: '', customers_as_of: '', materials_cursor: '', materials_as_of: '', next_cursor: '', as_of: '', customerVisitError: '', customerError: '', materialError: '', error: '' });
    this._token = token;
    this._tokenInitialized = true;
    ['customers', 'materials', 'shares'].forEach(which => this.bumpEpoch(which));
    this.setData({ loginRequired: !this._token });
    if (!this._token) { this.clearAuthorizedData(); this.setData({ authorizationLoading: false }); return; }
    // A current API can verify the workbench grant in the list response.
    // Until both are available, keep the entire private view behind the gate.
    if (api.presentWorkbenchAuthorization) return this.loadActiveDashboard();
    try {
      const authorization = await api.workbenchAuthorization();
      if (requestId !== this._authorizationRequest || token !== String(wx.getStorageSync('token') || '') || this._visible === false) return;
      // Keep the old list behind the authorization gate until the same grant is confirmed.
      const scope = JSON.stringify(authorization);
      if (this._authorizedScope && this._authorizedScope !== scope) {
        this.clearAuthorizedData();
        this.clearShareWindow();
      }
      this._authorizedScope = scope;
      this.setData({ authorization, authorizationLoading: false });
      if (!authorization.allowed) { this.clearAuthorizedData(); return; }
    } catch (error) {
      if (requestId !== this._authorizationRequest || token !== String(wx.getStorageSync('token') || '') || this._visible === false) return;
      this.clearAuthorizedData();
      this.setData({ authorizationLoading: false, authorizationError: error.message || '暂时无法确认工作台授权，请重试。', loginRequired: error.statusCode === 401 });
      return;
    }
    void this.loadMaterialSummaryCover(token);
    void this.loadActiveDashboard();
  },
  loadActiveDashboard() {
    // 每次 onShow 刷新当前激活 Tab（旧页语义：onShow 必重拉）；其余 Tab 待切换时再拉。
    this._loadedTabs = {};
    if (this.data.activeTab === 'customers') {
      this.refreshCurrentCustomerWindow();
      return this.reloadCustomerView(this._epochCustomers);
    } else if (this.data.activeTab === 'shares') return this.loadShares(true, this._epochShares);
    else if (this.data.activeTab === 'materials') return this.loadMaterials(true, this._epochMaterials);
  },
  async readDashboard(load, query, epoch, tab) {
    if (!api.presentWorkbenchAuthorization) return { page: await load(query) };
    const entering = this.data.authorizationLoading;
    let page, authorization, listError;
    try {
      page = await load({ ...query, with_authorization: 1 });
    } catch (error) {
      // A deployment can disable the optional customer endpoints and still
      // allow the independent share list. Recheck access before showing tabs.
      if (!entering || [401, 403, 428].includes(error.statusCode)) throw error;
      listError = error;
    }
    if (!this.tokenAlive(epoch, tab)) return {};
    if (page?.workbench_authorization) {
      authorization = api.presentWorkbenchAuthorization(page.workbench_authorization);
    } else if (entering) {
      // A previous server verifies the list but does not identify its grant.
      // Re-read after authorization so a switch cannot expose the first result.
      authorization = await api.workbenchAuthorization();
      if (!this.tokenAlive(epoch, tab)) return {};
      if (authorization.allowed && !listError) page = await load(query);
      if (!this.tokenAlive(epoch, tab)) return {};
    } else return { page };
    if (!authorization.allowed) throw Object.assign(new Error(authorization.message || '工作台授权不可用'), { statusCode: 403 });
    const scope = JSON.stringify(authorization);
    if (this._authorizedScope && this._authorizedScope !== scope) {
      this.clearShareWindow();
      this.setData({ contentTitle: '', collectionTitle: '', materialSummary: null });
      this.setCollectionVersions([], 0);
      if (!entering) throw Object.assign(new Error('授权范围已变化，请刷新。'), { statusCode: 403 });
    }
    if (this.data.contentFilter && !query.cursor && !query.read_summary && !page?.items?.length) this.closeMaterialContext();
    if (entering) {
      // A revoked material grant can narrow the visible rows even when the
      // organization is unchanged. Do not reopen other tabs with stale rows.
      this.clearDashboardRows();
      void this.loadMaterialSummaryCover(this._token);
    }
    this._authorizedScope = scope;
    const grant = { authorization, authorizationLoading: false };
    if (listError) {
      this.setData(grant);
      throw listError;
    }
    return { page, grant };
  },
  current(epoch) { return this.tokenAlive(epoch, 'customers'); },
  // A refresh can keep the current rows and their detail links. Never reuse them
  // across a new filter, explicit snapshot, window, account or authorization.
  refreshRows(field, snapshot, query) {
    const key = JSON.stringify({ ...query, as_of: this._drillAsOf || '', window: this.data.shareWindowIndex });
    this._listQueries = this._listQueries || {};
    const same = this._listQueries[field] === key;
    this._listQueries[field] = key;
    return same ? {} : { [field]: [], [snapshot]: '' };
  },
  clearAuthorizedData() {
    this.clearDashboardPrefetch();
    this._listQueries = {};
    ['customers', 'materials', 'shares'].forEach(which => this.bumpEpoch(which));
    this.closeMaterialContext();
    this.setData({ collectionTitle: '' });
    this.setCollectionVersions([], 0);
    this.clearDashboardRows();
  },
  clearDashboardRows(next = {}) {
    this.setData({ customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false, customerVisits: [], customers: [], materials: [], items: [],
      customerVisitsCursor: '', customers_cursor: '', materials_cursor: '', next_cursor: '',
      customerVisitsAsOf: '', customers_as_of: '', materials_as_of: '', as_of: '', metric_version: '',
      customerVisitLoading: false, customerLoading: false, materialLoading: false, loading: false,
      customerVisitLoadingMore: false, customerLoadingMore: false, materialLoadingMore: false, loadingMore: false, ...next });
  },
  authorizationFailure(error) {
    if (!this.data.authorizationLoading && ![401, 403, 428].includes(error.statusCode)) return false;
    this._authorizationRequest = (this._authorizationRequest || 0) + 1;
    this.clearAuthorizedData();
    this.setData({ authorization: null, authorizationLoading: false, authorizationError: error.message || '请联系管理员重新授权。', loginRequired: error.statusCode === 401 });
    return true;
  },
  retryAuthorization() { return this.onShow(); },
  onHide() {
    this._visible = false;
    this.clearDashboardPrefetch();
    this._authorizationRequest = (this._authorizationRequest || 0) + 1;
    ['customers', 'materials', 'shares'].forEach(which => this.bumpEpoch(which));
    this.setData({ authorizationLoading: true, ...emptyForwarding });
    this.closeMaterialContext();
    this.cancelShareSwipe();
    this._shareDeleteDialog = null;
    this._suppressShareTap = null;
    if (this._shareQueryTimer) clearTimeout(this._shareQueryTimer);
    ['customers', 'materials', 'shares'].forEach(which => this.bumpEpoch(which));
    this.setData({ shareSwipeID: '', deletingShareID: '' });
  },
  onUnload() { this.onHide(); },
  tokenAlive(epoch, which) {
    const map = { customers: '_epochCustomers', materials: '_epochMaterials', shares: '_epochShares' };
    return this._visible !== false && epoch === this[map[which]] && this._token === String(wx.getStorageSync('token') || '');
  },
  onPullDownRefresh() {
    this.invalidateMaterialSummary();
    this._drillAsOf = ''; if (this.data.activeTab !== 'shares') this.clearShareWindow();
    this.refreshRollingRange();
    return Promise.resolve(this.onShow()).finally(() => wx.stopPullDownRefresh());
  },
  switchTab(event) {
    if (!this.data.authorization?.allowed || this.data.authorizationLoading) return;
    const tab = event.currentTarget.dataset.tab;
    if (tab === this.data.activeTab) {
      if (tab === 'customers' && this._token) this.refreshCurrentCustomerWindow();
      return this.reloadActive();
    }
    if (!['customers', 'materials', 'shares'].includes(tab)) return;
    const prefetchTab = tab === 'customers'
      ? (this.data.customerViewMode === 'people' ? 'customers-people' : 'customers-visits')
      : tab;
    const prefetched = this.takeDashboardPrefetch(prefetchTab);
    this._loadedTabs = this._loadedTabs || {};
    this.cancelShareSwipe();
    if (tab === 'materials' && this.data.contentFilter) {
      this.clearShareWindow();
      this._loadedTabs.materials = false;
    }
    if (api.presentWorkbenchAuthorization) {
      // Returning to a previously loaded tab must still check current access.
      // Clear rows before changing the visible tab, including same-org revocations.
      this.resetDashboardSelection(tab);
      if (tab === 'materials') return this.loadMaterials(true, this._epochMaterials, prefetched);
      if (tab === 'shares') return this.loadShares(true, this._epochShares, prefetched);
      return this.reloadCustomerView(undefined, prefetched);
    }
    this.setData({ activeTab: tab, navigationTitle: this.tabTitle(tab), shareSwipeID: '' });
    if (!this._token) return;
    if (tab === 'customers' && (this.refreshCurrentCustomerWindow() || (this.data.readPage && !this._readQuery) || (!this.data.customerVisits.length && !this.data.customers.length && !this.data.customerVisitError && !this.data.customerError))) return this.reloadCustomerView(undefined, prefetched);
    if (tab === 'materials' && !this._loadedTabs.materials) { this._loadedTabs.materials = true; return this.loadMaterials(true, undefined, prefetched); }
    if (tab === 'shares' && !this._loadedTabs.shares) { this._loadedTabs.shares = true; return this.loadShares(true, undefined, prefetched); }
  },
  resetDashboardSelection(tab, mode = this.data.customerViewMode) {
    ['customers', 'shares', 'materials'].forEach(name => this.bumpEpoch(name));
    this.clearDashboardPrefetch();
    this.clearDashboardRows({
      activeTab: tab, customerViewMode: mode, navigationTitle: this.tabTitle(tab), shareSwipeID: '',
      customerVisitLoading: tab === 'customers' && mode === 'visits',
      customerLoading: tab === 'customers' && mode === 'people',
      materialLoading: tab === 'materials', loading: tab === 'shares',
    });
    this._loadedTabs = {};
  },
  clearShareWindow(asOf = '') {
    this.clearDashboardPrefetch();
    this._shareWindows = ['']; this._windowAsOf = asOf;
    this.setData({ shareWindowCursor: '', shareWindowIndex: 0, shareWindowNext: '' });
  },
  acceptShareWindow(page, material = false) {
    if (material) this.setData({ materialEventsTruncated: page.events_truncated === true });
    else {
      const pending = page.summary_pending === true;
      const partial = page.events_truncated === true || page.project_activities_truncated === true;
      const accounts = Number(page.identified_count || 0), anonymous = Number(page.anonymous_count || 0);
      const summary = !pending && page.view_count > 0 ? (partial ? '已统计 ' : '') + '账号 ' + accounts + ' · 匿名 ' + anonymous + ' · 查看 ' + page.view_count + ' 次' : '';
      const projectOnly = Number(page.project_only_count || 0);
      const customerBreakdown = !partial && projectOnly > 0 && projectOnly <= accounts
        ? '看过公开内容的账号 ' + (accounts - projectOnly) + ' · 仅看项目 ' + projectOnly : '';
      const forwardingToday = todayForwarding(page);
      this.setData({ forwardingToday, forwardingCustomers: Number(page.forwarding_customers || forwardingToday.length),
        summaryPending: pending, summaryError: '', intentTruncated: page.intent_truncated === true,
        intentWindowDays: Number(page.intent_window_days || 0),
        customerSummary: summary, customerBreakdown, eventsTruncated: page.events_truncated === true,
        projectActivitiesTruncated: page.project_activities_truncated === true });
    }
    this._windowAsOf = page.as_of || this._windowAsOf;
    // 新接口按阅读记录分页。仅旧接口返回的分享窗口可继续传给详情。
    if (!page.share_window) return this.clearShareWindow(this._windowAsOf);
    const rebound = page.share_window.current_cursor || '';
    if (rebound) {
      this._shareWindows = this._shareWindows || [''];
      this._shareWindows[this.data.shareWindowIndex] = rebound;
    }
    this.setData({ shareWindowCursor: rebound || this.data.shareWindowCursor, shareWindowNext: page.share_window.next_cursor || '' });
  },
  nextShareWindow() {
    if (!this.data.shareWindowNext) return;
    this._shareWindows = (this._shareWindows || ['']).slice(0, this.data.shareWindowIndex + 1);
    this._shareWindows.push(this.data.shareWindowNext);
    return this.changeShareWindow(this.data.shareWindowIndex + 1);
  },
  previousShareWindow() { if (this.data.shareWindowIndex > 0) return this.changeShareWindow(this.data.shareWindowIndex - 1); },
  resetShareWindow() { this._shareWindows = [(this._shareWindows || [''])[0] || '']; return this.changeShareWindow(0); },
  changeShareWindow(index) {
    ['customers', 'materials'].forEach(tab => this.bumpEpoch(tab)); this._loadedTabs = {};
    this.setData({ shareWindowIndex: index, shareWindowCursor: (this._shareWindows || [''])[index] || '', shareWindowNext: '', customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, materialEventsTruncated: false, customerVisits: [], customers: [], materials: [], customerVisitsCursor: '', customerVisitsAsOf: '', customers_cursor: '', materials_cursor: '', customers_as_of: '', materials_as_of: '' });
    if (this.data.activeTab === 'customers') this.refreshCurrentCustomerWindow();
    return this.data.activeTab === 'materials' ? this.loadMaterials(true) : this.reloadCustomerView();
  },
  reloadActive() {
    if (!this.data.authorization?.allowed || this.data.authorizationLoading) return this.onShow();
    const tab = this.data.activeTab;
    if (tab === 'customers') return this.reloadCustomerView();
    else if (tab === 'materials') this.loadMaterials(true);
    else this.loadShares(true);
  },

  // ===== 客户 Tab（my-visitors 意向榜） =====
  chooseCustomerView() {
    if (this.data.activeTab !== 'customers') this.refreshCurrentCustomerWindow();
    // The action sheet is the user's decision time. Warm the mode they are
    // most likely to switch to while the sheet is visible, then hand that
    // exact request to the selected loader if it is chosen.
    const warmMode = this.data.customerViewMode === 'people' ? 'customers-visits' : 'customers-people';
    const prefetched = this.startDashboardPrefetch(warmMode);
    wx.showActionSheet({
      itemColor: '#744125', itemList: ['查看记录', '按客户汇总'],
      success: result => {
        const mode = ['visits', 'people'][Number(result.tapIndex)];
        if (!mode) return;
        const prefetchTab = mode === 'people' ? 'customers-people' : 'customers-visits';
        const handoff = mode !== this.data.customerViewMode && prefetchTab === warmMode ? prefetched : null;
        if (api.presentWorkbenchAuthorization && (this.data.activeTab !== 'customers' || mode !== this.data.customerViewMode)) this.resetDashboardSelection('customers', mode);
        else this.setData({ activeTab: 'customers', customerViewMode: mode });
        this.reloadCustomerView(undefined, handoff);
      },
    });
  },
  reloadCustomerView(suppliedEpoch, prefetched) {
    const epoch = typeof suppliedEpoch === 'number' ? suppliedEpoch : undefined;
    return this.data.customerViewMode === 'people' ? this.loadCustomers(true, epoch, prefetched) : this.loadCustomerVisits(true, epoch, prefetched);
  },
  // 操作入口不推进 epoch：loader 在通过锁检查后才自动分配（codex 复审 P1：先 bump 再被锁挡会作废在途请求）。
  setCustomerQuery(e) { this.setData({ customerQuery: e.detail.value }); },
  toggleIntent() { this.setData({ customerIntent: this.data.customerIntent === 'high' ? '' : 'high' }); this.loadCustomers(true); },
  reloadCustomers() { return this.loadCustomers(true); },
  loadMoreCustomers() { return this.loadCustomers(false); },
  async loadCustomers(reset, suppliedEpoch, prefetched) {
    if (!this._token) return;
    if (!reset && (this._customerMorePending || !this.data.customers_cursor)) return;
    const epoch = suppliedEpoch || this.bumpEpoch('customers');
    if (reset && this._customerMorePending && !this.tokenAlive(this._customerMorePending, 'customers')) this._customerMorePending = false;
    const query = { limit: 20, ...this.filterQuery(), sort: ['last_visit', 'page_views', 'visible_ms'][this.data.sortIndex || 0], as_of: (!reset && this.data.customers_as_of) || this._windowAsOf || undefined };
    if (this.data.customerChannel) query.channel = this.data.customerChannel;
    if (this.data.customerIntent) query.intent = this.data.customerIntent;
    if (this.data.customerQuery) query.q = this.data.customerQuery;
    if (!reset) query.cursor = this.data.customers_cursor;
    if (reset) this.setData({ customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, customerLoading: true, customerError: '', customers_cursor: '', ...this.refreshRows('customers', 'customers_as_of', query) });
    else { this._customerMorePending = epoch; this.setData({ customerLoadingMore: true }); }
    try {
      let result = prefetched ? await prefetched : null;
      if (!result) result = await this.readDashboard(api.listMyVisitors, query, epoch, 'customers');
      const { page, grant } = result;
      if (!this.tokenAlive(epoch, 'customers')) return;
      this.acceptShareWindow(page);
      const rows = (page.items || []).map(item => {
        const level = !page.intent_truncated && item.intent && item.intent.level ? item.intent.level : '';
        const projectActivityCount = Number(item.project_activity_count || 0);
        const publicViews = Number(item.page_views || 0), projectViews = Number(item.project_views || 0);
        const views = publicViews + projectViews;
        const partial = page.events_truncated || page.project_activities_truncated;
        const durationText = visitDuration(item.visible_ms, item.visible_ms_available);
        return {
          visitor_key: item.visitor_key,
          ...visitorPresentation(item),
          project_activity_count: projectActivityCount, views,
          activity_summary_text: projectViews ? (partial ? '已统计 ' : '') + [publicViews ? '公开内容' + publicViews + '次' : '', '项目查看' + projectViews + '次'].filter(Boolean).join(' · ') : views > 0 ? `${partial ? '已统计' : '累计'}${views}次 · 停留${durationText}` : projectActivityCount > 0 ? `${projectActivityCount}条项目动态` : '暂无访问记录',
          intent_level: level, intent_text: visitIntentText(level),
          last_visit_text: displayTime(item.last_visit), last_visit_short_text: compactTime(item.last_visit),
          duration_text: durationText,
        };
      });
      this.setData({
        ...grant, customers: reset ? rows : this.data.customers.concat(rows),
        customers_cursor: page.next_cursor || '',
        customers_as_of: page.as_of || (reset ? '' : this.data.customers_as_of),
        customerLoading: false, customerLoadingMore: false, customerError: '',
      });
    } catch (error) {
      if (this.tokenAlive(epoch, 'customers') && !this.authorizationFailure(error)) this.setData({ customerError: error.message || '客户加载失败', customerLoading: false, customerLoadingMore: false });
    // 锁只由持有者释放（codex 复审 P2：reset 不持分页锁，不得误清新分页的锁）；loading UI 态仅在请求存活时重置。
    } finally { if (this._customerMorePending === epoch) this._customerMorePending = false; if (this.tokenAlive(epoch, 'customers')) this.setData({ customerLoading: false, customerLoadingMore: false }); }
  },
  openCustomer(event) {
    const item = this.data.customers[Number(event.currentTarget.dataset.index)];
    const url = this.visitDetailURL(item, this.data.customers_as_of);
    if (url) wx.navigateTo({ url });
  },
  reloadCustomerVisits() { return this.loadCustomerVisits(true); },
  loadMoreCustomerVisits() { return this.loadCustomerVisits(false); },
  retryVisitSummary() {
    if (!this.data.readPage) return this.reloadCustomerVisits();
    if (!this.data.summaryPending) return this.loadReadSummary(this._epochCustomers);
  },
  matchedReadSummary(key, visitor) {
    const entry = this._readSummary?.get(key);
    if (entry && (!entry.visitor || entry.visitor === visitor)) return entry.fields;
  },
  async loadReadSummary(epoch, initial) {
    const query = this._readQuery;
    if (!query || !this.current(epoch)) return;
    this.setData({ summaryPending: true, summaryError: '' });
    try {
      const summary = initial?.read_summary === true && initial.as_of === query.as_of
        ? initial : (await this.readDashboard(api.listMyVisits, { ...query, read_summary: 1 }, epoch, 'customers')).page;
      if (!this.current(epoch)) return;
      if (!summary.read_summary || summary.as_of !== query.as_of) throw new Error('汇总快照不一致');
      // The summary can finish after more pages. Keep the live row order, covers and cursor.
      this._readSummary = new Map();
      for (const item of summary.items || []) {
        if (item.view_id) this._readSummary.set(readKey(item), { visitor: item.visitor?.visitor_key, fields: visitSummaryFields(item, summary) });
      }
      this.acceptShareWindow(summary);
      this.patchVisitRows(row => this.matchedReadSummary(row.visit_key, row.visitor_key));
    } catch (error) {
      if (!this.current(epoch) || this.authorizationFailure(error)) return;
      this.setData({ summaryPending: false, summaryError: '汇总暂时不可用，仍可查看明细。' });
    }
  },
  async loadCustomerVisits(reset, suppliedEpoch, prefetched) {
    if (!this._token) return;
    if (!reset && (this._customerVisitMorePending || !this.data.customerVisitsCursor)) return;
    const epoch = typeof suppliedEpoch === 'number' ? suppliedEpoch : (reset ? this.bumpEpoch('customers') : this._epochCustomers);
    if (!epoch || !this.current(epoch)) return;
    const continuing = !reset && this.data.readPage;
    const query = { limit: 20, ...this.filterQuery(), as_of: (!reset && this.data.customerVisitsAsOf) || this._windowAsOf || undefined };
    if (this.data.customerIntent) query.intent = this.data.customerIntent;
    if (this.data.customerChannel) query.channel = this.data.customerChannel;
    if (this.data.customerQuery) query.q = this.data.customerQuery;
    if (!reset) query.cursor = this.data.customerVisitsCursor;
    if (reset) {
      this._customerVisitMorePending = false;
      this.setData({ customerSummary: '', customerBreakdown: '', ...emptyForwarding, ...emptyStatus, customerVisitLoading: true, customerVisitLoadingMore: false, customerVisitError: '', customerVisitsCursor: '', ...this.refreshRows('customerVisits', 'customerVisitsAsOf', query) });
    } else {
      this._customerVisitMorePending = epoch;
      this.setData({ customerVisitLoadingMore: true, customerVisitMoreError: '' });
    }
    try {
      const preview = reset && !query.q && !query.intent && !query.channel && !query.content_id && !query.route_key && !query.share_cursor;
      const request = continuing ? { ...this._readQuery, cursor: query.cursor, read_page: 1 }
        : preview ? { ...query, preview: 1, read_page: 1 } : query;
      let result = prefetched ? await prefetched : null;
      if (!result) result = await this.readDashboard(api.listMyVisits, request, epoch, 'customers');
      const { page, grant } = result;
      if (!this.current(epoch)) return;
      if (continuing && (!page.read_page || page.as_of !== request.as_of || page.next_cursor === request.cursor)) {
        throw Object.assign(new Error('明细游标无效'), { statusCode: 409 });
      }
      if (preview && page.read_page) {
        if (!page.as_of) throw new Error('缺少明细截止时间，请刷新。');
        this._readQuery = { ...query, as_of: page.as_of };
      }
      this.presentCustomerVisits(page, reset, epoch, grant);
      if (preview && page.summary_pending && page.as_of) {
        if (page.read_page) return this.loadReadSummary(epoch, page.initial_summary);
        const complete = await api.listMyVisits({ ...query, as_of: page.as_of });
        if (this.current(epoch)) this.presentCustomerVisits(complete, true, epoch);
      }
    } catch (error) {
      if (!this.current(epoch) || this.authorizationFailure(error)) return;
      if (continuing && (error.statusCode === 400 || error.statusCode === 409)) {
        this.clearAuthorizedData();
        this.clearShareWindow();
        this.setData({ customerVisitError: '查询条件或查看权限已变化，请刷新查看记录。' });
      } else if (!reset) {
        this.setData({ customerVisitMoreError: error.message || '下一页加载失败' });
      } else if (this.data.summaryPending && this.data.customerVisits.length) {
        this.setData({ summaryPending: false, summaryError: '汇总加载失败，当前仅显示最近查看。' });
      } else {
        this.setData({ summaryPending: false, customerVisitError: error.message || '客户访问记录加载失败' });
      }
    } finally {
      if (!reset && this._customerVisitMorePending === epoch) this._customerVisitMorePending = false;
      if (this.current(epoch)) this.setData(reset ? { customerVisitLoading: false } : { customerVisitLoadingMore: false });
    }
  },
  presentCustomerVisits(page, reset, epoch, grant) {
    const reading = page.read_page === true;
    if (reset || !reading) this.acceptShareWindow(page);
    const rows = (page.items || []).map(item => {
      const visitor = item.visitor || {};
      const key = reading ? readKey(item) : item.view_id || [visitor.visitor_key, item.occurred_at, item.content_id].join(':');
      const watch = Number(item.video_watch_ms || 0), progressAvailable = item.progress_available === true;
      const durationText = watch > 0 ? '观看' + visitDuration(watch, item.video_watch_ms_available) : '停留' + visitDuration(item.visible_ms, item.visible_ms_available);
      const media = visitMedia(item.type, watch);
      const privateProjectView = item.kind === 'note_view' && !!item.project_id;
      return {
        check_code: item.check_code || '',
        visit_key: key, visitor_key: visitor.visitor_key || '',
        ...visitorPresentation(visitor),
        ...(this.matchedReadSummary(key, visitor.visitor_key) || visitSummaryFields(item, page)),
        title: displayTitle(item), occurred_at: item.occurred_at, occurred_text: displayVisitTime(item.occurred_at), occurred_short_text: compactTime(item.occurred_at),
        is_private_project_view: privateProjectView,
        project_context_text: privateProjectView ? [item.project_name, item.view_source === 'project' ? '项目内查看' : item.view_source === 'share' ? '分享卡查看' : item.view_source === 'package' ? (item.version_id ? '资料包内方案' : '资料包目录') : '专属项目'].filter(Boolean).join(' · ') : '',
        private_view_text: privateProjectView ? (item.version_id ? '查看方案' + (Number(item.revision || 0) > 0 ? ' · V' + Number(item.revision) : '') : '查看资料目录') : '',
        source_text: privateProjectView ? '' : visitSourceText(item.source, item.share_id, item.shared_by_me, item.share_relation),
        duration_short_text: privateProjectView ? '' : durationText,
        duration_text: privateProjectView ? '' : '本次' + durationText,
        progress_text: progressAvailable ? '进度' + Math.min(100, Math.max(0, Number(item.progress_pct || 0))) + '%' : '',
        coverAsset: item.cover || null, cover: '', cover_error: false, content_type: item.type || '', media_kind: media.kind, media_icon: media.icon,
        content_id: item.content_id || '', content_version: Number(item.content_version || 0), route_key: item.route_key || '',
        can_manage_preview: !privateProjectView && item.status === 'published' && item.route_key === 'pages/contentreader/contentreader' && !!item.content_id && Number(item.content_version || 0) > 0,
      };
    });
    const seen = new Set(reset ? [] : this.data.customerVisits.map(row => row.visit_key));
    const added = rows.filter(row => row.visit_key && !seen.has(row.visit_key) && seen.add(row.visit_key));
    const patch = { ...grant, readPage: reading, customerVisitsCursor: !reading && page.summary_pending ? '' : page.next_cursor || '',
      customerVisitsAsOf: page.as_of || (reset ? '' : this.data.customerVisitsAsOf), customerVisitLoading: false, customerVisitLoadingMore: false, customerVisitError: '' };
    // Re-sending the entire list on every append can exceed the setData size limit.
    if (reset) patch.customerVisits = added;
    else added.forEach((row, i) => { patch['customerVisits[' + (this.data.customerVisits.length + i) + ']'] = row; });
    this.setData(patch);
    if (reading || !page.summary_pending) this.loadCustomerVisitCovers(added, epoch);
  },
  patchVisitRows(changes) {
    const patch = {};
    this.data.customerVisits.forEach((row, i) => {
      const fields = changes(row);
      if (fields) for (const [name, value] of Object.entries(fields)) patch['customerVisits[' + i + '].' + name] = value;
    });
    if (Object.keys(patch).length) this.setData(patch);
  },
  async loadCustomerVisitCovers(rows, epoch) {
    const offset = this.data.customerVisits.length - rows.length;
    const queue = rows.map((item, i) => ({ item, index: offset + i })).filter(row => row.item.coverAsset?.kind === 'image');
    const worker = async () => {
      while (queue.length && this.tokenAlive(epoch, 'customers')) {
        const { item, index } = queue.shift(), asset = item.coverAsset; let cover = '';
        try {
          cover = await resolveTrackingCover(asset);
        } catch (error) {
          console.warn('[sharevisits] visit cover resolve failed', { view_id: item.visit_key, status: error && (error.statusCode || error.status || error.code) || 'unknown' });
        }
        if (!this.tokenAlive(epoch, 'customers')) return;
        if (this.data.customerVisits[index]?.visit_key !== item.visit_key) continue;
        this.setData({ ['customerVisits[' + index + '].cover']: cover, ['customerVisits[' + index + '].cover_error']: !cover });
      }
    };
    await Promise.all([worker(), worker()]);
  },
  avatarLoadError(event) {
    if (this._token !== String(wx.getStorageSync('token') || '')) return;
    const { visitor, avatar } = event.currentTarget.dataset;
    const fallback = row => row.visitor_key === visitor && row.avatar === avatar ? { ...row, avatar: '' } : row;
    if (this.data.readPage) {
      this.patchVisitRows(row => row.visitor_key === visitor && row.avatar === avatar && { avatar: '' });
      return;
    }
    this.setData({ customerVisits: this.data.customerVisits.map(fallback), customers: this.data.customers.map(fallback) });
  },
  materialSummaryCoverError(event) {
    if (this._token !== String(wx.getStorageSync('token') || '')) return;
    const summary = this.data.materialSummary, data = event.currentTarget.dataset;
    if (!summary || summary.content_id !== data.content || Number(summary.content_version || 1) !== Number(data.version || 1) || String(summary.route_key || '') !== String(data.route || '') || summary.cover !== data.cover) return;
    if (summary.content_id !== this.data.contentFilter || Number(summary.content_version || 1) !== Number(this.data.contentVersion || 1) || String(summary.route_key || '') !== String(this.data.contentRoute || '')) return;
    this.setData({ materialSummary: { ...summary, cover: '', coverError: true } });
  },
  materialCoverLoadError(event) {
    if (this._token !== String(wx.getStorageSync('token') || '')) return;
    const { key, cover } = event.currentTarget.dataset;
    this.setData({ materials: this.data.materials.map(row => row.content_key === key && row.cover === cover ? { ...row, cover: '', coverError: true } : row) });
  },
  onVisitCoverError(event) {
    if (this._token !== String(wx.getStorageSync('token') || '')) return;
    const { key, cover } = event.currentTarget.dataset;
    this.patchVisitRows(row => row.visit_key === key && row.cover === cover && { cover: '', cover_error: true });
  },
  toggleForwardingToday() {
    this.setData({ forwardingExpanded: !this.data.forwardingExpanded });
  },
  openForwarding(event) {
    if (!this.data.authorization?.allowed || this.data.authorizationLoading || !this._token || !this.current(this._epochCustomers)) return;
    const item = this.data.forwardingToday[Number(event.currentTarget.dataset.index)];
    const asOf = this.data.customerViewMode === 'people' ? this.data.customers_as_of : this.data.customerVisitsAsOf;
    const url = this.visitDetailURL(item, asOf);
    if (url) wx.navigateTo({ url: url + '&focus=forwarding' });
  },
  visitDetailURL(item, asOf = this.data.customerVisitsAsOf) {
    if (!item || !item.visitor_key) return '';
    const level = item.intent_level ? '&intent=' + encodeURIComponent(item.intent_level) : '';
    return '/pages/visitdetail/visitdetail?visitor=' + encodeURIComponent(item.visitor_key) + '&name=' + encodeURIComponent(item.nickname || '客户') + this.shareWindowQuery() + level + this.customerContextQuery() + this.materialContextQuery() + '&as_of=' + encodeURIComponent(asOf || '') + '&start=' + encodeURIComponent(this.data.filterStart || '') + '&end=' + encodeURIComponent(this.data.filterEnd || '');
  },
  explainVisit(event) {
    const epoch = this._epochCustomers;
    const item = this.data.customerVisits[Number(event.currentTarget.dataset.index)];
    if (!item?.check_code || !this.data.authorization?.allowed || this.data.authorizationLoading || !this._token || !this.current(epoch)) return;
    const reference = localDate(item.occurred_at) + ' ' + item.check_code;
    const evidence = item.is_private_project_view
      ? item.private_view_text + '。按项目阅读登记，查看不代表签收或确认。'
      : item.source_text + '。按页面实际显示登记。分享卡只能证明打开入口，无法确认最后转发人。';
    wx.showModal({
      title: '为什么有这条记录',
      content: evidence + '\n核查编号 ' + reference + '\n如记录有误，请向客服提供日期和编号，无需发送客户资料或私密链接。',
      confirmText: '复制编号', confirmColor: '#744125', cancelText: '关闭',
      success: result => {
        if (result.confirm && this.current(epoch) && this.data.authorization?.allowed) wx.setClipboardData({ data: reference });
      },
    });
  },
  openVisitCustomer(event) {
    const item = this.data.customerVisits[Number(event.currentTarget.dataset.index)], url = this.visitDetailURL(item);
    if (!url) return;
    const account = String(wx.getStorageSync('token') || '');
    wx.navigateTo({ url, success: result => {
      if (account === String(wx.getStorageSync('token') || '') && item.cover && result.eventChannel && result.eventChannel.emit) result.eventChannel.emit('customerContext', { visitor_key: item.visitor_key, content_id: item.content_id, content_version: item.content_version, route_key: item.route_key, cover: item.cover });
    } });
  },
  customerContextQuery() {
    const source = this.data.customerChannel ? '&channel=' + encodeURIComponent(this.data.customerChannel) : '';
    return source + '&range_index=' + this.data.rangeIndex;
  },
  materialContextQuery() { return (this.data.contentFilter ? '&content_id=' + encodeURIComponent(this.data.contentFilter) : '') + (this.data.contentVersion ? '&content_version=' + encodeURIComponent(String(this.data.contentVersion)) : '') + (this.data.contentRoute ? '&route_key=' + encodeURIComponent(this.data.contentRoute) : '') + (this.data.contentTitle ? '&content_title=' + encodeURIComponent(this.data.contentTitle) : ''); },
  openVisitContent(event) { const item = this.data.customerVisits[Number(event.currentTarget.dataset.index)]; if (!item || item.can_manage_preview !== true) return; wx.navigateTo({ url: '/pages/contentreader/contentreader?management_preview=1&content_id=' + encodeURIComponent(item.content_id) + '&content_version=' + encodeURIComponent(String(item.content_version)) }); },
  copyVisitCustomerName(event) { const item = this.data.customerVisits[Number(event.currentTarget.dataset.index)]; if (!item || !item.can_copy_name) return; wx.setClipboardData({ data: item.nickname, success: () => wx.showToast({ title: '客户名称已复制', icon: 'none' }) }); },

  // ===== 素材 Tab（my-content-stats 热度榜） =====
  reloadMaterials() { return this.loadMaterials(true); },
  loadMoreMaterials() { return this.loadMaterials(false); },
  async loadMaterials(reset, suppliedEpoch, prefetched) {
    if (!this._token) return;
    if (!reset && (this._materialMorePending || !this.data.materials_cursor)) return;
    const epoch = typeof suppliedEpoch === 'number' ? suppliedEpoch : (reset ? this.bumpEpoch('materials') : this._epochMaterials);
    if (!epoch) return;
    if (reset && this._materialMorePending && !this.tokenAlive(this._materialMorePending, 'materials')) this._materialMorePending = false;
    const { materialKind, collectionID, collectionVersion } = this.data;
    const query = { limit: 20, ...this.filterQuery(false), sort: 'visitor_count', material_kind: materialKind, as_of: (!reset && this.data.materials_as_of) || this._windowAsOf || undefined };
    if (collectionID) {
      query.content_id = collectionID;
      if (collectionVersion) query.content_version = collectionVersion;
    }
    if (this.data.customerChannel && this.data.customerChannel !== 'project') query.channel = this.data.customerChannel;
    if (this.data.materialQuery) query.q = this.data.materialQuery;
    if (!reset) query.cursor = this.data.materials_cursor;
    if (reset) this.setData({ materialEventsTruncated: false, materialLoading: true, materialError: '', materials_cursor: '', ...this.refreshRows('materials', 'materials_as_of', query) });
    else { this._materialMorePending = epoch; this.setData({ materialLoadingMore: true }); }
    try {
      let result = prefetched ? await prefetched : null;
      if (!result) result = await this.readDashboard(api.listMyContentStats, query, epoch, 'materials');
      const { page, grant } = result;
      if (!this.tokenAlive(epoch, 'materials')) return;
      this.acceptShareWindow(page, true);
      const rows = (page.items || []).filter(item => {
        if ((item.route_key === COLLECTION_READER) !== (materialKind === 'collection')) return false;
        return !collectionID || item.content_id === collectionID && (!collectionVersion || publishedVersion(item.content_version) === collectionVersion);
      }).map(item => ({
        content_key: item.route_key + '\x00' + (item.content_id || '') + ':' + (item.content_version || 0),
        content_id: item.content_id, content_version: item.content_version, route_key: item.route_key, coverAsset: item.cover || null, cover: '', coverError: false,
        title: displayTitle(item),
        visitor_count: Number(item.visitor_count || 0),
        views: Number(item.page_views || 0),
        directory_views: Number(item.directory_views || 0),
        content_views: Number(item.content_views || 0),
        status_text: item.route_key === COLLECTION_READER && ['已发布', '已撤回', '已失效'].includes(item.status) ? item.status : '',
        forwards: Number(item.forward_count || 0),
        last_visit_text: displayTime(item.last_visit) || '',
      }));
      if (collectionID) this.setCollectionVersions(Array.isArray(page.collection_versions) ? page.collection_versions : rows.map(item => item.content_version));
      this.setData({
        ...grant, materials: reset ? rows : this.data.materials.concat(rows),
        materials_cursor: page.next_cursor || '',
        materials_as_of: page.as_of || (reset ? '' : this.data.materials_as_of),
        materialLoading: false, materialLoadingMore: false, materialError: '',
      });
      this.loadListCovers(rows, epoch, 'materials');
    } catch (error) {
      if (this.tokenAlive(epoch, 'materials') && !this.authorizationFailure(error)) this.setData({ materialError: error.message || '素材热度加载失败', materialLoading: false, materialLoadingMore: false });
    } finally { if (this._materialMorePending === epoch) this._materialMorePending = false; if (this.tokenAlive(epoch, 'materials')) this.setData({ materialLoading: false, materialLoadingMore: false }); }
  },

  // ===== 分享 Tab（原 sharevisits 迁入） =====
  async loadListCovers(rows, epoch, tab) {
    const list = tab === 'shares' ? 'items' : 'materials';
    const key = tab === 'shares' ? 'share_id' : 'content_key';
    const queue = rows.filter(item => item.coverAsset && item.coverAsset.kind === 'image');
    const worker = async () => {
      while (queue.length && this.tokenAlive(epoch, tab)) {
        const item = queue.shift();
        let cover = '';
        try {
          cover = await resolveTrackingCover(item.coverAsset);
        } catch (error) {
          console.warn('[sharevisits] list cover resolve failed', { tab, id: item[key], status: error && (error.statusCode || error.status || error.code) || 'unknown' });
        }
        if (!this.tokenAlive(epoch, tab)) return;
        this.setData({ [list]: this.data[list].map(row => row[key] === item[key] ? { ...row, cover, coverError: !cover } : row) });
      }
    };
    await Promise.all([worker(), worker()]);
  },
  shareCoverLoadError(event) {
    if (this._token !== String(wx.getStorageSync('token') || '')) return;
    const { id, cover } = event.currentTarget.dataset;
    this.setData({ items: this.data.items.map(row => row.share_id === id && row.cover === cover ? { ...row, cover: '', coverError: true } : row) });
  },
  setShareQuery(e) { this.setData({ shareQuery: e.detail.value }); this._shareQueryTimer && clearTimeout(this._shareQueryTimer); this._shareQueryTimer = setTimeout(() => this.reloadShares(), 400); },
  reloadShares() { return this.loadShares(true); },
  async loadShares(reset, suppliedEpoch, prefetched) {
    if (!this._token) this._token = String(wx.getStorageSync('token') || '');
    if (!this._token) return;
    if (!reset && (this._shareMorePending || !this.data.next_cursor)) return;
    const epoch = typeof suppliedEpoch === 'number' ? suppliedEpoch : (reset ? this.bumpEpoch('shares') : this._epochShares);
    if (!reset) this._shareMorePending = epoch;
    if (reset && this._shareMorePending && !this.tokenAlive(this._shareMorePending, 'shares')) this._shareMorePending = false;
    const query = { limit: 20, ...this.filterQuery() };
    if (reset && (this._drillAsOf || this._windowAsOf)) query.as_of = this._drillAsOf || this._windowAsOf;
    if (this.data.shareQuery) query.q = this.data.shareQuery;
    if (!reset) Object.assign(query, { cursor: this.data.next_cursor, as_of: this.data.as_of, metric_version: this.data.metric_version });
    if (reset) this.setData({ loading: true, error: '', denied: false, next_cursor: '', metric_version: '', shareSwipeID: '', ...this.refreshRows('items', 'as_of', query) });
    else this.setData({ loadingMore: true, error: '' });
    try {
      let result = prefetched ? await prefetched : null;
      if (!result) result = await this.readDashboard(api.listMyShares, query, epoch, 'shares');
      const { page, grant } = result;
      if (!this.tokenAlive(epoch, 'shares')) return;
      const rows = (page.items || []).map(item => {
        const visitorCount = Number(item.visitor_count || 0);
        const pageViews = Number(item.page_views || 0);
        return {
          ...item,
          title: displayTitle(item),
          coverAsset: item.cover || null,
          cover: '',
          coverError: false,
          is_collection: item.route_key === 'pages/collectionreader/collectionreader',
          directory_views: Number(item.directory_views || 0),
          content_views: Number(item.content_views || 0),
          visitor_count: visitorCount,
          page_views: pageViews,
          avg_views_per_visitor: Number(item.avg_views_per_visitor || 0) || '',
          status_text: displayStatus(item),
          channel_text: displayChannel(item.channel),
          has_visits: visitorCount > 0 || pageViews > 0 || !!item.last_visit,
          last_visit_text: displayTime(item.last_visit),
          created_at_text: displayTime(item.created_at),
        };
      });
      this._loadedTabs = this._loadedTabs || {};
      this._loadedTabs.shares = true;
      this.setData({ ...grant, items: reset ? rows : this.data.items.concat(rows), next_cursor: page.next_cursor || '', as_of: page.as_of || (reset ? '' : this.data.as_of), metric_version: page.metric_version || this.data.metric_version, loading: false, loadingMore: false });
      this.loadListCovers(rows, epoch, 'shares');
    } catch (error) { if (this.tokenAlive(epoch, 'shares') && !this.authorizationFailure(error)) this.setData({ error: error.message || '本人分享记录加载失败', denied: error.statusCode === 403, loginRequired: error.statusCode === 401, loading: false, loadingMore: false }); }
    // 锁只由持有者释放；loading UI 态仅在请求仍存活时重置。
    finally { if (this._shareMorePending === epoch) this._shareMorePending = false; if (this.tokenAlive(epoch, 'shares')) this.setData({ loading: false, loadingMore: false }); }
  },
  startShareSwipe(event) {
    const touches = event.touches || event.changedTouches || [];
    const touch = touches.length === 1 && touches[0];
    this._shareTouch = touch && { id: event.currentTarget.dataset.id, touchID: touch.identifier, x: touch.clientX, y: touch.clientY };
  },
  cancelShareSwipe() { this._shareTouch = null; },
  endShareSwipe(event) {
    const start = this._shareTouch;
    this.cancelShareSwipe();
    const id = event.currentTarget.dataset.id;
    const touch = start && event.changedTouches?.find(item => item.identifier === start.touchID);
    if (!touch || start.id !== id || !this.tokenAlive(this._epochShares, 'shares')) return;
    const horizontal = touch.clientX - start.x;
    if (Math.abs(horizontal) < 40 || Math.abs(horizontal) < Math.abs(touch.clientY - start.y) * 1.5) return;
    this._suppressShareTap = { id, until: Date.now() + 400 };
    this.setData({ shareSwipeID: horizontal < 0 ? id : '' });
  },
  confirmShareDelete(event) {
    const id = event.currentTarget.dataset.id, epoch = this._epochShares;
    if (!this._token || this.data.loginRequired || this.data.denied || !this.tokenAlive(epoch, 'shares') ||
        this._shareDeleteDialog || this._shareDeletion?.account === this._token ||
        !this.data.items.some(item => item.share_id === id)) return;
    this.cancelShareSwipe();
    this._suppressShareTap = { id, until: Date.now() + 400 };
    const dialog = {};
    this._shareDeleteDialog = dialog;
    wx.showModal({
      title: '删除分享记录',
      content: '这条记录将从你的分享列表移除。原分享链接和客户访问记录仍会保留。',
      confirmText: '删除',
      confirmColor: '#963729',
      success: result => {
        if (this._shareDeleteDialog !== dialog) return;
        this._shareDeleteDialog = null;
        if (result.confirm && this.tokenAlive(epoch, 'shares')) return this.deleteShareRecord(id);
      },
      fail: () => { if (this._shareDeleteDialog === dialog) this._shareDeleteDialog = null; },
    });
  },
  async deleteShareRecord(id) {
    const account = this._token;
    const deletion = { id, account };
    this._shareDeletion = deletion;
    this.setData({ deletingShareID: id });
    const current = () => this._shareDeletion === deletion && this._visible !== false && account === this._token && account === String(wx.getStorageSync('token') || '');
    try {
      await api.deleteMyShare(id);
      if (!current()) return;
      this.setData({ shareSwipeID: '', items: this.data.items.filter(item => item.share_id !== id) });
      wx.showToast({ title: '分享记录已删除', icon: 'success' });
      if (this.data.activeTab === 'shares') await this.reloadShares();
      else if (this._loadedTabs) this._loadedTabs.shares = false;
    } catch (error) {
      if (!current()) return;
      if (error.statusCode === 401 || error.statusCode === 403) {
        this.bumpEpoch('shares');
        this.setData({ loginRequired: error.statusCode === 401, denied: error.statusCode === 403, items: [], next_cursor: '', shareSwipeID: '' });
      }
      wx.showToast({ title: error.message || '分享记录删除失败，请重试', icon: 'none' });
    } finally {
      if (current()) this.setData({ deletingShareID: '' });
      if (this._shareDeletion === deletion) this._shareDeletion = null;
    }
  },
  retry() { return this.loadShares(true); },
  loadMore() { return this.loadShares(false); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  openVisits(event) {
    const { id, index } = event.currentTarget.dataset;
    if (this._suppressShareTap && this._suppressShareTap.id === id && Date.now() < this._suppressShareTap.until) return;
    if (this.data.shareSwipeID) { this.setData({ shareSwipeID: '' }); return; }
    const item = id ? this.data.items.find(row => row.share_id === id) : this.data.items[Number(index)];
    if (item) wx.navigateTo({ url: '/pages/visitdetail/visitdetail?id=' + encodeURIComponent(item.share_id) + '&title=' + encodeURIComponent(displayTitle(item)) + '&as_of=' + encodeURIComponent(this.data.as_of || '') + '&start=' + encodeURIComponent(this.data.filterStart || '') + '&end=' + encodeURIComponent(this.data.filterEnd || '') });
  },
});
