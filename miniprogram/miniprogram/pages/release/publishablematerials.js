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
    try { wx.showShareMenu({ withShareTicket: true }); } catch (_) {}
    this.refresh();
  },

  onShow() {
    if (this.data.loaded) this.refresh();
  },

  onPullDownRefresh() {
    this.refresh().finally(() => wx.stopPullDownRefresh());
  },

  onShareAppMessage(event) {
    const id = String(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.id || '');
    const item = this.data.items.find(row => row.content_id === id);
    if (!item) return { title: '可发布素材' };
    return {
      title: item.title || '设计作品',
      path: '/' + READER + '?content_id=' + encodeURIComponent(item.content_id) + '&content_version=' + item.content_version,
    };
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

  async refresh() {
    if (this.data.loadingMore) return;
    this.setData({ loading: true, error: '', cursor: '', hasMore: true, items: [], visibleItems: [] });
    try {
      await this.fetchPage('', false);
    } catch (error) {
      this.setData({ error: '素材暂未加载，请重试', loading: false, loaded: true });
    }
  },

  async fetchPage(cursor, more) {
    if (more) this.setData({ loadingMore: true });
    const suffix = '/materials?limit=20' + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '');
    try {
      const result = await api.request(suffix, 'GET', {}, undefined, true);
      const items = (result.items || [])
        .filter(item => item.status === 'published' && item.route_key === READER && item.content_id && Number(item.content_version) > 0)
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
      items.forEach(item => this.loadCover(item));
    } catch (error) {
      this.setData({ loading: false, loadingMore: false, loaded: true, error: more ? '' : '素材暂未加载，请重试' });
      throw error;
    }
  },

  async loadCover(item) {
    if (!item.cover || !item.cover.url) return;
    try {
      const url = await resolveProtectedMediaURL(api.mediaURL(item.cover.url));
      if (!url) return;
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
    this.fetchPage(this.data.cursor, true);
  },

  async openMaterial(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const item = this.data.items.find(row => row.content_id === id);
    if (!item || this.data.opening) return;
    this.setData({ opening: id });
    try {
      const entry = await api.request('/materials/' + encodeURIComponent(id) + '/versions/' + item.content_version, 'GET', {}, undefined, true);
      if (entry.route_key !== READER || entry.content_id !== id || Number(entry.content_version) !== Number(item.content_version) || entry.status !== 'published') {
        throw new Error('内容入口无效');
      }
      wx.navigateTo({
        url: '/' + READER + '?content_id=' + encodeURIComponent(id) + '&content_version=' + item.content_version,
        fail: () => wx.showToast({ title: '打开失败，请重试', icon: 'none' }),
      });
    } catch (_) {
      wx.showToast({ title: '素材不可访问，请刷新后重试', icon: 'none' });
    } finally {
      this.setData({ opening: '' });
    }
  },

  shareHint(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!id) return;
    wx.showToast({ title: '请点击右上角转发', icon: 'none' });
  },
});
