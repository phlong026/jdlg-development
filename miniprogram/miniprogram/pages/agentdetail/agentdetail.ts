// @ts-nocheck
'use strict';
const api = require('../../utils/agent-api');
const { watchRun } = require('../../utils/agent-stream');
const { createAgentDownload } = require('../../utils/agent-download');
const { createAgentDocumentViewer } = require('../../utils/agent-document');
const { formatNoteTime } = require('../../utils/note-time');
const { renderMarkdown, markdownToPlain } = require('../../utils/agent-markdown');
const RUN = /^run_[0-9a-f]{32}$/, CONV = /^conv_[0-9a-f]{32}$/, ART = /^art_[0-9a-f]{32}$/, ATT = /^att_[0-9a-f]{32}$/, DOC = /^doc_[0-9a-f]{32}$/;
const labels = { queued: '等待执行', validating: '正在校验资料', preparing_files: '正在读取资料', understanding: '正在理解需求', waiting_tool: '正在准备工具', executing_tool: '正在使用工具', waiting_child_task: '正在等待处理结果', finalizing: '正在整理结果', retry_waiting: '稍后继续处理', cancel_requested: '正在取消', completed: '已完成', failed: '任务未完成', cancelled: '已取消' };
const terminal = status => ['completed', 'failed', 'cancelled'].includes(status);
function workMark(status, intent) {
  if (status === 'failed') return '!';
  if (status === 'cancelled') return '–';
  if (status !== 'completed') return '●';
  return intent && intent.decision === 'clarify' ? '?' : '✓';
}
const validURL = value => typeof value === 'string' && /^https:\/\//.test(value) && value.length <= 8192;
const copy = value => JSON.parse(JSON.stringify(value));
function textBytes(value) { try { return encodeURIComponent(value).replace(/%[A-F0-9]{2}|./g, 'x').length; } catch (_) { return Infinity; } }
function intentView(value, status) {
  const empty = { summary: '', notice: '', statusLabel: '', isArchitecture: false, textReply: false };
  if (!value || typeof value !== 'object' || Array.isArray(value) || value.version !== 1
    || !value.plan || typeof value.plan !== 'object' || Array.isArray(value.plan)) return empty;
  const plan = value.plan;
  if (![value.decision, plan.action, plan.workflow, plan.scope].every(item => typeof item === 'string')) return empty;
  // Old plans did not record a domain. Only the dedicated workflows establish it unambiguously.
  const multiTurn = ['floorplan_color', 'room_render', 'design_document'].includes(plan.workflow);
  const isArchitecture = plan.domain === 'architecture' || multiTurn;
  const actions = { analyze: '分析需求', generate: '生成', revise: '修改', clarify: '补充信息' };
  const workflows = { general: isArchitecture ? '建筑设计' : '', image: isArchitecture ? '建筑效果图' : '图片', floorplan_color: '彩色平面图', room_render: '室内效果图', design_document: '设计方案册', unknown: '待明确需求' };
  const scopes = { single: '单项', selected: '指定范围', all: plan.workflow === 'floorplan_color' ? '全部平面图' : plan.workflow === 'room_render' ? '全部房间' : '全部内容', unspecified: '' };
  const outcomes = { answer: '已回复', execute: multiTurn ? '本轮结束' : '', clarify: '待补充', unsupported: '暂不支持' };
  if ([actions[plan.action], workflows[plan.workflow], scopes[plan.scope], outcomes[value.decision]].some(item => typeof item !== 'string')) return empty;
  // Build display copy from known values only. Model text, IDs and internal
  // metadata never become UI labels or implicitly select a revision source.
  const parts = [plan.analysis_only === true ? '仅分析' : actions[plan.action], workflows[plan.workflow]];
  if (scopes[plan.scope]) parts.push(scopes[plan.scope]);
  if (plan.preserve_structure === true) parts.push('保留结构');
  if (plan.reuse_style === true) parts.push('沿用风格');
  if (plan.expected_output === 'pdf') parts.push('PDF文档');
  return { summary: workflows[plan.workflow] ? parts.join(' · ') : '', isArchitecture,
    hideDocuments: plan.workflow !== 'design_document' || value.decision !== 'execute',
    generalImage: plan.workflow === 'image' && plan.domain === 'general',
    textReply: value.decision === 'answer' && plan.workflow === 'general' && plan.expected_output === 'text',
    notice: value.decision === 'clarify' ? '需要补充信息，请查看助手回复。' : value.decision === 'unsupported' ? '当前暂不支持自动完成这类任务，请查看助手回复。' : '',
    statusLabel: status === 'completed' || (status === 'failed' && value.decision === 'unsupported') ? outcomes[value.decision] : '' };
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
  data: {
    loading: true, error: '', hasSnapshot: false, title: '', status: '', statusLabel: '', connection: 'loading', connectionText: '',
    createdAt: '', userPrompt: '', attachments: [], steps: [], artifacts: [], documents: [], sourceArtifact: null, intentSummary: '', intentNotice: '',
    answerChunks: [], answerExpanded: false, answerHasMore: false, hasAnswer: false, answerHtml: '', answerPlain: '', usageText: '', taskError: '',
    turns: [], turnWorkOpen: {}, stepsOpen: true, expandedSteps: {}, stepsDone: 0, progressPercent: 0, currentStepLabel: '',
    compactReply: false, isArchitecture: false, workMark: '',
    canContinue: false, canRetry: false, canCancel: false, cancelling: false,
    models: [], modelLabels: [], modelIndex: 0, modelError: '', modelLabel: '加载模型中',
    draft: '', draftCount: 0, draftFocus: false, selectedAttachmentIDs: [], intentAttachments: [], selectedSource: null,
    submitting: false, pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, submitError: '',
    historyOpen: false, historyLoading: false, historyError: '', historyRuns: [], historyHasMore: false, historyWindowed: false,
    downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false, downloadError: '',
    documentBusy: false, documentAuthOpen: false, documentError: '',
    projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false,
  },
  onLoad(options) {
    this._destroyed = false; this._visible = true; this._epoch = (this._epoch || 0) + 1;
    const next = identity();
    if (!this._identity || !next || this._identity.token !== next.token || this._identity.userID !== next.userID) {
      this._intentTaskNo = '';
      this.setData({ hasSnapshot: false, title: '', userPrompt: '', answerChunks: [], artifacts: [], documents: [], attachments: [], sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        draft: '', draftCount: 0, historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', projectMemoryError: '' });
    }
    this._identity = next; this._taskNo = String(options && options.task_no || '');
    this._conversationID = String(options && options.conversation_id || '');
    this._restoredKey = ''; this._pending = null; this._snapshot = null;
    this.resetProjectMemory();
    this.openInitial();
  },
  onShow() {
    const account = identity();
    if (!this._identity || !account || account.token !== this._identity.token || account.userID !== this._identity.userID) {
      this.stopWork(); this._identity = account; this._pending = null; this._restoredKey = ''; this._snapshot = null; this._intentTaskNo = '';
      this.setData({ hasSnapshot: false, title: '', artifacts: [], documents: [], attachments: [], answerChunks: [], userPrompt: '', draft: '', sourceArtifact: null, intentSummary: '', intentNotice: '', selectedSource: null,
        historyRuns: [], selectedAttachmentIDs: [], intentAttachments: [], pendingSubmission: false, pendingReceipt: false, pendingBlocked: false, projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', projectMemoryError: '' });
      this._visible = true; this.resetProjectMemory(); this.openInitial(); return;
    }
    if (!this._visible) { this._visible = true; this._restoredKey = ''; this.resetProjectMemory(); this.openInitial(); }
  },
  onHide() { this._visible = false; this.stopWork(); this.resetProjectMemory(); },
  onUnload() { this._destroyed = true; this.onHide(); },
  sameAccount(account) { const now = identity(); return !!account && !!now && account.token === now.token && account.userID === now.userID; },
  current(epoch) { return !this._destroyed && this._visible && this.sameAccount(this._identity) && (epoch === undefined || epoch === this._epoch); },
  resetProjectMemory() {
    this._projectMemoryCycle = (this._projectMemoryCycle || 0) + 1;
    this._projectMemoryRequest = (this._projectMemoryRequest || 0) + 1;
    this._projectMemoryLoadedKey = '';
    this.setData({ projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false });
  },
  hideProjectMemory() { this.setData({ projectMemoryLoading: false, projectMemoryError: '', projectMemory: null, projectPreferences: [], preferenceDraft: '', preferenceEditingKey: '', preferenceSaving: false }); },
  projectMemoryKey(account, conversationID) { return account.userID + ':' + account.token + ':' + conversationID + ':' + (this._projectMemoryCycle || 0); },
  projectMemoryCurrent(epoch, account, conversationID, key, request) {
    return this.current(epoch) && this.sameAccount(account) && this._conversationID === conversationID && this._projectMemoryLoadedKey === key && this._projectMemoryRequest === request;
  },
  stopWork() {
    this._epoch = (this._epoch || 0) + 1; this._historyEpoch = (this._historyEpoch || 0) + 1;
    if (this._watch) this._watch.stop(); this._watch = null;
    if (this._download) this._download.close(); this._download = null; if (this._document) this._document.close(); this._document = null;
    this._submitting = false;
    this.setData({ submitting: false, cancelling: false, historyLoading: false, downloadBusy: false, downloadAuthOpen: false, downloadVerifying: false });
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
    this._snapshot = null; this._previewRefreshes = new Set(); this._previewRequests = new Map(); this._previewFailures = new Map(); this._restoredKey = '';
    if (!preserveIntent) { this._modelChosen = false; this._chosenModelCode = ''; }
    this.setData({ loading: true, error: '', hasSnapshot: false, answerChunks: [], answerExpanded: false, artifacts: [], documents: [], attachments: [], steps: [],
      sourceArtifact: null, intentSummary: '', intentNotice: '', historyOpen: false, taskError: '', submitError: '' });
    if (!preserveIntent) this.setData({ selectedSource: null, selectedAttachmentIDs: [], intentAttachments: [], draft: '', draftCount: 0 });
    this._download = createAgentDownload({ isCurrent: () => this.current(epoch), onState: patch => this.setData(patch), onSaved: () => wx.showToast({ title: '原图已保存', icon: 'success' }) });
    this._document = createAgentDocumentViewer({ isCurrent: () => this.current(epoch), onState: patch => this.setData(patch) });
    this._watch = watchRun({ taskNo, isCurrent: () => this.current(epoch),
      onSnapshot: snapshot => { if (this.current(epoch)) this.applySnapshot(snapshot); },
      onEvent: frame => this.current(epoch) ? this.applyEvent(frame) : false,
      onConnection: state => { if (this.current(epoch)) this.setData({ connection: state, connectionText: ({ reconnecting: '连接中断，正在恢复任务状态', polling: '正在自动刷新任务状态', loading: '正在读取任务' })[state] || '' }); },
      onError: error => {
        if (!this.current(epoch)) return;
        if (error.recoverable) this.setData({ loading: false, error: error.message || '网络暂时不可用，正在恢复任务状态' });
        else this.setData({ loading: false, error: error.message || '暂时无法读取任务', hasSnapshot: false, artifacts: [], answerChunks: [], attachments: [], userPrompt: '', intentSummary: '', intentNotice: '' });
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
      || !Array.isArray(snapshot.attachments) || snapshot.attachments.length > 5 || !Array.isArray(snapshot.artifacts) || snapshot.artifacts.length > 3 || (snapshot.documents !== undefined && (!Array.isArray(snapshot.documents) || snapshot.documents.length > 6)) || !Array.isArray(snapshot.steps) || snapshot.steps.length > 16
      || typeof snapshot.assistant_message.content_text !== 'string' || textBytes(snapshot.assistant_message.content_text) > 256 * 1024) {
      this.setData({ loading: false, error: '任务数据暂不可读取，请重试' }); if (this._watch) this._watch.stop(); this._watch = null; return;
    }
    const first = !this._snapshot;
    this._snapshot = snapshot; this._conversationID = snapshot.conversation_id;
    const attachments = (snapshot.attachments || []).map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, file_kind: item.file_kind, file_size: item.file_size,
      preview_url: validURL(item.preview_url) ? item.preview_url : '', preview_unavailable: item.preview_unavailable }));
    const intent = intentView(snapshot.intent, snapshot.status);
    const artifacts = (snapshot.artifacts || []).map(item => this.artifactView(item, intent.generalImage));
    const awaitingIntent = !snapshot.intent && ['queued', 'validating', 'preparing_files', 'understanding'].includes(snapshot.status);
    // getRun also includes recent PDFs from other turns. Keep legacy publications
    // readable, but do not present them as results of a new or unrelated task.
    const documents = (awaitingIntent || intent.hideDocuments ? [] : snapshot.documents || []).filter(item => item && DOC.test(item.document_no)).map(item => ({
      document_no: item.document_no, version_no: item.version_no, title: typeof item.title === 'string' && item.title.length <= 128 ? item.title : '设计方案',
      cover_url: validURL(item.cover_url) ? item.cover_url : '', cover_unavailable: item.cover_unavailable === true,
    }));
    const stepView = this.stepViews(snapshot.steps, intent.isArchitecture);
    const compactReply = (awaitingIntent || intent.textReply) && !stepView.steps.some(step => step.isTool) && !artifacts.length && !documents.length
      && !snapshot.error_message && snapshot.status !== 'failed' && snapshot.status !== 'cancelled';
    this.setData({ loading: false, error: '', hasSnapshot: true, title: snapshot.title, status: snapshot.status, statusLabel: intent.statusLabel || labels[snapshot.status], createdAt: formatNoteTime(snapshot.created_at),
      intentSummary: intent.summary, intentNotice: intent.notice, compactReply, isArchitecture: intent.isArchitecture, workMark: workMark(snapshot.status, snapshot.intent),
      userPrompt: snapshot.user_message.content_text || '', attachments, artifacts, documents, sourceArtifact: snapshot.source_artifact ? this.artifactView(snapshot.source_artifact, intent.generalImage) : null,
      steps: stepView.steps, stepsDone: stepView.done, progressPercent: stepView.percent, currentStepLabel: terminal(snapshot.status) ? '' : stepView.current,
      taskError: snapshot.error_message || '', canContinue: terminal(snapshot.status), canRetry: snapshot.status === 'failed' && snapshot.retryable === true,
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
    this.loadProjectMemory(this._epoch);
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
      this.setData({ projectMemoryLoading: false, projectMemory: { project_id: projectID, project_name: context.project && context.project.name || '当前项目' }, projectPreferences: preferences });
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
  stepViews(steps, isArchitecture) {
    const list = (steps || []).map(item => {
      const status = item.status;
      const name = item.tool_name === 'generate_image' && !isArchitecture ? '生成图片' : item.step_name;
      return { step_code: item.step_code, step_name: name, status, progress: item.progress,
        status_label: ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过' })[status] || '待确认',
        durationText: this.stepDuration(item.started_at, item.completed_at, status),
        detail: typeof item.tool_result_summary === 'string' ? item.tool_result_summary : '',
        isTool: typeof item.tool_name === 'string' && !!item.tool_name };
    });
    const done = list.filter(item => item.status === 'completed' || item.status === 'skipped').length;
    const running = list.find(item => item.status === 'running');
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
  toggleTurnWork(event) {
    const index = Number(event.currentTarget.dataset.turn);
    if (!Number.isInteger(index) || index < 0) return;
    const turnWorkOpen = Object.assign({}, this.data.turnWorkOpen);
    turnWorkOpen[index] = !turnWorkOpen[index];
    this.setData({ turnWorkOpen });
  },
  // One tap on a result opens the actions that used to need a full card.
  openArtifact(event) {
    const id = event.currentTarget.dataset.id;
    const item = this.data.artifacts.find(value => value && value.artifact_id === id);
    if (!item || !this.current()) return;
    const taskNo = this._taskNo, epoch = this._epoch;
    const actions = [];
    actions.push('查看大图');
    actions.push('保存原图');
    if (this.data.canContinue && !this.data.pendingSubmission && !this.data.submitting) actions.push('基于此图修改');
    wx.showActionSheet({ itemList: actions, success: result => {
      if (!this.current(epoch) || this._taskNo !== taskNo) return;
      const label = actions[result.tapIndex];
      if (label === '查看大图') this.previewArtifactURL(taskNo, item.artifact_id, item.preview_url);
      else if (label === '保存原图') this.saveOriginal({ currentTarget: { dataset: { id } } });
      else if (label === '基于此图修改') this.selectSource({ currentTarget: { dataset: { id } } });
    } });
  },
  toggleSteps() { this.setData({ stepsOpen: !this.data.stepsOpen }); },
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
      answerHtml: this.data.answerHtml, answerPlain: this.data.answerPlain, compactReply: this.data.compactReply,
      intentSummary: this.data.intentSummary, workMark: this.data.workMark,
      steps, stepCount: steps.length, durationText: this.totalDuration(snap.started_at, snap.completed_at),
      attachments: this.data.attachments.map(item => ({ attachment_id: item.attachment_id, file_name: item.file_name, file_kind: item.file_kind })),
      artifacts: this.data.artifacts.map(item => ({ artifact_id: item.artifact_id, title: item.title, version_no: item.version_no,
        thumbnail_url: item.thumbnail_url || item.preview_url, preview_url: item.preview_url })),
      documents: this.data.documents.map(item => ({ document_no: item.document_no, task_no: this._taskNo, title: item.title, version_no: item.version_no, cover_url: item.cover_url })),
    };
    this.setData({ turns: this.data.turns.concat([turn]).slice(-4) });
  },
  artifactView(item, generalImage) { return { artifact_id: item.artifact_id, parent_artifact_id: item.parent_artifact_id || '', task_no: item.task_no, child_task_no: item.child_task_no,
    download_image_index: item.download_image_index, version_no: item.version_no,
    title: generalImage && item.title === '设计效果图' ? '生成图片' : item.title, description: item.description || '',
    preview_url: validURL(item.preview_url) ? item.preview_url : '', thumbnail_url: validURL(item.thumbnail_url) ? item.thumbnail_url : '', preview_unavailable: item.preview_unavailable }; },
  renderAnswer() {
    const text = this._snapshot && this._snapshot.assistant_message.content_text || '';
    // Markdown is rendered whole: splitting it into chunks would break tables
    // and lists that span a chunk boundary. Collapsing happens in CSS.
    this.setData({ answerHtml: renderMarkdown(text), answerPlain: markdownToPlain(text),
      answerHasMore: !this.data.answerExpanded && Array.from(text).length > 420, hasAnswer: !!text.trim() });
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
      if (data.task_no !== this._taskNo || !labels[data.status] || terminal(data.status)) return false;
      this._snapshot.status = data.status;
      const currentStepLabel = terminal(data.status) ? '' : this.data.currentStepLabel;
      this.setData({ status: data.status, statusLabel: labels[data.status], workMark: workMark(data.status), currentStepLabel, canContinue: false, canRetry: false,
        canCancel: this.data.canCancel && data.status !== 'cancel_requested' }); return true;
    }
    if (frame.event === 'step.updated') {
      const index = this.data.steps.findIndex(item => item.step_code === data.step);
      const label = ({ pending: '待处理', running: '处理中', completed: '已完成', failed: '未完成', skipped: '已跳过' })[data.status];
      if (index < 0 || !label) return false;
      const steps = this.data.steps.map((item, i) => i === index ? Object.assign({}, item, { status: data.status, status_label: label, progress: data.progress }) : item);
      const view = this.stepViews(steps);
      this.setData({ steps, stepsDone: view.done, progressPercent: view.percent, currentStepLabel: view.current }); return true;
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
    if (!this.current() || !this.data.canRetry || this.data.pendingSubmission || !this._snapshot) return;
    this.setData({ draft: this._snapshot.user_message.content_text || '', draftCount: Array.from(this._snapshot.user_message.content_text || '').length,
      selectedAttachmentIDs: this.data.attachments.map(item => item.attachment_id), selectedSource: this.data.sourceArtifact });
    this.renderIntentAttachments(); this.submit();
  },
  async cancelRun() {
    if (!this.current() || !this.data.canCancel || this.data.cancelling) return;
    const epoch = this._epoch; this.setData({ cancelling: true });
    try { await api.cancelRun(this._taskNo); if (this.current(epoch)) this.refreshTask(); }
    catch (error) { if (this.current(epoch)) this.setData({ error: error.message || '取消请求未能确认，请刷新任务状态' }); }
    finally { if (this.current(epoch)) this.setData({ cancelling: false }); }
  },
  previewURLFor(taskNo, kind, id, displayed = false) {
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
    if (taskNo === this._taskNo) patch[field] = update(this.data[field]);
    if (this.data.turns.some(turn => turn.taskNo === taskNo)) {
      patch.turns = this.data.turns.map(turn => turn.taskNo === taskNo
        ? Object.assign({}, turn, { [field]: update(turn[field]) }) : turn);
    }
    if (Object.keys(patch).length) this.setData(patch);
  },
  markPreviewUnavailable(taskNo, kind, id) { this.updatePreview(taskNo, kind, id, '', ''); },
  previewLoaded(event) {
    const data = event.currentTarget.dataset, taskNo = String(data.task || this._taskNo || ''), kind = String(data.kind || 'artifact'), id = String(data.id || '');
    if (!this.current() || !data.url || data.url !== this.previewURLFor(taskNo, kind, id, !data.full)) return;
    const targetKey = taskNo + ':' + kind + ':' + id;
    this._previewFailures.delete(targetKey);
    for (const key of this._previewRefreshes) if (key.startsWith(targetKey + ':')) this._previewRefreshes.delete(key);
  },
  async renewPreview(taskNo, kind, id, staleURL, automatic = false) {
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
    const displayed = this.previewURLFor(taskNo, kind, id, true);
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
      && this.previewURLFor(taskNo, kind, id, true) === displayed;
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
          || !Array.isArray(snapshot.artifacts) || snapshot.artifacts.length > 3
          || (snapshot.documents !== undefined && (!Array.isArray(snapshot.documents) || snapshot.documents.length > 6))) return unavailable();
        const item = kind === 'document'
          ? (snapshot.documents || []).find(value => value && value.document_no === id)
          : snapshot.artifacts.find(value => value && value.artifact_id === id);
        if (!item) return unavailable();
        const url = kind === 'document' ? item.cover_url : item.preview_url;
        const thumb = kind === 'artifact' && validURL(item.thumbnail_url) ? item.thumbnail_url : '';
        const fresh = validURL(url) ? url : thumb;
        const thumbnail = thumb === staleURL ? fresh : (thumb || fresh);
        const nextDisplay = kind === 'artifact' && taskNo !== this._taskNo ? thumbnail : fresh;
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
  previewAttachment(event) { const item = this.data.attachments.find(value => value.attachment_id === event.currentTarget.dataset.id); if (item && item.file_kind === 'image' && item.preview_url && this.current()) wx.previewImage({ current: item.preview_url, urls: [item.preview_url] }); },
  previewFailed(event) {
    const data = event.currentTarget.dataset;
    return this.renewPreview(String(data.task || this._taskNo || ''), String(data.kind || 'artifact'), String(data.id || ''), String(data.url || ''), true);
  },
  saveOriginal(event) { const item = this.data.artifacts.find(value => value.artifact_id === event.currentTarget.dataset.id); if (item && this._download) return this._download.save(item); },
  authorizeDownload(event) { if (this._download) return this._download.authorizePhone(event.detail && event.detail.code || ''); },
  closeDownloadAuth() { if (this._download) this._download.close(); },
  openDocument(event) { const item = this.data.documents.find(value => value.document_no === event.currentTarget.dataset.id); if (item && this._document) return this._document.open(item); },
  openTurnDocument(event) {
    const taskNo = String(event.currentTarget.dataset.task || ''), documentNo = String(event.currentTarget.dataset.id || '');
    const turn = this.data.turns.find(value => value.taskNo === taskNo);
    const item = turn && turn.documents.find(value => value.document_no === documentNo);
    if (item && this._document) return this._document.open(item);
  },
  authorizeDocument(event) { if (this._document) return this._document.authorizePhone(event.detail && event.detail.code || ''); },
  closeDocumentAuth() { if (this._document) this._document.close(); },
  goHistory() { if (this.current()) wx.navigateTo({ url: '/pages/agenthistory/agenthistory' }); },
  viewSource() { if (this.data.sourceArtifact && RUN.test(this.data.sourceArtifact.task_no)) this.startRun(this.data.sourceArtifact.task_no); },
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
        return { task_no: run.task_no, title: run.title, status_label: intent.statusLabel || labels[run.status] || '状态待确认', created_at: formatNoteTime(run.created_at),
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
