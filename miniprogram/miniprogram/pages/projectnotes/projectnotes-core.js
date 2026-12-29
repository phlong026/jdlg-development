// @ts-nocheck
'use strict';
const api = require('../../utils/phase3-api');
const { renderArticleDocument } = require('../../utils/article-document');
const { textBlock, editableBlocks, articleBody, meaningfulBlocks, canonicalNotesEqual, canonicalNoteSignature } = require('../../utils/article-editor');
const { fitNoteMedia, fitNoteBlocks, groupNoteImages, noteVideoMetadata, portraitVideo } = require('../../utils/project-note-media');
const { buildContentPresentation, galleryChangePatch } = require('../../utils/content-presentation');
const { buildProjectNoteMenu, noteReadableText } = require('../../utils/project-note-actions');
const { pickProjectNoteUpload } = require('../../utils/project-note-upload-picker');
const { noteLayoutOf, layoutDocument, noteDescription, layoutSendBlocked, layoutMediaIds, layoutCoverId, layoutMedia, galleryImages, layoutVideo } = require('../../utils/project-note-layout');
const galleryStrip = require('../../utils/gallery-strip');
const { startAIStream } = require('../../utils/ai-stream');
const { ANTI_FABRICATION_CLAUSE, noteWritingPrompt } = require('../../utils/writing-policy');

const versionHistoryTypes = ['feedbacks', 'resolutions', 'confirmations'];

const blankProtected = () => ({
  authorization: null, authorizationLoading: false, authorizationDenied: false,
  pageView: 'list', noteOpenID: '', navigationTitle: '我的项目', projectSettingsOpen: false, projectManagementOpen: false, projectLoadFailed: false,
  projectKeyword: '', projectVisibleCount: 0, projectCursor: '', projectTotal: null, projectListLoading: false, projectListError: '', projectStatus: '', projectStatusIndex: 0,
  projectStatusChoices: [{ key: '', label: '全部状态' }, { key: 'initial', label: '初步方案' }, { key: 'revising', label: '修改中' }, { key: 'confirmed', label: '已确认' }, { key: 'archived', label: '已归档' }], packageDeliveryCount: null, pendingFeedbackCount: null, activeMemberCount: null,
  customerRef: '', customerName: '', customerPickerOpen: false, projectCustomers: [], customerKeyword: '', customerCursor: '', customerAsOf: '', customerShareCursor: '', customerWindowNext: '', customerLoading: false, customerError: '',
  historyType: 'versions', historyIndex: 0, historyItems: [], historyPage: 0, historyCursors: [''], historyNextCursor: '', historyLoaded: false, historyLoading: false,
  shareManagementMode: false, selectedShareVersion: null, versionShareRows: [], versionSharesCursor: '', versionSharesLoaded: false, versionSharesLoading: false, versionSharesError: '',
  projectEdit: {}, projectStatusLabel: '', notes: [], noteIndex: 0, versionChoices: [], selectedFeedback: null,
  projects: [], owners: [], ownerChoices: [], ownerIndex: 0, ownerID: '', projectName: '', projectNameTitleLimited: false, projectCreatePending: false, crmID: '', selectedProject: null,
  members: [], activeMembers: [], joinRequests: [], memberInvitations: [], requestsLoading: false,
  workbenchCanManage: false,
  memberRows: [], memberKeyword: '', memberCursor: '', memberLoaded: false, memberLoading: false, memberError: '',
  memberInvitation: null, memberInvitationPath: '',
  note: null, noteLayout: 'legacy', noteCreateSheetOpen: false, newProjectNote: false,
  noteTitle: '', noteBody: '', noteBlocks: [], noteStructuredEdited: false, noteDirty: false, noteBodyFocused: false, bodyReadOnly: false, editableNoteTexts: [], noteMedia: [], noteMediaUploading: [], noteVideoPreview: null, frozenVersion: null, activeShare: null, noteSendReady: false,
  noteImageCaptionID: '', noteSendBlocked: '',
  noteMenuOpen: false, noteMenu: [], noteActionBusy: false,
  feedbacks: [], confirmations: [], versionActivityError: '', versionActivityMore: false, historyVersionID: '', feedbackID: '', feedbackReply: '', truncationNotice: '', historyNotice: '',
  historyMode: false, versionView: null, versionBlocks: [], versionMedia: [], versionMediaContext: '', versionMediaActions: [],
  editorMode: 'edit', previewLoading: false, previewError: '', previewBodyFormat: 'plain', previewBody: '', previewBlocks: [], previewMedia: [], previewDocuments: [], keyboardHeight: 0,
  previewPresentation: null, previewMediaErrors: {}, previewVideoStarted: {},
  previewMediaGroups: [], versionMediaGroups: [], galleryPositions: {}, mediaUploadFailures: [], mediaFailureSummary: '', mediaRetryLabel: '',
  mediaPermissionDenied: false, aiPanelOpen: false, aiPanelStreaming: false, aiPanelText: '', aiPanelPrompt: '', aiPanelError: '', aiPanelNotice: '',
});
function editableNoteTexts(note) {
  if (!note || note.body_format !== 'article_v2') return [];
  let doc;
  try { doc = JSON.parse(note.body); } catch (_) { return []; }
  if (doc?.schema !== 1 || doc.layout_html || !Array.isArray(doc.blocks)) return [];
  const rows = [];
  for (const [index, block] of doc.blocks.entries()) {
    if (block && ['paragraph', 'heading', 'quote'].includes(block.kind) && typeof block.text === 'string') {
      rows.push({ index, text: block.text });
    }
  }
  if (!rows.length) rows.push({ index: doc.blocks.length, text: '' });
  return rows;
}

const value = event => String(event.detail && event.detail.value || '').trim();
const projectAggregateCount = count => typeof count === 'number' && Number.isSafeInteger(count) && count >= 0 ? count : null;
const projectCountState = result => ({
  packageDeliveryCount: projectAggregateCount(result && result.package_delivery_count),
  pendingFeedbackCount: projectAggregateCount(result && result.unresolved_feedback_count),
  activeMemberCount: projectAggregateCount(result && result.active_member_count),
});
const projectOwnerState = context => {
  const owners = context.owners || [];
  const choices = Array.isArray(context.owner_choices) ? context.owner_choices : [];
  const ownerChoices = owners.map((ownerID, index) => {
    const choice = choices.find(item => item && item.owner_id === ownerID);
    return { owner_id: ownerID, display_name: choice && choice.display_name || (owners.length === 1 ? '当前账号' : `项目归属 ${index + 1}`) };
  });
  return { owners, ownerChoices, ownerID: owners[0] || '', ownerIndex: 0 };
};
const filteredProjectState = (projects, keyword) => {
  const query = String(keyword || '').trim().toLowerCase();
  const rows = (projects || []).map(project => Object.assign({}, project, {
    search_visible: !query || [project.name, project.location, project.style].some(text => String(text || '').toLowerCase().includes(query)),
  }));
  return { projects: rows, projectVisibleCount: rows.filter(project => project.search_visible).length };
};
const mediaID = item => String(item && (item.media_id || item.id || item.asset && item.asset.media_id) || '');
const noteContentSignature = draft => {
  const copy = Object.assign({}, draft);
  delete copy.expected_revision;
  delete copy.operation_id;
  return JSON.stringify(copy);
};
const savedNoteDraft = note => ({ title: note.title || '', body: note.body || '', body_format: note.body_format || 'plain', cover_media_id: note.cover_media_id || '', media_ids: (note.media_ids || []).slice(), expected_revision: note.revision || 0 });
const noteSavedMatchesSubmission = (saved, payload) => canonicalNotesEqual(saved, payload);
const canonicalSavedMedia = (saved, media) => {
  const byID = new Map((media || []).map(item => [mediaID(item), item]));
  const coverID = String(saved.cover_media_id || '');
  const orderedIDs = [...new Set([...(saved.media_ids || []).filter(Boolean), coverID].filter(Boolean))];
  return orderedIDs.map(id => byID.get(id) || { media_id: id, kind: id === coverID ? 'image' : 'private' });
};
const canonicalSavedBlocks = (saved, media, submission) => {
  if (saved.body_format === 'article_v2') {
    const blocks = editableBlocks(saved);
    return decorateNoteBlocks(Array.isArray(blocks) ? blocks : [], media);
  }
  if (submission && submission.noteStructuredEdited) return decorateNoteBlocks([textBlock(saved.body || '')], media);
  return decorateNoteBlocks(submission && submission.noteBlocks || [], media);
};
const canonicalSavedFormState = (attempt, saved) => {
  const media = canonicalSavedMedia(saved, attempt.media);
  const blocks = canonicalSavedBlocks(saved, media, attempt);
  const receiptNormalized = !canonicalNotesEqual(saved, attempt.payload);
  return {
    ...attempt.noteFormState,
    noteTitle: saved.title,
    noteBody: saved.body,
    noteBlocks: blocks.map(block => ({ ...block, ...(Array.isArray(block.items) ? { items: block.items.slice() } : {}) })),
    noteStructuredEdited: saved.body_format === 'article_v2' ? Array.isArray(editableBlocks(saved)) : !!attempt.noteStructuredEdited,
    noteSendReady: false,
    noteMedia: media,
    noteCoverRemoved: receiptNormalized ? false : !!attempt.noteFormState.noteCoverRemoved,
    noteNewCoverID: receiptNormalized ? '' : attempt.noteFormState.noteNewCoverID || '',
  };
};
const submittableArticleBlocks = blocks => {
  const output = [];
  (blocks || []).forEach(block => {
    if (block.kind === 'image' || block.kind === 'video') { output.push(block); return; }
    if (block.kind === 'list') {
      const items = (block.items || []).map(item => String(item || '').trim()).filter(Boolean);
      if (items.length) output.push(Object.assign({}, block, { items }));
      return;
    }
    if (String(block.text || '').trim()) output.push(block);
  });
  return output;
};
const projectArticleBody = blocks => meaningfulBlocks(blocks) ? articleBody(submittableArticleBlocks(blocks)) : '';
const NOTE_BLOCK_BYTE_LIMITS = { heading: 500, paragraph: 100000, quote: 10000, 'list-item': 2000 };
const utf8ByteLength = value => {
  let bytes = 0;
  for (const character of String(value)) {
    const codePoint = character.codePointAt(0);
    bytes += codePoint < 0x80 ? 1 : codePoint < 0x800 ? 2 : codePoint < 0x10000 ? 3 : 4;
  }
  return bytes;
};
const characterByteLength = character => {
  const codePoint = character.codePointAt(0);
  return codePoint < 0x80 ? 1 : codePoint < 0x800 ? 2 : codePoint < 0x10000 ? 3 : 4;
};
const truncateUtf8Text = (value, byteLimit) => {
  let output = '';
  let bytes = 0;
  for (const character of String(value)) {
    const size = characterByteLength(character);
    if (bytes + size > byteLimit) break;
    output += character;
    bytes += size;
  }
  return output;
};
const limitNoteBlockText = (kind, value) => {
  const byteLimit = NOTE_BLOCK_BYTE_LIMITS[kind];
  const nextValue = truncateUtf8Text(value, byteLimit);
  const labels = { heading: '小标题', paragraph: '段落', quote: '引用内容', 'list-item': '列表条目' };
  return {
    text: nextValue,
    message: nextValue === String(value) ? '' : `${labels[kind]}最多 ${byteLimit} 字节，已自动截断。`,
  };
};
const projectSnapshotSignature = project => JSON.stringify({
  name: String(project && project.name || ''), location: String(project && project.location || ''),
  building_area: Number(project && project.building_area || 0), floors: Number(project && project.floors || 0),
  style: String(project && project.style || ''),
});
// Match the server's UTF-16 length contract and WeUI maxlength (.length).
// Keep this explicit even when native input maxlength already limits typing:
// restored/imported values and multi-code-point emoji follow the same rule.
const projectMetadataError = form => {
  if (!String(form.name || '').trim()) return '请填写项目名称';
  for (const [field, limit, label] of [['name', 100, '项目名称'], ['location', 200, '项目地点'], ['style', 100, '建筑风格']]) {
    if (String(form[field] || '').trim().length > limit) return `${label}最多${limit}个字符`;
  }
  return '';
};
// 分享入口凭证只在本机保存（服务端只存 token 哈希），用于同一设备重进页面后继续预览/复制。
const SHARE_TOKEN_CACHE_KEY = 'project_note_share_tokens_v1';
const shareTokenCache = () => {
  try { const value = wx.getStorageSync(SHARE_TOKEN_CACHE_KEY); return value && typeof value === 'object' ? value : {}; } catch (_) { return {}; }
};
const rememberShareToken = share => {
  if (!share || !share.share_id || !share.share_token) return;
  try { const cache = shareTokenCache(); cache[share.share_id] = { token: String(share.share_token), saved_at: Date.now() }; wx.setStorageSync(SHARE_TOKEN_CACHE_KEY, cache); } catch (_) {}
};
const cachedShareToken = shareID => {
  if (!shareID) return '';
  const entry = shareTokenCache()[shareID];
  return entry && typeof entry.token === 'string' ? entry.token : '';
};
const forgetShareToken = shareID => {
  if (!shareID) return;
  try { const cache = shareTokenCache(); delete cache[shareID]; wx.setStorageSync(SHARE_TOKEN_CACHE_KEY, cache); } catch (_) {}
};
const assetOf = item => item && item.asset ? item.asset : item;
const NOTE_ROW_PREVIEW_LIMIT = 6;
const NOTE_ROW_PREVIEW_WORKERS = 2;
const PROJECT_LIST_PREVIEW_LIMIT = 6;
const PROJECT_LIST_PREVIEW_WORKERS = 2;
const PROJECT_LIST_OBSERVER_FALLBACK_MS = 350;
const PROJECT_PAGE_SIZE = 30;
// 打开项目会用空白状态重置页面，只保留这里列出的列表级字段；「可管理」与项目归属来自同一次工作台上下文，要一起留到项目里。
const projectListFields = ['authorization', 'authorizationLoading', 'authorizationDenied', 'projects', 'projectKeyword', 'projectVisibleCount', 'projectCursor', 'projectTotal', 'projectListError', 'projectStatus', 'projectStatusIndex', 'owners', 'ownerChoices', 'ownerID', 'ownerIndex', 'workbenchCanManage'];
const projectListState = data => {
  const state = {};
  for (const key of projectListFields) state[key] = data[key];
  return state;
};
const noteRowPreviewAsset = note => {
  const assets = (note && note.media || []).map(assetOf).filter(Boolean);
  const coverID = String(note && note.cover_media_id || '');
  return assets.find(item => item.kind === 'image' && mediaID(item) === coverID)
    || assets.find(item => item.kind === 'image') || null;
};
// T2.4 客户端预检：与服务端边界对齐（P4：图 20 MiB / 视频 500 MiB / 累计 50 项）。
const NOTE_MEDIA_IMAGE_LIMIT = 20 * 1024 * 1024;
const NOTE_MEDIA_DOCUMENT_LIMIT = 20 * 1024 * 1024;
const NOTE_MEDIA_VIDEO_LIMIT = 500 * 1024 * 1024;
const NOTE_MEDIA_TOTAL_LIMIT = 50;
const formatMegabytes = bytes => (Number(bytes) / 1024 / 1024).toFixed(1);
// D1：后台完成的上传素材持久化，重启后仍能补回到原归属草稿（7 天过期，按 owner 隔离）。
const PENDING_MEDIA_KEY = 'project_note_pending_media_v1';
const PENDING_MEDIA_TTL_MS = 7 * 86400000;
const readPendingMediaStore = () => {
  try {
    const raw = wx.getStorageSync(PENDING_MEDIA_KEY);
    if (!raw || typeof raw !== 'object') return {};
    const store = {}, now = Date.now();
    for (const owner of Object.keys(raw)) {
      const entry = raw[owner];
      if (!entry || !Array.isArray(entry.assets) || !entry.at) continue;
      if (now - Number(entry.at) > PENDING_MEDIA_TTL_MS || !entry.assets.length) continue;
      store[owner] = entry.assets;
    }
    return store;
  } catch (_) { return {}; }
};
const writePendingMediaStore = store => {
  try {
    const raw = {};
    for (const owner of Object.keys(store || {})) if (store[owner] && store[owner].length) raw[owner] = { at: Date.now(), assets: store[owner] };
    if (Object.keys(raw).length) wx.setStorageSync(PENDING_MEDIA_KEY, raw);
    else wx.removeStorageSync(PENDING_MEDIA_KEY);
  } catch (_) { /* 存储不可用时仅保留内存态 */ }
};
// T3.1：本地文件仍可读时才复用，失效则单项重下。
const localFileUsable = filePath => {
  const file = String(filePath || '');
  if (!file) return false;
  try {
    const fs = typeof wx.getFileSystemManager === 'function' ? wx.getFileSystemManager() : null;
    if (!fs || typeof fs.accessSync !== 'function') return true;
    fs.accessSync(file);
    return true;
  } catch (_) { return false; }
};
// 只有 media_id 的私有素材：下载后按临时文件扩展名恢复类型，无法识别则保持占位。
const inferNoteMediaKind = (filePath, fallback) => {
  const path = String(filePath || '');
  if (/\.(jpe?g|png|gif|webp|bmp)$/i.test(path)) return 'image';
  if (/\.(mp4|mov|m4v|avi|mkv)$/i.test(path)) return 'video';
  return fallback;
};
// 上传前预检：返回第一条拒绝原因；未超限返回空串。超限不得发起任何上传请求。
const noteMediaPrecheck = (existing, files) => {
  if (existing.length + files.length > NOTE_MEDIA_TOTAL_LIMIT) return `每个笔记最多 ${NOTE_MEDIA_TOTAL_LIMIT} 项素材，当前已有 ${existing.length} 项。`;
  for (const file of files) {
    const declared = String(file && file.fileType || '');
    const filePath = String(file && (file.tempFilePath || file.path) || '');
    const extensionOf = value => (String(value || '').toLowerCase().match(/\.([a-z0-9]+)$/) || [])[1] || '';
    const nameExtension = extensionOf(file && file.name);
    let kind;
    if (file && file.entry === 'image') {
      if (declared.toLowerCase() !== 'image') return '请选择 JPG、PNG、WebP 或 GIF 图片。';
      if (!['jpg', 'jpeg', 'png', 'webp', 'gif'].includes(nameExtension)) return '请选择 JPG、PNG、WebP 或 GIF 图片。';
      kind = 'image';
    } else if (file && file.entry === 'video') {
      if (declared.toLowerCase() !== 'video') return '视频仅支持 MP4，MOV 及其他格式请先转换。';
      if (nameExtension !== 'mp4') return '视频仅支持 MP4，MOV 及其他格式请先转换。';
      kind = 'video';
    } else if (file && file.entry === 'file') {
      if (!['file', 'pdf', 'docx', 'pptx', 'document'].includes(declared.toLowerCase())) return '请选择 PDF、无宏 DOCX 或无宏 PPTX 文件。';
      if (!['pdf', 'docx', 'pptx'].includes(nameExtension)) return '文件仅支持 PDF、无宏 DOCX 或无宏 PPTX。';
      const documentSize = Number(file && file.size);
      if (Number.isFinite(documentSize) && documentSize > NOTE_MEDIA_DOCUMENT_LIMIT) return `文档不能超过 ${formatMegabytes(NOTE_MEDIA_DOCUMENT_LIMIT)} MB，当前文件为 ${formatMegabytes(documentSize)} MB。`;
      kind = 'document';
    } else {
      const fileName = String(file && file.name || filePath.split('/').pop() || '');
      if (declared === 'document' || /\.(pdf|docx|pptx)$/i.test(fileName)) {
        const documentSize = Number(file && file.size);
        if (Number.isFinite(documentSize) && documentSize > NOTE_MEDIA_DOCUMENT_LIMIT) {
          return `文档不能超过 ${formatMegabytes(NOTE_MEDIA_DOCUMENT_LIMIT)} MB，当前文件为 ${formatMegabytes(documentSize)} MB。`;
        }
        continue;
      }
      if (/\.(mov|m4v|avi|mkv)$/i.test(fileName) || /\.(mov|m4v|avi|mkv)$/i.test(filePath)) {
        return '视频仅支持 MP4，MOV 及其他格式请先转换。';
      }
      if (declared && declared !== 'image' && declared !== 'video') return '仅支持上传图片、视频或 PDF/DOCX/PPTX 文档。';
      const imageExt = /\.(jpe?g|png|gif|webp|bmp)$/i.test(filePath);
      const videoExt = /\.mp4$/i.test(filePath);
      if (declared === 'video' && nameExtension && nameExtension !== 'mp4') {
        return '视频仅支持 MP4，MOV 及其他格式请先转换。';
      }
      if (filePath && !declared && !imageExt && !videoExt) return '请选择图片、视频或 PDF、无宏 DOCX、无宏 PPTX 文档。';
      kind = declared || (videoExt ? 'video' : 'image');
    }
    const size = Number(file && file.size);
    if (!Number.isFinite(size) || size <= 0) continue;
    const limit = kind === 'video' ? NOTE_MEDIA_VIDEO_LIMIT : NOTE_MEDIA_IMAGE_LIMIT;
    if (size > limit) return `${kind === 'video' ? '视频' : '图片'}不能超过 ${formatMegabytes(limit)} MB，当前文件为 ${formatMegabytes(size)} MB。`;
  }
  return '';
};
const isVideoFile = file => !!file && (file.entry === 'video' || String(file.fileType || '').toLowerCase() === 'video'
  || /\.(mp4|mov|m4v|avi|mkv)$/i.test(String(file.tempFilePath || file.path || '')));
// 图文笔记只收图片、视频笔记只放视频：选错类型在上传前就拦下，不发请求。其它布局沿用通用预检。
const noteLayoutRejection = (layout, files) => {
  const list = files || [];
  if (layout === 'gallery' && list.some(isVideoFile)) return '图文笔记只收图片，视频请新建视频笔记。';
  if (layout === 'video' && list.some(file => file && !isVideoFile(file))) return '视频笔记只放视频，图片和文件请写进图文笔记。';
  return '';
};
// 上传失败要能区分「服务端拒绝」和「网络异常」：HTTP 错误保留 data.msg 与 statusCode。
const uploadFailureMessage = error => {
  const status = Number(error && error.statusCode);
  const message = String(error && (error.message || error.msg) || '').trim();
  if (!status) return '网络异常，请检查网络后重试';
  return message || `私有素材上传失败（${status}）`;
};
const uploadFileName = (file, position) => {
  const path = String(file && file.tempFilePath || '');
  const name = String(file && file.name || path.split('/').pop() || '').trim();
  return name || `第 ${position + 1} 个文件`;
};
const uploadedNoteMedia = uploads => uploads.map(({ file, asset, placement }) => ({
  ...asset, local_path: file.tempFilePath, uploadPlacement: placement,
}));
const abortNoteUploadTasks = batch => {
  for (const task of batch && batch.tasks || []) {
    try { task.abort(); }
    catch (_) { console.warn('项目笔记上传任务取消失败'); }
  }
};
const mergeUploadedNoteMedia = (existing, uploads) => {
  const media = existing.slice();
  for (const { uploadPlacement, ...asset } of uploads) {
    if (!uploadPlacement) {
      media.push(asset);
      continue;
    }
    // 只靠服务端素材 ID 定位，保存或重载草稿后依然能补回原来的选图位置。
    const { selection, index } = uploadPlacement;
    const following = new Set(selection.ids.slice(index + 1).filter(Boolean));
    let position = media.findIndex(item => following.has(mediaID(item)));
    if (position < 0) {
      const previous = new Set(selection.prefix.concat(selection.ids.slice(0, index)).filter(Boolean));
      position = media.length;
      while (position > 0 && !previous.has(mediaID(media[position - 1]))) position--;
    }
    media.splice(position, 0, asset);
  }
  return media;
};
const decorateNoteBlocks = (blocks, media) => {
  const byID = new Map((media || []).map(item => [mediaID(item), item]));
  return (blocks || []).map(block => block.kind === 'image' || block.kind === 'video'
    ? { ...block, asset: byID.get(block.media_id) || null } : block);
};
const withVisibleMediaBlocks = (blocks, media) => {
  const referenced = new Set((blocks || []).filter(block => block.kind === 'image' || block.kind === 'video')
    .map(block => mediaID(block)).filter(Boolean));
  const additions = (media || []).filter(item => ['image', 'video'].includes(item.kind) && mediaID(item) && !referenced.has(mediaID(item)))
    .map(item => ({ kind: item.kind, media_id: mediaID(item), caption: '' }));
  return [...(blocks || []), ...additions];
};
const withoutUnavailableMediaBlocks = (blocks, media) => {
  const available = new Set((media || []).map(mediaID).filter(Boolean));
  return (blocks || []).filter(block => !['image', 'video'].includes(block.kind) || available.has(mediaID(block)));
};
// 素材补下载逐个排队：缩略图最小、最先要用，排最前；视频最大（上限 500MiB），排最后，弱网下不挡住后面的。
const mediaDownloadRank = kind => kind === 'image' ? 0 : kind === 'private' ? 1 : kind === 'document' ? 2 : 3;
const documentKindLabel = asset => {
  const title = String(asset && asset.title || '').toLowerCase();
  if (asset && asset.mime === 'application/pdf' || title.endsWith('.pdf')) return 'PDF';
  if (title.endsWith('.docx')) return 'DOCX';
  if (title.endsWith('.pptx')) return 'PPTX';
  return '文档';
};
// 草稿实例身份：新草稿没有 note_id、修订恒为 0，不能拿它们当唯一键。
// 实例 ID 在草稿实例创建时生成，跨 AI 重进保持稳定；新建/切换/丢弃/保存后重新生成。
const draftAccount = () => {
  try {
    const profile = wx.getStorageSync('userInfo') || {};
    const id = profile && typeof profile === 'object' ? String(profile.id || '') : '';
    if (id) return id;
  } catch (_) { /* 资料未缓存时回退到登录凭证 */ }
  return String(wx.getStorageSync('token') || '');
};
const activeMembers = members => (members || []).filter(item => item && item.active !== false);
const pad2 = value => String(value).padStart(2, '0');
const attributionDate = value => {
  const date = new Date(value);
  if (!value || Number.isNaN(date.getTime())) return '';
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
};
const memberAttribution = item => Object.assign({}, item, {
  joined_label: attributionDate(item && item.joined_at),
  inviter_label: item && item.inviter_name ? '由 ' + item.inviter_name + ' 邀请' : '',
});
const invitationLabel = item => {
  const date = new Date(item && item.expires_at || '');
  if (Number.isNaN(date.getTime())) return '有效中';
  const pad = value => String(value).padStart(2, '0');
  return `有效至 ${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
};
const statusLabels = { initial: '初步方案', revising: '修改中', confirmed: '已确认', archived: '已归档' };
const managedShareStatusLabels = { active: '有效', revoked: '已撤销', expired: '已过期' };
const feedbackRoles = { confirmer: '指定确认人', member: '项目成员', link_visitor: '持链接访客', designer: '项目设计师' };
function feedbackLabel(item) {
  const role = feedbackRoles[item.actor_role];
  if (!role) return item.resolved ? '身份待核实 · 已处理' : '身份待核实';
  const status = item.resolved ? '已处理' : item.needs_review ? '待核实' : '待处理';
  return role + ' · ' + status;
}
const satisfactionLabels = { very_satisfied: '非常满意', needs_adjustment: '基本满意，需要调整', unsatisfied: '不太满意' };
const localTime = raw => {
  const date = new Date(raw || '');
  if (Number.isNaN(date.getTime())) return String(raw || '');
  const pad = value => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
};
const projectForm = project => ({ name: project.name || '', location: project.location || '', building_area: project.building_area || '', floors: project.floors || '', style: project.style || '' });
const truncationText = flags => Object.keys(flags || {}).some(key => flags[key]) ? '部分历史记录超过50条，当前仅显示最近50条。' : '';

Page({
  data: Object.assign({ historyTypes: [{ key: 'versions', label: '方案版本' }, { key: 'notes', label: '笔记草稿' }, { key: 'feedbacks', label: '项目反馈' }, { key: 'resolutions', label: '处理记录' }, { key: 'confirmations', label: '业主确认' }], loading: true, busy: false, error: '', notice: '', loginRequired: false, accessRecheckRequired: false, mediaUploadFailures: [], mediaFailureSummary: '', mediaRetryLabel: '' }, blankProtected(), galleryStrip.data),
  ...galleryStrip.methods,
  onLoad(options) {
    wx.hideShareMenu(); this._visible = true; this._unloaded = false;
    this._targetProjectID = String(options && options.project_id || '');
    this._targetNoteID = String(options && options.note_id || '');
    this._targetCustomerRef = String(options && options.customer_ref || '');
    this._targetVersionID = String(options && options.version_id || '');
    this._targetFeedbackID = String(options && options.feedback_id || '');
    this._targetView = ['members', 'editor'].includes(String(options && options.view || '')) ? String(options.view) : '';
    this._returnToPackage = this._targetView === 'members' && String(options && options.return_to || '') === 'package';
  },
  onShow() {
    wx.hideShareMenu();
    const token = String(wx.getStorageSync('token') || '');
    if (token !== this._token) {
      this._token = token; this._epoch = (this._epoch || 0) + 1;
      this._loaded = false; this._writingLaunch = null; this._selectedNoteID = ''; this._newNote = false; this._resolutionAttempt = null; this._issuedShare = null; this._shareAttempt = null; this._sendAttempt = null; this._invitationAttempt = null; this._approvalAttempts = new Map(); this._selectedProjectID = ''; this._selectedVersionID = ''; this.clearProtected();
    }
    this._visible = true;
    if (!token) { this.setData({ loading: false, loginRequired: true, error: '' }); return; }
    if (this._pendingShareCopy && this.data.activeShare && this.data.activeShare.share_token) {
      this._pendingShareCopy = false;
      if (typeof wx.setClipboardData === 'function') wx.setClipboardData({ data: 'pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(this.data.activeShare.share_token), fail: () => {} });
      this.setData({ notice: '分享链接已复制，发给客户即可。' });
    }
    if (this.data.pageView === 'editor') this.acceptPendingMedia();
    const afterRecheck = (resumeProjects = true) => {
      this.flushPickerFeedback();
      if (!this.data.authorization?.allowed || this.data.authorizationLoading || this.data.authorizationDenied || this.data.accessRecheckRequired) return;
      if (resumeProjects) this.resumeProjectList();
      this.resumeNoteMediaPreviews(); this.resumeNoteRowPreviews();
      if (this.data.pageView === 'version' || this.data.pageView === 'members') {
        if (this.data.requestsLoading) this._joinRequestsRetry = true; else this.loadJoinRequests();
      }
      if (resumeProjects && this.data.pageView === 'members') return this.loadMembers();
      if (this.data.pageView === 'shares') return this.loadVersionShares();
      if (this.data.pageView === 'history' && !this.data.accessRecheckRequired) return this.loadHistory();
    };
    if (this._writingLaunch && this._writingLaunch.token === token) {
      this._writingLaunch = null;
      return Promise.resolve(this.revalidateProjectAccess()).then(afterRecheck);
    }
    if (this._loaded) return Promise.resolve(this.revalidateProjectAccess()).then(afterRecheck);
    // 首次加载已启动封面下载；只在已有列表回到前台时恢复，避免重复请求。
    return Promise.resolve(this.loadProjects(this._epoch)).then(() => afterRecheck(false));
  },
  onHide() {
    this.stopProjectListObservation();
    clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null;
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    if (this.data.projectListLoading) this._projectListRefreshNeeded = true;
    this.setData({ projectListLoading: false });
    this.closeNoteVideoPreview();
    this.cancelGalleryDrag();
    this._noteImageRequest = null; this._noteRowScan = null; this._noteOpenRequest = null;
    this.setData({ noteOpenID: '' });
    this._visible = false; this._epoch = (this._epoch || 0) + 1;
    this._memberRequest = (this._memberRequest || 0) + 1;
    this._versionSharesRequest = (this._versionSharesRequest || 0) + 1;
    this.setData({ memberLoading: false, versionSharesLoading: false });
    if (this.data.pageView === 'history') {
      this._historyRequest = (this._historyRequest || 0) + 1;
      this.setData({ historyLoading: false });
    }
    // 登录守卫锁定/切后台都走这里：AI 面板属于私密内容，必须立即失效并清空。
    this._aiPanelRequest = (this._aiPanelRequest || 0) + 1;
    this._aiPanelLaunch = null;
    this.abortNoteAI();
    this.setData({ aiPanelOpen: false, aiPanelStreaming: false, aiPanelText: '', aiPanelPrompt: '', aiPanelError: '', aiPanelNotice: '', noteBodyFocused: false,
      noteCreateSheetOpen: this.data.pageView === 'list' && this.data.newProjectNote });
    this.editNote();
  },
  onUnload() { this._unloaded = true; this._visible = false; this._epoch = (this._epoch || 0) + 1; this.clearProtected(); },
  onPageScroll(event) {
    if (this.data.pageView === 'list') { this._listScrollTop = Number(event && event.scrollTop || 0); if (!this._projectListObserver) this.measureProjectListPreviews(); }
    if (this.data.pageView === 'detail') this.measureVisibleNoteRows();
    if (this.data.pageView === 'editor' && this.data.editorMode === 'edit') this._editorScrollTop = Number(event && event.scrollTop || 0);
  },
  onReachBottom() { if (this.data.pageView === 'list') return this.loadMoreProjects(); },
  scrollPage(view) {
    if (typeof wx.pageScrollTo !== 'function') return;
    wx.pageScrollTo({ scrollTop: view === 'list' ? Number(this._listScrollTop || 0) : 0, duration: 0 });
  },
  current(epoch) { return this._visible !== false && epoch === this._epoch && this._token === String(wx.getStorageSync('token') || ''); },
  saveAttemptMatches(attempt) {
    if (!attempt || this._saveAttempt !== attempt || attempt.token !== this._token || attempt.token !== String(wx.getStorageSync('token') || '')
      || attempt.account !== draftAccount() || attempt.generation !== (this._protectedGeneration || 0)) return false;
    if (attempt.kind === 'create_project') return attempt.creationInstance === this._projectCreationInstance && this.data.pageView === attempt.pageView;
    if (!this.data.selectedProject || this.data.selectedProject.project_id !== attempt.projectID
      || attempt.projectRequest !== (this._projectRequest || 0)) return false;
    return !attempt.kind.endsWith('_note') || attempt.instanceID === this.currentDraftInstanceID()
      && attempt.noteID === String(this.data.note && this.data.note.note_id || '');
  },
  newSaveAttempt(kind, input) {
    const action = kind === 'update_project' && Object.prototype.hasOwnProperty.call(input, 'status') ? 'status' : 'content';
    if (this._saveAttempt && this._saveAttempt.kind === kind && this._saveAttempt.action === action && this.saveAttemptMatches(this._saveAttempt)) return this._saveAttempt;
    const submissionBlocks = this.data.noteStructuredEdited
      ? withVisibleMediaBlocks(this.cloneNoteBlocks(), this.data.noteMedia)
      : this.cloneNoteBlocks();
    const payload = JSON.parse(JSON.stringify(input));
    if (kind.startsWith('create_')) payload.operation_id = typeof api.mutationKey === 'function' ? api.mutationKey(kind) : kind + '-' + this.newDraftInstanceID();
    if (kind === 'create_project' && !this._projectCreationInstance) this._projectCreationInstance = this.newDraftInstanceID();
    const attempt = {
      kind, action, payload, token: this._token, account: draftAccount(), generation: this._protectedGeneration || 0,
      projectID: this.data.selectedProject && this.data.selectedProject.project_id || '',
      projectRequest: this._projectRequest || 0,
      noteID: this.data.note && this.data.note.note_id || '', instanceID: kind.endsWith('_note') ? this.ensureDraftInstance() : '',
      creationInstance: this._projectCreationInstance, pageView: this.data.pageView,
      formSignature: this.projectFormSignature(), draftSignature: noteContentSignature(input),
      media: (this.data.noteMedia || []).map(item => Object.assign({}, item)),
      noteBlocks: decorateNoteBlocks(submissionBlocks, this.data.noteMedia), noteStructuredEdited: !!this.data.noteStructuredEdited,
      noteFormState: this.noteFormState(),
      result: null, error: null, promise: null,
    };
    this._saveAttempt = attempt;
    return attempt;
  },
  async runSaveAttempt(attempt) {
    if (this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return null;
    const epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '', projectCreatePending: attempt.kind === 'create_project' });
    if (!attempt.result && !attempt.promise) {
      attempt.needsValidation = !!attempt.requests;
      attempt.requests = (attempt.requests || 0) + 1;
      attempt.error = null;
      const request = (async () => {
        if (attempt.kind === 'create_note') return api.createProjectNote(attempt.projectID, attempt.payload);
        if (attempt.kind === 'update_note') return api.saveProjectNote(attempt.noteID, attempt.payload);
        if (attempt.kind === 'create_project') return api.createProjectNoteProject(attempt.payload);
        return api.updateProjectNoteProject(attempt.projectID, attempt.payload);
      })();
      // 结果与页面可见性分开保存，切后台不会丢掉服务端已经提交的回执。
      attempt.promise = request.then(result => { attempt.result = result; }, error => { attempt.error = error; }).finally(() => { attempt.promise = null; });
    }
    if (attempt.promise) await attempt.promise;
    if (!this.current(epoch) || !this.saveAttemptMatches(attempt)) return null;
    await this.recoverSaveResult(attempt);
    if (!this.current(epoch) || !this.saveAttemptMatches(attempt)) return null;
    if (attempt.needsValidation && !await this.validateSaveReceipt(attempt, null, epoch)) return null;
    if (!this.current(epoch) || !this.saveAttemptMatches(attempt)) return null;
    return this.finishSaveAttempt(attempt);
  },
  async validateSaveReceipt(attempt, detail, epoch) {
    if (!attempt.result) return true;
    attempt.needsValidation = true;
    try {
      let current, matches;
      if (attempt.kind.endsWith('_note')) {
        current = await api.getProjectNote(attempt.projectID, attempt.result.note_id);
        if (!current || current.project_id !== attempt.projectID || current.note_id !== attempt.result.note_id) throw Object.assign(new Error('笔记已不可用'), { statusCode: 404 });
        matches = noteContentSignature(savedNoteDraft(current)) === noteContentSignature(savedNoteDraft(attempt.result));
      } else {
        if (!detail) detail = await api.getProjectNoteProject(attempt.result.project_id);
        current = detail && detail.project;
        if (!current || current.project_id !== attempt.result.project_id) throw Object.assign(new Error('项目已不可用'), { statusCode: 404 });
        matches = projectSnapshotSignature(current) === projectSnapshotSignature(attempt.result)
          && String(current.customer_ref || '') === String(attempt.result.customer_ref || '');
      }
      if (!this.current(epoch) || !this.saveAttemptMatches(attempt)) return false;
      if (matches && Number(current.revision) >= Number(attempt.result.revision)) attempt.result = current;
      else if (!matches) attempt.conflict = true;
      attempt.needsValidation = false;
      return true;
    } catch (error) {
      if (!this.current(epoch) || !this.saveAttemptMatches(attempt)) return false;
      if ([401, 403, 404].includes(Number(error.statusCode))) { attempt.result = null; attempt.error = error; return true; }
      this.setData({ busy: false, accessRecheckRequired: true, notice: '保存结果核对失败，未保存内容已保留，请重试。' });
      return false;
    }
  },
  async recoverSaveResult(attempt, detail) {
    if (attempt.result || !attempt.error || !attempt.kind.startsWith('update_')) return;
    const status = Number(attempt.error.statusCode);
    if (status && status < 500 && status !== 409) return;
    try {
      let saved;
      if (attempt.kind === 'update_note') {
        saved = (detail && detail.notes || []).find(item => item.note_id === attempt.noteID);
        if (!saved && typeof api.getProjectNote === 'function') saved = await api.getProjectNote(attempt.projectID, attempt.noteID);
        if (!saved || saved.note_id !== attempt.noteID || saved.project_id !== attempt.projectID
          || !noteSavedMatchesSubmission(saved, attempt.payload)) return;
      } else {
        if (!detail && typeof api.getProjectNoteProject === 'function') detail = await api.getProjectNoteProject(attempt.projectID);
        saved = detail && detail.project;
        if (!saved || saved.project_id !== attempt.projectID || Object.keys(attempt.payload).some(key => key !== 'expected_revision' && saved[key] !== attempt.payload[key])) return;
      }
      if (Number(saved.revision) > Number(attempt.payload.expected_revision)) { attempt.result = saved; attempt.error = null; attempt.needsValidation = false; }
    } catch (error) { if ([401, 403, 404].includes(Number(error.statusCode))) attempt.error = error; }
  },
  finishSaveAttempt(attempt) {
    if (!this.saveAttemptMatches(attempt)) return null;
    if (!attempt.result) {
      const error = attempt.error || new Error('保存结果待确认，请重试保存。'), status = Number(error.statusCode);
      if ([401, 403].includes(status)) {
        this._saveAttempt = null;
        this.handleAuthorizationFailure(error);
      } else if (status === 404) {
        this._loaded = false; this.clearProtected();
        this.setData({ projectLoadFailed: true, error: error.message });
      } else {
        // 明确拒绝允许修正输入；网络/服务故障继续沿用原始创建载荷与操作标识。
        if (status >= 400 && status < 500 && ![408, 429].includes(status)) this._saveAttempt = null;
        this.setData({ busy: false, projectCreatePending: !!this._saveAttempt && attempt.kind === 'create_project', error: error.message || '保存失败，请重试。' });
      }
      return null;
    }
    const saved = attempt.result;
    this._saveAttempt = null;
    if (attempt.kind === 'create_project') {
      this._projectListRefreshNeeded = true;
      this._selectedProjectID = saved.project_id;
      const projectEdit = projectForm(saved);
      this._projectFormBaseline = JSON.stringify(projectEdit);
      if (this._draftInstance) this._draftInstance.projectID = saved.project_id;
      this.setData(Object.assign({
        selectedProject: saved, projectEdit, projectStatusLabel: statusLabels[saved.status] || '初步方案',
        projectCreatePending: false, busy: false,
      }, filteredProjectState([saved, ...this.data.projects.filter(item => item.project_id !== saved.project_id)], this.data.projectKeyword)));
    } else if (attempt.kind === 'update_project') {
      this._projectListRefreshNeeded = true;
      const savedForm = projectForm(saved), unchanged = attempt.formSignature === this.projectFormSignature();
      const projectState = filteredProjectState(this.data.projects.map(item => item.project_id === saved.project_id ? Object.assign({}, item, saved) : item), this.data.projectKeyword);
      this.setData(Object.assign({ selectedProject: saved, projectEdit: unchanged ? savedForm : this.data.projectEdit,
        projectStatusLabel: statusLabels[saved.status] || '初步方案', busy: false,
        notice: unchanged ? '项目资料已保存，已冻结版本仍保留原有资料。' : '请求发起时的资料已保存，当前新修改尚未保存。',
      }, projectState));
      this._projectFormBaseline = JSON.stringify(savedForm);
      if (this._loadedFormState) this._loadedFormState.projectEdit = Object.assign({}, savedForm);
    } else {
      const unchanged = canonicalNotesEqual(saved, this.noteDraft());
      this._shareAttempt = null; this._selectedNoteID = saved.note_id; this._newNote = false; this._selectedVersionID = ''; this.adoptMediaFailureQueue(saved.note_id);
      // 保存期间补上的缩略图不在提交时的快照里：顺序与内容以回执为准，每一项沿用页面里当前的素材。
      const liveMedia = new Map((this.data.noteMedia || []).map(item => [mediaID(item), item]));
      attempt.media = canonicalSavedMedia(saved, attempt.media).map(item => liveMedia.get(mediaID(item)) || item);
      attempt.noteBlocks = canonicalSavedBlocks(saved, attempt.media, attempt);
      attempt.noteFormState = canonicalSavedFormState(attempt, saved);
      const noteLayout = this.usesNoteLayout();
      if (noteLayout) {
        // 图文/视频布局：回执里的排版正文还原成说明文字和图片说明，编辑器不进块。
        attempt.noteFormState.noteBody = noteDescription(saved);
        attempt.noteFormState.noteStructuredEdited = false;
        // 顺序和图片说明以回执为准，每一项同样沿用页面里当前的素材。
        attempt.noteFormState.noteMedia = layoutMedia(saved, attempt.media, this.data.noteLayout);
      }
      const form = attempt.noteFormState;
      this.setData({ notes: [saved, ...this.data.notes.filter(item => item.note_id !== saved.note_id)], noteIndex: 0, note: saved,
        frozenVersion: null, activeShare: null, busy: false,
        ...(this.data.newProjectNote ? { newProjectNote: false, projectName: '', projectNameTitleLimited: false, navigationTitle: this.data.noteLayout === 'video' ? '视频笔记' : '图文笔记' } : {}),
        ...(unchanged ? { noteBody: noteLayout ? form.noteBody : saved.body, noteBlocks: noteLayout ? [] : attempt.noteBlocks,
          noteStructuredEdited: form.noteStructuredEdited, noteMedia: form.noteMedia,
          noteSendReady: false, ...this.noteLayoutPatch(form.noteMedia) } : {}),
        notice: unchanged ? '笔记已保存。' : '请求发起时的内容已保存，当前新修改尚未保存。' });
      // 基线和丢弃目标只来自提交成功的快照，不能把后续输入误标为已保存。
      this._noteFormBaseline = JSON.stringify({ project_id: attempt.projectID, note_id: saved.note_id, new_note: false, draft_signature: canonicalNoteSignature(saved) });
      this._loadedFormState = Object.assign({}, this._loadedFormState || { projectEdit: Object.assign({}, this.data.projectEdit) }, attempt.noteFormState);
      this.setData({ noteDirty: this.hasUnsavedChanges() });
    }
    if (attempt.conflict) {
      // 保留本地输入和已创建的 ID，但必须重新打开核对远端版本后才能覆盖保存。
      this._saveConflict = true;
      this.setData({ noteDirty: true, notice: '', error: '内容已在其他设备更新，请返回项目并重新打开，核对最新内容后再保存。' });
      return null;
    }
    return saved;
  },
  // 选择器反馈跨权限重验保留：重验会清空 error/notice，完成后回填一次。
  flushPickerFeedback() {
    const pending = this._pendingPickerFeedback;
    if (!pending) return;
    this._pendingPickerFeedback = null;
    // 重验失败（如网络/权限）优先展示，不被延迟的取消/预检提示覆盖。
    const recheckFailed = !!this.data.error || /重验失败/.test(String(this.data.notice || ''));
    if (recheckFailed && pending.data && pending.data.notice && !pending.data.error) return;
    const owner = pending.owner || {};
    // 反馈只回填到发起时的账号/项目/草稿实例；换账号、撤权或切草稿后直接丢弃。
    const sameDraft = owner.token === this._token && owner.token === String(wx.getStorageSync('token') || '')
      && (this._protectedGeneration || 0) === owner.generation
      && !!this.data.selectedProject && this.data.selectedProject.project_id === owner.projectID
      && this.currentDraftInstanceID() === owner.instanceID;
    if (!sameDraft) return;
    this.setData(pending.data);
  },
  clearProtected() {
    this.stopProjectListObservation();
    clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null; this._projectListRefreshNeeded = false;
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    // 保护性清空递增失效代际：在途上传/回调据此判断自己是否已作废，不得重建已清空的受保护状态。
    this.closeNoteVideoPreview();
    this.cancelGalleryDrag();
    this._protectedGeneration = (this._protectedGeneration || 0) + 1;
    const upload = this._noteMediaUpload;
    this._noteMediaUpload = null;
    abortNoteUploadTasks(upload);
    this._versionMediaContext = null;
    this._projectDetailSnapshot = null; this._noteOpenRequest = null;
    this._noteImageRequest = null; this._noteRowScan = null;
    this._memberRequest = (this._memberRequest || 0) + 1;
    this._versionSharesRequest = (this._versionSharesRequest || 0) + 1;
    this._saveAttempt = null; this._projectCreationInstance = ''; this._saveConflict = false;
    this._mediaSettings = null;
    this._noteFormBaseline = null; this._projectFormBaseline = null; this._loadedFormState = null; this.resetDraftInstance(); this._noteMediaFailures = null; this._noteMediaPending = null; this._noteImageSaveRest = null; this._pendingPickerFeedback = null; this._hydrateResumePending = false; this._projectListGeneration = (this._projectListGeneration || 0) + 1; this._projectListPreviewRequest = (this._projectListPreviewRequest || 0) + 1; this._projectListPreviewContext = null; this._projectListPreviewPromise = null; this._noteRowPreviewRequest = (this._noteRowPreviewRequest || 0) + 1; this._noteRowPreviewContext = null; this._noteRowPreviewPromise = null; this._sendAttempt = null; this._aiPanelRequest = (this._aiPanelRequest || 0) + 1; this._aiPanelLaunch = null; this.abortNoteAI();
    this.setData(Object.assign(blankProtected(), { loading: false, loginRequired: false, accessRecheckRequired: false, error: '', notice: '', busy: false }));
  },

  noteFormSignature() {
    const draft = this.noteDraft();
    return JSON.stringify({ project_id: this.data.selectedProject && this.data.selectedProject.project_id || '', note_id: this.data.note && this.data.note.note_id || '', new_note: !!this._newNote, draft_signature: canonicalNoteSignature(draft) });
  },
  projectFormSignature() { return JSON.stringify(this.data.projectEdit || {}); },
  noteFormState() {
    return {
      noteTitle: this.data.noteTitle, noteBody: this.data.noteBody,
      noteBlocks: (this.data.noteBlocks || []).map(block => ({ ...block, ...(Array.isArray(block.items) ? { items: block.items.slice() } : {}) })),
      noteStructuredEdited: !!this.data.noteStructuredEdited, noteSendReady: false,
      noteMedia: (this.data.noteMedia || []).map(item => Object.assign({}, item)),
      noteCoverRemoved: !!this._noteCoverRemoved, noteNewCoverID: this._noteNewCoverID || '',
    };
  },
  rememberLoadedForms() {
    this._noteFormBaseline = this.noteFormSignature(); this._projectFormBaseline = this.projectFormSignature();
    // 固定版本与分享上下文跟着详情一起记下，取消新建笔记返回详情时原样放回去。
    this._loadedFormState = { projectEdit: Object.assign({}, this.data.projectEdit), ...this.noteFormState(), activeShare: this.data.activeShare, frozenVersion: this.data.frozenVersion };
  },
  hasUnsavedChanges() {
    return !!this._saveConflict || this._noteFormBaseline != null && this._noteFormBaseline !== this.noteFormSignature()
      || this._projectFormBaseline != null && this._projectFormBaseline !== this.projectFormSignature();
  },
  confirmDiscardChanges(hasChanges) {
    if (typeof hasChanges !== 'boolean') hasChanges = this.hasUnsavedChanges();
    if (!hasChanges) return Promise.resolve(true);
    return new Promise(resolve => wx.showModal({ title: '放弃未保存的修改？', content: '切换后，当前尚未保存的项目或笔记内容将丢失。', confirmText: '放弃修改', confirmColor: '#a33b31', success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
  },

  restoreLoadedForms() {
    this._saveAttempt = null;
    const state = this._loadedFormState;
    if (!state) return;
    const noteBody = state.noteBody || '';
    // 新建笔记会清掉上一条笔记的固定版本与分享；放弃新建回到详情时恢复，已保存的新笔记不带旧分享。
    const shareContext = this._newNote ? { activeShare: state.activeShare, frozenVersion: state.frozenVersion } : {};
    this.setData({ aiPanelOpen: false, aiPanelStreaming: false, aiPanelText: '', aiPanelPrompt: '', aiPanelError: '', aiPanelNotice: '', projectEdit: Object.assign({}, state.projectEdit), noteTitle: state.noteTitle, noteBody,
      editableNoteTexts: this.data.bodyReadOnly && !this.usesNoteLayout() ? editableNoteTexts(this.data.note && { ...this.data.note, body: noteBody }) : [],
      noteBlocks: (state.noteBlocks || []).map(block => ({ ...block, ...(Array.isArray(block.items) ? { items: block.items.slice() } : {}) })),
      noteStructuredEdited: !!state.noteStructuredEdited, noteSendReady: false, noteDirty: false,
      noteMedia: state.noteMedia.map(item => Object.assign({}, item)), noteImageCaptionID: '',
      ...this.noteLayoutPatch(state.noteMedia, { title: state.noteTitle, description: state.noteBody }), ...shareContext });
    this._noteCoverRemoved = !!state.noteCoverRemoved;
    this._noteNewCoverID = state.noteNewCoverID || '';
  },

  usesNoteLayout() { return this.data.noteLayout === 'gallery' || this.data.noteLayout === 'video'; },
  // 块编辑只属于原编辑器。图文/视频布局自己组装正文，保存后虽是排版格式也不进块。
  legacyStructured() {
    const note = this.data.note;
    return !this.usesNoteLayout() && (!!this.data.noteStructuredEdited || !!(note && note.body_format === 'article_v2' && !this.data.bodyReadOnly));
  },
  // 图文/视频布局里跟界面联动的一项：还缺什么才不能发送。标题、说明或素材一变就要重算；draft 传入正在修改、尚未写进 data 的值。
  noteLayoutPatch(media, draft = {}, kind = this.data.noteLayout) {
    const { title, description } = Object.assign({ title: this.data.noteTitle, description: this.data.noteBody }, draft);
    const layout = kind === 'gallery' || kind === 'video' ? kind : '';
    const noteSendBlocked = this.data.newProjectNote && !String(title || '').trim() ? '填写项目名称后才能发送'
      : layout ? layoutSendBlocked({ kind: layout, title, description, media }) : '';
    return { noteSendBlocked };
  },
  noteLayoutDraft() {
    const note = this.data.note, media = this.data.noteMedia || [];
    return { title: this.data.noteTitle, ...layoutDocument(this.data.noteLayout, media, this.data.noteBody),
      cover_media_id: layoutCoverId(this.data.noteLayout, media), media_ids: layoutMediaIds(media), expected_revision: note && note.revision || 0 };
  },
  // 图文/视频布局的正文是排版文档，有没有内容要看说明文字。
  noteDraftEmpty(draft) { return !this.data.bodyReadOnly && !(this.usesNoteLayout() ? this.data.noteBody : draft.body).trim(); },
  // 图片条（utils/gallery-strip.js）只认图片：这里给它图片列表，换位结果写回素材数组。
  galleryStripItems() { return galleryImages(this.data.noteMedia); },
  galleryStripSignature() { return galleryImages(this.data.noteMedia).map(mediaID).join(','); },
  galleryStripReorder(from, to) {
    const images = galleryImages(this.data.noteMedia), moved = images[from];
    if (!moved || !images[to] || from === to) return;
    const reordered = images.slice();
    reordered.splice(from, 1); reordered.splice(to, 0, moved);
    // 只换图片之间的位置，文件等其它素材留在原处。
    const next = this.data.noteMedia.slice();
    let slot = 0;
    next.forEach((item, index) => { if (images.includes(item)) next[index] = reordered[slot++]; });
    this.setData({ noteMedia: next, noteSendReady: false, ...this.noteLayoutPatch(next) }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  // 图片条右端的「+」：相册或微信聊天记录，只收图片。
  chooseNoteImages() { return this.pickNoteUploads(['拍摄或相册', '微信聊天图片'], [0, 2], ['image']); },
  // 视频卡的「+」：相册或微信聊天记录，只收视频。
  chooseNoteVideo() { return this.pickNoteUploads(['拍摄或相册', '微信聊天视频（MP4）'], [0, 3], ['video'], null, 1); },
  // 「封面」：从相册选一张图做视频的画面。只有一个来源，不再弹菜单。
  chooseNoteVideoCover() { return this.pickNoteUploads(null, [0], ['image'], this.uploadNoteVideoCover, 1); },
  // 视频笔记只放 1 个视频：已经有视频时，再选视频先问是否替换。
  // 新视频传成功后才换掉旧视频和它的封面；没传上来时原来的还在。
  async uploadNoteVideo(files, retryPaths) {
    const current = this.data.noteMedia || [], existing = layoutVideo(current);
    // 替换时旧视频和它的封面马上要让位，不计入数量上限。
    const kept = existing ? current.filter(item => item !== existing && item.note_role !== 'cover') : current;
    const rejection = noteLayoutRejection('video', files) || noteMediaPrecheck(kept, files);
    // 类型或大小不合规：给出原因，不动现有视频。
    if (rejection) return this.rejectNoteUpload(rejection);
    // 视频笔记只放 1 个视频：聊天来源没有按 count 限制时可能带来多个，只取第一个，其余不发请求。
    if (files.length > 1) {
      files = files.slice(0, 1);
      wx.showToast({ title: '视频笔记只放 1 个视频', icon: 'none' });
    }
    if (!existing) return this.uploadNoteMediaBatch(files, retryPaths);
    const replacedID = mediaID(existing);
    const picker = { token: this._token, projectID: this.data.selectedProject && this.data.selectedProject.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 };
    if (!await this.confirmReplaceNoteVideo()) return;
    // 弹窗期间可能换了账号或草稿：换了就不传，避免把上一个草稿选的视频传进当前笔记。
    const sameDraft = picker.token === this._token && picker.token === String(wx.getStorageSync('token') || '')
      && (this._protectedGeneration || 0) === picker.generation
      && !!this.data.selectedProject && this.data.selectedProject.project_id === picker.projectID
      && this.currentDraftInstanceID() === picker.instanceID;
    if (!sameDraft || this.data.noteLayout !== 'video' || mediaID(layoutVideo(this.data.noteMedia || [])) !== replacedID) return;
    return this.uploadNoteMediaBatch(files, retryPaths, replacedID);
  },
  // 上传前预检没过：记下原因，留给回到这个草稿时显示。
  rejectNoteUpload(message) {
    const project = this.data.selectedProject;
    this._pendingPickerFeedback = { owner: { token: this._token, projectID: project && project.project_id || '', instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 }, data: { error: message, notice: '' } };
    this.setData({ error: message, notice: '' });
  },
  confirmReplaceNoteVideo() {
    return new Promise(resolve => wx.showModal({ title: '替换当前视频？', content: '视频笔记只放 1 个视频，新视频会替换当前视频和封面。', confirmText: '替换', confirmColor: '#a87943',
      success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
  },
  // 移除视频时连同封面一起移除。
  removeNoteVideo() {
    // 封面上传途中不移除视频，避免留下「有封面、没视频」的状态。
    if (this.data.bodyReadOnly || this.data.busy || this._noteMediaUpload) return;
    const remaining = this.data.noteMedia.filter(item => item.kind !== 'video' && item.note_role !== 'cover');
    this.setData({ noteMedia: remaining, noteSendReady: false, ...this.noteLayoutPatch(remaining) }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  // 封面只传一张图：成功后标记为封面并替换旧封面；失败直接提示，不进重试队列。
  async uploadNoteVideoCover(files) {
    const project = this.data.selectedProject, file = files && files[0];
    if (!project || !file || this.data.busy || this._noteMediaUpload) return;
    const rejection = noteMediaPrecheck([], files);
    if (rejection) return this.setData({ error: rejection, notice: '' });
    if (this.data.newProjectNote) return this.stageFirstNoteMedia(files.slice(0, 1), this.data.noteMedia.filter(item => item.note_role !== 'cover'), 'cover');
    const batch = { token: this._token, projectID: project.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 };
    // 批次身份：账号、受保护代际、项目和草稿实例。换账号或切草稿后，迟到的结果不得写进当前笔记。
    const current = () => batch.token === this._token && batch.token === String(wx.getStorageSync('token') || '')
      && (this._protectedGeneration || 0) === batch.generation
      && !!this.data.selectedProject && this.data.selectedProject.project_id === batch.projectID
      && this.currentDraftInstanceID() === batch.instanceID;
    const release = () => { if (!this._unloaded) this.setData({ busy: false }); };
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const path = file.tempFilePath || file.path;
      const asset = assetOf(await api.uploadProjectNoteMedia(project.project_id, path, uploadFileName(file, 0)));
      if (!current()) return release();
      const cover = { ...asset, local_path: path, note_role: 'cover' };
      const next = [...this.data.noteMedia.filter(item => item.note_role !== 'cover'), cover];
      this.setData({ noteMedia: next, noteSendReady: false, busy: false, ...this.noteLayoutPatch(next) }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
    } catch (error) {
      if (!current()) return release();
      if (!this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: '封面上传失败：' + uploadFailureMessage(error) });
    }
  },
  openNoteImageActions(event) {
    const id = String(event.currentTarget.dataset.mediaId || '');
    const present = () => galleryImages(this.data.noteMedia).some(item => mediaID(item) === id);
    if (this.data.busy || !present()) return;
    wx.showActionSheet({
      itemList: ['写图片说明', '删除这张图'],
      success: result => {
        if (this.data.busy || !present()) return;
        if (Number(result && result.tapIndex) === 0) this.setData({ noteImageCaptionID: id });
        else if (Number(result && result.tapIndex) === 1) this.removeNoteMedia({ currentTarget: { dataset: { id } } });
      },
    });
  },
  setNoteImageCaption(event) {
    if (this.data.newProjectNote && this.data.busy) return;
    const id = String(event.currentTarget.dataset.id || ''), caption = String(event.detail && event.detail.value || '').slice(0, 80);
    this.setData({ noteMedia: this.data.noteMedia.map(item => mediaID(item) === id && item.kind === 'image' ? { ...item, caption } : item), noteSendReady: false },
      () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  closeNoteImageCaption() { this.setData({ noteImageCaptionID: '' }); },

  async handleBack() {
    if (this.data.noteVideoPreview) { this.closeNoteVideoPreview(); return; }
    if (this.data.busy) return;
    this._noteOpenRequest = null;
    if (this.data.noteOpenID) this.setData({ noteOpenID: '' });
    if (this.data.pageView === 'shares') {
      this._versionSharesRequest = (this._versionSharesRequest || 0) + 1;
      this.setData({ pageView: 'history', navigationTitle: '管理已发分享', selectedShareVersion: null, versionShareRows: [], versionSharesCursor: '', versionSharesLoaded: false, versionSharesLoading: false, versionSharesError: '', error: '', notice: '' }, () => this.scrollPage('history'));
      return;
    }
    if (this.data.pageView === 'history' && this.data.shareManagementMode) {
      this._historyRequest = (this._historyRequest || 0) + 1;
      this.setData({ shareManagementMode: false, historyLoading: false, error: '', notice: '' });
      return this.openMembers();
    }
    if (this.data.pageView === 'history' && this.data.historyVersionID && this.data.selectedProject) {
      this._selectedVersionID = this.data.historyVersionID;
      return this.openProject(this.data.selectedProject.project_id, this._epoch);
    }
    if (this.data.noteCreateSheetOpen) return this.closeCreateNoteSheet();
    if (this.data.pageView === 'list') { wx.navigateBack({ fail: () => wx.switchTab({ url: '/pages/my/my' }) }); return; }
    if (this.data.pageView === 'editor' && this.data.newProjectNote) {
      const epoch = this._epoch, view = this.data.pageView;
      if (!await this.confirmDiscardChanges(this.hasUnsavedChanges() || !!this.data.projectName || !!this.data.customerRef || !!this.data.ownerIndex)
        || !this.current(epoch) || this.data.pageView !== view || this.data.busy) return;
      this._saveAttempt = null; this._projectCreationInstance = '';
      this._selectedProjectID = ''; this._newNote = false;
      this._noteFormBaseline = null; this._projectFormBaseline = null; this._loadedFormState = null;
      this._customerRequest = (this._customerRequest || 0) + 1;
      this._targetCustomerRef = '';
      this.resetDraftInstance();
      this.setData(Object.assign(blankProtected(), projectListState(this.data), {
        ownerIndex: 0, ownerID: this.data.owners[0] || '', error: '', notice: '',
      }), () => { this.scrollPage('list'); this.resumeProjectList(); });
      return;
    }
    if (this.data.pageView === 'members' && this._returnToPackage) {
      wx.navigateBack({ fail: () => this.setData({ pageView: 'detail', navigationTitle: this.data.selectedProject && this.data.selectedProject.name || '项目详情', error: '', notice: '' }) });
      return;
    }
    const epoch = this._epoch, project = this.data.selectedProject, view = this.data.pageView;
    const unchanged = () => this.current(epoch) && this.data.selectedProject === project && this.data.pageView === view && !this.data.busy;
    if (this.data.pageView !== 'detail') {
      if (!await this.confirmDiscardChanges() || !unchanged()) return;
      this.restoreLoadedForms();
      this.resetDraftInstance();
      this._historyRequest = (this._historyRequest || 0) + 1;
      this.setData({ pageView: 'detail', navigationTitle: this.data.selectedProject && this.data.selectedProject.name || '项目详情', projectSettingsOpen: false, historyLoading: false, error: '', notice: '' }, () => this.scrollPage('detail'));
      return;
    }
    if (!await this.confirmDiscardChanges() || !unchanged()) return;
    this._saveAttempt = null;
    const kept = projectListState(this.data);
    this._selectedProjectID = ''; this._selectedNoteID = ''; this._selectedVersionID = ''; this._newNote = false;
    this._noteFormBaseline = null; this._projectFormBaseline = null; this._loadedFormState = null;
    this.setData(Object.assign(blankProtected(), kept), () => { this.scrollPage('list'); this.resumeProjectList(); });
  },

  openProjectSettings() { this.setData({ projectSettingsOpen: true }); },
  toggleProjectManagement() { this.setData({ projectManagementOpen: !this.data.projectManagementOpen }); },
  setProjectKeyword(event) {
    const keyword = value(event).slice(0, 100);
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    this._projectListRefreshNeeded = true;
    clearTimeout(this._projectSearchTimer);
    this.stopProjectListObservation();
    this.setData(Object.assign({ projectKeyword: keyword, projectCursor: '', projectTotal: null, projectListError: '', projectListLoading: !!this._loaded }, filteredProjectState(this.data.projects, keyword)));
    if (this._loaded && this._visible !== false) this._projectSearchTimer = setTimeout(() => { this._projectSearchTimer = null; void this.searchProjects(); }, 250);
  },
  setProjectStatus(event) {
    const index = Number(event.detail && event.detail.value) || 0, choice = this.data.projectStatusChoices[index];
    if (!choice) return;
    this.setData({ projectStatus: choice.key, projectStatusIndex: index });
    return this.searchProjects();
  },
  searchProjects() {
    clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null;
    return this.loadProjectPage(true);
  },
  loadMoreProjects() { if (!this.data.projectCursor || this.data.projectListLoading || this._projectListRefreshNeeded) return; return this.loadProjectPage(false); },
  retryProjectList() { return this._projectListRefreshNeeded || !this.data.projectCursor ? this.searchProjects() : this.loadMoreProjects(); },
  resumeProjectList() {
    if (this.data.pageView !== 'list' || this.data.accessRecheckRequired || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    if (this._projectListRefreshNeeded) return this.searchProjects();
    return this.resumeProjectListPreviews();
  },
  openProjectCreation() {
    if (this.data.pageView !== 'list' || this.data.busy || this.data.loading || this.data.projectLoadFailed || this.data.noteCreateSheetOpen) return;
    if (!this.data.owners.length) { this.setData({ projectLoadFailed: true, error: '暂无可用的项目归属，请重新加载或联系管理员。' }); return; }
    this.stopProjectListObservation(); clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null;
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    if (this.data.projectListLoading) this._projectListRefreshNeeded = true;
    this._projectCreationInstance = this.newDraftInstanceID(); this._saveAttempt = null;
    this.setData({ noteCreateSheetOpen: true, newProjectNote: true, projectName: '', projectNameTitleLimited: false, projectCreatePending: false, projectListLoading: false, customerRef: '', customerName: '', customerPickerOpen: false, projectCustomers: [], customerCursor: '', customerAsOf: '', customerShareCursor: '', customerWindowNext: '', customerKeyword: '', customerLoading: false, ownerIndex: 0, ownerID: this.data.owners[0] || '', error: '', notice: '' });
  },
  async closeProjectSettings() {
    if (this.data.busy) return;
    const epoch = this._epoch, project = this.data.selectedProject, view = this.data.pageView;
    const changed = this._projectFormBaseline != null && this._projectFormBaseline !== this.projectFormSignature();
    if (!await this.confirmDiscardChanges(changed) || !this.current(epoch) || this.data.selectedProject !== project || this.data.pageView !== view || this.data.busy) return;
    // 收起项目资料仅恢复项目字段，不能丢弃仍在编辑的笔记。
    if (this._saveAttempt && this._saveAttempt.kind === 'update_project') this._saveAttempt = null;
    if (this._loadedFormState) this.setData({ projectEdit: Object.assign({}, this._loadedFormState.projectEdit) });
    this.setData({ projectSettingsOpen: false });
  },
  openMembers() {
    if (this.data.busy || this.data.accessRecheckRequired || !this.data.selectedProject) return;
    this.setData({ pageView: 'members', navigationTitle: '项目成员', projectSettingsOpen: false, projectManagementOpen: false }, () => this.scrollPage('members'));
    return Promise.all([this.loadMembers(), this.loadJoinRequests()]);
  },
  openHistory() { this.setData({ pageView: 'history', navigationTitle: '项目记录', shareManagementMode: false, projectSettingsOpen: false, projectManagementOpen: false }, () => this.scrollPage('history')); if (!this.data.historyLoaded) return this.loadHistory(); },
  openHistorySection(type, shareManagementMode = false, versionID = '') {
    const choices = versionID ? this.data.historyTypes.filter(item => versionHistoryTypes.includes(item.key)) : this.data.historyTypes;
    const index = choices.findIndex(item => item.key === type);
    if (index < 0 || this.data.busy) return;
    this._historyRequest = (this._historyRequest || 0) + 1;
    const navigationTitle = versionID ? '此版本协作记录' : shareManagementMode ? '管理已发分享' : type === 'feedbacks' ? '客户反馈' : '历史版本';
    this.setData({
      pageView: 'history', navigationTitle, historyVersionID: versionID, shareManagementMode,
      projectSettingsOpen: false, projectManagementOpen: false, historyType: type, historyChoices: choices,
      historyIndex: index, historyItems: [], historyPage: 0, historyCursors: [''],
      historyNextCursor: '', historyLoaded: false, historyLoading: false,
    }, () => this.scrollPage('history'));
    return this.loadHistory();
  },
  retryVersionActivity() {
    const project = this.data.selectedProject;
    if (!project || this.data.busy || this.data.pageView !== 'version') return;
    return this.openProject(project.project_id, this._epoch);
  },
  openVersionActivityHistory() {
    const version = this.data.versionView;
    if (this.data.pageView === 'version' && version) return this.openHistorySection('feedbacks', false, version.version_id);
  },
  openVersionHistory() { return this.openHistorySection('versions'); },
  openProjectShareManagement() {
    if (!this.data.selectedProject || this.data.accessRecheckRequired) return;
    return this.openHistorySection('versions', true);
  },
  openFeedbackHistory() { return this.openHistorySection('feedbacks'); },
  openLatestVersionForExport() {
    const version = this.data.versionChoices[0];
    if (!version || this.data.busy) return;
    this.setData({ projectManagementOpen: false });
    return this.selectVersion({ currentTarget: { dataset: { id: version.version_id } } });
  },
  openProjectPackage() {
    const project = this.data.selectedProject;
    if (!project || this.data.busy) return;
    this.setData({ projectManagementOpen: false });
    wx.navigateTo({ url: '/pages/projectpackage/projectpackage?project_id=' + encodeURIComponent(project.project_id) });
  },
  openNote(event) {
    const id = String(event.currentTarget.dataset.id || event.currentTarget.dataset.mediaId || '');
    if (this._noteLongPress && this._noteLongPress.id === id && Date.now() < this._noteLongPress.until) { this._noteLongPress = null; return; }
    const index = this.data.notes.findIndex(item => item.note_id === id);
    if (index >= 0) return this.selectNote({ detail: { value: index } });
  },

  handleAuthorizationFailure(error) {
    const status = Number(error && error.statusCode);
    if (![401, 403].includes(status) || this._unloaded || this._token !== String(wx.getStorageSync('token') || '')) return false;
    const pendingSave = this.saveAttemptMatches(this._saveAttempt) ? this._saveAttempt : null;
    this._epoch = (this._epoch || 0) + 1;
    this._protectedGeneration = (this._protectedGeneration || 0) + 1;
    // Retain this draft's unrelated save receipt. Old callbacks lose their
    // epoch; renewal verifies the exact project and record before adopting it.
    if (pendingSave) pendingSave.generation = this._protectedGeneration;
    this.stopProjectListObservation();
    clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null;
    if (this.data.pageView === 'list' || this.data.projectListLoading) this._projectListRefreshNeeded = true;
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    this._memberRequest = (this._memberRequest || 0) + 1;
    this._versionSharesRequest = (this._versionSharesRequest || 0) + 1;
    this._joinRequestsRequest = (this._joinRequestsRequest || 0) + 1;
    this._joinRequestsRetry = false;
    this._invitationAttempt = null;
    // 同批还在途的上传立即取消（与保护性清空一致）；草稿留在内存里，重新核对后再继续。
    abortNoteUploadTasks(this._noteMediaUpload);
    this._noteMediaUpload = null; this._sendAttempt = null; this._aiPanelLaunch = null;
    this._aiPanelRequest = (this._aiPanelRequest || 0) + 1;
    this.abortNoteAI(); this.closeNoteVideoPreview();
    // The editor stays in memory so renewal can resume unsaved work. No creator
    // controls or downloads are rendered until entitlement AND project scope pass.
    this.setData(Object.assign({ authorization: null, authorizationLoading: false, authorizationDenied: status === 403,
      loginRequired: status === 401, loading: false, busy: false, aiPanelOpen: false, aiPanelStreaming: false,
      projectCreatePending: !!pendingSave && pendingSave.kind === 'create_project',
      projectListLoading: false, memberLoading: false, versionSharesLoading: false, requestsLoading: false, historyLoading: false,
      memberRows: [], memberCursor: '', memberLoaded: false, memberError: '', joinRequests: [],
      memberInvitations: [], memberInvitation: null, memberInvitationPath: '',
      versionShareRows: [], versionSharesCursor: '', versionSharesLoaded: false, versionSharesError: '',
      aiPanelText: '', error: error.message || '工作台授权已失效，请联系管理员。', notice: '' },
      this.data.pageView === 'list' ? { projects: [], projectVisibleCount: 0, projectCursor: '', projectTotal: null, projectListError: '' } : {}));
    return true;
  },
  async checkWorkbenchAuthorization(epoch, holdForProjectScope = false) {
    this.setData({ authorization: null, authorizationLoading: true, authorizationDenied: false });
    const authorization = await api.workbenchAuthorization();
    if (!this.current(epoch)) return false;
    if (!authorization.allowed) {
      this.handleAuthorizationFailure({ statusCode: 403, message: authorization.message });
      this.setData({ authorization, authorizationDenied: true });
      return false;
    }
    this.setData({ authorization, authorizationLoading: holdForProjectScope });
    return true;
  },
  async revalidateProjectAccess() {
    const epoch = this._epoch = (this._epoch || 0) + 1;
    const project = this.data.selectedProject;
    const projectRequest = this._projectRequest;
    const pending = this.saveAttemptMatches(this._saveAttempt) ? this._saveAttempt : null;
    // 保存回执尚未核对前继续锁住操作；无保存时沿用静默重验，避免闪屏。
    // 「保存图片」这类操作随页面代际失效后不会自己复位，回到前台时一并放开操作菜单。
    this.setData(this._loaded
      ? { busy: !!this._noteMediaUpload || !!pending, noteActionBusy: false, loginRequired: false, accessRecheckRequired: false, error: '', notice: '' }
      : { busy: !!pending, loading: true, loginRequired: false, accessRecheckRequired: false, error: '', notice: '' });
    try {
      if (!await this.checkWorkbenchAuthorization(epoch, true)) return;
      if (pending && pending.promise) await pending.promise;
      if (!this.current(epoch)) return;
      const projectID = pending && pending.kind === 'create_project' && pending.result ? pending.result.project_id : project && project.project_id;
      const detail = projectID ? await api.getProjectNoteProject(projectID) : await api.workbenchContext();
      if (!this.current(epoch)) return;
      const counts = project && projectRequest === this._projectRequest && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id ? projectCountState(detail) : {};
      const owners = !projectID && this.data.pageView === 'list' ? projectOwnerState(detail) : {};
      this.setData(Object.assign({ loading: false, authorizationLoading: false, accessRecheckRequired: false, notice: '' }, counts, owners));
      if (pending && this._saveAttempt === pending && this.saveAttemptMatches(pending)) {
        await this.recoverSaveResult(pending, detail);
        if (this.current(epoch) && this._saveAttempt === pending && await this.validateSaveReceipt(pending, detail, epoch)
          && this.current(epoch) && this._saveAttempt === pending) this.finishSaveAttempt(pending);
      }
      if (!this.current(epoch)) return;
      this.resumeFixedVersionMedia();
      if (this.data.newProjectNote && this._targetCustomerRef) await this.preselectProjectCustomer(epoch);
    } catch (error) {
      if (!this.current(epoch)) return;
      const status = Number(error.statusCode);
      if ([401, 403, 404].includes(status)) {
        this._loaded = false; this.clearProtected();
        this.setData({ loginRequired: status === 401, projectLoadFailed: status !== 401, error: status === 401 ? '' : '项目访问权限已变更，请重新加载或联系管理员。' });
        return;
      }
      this.setData({ loading: false, authorization: null, authorizationLoading: false, accessRecheckRequired: true, notice: '授权重验失败，未保存内容已保留，请重试。' });
    }
  },
  async retryProjectAccess() {
    await (this._loaded ? this.revalidateProjectAccess() : this.loadProjects());
    if (!this.data.authorization?.allowed || this.data.authorizationLoading || this.data.authorizationDenied
      || this.data.accessRecheckRequired || this.data.loginRequired) return;
    if (this.data.pageView === 'members') return Promise.all([this.loadMembers(), this.loadJoinRequests()]);
    if (this.data.pageView === 'shares') return this.loadVersionShares();
    if (this.data.pageView === 'history') return this.loadHistory();
    if (this.data.pageView === 'list') return this.resumeProjectList();
  },

  async fetchProjectPage(cursor, keyword, status) {
    const page = await api.listProjectNoteProjects({ limit: PROJECT_PAGE_SIZE, cursor: cursor || '', q: keyword || '', status: status || '' });
    if (!page || !Array.isArray(page.items)) throw new Error('项目列表返回异常，请重试。');
    const stageLabels = { 2: '方案制作', 4: '待转发', 5: '待反馈', 6: '已归档' };
    const seen = new Set(), projects = [];
    for (const item of page.items) {
      if (!item || !item.project_id || seen.has(item.project_id)) continue;
      seen.add(item.project_id);
      const preview = item.preview_media && item.preview_media.kind === 'image' ? item.preview_media : null;
      projects.push(Object.assign({}, item, { stage_label: stageLabels[item.stage] || '', preview_media_id: preview ? mediaID(preview) : '', preview_path: '', preview_loading: false, preview_error: '' }));
    }
    const next = String(page.next_cursor || '');
    if (next && next === cursor) throw new Error('项目分页已变化，请重新搜索。');
    return { projects, cursor: next, total: Number.isSafeInteger(page.total_count) && page.total_count >= 0 ? page.total_count : null };
  },
  async loadProjectPage(reset) {
    if (!this._loaded || this.data.pageView !== 'list' || this._visible === false || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired || this.data.accessRecheckRequired) return;
    const launch = { epoch: this._epoch, token: this._token, account: draftAccount(), generation: this._protectedGeneration || 0,
      request: this._projectListRequest = (this._projectListRequest || 0) + 1, keyword: this.data.projectKeyword, status: this.data.projectStatus };
    const current = () => this.current(launch.epoch) && this._projectListRequest === launch.request && this._token === launch.token
      && draftAccount() === launch.account && (this._protectedGeneration || 0) === launch.generation && this.data.pageView === 'list'
      && this.data.projectKeyword === launch.keyword && this.data.projectStatus === launch.status;
    if (reset) {
      this.stopProjectListObservation();
      this._projectListGeneration = (this._projectListGeneration || 0) + 1;
      this._projectListRefreshNeeded = true;
    }
    this.setData({ projectListLoading: true, projectListError: '', ...(reset ? { projectCursor: '', projectTotal: null } : {}) });
    try {
      const page = await this.fetchProjectPage(reset ? '' : this.data.projectCursor, launch.keyword, launch.status);
      if (!current()) return;
      const prior = reset ? [] : this.data.projects, ids = new Set(prior.map(item => item.project_id));
      const projects = prior.concat(page.projects.filter(item => !ids.has(item.project_id)));
      this._projectListRefreshNeeded = false;
      this.setData(Object.assign({ projectCursor: page.cursor, projectTotal: page.total, projectListLoading: false, projectListError: '' }, filteredProjectState(projects, '')), () => this.observeProjectListPreviews());
    } catch (error) {
      if (!current()) return;
      const status = Number(error && error.statusCode);
      if (status === 401 || status === 403) { this.handleNoteMediaAccessFailure(status); return; }
      if (status === 400) this._projectListRefreshNeeded = true;
      this.setData({ projectListLoading: false, projectListError: error.message || '项目加载失败，请重试。' });
    }
  },
  async loadProjects(suppliedEpoch) {
    const epoch = suppliedEpoch || (this._epoch = (this._epoch || 0) + 1);
    const account = draftAccount();
    this._projectListGeneration = (this._projectListGeneration || 0) + 1;
    this.setData(Object.assign(blankProtected(), { loading: true, loginRequired: false, error: '', notice: '' }));
    try {
      if (!await this.checkWorkbenchAuthorization(epoch)) return;
      const [page, context] = await Promise.all([this.fetchProjectPage('', '', ''), api.workbenchContext()]);
      if (!this.current(epoch) || draftAccount() !== account) return;
      const owners = context.owners || [];
      const choices = Array.isArray(context.owner_choices) ? context.owner_choices : [];
      const ownerChoices = owners.map((ownerID, index) => {
        const choice = choices.find(item => item && item.owner_id === ownerID);
        return { owner_id: ownerID, display_name: choice && choice.display_name || (owners.length === 1 ? '当前账号' : `项目归属 ${index + 1}`) };
      });
      const workbenchCanManage = !!(context && context.enabled === true && context.can_manage === true);
      this._loaded = true;
      this._projectListRefreshNeeded = false;
      this.setData(Object.assign({ owners, ownerChoices, ownerID: owners[0] || '', ownerIndex: 0, loading: false, projectCursor: page.cursor, projectTotal: page.total, workbenchCanManage }, filteredProjectState(page.projects, '')), () => this.observeProjectListPreviews());
      const selectedID = this._targetProjectID || this._selectedProjectID;
      if (selectedID) { this._targetProjectID = ''; if (this._targetNoteID) { this._selectedNoteID = this._targetNoteID; this._targetNoteID = ''; } if (this._targetView) { this._nextPageView = this._targetView; this._targetView = ''; } await this.openProject(selectedID, epoch); }
      else if (this._targetCustomerRef) await this.preselectProjectCustomer(epoch);
    } catch (error) {
      if (!this.current(epoch) || draftAccount() !== account) return;
      this._loaded = false;
      this.clearProtected();
      this.setData({ loading: false, authorizationLoading: false, authorizationDenied: error.statusCode === 403, projectLoadFailed: true, loginRequired: error.statusCode === 401, error: error.statusCode === 403 ? (error.message || '暂无私人项目管理权限，请联系管理员。') : '私人项目暂不可用，请稍后重试。' });
    }
  },

  stopProjectListObservation(invalidate = true) {
    clearTimeout(this._projectListCoverTimer);
    this._projectListCoverTimer = null;
    if (this._projectListObserver) this._projectListObserver.disconnect();
    this._projectListObserver = null;
    if (invalidate) {
      this._projectPreviewVisible = null;
      this._projectListPreviewRequest = (this._projectListPreviewRequest || 0) + 1;
      this._projectListPreviewContext = null;
    }
  },
  observeProjectListPreviews() {
    if (this.data.pageView !== 'list' || this._visible === false || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    this.stopProjectListObservation(false);
    const epoch = this._epoch, generation = this._projectListGeneration;
    const create = typeof this.createIntersectionObserver === 'function' ? options => this.createIntersectionObserver(options)
      : typeof wx.createIntersectionObserver === 'function' ? options => wx.createIntersectionObserver(this, options) : null;
    if (!create) {
      this._projectPreviewVisible = null;
      this._projectListPreviewPromise = this.hydrateProjectListPreviews(epoch, generation);
      this.measureProjectListPreviews();
      return this._projectListPreviewPromise;
    }
    this._projectPreviewVisible = new Set();
    const observer = create({ observeAll: true, thresholds: [0] });
    this._projectListObserver = observer;
    // If native observation never reports a visible card, use the bounded first screen.
    this._projectListCoverTimer = setTimeout(() => {
      this._projectListCoverTimer = null;
      if (this._projectListObserver !== observer || !this.current(epoch)
        || generation !== this._projectListGeneration || this.data.pageView !== 'list') return;
      this._projectPreviewVisible = null;
      this._projectListPreviewPromise = this.hydrateProjectListPreviews(epoch, generation);
    }, PROJECT_LIST_OBSERVER_FALLBACK_MS);
    observer.relativeToViewport({ top: 100, bottom: 200 }).observe('.project-row', result => {
      if (this._projectListObserver !== observer || !this.current(epoch) || generation !== this._projectListGeneration || this.data.pageView !== 'list') return;
      const id = String(result.dataset && result.dataset.id || '');
      if (!id) {
        if (result.intersectionRatio > 0 && typeof wx.createSelectorQuery === 'function') {
          this.stopProjectListObservation(false);
          this.measureProjectListPreviews();
        }
        return;
      }
      if (!this._projectPreviewVisible) this._projectPreviewVisible = new Set();
      if (result.intersectionRatio > 0) {
        clearTimeout(this._projectListCoverTimer);
        this._projectListCoverTimer = null;
        this._projectPreviewVisible.add(id);
      } else {
        this._projectPreviewVisible.delete(id);
      }
      this._projectListPreviewPromise = this.hydrateProjectListPreviews(epoch, generation);
    });
  },
  measureProjectListPreviews() {
    if (this._projectListObserver || this.data.pageView !== 'list' || typeof wx.createSelectorQuery !== 'function' || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const epoch = this._epoch, generation = this._projectListGeneration;
    const info = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    wx.createSelectorQuery().selectAll('.project-row').fields({ rect: true, dataset: true }, rows => {
      if (!this.current(epoch) || generation !== this._projectListGeneration || this.data.pageView !== 'list') return;
      this._projectPreviewVisible = new Set((rows || []).filter(row => row.bottom > -100 && row.top < Number(info.windowHeight || 800) + 200).map(row => String(row.dataset && row.dataset.id || '')));
      this._projectListPreviewPromise = this.hydrateProjectListPreviews(epoch, generation);
    }).exec();
  },
  downloadProjectListCover(target) {
    // 页面隐藏或换查询只失效展示归属，在途下载仍占用同一容量，返回时可接回同一请求。
    const pool = this._projectCoverPool || (this._projectCoverPool = { active: 0, jobs: new Map(), queue: [] });
    const owner = { token: this._token, account: draftAccount(), generation: this._protectedGeneration || 0 };
    const key = JSON.stringify([owner.token, owner.account, owner.generation, target.project_id, target.preview_media_id]);
    if (pool.jobs.has(key)) return pool.jobs.get(key).promise;
    const job = { key, owner, projectID: target.project_id, mediaID: target.preview_media_id };
    job.promise = new Promise((resolve, reject) => { job.resolve = resolve; job.reject = reject; });
    pool.jobs.set(key, job); pool.queue.push(job);
    this.drainProjectCoverQueue();
    return job.promise;
  },
  drainProjectCoverQueue() {
    const pool = this._projectCoverPool;
    if (!pool) return;
    while (pool.active < PROJECT_LIST_PREVIEW_WORKERS && pool.queue.length) {
      const job = pool.queue.shift(), context = this._projectListPreviewContext;
      const allowed = context && this.current(context.epoch) && this.data.pageView === 'list' && !this.data.accessRecheckRequired
        && !this.data.authorizationLoading && !this.data.authorizationDenied && !this.data.loginRequired
        && this._token === job.owner.token && draftAccount() === job.owner.account && (this._protectedGeneration || 0) === job.owner.generation
        && (this.data.projects || []).some(item => item.project_id === job.projectID && item.preview_media_id === job.mediaID && item.search_visible !== false);
      if (!allowed) {
        pool.jobs.delete(job.key); job.reject(Object.assign(new Error('封面请求已失效'), { cancelled: true })); continue;
      }
      pool.active++;
      const request = (async () => api.downloadProjectNoteMedia(job.projectID, job.mediaID, 'thumb'))();
      request.then(job.resolve, job.reject).finally(() => {
        pool.active--; pool.jobs.delete(job.key); this.drainProjectCoverQueue();
      });
    }
  },
  async hydrateProjectListPreviews(epoch, listGeneration) {
    const active = this._projectListPreviewContext;
    if (active && active.running && active.epoch === epoch && active.listGeneration === listGeneration && active.token === this._token && active.account === draftAccount() && active.generation === (this._protectedGeneration || 0)) return active.promise;
    const launch = {
      epoch, listGeneration, token: this._token, account: draftAccount(),
      generation: this._protectedGeneration || 0, request: (this._projectListPreviewRequest || 0) + 1, running: true,
    };
    this._projectListPreviewRequest = launch.request;
    this._projectListPreviewContext = launch;
    const current = () => this.current(launch.epoch) && this._projectListPreviewRequest === launch.request
      && this._projectListGeneration === launch.listGeneration && this._token === launch.token && draftAccount() === launch.account
      && (this._protectedGeneration || 0) === launch.generation && this.data.pageView === 'list';
    if (!current()) { launch.running = false; return; }
    const seen = new Set();
    const next = () => {
      const rows = (this.data.projects || []).filter(item => item.search_visible !== false);
      const visible = this._projectPreviewVisible;
      return (visible ? rows.filter(item => visible.has(item.project_id)) : rows.slice(0, PROJECT_LIST_PREVIEW_LIMIT))
        .find(item => !seen.has(item.project_id) && item.preview_media_id && !item.preview_error && (!item.preview_path || !localFileUsable(item.preview_path)));
    };
    const update = (target, patch) => {
      if (!current()) return;
      this.setData({ projects: (this.data.projects || []).map(item => item.project_id === target.project_id && item.preview_media_id === target.preview_media_id ? Object.assign({}, item, patch) : item) });
    };
    const consume = async () => {
      while (current()) {
        const target = next(); if (!target) return;
        seen.add(target.project_id);
        update(target, { preview_path: '', preview_loading: true, preview_error: '' });
        try {
          const path = await this.downloadProjectListCover(target);
          update(target, { preview_path: path, preview_loading: false, preview_error: '' });
        } catch (error) {
          if (!current()) return;
          if (error && error.cancelled) { update(target, { preview_loading: false }); continue; }
          const status = Number(error && error.statusCode);
          if (status === 401 || status === 403) { this.handleNoteMediaAccessFailure(status); return; }
          update(target, { preview_path: '', preview_loading: false, preview_error: '缩略图暂时无法显示' });
        }
      }
    };
    launch.promise = Promise.all(Array.from({ length: PROJECT_LIST_PREVIEW_WORKERS }, () => consume())).finally(() => { launch.running = false; if (current() && next()) return this.hydrateProjectListPreviews(epoch, listGeneration); });
    return launch.promise;
  },
  resumeProjectListPreviews() {
    if (this.data.pageView !== 'list') return;
    this.setData({ projects: (this.data.projects || []).map(item => item.preview_loading || item.preview_error ? Object.assign({}, item, { preview_loading: false, preview_error: '' }) : item) });
    return this.observeProjectListPreviews();
  },
  projectListPreviewLoadError(event) {
    const dataset = event.currentTarget.dataset || {};
    const projectID = String(dataset.projectId || ''), failedMediaID = String(dataset.mediaId || ''), failedPath = String(dataset.path || '');
    const context = this._projectListPreviewContext;
    if (!context || context.epoch !== this._epoch || !this.current(context.epoch) || context.request !== this._projectListPreviewRequest
      || context.listGeneration !== this._projectListGeneration || context.token !== this._token || context.account !== draftAccount()
      || context.generation !== (this._protectedGeneration || 0) || this.data.pageView !== 'list') return;
    this.setData({ projects: (this.data.projects || []).map(item => item.project_id === projectID
      && item.preview_media_id === failedMediaID && item.preview_path === failedPath
      ? Object.assign({}, item, { preview_path: '', preview_loading: false, preview_error: '缩略图暂时无法显示' }) : item) });
  },

  setProjectName(event) {
    if (this.data.busy || this.data.projectCreatePending || this.data.selectedProject?.project_id) return;
    const projectName = value(event);
    // 项目名称支持 100 个 UTF-16 单位，笔记标题的接口最多 80 个 Unicode 字符。
    const nameCharacters = Array.from(projectName.trim());
    const noteTitle = nameCharacters.slice(0, 80).join('');
    this.setData({ projectName, noteTitle, projectNameTitleLimited: nameCharacters.length > 80, ...this.noteLayoutPatch(this.data.noteMedia, { title: noteTitle }) },
      () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  setOwnerID(event) { if (this.data.projectCreatePending || this.data.busy || this.data.selectedProject?.project_id) return; const index = Number(event.detail.value) || 0, choice = this.data.ownerChoices[index]; this.setData({ ownerIndex: index, ownerID: choice && choice.owner_id || this.data.owners[index] || '' }); },
  setNoteTitle(event) { const title = value(event); this.setData({ noteTitle: title, noteSendReady: false, ...this.noteLayoutPatch(this.data.noteMedia, { title }) }, () => this.setData({ noteDirty: this.hasUnsavedChanges() })); },
  editStructuredText(event) {
    const index = Number(event.currentTarget.dataset.index);
    const { note, editableNoteTexts: rows } = this.data;
    if (this.data.pageView !== 'editor' || this.data.historyMode || !note || !rows.some(row => row.index === index)) return;
    const text = String(event.detail.value || '');
    const doc = JSON.parse(this.data.noteBody);
    if (index === doc.blocks.length) {
      if (!text) return;
      doc.blocks.push({ kind: 'paragraph', text });
    } else {
      doc.blocks[index].text = text;
    }
    this.setData({ noteBody: JSON.stringify(doc), editableNoteTexts: rows.map(row => row.index === index ? { index, text } : row), noteSendReady: false },
      () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  setNoteBody(event) { if (!this.data.bodyReadOnly && !(this.data.newProjectNote && this.data.busy)) { const noteBody = String(event.detail && event.detail.value || ''); this._noteCursor = Number(event.detail && event.detail.cursor); this.setData({ noteBody, noteSendReady: false, ...this.noteLayoutPatch(this.data.noteMedia, { description: noteBody }) }, () => this.setData({ noteDirty: this.hasUnsavedChanges() })); } },
  cloneNoteBlocks() { return (this.data.noteBlocks || []).map(block => ({ ...block, ...(Array.isArray(block.items) ? { items: block.items.slice() } : {}) })); },
  applyNoteBlocks(blocks, media = this.data.noteMedia) {
    if (this.data.bodyReadOnly) return;
    const visibleBlocks = withVisibleMediaBlocks(blocks, media);
    this.setData({
      noteBlocks: decorateNoteBlocks(visibleBlocks, media), noteBody: projectArticleBody(visibleBlocks),
      noteStructuredEdited: true, noteSendReady: false,
    }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  setNoteBlocks(blocks) {
    this.applyNoteBlocks(blocks);
  },
  setNoteBlockText(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block || block.kind === 'image' || block.kind === 'video') return;
    const limited = limitNoteBlockText(block.kind, String(event.detail.value || ''));
    block.text = limited.text;
    this.setNoteBlocks(blocks);
    this.setData({ error: limited.message, notice: '' });
  },
  setNoteBlockCaption(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block || !['image', 'video'].includes(block.kind)) return;
    block.caption = String(event.detail.value || '').slice(0, 80);
    this.setNoteBlocks(blocks);
  },
  setNoteListItem(event) {
    const { index, itemIndex } = event.currentTarget.dataset, blocks = this.cloneNoteBlocks(), block = blocks[Number(index)];
    if (!block || block.kind !== 'list' || block.items[Number(itemIndex)] === undefined) return;
    const limited = limitNoteBlockText('list-item', String(event.detail.value || ''));
    block.items[Number(itemIndex)] = limited.text;
    this.setNoteBlocks(blocks);
    this.setData({ error: limited.message, notice: '' });
  },
  addNoteListItem(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block || block.kind !== 'list') return;
    block.items.push('');
    this.setNoteBlocks(blocks);
  },
  removeNoteListItem(event) {
    const { index, itemIndex } = event.currentTarget.dataset, blocks = this.cloneNoteBlocks(), block = blocks[Number(index)];
    if (!block || block.kind !== 'list' || block.items.length < 2) return;
    block.items.splice(Number(itemIndex), 1);
    this.setNoteBlocks(blocks);
  },
  convertNoteBlock(event) {
    const index = Number(event.currentTarget.dataset.index), target = String(event.currentTarget.dataset.to), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block) return;
    if (target === 'heading') blocks[index] = { kind: 'heading', level: 2, text: block.kind === 'paragraph' ? limitNoteBlockText('heading', block.text).text : '' };
    else if (target === 'quote') blocks[index] = { kind: 'quote', text: block.kind === 'paragraph' || block.kind === 'heading' ? limitNoteBlockText('quote', block.text).text : '' };
    else blocks[index] = { kind: 'paragraph', text: block.kind === 'image' || block.kind === 'video' ? '' : limitNoteBlockText('paragraph', block.text).text };
    if (blocks[index].text && !block.kind.includes('image') && !block.kind.includes('video')) {
      const message = limitNoteBlockText(target === 'heading' ? 'heading' : target === 'quote' ? 'quote' : 'paragraph', block.text).message;
      this.setNoteBlocks(blocks);
      if (message) this.setData({ error: message, notice: '' });
      return;
    }
    this.setNoteBlocks(blocks);
  },
  setNoteHeadingLevel(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block || block.kind !== 'heading') return;
    block.level = String(event.currentTarget.dataset.level) === '3' ? 3 : 2;
    this.setNoteBlocks(blocks);
  },
  toggleNoteListOrdered(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks(), block = blocks[index];
    if (!block || block.kind !== 'list') return;
    block.ordered = !block.ordered;
    this.setNoteBlocks(blocks);
  },
  moveNoteBlock(event) {
    const index = Number(event.currentTarget.dataset.index), step = Number(event.currentTarget.dataset.step), blocks = this.cloneNoteBlocks(), target = index + step;
    if (!blocks[index] || target < 0 || target >= blocks.length) return;
    [blocks[index], blocks[target]] = [blocks[target], blocks[index]];
    this.setNoteBlocks(blocks);
  },
  removeNoteBlock(event) {
    const index = Number(event.currentTarget.dataset.index), blocks = this.cloneNoteBlocks();
    if (!blocks[index]) return;
    const removed = blocks[index];
    blocks.splice(index, 1);
    if (!blocks.length) blocks.push(textBlock(''));
    const removedID = ['image', 'video'].includes(removed.kind) ? mediaID(removed) : '';
    const stillReferenced = removedID && blocks.some(block => ['image', 'video'].includes(block.kind) && mediaID(block) === removedID);
    if (removedID && !stillReferenced) {
      const beforeCover = this.noteDraft().cover_media_id;
      const remainingMedia = this.data.noteMedia.filter(item => mediaID(item) !== removedID);
      if (removedID === beforeCover) {
        this._noteCoverRemoved = true;
        const firstImage = remainingMedia.find(item => item.kind === 'image');
        this._noteNewCoverID = firstImage ? mediaID(firstImage) : '';
      }
      this.applyNoteBlocks(blocks, remainingMedia);
      this.setData({ noteMedia: remainingMedia }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
      return;
    }
    this.applyNoteBlocks(blocks);
  },
  insertNoteBlock(event) {
    const kind = String(event.currentTarget.dataset.kind), blocks = this.cloneNoteBlocks();
    if (kind === 'heading') blocks.push({ kind: 'heading', level: 2, text: '' });
    else if (kind === 'quote') blocks.push({ kind: 'quote', text: '' });
    else if (kind === 'unordered_list') blocks.push({ kind: 'list', ordered: false, items: [''] });
    else if (kind === 'ordered_list') blocks.push({ kind: 'list', ordered: true, items: [''] });
    else blocks.push(textBlock(''));
    this.setNoteBlocks(blocks);
  },
  addNoteMediaBlock(event) {
    const id = String(event.currentTarget.dataset.id), asset = (this.data.noteMedia || []).find(item => mediaID(item) === id);
    if (!asset || !['image', 'video'].includes(asset.kind)) return;
    this.setNoteBlocks(this.cloneNoteBlocks().concat([{ kind: asset.kind, media_id: id, caption: '' }]));
  },
  showNoteBlockMenu() {
    wx.showActionSheet({
      itemList: ['段落', '小标题', '引用', '无序列表', '编号列表'],
      success: result => this.insertNoteBlock({ currentTarget: { dataset: { kind: ['paragraph', 'heading', 'quote', 'unordered_list', 'ordered_list'][result.tapIndex] } } }),
    });
  },
  focusNoteBody() { this.setData({ noteBodyFocused: true }); },
  onNoteBodyBlur(event) { this._noteCursor = Number(event.detail && event.detail.cursor); this.setData({ noteBodyFocused: false }); },
  onNoteKeyboardHeight(event) { this.setData({ keyboardHeight: Math.max(0, Number(event.detail && event.detail.height) || 0) }); },
  onNoteGalleryChange(event) {
    this.setData({ galleryPositions: Object.assign({}, this.data.galleryPositions, { [event.currentTarget.dataset.key]: Number(event.detail.current) || 0 }) });
  },
  onContentGalleryChange(event) {
    const patch = galleryChangePatch(this.data.previewPresentation, event.detail, 'previewPresentation');
    if (patch) this.setData(patch);
  },
  playContentVideo(event) {
    const key = String(event.currentTarget.dataset.playerKey || '');
    if (key) this.setData({ ['previewVideoStarted.' + key]: true });
  },
  mediaError(event) {
    const key = String(event.currentTarget.dataset.errorKey || '');
    if (key) this.setData({ ['previewMediaErrors.' + key]: '素材加载失败，可重试' });
  },
  retryMedia(event) {
    const id = String(event.currentTarget.dataset.mediaId || '');
    if (!id) return;
    this.setData({ noteMedia: (this.data.noteMedia || []).map(item => mediaID(item) === id ? Object.assign({}, item, { local_path: '', preview_error: '', preview_loading: false }) : item) }, () => this.previewNote());
  },
  videoState() {},
  rebuildContentPreview(sourceMedia, galleryIndex) {
    const view = this.data.previewPresentation;
    if (!view) return;
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const previewPresentation = buildContentPresentation({
      title: view.title || this.data.noteTitle || '',
      body: this.data.previewBody || '',
      body_format: this.data.previewBodyFormat || 'plain',
      presentation: view.kind,
      cover: view.poster ? { url: view.poster } : null,
    }, sourceMedia, windowInfo, { prefix: 'note-preview', galleryIndex, descriptionExpanded: !!view.descriptionExpanded });
    this.setData({ previewPresentation });
  },
  onContentVideoMetadata(event) {
    const view = this.data.previewPresentation;
    const detail = event && event.detail || {};
    const width = Number(detail.width || detail.videoWidth || 0), height = Number(detail.height || detail.videoHeight || 0);
    const id = String(event && event.currentTarget && event.currentTarget.dataset.mediaId || '');
    if (!view || !id || width <= 0 || height <= 0) return;
    if (view.kind === 'gallery') {
      // 保留真实像素尺寸供本地预览使用，画框沿用首屏尺寸。
      const patch = {};
      view.media.forEach((item, index) => {
        if (item.media_id !== id || item.intrinsicWidth === width && item.intrinsicHeight === height) return;
        patch['previewPresentation.media[' + index + '].intrinsicWidth'] = width;
        patch['previewPresentation.media[' + index + '].intrinsicHeight'] = height;
      });
      if (Object.keys(patch).length) this.setData(patch);
      return;
    }
    const seen = new Set();
    const sourceMedia = (view.media || []).concat(view.blocks || []).filter(item => item && ['image', 'video'].includes(item.kind) && !seen.has(item.media_id) && seen.add(item.media_id)).map(item => ({
      ...item,
      width: Number(item.intrinsicWidth) || Number(item.width) || 0,
      height: Number(item.intrinsicHeight) || Number(item.height) || 0,
    }));
    const current = sourceMedia.find(item => item.media_id === id);
    if (!current || Number(current.width) === width && Number(current.height) === height) return;
    const updatedMedia = sourceMedia.map(item => item.media_id === id ? { ...item, width, height } : item);
    this.rebuildContentPreview(updatedMedia, view.galleryIndex || 0);
  },
  videoProgress() {},
  videoRate() {},
  videoFullscreen() {},
  toggleContentDescription() {
    const view = this.data.previewPresentation;
    if (this.data.editorMode !== 'preview' || !view?.bodyExpandable) return;
    this.setData({ previewPresentation: { ...view, descriptionExpanded: !view.descriptionExpanded } });
  },
  onResize(event) {
    const size = event.size || {}, windowInfo = { windowWidth: size.windowWidth, windowHeight: size.windowHeight };
    const previewMedia = fitNoteMedia(this.data.previewMedia, windowInfo), versionMedia = fitNoteMedia(this.data.versionMedia, windowInfo);
    this.setData({ previewMedia, versionMedia, previewMediaGroups: groupNoteImages(previewMedia, previewMedia, windowInfo), versionMediaGroups: groupNoteImages(versionMedia, versionMedia, windowInfo), previewBlocks: fitNoteBlocks(this.data.previewBlocks, previewMedia, windowInfo), versionBlocks: fitNoteBlocks(this.data.versionBlocks, versionMedia, windowInfo) });
  },
  onNoteVideoMetadata(event) {
    const context = event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.context;
    if (context && (!this.fixedVersionMediaCurrent(this._versionMediaContext) || context !== this.data.versionMediaContext)) return;
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const previewMedia = noteVideoMetadata(this.data.previewMedia, event, windowInfo), versionMedia = noteVideoMetadata(this.data.versionMedia, event, windowInfo);
    this.setData({ previewMedia, versionMedia, previewMediaGroups: groupNoteImages(previewMedia, previewMedia, windowInfo), versionMediaGroups: groupNoteImages(versionMedia, versionMedia, windowInfo), previewBlocks: fitNoteBlocks(this.data.previewBlocks, previewMedia, windowInfo), versionBlocks: fitNoteBlocks(this.data.versionBlocks, versionMedia, windowInfo) });
  },
  editNote() {
    this._notePreviewRequest = (this._notePreviewRequest || 0) + 1;
    this.setData({ editorMode: 'edit', previewLoading: false, previewError: '', previewBody: '', previewBlocks: [], previewMedia: [], previewDocuments: [], previewMediaGroups: [], galleryPositions: {}, keyboardHeight: 0 });
    if (this._visible !== false && typeof wx.pageScrollTo === 'function') wx.pageScrollTo({ scrollTop: this._editorScrollTop || 0, duration: 0 });
  },
  async previewNote() {
    const project = this.data.selectedProject;
    if (!project || this.data.pageView !== 'editor' || this.data.busy || this.data.previewLoading) return;
    const draft = this.noteDraft(), signature = this.noteFormSignature();
    const epoch = this._epoch, projectRequest = this._projectRequest;
    const request = this._notePreviewRequest = (this._notePreviewRequest || 0) + 1;
    this.setData({ editorMode: 'preview', previewLoading: true, previewError: '', previewBody: '', previewBlocks: [], previewMedia: [], previewDocuments: [], previewMediaGroups: [], galleryPositions: {}, keyboardHeight: 0 });
    if (typeof wx.hideKeyboard === 'function') wx.hideKeyboard();
    this.scrollPage('preview');
    const current = () => this.current(epoch) && request === this._notePreviewRequest
      && this.data.pageView === 'editor' && this.data.editorMode === 'preview' && signature === this.noteFormSignature();
    try {
      // 预览复用固定版本的私有媒体与正文渲染，不写草稿或创建对外版本。
      const presentation = await this.fixedVersionPresentation(project.project_id, Object.assign({}, draft, { media: this.data.noteMedia }), epoch, projectRequest);
      if (!current() || !presentation) return;
      // 兜底：结构化正文若没渲染出块但仍有纯文本正文，按段落渲染，避免预览出现空白纸。
      let blocks = presentation.blocks || [];
      if (!blocks.length && draft.body_format === 'article_v2' && draft.body && String(draft.body).trim() && !/^\s*[{\[]/.test(String(draft.body))) {
        blocks = [{ kind: 'paragraph', text: String(draft.body), className: 'article-paragraph', key: 'preview-fallback' }];
      }
      // 图文/视频统一复用内容创作的阅读呈现（小红书图集 / 视频作品），纯文字仍用 note-document。
      const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
      const viewMedia = (this.data.noteMedia || []).map(item => ({ media_id: mediaID(item), kind: item.kind, url: item.local_path || '', width: item.width, height: item.height, caption: item.caption || '' }));
      const images = viewMedia.filter(item => item.kind === 'image');
      const videos = viewMedia.filter(item => item.kind === 'video');
      let previewPresentation = null;
      if (draft.body_format === 'article_v2') {
        // Structured notes keep every block and its original ordering. A
        // video inserted into an existing note must not select a single-video view.
        const completeMedia = (presentation.media || []).map(item => ({ ...item, url: item.local_path || item.url || '' }));
        const cover = completeMedia.find(item => item.media_id === draft.cover_media_id);
        previewPresentation = buildContentPresentation({ title: draft.title || '', body: draft.body, body_format: draft.body_format, cover: cover || null }, completeMedia, windowInfo, { prefix: 'note-preview' });
      } else if (draft.body_format !== 'rich_text' && videos.length) {
        const poster = images[0];
        previewPresentation = buildContentPresentation({ title: draft.title || '', body: draft.body || '', body_format: draft.body_format || 'plain', presentation: 'video', cover: poster ? { media_id: poster.media_id, url: poster.url } : null, media: [videos[0]].concat(images) }, [videos[0]].concat(images), windowInfo, { prefix: 'note-preview' });
      } else if (draft.body_format !== 'rich_text' && images.length) {
        previewPresentation = buildContentPresentation({ title: draft.title || '', body: draft.body || '', body_format: draft.body_format || 'plain', presentation: 'gallery', media: images }, images, windowInfo, { prefix: 'note-preview' });
      }
      this.setData({ previewLoading: false, previewBodyFormat: draft.body_format, previewBody: draft.body, previewBlocks: blocks,
        previewMedia: presentation.media, previewDocuments: (presentation.media || []).filter(item => item.kind === 'document'),
        previewMediaGroups: presentation.groups, previewPresentation, previewMediaErrors: {}, previewVideoStarted: {} });
    } catch (error) {
      if (current() && !this.handleAuthorizationFailure(error)) this.setData({ previewLoading: false, previewError: error.message || '预览加载失败，内容已保留，请重试。' });
    }
  },
  // T2.2：重开草稿时按 media_id 补缩略图；只补目标项、并发去重、失败收尾，补下载路径不进入保存载荷。
  async hydrateNoteMedia(epoch, projectID, onlyID) {
    if (!projectID) return;
    const instanceID = this.currentDraftInstanceID();
    const sameDraft = () => this.current(epoch) && !!this.data.selectedProject
      && this.data.selectedProject.project_id === projectID && this.currentDraftInstanceID() === instanceID;
    this._hydratingIDs = this._hydratingIDs || new Set();
    // T3.1：本地文件失效时先清空路径，走单项重下；仍可读则直接复用。
    const stale = (this.data.noteMedia || []).filter(item => item.local_path && !localFileUsable(item.local_path));
    if (stale.length) {
      const staleIds = new Set(stale.map(mediaID));
      const nextMedia = this.data.noteMedia.map(item => staleIds.has(mediaID(item)) ? Object.assign({}, item, { local_path: '', preview_error: '', preview_loading: false }) : item);
      this.setData({ noteMedia: nextMedia, noteBlocks: decorateNoteBlocks(this.data.noteBlocks, nextMedia) });
    }
    // private = 只有 media_id、没有类型明细的非封面项：下载后用文件扩展名恢复类型。
    const targets = (this.data.noteMedia || []).filter(item => !item.draft_file && !item.local_path && (item.kind === 'image' || item.kind === 'video' || item.kind === 'document' || item.kind === 'private') && mediaID(item)
      && (!onlyID || mediaID(item) === onlyID) && !this._hydratingIDs.has(instanceID + ':' + mediaID(item)))
      .sort((a, b) => mediaDownloadRank(a.kind) - mediaDownloadRank(b.kind));
    for (const item of targets) {
      const id = mediaID(item);
      // 每项发起前重新核对：可能已被单项重试处理或已补到路径。
      const live = (this.data.noteMedia || []).find(entry => mediaID(entry) === id);
      const key = instanceID + ':' + id;
      if (!live || live.local_path || this._hydratingIDs.has(key)) continue;
      this._hydratingIDs.add(key);
      this.setData({ noteMedia: (this.data.noteMedia || []).map(entry => mediaID(entry) === id ? Object.assign({}, entry, { preview_loading: true, preview_error: '' }) : entry) });
      let update;
      try {
        const variant = item.kind === 'image' ? 'thumb' : undefined;
        const path = await api.downloadProjectNoteMedia(projectID, id, variant);
        if (item.kind === 'private') {
          const kind = inferNoteMediaKind(path, 'private');
          update = kind === 'private'
            ? { local_path: '', preview_error: '', preview_loading: false }
            : { local_path: path, kind, preview_error: '', preview_loading: false };
        } else update = { local_path: path, preview_variant: variant, kind_label: item.kind === 'document' ? documentKindLabel(item) : '', preview_error: '', preview_loading: false };
      }
      catch (error) {
        const status = Number(error && error.statusCode);
        this._hydratingIDs.delete(key);
        // 媒体鉴权终态：与上传/重验同口径，仅当前身份才清空并终止；旧身份迟到响应不得动新状态。
        if ([401, 403].includes(status)) {
          if (sameDraft()) this.handleNoteMediaAccessFailure(status);
          else {
            this.setData({ noteMedia: (this.data.noteMedia || []).map(entry => mediaID(entry) === id ? Object.assign({}, entry, { preview_loading: false }) : entry) });
            if (this._hydrateResumePending) { this._hydrateResumePending = false; Promise.resolve().then(() => this.resumeNoteMediaPreviews()); }
          }
          return;
        }
        update = { preview_error: item.kind === 'video' ? '视频加载失败，可重试' : '素材暂时无法显示', preview_loading: false };
      }
      this._hydratingIDs.delete(key);
      // 跨前后台/切页后 epoch 变化：不写旧页面，但要把占位收尾，等回前台重新补下载。
      if (!sameDraft()) {
        const nextMedia = (this.data.noteMedia || []).map(entry => mediaID(entry) === id ? Object.assign({}, entry, { preview_loading: false, local_path: entry.local_path || '' }) : entry);
        this.setData({ noteMedia: nextMedia, noteBlocks: decorateNoteBlocks(this.data.noteBlocks, nextMedia) });
        if (this._hydrateResumePending) { this._hydrateResumePending = false; Promise.resolve().then(() => this.resumeNoteMediaPreviews()); }
        return;
      }
      const nextMedia = (this.data.noteMedia || []).map(entry => mediaID(entry) === id ? Object.assign({}, entry, update) : entry);
      this.setData({ noteMedia: nextMedia, noteBlocks: decorateNoteBlocks(this.data.noteBlocks, nextMedia) });
    }
    if (this._hydrateResumePending && this._hydratingIDs.size === 0) {
      this._hydrateResumePending = false;
      Promise.resolve().then(() => this.resumeNoteMediaPreviews());
    }
  },
  measureVisibleNoteRows() {
    if (this._noteRowScan || typeof wx.createSelectorQuery !== 'function' || (this.data.notes || []).length <= NOTE_ROW_PREVIEW_LIMIT) return;
    const projectID = this.data.selectedProject && this.data.selectedProject.project_id;
    const epoch = this._epoch, request = this._projectRequest, scan = {};
    const current = () => this.current(epoch) && request === this._projectRequest
      && this.data.pageView === 'detail' && this.data.selectedProject && this.data.selectedProject.project_id === projectID;
    this._noteRowScan = scan;
    const release = () => { if (this._noteRowScan === scan) this._noteRowScan = null; };
    wx.createSelectorQuery().selectAll('.note-content-row').fields({ rect: true, dataset: true }, rows => {
      if (!current()) { release(); return; }
      const info = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
      const visible = new Set((rows || []).filter(row => row.bottom > -100 && row.top < Number(info.windowHeight || 800) + 200)
        .map(row => String(row.dataset && row.dataset.id || '')));
      Promise.resolve(this._noteRowPreviewPromise).then(() => {
        if (!current() || !visible.size) return;
        this._noteRowPreviewPromise = this.hydrateNoteRowPreviews(epoch, request, projectID, visible);
        return this._noteRowPreviewPromise;
      }).finally(release);
    }).exec();
  },
  async hydrateNoteRowPreviews(epoch, projectRequest, projectID, visible) {
    const launch = {
      epoch, projectRequest, projectID, token: this._token, account: draftAccount(),
      generation: this._protectedGeneration || 0, request: (this._noteRowPreviewRequest || 0) + 1,
    };
    this._noteRowPreviewRequest = launch.request;
    this._noteRowPreviewContext = launch;
    const current = () => this.current(launch.epoch)
      && this._noteRowPreviewRequest === launch.request
      && this._projectRequest === launch.projectRequest
      && this._token === launch.token && draftAccount() === launch.account
      && (this._protectedGeneration || 0) === launch.generation
      && this.data.pageView === 'detail' && !!this.data.selectedProject
      && this.data.selectedProject.project_id === launch.projectID;
    if (!current()) return;
    const rows = this.data.notes || [];
    const candidates = visible ? rows.filter(item => visible.has(item.note_id)) : rows.slice(0, NOTE_ROW_PREVIEW_LIMIT);
    const targets = candidates.filter(item => item.preview_media_id && !item.preview_error
      && (!item.preview_path || !localFileUsable(item.preview_path)));
    if (!targets.length) return;
    const targetIDs = new Set(targets.map(item => item.note_id));
    this.setData({ notes: (this.data.notes || []).map(item => targetIDs.has(item.note_id)
      ? Object.assign({}, item, { preview_path: localFileUsable(item.preview_path) ? item.preview_path : '', preview_loading: true, preview_error: '' }) : item) });
    let cursor = 0;
    const update = (target, patch) => {
      if (!current()) return;
      this.setData({ notes: (this.data.notes || []).map(item => item.note_id === target.note_id && item.preview_media_id === target.preview_media_id
        ? Object.assign({}, item, patch) : item) });
    };
    const consume = async () => {
      while (cursor < targets.length && current()) {
        const target = targets[cursor++];
        try {
          const path = await api.downloadProjectNoteMedia(launch.projectID, target.preview_media_id, 'thumb');
          update(target, { preview_path: path, preview_loading: false, preview_error: '' });
        } catch (error) {
          if (!current()) return;
          const status = Number(error && error.statusCode);
          if (status === 401 || status === 403) {
            this.handleNoteMediaAccessFailure(status);
            return;
          }
          update(target, { preview_path: '', preview_loading: false, preview_error: '缩略图暂时无法显示' });
        }
      }
    };
    await Promise.all(Array.from({ length: Math.min(NOTE_ROW_PREVIEW_WORKERS, targets.length) }, () => consume()));
  },
  resumeNoteRowPreviews() {
    const project = this.data.selectedProject;
    if (!project || this.data.pageView !== 'detail') return;
    // 每次回到前台最多重试一轮首屏缩略图；不在 error 回调中立即重试，避免损坏文件形成循环。
    const resumable = new Set((this.data.notes || []).slice(0, NOTE_ROW_PREVIEW_LIMIT).filter(item => item.preview_media_id).map(item => item.note_id));
    this.setData({ notes: (this.data.notes || []).map(item => resumable.has(item.note_id) && (item.preview_loading || item.preview_error)
      ? Object.assign({}, item, { preview_loading: false, preview_error: '' }) : item) });
    this._noteRowPreviewPromise = this.hydrateNoteRowPreviews(this._epoch, this._projectRequest, project.project_id);
    this.measureVisibleNoteRows();
    return this._noteRowPreviewPromise;
  },
  noteRowPreviewLoadError(event) {
    const dataset = event.currentTarget.dataset || {};
    const noteID = String(dataset.id || ''), failedMediaID = String(dataset.mediaId || ''), failedPath = String(dataset.path || '');
    const context = this._noteRowPreviewContext, project = this.data.selectedProject;
    if (!context || !this.current(this._epoch) || context.request !== this._noteRowPreviewRequest
      || context.account !== draftAccount() || context.generation !== (this._protectedGeneration || 0)
      || !project || project.project_id !== context.projectID || this.data.pageView !== 'detail') return;
    this.setData({ notes: (this.data.notes || []).map(item => item.note_id === noteID
      && item.preview_media_id === failedMediaID && item.preview_path === failedPath
      ? Object.assign({}, item, { preview_path: '', preview_loading: false, preview_error: '缩略图暂时无法显示' }) : item) });
  },
  // 回前台/重验后恢复未完成的缩略图下载（含被 epoch 中断的「加载中」项）。
  resumeNoteMediaPreviews() {
    const project = this.data.selectedProject;
    if (!project || this.data.pageView !== 'editor') return;
    const items = this.data.noteMedia || [];
    const pending = items.filter(item => !item.local_path && (item.kind === 'image' || item.kind === 'video' || item.kind === 'private') && mediaID(item) && !item.preview_error);
    if (!pending.length) return;
    // 还有下载在途：登记待恢复，等它们收尾后再跑，避免被并发去重直接跳过。
    if (this._hydratingIDs && this._hydratingIDs.size) { this._hydrateResumePending = true; return; }
    const ids = new Set(pending.map(item => mediaID(item)));
    this.setData({ noteMedia: (this.data.noteMedia || []).map(entry => ids.has(mediaID(entry)) ? Object.assign({}, entry, { preview_loading: false }) : entry) });
    void this.hydrateNoteMedia(this._epoch, project.project_id);
  },
  retryNoteMediaPreview(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const project = this.data.selectedProject;
    const item = (this.data.noteMedia || []).find(entry => mediaID(entry) === id);
    if (!project || !item || this.data.busy) return;
    if (item.draft_file) return this.setData({ error: '该临时素材无法预览，请移除后重新添加。' });
    if (this._hydratingIDs && this._hydratingIDs.has(id)) return;
    this.setData({ noteMedia: this.data.noteMedia.map(entry => mediaID(entry) === id ? Object.assign({}, entry, { preview_error: '', preview_loading: false }) : entry) });
    void this.hydrateNoteMedia(this._epoch, project.project_id, id);
  },
  noteMediaLoadError(event) {
    const id = String(event.currentTarget.dataset.id || '');
    this.setData({ noteMedia: (this.data.noteMedia || []).map(entry => mediaID(entry) === id ? Object.assign({}, entry, { local_path: '', preview_error: '素材暂时无法显示', preview_loading: false }) : entry) });
  },
  // 在编辑页内播放，始终保留返回入口和未保存内容。
  openNoteVideo(event) {
    const id = String(event.currentTarget.dataset.id || '');
    const item = (this.data.noteMedia || []).find(entry => mediaID(entry) === id);
    if (!item || item.kind !== 'video' || !item.local_path || !this.current(this._epoch)) return;
    const instanceID = this.ensureDraftInstance();
    const generation = this._noteVideoPreviewGeneration = (this._noteVideoPreviewGeneration || 0) + 1;
    this._noteVideoPreviewLaunch = {
      token: this._token, account: draftAccount(), epoch: this._epoch,
      protectedGeneration: this._protectedGeneration || 0, instanceID,
      projectID: this.data.selectedProject && this.data.selectedProject.project_id,
      mediaID: id, src: item.local_path, generation,
    };
    this.setData({ noteVideoPreview: { media_id: id, src: item.local_path, poster: item.thumb_path || '', fit: portraitVideo(item) ? 'cover' : 'contain', generation } });
  },
  closeNoteVideoPreview() {
    if (this.data.noteVideoPreview && typeof wx.createVideoContext === 'function') wx.createVideoContext('noteEditorVideoPreview', this).pause();
    this._noteVideoPreviewGeneration = (this._noteVideoPreviewGeneration || 0) + 1;
    this._noteVideoPreviewLaunch = null;
    if (this.data.noteVideoPreview) this.setData({ noteVideoPreview: null });
  },
  noteEditorVideoMetadata(event) {
    const preview = this.data.noteVideoPreview;
    const dataset = event.currentTarget.dataset;
    if (!preview || Number(dataset.generation) !== preview.generation || dataset.src !== preview.src || !this.current(this._epoch)) return;
    const { width, height } = event.detail || {};
    if (!(width > 0 && height > 0)) return;
    const fit = height > width ? 'cover' : 'contain';
    if (fit !== preview.fit) this.setData({ 'noteVideoPreview.fit': fit });
  },
  noteVideoPreviewError(event) {
    const launch = this._noteVideoPreviewLaunch;
    const dataset = event && event.currentTarget && event.currentTarget.dataset;
    if (!launch || !dataset || Number(dataset.generation) !== launch.generation || dataset.id !== launch.mediaID || dataset.src !== launch.src
      || !this.current(launch.epoch) || launch.token !== this._token || launch.account !== draftAccount()
      || launch.protectedGeneration !== (this._protectedGeneration || 0) || launch.instanceID !== this.currentDraftInstanceID()
      || launch.projectID !== (this.data.selectedProject && this.data.selectedProject.project_id)) return;
    this.closeNoteVideoPreview();
    this.setData({ noteMedia: (this.data.noteMedia || []).map(entry => mediaID(entry) === launch.mediaID && entry.local_path === launch.src ? Object.assign({}, entry, { local_path: '', preview_error: '视频加载失败', preview_loading: false }) : entry) });
  },
  async openImage(event) {
    // 长按拖动后的那一下点击不当成看大图（与内容编辑页的 openGalleryImage 一致）。
    if (this._galleryLongPressed) { this._galleryLongPressed = false; return; }
    const context = event.currentTarget.dataset.context;
    if (context && (!this.fixedVersionMediaCurrent(this._versionMediaContext) || context !== this.data.versionMediaContext)) return;
    const id = String(event.currentTarget.dataset.id || '');
    const media = this.data.pageView === 'version' ? this.data.versionMedia : this.data.editorMode === 'preview' ? this.data.previewMedia : this.data.noteMedia;
    const images = (media || []).filter(item => item.kind === 'image' && item.local_path);
    const selected = images.find(item => mediaID(item) === id);
    if (!selected) return;
    const show = (current, urls) => wx.previewImage({ current, urls, fail: () => this.setData({ error: '图片打开失败，请重新预览。' }) });
    if (!selected.preview_variant) {
      show(selected.local_path, images.map(item => item.local_path));
      return;
    }
    const project = this.data.selectedProject;
    if (!project || this._noteImageRequest || !this.current(this._epoch)) return;
    const epoch = this._epoch, instanceID = this.currentDraftInstanceID(), pageView = this.data.pageView, attempt = {};
    const current = () => this.current(epoch) && project.project_id === (this.data.selectedProject && this.data.selectedProject.project_id)
      && pageView === this.data.pageView && instanceID === this.currentDraftInstanceID()
      && (!context || this.fixedVersionMediaCurrent(this._versionMediaContext) && context === this.data.versionMediaContext);
    this._noteImageRequest = attempt;
    this.setData({ notice: '正在加载高清图片…' });
    try {
      const path = await api.downloadProjectNoteMedia(project.project_id, id);
      if (current()) { this.setData({ notice: '' }); show(path, [path]); }
    } catch (error) {
      if (!current()) return;
      const status = Number(error && error.statusCode);
      if (status === 401 || status === 403) this.handleNoteMediaAccessFailure(status);
      else this.setData({ notice: '', error: '高清图加载失败，请点击重试。' });
    } finally {
      if (this._noteImageRequest === attempt) this._noteImageRequest = null;
    }
  },
  setFeedbackReply(event) { this.setData({ feedbackReply: value(event) }); },

  setProjectField(event) {
    const field = String(event.currentTarget.dataset.field || '');
    if (!['name', 'location', 'building_area', 'floors', 'style'].includes(field)) return;
    this.setData({ projectEdit: Object.assign({}, this.data.projectEdit, { [field]: value(event) }) });
  },
  async saveProjectDetails() {
    const project = this.data.selectedProject, form = this.data.projectEdit;
    if (!project || this.data.busy) return;
    const metadataError = projectMetadataError(form);
    if (metadataError) { this.setData({ error: metadataError }); return; }
    const area = Number(form.building_area || 0), floors = Number(form.floors || 0);
    if (!Number.isFinite(area) || area < 0 || !Number.isInteger(floors) || floors < 0) { this.setData({ error: '建筑面积须为非负数，层数须为非负整数。' }); return; }
    return this.updateProjectDetails({ name: form.name.trim(), location: String(form.location || '').trim(), building_area: area, floors, style: String(form.style || '').trim() });
  },
  async markProjectRevising() {
    if (this.data.busy || !this.data.selectedProject || this.data.selectedProject.status === 'confirmed') return;
    const epoch = this._epoch, project = this.data.selectedProject, view = this.data.pageView;
    const projectChanged = this._projectFormBaseline != null && this._projectFormBaseline !== this.projectFormSignature();
    if (!await this.confirmDiscardChanges(projectChanged) || !this.current(epoch) || this.data.selectedProject !== project || this.data.pageView !== view || this.data.busy) return;
    if (projectChanged) {
      if (this._saveAttempt && this._saveAttempt.kind === 'update_project') this._saveAttempt = null;
      if (this._loadedFormState) this.setData({ projectEdit: Object.assign({}, this._loadedFormState.projectEdit) });
    }
    return this.updateProjectDetails({ status: 'revising' });
  },
  async updateProjectDetails(patch) {
    const project = this.data.selectedProject; if (!project || this.data.busy) return;
    if (this._saveConflict) { this.setData({ error: '请返回项目并重新打开，核对最新内容后再保存。' }); return; }
    return this.runSaveAttempt(this.newSaveAttempt('update_project', Object.assign({}, patch, { expected_revision: project.revision })));
  },
  async preselectProjectCustomer(epoch) {
    const ref = this._targetCustomerRef, request = this._customerRequest = (this._customerRequest || 0) + 1;
    this.openProjectCreation();
    if (!this.data.newProjectNote) return;
    this.setData({ customerLoading: true });
    try {
      const result = await require('../../utils/customer-link-api').projectCustomers({ visitor: ref, limit: 1 });
      if (!this.current(epoch) || this._targetCustomerRef !== ref || request !== this._customerRequest || !this.data.newProjectNote) return;
      this._targetCustomerRef = ''; this.setData({ customerLoading: false });
      const item = (result.items || []).find(item => item.customer_ref === ref);
      if (!item) { this.setData({ error: '无法关联该客户，请重新选择本人客户。' }); return; }
      this.setData({ customerRef: item.customer_ref, customerName: item.nickname || '已识别客户' });
    } catch (error) {
      if (!this.current(epoch) || this._targetCustomerRef !== ref || request !== this._customerRequest || !this.data.newProjectNote) return;
      if (this.handleAuthorizationFailure(error)) return;
      this._targetCustomerRef = '';
      this.setData({ customerLoading: false, error: error.message || '客户权限核验失败，请重新选择。' });
    }
  },
  openProjectCustomers() {
    if (this.data.busy) return;
    this.setData({ customerPickerOpen: true, customerCursor: '', customerAsOf: '', customerShareCursor: '', customerWindowNext: '', projectCustomers: [] });
    return this.loadProjectCustomers();
  },
  closeProjectCustomers() { this._customerRequest = (this._customerRequest || 0) + 1; this.setData({ customerPickerOpen: false, customerLoading: false, customerError: '' }); },
  clearProjectCustomer() {
    if (this.data.projectCreatePending || (this.data.newProjectNote && this.data.busy)) return;
    this.closeProjectCustomers();
    if (this.data.pageView === 'detail' && this.data.selectedProject) return this.updateProjectCustomer('', '');
    this.setData({ customerRef: '', customerName: '' });
  },
  setCustomerKeyword(event) { this.setData({ customerKeyword: String(event.detail.value || '') }); },
  searchProjectCustomers() { this.setData({ customerCursor: '', customerAsOf: '', customerShareCursor: '', projectCustomers: [] }); return this.loadProjectCustomers(); },
  loadMoreProjectCustomers() { if (this.data.customerCursor && !this.data.customerLoading) return this.loadProjectCustomers(true); },
  loadOlderProjectCustomers() {
    if (!this.data.customerWindowNext || this.data.customerLoading) return;
    this.setData({ customerShareCursor: this.data.customerWindowNext, customerCursor: '', customerWindowNext: '', projectCustomers: [] });
    return this.loadProjectCustomers();
  },
  async loadProjectCustomers(append) {
    const epoch = this._epoch, request = this._customerRequest = (this._customerRequest || 0) + 1;
    this.setData({ customerLoading: true, customerError: '' });
    try {
      const page = await require('../../utils/customer-link-api').projectCustomers({ limit: 30, q: this.data.customerKeyword.trim(), cursor: append === true ? this.data.customerCursor : '', as_of: this.data.customerAsOf, share_cursor: this.data.customerShareCursor });
      if (!this.current(epoch) || request !== this._customerRequest || !this.data.customerPickerOpen) return;
      const items = append === true ? this.data.projectCustomers.concat(page.items || []) : page.items || [];
      const seen = new Set();
      this.setData({ customerLoading: false, projectCustomers: items.filter(item => { if (!item.customer_ref || seen.has(item.customer_ref)) return false; seen.add(item.customer_ref); return true; }), customerCursor: page.next_cursor || page.cursor || '', customerAsOf: page.as_of || this.data.customerAsOf, customerWindowNext: page.share_window && page.share_window.next_cursor || '' });
    } catch (error) { if (this.current(epoch) && request === this._customerRequest && !this.handleAuthorizationFailure(error)) this.setData({ customerLoading: false, customerError: error.message || '客户加载失败，可重试' }); }
  },
  selectProjectCustomer(event) {
    const item = this.data.projectCustomers.find(item => item.customer_ref === String(event.currentTarget.dataset.ref || ''));
    if (!item || this.data.customerLoading) return;
    this.closeProjectCustomers();
    if (this.data.pageView === 'detail' && this.data.selectedProject) return this.updateProjectCustomer(item.customer_ref, item.nickname || '已识别客户');
    this.setData({ customerRef: item.customer_ref, customerName: item.nickname || '已识别客户' });
  },
  async updateProjectCustomer(customerRef, customerName) {
    const project = this.data.selectedProject;
    if (!project || this.data.busy) return;
    const launch = { epoch: this._epoch, token: this._token, projectID: project.project_id };
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const saved = await api.updateProjectNoteProject(project.project_id, { customer_ref: customerRef, expected_revision: project.revision });
      if (!this.current(launch.epoch) || this._token !== launch.token || !this.data.selectedProject || this.data.selectedProject.project_id !== launch.projectID) return;
      const projectState = filteredProjectState(this.data.projects.map(item => item.project_id === saved.project_id ? saved : item), this.data.projectKeyword);
      this.setData(Object.assign({
        selectedProject: saved, customerRef: saved.customer_ref || '', customerName: saved.customer_ref ? customerName : '',
        busy: false,
        notice: saved.customer_ref ? '客户已关联到项目。' : '已解除客户关联。',
      }, projectState));
    } catch (error) {
      if (this.current(launch.epoch) && this._token === launch.token && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '客户关联保存失败，请重试。' });
    }
  },
  async createProjectNoteProject() {
    if (!this.data.newProjectNote || this.data.pageView !== 'editor' || this.data.selectedProject?.project_id
      || !this.current(this._epoch) || this.data.customerLoading || this.data.busy || this.data.loading || this.data.projectLoadFailed) return;
    if (!this.data.ownerID) { this.setData({ error: '暂无可用的项目归属，请返回重新加载。' }); return; }
    const recovering = this._saveAttempt && this._saveAttempt.kind === 'create_project' && this.saveAttemptMatches(this._saveAttempt);
    const metadataError = recovering ? '' : projectMetadataError({ name: this.data.projectName });
    if (metadataError) { this.setData({ error: metadataError }); return; }
    const input = { name: this.data.projectName.trim(), owner_id: this.data.ownerID };
    if (this.data.customerRef) input.customer_ref = this.data.customerRef;
    return this.runSaveAttempt(this.newSaveAttempt('create_project', input));
  },
  async selectProject(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (this._projectLongPress && this._projectLongPress.id === id && Date.now() < this._projectLongPress.until) { this._projectLongPress = null; return; }
    if (this.data.busy || !await this.confirmDiscardChanges()) return;
    this._selectedNoteID = ''; this._newNote = false; this._targetVersionID = ''; this._selectedVersionID = '';
    return this.openProject(id, this._epoch);
  },
  openProjectAssistant() {
    const projectID = String(this.data.selectedProject && this.data.selectedProject.project_id || '');
    const profile = wx.getStorageSync('userInfo') || {};
    const userID = Number(profile.id);
    if (!/^[A-Za-z0-9_-]{8,128}$/.test(projectID) || !Number.isSafeInteger(userID) || userID <= 0) { this.setData({ error: '请先重新登录后再使用项目助手。' }); return; }
    try { wx.setStorageSync('jdlg_agent_project_launch_v1', { version: 1, user_id: userID, project_id: projectID, project_name: String(this.data.selectedProject.name || '').slice(0, 80), created_at: Date.now() }); }
    catch (_) { this.setData({ error: '无法暂存项目绑定信息，请稍后重试。' }); return; }
    wx.switchTab({ url: '/pages/index/index', fail: () => this.setData({ error: '助手入口打开失败，请稍后重试。' }) });
  },
  openProjectDeleteMenu(event) {
    const id = String(event.currentTarget.dataset.id || ''), project = this.data.projects.find(item => item.project_id === id);
    if (!project || this.data.busy) return Promise.resolve();
    const launch = { epoch: this._epoch, token: this._token, id, revision: Number(project.revision) };
    this._projectLongPress = { id, until: Date.now() + 1000 };
    return new Promise(resolve => wx.showActionSheet({
      itemList: ['删除项目'],
      success: result => {
        if (result.tapIndex !== 0 || !this.current(launch.epoch) || this._token !== launch.token) { resolve(); return; }
        this.deleteProjectNoteProject(launch).then(resolve, resolve);
      },
      fail: resolve,
    }));
  },
  async deleteProjectNoteProject(launch) {
    const confirmed = await new Promise(resolve => wx.showModal({ title: '删除这个项目？', content: '删除后将从项目列表移除，原分享和邀请也会立即失效。', confirmText: '删除项目', confirmColor: '#a33b31', success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
    const current = this.data.projects.find(item => item.project_id === launch.id);
    if (!confirmed || !this.current(launch.epoch) || this._token !== launch.token || !current || Number(current.revision) !== launch.revision || this.data.busy) return;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.deleteProjectNoteProject(launch.id, launch.revision);
      if (!this.current(launch.epoch) || this._token !== launch.token) return;
      this._projectListRefreshNeeded = true;
      this.setData(Object.assign({ busy: false, notice: '项目已删除。' }, filteredProjectState(this.data.projects.filter(item => item.project_id !== launch.id), this.data.projectKeyword)));
      if (this.data.pageView === 'list') void this.searchProjects();
    } catch (error) {
      if (!this.current(launch.epoch) || this._token !== launch.token) return;
      if (this.handleAuthorizationFailure(error)) return;
      const message = Number(error && error.statusCode) === 409 ? '项目已更新，请刷新后再删除。' : error.message || '项目删除失败';
      this.setData({ busy: false, error: message });
    }
  },
  async openProject(projectID, epoch, notice) {
    if (!projectID || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired || this.data.accessRecheckRequired) return;
    this.stopProjectListObservation(false); clearTimeout(this._projectSearchTimer); this._projectSearchTimer = null;
    this._projectListRequest = (this._projectListRequest || 0) + 1;
    if (this.data.projectListLoading) this._projectListRefreshNeeded = true;
    const request = this._projectRequest = (this._projectRequest || 0) + 1;
    const requested = this._targetVersionID || this._selectedVersionID || '';
    const requestedView = this._nextPageView || (requested ? 'version' : ['editor', 'members', 'history'].includes(this.data.pageView) ? this.data.pageView : 'detail');
    this._nextPageView = '';
    this._selectedProjectID = projectID; this._selectedVersionID = requested; this._targetVersionID = '';
    const kept = Object.assign(projectListState(this.data), { memberKeyword: requestedView === 'members' && this.data.selectedProject && this.data.selectedProject.project_id === projectID ? this.data.memberKeyword : '' });
    this.setData(Object.assign(blankProtected(), kept, { busy: true, error: '', notice: notice || '' }));
    try {
      const result = await api.getProjectNoteProject(projectID);
      if (!this.current(epoch) || request !== this._projectRequest) return;
      let fixed = null;
      if (requested) {
        fixed = await api.getProjectNoteVersion(projectID, requested);
        if (!this.current(epoch) || request !== this._projectRequest) return;
        if (fixed.project_id !== projectID || fixed.version_id !== requested) throw new Error('固定版本不匹配');
      }
      if (!requested && this._selectedNoteID && !this._newNote && !(result.notes || []).some(item => item.note_id === this._selectedNoteID)) {
        const note = await api.getProjectNote(projectID, this._selectedNoteID);
        if (!this.current(epoch) || request !== this._projectRequest) return;
        if (note.project_id !== projectID || note.note_id !== this._selectedNoteID) throw new Error('笔记不匹配');
        result.notes = [...(result.notes || []), note];
      }
      let versionActivityError = '', versionActivityMore = false;
      const versionSections = {};
      if (fixed && requestedView === 'version') {
        // A project summary can omit an entire older version. Only query sections that were truncated.
        const missing = versionHistoryTypes.filter(type => result.truncated?.[type]);
        try {
          const pages = await Promise.all(missing.map(type => api.getProjectNoteHistory(projectID, type, { version_id: requested, limit: 50 })));
          if (!this.current(epoch) || request !== this._projectRequest) return;
          missing.forEach((type, index) => {
            versionSections[type] = pages[index].items;
            if (pages[index].next_cursor) versionActivityMore = true;
          });
        } catch (error) {
          if (!this.current(epoch) || request !== this._projectRequest) return;
          if ([401, 403, 404].includes(Number(error.statusCode))) throw error;
          versionActivityError = '此版本的反馈与确认暂未加载';
        }
      }
      if (!versionActivityError && this._targetFeedbackID && !(versionSections.feedbacks || result.feedbacks || []).some(item => item.feedback_id === this._targetFeedbackID)) {
        const feedback = await api.getProjectNoteFeedback(projectID, this._targetFeedbackID);
        if (!this.current(epoch) || request !== this._projectRequest) return;
        if (feedback.project_id !== projectID || requested && feedback.version_id !== requested) throw new Error('反馈不匹配');
        versionSections.feedbacks = [...(versionSections.feedbacks || result.feedbacks || []), feedback];
      }
      // 固定正文先展示；图片独立补齐，视频仅在用户点击时加载。
      const presentation = fixed ? this.renderFixedVersion(fixed, this.fixedVersionMediaItems(fixed)) : null;
      if (this.current(epoch) && request === this._projectRequest) {
        this.applyProjectDetail(result, notice, fixed, presentation, requestedView, { versionActivityError, versionActivityMore, sections: versionSections });
        if (fixed) this.resumeFixedVersionMedia();
        if (requestedView === 'members') await Promise.all([this.loadMembers(), this.loadJoinRequests()]);
      }
    } catch (error) {
      if (!this.current(epoch) || request !== this._projectRequest) return;
      if (this.handleAuthorizationFailure(error)) return;
      this.clearProtected(); this.setData(Object.assign({}, kept, { error: requested ? '目标固定版本暂不可访问，未切换到其他版本。' : '私人项目暂不可访问。', busy: false }));
    }
  },
  fixedVersionMediaItems(fixed) {
    const assets = [], seen = new Set();
    for (const asset of [fixed.cover, ...(fixed.media || [])]) {
      const id = mediaID(asset);
      if (!id || seen.has(id)) continue;
      seen.add(id);
      const path = asset.local_path && localFileUsable(asset.local_path) ? asset.local_path : '';
      assets.push(Object.assign({}, asset, { media_id: id, local_path: path, preview_error: '',
        preview_loading: asset.kind === 'image' && !path, play_requested: false,
        preview_label: (asset.kind === 'video' ? '视频 ' : '图片 ') + (assets.length + 1) }));
    }
    return assets;
  },
  renderFixedVersion(fixed, media) {
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const fitted = fitNoteMedia(media, windowInfo);
    const structured = fixed.body_format === 'article_v2';
    const blocks = structured ? fitNoteBlocks(renderArticleDocument(fixed.body, fitted, windowInfo.windowWidth * 636 / 750, 'fixed-note'), fitted, windowInfo) : [];
    // 原排版 rich-text 内的媒体占位不能绑定独立按钮，在正文后提供对应附件入口。
    const layout = structured && !!JSON.parse(fixed.body).layout_html;
    return { media: fitted, blocks, groups: groupNoteImages(fitted, fitted, windowInfo),
      actions: layout ? fitted.filter(item => ['image', 'video'].includes(item.kind) && !item.local_path) : [] };
  },
  fixedVersionMediaCurrent(context) {
    return !!context && this._versionMediaContext === context && this.current(context.epoch)
      && context.token === this._token && context.account === draftAccount()
      && context.generation === (this._protectedGeneration || 0) && context.projectRequest === this._projectRequest
      && this.data.pageView === 'version' && !!this.data.selectedProject && this.data.selectedProject.project_id === context.projectID
      && !!this.data.versionView && this.data.versionView.version_id === context.versionID;
  },
  updateFixedVersionMedia(context, id, patch) {
    if (!this.fixedVersionMediaCurrent(context)) return;
    const media = this.data.versionMedia.map(item => !id || mediaID(item) === id ? Object.assign({}, item, patch) : item);
    const presentation = this.renderFixedVersion(this.data.versionView, media);
    this.setData({ versionMedia: presentation.media, versionBlocks: presentation.blocks, versionMediaGroups: presentation.groups, versionMediaActions: presentation.actions });
  },
  resumeFixedVersionMedia() {
    const project = this.data.selectedProject, fixed = this.data.versionView;
    if (!project || !fixed || this.data.pageView !== 'version' || this.data.accessRecheckRequired || !this.current(this._epoch)) return;
    const previous = this._versionMediaContext;
    if (this.fixedVersionMediaCurrent(previous)) return this._versionMediaPromise;
    const sameOwner = previous && previous.token === this._token && previous.account === draftAccount()
      && previous.generation === (this._protectedGeneration || 0) && previous.projectID === project.project_id && previous.versionID === fixed.version_id;
    const context = {
      token: this._token, account: draftAccount(), epoch: this._epoch, generation: this._protectedGeneration || 0,
      projectID: project.project_id, versionID: fixed.version_id, projectRequest: this._projectRequest,
      key: 'fixed-media-' + (this._versionMediaSequence = (this._versionMediaSequence || 0) + 1),
      inflight: sameOwner ? previous.inflight : new Map(), active: new Set(), validity: null,
    };
    this._versionMediaContext = context;
    const media = this.data.versionMedia.map(item => Object.assign({}, item, {
      local_path: item.local_path && localFileUsable(item.local_path) ? item.local_path : '',
      preview_loading: false, play_requested: false,
    }));
    const presentation = this.renderFixedVersion(fixed, media);
    this.setData({ versionMediaContext: context.key, versionMedia: presentation.media, versionBlocks: presentation.blocks,
      versionMediaGroups: presentation.groups, versionMediaActions: presentation.actions });
    const targets = media.filter(item => !item.local_path && !item.preview_error
      && (item.kind === 'image' || item.kind === 'video' && context.inflight.has(mediaID(item))));
    this._versionMediaPromise = this.hydrateFixedVersionMedia(context, targets);
    return this._versionMediaPromise;
  },
  async checkFixedVersionMediaAccess(context) {
    if (!context.validity) {
      context.validity = api.getProjectNoteVersion(context.projectID, context.versionID).then(fixed => {
        if (!fixed || fixed.project_id !== context.projectID || fixed.version_id !== context.versionID) throw Object.assign(new Error('方案已不可访问'), { statusCode: 404 });
      }).finally(() => { context.validity = null; });
    }
    return context.validity;
  },
  async hydrateFixedVersionMedia(context, targets, playRequested) {
    const selected = targets.filter(item => !context.active.has(mediaID(item)));
    for (const item of selected) {
      context.active.add(mediaID(item));
      this.updateFixedVersionMedia(context, mediaID(item), { preview_loading: true, preview_error: '' });
    }
    let cursor = 0;
    const worker = async () => {
      while (cursor < selected.length && this.fixedVersionMediaCurrent(context)) {
        const item = selected[cursor++], id = mediaID(item);
        try {
          let pending = context.inflight.get(id);
          if (!pending) {
            pending = Promise.resolve().then(() => api.downloadProjectNoteMedia(context.projectID, id, item.kind === 'image' ? 'preview' : undefined))
              .finally(() => { if (context.inflight.get(id) === pending) context.inflight.delete(id); });
            context.inflight.set(id, pending);
          }
          const path = await pending;
          if (!path) throw new Error('素材下载失败');
          this.updateFixedVersionMedia(context, id, { local_path: path, preview_variant: item.kind === 'image' ? 'preview' : undefined, preview_loading: false, preview_error: '', play_requested: !!playRequested && item.kind === 'video' });
        } catch (error) {
          if (!this.fixedVersionMediaCurrent(context)) return;
          const status = Number(error && error.statusCode);
          if (status === 401 || status === 403) { this.handleNoteMediaAccessFailure(status); return; }
          if (status === 404) {
            try { await this.checkFixedVersionMediaAccess(context); }
            catch (failure) {
              if (!this.fixedVersionMediaCurrent(context)) return;
              const code = Number(failure && failure.statusCode);
              this.handleNoteMediaAccessFailure(code);
              if (![401, 403, 404].includes(code)) this.setData({ error: '暂时无法核对方案访问权限，请重新加载。' });
              return;
            }
          }
          this.updateFixedVersionMedia(context, id, { local_path: '', preview_loading: false, preview_error: '素材加载失败，请重试', play_requested: false });
        } finally { context.active.delete(id); }
      }
    };
    await Promise.all(Array.from({ length: Math.min(2, selected.length) }, worker));
  },
  loadFixedVersionMedia(event) {
    const context = this._versionMediaContext, dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    if (!this.fixedVersionMediaCurrent(context) || dataset.context !== context.key) return;
    const item = this.data.versionMedia.find(asset => mediaID(asset) === String(dataset.id || ''));
    if (!item || !['image', 'video'].includes(item.kind) || item.preview_loading) return;
    return this.hydrateFixedVersionMedia(context, [item], item.kind === 'video');
  },
  fixedVersionMediaError(event) {
    const context = this._versionMediaContext, dataset = event && event.currentTarget && event.currentTarget.dataset || {};
    if (!this.fixedVersionMediaCurrent(context) || dataset.context !== context.key) return;
    const item = this.data.versionMedia.find(asset => mediaID(asset) === String(dataset.id || ''));
    if (!item || !item.local_path || item.local_path !== dataset.src) return;
    this.updateFixedVersionMedia(context, mediaID(item), { local_path: '', preview_error: '素材无法显示，请重试', preview_loading: false, play_requested: false });
  },
  async fixedVersionPresentation(projectID, fixed, epoch, request) {
    const assets = [], seen = new Set();
    for (const asset of [fixed.cover, ...(fixed.media || [])]) {
      if (asset && !seen.has(asset.media_id)) { seen.add(asset.media_id); assets.push(asset); }
    }
    const media = new Array(assets.length); let cursor = 0, failed = false;
    const consume = async () => {
      while (cursor < assets.length) {
        if (failed || !this.current(epoch) || request !== this._projectRequest) return;
        const index = cursor++, asset = assets[index];
        if (asset.local_path && localFileUsable(asset.local_path)) { media[index] = Object.assign({}, asset); continue; }
        if (asset.draft_file) throw new Error('「' + asset.title + '」无法预览，请移除后重新添加。');
        try { media[index] = Object.assign({}, asset, { local_path: await api.downloadProjectNoteMedia(projectID, asset.media_id) }); }
        catch (error) { failed = true; throw error; }
      }
    };
    await Promise.all([consume(), consume()]);
    if (!this.current(epoch) || request !== this._projectRequest) return null;
    const windowInfo = wx.getWindowInfo ? wx.getWindowInfo() : wx.getSystemInfoSync();
    const fittedMedia = fitNoteMedia(media, windowInfo);
    const blocks = fixed.body_format === 'article_v2' ? fitNoteBlocks(renderArticleDocument(fixed.body, fittedMedia, windowInfo.windowWidth * 636 / 750, 'fixed-note'), fittedMedia, windowInfo) : [];
    return { media: fittedMedia, blocks, groups: groupNoteImages(fittedMedia, fittedMedia, windowInfo) };
  },
  applyProjectDetail(result, notice, fixed, presentation, requestedView, activity = {}) {
    this._saveConflict = false;
    const project = result.project || result, notes = result.notes || [], versions = result.versions || [], shares = result.shares || [];
    this._projectDetailSnapshot = { ...result, project };
    const requested = this._selectedVersionID || this._targetVersionID;
    if (fixed) { this._selectedNoteID = fixed.note_id; this._newNote = false; }
    const selectedNote = this._selectedNoteID ? notes.find(item => item.note_id === this._selectedNoteID) : null;
    const defaultVersion = result.latest_version || versions[0] || null;
    const defaultNote = defaultVersion ? notes.find(item => item.note_id === defaultVersion.note_id) || null : null;
    const note = requested || this._newNote ? null : selectedNote || (this._selectedNoteID ? null : defaultNote || notes[0] || result.note || null);
    if (note) this._selectedNoteID = note.note_id;
    const noteID = fixed && fixed.note_id || note && note.note_id || this._selectedNoteID;
    const versionChoices = this._newNote ? [] : versions.filter(item => item.note_id === noteID).map(item => Object.assign({}, item, { label: 'V' + item.revision + ' · ' + (item.title || '方案') }));
    const version = fixed || (requested || this._newNote ? null : versionChoices[0] || (!noteID ? defaultVersion : null));
    const targetID = version && version.version_id || requested;
    const sections = { ...result, ...activity.sections };
    const replies = new Map((sections.resolutions || []).map(item => [item.feedback_id, item.reply || '']));
    const feedbacks = targetID ? (sections.feedbacks || []).filter(item => item.version_id === targetID).map(item => Object.assign({}, item, { feedback_label: feedbackLabel(item), satisfaction_label: satisfactionLabels[item.satisfaction] || '', resolution_reply: item.reply || replies.get(item.feedback_id) || '', created_at: localTime(item.created_at) })) : [];
    const selectedFeedback = feedbacks.find(item => item.feedback_id === this._targetFeedbackID) || null;
    let share = targetID && result.active_share && result.active_share.version_id === targetID ? result.active_share : targetID ? shares.find(item => !item.revoked && item.version_id === targetID) || null : null;
    if (share && this._issuedShare && this._issuedShare.share_token && share.share_id === this._issuedShare.share_id) share = Object.assign({}, share, { share_token: this._issuedShare.share_token });
    if (share && !share.share_token) { const saved = cachedShareToken(share.share_id); if (saved) share = Object.assign({}, share, { share_token: saved }); }
    const members = (result.members || []).map(memberAttribution), available = activeMembers(members);
    let noteBlocks = [textBlock(note && note.body || '')];
    let bodyReadOnly = false;
    let noteStructuredEdited = false;
    if (note && note.body_format === 'article_v2') {
      noteBlocks = editableBlocks(note);
      bodyReadOnly = !noteBlocks;
      if (!noteBlocks) noteBlocks = [];
      noteBlocks = decorateNoteBlocks(noteBlocks, note.media || []);
    } else if (note && !['plain', 'plain_text'].includes(note.body_format || 'plain')) {
      bodyReadOnly = true;
      noteBlocks = [];
    }
    // 图文/视频布局不用块编辑：打开时就定下布局，说明文字和图片说明还给输入框和图片条。
    const noteMediaRows = note ? ((note.media && note.media.length ? note.media.map(assetOf) : (note.media_ids || []).map(id => ({ media_id: id, kind: id === note.cover_media_id ? 'image' : 'private' }))).map(item => Object.assign({}, item, { media_id: mediaID(item), kind_label: item.kind === 'document' ? documentKindLabel(item) : '' }))) : [];
    const noteLayout = note ? noteLayoutOf(note, noteMediaRows) : 'legacy';
    if (noteLayout !== 'legacy') noteBlocks = [];
    const noteLayoutMedia = noteLayout === 'legacy' ? noteMediaRows : layoutMedia(note, noteMediaRows, noteLayout);
    const openBody = noteLayout === 'legacy' ? note && note.body || '' : noteDescription(note);
    // 分块编辑器不接管的排版才逐段改文字；被它接管的笔记只保留分块状态。
    const noteEditableTexts = bodyReadOnly && noteLayout === 'legacy' ? editableNoteTexts(note) : [];
    const historyNotice = requested ? '通知对应的固定版本，草稿不会在此修改。' : version && !note ? '历史草稿未加载，仅显示版本摘要。' : '';
    const pageView = requestedView || (requested || fixed ? 'version' : 'detail');
    const shareError = share && !share.share_token && pageView === 'version' ? '分享凭证未同步，如需预览请重新生成分享。' : '';
    const navigationTitles = { detail: project.name || '项目详情', editor: '项目笔记', version: '方案版本', members: '项目成员', history: '项目记录' };
    const noteRows = notes.map(draft => {
      const draftVersions = versions.filter(item => item.note_id === draft.note_id);
      const shared = draftVersions.some(item => shares.some(candidate => candidate.version_id === item.version_id && !candidate.revoked));
      const preview = noteRowPreviewAsset(draft);
      return Object.assign({}, draft, {
        note_state_label: shared ? '可再次分享' : draftVersions.length ? '已固定' : '草稿',
        preview_media_id: preview ? mediaID(preview) : '', preview_path: '', preview_loading: false, preview_error: '',
      });
    });
    this._targetVersionID = ''; this._selectedProjectID = project.project_id;
    this._loaded = true;
    this.setData({
      pageView, navigationTitle: pageView === 'editor' && noteLayout !== 'legacy' ? (noteLayout === 'video' ? '视频笔记' : '图文笔记') : navigationTitles[pageView] || project.name || '项目详情', projectSettingsOpen: false, projectManagementOpen: false,
      selectedProject: project, projectEdit: projectForm(project), projectStatusLabel: statusLabels[project.status] || '初步方案', notes: noteRows, noteIndex: Math.max(0, noteRows.findIndex(item => item.note_id === noteID)), versionChoices, members, activeMembers: available,
      ...projectCountState(result),
      note, noteLayout, editableNoteTexts: noteEditableTexts, noteTitle: note && note.title || '',
      noteBody: openBody,
      noteBlocks, noteStructuredEdited, noteSendReady: false, bodyReadOnly,
      // 这里 data 里的布局还是上一次的，要把本次定下的布局传进去。
      noteMedia: noteLayoutMedia, noteImageCaptionID: '', ...this.noteLayoutPatch(noteLayoutMedia, { title: note && note.title || '', description: openBody }, noteLayout),
      frozenVersion: version, activeShare: share,
      historyMode: !!requested, versionView: fixed || null, versionMedia: presentation && presentation.media || [], versionBlocks: presentation && presentation.blocks || [],
      versionMediaActions: presentation && presentation.actions || [], versionMediaContext: '',
      versionMediaGroups: presentation && presentation.groups || [], galleryPositions: {},
      versionActivityError: activity.versionActivityError || '', versionActivityMore: !!activity.versionActivityMore,
      feedbacks, selectedFeedback, feedbackID: selectedFeedback && selectedFeedback.feedback_id || '', feedbackReply: '',
      confirmations: targetID ? (sections.confirmations || []).filter(item => item.version_id === targetID).map(item => Object.assign({}, item, { confirmed_at: localTime(item.confirmed_at) })) : [],
      truncationNotice: truncationText(result.truncated), historyNotice: shareError ? '' : historyNotice, busy: false, notice: notice || this.data.notice,
      error: shareError,
    }, () => {
      // 先用服务端结果建立未修改基线，再接纳后台素材，使其保持「未保存」状态。
      this._noteNewCoverID = ''; this._noteCoverRemoved = false;
      if (pageView === 'version' || pageView === 'members') void this.loadJoinRequests();
      if (pageView === 'editor') this.ensureDraftInstance();
      this.publishMediaFailures();
      this.rememberLoadedForms();
      this.setData({ noteDirty: false });
      if (pageView === 'editor') { this.restorePendingMedia(); this.acceptPendingMedia(); }
      if (pageView === 'editor') void this.hydrateNoteMedia(this._epoch, project.project_id);
      if (pageView === 'detail') {
        this._noteRowPreviewPromise = this.hydrateNoteRowPreviews(this._epoch, this._projectRequest, project.project_id);
        this.measureVisibleNoteRows();
      }
      this.scrollPage(pageView);
    });
  },
  async setHistoryType(event) {
    if (this.data.busy) return;
    const choices = this.data.historyVersionID ? this.data.historyChoices : this.data.historyTypes;
    const index = Number(event.detail.value), type = choices[index]; if (!type) return;
    this._historyRequest = (this._historyRequest || 0) + 1;
    this.setData({ historyType: type.key, historyIndex: index, historyItems: [], historyPage: 0, historyCursors: [''], historyNextCursor: '', historyLoaded: false, historyLoading: false });
    await this.loadHistory();
  },
  async loadHistory(event) {
    const project = this.data.selectedProject;
    if (!project || this.data.historyLoading || this.data.busy || this.data.accessRecheckRequired
      || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const direction = event && event.currentTarget && event.currentTarget.dataset.direction;
    let page = this.data.historyPage;
    const cursors = this.data.historyCursors.slice();
    if (direction === 'next') { if (!this.data.historyNextCursor) return; page++; cursors[page] = this.data.historyNextCursor; }
    if (direction === 'previous') { if (!page) return; page--; }
    const epoch = this._epoch, type = this.data.historyType, request = this._historyRequest = (this._historyRequest || 0) + 1;
    const view = this.data.pageView, account = draftAccount(), generation = this._protectedGeneration || 0;
    this.setData({ historyLoading: true, error: '' });
    const current = () => this.current(epoch) && request === this._historyRequest && this.data.pageView === view
      && account === draftAccount() && generation === (this._protectedGeneration || 0)
      && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id;
    try {
      const result = await api.getProjectNoteHistory(project.project_id, type, { limit: 30, cursor: cursors[page] || '', ...(this.data.historyVersionID ? { version_id: this.data.historyVersionID } : {}) });
      if (!current()) return;
      const items = (result.items || []).map((item, index) => Object.assign({}, item, {
        key: item.resolution_id || item.confirmation_id || item.feedback_id || item.version_id || item.note_id || String(index),
        displayTitle: item.title || (type === 'feedbacks' ? [feedbackLabel(item), satisfactionLabels[item.satisfaction]].filter(Boolean).join(' · ') : type === 'resolutions' ? '设计师处理' : '业主确认'),
        displayText: item.text || item.reply || (item.revision ? 'V' + item.revision : '已确认此方案版本'),
        displayTime: localTime(item.frozen_at || item.resolved_at || item.confirmed_at || item.updated_at || item.created_at),
      }));
      this.setData({ historyItems: items, historyPage: page, historyCursors: cursors, historyNextCursor: result.next_cursor || '', historyLoaded: true, historyLoading: false });
    } catch (error) {
      if (!current()) return;
      if (this.handleAuthorizationFailure(error)) return;
      if (this.data.shareManagementMode && this.handleShareManagementAccessFailure(error)) return;
      this.setData({ historyLoading: false, error: error.message || '历史记录加载失败，可重试' });
    }
  },
  async openHistoryItem(event) {
    const item = this.data.historyItems[Number(event.currentTarget.dataset.index)];
    if (!item || this.data.busy) return;
    if (this.data.shareManagementMode && this.data.historyType === 'versions') return this.openVersionShares(item);
    if (!await this.confirmNoteNavigation()) return;
    this._targetFeedbackID = this.data.historyType === 'feedbacks' ? item.feedback_id : '';
    if (this.data.historyType === 'notes') return this.openExistingProjectNote(item.note_id);
    else if (item.version_id) { this._selectedVersionID = item.version_id; this._nextPageView = 'version'; }
    else return;
    await this.refreshProject();
  },
  async selectNote(event) {
    if (this.data.busy) return;
    const note = this.data.notes[Number(event.detail.value)]; if (!note) return;
    if (!await this.confirmNoteNavigation()) return;
    return this.openExistingProjectNote(note.note_id);
  },
  async confirmNoteNavigation() {
    const epoch = this._epoch, request = this._projectRequest, view = this.data.pageView;
    const projectID = this.data.selectedProject && this.data.selectedProject.project_id;
    return await this.confirmDiscardChanges() && this.current(epoch) && request === this._projectRequest
      && view === this.data.pageView && this.data.selectedProject && this.data.selectedProject.project_id === projectID && !this.data.busy;
  },
  async openExistingProjectNote(noteID) {
    const project = this.data.selectedProject, snapshot = this._projectDetailSnapshot;
    if (!project || !noteID || this.data.busy || this.data.accessRecheckRequired || !this.current(this._epoch)) return;
    const select = () => {
      // 已确认放弃当前编辑实例，再从精确读取的草稿建立新实例。
      this.resetDraftInstance();
      this._targetFeedbackID = ''; this._selectedNoteID = noteID; this._newNote = false; this._selectedVersionID = ''; this._targetVersionID = '';
    };
    if (!snapshot || !snapshot.project || snapshot.project.project_id !== project.project_id) {
      select(); this._nextPageView = 'editor';
      return this.refreshProject();
    }
    const epoch = this._epoch, view = this.data.pageView, request = this._projectRequest, opening = {};
    const noteSignature = this.noteFormSignature(), projectSignature = this.projectFormSignature();
    const current = () => this.current(epoch) && this._noteOpenRequest === opening && this._projectRequest === request
      && this.data.pageView === view && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id;
    this._noteOpenRequest = opening;
    this.setData({ noteOpenID: noteID, error: '', notice: '' });
    try {
      let draft = await api.getProjectNote(project.project_id, noteID);
      if (!current()) return;
      if (!draft || draft.project_id !== project.project_id || draft.note_id !== noteID) throw new Error('笔记信息不匹配，请重新打开。');
      if (this.data.busy || this.noteFormSignature() !== noteSignature || this.projectFormSignature() !== projectSignature) return;
      const notes = snapshot.notes || [];
      const cached = notes.find(item => item.note_id === noteID);
      // 兼容旧接口。回退仅补同一笔记且同一媒体 ID 的类型元数据。
      if (!Array.isArray(draft.media) && Array.isArray(cached && cached.media)) {
        const ids = new Set([draft.cover_media_id, ...(draft.media_ids || [])]);
        draft = { ...draft, media: cached.media.filter(asset => ids.has(mediaID(asset))) };
      }
      select();
      this.editNote(); this._editorScrollTop = 0;
      const revised = cached ? notes.map(item => item.note_id === noteID ? draft : item) : [...notes, draft];
      this.applyProjectDetail({ ...snapshot, project, notes: revised }, '', null, null, 'editor');
    } catch (error) {
      if (!current()) return;
      const status = Number(error && error.statusCode);
      if (status === 401 || status === 403) { this.handleNoteMediaAccessFailure(status); return; }
      if (status === 404) {
        // 单篇不存在和项目已失效都可返回 404。只在这种情况下重验整个项目。
        try {
          const fresh = await api.getProjectNoteProject(project.project_id);
          if (!current()) return;
          if (!fresh || (fresh.project || fresh).project_id !== project.project_id) { this.handleNoteMediaAccessFailure(404); return; }
        } catch (failure) {
          if (!current()) return;
          const code = Number(failure && failure.statusCode);
          if ([401, 403, 404].includes(code)) { this.handleNoteMediaAccessFailure(code); return; }
          this.setData({ accessRecheckRequired: true, notice: '暂时无法核对项目访问权限，请重新加载。' });
          return;
        }
      }
      this.setData({ error: error && error.message || '笔记暂时无法打开，请重试。' });
    } finally {
      if (this._noteOpenRequest === opening) {
        this._noteOpenRequest = null;
        if (this.current(epoch)) this.setData({ noteOpenID: '' });
      }
    }
  },
  async selectVersion(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (this.data.busy || !this.data.versionChoices.some(item => item.version_id === id)) return;
    if (!await this.confirmDiscardChanges()) return;
    // 进入历史版本同样放弃当前编辑实例，returnToDraft 回来必须重新绑定。
    this.resetDraftInstance();
    this._targetFeedbackID = ''; this._selectedVersionID = id; this._nextPageView = 'version';
    return this.refreshProject();
  },
  // 「新建笔记」先选类型：面板在项目详情弹出，选定类型后才进入编辑器。
  async startNewNote() {
    if (this.data.busy) return;
    this.setData({ noteCreateSheetOpen: true });
  },
  closeCreateNoteSheet() {
    if (this.data.pageView !== 'list') return this.setData({ noteCreateSheetOpen: false });
    this._projectCreationInstance = ''; this._targetCustomerRef = '';
    this._customerRequest = (this._customerRequest || 0) + 1;
    this.setData({ noteCreateSheetOpen: false, newProjectNote: false, customerLoading: false, customerRef: '', customerName: '' });
    this.resumeProjectList();
  },
  async createNoteWithKind(event) {
    const kind = String(event && event.currentTarget && event.currentTarget.dataset.kind || '');
    const newProject = this.data.pageView === 'list' && this.data.newProjectNote;
    const epoch = this._epoch, project = this.data.selectedProject;
    const creationInstance = this._projectCreationInstance;
    if (!['gallery', 'video'].includes(kind) || this.data.busy || (!newProject && !project)
      || !await this.confirmDiscardChanges() || !this.current(epoch) || this.data.selectedProject !== project || this.data.busy) return;
    if (newProject && creationInstance !== this._projectCreationInstance) return;
    this._saveConflict = false;
    this._newNote = true; this._selectedNoteID = ''; this._selectedVersionID = ''; this._targetVersionID = ''; this._shareAttempt = null; this._sendAttempt = null;
    this.editNote(); this._editorScrollTop = 0;
    this.setData({ pageView: 'editor', noteCreateSheetOpen: false, navigationTitle: (newProject ? '新建' : '') + (kind === 'video' ? '视频笔记' : '图文笔记'),
      ...(newProject ? { selectedProject: { project_id: '' } } : {}), projectSettingsOpen: false, note: null, noteLayout: kind, noteTitle: '', noteBody: '', editableNoteTexts: [], noteBlocks: [], noteStructuredEdited: false, noteSendReady: false, noteImageCaptionID: '', ...this.noteLayoutPatch([], { title: '', description: '' }, kind), noteMedia: [], bodyReadOnly: false, activeShare: null, frozenVersion: null, historyMode: false, versionView: null, versionMedia: [], versionBlocks: [], historyNotice: '', feedbacks: [], confirmations: [], selectedFeedback: null, feedbackID: '', feedbackReply: '' }, () => { this._noteCoverRemoved = false; this._sendAttempt = null; this.ensureDraftInstance(true); this.publishMediaFailures(); this._noteFormBaseline = this.noteFormSignature(); this.scrollPage('editor'); });
  },
  openNoteMore() {
    if (!this.data.note || this.data.historyMode) return;
    const noteMenuOpen = !this.data.noteMenuOpen;
    this.setData({
      noteMenuOpen,
      noteMenu: noteMenuOpen ? buildProjectNoteMenu({ ...this.data, noteSendReady: this.noteSendCurrent() }) : [],
    });
  },
  closeNoteMore() { if (!this.data.noteActionBusy) this.setData({ noteMenuOpen: false, noteMenu: [] }); },
  keepNoteMenuOpen() {},
  unavailableNoteAction(label) {
    wx.showToast({ title: `${label || '该操作'}当前不可用`, icon: 'none' });
  },
  async selectProjectNoteMenu(event) {
    const key = String(event.currentTarget.dataset.key || '');
    const item = this.data.noteMenu.find(entry => entry.key === key);
    if (!this.data.noteMenuOpen || !item) return;
    this.setData({ noteMenuOpen: false, noteMenu: [] });
    if (item.disabled) return this.unavailableNoteAction(item.label);
    if (key === 'share') return;
    if (key === 'edit') return this.editNote();
    if (key === 'copy') return this.copyProjectNote();
    if (key === 'text') return this.copyProjectNoteText();
    if (key === 'images') return this.saveProjectNoteImages();
    if (key === 'word') return this.exportProjectNoteWord();
    if (key === 'link') return this.copyProjectNoteShareLink(event);
    if (key === 'delete') return this.deleteProjectNote();
  },
  copyProjectNoteText() {
    const draft = this.noteDraft();
    const text = noteReadableText(draft.title, draft.body, draft.body_format);
    if (!text) return;
    wx.setClipboardData({ data: text, fail: () => wx.showToast({ title: '文案未能复制，请重试', icon: 'none' }) });
  },
  async saveProjectNoteImages() {
    if (this.data.noteActionBusy || this.data.busy) return;
    const images = (this.data.noteMedia || []).filter(item => item.kind === 'image' && item.local_path);
    // 还没进相册的图片实时记着：开始时是本次全部目标，每存成功一张移出一张。中途切后台、单张失败都留在里面，
    // 下次只补它们和之后新加进笔记的图片，相册里不会多出重复图片。
    const last = this._noteImageSaveRest;
    const unsaved = new Set(last ? last.rest : []), known = new Set(last ? last.all : []);
    for (const item of images) if (!known.has(mediaID(item))) unsaved.add(mediaID(item));
    let targets = images.filter(item => unsaved.has(mediaID(item)));
    // 记着的那些已经不在笔记里：退回按全部保存，不能静默不动。
    if (!targets.length && images.length) targets = images;
    if (!targets.length) return;
    const project = this.data.selectedProject, epoch = this._epoch, total = targets.length;
    const rest = this._noteImageSaveRest = { all: images.map(mediaID), rest: new Set(targets.map(mediaID)) };
    // 与应用内其它保存入口一致：只锁这一项操作，不整页上锁，保存期间可以继续编辑或返回。
    // 进度和结果都显示在页面内：全局提示会顶掉保存期间弹出的确认框（例如带未保存修改时点返回）。
    this.setData({ noteActionBusy: true, error: '', notice: total > 1 ? `正在保存图片 1/${total}…` : '正在保存图片…' });
    let denied = false;
    for (const [index, image] of targets.entries()) {
      if (index) this.setData({ notice: `正在保存图片 ${index + 1}/${total}…` });
      const id = mediaID(image);
      try {
        // 编辑态显示的是缩略图：保存到相册前取原图；刚选进来的本地文件本身已是原图。
        const filePath = image.preview_variant && project
          ? await api.downloadProjectNoteMedia(project.project_id, id, undefined, 60000)
          : image.local_path;
        if (!this.current(epoch)) return;
        await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({ filePath, success: resolve, fail: reject }));
        rest.rest.delete(id);
        // 最后一张写完相册时页面已经切走：清单清空，下次点击按用户的操作重新保存全部。
        if (!rest.rest.size) this._noteImageSaveRest = null;
        if (!this.current(epoch)) return;
      } catch (error) {
        if (!this.current(epoch)) return;
        const status = Number(error && error.statusCode);
        if (status === 401 || status === 403) return this.handleNoteMediaAccessFailure(status);
        // 没有相册权限时后面几张也会失败：停在这里，弹窗引导去开启，与应用内其它保存入口一致。
        if (/auth deny|auth denied|authorize/i.test(String(error && error.errMsg || ''))) { denied = true; break; }
      }
    }
    if (!this.current(epoch)) return;
    const failed = targets.filter(item => rest.rest.has(mediaID(item))).length;
    if (!rest.rest.size) this._noteImageSaveRest = null;
    const saved = total - failed;
    const summary = `${saved ? `已保存 ${saved} 张，` : ''}${failed} 张未能保存，请重试。`;
    this.setData({ noteActionBusy: false, ...(failed
      ? { error: denied ? '未获得相册权限，开启后请重试。' : summary, notice: '' }
      : { notice: total > 1 ? `已保存 ${total} 张图片到相册。` : '图片已保存到相册。' }) });
    if (denied) wx.showModal({ title: '相册权限未开启', content: '开启相册权限后可以保存图片。', confirmText: '去设置',
      success: result => { if (result.confirm && typeof wx.openSetting === 'function') wx.openSetting({ fail: () => {} }); } });
  },
  openNoteDeleteMenu(event) {
    const id = String(event.currentTarget.dataset.id || ''), note = this.data.notes.find(item => item.note_id === id);
    if (!note || this.data.busy) return Promise.resolve();
    const launch = { epoch: this._epoch, token: this._token, id, revision: Number(note.revision) };
    this._noteLongPress = { id, until: Date.now() + 1000 };
    return new Promise(resolve => wx.showActionSheet({
      itemList: ['删除笔记'],
      success: result => {
        if (result.tapIndex !== 0 || !this.current(launch.epoch) || this._token !== launch.token) { resolve(); return; }
        this.deleteProjectNote(note, true, launch).then(resolve, resolve);
      },
      fail: resolve,
    }));
  },
  selectFeedback(event) {
    const feedback = this.data.feedbacks.find(item => item.feedback_id === String(event.currentTarget.dataset.id || ''));
    if (!feedback || this.data.busy) return;
    this._resolutionAttempt = null;
    this.setData({ selectedFeedback: feedback, feedbackID: feedback.feedback_id, feedbackReply: feedback.resolution_reply || '' });
  },
  async refreshProject(notice) { const project = this.data.selectedProject; if (project) await this.openProject(project.project_id, this._epoch, notice); },
  async returnToDraft() { const project = this.data.selectedProject; if (!project || this.data.busy || !await this.confirmNoteNavigation()) return; if (this._selectedNoteID) return this.openExistingProjectNote(this._selectedNoteID); this._targetVersionID = ''; this._selectedVersionID = ''; this._nextPageView = 'editor'; await this.openProject(project.project_id, this._epoch); },
  async exportProjectNoteWord() {
    const project = this.data.selectedProject, version = this.data.frozenVersion;
    if (!project || !version || this.data.busy) return;
    const epoch = this._epoch;
    const selected = () => this.current(epoch) && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id && this.data.frozenVersion && this.data.frozenVersion.version_id === version.version_id;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const filePath = await api.downloadProjectNoteWord(project.project_id, version.version_id);
      if (!selected()) return;
      await new Promise((resolve, reject) => wx.openDocument({ filePath, fileType: 'docx', showMenu: false, success: resolve, fail: () => reject(new Error('Word 文件打开失败，请重试')) }));
      if (selected()) this.setData({ busy: false, notice: '已打开所选固定版本的 Word 文件。' });
    } catch (error) { if (selected() && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || 'Word 导出失败' }); }
  },

  setMemberKeyword(event) {
    this._memberRequest = (this._memberRequest || 0) + 1;
    this.setData({ memberKeyword: value(event), memberRows: [], memberCursor: '', memberLoaded: false, memberLoading: false, memberError: '' });
  },
  searchMembers() { return this.loadMembers(); },
  clearMemberSearch() { this.setMemberKeyword({ detail: { value: '' } }); return this.loadMembers(); },
  loadMoreMembers() { return this.loadMembers(true); },
  retryMembers() { return this.loadMembers(!!this.data.memberCursor); },
  async loadMembers(append = false) {
    const project = this.data.selectedProject;
    if (!project || this.data.pageView !== 'members' || this.data.busy || this.data.accessRecheckRequired || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired
      || append && (this.data.memberLoading || !this.data.memberCursor)) return;
    const epoch = this._epoch, projectID = project.project_id, account = draftAccount();
    const generation = this._protectedGeneration || 0, request = this._memberRequest = (this._memberRequest || 0) + 1;
    const keyword = this.data.memberKeyword, cursor = append ? this.data.memberCursor : '';
    const current = () => this.current(epoch) && account === draftAccount() && generation === (this._protectedGeneration || 0)
      && request === this._memberRequest && this.data.pageView === 'members' && this.data.selectedProject
      && this.data.selectedProject.project_id === projectID && this.data.memberKeyword === keyword;
    this.setData(Object.assign({ memberLoading: true, memberError: '' }, append ? {} : { memberRows: [], memberCursor: '', memberLoaded: false }));
    try {
      const page = await api.listProjectNoteMembers(projectID, { limit: 30, cursor, q: keyword });
      if (!current()) return;
      const rows = append ? this.data.memberRows.slice() : [], seen = new Set(rows.map(item => item.actor_id));
      for (const member of activeMembers(page.items)) {
        if (seen.has(member.actor_id)) continue;
        seen.add(member.actor_id); rows.push(memberAttribution(member));
      }
      this.setData({ memberRows: rows, memberCursor: String(page.next_cursor || ''), memberLoaded: true, memberLoading: false });
    } catch (error) {
      if (!current()) return;
      if (this.handleAuthorizationFailure(error)) return;
      const status = Number(error.statusCode);
      if (status === 404) {
        this._loaded = false; this.clearProtected();
        this.setData({ loginRequired: status === 401, projectLoadFailed: status !== 401, error: status === 401 ? '' : '项目访问权限已变更，请重新加载。' });
      } else this.setData({ memberLoading: false, memberError: error.message || '成员加载失败，请重试。' });
    } finally {
      if (request === this._memberRequest && this.data.memberLoading) this.setData({ memberLoading: false });
    }
  },

  async loadJoinRequests() {
    const project = this.data.selectedProject;
    if (!project || this.data.requestsLoading || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const epoch = this._epoch, projectID = project.project_id;
    const request = this._joinRequestsRequest = (this._joinRequestsRequest || 0) + 1;
    this._joinRequestsRetry = false;
    this.setData({ requestsLoading: true });
    try {
      const [result, invitations] = await Promise.all([api.listProjectJoinRequests(projectID), api.listProjectInvitations(projectID)]);
      if (!this.current(epoch) || request !== this._joinRequestsRequest || !this.data.selectedProject || this.data.selectedProject.project_id !== projectID) { if (request === this._joinRequestsRequest && this.data.requestsLoading) this.setData({ requestsLoading: false }); return; }
      this.setData({
        joinRequests: (result.items || []).filter(item => item.status === 'pending'),
        memberInvitations: (invitations.items || []).map(item => Object.assign({}, item, { expiryLabel: invitationLabel(item) })),
        requestsLoading: false,
      });
      if (this._joinRequestsRetry && this.current(epoch) && !this.data.requestsLoading) { this._joinRequestsRetry = false; void this.loadJoinRequests(); }
    } catch (error) {
      if (this.current(epoch) && request === this._joinRequestsRequest && this.handleAuthorizationFailure(error)) return;
      if (request === this._joinRequestsRequest && this.data.requestsLoading) {
        this.setData({ requestsLoading: false });
        if (this.current(epoch) && this.data.selectedProject && this.data.selectedProject.project_id === projectID
          && (this.data.pageView === 'version' || this.data.pageView === 'members')) this.setData({ error: (error && error.message) || '加入申请加载失败' });
      }
    }
  },
  async createProjectInvitation() {
    const project = this.data.selectedProject;
    if (!project || this.data.busy) return;
    if (!this._invitationAttempt || this._invitationAttempt.projectID !== project.project_id) {
      this._invitationAttempt = { projectID: project.project_id, expiresAt: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(), key: api.mutationKey('project-member-invitation') };
    }
    const attempt = this._invitationAttempt, epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const invitation = await api.createProjectInvitation(project.project_id, attempt.expiresAt, attempt.key);
      if (!this.current(epoch) || !this.data.selectedProject || this.data.selectedProject.project_id !== project.project_id) return;
      if (!invitation.invitation_token) { this.setData({ busy: false, error: '邀请链接未生成，请重试。' }); return; }
      this._invitationAttempt = null;
      const summary = { invitation_id: invitation.invitation_id, status: 'active', expires_at: invitation.expires_at, expiryLabel: invitationLabel(invitation) };
      const memberInvitations = [summary, ...this.data.memberInvitations.filter(item => item.invitation_id !== summary.invitation_id)];
      const invitationPath = '/pages/projectinvite/projectinvite?pni=' + encodeURIComponent(invitation.invitation_token);
      this.setData({ busy: false, memberInvitation: invitation, memberInvitationPath: invitationPath, memberInvitations, notice: '邀请链接已复制，发给对方即可。' }, () => {
        if (typeof wx.setClipboardData === 'function') wx.setClipboardData({ data: invitationPath, fail: () => {} });
      });
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '邀请生成失败' }); }
  },
  async revokeProjectInvitation(event) {
    const project = this.data.selectedProject;
    const invitationID = String(event && event.currentTarget && event.currentTarget.dataset.id || this.data.memberInvitation && this.data.memberInvitation.invitation_id || '');
    if (!project || !invitationID || this.data.busy) return;
    const epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.revokeProjectInvitation(project.project_id, invitationID);
      if (!this.current(epoch)) return;
      const clearsShare = this.data.memberInvitation && this.data.memberInvitation.invitation_id === invitationID;
      this.setData({
        busy: false,
        memberInvitation: clearsShare ? null : this.data.memberInvitation,
        memberInvitationPath: clearsShare ? '' : this.data.memberInvitationPath,
        memberInvitations: this.data.memberInvitations.filter(item => item.invitation_id !== invitationID),
        notice: '邀请已撤销。',
      });
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '邀请撤销失败' }); }
  },
  async revokeAllProjectInvitations() {
    const project = this.data.selectedProject;
    if (!project || this.data.busy || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const projectID = project.project_id, epoch = this._epoch, account = draftAccount(), generation = this._protectedGeneration || 0, projectRequest = this._projectRequest;
    const current = () => this.current(epoch) && draftAccount() === account && generation === (this._protectedGeneration || 0) && projectRequest === this._projectRequest
      && this.data.selectedProject && this.data.selectedProject.project_id === projectID;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.revokeAllProjectInvitations(projectID);
      if (!current()) return;
      this._invitationAttempt = null;
      // A pre-revocation list response must not restore revoked invitations.
      this._joinRequestsRequest = (this._joinRequestsRequest || 0) + 1;
      this._joinRequestsRetry = false;
      this.setData({ memberInvitations: [], memberInvitation: null, memberInvitationPath: '', requestsLoading: false, busy: false, notice: '有效邀请已全部撤销。' });
    } catch (error) {
      if (!current()) return;
      if (this.handleAuthorizationFailure(error)) return;
      const status = Number(error && error.statusCode);
      if (status === 404) {
        this._loaded = false; this._invitationAttempt = null;
        this._joinRequestsRequest = (this._joinRequestsRequest || 0) + 1;
        this.clearProtected();
        this.setData({ loginRequired: status === 401, projectLoadFailed: status !== 401, error: status === 401 ? '' : '项目访问权限已变更，请重新加载或联系管理员。' });
        return;
      }
      this.setData({ busy: false, error: error.message || '撤销邀请失败' });
    }
  },
  async approveProjectJoinRequest(event) {
    const project = this.data.selectedProject, requestID = String(event && event.currentTarget.dataset.id || '');
    if (!project || !requestID || this.data.busy) return;
    if (!this._approvalAttempts) this._approvalAttempts = new Map();
    if (!this._approvalAttempts.has(requestID)) this._approvalAttempts.set(requestID, api.mutationKey('project-member-approval'));
    const key = this._approvalAttempts.get(requestID), epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.approveProjectJoinRequest(project.project_id, requestID, key);
      if (!this.current(epoch)) return;
      this._approvalAttempts.delete(requestID);
      this.setData({ busy: false });
      await this.refreshProject('已批准加入项目。');
      if (this.current(epoch)) await this.openMembers();
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '批准失败' }); }
  },
  async revokeProjectNoteMember(event) { return this.memberMutation(event && event.currentTarget.dataset.account); },
  confirmMemberRemoval(member) {
    const content = '将移除“' + String(member.display_name || '项目成员') + '”的项目成员资格。已发出的独立分享链接仍可使用，需在对应固定版本撤销。'
      + (this.hasUnsavedChanges() ? '\n当前未保存的修改将一并丢弃。' : '');
    return new Promise(resolve => wx.showModal({ title: '移除项目成员？', content, confirmText: '移除成员', confirmColor: '#a33b31', success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
  },
  async setProjectNoteConfirmer(event) { return this.memberMutation(event && event.currentTarget.dataset.account, 'confirmer'); },
  async memberMutation(supplied, action = 'remove') {
    const project = this.data.selectedProject, account = Number(supplied);
    const member = this.data.memberRows.find(item => Number(item.actor_id) === account && item.active !== false);
    if (!project || !member || !Number.isInteger(account) || account <= 0 || this.data.busy || this.data.accessRecheckRequired || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const epoch = this._epoch, owner = draftAccount(), generation = this._protectedGeneration || 0;
    const projectRequest = this._projectRequest || 0, view = this.data.pageView;
    const current = () => this.current(epoch) && owner === draftAccount() && generation === (this._protectedGeneration || 0)
      && projectRequest === (this._projectRequest || 0) && this.data.pageView === view
      && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id;
    const confirmed = action === 'remove' ? await this.confirmMemberRemoval(member) : await this.confirmDiscardChanges();
    if (!confirmed || !current() || this.data.busy) return;
    this._memberRequest = (this._memberRequest || 0) + 1;
    this.setData({ busy: true, memberLoading: false, error: '', notice: '' });
    try {
      if (action === 'confirmer') await api.setProjectNoteConfirmer(project.project_id, account);
      else await api.revokeProjectNoteMember(project.project_id, account);
      if (!current()) return;
      this.setData({ busy: false });
      await this.refreshProject(action === 'confirmer' ? '指定成员已设为方案确认人。' : '项目成员资格已移除；已发出的独立分享链接仍需在对应固定版本撤销。');
    } catch (error) { if (current() && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '成员设置失败' }); }
  },

  noteDraft() {
    const note = this.data.note;
    if (note && this.data.bodyReadOnly) return { title: this.data.noteTitle, body: this.data.editableNoteTexts.length ? this.data.noteBody : note.body, body_format: note.body_format, cover_media_id: note.cover_media_id || '', media_ids: (note.media_ids || []).slice(), expected_revision: note.revision || 0 };
    if (this.usesNoteLayout()) return this.noteLayoutDraft();
    const items = this.data.noteMedia || [];
    const ids = items.map(mediaID).filter(Boolean);
    const inheritedStructured = note && note.body_format === 'article_v2';
    const structuredEdited = !!this.data.noteStructuredEdited;
    const editableBlocks = structuredEdited || inheritedStructured ? withoutUnavailableMediaBlocks(this.data.noteBlocks, items) : this.data.noteBlocks;
    const visibleBlocks = structuredEdited || inheritedStructured ? withVisibleMediaBlocks(editableBlocks, items) : editableBlocks;
    const mediaBlocksAdded = visibleBlocks.length > (this.data.noteBlocks || []).length;
    const body = structuredEdited || inheritedStructured && mediaBlocksAdded ? projectArticleBody(visibleBlocks) : this.data.noteBody;
    const firstImage = items.find(item => item.kind === 'image');
    const savedCover = String(note && note.cover_media_id || '');
    let coverID = '';
    if (note && savedCover) {
      // 未显式删除时保留原封面，兼容封面素材未出现在当前附件列表的历史记录。
      coverID = this._noteCoverRemoved ? (firstImage ? mediaID(firstImage) : '') : savedCover;
    } else if (note) {
      // 已保存但没有封面：补缩略图的类型推导不得生成封面；仅用户新增素材后默认取首张。
      coverID = this._noteNewCoverID && ids.includes(this._noteNewCoverID) ? this._noteNewCoverID : '';
    } else {
      coverID = firstImage ? mediaID(firstImage) : '';
    }
    return { title: this.data.noteTitle, body, body_format: structuredEdited || inheritedStructured ? 'article_v2' : 'plain', cover_media_id: coverID, media_ids: ids, expected_revision: note && note.revision || 0 };
  },
  noteWritingSignature() { return JSON.stringify({ project: this.data.selectedProject, note: this.noteDraft() }); },
  newDraftInstanceID() { return 'draft-' + Date.now().toString(36) + '-' + (this._draftSequence = (this._draftSequence || 0) + 1); },
  draftInstanceAccount() { return draftAccount(); },
  ensureDraftInstance(force) {
    const project = this.data.selectedProject;
    if (!project) { this._draftInstance = null; return ''; }
    const note = this.data.note, account = draftAccount();
    const noteID = this._newNote ? '' : String(note && note.note_id || '');
    const revision = this._newNote ? 0 : Number(note && note.revision || 0);
    const current = this._draftInstance;
    if (!force && current && current.account === account && current.projectID === project.project_id && current.noteID === noteID && current.revision === revision) return current.id;
    this._draftInstance = { id: this.newDraftInstanceID(), account, projectID: project.project_id, noteID, revision };
    return this._draftInstance.id;
  },
  currentDraftInstanceID() { return this._draftInstance ? this._draftInstance.id : ''; },
  resetDraftInstance() {
    this._noteCursor = -1; this._draftInstance = null; },
  draftInstanceMatches(instanceID) {
    return !instanceID || !!(this._draftInstance && this._draftInstance.id === instanceID);
  },
  // T4.1/T4.2：编辑页就地 AI 面板，不跳页；结果插入光标处并受 8000 字与身份约束。
  // 图文/视频布局里始终可用，它改写的是说明文字。
  openNoteAIWriting() {
    const project = this.data.selectedProject, note = this.data.note;
    if (!project || this.data.busy || this.data.historyMode || this.data.bodyReadOnly || this.legacyStructured()) return;
    const instanceID = this.ensureDraftInstance();
    const launch = { token: this._token, projectID: project.project_id, noteID: note && note.note_id || '', revision: note && note.revision || 0, instanceID,
      structure: this.noteAIStructureSignature(), request: (this._aiPanelRequest = (this._aiPanelRequest || 0) + 1) };
    this._aiPanelLaunch = launch;
    this._aiPanelApplied = '';
    // 兼容：既有 ack 协议调用方仍可通过 receiveNoteWriting(payload, this._writingLaunch) 回传。
    this._writingLaunch = { token: this._token, projectID: project.project_id, noteID: note && note.note_id || '', revision: note && note.revision || 0, signature: this.noteWritingSignature(), instanceID, state: '', message: '', channel: null };
    this.setData({ aiPanelOpen: true, aiPanelText: '', aiPanelError: '', aiPanelNotice: '', aiPanelPrompt: '', aiPanelStreaming: false });
  },
  closeNoteAI() {
    this._aiPanelRequest = (this._aiPanelRequest || 0) + 1;
    this._aiPanelLaunch = null;
    this.abortNoteAI();
    this.setData({ aiPanelOpen: false, aiPanelStreaming: false });
  },
  setNoteAIPrompt(event) { this.setData({ aiPanelPrompt: String(event.detail && event.detail.value || '') }); },
  setNoteAIText(event) { this.setData({ aiPanelText: String(event.detail && event.detail.value || '') }); },
  stopPropagation() {},
  abortNoteAI() {
    if (this._aiPanelTask && typeof this._aiPanelTask.abort === 'function') { try { this._aiPanelTask.abort(); } catch (_) { /* 已结束 */ } }
    this._aiPanelTask = null;
  },
  // 结构签名只包含「不允许被 AI 结果改变」的字段（账号/项目/笔记/修订/实例/格式/封面/媒体）。
  noteAIStructureSignature() {
    const note = this.data.note;
    const ids = (this.data.noteMedia || []).map(mediaID).filter(Boolean);
    return JSON.stringify({
      project: this.data.selectedProject && this.data.selectedProject.project_id || '',
      note: note && note.note_id || '', revision: note && note.revision || 0,
      instance: this.currentDraftInstanceID(), format: note && note.body_format || 'plain',
      cover: this.noteDraft().cover_media_id || '', media: ids,
    });
  },
  noteAIPanelValid() {
    const project = this.data.selectedProject, launch = this._aiPanelLaunch;
    if (!project || !launch) return false;
    return launch.request === (this._aiPanelRequest || 0)
      && launch.token === this._token && launch.token === String(wx.getStorageSync('token') || '')
      && project.project_id === launch.projectID
      && String(this.data.note && this.data.note.note_id || '') === launch.noteID
      && Number(this.data.note && this.data.note.revision || 0) === Number(launch.revision || 0)
      && this.currentDraftInstanceID() === launch.instanceID
      && this.noteAIStructureSignature() === launch.structure
      && !this.data.historyMode && !this.data.bodyReadOnly && !this.legacyStructured();
  },
  noteAIFacts() {
    const project = this.data.selectedProject || {};
    return [project.name && '项目：' + project.name, project.location && '地点：' + project.location,
      project.building_area > 0 && '建筑面积：' + project.building_area + ' 平方米', project.floors > 0 && '层数：' + project.floors,
      project.style && '风格：' + project.style, this.data.noteBody].filter(Boolean).join('\n').slice(0, 6000);
  },
  startNoteAI() {
    if (this.data.aiPanelStreaming || !this.noteAIPanelValid()) return;
    const launch = this._aiPanelLaunch, token = this._token, facts = this.noteAIFacts();
    if (!facts) { this.setData({ aiPanelError: '请先填写项目资料或笔记正文，AI 将以这些事实为依据。' }); return; }
    const extra = String(this.data.aiPanelPrompt || '').trim();
    const prompt = noteWritingPrompt({ title: this.data.noteTitle, facts, extra });
    const request = launch.request;
    const current = () => request === this._aiPanelRequest && launch === this._aiPanelLaunch && !this._unloaded
      && token === this._token && token === String(wx.getStorageSync('token') || '') && this.noteAIPanelValid();
    this.setData({ aiPanelStreaming: true, aiPanelText: '', aiPanelError: '', aiPanelNotice: '正在生成…' });
    try {
      this._aiPanelTask = startAIStream({
        messages: [{ role: 'user', content: prompt }],
        onChunk: partial => { if (current()) this.setData({ aiPanelText: String(partial || '') }); },
        onDone: full => {
          if (!current()) return;
          this._aiPanelTask = null;
          const text = String(full || '').trim();
          this.setData({ aiPanelStreaming: false, aiPanelText: text, aiPanelNotice: text ? '已生成，可编辑后插入或复制。' : '生成为空，请调整资料后重试。' });
        },
        onError: (message, statusCode) => {
          if (!current()) return;
          this._aiPanelTask = null;
          if (statusCode === 401 || statusCode === 403) {
            this._loaded = false; this.clearProtected();
            this.setData({ authorizationDenied: statusCode === 403, loginRequired: statusCode === 401, error: message || '工作台授权已失效，请联系管理员。' });
            return;
          }
          this.setData({ aiPanelStreaming: false, aiPanelError: message || '生成失败，请重试' });
        },
      });
    } catch (error) { this._aiPanelTask = null; this.setData({ aiPanelStreaming: false, aiPanelError: error.message || '生成失败，请重试' }); }
  },
  whenNoteIdle(launch) {
    if (!this.data.busy) return Promise.resolve(true);
    const epoch = this._epoch, started = Date.now();
    return new Promise(resolve => {
      const check = () => {
        // 关闭面板/切换草稿/超时后立即结束等待，不再轮询。
        if (this._unloaded || epoch !== this._epoch || !launch || launch !== this._aiPanelLaunch
          || !this.data.aiPanelOpen || this.currentDraftInstanceID() !== launch.instanceID) { resolve(false); return; }
        if (!this.data.busy) { resolve(true); return; }
        const timeoutMs = Number(this._aiIdleTimeoutMs) > 0 ? Number(this._aiIdleTimeoutMs) : 5000;
        if (Date.now() - started > timeoutMs) { resolve(false); return; }
        setTimeout(check, 120);
      };
      setTimeout(check, 120);
    });
  },
  async insertNoteAI() {
    let text = String(this.data.aiPanelText || '').trim();
    if (!text || this.data.aiPanelStreaming || !this.noteAIPanelValid()) return;
    if (this._aiPanelApplied && this._aiPanelApplied === text) { this.setData({ aiPanelNotice: '该结果已插入过，可继续编辑或复制。' }); return; }
    const launch = this._aiPanelLaunch;
    const idled = await this.whenNoteIdle(launch);
    if (!idled || launch !== this._aiPanelLaunch || !this.noteAIPanelValid()) {
      if (launch === this._aiPanelLaunch) this.setData({ aiPanelNotice: '笔记已变化，结果未插入，可复制后手动粘贴。' });
      return;
    }
    // 排队期间结果可能已被编辑或已采纳：等待后重新读取并二次去重。
    if (this.data.aiPanelStreaming) { this.setData({ aiPanelNotice: '正在生成，完成后可插入。' }); return; }
    const latest = String(this.data.aiPanelText || '').trim();
    if (!latest) return;
    if (this._aiPanelApplied && this._aiPanelApplied === latest) { this.setData({ aiPanelNotice: '该结果已插入过，可继续编辑或复制。' }); return; }
    text = latest;
    const existing = String(this.data.noteBody || '');
    const cursorNow = this._noteCursor >= 0 ? Math.max(0, Math.min(this._noteCursor, existing.length)) : existing.length;
    const separator = existing && cursorNow >= existing.length ? '\n\n' : '';
    const room = Math.max(0, 8000 - existing.length - separator.length);
    let inserted = room > 0 ? text.slice(0, room) : '';
    // 截断不得产生孤立代理字符。
    if (/[\uD800-\uDBFF]$/.test(inserted)) inserted = inserted.slice(0, -1);
    const cursor = cursorNow;
    let bodyValue;
    if (!inserted) bodyValue = existing;
    else if (cursor < existing.length) bodyValue = (existing.slice(0, cursor) + inserted + existing.slice(cursor)).slice(0, 8000);
    else bodyValue = (existing + separator + inserted).slice(0, 8000);
    const truncated = inserted.length < text.length;
    if (inserted) this._aiPanelApplied = text;
    this._noteCursor = cursor + separator.length + inserted.length;
    this.setData({
      noteBody: bodyValue,
      noteBlocks: this.usesNoteLayout() ? this.data.noteBlocks : [textBlock(bodyValue)],
      noteSendReady: false, ...this.noteLayoutPatch(this.data.noteMedia, { description: bodyValue }),
      aiPanelNotice: inserted
        ? (truncated ? `已插入前 ${inserted.length} 字，剩余 ${text.length - inserted.length} 字可复制后手动补充。` : '已插入，可继续编辑。')
        : '正文已满 8000 字，请复制后手动替换。',
    }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  copyNoteAI() { if (!this.noteAIPanelValid()) return; const text = String(this.data.aiPanelText || ''); if (text) wx.setClipboardData({ data: text }); },
  // T1.1 双向确认：回填结果分「已应用 / 暂时拒绝 / 目标失效」三类回传 AI 页。
  // 已应用的重复请求只重放成功确认，不重复追加；暂时拒绝可重试；目标失效须重新发起。
  receiveNoteWriting(payload, launch) {
    const ack = this.settleNoteWriting(payload, launch);
    if (launch && launch.channel && typeof launch.channel.emit === 'function') {
      try { launch.channel.emit('writingAck', ack); } catch (_) { /* 通道已关闭时由 AI 页超时兜底，文案留在 AI 页 */ }
    }
    return ack;
  },
  noteWritingAck(state, message, launch, payload, replayed) {
    return { state, message, replayed, request: Number(payload && payload.request) || 0, operation: String(payload && payload.operation || '') };
  },
  noteWritingPayloadKey(payload) {
    return JSON.stringify({ title: String(payload && payload.title || ''), text: String(payload && payload.text || '') });
  },
  // 已应用后的重放只看「目标是否仍是同一个」：正文已被本次采纳改过，不能再拿旧签名比对。
  sameAppliedNoteTarget(launch) {
    const note = this.data.note, project = this.data.selectedProject;
    return launch.token === String(wx.getStorageSync('token') || '')
      && !!project && project.project_id === launch.projectID
      && (note && note.note_id || '') === launch.noteID && (note && note.revision || 0) === launch.revision
      && this.draftInstanceMatches(launch.instanceID)
      && !this.data.historyMode && !this.data.bodyReadOnly;
  },
  settleNoteWriting(payload, launch) {
    const payloadKey = this.noteWritingPayloadKey(payload);
    const operation = String(payload && payload.operation || '');
    // 回执丢失后重进 AI 页的再次采纳：同一 operation 已在当前实例应用过，只重放成功确认。
    const recorded = this._appliedNoteWriting;
    if (recorded && operation && recorded.operation === operation
      && recorded.account === draftAccount() && recorded.projectID === launch.projectID && recorded.instanceID === launch.instanceID) {
      if (!this.sameAppliedNoteTarget(launch)) {
        launch.state = 'invalid';
        launch.message = '笔记、账号或版本已变化，AI 文案未采用，请重新发起。';
        this.setData({ notice: launch.message });
        return this.noteWritingAck('invalid', launch.message, launch, payload, false);
      }
      if (recorded.payloadKey === payloadKey) {
        const message = 'AI 文案已采纳过，本次不会重复追加。';
        this.setData({ notice: message });
        return this.noteWritingAck('applied', message, launch, payload, true);
      }
      launch.state = 'invalid';
      launch.message = '本次 AI 文案已采纳过，修改后的内容未采纳；请返回后重新发起。';
      this.setData({ notice: launch.message });
      return this.noteWritingAck('invalid', launch.message, launch, payload, false);
    }
    if (launch.state === 'applied') {
      // 账号/草稿实例/修订/受保护状态在应用后变化时，旧成功不得再重放。
      if (!this.sameAppliedNoteTarget(launch)) {
        launch.state = 'invalid';
        launch.message = '笔记、账号或版本已变化，AI 文案未采用，请重新发起。';
        this.setData({ notice: launch.message });
        return this.noteWritingAck('invalid', launch.message, launch, payload, false);
      }
      if (launch.appliedPayloadKey && launch.appliedPayloadKey !== payloadKey) {
        launch.state = 'invalid';
        launch.message = '本次 AI 文案已采纳过，修改后的内容未采纳；请返回后重新发起。';
        this.setData({ notice: launch.message });
        return this.noteWritingAck('invalid', launch.message, launch, payload, false);
      }
      const message = 'AI 文案已处理，本次重复采纳不会重复追加。';
      this.setData({ notice: message });
      return this.noteWritingAck('applied', message, launch, payload, true);
    }
    if (launch.state === 'invalid') return this.noteWritingAck('invalid', launch.message, launch, payload, true);
    const note = this.data.note;
    const accountChanged = launch.token !== String(wx.getStorageSync('token') || '');
    const targetChanged = !payload || payload.source !== 'project_note'
      || payload.project_id !== launch.projectID || payload.note_id !== launch.noteID || Number(payload.note_revision) !== launch.revision
      || !this.draftInstanceMatches(launch.instanceID) || (payload.draft_instance_id && payload.draft_instance_id !== (launch.instanceID || ''))
      || (note && note.note_id || '') !== launch.noteID || (note && note.revision || 0) !== launch.revision
      || this.legacyStructured();
    // 目标失效（换账号/换草稿实例/修订变化）属永久拒绝，必须重新发起并绑定当前目标。
    if (accountChanged || targetChanged || this.data.historyMode || this.data.bodyReadOnly || this.noteWritingSignature() !== launch.signature) {
      launch.state = 'invalid';
      launch.message = accountChanged ? '账号已变化，AI 文案未采用；请用当前账号重新发起。' : '笔记、账号或版本已变化，AI 文案未采用，请重新发起。';
      this.setData({ notice: launch.message });
      return this.noteWritingAck('invalid', launch.message, launch, payload, false);
    }
    // 暂时拒绝（保存/处理中）不标记失效，解除后可再次采纳成功。
    if (this.data.busy) {
      const message = '笔记正在保存或处理，AI 文案暂未采用；稍后可再次采纳。';
      this.setData({ notice: message });
      return this.noteWritingAck('retryable', message, launch, payload, false);
    }
    const text = String(payload && payload.text || '').trim();
    if (!text || text === this.data.noteBody.trim()) {
      const message = '没有新的文案可追加，原笔记已保留。';
      this.setData({ notice: message });
      return this.noteWritingAck('retryable', message, launch, payload, false);
    }
    const body = this.data.noteBody ? this.data.noteBody + '\n\n' + text : text;
    if (body.length > 8000) {
      const message = '追加后超过笔记字数上限，AI 文案未采用，请先精简原文。';
      this.setData({ notice: message });
      return this.noteWritingAck('retryable', message, launch, payload, false);
    }
    launch.state = 'applied';
    launch.message = 'AI 文案已带回此笔记，请核对后保存新修订。';
    launch.appliedPayloadKey = payloadKey;
    this._appliedNoteWriting = { account: draftAccount(), projectID: launch.projectID, instanceID: launch.instanceID || '', operation, payloadKey };
    const title = this.data.noteTitle || String(payload.title || '').trim();
    this.setData({ noteTitle: title, noteBody: body, noteBlocks: this.usesNoteLayout() ? this.data.noteBlocks : [textBlock(body)], noteSendReady: false,
      ...this.noteLayoutPatch(this.data.noteMedia, { title, description: body }), notice: launch.message },
      () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
    return this.noteWritingAck('applied', launch.message, launch, payload, false);
  },
  async copyProjectNote() {
    const note = this.data.note; if (!note || this.data.busy || this.data.historyMode) return;
    if (!await this.confirmDiscardChanges()) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    try {
      const copy = await api.copyProjectNote(note.note_id, note.revision);
      if (!this.current(epoch)) return;
      this._selectedNoteID = copy.note_id; this._newNote = false; this._selectedVersionID = '';
      this.setData({ busy: false });
      await this.refreshProject('已复制保存过的笔记内容。副本不含历史分享、项目反馈或确认记录。');
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '笔记复制失败' }); }
  },
  async deleteProjectNote(target, fromList, launched) {
    const note = target && target.note_id ? target : this.data.note; if (!note || this.data.busy || this.data.historyMode) return;
    const epoch = launched ? launched.epoch : this._epoch, token = launched ? launched.token : this._token;
    const confirmed = await new Promise(resolve => wx.showModal({ title: '删除这条草稿？', content: '删除后将从草稿列表移除。已冻结版本、项目反馈和现有分享仍保留。需要停止分享时请另行撤回。', confirmText: '删除草稿', confirmColor: '#a33b31', success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
    const current = fromList ? this.data.notes.find(item => item.note_id === note.note_id) : this.data.note;
    if (!confirmed || !this.current(epoch) || this._token !== token || !current || current.note_id !== note.note_id || Number(current.revision) !== Number(note.revision)) return;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.deleteProjectNote(note.note_id, note.revision);
      if (!this.current(epoch) || this._token !== token) return;
      if (fromList) {
        const notes = this.data.notes.filter(item => item.note_id !== note.note_id);
        const values = { notes, busy: false, notice: '笔记已移除。' };
        const selected = this.data.note && this.data.note.note_id === note.note_id;
        if (selected) {
          this._selectedNoteID = ''; this._newNote = false;
          Object.assign(values, { note: null, noteTitle: '', noteBody: '', editableNoteTexts: [], noteMedia: [], bodyReadOnly: false });
        }
        this.setData(values, () => {
          if (!selected) return;
          this._noteFormBaseline = this.noteFormSignature();
          if (this._loadedFormState) Object.assign(this._loadedFormState, { noteTitle: '', noteBody: '', noteMedia: [] });
        });
        return;
      }
      this._selectedNoteID = ''; this._newNote = true; this._selectedVersionID = ''; this._shareAttempt = null;
      this.resetDraftInstance();
      this.setData({ busy: false });
      await this.refreshProject('草稿已移除，历史版本与业主记录仍保留。');
    } catch (error) { if (this.current(epoch) && this._token === token && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: Number(error && error.statusCode) === 409 ? '笔记已更新，请刷新后再删除。' : error.message || '笔记删除失败' }); }
  },
  async createProjectNote() { return this.persistNote(false); },
  async saveProjectNote() { return this.persistNote(true); },
  async persistNote(update) {
    const project = this.data.selectedProject, note = this.data.note;
    let draft = this.noteDraft();
    if (!project || !draft.title || this.noteDraftEmpty(draft) || update && !note || this.data.busy) return;
    if (this._saveConflict) { this.setData({ error: '请返回项目并重新打开，核对最新内容后再保存。' }); return; }
    if (this.data.newProjectNote) {
      if (this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired
        || (this.data.accessRecheckRequired && !this._saveAttempt)) return;
      const epoch = this._epoch, instanceID = this.currentDraftInstanceID();
      const missing = this.data.noteMedia.find(item => item.draft_file && !localFileUsable(item.draft_file.path));
      if (missing) return this.setData({ error: '「' + missing.title + '」的临时文件已失效，请移除后重新添加。' });
      if (!project.project_id && !await this.createProjectNoteProject()) return;
      if (!this.current(epoch) || this.currentDraftInstanceID() !== instanceID) return;
      if (!await this.uploadStagedFirstNoteMedia() || !this.current(epoch) || this.currentDraftInstanceID() !== instanceID) return;
      draft = this.noteDraft();
    }
    // 一旦恢复创建结果，后续编辑必须走更新，不能再次创建同一份草稿。
    update = !!note;
    if (!update) delete draft.expected_revision;
    return this.runSaveAttempt(this.newSaveAttempt(update ? 'update_note' : 'create_note', draft));
  },
  // 失败队列按「账号+项目+草稿」分开保存：切换笔记不丢、连续新建不串、刷新竞态不覆盖。
  mediaFailureOwnerKey() {
    const project = this.data.selectedProject;
    if (!project) return '';
    const noteID = this.data.note && this.data.note.note_id || this._selectedNoteID || '';
    return draftAccount() + '|' + project.project_id + '|' + (noteID ? 'note:' + noteID : 'draft:' + this.currentDraftInstanceID());
  },
  mediaFailureStore() { return this._noteMediaFailures || (this._noteMediaFailures = {}); },
  mediaFailuresFor(ownerKey) {
    if (!ownerKey) return [];
    const store = this.mediaFailureStore();
    return Array.isArray(store[ownerKey]) ? store[ownerKey] : [];
  },
  setMediaFailures(ownerKey, items) {
    if (!ownerKey) return;
    const store = this.mediaFailureStore();
    // 先删再写：刷新该归属的最近性。空队列不占名额，否则成功批次会挤掉真实的失败队列。
    delete store[ownerKey];
    if (!items.length) return;
    store[ownerKey] = items;
    const keys = Object.keys(store);
    // 只保留最近 10 个有失败项的归属，避免随草稿切换无限增长。
    if (keys.length > 10) keys.slice(0, keys.length - 10).forEach(key => { if (key !== ownerKey) delete store[key]; });
  },
  adoptMediaFailureQueue(noteID) {
    const project = this.data.selectedProject;
    if (!project || !noteID) return;
    const store = this.mediaFailureStore();
    const prefix = draftAccount() + '|' + project.project_id + '|';
    const draftKey = prefix + 'draft:' + this.currentDraftInstanceID();
    const noteKey = prefix + 'note:' + noteID;
    const items = store[draftKey];
    if (!items || !items.length) return;
    store[noteKey] = (store[noteKey] || []).concat(items);
    delete store[draftKey];
  },
  // 只读取当前归属的队列，不创建也不销毁其它归属。
  publishMediaFailures() {
    const ownerKey = this.mediaFailureOwnerKey();
    const items = this.mediaFailuresFor(ownerKey);
    // 只看不建：浏览其它笔记不得凭空创建空归属，避免把真实失败挤掉；有关联时刷新最近性。
    if (ownerKey && items.length) {
      const store = this.mediaFailureStore();
      delete store[ownerKey];
      store[ownerKey] = items;
    }
    const retryCount = Math.min(items.length, 9);
    this.setData({
      mediaUploadFailures: items.map(({ placement: _placement, ...item }) => item),
      mediaFailureSummary: items.map(item => item.name).join('、'),
      mediaRetryLabel: items.length > 9 ? `重试下一批 ${retryCount} 个（共 ${items.length} 个待处理）` : `重试失败的 ${items.length} 个素材`,
    });
  },
  // 失效回调先把已成功素材挂到对应归属，返回该草稿时再接纳，避免「队列删了、素材也没了」。
  stashPendingMedia(ownerKey, uploadedFiles) {
    if (!ownerKey || !uploadedFiles.length) return;
    const store = this._noteMediaPending || (this._noteMediaPending = {});
    const assets = uploadedNoteMedia(uploadedFiles);
    store[ownerKey] = (store[ownerKey] || []).concat(assets);
    // 挂起素材同样按归属有界，避免被放弃的草稿长期滞留。
    const keys = Object.keys(store);
    if (keys.length > 10) keys.slice(0, keys.length - 10).forEach(key => delete store[key]);
    writePendingMediaStore(store);
  },
  restorePendingMedia() {
    this._noteMediaPending = Object.assign(readPendingMediaStore(), this._noteMediaPending || {});
  },
  acceptPendingMedia() {
    const ownerKey = this.mediaFailureOwnerKey();
    const store = this._noteMediaPending;
    if (!ownerKey || !store || !store[ownerKey] || !store[ownerKey].length) return;
    const assets = store[ownerKey];
    delete store[ownerKey];
    writePendingMediaStore(store);
    // 视频笔记只放 1 个视频：已经有视频时，补回的素材里再来的视频不进笔记。
    let videoTaken = !!layoutVideo(this.data.noteMedia);
    const accepted = this.data.noteLayout === 'video' ? assets.filter(item => item.kind !== 'video' || !videoTaken && (videoTaken = true)) : assets;
    const nextMedia = mergeUploadedNoteMedia(this.data.noteMedia, accepted);
    const remainsStructured = this.legacyStructured();
    const nextBlocks = remainsStructured
      ? withVisibleMediaBlocks(withoutUnavailableMediaBlocks(this.data.noteBlocks, nextMedia), nextMedia)
      : this.data.noteBlocks;
    if (!this._noteNewCoverID) {
      const savedCover = String(this.data.note && this.data.note.cover_media_id || '');
      const addedImage = accepted.find(item => item.kind === 'image');
      if (addedImage && !savedCover) this._noteNewCoverID = mediaID(addedImage);
    }
    this.setData({
      noteMedia: nextMedia, noteBlocks: decorateNoteBlocks(nextBlocks, nextMedia),
      noteBody: remainsStructured ? projectArticleBody(nextBlocks) : this.data.noteBody,
      noteSendReady: false, ...this.noteLayoutPatch(nextMedia), notice: '已补回后台完成的上传素材。',
    }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  openMediaSettings() {
    const project = this.data.selectedProject;
    if (!project || !this.data.mediaPermissionDenied || this.data.busy || this.data.historyMode || this.data.bodyReadOnly
      || this._noteMediaUpload || this._mediaPicker || this._mediaSettings || !this.current(this._epoch) || this._unloaded) return;
    const owner = { token: this._token, projectID: project.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 };
    this._mediaSettings = owner;
    this._pendingPickerFeedback = null;
    const finish = feedback => {
      if (this._mediaSettings !== owner) return;
      this._mediaSettings = null;
      if (this._unloaded || owner.token !== this._token || owner.token !== String(wx.getStorageSync('token') || '')
        || owner.generation !== (this._protectedGeneration || 0) || !this.data.selectedProject || owner.projectID !== this.data.selectedProject.project_id
        || owner.instanceID !== this.currentDraftInstanceID()) return;
      // 原生回调可能早于 onShow；复用草稿绑定提示，权限重验后再呈现，不自动重开选择器。
      this._pendingPickerFeedback = { owner, data: feedback };
      if (!this.data.accessRecheckRequired) this.setData(feedback);
    };
    const failed = error => finish({ error: '', notice: /cancel/i.test(String(error && (error.errMsg || error.message) || ''))
      ? '已取消设置，原内容保持不变。' : '暂时无法打开权限设置，请稍后重试。', mediaPermissionDenied: true });
    if (typeof wx.openSetting !== 'function') { failed(); return; }
    try {
      wx.openSetting({
        success: result => {
          const settings = result && result.authSetting || {};
          const denied = ['scope.camera', 'scope.record'].some(scope => settings[scope] === false);
          finish({ error: '', notice: denied ? '相关权限仍未开启，可调整设置后重新选择素材。' : '设置已返回，请重新选择图片或视频。', mediaPermissionDenied: denied });
        },
        fail: failed,
        complete: () => { if (this._mediaSettings === owner) this._mediaSettings = null; },
      });
    } catch (error) { failed(error); }
  },
  chooseNoteDocument() {
    const project = this.data.selectedProject;
    if (!project || this.data.busy || this._noteMediaUpload || this._mediaPicker || this._mediaSettings) return;
    const picker = { token: this._token, projectID: project.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 };
    this._mediaPicker = picker;
    const release = () => { if (this._mediaPicker === picker) this._mediaPicker = null; };
    const pickerValid = () => picker.token === this._token && picker.token === String(wx.getStorageSync('token') || '')
      && (this._protectedGeneration || 0) === picker.generation
      && !!this.data.selectedProject && this.data.selectedProject.project_id === picker.projectID
      && this.currentDraftInstanceID() === picker.instanceID;
    const pickerOwned = () => this._mediaPicker === picker;
    const pickerFeedback = feedback => {
      if (pickerValid()) this.setData(feedback);
    };
    try {
      pickProjectNoteUpload(wx, 4, pickerOwned, files => {
        release();
        if (!pickerValid() || this.data.busy || this.data.historyMode || this.data.bodyReadOnly) return;
        this.uploadNoteMedia(files);
      }, (error, permissionDenied, cancelled) => {
        release();
        if (cancelled) pickerFeedback({ notice: '已取消，原内容保持不变。', error: '', mediaPermissionDenied: false });
        else if (error) pickerFeedback({ error: String(error), notice: '', mediaPermissionDenied: permissionDenied === true });
      });
    } catch (_) {
      release();
      pickerFeedback({ error: '文档选择失败，请稍后重新选择。', notice: '' });
    }
  },
  chooseNoteMedia() { return this.pickNoteUploads(['拍摄或相册', '微信聊天图片', '微信聊天视频（MP4）', '微信聊天文件'], [0, 2, 3, 4]); },
  // 选素材的共同部分：菜单项与来源一一对应。选择器发起时绑定身份：原生 success 与 onShow 顺序不固定，迟到回调用原身份校验，避免跨账号上传。
  // upload 可换成别的上传方法（例如视频封面），不传就走通用上传。
  pickNoteUploads(itemList, sources, mediaTypes, upload, count) {
    const project = this.data.selectedProject;
    if (!project || this.data.busy || this._noteMediaUpload || this._mediaPicker || this._mediaSettings) return;
    const picker = { token: this._token, projectID: project.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0 };
    this._mediaPicker = picker;
    const release = () => { if (this._mediaPicker === picker) this._mediaPicker = null; };
    const pickerOwned = () => this._mediaPicker === picker;
    const pickerInDraft = () => picker.token === this._token && picker.token === String(wx.getStorageSync('token') || '')
      && (this._protectedGeneration || 0) === picker.generation
      && !!this.data.selectedProject && this.data.selectedProject.project_id === picker.projectID
      && this.currentDraftInstanceID() === picker.instanceID;
    const pickerFeedback = feedback => {
      if (!pickerInDraft()) return;
      this._pendingPickerFeedback = { owner: { token: picker.token, projectID: picker.projectID, instanceID: picker.instanceID, generation: picker.generation }, data: feedback };
      this.setData(feedback);
    };
    const pick = index => pickProjectNoteUpload(wx, sources[index], pickerOwned, files => {
      release();
      if (!pickerInDraft() || this.data.busy || this.data.historyMode || this.data.bodyReadOnly) return;
      this._pendingPickerFeedback = null;
      this.setData({ mediaPermissionDenied: false });
      (upload || this.uploadNoteMedia).call(this, files);
    }, (error, permissionDenied, cancelled) => {
      release();
      if (cancelled) pickerFeedback({ notice: '已取消，原内容保持不变。', error: '', mediaPermissionDenied: false });
      else if (error) pickerFeedback({ error: String(error), notice: '', mediaPermissionDenied: permissionDenied === true });
    }, mediaTypes, count);
    // 只有一个来源时不必选，直接打开选择器。
    if (!itemList) return pick(0);
    try {
      wx.showActionSheet({
        itemList,
        success: result => pick(Number(result && result.tapIndex)),
        fail: () => { release(); pickerFeedback({ notice: '已取消，原内容保持不变。', error: '', mediaPermissionDenied: false }); },
      });
    } catch (_) { release(); pickerFeedback({ error: '素材选择失败，请稍后重新选择。', notice: '', mediaPermissionDenied: false }); }
  },
  uploadNoteMedia(files, retryPaths) {
    // 视频笔记只放 1 个视频，先经过替换确认；其它布局直接进上传批次。
    return this.data.noteLayout === 'video' ? this.uploadNoteVideo(files, retryPaths) : this.uploadNoteMediaBatch(files, retryPaths);
  },
  stageFirstNoteMedia(files, kept, role) {
    const additions = files.map(file => {
      const localPath = file.tempFilePath || file.path;
      const title = uploadFileName({ ...file, tempFilePath: localPath }, 0);
      const document = file.entry === 'file' || file.fileType === 'document';
      const kind = document ? 'document' : isVideoFile(file) ? 'video' : 'image';
      const kindLabel = documentKindLabel({ title });
      const mime = document ? {
        PDF: 'application/pdf',
        DOCX: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
        PPTX: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
      }[kindLabel] : '';
      return { media_id: this.newDraftInstanceID(), kind, mime: mime || '', title, kind_label: kindLabel, local_path: localPath,
        thumb_path: file.thumbTempFilePath || '', note_role: role || '',
        draft_file: { path: localPath, name: file.name || '' } };
    });
    const noteMedia = kept.concat(additions);
    this.setData({ noteMedia, error: '', notice: '', noteSendReady: false, ...this.noteLayoutPatch(noteMedia) },
      () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  async uploadStagedFirstNoteMedia() {
    const staged = this.data.noteMedia.filter(item => item.draft_file);
    if (!staged.length) return true;
    const batch = { ...this.sendOperationIdentity(), tasks: new Set() };
    const current = () => this._noteMediaUpload === batch && !this._unloaded
      && this._token === batch.token && String(wx.getStorageSync('token') || '') === batch.token
      && draftAccount() === batch.account && (this._protectedGeneration || 0) === batch.generation
      && this.data.selectedProject?.project_id === batch.projectID && this.currentDraftInstanceID() === batch.instanceID;
    this._noteMediaUpload = batch;
    this.setData({ busy: true, error: '', notice: '正在上传笔记素材' });
    try {
      for (const item of staged) {
        if (!current()) return false;
        const { path, name } = item.draft_file;
        if (!localFileUsable(path)) throw new Error('「' + item.title + '」的临时文件已失效，请移除后重新添加。');
        let task;
        try {
          const asset = assetOf(await api.uploadProjectNoteMedia(batch.projectID, path, name, activeTask => {
            if (typeof activeTask?.abort === 'function') { task = activeTask; batch.tasks.add(task); }
          }));
          if (!current()) return false;
          if (!mediaID(asset)) throw new Error('没有收到素材编号，请重试。');
          const { draft_file, ...local } = item;
          // 替换原位置，保留选图顺序、说明与手动封面；下次只上传仍是临时文件的项。
          const noteMedia = this.data.noteMedia.map(entry => mediaID(entry) === mediaID(item) ? { ...local, ...asset } : entry);
          this.setData({ noteMedia, noteImageCaptionID: '', ...this.noteLayoutPatch(noteMedia) });
        } finally {
          batch.tasks.delete(task);
        }
      }
      return true;
    } catch (error) {
      if (current() && !this.handleAuthorizationFailure(error)) {
        if (Number(error.statusCode) === 404) this.handleNoteMediaAccessFailure(404);
        else this.setData({ error: '素材上传失败：' + (error.message || uploadFailureMessage(error)), notice: '' });
      }
      return false;
    } finally {
      if (this._noteMediaUpload === batch) {
        this._noteMediaUpload = null;
        if (String(wx.getStorageSync('token') || '') === batch.token && !this._unloaded) this.setData({ busy: false });
      }
    }
  },
  // 纯图片批次最多两路，含视频的批次沿用串行。成功与失败都按选图位置归集。
  // replaceVideoID 不为空表示替换视频：新视频传成功后才移除旧视频和它的封面。
  async uploadNoteMediaBatch(files, retryPaths, replaceVideoID = '') {
    const project = this.data.selectedProject;
    // 不允许并发重入：同一时间只允许一个上传批次持有锁与队列归属。
    if (!project || !files.length || this._noteMediaUpload || this.data.busy || this.data.historyMode || this.data.bodyReadOnly) return;
    // 从聊天里选的文档只带 path；统一成 tempFilePath，批次占位、失败队列与选图位置才认得同一个文件。
    files = files.map(file => file.tempFilePath ? file : { ...file, tempFilePath: file.path });
    // 客户端预检先于任何请求：大小/类型/累计数量超限直接提示，不发起注定失败的请求。
    // 替换视频时旧视频和它的封面马上要让位，不计入数量上限。
    const kept = (this.data.noteMedia || []).filter(item => !replaceVideoID || mediaID(item) !== replaceVideoID && item.note_role !== 'cover');
    const rejection = noteLayoutRejection(this.data.noteLayout, files) || noteMediaPrecheck(kept, files);
    if (rejection) return this.rejectNoteUpload(rejection);
    if (this.data.newProjectNote) return this.stageFirstNoteMedia(files, kept);
    const ownerKey = this.mediaFailureOwnerKey();
    const queue = this.mediaFailuresFor(ownerKey);
    // 批次身份：账号/项目/草稿实例三元绑定。换账号后旧批次必须停止，不能用新账号凭证发旧账号的文件。
    const operationID = 'note-media-' + Date.now() + '-' + (this._mediaUploadSequence = (this._mediaUploadSequence || 0) + 1);
    const batch = { operationID, token: this._token, projectID: project.project_id, instanceID: this.currentDraftInstanceID(), generation: this._protectedGeneration || 0, tasks: new Set() };
    const batchValid = () => !batch.accessDenied && !this._unloaded && (this._protectedGeneration || 0) === batch.generation;
    const ownsUpload = () => !!(this._noteMediaUpload && this._noteMediaUpload.operationID === operationID);
    const sameAccount = () => batch.token === this._token && batch.token === String(wx.getStorageSync('token') || '');
    const sameProject = () => !!this.data.selectedProject && this.data.selectedProject.project_id === batch.projectID;
    const sameBatch = () => batchValid() && sameAccount() && sameProject()
      && this.currentDraftInstanceID() === batch.instanceID
      && !this.data.historyMode && !this.data.bodyReadOnly;
    this._noteMediaUpload = batch;
    // 聊天文件的类型是 file、来源是 file，同样按文档显示占位。
    const visibleFiles = files.map(file => ({ path: file.tempFilePath, image: file.fileType === 'image', document: file.fileType === 'document' || file.entry === 'file', status: '等待上传' }));
    this.setData({ busy: true, error: '', notice: '', noteMediaUploading: visibleFiles });
    const showUploadStatus = (position, status) => {
      if (!sameBatch() || !ownsUpload()) return;
      visibleFiles[position] = Object.assign({}, visibleFiles[position], { status });
      this.setData({ noteMediaUploading: visibleFiles.slice() });
    };
    this.publishMediaFailures();
    const baseSelection = { prefix: this.data.noteMedia.map(mediaID), ids: files.map(() => '') };
    const retryItems = new Map(retryPaths ? queue.map(item => [item.tempFilePath, item]) : []);
    const uploadsByPosition = [], failuresByPosition = [];
    let nextPosition = 0;
    const uploadNext = async () => {
      while (nextPosition < files.length && sameBatch() && ownsUpload()) {
        const position = nextPosition++;
        const file = files[position];
        const retry = retryItems.get(file.tempFilePath);
        const placement = retry && retry.placement || { selection: baseSelection, index: position };
        let task;
        showUploadStatus(position, '上传中');
        try {
          // 聊天里选的文件带原文件名，服务端用它区分 PDF/DOCX/PPTX；相册文件不带时由服务端按上传文件名判断。
          const asset = assetOf(await api.uploadProjectNoteMedia(batch.projectID, file.tempFilePath, file.name, activeTask => {
            if (activeTask && typeof activeTask.abort === 'function') {
              task = activeTask;
              batch.tasks.add(task);
            }
          }));
          // 保存到发起的草稿，切走后的成功项由原草稿接纳。
          if (batchValid() && sameAccount() && ownsUpload()) {
            uploadsByPosition[position] = { file, placement, asset: Object.assign({}, asset, file.thumbTempFilePath ? { thumb_path: file.thumbTempFilePath } : {}) };
            showUploadStatus(position, '已上传');
          }
        } catch (error) {
          const status = Number(error && error.statusCode);
          if ([401, 403, 404].includes(status)) {
            // 已结束的任务不需要中止。另一条请求如仍在途，由保护性清空取消。
            batch.tasks.delete(task);
            if (sameAccount() && batchValid() && ownsUpload()) {
              batch.accessDenied = true;
              if (status === 401 || sameProject()) this.handleNoteMediaAccessFailure(status);
              else abortNoteUploadTasks(batch);
            }
            return;
          }
          if (!sameBatch() || !ownsUpload()) return;
          failuresByPosition[position] = { tempFilePath: file.tempFilePath, fileType: file.fileType || '', entry: file.entry || '', thumbTempFilePath: file.thumbTempFilePath || '', name: retry && retry.name || uploadFileName(file, position), message: uploadFailureMessage(error), statusCode: status || 0, networkError: !!(error && error.networkError), errMsg: String(error && error.errMsg || ''), placement };
          showUploadStatus(position, '上传失败');
        } finally {
          batch.tasks.delete(task);
        }
      }
    };
    if (files.length > 1 && files.every(file => file.fileType === 'image')) {
      await Promise.all([uploadNext(), uploadNext()]);
    } else {
      await uploadNext();
    }

    const uploadedFiles = uploadsByPosition.filter(Boolean);
    const failures = failuresByPosition.filter(Boolean);
    const commit = () => {
      for (const { asset, placement } of uploadedFiles) placement.selection.ids[placement.index] = mediaID(asset);
      // 成功项（含重试成功）从队列移除；失败项合并去重并刷新原因。
      const succeeded = new Set(uploadedFiles.map(item => item.file.tempFilePath));
      let remaining = queue.filter(item => !succeeded.has(item.tempFilePath));
      for (const item of failures) {
        const existing = remaining.find(entry => entry.tempFilePath === item.tempFilePath);
        if (existing) Object.assign(existing, item); else remaining.push(item);
      }
      // 重试轮转：本轮仍失败的项移到未尝试项之后，避免队首持续失败把所有后续项锁死。
      // 轮转集合按操作传入（闭包），旧重试收尾不会清掉新重试的集合。
      const retried = retryPaths;
      if (retried && retried.size) {
        const retriedFailures = remaining.filter(item => retried.has(item.tempFilePath));
        const untouched = remaining.filter(item => !retried.has(item.tempFilePath));
        remaining = untouched.concat(retriedFailures);
      }
      this.setMediaFailures(ownerKey, remaining.slice());
      return remaining;
    };

    // 换账号/卸载后不得再写入任何存储，避免旧回调重建已清空的状态。
    // 卸载/撤权（clearProtected）后批次已废止：不得再写队列、挂起素材、发布或改 busy。
    const accountValid = batchValid() && sameAccount() && ownsUpload();
    const remaining = accountValid ? commit() : null;
    const sameDraft = accountValid && sameProject()
      && this.currentDraftInstanceID() === batch.instanceID && !this.data.historyMode && !this.data.bodyReadOnly;
    if (sameDraft && ownsUpload()) {
      this._noteMediaUpload = null;
      // 替换视频且新视频传成功了，才移除旧视频和它的封面；没传成功时原来的都在。
      const replaced = !!replaceVideoID && uploadedFiles.some(item => item.asset.kind === 'video');
      const base = this.data.noteMedia.filter(item => !replaced || mediaID(item) !== replaceVideoID && item.note_role !== 'cover');
      const noteMedia = mergeUploadedNoteMedia(base, uploadedNoteMedia(uploadedFiles));
      if (!(this.data.note && this.data.note.cover_media_id)) {
        const covers = new Set(uploadedFiles.filter(item => item.asset.kind === 'image' || item.file.fileType === 'image').map(item => mediaID(item.asset)));
        if (this._noteNewCoverID) covers.add(this._noteNewCoverID);
        const cover = noteMedia.find(item => covers.has(mediaID(item)));
        if (cover) this._noteNewCoverID = mediaID(cover);
      }
      const historyCount = Math.max(0, remaining.length - failures.length);
      const baseNotice = `已上传 ${uploadedFiles.length} 个，${failures.length} 个失败${failures.length ? '，可重试' : ''}`;
      const nextMedia = noteMedia.map(item => item.kind === 'document' ? { ...item, kind_label: documentKindLabel(item) } : item);
      const remainsStructured = this.legacyStructured();
      const cleanBlocks = remainsStructured ? withoutUnavailableMediaBlocks(this.data.noteBlocks, nextMedia) : this.data.noteBlocks;
      const nextBlocks = remainsStructured ? withVisibleMediaBlocks(cleanBlocks, nextMedia) : cleanBlocks;
      this.setData({
        noteMedia: nextMedia, noteBlocks: decorateNoteBlocks(nextBlocks, nextMedia),
        noteBody: remainsStructured ? projectArticleBody(nextBlocks) : this.data.noteBody, noteSendReady: false, ...this.noteLayoutPatch(nextMedia), noteMediaUploading: [], busy: false,
        notice: historyCount ? `${baseNotice}（另有 ${historyCount} 个历史失败待重试）` : baseNotice,
        error: remaining.length && !uploadedFiles.length ? remaining[0].message : '',
      });
      this.publishMediaFailures();
      if (failures.length) wx.showToast({ title: `${failures.length} 个素材上传失败`, icon: 'none' });
      return;
    }
    // 项目/草稿切走但账号未变：已成功素材挂到原草稿名下等待接纳。
    if (accountValid && ownerKey && uploadedFiles.length) this.stashPendingMedia(ownerKey, uploadedFiles);
    if (ownsUpload()) {
      this._noteMediaUpload = null;
      // 页面未卸载时释放自己的锁；换账号但尚未 onShow 也允许解锁（不写受保护数据、不重建队列）。
      if (!this._unloaded) this.setData({ busy: false, noteMediaUploading: [] });
    }
    if (accountValid) this.publishMediaFailures();
  },
  // 认证/授权失败隐藏同账号草稿并废弃旧响应；资源不存在仍清空。
  handleNoteMediaAccessFailure(status) {
    if (status === 401 || status === 403) {
      this.handleAuthorizationFailure({ statusCode: status, message: status === 401
        ? '登录已失效，请重新登录。' : '项目访问权限或工作台授权已变更，请重新检查或联系管理员。' });
      return;
    }
    this._epoch = (this._epoch || 0) + 1;
    this._loaded = false;
    this.clearProtected();
    this.setData({ loginRequired: status === 401, projectLoadFailed: status !== 401, error: status === 401 ? '' : '项目访问权限已变更，请重新加载或联系管理员。' });
  },
  async retryNoteMediaFailures() {
    const failures = (this.data.mediaUploadFailures || []).slice();
    if (!failures.length || this.data.busy) return;
    // 单次批量上限 9：历史失败超过 9 项时分轮重试，保证本批 N+M ≤ 9，其余继续作为历史展示。
    const batch = failures.slice(0, 9);
    return this.uploadNoteMedia(batch.map(item => ({ tempFilePath: item.tempFilePath, fileType: item.fileType, entry: item.entry || '', thumbTempFilePath: item.thumbTempFilePath || '', name: item.name || '' })), new Set(batch.map(item => item.tempFilePath)));
  },
  retryNoteMediaFailure(event) {
    const { path } = event.currentTarget.dataset;
    const item = this.mediaFailuresFor(this.mediaFailureOwnerKey()).find(failure => failure.tempFilePath === path);
    if (!item) return;
    return this.uploadNoteMedia([item], new Set([path]));
  },
  removeNoteMedia(event) {
    if (this.data.bodyReadOnly) return;
    const id = String(event.currentTarget.dataset.id || '');
    const beforeCover = this.noteDraft().cover_media_id;
    const remaining = this.data.noteMedia.filter(item => mediaID(item) !== id);
    // 只有删掉当前有效封面时才回退到剩余首图；删除其它素材必须保留封面意图。
    if (id === beforeCover) {
      this._noteCoverRemoved = true;
      const firstImage = remaining.find(item => item.kind === 'image');
      this._noteNewCoverID = firstImage ? mediaID(firstImage) : '';
    }
    const remainsStructured = this.legacyStructured();
    const remainingBlocks = remainsStructured ? (this.data.noteBlocks || []).filter(block => !(['image', 'video'].includes(block.kind) && mediaID(block) === id)) : this.data.noteBlocks;
    if (remainsStructured && !remainingBlocks.length) remainingBlocks.push(textBlock(''));
    const visibleBlocks = remainsStructured ? withVisibleMediaBlocks(remainingBlocks, remaining) : remainingBlocks;
    this.setData({
      noteMedia: remaining, noteBlocks: decorateNoteBlocks(visibleBlocks, remaining),
      noteBody: remainsStructured ? projectArticleBody(visibleBlocks) : this.data.noteBody, noteSendReady: false,
      ...this.noteLayoutPatch(remaining), ...(id === this.data.noteImageCaptionID ? { noteImageCaptionID: '' } : {}),
    }, () => this.setData({ noteDirty: this.hasUnsavedChanges() }));
  },
  async openNoteDocument(event) {
    const id = String(event.currentTarget.dataset.id || ''), asset = (this.data.noteMedia || []).find(item => mediaID(item) === id);
    const project = this.data.selectedProject;
    if (!asset || asset.kind !== 'document' || !project || this.data.busy) return;
    const epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      const localPath = localFileUsable(asset.local_path) ? asset.local_path : '';
      if (!localPath && asset.draft_file) throw new Error('文档临时文件已失效，请移除后重新添加。');
      const filePath = localPath || await api.downloadProjectNoteMedia(project.project_id, id);
      if (!this.current(epoch) || mediaID(asset) !== id) return;
      const fileType = asset.mime === 'application/pdf' ? 'pdf'
        : asset.mime === 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' ? 'docx'
        : asset.mime === 'application/vnd.openxmlformats-officedocument.presentationml.presentation' ? 'pptx' : '';
      if (!['pdf', 'docx', 'pptx'].includes(fileType)) throw new Error('文档无法打开，请稍后重试');
      await new Promise((resolve, reject) => wx.openDocument({ filePath, fileType, showMenu: true, success: resolve, fail: () => reject(new Error('文档无法打开，请稍后重试')) }));
      if (this.current(epoch)) this.setData({ busy: false, notice: '已打开文档附件。' });
    } catch (error) {
      if (!this.current(epoch)) return;
      const status = Number(error && error.statusCode);
      if (status === 401 || status === 403) this.handleNoteMediaAccessFailure(status);
      else this.setData({ busy: false, error: error.message || '文档打开失败' });
    }
  },
  sendOperationIdentity() {
    const project = this.data.selectedProject, note = this.data.note;
    return {
      epoch: this._epoch, token: this._token, generation: this._protectedGeneration || 0, account: draftAccount(),
      projectID: project && project.project_id || '', noteID: note && note.note_id || '', noteRevision: Number(note && note.revision || 0),
      instanceID: this.currentDraftInstanceID(), signature: this.noteFormSignature(), projectSignature: projectSnapshotSignature(project),
    };
  },
  sendOperationOwnerCurrent(launch) {
    const project = this.data.selectedProject, note = this.data.note;
    return this.current(launch.epoch) && this._token === launch.token && (this._protectedGeneration || 0) === launch.generation
      && draftAccount() === launch.account && !!project && project.project_id === launch.projectID
      && this.currentDraftInstanceID() === launch.instanceID && (!launch.noteID || !!note && note.note_id === launch.noteID);
  },
  sendOperationCurrent(launch, requireSignature) {
    const project = this.data.selectedProject, note = this.data.note;
    return this.sendOperationOwnerCurrent(launch) && (!launch.noteID || Number(note.revision) === launch.noteRevision)
      && projectSnapshotSignature(project) === launch.projectSignature
      && (!requireSignature || this.noteFormSignature() === launch.signature);
  },
  stopStaleSend(launch) {
    if (this.sendOperationOwnerCurrent(launch)) this.setData({ busy: false, notice: '发送准备已停止，当前修改尚未发送。' });
  },
  noteSendCurrent() {
    const share = this.data.activeShare, version = this.data.frozenVersion;
    return !!this.data.noteSendReady && !!share && !!share.share_token && !!version
      && share.version_id === version.version_id
      && this.versionMatchesDraft(version, this.data.note);
  },
  versionMatchesDraft(version, note) {
    if (!version || !note || version.note_id !== note.note_id || !!version.project_id && !!note.project_id && version.project_id !== note.project_id
      || Number(version.revision) !== Number(note.revision)) return false;
    const project = this.data.selectedProject, snapshot = version.project_snapshot;
    if (!project || !snapshot) return false;
    if (String(snapshot.name || '') !== String(project.name || '')
      || String(snapshot.location || '') !== String(project.location || '')
      || Number(snapshot.building_area || 0) !== Number(project.building_area || 0)
      || Number(snapshot.floors || 0) !== Number(project.floors || 0)
      || String(snapshot.style || '') !== String(project.style || '')) return false;
    const coverID = mediaID(version.cover);
    const noteListsCover = (note.media_ids || []).map(id => String(id || '')).includes(coverID);
    const versionNote = {
      title: version.title, body: version.body, body_format: version.body_format,
      cover_media_id: coverID,
      media_ids: (version.media || []).map(mediaID).filter(id => id && (noteListsCover || id !== coverID)),
    };
    const expectedMedia = [...new Set([...(note.media_ids || []).map(id => String(id || '')).filter(Boolean), ...(noteListsCover ? [] : [coverID])].filter(Boolean))];
    return canonicalNotesEqual(versionNote, note)
      && JSON.stringify((version.media || []).map(mediaID).filter(Boolean)) === JSON.stringify(expectedMedia);
  },
  async findMatchingFrozenVersion(projectID, note, detail) {
    const candidates = [];
    if (this.data.frozenVersion) candidates.push(this.data.frozenVersion);
    for (const item of (detail && detail.versions || this.data.versionChoices || [])) {
      if (!candidates.some(candidate => candidate.version_id === item.version_id)) candidates.push(item);
    }
    for (const candidate of candidates) {
      if (!candidate || candidate.note_id !== note.note_id || Number(candidate.revision) !== Number(note.revision)) continue;
      let fixed = candidate;
      if (fixed.body == null && typeof api.getProjectNoteVersion === 'function') fixed = await api.getProjectNoteVersion(projectID, candidate.version_id);
      if (this.versionMatchesDraft(fixed, note)) return fixed;
    }
    return null;
  },
  async recoverFrozenVersion(launch) {
    if (typeof api.getProjectNoteProject !== 'function') return null;
    const detail = await api.getProjectNoteProject(launch.projectID);
    if (!this.sendOperationCurrent(launch, true)) return null;
    return this.findMatchingFrozenVersion(launch.projectID, this.data.note, detail);
  },
  async prepareProjectNoteSend() {
    const project = this.data.selectedProject, draft = this.noteDraft();
    if (!project || this.data.busy || !draft.title || this.noteDraftEmpty(draft)) return;
    if (this.usesNoteLayout()) {
      // 还缺图片、视频、标题或说明时不进入发送，把原因亮在按钮下方。
      const { noteSendBlocked } = this.noteLayoutPatch(this.data.noteMedia);
      if (noteSendBlocked) return this.setData({ noteSendBlocked });
    }
    if (this._saveConflict) { this.setData({ error: '请重新打开笔记，核对最新内容后再发送。' }); return; }
    this.setData({ error: '', notice: '' });
    let note = this.data.note;
    if (!note || this._noteFormBaseline !== this.noteFormSignature()) {
      note = await this.persistNote(!!note);
      // 保存期间任何字段（含素材、封面）被继续修改，都只保存发起时版本并停止发送。
      if (!note || this._noteFormBaseline !== this.noteFormSignature()) return;
    }
    const launch = this.sendOperationIdentity();
    const checkpointSignature = [launch.account, launch.projectID, note.note_id, note.revision, launch.instanceID, launch.projectSignature, launch.signature].join('|');
    const shareKey = typeof api.mutationKey === 'function' ? api.mutationKey('project-note-share') : 'project-note-share-' + this.newDraftInstanceID();
    if (!this._sendAttempt || this._sendAttempt.signature !== checkpointSignature) this._sendAttempt = { signature: checkpointSignature, shareKey, expiresAt: new Date(Date.now() + 7 * 86400000).toISOString(), version: null, share: null, freezeUncertain: false };
    const attempt = this._sendAttempt;
    this.setData({ busy: true, error: '', notice: '正在准备客户预览…' });
    try {
      let version = attempt.version;
      if (version && !this.versionMatchesDraft(version, note)) {
        version = null; attempt.version = null; attempt.share = null; attempt.freezeUncertain = false;
      }
      if (!version && attempt.freezeUncertain) {
        version = await this.recoverFrozenVersion(launch);
        if (!version) throw new Error('版本生成结果暂不明确，请稍后在项目记录中核对后重试发送。');
        attempt.freezeUncertain = false;
      }
      if (!version) version = await this.findMatchingFrozenVersion(project.project_id, note);
      if (!this.sendOperationCurrent(launch, true)) { this.stopStaleSend(launch); return; }
      if (!version) {
        try {
          version = await api.freezeProjectNoteVersion(note.note_id, note.revision);
          if (!this.sendOperationCurrent(launch, true)) { this.stopStaleSend(launch); return; }
          if (!this.versionMatchesDraft(version, note)) throw new Error('生成的固定版本与当前笔记不一致，请刷新项目后重试。');
        } catch (error) {
          // 冻结不是幂等操作。网络结果不明确时先读回精确快照，绝不盲目再次冻结。
          if (!(error && error.networkError)) throw error;
          attempt.freezeUncertain = true;
          version = await this.recoverFrozenVersion(launch);
          if (!version) throw new Error('版本生成结果暂不明确，请稍后在项目记录中核对后重试发送。');
          attempt.freezeUncertain = false;
        }
        if (!this.sendOperationCurrent(launch, true)) { this.stopStaleSend(launch); return; }
        attempt.version = version;
      }
      let share = attempt.share;
      const shareActive = item => !!item && item.version_id === version.version_id && !item.revoked
        && (!item.expires_at || new Date(item.expires_at).getTime() > Date.now());
      const shareUsable = item => shareActive(item) && !!item.share_token;
      if (shareActive(share) && !share.share_token) throw new Error('分享已创建，但本机入口凭证已丢失。请到版本管理中明确恢复，系统不会自动新建或撤回分享。');
      if (share && !shareUsable(share)) share = null;
      if (!share) {
        try {
          share = await api.createProjectNoteShare(version.version_id, attempt.expiresAt, attempt.shareKey, 'live');
        } catch (error) {
          // The live-only feature gate is not a loss of workbench entitlement.
          // Never auto-create a fixed link, or downgrade any other 401/403.
          if (error && error.statusCode === 403 && error.message === '实时分享未开放' && !error.authorization) {
            if (!this.sendOperationCurrent(launch, true)) { this.stopStaleSend(launch); return null; }
            this.setData({ busy: false, notice: '', error: '实时分享未开放，可继续编辑，或在版本管理中分享固定版本。' });
            return null;
          }
          throw error;
        }
      }
      if (!this.sendOperationCurrent(launch, true)) { this.stopStaleSend(launch); return; }
      attempt.share = share;
      if (!share || !share.share_token) throw new Error('分享已创建，但本机没有入口凭证。请从版本管理中确认后再恢复发送。');
      rememberShareToken(share); this._issuedShare = share; this._shareAttempt = null; this._sendAttempt = null;
      this.setData({ busy: false, frozenVersion: version, activeShare: share, noteSendReady: true, notice: '客户入口已准备，可直接发送；之后更新并再次发送，客户打开始终是最新一版。' });
      return share;
    } catch (error) {
      if (this.sendOperationCurrent(launch, false)) { if (this.handleAuthorizationFailure(error)) return null; this.setData({ busy: false, error: error.message || '发送准备失败，可从当前步骤继续。' }); }
      else this.stopStaleSend(launch);
      return null;
    }
  },
  async freezeProjectNoteVersion() {
    if (this._saveConflict) { this.setData({ error: '请重新打开笔记，核对最新内容后再生成版本。' }); return; }
    const note = this.data.note; if (!note || this.data.busy) return;
    const draft = this.noteDraft();
    const sameDraft = draft.title === note.title && draft.body === note.body && draft.body_format === note.body_format
      && (draft.cover_media_id || '') === (note.cover_media_id || '') && JSON.stringify(draft.media_ids) === JSON.stringify(note.media_ids || []);
    if (!sameDraft) { this.setData({ error: '请先保存当前修改，再冻结此方案版本。' }); return; }
    if (!await this.confirmDiscardChanges()) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    try {
      const version = await api.freezeProjectNoteVersion(note.note_id, note.revision);
      if (this.current(epoch)) {
        this._shareAttempt = null;
        // 冻结后直接进入版本页，减少“返回项目→方案版本→创建分享”的中转步骤。
        this._selectedVersionID = version && version.version_id || '';
        this._nextPageView = this._selectedVersionID ? 'version' : '';
        this.setData({ busy: false });
        await this.refreshProject('版本已冻结，可直接创建分享发给客户。');
      }
    }
    catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '版本冻结失败' }); }
  },
  async createProjectNoteShare() {
    const version = this.data.frozenVersion; if (!version || this.data.busy) return;
    if (!this._shareAttempt || this._shareAttempt.versionID !== version.version_id) this._shareAttempt = { versionID: version.version_id, expiresAt: new Date(Date.now() + 7 * 86400000).toISOString(), key: api.mutationKey('project-note-share') };
    const attempt = this._shareAttempt, epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    try {
      // 在某个版本上创建分享，链接就固定在这个版本；跟随最新版本的入口由编辑页的「准备发送」生成。
      const share = await api.createProjectNoteShare(version.version_id, attempt.expiresAt, attempt.key, 'fixed');
      if (!this.current(epoch)) return;
      if (!share.share_token) { this.setData({ activeShare: share, busy: false, error: '分享已存在，但首次返回的入口凭证未保存。请撤回该分享后重新生成。' }); return; }
      this._issuedShare = share; this._shareAttempt = null; rememberShareToken(share);
      this._pendingShareCopy = true;
      this.setData({ activeShare: share, busy: false, notice: '私密分享入口已生成，正在打开预览。' }, () => {
        if (typeof wx.navigateTo === 'function') wx.navigateTo({ url: '/pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(share.share_token), fail: () => {} });
      });
    } catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '分享创建失败，可直接重试本次请求。' }); }
  },
  openVersionShares(version) {
    if (!version || !version.version_id || !this.data.selectedProject || this.data.busy || this.data.accessRecheckRequired) return;
    this._historyRequest = (this._historyRequest || 0) + 1;
    this.setData({ pageView: 'shares', navigationTitle: '管理已发分享', shareManagementMode: true, historyLoading: false,
      selectedShareVersion: { version_id: version.version_id, title: version.title || '固定版本', revision: version.revision || 0 },
      versionShareRows: [], versionSharesCursor: '', versionSharesLoaded: false, versionSharesLoading: false, versionSharesError: '', error: '', notice: '',
    }, () => this.scrollPage('shares'));
    return this.loadVersionShares();
  },
  loadMoreVersionShares() { return this.loadVersionShares(true); },
  retryVersionShares() { return this.loadVersionShares(!!this.data.versionSharesCursor); },
  handleShareManagementAccessFailure(error) {
    if (this.handleAuthorizationFailure(error)) return true;
    const status = Number(error && error.statusCode);
    if (status !== 404) return false;
    this._loaded = false; this.clearProtected();
    this.setData({ loginRequired: status === 401, projectLoadFailed: status !== 401, error: status === 401 ? '' : '项目分享管理权限已变更，请重新加载。' });
    return true;
  },
  async loadVersionShares(append = false) {
    const project = this.data.selectedProject, version = this.data.selectedShareVersion;
    if (!project || !version || this.data.pageView !== 'shares' || this.data.busy || this.data.accessRecheckRequired || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired
      || append && (this.data.versionSharesLoading || !this.data.versionSharesCursor)) return;
    const epoch = this._epoch, account = draftAccount(), generation = this._protectedGeneration || 0, projectRequest = this._projectRequest || 0;
    const request = this._versionSharesRequest = (this._versionSharesRequest || 0) + 1, cursor = append ? this.data.versionSharesCursor : '';
    const current = () => this.current(epoch) && account === draftAccount() && generation === (this._protectedGeneration || 0)
      && projectRequest === (this._projectRequest || 0) && request === this._versionSharesRequest && this.data.pageView === 'shares'
      && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id
      && this.data.selectedShareVersion && this.data.selectedShareVersion.version_id === version.version_id;
    this.setData(Object.assign({ versionSharesLoading: true, versionSharesError: '' }, append ? {} : { versionShareRows: [], versionSharesCursor: '', versionSharesLoaded: false }));
    try {
      const page = await api.listProjectNoteVersionShares(project.project_id, version.version_id, { limit: 30, cursor });
      if (!current()) return;
      if (!Array.isArray(page.items) || page.items.some(item => !item.share_id || item.project_id !== project.project_id
        || item.version_id !== version.version_id || !managedShareStatusLabels[item.status])) throw new Error('分享记录不匹配，请重试。');
      const rows = append ? this.data.versionShareRows.slice() : [], seen = new Set(rows.map(item => item.share_id));
      for (const item of page.items) {
        if (seen.has(item.share_id)) continue;
        seen.add(item.share_id);
        // 管理记录仅保留可展示的元数据；不从记录伪造或恢复原始链接。
        rows.push({ share_id: item.share_id, project_id: item.project_id, version_id: item.version_id,
          status: item.status, statusLabel: managedShareStatusLabels[item.status], createdLabel: localTime(item.created_at), expiresLabel: localTime(item.expires_at) });
      }
      this.setData({ versionShareRows: rows, versionSharesCursor: String(page.next_cursor || ''), versionSharesLoaded: true, versionSharesLoading: false });
    } catch (error) {
      if (!current()) return;
      if (!this.handleShareManagementAccessFailure(error)) this.setData({ versionSharesLoading: false, versionSharesError: error.message || '分享记录加载失败，请重试。' });
    } finally {
      if (request === this._versionSharesRequest && this.data.versionSharesLoading) this.setData({ versionSharesLoading: false });
    }
  },
  async revokeManagedShare(event) {
    const shareID = String(event && event.currentTarget && event.currentTarget.dataset.id || '');
    const share = this.data.versionShareRows.find(item => item.share_id === shareID), project = this.data.selectedProject, version = this.data.selectedShareVersion;
    if (!share || share.status !== 'active' || !project || !version || this.data.pageView !== 'shares' || this.data.busy || this.data.accessRecheckRequired || this.data.authorizationLoading || this.data.authorizationDenied || this.data.loginRequired) return;
    const epoch = this._epoch, account = draftAccount(), generation = this._protectedGeneration || 0, projectRequest = this._projectRequest || 0;
    const current = () => this.current(epoch) && account === draftAccount() && generation === (this._protectedGeneration || 0)
      && projectRequest === (this._projectRequest || 0) && this.data.pageView === 'shares'
      && this.data.selectedProject && this.data.selectedProject.project_id === project.project_id
      && this.data.selectedShareVersion && this.data.selectedShareVersion.version_id === version.version_id;
    const confirmed = await new Promise(resolve => wx.showModal({ title: '撤销此分享链接？',
      content: '撤销后，所有持有该链接的人都无法再通过它查看方案。其他分享链接不受影响。',
      confirmText: '撤销链接', confirmColor: '#a33b31', success: result => resolve(result.confirm === true), fail: () => resolve(false) }));
    if (!confirmed || !current() || this.data.busy || !this.data.versionShareRows.some(item => item.share_id === shareID && item.status === 'active')) return;
    this._versionSharesRequest = (this._versionSharesRequest || 0) + 1;
    this.setData({ busy: true, versionSharesLoading: false, versionSharesError: '', error: '', notice: '' });
    try {
      await api.revokeProjectNoteShare(shareID);
      if (!current()) return;
      forgetShareToken(shareID);
      if (this._issuedShare && this._issuedShare.share_id === shareID) this._issuedShare = null;
      if (this.data.activeShare && this.data.activeShare.share_id === shareID) { this._shareAttempt = null; this.setData({ activeShare: null }); }
      this.setData({ busy: false, versionShareRows: this.data.versionShareRows.map(item => item.share_id === shareID
        ? Object.assign({}, item, { status: 'revoked', statusLabel: managedShareStatusLabels.revoked }) : item), notice: '该分享链接已撤销，其他分享链接不受影响。' });
    } catch (error) {
      if (!current()) return;
      if (!this.handleShareManagementAccessFailure(error)) this.setData({ busy: false, versionSharesError: error.message || '分享撤销失败，请重试。' });
    }
  },
  async revokeProjectNoteShare() {
    const share = this.data.activeShare; if (!share || this.data.busy) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    try { await api.revokeProjectNoteShare(share.share_id); if (!this.current(epoch)) return; if (this._issuedShare && this._issuedShare.share_id === share.share_id) this._issuedShare = null; forgetShareToken(share.share_id); this._shareAttempt = null; this.setData({ activeShare: null, busy: false, notice: '分享已撤回，原入口立即失效。' }); }
    catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '分享撤回失败' }); }
  },
  async regenerateProjectShare() {
    const share = this.data.activeShare;
    if (!share || this.data.busy) return;
    const epoch = this._epoch;
    this.setData({ busy: true, error: '', notice: '' });
    try {
      await api.revokeProjectNoteShare(share.share_id);
      forgetShareToken(share.share_id);
      if (!this.current(epoch)) return;
      this.setData({ activeShare: null, busy: false });
      await this.createProjectNoteShare();
    } catch (error) {
      if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '重新生成分享失败' });
    }
  },
  copySharePath() { const token = this.data.activeShare && this.data.activeShare.share_token; if (token) wx.setClipboardData({ data: 'pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(token) }); },
  copyProjectNoteShareLink(event) {
    if (!this.noteSendCurrent()) return;
    const currentToken = String(this.data.activeShare && this.data.activeShare.share_token || '');
    const requestedToken = String(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.token || '');
    if (!currentToken || requestedToken !== currentToken) return;
    wx.setClipboardData({ data: 'pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(currentToken) });
  },
  openSharePreview() { const token = this.data.activeShare && this.data.activeShare.share_token; if (token) wx.navigateTo({ url: '/pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(token) }); },
  async resolveProjectNoteFeedback() {
    if (!this.data.feedbackID || !this.data.feedbackReply || this.data.busy) return;
    if (!await this.confirmDiscardChanges()) return;
    const epoch = this._epoch; this.setData({ busy: true, error: '', notice: '' });
    const signature = [this.data.feedbackID, this.data.feedbackReply].join('\n');
    if (!this._resolutionAttempt || this._resolutionAttempt.signature !== signature) this._resolutionAttempt = { signature, key: api.mutationKey('project-note-feedback') };
    try { await api.resolveProjectNoteFeedback(this.data.feedbackID, this.data.feedbackReply, this._resolutionAttempt.key); if (!this.current(epoch)) return; this._resolutionAttempt = null; this.setData({ busy: false, feedbackID: '', feedbackReply: '', selectedFeedback: null }); await this.refreshProject('反馈已处理；此操作不会代替业主的版本确认。'); }
    catch (error) { if (this.current(epoch) && !this.handleAuthorizationFailure(error)) this.setData({ busy: false, error: error.message || '反馈处理失败' }); }
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  onShareAppMessage(event) {
    const kind = event && event.target && event.target.dataset && event.target.dataset.kind || '';
    if (kind === 'project-invitation' && this.data.memberInvitationPath) {
      return { title: (this.data.selectedProject && this.data.selectedProject.name || '项目') + ' 邀请你加入', path: this.data.memberInvitationPath };
    }
    if (kind === 'note-send' && this.noteSendCurrent()) {
      return {
        title: this.data.noteTitle || '项目方案',
        path: '/pages/projectnoteview/projectnoteview?pns=' + encodeURIComponent(this.data.activeShare.share_token),
      };
    }
    return {};
  },
});
