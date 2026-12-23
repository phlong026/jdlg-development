'use strict';
const api = require('../../utils/tracking/api');
const { resolveProtectedMediaURL } = require('../../utils/protected-media');

const READER = 'pages/contentreader/contentreader';
const DEFAULT_TABS = [
  { label: '全部', value: 'all' },
  { label: '图文', value: 'article' },
  { label: '视频', value: 'video' },
];

function materialKind(item) {
  const presentation = String(item && item.presentation || '').trim().toLowerCase();
  if (presentation === 'video') return 'video';
  // presentation is server-owned. Only fall back to type for older responses.
  if (!presentation && String(item && item.type || '').trim().toLowerCase() === 'video') return 'video';
  return 'article';
}
function formatTime(value) {
  const text = String(value || '').replace('T', ' ').trim();
  return text ? text.slice(0, 16) : '--';
}

Page({
  data: {
    tabs: DEFAULT_TABS,
    activeTab: 'all',
    keyword: '',
    items: [],
    visibleItems: [],
    cursor: '',
    hasMore: true,
    loading: true,
    loadingMore: false,
    error: '',
    opening: '',
    loaded: false,
  },

  onLoad() {
    wx.hideShareMenu?.({ menus: ['shareAppMessage', 'shareTimeline'] });
    this.refresh();
  },

  onShow() {
    if (this.data.loaded || !this.isCurrentList(this.listScope)) this.refresh();
  },

  onPullDownRefresh() {
    this.refresh().finally(() => wx.stopPullDownRefresh());
  },

  // Do not let the private catalogue (including its screenshot) leave the workbench.
  onShareAppMessage() {
    return { title: '甲第灵光', path: '/pages/index/index', imageUrl: '/assets/share/home-chat.jpg' };
  },

  setTab(event) {
    this.setData({ activeTab: String(event.currentTarget.dataset.value || 'all') });
    this.applyFilter();
  },

  setKeyword(event) {
    this.setData({ keyword: String(event.detail.value || '') });
    this.applyFilter();
  },

  applyFilter() {
    const tab = this.data.activeTab;
    const query = this.data.keyword.trim().toLowerCase();
    const visibleItems = this.data.items.filter(item => {
      const tabMatch = tab === 'all' || item.materialType === tab;
      const queryMatch = !query || item.title.toLowerCase().includes(query);
      return tabMatch && queryMatch;
    });
    this.setData({ visibleItems });
  },

  isCurrentList(scope) {
    return !!scope && this.listScope === scope && scope.account === wx.getStorageSync('token');
  },

  async refresh() {
    const account = wx.getStorageSync('token');
    const scope = this.listScope = account ? { account } : null;
    this.openRequest = null;
    this.setData({ opening: '', loading: !!scope, loadingMore: false, loaded: false, error: '', cursor: '', hasMore: !!scope, items: [], visibleItems: [] });
    if (scope) await this.fetchPage('', false, scope);
  },

  async fetchPage(cursor, more, scope) {
    if (!this.isCurrentList(scope)) return;
    if (more) this.setData({ loadingMore: true });
    const suffix = '/materials?limit=20' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '');
    try {
      const result = await api.request(suffix, 'GET', {}, undefined, true);
      if (!this.isCurrentList(scope)) return;
      const items = (result.items || [])
        .filter(item => item.status === 'published' && item.route_key === READER && /^[A-Za-z0-9_-]{8,128}$/.test(item.content_id || '') && Number.isSafeInteger(Number(item.content_version)) && Number(item.content_version) > 0)
        .map(item => ({
          ...item,
          title: String(item.title || '未命名素材'),
          materialType: materialKind(item),
          coverURL: '',
          authorizedText: '已授权 · 可分享',
          updatedText: formatTime(item.published_at),
        }));
      const merged = more ? this.data.items.concat(items) : items;
      this.setData({
        items: merged,
        cursor: String(result.next_cursor || ''),
        hasMore: !!result.next_cursor,
        loading: false,
        loadingMore: false,
        loaded: true,
      });
      this.applyFilter();
      items.forEach(item => this.loadCover(item, scope));
    } catch (error) {
      if (!this.isCurrentList(scope)) return;
      if ([401, 403, 404].includes(Number(error && error.statusCode))) {
        this.listScope = null;
        this.openRequest = null;
        this.setData({ opening: '', items: [], visibleItems: [], cursor: '', hasMore: false, loading: false, loadingMore: false, loaded: true, error: '素材不可访问，请刷新后重试' });
      } else {
        this.setData({ loading: false, loadingMore: false, loaded: true, error: more ? '' : '素材暂未加载，请重试' });
      }
    }
  },

  async loadCover(item, scope) {
    if (!item.cover || !item.cover.url) return;
    try {
      const url = await resolveProtectedMediaURL(api.mediaURL(item.cover.url));
      if (!url || !this.isCurrentList(scope)) return;
      const rows = this.data.items.slice();
      const index = rows.findIndex(row => row.content_id === item.content_id && row.content_version === item.content_version);
      if (index < 0) return;
      rows[index] = { ...rows[index], coverURL: url };
      this.setData({ items: rows });
      this.applyFilter();
    } catch (_) {
      // A missing cover must not block the published entry.
    }
  },

  loadMore() {
    if (!this.data.hasMore || this.data.loadingMore || this.data.loading) return;
    this.fetchPage(this.data.cursor, true, this.listScope);
  },

  onHide() {
    this.openRequest = null;
    this.listScope = null;
    this.setData({ opening: '', items: [], visibleItems: [], cursor: '', hasMore: false, loading: false, loadingMore: false, loaded: false });
  },

  onUnload() {
    this.openRequest = null;
    this.listScope = null;
  },

  async openMaterial(event) {
    const { id, version } = event.currentTarget.dataset;
    const fixedVersion = Number(version);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(id || '') || !Number.isSafeInteger(fixedVersion) || fixedVersion < 1) return;
    const item = this.data.items.find(row => row.content_id === id && Number(row.content_version) === fixedVersion &&
      row.route_key === READER && row.status === 'published');
    const scope = this.listScope;
    if (!item || !this.isCurrentList(scope) || this.data.opening) return;
    const request = this.openRequest = {};
    const current = () => this.openRequest === request && this.isCurrentList(scope);
    this.setData({ opening: id });
    try {
      const entry = await api.request('/materials/' + encodeURIComponent(id) + '/versions/' + fixedVersion, 'GET', {}, undefined, true);
      if (!current()) return;
      if (entry.route_key !== READER || entry.content_id !== id || Number(entry.content_version) !== fixedVersion || entry.status !== 'published') {
        throw new Error('内容入口无效');
      }
      wx.navigateTo({
        url: '/' + READER + '?content_id=' + encodeURIComponent(id) + '&content_version=' + fixedVersion,
        fail: () => { if (this.isCurrentList(scope)) wx.showToast({ title: '打开失败，请重试', icon: 'none' }); },
      });
    } catch (_) {
      if (current()) wx.showToast({ title: '素材不可访问，请刷新后重试', icon: 'none' });
    } finally {
      if (this.openRequest === request) {
        this.openRequest = null;
        this.setData({ opening: '' });
      }
    }
  },
});
