// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { preserveLayoutBody, renderArticleDocument } = require('../../utils/article-document');
const { textBlock, headingBlock, quoteBlock, listBlock, mediaIDs, articleBody, articleDocument } = require('../../utils/article-editor');
const { startAIStream } = require('../../utils/ai-stream');
const { noteWritingPrompt, socialIntroPrompt, fieldWritingPrompt } = require('../../utils/writing-policy');
const galleryStrip = require('../../utils/gallery-strip');
const AI_WRITING_FIELDS = {
  title: { label: '标题', maxLength: 80 },
  shareCopy: { label: '好友转发文案', maxLength: 2000 },
  momentsCopy: { label: '朋友圈文案', maxLength: 2000 },
};
let presentationTools;
let videoUploadTools;
function contentPresentation() { if (!presentationTools) presentationTools = require('../../utils/content-presentation'); return presentationTools; }
function resumableVideoUpload() { if (!videoUploadTools) videoUploadTools = require('../../utils/resumable-video-upload'); return videoUploadTools; }

function writingFacts(blocks) {
  return blocks.map(block => {
    if (block.kind === 'list') return (block.items || []).filter(Boolean).join('\n');
    if (block.kind === 'image' || block.kind === 'video') return String(block.caption || '').trim();
    return String(block.text || '').trim();
  }).filter(Boolean).join('\n\n').slice(0, 6000);
}
function initialBlocks(content, presentation) {
  if (!content) return [textBlock('')];
  if (content.body_format !== 'article_v2') return [textBlock(content.body || '')];
  const document = articleDocument(content);
  const blocks = document && Array.isArray(document.blocks) && document.blocks.length ? document.blocks : [textBlock('')];
  if (presentation === 'article') return blocks;
  const migrated = migrateRepeatedCaptions(blocks);
  return socialBlocks(presentation === 'video' ? migrateLegacyVideoCaption(migrated) : migrated);
}
function mediaHeight(asset) {
  const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : { windowWidth: 375, windowHeight: 667 };
  const frameWidth = Math.max(240, Number(windowInfo.windowWidth || 375));
  const width = Math.max(1, Number(asset && asset.width) || (asset && asset.kind === 'video' ? 16 : 3));
  const height = Math.max(1, Number(asset && asset.height) || (asset && asset.kind === 'video' ? 9 : 4));
  return Math.max(120, Math.min(Math.round(frameWidth * height / width), Math.round(Number(windowInfo.windowHeight || 667) * 0.68)));
}
function migrateRepeatedCaptions(blocks) {
  const captions = new Map();
  blocks.forEach(block => {
    const caption = block.kind === 'image' || block.kind === 'video' ? String(block.caption || '').trim() : '';
    if (caption.length >= 30) captions.set(caption, (captions.get(caption) || 0) + 1);
  });
  const repeated = [...captions].filter(([, count]) => count > 1).map(([caption]) => caption);
  if (!repeated.length) return blocks;
  const existingText = new Set(blocks.filter(block => block.kind === 'paragraph').map(block => String(block.text || '').trim()));
  const next = blocks.map(block => repeated.includes(String(block.caption || '').trim()) ? { ...block, caption: '' } : block);
  repeated.forEach(text => { if (!existingText.has(text)) next.push(textBlock(text)); });
  return next;
}
function migrateLegacyVideoCaption(blocks) {
  const video = blocks.find(block => block.kind === 'video');
  const caption = String(video && video.caption || '').trim();
  if (!video || caption.length < 30) return blocks;
  const paragraphs = blocks.filter(block => block.kind === 'paragraph' && String(block.text || '').trim());
  if (paragraphs.length && !paragraphs.some(block => String(block.text || '').trim() === caption)) return blocks;
  const next = blocks.map(block => block === video ? { ...block, caption: '' } : block);
  if (!paragraphs.length) next.push(textBlock(caption));
  return next;
}
function socialBlocks(blocks) {
  return blocks.filter(block => block.kind === 'image' || block.kind === 'video').concat(blocks.filter(block => block.kind === 'paragraph'));
}
function decorateBlocks(blocks, media) {
  const byID = new Map((media || []).map(asset => [asset.media_id, asset]));
  return blocks.map((block, index) => {
    const asset = block.media_id ? byID.get(block.media_id) || null : null;
    return { ...block, index, asset, mediaHeight: asset ? mediaHeight(asset) : 0 };
  });
}
function blockViews(blocks, media) {
  const renderedBlocks = decorateBlocks(blocks, media);
  const imageBlocks = renderedBlocks.filter(block => block.kind === 'image').map(block => ({ ...block, blockIndex: block.index }));
  return {
    renderedBlocks,
    imageBlocks,
    videoBlocks: renderedBlocks.filter(block => block.kind === 'video').map(block => ({ ...block, blockIndex: block.index })),
  };
}
function mergeAssets(...groups) {
  const assets = new Map();
  groups.forEach(group => (Array.isArray(group) ? group : [group]).filter(Boolean).forEach(asset => assets.set(asset.media_id, { ...(assets.get(asset.media_id) || {}), ...asset })));
  return [...assets.values()];
}
function documentTitle(name) { return String(name || '').replace(/\.(pdf|docx|pptx)$/i, '').trim().slice(0, 80) || '文档资料'; }
function postText(blocks) { return blocks.filter(block => block.kind === 'paragraph').map(block => String(block.text || '').trim()).filter(Boolean).join('\n\n'); }
function hasStructuredBlocks(blocks) { return blocks.some(block => !['paragraph', 'image', 'video'].includes(block.kind)); }
function mediaBlocks(blocks, kind) { return blocks.filter(block => block.kind === kind); }
function sessionAccountKey(value) {
  let hash = 2166136261;
  const text = String(value || '');
  for (let index = 0; index < text.length; index += 1) hash = Math.imul(hash ^ text.charCodeAt(index), 16777619);
  return `account-${(hash >>> 0).toString(16)}`;
}
function readEditorCover(filePath) {
  if (!filePath || typeof wx.getFileInfo !== 'function' || typeof wx.getFileSystemManager !== 'function') return Promise.resolve('');
  const maxBase64Length = 4 * Math.ceil(256 * 1024 / 3);
  return new Promise(resolve => wx.getFileInfo({
    filePath,
    success: info => {
      if (Number(info && info.size) > 256 * 1024) { resolve(''); return; }
      wx.getFileSystemManager().readFile({
        filePath, encoding: 'base64',
        success: result => {
          const value = typeof result.data === 'string' ? result.data : '';
          resolve(value.length <= maxBase64Length ? value : '');
        },
        fail: () => resolve(''),
      });
    },
    fail: () => resolve(''),
  }));
}
function editorImageCompressionBounds(filePath) {
  if (!filePath || typeof wx.getImageInfo !== 'function') return Promise.resolve({});
  return new Promise(resolve => wx.getImageInfo({
    src: filePath,
    success: info => {
      const width = Number(info && info.width), height = Number(info && info.height);
      if (!(width > 480 || height > 480)) { resolve({}); return; }
      resolve(width >= height ? { compressedWidth: 480 } : { compressedHeight: 480 });
    },
    fail: () => resolve({}),
  }));
}
async function prepareEditorImage(filePath) {
  if (!filePath || typeof wx.compressImage !== 'function') return null;
  const bounds = await editorImageCompressionBounds(filePath);
  return new Promise(resolve => wx.compressImage({
    src: filePath,
    quality: 72,
    ...bounds,
    success: async result => {
      const thumbnailPath = String(result && result.tempFilePath || '');
      resolve({ thumbnailPath, coverBase64: await readEditorCover(thumbnailPath) });
    },
    fail: () => resolve({ thumbnailPath: '', coverBase64: '' }),
  }));
}
function galleryUploadError(error) {
  const message = String(error?.message || '');
  if (error?.statusCode === 413) {
    return message.startsWith('转换后的 JPG') ? message : '单张原图最大 10 MB，请换一张较小的图片';
  }
  if (/图片格式不支持|仅支持经过类型校验的PNG/.test(message)) return '图片格式不支持，请转为 JPG 或 PNG';
  if (message === '图片尺寸无效') return '图片损坏或尺寸过大，请重新选择';
  if (/uploadFile:fail.*timeout/i.test(message)) return '上传超时，请重试';
  if (/no such file|file not found/i.test(message)) return '本地图片已失效，请移除后重新选择';
  if (/uploadFile:fail/i.test(message)) return '网络连接中断，请检查网络后重试';
  return message || '图片上传失败，请重试';
}
function editorActor() {
  try {
    const profile = wx.getStorageSync('userInfo') || {};
    const id = profile && typeof profile === 'object' ? String(profile.id || '') : '';
    if (id) return id;
  } catch (_) { /* 未缓存资料时回退到登录凭证 */ }
  return String(wx.getStorageSync('token') || '');
}
function socialMediaSignature(blocks) {
  return JSON.stringify((blocks || []).filter(block => block.kind === 'image' || block.kind === 'video').map(block => ({ kind: block.kind, media_id: block.media_id, caption: block.caption || '' })));
}
function cloneEditorBlocks(blocks) {
  return (blocks || []).map(block => ({ ...block, ...(Array.isArray(block.items) ? { items: block.items.slice() } : {}) }));
}
function articleAIPlan(blocks) {
  let targetIndex = -1;
  (blocks || []).forEach((block, index) => {
    if (block.kind === 'paragraph' && !String(block.text || '').trim()) targetIndex = index;
  });
  return { targetIndex: targetIndex < 0 ? (blocks || []).length : targetIndex, append: targetIndex < 0 };
}
function articleRestoreMatches(state, currentBlocks) {
  const original = state && state.blocks || [], plan = state && state.articlePlan;
  if (!plan) return false;
  const current = currentBlocks || [];
  if (plan.append) {
    return current.length === original.length + 1 && plan.targetIndex === original.length
      && current[plan.targetIndex] && current[plan.targetIndex].kind === 'paragraph'
      && JSON.stringify(current.slice(0, plan.targetIndex)) === JSON.stringify(original);
  }
  if (current.length !== original.length || !current[plan.targetIndex] || current[plan.targetIndex].kind !== 'paragraph') return false;
  return current.every((block, index) => index === plan.targetIndex || JSON.stringify(block) === JSON.stringify(original[index]));
}
function presentationErrors(view, media) {
  const errors = new Map((media || []).filter(asset => asset.preview_error).map(asset => [asset.media_id, asset.preview_error]));
  return (view.media || []).concat(view.blocks || []).reduce((result, item) => {
    if (item.media_id && item.errorKey && errors.has(item.media_id)) result[item.errorKey] = errors.get(item.media_id);
    return result;
  }, {});
}
function presentationSourceMedia(view) {
  const items = (view && view.media || []).concat(view && view.blocks || []).filter(item => item && ['image', 'video'].includes(item.kind));
  return mergeAssets(items.map(item => ({
    ...item,
    // The gallery rebuild assigns error keys to each reference, not each source.
    ...(view.kind === 'gallery' ? { errorKey: undefined } : {}),
    width: Number(item.intrinsicWidth) || Number(item.width) || 0,
    height: Number(item.intrinsicHeight) || Number(item.height) || 0,
  })));
}

function articlePreviewMedia(paths) {
  return paths.map(asset => ({
    ...asset,
    url: asset.local_path || (asset.playback_expires_at ? asset.url : ''),
  }));
}

let videoCoverFileSequence = 0;
function videoCoverTimeLabel(time) {
  const seconds = Math.floor(time / 1000);
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0') + '.' + Math.floor(time % 1000 / 100);
}

Page({
  data: {
    ...galleryStrip.data,
    authorization: null, authorizationLoading: true, authorizationMessage: '',
    id: '', loading: true, busy: false, mediaUploadMessage: '', error: '', denied: false, disabled: false, loginRequired: false, context: null,
    title: '', owner_id: '', ownerDisplayName: '', ownerIndex: 0, rights: 'own', source_note: '', source_url: '', cover_media_id: '', revision: 0, version: 0, status: 'draft', body_format: 'article_v2',
    presentation: 'article', postText: '', videoLayout: 'channels', shareCopy: '', momentsCopy: '', videoOptionsPanel: '', videoUploadProgress: 0, videoUploadMessage: '', fieldErrors: {}, activeBlockIndex: -1, presentationView: null, presentationMediaErrors: {}, videoStarted: {},
    galleryImagePreview: null, editorVideoPreview: null, editorVideoLoading: false,
    galleryUploadSlots: [], galleryTags: [], galleryTagInputOpen: false, galleryTagDraft: '',
    videoCoverPicker: null, videoCoverCandidates: null, pendingVideoCover: null, videoCoverPath: '', videoCoverAutoLoading: false,
    blocks: [textBlock('')], renderedBlocks: [], imageBlocks: [], galleryCaptionID: '', videoBlocks: [], media: [], preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false,
    legacyReadOnly: false, legacyBody: '', legacyMedia: [], notice: '',
    layoutReadOnly: false, layoutBody: '', layoutMediaIDs: [], layoutBlocks: [],
    documentReadOnly: false, documentAsset: null, documentCandidates: [], deleted: false, serverReadOnly: false,
    settingsExpanded: false, mediaExpanded: false, moreExpanded: false, tagsText: '', pinned: false,
    aiInlineStreaming: false, aiInlineError: '', aiInlineNotice: '', aiInlineCanRestore: false, aiInlineConflict: false, aiSuggestion: null, aiWritingTarget: '',
    keyboardHeight: 0,
  },
  ...galleryStrip.methods,
  onLoad(options) {
    this._unloaded = false;
    this._resourceAuthorizationDenied = false;
    this._inlineAIGeneration = 0;
    this._inlineAIActive = null;
    this._inlineAIOriginal = null;
    this._inlineAITask = null;
    this._contentSaveActive = null;
    this._contentPublishActive = null;
    this.setData({ id: String(options.id || '') });
    const channel = this.getOpenerEventChannel && this.getOpenerEventChannel();
    const sourceToken = String(wx.getStorageSync('token') || '');
    this._createToken = sourceToken;
    this._manualImportID = !options.id && options.import_id ? String(options.import_id) : '';
    this._pendingCreateAction = !options.id && ['media', 'document', 'gallery', 'video', 'article'].includes(options.action || options.kind) ? (options.action || options.kind) : '';
    if (channel && channel.on) channel.on('prefillContent', payload => this.receivePrefill(payload, sourceToken));
  },
  onShow() {
    wx.hideShareMenu();
    this.setData({ keyboardHeight: 0 });
    const token = String(wx.getStorageSync('token') || ''), actor = editorActor();
    const changed = token !== this._token || this._actor !== undefined && actor !== this._actor;
    if (changed) {
      this._pendingDraftCreate = null;
      this._previewLayoutMedia = null;
      this.resetVideoCoverFrames(true);
      this.cancelGalleryDrag();
      this.closeGalleryImagePreview(false);
      this.closeEditorVideo();
      this._galleryBatch = null;
      this.setData({ galleryScrollLeft: 0, galleryUploadSlots: [], galleryTags: [], galleryTagDraft: '', galleryTagInputOpen: false, tagsText: '' });
      this.invalidateInlineSocialAI({ write: false, clearOriginal: true });
      this.setData({ context: null, title: '', owner_id: '', ownerDisplayName: '', ownerIndex: 0, rights: 'own', source_note: '', source_url: '', cover_media_id: '', revision: 0, version: 0, status: 'draft', body_format: 'article_v2', presentation: 'article', postText: '', videoLayout: 'channels', shareCopy: '', momentsCopy: '', videoOptionsPanel: '', videoUploadProgress: 0, videoUploadMessage: '', fieldErrors: {}, activeBlockIndex: -1, presentationView: null, presentationMediaErrors: {}, videoStarted: {}, blocks: [textBlock('')], renderedBlocks: [], imageBlocks: [], galleryCaptionID: '', videoBlocks: [], media: [], preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, legacyReadOnly: false, legacyBody: '', legacyMedia: [], layoutReadOnly: false, layoutBody: '', layoutMediaIDs: [], layoutBlocks: [], documentReadOnly: false, documentAsset: null, documentCandidates: [], deleted: false, serverReadOnly: false, notice: '', error: '', denied: false, disabled: false, busy: false, mediaUploadMessage: '', aiInlineStreaming: false, aiInlineError: '', aiInlineNotice: '', aiInlineCanRestore: false, aiInlineConflict: false, aiSuggestion: null, aiWritingTarget: '' });
      this._publishSignature = ''; this._publishKey = ''; this._revokeSignature = ''; this._revokeKey = '';
      this._loaded = false;
      this._resourceAuthorizationDenied = false;
      this._savedSignature = '';
      this._mediaUploadActive = null;
      this._contentSaveActive = null;
      this._contentPublishActive = null;
      this._directPublishCheckpoint = null;
      this.setData({ settingsExpanded: false, mediaExpanded: false, moreExpanded: false });
    }
    this._token = token; this._actor = actor; this._epoch = (this._epoch || 0) + 1;
    this.setData({ authorization: null, authorizationLoading: !!token, loginRequired: !token, loading: !!token && !this._loaded, busy: !!this._mediaUploadActive || !!this._contentSaveActive });
    if (token && !this._loaded) this.load(this._epoch);
    else if (token && this._loaded) {
      const epoch = this._epoch;
      void this.checkWorkbenchAuthorization(epoch).then(allowed => { if (allowed && this.current(epoch)) return this.resumeMediaPreviews(epoch); });
    }
  },
  onHide() { this.setData({ authorizationLoading: true, keyboardHeight: 0 }); this._authorizationRequest = (this._authorizationRequest || 0) + 1; this.cancelGalleryDrag(); this.closeGalleryImagePreview(false); this.closeEditorVideo(); this.invalidateInlineSocialAI({ restore: true, clearOriginal: !!this._inlineAIActive, notice: '' }); this.pauseLayoutVideos(); },
  onUnload() { this._unloaded = true; this.resetVideoCoverFrames(true); this.cancelGalleryDrag(); this.closeGalleryImagePreview(false); this.closeEditorVideo(); this.invalidateInlineSocialAI({ write: false, clearOriginal: true }); this._contentPublishActive = null; this._epoch = (this._epoch || 0) + 1; this.pauseLayoutVideos(); },
  current(epoch) { return epoch === this._epoch && this._token === String(wx.getStorageSync('token') || ''); },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  retry() { const epoch = this._epoch = (this._epoch || 0) + 1; return this._loaded ? this.checkWorkbenchAuthorization(epoch) : this.load(epoch); },
  handleAuthorizationFailure(error) {
    const status = Number(error && error.statusCode);
    if (![401, 403].includes(status) || this._unloaded || this._token !== String(wx.getStorageSync('token') || '')) return false;
    this._epoch = (this._epoch || 0) + 1;
    this._authorizationRequest = (this._authorizationRequest || 0) + 1;
    this._resourceAuthorizationDenied = this._loaded === true && !!this.data.owner_id;
    this._contentSaveActive = null; this._contentPublishActive = null; this._mediaUploadActive = null;
    this._videoCoverSource = null;
    this._manualCoverRequest = null;
    // 在途的图集上传批次同时作废：批次循环的存活判据是 galleryBatchCurrent，置空后立刻停下，不再逐张重试。
    // 已选中但还没并进草稿的图片连同占位槽一起放弃：槽位留着会让重试/移除入口因为批次为空而静默失效，
    // 保存入口也会被它挡住（与正常收尾时 `_galleryBatch = null` 与清槽位同时做的写法一致）。
    const abandonedSlots = !!(this._galleryBatch && this._galleryBatch.rows && this._galleryBatch.rows.length);
    this._galleryBatch = null;
    this.invalidateInlineSocialAI({ restore: true, clearOriginal: true, notice: '' });
    this.pauseLayoutVideos();
    // Keep the unsaved draft in memory, but remove preview/download controls and
    // stop all pending operations until current entitlement and scope are checked.
    this.setData({ authorization: null, authorizationLoading: false, authorizationMessage: error.message || '工作台授权已失效，请联系管理员。',
      denied: status === 403, loginRequired: status === 401, busy: false, loading: false, preview: null,
      previewBlocks: [], previewCover: null, previewLayoutBlocks: [], presentationView: null, moreExpanded: false, mediaExpanded: false, mediaUploadMessage: '',
      videoCoverPicker: null, videoCoverCandidates: null, videoCoverAutoLoading: false,
      ...(abandonedSlots ? { galleryUploadSlots: [], notice: '未完成的图片已放弃，请重新选择。' } : {}) });
    this.pruneVideoCoverFiles();
    return true;
  },
  async checkWorkbenchAuthorization(epoch) {
    const requestId = this._authorizationRequest = (this._authorizationRequest || 0) + 1;
    this.setData({ authorization: null, authorizationLoading: true, authorizationMessage: '', denied: false });
    try {
      const authorization = await api.workbenchAuthorization();
      if (!this.current(epoch) || this._unloaded || requestId !== this._authorizationRequest) return false;
      if (authorization.allowed && this._resourceAuthorizationDenied) {
        const context = await api.workbenchContext();
        if (!this.current(epoch) || this._unloaded || requestId !== this._authorizationRequest) return false;
        if (!context.enabled || context.can_manage === false || !(context.owners || []).includes(this.data.owner_id)) throw Object.assign(new Error('当前内容归属不可访问，请联系管理员。'), { statusCode: 403 });
        if (this.data.id) await api.getContent(this.data.id);
        if (!this.current(epoch) || this._unloaded || requestId !== this._authorizationRequest) return false;
        this._resourceAuthorizationDenied = false;
        this.setData({ context });
      }
      if (!authorization.allowed) {
        this.handleAuthorizationFailure({ statusCode: 403, message: authorization.message });
        this.setData({ authorization });
        return false;
      }
      this.setData({ authorization, authorizationLoading: false, loading: false, denied: false, authorizationMessage: authorization.message });
      return true;
    } catch (error) {
      if (!this.current(epoch) || this._unloaded || requestId !== this._authorizationRequest) return false;
      this.invalidateInlineSocialAI({ restore: true, clearOriginal: true, notice: '' });
      this.setData({ authorizationLoading: false, loading: false, denied: true, loginRequired: error.statusCode === 401, authorizationMessage: error.message || '暂时无法确认工作台授权，请重试。' });
      return false;
    }
  },
  async load(suppliedEpoch) {
    if (!this._token) this._token = String(wx.getStorageSync('token') || '');
    if (!this._token) return;
    const epoch = suppliedEpoch || (this._epoch = (this._epoch || 0) + 1);
    this.setData({ loading: true, error: '', denied: false, disabled: false, loginRequired: false, videoStarted: {} });
    try {
      if (!await this.checkWorkbenchAuthorization(epoch)) return;
      this.setData({ loading: true });
      const context = await api.workbenchContext();
      if (!this.current(epoch)) return;
      if (!context.enabled || context.can_manage === false) { this.setData({ context, denied: context.can_manage === false, disabled: !context.enabled, loading: false }); return; }
      const content = this.data.id ? await api.getContent(this.data.id) : null;
      if (!this.current(epoch)) return;
      const manual = !content && this._manualImportID && this._createToken === this._token ? await api.getImport(this._manualImportID) : null;
      if (!this.current(epoch)) return;
      if (manual && (!['failed', 'blocked'].includes(manual.status) || !(context.owners || []).includes(manual.owner_id))) throw new Error('导入任务已更新，请返回重新选择');
      const targetOwner = content ? content.owner_id : manual ? manual.owner_id : (context.owners || [])[0] || '';
      const mediaPage = await api.listWorkbenchMedia({ owner: targetOwner });
      if (!this.current(epoch)) return;
      const bodyFormat = content ? content.body_format || 'plain' : 'article_v2';
      const documentReadOnly = !!content && bodyFormat === 'document_v1' && content.type === 'document';
      const legacyReadOnly = !!content && bodyFormat !== 'article_v2' && !documentReadOnly;
      let layoutReadOnly = false;
      if (content && bodyFormat === 'article_v2') { try { const document = JSON.parse(content.body); layoutReadOnly = typeof document.layout_html === 'string' && !!document.layout_html; } catch (_) {} }
      const presentation = content && bodyFormat === 'article_v2' ? contentPresentation().inferContentPresentation(content) : 'article';
      const parsedDocument = articleDocument(content) || {};
      const blocks = initialBlocks(content, presentation);
      const associated = mergeAssets(content && content.media || [], content && content.cover || []);
      const assets = mergeAssets(mediaPage.items || [], associated);
      const previews = new Set(legacyReadOnly || layoutReadOnly ? associated.map(asset => asset.media_id) : mediaIDs(blocks));
      if (content && content.cover) previews.add(content.cover.media_id);
      const waitsForPreviews = legacyReadOnly || layoutReadOnly || documentReadOnly;
      const loadedMedia = waitsForPreviews ? await this.loadPrivatePaths(assets, previews, epoch) : assets.map(asset => ({ ...asset, local_path: '' }));
      if (!this.current(epoch)) return;
      this._loaded = true;
      const legacyIDs = new Set(associated.map(asset => asset.media_id));
      const media = loadedMedia.filter(asset => asset.kind === 'image' || asset.kind === 'video');
      const documentCandidates = loadedMedia.filter(asset => asset.kind === 'document');
      const documentAsset = documentReadOnly ? loadedMedia.find(asset => associated.some(item => item.media_id === asset.media_id) && asset.kind === 'document') || null : null;
      const layoutBlocks = layoutReadOnly ? this.editorArticleLayout(content.body, media) : [];
      const ownerID = targetOwner;
      const ownerChoices = context.owner_choices || [];
      const ownerIndex = Math.max(0, ownerChoices.findIndex(item => item.owner_id === ownerID));
      this.setData({ context, presentation: layoutReadOnly ? 'article' : presentation, postText: postText(blocks), videoLayout: parsedDocument.video_layout === 'douyin' ? 'douyin' : 'channels', shareCopy: String(parsedDocument.share_copy || ''), momentsCopy: String(parsedDocument.moments_copy || ''), media, documentCandidates, title: content ? content.title : '', tagsText: content && content.tags ? content.tags.join(' ') : '', galleryTags: content && content.tags || [], pinned: !!(content && content.pinned), owner_id: ownerID, ownerDisplayName: ownerChoices[ownerIndex] && ownerChoices[ownerIndex].display_name || '', ownerIndex, rights: content ? content.rights : 'own', source_note: content ? content.source_note || '' : '', source_url: content ? content.source_url || '' : '', cover_media_id: content && content.cover ? content.cover.media_id : '', revision: content ? content.revision : 0, version: content ? content.version : 0, status: content ? content.status : 'draft', body_format: bodyFormat, legacyReadOnly, legacyBody: legacyReadOnly ? content.body || '' : '', legacyMedia: legacyReadOnly ? loadedMedia.filter(asset => legacyIDs.has(asset.media_id)) : [], layoutReadOnly, layoutBody: layoutReadOnly ? content.body : '', layoutMediaIDs: layoutReadOnly ? (content.media || []).map(asset => asset.media_id) : [], layoutBlocks, documentReadOnly, documentAsset, serverReadOnly: !!(content && content.read_only), blocks, ...blockViews(blocks, media), loading: false, aiInlineConflict: false });
      if (manual) this.setData({ source_url: manual.source_url || '', rights: '', notice: '已保留原文链接，可补充正文或素材' });
      this.applyPendingPrefill();
      this.updateVideoCoverPath();
      this._savedSignature = content ? this.draftSignature() : '';
      this.performCreateAction();
      if (!waitsForPreviews && previews.size) {
        if (presentation === 'gallery') void this.hydrateGalleryThumbnails(epoch, assets, previews);
        else void this.hydratePrivatePaths(epoch, assets, previews);
      }
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ authorization: null, authorizationMessage: error.message || '暂时无法确认内容访问权限。', error: error.message || '编辑器加载失败', denied: true, loginRequired: error.statusCode === 401, loading: false }); }
  },
  editorWindow() { return wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync ? wx.getSystemInfoSync() : { windowWidth: 375, windowHeight: 667 }; },
  editorWidth() { return Math.max(1, Number(this.editorWindow().windowWidth || 375) - 64); },
  editorArticleLayout(body, media, prefix = 'contentedit-layout') {
    const window = this.editorWindow();
    return renderArticleDocument(body, media, Math.max(1, Number(window.windowWidth || 375) - 64), prefix, window.windowHeight);
  },
  onResize() {
    if (this.data.layoutReadOnly && this.data.layoutBody) this.setData({ layoutBlocks: this.editorArticleLayout(this.data.layoutBody, this.data.media) });
    if (this.data.preview && this.data.presentationView) {
      this.rebuildPreviewPresentation(presentationSourceMedia(this.data.presentationView), this.data.presentationView.galleryIndex);
    }
  },
  performCreateAction() {
    if (!this._loaded || !this.data.context || !this.data.context.enabled || this.data.context.can_manage === false) return;
    const action = this._pendingCreateAction;
    this._pendingCreateAction = '';
    if (!action || this.data.id || this._createToken !== String(wx.getStorageSync('token') || '')) return;
    if (['gallery', 'video', 'article'].includes(action)) this.setData({ presentation: action, postText: postText(this.data.blocks) });
    if (!this._manualImportID && (action === 'media' || action === 'gallery')) this.chooseMedia();
    if (action === 'document') this.chooseDocument();
  },
  toggleSettings() { this.setData({ settingsExpanded: !this.data.settingsExpanded }); },
  toggleMedia() { this.setData({ mediaExpanded: !this.data.mediaExpanded }); },
  selectPresentation(event) {
    if (this.data.galleryUploadSlots.length) { wx.showToast({ title: '请先重试或移除未完成的图片', icon: 'none' }); return; }
    if (this.data.busy || this.data.layoutReadOnly || this.data.legacyReadOnly || this.data.documentReadOnly) return;
    const presentation = String(event.currentTarget.dataset.presentation || 'article');
    if (!['article', 'gallery', 'video'].includes(presentation) || presentation === this.data.presentation) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks || [];
    if (presentation !== 'article' && hasStructuredBlocks(blocks)) { wx.showToast({ title: '已有文章排版，请保持文章模式', icon: 'none' }); return; }
    if (presentation === 'gallery' && mediaBlocks(blocks, 'video').length) { wx.showToast({ title: '已有视频，请先移除再切换图集', icon: 'none' }); return; }
    if (presentation === 'video' && (mediaBlocks(blocks, 'image').length || mediaBlocks(blocks, 'video').length > 1)) { wx.showToast({ title: '视频笔记仅保留一个主视频', icon: 'none' }); return; }
    const next = presentation === 'article' ? blocks : socialBlocks(blocks);
    this.setData({ presentation, blocks: next, ...blockViews(next, this.data.media), postText: postText(next), preview: null, notice: '已切换排版，请保存后预览' });
    this.resetVideoCoverFrames();
    if (presentation === 'video') void this.loadVideoCoverCandidates(!this.data.id && !this.data.cover_media_id);
  },
  editPostText(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation({ preserveGenerated: true })) return;
    const text = String(event.detail.value || '');
    const previous = this.data.blocks;
    const media = previous.filter(block => block.kind === 'image' || block.kind === 'video');
    const blocks = text.trim() ? media.concat(textBlock(text)) : media;
    const next = blocks.length ? blocks : [textBlock('')];
    const mediaMoved = media.some((block, index) => block !== previous[index]);
    // Ordinary social-note typing does not change the media cards or their indices.
    const views = mediaMoved || this.data.presentation === 'article' ? blockViews(next, this.data.media) : {};
    this.setData({ postText: text, blocks: next, ...views, preview: null, notice: '有未保存修改' });
  },
  onEditorKeyboardHeight(event) {
    const value = Number(event.detail && event.detail.height);
    const height = Number.isFinite(value) ? Math.max(0, value) : 0;
    if (height !== this.data.keyboardHeight) this.setData({ keyboardHeight: height });
  },
  selectBlock(event) { this.setData({ activeBlockIndex: Number(event.currentTarget.dataset.index) }); },
  openGalleryImage(event) {
    if (this._galleryLongPressed) { this._galleryLongPressed = false; return; }
    if (this.data.preview || this.data.presentation !== 'gallery') return;
    const dataset = event.currentTarget.dataset;
    const mediaID = String(dataset.mediaId || '');
    const index = Number(dataset.index);
    const images = this.data.imageBlocks;
    // 同一素材可能被正文引用多次（A/B/A），缩略图透传的位置优先于按素材反查。
    const selected = Number.isInteger(index) && images[index] && images[index].media_id === mediaID ? index : images.findIndex(block => block.media_id === mediaID);
    if (selected < 0) return;
    return this.openGalleryPreview(images.map(block => ({ mediaID: block.media_id, path: block.asset?.local_path || '' })), selected);
  },
  galleryPreviewSlots(images) {
    return images.map((image, key) => {
      const path = String(image && image.path || '');
      return { key, mediaID: String(image && image.mediaID || ''), path, status: path ? 'ready' : 'idle' };
    });
  },
  openGalleryPreview(images, index) {
    const token = this._token;
    if (this.data.busy || this.data.denied || this.data.loginRequired || this.data.context?.can_manage === false
      || !this.sameSaveAccount(token) || this.data.galleryImagePreview) return false;
    const slots = this.galleryPreviewSlots(images);
    if (!slots.length || !Number.isInteger(index) || index < 0 || index >= slots.length) return false;
    this._galleryImageSession = { token, epoch: this._epoch, id: this.data.id, owner: this.data.owner_id, preview: this.data.preview, pending: 0 };
    this.setData({ galleryImagePreview: { index, images: slots }, keyboardHeight: 0 });
    return this.loadGalleryPreviewImage(index);
  },
  galleryImagePreviewCurrent(session) {
    return this._galleryImageSession === session && this.current(session.epoch) && this.sameSaveAccount(session.token)
      && session.id === this.data.id && session.owner === this.data.owner_id && session.preview === this.data.preview
      && !this.data.denied && !this.data.loginRequired && this.data.context?.can_manage !== false && !!this.data.galleryImagePreview;
  },
  onGalleryPreviewChange(event) {
    const preview = this.data.galleryImagePreview;
    const index = event.detail.current;
    if (!preview || !preview.images[index] || preview.index === index) return;
    this.setData({ galleryImagePreview: { ...preview, index } });
    if (preview.images[index].status === 'idle') return this.loadGalleryPreviewImage(index);
  },
  updateGalleryPreviewImage(index, path, status) {
    const preview = this.data.galleryImagePreview;
    const images = preview.images.slice();
    images[index] = { ...images[index], path, status, recovered: status === 'ready' };
    this.setData({ galleryImagePreview: { ...preview, images } });
  },
  async loadGalleryPreviewImage(index) {
    const session = this._galleryImageSession;
    const photo = this.data.galleryImagePreview?.images[index];
    if (!session || !photo || photo.status !== 'idle' || session.pending >= 2
      || !this.galleryImagePreviewCurrent(session)) return;
    session.pending++;
    this.updateGalleryPreviewImage(index, '', 'loading');
    try {
      const path = await api.downloadWorkbenchMedia(photo.mediaID);
      if (!this.galleryImagePreviewCurrent(session)) return;
      this.updateGalleryPreviewImage(index, path, path ? 'ready' : 'error');
      // 页内预览打开的全屏不直接改写编辑素材表；恢复交给 restoreInlineGallery。
      if (path && !session.preview) {
        const media = this.data.media.map(asset => asset.media_id === photo.mediaID
          ? { ...asset, local_path: path, preview_error: '' } : asset);
        this.setData({ media, ...blockViews(this.data.blocks, media) });
      }
    } catch (error) {
      if (this.galleryImagePreviewCurrent(session)) {
        if ([401, 403].includes(Number(error?.statusCode))) {
          this.closeGalleryImagePreview(false);
          this.handleAuthorizationFailure(error);
          wx.showToast({ title: error.message || '图片不可访问', icon: 'none' });
        } else {
          this.updateGalleryPreviewImage(index, '', 'error');
        }
      }
    } finally {
      session.pending--;
      if (this.galleryImagePreviewCurrent(session)) {
        // Fast swipes can fill the download slots. Resume the visible slide first.
        const preview = this.data.galleryImagePreview;
        if (preview.images[preview.index].status === 'idle') void this.loadGalleryPreviewImage(preview.index);
      }
    }
  },
  galleryPreviewImageError(event) {
    const session = this._galleryImageSession;
    const { index, path } = event.currentTarget.dataset;
    const photo = this.data.galleryImagePreview?.images[index];
    if (!session || !photo || !path || path !== photo.path || !this.galleryImagePreviewCurrent(session)) return;
    this.updateGalleryPreviewImage(index, '', 'error');
    const media = this.data.media.map(asset => asset.media_id === photo.mediaID && asset.local_path === path
      ? { ...asset, local_path: '' } : asset);
    this.setData({ media, ...blockViews(this.data.blocks, media) });
  },
  retryGalleryPreviewImage() {
    const preview = this.data.galleryImagePreview;
    if (preview?.images[preview.index].status !== 'error') return;
    this.updateGalleryPreviewImage(preview.index, '', 'idle');
    return this.loadGalleryPreviewImage(preview.index);
  },
  closeGalleryImagePreview(restoreInline = true) {
    const session = this._galleryImageSession;
    const preview = this.data.galleryImagePreview;
    const restore = restoreInline && session?.preview && this.galleryImagePreviewCurrent(session);
    this._galleryImageSession = null;
    if (!preview || this._unloaded) return;
    this.setData({ galleryImagePreview: null });
    if (restore) this.restoreInlineGallery(preview);
  },
  restoreInlineGallery(preview) {
    const recovered = new Map(preview.images.filter(image => image.recovered).map(image => [image.mediaID, image.path]));
    if (!recovered.size) return this.onContentGalleryChange({ detail: { current: preview.index } });

    const withRecoveredPath = asset => {
      const path = recovered.get(asset.media_id);
      return path ? { ...asset, local_path: path, url: path, preview_error: '' } : asset;
    };
    const previewBlocks = this.data.previewBlocks.map(block => recovered.has(block.media_id)
      ? { ...block, asset: withRecoveredPath(block.asset || { media_id: block.media_id, kind: block.kind }) } : block);
    const previewCover = this.data.previewCover && withRecoveredPath(this.data.previewCover);
    const view = this.data.presentationView;
    const presentationMediaErrors = { ...this.data.presentationMediaErrors };
    for (const image of view.media) {
      if (recovered.has(image.media_id)) delete presentationMediaErrors[image.errorKey];
    }
    this.rebuildPreviewPresentation(presentationSourceMedia(view).map(withRecoveredPath), preview.index, { previewBlocks, previewCover, presentationMediaErrors });
  },
  // 图片条拖动排序的通用部分在 utils/gallery-strip.js，这里只接上本页的数据和校验。
  galleryStripItems() { return this.data.imageBlocks; },
  galleryStripCanDrag() {
    return this.data.presentation === 'gallery' && !(this.data.busy || this.data.aiInlineStreaming || this.data.aiInlineConflict || this.data.serverReadOnly
      || this.data.authorizationLoading || !this.data.authorization?.allowed || this.data.galleryUploadSlots.length);
  },
  galleryStripDropAllowed() { return !this.data.busy && !this.data.aiInlineStreaming; },
  galleryStripSignature() { return this.draftSignature(); },
  galleryStripAccountCurrent(token) { return this.sameSaveAccount(token); },
  galleryStripReorder(from, to) {
    const index = this.data.imageBlocks[from].blockIndex;
    this.moveBlock({ currentTarget: { dataset: { index, step: to - from } } });
    this.setData({ notice: '有未保存修改' });
  },
  openGalleryImageActions(event) {
    const token = this._token;
    const mediaID = String(event.currentTarget.dataset.mediaId || '');
    const images = this.data.imageBlocks;
    const index = images.findIndex(image => image.media_id === mediaID);
    const editable = () => this.sameSaveAccount(token) && this.data.presentation === 'gallery'
      && !this.data.busy && !this.data.aiInlineStreaming && !this.data.aiInlineConflict && !this.data.serverReadOnly && !this.data.preview;
    if (index < 0 || !editable()) return;
    const signature = this.draftSignature();
    const current = () => editable() && signature === this.draftSignature();
    const blockIndex = images[index].blockIndex;
    const blockEvent = step => ({ currentTarget: { dataset: { index: blockIndex, step } } });
    const actions = [];
    if (this.data.cover_media_id !== mediaID) actions.push({
      label: '设为封面',
      run: () => {
        if (!this.prepareInlineEditorMutation()) return;
        this.setData({ cover_media_id: mediaID, preview: null, notice: '有未保存修改' });
        wx.showToast({ title: '已设为封面', icon: 'none' });
      },
    });
    actions.push({ label: '编辑图片说明', run: () => this.setData({ galleryCaptionID: mediaID }) });
    const move = step => {
      this.moveBlock(blockEvent(step));
      this.setData({ notice: '有未保存修改' });
    };
    if (index > 0) actions.push({ label: '向前移一张', run: () => move(-1) });
    if (index < images.length - 1) actions.push({ label: '向后移一张', run: () => move(1) });
    actions.push({
      label: '移除图片',
      run: () => wx.showModal({
        title: '移除这张图片？', content: '图片将从这篇笔记中移除，原素材仍可使用。', confirmText: '移除',
        success: result => {
          if (!result.confirm || !current()) return;
          this.removeBlock(blockEvent());
          if (!this.data.imageBlocks.some(image => image.media_id === mediaID)) {
            if (this.data.galleryCaptionID === mediaID) this.closeGalleryCaption();
            this.setData({ notice: '有未保存修改' });
          }
        },
      }),
    });
    wx.showActionSheet({
      itemList: actions.map(action => action.label),
      success: result => { if (current()) actions[result.tapIndex]?.run(); },
    });
  },
  closeGalleryCaption() { this.setData({ galleryCaptionID: '' }); },
  videoCoverSourceID() {
    return this.data.presentation === 'video' ? mediaBlocks(this.data.blocks, 'video')[0]?.media_id || '' : '';
  },
  currentVideoCoverSource(source) {
    return !!source && this._videoCoverSource === source && this.sameSaveAccount(source.token)
      && source.owner === this.data.owner_id && source.id === this.videoCoverSourceID();
  },
  updateVideoCoverPath() {
    const id = this.videoCoverSourceID();
    const cover = this.data.media.find(item => item.kind === 'image' && item.media_id === this.data.cover_media_id);
    const video = this.data.media.find(item => item.media_id === id);
    const pending = this.data.pendingVideoCover;
    const path = id && (pending?.video === id ? pending.path : cover?.local_path || video?.poster_path || '') || '';
    if (this.data.videoCoverPath !== path) {
      const picker = this.data.videoCoverPicker;
      this.setData({ videoCoverPath: path, ...(picker && !picker.selected && !picker.seeking
        ? { videoCoverPicker: { ...picker, preview: path } } : {}) });
    }
  },
  pruneVideoCoverFiles(releaseAll = false) {
    const files = this._videoCoverFiles;
    if (!files?.size) return;
    const savedCover = this.data.media.find(item => item.media_id === this.data.cover_media_id);
    const keep = releaseAll ? [] : [
      ...(this._videoCoverSource?.frames || []).map(frame => frame.path),
      this.data.videoCoverPicker?.preview, this.data.pendingVideoCover?.path, savedCover?.local_path,
    ];
    const fs = wx.getFileSystemManager();
    for (const path of files) {
      if (keep.includes(path)) continue;
      files.delete(path);
      fs.unlink({ filePath: path, fail() {} });
    }
  },
  resetVideoCoverFrames(releaseAll = false) {
    this._videoCoverSource = null;
    this._manualCoverRequest = null;
    this._videoCoverAlbumRequest = null;
    this._uploadedVideoCover = null;
    if (!this._unloaded) {
      this.setData({ pendingVideoCover: null, videoCoverPicker: null, videoCoverCandidates: null, videoCoverAutoLoading: false,
        ...(releaseAll ? { videoCoverPath: '' } : {}) });
      if (!releaseAll) this.updateVideoCoverPath();
    }
    this.pruneVideoCoverFiles(releaseAll);
  },
  async readVideoCoverFrames(source, time, current) {
    const result = await api.videoCoverFrames(source.id, source.owner, time);
    if (!current()) return null;
    const duration = Number(result.duration_ms);
    const frames = result.frames;
    if (!Number.isSafeInteger(duration) || duration < 1 || !Array.isArray(frames)
      || (time === undefined ? frames.length !== 0 && (frames.length < 3 || frames.length > 5) : frames.length !== 1)
      || frames.some(frame => !Number.isSafeInteger(frame.time_ms) || frame.time_ms < 0 || frame.time_ms >= duration
        || typeof frame.jpeg_base64 !== 'string' || !frame.jpeg_base64 || frame.jpeg_base64.length > 2 * 1024 * 1024)) {
      throw new Error('封面画面暂不可用，请重试');
    }
    const fs = wx.getFileSystemManager();
    const files = this._videoCoverFiles || (this._videoCoverFiles = new Set());
    const output = [];
    try {
      for (const frame of frames) {
        if (!current()) return null;
        const path = wx.env.USER_DATA_PATH + '/jdlg-video-cover-' + Date.now() + '-' + (++videoCoverFileSequence) + '.jpg';
        await new Promise((resolve, reject) => fs.writeFile({ filePath: path, data: frame.jpeg_base64, encoding: 'base64', success: resolve, fail: reject }));
        files.add(path);
        output.push({ path, time: frame.time_ms, label: videoCoverTimeLabel(frame.time_ms), recommended: frame.recommended === true });
      }
      if (current()) return { duration, frames: output };
      return null;
    } finally {
      if (!current() || output.length !== frames.length) {
        for (const frame of output) {
          files.delete(frame.path);
          fs.unlink({ filePath: frame.path, fail() {} });
        }
      }
    }
  },
  async loadVideoCoverCandidates(preselect = false, reload = false) {
    const id = this.videoCoverSourceID();
    if (!id || !this.data.owner_id || !this.data.context?.video_cover_frames || !this.sameSaveAccount(this._token)) return;
    let source = this._videoCoverSource;
    if (this.currentVideoCoverSource(source) && (source.state === 'loading' || source.state === 'ready' && !reload)) {
      if (this.data.videoCoverPicker && source.duration) this.showVideoCoverSamples(source);
      return source.promise;
    }
    source = { id, owner: this.data.owner_id, token: this._token, originalCover: this.data.cover_media_id, state: 'loading', frames: [] };
    this._videoCoverSource = source;
    const current = () => this.currentVideoCoverSource(source);
    const picker = this.data.videoCoverPicker;
    this.setData({ videoCoverCandidates: { loading: true, frames: [], error: '' },
      ...(preselect && !this.data.id ? { videoCoverAutoLoading: true } : {}),
      ...(picker ? { videoCoverPicker: { ...picker, loading: true, error: '' } } : {}) });
    this.pruneVideoCoverFiles();
    source.promise = (async () => {
      try {
        const result = await this.readVideoCoverFrames(source, undefined, current);
        if (!result || !current()) return;
        const { duration, frames } = result;
        source.duration = duration;
        source.frames = frames;
        this.setData({ videoCoverCandidates: {
          loading: false, frames,
          error: !frames.length ? '暂时没有可用画面' : frames.length < Math.min(5, duration) ? '部分画面暂不可用' : '',
        } });
        if (this.data.videoCoverPicker) this.showVideoCoverSamples(source);
        const canSetDefault = () => current() && preselect && !this.data.id && !this.data.pendingVideoCover
          && !this.data.videoCoverPicker && this.data.cover_media_id === source.originalCover;
        if (canSetDefault()) {
          let first = frames.find(frame => frame.time === 0);
          if (!first) {
            try { first = (await this.readVideoCoverFrames(source, 0, canSetDefault))?.frames[0]; }
            catch (error) {
              if (!current() || this.handleAuthorizationFailure(error)) return;
              // The five candidates remain usable if the extra opening frame is unavailable.
              first = frames.find(frame => frame.recommended) || frames[0];
            }
          }
          if (first && canSetDefault()) {
            this.setData({ pendingVideoCover: { ...first, video: id }, preview: null });
            this.updateVideoCoverPath();
          }
        }
        source.state = frames.length ? 'ready' : 'failed';
        if (this.data.videoCoverPicker?.loading) this.showVideoCoverSamples(source);
      } catch (error) {
        // 授权或登录被拒：交回门控，不再当成「候选封面生成失败」。
        if (!current() || this.handleAuthorizationFailure(error)) return;
        source.state = 'failed';
        const message = error.message || '候选封面生成失败，请重试';
        const currentPicker = this.data.videoCoverPicker;
        this.setData({ videoCoverCandidates: { loading: false, frames: [], error: message },
          ...(currentPicker ? { videoCoverPicker: { ...currentPicker, loading: false, error: message } } : {}) });
      } finally {
        if (current() && this.data.videoCoverAutoLoading) this.setData({ videoCoverAutoLoading: false });
      }
    })();
    return source.promise;
  },
  showVideoCoverSamples(source) {
    const picker = this.data.videoCoverPicker;
    const pending = this.data.pendingVideoCover;
    const selected = pending?.time === undefined ? null : pending;
    const position = selected?.time ?? source.frames.find(frame => frame.recommended)?.time ?? Math.floor(source.duration / 2);
    this.setData({ videoCoverPicker: { ...picker, frames: source.frames, duration: source.duration, position,
      positionLabel: videoCoverTimeLabel(position), preview: pending?.path || this.data.videoCoverPath,
      selected, canConfirm: !!selected, loading: false, error: '' } });
  },
  openVideoCoverPicker() {
    if (this.data.busy || this.data.serverReadOnly || this.data.documentReadOnly || this.data.legacyReadOnly
      || !this.videoCoverSourceID() || !this.prepareInlineEditorMutation()) return;
    const canExtractFrames = !!this.data.context?.video_cover_frames;
    this.updateVideoCoverPath();
    this.setData({ videoCoverPicker: { mode: 'candidates', preview: this.data.videoCoverPath, frames: [], loading: canExtractFrames,
      seeking: false, error: '', canConfirm: false, position: 0, duration: 0, positionLabel: videoCoverTimeLabel(0) } });
    if (canExtractFrames) return this.loadVideoCoverCandidates();
  },
  closeVideoCoverPicker() {
    this._manualCoverRequest = null;
    this._videoCoverAlbumRequest = null;
    if (!this.data.videoCoverPicker) return;
    this.setData({ videoCoverPicker: null });
    this.pruneVideoCoverFiles();
  },
  chooseVideoCoverImage() { this.closeVideoCoverPicker(); this.openCoverPicker(); },
  chooseVideoCoverFromAlbum() {
    const video = this.videoCoverSourceID(), token = this._token;
    if (!video || !this.sameSaveAccount(token) || this._videoCoverAlbumRequest || this.data.busy
      || this.data.serverReadOnly || this.data.documentReadOnly || this.data.legacyReadOnly) return;
    if (!this.data.context?.media_upload_configured) { wx.showToast({ title: '媒体上传尚未配置', icon: 'none' }); return; }
    if (!this.data.owner_id || !this.data.rights) { wx.showToast({ title: '请先确认内容归属和素材来源', icon: 'none' }); return; }
    if (!this.prepareInlineEditorMutation()) return;

    // 系统相册会触发 onShow，校验草稿身份而不是页面读取代次。
    const request = { id: this.data.id, owner: this.data.owner_id, rights: this.data.rights };
    this._videoCoverAlbumRequest = request;
    const finish = () => {
      if (this._videoCoverAlbumRequest !== request) return false;
      this._videoCoverAlbumRequest = null;
      return this.sameSaveAccount(token) && !this.data.busy && !this.data.serverReadOnly
        && request.id === this.data.id && request.owner === this.data.owner_id && request.rights === this.data.rights
        && video === this.videoCoverSourceID();
    };
    wx.chooseMedia({
      count: 1, mediaType: ['image'], sourceType: ['album'], sizeType: ['compressed'],
      success: result => {
        if (!finish()) return;
        const path = result.tempFiles?.[0]?.tempFilePath;
        if (!path) { wx.showToast({ title: '未能读取图片，请重新选择', icon: 'none' }); return; }
        this.stageVideoCover(video, { path });
        this.closeVideoCoverPicker();
      },
      fail: error => {
        if (finish() && !String(error?.errMsg || '').toLowerCase().includes('cancel')) {
          wx.showToast({ title: '无法读取相册，请检查权限后重试', icon: 'none' });
        }
      },
    });
  },
  reloadVideoCoverCandidates() {
    if (this.data.busy || this.data.serverReadOnly) return;
    return this.loadVideoCoverCandidates(!this.data.id && !this.data.cover_media_id, true);
  },
  reportVideoCoverImageError(event) {
    const { path } = event.currentTarget.dataset;
    const source = this._videoCoverSource;
    const frame = source?.frames.find(item => item.path === path);
    if (!this.currentVideoCoverSource(source) || !frame || frame.loadFailed) return;
    const frames = source.frames.map(item => item === frame ? { ...item, loadFailed: true } : item);
    const picker = this.data.videoCoverPicker;
    const selectionFailed = picker?.selected?.path === path;
    const pendingFailed = this.data.pendingVideoCover?.path === path;
    source.frames = frames;
    this.setData({
      videoCoverCandidates: { loading: false, frames, error: '部分画面加载失败' },
      ...(pendingFailed ? { pendingVideoCover: null } : {}),
      ...(picker ? { videoCoverPicker: { ...picker, frames,
        ...(selectionFailed ? { selected: null, canConfirm: false, preview: pendingFailed ? '' : this.data.videoCoverPath } : {}) } } : {}),
    });
    if (pendingFailed) this.updateVideoCoverPath();
  },
  showManualVideoCover() {
    const picker = this.data.videoCoverPicker;
    if (!picker?.duration) return;
    this.setData({ videoCoverPicker: { ...picker, mode: 'manual', error: '' } });
    if (!picker.selected) return this.seekVideoCoverFrame({ detail: { value: picker.position } });
  },
  showVideoCoverCandidates() {
    const picker = this.data.videoCoverPicker;
    if (!picker) return;
    this._manualCoverRequest = null;
    this.setData({ videoCoverPicker: { ...picker, mode: 'candidates', seeking: false, error: '' } });
  },
  selectVideoCoverFrame(event) {
    const source = this._videoCoverSource;
    const { time, path, inline } = event.currentTarget.dataset;
    if (!this.currentVideoCoverSource(source) || this.data.busy || this.data.serverReadOnly) return;
    const frame = source.frames.find(item => item.time === Number(time) && (!path || item.path === path));
    if (!frame) return;
    if (frame.loadFailed) return this.reloadVideoCoverCandidates();
    if (inline === true || inline === 'true') {
      if (this.prepareInlineEditorMutation()) this.stageVideoCover(source.id, frame);
    } else if (this.data.videoCoverPicker) {
      this.useVideoCoverPreview(this.data.videoCoverPicker, frame);
    }
  },
  useVideoCoverPreview(picker, frame) {
    this.setData({ videoCoverPicker: { ...picker, position: frame.time, positionLabel: frame.label, preview: frame.path,
      selected: frame, seeking: false, error: '', canConfirm: true } });
    this.pruneVideoCoverFiles();
  },
  async seekVideoCoverFrame(event) {
    const picker = this.data.videoCoverPicker;
    const source = this._videoCoverSource;
    const value = Number(event.detail.value);
    if (!picker?.duration || picker.mode !== 'manual' || picker.seeking || !Number.isFinite(value) || !this.currentVideoCoverSource(source)) return;
    const time = Math.min(picker.duration - 1, Math.max(0, Math.round(value)));
    const cached = picker.frames.find(frame => frame.time === time && !frame.loadFailed);
    if (cached) { this.useVideoCoverPreview(picker, cached); return; }
    const request = { time };
    this._manualCoverRequest = request;
    const current = () => this._manualCoverRequest === request && this.currentVideoCoverSource(source);
    this.setData({ videoCoverPicker: { ...picker, position: time, positionLabel: videoCoverTimeLabel(time), seeking: true, canConfirm: false, error: '' } });
    try {
      const result = await this.readVideoCoverFrames(source, time, current);
      if (result && current()) this.useVideoCoverPreview(this.data.videoCoverPicker, result.frames[0]);
    } catch (error) {
      // 授权或登录被拒：交回门控；其余失败在选帧面板里提示。
      if (!current() || this.handleAuthorizationFailure(error)) return;
      this.setData({ videoCoverPicker: { ...this.data.videoCoverPicker, seeking: false, error: error.message || '画面加载失败，请重试' } });
    }
  },
  retryVideoCoverFrames() {
    const picker = this.data.videoCoverPicker;
    if (picker?.mode === 'manual') return this.seekVideoCoverFrame({ detail: { value: picker.position } });
    if (picker) return this.reloadVideoCoverCandidates();
  },
  confirmVideoCoverFrame() {
    const picker = this.data.videoCoverPicker;
    const source = this._videoCoverSource;
    if (!picker?.canConfirm || picker.seeking || !picker.selected || !this.currentVideoCoverSource(source)) return;
    this.stageVideoCover(source.id, picker.selected);
    this.closeVideoCoverPicker();
  },
  stageVideoCover(video, selection) {
    const previous = this.data.pendingVideoCover;
    const pending = previous?.path === selection.path ? previous : { ...selection, video };
    this.setData({ pendingVideoCover: pending, videoCoverAutoLoading: false, preview: null, notice: '封面已选择，请保存' });
    this.updateVideoCoverPath();
    this.pruneVideoCoverFiles();
  },
  applyImageCover(media, id) {
    this.setData({ media, cover_media_id: id, pendingVideoCover: null, preview: null, notice: '封面已选择，请保存' });
    this._uploadedVideoCover = null;
    this.updateVideoCoverPath();
    this.pruneVideoCoverFiles();
  },
  openCoverPicker() {
    if (this.data.busy || this.data.documentReadOnly || this.data.legacyReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const launch = { token: this._token, id: this.data.id, signature: this.draftSignature(false), handled: false, cover: true };
    wx.navigateTo({
      url: '/pages/nativereferences/nativereferences?picker=media&kind=image' + (this.data.owner_id ? '&owner=' + encodeURIComponent(this.data.owner_id) : ''),
      events: { selectMaterial: payload => this.receivePickedMedia(payload, launch) },
      fail: () => this.setData({ error: '素材选择页暂时无法打开，请重试' }),
    });
  },
  openMediaPicker() {
    if (this.data.busy) return;
    if (!this.prepareInlineEditorMutation()) return;
    const launch = { token: this._token, id: this.data.id, signature: this.draftSignature(false), handled: false, replaceVideo: this.data.presentation === 'video' && mediaBlocks(this.data.blocks, 'video').length > 0 };
    const kinds = this.data.presentation === 'gallery' ? 'image' : this.data.presentation === 'video' ? 'video' : 'image%2Cvideo';
    wx.navigateTo({
      url: '/pages/nativereferences/nativereferences?picker=media&kind=' + kinds + (this.data.owner_id ? '&owner=' + encodeURIComponent(this.data.owner_id) : ''),
      events: { selectMaterial: payload => this.receivePickedMedia(payload, launch) },
    });
  },
  chooseVideoSource() {
    if (this.data.busy || this.data.presentation !== 'video') return;
    if (this.data.rights === '') { this.confirmManualImportRights(); return; }
    if (!this.prepareInlineEditorMutation()) return;
    const launch = { token: this._token, id: this.data.id, signature: this.draftSignature(false) };
    wx.showActionSheet({
      itemList: ['从手机选择', '从素材库选择'],
      success: result => {
        if (!this.sameSaveAccount(launch.token) || launch.id !== this.data.id || launch.signature !== this.draftSignature(false)
          || this.data.busy || this.data.presentation !== 'video') return;
        if (result.tapIndex === 0) this.chooseMedia();
        if (result.tapIndex === 1) this.openMediaPicker();
      },
    });
  },
  async receivePickedMedia(payload, launch) {
    const asset = payload && payload.kind === 'media' ? payload.asset : null;
    if (!asset || !asset.media_id || (asset.kind !== 'image' && asset.kind !== 'video') || launch.cover && asset.kind !== 'image') return;
    // 选择页返回会触发 onShow，改变请求 epoch；用原草稿身份保护跨页素材回填。
    const current = () => !this._unloaded && launch.token === this._token && launch.token === String(wx.getStorageSync('token') || '') && launch.id === this.data.id && launch.signature === this.draftSignature(false) && !this.data.busy && (!this.data.layoutReadOnly || launch.cover);
    if (launch.handled || !current()) return;
    launch.handled = true;
    const selected = { ...asset };
    if (asset.kind === 'image') {
      try { selected.local_path = await api.downloadWorkbenchMedia(asset.media_id); }
      catch (error) { if (current() && this.handleAuthorizationFailure(error)) return; selected.preview_error = '私有媒体预览加载失败'; }
    }
    if (!current()) return;
    const media = mergeAssets(this.data.media, [selected]);
    if (launch.cover) { this.applyImageCover(media, asset.media_id); return; }
    if (this.data.presentation === 'gallery' && asset.kind !== 'image') { this.setData({ media, error: '图集仅支持加入图片' }); return; }
    if (this.data.presentation === 'video' && asset.kind !== 'video') { this.setData({ media, error: '视频笔记请选择视频' }); return; }
    const baseBlocks = launch.replaceVideo ? this.data.blocks.filter(block => block.kind !== 'video') : this.data.blocks;
    const appended = baseBlocks.concat({ kind: asset.kind, media_id: asset.media_id, caption: '' });
    const blocks = this.data.presentation === 'article' ? appended : socialBlocks(appended);
    const changedVideo = this.data.presentation === 'video' && asset.media_id !== this.videoCoverSourceID();
    this.setData({ media, blocks, cover_media_id: this.data.cover_media_id || (asset.kind === 'image' ? asset.media_id : ''), ...blockViews(blocks, media), preview: null, notice: '已加入正文' });
    if (changedVideo) {
      this.resetVideoCoverFrames();
      void this.loadVideoCoverCandidates(!this.data.id && !this.data.cover_media_id);
    }
  },
  toggleMore() { if (!this.data.aiInlineStreaming && !this.blockInlineAIConflict()) this.setData({ moreExpanded: !this.data.moreExpanded }); },
  returnToEdit() {
    if (this.data.busy) return;
    this.pauseLayoutVideos();
    this.setData({ preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, notice: '' });
  },
  toggleContentDescription() {
    if (!this.data.presentationView) return;
    this.setData({ presentationView: { ...this.data.presentationView, descriptionExpanded: !this.data.presentationView.descriptionExpanded } });
  },
  handleBack() {
    if (this.data.videoCoverPicker) { this.closeVideoCoverPicker(); return; }
    if (this.data.galleryImagePreview) { this.closeGalleryImagePreview(); return; }
    if (this.data.editorVideoPreview) { this.closeEditorVideo(); return; }
    if (this.data.videoOptionsPanel) { this.backFromVideoOptions(); return; }
    if (this.data.busy) { wx.showToast({ title: '正在处理，请稍候', icon: 'none' }); return; }
    if (this.data.preview) { this.returnToEdit(); return; }
    const leave = () => wx.navigateBack({ fail: () => this.backToWorkbench() });
    const edited = this._savedSignature ? this._savedSignature !== this.draftSignature() : !this.data.id && (String(this.data.title || '').trim() || this.validBlocks().length);
    if ((!edited && !this.data.galleryUploadSlots.length) || this.data.deleted || this.data.documentReadOnly || this.data.legacyReadOnly) { leave(); return; }
    const epoch = this._epoch;
    wx.showModal({ title: '离开编辑？', content: '还有未保存的修改', confirmText: '离开', cancelText: '继续编辑', success: result => { if (result.confirm && this.current(epoch)) leave(); } });
  },
  pauseLayoutVideos() {
    const view = this.data.presentationView;
    const presentationVideos = view ? (view.media || []).concat(view.blocks || []).filter(block => block.kind === 'video') : [];
    const videos = [...(this.data.layoutBlocks || []), ...(this.data.previewLayoutBlocks || []), ...presentationVideos];
    const players = new Map(videos.filter(block => block.kind === 'video' && block.domId).map(block => [block.domId, block]));
    players.forEach((block, domId) => {
      if (block.inlineArticle || (view?.kind === 'video' && view.media?.[0]?.domId === domId)) this.selectComponent?.('#' + domId)?.pause();
      else wx.createVideoContext(domId, this).pause();
    });
  },
  draftSignature(includePendingCover = true) {
    const pending = includePendingCover ? this.data.pendingVideoCover : null;
    return JSON.stringify({ id: this.data.id, title: this.data.title, presentation: this.data.presentation, videoLayout: this.data.videoLayout, shareCopy: this.data.shareCopy, momentsCopy: this.data.momentsCopy, owner_id: this.data.owner_id, rights: this.data.rights, source_note: this.data.source_note, source_url: this.data.source_url, cover_media_id: this.data.cover_media_id, pendingVideoCover: pending?.path || null, revision: this.data.revision, blocks: this.data.blocks, tagsText: this.data.tagsText, galleryTags: this.data.galleryTags, pinned: this.data.pinned });
  },
  rejectWritingReturn(message) {
    this.setData({ notice: message });
    // toast 带原因：只写"未采用"用户不知道下一步该做什么。
    wx.showToast({ title: message, icon: 'none' });
    return message;
  },
  // T1.1 双向确认：回填结果分「已应用 / 暂时拒绝 / 目标失效」三类回传 AI 页。
  // 已应用的重复请求只重放成功确认，不重复追加；暂时拒绝可重试；目标失效须重新发起。
  receiveWritingReturn(payload, launch) {
    const ack = this.settleWritingReturn(payload, launch);
    if (launch && launch.channel && typeof launch.channel.emit === 'function') {
      try { launch.channel.emit('writingAck', ack); } catch (_) { /* 通道已关闭时由 AI 页超时兜底，文案留在 AI 页 */ }
    }
    return ack;
  },
  writingAck(state, message, launch, payload, replayed) {
    return { state, message, replayed, request: Number(payload && payload.request) || 0, operation: String(payload && payload.operation || '') };
  },
  writingReturnFingerprint(payload) {
    const video = payload && payload.video_copy;
    return JSON.stringify({
      title: String(payload && payload.title || ''),
      text: String(payload && payload.text || ''),
      video_copy: video && typeof video === 'object' ? video : null,
    });
  },
  // 已应用后的重放只看「目标是否仍是同一个」：正文已被本次采纳改过，不能再拿旧签名比对。
  sameAppliedWritingTarget(launch) {
    return launch.token === String(wx.getStorageSync('token') || '')
      && launch.contentID === String(this.data.id || '')
      && launch.revision === Number(this.data.revision || 0)
      && !this.data.deleted && !this.data.serverReadOnly;
  },
  settleWritingReturn(payload, launch) {
    const fingerprint = this.writingReturnFingerprint(payload);
    if (launch.state === 'applied') {
      // 账号/草稿实例/修订在应用后发生变化时，旧成功不得再重放。
      if (!this.sameAppliedWritingTarget(launch)) {
        launch.state = 'invalid';
        launch.message = '账号或草稿已变化，AI辅助结果未采用；请重新发起';
        return this.writingAck('invalid', this.rejectWritingReturn(launch.message), launch, payload, false);
      }
      if (launch.appliedFingerprint && launch.appliedFingerprint !== fingerprint) {
        launch.state = 'invalid';
        launch.message = '本次AI辅助结果已采用过，修改后的内容未采用；请返回后重新发起';
        return this.writingAck('invalid', this.rejectWritingReturn(launch.message), launch, payload, false);
      }
      this.setData({ notice: 'AI辅助结果已处理，未重复追加' });
      return this.writingAck('applied', 'AI辅助结果已处理，未重复追加', launch, payload, true);
    }
    if (launch.state === 'invalid') return this.writingAck('invalid', launch.message, launch, payload, true);
    const accountChanged = launch.token !== String(wx.getStorageSync('token') || '');
    if (accountChanged || launch.contentID !== String(this.data.id || '') || launch.revision !== Number(this.data.revision || 0)) {
      launch.state = 'invalid';
      launch.message = accountChanged ? '账号已变化，AI辅助结果未采用；原内容保持不变' : '草稿版本已变化，AI辅助结果未采用；请重新发起';
      return this.writingAck('invalid', this.rejectWritingReturn(launch.message), launch, payload, false);
    }
    if (launch.signature !== this.draftSignature()) {
      launch.state = 'invalid';
      launch.message = '编辑内容已发生变化，AI辅助结果未采用；原内容保持不变';
      return this.writingAck('invalid', this.rejectWritingReturn(launch.message), launch, payload, false);
    }
    if (this.data.busy) {
      return this.writingAck('retryable', this.rejectWritingReturn('草稿正在保存或处理，AI辅助结果未采用；原内容保持不变'), launch, payload, false);
    }
    const videoCopy = payload && payload.video_copy;
    if (this.data.presentation === 'video' && videoCopy && typeof videoCopy === 'object') {
      const changes = {};
      if (Object.prototype.hasOwnProperty.call(videoCopy, 'title')) changes.title = String(videoCopy.title || '').trim().slice(0, 80);
      if (Object.prototype.hasOwnProperty.call(videoCopy, 'share_copy')) changes.shareCopy = String(videoCopy.share_copy || '').trim().slice(0, 2000);
      if (Object.prototype.hasOwnProperty.call(videoCopy, 'moments_copy')) changes.momentsCopy = String(videoCopy.moments_copy || '').trim().slice(0, 2000);
      if (!Object.keys(changes).length) return this.writingAck('retryable', this.rejectWritingReturn('返回的 AI 视频文案为空，未采用'), launch, payload, false);
      launch.state = 'applied';
      launch.message = 'AI辅助结果已填入，请核对后保存';
      launch.appliedFingerprint = fingerprint;
      this.setData({ ...changes, preview: null, notice: launch.message });
      return this.writingAck('applied', launch.message, launch, payload, false);
    }
    const title = String(payload && payload.title || '').trim();
    const text = String(payload && payload.text || '').trim();
    if (!title && !text) return this.writingAck('retryable', this.rejectWritingReturn('返回的AI辅助结果为空，未采用'), launch, payload, false);
    const blocks = this.validBlocks();
    if (!String(this.data.title || '').trim() && !blocks.length) {
      const outcome = this.receivePrefill({ title, text }, launch.token, launch, fingerprint);
      if (outcome === 'applied') { launch.state = 'applied'; launch.message = 'AI辅助结果已带入，请核对后保存'; launch.appliedFingerprint = fingerprint; return this.writingAck('applied', launch.message, launch, payload, false); }
      if (outcome === 'deferred') return this.writingAck('retryable', '编辑器正在载入，AI辅助结果会随后自动带入；请稍候再确认', launch, payload, false);
      return this.writingAck('retryable', '当前草稿已有内容，AI辅助结果未带入；原内容保持不变', launch, payload, false);
    }
    if (!text) return this.writingAck('retryable', this.rejectWritingReturn('AI辅助结果没有正文，未采用；原内容保持不变'), launch, payload, false);
    if (blocks.some(block => String(block.text || '').trim() === text)) {
      launch.state = 'applied';
      launch.message = 'AI辅助结果已处理，正文中已存在，未重复追加';
      launch.appliedFingerprint = fingerprint;
      this.setData({ notice: launch.message });
      return this.writingAck('applied', launch.message, launch, payload, false);
    }
    const next = blocks.concat(textBlock(text));
    launch.state = 'applied';
    launch.message = 'AI辅助结果已追加到正文末尾，请核对后保存';
    launch.appliedFingerprint = fingerprint;
    this.setData({ blocks: next, postText: postText(next), ...blockViews(next, this.data.media), preview: null, notice: launch.message });
    return this.writingAck('applied', launch.message, launch, payload, false);
  },
  receivePrefill(payload, sourceToken, launch, fingerprint) {
    if (this.data.id || this.data.busy) return 'dropped';
    const title = String(payload && payload.title || '').trim();
    const text = String(payload && payload.text || '').trim();
    if (!title && !text) return 'dropped';
    this._pendingPrefill = { title, text, token: String(sourceToken === undefined ? wx.getStorageSync('token') || '' : sourceToken), launch: launch || null, fingerprint: fingerprint || '' };
    return this.applyPendingPrefill();
  },
  applyPendingPrefill() {
    const pending = this._pendingPrefill;
    if (!pending) return 'deferred';
    // 已失效的操作不得靠延后带入复活。
    if (pending.launch && pending.launch.state === 'invalid') { delete this._pendingPrefill; return 'dropped'; }
    if (!this._loaded || !this.data.context) return 'deferred';
    delete this._pendingPrefill;
    const token = String(wx.getStorageSync('token') || '');
    if (this.data.id || pending.token !== token || String(this.data.title || '').trim() || this.validBlocks().length) return 'dropped';
    // 写入前重新核对发起时的账号与草稿身份，避免切到别的草稿后仍被旧 pending 写入。
    if (pending.launch && (pending.launch.token !== token || pending.launch.contentID !== String(this.data.id || '') || pending.launch.revision !== Number(this.data.revision || 0))) return 'dropped';
    const blocks = pending.text ? [textBlock(pending.text)] : this.data.blocks;
    // 延后带入也要回写原操作的终态，否则同请求重试会被正文变化误判成目标失效。
    if (pending.launch && pending.launch.state !== 'applied') {
      pending.launch.state = 'applied';
      pending.launch.message = 'AI辅助结果已带入，请核对后保存';
      pending.launch.appliedFingerprint = pending.fingerprint;
    }
    this.setData({ title: pending.title, blocks, postText: postText(blocks), ...blockViews(blocks, this.data.media), preview: null, notice: 'AI辅助结果已带入，请核对后保存' });
    return 'applied';
  },
  chooseVideoAI() {
    if (this.data.busy || this.data.aiInlineStreaming || this.data.videoCoverAutoLoading || this.data.presentation !== 'video') return;
    const identity = this.inlineSocialIdentity();
    wx.showActionSheet({
      itemList: ['优化标题', '写介绍'],
      success: result => {
        const target = ['title', 'body'][result.tapIndex];
        if (target && this.inlineSocialIdentityMatches(identity)) this.openAIWriting({ currentTarget: { dataset: { target } } });
      },
    });
  },
  openAIWriting(event) {
    const context = this.data.context;
    if (this.data.busy || this.data.deleted || this.data.documentReadOnly || this.data.legacyReadOnly || this.data.layoutReadOnly || this.data.serverReadOnly
      || context && (context.enabled === false || context.can_manage === false)) return;
    const target = event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.target;
    if (target && target !== 'body' && !Object.prototype.hasOwnProperty.call(AI_WRITING_FIELDS, target)) return;
    if (target && target !== 'title' && target !== 'body' && (this.data.presentation !== 'video' || !context || !context.video_editor_fields)) return;
    this.startInlineSocialAI(target);
  },
  inlineSocialIdentity() {
    return {
      token: String(wx.getStorageSync('token') || ''), actor: editorActor(), contentID: String(this.data.id || ''),
      revision: Number(this.data.revision || 0), ownerID: String(this.data.owner_id || ''), presentation: this.data.presentation,
    };
  },
  inlineSocialIdentityMatches(value) {
    const current = this.inlineSocialIdentity();
    return !!value && !this._unloaded && value.token === current.token && (!this._token || value.token === this._token)
      && value.actor === current.actor && value.contentID === current.contentID && value.revision === current.revision
      && value.ownerID === current.ownerID && value.presentation === current.presentation;
  },
  applyInlineSocialText(text, launch) {
    const value = String(text || '');
    if (this.data.presentation === 'article') {
      const plan = launch && launch.original && launch.original.articlePlan;
      if (!plan) return false;
      const blocks = cloneEditorBlocks(this.data.blocks);
      if (plan.append) {
        if (blocks.length === plan.targetIndex) blocks.push(textBlock(value));
        else if (blocks.length === plan.targetIndex + 1 && blocks[plan.targetIndex] && blocks[plan.targetIndex].kind === 'paragraph') blocks[plan.targetIndex] = textBlock(value);
        else return false;
      } else {
        if (!blocks[plan.targetIndex] || blocks[plan.targetIndex].kind !== 'paragraph') return false;
        blocks[plan.targetIndex] = textBlock(value);
      }
      this.setData({ postText: postText(blocks), blocks, ...blockViews(blocks, this.data.media), preview: null });
      return true;
    }
    const media = (this.data.blocks || []).filter(block => block.kind === 'image' || block.kind === 'video');
    const blocks = value.trim() ? media.concat(textBlock(value)) : (media.length ? media : [textBlock('')]);
    this.setData({ postText: value, blocks, ...blockViews(blocks, this.data.media), preview: null });
    return true;
  },
  restoreInlineSocialOriginal(original) {
    const state = original || this._inlineAIOriginal;
    if (!state || !this.inlineSocialIdentityMatches(state)) return false;
    if (state.presentation === 'article') {
      if (!articleRestoreMatches(state, this.data.blocks)) return false;
    } else if (state.mediaSignature !== socialMediaSignature(this.data.blocks)) return false;
    const blocks = cloneEditorBlocks(state.blocks);
    this.setData({ postText: state.postText, blocks, ...blockViews(blocks, this.data.media), preview: null });
    return true;
  },
  restoreStaleInlineOriginal(launch) {
    if (!launch || !launch.generatedBlocksSignature) return true;
    if (launch.generatedBlocksSignature !== JSON.stringify(this.data.blocks)
      || launch.generatedPostText !== String(this.data.postText || '')) return false;
    const blocks = cloneEditorBlocks(launch.original.blocks);
    this.setData({ postText: launch.original.postText, blocks, ...blockViews(blocks, this.data.media), preview: null });
    return true;
  },
  blockInlineAIConflict() {
    if (!this.data.aiInlineConflict) return false;
    this.setData({ error: 'AI生成期间草稿身份已变化，请重新进入编辑页后再保存' });
    return true;
  },
  invalidateInlineSocialAI(options = {}) {
    const active = this._inlineAIActive;
    const task = this._inlineAITask;
    this._inlineAITask = null;
    this._inlineAIActive = null;
    this._inlineAIGeneration = (this._inlineAIGeneration || 0) + 1;
    if (options.restore && active && !active.target) this.restoreInlineSocialOriginal(active.original);
    this._aiSuggestion = null;
    if (options.clearOriginal) this._inlineAIOriginal = null;
    if (options.write !== false && !this._unloaded) this.setData({ aiInlineStreaming: false, aiInlineError: '', aiInlineNotice: options.notice || '', aiSuggestion: null, aiWritingTarget: '', aiInlineCanRestore: options.clearOriginal ? false : this.data.aiInlineCanRestore });
    if (task && typeof task.abort === 'function') { try { task.abort(); } catch (_) { /* 请求已结束 */ } }
  },
  prepareInlineEditorMutation(options = {}) {
    if (this.data.aiInlineConflict) { this.blockInlineAIConflict(); return false; }
    if (this._aiSuggestion) this.discardAIWritingSuggestion();
    if (!this.data.aiInlineStreaming && !this.data.aiInlineCanRestore) { this._inlineAIOriginal = null; return true; }
    const active = this._inlineAIActive;
    const recovered = !this.data.aiInlineStreaming || options.preserveGenerated || !active || this.restoreStaleInlineOriginal(active);
    this.invalidateInlineSocialAI({ clearOriginal: true, notice: '' });
    if (!recovered) this.setData({ aiInlineConflict: true, aiInlineError: '草稿已变化，请重新进入编辑页后再保存' });
    return recovered;
  },
  restoreInlineAIOriginal() {
    if (!this._inlineAIOriginal) return;
    this.invalidateInlineSocialAI({ clearOriginal: false, notice: '' });
    if (!this.restoreInlineSocialOriginal(this._inlineAIOriginal)) {
      this._inlineAIOriginal = null;
      this.setData({ aiInlineCanRestore: false, aiInlineError: '素材或草稿已变化，无法恢复生成前内容' });
      return;
    }
    this._inlineAIOriginal = null;
    this.setData({ aiInlineCanRestore: false, aiInlineError: '', aiInlineNotice: this.data.presentation === 'article' ? '已恢复生成前的正文' : '已恢复生成前的介绍', notice: '有未保存修改' });
  },
  discardAIWritingSuggestion() {
    this._aiSuggestion = null;
    this.setData({ aiSuggestion: null, aiWritingTarget: '' });
  },
  copyAIWritingSuggestion() {
    const suggestion = this._aiSuggestion;
    if (!suggestion || this.data.busy || this.data.aiInlineStreaming
      || !this.inlineSocialIdentityMatches(suggestion.launch)
      || suggestion.launch.expectedSignature !== this.draftSignature()) return;
    wx.setClipboardData({
      data: suggestion.text,
      fail: () => {
        if (this.inlineSocialIdentityMatches(suggestion.launch)) wx.showToast({ title: '复制失败，请重试', icon: 'none' });
      },
    });
  },
  adoptAIWritingSuggestion() {
    const suggestion = this._aiSuggestion;
    if (!suggestion || this.data.busy || this.data.aiInlineStreaming) return;
    this.discardAIWritingSuggestion();
    if (!this.inlineSocialIdentityMatches(suggestion.launch) || suggestion.launch.expectedSignature !== this.draftSignature()) return;
    if (suggestion.launch.target === 'body') {
      if (!this.applyInlineSocialText(suggestion.text, suggestion.launch)) {
        this.setData({ aiInlineError: '正文结构已变化，请重试' });
        return;
      }
      this._inlineAIOriginal = suggestion.launch.original;
      this.setData({ aiInlineCanRestore: true, aiInlineNotice: '已生成', notice: '有未保存修改' });
      return;
    }
    this.setField({ currentTarget: { dataset: { field: suggestion.launch.target } }, detail: { value: suggestion.text } });
  },
  startInlineSocialAI(target) {
    if (this.data.busy || this.data.aiInlineStreaming || this.data.videoCoverAutoLoading || this.blockInlineAIConflict() || !['article', 'gallery', 'video'].includes(this.data.presentation)) return;
    const title = String(this.data.title || '').trim();
    const description = String(this.data.postText || '').trim();
    const media = (this.data.blocks || []).filter(block => block.kind === 'image' || block.kind === 'video');
    const captions = media.map(block => String(block.caption || '').trim()).filter(Boolean).join('\n');
    const facts = writingFacts(this.data.blocks || []);
    const field = target && AI_WRITING_FIELDS[target];
    const suggestionField = target === 'body' ? { label: '正文', maxLength: 10000 } : field;
    if (this._aiSuggestion) this.discardAIWritingSuggestion();
    this.setData({ aiWritingTarget: target || '' });
    if (!title && !(field ? facts || description : this.data.presentation === 'article' ? facts : description || captions)) {
      this.setData({ aiInlineError: '请先填写标题或内容要点', aiInlineNotice: '' });
      return;
    }
    const identity = this.inlineSocialIdentity();
    const mediaSignature = socialMediaSignature(this.data.blocks);
    let original = this._inlineAIOriginal;
    if (!field && (!original || !this.inlineSocialIdentityMatches(original) || original.mediaSignature !== mediaSignature)) {
      original = { ...identity, postText: String(this.data.postText || ''), blocks: cloneEditorBlocks(this.data.blocks), mediaSignature,
        articlePlan: this.data.presentation === 'article' ? articleAIPlan(this.data.blocks) : null };
      this._inlineAIOriginal = original;
    }
    const launch = { ...identity, target, generation: (this._inlineAIGeneration || 0) + 1, expectedSignature: this.draftSignature(), original };
    this._inlineAIGeneration = launch.generation;
    this._inlineAIActive = launch;
    const current = () => this._inlineAIActive === launch && launch.generation === this._inlineAIGeneration && this.inlineSocialIdentityMatches(launch);
    const abandon = () => {
      if (this._inlineAIActive !== launch) return;
      const task = this._inlineAITask;
      const recovered = this.restoreStaleInlineOriginal(launch);
      this._inlineAITask = null; this._inlineAIActive = null; this._inlineAIOriginal = null; this._inlineAIGeneration += 1;
      if (!this._unloaded) this.setData({ aiInlineStreaming: false, aiInlineCanRestore: false, aiInlineConflict: !recovered,
        aiInlineError: recovered ? '' : '草稿已变化，请重新进入编辑页后再保存', aiInlineNotice: '' });
      if (task && typeof task.abort === 'function') { try { task.abort(); } catch (_) { /* 请求已结束 */ } }
    };
    const restoreAfterFailure = message => {
      if (!current()) { abandon(); return; }
      this._inlineAIActive = null; this._inlineAITask = null; this._inlineAIGeneration += 1;
      const restored = !launch.generatedBlocksSignature || this.restoreInlineSocialOriginal(original);
      this._inlineAIOriginal = null;
      this.setData({ aiInlineStreaming: false, aiInlineCanRestore: false, aiInlineConflict: !restored,
        aiInlineError: restored ? message || '生成失败，请重试' : '草稿已变化，请重新进入编辑页后再保存', aiInlineNotice: '' });
    };
    const accept = text => {
      if (!current()) { abandon(); return false; }
      if (launch.expectedSignature !== this.draftSignature()) {
        const task = this._inlineAITask;
        this._inlineAITask = null; this._inlineAIActive = null; this._inlineAIGeneration += 1;
        const restored = !launch.generatedBlocksSignature || this.restoreInlineSocialOriginal(original);
        this._inlineAIOriginal = null;
        this.setData({ aiInlineStreaming: false, aiInlineCanRestore: false, aiInlineConflict: !restored,
          aiInlineError: restored ? '' : '草稿已变化，请重新进入编辑页后再保存', aiInlineNotice: restored ? '检测到编辑内容变化，已停止生成并保留你的修改' : '' });
        if (task && typeof task.abort === 'function') { try { task.abort(); } catch (_) { /* 请求已结束 */ } }
        return false;
      }
      if (!this.applyInlineSocialText(text, launch)) { restoreAfterFailure('正文结构已变化，请重试'); return false; }
      launch.expectedSignature = this.draftSignature();
      launch.generatedBlocksSignature = JSON.stringify(this.data.blocks);
      launch.generatedPostText = String(this.data.postText || '');
      return true;
    };
    const prompt = field
      ? fieldWritingPrompt({ ...field, title, facts: facts || description, current: this.data[target] })
      : this.data.presentation === 'article'
      ? noteWritingPrompt({ title, facts, extra: '只输出可直接放入正文的内容，不要输出标题、字段名、Markdown 或解释。' })
      : socialIntroPrompt({ presentation: this.data.presentation, title, description, captions,
        media_summary: this.data.presentation === 'video' ? `${media.length ? 1 : 0} 段视频` : `${media.length} 张图片` });
    this.setData({ aiInlineStreaming: true, aiInlineError: '', aiInlineNotice: '正在核对 AI 写作报价…', aiInlineCanRestore: false });
    try {
      const task = startAIStream({
        workbenchWriting: true,
        messages: [{ role: 'user', content: prompt }],
        onStart: () => {
          if (!current() || launch.expectedSignature !== this.draftSignature()) return false;
          this.setData({ aiInlineNotice: suggestionField ? `AI 正在生成${suggestionField.label}…` : this.data.presentation === 'article' ? 'AI 正在生成正文…' : 'AI 正在生成介绍…' });
          return true;
        },
        onCancel: abandon,
        onChunk: partial => { if (!suggestionField) accept(String(partial || '')); },
        onDone: full => {
          const text = String(full || '').trim();
          if (suggestionField) {
            if (!current() || launch.expectedSignature !== this.draftSignature()) { abandon(); return; }
            if (!text) { restoreAfterFailure('生成内容为空，请补充要点后重试'); return; }
            const value = (target === 'title' ? text.replace(/\s+/g, ' ') : text).slice(0, suggestionField.maxLength);
            this._inlineAIActive = null; this._inlineAITask = null; this._inlineAIGeneration += 1;
            this._inlineAIOriginal = null;
            this._aiSuggestion = { launch, text: value };
            this.setData({ aiInlineStreaming: false, aiInlineNotice: '', aiSuggestion: {
              field: target, label: suggestionField.label, text: value,
              shareTitle: target === 'shareCopy' || target === 'momentsCopy' ? value.replace(/\s+/g, ' ').trim().slice(0, 80) : '',
            } });
            return;
          }
          if (!text) { restoreAfterFailure(this.data.presentation === 'article' ? '生成内容为空，原内容已保留' : '生成内容为空，原介绍已保留'); return; }
          if (!accept(text)) return;
          this._inlineAIActive = null; this._inlineAITask = null; this._inlineAIGeneration += 1;
          this.setData({ aiInlineStreaming: false, aiInlineError: '', aiInlineNotice: '已生成', aiInlineCanRestore: this.data.presentation === 'article' || text !== original.postText, notice: '有未保存修改' });
        },
        onError: (message, statusCode) => {
          const active = current();
          restoreAfterFailure(message);
          if (active) this.handleAuthorizationFailure({ message, statusCode });
        },
      });
      if (this._inlineAIActive === launch) this._inlineAITask = task;
      else if (task && typeof task.abort === 'function') { try { task.abort(); } catch (_) { /* 请求已结束 */ } }
    } catch (error) { restoreAfterFailure(error && error.message || '生成失败，请重试'); }
  },
  async loadArticlePlayback(asset, epoch) {
    const unavailable = { ...asset, url: '', local_path: '', playback_expires_at: '', preview_error: '视频暂不可用，请重新加载' };
    const current = () => !this._unloaded && this.current(epoch);
    if (!current()) return unavailable;
    try {
      const playback = await api.workbenchVideoPlayback(asset.media_id);
      return current() ? { ...unavailable, url: playback.url, playback_expires_at: playback.expires_at, preview_error: '' } : unavailable;
    } catch (error) {
      if (!current()) return unavailable;
      if (this.handleAuthorizationFailure(error)) return unavailable;
    }
    try {
      const localPath = await api.downloadWorkbenchMedia(asset.media_id);
      return current() ? { ...unavailable, local_path: localPath, preview_error: '' } : unavailable;
    } catch (error) { if (current()) this.handleAuthorizationFailure(error); return unavailable; }
  },
  async loadPrivatePaths(items, previews, layoutEpoch) {
    const token = this._token;
    return Promise.all(items.map(async asset => {
      if (!previews.has(asset.media_id)) return { ...asset, local_path: '' };
      if (layoutEpoch !== undefined && asset.kind === 'video') return this.loadArticlePlayback(asset, layoutEpoch);
      try { return { ...asset, local_path: await api.downloadWorkbenchMedia(asset.media_id) }; }
      catch (error) { if (this.sameSaveAccount(token)) this.handleAuthorizationFailure(error); return { ...asset, local_path: '', preview_error: '预览暂不可用' }; }
    }));
  },
  async loadGalleryThumbnailPaths(items, previews) {
    return Promise.all(items.map(async asset => {
      if (asset.kind !== 'image' || !previews.has(asset.media_id)) return { ...asset, thumbnail_path: '' };
      try { return { ...asset, thumbnail_path: await api.downloadWorkbenchCover(asset.media_id) }; }
      catch (error) {
        // 授权或登录被拒：交回门控（门控会清掉缓存内容），不再降级成「缩略图暂不可用」。
        if (this.handleAuthorizationFailure(error)) return { ...asset, thumbnail_path: '', preview_error: '' };
        return { ...asset, thumbnail_path: '', preview_error: '缩略图暂不可用' };
      }
    }));
  },
  async hydrateGalleryThumbnails(epoch, items, previews) {
    const loaded = await this.loadGalleryThumbnailPaths(items, previews);
    if (!this.current(epoch) || !this._loaded) return;
    const paths = new Map(loaded.map(asset => [asset.media_id, asset]));
    const media = (this.data.media || []).map(asset => {
      const preview = paths.get(asset.media_id);
      if (!preview || asset.thumbnail_path || asset.local_path) return asset;
      return { ...asset, thumbnail_path: preview.thumbnail_path || '', preview_error: preview.preview_error || '' };
    });
    this.setData({ media, ...blockViews(this.data.blocks, media) });
  },
  async hydratePrivatePaths(epoch, items, previews) {
    const loaded = await this.loadPrivatePaths(items.filter(asset => asset.kind !== 'video'), previews);
    if (!this.current(epoch) || !this._loaded) return;
    const paths = new Map(loaded.map(asset => [asset.media_id, asset]));
    const mergePaths = assets => assets.map(asset => {
      const preview = paths.get(asset.media_id);
      if (!preview || asset.local_path) return asset;
      return { ...asset, local_path: preview.local_path || '', preview_error: preview.preview_error || '' };
    });
    const media = mergePaths(this.data.media || []);
    this.setData({ media, documentCandidates: mergePaths(this.data.documentCandidates || []), ...blockViews(this.data.blocks, media) });
    this.updateVideoCoverPath();
  },
  async resumeMediaPreviews(epoch) {
    const previews = new Set(mediaIDs(this.data.blocks || []));
    if (this.data.cover_media_id) previews.add(this.data.cover_media_id);
    if (this.data.presentation === 'gallery') {
      const missing = (this.data.media || []).filter(asset => previews.has(asset.media_id) && asset.kind === 'image' && !asset.thumbnail_path && !asset.local_path);
      if (missing.length) await this.hydrateGalleryThumbnails(epoch, missing, previews);
      return;
    }
    const missing = (this.data.media || []).filter(asset => previews.has(asset.media_id) && !asset.local_path && asset.kind !== 'video');
    if (missing.length) await this.hydratePrivatePaths(epoch, missing, previews);
  },
  async previewMedia(event) {
    const mediaID = String(event.currentTarget.dataset.mediaId || '');
    const requestedIndex = Number(event.currentTarget.dataset.index);
    const index = mediaID ? this.data.media.findIndex(item => item.media_id === mediaID) : requestedIndex;
    const asset = this.data.media[index];
    if (!asset || this.data.busy) return;
    if (asset.kind === 'video') return this.openEditorVideo({ currentTarget: { dataset: { mediaId: asset.media_id } } });
    if (asset.local_path) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '' });
    try {
      const localPath = await api.downloadWorkbenchMedia(asset.media_id);
      if (!this.current(epoch)) return;
      const media = this.data.media.map(item => item.media_id === asset.media_id
        ? { ...item, local_path: localPath, preview_error: '' } : item);
      this.setData({ media, ...blockViews(this.data.blocks, media), busy: false });
      this.updateVideoCoverPath();
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '私有媒体预览加载失败' }); }
  },
  setField(event) { if (!this.prepareInlineEditorMutation()) return; const field = event.currentTarget.dataset.field; this.setData({ [field]: event.detail.value, [`fieldErrors.${field}`]: '', error: '', preview: null, notice: '有未保存修改' }); },
  setVideoLayout(event) { if (!this.prepareInlineEditorMutation()) return; this.setData({ videoLayout: event.currentTarget.dataset.layout === 'douyin' ? 'douyin' : 'channels', error: '', preview: null, notice: '有未保存修改' }); },
  async openEditorVideo(event) {
    if (!this.sameSaveAccount(this._token) || this.data.editorVideoLoading) return;
    const asset = this.data.media.find(item => item.media_id === event.currentTarget.dataset.mediaId && item.kind === 'video');
    if (!asset) { wx.showToast({ title: '视频未加载，请重试', icon: 'none' }); return; }
    this.closeEditorVideo();
    const sequence = this._videoPreviewSequence, epoch = this._epoch;
    const current = () => sequence === this._videoPreviewSequence && !this._unloaded && this.current(epoch);
    let source = asset.local_path;
    if (!source) {
      this.setData({ editorVideoLoading: true });
      try { source = (await api.workbenchVideoPlayback(asset.media_id)).url; }
      catch (error) {
        // 授权或登录被拒：交回门控；其余失败沿用原来的提示。
        if (!this.handleAuthorizationFailure(error) && current()) wx.showToast({ title: '视频暂不可播放，请重试', icon: 'none' });
      }
      if (!current()) return;
      this.setData({ editorVideoLoading: false });
      if (!source || !this.data.media.some(item => item.media_id === asset.media_id)) return;
    }
    this.updateVideoCoverPath();
    const width = Number(asset.width) || 0, height = Number(asset.height) || 0;
    const portrait = !width || !height || height > width;
    this.setData({ editorVideoPreview: {
      id: 'editor-preview-' + sequence,
      src: source, poster: this.data.videoCoverPath || asset.poster_path || '',
      portrait, fullscreen: false, fit: portrait ? 'cover' : 'contain',
    } });
  },
  editorVideoMetadata(event) {
    const preview = this.data.editorVideoPreview;
    const width = Number(event.detail.width || event.detail.videoWidth);
    const height = Number(event.detail.height || event.detail.videoHeight);
    if (!preview || preview.id !== event.currentTarget.dataset.previewId || width <= 0 || height <= 0 || !width || !height) return;
    const portrait = height > width;
    if (portrait !== preview.portrait) this.setData({ editorVideoPreview: { ...preview, portrait, fit: portrait && !preview.fullscreen ? 'cover' : 'contain' } });
  },
  editorVideoFullscreen(event) {
    const preview = this.data.editorVideoPreview;
    if (!preview || preview.id !== event.currentTarget.dataset.previewId) return;
    const fullscreen = !!event.detail.fullScreen;
    this.setData({ editorVideoPreview: { ...preview, fullscreen, fit: preview.portrait && !fullscreen ? 'cover' : 'contain' } });
  },
  closeEditorVideo() {
    this._videoPreviewSequence = (this._videoPreviewSequence || 0) + 1;
    const preview = this.data.editorVideoPreview;
    if (preview) wx.createVideoContext(preview.id, this).pause();
    if (!this._unloaded && (preview || this.data.editorVideoLoading)) this.setData({ editorVideoPreview: null, editorVideoLoading: false });
  },
  editorVideoFailure(event) {
    if (this.data.editorVideoPreview?.id !== event.currentTarget.dataset.previewId) return;
    this.closeEditorVideo();
    wx.showToast({ title: '播放失败，请重试', icon: 'none' });
  },
  copyVideoField(event) {
    const field = event.currentTarget.dataset.field === 'momentsCopy' ? 'momentsCopy' : 'shareCopy';
    const value = String(this.data[field] || '').trim();
    if (!value) { wx.showToast({ title: '还没有可复制的文案', icon: 'none' }); return; }
    wx.setClipboardData({ data: value, success: () => this.setData({ notice: '文案已复制' }), fail: () => wx.showToast({ title: '复制失败，请重试', icon: 'none' }) });
  },
  openVideoOptions(event) {
    const panel = event?.currentTarget?.dataset?.panel;
    this.setData({ videoOptionsPanel: panel === 'share' || panel === 'display' ? panel : 'menu' });
  },
  backFromVideoOptions() {
    if (this.data.videoOptionsPanel === 'menu') this.closeVideoOptions();
    else this.openVideoOptions();
  },
  closeVideoOptions() { this.setData({ videoOptionsPanel: '' }); },
  openVideoSettings() { this.setData({ videoOptionsPanel: '', settingsExpanded: true }); },
  setTags(event) {
    if (!this.prepareInlineEditorMutation()) return;
    const tagsText = String(event.detail.value || '');
    this.setData({ tagsText, galleryTags: tagsText.split(/[\s,，]+/).filter(Boolean).slice(0, 10), preview: null });
  },
  openGalleryTagInput() {
    if (this.data.serverReadOnly || this.data.galleryTags.length >= 10) return;
    this.setData({ galleryTagInputOpen: true });
  },
  editGalleryTag(event) { this.setData({ galleryTagDraft: String(event.detail.value || '') }); },
  addGalleryTag(event) {
    if (this.data.serverReadOnly || !this.prepareInlineEditorMutation()) return;
    const value = String(event?.detail?.value ?? this.data.galleryTagDraft).trim();
    const current = this.data.galleryTags;
    if (!value) { this.setData({ galleryTagInputOpen: false, galleryTagDraft: '' }); return; }
    const error = current.includes(value) ? '已添加该标签' : current.length >= 10 ? '最多添加10个标签' : Array.from(value).length > 32 ? '每个标签最多32个字' : '';
    if (error) { wx.showToast({ title: error, icon: 'none' }); return; }
    const galleryTags = [...current, value];
    this.setData({ galleryTags, tagsText: galleryTags.join(' '), galleryTagDraft: '', galleryTagInputOpen: false, preview: null });
  },
  removeGalleryTag(event) {
    if (this.data.serverReadOnly || !this.prepareInlineEditorMutation()) return;
    const index = Number(event.currentTarget.dataset.index);
    const galleryTags = this.data.galleryTags.filter((_, i) => i !== index);
    this.setData({ galleryTags, tagsText: galleryTags.join(' '), preview: null });
  },
  togglePinned() { if (!this.data.aiInlineStreaming && !this.blockInlineAIConflict()) this.setData({ pinned: !this.data.pinned, preview: null }); },
  confirmManualImportRights() {
    const token = this._token;
    const importID = this._manualImportID;
    const current = () => importID && importID === this._manualImportID && this.sameSaveAccount(token)
      && !this.data.id && !this.data.busy && this.data.rights === '';
    if (!current()) return;
    wx.showActionSheet({
      alertText: '补充素材的来源',
      itemList: ['自有素材', '已获授权'],
      success: ({ tapIndex }) => {
        const rights = ['own', 'authorized'][tapIndex];
        if (rights && current()) this.setData({ rights, error: '' });
      },
    });
  },
  setOwner(event) {
    if (this.data.busy || this.data.id) return;
    if (!this.prepareInlineEditorMutation()) return;
    const ownerIndex = Number(event.detail.value) || 0, choice = (this.data.context.owner_choices || [])[ownerIndex];
    if (!choice || choice.owner_id === this.data.owner_id) return;
    const token = this._token, previousOwner = this.data.owner_id;
    const apply = async () => {
      if (!this.sameSaveAccount(token) || this.data.id || this.data.busy || this.data.owner_id !== previousOwner) return;
      const blocks = this.data.blocks.filter(block => !block.media_id);
      const next = blocks.length ? blocks : [textBlock('')];
      this.resetVideoCoverFrames(true);
      this._galleryBatch = null;
      this.setData({ galleryUploadSlots: [], owner_id: choice.owner_id, ownerDisplayName: choice.display_name, ownerIndex, blocks: next, ...blockViews(next, []), media: [], documentCandidates: [], cover_media_id: '', 'fieldErrors.owner_id': '', error: '', preview: null });
      try {
        const page = await api.listWorkbenchMedia({ owner: choice.owner_id });
        if (this.sameSaveAccount(token) && !this.data.id && this.data.owner_id === choice.owner_id) {
          const media = mergeAssets(this.data.media, (page.items || []).filter(asset => asset.kind === 'image' || asset.kind === 'video'));
          this.setData({ media, documentCandidates: (page.items || []).filter(asset => asset.kind === 'document'), ...blockViews(this.data.blocks, media) });
        }
      } catch (error) { if (this.sameSaveAccount(token) && this.data.owner_id === choice.owner_id && !this.handleAuthorizationFailure(error)) this.setData({ error: error.message || '素材加载失败，请重试选择素材' }); }
    };
    if (mediaIDs(this.data.blocks).length || this.data.cover_media_id || this.data.galleryUploadSlots.length) wx.showModal({ title: '切换内容归属？', content: '将移除当前媒体引用，标题和文字保留。', success: result => { if (result.confirm) void apply(); } });
    else void apply();
  },
  editBlock(event) {
    if (this.data.layoutReadOnly) return;
    const index = Number(event.currentTarget.dataset.index);
    const plan = this._inlineAIActive && this._inlineAIActive.original && this._inlineAIActive.original.articlePlan;
    if (!this.prepareInlineEditorMutation({ preserveGenerated: !!(this.data.aiInlineStreaming && plan && plan.targetIndex === index) })) return;
    const blocks = this.data.blocks.slice();
    blocks[index] = { ...blocks[index], text: event.detail.value };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null, notice: '有未保存修改' });
  },
  addParagraph() { if (this.data.layoutReadOnly) return; this.insertBlock('paragraph'); },
  showInsertMenu() {
    if (this.data.layoutReadOnly || this.data.busy) return;
    const specs = ['paragraph', 'heading', 'quote', 'list-unordered', 'list-ordered'];
    wx.showActionSheet({
      itemList: ['段落', '标题', '引用', '无序列表', '有序列表'],
      success: result => {
        if (!this.current(this._epoch)) return;
        this.insertBlock(specs[result.tapIndex] || 'paragraph');
      },
      fail: () => {},
    });
  },
  insertBlock(spec) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    let block;
    if (spec === 'heading') block = headingBlock(2);
    else if (spec === 'quote') block = quoteBlock();
    else if (spec === 'list-unordered') block = listBlock(false);
    else if (spec === 'list-ordered') block = listBlock(true);
    else block = textBlock('');
    const blocks = this.data.blocks.concat(block);
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  setHeadingLevel(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index);
    if (!blocks[index] || blocks[index].kind !== 'heading') return;
    blocks[index] = { ...blocks[index], level: Number(event.currentTarget.dataset.level) === 3 ? 3 : 2 };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  convertBlock(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index);
    const target = String(event.currentTarget.dataset.to || ''), current = blocks[index];
    if (!current || ['paragraph', 'heading', 'quote'].indexOf(target) < 0 || target === current.kind) return;
    const converted = { kind: target, text: String(current.text || '') };
    if (target === 'heading') converted.level = current.kind === 'heading' ? current.level : 2;
    blocks[index] = converted;
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  editCaption(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index);
    if (!blocks[index] || (blocks[index].kind !== 'image' && blocks[index].kind !== 'video')) return;
    blocks[index] = { ...blocks[index], caption: event.detail.value };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null, notice: '有未保存修改' });
  },
  editListItem(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index), itemIndex = Number(event.currentTarget.dataset.itemIndex);
    if (!blocks[index] || blocks[index].kind !== 'list' || !Array.isArray(blocks[index].items)) return;
    const items = blocks[index].items.slice();
    items[itemIndex] = event.detail.value;
    blocks[index] = { ...blocks[index], items };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null, notice: '有未保存修改' });
  },
  addListItem(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index);
    if (!blocks[index] || blocks[index].kind !== 'list') return;
    const items = blocks[index].items || [];
    if (items.length >= 100) { wx.showToast({ title: '列表最多 100 项', icon: 'none' }); return; }
    blocks[index] = { ...blocks[index], items: items.concat('') };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  removeListItem(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index), itemIndex = Number(event.currentTarget.dataset.itemIndex);
    if (!blocks[index] || blocks[index].kind !== 'list') return;
    const items = blocks[index].items || [];
    blocks[index] = { ...blocks[index], items: items.length > 1 ? items.filter((_, position) => position !== itemIndex) : [''] };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  toggleListOrdered(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.slice(), index = Number(event.currentTarget.dataset.index);
    if (!blocks[index] || blocks[index].kind !== 'list') return;
    blocks[index] = { ...blocks[index], ordered: !blocks[index].ordered };
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  addMediaBlock(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const asset = this.data.media[Number(event.currentTarget.dataset.index)];
    if (!asset) return;
    if (this.data.presentation === 'gallery' && asset.kind !== 'image') { wx.showToast({ title: '图集仅添加图片', icon: 'none' }); return; }
    if (this.data.presentation === 'video' && asset.kind !== 'video') { wx.showToast({ title: '视频笔记请选择视频', icon: 'none' }); return; }
    const baseBlocks = this.data.presentation === 'video' ? this.data.blocks.filter(block => block.kind !== 'video') : this.data.blocks;
    const appended = baseBlocks.concat({ kind: asset.kind, media_id: asset.media_id, caption: '' });
    const blocks = this.data.presentation === 'article' ? appended : socialBlocks(appended);
    const originalVideo = this.videoCoverSourceID();
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
    if (this.videoCoverSourceID() !== originalVideo) {
      this.resetVideoCoverFrames();
      void this.loadVideoCoverCandidates(!this.data.id && !this.data.cover_media_id);
    }
  },
  setCover(event) {
    if (!this.prepareInlineEditorMutation()) return;
    const asset = this.data.media[Number(event.currentTarget.dataset.index)];
    if (asset && asset.kind === 'image') this.applyImageCover(this.data.media, asset.media_id);
  },
  moveBlock(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const from = Number(event.currentTarget.dataset.index), step = Number(event.currentTarget.dataset.step), blocks = this.data.blocks.slice();
    if (!blocks[from]) return;
    let to = from + step;
    if (this.data.presentation !== 'article' && blocks[from] && ['image', 'video'].includes(blocks[from].kind)) {
      const positions = blocks.map((block, index) => ['image', 'video'].includes(block.kind) ? index : -1).filter(index => index >= 0);
      const mediaPosition = positions.indexOf(from);
      to = positions[mediaPosition + step];
      if (to === undefined) return;
    }
    if (to < 0 || to >= blocks.length) return;
    const item = blocks.splice(from, 1)[0]; blocks.splice(to, 0, item);
    this.setData({ blocks, ...blockViews(blocks, this.data.media), preview: null });
  },
  removeBlock(event) {
    if (this.data.layoutReadOnly) return;
    if (!this.prepareInlineEditorMutation()) return;
    const blocks = this.data.blocks.filter((_, index) => index !== Number(event.currentTarget.dataset.index));
    const next = blocks.length ? blocks : [textBlock('')];
    const video = this.videoCoverSourceID();
    const coverStillUsed = this.data.presentation === 'video' || next.some(block => block.media_id === this.data.cover_media_id);
    const nextCover = coverStillUsed ? this.data.cover_media_id : (next.find(block => block.kind === 'image') || {}).media_id || '';
    this.setData({ blocks: next, postText: postText(next), cover_media_id: nextCover, ...blockViews(next, this.data.media), activeBlockIndex: -1, preview: null });
    if (video !== this.videoCoverSourceID()) this.resetVideoCoverFrames();
  },
  chooseMedia() {
    if (this.data.busy) return;
    if (this.data.rights === '') { this.confirmManualImportRights(); return; }
    if (!this.prepareInlineEditorMutation()) return;
    if (!this.data.context || !this.data.context.media_upload_configured) { wx.showToast({ title: '媒体上传尚未配置', icon: 'none' }); return; }
    if (!this.data.owner_id) { this.setData({ error: '请先选择内容归属', 'fieldErrors.owner_id': '请选择内容归属', settingsExpanded: true }); if (wx.pageScrollTo) wx.pageScrollTo({ scrollTop: 0 }); return; }
    if (this.data.presentation === 'video' && !this.data.context.video_resumable_upload) { this.setData({ error: '当前版本暂不支持本地上传，请从素材库选择视频' }); return; }
    // epoch 必须在选图回调内取：相册/相机全屏页会触发页面 onHide/onShow，
    // 提前捕获的代次会被返回时的 onShow 作废，导致选中的文件被静默丢弃。
    const chooserToken = String(wx.getStorageSync('token') || ''), chooserID = String(this.data.id || ''), chooserOwner = String(this.data.owner_id || ''), chooserRights = String(this.data.rights || '');
    const chooserCurrent = () => chooserToken === String(wx.getStorageSync('token') || '') && chooserID === String(this.data.id || '') && chooserOwner === String(this.data.owner_id || '') && chooserRights === String(this.data.rights || '');
    const mediaType = this.data.presentation === 'gallery' ? ['image'] : this.data.presentation === 'video' ? ['video'] : ['image', 'video'];
    wx.chooseMedia({ count: this.data.presentation === 'video' ? 1 : 9, mediaType, ...(mediaType.includes('image') ? { sizeType: ['original'] } : {}), sourceType: ['album', 'camera'], success: result => {
      if (!chooserCurrent()) return;
      const epoch = this._epoch;
      if (!this.current(epoch)) return;
      this.uploadMediaBatch(result.tempFiles || [], result.type);
    }, fail: result => {
      if (!chooserCurrent()) return;
      const epoch = this._epoch;
      if (!this.current(epoch)) return;
      if (/cancel/i.test(String(result && result.errMsg || ''))) return;
      this.setData({ error: '无法打开相册或读取视频，请检查权限后重试' });
    } });
  },
  beginDocumentOperation() {
    const operation = { operationID: `document-${this._mediaUploadSequence = (this._mediaUploadSequence || 0) + 1}`, token: this._token, id: this.data.id, ownerID: this.data.owner_id, rights: this.data.rights };
    this._mediaUploadActive = operation;
    this.setData({ busy: true, error: '' });
    return operation;
  },
  documentOperationCurrent(operation) {
    return this._mediaUploadActive === operation && !this._unloaded && operation.token === this._token && operation.token === String(wx.getStorageSync('token') || '') && operation.id === this.data.id && operation.ownerID === this.data.owner_id && operation.rights === this.data.rights;
  },
  finishDocumentOperation(operation) {
    if (this._mediaUploadActive !== operation) return;
    this._mediaUploadActive = null;
    if (!this._unloaded && operation.token === this._token && operation.token === String(wx.getStorageSync('token') || '')) this.setData({ busy: false });
  },
  chooseDocument() {
    if (!this.data.context || !this.data.context.media_upload_configured || this.data.busy) { wx.showToast({ title: '文档上传尚未配置', icon: 'none' }); return; }
    if (!this.data.owner_id || (this.data.rights !== 'own' && this.data.rights !== 'authorized')) { this.setData({ error: '请先选择内容归属并确认文档权属' }); return; }
    const selection = { token: this._token, id: this.data.id, ownerID: this.data.owner_id, rights: this.data.rights };
    const current = () => !this._unloaded && selection.token === this._token && selection.token === String(wx.getStorageSync('token') || '') && selection.id === this.data.id && selection.ownerID === this.data.owner_id && selection.rights === this.data.rights;
    wx.chooseMessageFile({ count: 1, type: 'file', extension: ['pdf', 'docx', 'pptx'], success: result => {
      if (!current()) return;
      const file = result.tempFiles && result.tempFiles[0];
      if (file) this.uploadDocument(file);
    }, fail: result => {
      if (current() && !/cancel/i.test(String(result && result.errMsg || ''))) this.setData({ error: '文档选择失败，请重试' });
    } });
  },
  async uploadDocument(file) {
    if (this.data.busy) return;
    const name = String(file && file.name || '');
    const extension = name.toLowerCase().split('.').pop();
    if (extension === 'doc' || extension === 'ppt') { this.setData({ error: '请将旧版文件另存为 ' + (extension === 'doc' ? 'DOCX' : 'PPTX') + ' 后再选择' }); return; }
    if (!/\.(pdf|docx|pptx)$/i.test(name)) { this.setData({ error: '请选择 PDF、无宏 DOCX 或无宏 PPTX 文件' }); return; }
    if (Number(file && file.size || 0) > 20 * 1024 * 1024) { this.setData({ error: '文件超过 20MB，请压缩或拆分后再上传' }); return; }
    const operation = this.beginDocumentOperation();
    this.setData({ notice: '正在上传原文件' });
    try {
      const asset = await api.uploadWorkbenchMedia(file.path, 'document', operation.ownerID, operation.rights, name);
      if (!this.documentOperationCurrent(operation)) return;
      if (!asset || asset.kind !== 'document' || (asset.mime !== 'application/pdf' && asset.mime !== 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' && asset.mime !== 'application/vnd.openxmlformats-officedocument.presentationml.presentation')) throw new Error('服务端未返回可用的 PDF/DOCX/PPTX 文档');
      const candidate = { ...asset, local_path: file.path };
      this.setData({ documentCandidates: mergeAssets(this.data.documentCandidates, [candidate]), notice: '原文件已上传，正在保存文档资料' });
      await this.archiveDocumentAsset(candidate, operation);
    } catch (error) { if (this.documentOperationCurrent(operation) && !this.handleAuthorizationFailure(error)) { this.setData({ notice: '', error: error.message || '文档资料上传失败' }); wx.showToast({ title: error.message || '文档资料上传失败', icon: 'none' }); } }
    finally { this.finishDocumentOperation(operation); }
  },
  async archiveDocument(event) {
    const asset = this.data.documentCandidates[Number(event.currentTarget.dataset.index)];
    if (!asset || this.data.busy) return;
    await this.archiveDocumentAsset(asset);
  },
  async archiveDocumentAsset(asset, operation) {
    // 上传与归档共用一次操作身份，原生选择器返回后的 onShow 不应中断它。
    if (!operation || typeof operation !== 'object') {
      if (this.data.busy) return;
      operation = this.beginDocumentOperation();
    }
    if (!this.documentOperationCurrent(operation)) { this.finishDocumentOperation(operation); return; }
    try {
      const title = documentTitle(asset.title);
      const body = JSON.stringify({ schema: 1, media_id: asset.media_id });
      const saved = await api.saveContent({ title, body, body_format: 'document_v1', source_url: '', source_note: '', rights: operation.rights, owner_id: operation.ownerID, cover_media_id: '', media_ids: [asset.media_id], expected_revision: 0 });
      if (!this.documentOperationCurrent(operation)) return;
      // 文档单独建档，不能替换正在编辑的图文；同时保留请求期间新输入的内容。
      if (this.data.id || String(this.data.title || '').trim() || this.validBlocks().length || this.data.cover_media_id || String(this.data.source_note || '').trim() || String(this.data.source_url || '').trim()) {
        this.setData({ notice: '文档资料已单独保存，可在内容工作台查看；请继续编辑并保存当前图文' });
        return;
      }
      this._loaded = true;
      this.setData({ id: saved.content_id, title, revision: saved.revision, version: saved.version, status: saved.status, body_format: 'document_v1', documentReadOnly: true, documentAsset: asset, legacyReadOnly: false, layoutReadOnly: false, notice: '' });
    } catch (error) { if (this.documentOperationCurrent(operation) && !this.handleAuthorizationFailure(error)) this.setData({ notice: '原文件已上传，可在下方点「保存文档」重试', mediaExpanded: true, error: error.message || '保存文档失败' }); }
    finally { this.finishDocumentOperation(operation); }
  },
  async openDocument() {
    const asset = this.data.documentAsset;
    if (!asset || !asset.media_id || this.data.busy) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '' });
    try {
      const filePath = await api.downloadWorkbenchMedia(asset.media_id);
      if (!this.current(epoch)) return;
      wx.openDocument({ filePath, showMenu: false, success: () => this.setData({ busy: false }), fail: () => this.setData({ busy: false, error: '原文件无法打开，请稍后重试' }) });
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '原文件下载失败' }); }
  },
  async shareDocumentWithCustomer() {
    if (!this.data.documentReadOnly || this.data.serverReadOnly || !this.data.id || this.data.busy || this._documentCustomerShareActive) return;
    const epoch = this._epoch;
    this._documentCustomerShareActive = true;
    const sharing = require('../../utils/document-customer-share');
    if (this.data.status !== 'published') {
      const confirmed = await sharing.confirmDocumentCustomerShare(wx);
      if (!confirmed || !this.current(epoch)) { this._documentCustomerShareActive = false; return; }
    }
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const expected = {
        content_id: this.data.id, owner_id: this.data.owner_id, type: 'document', body_format: 'document_v1',
        status: this.data.status, version: this.data.version, revision: this.data.revision,
      };
      const published = await sharing.ensureDocumentPublished(api, expected, () => this.current(epoch));
      if (!published || !this.current(epoch)) return;
      this.setData({ status: published.status, version: published.version, revision: published.revision, busy: false, notice: '客户阅读卡片已开启' });
      wx.navigateTo({ url: sharing.documentReaderURL(published) });
    } catch (error) {
      if (this.current(epoch)) this.setData({ busy: false, error: error.message || '文档分享准备失败，请重试' });
    } finally { this._documentCustomerShareActive = false; }
  },
  async revokeDocumentCustomerAccess() {
    if (this._documentRevokePrompt || this.data.busy || this.data.status === 'revoked' || this.data.version < 1) return;
    const epoch = this._epoch;
    this._documentRevokePrompt = true;
    const reason = await require('../../utils/document-customer-share').requestDocumentRevokeReason(wx);
    this._documentRevokePrompt = false;
    if (reason && this.current(epoch)) await this.revokeContent(reason);
  },
  previewDocument() {
    if (!this.data.documentReadOnly || !this.data.id) return;
    wx.navigateTo({ url: '/pages/documentpreview/documentpreview?id=' + encodeURIComponent(this.data.id) });
  },
  galleryBatchCurrent(batch) {
    return batch && this._galleryBatch === batch && this.sameSaveAccount(batch.token)
      && this.data.presentation === 'gallery' && batch.id === this.data.id
      && batch.owner === this.data.owner_id && batch.rights === this.data.rights;
  },
  showGalleryUploadSlots(batch) {
    const galleryUploadSlots = batch.rows.map(({ key, path, state, progress, error }) => ({ key, path, state, progress, error }));
    this.setData({ galleryUploadSlots });
  },
  queueGalleryImages(files) {
    this._directPublishCheckpoint = null;
    if (!this.galleryBatchCurrent(this._galleryBatch)) {
      this._galleryBatch = { token: this._token, id: this.data.id, owner: this.data.owner_id, rights: this.data.rights, rows: [], nextKey: 0 };
    }
    const batch = this._galleryBatch;
    for (const file of files) {
      batch.rows.push({ key: String(++batch.nextKey), path: file.tempFilePath, size: file.size, state: 'queued', progress: 0, error: '' });
    }
    return this.runGalleryUploads(batch);
  },
  retryGalleryUpload(event) {
    const batch = this._galleryBatch;
    if (!this.galleryBatchCurrent(batch)) return;
    const row = batch.rows.find(item => item.key === String(event.currentTarget.dataset.key));
    if (!row || row.state !== 'failed') return;
    Object.assign(row, { state: 'queued', progress: 0, error: '' });
    // 其他图片正在传时，当前循环会接手这次重试。
    if (this._mediaUploadActive === batch) { this.showGalleryUploadSlots(batch); return; }
    return this.runGalleryUploads(batch);
  },
  removeGalleryUpload(event) {
    const batch = this._galleryBatch;
    if (!this.galleryBatchCurrent(batch)) return;
    const key = String(event.currentTarget.dataset.key);
    batch.rows = batch.rows.filter(row => row.key !== key || row.state !== 'failed');
    if (this._mediaUploadActive === batch) this.showGalleryUploadSlots(batch);
    else this.finishGalleryUploads(batch);
  },
  async runGalleryUploads(batch) {
    this._mediaUploadActive = batch;
    this.setData({ busy: true, error: '', notice: '', preview: null });
    let row;
    while (this.galleryBatchCurrent(batch) && (row = batch.rows.find(item => item.state === 'queued'))) {
      const uploading = row;
      uploading.state = 'uploading';
      this.showGalleryUploadSlots(batch);
      try {
        if (!uploading.path || uploading.size === 0) throw new Error('无法读取图片，请移除后重新选择');
        if (uploading.size > 10 * 1024 * 1024) throw new Error('单张原图最大 10 MB，请换一张较小的图片');
        const preview = typeof wx.compressImage === 'function' ? await prepareEditorImage(uploading.path) : {};
        if (!this.galleryBatchCurrent(batch)) break;
        const asset = await api.uploadWorkbenchMedia(uploading.path, 'image', batch.owner, batch.rights, '', preview.coverBase64 || '', progress => {
          if (!this.galleryBatchCurrent(batch) || uploading.state !== 'uploading') return;
          const value = Math.min(99, Math.max(0, Math.floor(Number(progress) || 0)));
          if (value <= uploading.progress) return;
          uploading.progress = value;
          this.showGalleryUploadSlots(batch);
        });
        if (!this.galleryBatchCurrent(batch)) break;
        if (!asset?.media_id || (asset.kind && asset.kind !== 'image')) throw new Error('服务端未确认图片，请重试');
        if (asset.converted_from_heif) {
          const [compatible] = await this.loadGalleryThumbnailPaths([{ ...asset, kind: 'image' }], new Set([asset.media_id]));
          if (!this.galleryBatchCurrent(batch)) break;
          uploading.asset = compatible;
        } else {
          uploading.asset = { ...asset, local_path: uploading.path, ...(preview.thumbnailPath ? { thumbnail_path: preview.thumbnailPath } : {}) };
        }
        uploading.state = 'done';
        uploading.progress = 100;
      } catch (error) {
        // 授权或登录被拒：门控接管（在途批次已在 handleAuthorizationFailure 里作废），不再按张重试。
        if (this.handleAuthorizationFailure(error)) return;
        uploading.state = 'failed';
        uploading.error = galleryUploadError(error);
      }
    }
    if (this._mediaUploadActive !== batch) return;
    this._mediaUploadActive = null;
    if (this.galleryBatchCurrent(batch)) this.finishGalleryUploads(batch);
    else if (!this._unloaded) { this._galleryBatch = null; this.setData({ busy: false, galleryUploadSlots: [] }); }
  },
  finishGalleryUploads(batch) {
    if (batch.rows.some(row => row.state !== 'done')) {
      this.showGalleryUploadSlots(batch);
      this.setData({ busy: false });
      return;
    }
    const assets = batch.rows.map(row => row.asset);
    const media = mergeAssets(this.data.media, assets);
    // 重试后的图片仍然占最初选中的位置，上传期间填写的文字取当前值。
    const blocks = socialBlocks(this.data.blocks.concat(assets.map(asset => ({ kind: 'image', media_id: asset.media_id, caption: '' }))));
    const cover = this.data.cover_media_id || blocks.find(block => block.kind === 'image')?.media_id || '';
    this._galleryBatch = null;
    this.setData({ media, blocks, ...blockViews(blocks, media), cover_media_id: cover, galleryUploadSlots: [], busy: false, error: '', preview: null });
    if (assets.some(asset => asset.converted_from_heif)) wx.showToast({ title: 'HEIC/HEIF 图片已转为 JPG', icon: 'none' });
  },
  async uploadMediaBatch(files, pickedType) {
    if (!files || !files.length || this.data.busy) return;
    if (this.data.presentation === 'gallery') return this.queueGalleryImages(files);
    const includesVideo = String(pickedType || '') === 'video' || files.some(file => file.fileType === 'video') || this.data.presentation === 'video';
    if (includesVideo && !(this.data.context && this.data.context.video_resumable_upload)) { this.setData({ error: '当前服务尚未升级视频可续传，暂时无法上传本地视频' }); return; }
    const operationID = `media-${Date.now()}-${this._mediaUploadSequence = (this._mediaUploadSequence || 0) + 1}`;
    // 原生选择器的 success 与 onShow 顺序不固定，操作归属不能依赖页面代次。
    const uploadIdentity = { operationID, token: this._token, id: this.data.id, ownerID: this.data.owner_id, rights: this.data.rights };
    const ownsMediaUpload = () => !!this._mediaUploadActive && this._mediaUploadActive.operationID === uploadIdentity.operationID;
    const sameMediaDraft = () => ownsMediaUpload() && !this._unloaded && uploadIdentity.token === this._token && uploadIdentity.token === String(wx.getStorageSync('token') || '') && uploadIdentity.id === this.data.id && uploadIdentity.ownerID === this.data.owner_id && uploadIdentity.rights === this.data.rights;
    const releaseBusy = () => {
      if (!ownsMediaUpload()) return;
      this._mediaUploadActive = null;
      this.setData({ busy: false, mediaUploadMessage: '' });
    };
    this._mediaUploadActive = uploadIdentity;
    this.setData({ busy: true, error: '', notice: '' });
    const media = [];
    const blocks = [];
    const initialCover = this.data.cover_media_id;
    const videoNote = this.data.presentation === 'video';
    let coverMediaID = initialCover;
    let failures = 0;
    let lastError = '';
    let coverWarning = '';
    // 串行上传：并发会互相争抢 busy 状态且服务端按 owner 串行建档；中途会话失效立即停止，
    // 已成功的不回滚，失败的计数提示可重试。
    for (let position = 0; position < files.length; position += 1) {
      if (!sameMediaDraft()) { releaseBusy(); return; }
      const file = files[position];
      this.setData({ mediaUploadMessage: `正在上传 ${position + 1}/${files.length}` });
      try {
        const kind = String(pickedType || file.fileType || (this.data.presentation === 'video' ? 'video' : 'image'));
        // 单次请求保存受权原图并可选携带小尺寸预览；压缩失败由服务端按原图生成。
        const prepared = kind === 'image' && typeof wx.compressImage === 'function' ? prepareEditorImage(file.tempFilePath) : null;
        const imagePreview = prepared ? await prepared : { thumbnailPath: '', coverBase64: '' };
        if (!sameMediaDraft()) { releaseBusy(); return; }
        const asset = kind === 'video' ? await resumableVideoUpload().uploadResumableVideo({
          api,
          wx,
          file,
          accountKey: sessionAccountKey(this._token),
          ownerID: this.data.owner_id,
          rights: this.data.rights,
          isCurrent: sameMediaDraft,
          onProgress: progress => { if (sameMediaDraft()) this.setData({ videoUploadProgress: progress, videoUploadMessage: `正在上传 ${progress}%` }); },
          onPhase: message => { if (sameMediaDraft()) this.setData({ videoUploadMessage: message }); },
        }) : await api.uploadWorkbenchMedia(file.tempFilePath, kind, this.data.owner_id, this.data.rights, '', imagePreview.coverBase64);
        if (!sameMediaDraft()) { releaseBusy(); return; }
        const assetKind = asset.kind || kind;
        const filePoster = assetKind === 'video' ? file.thumbTempFilePath : '';
        media.push({ ...asset, ...(asset.converted_from_heif ? {} : { local_path: file.tempFilePath, ...(imagePreview.thumbnailPath ? { thumbnail_path: imagePreview.thumbnailPath } : {}) }), ...(filePoster ? { poster_path: filePoster } : {}) });
        if (this.data.presentation === 'gallery' && assetKind !== 'image' || this.data.presentation === 'video' && assetKind !== 'video') { failures += 1; continue; }
        if (this.data.presentation === 'video') {
          for (let index = blocks.length - 1; index >= 0; index -= 1) if (blocks[index].kind === 'video') blocks.splice(index, 1);
        }
        blocks.push({ kind: assetKind, media_id: asset.media_id, caption: '' });
        if (!coverMediaID && assetKind === 'image') coverMediaID = asset.media_id;
        if (filePoster && (!videoNote || !this.data.id && !this.data.context?.video_cover_frames)) {
          try {
            const cover = await api.uploadWorkbenchMedia(filePoster, 'image', this.data.owner_id, this.data.rights);
            if (sameMediaDraft() && cover && cover.media_id) { media.push({ ...cover, local_path: filePoster }); coverMediaID = cover.media_id; }
          } catch (error) { if (sameMediaDraft() && this.handleAuthorizationFailure(error)) return; coverWarning = '视频已上传，但自动封面生成失败，可手动选择封面'; }
        }
      } catch (error) {
        if (!sameMediaDraft()) { releaseBusy(); return; }
        if (this.handleAuthorizationFailure(error)) return;
        failures += 1;
        lastError = error && error.message || '媒体上传失败';
      }
    }
    if (!sameMediaDraft()) { releaseBusy(); return; }
    // 上传期间仍可填写正文；仅合并新增媒体，避免用旧快照覆盖刚输入的内容。
    const baseBlocks = this.data.presentation === 'video' && blocks.some(block => block.kind === 'video') ? this.data.blocks.filter(block => block.kind !== 'video') : this.data.blocks;
    const mergedBlocks = baseBlocks.concat(blocks);
    const mergedMedia = mergeAssets(this.data.media, media);
    const arranged = this.data.presentation === 'article' ? mergedBlocks : socialBlocks(mergedBlocks);
    const oldVideo = this.videoCoverSourceID();
    if (this.data.cover_media_id !== initialCover) coverMediaID = this.data.cover_media_id;
    this._mediaUploadActive = null;
    this.setData({ media: mergedMedia, blocks: arranged, postText: postText(arranged), cover_media_id: coverMediaID, ...blockViews(arranged, mergedMedia), busy: false, mediaUploadMessage: '', videoUploadProgress: failures ? this.data.videoUploadProgress : 100, videoUploadMessage: '', 'fieldErrors.video': failures ? this.data.fieldErrors.video : '', error: failures && files.length === 1 ? lastError : '', preview: null, notice: coverWarning || (failures ? `已上传 ${files.length - failures} 个，${failures} 个失败，可重试` : this.data.presentation === 'gallery' ? '' : '已上传并加入内容，请保存预览') });
    if (oldVideo !== this.videoCoverSourceID()) {
      this.resetVideoCoverFrames();
      void this.loadVideoCoverCandidates(!this.data.id && !initialCover);
    } else if (videoNote) this.updateVideoCoverPath();
    // 上传按钮在页面底部，仅顶部的错误横幅容易被视口挡住；同步 toast 保证反馈可见。
    if (failures) wx.showToast({ title: `${failures} 个媒体上传失败`, icon: 'none' });
  },
  validBlocks() {
    return this.data.blocks.filter(block => block.kind === 'image' || block.kind === 'video' || block.kind === 'list' && (block.items || []).some(Boolean) || String(block.text || '').trim());
  },
  draftInput(allowIncompleteVideo = false) {
    if (this.data.galleryUploadSlots.length) {
      this.setData({ error: '请先重试或移除未完成的图片' });
      return null;
    }
    if (this.data.videoCoverAutoLoading) { wx.showToast({ title: '正在生成候选封面', icon: 'none' }); return null; }
    if (this.data.documentReadOnly) { this.setData({ error: '文档资料保留原文件，小程序不提供在线编辑或发布' }); return null; }
    if (this.data.legacyReadOnly) { this.setData({ error: '旧格式内容仅支持查看，请前往后台编辑，避免自动转换破坏原文。' }); return null; }
    if (this.data.rights === '') { this.setData({ error: '请先确认补充素材来源' }); return null; }
    const title = String(this.data.title || '').trim(), blocks = this.validBlocks();
    if (!this.data.owner_id) { this.setData({ error: '请选择内容归属', 'fieldErrors.owner_id': '请选择内容归属', settingsExpanded: true }); if (wx.pageScrollTo) wx.pageScrollTo({ scrollTop: 0 }); return null; }
    const supported = Array.isArray(this.data.context && this.data.context.presentation_formats) && this.data.context.presentation_formats.includes(this.data.presentation);
    if (this.data.presentation !== 'video' && (!title || !blocks.length)) { this.setData({ error: '请填写标题并保留可发布内容', 'fieldErrors.title': title ? '' : '请填写标题' }); return null; }
    if (supported && this.data.presentation === 'gallery' && (!mediaBlocks(blocks, 'image').length || mediaBlocks(blocks, 'video').length || hasStructuredBlocks(blocks))) { this.setData({ error: '图集需要至少一张图片，文案请填在独立正文中' }); return null; }
    if (supported && this.data.presentation === 'video' && (mediaBlocks(blocks, 'image').length || hasStructuredBlocks(blocks) || mediaBlocks(blocks, 'video').length > 1)) { this.setData({ error: '视频内容只保留一个主视频，封面请单独选择' }); return null; }
    const missingVideo = this.data.presentation === 'video' && mediaBlocks(blocks, 'video').length !== 1;
    const incompleteVideo = this.data.presentation === 'video' && (!title || missingVideo);
    if (incompleteVideo && !allowIncompleteVideo) {
      const fieldErrors = { title: title ? '' : '请填写标题', video: missingVideo ? '请添加主视频' : '' };
      this.setData({ error: !title && missingVideo ? '请填写标题并添加主视频' : !title ? '请填写标题' : '请添加主视频', fieldErrors });
      if (wx.pageScrollTo) wx.pageScrollTo({ scrollTop: 0 });
      return null;
    }
    const hasNewVideoFields = this.data.videoLayout === 'douyin' || String(this.data.shareCopy || '').trim() || String(this.data.momentsCopy || '').trim();
    if (this.data.presentation === 'video' && hasNewVideoFields && !this.data.context.video_editor_fields) { this.setData({ error: '当前版本暂不能保存视频文案，内容已保留，请联系管理员更新' }); return null; }
    const videoFields = this.data.presentation === 'video' && this.data.context.video_editor_fields ? { videoLayout: this.data.videoLayout, shareCopy: String(this.data.shareCopy || '').trim(), momentsCopy: String(this.data.momentsCopy || '').trim() } : null;
    const body = preserveLayoutBody(this.data.layoutBody, articleBody(blocks, this.data.presentation, supported, videoFields, incompleteVideo));
    // Match the existing server document limit without truncating text in the input.
    if (Array.from(body).length > 100000) { this.setData({ error: '正文超过可保存长度，请分成多篇内容后保存。当前文字已保留。' }); return null; }
    const tags = this.data.presentation !== 'article' && this.data.galleryTags.length ? this.data.galleryTags.slice() : String(this.data.tagsText || '').split(/[\s,，]+/).map(t => t.trim()).filter(Boolean).slice(0, 10);
    return { blocks, draft: { title, body, body_format: 'article_v2', source_url: String(this.data.source_url || '').trim(), source_note: String(this.data.source_note || '').trim(), rights: this.data.rights, owner_id: this.data.owner_id, cover_media_id: this.data.cover_media_id, media_ids: this.data.layoutReadOnly ? this.data.layoutMediaIDs : mediaIDs(blocks), tags, pinned: this.data.pinned, expected_revision: this.data.revision } };
  },
  sameSaveAccount(token) {
    return !this._unloaded && !this.data.denied && !this.data.loginRequired && token === this._token && token === String(wx.getStorageSync('token') || '');
  },
  async persistDraft(input) {
    const signature = this.draftSignature();
    const pending = this.data.pendingVideoCover;
    const operation = { token: this._token, id: this.data.id, revision: this.data.revision, owner: this.data.owner_id };
    this._contentSaveActive = operation;
    const current = () => this._contentSaveActive === operation && this.sameSaveAccount(operation.token)
      && operation.id === this.data.id && operation.revision === this.data.revision && operation.owner === this.data.owner_id;
    try {
      let cover = null;
      if (pending?.video && pending.video === this.videoCoverSourceID()) {
        cover = this._uploadedVideoCover?.path === pending.path && this._uploadedVideoCover.rights === input.draft.rights
          ? this._uploadedVideoCover.asset
          : await api.uploadWorkbenchMedia(pending.path, 'image', operation.owner, input.draft.rights, pending.time === undefined ? undefined : '视频封面.jpg');
        if (!current() || this.data.pendingVideoCover?.path !== pending.path || this.data.rights !== input.draft.rights) return null;
        if (!cover?.media_id) throw new Error('封面上传失败，请重试');
        this._uploadedVideoCover = { path: pending.path, rights: input.draft.rights, asset: cover };
      }
      const draft = cover ? { ...input.draft, cover_media_id: cover.media_id } : input.draft;
      let payload = draft;
      if (!operation.id) {
        // 原创建可能已写入。保存、预览和直接发布必须使用同一份请求的原键。
        const fingerprint = JSON.stringify(draft);
        const pendingCreate = this._pendingDraftCreate;
        if (!pendingCreate || pendingCreate.token !== operation.token || pendingCreate.fingerprint !== fingerprint) {
          this._pendingDraftCreate = { token: operation.token, fingerprint, key: api.mutationKey('draft') };
        }
        payload = { ...draft, idempotency_key: this._pendingDraftCreate.key };
      }
      const saved = await api.saveContent(payload, operation.id);
      // 页面前后台切换只改变读请求代次；同账号同草稿的保存必须收尾。
      if (!current()) return null;
      this._pendingDraftCreate = null;
      const draftChanged = signature !== this.draftSignature();
      const blocks = draftChanged ? this.data.blocks : input.blocks;
      const applied = cover && this.data.pendingVideoCover?.path === pending.path && this.videoCoverSourceID() === pending.video;
      const media = applied ? mergeAssets(this.data.media, [{ ...cover, local_path: pending.path }]) : this.data.media;
      this.setData({ id: saved.content_id, revision: saved.revision, version: saved.version, status: saved.status, blocks,
        ...(applied ? { media, cover_media_id: cover.media_id, pendingVideoCover: null } : {}), ...blockViews(blocks, media) });
      this._savedSignature = JSON.stringify({ ...JSON.parse(signature), id: saved.content_id, revision: saved.revision, blocks: input.blocks,
        ...(cover ? { cover_media_id: cover.media_id, pendingVideoCover: null } : {}) });
      if (applied) {
        this._uploadedVideoCover = null;
        this.updateVideoCoverPath();
        this.pruneVideoCoverFiles();
      }
      return { ...saved, draftChanged, saveEpoch: this._epoch };
    } finally {
      if (this._contentSaveActive === operation) {
        this._contentSaveActive = null;
        if (this.sameSaveAccount(operation.token)) this.setData({ busy: false });
      }
    }
  },
  async saveDraft() {
    if (this.data.busy || this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    const input = this.draftInput(this.data.presentation === 'video');
    if (!input) return;
    const token = this._token; this.setData({ busy: true, error: '', notice: '' });
    try {
      const saved = await this.persistDraft(input);
      if (!saved || !this.sameSaveAccount(token)) return;
      this.setData({ preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, busy: false, notice: saved.draftChanged ? '当前仍有未保存修改，请再次保存' : '草稿已保存' });
    } catch (error) { if (this.sameSaveAccount(token) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '保存草稿失败' }); }
  },
  publishKey(previewToken) {
    const signature = JSON.stringify([this.data.id, this.data.revision, previewToken || this.data.preview && this.data.preview.preview_token]);
    if (signature !== this._publishSignature) { this._publishSignature = signature; this._publishKey = api.mutationKey('publish'); }
    return this._publishKey;
  },
  revokeKey(reason) {
    const signature = JSON.stringify([this.data.id, this.data.revision, reason]);
    if (signature !== this._revokeSignature) { this._revokeSignature = signature; this._revokeKey = api.mutationKey('revoke'); }
    return this._revokeKey;
  },
  async previewView(preview) {
    const content = preview.content || {};
    const assets = mergeAssets(content.media || [], content.cover || []);
    const layoutHTML = articleDocument(content)?.layout_html;
    const layoutReadOnly = typeof layoutHTML === 'string' && !!layoutHTML;
    const paths = await this.loadPrivatePaths(assets, new Set(assets.map(asset => asset.media_id)), this._epoch);
    const presentationMedia = articlePreviewMedia(paths);
    const cover = content.cover ? paths.find(asset => asset.media_id === content.cover.media_id) || null : null;
    const presentationContent = cover ? { ...content, cover: { ...(content.cover || {}), url: cover.local_path || '' } } : content;
    const layoutBlocks = layoutReadOnly ? this.editorArticleLayout(content.body, paths, 'contentedit-preview') : [];
    const presentation = contentPresentation().buildContentPresentation(presentationContent, presentationMedia, wx.getWindowInfo ? wx.getWindowInfo() : { windowWidth: this.editorWidth() + 64 }, { prefix: 'contentedit-preview' });
    return {
      blocks: decorateBlocks(initialBlocks(content, contentPresentation().inferContentPresentation(content)), paths),
      cover,
      layoutReadOnly,
      layoutBlocks,
      layoutMedia: layoutReadOnly ? paths : [],
      presentation,
      errors: presentationErrors(presentation, presentationMedia),
    };
  },
  async retryArticlePlayback(event) {
    const dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    const mediaID = String(dataset.mediaId || '');
    const editor = dataset.editor === true || dataset.editor === 'true';
    const preview = this.data.preview;
    const media = editor ? this.data.media : this._previewLayoutMedia;
    if (!mediaID || this.data.busy || !this.sameSaveAccount(this._token)) return;
    if (editor ? !this.data.layoutReadOnly || !(this.data.layoutMediaIDs || []).includes(mediaID) : !preview || !this.data.previewLayoutReadOnly) return;
    const asset = (media || []).find(item => item.media_id === mediaID && item.kind === 'video');
    if (!asset) return;
    const epoch = this._epoch;
    this.setData({ busy: true });
    const updated = await this.loadArticlePlayback(asset, epoch);
    if (!this.current(epoch) || this._unloaded) return;
    try {
      if (editor) {
        const media = this.data.media.map(item => item.media_id === mediaID ? { ...item, ...updated } : item);
        const presentationMediaErrors = { ...this.data.presentationMediaErrors };
        if (!updated.preview_error && dataset.errorKey) delete presentationMediaErrors[dataset.errorKey];
        this.setData({ media, layoutBlocks: this.editorArticleLayout(this.data.layoutBody, media), presentationMediaErrors });
      } else if (this.data.preview === preview && this._previewLayoutMedia) {
        this._previewLayoutMedia = this._previewLayoutMedia.map(item => item.media_id === mediaID ? { ...item, ...updated } : item);
        const previewLayoutBlocks = this.editorArticleLayout(preview.content.body, this._previewLayoutMedia, 'contentedit-preview');
        this.setData({ previewLayoutBlocks });
        this.rebuildPreviewPresentation(articlePreviewMedia(this._previewLayoutMedia), this.data.presentationView?.galleryIndex);
      }
      if (updated.preview_error) wx.showToast({ title: updated.preview_error, icon: 'none' });
    } finally { this.setData({ busy: false }); }
  },
  async retryPreviewMedia(event) {
    const mediaID = String(event.currentTarget.dataset.mediaId || '');
    if (!mediaID || this.data.busy) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '' });
    try {
      const localPath = await api.downloadWorkbenchMedia(mediaID);
      if (!this.current(epoch)) return;
      const previewBlocks = this.data.previewBlocks.map(block => block.media_id === mediaID ? { ...block, asset: { ...(block.asset || {}), local_path: localPath, preview_error: '' } } : block);
      const previewCover = this.data.previewCover && this.data.previewCover.media_id === mediaID ? { ...this.data.previewCover, local_path: localPath, preview_error: '' } : this.data.previewCover;
      const previewMedia = mergeAssets(previewBlocks.map(block => block.asset).filter(Boolean), previewCover || []).map(asset => ({ ...asset, url: asset.local_path || '' }));
      const previewContent = this.data.preview && this.data.preview.content || {};
      const presentationContent = previewCover ? { ...previewContent, cover: { ...(previewContent.cover || {}), url: previewCover.local_path || '' } } : previewContent;
      const presentationView = this.data.preview ? contentPresentation().buildContentPresentation(presentationContent, previewMedia, wx.getWindowInfo ? wx.getWindowInfo() : { windowWidth: this.editorWidth() + 64 }, { prefix: 'contentedit-preview', galleryIndex: this.data.presentationView && this.data.presentationView.galleryIndex || 0, descriptionExpanded: !!(this.data.presentationView && this.data.presentationView.descriptionExpanded) }) : this.data.presentationView;
      this.setData({ previewBlocks, previewCover, presentationView, presentationMediaErrors: presentationErrors(presentationView, previewMedia), busy: false });
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '预览媒体重试失败' }); }
  },
  async saveAndPreview() {
    if (this.data.busy || this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    if (this.data.videoOptionsPanel) this.closeVideoOptions();
    const input = this.draftInput();
    if (!input) return;
    let epoch = this._epoch; const token = this._token; this.setData({ busy: true, error: '', notice: '', preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, videoStarted: {} });
    try {
      const saved = await this.persistDraft(input, epoch);
      if (!saved || !this.sameSaveAccount(token)) return;
      epoch = saved.saveEpoch;
      this.setData({ busy: true });
      if (saved.draftChanged) { this.setData({ busy: false, notice: '当前仍有未保存修改，请再次保存并预览' }); return; }
      const signature = this.draftSignature();
      const preview = await api.previewContent(saved.content_id, saved.revision);
      if (!this.current(epoch)) return;
      const view = await this.previewView(preview);
      if (!this.current(epoch)) return;
      if (signature !== this.draftSignature()) { this.setData({ busy: false, notice: '当前仍有未保存修改，请再次保存并预览' }); return; }
      this._previewLayoutMedia = view.layoutMedia;
      this.setData({ preview, previewBlocks: view.blocks, previewCover: view.cover, previewLayoutReadOnly: view.layoutReadOnly, previewLayoutBlocks: view.layoutBlocks, presentationView: view.presentation, presentationMediaErrors: view.errors, busy: false, notice: '' });
    } catch (error) { if (this.sameSaveAccount(token) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '保存预览失败' }); }
  },
  async publish() {
    if (this.data.busy || this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    // 视频缺封面时合集瀑布流、分享卡片和素材列表都会退化成灰块占位（机型取不到首帧时上传链路是静默的），发布前必须补上。
    if (this.data.presentation === 'video' && !this.data.cover_media_id) {
      const message = this.data.pendingVideoCover ? '封面已选择，请保存后发布' : '发布前请先为视频选择封面';
      this.setData({ error: message, fieldErrors: { ...this.data.fieldErrors, video: message } });
      return;
    }
    const checkpoint = this._directPublishCheckpoint;
    const reusableCheckpoint = checkpoint && checkpoint.token === this._token && checkpoint.id === this.data.id && checkpoint.revision === this.data.revision && checkpoint.signature === this.draftSignature();
    const input = this.data.preview || reusableCheckpoint ? null : this.draftInput();
    if (!this.data.preview && !reusableCheckpoint && !input) return;
    const operation = { token: this._token, id: this.data.id, revision: this.data.revision, signature: this.draftSignature() };
    this._contentPublishActive = operation;
    const sameTarget = () => this._contentPublishActive === operation && !this._unloaded && operation.token === this._token && operation.token === String(wx.getStorageSync('token') || '') && operation.id === this.data.id && operation.revision === this.data.revision;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      let preview = this.data.preview || (reusableCheckpoint ? { preview_token: checkpoint.previewToken } : null);
      if (!preview && input) {
        const saved = await this.persistDraft(input);
        if (!saved || !this.sameSaveAccount(operation.token)) return;
        operation.id = saved.content_id;
        operation.revision = saved.revision;
        operation.signature = this.draftSignature();
        this.setData({ busy: true });
        if (saved.draftChanged) { this._contentPublishActive = null; this.setData({ busy: false, notice: '当前仍有未保存修改，请再次发布' }); return; }
        const signature = this.draftSignature();
        preview = await api.previewContent(saved.content_id, saved.revision);
        if (!sameTarget()) return;
        if (signature !== this.draftSignature()) { this._contentPublishActive = null; this.setData({ busy: false, notice: '当前仍有未保存修改，请再次发布' }); return; }
      }
      const previewToken = String(preview && preview.preview_token || '');
      if (!previewToken) throw new Error('发布校验未完成，请重试');
      if (!this.data.preview) this._directPublishCheckpoint = { token: operation.token, id: operation.id, revision: operation.revision, signature: operation.signature, previewToken };
      const result = await api.publishContent(this.data.id, this.data.revision, previewToken, this.publishKey(previewToken));
      if (!sameTarget()) return;
      this._contentPublishActive = null;
      this._directPublishCheckpoint = null;
      this._publishSignature = ''; this._publishKey = '';
      const publishedRevision = result.content.revision;
      const publishedSignature = JSON.stringify({ ...JSON.parse(operation.signature), id: result.content.content_id || operation.id, revision: publishedRevision });
      this.setData({ revision: publishedRevision, version: result.content.version, status: result.content.status, preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, busy: false });
      this._savedSignature = publishedSignature;
      const hasNewEdits = publishedSignature !== this.draftSignature();
      this.setData({ notice: hasNewEdits ? '请求时的版本已发布，当前仍有未保存修改' : '已发布，正在打开作品页分享。' });
      if (!hasNewEdits) setTimeout(() => { if (this.sameSaveAccount(operation.token) && this.data.revision === publishedRevision) this.openPublished(); }, 600);
    } catch (error) {
      if (!sameTarget()) return;
      if (this.handleAuthorizationFailure(error)) return;
      this._contentPublishActive = null;
      const invalidCheckpoint = error && (error.statusCode === 409 || error.statusCode === 401 || error.statusCode === 403);
      if (invalidCheckpoint) { this._directPublishCheckpoint = null; this._publishSignature = ''; this._publishKey = ''; }
      this.setData({
        ...(invalidCheckpoint ? { preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false } : {}),
        busy: false,
        error: error && error.statusCode === 409 ? '内容已变化或发布校验已过期，请重新发布' : error.message || '发布失败，可重试',
      });
    }
  },
  openImage(event) {
    const dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    const mediaID = String(event && event.detail && event.detail.mediaId || dataset.mediaId || '');
    const view = this.data.presentationView || {};
    if (this.data.preview && view.kind === 'gallery') {
      // 页内预览沿用各图片引用的事件标识定位；A/B/A 重复引用从点击的位置打开。
      const occurrence = view.media.findIndex(item => item.media_id === mediaID && item.errorKey === dataset.errorKey);
      const index = occurrence >= 0 ? occurrence : view.media.findIndex(item => item.media_id === mediaID);
      return this.openGalleryPreview(view.media.map(item => ({ mediaID: item.media_id, path: item.url })), index);
    }
    const images = [];
    const seen = new Set();
    const collectImage = item => {
      if (!item || item.kind !== 'image' || !item.media_id || seen.has(item.media_id)) return;
      seen.add(item.media_id);
      images.push(item);
    };
    // view.media 已按正文顺序展开原生前景图和视频；blocks 只兜底旧调用遗漏的图片。
    (view.media || []).forEach(collectImage);
    (view.blocks || []).forEach(collectImage);
    const index = images.findIndex(item => item.media_id === mediaID);
    const currentItem = index >= 0 ? images[index] : null;
    const current = String(dataset.url || currentItem && currentItem.url || '');
    if (!currentItem) { if (current) wx.previewImage({ current, urls: [current] }); return; }
    // 草稿完整且每张图都有可用 URL 时，继续使用原生多图预览。
    if (images.every(item => item.url)) {
      wx.previewImage({ current, urls: images.map(item => item.url) });
      return;
    }
    // dataset.url 可能来自需附凭据的预览接口，只把正文图已有的可用路径登记为图库原图。
    return this.openGalleryPreview(images.map(item => ({ mediaID: item.media_id, path: item.url })), index);
  },
  presentationAuthorAvatarError(event) {
    const failedAvatar = String(event && event.currentTarget && event.currentTarget.dataset.avatar || '');
    const author = this.data.presentationView && this.data.presentationView.author;
    if (!failedAvatar || !author || author.avatar !== failedAvatar) return;
    this.setData({ 'presentationView.author.avatar': '' });
  },
  mediaError(event) {
    const key = String(event.currentTarget.dataset.errorKey || event.currentTarget.dataset.mediaId || '');
    if (key) this.setData({ presentationMediaErrors: { ...this.data.presentationMediaErrors, [key]: '媒体加载失败' } });
  },
  retryMedia(event) {
    const mediaID = String(event.currentTarget.dataset.mediaId || event.currentTarget.dataset.errorKey || '');
    if (this.data.previewLayoutReadOnly && (this._previewLayoutMedia || []).some(asset => asset.kind === 'video' && asset.media_id === mediaID)) {
      return this.retryArticlePlayback(event);
    }
    if (mediaID) return this.retryPreviewMedia({ currentTarget: { dataset: { mediaId: mediaID } } });
  },
  rebuildPreviewPresentation(sourceMedia, galleryIndex, updates = {}) {
    if (!this.data.preview || !this.data.presentationView) return;
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : { windowWidth: this.editorWidth() + 64 };
    const previewContent = this.data.preview.content || {};
    const presentationContent = this.data.presentationView.poster ? { ...previewContent, cover: { ...(previewContent.cover || {}), url: this.data.presentationView.poster } } : previewContent;
    const media = this.data.previewLayoutReadOnly ? mergeAssets(articlePreviewMedia(this._previewLayoutMedia || []), sourceMedia) : sourceMedia;
    const presentationView = contentPresentation().buildContentPresentation(presentationContent, media, windowInfo, { prefix: 'contentedit-preview', galleryIndex, descriptionExpanded: !!this.data.presentationView.descriptionExpanded });
    this.setData({ ...updates, presentationView, presentationMediaErrors: { ...updates.presentationMediaErrors, ...presentationErrors(presentationView, media) } });
  },
  onContentGalleryChange(event) {
    if (!this.data.presentationView) return;
    const galleryIndex = Number(event.detail.current) || 0;
    if (galleryIndex === this.data.presentationView.galleryIndex) return;
    this.rebuildPreviewPresentation(presentationSourceMedia(this.data.presentationView), galleryIndex);
  },
  onContentVideoMetadata(event) {
    const detail = event && event.detail || {};
    const width = Number(detail.width || detail.videoWidth || 0), height = Number(detail.height || detail.videoHeight || 0);
    const mediaID = String(event && event.currentTarget && event.currentTarget.dataset.mediaId || '');
    if (!mediaID || width <= 0 || height <= 0) return;
    if (event.currentTarget.dataset.editor) {
      let changed = false;
      const media = (this.data.media || []).map(asset => {
        if (asset.media_id !== mediaID || Number(asset.width) === width && Number(asset.height) === height) return asset;
        changed = true;
        return { ...asset, width, height };
      });
      if (!changed) return;
      const layout = this.data.layoutReadOnly && this.data.layoutBody ? { layoutBlocks: this.editorArticleLayout(this.data.layoutBody, media) } : {};
      this.setData({ media, ...blockViews(this.data.blocks, media), ...layout });
      return;
    }
    if (!this.data.preview || !this.data.presentationView) return;
    const sourceMedia = presentationSourceMedia(this.data.presentationView);
    const currentAsset = sourceMedia.find(asset => asset.media_id === mediaID);
    if (!currentAsset || Number(currentAsset.width) === width && Number(currentAsset.height) === height) return;
    const updatedMedia = sourceMedia.map(asset => asset.media_id === mediaID ? { ...asset, width, height } : asset);
    this.rebuildPreviewPresentation(updatedMedia, this.data.presentationView.galleryIndex || 0);
  },
  playContentVideo(event) {
    const { domId, playerKey } = event?.currentTarget?.dataset || {};
    if (!domId || !playerKey) return;
    this.setData({ videoStarted: { ...this.data.videoStarted, [playerKey]: true } }, () => this.selectComponent('#' + domId)?.play());
  },
  videoState(event) { const key = String(event && event.currentTarget && (event.currentTarget.dataset.playerKey || event.currentTarget.dataset.mediaId) || ''); if (event && event.type === 'play' && key && !this.data.videoStarted[key]) this.setData({ videoStarted: { ...this.data.videoStarted, [key]: true } }); if (event && event.type === 'error') { const videoStarted = { ...this.data.videoStarted }; delete videoStarted[key]; this.setData({ videoStarted }); this.mediaError(event); } },
  videoProgress() {},
  videoRate() {},
  videoFullscreen() {},
  openPublished() {
    if (!this.data.id || this.data.status !== 'published' || this.data.version < 1) return;
    if (this._savedSignature && this._savedSignature !== this.draftSignature()) { wx.showToast({ title: '当前修改尚未发布，请先保存并发布', icon: 'none' }); return; }
    wx.navigateTo({ url: '/pages/contentreader/contentreader?content_id=' + encodeURIComponent(this.data.id) + '&content_version=' + encodeURIComponent(String(this.data.version)) });
  },
  revoke() {
    if (!this.data.id || this.data.version < 1 || this.data.busy || this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    const epoch = this._epoch;
    wx.showModal({ title: '撤回内容', content: '撤回后旧分享入口将不能继续阅读，请填写原因。', editable: true, placeholderText: '撤回原因', success: result => { if (this.current(epoch) && result.confirm && String(result.content || '').trim()) this.revokeContent(String(result.content).trim()); } });
  },
  async revokeContent(reason) {
    if (this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    const epoch = this._epoch; this.setData({ busy: true, videoOptionsPanel: '', error: '' });
    try { const content = await api.revokeContent(this.data.id, this.data.revision, reason, this.revokeKey(reason)); if (this.current(epoch)) { this._revokeSignature = ''; this._revokeKey = ''; this.setData({ revision: content.revision, status: content.status, preview: null, previewBlocks: [], previewCover: null, previewLayoutBlocks: [], previewLayoutReadOnly: false, busy: false, notice: '已撤回' }); } }
    catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '撤回失败' }); }
  },
  deleteDraft() {
    if (!this.data.id || this.data.status !== 'draft' || this.data.version !== 0 || this.data.busy || this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    const epoch = this._epoch;
    wx.showModal({ title: '删除草稿', content: '只删除这份从未发布的草稿，不会撤回已发布内容，也不会删除原媒体文件。', confirmText: '删除草稿', confirmColor: '#a12622', success: result => {
      if (this.current(epoch) && result.confirm) this.deleteDraftConfirmed();
    } });
  },
  async deleteDraftConfirmed() {
    if (this.data.aiInlineStreaming || this.blockInlineAIConflict()) return;
    const epoch = this._epoch; this.setData({ busy: true, videoOptionsPanel: '', error: '' });
    try {
      const deleted = await api.deleteContentDraft(this.data.id, this.data.revision);
      if (!this.current(epoch)) return;
      this.setData({ deleted: true, status: deleted.status, revision: deleted.revision, busy: false, notice: '草稿已删除，原媒体资料仍保留' });
      this.backToWorkbench();
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '删除草稿失败' }); }
  },
  backToWorkbench() {
    const epoch = this._epoch;
    wx.redirectTo({ url: '/pages/contentworkbench/contentworkbench', fail: () => { if (this.current(epoch)) this.setData({ error: '草稿已删除，请手动返回内容工作台' }); } });
  },
});
