// @ts-nocheck
'use strict';
// 团队合集是工作台私有阅读页：不接入客户分享和访问采集，目录与正文均实时校验。
const api = require('../../utils/project-collections-api');
const { buildContentPresentation } = require('../../utils/content-presentation');
const { renderArticleDocument } = require('../../utils/article-document');

const TYPE_LABELS = { gallery: '图集', video: '视频', article: '文章', note: '笔记', document: '文件' };
const AUTH_LOST = [401, 403];
const GONE = [404, 410];
const LAZY_SCROLL_THRESHOLD = 8;
const LAZY_MARGIN = 120;

function account() { return String(wx.getStorageSync('token') || ''); }
function statusOf(error) { return Number(error && error.statusCode); }
function authLost(error) { return AUTH_LOST.includes(statusOf(error)); }
function gone(error) { return GONE.includes(statusOf(error)); }
function directoryLost(error) { return authLost(error) || gone(error); }
function validID(value) { return /^[A-Za-z0-9_-]{8,128}$/.test(String(value || '')); }
function toast(title) { if (typeof wx.showToast === 'function') wx.showToast({ title, icon: 'none' }); }
function formatDate(value) {
  const date = new Date(value || '');
  return Number.isFinite(date.getTime()) ? date.getFullYear() + '.' + String(date.getMonth() + 1).padStart(2, '0') + '.' + String(date.getDate()).padStart(2, '0') : '';
}
function itemLabel(item) { return TYPE_LABELS[item && (item.presentation || item.type)] || '内容'; }
function formatBytes(value) {
  const bytes = Math.max(0, Number(value) || 0);
  if (bytes >= 1024 * 1024) return (bytes / 1024 / 1024).toFixed(1) + 'MB';
  if (bytes >= 1024) return Math.round(bytes / 1024) + 'KB';
  return bytes + 'B';
}
function uniqueItemCount(folders) {
  const ids = new Set();
  (folders || []).forEach(folder => (folder.items || []).forEach(item => { if (item && validID(item.content_id)) ids.add(item.content_id); }));
  return ids.size;
}
function imageFrameHeight(asset, width) {
  const intrinsicWidth = Number(asset && asset.width) || 0;
  const intrinsicHeight = Number(asset && asset.height) || 0;
  if (intrinsicWidth > 0 && intrinsicHeight > 0) return Math.max(120, Math.min(640, Math.round(width * intrinsicHeight / intrinsicWidth)));
  return 220;
}
// 复用 article-document 的白名单校验，再把原排版中的 <img> 替换成按真实顺序排列的
// 原生图片节点；带背景图或视频的排版保留原渲染器，避免破坏复杂版面。
function articleLayoutParts(content, media, width, height) {
  if (!content || content.body_format !== 'article_v2') return null;
  let document;
  try { document = JSON.parse(content.body); } catch (_) { return null; }
  if (!document || document.schema !== 1 || !document.layout_html) return null;
  const layout = String(document.layout_html);
  if (layout.includes('data-background-media-id') || /<jd-video\b/i.test(layout)) return null;
  const mediaByID = new Map((media || []).map(asset => [asset.media_id, asset]));
  const prefixed = (media || []).map(asset => Object.assign({}, asset, { local_path: 'team-image-' + asset.media_id, url: '' }));
  let blocks;
  try { blocks = renderArticleDocument(content.body, prefixed, width, 'team-article', height); } catch (_) { return null; }
  if (!Array.isArray(blocks) || blocks.some(block => !block || block.kind !== 'layout')) return null;
  const parts = [];
  const addLayout = html => {
    const value = String(html || '').trim();
    if (!value || !/[^<>\s]|<(?:br|hr)\b/i.test(value)) return;
    parts.push({ kind: 'layout', key: 'layout-' + parts.length, html: value });
  };
  const pattern = /<img\s+src="team-image-([A-Za-z0-9_-]{8,128})"([^>]*)>/g;
  for (const block of blocks) {
    const html = String(block.html || '');
    let last = 0, match;
    while ((match = pattern.exec(html))) {
      addLayout(html.slice(last, match.index));
      const mediaID = match[1];
      const asset = mediaByID.get(mediaID) || {};
      const attributes = match[2] || '';
      const style = /style="([^"]*)"/.exec(attributes);
      parts.push({
        kind: 'image', key: 'image-' + mediaID, media_id: mediaID,
        alt: (/alt="([^"]*)"/.exec(attributes) || [])[1] || '',
        style: style ? style[1] : '', frame_height: imageFrameHeight(asset, width),
      });
      last = match.index + match[0].length;
    }
    addLayout(html.slice(last));
  }
  return parts.some(part => part.kind === 'image') ? parts : null;
}

// 每个目录显示其子树内去重后的可读笔记数；同一笔记在多个目录只计一次。
function directoryRows(folders, expanded) {
  const known = new Set();
  (folders || []).forEach(folder => { if (folder && validID(folder.collection_id)) known.add(folder.collection_id); });
  const byParent = new Map();
  (folders || []).forEach(folder => {
    if (!folder || !validID(folder.collection_id)) return;
    const parent = folder.parent_id && known.has(folder.parent_id) && folder.parent_id !== folder.collection_id ? folder.parent_id : '';
    if (!byParent.has(parent)) byParent.set(parent, []);
    byParent.get(parent).push(folder);
  });
  const counts = new Map(), counting = new Set();
  const countFor = folder => {
    if (!folder) return new Set();
    if (counts.has(folder.collection_id)) return counts.get(folder.collection_id);
    if (counting.has(folder.collection_id)) return new Set();
    counting.add(folder.collection_id);
    const ids = new Set();
    for (const item of Array.isArray(folder.items) ? folder.items : []) if (item && validID(item.content_id)) ids.add(item.content_id);
    for (const child of byParent.get(folder.collection_id) || []) for (const id of countFor(child)) ids.add(id);
    counting.delete(folder.collection_id);
    counts.set(folder.collection_id, ids);
    return ids;
  };
  const rows = [], visited = new Set();
  const walk = (parent, depth) => {
    for (const folder of byParent.get(parent) || []) {
      if (visited.has(folder.collection_id)) continue;
      visited.add(folder.collection_id);
      const children = byParent.get(folder.collection_id) || [];
      const items = Array.isArray(folder.items) ? folder.items : [];
      const open = expanded[folder.collection_id] === true;
      rows.push({
        kind: 'folder', key: 'folder:' + folder.collection_id, collection_id: folder.collection_id,
        title: String(folder.title || '未命名目录'), depth, item_count: countFor(folder).size,
        has_children: children.length > 0, expanded: open,
        empty: open && items.length === 0 && children.length === 0,
      });
      if (!open) continue;
      for (const item of items) {
        if (!item || !validID(item.content_id)) continue;
        const version = Number(item.content_version || 0);
        rows.push({
          kind: 'item', key: 'item:' + folder.collection_id + ':' + item.content_id + ':' + version,
          collection_id: folder.collection_id, content_id: item.content_id, content_version: version,
          title: String(item.title || '未命名笔记'), depth: depth + 1, type_label: itemLabel(item),
          published_label: formatDate(item.published_at),
        });
      }
      walk(folder.collection_id, depth + 1);
    }
  };
  walk('', 1);
  return rows;
}

Page({
  data: {
    view: 'directory', loading: true, error: '', notice: '', denied: false,
    rootID: '', title: '', itemCount: 0, folders: [], rows: [],
    noteLoading: false, noteError: '', note: null, kind: '', bodyText: '', blocks: [], articleParts: [], mediaFrames: [], noteMedia: [],
  },
  onLoad(options) {
    this.options = options || {};
    this.rootID = String(this.options.collection_id || '');
    this.sessionAccount = account();
    this.sequence = 0;
    this.rootSequence = 0;
    this.hasShown = false;
    this.pageVisible = true;
    this.folders = [];
    this.expanded = {};
    this.rawMedia = [];
    this.downloadTasks = new Set();
    this.tempFiles = new Set();
    this.mediaLoads = new Map();
    this.gallerySession = null;
    this.galleryFinish = null;
    this.scrollArmed = false;
    this.displayImageIDs = [];
    this.firstImageID = '';
    this.windowHeight = 667;
    this.measuringMedia = false;
    if (typeof wx.hideShareMenu === 'function') wx.hideShareMenu({ menus: ['shareAppMessage', 'shareTimeline'] });
    if (!validID(this.rootID)) {
      this.setData({ loading: false, error: '团队合集入口不完整', denied: false });
      return;
    }
    this.setData({ rootID: this.rootID });
    this.loadDirectory();
  },
  onShow() {
    this.pageVisible = true;
    const current = account();
    if (this.sessionAccount && current !== this.sessionAccount) {
      this.resetForAccount(current);
      if (validID(this.rootID)) this.loadDirectory();
      return;
    }
    if (this.hasShown) {
      if (this.data.view === 'note' && this.noteKey) this.openNote(this.noteKey.folderID, this.noteKey.contentID, this.noteKey.version);
      else if (validID(this.rootID)) this.loadDirectory();
    }
    this.hasShown = true;
  },
  onHide() {
    this.pageVisible = false;
    this.sequence += 1;
    this.rootSequence += 1;
    this.scrollArmed = false;
    this.measuringMedia = false;
    this.closeImageGallery();
    this.pauseVideo();
    this.abortDownloads();
    this.cleanupTempFiles();
    this.disconnectObservers();
  },
  onUnload() {
    this.pageVisible = false;
    this.sequence += 1;
    this.rootSequence += 1;
    this.scrollArmed = false;
    this.measuringMedia = false;
    this.closeImageGallery();
    this.pauseVideo();
    this.abortDownloads();
    this.cleanupTempFiles();
    this.disconnectObservers();
  },
  // 真实滚动发生后才武装懒加载；首屏只允许正文和首张预览图。
  onPageScroll(event) {
    if (this.data.view !== 'note' || !this.noteKey || !this.isCurrent(this.sequence)) return;
    const scrollTop = Number(event && event.scrollTop || 0);
    if (!this.scrollArmed) {
      if (!(scrollTop > LAZY_SCROLL_THRESHOLD)) return;
      this.scrollArmed = true;
      this.observePendingMedia(this.sequence);
      return;
    }
    if (typeof wx.createIntersectionObserver !== 'function') this.measureLazyMedia();
  },
  resetScrollGate() {
    this.scrollArmed = false;
    this.measuringMedia = false;
    this.disconnectObservers();
    if (typeof wx.pageScrollTo === 'function') {
      try { wx.pageScrollTo({ scrollTop: 0, duration: 0 }); } catch (_) {}
    }
  },
  isCurrent(sequence) { return sequence === this.sequence && account() === this.sessionAccount; },
  isDirectoryCurrent(sequence) { return sequence === this.rootSequence && account() === this.sessionAccount; },
  async loadDirectory(options) {
    const settings = options || {};
    const notice = settings.notice !== undefined ? String(settings.notice) : String(this.data.notice || '');
    const sequence = ++this.rootSequence;
    this.setData({ loading: !this.folders.length, error: '', denied: false, notice });
    try {
      const tree = await api.readTeamCollection(this.rootID);
      if (!this.isDirectoryCurrent(sequence)) return;
      if (!tree || String(tree.collection_id || '') !== this.rootID || !Array.isArray(tree.folders)) throw new Error('团队合集目录不完整');
      if (!this.folders.length) this.expanded = { [this.rootID]: true };
      let folders = tree.folders;
      let itemCount = Number(tree.item_count) || 0;
      // 服务端目录可能短暂保留刚失效的引用；本地再排除一次，返回目录时绝不重新显示已删条目。
      if (settings.exclude) {
        folders = folders.map(folder => folder.collection_id !== settings.exclude.folderID ? folder : Object.assign({}, folder, {
          items: (folder.items || []).filter(item => item.content_id !== settings.exclude.contentID),
        }));
        itemCount = uniqueItemCount(folders);
      }
      this.folders = folders;
      this.setData({ title: String(tree.title || ''), itemCount, folders: this.folders, loading: false, denied: false, error: '', notice });
      this.applyDirectory();
    } catch (error) {
      if (!this.isDirectoryCurrent(sequence)) return;
      if (directoryLost(error)) { this.loseTeamAccess(); return; }
      // 刷新失败时保留已加载目录；初次加载失败才显示空态。
      this.setData({ loading: false, denied: false, error: this.folders.length ? '' : '团队合集加载失败，请重试。', notice });
      if (this.folders.length) this.applyDirectory();
    }
  },
  // 单条正文或素材失效时只重读根目录，不把仍有其他作品的合集误判为失权。
  async quietRefreshRoot() {
    const sequence = ++this.rootSequence;
    try {
      const tree = await api.readTeamCollection(this.rootID);
      if (!this.isDirectoryCurrent(sequence)) return;
      if (!tree || String(tree.collection_id || '') !== this.rootID || !Array.isArray(tree.folders)) return;
      this.folders = tree.folders;
      this.setData({ title: String(tree.title || ''), itemCount: Number(tree.item_count) || 0, folders: this.folders, notice: this.data.notice || '' });
      this.applyDirectory();
    } catch (error) {
      if (!this.isDirectoryCurrent(sequence)) return;
      if (directoryLost(error)) this.loseTeamAccess();
    }
  },
  applyDirectory() { this.setData({ rows: directoryRows(this.folders, this.expanded) }); },
  toggleFolder(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.folders.some(folder => folder.collection_id === id)) return;
    this.expanded[id] = this.expanded[id] !== true;
    this.applyDirectory();
  },
  openItem(event) {
    const dataset = event.currentTarget.dataset || {};
    const version = Number(dataset.version || 0);
    if (!validID(dataset.folder) || !validID(dataset.content) || !Number.isSafeInteger(version) || version < 0) return;
    this.openNote(String(dataset.folder), String(dataset.content), version);
  },
  localItemCount() { return uniqueItemCount(this.folders); },
  removeLocalItem(folderID, contentID) {
    let changed = false;
    this.folders = (this.folders || []).map(folder => {
      if (folder.collection_id !== folderID) return folder;
      const items = (folder.items || []).filter(item => item.content_id !== contentID);
      if (items.length !== (folder.items || []).length) changed = true;
      return Object.assign({}, folder, { items });
    });
    if (!changed) return;
    this.setData({ folders: this.folders, itemCount: this.localItemCount() });
    this.applyDirectory();
  },
  retireUnavailableItem(folderID, contentID, message) {
    this.sequence += 1;
    this.closeImageGallery();
    this.resetScrollGate();
    this.pauseVideo();
    this.abortDownloads();
    this.cleanupTempFiles();
    this.disconnectObservers();
    this.noteKey = null;
    this.rawContent = null;
    this.rawMedia = [];
    this.displayImageIDs = [];
    this.firstImageID = '';
    this.removeLocalItem(folderID, contentID);
    this.setData({ view: 'directory', noteLoading: false, noteError: '', note: null, kind: '', bodyText: '', blocks: [], articleParts: [], mediaFrames: [], noteMedia: [], denied: false, notice: message });
    this.loadDirectory({ notice: message, exclude: { folderID, contentID } });
  },
  async openNote(folderID, contentID, version) {
    const sequence = ++this.sequence;
    this.closeImageGallery();
    this.noteKey = { folderID, contentID, version };
    this.resetScrollGate();
    this.pauseVideo();
    this.abortDownloads();
    this.rawContent = null;
    this.rawMedia = [];
    this.displayImageIDs = [];
    this.firstImageID = '';
    this.cleanupTempFiles();
    this.disconnectObservers();
    this.setData({ view: 'note', noteLoading: true, noteError: '', notice: '', denied: false, note: null, kind: '', bodyText: '', blocks: [], articleParts: [], mediaFrames: [], noteMedia: [] });
    try {
      const content = await api.readTeamCollectionContent(this.rootID, folderID, contentID, version);
      if (!this.isCurrent(sequence) || this.data.view !== 'note') return;
      if (!content || String(content.content_id || '') !== contentID) throw new Error('团队笔记内容不完整');
      this.rawContent = content;
      this.rawMedia = (Array.isArray(content.media) ? content.media : []).filter(asset => asset && validID(asset.media_id) && (asset.kind === 'image' || asset.kind === 'video')).map(asset => ({
        media_id: asset.media_id, kind: asset.kind, width: Number(asset.width) || 0, height: Number(asset.height) || 0,
        preview_path: '', original_path: '', video_path: '', video_progress: 0, video_received: 0, video_total: 0, video_progress_label: '',
        loading: false, original_loading: false, video_loading: false, error: '',
      }));
      this.renderNote();
      this.setData({
        noteLoading: false,
        note: {
          content_id: contentID, title: String(content.title || '未命名笔记'), version, folder_id: folderID,
          type_label: itemLabel(content), published_label: formatDate(content.published_at),
        },
      }, () => {
        if (typeof wx.nextTick === 'function') wx.nextTick(() => this.afterNoteRendered(sequence));
        else this.afterNoteRendered(sequence);
      });
    } catch (error) {
      if (!this.isCurrent(sequence)) return;
      if (authLost(error)) { this.loseTeamAccess(); return; }
      if (gone(error)) {
        this.retireUnavailableItem(folderID, contentID, '这条笔记已不可访问，目录已更新。');
        return;
      }
      this.setData({ noteLoading: false, note: null, denied: false, noteError: '笔记加载失败，请重试。' });
    }
  },
  mediaState(mediaID) { return (this.rawMedia || []).find(asset => asset.media_id === mediaID); },
  renderNote() {
    const content = this.rawContent;
    if (!content) return;
    const windowInfo = typeof wx.getWindowInfo === 'function' ? wx.getWindowInfo() : (typeof wx.getSystemInfoSync === 'function' ? wx.getSystemInfoSync() : { windowWidth: 375, windowHeight: 667 });
    this.windowHeight = Number(windowInfo.windowHeight) || 667;
    const frameWidth = Math.max(240, Math.round((Number(windowInfo.windowWidth) || 375) - 28));
    const media = this.rawMedia.map(asset => Object.assign({}, asset, { url: asset.preview_path || '', local_path: asset.preview_path || '' }));
    let presentation;
    try {
      presentation = buildContentPresentation(content, media, windowInfo, { prefix: 'team', galleryIndex: 0, fullWidthGallery: true, fullWidthVideo: true });
    } catch (_) {
      presentation = { kind: 'article', bodyText: String(content.body || ''), blocks: [], media: [] };
    }
    const kind = presentation.kind || 'article';
    const parts = kind === 'article' ? articleLayoutParts(content, this.rawMedia, frameWidth, this.windowHeight) : null;
    const articleParts = parts ? parts.map(part => part.kind === 'image' ? this.decorateArticleImage(part) : part) : [];
    const blocks = articleParts.length ? [] : (presentation.blocks || []).map(block => this.decorateBlock(block));
    const frames = kind === 'gallery' || kind === 'video'
      ? (presentation.media || []).map((frame, index) => {
          const asset = this.mediaState(frame.media_id) || {};
          return Object.assign({}, frame, {
            key: String(frame.media_id || index), local_path: asset.preview_path || '', video_path: asset.video_path || '',
            video_progress_label: asset.video_progress_label || '',
            loading: !!asset.loading, original_loading: !!asset.original_loading, video_loading: !!asset.video_loading, error: asset.error || '',
          });
        })
      : [];
    // 正文里选作封面的照片也要保留。展示层已经排除了独立封面和装饰背景。
    const imageIDs = new Set();
    for (const item of presentation.media || []) {
      if (item && item.kind === 'image' && validID(item.media_id)) imageIDs.add(item.media_id);
    }
    this.displayImageIDs = Array.from(imageIDs);
    this.firstImageID = this.displayImageIDs[0] || '';
    this.setData({ kind, bodyText: String(presentation.bodyText || ''), blocks, articleParts, mediaFrames: frames, noteMedia: this.rawMedia.map(asset => Object.assign({}, asset)) });
    // setData 会替换节点，已武装时重新挂载剩余图片的观察器；无观察器时由滚动测量驱动。
    if (this.scrollArmed && typeof wx.createIntersectionObserver === 'function') this.observePendingMedia(this.sequence);
  },
  decorateBlock(block) {
    if (!block || (block.kind !== 'image' && block.kind !== 'video')) return block;
    const asset = this.mediaState(block.media_id) || {};
    return Object.assign({}, block, {
      local_path: asset.preview_path || '', video_path: asset.video_path || '',
      video_progress_label: asset.video_progress_label || '',
      loading: !!asset.loading, original_loading: !!asset.original_loading, video_loading: !!asset.video_loading, error: asset.error || '',
    });
  },
  decorateArticleImage(part) {
    const asset = this.mediaState(part.media_id) || {};
    return Object.assign({}, part, {
      preview_path: asset.preview_path || '', loading: !!asset.loading, original_loading: !!asset.original_loading, error: asset.error || '',
      frame_height: part.frame_height || imageFrameHeight(asset, 320),
    });
  },
  afterNoteRendered(sequence) {
    if (!this.isCurrent(sequence) || this.data.view !== 'note' || this.pageVisible === false) return;
    // 首屏只加载正文和第一张图；其余图片在真实滚动发生后才注册观察器。
    if (this.firstImageID) void this.loadMedia(this.firstImageID, sequence);
    if (this.scrollArmed) this.observePendingMedia(sequence);
  },
  // 记录每张图片第一次出现在哪种块里：普通图片有自己的 #team-media 节点，
  // 背景叠层内的前景图只存在于组件内部，只能通过父层块 ID 观察。
  blockImageOwners() {
    const owners = new Map();
    for (const block of this.data.blocks || []) {
      if (!block) continue;
      if (block.kind === 'image') {
        const mediaID = String(block.media_id || '');
        if (validID(mediaID) && !owners.has(mediaID)) owners.set(mediaID, 'image');
      } else if (block.kind === 'layout' && Array.isArray(block.galleryImages)) {
        for (const image of block.galleryImages) {
          const mediaID = String(image && image.media_id || '');
          if (validID(mediaID) && !owners.has(mediaID)) owners.set(mediaID, 'layout');
        }
      }
    }
    return owners;
  },
  // 复杂背景块进入视口时要补的本地素材：背景外壳本身（不进相册）和其中前景图。
  blockPendingMedia(block) {
    const ids = [];
    const push = mediaID => {
      if (!validID(mediaID) || ids.includes(mediaID)) return;
      const asset = this.mediaState(mediaID);
      if (asset && asset.kind === 'image' && !asset.preview_path && !asset.loading && !asset.error) ids.push(mediaID);
    };
    (block.regions || []).forEach(region => { if (region && region.kind === 'background') push(String(region.media_id || '')); });
    (block.galleryImages || []).forEach(image => push(String(image && image.media_id || '')));
    return ids;
  },
  pendingBlockMedia() {
    const targets = [];
    for (const block of this.data.blocks || []) {
      if (!block || block.kind !== 'layout') continue;
      const key = String(block.key || '');
      if (!key) continue;
      const ids = this.blockPendingMedia(block);
      if (ids.length) targets.push({ key, ids });
    }
    return targets;
  },
  observePendingMedia(sequence) {
    if (!this.scrollArmed || !this.isCurrent(sequence) || this.data.view !== 'note' || this.pageVisible === false) return;
    this.disconnectObservers();
    if (typeof wx.createIntersectionObserver !== 'function') { this.measureLazyMedia(); return; }
    const owners = this.blockImageOwners();
    const pending = this.displayImageIDs.filter(mediaID => {
      if (owners.get(mediaID) === 'layout') return false;
      const asset = this.mediaState(mediaID);
      return asset && asset.kind === 'image' && !asset.preview_path && !asset.loading && !asset.error;
    });
    const blocks = this.pendingBlockMedia();
    if (!pending.length && !blocks.length) return;
    // 每个元素一个 observer.observe，兼容真实微信基础库，不依赖不存在的 observeAll 方法。
    const observers = pending.map(mediaID => {
      const observer = wx.createIntersectionObserver(this, { thresholds: [0] });
      observer.relativeToViewport({ top: LAZY_MARGIN, bottom: LAZY_MARGIN }).observe('#team-media-' + mediaID, result => {
        if (result && result.intersectionRatio > 0) this.loadMedia(mediaID, sequence);
      });
      return observer;
    });
    blocks.forEach(target => {
      const observer = wx.createIntersectionObserver(this, { thresholds: [0] });
      observer.relativeToViewport({ top: LAZY_MARGIN, bottom: LAZY_MARGIN }).observe('#team-block-' + target.key, result => {
        if (result && result.intersectionRatio > 0) target.ids.forEach(mediaID => this.loadMedia(mediaID, sequence));
      });
      observers.push(observer);
    });
    this.mediaObservers = observers;
  },
  // 没有 IntersectionObserver 时按滚动位置测量：只有真实矩形与视口（含上下预取边距）相交的图片才补取；
  // 没有命中就结束本次测量，等下一次滚动，绝不提前下载屏外图片。
  measureLazyMedia() {
    if (!this.scrollArmed || this.measuringMedia || this.data.view !== 'note' || !this.isCurrent(this.sequence)) return;
    if (typeof wx.createSelectorQuery !== 'function') return;
    const sequence = this.sequence;
    this.measuringMedia = true;
    const query = wx.createSelectorQuery();
    const scoped = query && typeof query.in === 'function' ? query.in(this) : query;
    if (!scoped || typeof scoped.selectAll !== 'function') { this.measuringMedia = false; return; }
    scoped.selectAll('.team-media').boundingClientRect(rects => {
      this.measuringMedia = false;
      if (!this.isCurrent(this.sequence) || this.data.view !== 'note') return;
      const limit = (this.windowHeight || 667) + LAZY_MARGIN;
      const visible = [];
      (rects || []).forEach(rect => {
        const mediaID = String(rect && rect.dataset && rect.dataset.mediaId || '');
        if (!mediaID || visible.includes(mediaID)) return;
        if (Number(rect.top) < limit && Number(rect.bottom) > -LAZY_MARGIN) visible.push(mediaID);
      });
      const next = visible.find(mediaID => {
        const asset = this.mediaState(mediaID);
        return asset && asset.kind === 'image' && !asset.preview_path && !asset.loading && !asset.error;
      });
      if (next) this.loadMedia(next, sequence).then(() => this.measureLazyMedia());
      else this.measureLazyBlocks(sequence);
    }).exec();
  },
  // 无 IntersectionObserver 时按父层块矩形补取背景叠层内的前景图。
  measureLazyBlocks(sequence) {
    if (!this.scrollArmed || this.data.view !== 'note' || !this.isCurrent(sequence) || this.pageVisible === false) return;
    if (typeof wx.createSelectorQuery !== 'function') return;
    const query = wx.createSelectorQuery();
    const scoped = query && typeof query.in === 'function' ? query.in(this) : query;
    if (!scoped || typeof scoped.selectAll !== 'function') return;
    scoped.selectAll('.team-layout-block').boundingClientRect(rects => {
      if (!this.isCurrent(this.sequence) || this.data.view !== 'note') return;
      const limit = (this.windowHeight || 667) + LAZY_MARGIN;
      const keys = [];
      (rects || []).forEach(rect => {
        const key = String(rect && rect.dataset && rect.dataset.blockKey || '');
        if (!key || keys.includes(key)) return;
        if (Number(rect.top) < limit && Number(rect.bottom) > -LAZY_MARGIN) keys.push(key);
      });
      for (const key of keys) {
        const block = (this.data.blocks || []).find(item => item && item.kind === 'layout' && String(item.key) === key);
        if (!block) continue;
        for (const mediaID of this.blockPendingMedia(block)) void this.loadMedia(mediaID, sequence);
      }
    }).exec();
  },
  disconnectObservers() {
    if (this.mediaObserver) { this.mediaObserver.disconnect(); this.mediaObserver = null; }
    (this.mediaObservers || []).forEach(observer => { try { observer.disconnect(); } catch (_) {} });
    this.mediaObservers = [];
  },
  trackDownload(task) {
    if (!task || typeof task.abort !== 'function') return task;
    if (!this.downloadTasks) this.downloadTasks = new Set();
    this.downloadTasks.add(task);
    return task;
  },
  untrackDownload(task) { if (task && this.downloadTasks) this.downloadTasks.delete(task); },
  abortDownloads() {
    const tasks = Array.from(this.downloadTasks || []);
    this.downloadTasks = new Set();
    if (this.mediaLoads) this.mediaLoads.clear();
    tasks.forEach(task => { try { task.abort(); } catch (_) {} });
  },
  downloadMedia(mediaID, variant, kind, onProgress) {
    let task = null;
    const promise = api.downloadTeamCollectionMedia(this.rootID, this.noteKey.folderID, this.noteKey.contentID, this.noteKey.version, mediaID, variant, value => {
      task = value;
      this.trackDownload(value);
      if (value && typeof value.onProgressUpdate === 'function' && typeof onProgress === 'function') value.onProgressUpdate(onProgress);
    }, { kind });
    promise.then(() => this.untrackDownload(task), () => this.untrackDownload(task));
    return promise;
  },
  // 视频只用签名临时文件播放；按字节变化更新，避免重复进度事件反复 setData。
  syncVideoState(asset) {
    const state = {
      video_loading: !!asset.video_loading,
      video_progress_label: asset.video_progress_label || '',
      video_path: asset.video_path || '',
      error: asset.error || '',
    };
    if (this.data.kind === 'video') {
      this.setData({ mediaFrames: (this.data.mediaFrames || []).map(frame => frame.media_id === asset.media_id ? Object.assign({}, frame, state) : frame) });
      return;
    }
    this.setData({ blocks: (this.data.blocks || []).map(block => block && block.kind === 'video' && block.media_id === asset.media_id ? Object.assign({}, block, state) : block) });
  },
  discardTemp(path) {
    const value = String(path || '');
    if (!value || typeof wx.getFileSystemManager !== 'function') return;
    try {
      const manager = wx.getFileSystemManager();
      if (manager && typeof manager.unlink === 'function') manager.unlink({ filePath: value, fail() {} });
    } catch (_) {}
  },
  // 预览和相册共用同一个进行中的下载：首图、滚动懒载和全屏相册并发时只发一次请求。
  loadMedia(mediaID, sequence) {
    const currentSequence = sequence === undefined ? this.sequence : sequence;
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image' || asset.preview_path || !this.noteKey || this.data.view !== 'note' || this.pageVisible === false) return Promise.resolve('');
    if (!this.isCurrent(currentSequence)) return Promise.resolve('');
    if (!this.mediaLoads) this.mediaLoads = new Map();
    const key = currentSequence + ':' + mediaID + ':preview';
    const pending = this.mediaLoads.get(key);
    if (pending) return pending;
    asset.loading = true;
    asset.error = '';
    this.renderNote();
    let result;
    try { result = this.downloadMedia(mediaID, 'preview'); } catch (error) { result = Promise.reject(error); }
    const promise = Promise.resolve(result).then(path => {
      this.mediaLoads.delete(key);
      if (!path) return '';
      if (!this.isCurrent(currentSequence) || this.data.view !== 'note') { this.discardTemp(path); return ''; }
      asset.loading = false;
      asset.preview_path = path;
      asset.error = '';
      this.trackTemp(path);
      this.renderNote();
      return path;
    }, error => {
      this.mediaLoads.delete(key);
      if (!this.isCurrent(currentSequence) || this.data.view !== 'note') {
        if (error && error.tempFilePath) this.discardTemp(error.tempFilePath);
        return '';
      }
      asset.loading = false;
      if (authLost(error)) { this.loseTeamAccess(); return ''; }
      asset.error = gone(error) ? '图片已不可用' : '图片加载失败';
      this.renderNote();
      if (gone(error)) this.quietRefreshRoot();
      return '';
    });
    this.mediaLoads.set(key, promise);
    return promise;
  },
  loadOriginalMedia(mediaID, sequence) {
    const currentSequence = sequence === undefined ? this.sequence : sequence;
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image' || asset.original_path || !this.noteKey || this.data.view !== 'note' || this.pageVisible === false) return Promise.resolve('');
    if (!this.isCurrent(currentSequence)) return Promise.resolve('');
    if (!this.mediaLoads) this.mediaLoads = new Map();
    const key = currentSequence + ':' + mediaID + ':original';
    const pending = this.mediaLoads.get(key);
    if (pending) return pending;
    asset.original_loading = true;
    asset.error = '';
    this.renderNote();
    let result;
    try { result = this.downloadMedia(mediaID, 'original'); } catch (error) { result = Promise.reject(error); }
    const promise = Promise.resolve(result).then(path => {
      this.mediaLoads.delete(key);
      if (!path) return '';
      if (!this.isCurrent(currentSequence) || this.data.view !== 'note') { this.discardTemp(path); return ''; }
      asset.original_loading = false;
      asset.original_path = path;
      asset.error = '';
      this.trackTemp(path);
      this.renderNote();
      return path;
    }, error => {
      this.mediaLoads.delete(key);
      if (!this.isCurrent(currentSequence) || this.data.view !== 'note') {
        if (error && error.tempFilePath) this.discardTemp(error.tempFilePath);
        return '';
      }
      asset.original_loading = false;
      if (authLost(error)) { this.loseTeamAccess(); return ''; }
      if (gone(error)) { asset.error = '图片已不可用'; this.quietRefreshRoot(); }
      this.renderNote();
      return '';
    });
    this.mediaLoads.set(key, promise);
    return promise;
  },
  galleryComponent() {
    if (typeof this.selectComponent !== 'function') return null;
    try { return this.selectComponent('#noteImageGallery'); } catch (_) { return null; }
  },
  closeImageGallery() {
    const finish = this.galleryFinish;
    if (typeof finish !== 'function') return;
    this.galleryFinish = null;
    const gallery = this.galleryComponent();
    if (gallery && typeof gallery.close === 'function') {
      try { gallery.close(); } catch (_) {}
    }
    finish();
  },
  // displayImageIDs 已按正文显示顺序给出图片；这里只补已缓存的临时路径，不预取未展示图片。
  openImageGallery(mediaID, startOriginal) {
    if (!this.noteKey || this.data.view !== 'note' || this.pageVisible === false) return;
    const ids = this.displayImageIDs || [];
    if (!ids.includes(mediaID)) return;
    const gallery = this.galleryComponent();
    if (!gallery || typeof gallery.open !== 'function') return;
    const sequence = this.sequence;
    this.closeImageGallery();
    this.pauseVideo();
    const assets = new Map((this.rawMedia || []).map(asset => [asset.media_id, asset]));
    const images = ids.map(id => {
      const asset = assets.get(id) || {};
      const image = { id };
      if (asset.preview_path) image.preview = asset.preview_path;
      if (asset.original_path) image.original = asset.original_path;
      return image;
    });
    const session = {};
    this.gallerySession = session;
    const finish = () => {
      if (this.gallerySession !== session) return;
      this.gallerySession = null;
      this.galleryFinish = null;
    };
    this.galleryFinish = finish;
    try {
      gallery.open({
        images,
        currentID: mediaID,
        startOriginal: !!startOriginal,
        load: (id, variant) => this.loadGalleryMedia(id, variant, sequence),
        isCurrent: () => this.isCurrent(sequence) && this.data.view === 'note' && this.pageVisible !== false,
        // 只有当前仍存活的相册会话才能清缓存，旧会话不能影响同一页重开的新相册或新笔记。
        invalidate: (id, variant, failedPath) => {
          if (this.gallerySession !== session) return;
          this.invalidateGalleryMedia(id, variant, failedPath, sequence);
        },
        onClose: finish,
      });
    } catch (_) {
      try { if (typeof gallery.close === 'function') gallery.close(); } catch (_) {}
      finish();
    }
  },
  loadGalleryMedia(mediaID, variant, sequence) {
    if (!this.isCurrent(sequence) || this.data.view !== 'note' || this.pageVisible === false) return Promise.resolve('');
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image') return Promise.resolve('');
    // 页面缓存可能已经先于相册完成；此时直接给出本地路径，避免 loadMedia 因已有缓存返回空串造成白图。
    const cached = variant === 'original' ? asset.original_path : asset.preview_path;
    if (cached) return Promise.resolve(cached);
    return variant === 'original' ? this.loadOriginalMedia(mediaID, sequence) : this.loadMedia(mediaID, sequence);
  },
  // 只失效与失败路径完全一致的本地缓存；预览/原图共用同一路径时一次清掉并只 unlink 一次。
  invalidateGalleryMedia(mediaID, variant, failedPath, sequence) {
    if (!this.isCurrent(sequence) || this.data.view !== 'note' || this.pageVisible === false || !this.noteKey) return;
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image') return;
    const failed = String(failedPath || '');
    if (!failed) return;
    let cleared = false;
    if (asset.preview_path === failed) { asset.preview_path = ''; cleared = true; }
    if (asset.original_path === failed) { asset.original_path = ''; cleared = true; }
    if (!cleared) return;
    if (this.tempFiles && this.tempFiles.delete(failed)) this.discardTemp(failed);
    asset.error = '';
    this.renderNote();
  },
  previewMedia(event) {
    const detail = event && event.detail || {};
    const dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    const mediaID = String(detail.mediaId || dataset.mediaId || '');
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image') return;
    this.openImageGallery(mediaID, false);
  },
  onMediaError(event) {
    const detail = event && event.detail || {};
    const dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    const mediaID = String(detail.mediaId || dataset.mediaId || '');
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image') return;
    asset.preview_path = '';
    asset.error = '图片加载失败';
    this.renderNote();
  },
  viewOriginal(event) {
    const detail = event && event.detail || {};
    const dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    const mediaID = String(detail.mediaId || dataset.mediaId || '');
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'image' || !this.noteKey || this.data.view !== 'note') return;
    this.openImageGallery(mediaID, true);
  },
  async playVideo(event) {
    const mediaID = String(event.currentTarget.dataset.mediaId || '');
    const asset = this.mediaState(mediaID);
    if (!asset || asset.kind !== 'video' || asset.video_loading || !this.noteKey || this.data.view !== 'note') return;
    if (asset.video_path) { this.startPlayer(mediaID); return; }
    const sequence = this.sequence;
    asset.video_loading = true;
    asset.error = '';
    asset.video_progress = 0;
    asset.video_received = 0;
    asset.video_total = 0;
    asset.video_progress_label = '';
    this.renderNote();
    const onProgress = progress => {
      if (!this.isCurrent(sequence) || this.data.view !== 'note') return;
      const received = Math.max(0, Number(progress && progress.totalBytesWritten) || 0);
      const total = Math.max(0, Number(progress && progress.totalBytesExpectedToWrite) || 0);
      const percent = total > 0
        ? Math.min(100, Math.floor(received * 100 / total))
        : Math.max(0, Math.min(100, Math.floor(Number(progress && progress.progress) || 0)));
      if (received === asset.video_received && percent === asset.video_progress) return;
      asset.video_received = received;
      asset.video_total = total;
      asset.video_progress = percent;
      asset.video_progress_label = total > 0
        ? percent + '% · ' + formatBytes(received) + '/' + formatBytes(total)
        : (received > 0 ? '已下载 ' + formatBytes(received) : percent + '%');
      this.syncVideoState(asset);
    };
    try {
      const path = await this.downloadMedia(mediaID, 'original', 'video', onProgress);
      if (!this.isCurrent(sequence) || this.data.view !== 'note') { if (path) this.discardTemp(path); return; }
      asset.video_path = path;
      asset.video_progress_label = '';
      this.trackTemp(path);
      this.renderNote();
      this.startPlayer(mediaID);
    } catch (error) {
      if (!this.isCurrent(sequence) || this.data.view !== 'note') { if (error && error.tempFilePath) this.discardTemp(error.tempFilePath); return; }
      if (authLost(error)) { this.loseTeamAccess(); return; }
      asset.error = gone(error) ? '视频已不可用' : '视频加载失败，请重试';
      this.renderNote();
      if (gone(error)) this.quietRefreshRoot(); else toast('视频加载失败，请重试');
    } finally {
      asset.video_loading = false;
      if (this.isCurrent(sequence) && this.data.view === 'note') this.renderNote();
    }
  },
  startPlayer(mediaID) {
    if (typeof wx.createVideoContext !== 'function') return;
    const player = wx.createVideoContext('team-video-' + mediaID, this);
    if (player && typeof player.play === 'function') player.play();
  },
  pauseVideo() {
    if (typeof wx.createVideoContext !== 'function') return;
    (this.rawMedia || []).filter(asset => asset.kind === 'video' && asset.video_path).forEach(asset => {
      const player = wx.createVideoContext('team-video-' + asset.media_id, this);
      if (player && typeof player.pause === 'function') player.pause();
    });
  },
  backToDirectory() {
    this.sequence += 1;
    this.closeImageGallery();
    this.noteKey = null;
    this.resetScrollGate();
    this.pauseVideo();
    this.abortDownloads();
    this.cleanupTempFiles();
    this.disconnectObservers();
    this.rawContent = null;
    this.rawMedia = [];
    this.displayImageIDs = [];
    this.firstImageID = '';
    this.setData({ view: 'directory', noteLoading: false, noteError: '', note: null, kind: '', bodyText: '', blocks: [], articleParts: [], mediaFrames: [], noteMedia: [] });
    this.applyDirectory();
  },
  retry() {
    if (this.data.view === 'note' && this.noteKey) this.openNote(this.noteKey.folderID, this.noteKey.contentID, this.noteKey.version);
    else this.loadDirectory({ notice: '' });
  },
  clearForAccessLoss(denied, message) {
    this.sequence += 1;
    this.rootSequence += 1;
    this.closeImageGallery();
    this.resetScrollGate();
    this.pauseVideo();
    this.abortDownloads();
    this.cleanupTempFiles();
    this.disconnectObservers();
    this.folders = [];
    this.expanded = {};
    this.rawContent = null;
    this.rawMedia = [];
    this.displayImageIDs = [];
    this.firstImageID = '';
    this.noteKey = null;
    this.setData({
      view: 'directory', loading: false, denied: !!denied, error: message, notice: '', title: '', itemCount: 0, folders: [], rows: [],
      noteLoading: false, noteError: '', note: null, kind: '', bodyText: '', blocks: [], articleParts: [], mediaFrames: [], noteMedia: [],
    });
  },
  resetForAccount(current) {
    this.sequence += 1;
    this.sessionAccount = current;
    this.clearForAccessLoss(false, '');
  },
  loseTeamAccess() {
    this.clearForAccessLoss(true, '团队合集暂不可访问，可能已关闭共享或失去组织资格。');
  },
  trackTemp(path) { if (path && this.tempFiles) this.tempFiles.add(String(path)); },
  cleanupTempFiles() {
    const files = Array.from(this.tempFiles || []);
    this.tempFiles = new Set();
    if (typeof wx.getFileSystemManager !== 'function') return;
    let manager = null;
    try { manager = wx.getFileSystemManager(); } catch (_) { return; }
    if (!manager || typeof manager.unlink !== 'function') return;
    files.forEach(filePath => { try { manager.unlink({ filePath, fail() {} }); } catch (_) {} });
  },
});
export {};
