// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const previewFiles = require('../../utils/agent-preview-files');
const reviewedVersions = require('../../utils/agent-material-version-panel');
const versionPanel = reviewedVersions.materialVersionPanel(api, previewFiles, options => new Promise(resolve => {
  wx.showModal({...options, success: result => resolve(result.confirm === true), fail: () => resolve(false)});
}));
const { watchRun } = require('../../utils/agent-stream');
const { createAgentDownload } = require('../../utils/agent-download');
const { formatNoteTime } = require('../../utils/note-time');
// Read-only display window; does not change the per-request image limit.
const ARTIFACT_WINDOW = 9;
const RUN = /^run_[0-9a-f]{32}$/, CONV = /^conv_[0-9a-f]{32}$/, ART = /^art_[0-9a-f]{32}$/, ATT = /^att_[0-9a-f]{32}$/;
const labels = { queued: '等待执行', validating: '正在校验资料', preparing_files: '正在读取资料', understanding: '正在理解需求', waiting_tool: '正在准备绘图', executing_tool: '正在处理绘图', waiting_child_task: '效果图生成中', finalizing: '正在整理结果', retry_waiting: '稍后继续处理', cancel_requested: '正在取消', completed: '已完成', failed: '任务未完成', cancelled: '已取消' };
const terminal = status => ['completed', 'failed', 'cancelled'].includes(status);
const validURL = value => typeof value === 'string' && /^https:\/\//.test(value) && value.length <= 8192;
const copy = value => JSON.parse(JSON.stringify(value));
function textBytes(value) { try { return encodeURIComponent(value).replace(/%[A-F0-9]{2}|./g, 'x').length; } catch (_) { return Infinity; } }
function intentView(value, status) {
  const empty = { summary: '', notice: '', statusLabel: '' };
  if (!value || typeof value !== 'object' || Array.isArray(value) || value.version !== 1
    || !value.plan || typeof value.plan !== 'object' || Array.isArray(value.plan)) return empty;
  const plan = value.plan;
  if (![value.decision, plan.action, plan.workflow, plan.scope].every(item => typeof item === 'string')) return empty;
  const actions = { analyze: '分析需求', generate: '生成', revise: '修改', clarify: '补充信息' };
  const workflows = { general: '设计需求', image: '效果图', floorplan_color: '彩色平面图', room_render: '室内效果图', design_document: '方案文本', unknown: '待明确需求' };
  const scopes = { single: '单项', selected: '指定范围', all: plan.workflow === 'floorplan_color' ? '全部平面图' : plan.workflow === 'room_render' ? '全部房间' : '全部内容', unspecified: '' };
  const outcomes = { answer: '已回复', execute: '', clarify: '待补充', unsupported: '暂不支持' };
  if ([actions[plan.action], workflows[plan.workflow], scopes[plan.scope], outcomes[value.decision]].some(item => typeof item !== 'string')) return empty;
  // Build display copy from known values only. Model text, IDs and internal
  // metadata never become UI labels or implicitly select a revision source.
  const parts = [plan.analysis_only === true ? '仅分析' : actions[plan.action], workflows[plan.workflow]];
  if (scopes[plan.scope]) parts.push(scopes[plan.scope]);
  if (plan.preserve_structure === true) parts.push('保留结构');
  if (plan.reuse_style === true) parts.push('沿用风格');
  if (plan.expected_output === 'pdf') parts.push('PDF文档');
  return { summary: parts.join(' · '),
    notice: value.decision === 'clarify' ? '需要补充信息，请查看助手回复。' : value.decision === 'unsupported' ? '当前暂不支持自动完成这类任务，请查看助手回复。' : '',
    statusLabel: status === 'completed' || (status === 'failed' && value.decision === 'unsupported') ? outcomes[value.decision] : '' };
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
    && Object.keys(body).sort().join(',') === 'attachment_ids,client_request_id,conversation_id,model_code,prompt,source_artifact_id'
    && (!value.receipt || (RUN.test(value.receipt.task_no) && value.receipt.conversation_id === conversationID));
}

Page({
  ...versionPanel,
  data: {
    ...reviewedVersions.initial,
    loading: true, error: '', hasSnapshot: false, title: '', status: '', statusLabel: '', connection: 'loading', connectionText: '',
    createdAt: '', userPrompt: '', attachments: [], steps: [], artifacts: [], artifactsTruncated: false, sourceArtifact: null, intentSummary: '', intentNotice: '',
    answerChunks: [], answerExpanded: false, answerHasMore: false, hasAnswer: false, usageText: '', taskError: '',
    canContinue: false, canRetry: false, canCancel: false, cancelling: false, imageQuote: null, approving: false,
    models: [], modelLabels: [], modelIndex: 0, modelError: '', modelLabel: '加载模型中',
    draft: '', draftCount: 0, draftFocus: false, selectedAttachmentIDs: [], intentAttachments: [], selectedSource: null,
    submitting: false, pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, submitError: '',
    materialOpen: false, materialWindowed: false, materialBusy: false, materialCanPreview: false, materialPreviewing: false, materialLoading: false, materialHasMore: false, materialNames: [], materialSlots: [], materialSummary: '', materialNotice: '',
    historyOpen: false, historyLoading: false, historyError: '', historyRuns: [], historyHasMore: false, historyWindowed: false,
    downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false, downloadError: '',
  },
  onLoad(options) {
    this._destroyed = false; this._visible = true; this._epoch = (this._epoch || 0) + 1;
    const next = identity();
    if (!this._identity || !next || this._identity.token !== next.token || this._identity.userID !== next.userID) {
      this._intentTaskNo = '';
      this.setData({ hasSnapshot: false, title: '', userPrompt: '', answerChunks: [], artifacts: [], artifactsTruncated: false, attachments: [], sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        draft: '', draftCount: 0, historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false });
    }
    this._identity = next; this._taskNo = String(options && options.task_no || '');
    this._conversationID = String(options && options.conversation_id || '');
    this._restoredKey = ''; this._pending = null; this._snapshot = null;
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
      this.stopWork(); this._identity = account; this._pending = null; this._restoredKey = ''; this._snapshot = null; this._intentTaskNo = '';
      this.setData({ hasSnapshot: false, title: '', artifacts: [], artifactsTruncated: false, attachments: [], answerChunks: [], userPrompt: '', draft: '', sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false });
      this._visible = true; this.openInitial(); return;
    }
    if (!this._visible) { this._visible = true; this._restoredKey = ''; this.openInitial(); }
  },
  onHide() {
    // Opening a native PDF can hide this page before its success callback.
    if (!this.sameAccount(this._identity)) this.releasePreview();
    this._visible = false; this.stopWork();
  },
  onUnload() { this.releasePreview(); this._destroyed = true; this.onHide(); },
  sameAccount(account) { const now = identity(); return !!account && !!now && account.token === now.token && account.userID === now.userID; },
  current(epoch) { return !this._destroyed && this._visible && this.sameAccount(this._identity) && (epoch === undefined || epoch === this._epoch); },
  stopWork() {
    this.closeMaterials();
    this.resetMaterialVersions();
    this._epoch = (this._epoch || 0) + 1; this._historyEpoch = (this._historyEpoch || 0) + 1;
    if (this._watch) this._watch.stop(); this._watch = null;
    if (this._download) this._download.close(); this._download = null;
    this._submitting = false;
    this.setData({ submitting: false, cancelling: false, imageQuote: null, approving: false, historyLoading: false, downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false });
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
  startRun(taskNo) {
    if (!RUN.test(taskNo) || !this.current()) return;
    const preserveIntent = this._intentTaskNo === taskNo;
    this._intentTaskNo = taskNo; this._preserveIntent = preserveIntent;
    this.stopWork(); this._visible = true; this._taskNo = taskNo;
    const epoch = this._epoch;
    this._snapshot = null; this._previewRefreshes = new Set(); this._restoredKey = '';
    if (!preserveIntent) { this._modelChosen = false; this._chosenModelCode = ''; }
    this.setData({ loading: true, error: '', hasSnapshot: false, answerChunks: [], answerExpanded: false, artifacts: [], artifactsTruncated: false, attachments: [], steps: [],
      sourceArtifact: null, intentSummary: '', intentNotice: '', historyOpen: false, taskError: '', submitError: '' });
    if (!preserveIntent) this.setData({ selectedSource: null, selectedAttachmentIDs: [], intentAttachments: [], draft: '', draftCount: 0 });
    this._download = createAgentDownload({ isCurrent: () => this.current(epoch), onState: patch => this.setData(patch), onSaved: () => wx.showToast({ title: '原图已保存', icon: 'success' }) });
    this._watch = watchRun({ taskNo, isCurrent: () => this.current(epoch),
      onSnapshot: snapshot => { if (this.current(epoch)) this.applySnapshot(snapshot); },
      onEvent: frame => this.current(epoch) ? this.applyEvent(frame) : false,
      onConnection: state => { if (this.current(epoch)) this.setData({ connection: state, connectionText: ({ reconnecting: '连接中断，正在恢复任务状态', polling: '正在自动刷新任务状态', loading: '正在读取任务' })[state] || '' }); },
      onError: error => {
        if (!this.current(epoch)) return;
        if (error.recoverable) this.setData({ loading: false, error: error.message || '网络暂时不可用，正在恢复任务状态' });
        else this.setData({ loading: false, error: error.message || '暂时无法读取任务', hasSnapshot: false, artifacts: [], artifactsTruncated: false, answerChunks: [], attachments: [], userPrompt: '', intentSummary: '', intentNotice: '' });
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
      this.setData({ models, modelLabels: models.map(item => item.display_name), modelError: models.length ? '' : '暂无可用模型，历史结果仍可查看' });
      this.chooseModel();
    } catch (_) { if (this.current(epoch)) { this.setData({ modelError: '模型列表暂不可用，请重试', models: [], modelLabels: [] }); this.chooseModel(); } }
  },
  chooseModel() {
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
    if (!snapshot || snapshot.task_no !== this._taskNo || !CONV.test(snapshot.conversation_id) || !labels[snapshot.status]
      || (this._conversationID && snapshot.conversation_id !== this._conversationID) || !snapshot.user_message || !snapshot.assistant_message
      || !Array.isArray(snapshot.attachments) || snapshot.attachments.length > 5 || !Array.isArray(snapshot.artifacts) || !Array.isArray(snapshot.steps) || snapshot.steps.length > 16
      || typeof snapshot.assistant_message.content_text !== 'string' || textBytes(snapshot.assistant_message.content_text) > 256 * 1024) {
      this.setData({ loading: false, error: '任务数据暂不可读取，请重试' }); if (this._watch) this._watch.stop(); this._watch = null; return;
    }
    const first = !this._snapshot;
    this._snapshot = snapshot; this._conversationID = snapshot.conversation_id;
    void this.probeMaterialVersions();
    const attachments = (snapshot.attachments || []).map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, file_kind: item.file_kind, file_size: item.file_size,
      preview_url: validURL(item.preview_url) ? item.preview_url : '', preview_unavailable: item.preview_unavailable }));
    const artifactsTruncated = snapshot.artifacts_truncated === true || snapshot.artifacts.length > ARTIFACT_WINDOW;
    const artifacts = snapshot.artifacts.slice(0, ARTIFACT_WINDOW).map(item => this.artifactView(item));
    const intent = intentView(snapshot.intent, snapshot.status);
    const imageQuote = pendingQuote(snapshot);
    this.setData({ loading: false, error: '', hasSnapshot: true, title: snapshot.title, status: snapshot.status, imageQuote, statusLabel: imageQuote ? '待确认绘图' : intent.statusLabel || labels[snapshot.status], createdAt: formatNoteTime(snapshot.created_at),
      intentSummary: intent.summary, intentNotice: intent.notice,
      userPrompt: snapshot.user_message.content_text || '', attachments, artifacts, artifactsTruncated, sourceArtifact: snapshot.source_artifact ? this.artifactView(snapshot.source_artifact) : null,
      steps: (snapshot.steps || []).map(item => ({ step_code: item.step_code, step_name: item.step_name, status: item.status, progress: item.progress,
        status_label: ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过' })[item.status] || '待确认' })),
      taskError: imageQuote ? '' : snapshot.error_message || '', canContinue: terminal(snapshot.status), canRetry: snapshot.status === 'failed' && snapshot.retryable === true,
      canCancel: !terminal(snapshot.status) && !snapshot.cancel_requested && snapshot.status !== 'cancel_requested',
      usageText: snapshot.usage && snapshot.usage.unknown ? '部分模型用量待确认' : '',
    });
    // Always replace even at the same last_event_id: usage and signed previews
    // may change without a new persistent event.
    this.renderAnswer();
    if (first && !this._preserveIntent) this.setData({ selectedAttachmentIDs: attachments.map(item => item.attachment_id) });
    if (this.data.selectedSource) {
      const fresh = artifacts.find(item => item.artifact_id === this.data.selectedSource.artifact_id);
      if (fresh) this.setData({ selectedSource: fresh });
    }
    this.restorePending(); this.renderIntentAttachments(); this.chooseModel();
  },
  artifactView(item) { return { artifact_id: item.artifact_id, parent_artifact_id: item.parent_artifact_id || '', task_no: item.task_no, child_task_no: item.child_task_no,
    download_image_index: item.download_image_index, version_no: item.version_no, title: item.title, description: item.description || '',
    preview_url: validURL(item.preview_url) ? item.preview_url : '', thumbnail_url: validURL(item.thumbnail_url) ? item.thumbnail_url : '', preview_unavailable: item.preview_unavailable }; },
  renderAnswer() {
    const text = this._snapshot && this._snapshot.assistant_message.content_text || '';
    const parts = chunks(text);
    this.setData({ answerChunks: (this.data.answerExpanded ? parts : parts.slice(0, 6)).map((text, index) => ({ key: String(index), text })), answerHasMore: !this.data.answerExpanded && parts.length > 6, hasAnswer: !!text });
  },
  expandAnswer() { this.setData({ answerExpanded: true }); this.renderAnswer(); },
  copyAnswer() { if (this.current() && this._snapshot) wx.setClipboardData({ data: this._snapshot.assistant_message.content_text || '' }); },
  applyEvent(frame) {
    if (!this._snapshot || !frame || !frame.data) return false;
    const data = frame.data;
    if (frame.event === 'message.delta') {
      if (data.task_no !== this._taskNo || typeof data.delta !== 'string') return false;
      const text = this._snapshot.assistant_message.content_text + data.delta;
      if (textBytes(text) > 256 * 1024) return false;
      this._snapshot.assistant_message.content_text = text; this.renderAnswer(); return true;
    }
    if (frame.event === 'run.status') {
      if (data.task_no !== this._taskNo || !labels[data.status] || terminal(data.status) || data.status === 'retry_waiting' || this.data.imageQuote) return false;
      this._snapshot.status = data.status;
      this.setData({ status: data.status, statusLabel: labels[data.status], canContinue: false, canRetry: false,
        canCancel: this.data.canCancel && data.status !== 'cancel_requested' }); return true;
    }
    if (frame.event === 'step.updated') {
      const index = this.data.steps.findIndex(item => item.step_code === data.step);
      const label = ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过' })[data.status];
      if (index < 0 || !label) return false;
      const steps = this.data.steps.map((item, i) => i === index ? Object.assign({}, item, { status: data.status, status_label: label, progress: data.progress }) : item);
      this.setData({ steps }); return true;
    }
    // Tools, new artifacts and terminal events need the complete signed view.
    return false;
  },
  refreshTask() { if (this._watch) this._watch.refresh(); else this.openInitial(); },
  onPullDownRefresh() { this.refreshTask(); wx.stopPullDownRefresh(); },
  retryModels() { if (this.current()) this.loadModels(this._epoch); },
  onModelChange(event) { if (this.data.pendingSubmission || this.data.submitting) return; const index = Number(event.detail.value); if (Number.isInteger(index) && this.data.models[index]) { this._modelChosen = true; this._chosenModelCode = this.data.models[index].model_code; this.setData({ modelIndex: index, modelLabel: this.data.models[index].display_name }); } },
  onDraftInput(event) { if (!this.data.pendingSubmission && !this.data.submitting) { const text = String(event.detail.value || ''); this.setData({ draft: text, draftCount: Array.from(text).length }); } },
  renderIntentAttachments() { this.setData({ intentAttachments: this.data.attachments.map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, selected: this.data.selectedAttachmentIDs.includes(item.attachment_id) })) }); },
  toggleAttachment(event) {
    if (this.data.pendingSubmission || this.data.submitting) return;
    const id = event.currentTarget.dataset.id;
    if (!this.data.attachments.some(item => item.attachment_id === id)) return;
    const selected = new Set(this.data.selectedAttachmentIDs);
    if (selected.has(id)) selected.delete(id); else selected.add(id);
    this.setData({ selectedAttachmentIDs: this.data.attachments.filter(item => selected.has(item.attachment_id)).map(item => item.attachment_id) }); this.renderIntentAttachments();
  },
  selectSource(event) {
    if (!this.data.canContinue || this.data.pendingSubmission || this.data.submitting) return;
    const artifact = this.data.artifacts.find(item => item.artifact_id === event.currentTarget.dataset.id);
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
    const source = [...this.data.artifacts, this.data.sourceArtifact].find(item => item && item.artifact_id === saved.body.source_artifact_id);
    this.setData({ pendingSubmission: true, pendingReceipt: !!saved.receipt, pendingBlocked: false, draft: saved.body.prompt, draftCount: Array.from(saved.body.prompt).length,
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
  async submit() {
    if (!this.current() || this._submitting || this.data.pendingBlocked) return;
    if (this._pending && this._pending.receipt) { this.openPendingTask(); return; }
    if (!this._pending) {
      const prompt = this.data.draft.trim(), model = this.data.models[this.data.modelIndex];
      if (!this.data.canContinue || !this._snapshot) return;
      if (!prompt || Array.from(prompt).length > 2000 || textBytes(prompt) > 8192 || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(prompt)) { this.setData({ submitError: '请输入不超过2000字的修改需求' }); return; }
      if (!model) { this.setData({ submitError: '请先重新加载可用模型' }); return; }
      const body = { client_request_id: api.newClientRequestID(), conversation_id: this._conversationID, prompt,
        attachment_ids: this.data.selectedAttachmentIDs.slice(), model_code: model.model_code, source_artifact_id: this.data.selectedSource ? this.data.selectedSource.artifact_id : '' };
      const pending = { version: 1, userID: this._identity.userID, body };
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
        if (removed && this._pending === pending) this._pending = null;
        if (this.current(epoch)) this.setData({ pendingSubmission: !removed, pendingBlocked: !removed, submitError: removed ? (error.message || '任务未能提交，请检查后重试') : '未能更新提交记录，请稍后重新进入' });
      } else if (this.current(epoch)) this.setData({ submitError: '提交结果待确认，请使用下方按钮确认原请求', pendingSubmission: true });
    } finally { if (this.current(epoch)) { this._submitting = false; this.setData({ submitting: false }); } }
  },
  openPendingTask() {
    const pending = this._pending;
    if (!this.current() || !pending || !pending.receipt) return;
    const key = this.pendingKey(), account = this._identity, epoch = this._epoch;
    wx.redirectTo({ url: '/pages/agentdetail/agentdetail?task_no=' + pending.receipt.task_no + '&conversation_id=' + pending.receipt.conversation_id,
      success: () => { if (this.sameAccount(account)) this.clearPending(pending, key); },
      fail: () => { if (this.current(epoch)) this.setData({ submitting: false, pendingReceipt: true, submitError: '任务已提交，页面打开失败，请点击下方按钮重试查看' }); },
    });
  },
  retryRun() {
    if (!this.current() || !this.data.canRetry || this.data.pendingSubmission || !this._snapshot) return;
    this.setData({ draft: this._snapshot.user_message.content_text || '', draftCount: Array.from(this._snapshot.user_message.content_text || '').length,
      selectedAttachmentIDs: this.data.attachments.map(item => item.attachment_id), selectedSource: this.data.sourceArtifact });
    this.renderIntentAttachments(); this.submit();
  },
  async confirmImages(event) {
    const quote = pendingQuote(this._snapshot);
    if (!this.current() || !this.data.hasSnapshot || this.data.approving || this.data.cancelling || !quote || !this.data.imageQuote
      || this._snapshot.task_no !== this._taskNo || !event || event.currentTarget.dataset.quote !== quote.quote_id || quote.quote_id !== this.data.imageQuote.quote_id) return;
    const epoch = this._epoch;
    this.setData({ approving: true });
    try {
      await api.confirmImages(this._taskNo, quote);
      if (this.current(epoch)) this.setData({ imageQuote: null, statusLabel: '已确认，正在准备绘图' });
    } catch (error) {
      if (this.current(epoch)) wx.showToast({ title: error.message || '请刷新任务确认结果', icon: 'none' });
    } finally {
      if (this.current(epoch)) { this.setData({ approving: false }); this.refreshTask(); }
    }
  },
  async cancelRun() {
    if (!this.current() || !this.data.canCancel || this.data.cancelling || this.data.approving) return;
    const epoch = this._epoch; this.setData({ cancelling: true });
    try { await api.cancelRun(this._taskNo); if (this.current(epoch)) this.refreshTask(); }
    catch (error) { if (this.current(epoch)) this.setData({ error: error.message || '取消请求未能确认，请刷新任务状态' }); }
    finally { if (this.current(epoch)) this.setData({ cancelling: false }); }
  },
  previewArtifact(event) {
    const id = event.currentTarget.dataset.id;
    const item = [...this.data.artifacts, this.data.sourceArtifact].find(value => value && value.artifact_id === id);
    if (item && item.preview_url && this.current()) wx.previewImage({ current: item.preview_url, urls: [item.preview_url] });
  },
  previewAttachment(event) { const item = this.data.attachments.find(value => value.attachment_id === event.currentTarget.dataset.id); if (item && item.file_kind === 'image' && item.preview_url && this.current()) wx.previewImage({ current: item.preview_url, urls: [item.preview_url] }); },
  previewFailed(event) {
    const id = String(event.currentTarget.dataset.id || '');
    if (!this.current() || !id || this._previewRefreshes.has(id)) return;
    this._previewRefreshes.add(id); this.refreshTask();
  },
  saveOriginal(event) { const item = this.data.artifacts.find(value => value.artifact_id === event.currentTarget.dataset.id); if (item && this._download) return this._download.save(item); },
  authorizeDownload(event) { if (this._download) return this._download.authorizePhone(event.detail && event.detail.code || ''); },
  closeDownloadAuth() { if (this._download) this._download.close(); },
  goHistory() { if (this.current()) wx.navigateTo({ url: '/pages/agenthistory/agenthistory' }); },
  viewSource() { if (this.data.sourceArtifact && RUN.test(this.data.sourceArtifact.task_no)) this.startRun(this.data.sourceArtifact.task_no); },
  // This is an ephemeral checklist, not a Run. Do not cache source URLs,
  // labels or a previous check, and never feed these rows into the composer.
  openMaterials() {
    if (!this.current() || !this._snapshot || !this.data.canContinue || this.data.materialOpen) return;
    this._materialRuns = new Map(); this._materialSources = [null]; this._materialCursor = ''; this._materialSeq = 0;
    this._materialEpoch = (this._materialEpoch || 0) + 1;
    this.setData({ materialOpen: true, materialHasMore: true, materialNames: ['暂不选择图片'], materialSlots: [] });
    this.appendMaterials(this.data.attachments, this.data.artifacts, [this._snapshot],
      [{ role: 'user', task_no: this._taskNo, content_text: this.data.userPrompt }]);
    this.addFloorMaterial();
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
      if (typeof value !== 'string' || !value.trim() || Array.from(value).length > 240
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
    this.setMaterials(this.data.materialSlots.map(row => row.id === e.currentTarget.dataset.id ? { ...row, selected } : row));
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
      this.setData({ materialCanPreview: !!this._materialReview, materialSlots: rows.map((row, i) => ({ ...row, result: statusText[result.slots[i].status],
          note: (this._materialReview && this._materialSources[row.selected] || {}).note || '' })),
        materialSummary: '图片可用 ' + ready + ' / ' + rows.length + (result.complete ? '，请自行确认内容对应' : '，请检查标出的项目') });
    } catch (err) {
      if (this.current() && epoch === this._materialEpoch) this.setData({ materialSummary: err && err.statusCode === 429 ? '正在核对资料，请稍后再试' : '核对未完成，请稍后重试' });
    } finally { if (this.current() && epoch === this._materialEpoch) this.setData({ materialBusy: false }); }
  },
  openRunHistory() { if (!this.current() || !this._snapshot) return; this.setData({ historyOpen: true }); this.loadRunHistory(true); },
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
        return { task_no: run.task_no, title: run.title, status_label: pendingQuote(run) ? '待确认绘图' : intent.statusLabel || labels[run.status] || '状态待确认', created_at: formatNoteTime(run.created_at),
          prompt: Array.from(message && message.content_text || '').slice(0, 120).join(''), selected: run.task_no === this._taskNo };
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
  selectHistoryRun(event) { const row = this.data.historyRuns.find(item => item.task_no === event.currentTarget.dataset.task); if (row) this.startRun(row.task_no); },
  noop() {},
});
export {};
