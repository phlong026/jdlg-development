// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const { validReferences, validWebQuery, referenceList, referenceBody, referenceState, sourceList, sourceTarget } = require('../../utils/agent-references');
const previewFiles = require('../../utils/agent-preview-files');
const reviewedVersions = require('../../utils/agent-material-version-panel');
const versionPanel = reviewedVersions.materialVersionPanel(api, previewFiles, options => new Promise(resolve => {
  wx.showModal({...options, confirmColor: '#744125', cancelColor: '#744125', success: result => resolve(result.confirm === true), fail: () => resolve(false)});
}));
const { watchRun } = require('../../utils/agent-stream');
const { createAgentDownload } = require('../../utils/agent-download');
const { createAgentDocumentViewer } = require('../../utils/agent-document');
const { formatNoteTime } = require('../../utils/note-time');
const { renderMarkdown, markdownToPlain } = require('../../utils/agent-markdown');
const { createDetailInput } = require('../../utils/agent-detail-input');
const { prepareDesign, displayPrompt, isBatchCommand } = require('./design-view');
const { createReplyReader } = require('./reply-reader');
// Read-only display window; does not change the per-request image limit.
const ARTIFACT_WINDOW = 9;
const RUN = /^run_[0-9a-f]{32}$/, CONV = /^conv_[0-9a-f]{32}$/, ART = /^art_[0-9a-f]{32}$/, ATT = /^att_[0-9a-f]{32}$/, DOC = /^doc_[0-9a-f]{32}$/;
const PAGE_BOOK = new Set(['outline', 'running', 'paused', 'failed', 'ready', 'merging', 'completed']);
const labels = { queued: '等待执行', validating: '正在校验资料', preparing_files: '正在读取资料', understanding: '正在理解需求', waiting_tool: '正在准备工具', executing_tool: '正在使用工具', waiting_child_task: '正在等待处理结果', finalizing: '正在整理结果', retry_waiting: '稍后继续处理', cancel_requested: '正在取消', completed: '已完成', failed: '任务未完成', cancelled: '已取消' };
const terminal = status => ['completed', 'failed', 'cancelled'].includes(status);
function runLabel(status, stage) {
  return status === 'waiting_tool' && stage === 'plan_next_step' ? '正在安排下一步' : labels[status];
}
function workMark(status, intent) {
  if (status === 'failed') return '!';
  if (status === 'cancelled') return '–';
  if (status !== 'completed') return '●';
  return intent && intent.decision === 'clarify' ? '?' : '✓';
}
const validURL = value => typeof value === 'string' && /^https:\/\//.test(value) && value.length <= 8192;
const copy = value => JSON.parse(JSON.stringify(value));
// Count UTF-8 bytes without allocating a percent-encoded copy of every reply.
// Lone surrogates must still fail validation, just as with encodeURIComponent.
function textBytes(value) {
  let size = 0;
  for (let i = 0; i < value.length; i++) {
    const point = value.codePointAt(i);
    if (point >= 0xd800 && point <= 0xdfff) return Infinity;
    if (point > 0xffff) i++;
    size += point <= 0x7f ? 1 : point <= 0x7ff ? 2 : point <= 0xffff ? 3 : 4;
  }
  return size;
}
function intentView(value, status) {
  const empty = { summary: '', notice: '', statusLabel: '', isArchitecture: false, textReply: false };
  if (!value || typeof value !== 'object' || Array.isArray(value) || value.version !== 1
    || !value.plan || typeof value.plan !== 'object' || Array.isArray(value.plan)) return empty;
  const plan = value.plan;
  if (![value.decision, plan.action, plan.workflow, plan.scope].every(item => typeof item === 'string')) return empty;
  // Old plans did not record a domain. Only the dedicated workflows establish it unambiguously.
  const multiTurn = ['floorplan_color', 'room_render', 'design_document'].includes(plan.workflow);
  const isArchitecture = plan.domain === 'architecture' || (!plan.domain && multiTurn);
  if (multiTurn && !isArchitecture) return { ...empty, hideDocuments: true };
  const report = plan.workflow === 'general_document';
  const comparison = plan.workflow === 'floorplan_color' && plan.expected_output === 'pdf';
  let delivery = null;
  if (value.decision === 'execute' && plan.expected_output === 'pdf') {
    if (comparison) delivery = { title: '逐层平面图对比 PDF', plan: '识别楼层，渲染彩平，将每层原图与彩平同页对照。' };
    if (plan.workflow === 'design_document') delivery = { title: '建筑设计方案册 PDF', plan: '核对楼层与房间，生成彩平和空间效果图，汇编设计说明与材料表。' };
  }
  if (report && (plan.domain !== 'general' || plan.expected_output !== 'pdf')) return { ...empty, hideDocuments: true };
  const actions = { analyze: '分析需求', generate: '生成', revise: '修改', clarify: '补充信息' };
  const workflows = { general: isArchitecture ? '建筑设计' : '', image: isArchitecture ? '建筑效果图' : '图片', floorplan_color: '彩色平面图', room_render: '室内效果图', design_document: '设计方案册', general_document: 'PDF 报告', unknown: '待明确需求' };
  const scopes = { single: '单项', selected: '指定范围', all: plan.workflow === 'floorplan_color' ? '全部平面图' : plan.workflow === 'room_render' ? '全部房间' : '全部内容', unspecified: '' };
  const outcomes = { answer: '已回复', execute: multiTurn ? '本轮结束' : '', clarify: '待补充', unsupported: '暂不支持' };
  if ([actions[plan.action], workflows[plan.workflow], scopes[plan.scope], outcomes[value.decision]].some(item => typeof item !== 'string')) return empty;
  // Build display copy from known values only. Model text, IDs and internal
  // metadata never become UI labels or implicitly select a revision source.
  const parts = [plan.analysis_only === true ? '仅分析' : actions[plan.action], workflows[plan.workflow]];
  if (!report) {
    if (scopes[plan.scope]) parts.push(scopes[plan.scope]);
    if (plan.preserve_structure === true) parts.push('保留结构');
    if (plan.reuse_style === true) parts.push('沿用风格');
    if (plan.expected_output === 'pdf') parts.push('PDF文档');
  }
  return { summary: workflows[plan.workflow] ? parts.join(report ? ' ' : ' · ') : '', isArchitecture,
    showDesign: isArchitecture && value.decision === 'execute' && (multiTurn || plan.workflow === 'image'),
    delivery, comparison, report: report && value.decision === 'execute',
    hideDocuments: (!report && !comparison && plan.workflow !== 'design_document') || value.decision !== 'execute',
    generalImage: plan.workflow === 'image' && plan.domain === 'general',
    textReply: value.decision === 'answer' && plan.workflow === 'general' && plan.expected_output === 'text',
    notice: value.decision === 'clarify' ? '需要补充信息，请查看助手回复。' : value.decision === 'unsupported' ? '当前暂不支持自动完成这类任务，请查看助手回复。' : '',
    statusLabel: status === 'completed' || (status === 'failed' && value.decision === 'unsupported') ? outcomes[value.decision] : '' };
}
// Keep the plan separate from the live step and the last completed drawing.
// Use counted deliveries only, never an image prompt or a model-suggested file.
function designIntro(view, rows, featured, intent, review, status) {
  if (!view || view.paused || view.unknown || status === 'cancel_requested' || status === 'cancelled' || status === 'failed') return '';
  if (review && review.status === 'needs_review' && !review.checked && !review.issues.length) return '当前版本需要重新核对，原方案册已保留。';
  if (review && review.status !== 'ready') return review.title + '，已核对 ' + review.checked + ' / ' + review.total + ' 张效果图。';
  const plans = rows.filter(item => item.kind === 'color_plan');
  const rooms = rows.filter(item => item.kind === 'room_render' && !item.question);
  if (featured) {
    const counts = [plans, rooms].map(group => group.filter(row => row.status === 'completed').length);
    const images = [counts[0] && counts[0] + ' 张彩平图', counts[1] && counts[1] + ' 张效果图'].filter(Boolean).join('和 ');
    if (intent.comparison && counts[0] && view.planTabs.length > 1) return counts[0] + ' 层彩平都做好了。切换楼层就能看图，原户型和彩平已排进同一份对照册。';
    const book = intent.comparison ? '平面对照册' : view.referenceOnly ? '参考册' : '设计方案册';
    const action = view.planTabs.length > 1 ? '可以切换楼层看图。' : '可以查看或下载。';
    return (images ? images + '已完成。' : '') + book + '已生成，' + action;
  }
  if (status === 'completed') return view.summary;
  if (!view.imageTotal || !intent.delivery) return '';
  if (view.completed === view.total) return '图纸已完成，正在整理 PDF。';
  if (!rooms.length && !intent.comparison) return '我会先核对户型，绘制彩平图，再整理成 PDF 方案册。';
  if (intent.comparison) return '我会先核对户型，按楼层绘制彩平，再把原图和彩平排进同一份对照册。';
  return plans.length ? '我会先读户型图，按楼层绘制彩平图和各个房间的效果图，最后排成 PDF 方案册。'
    : '我会按房间生成效果图，再整理成 PDF 方案册。';
}

function pendingQuote(snapshot) {
  if (!snapshot || snapshot.status !== 'retry_waiting' || snapshot.cancel_requested || snapshot.error_code !== 'image_confirmation_required') return null;
  const intent = snapshot.intent;
  const q = intent && intent.image_quote;
  if (!q || intent.version !== 1 || intent.decision !== 'execute' || !intent.plan || intent.plan.workflow !== 'image'
    || intent.plan.expected_count !== q.count || typeof q.quote_id !== 'string' || !/^[a-f0-9]{64}$/.test(q.quote_id)
    || !Number.isSafeInteger(q.count) || q.count < 1 || q.count > 3
    || !Number.isSafeInteger(q.unit_stones) || q.unit_stones < 0 || !Number.isSafeInteger(q.count * q.unit_stones)) return null;
  return { quote_id: q.quote_id, count: q.count, unit_stones: q.unit_stones, total: q.count * q.unit_stones };
}

// Older design tasks committed this opening progress line to the answer.
function answerText(snapshot) {
  const text = snapshot.assistant_message.content_text;
  const opening = '我先核对楼层和房间，再列出出图清单和费用。';
  if (text.startsWith(opening) && (snapshot.intent?.decision === 'execute' || !snapshot.intent)) {
    return text.slice(opening.length).trimStart();
  }
  return text;
}

// Match renderMarkdown's line-start fences. CR and LF are both boundaries;
// counting an extra empty line for CRLF cannot change fence parity.
function endsOutsideFence(block) {
  if (!block.includes('```')) return true;
  let inside = false;
  for (const line of block.split('\r').join('\n').split('\n')) {
    if (line.trimStart().startsWith('```')) inside = !inside;
  }
  return !inside;
}

// Only decorate a compact, standalone pair. Keep ordinary prose, formatted
// blocks and links intact, and never synthesize a missing date or address.
function meetingView(text) {
  if (text.length > 420 || text.includes('```') || text.includes('~~~') || text.includes('|')) return null;
  const lines = text.split('\n');
  for (let i = 0; i + 1 < lines.length; i++) {
    if (lines[i - 1]?.trim() || lines[i + 2]?.trim()) continue;
    const pair = [lines[i].trim(), lines[i + 1].trim()];
    if (pair.some(line => !line || line.length > 54 || ['[', '`', '<', '。', '！', '？'].some(ch => line.includes(ch)))) continue;
    const [when, where] = pair.map(line => markdownToPlain(line).trim());
    const time = ['时间：', '时间:', '日期：', '日期:'].find(label => when.startsWith(label));
    const place = ['地点：', '地点:', '地址：', '地址:'].find(label => where.startsWith(label));
    const value = time ? when.slice(time.length).trim() : when;
    const location = place ? where.slice(place.length).trim() : where;
    if (!value || !location || !['点', '时', ':', '：', '日', '号'].some(part => value.includes(part))) continue;
    if (!time && !['周', '星期', '礼拜', '今天', '明天', '后天', '月', '上午', '下午', '晚上'].some(part => value.includes(part))) continue;
    if (!place && !['店', '馆', '厅', '室', '楼', '号', '园', '站', '场', '中心', '大厦', '学校', '大学', '公寓'].some(suffix => location.endsWith(suffix))) continue;
    return { before: renderMarkdown(lines.slice(0, i).join('\n')), time: value, place: location,
      after: renderMarkdown(lines.slice(i + 2).join('\n')) };
  }
  return null;
}

function taskIssue(snapshot, intent, designView, documents) {
  if (snapshot.status !== 'failed' || snapshot.intent?.decision === 'unsupported') return null;
  const failed = snapshot.steps.slice().reverse().find(row => row.status === 'failed' || row.status === 'completed');
  const rejected = snapshot.error_code === 'plan_request_rejected';
  const failure = failed && failed.status === 'failed' && failed.tool_name === 'analyze_plan';
  if (!rejected && !failure) return null;
  const split = snapshot.steps.some(row => row.tool_name === 'read_document' && row.status === 'completed');
  const progress = split ? 'PDF 已拆分。' : '';
  const reason = rejected || failed.error_code === 'plan_request_rejected' ? '识别服务未接受本次请求。' : '本轮未能完成楼层识别。';
  const output = intent.delivery && !documents.length && !snapshot.artifacts.length && !designView?.completed
    ? '本轮未生成图片和 PDF。' : '';
  return { title: '平面图识别未完成', detail: progress + reason + output };
}

function chunks(text) {
  const result = [];
  for (let start = 0; start < text.length;) {
    let end = Math.min(text.length, start + 4096);
    if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end -= 1;
    result.push(text.slice(start, end)); start = end;
  }
  return result;
}
function identity() {
  const token = String(wx.getStorageSync('token') || ''), profile = wx.getStorageSync('userInfo') || {};
  const userID = Number(profile.id);
  return token && Number.isSafeInteger(userID) && userID > 0 && (!profile.token || profile.token === token) ? { token, userID } : null;
}
function validPending(value, userID, conversationID) {
  const body = value && value.body;
  return !!body && value.version === 1 && value.userID === userID && body.conversation_id === conversationID
    && /^[A-Za-z0-9_-]{8,64}$/.test(body.client_request_id) && typeof body.prompt === 'string' && body.prompt.trim() && textBytes(body.prompt) <= 8192
    && typeof body.model_code === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(body.model_code)
    && Array.isArray(body.attachment_ids) && body.attachment_ids.length <= 5 && body.attachment_ids.every(id => ATT.test(id)) && new Set(body.attachment_ids).size === body.attachment_ids.length
    && (body.source_artifact_id === '' || ART.test(body.source_artifact_id))
    && Object.keys(body).every(key => ['attachment_ids', 'client_request_id', 'conversation_id', 'model_code', 'prompt', 'source_artifact_id', 'project_note_ids', 'template_ids', 'web_query'].includes(key))
    && validReferences(body, textBytes)
    && (!value.receipt || (RUN.test(value.receipt.task_no) && value.receipt.conversation_id === conversationID));
}

const closedGallery = { designFloor: '', galleryRows: [], galleryPage: 0, galleryPages: 0, galleryOpen: false, batchEditing: false };
const closedVersions = { versionsOpen: false, compareNo: '', compareParent: '', revisionPair: [] };
const closedPersonal = { personalDirty: false, personalOpen: false, personalBusy: false, personalReady: false, personalSaved: '', personalDraft: '', personalHint: '' };
const closedReferences = { referencesOpen: false, templateKeyword: '', templateHits: [], searchingTemplates: false, referenceHint: '' };

Page({
  ...versionPanel,
  data: {
    ...reviewedVersions.initial,
    loading: true, error: '', hasSnapshot: false, title: '', status: '', statusLabel: '', connection: 'loading', connectionText: '',
    meeting: null, delivery: null, issue: null, promptLong: false, promptExpanded: false,
    createdAt: '', userPrompt: '', attachments: [], steps: [], artifacts: [], artifactsTruncated: false, documents: [], sourceArtifact: null, intentSummary: '', intentNotice: '',
    answerChunks: [], answerExpanded: false, answerHasMore: false, hasAnswer: false, answerHtml: '', answerPlain: '', usageText: '', taskError: '',
    turns: [], turnWorkOpen: {}, designIntro: '', roomReviewOpen: true, stepsOpen: false, showCallDetails: false, expandedSteps: {}, stepsDone: 0, progressPercent: 0, currentStepLabel: '',
    taskNo: '', scrollAnchor: '', rating: '', readingTask: '', moreOpen: false, preferencesOpen: false, refreshing: false, reusableFiles: [],
    spatialReview: null, spatialOpen: false, repairLimit: 0, designView: null, designRows: [], designBatch: null, pageBookStatus: '', designListOpen: false, locatorOpen: false, planWidth: 200, extraArtifacts: [],
    voiceStage: 'idle', voiceNeedsSettings: false, uploading: false, inputError: '',
    showRunReminder: false, reminderBusy: false, reminderSubscribed: false, reminderHint: '',
    compactReply: false, isArchitecture: false, workMark: '',
    canContinue: false, canRetry: false, canCancel: false, cancelling: false, stoppedHere: false, imageQuote: null, approving: false,
    models: [], modelLabels: [], modelIndex: 0, modelError: '', modelLabel: '加载模型中',
    ...closedGallery, ...closedVersions, revised: [], designFloors: [], selectedDrawing: false, canCheckMaterials: false, canExportDesign: false,
    ...closedPersonal, ...closedReferences, ...referenceState([], ''), referenceSources: [], sourcesOpen: false, webNotice: '', projectNotes: [],
    draft: '', draftCount: 0, draftFocus: false, selectedAttachmentIDs: [], intentAttachments: [], selectedSource: null,
    submitting: false, pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, submitError: '',
    materialOpen: false, materialWindowed: false, materialBusy: false, materialCanPreview: false, materialPreviewing: false, materialLoading: false, materialHasMore: false, materialNames: [], materialSlots: [], materialSummary: '', materialNotice: '',
    historyOpen: false, historyLoading: false, historyError: '', historyRuns: [], historyHasMore: false, historyWindowed: false,
    downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false, downloadError: '',
    documentBusy: false, documentAuthOpen: false, documentError: '', authDocument: null,
    projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false,
  },
  onLoad(options) {
    this._destroyed = false; this._visible = true; this._epoch = (this._epoch || 0) + 1;
    const next = identity();
    if (!this._identity || !next || this._identity.token !== next.token || this._identity.userID !== next.userID) {
      this.clearConversation();
      this._intentTaskNo = '';
      this.setData({ hasSnapshot: false, title: '', userPrompt: '', answerChunks: [], artifacts: [], artifactsTruncated: false, documents: [], attachments: [], sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        draft: '', draftCount: 0, historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', projectMemoryError: '' });
    }
    this._identity = next; this._taskNo = String(options && options.task_no || '');
    this._conversationID = String(options && options.conversation_id || '');
    this._restoredKey = ''; this._pending = null; this._snapshot = null; this._renderedBlocks = null;
    this.resetProjectMemory();
    this.openInitial();
  },
  releasePreview() {
    const file = this._materialFile;
    this._materialFile = null;
    if (file) void file.release();
  },
  onShow() {
    const account = identity();
    const changed = !this.sameAccount(this._identity);
    if (!this._visible || changed) this.releasePreview();
    if (changed || !this._visible) void previewFiles.sweep();
    if (!this._identity || !account || account.token !== this._identity.token || account.userID !== this._identity.userID) {
      this.stopWork(); this._identity = account; this._pending = null; this._restoredKey = ''; this._snapshot = null; this._renderedBlocks = null; this._intentTaskNo = '';
      this.clearConversation();
      this.setData({ hasSnapshot: false, title: '', artifacts: [], artifactsTruncated: false, documents: [], attachments: [], answerChunks: [], userPrompt: '', draft: '', sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', projectMemoryError: '' });
      this._visible = true; this.resetProjectMemory(); this.openInitial(); return;
    }
    if (!this._visible) { this._visible = true; this._restoredKey = ''; this.resetProjectMemory(); this.openInitial(); }
  },
  onHide() {
    // Opening a native PDF can hide this page before its success callback.
    if (!this.sameAccount(this._identity)) this.releasePreview();
    this._sampleEdit = null; this._bookComposer = null; this._visible = false; this.stopWork(); this.resetProjectMemory();
  },
  onUnload() { this.releasePreview(); this._destroyed = true; this.onHide(); },
  sameAccount(account) { const now = identity(); return !!account && !!now && account.token === now.token && account.userID === now.userID; },
  current(epoch) { return !this._destroyed && this._visible && this.sameAccount(this._identity) && (epoch === undefined || epoch === this._epoch); },
  clearConversation() {
    this._sampleEdit = null; this._bookComposer = null;
    this._design = null; this._rejectedBatchToken = ''; this._selectedDesignID = ''; this._addedFiles = []; this._catalog = null;
    this.setData({ ...closedPersonal, ...closedReferences, ...referenceState([], ''), referenceSources: [], webNotice: '', projectNotes: [],
      turns: [], turnWorkOpen: {}, authDocument: null, designIntro: '', answerPlain: '', answerHtml: '', hasAnswer: false,
      meeting: null, delivery: null, issue: null, promptLong: false, promptExpanded: false, usageText: '',
      rating: '', spatialReview: null, spatialOpen: false, repairLimit: 0, designView: null, designRows: [], designBatch: null, pageBookStatus: '', extraArtifacts: [], taskNo: '', readingTask: '',
      historyOpen: false, preferencesOpen: false, designListOpen: false, locatorOpen: false, moreOpen: false, reusableFiles: [], models: [], modelLabels: [] });
  },
  resetProjectMemory() {
    this._projectMemoryCycle = (this._projectMemoryCycle || 0) + 1;
    this._projectMemoryRequest = (this._projectMemoryRequest || 0) + 1;
    this._projectMemoryLoadedKey = '';
    this.setData({ projectNotes: [], projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false });
  },
  hideProjectMemory() {
    const items = this.data.referenceItems.filter(row => row.kind !== 'project_note');
    this.setData({ ...referenceState(items, this.data.webQuery), projectNotes: [], projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false });
    if (this._snapshot?.sources) this.setData(sourceList(this._snapshot, this.data, formatNoteTime));
  },
  projectMemoryKey(account, conversationID) { return account.userID + ':' + account.token + ':' + conversationID + ':' + (this._projectMemoryCycle || 0); },
  projectMemoryCurrent(epoch, account, conversationID, key, request) {
    return this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID && this._projectMemoryLoadedKey === key && this._projectMemoryRequest === request;
  },
  stopWork(continuation = false) {
    this.closeMaterials();
    this.resetMaterialVersions();
    this._epoch = (this._epoch || 0) + 1; this._historyEpoch = (this._historyEpoch || 0) + 1;
    if (this._watch) this._watch.stop(); this._watch = null;
    if (this._input) this._input.destroy(); this._input = null;
    if (this._reader) this._reader.stop(); this._reader = null;
    if (this._download) this._download.close(); this._download = null; if (this._document) this._document.close(); this._document = null;
    this._submitting = false; this._confirmingBatch = null; this._reminderChecked = false;
    if (!continuation) this._reminderTemplate = '';
    this.setData({ ...closedGallery, ...closedVersions, revised: [], designFloors: [], selectedDrawing: false, canCheckMaterials: false, canExportDesign: false, pageBookStatus: '',
      ...closedPersonal, ...closedReferences, referenceSources: [], sourcesOpen: false, webNotice: '',
      showRunReminder: false, reminderBusy: continuation && this.data.reminderBusy, reminderSubscribed: false, reminderHint: '',
      documentAuthOpen: false, documentBusy: false, documentError: '', authDocument: null, designIntro: '', showCallDetails: false,
      submitting: false, cancelling: continuation && this.data.cancelling, imageQuote: null, approving: false, historyLoading: false, downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false,
      voiceStage: 'idle', uploading: false, voiceNeedsSettings: false, inputError: '', readingTask: '', moreOpen: false, preferencesOpen: false, refreshing: false });
  },
  async openInitial() {
    if (!this.current()) { this.setData({ loading: false, error: '请先登录后查看任务' }); return; }
    if (this._conversationID && !CONV.test(this._conversationID)) { this.setData({ loading: false, error: '会话标识无效' }); return; }
    if (this._taskNo && !RUN.test(this._taskNo)) { this.setData({ loading: false, error: '任务标识无效' }); return; }
    if (RUN.test(this._taskNo)) { this.startRun(this._taskNo); return; }
    if (!CONV.test(this._conversationID)) { this.setData({ loading: false, error: '任务标识无效' }); return; }
    const epoch = this._epoch;
    try {
      const page = await api.getConversation(this._conversationID, { limit: 1 });
      if (!this.current(epoch)) return;
      const taskNo = page && page.conversation && page.conversation.last_run_task_no;
      if (!RUN.test(taskNo)) throw new Error('此会话暂无可查看任务');
      this.startRun(taskNo);
    } catch (error) { if (this.current(epoch)) this.setData({ loading: false, error: error.message || '任务读取失败，请重试' }); }
  },
  startRun(taskNo, continuation = false) {
    if (!RUN.test(taskNo) || !this.current()) return;
    if (this._bookComposer?.taskNo !== taskNo) this._bookComposer = null;
    if (this._sampleEdit?.taskNo !== taskNo) this._sampleEdit = null;
    if (!continuation) this._batchRuns = new Set();
    if (this.data.stoppedHere) this.setData({ stoppedHere: false });
    this._batchRuns.add(taskNo);
    const preserveIntent = continuation || this._intentTaskNo === taskNo;
    this._intentTaskNo = taskNo; this._preserveIntent = preserveIntent;
    this.stopWork(continuation); this._visible = true; this._taskNo = taskNo;
    const epoch = this._epoch;
    this._snapshot = null; this._renderedBlocks = null; this._previewRefreshes = new Set(); this._previewRequests = new Map(); this._previewFailures = new Map(); this._restoredKey = '';
    this._design = null;
    if (!preserveIntent) { this._modelChosen = false; this._chosenModelCode = ''; this._selectedDesignID = ''; this._addedFiles = []; this._filesTouched = false; }
    if (continuation && this.data.hasSnapshot) {
      this.setData({ taskNo, canContinue: false, canCancel: true, canRetry: false, designBatch: null, designListOpen: false, spatialOpen: false, repairLimit: 0,
        connectionText: '', error: '', taskError: '', submitError: '' });
    } else this.setData({ loading: true, error: '', hasSnapshot: false, answerChunks: [], answerExpanded: false, artifacts: [], artifactsTruncated: false, documents: [], attachments: [], steps: [],
      sourceArtifact: null, intentSummary: '', intentNotice: '', historyOpen: false, taskError: '', submitError: '',
      taskNo, spatialReview: null, spatialOpen: false, repairLimit: 0, designView: null, designRows: [], designBatch: null, extraArtifacts: [], designListOpen: false, locatorOpen: false,
      isArchitecture: false, rating: '', answerHtml: '', answerPlain: '', hasAnswer: false, canContinue: false,
      meeting: null, delivery: null, issue: null, promptLong: false, promptExpanded: preserveIntent && this.data.promptExpanded, usageText: '',
      stepsOpen: false, expandedSteps: {}, scrollAnchor: '', planWidth: 200 });
    if (!preserveIntent) this.setData({ ...referenceState([], ''), selectedSource: null, selectedAttachmentIDs: [], intentAttachments: [], draft: '', draftCount: 0 });
    this._download = createAgentDownload({ isCurrent: () => this.current(epoch), onState: patch => this.setData(patch), onSaved: () => wx.showToast({ title: '原图已保存', icon: 'success' }) });
    this._document = createAgentDocumentViewer({ isCurrent: () => this.current(epoch), onState: patch => this.setData(patch) });
    this._watch = watchRun({ taskNo, isCurrent: () => this.current(epoch),
      onSnapshot: snapshot => { if (this.current(epoch)) this.applySnapshot(snapshot); },
      onEvent: frame => this.current(epoch) ? this.applyEvent(frame) : false,
      onConnection: state => {
        if (!this.current(epoch)) return;
        const delayed = state === 'reconnecting';
        this.setData({ connection: state, connectionText: delayed ? '进度同步较慢，正在自动重试' : '',
          refreshing: delayed ? false : this.data.refreshing });
      },
      onError: error => {
        if (!this.current(epoch)) return;
        this.setData({ refreshing: false });
        if (error.recoverable) {
          if (!this.data.hasSnapshot) this.setData({ loading: false, error: error.message || '暂时无法读取任务，正在自动重试' });
          else if (!this._snapshot) this.setData({ connection: 'reconnecting', connectionText: '进度同步较慢，正在自动重试' });
        } else {
          this.clearConversation();
          this.setData({ loading: false, error: error.message || '暂时无法读取任务', hasSnapshot: false, artifacts: [], artifactsTruncated: false, answerChunks: [], attachments: [], userPrompt: '', intentSummary: '', intentNotice: '' });
        }
      },
    });
    this.loadModels(epoch);
  },
  async loadModels(epoch) {
    try {
      const directory = await api.listModels();
      if (!this.current(epoch)) return;
      const models = (directory.models || []).filter(item => item && /^[A-Za-z0-9_-]{1,64}$/.test(item.model_code) && typeof item.display_name === 'string');
      this._defaultModel = directory.default_model_code;
      this._catalog = models;
      this.chooseModel();
    } catch (_) { if (this.current(epoch)) { this._catalog = null; this.setData({ modelError: '模型列表暂不可用，请重试', models: [], modelLabels: [] }); this.chooseModel(); } }
  },
  chooseModel() {
    if (this._catalog) {
      const selected = this.selectedFiles();
      const models = this._catalog.filter(model => {
        const caps = model.capabilities;
        return !Array.isArray(caps) || (caps.includes('text') && selected.every(file =>
          file.file_kind === 'text' || (caps.includes('image_input') && (file.file_kind !== 'pdf' || caps.includes('pdf_input')))));
      });
      this.setData({ models, modelLabels: models.map(item => item.display_name), modelError: models.length ? '' :
        this._catalog.length ? '当前模型不支持所选资料，请调整附件' : '暂无可用模型，历史结果仍可查看' });
    }
    const models = this.data.models;
    if (this._pending) {
      const code = this._pending.body.model_code, index = models.findIndex(item => item.model_code === code);
      this.setData({ modelIndex: Math.max(0, index), modelLabel: index >= 0 ? models[index].display_name : code }); return;
    }
    let code = this._modelChosen ? this._chosenModelCode : this._snapshot && this._snapshot.model_code;
    if (!models.some(item => item.model_code === code)) code = this._defaultModel;
    const index = Math.max(0, models.findIndex(item => item.model_code === code));
    this.setData({ modelIndex: index, modelLabel: models[index] ? models[index].display_name : '模型暂不可用' });
  },
  applySnapshot(snapshot) {
    if (this.data.refreshing) this.setData({ refreshing: false });
    if (!snapshot || snapshot.task_no !== this._taskNo || !CONV.test(snapshot.conversation_id) || !labels[snapshot.status]
      || (this._conversationID && snapshot.conversation_id !== this._conversationID) || !snapshot.user_message || !snapshot.assistant_message
      || !Array.isArray(snapshot.attachments) || snapshot.attachments.length > 5 || !Array.isArray(snapshot.artifacts) || (snapshot.documents !== undefined && (!Array.isArray(snapshot.documents) || snapshot.documents.length > 6)) || !Array.isArray(snapshot.steps) || snapshot.steps.length > 16
      || typeof snapshot.assistant_message.content_text !== 'string' || textBytes(snapshot.assistant_message.content_text) > 256 * 1024) {
      this.setData({ loading: false, error: '任务数据暂不可读取，请重试' }); if (this._watch) this._watch.stop(); this._watch = null; return;
    }
    const first = !this._snapshot;
    if (first && this.data.connectionText) this.setData({ connectionText: '' });
    this._snapshot = snapshot; this._conversationID = snapshot.conversation_id;
    // The server has already created the next batch. Following the link only
    // changes the watched run and must never repeat the paid submission.
    const next = snapshot.next_batch_task_no;
    if (snapshot.status === 'completed' && typeof next === 'string' && RUN.test(next) && !this._batchRuns.has(next)) {
      if (first) this.restorePending();
      this.startRun(next, true);
      return;
    }
    void this.probeMaterialVersions();
    const attachments = (snapshot.attachments || []).map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, file_kind: item.file_kind, file_size: item.file_size,
      preview_url: validURL(item.preview_url) ? item.preview_url : '', preview_unavailable: item.preview_unavailable }));
    const intent = intentView(snapshot.intent, snapshot.status);
    const imageQuote = pendingQuote(snapshot);
    const priorReview = this._design?.review?.offer;
    const beforeBatch = this._design && this._design.batch;
    this._design = intent.showDesign ? prepareDesign(snapshot, item => this.artifactView(item)) : null;
    if (this._design && this._design.batch && (this._design.batch.token === this._rejectedBatchToken
      || (this._rejectedBatchToken && this._design.batch.full?.token === this._rejectedBatchToken) || snapshot.error_code === 'design_plan_changed')) {
      this._design.batch = null;
    }
    const batch = this._design && this._design.batch;
    const keepPicks = batch && beforeBatch && batch.token === beforeBatch.token && batch.unit === beforeBatch.unit && this.data.designBatch;
    const selection = batch ? batch.selection(keepPicks ? keepPicks.picks.map(pick => pick.id) : [],
      keepPicks && keepPicks.whole && batch.full?.token === beforeBatch.full?.token)
      : { designBatch: null, designRows: this._design ? this._design.rows : [] };
    const designView = this._design && this._design.view(this._selectedDesignID);
    const before = this.data.designView && this.data.designView.feature;
    const after = designView && designView.feature;
    const sameFeature = !!(before && after && before.id === after.id);
    // During spatial review a rendered candidate is not a deliverable until it
    // appears in the checked design. Keep it out of galleries and reusable files.
    const reviewing = this._design?.review && this._design.review.view.status !== 'ready';
    const visible = reviewing ? snapshot.artifacts.filter(item => this._design.artifacts.has(item.artifact_id)) : snapshot.artifacts;
    const artifactsTruncated = (!reviewing && snapshot.artifacts_truncated === true) || visible.length > ARTIFACT_WINDOW;
    const artifacts = visible.slice(0, ARTIFACT_WINDOW).map(item => this.artifactView(item, intent.generalImage));
    const batchPlans = (selection.designBatch?.full?.groups || []).map(group => {
      const plans = selection.designRows.filter(row => row.kind === 'color_plan' && row.floor === group.floor);
      const plan = group.floor && plans.length === 1 && this._design.feature(plans[0].id)?.artifact;
      return plan ? artifacts.findIndex(item => item.artifact_id === plan.artifact_id && item.task_no === plan.task_no) : -1;
    });
    const extraArtifacts = this._design ? artifacts.filter(item => !this._design.artifacts.has(item.artifact_id)) : artifacts;
    const awaitingIntent = !snapshot.intent && ['queued', 'validating', 'preparing_files', 'understanding'].includes(snapshot.status);
    // Legacy booklet snapshots can include recent versions. A report lookup
    // returns only its own file, so never pick a report from an ambiguous list.
    const files = awaitingIntent || intent.hideDocuments ? [] : snapshot.documents || [];
    const documents = (intent.report && files.length !== 1 ? [] : files).filter(item => item && DOC.test(item.document_no)).map((item, index) => ({
      featured: index === 0 && item.current_run === true && !!intent.delivery && snapshot.status === 'completed',
      document_no: item.document_no, task_no: snapshot.task_no, version_no: item.version_no, currentRun: item.current_run === true,
      title: typeof item.title === 'string' && item.title.trim() && item.title.length <= 128 ? item.title : intent.report ? 'PDF 报告' : '设计方案',
      cover_url: !intent.report && validURL(item.cover_url) ? item.cover_url : '', cover_unavailable: intent.report || item.cover_unavailable === true,
    }));
    for (const doc of documents) {
      const parent = files.find(file => file?.document_no === doc.document_no)?.parent_document_no;
      if (parent && documents.some(other => other.document_no === parent && other.version_no < doc.version_no)) doc.parentNo = parent;
    }
    const compare = documents.find(doc => doc.document_no === this.data.compareNo && doc.parentNo === this.data.compareParent);
    const review = this._design?.review;
    const offer = review?.offer;
    const canStart = !!(offer && offer.token !== this._rejectedBatchToken && documents.length && snapshot.error_code !== 'design_plan_changed');
    const spatialReview = review && (canStart || review.view.status !== 'ready') ? {
      ...review.view,
      issues: review.view.issues.map(issue => {
        const art = issue.available && this._design.feature(issue.id)?.artifact;
        return { ...issue, imageIndex: art ? artifacts.findIndex(item => item.artifact_id === art.artifact_id && item.task_no === art.task_no) : -1 };
      }),
      zeroAction: review.view.status === 'stopped' ? '恢复复核' : '仅检查',
      zeroHint: review.view.status === 'stopped'
        ? '恢复复核时不重绘。系统可能将通过复核的修订图编入新版方案册，旧版会保留。'
        : '对照原始户型检查效果图，不重绘，不更改现有方案册。',
      counts: ['未通过', '待修正', '待核实'].map(label => ({
        label: label === '待核实' ? '证据不足' : label, count: review.view.issues.filter(item => item.state === label).length,
      })), canStart, unit: canStart ? offer.unit : 0, limits: canStart ? [0, 1, 2, 3].slice(0, offer.count + 1) : [],
      published: documents.some(doc => doc.featured) && review.view.status === 'completed' && review.view.repaired > 0,
    } : null;
    const sameReview = canStart && priorReview?.token === offer.token && priorReview.unit === offer.unit && priorReview.count === offer.count;
    const missingReport = intent.report && snapshot.status === 'completed' && !documents.length;
    let taskError = imageQuote ? '' : snapshot.error_message || '';
    if (snapshot.error_code === 'design_plan_changed' && !taskError) taskError = '出图计划暂不可用，请重新核对清单和费用。';
    if (missingReport && !taskError) taskError = '暂时未取到 PDF 文件，请下拉刷新。';
    else if (intent.report && snapshot.status === 'failed' && !taskError && !documents.length) taskError = 'PDF 报告未生成，请稍后重试。';
    const stepView = this.stepViews(snapshot.steps, intent.isArchitecture, snapshot.status);
    const userPrompt = displayPrompt(snapshot.user_message.content_text, this._design);
    const issue = taskIssue(snapshot, intent, designView, documents);
    const unknown = snapshot.usage?.unknown || snapshot.error_code === 'provider_outcome_unknown';
    const missingDelivery = !review && !!intent.delivery && snapshot.status === 'completed' && !!designView && designView.completed === designView.total
      && !documents.some(doc => doc.featured) && !unknown;
    const pageBookStatus = PAGE_BOOK.has(snapshot.design_progress?.page_book_status) ? snapshot.design_progress.page_book_status : '';
    const plainLegacy = !snapshot.intent && snapshot.status === 'completed' && !!answerText(snapshot).trim() && !snapshot.design_progress;
    const textOnly = (awaitingIntent || intent.textReply || plainLegacy) && !artifacts.length && !documents.length
      && !snapshot.error_message && snapshot.status !== 'failed' && snapshot.status !== 'cancelled';
    const compactReply = textOnly && !stepView.steps.some(step => step.isTool);
    const sourceReply = textOnly && snapshot.status === 'completed' && !!answerText(snapshot).trim();
    const designFloors = [...new Set(selection.designRows.map(row => row.floor).filter(Boolean))];
    const activeDrawing = !terminal(snapshot.status) && selection.designRows.find(row => row.status === 'running');
    const designFloor = designFloors.includes(this.data.designFloor) ? this.data.designFloor : '';
    const galleryOpen = !!(designView?.feature && this.data.designListOpen && this.data.galleryOpen);
    const sourceArtifact = snapshot.source_artifact ? this.artifactView(snapshot.source_artifact, intent.generalImage) : null;
    const revision = this.data.revisionPair[1]?.artifact_id;
    const revised = terminal(snapshot.status) && sourceArtifact && ART.test(sourceArtifact.artifact_id)
      ? artifacts.filter(art => art.parent_artifact_id === sourceArtifact.artifact_id && art.artifact_id !== sourceArtifact.artifact_id
        && art.task_no === snapshot.task_no && art.version_no > sourceArtifact.version_no) : [];
    const compared = revised.find(art => art.artifact_id === revision);
    this.setData({ loading: false, error: '', hasSnapshot: true, title: displayPrompt(snapshot.title), status: snapshot.status, imageQuote, statusLabel: imageQuote ? '待确认绘图' : missingReport ? '文件暂不可用' : intent.statusLabel || runLabel(snapshot.status, snapshot.current_stage), createdAt: formatNoteTime(snapshot.created_at),
      ...sourceList(snapshot, {attachments, projectMemory:this.data.projectMemory, projectNotes:this.data.projectNotes}, formatNoteTime),
      designView, extraArtifacts, ...selection, batchPlans, spatialReview, designFloors, designFloor, pageBookStatus, galleryOpen,
      comparisonFloors: intent.comparison && documents[0]?.featured ? designView?.planTabs.length || 0 : 0,
      designIntro: unknown || taskError ? '' : designIntro(designView, selection.designRows, documents[0]?.featured, intent, spatialReview, snapshot.status),
      roomReviewOpen: sameFeature ? this.data.roomReviewOpen : true,
      ...this.galleryWindow(galleryOpen, designFloor, this.data.galleryPage),
      selectedDrawing: !!(after && after.id === this._selectedDesignID),
      versionsOpen: !!documents.length && this.data.versionsOpen, compareNo: compare?.document_no || '', compareParent: compare?.parentNo || '',
      revisionPair: compared ? [sourceArtifact, compared] : [], revised: revised.map(art => ({ id: art.artifact_id, version: art.version_no })),
      canCheckMaterials: !!(artifacts.length || designView?.feature || attachments.some(item => item.file_kind === 'image')),
      canExportDesign: !!designView && snapshot.status === 'completed' && designView.completed === designView.total
        && selection.designRows.every(row => row.available && row.status === 'completed'),
      designHeading: activeDrawing ? (activeDrawing.state === '修改中' ? '正在修改' : '正在生成')
        + (activeDrawing.room ? activeDrawing.floor + activeDrawing.room + '效果图' : activeDrawing.label) : designView?.summary || '',
      designPercent: designView?.imageTotal ? Math.floor(designView.completed * 100 / designView.imageTotal) : 0,
      spatialOpen: !!spatialReview && this.data.spatialOpen, repairLimit: sameReview ? this.data.repairLimit : 0,
      repairOptions: !!(sameReview && this.data.repairOptions),
      pdfPending: !pageBookStatus && missingDelivery && snapshot.design_progress.pdf_state === 'pending',
      pdfNeedsCheck: !pageBookStatus && missingDelivery && snapshot.design_progress.pdf_state !== 'pending',
      designListOpen: !!designView && this.data.designListOpen, planWidth: sameFeature ? this.data.planWidth : 200,
      locatorOpen: sameFeature && !!after.planURL && this.data.locatorOpen,
      intentSummary: intent.summary, intentNotice: intent.notice, compactReply, sourceReply, isArchitecture: intent.isArchitecture, workMark: missingReport ? '!' : workMark(snapshot.status, snapshot.intent),
      userPrompt, promptLong: Array.from(userPrompt).length > 68 || userPrompt.split('\n').length > 3,
      delivery: intent.delivery || null, issue, attachments, artifacts, artifactsTruncated, documents, sourceArtifact,
      steps: stepView.steps, stepsDone: stepView.done, progressPercent: stepView.percent, currentStepLabel: imageQuote || terminal(snapshot.status) ? '' : stepView.current,
      taskError, canContinue: terminal(snapshot.status),
      canRetry: snapshot.status === 'failed' && snapshot.retryable === true && !unknown && !issue && snapshot.error_code !== 'design_plan_changed'
        && !snapshot.design_progress && !isBatchCommand(snapshot.user_message.content_text),
      canCancel: !terminal(snapshot.status) && !snapshot.cancel_requested && snapshot.status !== 'cancel_requested',
      usageText: !unknown ? '' : snapshot.status !== 'failed' ? '部分模型用量待确认' :
        snapshot.usage?.unknown ? '模型用量待核实，请勿重复提交。' : '模型返回结果待核实，请勿重复提交。',
    });
    // Always replace even at the same last_event_id: usage and signed previews
    // may change without a new persistent event.
    this.renderAnswer();
    // An early snapshot can have files but no intent. Only clarification and
    // finished legacy runs inherit them. Never overwrite a manual selection.
    if (!this._filesTouched && !this._pending && !this._preserveIntent && terminal(snapshot.status)
      && (!snapshot.intent || snapshot.intent.decision === 'clarify')) {
      this.setData({ selectedAttachmentIDs: attachments.map(item => item.attachment_id) });
    }
    if (first) {
      this.setData({ rating: this.readRating(this._taskNo), scrollAnchor: this.data.turns.length ? 'turn-' + this._taskNo : '' });
    }
    if (this.data.selectedSource) {
      const fresh = this.findArtifact(this.data.selectedSource.artifact_id);
      if (fresh) this.setData({ selectedSource: fresh });
    }
    this.restorePending(); this.renderIntentAttachments();
    const edit = this._sampleEdit, composer = this._bookComposer;
    this._sampleEdit = null; this._bookComposer = null;
    if (composer && this.canResumeBook(composer.taskNo)) this.resumeComposer(composer.action);
    else if (edit && this.canEditSample(edit.taskNo, edit.id)) this.selectSource({ currentTarget: { dataset: { id: edit.id } } });
    if (!compactReply && this.data.canCancel && !this._reminderChecked) {
      this._reminderChecked = true;
      this.loadReminder(this._epoch);
    }
    if (!this.data.canCancel && this.data.showRunReminder) this.setData({ showRunReminder: false, reminderBusy: false });
    this.loadProjectMemory(this._epoch);
  },
  async loadReminder(epoch) {
    if (!wx.requestSubscribeMessage || !api.getNotificationSettings) return;
    try {
      const settings = await api.getNotificationSettings(this._taskNo);
      if (!this.current(epoch) || !this.data.canCancel || !settings || settings.enabled !== true
        || typeof settings.template_id !== 'string' || !/^[A-Za-z0-9_-]{8,128}$/.test(settings.template_id)) return;
      const sameTemplate = this._reminderTemplate === settings.template_id;
      this._reminderTemplate = settings.template_id;
      const subscribed = settings.subscribed === true || (sameTemplate && this.data.reminderSubscribed);
      this.setData({ showRunReminder: true, reminderSubscribed: subscribed, reminderBusy: !subscribed && sameTemplate && this.data.reminderBusy, reminderHint: '' });
    } catch (_) {
      // A deployment without notification support still has in-app task progress.
      if (this.current(epoch) && !this.data.reminderBusy) this.setData({ showRunReminder: false });
    }
  },
  subscribeReminder() {
    // Keep the original task number through a WeChat prompt. The service
    // resolves only its authenticated automatic successors, never a new chat.
    const batch = this._batchRuns, task = this._taskNo, template = this._reminderTemplate;
    const active = () => this.current() && this._batchRuns === batch && this.data.canCancel && template === this._reminderTemplate;
    if (!active() || !template || !this.data.showRunReminder || this.data.reminderBusy || this.data.reminderSubscribed) return;
    this.setData({ reminderBusy: true, reminderHint: '' });
    const fallback = message => {
      if (active()) this.setData({ reminderBusy: false, reminderHint: message + '，可在「我的任务」查看进度。' });
    };
    // WeChat requires a direct gesture. Only register this run after an
    // explicit 'accept' for its own template, never on page initialization.
    try {
      wx.requestSubscribeMessage({
        tmplIds: [template],
        success: async result => {
          if (!active()) return;
          if (!result || result[template] !== 'accept') { fallback('未开启提醒'); return; }
          try {
            const receipt = await api.subscribeRun(task, template);
            if (!active()) return;
            if (receipt && receipt.task_no === task && receipt.subscribed === true) {
              this.setData({ reminderBusy: false, reminderSubscribed: true });
            } else fallback('未确认提醒状态');
          } catch (_) {
            // A lost receipt may already have consumed a one-time opt-in.
            if (!active()) return;
            await this.loadReminder(this._epoch);
            if (!this.data.reminderSubscribed) fallback('未确认提醒状态');
          }
        },
        fail: () => fallback('微信提醒暂不可用'),
      });
    } catch (_) { fallback('微信提醒暂不可用'); }
  },
  async loadProjectMemory(epoch, force) {
    const account = this._identity, conversationID = this._conversationID;
    if (!account || !CONV.test(conversationID)) return;
    const key = this.projectMemoryKey(account, conversationID);
    if (!force && this._projectMemoryLoadedKey === key) return;
    const request = this._projectMemoryRequest = (this._projectMemoryRequest || 0) + 1;
    this._projectMemoryLoadedKey = key;
    let projectID = '';
    try {
      const context = await api.getProjectContext(conversationID);
      if (!this.projectMemoryCurrent(epoch, account, conversationID, key, request)) return;
      projectID = String(context && context.project_id || '');
      if (!/^[A-Za-z0-9_-]{8,128}$/.test(projectID)) { this.hideProjectMemory(); return; }
      this.setData({ projectMemoryLoading: true, projectMemoryError: '' });
      const page = await api.listProjectPreferences(projectID);
      if (!this.projectMemoryCurrent(epoch, account, conversationID, key, request)) return;
      const preferences = (page.items || []).filter(item => item && /^[a-z][a-z0-9_]{0,63}$/.test(item.key || '') && item.value && typeof item.value === 'object').map(item => ({ key: item.key, text: typeof item.value.text === 'string' ? item.value.text.slice(0, 2000) : JSON.stringify(item.value).slice(0, 2000), source: item.source === 'user' ? '用户保存' : '已保存', updated_at: formatNoteTime(item.updated_at) }));
      const projectNotes = referenceList('project_note', context.notes);
      const items = this.data.referenceItems.filter(row => row.kind !== 'project_note' || projectNotes.some(note => note.key === row.key));
      this.setData({ ...referenceState(items, this.data.webQuery), projectNotes, projectMemoryLoading: false,
        projectMemory: { project_id: projectID, project_name: context.project && context.project.name || '当前项目' }, projectPreferences: preferences });
      if (this._snapshot?.sources) this.setData(sourceList(this._snapshot, this.data, formatNoteTime));
    } catch (error) {
      if (!this.projectMemoryCurrent(epoch, account, conversationID, key, request)) return;
      // An unbound or revoked project is not an assistant task failure.
      if (error && (error.statusCode === 403 || error.statusCode === 404)) this.hideProjectMemory();
      else if (projectID) this.setData({ projectMemoryLoading: false, projectMemoryError: '项目偏好暂不可读取，可稍后重试。' });
      else this.hideProjectMemory();
    }
  },
  onPreferenceInput(event) { this.setData({ preferenceDraft: String(event && event.detail && event.detail.value || '').slice(0, 2000) }); },
  editPreference(event) {
    const data = event && event.currentTarget && event.currentTarget.dataset || {};
    const key = String(data.key || ''), value = String(data.value || '');
    if (this.current() && /^[a-z][a-z0-9_]{0,63}$/.test(key)) this.setData({ preferenceDraft: value, preferenceEditingKey: key });
  },
  async saveProjectPreference() {
    const account = this._identity, project = this.data.projectMemory, value = String(this.data.preferenceDraft || '').trim(), epoch = this._epoch, conversationID = this._conversationID;
    if (!account || !project || !value || this.data.preferenceSaving) return;
    const projectID = project.project_id, currentProject = () => this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID && this.data.projectMemory && this.data.projectMemory.project_id === projectID;
    this.setData({ preferenceSaving: true, projectMemoryError: '' });
    const key = /^[a-z][a-z0-9_]{0,63}$/.test(this.data.preferenceEditingKey || '') ? this.data.preferenceEditingKey : 'design_preference';
    try { await api.saveProjectPreference(projectID, key, { text: value }); if (currentProject()) { this.setData({ preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false }); await this.loadProjectMemory(epoch, true); } }
    catch (error) { if (currentProject()) { if (error && (error.statusCode === 403 || error.statusCode === 404)) this.hideProjectMemory(); else this.setData({ projectMemoryError: error.message || '项目偏好保存失败，请重试。' }); } }
    finally { if (currentProject()) this.setData({ preferenceSaving: false }); }
  },
  async deleteProjectPreference(event) {
    const account = this._identity, project = this.data.projectMemory, key = String(event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.key || ''), epoch = this._epoch, conversationID = this._conversationID;
    if (!account || !project || !/^[a-z][a-z0-9_]{0,63}$/.test(key) || this.data.preferenceSaving) return;
    const projectID = project.project_id, currentProject = () => this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID && this.data.projectMemory && this.data.projectMemory.project_id === projectID;
    this.setData({ preferenceSaving: true, projectMemoryError: '' });
    try { await api.deleteProjectPreference(projectID, key); if (currentProject()) { if (this.data.preferenceEditingKey === key) this.setData({ preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false }); else this.setData({ preferenceSaving: false }); await this.loadProjectMemory(epoch, true); } }
    catch (error) { if (currentProject()) { if (error && (error.statusCode === 403 || error.statusCode === 404)) this.hideProjectMemory(); else this.setData({ projectMemoryError: error.message || '项目偏好删除失败，请重试。' }); } }
    finally { if (currentProject()) this.setData({ preferenceSaving: false }); }
  },
  // One step row for the ledger: duration and the tool's own outcome summary,
  // so a finished run explains what each step actually did.
  stepViews(steps, isArchitecture, runStatus) {
    const list = (steps || []).map(item => {
      // An earlier tool handoff could leave finalize_result open in a terminal run.
      const status = terminal(runStatus) && item.status === 'running' ? 'stopped' : item.status;
      const name = item.tool_name === 'generate_image' && !isArchitecture ? '生成图片' : item.step_name;
      return { step_code: item.step_code, step_name: name, status, progress: item.progress,
        status_label: ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过', stopped: '已停止' })[status] || '待确认',
        durationText: status === 'stopped' ? '' : this.stepDuration(item.started_at, item.completed_at, status),
        detail: typeof item.tool_result_summary === 'string' ? item.tool_result_summary : '',
        isTool: typeof item.tool_name === 'string' && !!item.tool_name };
    });
    const done = list.filter(item => item.status === 'completed').length;
    const running = list.find(item => item.status === 'running' && item.step_code !== 'finalize_result')
      || list.find(item => item.status === 'running');
    return { steps: list, done, percent: list.length ? Math.round(done * 100 / list.length) : 0, current: running ? running.step_name : '' };
  },
  stepDuration(startedAt, completedAt, status) {
    if (!startedAt) return '';
    const start = Date.parse(startedAt);
    if (!isFinite(start)) return '';
    const end = completedAt ? Date.parse(completedAt) : (status === 'running' ? Date.now() : NaN);
    if (!isFinite(end) || end < start) return '';
    const sec = Math.max(0, Math.round((end - start) / 1000));
    if (sec < 60) return sec + 's';
    const rest = sec % 60;
    return Math.floor(sec / 60) + 'm' + (rest ? rest + 's' : '');
  },
  totalDuration(startedAt, completedAt) {
    if (!startedAt || !completedAt) return '';
    const start = Date.parse(startedAt), end = Date.parse(completedAt);
    if (!isFinite(start) || !isFinite(end) || end < start) return '';
    const sec = Math.round((end - start) / 1000);
    if (sec < 60) return sec + ' 秒';
    const rest = sec % 60;
    return Math.floor(sec / 60) + ' 分' + (rest ? rest + ' 秒' : '');
  },
  togglePrompt(event) {
    if (!this.current()) return;
    const task = event.currentTarget.dataset.task;
    if (task === this._taskNo && this.data.promptLong) {
      this.setData({ promptExpanded: !this.data.promptExpanded });
    } else {
      this.setData({ turns: this.data.turns.map(turn => turn.taskNo === task && turn.promptLong
        ? { ...turn, promptExpanded: !turn.promptExpanded } : turn) });
    }
  },
  toggleTurnWork(event) {
    const index = Number(event.currentTarget.dataset.turn);
    if (!Number.isInteger(index) || index < 0) return;
    const turnWorkOpen = Object.assign({}, this.data.turnWorkOpen);
    turnWorkOpen[index] = !turnWorkOpen[index];
    this.setData({ turnWorkOpen });
  },
  findArtifact(id) {
    return this.data.artifacts.find(item => item.artifact_id === id) || (this._design && this._design.artifacts.get(id));
  },
  hasDraftInputs() {
    return this.data.draft.trim() || this.data.selectedSource || this.data.selectedAttachmentIDs.length || this.data.referenceItems.length || this.data.webQuery;
  },
  openSpatialReview() {
    if (this.current() && this.data.spatialReview) this.setData({ moreOpen: false, spatialOpen: true, repairLimit: 0, repairOptions: false });
  },
  closeSpatialReview() { this.setData({ spatialOpen: false, repairLimit: 0, repairOptions: false }); },
  toggleRepairOptions() {
    if (this.canReview()) this.setData({ repairOptions: !this.data.repairOptions });
  },
  openReviewGallery() {
    if (!this.current() || !this.data.spatialOpen || !this.data.designView?.feature) return;
    this.closeSpatialReview();
    this.openDesignGallery();
  },
  resumeReviewChat(event) {
    const d = this.data;
    if (!this.current() || !d.canContinue || d.pendingBlocked || d.pendingSubmission || d.uploading || d.submitting || d.voiceStage !== 'idle' || d.materialBusy) return;
    const action = event.currentTarget.dataset.action;
    if (d.materialOpen) {
      const epoch = this._materialEpoch;
      wx.showModal({ title: '返回对话？', content: '关闭后不会保存这份图片清单。', confirmText: '返回对话', confirmColor: '#744125', cancelColor: '#744125',
        success: result => {
          if (!result.confirm || !this.current() || !this.data.materialOpen || this.data.materialBusy || epoch !== this._materialEpoch) return;
          this.closeMaterials();
          this.resumeComposer(action);
        } });
      return;
    }
    if (d.designListOpen) this.closeDesignList();
    else if (d.spatialOpen) this.closeSpatialReview();
    else if (d.versionsOpen) this.closeVersions();
    else return;
    this.resumeComposer(action);
  },
  canReview() {
    return this.current() && this._design?.review?.offer && this.data.spatialReview?.canStart && this.data.spatialOpen
      && this.data.canContinue && !this._confirmingBatch && !this._submitting && !this._pending
      && !this.data.pendingBlocked && !this.data.uploading && this.data.voiceStage === 'idle';
  },
  selectRepairLimit(event) {
    const count = Number(event.currentTarget.dataset.count);
    if (this.canReview() && this.data.spatialReview.limits.includes(count)) this.setData({ repairLimit: count });
  },
  confirmSpatialReview() {
    if (!this.canReview()) return;
    const epoch = this._epoch, offer = this._design.review.offer, count = this.data.repairLimit;
    if (!this.data.spatialReview.limits.includes(count)) return;
    if (this.hasDraftInputs()) { wx.showToast({ title: '请先处理草稿或资料', icon: 'none' }); return; }
    const model = this.data.models[this.data.modelIndex];
    if (!model || (Array.isArray(model.capabilities) && !['function_call', 'image_input'].every(cap => model.capabilities.includes(cap)))) {
      wx.showToast({ title: '请先选择支持识图和工具调用的模型', icon: 'none' }); return;
    }
    const { status, zeroAction, zeroHint } = this.data.spatialReview;
    const cost = count * offer.unit, modal = this._confirmingBatch = {};
    const finish = approved => {
      if (this._confirmingBatch !== modal) return;
      this._confirmingBatch = null;
      if (!approved || !this.current(epoch)) return;
      const latest = this._design?.review?.offer;
      if (!this.canReview() || this.data.spatialReview.status !== status || this.hasDraftInputs() || latest.token !== offer.token || latest.count !== offer.count || latest.unit !== offer.unit
        || count !== this.data.repairLimit || this.data.models[this.data.modelIndex]?.model_code !== model.model_code) {
        wx.showToast({ title: '核验计划已变更，请重新确认', icon: 'none' }); return;
      }
      this.closeSpatialReview();
      this.submitRun(['空间核验', offer.token, count, cost].join(' '));
    };
    try {
      wx.showModal({ title: count ? '确认核验和自动修复' : '确认' + zeroAction,
        content: (count ? '只重绘问题图，最多 ' + count + ' 张，每张 ' + offer.unit + ' 灵石，重绘上限 ' + cost
          + ' 灵石。修复后全部通过复核再生成新版 PDF，保留旧版。' : zeroHint) + '模型用量另计。',
        confirmText: count ? '确认授权' : zeroAction, confirmColor: '#744125', cancelColor: '#744125', cancelText: '取消',
        success: result => finish(result.confirm === true), fail: () => finish(false) });
    } catch (_) { finish(false); wx.showToast({ title: '无法打开确认框，请稍后重试', icon: 'none' }); }
  },
  // Only transfer a single page of signed thumbnails, even on a many-floor job.
  galleryWindow(open, floor, page) {
    const rows = open ? this._design.rows.filter(row => row.available && (!floor || row.floor === floor)) : [];
    const size = 8, galleryPages = Math.ceil(rows.length / size);
    const galleryPage = Math.max(0, Math.min(page, galleryPages - 1));
    const galleryRows = rows.slice(galleryPage * size, (galleryPage + 1) * size).map(row => {
      const art = this._design.feature(row.id).artifact;
      const label = floor && row.room && row.label === floor + ' · ' + row.room ? row.room : row.label;
      return { id: row.id, label, plan: row.kind === 'color_plan', version: art.version_no,
        roomCheckText: row.acceptance ? row.roomCheckText : '',
        task: art.task_no, artifact: art.artifact_id, url: art.thumbnail_url || art.preview_url };
    });
    return { galleryRows, galleryPage, galleryPages };
  },
  // Child pages cover this page. onHide suspends polling but keeps the mounted
  // snapshot. Share only already delivered thumbnails from the same task.
  getBookPresentation(taskNo) {
    if (this._destroyed || !this.data.__profileAccessMounted || !this.sameAccount(this._identity)
      || !this._design || !this.data.hasSnapshot || this._taskNo !== taskNo || this._snapshot?.task_no !== taskNo) return null;
    const rows = [];
    for (const item of this._design.rows) {
      if (!item.available || item.status !== 'completed') continue;
      const art = this._design.feature(item.id)?.artifact;
      if (art) rows.push({ id: item.id, floor: item.floor, room: item.room, label: item.label,
        kind: item.kind, artifactId: art.artifact_id, thumbnail: art.preview_unavailable ? '' : art.thumbnail_url || '' });
    }
    return { prompt: this.data.userPrompt, rows };
  },
  canEditSample(taskNo, id) {
    const state = this.data;
    return !!id && state.canContinue && !state.pendingBlocked && !state.pendingSubmission && !state.submitting && !state.uploading
      && state.voiceStage === 'idle' && (!state.selectedSource || state.selectedSource.artifact_id === id)
      && this.getBookPresentation(taskNo)?.rows.some(row => row.artifactId === id);
  },
  // The previous page is hidden during review. Wait for its fresh snapshot
  // and restored draft, independently of the navigateBack callback order.
  canResumeBook(taskNo) {
    const d = this.data;
    return !this._destroyed && this.sameAccount(this._identity) && d.__profileAccessMounted && d.hasSnapshot
      && taskNo === this._taskNo && taskNo === this._snapshot?.task_no && d.canContinue
      && !d.pendingBlocked && !d.pendingSubmission && !d.submitting && !d.uploading && d.voiceStage === 'idle';
  },
  queueBookComposer(taskNo, action) {
    if (!this.canResumeBook(taskNo) || !['attach', 'focus', 'voice'].includes(action)) return;
    const request = { taskNo, action };
    this._bookComposer = request;
    return () => { if (this._bookComposer === request) this._bookComposer = null; };
  },
  resumeComposer(action) {
    if (!this.current() || !this.canResumeBook(this._taskNo)) return;
    this.setData({ preferencesOpen: false, moreOpen: action === 'attach', draftFocus: action === 'focus' });
    if (action === 'voice') this.toggleVoice();
  },
  queueSampleEdit(taskNo, id) {
    if (!this.canEditSample(taskNo, id)) return;
    const edit = { taskNo, id };
    this._sampleEdit = edit;
    return () => { if (this._sampleEdit === edit) this._sampleEdit = null; };
  },
  openDesignGallery() {
    if (!this.current() || !this._design || !this.data.designView?.feature) return;
    this.setData({ ...closedGallery, ...this.galleryWindow(true, '', 0), galleryOpen: true,
      designListOpen: true, locatorOpen: false, versionsOpen: false });
  },
  openDesignList() {
    if (!this.current() || !this._design) return;
    const galleryOpen = !!this.data.designView.feature && this.data.designView.completed === this.data.designView.total;
    this.setData({ ...closedGallery, ...this.galleryWindow(galleryOpen, '', 0), galleryOpen,
      batchEditing: !!this.data.designBatch && !this.data.designBatch.whole && !this.data.designBatch.picks.length,
      designListOpen: true, locatorOpen: false, versionsOpen: false });
  },
  closeDesignList() { this.setData({ ...closedGallery, designListOpen: false }); },
  toggleGallery() {
    if (!this.current() || !this.data.designListOpen || !this.data.designView?.feature) return;
    const galleryOpen = !this.data.galleryOpen;
    this.setData({ galleryOpen, ...this.galleryWindow(galleryOpen, this.data.designFloor, 0) });
  },
  chooseFloor(event) {
    const floor = event.currentTarget.dataset.floor;
    if (!this.current() || !this.data.designListOpen || (floor !== '' && !this.data.designFloors.includes(floor))) return;
    this.setData({ designFloor: floor, ...this.galleryWindow(this.data.galleryOpen, floor, 0) });
  },
  pageGallery(event) {
    const next = Number(event.currentTarget.dataset.page);
    if (!this.current() || !this.data.galleryOpen || !Number.isInteger(next)) return;
    this.setData(this.galleryWindow(true, this.data.designFloor, next));
  },
  openVersions() {
    if (this.current() && this.data.documents.length) this.setData({ ...closedVersions, moreOpen: false, versionsOpen: true });
  },
  closeVersions() { this.setData(closedVersions); },
  compareDocument(event) {
    if (!this.current() || !this.data.versionsOpen) return;
    const doc = this.data.documents.find(item => item.document_no === event.currentTarget.dataset.id);
    this.setData({ compareNo: doc?.parentNo ? doc.document_no : '', compareParent: doc?.parentNo || '' });
  },
  openRevision(event) {
    const id = event.currentTarget.dataset.id;
    if (!this.current() || !this.data.canContinue || !this.data.revised?.some(row => row.id === id)) return;
    const item = this.findArtifact(id), source = this.data.sourceArtifact;
    if (source && item?.parent_artifact_id === source.artifact_id) this.setData({ revisionPair: [source, item] });
  },
  useRevision(event) {
    if (!this.canEditReferences() || !this.data.canContinue) return;
    const selectedSource = this.data.revisionPair.find(item => item.artifact_id === event.currentTarget.dataset.id);
    if (selectedSource) this.setData({ ...closedVersions, selectedSource, draftFocus: true });
  },
  canArrangeBatch() {
    return this.current() && this._design && this._design.batch && this.data.designBatch && this.data.designListOpen
      && this.data.canContinue && !this._confirmingBatch && !this._submitting && !this._pending
      && !this.data.pendingBlocked && !this.data.uploading && this.data.voiceStage === 'idle';
  },
  toggleBatchEditor() {
    if (this.canArrangeBatch()) this.setData({ batchEditing: !this.data.batchEditing });
  },
  selectBatchMode(event) {
    if (!this.canArrangeBatch()) return;
    const batch = this._design.batch, mode = event.currentTarget.dataset.mode;
    if (!batch.full || !['single', 'whole'].includes(mode)) return;
    this.setData({ ...batch.selection(this.data.designBatch.picks.map(row => row.id), mode === 'whole'), batchEditing: mode === 'single' });
  },
  selectDesignFailures() {
    if (!this.canArrangeBatch()) return;
    const batch = this._design.batch;
    const failures = batch.failures.filter(row => !this.data.designFloor || row.floor === this.data.designFloor);
    if (!failures.length) return wx.showToast({ title: '本层没有失败项', icon: 'none' });
    this.setData(batch.selection(failures.slice(0, 3).map(row => row.id)));
  },
  tryOneDesign() {
    if (!this.canArrangeBatch()) return;
    const batch = this._design.batch;
    const eligible = batch.eligible.filter(row => !this.data.designFloor || row.floor === this.data.designFloor);
    if (!eligible.length) return wx.showToast({ title: '本层没有待生成项', icon: 'none' });
    const selected = this.data.designBatch.picks.find(pick => eligible.some(row => row.id === pick.id));
    this.setData(batch.selection([(selected || eligible[0]).id]));
  },
  moveDesignUp(event) {
    if (!this.canArrangeBatch()) return;
    const ids = this.data.designBatch.picks.map(pick => pick.id);
    const index = ids.indexOf(event.currentTarget.dataset.id);
    if (index < 1) return;
    [ids[index - 1], ids[index]] = [ids[index], ids[index - 1]];
    this.setData(this._design.batch.selection(ids));
  },
  confirmDesignBatch() {
    if (!this.canArrangeBatch()) return;
    const epoch = this._epoch, batch = this._design.batch, view = this.data.designBatch;
    const ids = view.picks.map(pick => pick.id);
    const full = view.whole && batch.full;
    if (view.whole ? !full : !ids.length) return;
    if (this.hasDraftInputs()) {
      wx.showToast({ title: '请先处理输入框中的草稿或附件', icon: 'none' });
      return;
    }
    const model = this.data.models[this.data.modelIndex];
    if (!model || (Array.isArray(model.capabilities) && !model.capabilities.includes('function_call'))) {
      this.setData({ designListOpen: false, submitError: model ? '请切换到支持出图的模型，再确认已选房间' : '请先加载可用模型' });
      return;
    }
    const code = full ? ['整套出图', full.token, full.count, full.cost].join(' ') : '按计划出图 ' + batch.token + ' ' + ids.join(' ');
    const hasRooms = batch.eligible.some(row => row.kind === 'room_render' && (full || ids.includes(row.id)));
    const controlled = batch.eligible.some(row => row.requiresStructureReview && (full || ids.includes(row.id)));
    if (controlled && Array.isArray(model.capabilities) && !model.capabilities.includes('image_input')) {
      this.setData({ designListOpen: false, submitError: '请选择支持读图的模型，出图后需要逐镜复核结构。' });
      return;
    }
    const reviewNote = controlled ? '\n出图后将按镜头自动复核结构，模型用量另计。问题图重绘需另行确认。' : hasRooms ? '\n如需逐间识图和空间核对，模型用量另计。问题图重绘需另行确认。' : '';
    const modal = this._confirmingBatch = {};
    const finish = approved => {
      if (this._confirmingBatch !== modal) return;
      this._confirmingBatch = null;
      if (!approved || !this.current(epoch)) return;
      if (!this.canArrangeBatch() || this.hasDraftInputs()
        || this._design.batch.token !== batch.token || this._design.batch.unit !== batch.unit
        || this.data.models[this.data.modelIndex]?.model_code !== model.model_code || this.data.designBatch.whole !== view.whole
        || (full && (this._design.batch.full?.token !== full.token || this._design.batch.full.count !== full.count || this._design.batch.full.cost !== full.cost))
        || this.data.designBatch.picks.map(pick => pick.id).join(' ') !== ids.join(' ')) {
        wx.showToast({ title: '计划已更新，请重新确认', icon: 'none' });
        return;
      }
      this.setData({ designListOpen: false });
      this.submitRun(code);
    };
    try {
      wx.showModal({
        title: full ? '确认整套出图' : '确认本批出图',
        content: (full ? '剩余 ' + full.count + ' 张，每张 ' + batch.unit + ' 灵石，出图费用上限 ' + full.cost
          + ' 灵石。\n按清单自动分批，每批最多 3 张。价格或范围变化时暂停。'
          : view.picks.map((pick, i) => (i + 1) + '. ' + pick.label).join('\n')
          + '\n共 ' + ids.length + ' 张，预计 ' + view.cost + ' 灵石。仅执行本批，下一批等待确认。') + reviewNote,
        confirmText: full ? '确认整套' : '确认出图', confirmColor: '#744125', cancelColor: '#744125', cancelText: '再调整',
        success: result => finish(result.confirm === true), fail: () => finish(false),
      });
    } catch (_) { finish(false); wx.showToast({ title: '无法打开确认框，请稍后重试', icon: 'none' }); }
  },
  chooseDesignItem(event) {
    const id = event.currentTarget.dataset.id;
    if (!this.current() || !this._design) return;
    const batch = this._design.batch;
    if (batch && batch.eligible.some(row => row.id === id)) {
      if (!this.canArrangeBatch() || this.data.designBatch.whole) return;
      const ids = this.data.designBatch.picks.map(pick => pick.id);
      if (ids.includes(id)) ids.splice(ids.indexOf(id), 1);
      else if (ids.length >= 3) { wx.showToast({ title: '每批最多选 3 张', icon: 'none' }); return; }
      else ids.push(id);
      this.setData(batch.selection(ids));
      return;
    }
    if (!this._design.feature(id)) { this.previewUnavailable(); return; }
    this._selectedDesignID = id;
    this.setData({ ...closedGallery, roomReviewOpen: true, selectedDrawing: true, designView: this._design.view(id), designListOpen: false, locatorOpen: false, spatialOpen: false, planWidth: 200 });
  },
  toggleRoomReview() { this.setData({ roomReviewOpen: !this.data.roomReviewOpen }); },
  focusMissingRoom(event) {
    const id = event.currentTarget.dataset.id;
    if (!this.current() || !this.data.designListOpen || !this._design?.rows.some(row => row.id === id && row.question)) return;
    this.closeDesignList();
    this.setData({ draftFocus: true });
  },
  previewLocatorPlan() {
    const item = this.data.designView?.feature;
    if (!this.current() || !this.data.locatorOpen || !item?.planURL) return;
    if (item.planID) return this.previewArtifactURL(item.planTask, item.planID, item.planURL);
    wx.previewImage({ current: item.planURL, urls: [item.planURL] });
  },
  openLocator() {
    const feature = this.data.designView && this.data.designView.feature;
    if (this.current() && feature && feature.planURL) this.setData({ locatorOpen: true, designListOpen: false });
  },
  closeLocator() { this.setData({ locatorOpen: false }); },
  planLoaded(event) {
    const feature = this.data.designView && this.data.designView.feature;
    const { width, height } = event.detail || {};
    if (!this.current() || !feature || feature.planURL !== event.currentTarget.dataset.url || !(width > 0 && height > 0)) return;
    // widthFix keeps the red box in the actual image coordinate system.
    const planWidth = Math.max(40, Math.min(224, Math.round(98 * width / height)));
    if (this.data.planWidth !== planWidth) this.setData({ planWidth });
    if (feature.planID) this.previewLoaded(event);
  },
  planFailed(event) {
    const feature = this.data.designView && this.data.designView.feature;
    if (!this.current() || !feature || feature.planURL !== event.currentTarget.dataset.url) return;
    if (feature.planID) return this.previewFailed(event);
    if (!this._previewRefreshes.has('plan:' + feature.id)) {
      this._previewRefreshes.add('plan:' + feature.id); this.refreshTask(); return;
    }
    this.setData({ locatorOpen: false, designView: { ...this.data.designView, feature: { ...feature, planURL: '', boxStyle: '' } } });
  },
  openArtifact(event) {
    const id = event.currentTarget.dataset.id;
    const item = this.findArtifact(id);
    if (!item || !this.current()) return;
    const taskNo = this._taskNo, epoch = this._epoch;
    const actions = [];
    actions.push('查看大图');
    actions.push('保存原图');
    if (this.data.canContinue && !this.data.pendingSubmission && !this.data.submitting) actions.push('基于此图修改');
    wx.showActionSheet({ itemColor: '#744125', itemList: actions, success: result => {
      if (!this.current(epoch) || this._taskNo !== taskNo) return;
      const label = actions[result.tapIndex];
      if (label === '查看大图') this.previewArtifactURL(item.task_no || taskNo, item.artifact_id, item.preview_url || item.thumbnail_url);
      else if (label === '保存原图') this.saveOriginal({ currentTarget: { dataset: { id } } });
      else if (label === '基于此图修改') this.selectSource({ currentTarget: { dataset: { id } } });
    } });
  },
  toggleSteps() { this.setData({ stepsOpen: !this.data.stepsOpen, showCallDetails: false }); },
  toggleCallDetails() { this.setData({ showCallDetails: !this.data.showCallDetails }); },
  toggleStep(event) {
    const code = event.currentTarget.dataset.code;
    if (!code) return;
    const expandedSteps = Object.assign({}, this.data.expandedSteps);
    expandedSteps[code] = !expandedSteps[code];
    this.setData({ expandedSteps });
  },
  // Freeze the turn the user just finished so "继续" can append in place
  // instead of replacing everything they were reading.
  archiveTurn() {
    if (!this._snapshot) return;
    const steps = this.data.steps.map(item => ({ step_code: item.step_code, step_name: item.step_name, status: item.status, durationText: item.durationText }));
    const snap = this._snapshot || {};
    const turn = {
      taskNo: this._taskNo, status: snap.status, prompt: this.data.userPrompt, statusLabel: this.data.statusLabel, createdAt: this.data.createdAt,
      promptLong: this.data.promptLong, promptExpanded: false, issue: this.data.issue, delivery: this.data.delivery,
      taskError: this.data.taskError, usageText: this.data.usageText,
      references: this.data.sourceReply ? this.data.referenceSources.map(({ title, detail }) => ({ title, detail })) : [],
      meeting: this.data.meeting, answerHtml: this.data.answerHtml, answerText: answerText(snap), compactReply: this.data.compactReply, rating: this.data.rating,
      intentSummary: this.data.intentSummary, workMark: this.data.workMark,
      steps, stepCount: steps.length, durationText: this.totalDuration(snap.started_at, snap.completed_at),
      attachments: this.data.attachments.map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, file_kind: item.file_kind })),
      artifactsTruncated: this.data.artifactsTruncated,
      artifacts: this.data.artifacts.map(item => ({ artifact_id: item.artifact_id, title: item.title, version_no: item.version_no,
        thumbnail_url: item.thumbnail_url || item.preview_url, preview_url: item.preview_url })),
      documents: this.data.documents.map(item => ({ document_no: item.document_no, task_no: this._taskNo, title: item.title, version_no: item.version_no, cover_url: item.cover_url })),
    };
    const turns = this.data.turns.filter(value => value.taskNo !== turn.taskNo).concat([turn]).slice(-4);
    // Keep the bridge below WeChat's single-update limit for long reports.
    // The JSON array costs two brackets plus one comma per additional turn.
    // Measure each candidate once, starting with the suffix we must preserve.
    let bytes = 2;
    for (let i = turns.length - 1; i >= 0; i--) {
      bytes += textBytes(JSON.stringify(turns[i])) + (i === turns.length - 1 ? 0 : 1);
      if (bytes > 760 * 1024) { turns.splice(0, i + 1); break; }
    }
    this.setData({ turns, turnWorkOpen: {} });
  },
  artifactView(item, generalImage) { return { artifact_id: item.artifact_id, parent_artifact_id: item.parent_artifact_id || '', task_no: item.task_no, child_task_no: item.child_task_no,
    download_image_index: item.download_image_index, version_no: item.version_no,
    title: generalImage && item.title === '设计效果图' ? '生成图片' : item.title, description: item.description || '',
    preview_url: validURL(item.preview_url) ? item.preview_url : '', thumbnail_url: validURL(item.thumbnail_url) ? item.thumbnail_url : '', preview_unavailable: item.preview_unavailable }; },
  renderAnswer(validatedBytes) {
    const text = this._snapshot ? answerText(this._snapshot) : '';
    const meeting = this.data.compactReply && !this.data.isArchitecture && this.data.status === 'completed' ? meetingView(text) : null;
    // Only a blank line outside a code fence closes all supported HTML blocks.
    // Never reuse a prefix across snapshots or after stripping the legacy opening.
    const append = typeof validatedBytes === 'number';
    const previous = append && this._renderedBlocks;
    let prefix = previous && text.startsWith(previous.text) ? previous : { text: '', html: '', plain: '' };
    let tail = text.slice(prefix.text.length);
    if (append) {
      const end = tail.lastIndexOf('\n\n');
      const closed = end >= 0 ? tail.slice(0, end + 2) : '';
      if (closed && endsOutsideFence(closed)) {
        // A link, strike, code span or unpaired bold marker can absorb a later
        // paragraph. Keep converting the full text if the cut is ambiguous.
        let plain;
        if (prefix.plain !== undefined && !closed.includes('[') && !closed.includes('~') && !closed.includes('`')) {
          const part = markdownToPlain(closed, true);
          if (!part.includes('**')) plain = prefix.plain ? prefix.plain + part.replace(/^\n+/, '') : part;
        }
        prefix = { text: prefix.text + closed, html: prefix.html + renderMarkdown(closed), plain };
        tail = tail.slice(end + 2);
      }
    }
    this._renderedBlocks = append ? { ...prefix, raw: this._snapshot.assistant_message.content_text, bytes: validatedBytes } : null;
    // A closed prefix ends with exactly two newlines. Preserve edge spaces
    // through the join and trim only once, just as for a complete snapshot.
    const answerPlain = prefix.plain ? (prefix.plain + (tail ? markdownToPlain(tail, true).replace(/^\n+/, '') : '')).trim() : markdownToPlain(text);
    this.setData({ meeting, answerHtml: meeting ? '' : prefix.html + renderMarkdown(tail), answerPlain,
      answerHasMore: !this.data.answerExpanded && (text.length > 840 || Array.from(text).length > 420), hasAnswer: !!text.trim() });
  },
  expandAnswer() { this.setData({ answerExpanded: true }); this.renderAnswer(); },
  replyFor(event) {
    if (!this.current() || !this._snapshot) return null;
    const task = event && event.currentTarget.dataset.task;
    return !task || task === this._taskNo
      ? { taskNo: this._taskNo, rating: this.data.rating, answerText: answerText(this._snapshot) }
      : this.data.turns.find(turn => turn.taskNo === task);
  },
  copyAnswer(event) {
    const turn = this.replyFor(event);
    if (turn && turn.answerText) wx.setClipboardData({ data: turn.answerText });
  },
  readReply(event) {
    const turn = this.replyFor(event);
    if (!turn || !turn.answerText || this.data.voiceStage !== 'idle') return;
    if (!this._reader) {
      const epoch = this._epoch;
      this._reader = createReplyReader({
        speak: request => requirePlugin('WechatSI').textToSpeech(request),
        createAudio: () => wx.createInnerAudioContext(),
        onChange: (readingTask, error) => {
          if (!this.current(epoch)) return;
          this.setData({ readingTask });
          if (error) wx.showToast({ title: '朗读暂不可用，请稍后再试', icon: 'none' });
        },
      });
    }
    this._reader.toggle(turn.taskNo, markdownToPlain(turn.answerText));
  },
  ratingKey() { return 'jdlg_agent_ratings:' + this._identity.userID; },
  readRating(task) {
    try {
      const ratings = wx.getStorageSync(this.ratingKey()) || {};
      return ['up', 'down'].includes(ratings[task]) ? ratings[task] : '';
    } catch (_) { return ''; }
  },
  rateAnswer(event) {
    const turn = this.replyFor(event), value = event.currentTarget.dataset.value;
    if (!turn || !turn.answerText || !['up', 'down'].includes(value)) return;
    const rating = turn.rating === value ? '' : value;
    try {
      const ratings = wx.getStorageSync(this.ratingKey()) || {};
      delete ratings[turn.taskNo];
      if (rating) ratings[turn.taskNo] = rating;
      for (const task of Object.keys(ratings).slice(0, -200)) delete ratings[task];
      wx.setStorageSync(this.ratingKey(), ratings);
    } catch (_) { wx.showToast({ title: '标记未保存，请重试', icon: 'none' }); return; }
    if (turn.taskNo === this._taskNo) this.setData({ rating });
    else this.setData({ turns: this.data.turns.map(item => item.taskNo === turn.taskNo ? { ...item, rating } : item) });
    wx.showToast({ title: rating ? '已在本机标记' : '已取消标记', icon: 'none' });
  },
  applyEvent(frame) {
    if (!this._snapshot || !frame || !frame.data || terminal(this._snapshot.status)) return false;
    const data = frame.data;
    if (data.task_no !== undefined && data.task_no !== this._taskNo) return false;
    if (frame.event === 'message.delta') {
      if (data.task_no !== this._taskNo || typeof data.delta !== 'string') return false;
      const current = this._snapshot.assistant_message.content_text;
      const text = current + data.delta;
      // A successfully validated immutable prefix ends on a complete code point.
      // After a replaced snapshot, validate the entire joined string again.
      const prior = this._renderedBlocks;
      const bytes = prior && prior.raw === current ? prior.bytes + textBytes(data.delta) : textBytes(text);
      if (bytes > 256 * 1024) return false;
      this._snapshot.assistant_message.content_text = text; this.renderAnswer(bytes); return true;
    }
    if (frame.event === 'run.status') {
      if (data.task_no !== this._taskNo || typeof labels[data.status] !== 'string') return false;
      if (terminal(data.status) || data.status === 'retry_waiting' || this.data.imageQuote) return 'snapshot';
      this._snapshot.status = data.status;
      this.setData({ status: data.status, statusLabel: runLabel(data.status, data.current_stage || data.stage), workMark: workMark(data.status), canContinue: false, canRetry: false,
        canCancel: this.data.canCancel && data.status !== 'cancel_requested' }); return true;
    }
    if (frame.event === 'step.updated') {
      const index = this.data.steps.findIndex(item => item.step_code === data.step);
      const label = ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过' })[data.status];
      if (typeof data.step !== 'string' || !data.step || typeof label !== 'string') return false;
      if (index < 0) return 'snapshot';
      const steps = this.data.steps.map((item, i) => i === index ? Object.assign({}, item, { status: data.status, status_label: label, progress: data.progress }) : item);
      const view = this.stepViews(steps);
      this.setData({ steps, stepsDone: view.done, progressPercent: view.percent, currentStepLabel: view.current }); return true;
    }
    // Signed assets and final status are authoritative only in a snapshot.
    if (terminal(data.status) && frame.event === 'run.' + data.status) return 'snapshot';
    if (['tool.started', 'tool.completed', 'attachment.processed', 'artifact.created', 'document.created'].includes(frame.event)) return 'snapshot';
    return false;
  },
  refreshTask() { if (this._watch) this._watch.refresh(); else this.openInitial(); },
  refreshChat() {
    if (!this.current() || this.data.refreshing) return;
    this.setData({ refreshing: this.data.connection !== 'reconnecting' }); this.refreshTask();
  },
  onPullDownRefresh() { this.refreshTask(); wx.stopPullDownRefresh(); },
  retryModels() { if (this.current()) this.loadModels(this._epoch); },
  onModelChange(event) { if (this.data.pendingSubmission || this.data.submitting) return; const index = Number(event.detail.value); if (Number.isInteger(index) && this.data.models[index]) { this._modelChosen = true; this._chosenModelCode = this.data.models[index].model_code; this.setData({ modelIndex: index, modelLabel: this.data.models[index].display_name }); } },
  blurComposer() { this.setData({ draftFocus: false }); },
  onDraftInput(event) { if (!this.data.pendingSubmission && !this.data.submitting) { const text = String(event.detail.value || ''); this.setData({ draft: text, draftCount: Array.from(text).length }); } },
  selectedFiles() {
    const files = this.data.attachments.concat(this._addedFiles || []);
    return files.filter(file => this.data.selectedAttachmentIDs.includes(file.attachment_id));
  },
  renderIntentAttachments() {
    const selected = this.selectedFiles();
    this.setData({
      intentAttachments: selected.map(file => ({ attachment_id: file.attachment_id, file_name: file.file_name })),
      reusableFiles: this.data.attachments.map(file => ({ attachment_id: file.attachment_id, file_name: file.file_name, file_kind: file.file_kind,
        selected: this.data.selectedAttachmentIDs.includes(file.attachment_id) })),
    });
    this.chooseModel();
  },
  openReferenceSource(event) {
    const index = Number(event.currentTarget.dataset.index);
    if (!this.current() || !this.data.referenceSources.some(row => row.index === index)) return;
    const target = sourceTarget(this._snapshot?.sources?.[index], this.data);
    if (!target) return;
    const fail = () => wx.showToast({ title: '来源暂不可用', icon: 'none' });
    if (target.path) wx.navigateTo({ url: target.path, fail });
    else if (target.copy) wx.setClipboardData({ data: target.copy, fail });
    else this.previewAttachment({ currentTarget: { dataset: { id: target.attachment } } });
  },
  toggleSources() { this.setData({ sourcesOpen: !this.data.sourcesOpen }); },
  canEditReferences() {
    return this.current() && !this.data.pendingSubmission && !this.data.pendingBlocked && !this.data.submitting;
  },
  openReferences() {
    if (this.canEditReferences()) this.setData({ moreOpen: false, referencesOpen: true, referenceHint: '' });
  },
  closeReferences() { this._referenceSearch = null; this._queryModal = null; this.setData(closedReferences); },
  onTemplateInput(event) {
    this._referenceSearch = null;
    this.setData({ templateKeyword: String(event.detail.value || '').slice(0,60), templateHits: [], searchingTemplates: false, referenceHint: '' });
  },
  async searchTemplates() {
    const keyword = this.data.templateKeyword.trim(), epoch = this._epoch;
    if (!this.canEditReferences() || !this.data.referencesOpen || this.data.searchingTemplates || !keyword) return;
    const request = this._referenceSearch = {};
    const current = () => this.current(epoch) && this._referenceSearch === request && this.data.referencesOpen;
    this.setData({ searchingTemplates: true, referenceHint: '' });
    try {
      const result = await api.searchTemplates(keyword);
      if (!current()) return;
      const templateHits = referenceList('template', result.list);
      this.setData({ templateHits, referenceHint: templateHits.length ? '' : '没有找到相关模板，请换个关键词。' });
    } catch (error) {
      if (current()) this.setData({ referenceHint: error.message || '模板暂不可用，请稍后重试。' });
    } finally { if (current()) this.setData({ searchingTemplates: false }); }
  },
  toggleReference(event) {
    if (!this.canEditReferences()) return;
    const key = event.currentTarget.dataset.key, items = this.data.referenceItems.slice();
    const index = items.findIndex(item => item.key === key);
    if (index >= 0) items.splice(index, 1);
    else {
      if (!this.data.referencesOpen) return;
      const row = [...this.data.projectNotes, ...this.data.templateHits].find(item => item.key === key);
      if (!row) return;
      if (items.length >= 8) { this.setData({ referenceHint: '项目笔记和模板合计最多 8 条。' }); return; }
      items.push(row);
    }
    this.setData({ ...referenceState(items, this.data.webQuery), referenceHint: '' });
  },
  editWebQuery() {
    if (!this.canEditReferences() || !this.data.referencesOpen) return;
    const epoch = this._epoch, modal = this._queryModal = {};
    const current = () => this._queryModal === modal && this.current(epoch) && this.data.referencesOpen && this.canEditReferences();
    wx.showModal({ title: '仅向搜索服务发送关键词', content: this.data.webQuery, editable: true,
      placeholderText: '请输入公开关键词，勿填客户或项目资料', confirmText: '本次使用', confirmColor: '#744125', cancelColor: '#744125',
      success: result => {
        if (!current() || !result.confirm) return;
        const query = String(result.content || '').trim();
        if (!validWebQuery(query, textBytes)) { this.setData({ referenceHint: '请输入一行公开关键词，最多 200 字节。' }); return; }
        this.setData({ webQuery: query, referenceHint: '' });
      },
      fail: () => { if (current()) this.setData({ referenceHint: '暂时无法编辑关键词，请稍后重试。' }); },
    });
  },
  removeWebQuery() { if (this.canEditReferences()) this.setData({ webQuery: '', referenceHint: '' }); },
  openPersonalPreference() {
    if (!this.current() || this.data.personalBusy) return;
    this.setData({ ...closedPersonal, moreOpen: false, personalOpen: true });
    return this.updatePersonalPreference('read');
  },
  closePersonalPreference() { this._personalRequest = null; this.setData(closedPersonal); },
  onPersonalInput(event) {
    if (!this.current() || !this.data.personalReady || this.data.personalBusy) return;
    const personalDraft = String(event.detail.value || '').slice(0, 512);
    this.setData({ personalDraft, personalDirty: !!personalDraft.trim() && personalDraft.trim() !== this.data.personalSaved, personalHint: '' });
  },
  savePersonalPreference() { return this.updatePersonalPreference('save'); },
  deletePersonalPreference() {
    if (!this.current() || !this.data.personalOpen || !this.data.personalSaved || this.data.personalBusy) return;
    const request = this._personalRequest, draft = this.data.personalDraft;
    wx.showModal({ title: '删除个人偏好？', content: '所有会话将停止使用这条偏好，当前编辑内容也会清除。', confirmText: '删除', confirmColor: '#744125', cancelColor: '#744125',
      success: result => {
        if (result.confirm && request === this._personalRequest && draft === this.data.personalDraft) void this.updatePersonalPreference('delete');
      },
      fail: () => { if (this.current() && request === this._personalRequest) this.setData({ personalHint: '暂时无法确认删除，请重试。' }); },
    });
  },
  async updatePersonalPreference(operation) {
    if (!this.current() || !this.data.personalOpen || this.data.personalBusy) return;
    if (operation !== 'read' && !this.data.personalReady) return;
    const text = this.data.personalDraft.trim();
    if (operation === 'save' && (!text || text === this.data.personalSaved) || operation === 'delete' && !this.data.personalSaved) return;
    const epoch = this._epoch, request = this._personalRequest = {};
    const current = () => this.current(epoch) && this._personalRequest === request && this.data.personalOpen;
    this.setData({ personalBusy: true, personalHint: '' });
    try {
      let value = '';
      if (operation === 'read') {
        const result = await api.listPreferences();
        value = result.items.find(item => item?.key === 'personal_preference')?.value?.text || '';
      } else if (operation === 'save') value = (await api.savePersonalPreference(text)).value.text;
      else await api.deletePersonalPreference();
      if (!current()) return;
      const saved = typeof value === 'string' ? value.slice(0,512) : '';
      this.setData({ personalReady: true, personalDirty: false, personalSaved: saved, personalDraft: saved,
        personalHint: operation === 'read' ? '' : operation === 'save' ? '已保存，后续对话生效。' : '偏好已删除。' });
    } catch (error) {
      if (!current()) return;
      const unavailable = error.statusCode === 404 || error.statusCode === 403;
      if (unavailable) this.setData({ ...closedPersonal, personalOpen: true, personalHint: '个人偏好暂不可用。' });
      else this.setData({ personalHint: error.message || '个人偏好暂不可用，请稍后重试。' });
    } finally { if (current()) this.setData({ personalBusy: false }); }
  },
  toggleMore() { this.setData({ showCallDetails: false, moreOpen: !this.data.moreOpen }); },
  closeMore() { this.setData({ showCallDetails: false, moreOpen: false }); },
  togglePreferences() {
    const preferencesOpen = !this.data.preferencesOpen;
    this.setData({ preferencesOpen, scrollAnchor: preferencesOpen ? 'project-preferences' : '' });
  },
  goBack() {
    if (this.data.preferencesOpen) return this.togglePreferences();
    if (getCurrentPages().length <= 1) return this.goHome();
    wx.navigateBack({ delta: 1, fail: () => this.goHome() });
  },
  leaveProject() {
    const epoch = this._epoch, project = this.data.projectMemory;
    if (!project || !this.canEditReferences() || this.data.uploading) return;
    wx.showModal({ title: '退出当前项目', content: '回到首页开启普通会话。当前会话和资料保留在原项目，新的会话不会带入这些内容。',
      confirmText: '回到首页', confirmColor: '#744125', cancelColor: '#744125', success: result => {
        if (result.confirm && this.current(epoch) && this.data.projectMemory?.project_id === project.project_id && this.canEditReferences()) this.goHome();
      } });
  },
  goHome() {
    wx.switchTab({
      url: '/pages/index/index',
      fail: () => wx.showToast({ title: '暂时无法返回首页，请重试', icon: 'none' }),
    });
  },
  inputController() {
    if (!this._input) {
      const epoch = this._epoch;
      this._input = createDetailInput({
        isCurrent: () => this.current(epoch), conversationId: this._conversationID,
        selectedFiles: () => this.selectedFiles(),
        onState: patch => this.setData(patch),
        onError: message => this.setData({ inputError: message }),
        onVoice: text => {
          const value = this.data.draft + text;
          if (Array.from(value).length > 2000 || textBytes(value) > 8192) {
            this.setData({ inputError: '语音转写后超过 2000 字，已保留原草稿，请缩短后重试' }); return;
          }
          this.onDraftInput({ detail: { value } });
        },
        onAttachment: file => {
          if (!ATT.test(file.attachment_id)) { this.setData({ inputError: '资料编号无效，请重新上传' }); return; }
          if (this.data.selectedAttachmentIDs.includes(file.attachment_id)) return;
          this._filesTouched = true;
          if (!this.data.attachments.some(item => item.attachment_id === file.attachment_id)) this._addedFiles.push(file);
          this.setData({ selectedAttachmentIDs: this.data.selectedAttachmentIDs.concat(file.attachment_id) });
          this.renderIntentAttachments();
        },
      });
    }
    return this._input;
  },
  chooseFile(event) {
    if (!this.current() || this.data.submitting || this.data.pendingSubmission || this.data.uploading || this.data.voiceStage !== 'idle') return;
    this.setData({ moreOpen: false, inputError: '' });
    return this.inputController().choose(event.currentTarget.dataset.kind);
  },
  toggleVoice() {
    if (!this.current() || this.data.submitting || this.data.pendingSubmission || this.data.uploading) return;
    if (this._reader) this._reader.stop();
    this.setData({ inputError: '' });
    return this.inputController().voice();
  },
  cancelInput() { if (this._input) this._input.cancel(); },
  openVoiceSettings() { if (this._input) this._input.openVoiceSettings(); },
  toggleAttachment(event) {
    if (!this.current() || this.data.pendingSubmission || this.data.submitting || this.data.uploading) return;
    const id = event.currentTarget.dataset.id;
    const selected = this.data.selectedAttachmentIDs.slice();
    this._filesTouched = true;
    if (selected.includes(id)) {
      selected.splice(selected.indexOf(id), 1);
      if (this._addedFiles.some(item => item.attachment_id === id)) {
        const epoch = this._epoch;
        this._addedFiles = this._addedFiles.filter(item => item.attachment_id !== id);
        api.deleteAttachment(id).catch(() => {
          if (this.current(epoch)) wx.showToast({ title: '已移除，临时文件稍后清理', icon: 'none' });
        });
      }
    } else {
      const file = this.data.attachments.find(item => item.attachment_id === id);
      if (!file) return;
      if (selected.length >= 5 || this.selectedFiles().concat(file).reduce((size, item) => size + Number(item.file_size || 0), 0) > 40 * 1024 * 1024 - 16384) {
        wx.showToast({ title: '最多 5 份资料，合计不超过 40 MB', icon: 'none' }); return;
      }
      selected.push(id);
    }
    this.setData({ selectedAttachmentIDs: selected, inputError: '' }); this.renderIntentAttachments();
  },
  selectSource(event) {
    if (!this.data.canContinue || this.data.pendingSubmission || this.data.submitting) return;
    const artifact = this.findArtifact(event.currentTarget.dataset.id);
    if (artifact) this.setData({ selectedSource: artifact, draftFocus: true });
  },
  clearSource() { if (!this.data.pendingSubmission && !this.data.submitting) this.setData({ selectedSource: null }); },
  pendingKey() { return 'jdlg_agent_pending_run_v1:' + this._identity.userID + ':' + this._conversationID; },
  restorePending() {
    if (!this.current() || !CONV.test(this._conversationID)) return;
    const key = this.pendingKey(); if (this._restoredKey === key) return; this._restoredKey = key;
    let saved;
    try { saved = wx.getStorageSync(key); } catch (_) { this.setData({ pendingBlocked: true, submitError: '暂时无法读取上次提交，请稍后重新进入' }); return; }
    if (!saved) { this._pending = null; this.setData({ pendingSubmission: false, pendingReceipt: false, pendingBlocked: false }); return; }
    if (!validPending(saved, this._identity.userID, this._conversationID)) { this.setData({ pendingBlocked: true, submitError: '上次提交信息无法确认，请联系客服核实后继续' }); return; }
    if (saved.receipt && saved.receipt.task_no === this._taskNo && this._snapshot && this._snapshot.task_no === this._taskNo) {
      const removed = this.clearPending(saved, key);
      if (removed) { this._pending = null; this.setData({ pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, submitError: '' }); }
      else this.setData({ pendingBlocked: true, submitError: '当前任务已确认，暂时无法更新本地提交记录，请稍后重试' });
      return;
    }
    this._pending = copy(saved);
    const source = this.findArtifact(saved.body.source_artifact_id) || (this.data.sourceArtifact && this.data.sourceArtifact.artifact_id === saved.body.source_artifact_id ? this.data.sourceArtifact : null);
    this._addedFiles = (Array.isArray(saved.files) ? saved.files : []).filter(item => item && saved.body.attachment_ids.includes(item.attachment_id)
      && !this.data.attachments.some(other => other.attachment_id === item.attachment_id)).slice(0, 5);
    const draft = displayPrompt(saved.body.prompt, this._design);
    const selected = [
      ...referenceList('project_note', (saved.body.project_note_ids || []).map(note_id => ({ note_id, title: '已选项目笔记' }))),
      ...referenceList('template', (saved.body.template_ids || []).map(id => ({ id, name: '已选模板' }))),
    ];
    this.setData({ ...referenceState(selected, saved.body.web_query || ''), pendingSubmission: true, pendingReceipt: !!saved.receipt, pendingBlocked: false, draft, draftCount: Array.from(draft).length,
      selectedAttachmentIDs: saved.body.attachment_ids.slice(), selectedSource: source || (saved.body.source_artifact_id ? { artifact_id: saved.body.source_artifact_id, title: '已选定的历史成果' } : null),
      submitError: saved.receipt ? '任务已提交，点击下方按钮查看' : '上次提交结果待确认，点击下方按钮使用原请求确认，不会重复创建任务' });
  },
  persistPending(value) {
    const stored = wx.getStorageSync(this.pendingKey());
    if (stored && (!stored.body || stored.body.client_request_id !== value.body.client_request_id)) throw Object.assign(new Error('已有待确认提交'), { pendingChanged: true });
    wx.setStorageSync(this.pendingKey(), copy(value));
  },
  clearPending(value, key) {
    try { const stored = wx.getStorageSync(key); if (stored) { if (!stored.body || stored.body.client_request_id !== value.body.client_request_id) return false; wx.removeStorageSync(key); } } catch (_) { return false; }
    return true;
  },
  submit() { return this.submitRun(''); },
  async submitRun(batchPrompt) {
    if (!this.current() || this._submitting || this.data.pendingBlocked || this.data.uploading || this.data.voiceStage !== 'idle') return;
    if (this._pending && this._pending.receipt) { this.openPendingTask(); return; }
    if (!this._pending) {
      const prompt = batchPrompt || this.data.draft.trim(), model = this.data.models[this.data.modelIndex];
      if (!batchPrompt && isBatchCommand(prompt)) { this.setData({ submitError: prompt.startsWith('空间核验') ? '请在空间一致性检查中确认授权' : '请在出图清单中选择并确认本批计划' }); return; }
      if (!this.data.canContinue || !this._snapshot) return;
      if (!prompt || Array.from(prompt).length > 2000 || textBytes(prompt) > 8192 || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(prompt)) { this.setData({ submitError: '请输入不超过2000字的修改需求' }); return; }
      if (!model) { this.setData({ submitError: '请先选择支持当前资料的模型' }); return; }
      const body = { client_request_id: api.newClientRequestID(), conversation_id: this._conversationID, prompt,
        attachment_ids: batchPrompt ? [] : this.data.selectedAttachmentIDs.slice(), model_code: model.model_code,
        source_artifact_id: !batchPrompt && this.data.selectedSource ? this.data.selectedSource.artifact_id : '' };
      if (!batchPrompt) {
        if (this.data.referenceItems.some(row => row.kind === 'project_note' && !this.data.projectNotes.some(note => note.id === row.id))) {
          this.setData({ submitError: '请等待项目资料加载完成，或移除已选笔记。' }); return;
        }
        Object.assign(body, referenceBody(this.data.referenceItems, this.data.webQuery));
      }
      const pending = { version: 1, userID: this._identity.userID, body, files: batchPrompt ? [] : this._addedFiles.slice() };
      try { this.persistPending(pending); } catch (error) { if (error.pendingChanged) { this._restoredKey = ''; this.restorePending(); this.renderIntentAttachments(); this.chooseModel(); } else this.setData({ submitError: '无法保存提交信息，请稍后重试' }); return; }
      this._pending = pending;
    }
    const pending = this._pending, account = this._identity, epoch = this._epoch, key = this.pendingKey();
    this._submitting = true; this.setData({ submitting: true, pendingSubmission: true, submitError: '' });
    try {
      const receipt = await api.createRun(copy(pending.body));
      if (!this.sameAccount(account)) return;
      if (!receipt || !RUN.test(receipt.task_no) || receipt.conversation_id !== pending.body.conversation_id) throw Object.assign(new Error('提交结果待确认'), { outcome: 'unknown' });
      // A hidden page's late receipt must never recreate a cleared intent or
      // overwrite a newer request for this same account and conversation.
      let stored;
      try { stored = wx.getStorageSync(key); } catch (_) { throw Object.assign(new Error('提交结果待确认'), { outcome: 'unknown' }); }
      if (!stored || !stored.body || stored.body.client_request_id !== pending.body.client_request_id) {
        if (this.current(epoch)) { this._restoredKey = ''; this.restorePending(); this.chooseModel(); }
        return;
      }
      pending.receipt = { task_no: receipt.task_no, conversation_id: receipt.conversation_id };
      try { wx.setStorageSync(key, copy(pending)); } catch (_) { /* The original frozen request remains safe to replay. */ }
      if (this.current(epoch)) { this.setData({ pendingReceipt: true, submitError: '' }); this.openPendingTask(); }
    } catch (error) {
      if (!this.sameAccount(account)) return;
      if (!api.isUncertainCreateError(error) && this.current(epoch)) {
        const removed = this.clearPending(pending, key);
        if (removed && this._pending === pending) {
          this._pending = null;
          if (isBatchCommand(pending.body.prompt)) {
            this.setData({ draft: '', draftCount: 0 });
            if (error.statusCode === 409) {
              await this.reloadChangedPlan(epoch, pending.body);
              return;
            }
          }
        }
        if (this.current(epoch)) this.setData({ pendingSubmission: !removed, pendingBlocked: !removed, submitError: removed ? (error.message || '任务未能提交，请检查后重试') : '未能更新提交记录，请稍后重新进入' });
      } else if (this.current(epoch)) this.setData({ submitError: '提交结果待确认，请使用下方按钮确认原请求', pendingSubmission: true });
    } finally { if (this.current(epoch)) { this._submitting = false; this.setData({ submitting: false }); } }
  },
  async reloadChangedPlan(epoch, body) {
    // A conflict is definitive. Even if the latest task cannot be fetched,
    // an older stream snapshot must not re-enable the rejected quotation.
    this._rejectedBatchToken = body.prompt.split(' ')[1];
    if (this._design) this._design.batch = null;
    this.setData({ pendingSubmission: false, pendingReceipt: false, designBatch: null, designListOpen: false, spatialOpen: false, spatialReview: null,
      designRows: this._design ? this._design.rows : [], submitError: '出图计划已更新，正在读取最新任务。' });
    wx.showToast({ title: '计划已更新，请重新选择', icon: 'none' });
    try {
      const page = await api.getConversation(body.conversation_id, { limit: 1 });
      if (!this.current(epoch)) return;
      const latest = page && page.conversation;
      if (!latest || latest.conversation_id !== body.conversation_id || !RUN.test(latest.last_run_task_no)) throw new Error('任务不可用');
      this.setData({ turns: [], turnWorkOpen: {} });
      this.startRun(latest.last_run_task_no);
    } catch (_) {
      if (this.current(epoch)) this.setData({ submitError: '出图计划已更新，请从会话记录打开最新任务并重新选择。' });
    }
  },
  openPendingTask() {
    const pending = this._pending;
    if (!this.current() || !pending || !pending.receipt) return;
    const receipt = pending.receipt, key = this.pendingKey();
    // Continue in place. redirectTo rebuilt the page, so the request the user
    // had just approved vanished and they lost their scroll position; keeping
    // the finished turn on screen and swapping the watched run preserves the
    // conversation.
    this.archiveTurn();
    this._pending = null;
    this.clearPending(pending, key);
    this.setData({ pendingSubmission: false, pendingReceipt: false, submitError: '' });
    this.startRun(receipt.task_no);
  },
  retryRun() {
    if (!this.current() || !this.data.canRetry || this.data.pendingSubmission || !this._snapshot || this.data.uploading || this.data.voiceStage !== 'idle') return;
    if (this.data.webQuery || this.data.referenceItems.length) { this.setData({ submitError: '请先处理输入栏中已选的参考资料。' }); return; }
    this._addedFiles = [];
    this.setData({ draft: this._snapshot.user_message.content_text || '', draftCount: Array.from(this._snapshot.user_message.content_text || '').length,
      selectedAttachmentIDs: this.data.attachments.map(item => item.attachment_id), selectedSource: this.data.sourceArtifact });
    this.renderIntentAttachments();
    // A failed task snapshot does not contain the original web query. Never
    // infer it from the private prompt or submit a new run silently without it.
    if (this._snapshot.web_status || this._snapshot.source_unavailable_count
      || (Array.isArray(this._snapshot.sources) && this._snapshot.sources.some(row => row && row.kind !== 'attachment'))) {
      this.setData({ submitError: '已恢复需求，请重新选择本次参考资料或联网关键词，确认后发送。' }); return;
    }
    this.submit();
  },
  async confirmImages(event) {
    const quote = pendingQuote(this._snapshot);
    if (!this.current() || !this.data.hasSnapshot || this.data.approving || this.data.cancelling || !quote || !this.data.imageQuote
      || this._snapshot.task_no !== this._taskNo || !event || event.currentTarget.dataset.quote !== quote.quote_id || quote.quote_id !== this.data.imageQuote.quote_id) return;
    const epoch = this._epoch;
    const sameQuote = () => this.current(epoch) && this.data.imageQuote?.quote_id === quote.quote_id;
    this.setData({ approving: true });
    try {
      await api.confirmImages(this._taskNo, quote);
      if (sameQuote()) this.setData({ imageQuote: null, statusLabel: '已确认，正在准备绘图' });
    } catch (error) {
      if (sameQuote()) wx.showToast({ title: error.message || '请刷新任务确认结果', icon: 'none' });
    } finally {
      if (this.current(epoch)) { this.setData({ approving: false }); this.refreshTask(); }
    }
  },
  async cancelRun() {
    if (!this.current() || !this.data.canCancel || this.data.cancelling || this.data.approving) return;
    const batch = this._batchRuns;
    const active = () => this.current() && this._batchRuns === batch;
    this.setData({ cancelling: true });
    const taskNo = this._taskNo;
    try {
      await api.cancelRun(taskNo);
      if (active() && this._taskNo === taskNo) this.setData({ stoppedHere: true });
    } catch (_) { if (active() && this.data.canCancel) wx.showToast({ title: '取消未确认，请核对进度', icon: 'none' }); }
    finally {
      if (active()) {
        this.setData({ cancelling: false });
        this.refreshTask();
      }
    }
  },
  previewURLFor(taskNo, kind, id, displayed = false, fromArchive = false) {
    const designArt = kind === 'artifact' && this._design && this._design.artifacts.get(id);
    if (!fromArchive && designArt && designArt.task_no === taskNo) return designArt.preview_url || designArt.thumbnail_url;
    const source = this.data.sourceArtifact;
    if (!fromArchive && kind === 'artifact' && source?.task_no === taskNo && source.artifact_id === id) return source.preview_url || source.thumbnail_url;
    const archived = taskNo !== this._taskNo;
    const turn = archived ? this.data.turns.find(value => value.taskNo === taskNo) : this.data;
    const items = turn && (kind === 'document' ? turn.documents : turn.artifacts);
    const item = items && items.find(value => value && value[kind === 'document' ? 'document_no' : 'artifact_id'] === id);
    if (!item) return '';
    if (kind === 'document') return item.cover_url;
    if (displayed && archived) return item.thumbnail_url;
    return item.preview_url || item.thumbnail_url;
  },
  updatePreview(taskNo, kind, id, url, thumb) {
    if (!this.current()) return;
    const field = kind === 'document' ? 'documents' : 'artifacts';
    const idKey = kind === 'document' ? 'document_no' : 'artifact_id';
    const urls = kind === 'document' ? { cover_url: url } : { preview_url: url, thumbnail_url: thumb || url };
    const update = items => items.map(item => item && item[idKey] === id ? Object.assign({}, item, urls) : item);
    const patch = {};
    if (taskNo === this._taskNo) {
      patch[field] = update(this.data[field]);
      if (kind === 'artifact') patch.extraArtifacts = update(this.data.extraArtifacts);
    }
    if (kind === 'document' && this.data.authDocument?.task_no === taskNo && this.data.authDocument.document_no === id) {
      patch.authDocument = { ...this.data.authDocument, ...urls };
    }
    const designArt = kind === 'artifact' && this._design && this._design.artifacts.get(id);
    if (designArt && designArt.task_no === taskNo) {
      this._design.artifacts.set(id, { ...designArt, ...urls });
      patch.designView = this._design.view(this._selectedDesignID);
      if (!patch.designView.feature || !patch.designView.feature.planURL) patch.locatorOpen = false;
    }
    if (kind === 'artifact') {
      if (this.data.sourceArtifact?.artifact_id === id && this.data.sourceArtifact.task_no === taskNo) patch.sourceArtifact = { ...this.data.sourceArtifact, ...urls };
      if (this.data.revisionPair.length) patch.revisionPair = update(this.data.revisionPair);
      if (this.data.galleryOpen) Object.assign(patch, this.galleryWindow(true, this.data.designFloor, this.data.galleryPage));
    }
    if (this.data.turns.some(turn => turn.taskNo === taskNo)) {
      patch.turns = this.data.turns.map(turn => turn.taskNo === taskNo
        ? Object.assign({}, turn, { [field]: update(turn[field]) }) : turn);
    }
    if (Object.keys(patch).length) this.setData(patch);
  },
  markPreviewUnavailable(taskNo, kind, id) { this.updatePreview(taskNo, kind, id, '', ''); },
  previewLoaded(event) {
    const data = event.currentTarget.dataset, taskNo = String(data.task || this._taskNo || ''), kind = String(data.kind || 'artifact'), id = String(data.id || '');
    const displayed = data.gallery ? this.data.galleryRows.find(row => row.artifact === id && row.task === taskNo)?.url
      : this.previewURLFor(taskNo, kind, id, !data.full, data.archived);
    if (!this.current() || !data.url || data.url !== displayed) return;
    const targetKey = taskNo + ':' + kind + ':' + id;
    this._previewFailures.delete(targetKey);
    for (const key of this._previewRefreshes) if (key.startsWith(targetKey + ':')) this._previewRefreshes.delete(key);
  },
  async renewPreview(taskNo, kind, id, staleURL, automatic = false, fromArchive = false, gallery = false) {
    taskNo = String(taskNo || ''); id = String(id || ''); staleURL = String(staleURL || '');
    if (!this.current() || !RUN.test(taskNo) || !['artifact', 'document'].includes(kind)
      || (kind === 'artifact' ? !ART.test(id) : !DOC.test(id))) return '';
    const targetKey = taskNo + ':' + kind + ':' + id, failedKey = targetKey + ':' + staleURL;
    const refreshes = this._previewRefreshes, requests = this._previewRequests, failures = this._previewFailures;
    const active = requests.get(targetKey);
    if (active) return active;
    const epoch = this._epoch, account = this._identity, conversationID = this._conversationID;
    const validContext = () => this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID;
    const initialURL = this.previewURLFor(taskNo, kind, id);
    const displayURL = () => gallery ? this.data.galleryRows.find(row => row.artifact === id && row.task === taskNo)?.url
      : this.previewURLFor(taskNo, kind, id, true, fromArchive);
    const displayed = displayURL();
    if (gallery && !displayed) return '';
    if (automatic) {
      // A detached image may emit an error after a newer signed URL is visible.
      if (displayed && staleURL !== displayed) return initialURL;
      if (refreshes.has(failedKey)) return initialURL;
      if ((failures.get(targetKey) || 0) >= 2) { this.markPreviewUnavailable(taskNo, kind, id); return ''; }
      failures.set(targetKey, (failures.get(targetKey) || 0) + 1);
    }
    if (refreshes.size >= 64) refreshes.clear();
    refreshes.add(failedKey);
    // A stream snapshot may already have replaced this URL while getRun was pending.
    const unchanged = () => validContext() && this.previewURLFor(taskNo, kind, id) === initialURL
      && displayURL() === displayed;
    const unavailable = () => {
      refreshes.delete(failedKey);
      if (automatic && unchanged()) this.markPreviewUnavailable(taskNo, kind, id);
      return '';
    };
    const request = (async () => {
      try {
        const snapshot = await api.getRun(taskNo);
        if (!unchanged()) return validContext() ? this.previewURLFor(taskNo, kind, id) : '';
        if (!snapshot || snapshot.task_no !== taskNo || snapshot.conversation_id !== conversationID
          || !Array.isArray(snapshot.artifacts)
          || (snapshot.documents !== undefined && (!Array.isArray(snapshot.documents) || snapshot.documents.length > 6))) return unavailable();
        const item = kind === 'document'
          ? (snapshot.documents || []).find(value => value && value.document_no === id)
          : snapshot.artifacts.slice(0, ARTIFACT_WINDOW).find(value => value && value.artifact_id === id);
        if (!item) return unavailable();
        const url = kind === 'document' ? item.cover_url : item.preview_url;
        const thumb = kind === 'artifact' && validURL(item.thumbnail_url) ? item.thumbnail_url : '';
        const fresh = validURL(url) ? url : thumb;
        const thumbnail = thumb === staleURL ? fresh : (thumb || fresh);
        const fromDesign = !fromArchive && this._design && this._design.artifacts.has(id);
        const nextDisplay = gallery || (kind === 'artifact' && taskNo !== this._taskNo && !fromDesign && this.data.sourceArtifact?.artifact_id !== id) ? thumbnail : fresh;
        if (!fresh || (automatic && nextDisplay === staleURL)) return unavailable();
        this.updatePreview(taskNo, kind, id, fresh, thumbnail);
        return fresh;
      } catch (_) {
        return unavailable();
      }
    })();
    requests.set(targetKey, request);
    try { return await request; }
    finally { if (requests.get(targetKey) === request) requests.delete(targetKey); }
  },
  previewUnavailable() { if (this.current()) wx.showToast({ title: '预览暂不可用，请稍后再试', icon: 'none' }); },
  async previewArtifactURL(taskNo, id, url) {
    if (!this.current()) return;
    const epoch = this._epoch, account = this._identity, conversationID = this._conversationID;
    const active = () => this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID;
    const open = current => new Promise(resolve => wx.previewImage({ current, urls: [current], success: () => resolve('opened'),
      fail: error => resolve(/cancel/i.test(String(error && error.errMsg || '')) ? 'cancelled' : 'failed') }));
    let current = String(url || '');
    if (!current) current = await this.renewPreview(taskNo, 'artifact', id, current, false);
    if (!active()) return;
    if (!current) { this.previewUnavailable(); return; }
    const first = await open(current);
    if (!active() || first === 'cancelled') return;
    if (first === 'opened') { this.previewLoaded({ currentTarget: { dataset: { task: taskNo, kind: 'artifact', id, url: current, full: true } } }); return; }
    const fresh = await this.renewPreview(taskNo, 'artifact', id, current, false);
    if (!active()) return;
    if (!fresh || fresh === current) { this.previewUnavailable(); return; }
    const second = await open(fresh);
    if (!active() || second === 'cancelled') return;
    if (second === 'opened') this.previewLoaded({ currentTarget: { dataset: { task: taskNo, kind: 'artifact', id, url: fresh, full: true } } });
    else this.previewUnavailable();
  },
  previewArtifact(event) {
    const id = event.currentTarget.dataset.id;
    const item = [...this.data.artifacts, this.data.sourceArtifact].find(value => value && value.artifact_id === id);
    if (item && this.current()) return this.previewArtifactURL(item.task_no || this._taskNo, id, item.preview_url);
  },
  previewTurnArtifact(event) {
    const data = event.currentTarget.dataset;
    if (this.current()) return this.previewArtifactURL(String(data.task || ''), String(data.id || ''), String(data.url || ''));
  },
  previewAttachment(event) {
    const item = this.data.attachments.find(value => value.attachment_id === event.currentTarget.dataset.id);
    if (!item || !this.current()) return;
    if (item.file_kind === 'image' && item.preview_url) wx.previewImage({ current: item.preview_url, urls: [item.preview_url] });
    else wx.showToast({ title: '点输入栏左侧加号可复用此资料', icon: 'none' });
  },
  previewFailed(event) {
    const data = event.currentTarget.dataset;
    return this.renewPreview(String(data.task || this._taskNo || ''), String(data.kind || 'artifact'), String(data.id || ''), String(data.url || ''), true, !!data.archived, !!data.gallery);
  },
  saveOriginal(event) { const item = this.findArtifact(event.currentTarget.dataset.id); if (item && this._download) return this._download.save(item); },
  authorizeDownload(event) { if (this._download) return this._download.authorizePhone(event.detail && event.detail.code || ''); },
  closeDownloadAuth() { if (this._download) this._download.close(); },
  viewDocument(item) {
    if (!item || !this._document || !this.current() || this.data.documentBusy || this.data.documentAuthOpen) return;
    this.setData({ authDocument: item });
    return this._document.open(item);
  },
  openDocument(event) { return this.viewDocument(this.data.documents.find(value => value.document_no === event.currentTarget.dataset.id)); },
  openTurnDocument(event) {
    const taskNo = String(event.currentTarget.dataset.task || ''), documentNo = String(event.currentTarget.dataset.id || '');
    const turn = this.data.turns.find(value => value.taskNo === taskNo);
    const item = turn && turn.documents.find(value => value.document_no === documentNo);
    return this.viewDocument(item);
  },
  authorizeDocument(event) { if (this._document) return this._document.authorizePhone(event.detail && event.detail.code || ''); },
  closeDocumentAuth() {
    if (this._document) this._document.close();
    if (this.data.authDocument || this.data.documentAuthOpen) this.setData({ authDocument: null, documentAuthOpen: false, documentBusy: false, documentError: '' });
  },
  goHistory() {
    if (!this.current()) return;
    this.closeRunHistory();
    const pages = typeof getCurrentPages === 'function' ? getCurrentPages() : [];
    const route = 'pages/agenthistory/agenthistory';
    if (pages.length > 1 && pages[pages.length - 2].route === route) { wx.navigateBack({ delta: 1 }); return; }
    wx.navigateTo({ url: '/' + route, fail: () => wx.showToast({ title: '无法打开历史记录，请稍后重试', icon: 'none' }) });
  },
  viewSource() {
    if (this.data.sourceArtifact && RUN.test(this.data.sourceArtifact.task_no)) {
      this.setData({ turns: [], turnWorkOpen: {} }); this.startRun(this.data.sourceArtifact.task_no);
    }
  },
  // This is an ephemeral checklist, not a Run. Do not cache source URLs,
  // labels or a previous check, and never feed these rows into the composer.
  openMaterials() {
    if (!this.current() || !this._snapshot || !this.data.canContinue || this.data.materialOpen) return;
    this._materialRuns = new Map(); this._materialSources = [null]; this._materialCursor = ''; this._materialSeq = 0;
    this._materialEpoch = (this._materialEpoch || 0) + 1;
    this.setData({ ...closedVersions, moreOpen: false, materialOpen: true, materialEditing: false, materialHasMore: true, materialNames: ['暂不选择图片'], materialSlots: [] });
    this.appendMaterials(this.data.attachments, this.data.artifacts, [this._snapshot],
      [{ role: 'user', task_no: this._taskNo, content_text: this._snapshot.user_message.content_text }]);
    this.addFloorMaterial();
  },
  toggleMaterialEditor() {
    if (this.current() && this.data.materialOpen && !this.data.materialBusy) this.setData({ materialEditing: !this.data.materialEditing });
  },
  closeMaterials() {
    if (this._visible) this.releasePreview();
    this._materialReview = null;
    this._materialEpoch = (this._materialEpoch || 0) + 1;
    this._materialRuns = null; this._materialSources = []; this._materialCursor = '';
    if (this.data.materialOpen) this.setData({ materialOpen: false, materialWindowed: false, materialBusy: false, materialCanPreview: false, materialPreviewing: false, materialLoading: false,
      materialHasMore: false, materialNames: [], materialSlots: [], materialSummary: '', materialNotice: '' });
  },
  appendMaterials(attachments, artifacts, runs, messages = []) {
    const names = this.data.materialNames.slice(), sources = this._materialSources;
    const originalInput = task => {
      if (!RUN.test(task) || !Array.isArray(messages)) return '';
      const matching = messages.filter(m => m && m.role === 'user' && m.task_no === task);
      const value = matching.length === 1 && matching[0].content_text;
      // A batch command includes a private authorization, not a caption.
      if (typeof value !== 'string' || !value.trim() || isBatchCommand(value) || Array.from(value).length > 240
        || /[\\/\u0000-\u001f\u007f\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff]|(?:art|att|run|conv|agt)_[a-f0-9]{20,}|www\./i.test(value)) return '';
      return value;
    };
    const add = (ref, label, note = '') => {
      if (sources.length >= 61 || sources.some(item => item && item.ref === ref)) return;
      const title = String(label || '').replace(/https?:\/\/\S+/gi, '').slice(0, 40);
      names.push(sources.length + '. ' + title); sources.push({ ref, note });
    };
    for (const item of attachments) if (item.file_kind === 'image' && ATT.test(item.attachment_id)) add(item.attachment_id, '附件 · ' + item.file_name);
    const tasks = new Map(runs.map(run => [run.task_no, run]));
    const positions = new Map();
    let windowed = this.data.materialWindowed || this.data.artifactsTruncated || runs.some(run => run.artifacts_truncated === true);
    for (const item of artifacts) {
      const run = tasks.get(item.task_no);
      if (!run || !ART.test(item.artifact_id)) continue;
      const position = (positions.get(item.task_no) || 0) + 1;
      positions.set(item.task_no, position);
      if (position > ARTIFACT_WINDOW) { windowed = true; continue; }
      if (!this._materialRuns.has(item.task_no)) this._materialRuns.set(item.task_no, this._materialRuns.size + 1);
      const stamp = formatNoteTime(run.created_at || '').slice(5, 16).replace('T', ' ');
      const label = '任务' + this._materialRuns.get(item.task_no) + ' 图' + position + ' · V' + item.version_no + ' · ' + stamp;
      add(item.artifact_id, label + ' · ' + (item.title || '未命名'), originalInput(item.task_no));
    }
    this.setData({ materialNames: names, materialWindowed: windowed });
  },
  async moreMaterials() {
    if (!this.current() || !this.data.materialOpen || this.data.materialLoading || !this.data.materialHasMore || this.data.materialBusy) return;
    const epoch = this._materialEpoch, conversation = this._conversationID;
    this.setData({ materialLoading: true, materialNotice: '' });
    try {
      const page = await api.getConversation(conversation, { limit: 5, cursor: this._materialCursor });
      if (!this.current() || epoch !== this._materialEpoch) return;
      if (!page.conversation || page.conversation.conversation_id !== conversation) throw new Error();
      const runs = page.runs.filter(row => row.conversation_id === conversation && RUN.test(row.task_no));
      this.appendMaterials([], page.artifacts, runs, page.messages);
      this._materialCursor = page.next_cursor || '';
      const full = this._materialSources.length >= 61;
      this.setData({ materialHasMore: !!page.has_more && !!this._materialCursor && !full,
        materialNotice: full ? '已列出 60 张图，更多请从会话记录进入对应任务。' : '已更新可选图片。' });
    } catch (_) {
      if (this.current() && epoch === this._materialEpoch) this.setData({ materialNotice: '历史成果暂不可用，请稍后重试。' });
    } finally { if (this.current() && epoch === this._materialEpoch) this.setData({ materialLoading: false }); }
  },
  setMaterials(rows) {
    if (!this.current() || !this.data.materialOpen || this.data.materialBusy || !rows.length || rows.length > 12) return;
    this._materialReview = null;
    this.setData({ materialCanPreview: false, materialSlots: rows.map(row => ({ ...row, result: '', note: '', includeNote: false })), materialSummary: '', materialNotice: '' });
  },
  addMaterial(kind) {
    if (!this.data.materialOpen || this.data.materialSlots.length >= 12) return;
    this.setMaterials([...this.data.materialSlots, { id: 's' + (++this._materialSeq), type: kind, name: '', selected: 0 }]);
  },
  addFloorMaterial() { this.addMaterial('floor_plan'); },
  addRoomMaterial() { this.addMaterial('room'); },
  removeMaterial(e) { this.setMaterials(this.data.materialSlots.filter(item => item.id !== e.currentTarget.dataset.id)); },
  materialLabel(e) {
    const name = Array.from(String(e.detail.value || '')).slice(0, 24).join('');
    const id = e.currentTarget.dataset.id, review = this._materialReview;
    const index = review ? review.slots.findIndex(row => row.slot_id === id) : -1;
    const rows = this.data.materialSlots.map(row => row.id === id ? { ...row, name } : row);
    // The ticket binds image slots, not user labels. A label correction can
    // keep the verified evidence and all explicit note selections intact.
    if (review && index >= 0 && this.current() && this.data.materialOpen && !this.data.materialBusy) {
      const names = review.names.slice(); names[index] = name;
      this._materialReview = { ...review, names };
      this.setData({ materialSlots: rows, materialNotice: '' });
      return;
    }
    this.setMaterials(rows);
  },
  materialSelect(e) {
    const selected = Number(e.detail.value);
    if (!Number.isInteger(selected) || selected < 0 || selected >= this.data.materialNames.length) return;
    // Reuse the current list without copying signed URLs into the checklist.
    // The template also checks the ID in case a snapshot reordered the list.
    const source = this._materialSources[selected]?.ref || '';
    const imageIndex = this.data.artifacts.findIndex(item => item.artifact_id === source);
    const fileIndex = this.data.attachments.findIndex(item => item.attachment_id === source && item.file_kind === 'image');
    this.setMaterials(this.data.materialSlots.map(row => row.id === e.currentTarget.dataset.id
      ? { ...row, selected, source, imageIndex, fileIndex } : row));
  },
  changeMaterialNotes(e) {
    if (!this.current() || !this._materialReview || this.data.materialBusy) return;
    const id = e.currentTarget.dataset.id;
    this.setData({ materialSlots: this.data.materialSlots.map(row => row.id === id && row.note ? { ...row, includeNote: e.detail.value === true } : row), materialNotice: '' });
  },
  async previewMaterials() {
    const selection = this._materialReview;
    if (!selection || !this.current() || !this.data.materialOpen || this.data.materialBusy) return;
    const epoch = this._materialEpoch, conversation = this._conversationID;
    const valid = () => this.current() && epoch === this._materialEpoch && selection === this._materialReview && conversation === this._conversationID;
    this.setData({ materialBusy: true, materialPreviewing: true, materialNotice: '' });
    this.releasePreview();
    const actor = this._identity;
    let lease;
    try {
      const notes = {};
      for (const row of this.data.materialSlots) if (row.includeNote && row.note) notes[row.id] = row.note;
      const bytes = await api.previewMaterials(conversation, selection.slots, selection.names, selection.ticket, notes);
      if (!valid()) return;
      lease = this._materialFile = previewFiles.reserve();
      await lease.open(bytes, valid);
      if (!this.sameAccount(actor) && this._materialFile === lease) this.releasePreview();
    } catch (err) {
      if (lease && this._materialFile === lease) this.releasePreview();
      void previewFiles.sweep();
      if (!valid()) return;
      const code = err && err.statusCode;
      const issue = code === 422 && err.previewText;
      const correctable = issue && Number.isInteger(issue.slot) && issue.slot >= 1 && issue.slot <= selection.slots.length;
      const message = correctable && issue.field === 'title' ? '第 ' + issue.slot + ' 项名称含当前字体不支持的字符，修改名称后可直接再预览。'
        : correctable && issue.field === 'note' ? '第 ' + issue.slot + ' 项原文含当前字体不支持的字符，请取消该项附带原文后再预览。'
        : code === 403 ? '请确认账号状态，并先在保存原图时完成手机号验证。'
        : code === 409 || code === 400 ? '请重新核对所选图片和名称，名称中不要使用斜杠。'
        : code === 429 ? '预览忙，请稍后再试。' : '暂时无法预览，请稍后重试或取消附带文字。';
      this.setData({ materialNotice: message });
    } finally {
      if (valid()) this.setData({ materialBusy: false, materialPreviewing: false });
    }
  },
  async checkMaterials() {
    if (!this.current() || !this.data.materialOpen || this.data.materialBusy || !this.data.materialSlots.length) return;
    const epoch = this._materialEpoch;
    const rows = this.data.materialSlots.map(row => ({ ...row, result: '', note: '', includeNote: false }));
    const slots = rows.map(row => {
      const item = this._materialSources[row.selected], value = { slot_id: row.id, type: row.type };
      if (item) value[ATT.test(item.ref) ? 'attachment_id' : 'artifact_id'] = item.ref;
      return value;
    });
    this._materialReview = null;
    this.setData({ materialBusy: true, materialCanPreview: false, materialSummary: '', materialNotice: '', materialSlots: rows });
    try {
      const result = await api.checkMaterials(this._conversationID, slots);
      if (!this.current() || epoch !== this._materialEpoch) return;
      const statusText = { ready: '图片可用', missing: '尚未选择图片', unverified: '无法核实，请重选或稍后再试',
        duplicate: '图片重复，请为每项选择不同的图片', over_limit: '超过核对大小，请换图或分批核对' };
      const ready = result.slots.filter(slot => slot.status === 'ready').length;
      if (result.complete && result.preview_ticket) this._materialReview = { slots, names: rows.map(row => row.name), ticket: result.preview_ticket };
      this.setData({ materialCanPreview: !!this._materialReview, materialEditing: false, materialSlots: rows.map((row, i) => ({ ...row, result: statusText[result.slots[i].status],
          note: (this._materialReview && this._materialSources[row.selected] || {}).note || '' })),
        materialSummary: '图片可用 ' + ready + ' / ' + rows.length + (result.complete ? '，请自行确认内容对应' : '，请检查标出的项目') });
    } catch (err) {
      if (this.current() && epoch === this._materialEpoch) this.setData({ materialSummary: err && err.statusCode === 429 ? '正在核对资料，请稍后再试' : '核对未完成，请稍后重试' });
    } finally { if (this.current() && epoch === this._materialEpoch) this.setData({ materialBusy: false }); }
  },
  openRunHistory() {
    if (!this.current()) return;
    if (!this._snapshot) { this.goHistory(); return; }
    this.setData({ historyOpen: true }); this.loadRunHistory(true);
  },
  closeRunHistory() { this._historyEpoch = (this._historyEpoch || 0) + 1; this.setData({ historyOpen: false, historyLoading: false }); },
  async loadRunHistory(reset) {
    if (!this.current() || (this.data.historyLoading && !reset)) return;
    const epoch = this._epoch, requestID = this._historyEpoch = (this._historyEpoch || 0) + 1;
    this.setData({ historyLoading: true, historyError: '' });
    try {
      const page = await api.getConversation(this._conversationID, { limit: 3, cursor: reset ? '' : this._historyCursor || '' });
      if (!this.current(epoch) || requestID !== this._historyEpoch || !this.data.historyOpen) return;
      const messages = page.messages || [];
      const rows = (page.runs || []).filter(run => RUN.test(run.task_no) && run.conversation_id === this._conversationID).map(run => {
        const message = messages.find(item => item.task_no === run.task_no && item.role === 'user');
        const intent = intentView(run.intent, run.status);
        return { task_no: run.task_no, title: displayPrompt(run.title), status_label: pendingQuote(run) ? '待确认绘图' : intent.statusLabel || labels[run.status] || '状态待确认', created_at: formatNoteTime(run.created_at),
          prompt: Array.from(displayPrompt(message && message.content_text)).slice(0, 120).join(''), selected: run.task_no === this._taskNo };
      });
      const previous = reset ? [] : this.data.historyRuns;
      let merged = previous.concat(rows.filter(row => !previous.some(item => item.task_no === row.task_no)));
      const windowed = merged.length > 60; if (windowed) merged = merged.slice(-60);
      this._historyCursor = String(page.next_cursor || '');
      this.setData({ historyRuns: merged, historyHasMore: !!page.has_more && !!this._historyCursor, historyWindowed: reset ? false : this.data.historyWindowed || windowed });
    } catch (error) { if (this.current(epoch) && requestID === this._historyEpoch) this.setData({ historyError: error.message || '会话记录读取失败' }); }
    finally { if (this.current(epoch) && requestID === this._historyEpoch) this.setData({ historyLoading: false }); }
  },
  moreRunHistory() { if (this.data.historyHasMore) this.loadRunHistory(false); },
  recentRunHistory() { this.loadRunHistory(true); },
  selectHistoryRun(event) {
    const row = this.data.historyRuns.find(item => item.task_no === event.currentTarget.dataset.task);
    if (row) { this.setData({ turns: [], turnWorkOpen: {} }); this.startRun(row.task_no); }
  },
  noop() {},
});
export {};
