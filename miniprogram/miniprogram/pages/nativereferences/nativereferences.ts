// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const pageTitle = pickerMode => pickerMode === 'media' ? '选择素材' : pickerMode === 'content' ? '选择内容' : '资料库';
const empty = (pickerMode = '', mediaKinds = '') => ({ pickerMode, mediaKinds, navigationTitle: pageTitle(pickerMode), libraryTab: 'selected', search: '', references: [], candidates: [], media: [], referenceCursor: '', candidateCursor: '', mediaCursor: '', loading: false, busy: false, searching: false, error: '', notice: '', loginRequired: false, denied: false });
const candidateKey = item => String(item.content_id) + ':' + String(item.content_version);
const previewKey = (list, item) => list === 'media' ? item.media_id : list === 'references' ? item.reference_id : candidateKey(item);
const listPreviewLabel = item => ({ gallery: '图文', video: '视频', document: '文件' }[item?.presentation || item?.type] || '文章');
const candidateRow = item => ({ ...item, preview_path: '', preview_label: listPreviewLabel(item) });
const referenceRow = item => ({ ...item, preview_path: '', preview_label: listPreviewLabel(item.target) });
function previewMediaID(list, item) {
  if (list === 'media') return item.kind === 'image' ? item.media_id : '';
  const cover = list === 'references' ? (item.available ? item.target?.cover : null) : item.cover;
  return cover?.kind === 'image' ? cover.media_id : '';
}
// 封面只在同一作品、同一固定版本、同一签名来源之间复用；版本推进或封面更换后重新下载。
const rowCoverKey = (list, row) => {
  if (list === 'media' || !previewMediaID(list, row)) return '';
  const source = list === 'references' ? row.target : row;
  return JSON.stringify([previewKey(list, row), Number(source?.content_version || 0), source?.cover?.kind, source?.cover?.media_id, source?.cover?.url]);
};
const searchQuery = (search, extra = {}) => ({ limit: 20, ...extra, ...(search ? { q: search } : {}) });
const mediaRow = item => {
  const mime = String(item.mime || item.mime_type || '');
  const format = mime.includes('/') ? mime.split('/').pop().replace('jpeg', 'jpg').toUpperCase() : '';
  const size = Number(item.width) > 0 && Number(item.height) > 0 ? item.width + '×' + item.height : '';
  return Object.assign({}, item, { preview_path: '', meta_label: [format, size].filter(Boolean).join(' · ') || ({ image: '图片', video: '视频', document: '文件' }[item.kind] || '素材') });
};
Page({
  data: empty(),
  onLoad(options) {
    const pickerMode = options && (options.picker === 'media' || options.picker === 'content') ? options.picker : '';
    const mediaKinds = pickerMode === 'media' ? String(options.kind || '') : '';
    this._pickerMode = pickerMode; this._mediaKinds = mediaKinds;
    this._pickerOwner = pickerMode ? String(options.owner || '') : '';
    this._pickerChannel = this.getOpenerEventChannel ? this.getOpenerEventChannel() : null;
    this.setData(empty(pickerMode, mediaKinds));
  },
  onShow() {
    wx.hideShareMenu(); this._visible = true; this._epoch = (this._epoch || 0) + 1;
    const token = String(wx.getStorageSync('token') || '');
    if (this._token !== token) { this._loaded = false; this._attempts = new Map(); this.setData(empty(this._pickerMode, this._mediaKinds)); }
    this._token = token;
    if (!token) { this.setData({ loginRequired: true }); return; }
    this.load();
  },
  onHide() { this._loadPending = 0; this._visible = false; this._epoch += 1; },
  onUnload() { this._loadPending = 0; this._visible = false; this._epoch += 1; this._attempts = new Map(); this.setData(empty(this._pickerMode, this._mediaKinds)); },
  current(epoch) { return this._visible && epoch === this._epoch && this._token === String(wx.getStorageSync('token') || ''); },
  authorizationFailure(error) {
    if (error.statusCode !== 401 && error.statusCode !== 403) return false;
    this._epoch = (this._epoch || 0) + 1; this._loaded = false; this._loadPending = 0;
    this._attempts = new Map();
    this.setData({ ...empty(this._pickerMode, this._mediaKinds), loginRequired: error.statusCode === 401,
      denied: error.statusCode === 403, error: error.message || '工作台授权已失效，请联系管理员后重试。' });
    return true;
  },
  async load() {
    const key = JSON.stringify([this._token, this.data.pickerMode, this.data.mediaKinds, this.data.search]);
    if (this._loadPending && this._loadKey === key) return;
    this._loadKey = key;
    const epoch = this._epoch = (this._epoch || 0) + 1;
    this._loadPending = epoch;
    const quiet = this._loaded === true;
    const rechecking = this.data.denied === true;
    this.setData({ loading: !quiet, busy: false, searching: true, error: '', notice: '', denied: false });
    try {
      if (this.data.pickerMode === 'media') {
        const media = await api.listWorkbenchMedia(searchQuery(this.data.search, { ...(this._pickerOwner ? { owner: this._pickerOwner } : {}), ...(this.data.mediaKinds ? { kind: this.data.mediaKinds } : {}) }));
        if (this.current(epoch)) {
          this._loaded = true;
          const rows = (media.items || []).map(mediaRow);
          this.setData({ media: rows, mediaCursor: media.next_cursor || '', loading: false });
          void this.loadPreviews(epoch, { media: rows });
        }
        return;
      }
      const query = searchQuery(this.data.search);
      const [refs, candidates] = await Promise.all([this.data.pickerMode ? Promise.resolve({ items: [] }) : api.listNativeReferences({ limit: 20 }), api.listNativeReferenceCandidates(query)]);
      if (this.current(epoch)) {
        this._loaded = true;
        const rows = { references: this.rowsWithReusedCovers('references', refs.items || [], referenceRow), candidates: this.rowsWithReusedCovers('candidates', candidates.items || [], candidateRow) };
        this.setData({ ...rows, referenceCursor: refs.next_cursor || '', candidateCursor: candidates.next_cursor || '', loading: false });
        void this.loadPreviews(epoch, rows);
      }
    } catch (error) {
      if (!this.current(epoch)) return;
      if (this.authorizationFailure(error)) return;
      this.setData({ loading: false, denied: rechecking, error: error.message || '原生内容暂不可用' });
    } finally {
      if (this._loadPending === epoch) this._loadPending = 0;
      if (this.current(epoch)) this.setData({ searching: false });
    }
  },
  async loadMore(event) {
    if (this.data.busy || this.data.searching || this.data.denied || this.data.loginRequired) return;
    if (event.currentTarget.dataset.kind === 'media') {
      const cursor = this.data.mediaCursor; if (!cursor) return;
      const epoch = this._epoch; this.setData({ busy: true, error: '' });
      try {
        const page = await api.listWorkbenchMedia(searchQuery(this.data.search, { cursor, ...(this._pickerOwner ? { owner: this._pickerOwner } : {}), ...(this.data.mediaKinds ? { kind: this.data.mediaKinds } : {}) }));
        if (!this.current(epoch)) return;
        const seen = new Set(this.data.media.map(item => item.media_id));
        const incoming = (page.items || []).filter(item => !seen.has(item.media_id)).map(mediaRow);
        this.setData({ media: [...this.data.media, ...incoming], mediaCursor: page.next_cursor || '', busy: false });
        void this.loadPreviews(epoch, { media: incoming });
      } catch (error) { if (this.current(epoch) && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '加载失败，可重试' }); }
      return;
    }
    const candidates = event.currentTarget.dataset.kind === 'candidates';
    const listKey = candidates ? 'candidates' : 'references', cursorKey = candidates ? 'candidateCursor' : 'referenceCursor';
    const cursor = this.data[cursorKey]; if (!cursor) return;
    const replaceWindow = this.data[listKey].length >= 200;
    const epoch = this._epoch; this.setData({ busy: true, error: '' });
    try {
      const page = await (candidates ? api.listNativeReferenceCandidates : api.listNativeReferences)({ cursor, limit: 20, q: candidates ? this.data.search : '' });
      if (!this.current(epoch)) return;
      const key = candidates ? candidateKey : item => item.reference_id;
      const existing = replaceWindow ? [] : this.data[listKey];
      const seen = new Set(existing.map(key));
      const incoming = (page.items || []).filter(item => !seen.has(key(item))).map(candidates ? candidateRow : referenceRow);
      this.setData({ [listKey]: [...existing, ...incoming], [cursorKey]: page.next_cursor || '', busy: false, notice: replaceWindow ? '已切换到后续内容。重新加载可回到第一页。' : '' });
      void this.loadPreviews(epoch, { [listKey]: incoming });
    } catch (error) { if (this.current(epoch) && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '加载失败，可重试' }); }
  },
  onSearchInput(event) { this.setData({ search: String(event.detail.value || '').slice(0, 100) }); },
  submitSearch() { return this.load(); },
  rowsWithReusedCovers(list, items, decorate) {
    // 静默重读时沿用页面实例里已下载的同版本封面，避免每次回到本页都重新下载并闪烁。
    const previous = new Map(this.data[list].filter(row => row.preview_path).map(row => [rowCoverKey(list, row), row.preview_path]));
    return items.map(item => {
      const row = decorate(item), key = rowCoverKey(list, row);
      if (key && previous.has(key)) row.preview_path = previous.get(key);
      return row;
    });
  },
  async loadPreviews(epoch, lists) {
    if (!api.downloadWorkbenchCover) return;
    const queue = Object.entries(lists).flatMap(([list, rows]) => rows.filter(row => !row.preview_path).map(row => ({
      list, key: previewKey(list, row), source: rowCoverKey(list, row), mediaID: previewMediaID(list, row),
    }))).filter(item => item.mediaID);
    const matches = (row, list, item) => previewKey(list, row) === item.key && previewMediaID(list, row) === item.mediaID && rowCoverKey(list, row) === item.source;
    const consume = async () => {
      while (queue.length && this.current(epoch)) {
        const item = queue.shift();
        const { list, mediaID } = item;
        let path = '';
        try { path = await api.downloadWorkbenchCover(mediaID); }
        catch (error) { if (this.current(epoch) && this.authorizationFailure(error)) return; /* Keep the preview label if this thumbnail is unavailable. */ }
        if (!this.current(epoch) || !path) continue;
        const rows = this.data[list];
        if (rows.some(row => matches(row, list, item))) {
          this.setData({ [list]: rows.map(row => matches(row, list, item) ? { ...row, preview_path: path } : row) });
        }
      }
    };
    await Promise.all([consume(), consume(), consume()]);
  },
  onPreviewError(event) {
    const { list, path } = event.currentTarget.dataset;
    if (!path || !['references', 'candidates', 'media'].includes(list) || !this.current(this._epoch)) return;
    this.setData({ [list]: this.data[list].map(row => row.preview_path === path ? { ...row, preview_path: '' } : row) });
  },
  selectLibraryTab(event) {
    const tab = String(event.currentTarget.dataset.tab || '');
    if (tab === 'selected' || tab === 'available') this.setData({ libraryTab: tab });
  },
  selectMedia(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const row = this.data.media.find(item => item.media_id === id); if (!row || !this._pickerChannel) return;
    const { preview_path, meta_label, ...asset } = row;
    this._pickerChannel.emit('selectMaterial', { kind: 'media', asset }); wx.navigateBack();
  },
  selectContent(event) {
    const id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    const row = this.data.candidates.find(item => item.content_id === id && item.content_version === version); if (!row || !this._pickerChannel) return;
    const { preview_path, preview_label, ...target } = row;
    this._pickerChannel.emit('selectMaterial', { kind: 'content', target }); wx.navigateBack();
  },
  async saveReference(event) {
    if (this.data.busy || this.data.denied || this.data.loginRequired) return;
    const id = String(event.currentTarget.dataset.id || ''), version = Number(event.currentTarget.dataset.version);
    const source = this.data.candidates.find(item => item.content_id === id && item.content_version === version); if (!source) return;
    const signature = candidateKey(source);
    if (!this._attempts.has(signature)) this._attempts.set(signature, api.mutationKey('native-reference'));
    const epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    try {
      const ref = await api.saveNativeReference(id, version, this._attempts.get(signature));
      if (!this.current(epoch)) return;
      this._attempts.delete(signature);
      const row = referenceRow(ref);
      const preview = source.cover?.media_id === ref.target?.cover?.media_id ? source.preview_path : '';
      if (row.available && preview) row.preview_path = preview;
      this.setData({ references: [row, ...this.data.references.filter(item => item.reference_id !== ref.reference_id)], busy: false, notice: '已选用' });
      if (!row.preview_path) void this.loadPreviews(epoch, { references: [row] });
    } catch (error) { if (this.current(epoch) && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '选用失败，可重试' }); }
  },
  async openReference(event) {
    if (this.data.busy || this.data.denied || this.data.loginRequired) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '' });
    try {
      const target = await api.getNativeReferenceTarget(String(event.currentTarget.dataset.id || ''));
      if (!this.current(epoch)) return;
      if (!/^\/pages\/contentreader\/contentreader\?content_id=[A-Za-z0-9_-]{8,128}&content_version=[1-9]\d{0,8}$/.test(target.path || '')) throw new Error('内容目标无效，请刷新后重试');
      this.setData({ busy: false });
      wx.navigateTo({ url: target.path, fail: () => { if (this.current(epoch)) this.setData({ error: '目标页面打开失败，请重试' }); } });
    } catch (error) { if (this.current(epoch) && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '来源已失效，无法打开' }); }
  },
  removeReference(event) {
    if (this.data.busy) return;
    const id = String(event.currentTarget.dataset.id || ''), epoch = this._epoch;
	if (!this.data.references.some(item => item.reference_id === id)) return;
	wx.showModal({ title: '移除引用', content: '仅从我的资料库移除，不会删除原作品。', confirmText: '移除', success: result => {
		if (result.confirm && this.current(epoch) && this.data.references.some(item => item.reference_id === id)) this.performRemoveReference(id, epoch);
	} });
  },
  referenceDeleteMenu(event) {
	if (this.data.busy) return;
	const id = String(event.currentTarget.dataset.id || ''), epoch = this._epoch;
	if (!this.data.references.some(item => item.reference_id === id)) return;
	wx.showActionSheet({ itemList: ['移除引用'], success: result => {
		if (result.tapIndex === 0 && this.current(epoch)) this.removeReference({ currentTarget: { dataset: { id } } });
	} });
  },
  async performRemoveReference(id, epoch) {
	if (!this.current(epoch)) return;
	this.setData({ busy: true, error: '' });
	try { await api.deleteNativeReference(id); if (this.current(epoch)) this.setData({ references: this.data.references.filter(item => item.reference_id !== id), busy: false, notice: '已移除，原作品保留' }); }
	catch (error) { if (this.current(epoch) && !this.authorizationFailure(error)) this.setData({ busy: false, error: error.message || '移除失败' }); }
  },
  retry() { this.load(); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  openHistory() { wx.navigateTo({ url: '/pages/generatehistory/generatehistory' }); },
});
export {};
