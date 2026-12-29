// @ts-nocheck
'use strict';
const api = require('./agent-api');
const taskView = require('./agent-task-state');
const { getSpeechRecorder, speechRecorderInUse, holdSpeechRecorder, releaseSpeechRecorder } = require('./wechat-voice');

// A new homepage conversation leaves room for the prompt and file directory in
// the 40 MiB Responses input budget. The backend's file-only limit stays 40 MiB.
const AGENT_HOME_LIMITS = Object.freeze({ attachments: 5, fileBytes: 40 * 1024 * 1024 - 16 * 1024, promptCharacters: 2000, promptBytes: 8192 });
const FILE_LIMITS = Object.freeze({ pdf: 20 << 20, jpg: 10 << 20, jpeg: 10 << 20, png: 10 << 20, webp: 10 << 20, txt: 2 << 20, md: 2 << 20 });
const ATTACHMENT = /^att_[0-9a-f]{32}$/, RUN = /^run_[0-9a-f]{32}$/, CONVERSATION = /^conv_[0-9a-f]{32}$/;
const MODEL = /^[a-z][a-z0-9_-]{0,63}$/;
const PROJECT = /^[A-Za-z0-9_-]{8,128}$/;
const VOICE_CALLBACK_TIMEOUT_MS = 8000;
let localSequence = 0;
const copy = value => JSON.parse(JSON.stringify(value));
const bytes = value => { try { return encodeURIComponent(value).replace(/%[A-F\d]{2}/g, 'x').length; } catch (_) { return Infinity; } };
const message = (error, fallback) => String(error && error.message || fallback).slice(0, 240);
function token() { try { return String(wx.getStorageSync('token') || ''); } catch (_) { return ''; } }
function voiceToken() { try { return String(wx.getStorageSync('token') || ''); } catch (_) { return null; } }
function session() {
  try {
    const current = token(), profile = wx.getStorageSync('userInfo') || {}, userID = Number(profile.id);
    return current && profile.token === current && Number.isSafeInteger(userID) && userID > 0 ? { token: current, userID } : null;
  } catch (_) { return null; }
}
function sameSession(account) { const now = session(); return !!account && !!now && account.token === now.token && account.userID === now.userID; }
function verifiedPageSession(page) {
  const value = session();
  return value && page.__accessOptimistic === false && page.__accessActiveToken === value.token && Number(page.__accessUserID) === value.userID ? value : null;
}
function fileExtension(name) { const match = /\.([a-z0-9]+)$/i.exec(name); return match && match.index > 0 ? match[1].toLowerCase() : ''; }
function fileKind(extension) { return ['png', 'jpg', 'jpeg', 'webp'].includes(extension) ? 'image' : extension === 'pdf' ? 'pdf' : 'text'; }
function validName(name) { return !!name && bytes(name) <= 200 && !/[\\/\u0000-\u001f\u007f\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff]/.test(name) && !!FILE_LIMITS[fileExtension(name)]; }
function validPrompt(prompt) { return !!prompt && Array.from(prompt).length <= AGENT_HOME_LIMITS.promptCharacters && bytes(prompt) <= AGENT_HOME_LIMITS.promptBytes && !/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(prompt); }
function nativeCall(method, options, fallback = '操作未完成，请重试') {
  return new Promise((resolve, reject) => {
    const fail = failure => reject({ message: fallback, cancelled: /cancel/i.test(String(failure && failure.errMsg || '')) });
    try { method({ ...options, success: resolve, fail }); } catch (failure) { fail(failure); }
  });
}
function pendingKey(account) { return 'jdlg_agent_pending_home_v1:' + account.userID; }
const PROJECT_LAUNCH_KEY = 'jdlg_agent_project_launch_v1';
function projectLaunch(account) {
  try { const value = wx.getStorageSync(PROJECT_LAUNCH_KEY); return value && value.version === 1 && value.user_id === account.userID && /^[A-Za-z0-9_-]{8,128}$/.test(value.project_id || '') ? value : null; } catch (_) { return null; }
}
function clearProjectLaunch(account, projectID) {
  try { const value = wx.getStorageSync(PROJECT_LAUNCH_KEY); if (value && value.user_id === account.userID && value.project_id === projectID) wx.removeStorageSync(PROJECT_LAUNCH_KEY); } catch (_) {}
}
function validWebQuery(value) {
  return typeof value === 'string' && !!value.trim() && !/[\u0000-\u001f\u007f]/.test(value) && bytes(value) <= 200;
}
function validPending(value, account) {
  const body = value && value.body;
  return value && value.version === 1 && value.userID === account.userID && body && body.conversation_id === '' && body.source_artifact_id === ''
    && /^[A-Za-z0-9_-]{8,64}$/.test(body.client_request_id || '') && MODEL.test(body.model_code || '') && typeof body.prompt === 'string' && validPrompt(body.prompt)
    && Array.isArray(body.attachment_ids) && body.attachment_ids.length <= AGENT_HOME_LIMITS.attachments
    && body.attachment_ids.every(id => typeof id === 'string' && ATTACHMENT.test(id)) && new Set(body.attachment_ids).size === body.attachment_ids.length
    && (body.web_query === undefined || validWebQuery(body.web_query))
    && (body.project_id === undefined || typeof body.project_id === 'string' && PROJECT.test(body.project_id))
    && (!value.receipt || RUN.test(value.receipt.task_no || '') && CONVERSATION.test(value.receipt.conversation_id || ''));
}

function initialAgentHomeData() {
  return { assistantPrompt: '', assistantProjectName: '', assistantWebQuery: '', assistantAttachments: [], assistantModelLabel: '选择模型', assistantModels: [], assistantModelLabels: [], assistantModelIndex: 0,
    assistantModelCode: '', assistantModelsLoading: false, assistantModelError: '', assistantError: '', assistantSubmitting: false,
    assistantLocked: false, assistantPendingState: 'none', assistantSubmitLabel: '发送', assistantHasUploadWork: false,
    assistantVoiceStage: 'idle', assistantVoiceNeedsSettings: false, assistantRecentTask: null };
}

function createAgentHomeController(page) {
  const state = initialAgentHomeData();
  let visible = false, destroyed = false, seenToken = token(), account = null, origin = seenToken ? 'unverified' : 'anonymous';
  let entries = new Map(), catalog = [], defaultModel = '', chosenModel = '', pending = null, blocked = false;
  let voiceAttempt = null, requestedProjectID = '';
  let modelGeneration = 0, selectionGeneration = 0, navigationGeneration = 0, choosing = false, submitting = false, navigating = false, activating = null;
  const alive = () => !destroyed;
  const owns = owner => alive() && !!owner && !!account && owner.token === account.token && owner.userID === account.userID && sameSession(owner);
  const owned = () => owns(account);
  const current = () => visible && owned();
  const activeOwner = owner => visible && owns(owner);
  const update = patch => { Object.assign(state, patch); if (alive() && visible) page.setData(patch); };
  const error = value => update({ assistantError: value });
  const locked = () => blocked || !!pending || submitting || navigating;
  const refreshLock = () => update({ assistantLocked: locked(), assistantSubmitting: submitting || navigating,
    assistantPendingState: pending ? pending.receipt ? 'created' : 'unknown' : 'none',
    assistantSubmitLabel: pending ? pending.receipt ? '查看任务' : '确认原请求' : '发送' });
  const clearStored = (value, owner) => {
    try {
      const key = pendingKey(owner), saved = wx.getStorageSync(key);
      if (saved && (!saved.body || saved.body.client_request_id !== value.body.client_request_id)) return false;
      if (saved) wx.removeStorageSync(key);
      return true;
    } catch (_) { return false; }
  };
  function setPrompt(value) {
    update({ assistantPrompt: value, assistantError: '', assistantVoiceNeedsSettings: false });
    if (origin === 'anonymous' && page._agentHomeAnonymousHandoff) page._agentHomeAnonymousHandoff.prompt = value;
  }
  function currentVoice(attempt) {
    return voiceAttempt === attempt && alive() && visible && !locked()
      && voiceToken() === attempt.token && (!attempt.account || sameSession(attempt.account));
  }
  function clearVoiceTimer(attempt) {
    if (attempt.timer !== undefined) clearTimeout(attempt.timer);
    attempt.timer = undefined;
  }
  function watchVoiceCallback(attempt, failure) {
    clearVoiceTimer(attempt);
    attempt.timer = setTimeout(() => {
      attempt.timer = undefined;
      if (currentVoice(attempt)) {
        // The UI can recover while the native session still owns its callbacks.
        voiceAttempt = null;
        update({ assistantVoiceStage: 'idle' });
        error(failure);
      }
    }, VOICE_CALLBACK_TIMEOUT_MS);
    if (attempt.timer?.unref) attempt.timer.unref();
  }
  function finishVoice(attempt) {
    clearVoiceTimer(attempt);
    attempt.ended = true;
    if (releaseSpeechRecorder(attempt.manager, attempt)) {
      for (const [name, previous] of Object.entries(attempt.previous)) {
        if (attempt.manager[name] === attempt.handlers[name]) attempt.manager[name] = previous;
      }
    }
    if (voiceAttempt !== attempt) return false;
    const apply = currentVoice(attempt);
    voiceAttempt = null;
    update({ assistantVoiceStage: 'idle' });
    return apply;
  }
  function stopVoice(attempt) {
    if (!attempt.started || attempt.stopping) return;
    attempt.stopping = true;
    if (currentVoice(attempt)) watchVoiceCallback(attempt, '语音识别未响应，可继续使用键盘输入');
    try { attempt.manager.stop(); } catch (_) {
      clearVoiceTimer(attempt);
      // Wait for the recorder's own terminal event before handing it to a
      // new homepage. A failed stop can leave native recording in progress.
      if (currentVoice(attempt)) {
        voiceAttempt = null;
        update({ assistantVoiceStage: 'idle' });
        error('语音未能结束，可直接使用键盘输入');
      }
    }
  }
  function cancelVoice() {
    const attempt = voiceAttempt;
    if (!attempt) return;
    clearVoiceTimer(attempt);
    voiceAttempt = null;
    update({ assistantVoiceStage: 'idle' });
    stopVoice(attempt);
  }
  function requireMicrophoneSettings() {
    update({ assistantVoiceNeedsSettings: typeof wx.openSetting === 'function',
      assistantError: '麦克风未授权，可开启权限后重试或使用键盘输入' });
  }
  function appendVoiceText(result) {
    const transcript = typeof result === 'string' ? result.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, '').trim() : '';
    if (!transcript) { error('没有识别到文字，请重试或使用键盘输入'); return; }
    const original = state.assistantPrompt.trimEnd();
    const prefix = original ? original + '\n' : '';
    const characters = Array.from(transcript);
    const room = AGENT_HOME_LIMITS.promptCharacters - Array.from(prefix).length;
    const next = prefix + characters.slice(0, Math.max(0, room)).join('');
    if (room > 0 && validPrompt(next)) {
      setPrompt(next);
      if (characters.length <= room) return;
    }
    error('需求最多2000字，请删减后再补充');
  }
  async function voice() {
    if (!alive() || !visible || reconcile() || locked() || choosing) return;
    if (voiceAttempt) {
      if (state.assistantVoiceStage === 'recording' && currentVoice(voiceAttempt)) {
        update({ assistantVoiceStage: 'transcribing' });
        stopVoice(voiceAttempt);
      }
      return;
    }
    const currentToken = voiceToken();
    if (currentToken === null) { error('语音暂不可用，请重试或使用键盘输入'); return; }
    const manager = getSpeechRecorder();
    if (!manager || typeof wx.getSetting !== 'function' || typeof wx.authorize !== 'function') {
      error('当前微信环境的语音输入不可用，可使用键盘输入'); return;
    }
    if (speechRecorderInUse(manager)) { error('麦克风正在使用，请稍后重试'); return; }

    const attempt = voiceAttempt = { token: currentToken, account: session(), manager, started: false, stopping: false, previous: {} };
    update({ assistantVoiceStage: 'authorizing', assistantVoiceNeedsSettings: false, assistantError: '' });
    try {
      const settings = await nativeCall(wx.getSetting.bind(wx), {}, '无法读取麦克风权限，请重试');
      if (!currentVoice(attempt)) { finishVoice(attempt); return; }
      const permission = settings?.authSetting?.['scope.record'];
      if (permission === false) {
        if (finishVoice(attempt)) requireMicrophoneSettings();
        return;
      }
      if (permission !== true) {
        try { await nativeCall(wx.authorize.bind(wx), { scope: 'scope.record' }); }
        catch (_) { if (finishVoice(attempt)) requireMicrophoneSettings(); return; }
      }
      if (!currentVoice(attempt)) { finishVoice(attempt); return; }
      attempt.handlers = {
        onStart() {
          if (attempt.ended || attempt.started) return;
          clearVoiceTimer(attempt);
          attempt.started = true;
          if (currentVoice(attempt)) update({ assistantVoiceStage: 'recording' });
          else stopVoice(attempt);
        },
        // Prevent interim results from reaching the previous page's handlers.
        onRecognize() {},
        onStop(result) { if (finishVoice(attempt) && attempt.started) appendVoiceText(result?.result); },
        onError(failure) {
          if (!finishVoice(attempt)) return;
          if (failure?.retcode === -30011) error('麦克风正在使用，请稍后重试');
          else error('语音识别失败，请重试或使用键盘输入');
        },
      };
      // Permission can resolve after another page has acquired the recorder.
      if (!holdSpeechRecorder(manager, attempt)) { if (finishVoice(attempt)) error('麦克风正在使用，请稍后重试'); return; }
      for (const [name, handler] of Object.entries(attempt.handlers)) {
        attempt.previous[name] = manager[name];
        manager[name] = handler;
      }
      update({ assistantVoiceStage: 'starting' });
      watchVoiceCallback(attempt, '语音启动未响应，可继续使用键盘输入');
      manager.start({ lang: 'zh_CN', duration: 60000 });
    } catch (_) {
      if (finishVoice(attempt)) error('无法开始语音输入，请重试或使用键盘输入');
    }
  }
  function openVoiceSettings() {
    if (!alive() || !visible || reconcile() || locked() || !state.assistantVoiceNeedsSettings) return;
    const settingsToken = voiceToken();
    const fail = () => { if (alive() && visible && settingsToken === voiceToken()) error('设置未能打开，可在微信设置中开启麦克风权限'); };
    try { wx.openSetting({ fail }); } catch (_) { fail(); }
  }
  function requirements() { return [...entries.values()].filter(item => !item.removed).map(item => item.fileKind); }
  function renderModels() {
    const required = requirements();
    const usable = catalog.filter(model => model.capabilities.includes('text') && (!required.includes('image') || model.capabilities.includes('image_input'))
      && (!required.includes('pdf') || model.capabilities.includes('pdf_input') && model.capabilities.includes('image_input')));
    if (!pending && !usable.some(model => model.model_code === chosenModel)) {
      chosenModel = (usable.find(model => model.model_code === defaultModel) || usable[0] || {}).model_code || '';
    }
    const code = pending ? pending.body.model_code : chosenModel, index = usable.findIndex(model => model.model_code === code);
    const selected = catalog.find(model => model.model_code === code);
    update({ assistantModels: usable, assistantModelLabels: usable.map(model => model.display_name), assistantModelIndex: Math.max(0, index),
      assistantModelCode: code, assistantModelLabel: selected ? selected.display_name : code || (state.assistantModelsLoading ? '加载模型中' : '选择模型') });
    if (catalog.length && !usable.length && !pending) update({ assistantModelError: '暂无支持所选资料的模型，请调整附件或稍后重试' });
    else if (catalog.length) update({ assistantModelError: '' });
  }
  function renderEntries() {
    const labels = { extracting: '正在提取所选页', checking: '检查文件中', uploading: '上传中', ready: '已上传', upload_error: '上传失败', deleting: '移除中', delete_error: '移除失败' };
    update({ assistantAttachments: [...entries.values()].filter(item => !item.removed).map(item => ({ id: item.id, attachmentId: item.attachmentId || '', name: item.name, path: item.path || '',
      kind: item.fileKind === 'image' ? 'image' : 'file', typeLabel: item.typeLabel || '文件', size: item.size || 0, status: item.status, progress: item.progress || 0,
      pdfAction: item.status === 'extracting' ? '取消' : item.status !== 'ready' ? '' : item.originalPDF ? '还原 PDF' : item.fileKind === 'pdf' ? '选页作参考图' : '',
      error: item.error || '', statusLabel: item.status === 'uploading' ? '上传中 ' + (item.progress || 0) + '%' : labels[item.status] || '', retryable: item.status === 'upload_error' || item.status === 'delete_error' })),
      assistantHasUploadWork: [...entries.values()].some(item => item.status !== 'ready') });
    renderModels();
  }
  function cleanupKnown(id, owner) {
    if (!ATTACHMENT.test(id || '') || !sameSession(owner)) return;
    // Only unsubmitted local selections reach this path; a bound/pending input
    // is never removed here. A02 also rejects deletion of referenced objects.
    void api.deleteAttachment(id).catch(() => {});
  }
  function discardLocal(cleanup) {
    for (const item of entries.values()) {
      item.removed = true;
      if (item.upload) item.upload.abort();
      if (cleanup && !pending && item.attachmentId) cleanupKnown(item.attachmentId, account);
      if (cleanup && !pending && item.originalPDF) cleanupKnown(item.originalPDF.attachmentId, account);
    }
    entries = new Map();
  }
  let recentOwner = null, recentTask = null, recentTimer, seenResult = '';
  function stopRecent() {
    if (recentTimer !== undefined) clearTimeout(recentTimer);
    recentTimer = undefined;
    recentOwner = null;
    recentTask = null;
    if (state.assistantRecentTask) update({ assistantRecentTask: null });
  }
  function renderRecent(stale = false) {
    if (!recentTask) { update({ assistantRecentTask: null }); return; }
    // The public home may only be optimistically mounted. Show anonymous
    // progress from the signed response, and keep titles behind the account gate.
    const { status_label, progress, action, task_state } = recentTask;
    update({ assistantRecentTask: { status_label, progress, action, task_state, stale,
      title: owned() ? recentTask.title : '最近任务' } });
  }
  function watchRecent() {
    if (recentOwner && sameSession(recentOwner)) {
      if (recentTask) renderRecent(state.assistantRecentTask?.stale);
      return;
    }
    stopRecent();
    const owner = session();
    if (!owner || typeof api.listConversations !== 'function') return;
    recentOwner = owner;
    async function refresh() {
      if (!alive() || !visible || owner !== recentOwner) return;
      if (!sameSession(owner)) { stopRecent(); return; }
      let working = false, stale = false;
      try {
        const page = await api.listConversations({ limit: 8 });
        if (!alive() || !visible || owner !== recentOwner) return;
        if (!sameSession(owner)) { stopRecent(); return; }
        if (!Array.isArray(page.items) || page.items.length > 8) throw new Error('任务列表暂不可读取');
        const rows = page.items.map(taskView.taskSummary);
        if (rows.some(row => !row)) throw new Error('任务列表暂不可读取');
        working = rows.some(row => row.task_state === 'working');
        const active = rows.find(row => row.task_state === 'working');
        const next = rows.find((row, index) => {
          if (!row.remind) return false;
          if (row.task_state !== 'completed') return true;
          const item = page.items[index], at = Date.parse(item.last_message_at || item.created_at);
          // Old deliveries remain available in the task center, not pinned to the composer.
          return row.task_no !== seenResult && (!Number.isFinite(at) || Date.now() - at < 48 * 60 * 60 * 1000);
        });
        // A fresh completion should be visible even if another job is still running.
        const finished = recentTask?.task_state === 'working' && rows.find(row => row.task_no === recentTask.task_no && row.remind && row.task_state !== 'working');
        recentTask = finished || active || next || null;
        renderRecent();
      } catch (failure) {
        if (!alive() || !visible || owner !== recentOwner) return;
        if (!sameSession(owner) || [401, 403, 428].includes(failure.statusCode)) { stopRecent(); return; }
        if (recentTask) renderRecent(true);
        working = recentTask?.task_state === 'working';
        stale = true;
      }
      if (working && owner === recentOwner && visible) {
        recentTimer = setTimeout(refresh, stale ? 30000 : 15000);
        recentTimer?.unref?.();
      }
    }
    void refresh();
  }
  async function openTasks(resume) {
    if (navigating || submitting) return;
    const target = resume ? recentTask : null, holder = recentOwner;
    if (resume && (!target || !sameSession(holder))) { stopRecent(); return; }
    const activated = await activate({ requireModels: false });
    if (!activated || !activeOwner(activated.account) || navigating || submitting) return;
    if (resume && (!sameSession(holder) || holder !== recentOwner || activated.restored)) return;
    cancelVoice();
    const owner = activated.account, generation = ++navigationGeneration;
    navigating = true; refreshLock();
    const settle = () => {
      if (generation !== navigationGeneration) return false;
      navigating = false; refreshLock();
      return activeOwner(owner);
    };
    const fail = () => { if (settle()) error(resume ? '任务打开失败，请重试' : '历史记录打开失败，请重试'); };
    try { wx.navigateTo({ url: target ? taskView.taskURL(target) : '/pages/agenthistory/agenthistory',
      success() {
        if (target?.task_state === 'completed' && sameSession(owner)) seenResult = target.task_no;
        settle();
      }, fail,
    }); } catch (_) { fail(); }
  }
  function reconcile() {
    const latest = token();
    if (latest === seenToken && (!account || sameSession(account))) return false;
    stopRecent(); seenResult = '';
    cancelVoice();
    seenToken = latest; selectionGeneration++; modelGeneration++; navigationGeneration++; choosing = false;
    discardLocal(false); requestedProjectID = ''; account = null; catalog = []; chosenModel = ''; defaultModel = ''; pending = null; blocked = false; submitting = false; navigating = false;
    origin = latest ? 'unverified' : 'anonymous';
    // An authenticated account's draft must never become an anonymous draft.
    delete page._agentHomeAnonymousHandoff;
    update(initialAgentHomeData());
    return true;
  }
  function restorePending() {
    if (!owned()) return false;
    let saved;
    try { saved = wx.getStorageSync(pendingKey(account)); } catch (_) { cancelVoice(); blocked = true; error('暂时无法读取上次提交，请稍后重新进入'); refreshLock(); return false; }
    if (!saved) return false;
    if (!validPending(saved, account)) { cancelVoice(); blocked = true; error('上次提交记录暂时无法确认，请稍后重试'); refreshLock(); return false; }
    const changed = !pending || pending.body.client_request_id !== saved.body.client_request_id;
    if (changed) {
      discardLocal(false);
      const metadata = Array.isArray(saved.attachments) ? saved.attachments : [];
      for (const id of saved.body.attachment_ids) {
        const item = metadata.find(value => value && value.attachment_id === id) || {};
        entries.set(id, { id, attachmentId: id, name: typeof item.file_name === 'string' ? item.file_name.slice(0, 200) : '已提交资料',
          fileKind: ['image', 'pdf', 'text'].includes(item.file_kind) ? item.file_kind : 'text', typeLabel: item.file_kind === 'pdf' ? 'PDF' : '资料', size: Number(item.file_size) || 0, status: 'ready' });
      }
    }
    cancelVoice();
    pending = copy(saved); blocked = false;
    update({ assistantProjectName: pending.body.project_id ? '已选项目' : '', assistantPrompt: pending.body.prompt, assistantWebQuery: pending.body.web_query || '', assistantError: pending.receipt ? '任务已提交，可继续查看任务' : '上次提交结果待确认，请确认原请求' });
    renderEntries(); refreshLock();
    return changed;
  }
  function adopt(value) {
    if (!value || !sameSession(value)) return false;
    const changed = !account || account.userID !== value.userID || account.token !== value.token;
    account = value; seenToken = value.token; origin = 'account';
    const bridge = page._agentHomeAnonymousHandoff;
    if (bridge && bridge.origin === 'anonymous' && bridge.expires > Date.now() && typeof bridge.prompt === 'string') {
      delete page._agentHomeAnonymousHandoff;
      update({ assistantPrompt: bridge.prompt });
    }
    if (changed) restorePending();
    return changed;
  }
  async function loadModels() {
    if (!owned()) return;
    const owner = account, generation = ++modelGeneration;
    update({ assistantModelsLoading: true, assistantModelError: '' }); renderModels();
    try {
      const result = await api.listModels();
      if (!alive() || !sameSession(owner) || generation !== modelGeneration) return;
      catalog = result.models.filter(model => MODEL.test(model.model_code) && typeof model.display_name === 'string' && Array.isArray(model.capabilities))
        .map(model => ({ model_code: model.model_code, display_name: model.display_name.slice(0, 100), capabilities: model.capabilities.filter(value => typeof value === 'string') }));
      defaultModel = result.default_model_code;
      if (!catalog.length) update({ assistantModelError: '暂无可用模型，请稍后重试；历史记录仍可查看' });
    } catch (_) { if (alive() && sameSession(owner) && generation === modelGeneration) { catalog = []; update({ assistantModelError: '模型列表暂不可用，请重试' }); } }
    finally { if (alive() && sameSession(owner) && generation === modelGeneration) { update({ assistantModelsLoading: false }); renderModels(); } }
  }
  async function activate({ requireModels = true } = {}) {
    if (!alive() || !visible) return null;
    reconcile();
    if (owned()) return { account, restored: false };
    if (activating) return activating;
    if (origin === 'anonymous' && !token()) page._agentHomeAnonymousHandoff = { origin: 'anonymous', nonce: ++localSequence, prompt: state.assistantPrompt, expires: Date.now() + 10 * 60 * 1000 };
    const guard = typeof page.selectComponent === 'function' && page.selectComponent('#profileAccessGuard');
    if (!guard || typeof guard.check !== 'function') { error('登录暂不可用，请稍后重试'); return null; }
    // authenticated may synchronously call this controller's show() and restore
    // a durable request before guard.check resolves. Capture the visible intent
    // before that event so a first click only reveals the recovered request.
    const before = pending && pending.body.client_request_id, checkedToken = token();
    activating = (async () => {
      const granted = await guard.check({ accountOnly: true, soft: true });
      if (!granted || !alive() || !visible) return null;
      // The authenticated event precedes this Promise continuation. A later
      // cached login must not replace the identity that this action verified.
      if (!checkedToken || token() !== checkedToken) { reconcile(); return null; }
      const value = verifiedPageSession(page);
      if (!value) return null;
      adopt(value);
      if (requireModels) await loadModels();
      return activeOwner(value) ? { account: value, restored: !!pending && pending.body.client_request_id !== before } : null;
    })().catch(() => { if (alive()) error('登录未能确认，请稍后重试'); return null; }).finally(() => { activating = null; });
    return activating;
  }
  const selectionCurrent = (owner, generation) => owns(owner) && generation === selectionGeneration;
  async function prepareAndUpload(item) {
    const owner = account, generation = item.generation = (item.generation || 0) + 1;
    const valid = () => alive() && sameSession(owner) && entries.get(item.id) === item && !item.removed && item.generation === generation;
    item.status = 'checking'; item.error = ''; item.progress = 0; renderEntries();
    try {
      if (item.imageSelection) {
        if (typeof wx.getImageInfo !== 'function') throw new Error('当前微信版本无法识别图片，请更新后重试');
        const info = await nativeCall(wx.getImageInfo.bind(wx), { src: item.path }, '图片读取失败，请重新选择');
        if (!valid()) return;
        const extension = String(info.type || '').toLowerCase().replace(/^jpeg$/, 'jpg');
        if (!['jpg', 'png', 'webp'].includes(extension)) throw new Error('支持 JPG、PNG、WebP 图片，请转换后选择');
        if (!item.originalName) item.name = '参考图-' + item.id + '.' + extension;
      }
      const extension = fileExtension(item.name);
      if (!validName(item.name)) throw new Error('支持 PDF、JPG/PNG/WebP、TXT/MD，请检查文件名和格式');
      const fs = typeof wx.getFileSystemManager === 'function' && wx.getFileSystemManager();
      if (!fs || typeof fs.getFileInfo !== 'function') throw new Error('当前环境无法读取文件，请更新微信后重试');
      const info = await nativeCall(fs.getFileInfo.bind(fs), { filePath: item.path }, '文件读取失败，请重新选择');
      if (!valid()) return;
      if (!Number.isSafeInteger(info.size) || info.size < 1 || info.size > FILE_LIMITS[extension]) throw new Error('文件为空或超过单文件大小限制');
      item.size = info.size; item.fileKind = fileKind(extension); item.typeLabel = extension.toUpperCase();
      const total = [...entries.values()].filter(value => !value.removed && value !== item).reduce((sum, value) => sum + (value.size || 0), item.size);
      if (total > AGENT_HOME_LIMITS.fileBytes) { item.size = 0; throw new Error('文件与描述合计最多40MiB，请减少附件大小'); }
      item.status = 'uploading'; renderEntries();
      const upload = item.upload = api.uploadAttachment({ filePath: item.path, fileName: item.name });
      upload.onProgress(value => { if (valid()) { item.progress = value.progress; renderEntries(); } });
      const result = await upload.promise;
      if (!valid()) { cleanupKnown(result && result.attachment_id, owner); return; }
      if (!result || !ATTACHMENT.test(result.attachment_id) || result.status !== 'ready' || result.file_size !== item.size || result.file_kind !== item.fileKind) {
        cleanupKnown(result && result.attachment_id, owner); throw new Error('上传结果暂时无法确认，请重试');
      }
      item.attachmentId = result.attachment_id; item.name = result.file_name; item.status = 'ready'; item.progress = 100; item.error = ''; item.upload = null;
      renderEntries();
    } catch (failure) {
      if (!valid()) return;
      item.upload = null; item.status = 'upload_error'; item.error = message(failure, '上传失败，请重试'); renderEntries();
    }
  }
  async function appendFiles(files, kind = 'file', selectedOwner, selectedGeneration) {
    const activated = selectedOwner ? { account: selectedOwner } : await activate();
    if (!activated || !owns(activated.account) || !selectedOwner && !visible || locked()) return;
    const owner = activated.account, generation = selectedGeneration === undefined ? selectionGeneration : selectedGeneration;
    if (!selectionCurrent(owner, generation)) return;
    const list = Array.isArray(files) ? files : [], remaining = Math.max(0, AGENT_HOME_LIMITS.attachments - entries.size);
    if (list.length > remaining) error('最多添加5份资料，请移除不需要的附件后再选择');
    const work = [];
    for (const selected of list.slice(0, remaining)) {
      const path = String(selected && (selected.tempFilePath || selected.path) || '');
      if (!path || path.length > 2048 || path.includes('\0')) { error('未能读取所选文件，请重新选择'); continue; }
      const id = 'local_' + (++localSequence), originalName = typeof selected.name === 'string' ? selected.name.trim() : '';
      const extension = fileExtension(originalName);
      const item = { id, path, originalName, name: originalName || '参考图片', size: 0, fileKind: kind === 'image' ? 'image' : fileKind(extension),
        typeLabel: extension.toUpperCase() || '图片', imageSelection: kind === 'image', status: 'checking', progress: 0, removed: false };
      entries.set(id, item); work.push(item);
    }
    renderEntries();
    await Promise.all(work.map(prepareAndUpload));
  }
  // Replace one slot only after explicit selection and a successful response.
  // Keep the original off the submitted list, available for a one-tap undo.
  async function selectPDFPage(id) {
    if (reconcile() || !current() || locked()) return;
    const item = entries.get(id), owner = account;
    if (!item) return;
    if (item.status === 'extracting') {
      item.pdfAttempt = null; item.pdfRetry = null; item.status = 'ready'; renderEntries(); return;
    }
    if (item.status !== 'ready' || item.pdfAttempt) return;
    const fits = size => [...entries.values()].filter(other => other !== item && !other.removed)
      .reduce((sum, other) => sum + (other.size || 0), size) <= AGENT_HOME_LIMITS.fileBytes;
    if (item.originalPDF) {
      if (!fits(item.originalPDF.size)) { error('原 PDF 超过剩余容量，请先移除其他附件'); return; }
      cleanupKnown(item.attachmentId, owner);
      entries.set(id, item.originalPDF); error(''); renderEntries(); return;
    }
    if (item.fileKind !== 'pdf') return;
    const attempt = item.pdfAttempt = {};
    const valid = () => activeOwner(owner) && !locked() && entries.get(id) === item && item.pdfAttempt === attempt && !item.removed && ['ready', 'extracting'].includes(item.status);
    try {
      const answer = await nativeCall(wx.showModal.bind(wx), { title: '选一页代替原 PDF', editable: true,
        placeholderText: '输入页码，只发送所选页作参考图', confirmText: '选此页' });
      if (!answer.confirm || !valid()) return;
      const page = String(answer.content || '').trim();
      if (!/^[1-9][0-9]{0,2}$/.test(page) || Number(page) > 500) { error('请输入 1 至 500 的有效页码'); return; }
      error(''); item.status = 'extracting'; renderEntries();
      if (!item.pdfRetry || item.pdfRetry.page !== page) item.pdfRetry = { page, key: api.newClientRequestID() };
      const image = await api.pdfReference(item.attachmentId, Number(page), item.pdfRetry.key);
      if (item.pdfAttempt === attempt) item.pdfRetry = null;
      // A cancelled, removed or stale selection must not change the draft.
      if (!valid() || !fits(image.file_size)) {
        cleanupKnown(image.attachment_id, owner);
        if (valid()) error('参考图超过剩余容量，已保留原 PDF');
        return;
      }
      entries.set(id, { id, originalPDF: item, fileKind: 'image', typeLabel: 'PNG', status: 'ready', progress: 100,
        attachmentId: image.attachment_id, name: image.file_name, size: image.file_size,
        path: typeof image.preview_url === 'string' && image.preview_url.startsWith('https://') ? image.preview_url : '' });
    } catch (failure) {
      if (valid() && failure.statusCode && failure.statusCode < 500 && failure.statusCode !== 429) item.pdfRetry = null;
      if (valid() && !failure.cancelled) error(failure.statusCode === 400 ? '请检查文件和页码，已保留原 PDF' : '此页暂时无法提取，仍可直接发送原 PDF');
    } finally {
      if (item.pdfAttempt === attempt) {
        item.pdfAttempt = null;
        if (item.status === 'extracting') item.status = 'ready';
        if (owns(owner)) renderEntries();
      }
    }
  }
  async function removeAttachment(id) {
    if (reconcile() || !current() || locked()) return;
    const item = entries.get(id); if (!item || item.status === 'deleting') return;
    if (!item.attachmentId) {
      item.removed = true; if (item.upload) item.upload.abort(); entries.delete(id); renderEntries(); return;
    }
    const owner = account;
    item.status = 'deleting'; item.error = ''; renderEntries();
    try {
      await api.deleteAttachment(item.attachmentId);
      if (!alive() || !sameSession(owner) || entries.get(id) !== item) return;
      if (item.originalPDF) cleanupKnown(item.originalPDF.attachmentId, owner);
      item.removed = true; entries.delete(id); renderEntries();
    } catch (failure) {
      if (!alive() || !sameSession(owner) || entries.get(id) !== item) return;
      if (failure.statusCode === 404) { if (item.originalPDF) cleanupKnown(item.originalPDF.attachmentId, owner); item.removed = true; entries.delete(id); }
      else { item.status = 'delete_error'; item.error = message(failure, '移除未完成，请重试'); }
      renderEntries();
    }
  }
  async function navigateReceipt() {
    if (!current() || !pending || !pending.receipt || navigating) return;
    const frozen = copy(pending), owner = account, generation = ++navigationGeneration;
    const receipt = frozen.receipt;
    navigating = true; refreshLock();
    const projectID = frozen.body.project_id || '';
    if (projectID && PROJECT.test(projectID)) {
      // The server bound this trusted project snapshot in the same transaction
      // as the new conversation. Clear only the matching account's launch cue.
      if (generation !== navigationGeneration || !sameSession(owner) || !current()) {
        if (generation === navigationGeneration) { navigating = false; refreshLock(); }
        return;
      }
      clearProjectLaunch(owner, projectID); requestedProjectID = '';
    }
    if (generation !== navigationGeneration || !sameSession(owner) || !current()) {
      if (generation === navigationGeneration) { navigating = false; refreshLock(); }
      return;
    }
    const failed = () => { if (generation === navigationGeneration) { navigating = false; refreshLock(); if (current()) error('任务已提交，页面打开失败，请点击查看任务重试'); } };
    try { wx.navigateTo({ url: '/pages/agentdetail/agentdetail?task_no=' + receipt.task_no + '&conversation_id=' + receipt.conversation_id,
      success() {
        if (generation === navigationGeneration) { navigating = false; refreshLock(); }
        if (!sameSession(owner) || !clearStored(frozen, owner)) return;
        if (pending && pending.body.client_request_id === frozen.body.client_request_id) {
          for (const entry of entries.values()) if (entry.originalPDF) cleanupKnown(entry.originalPDF.attachmentId, owner);
          pending = null; blocked = false; submitting = false; discardLocal(false);
          update({ assistantPrompt: '', assistantProjectName: '', assistantWebQuery: '', assistantError: '' }); renderEntries(); refreshLock();
        }
      },
      fail: failed,
    }); } catch (_) { failed(); }
  }
  async function submit() {
    if (!alive() || !visible || submitting || navigating || voiceAttempt) return;
    const activated = await activate();
    if (!activated || !activeOwner(activated.account) || submitting || navigating || blocked || voiceAttempt) return;
    if (activated.restored) return;
    if (pending && pending.receipt) { navigateReceipt(); return; }
    if (!pending) {
      const prompt = state.assistantPrompt.trim();
      if (!validPrompt(prompt)) { error('请填写需求，最多2000字且不超过8KiB'); return; }
      if ([...entries.values()].some(item => item.status === 'extracting')) { error('请等待选页完成，或取消选页发送原 PDF'); return; }
      if ([...entries.values()].some(item => item.status !== 'ready' || !ATTACHMENT.test(item.attachmentId || ''))) { error('请等待所有附件上传完成，或移除上传失败的附件'); return; }
      if (!state.assistantModels.some(model => model.model_code === chosenModel)) { error('请先选择支持所选资料的可用模型'); return; }
      const projectID = requestedProjectID && PROJECT.test(requestedProjectID) ? requestedProjectID : '';
      const body = { client_request_id: api.newClientRequestID(), conversation_id: '', prompt,
        attachment_ids: [...entries.values()].map(item => item.attachmentId), model_code: chosenModel, source_artifact_id: '' };
      if (projectID) body.project_id = projectID;
      if (state.assistantWebQuery) body.web_query = state.assistantWebQuery;
      const value = { version: 1, userID: account.userID, body,
        attachments: [...entries.values()].map(item => ({ attachment_id: item.attachmentId, file_name: item.name, file_size: item.size, file_kind: item.fileKind })) };
      try {
        if (wx.getStorageSync(pendingKey(account))) { restorePending(); return; }
        wx.setStorageSync(pendingKey(account), copy(value));
      } catch (_) { error('无法保存提交信息，请稍后重试'); return; }
      pending = value;
    }
    const frozen = copy(pending), owner = activated.account;
    submitting = true; error(''); refreshLock();
    try {
      const receipt = await api.createRun(copy(frozen.body));
      if (!RUN.test(receipt && receipt.task_no || '') || !CONVERSATION.test(receipt && receipt.conversation_id || '')) throw Object.assign(new Error('提交结果待确认'), { outcome: 'unknown' });
      if (!sameSession(owner)) return;
      const saved = wx.getStorageSync(pendingKey(owner));
      // The old page may finish after a different page has already cleared P1
      // and frozen P2. Never recreate or overwrite that later request.
      if (!saved || !saved.body || saved.body.client_request_id !== frozen.body.client_request_id) { if (current()) restorePending(); return; }
      frozen.receipt = { task_no: receipt.task_no, conversation_id: receipt.conversation_id };
      try { wx.setStorageSync(pendingKey(owner), copy(frozen)); } catch (_) { /* Replaying the original durable body is still safe. */ }
      if (alive() && sameSession(owner)) {
        pending = frozen; refreshLock();
        if (visible) navigateReceipt();
      }
    } catch (failure) {
      if (!alive() || !sameSession(owner)) return;
      if (!api.isUncertainCreateError(failure) && failure.outcome === 'rejected') {
        const removed = clearStored(frozen, owner);
        if (removed) pending = null; else blocked = true;
        const projectID = frozen.body.project_id || '';
        if (removed && projectID && PROJECT.test(projectID)) {
          clearProjectLaunch(owner, projectID); requestedProjectID = ''; update({assistantProjectName: ''});
          error('项目绑定未完成，本次不会改成普通聊天重发。可从项目重新进入，或手动发送普通提问。');
        } else error(removed ? message(failure, '任务未能提交，请检查后重试') : '未能更新提交记录，请稍后重新进入');
      } else error('提交结果待确认，请点击确认原请求，避免重复提交');
    } finally { if (alive() && sameSession(owner)) { submitting = false; refreshLock(); } }
  }
  return {
    show() {
      if (!alive()) return;
      visible = true; navigating = false; reconcile();
      const verified = verifiedPageSession(page);
      if (verified) adopt(verified);
      watchRecent();
      refreshLock(); page.setData(copy(state));
      if (owned()) {
        // Never attach a newly selected project to an older retry receipt.
        let hasPending = false; try { hasPending = !!wx.getStorageSync(pendingKey(account)); } catch (_) {}
        const launch = hasPending ? null : projectLaunch(account);
        requestedProjectID = launch?.project_id || '';
        update({ assistantProjectName: launch ? String(launch.project_name || '当前项目').slice(0, 80) : '' });
        restorePending(); if (!catalog.length && !state.assistantModelsLoading) void loadModels();
      }
    },
    hide() { stopRecent(); visible = false; cancelVoice(); navigationGeneration++; },
    destroy() {
      visible = false; destroyed = true; stopRecent(); cancelVoice(); selectionGeneration++; modelGeneration++; navigationGeneration++;
      discardLocal(false);
      if (page.__accessDestroyed === true) delete page._agentHomeAnonymousHandoff;
    },
    input(value) {
      if (!alive() || reconcile() || locked()) return;
      setPrompt(String(value || ''));
    },
    leaveProject() {
      if (!current() || locked() || !requestedProjectID) return;
      clearProjectLaunch(account, requestedProjectID);
      if (projectLaunch(account)?.project_id === requestedProjectID) { error('暂时无法解除项目关联，请稍后重试'); return; }
      requestedProjectID = '';
      update({ assistantProjectName: '', assistantError: '' });
    },
    async chooseAttachments() {
      if (choosing || locked() || voiceAttempt) return;
      const activated = await activate(); if (!activated || !activeOwner(activated.account) || locked() || choosing || voiceAttempt) return;
      choosing = true; const owner = activated.account, generation = ++selectionGeneration;
      try {
        const itemList = ['选择图片', '选择文件（PDF / TXT / MD）', '本次联网查证'];
        if (state.assistantWebQuery) itemList.push('移除联网查证');
        const choice = await nativeCall(wx.showActionSheet.bind(wx), { itemList });
        if (!selectionCurrent(owner, generation)) return;
        if (choice.tapIndex === 3) { update({ assistantWebQuery: '', assistantError: '' }); return; }
        if (choice.tapIndex === 2) {
          const value = await nativeCall(wx.showModal.bind(wx), { title: '仅向搜索服务发送关键词', content: state.assistantWebQuery,
            editable: true, placeholderText: '请输入公开关键词，勿填客户或项目资料', confirmText: '本次使用' });
          if (!selectionCurrent(owner, generation) || !value.confirm) return;
          const query = String(value.content || '').trim();
          if (!validWebQuery(query)) { error('请输入一行公开关键词，最多 200 字节'); return; }
          update({ assistantWebQuery: query, assistantError: '' }); return;
        }
        const count = Math.max(0, AGENT_HOME_LIMITS.attachments - entries.size);
        if (!count) { error('最多添加5份资料，请先移除不需要的附件'); return; }
        let selected;
        if (choice.tapIndex === 0) {
          if (typeof wx.chooseMedia !== 'function') throw new Error('当前微信版本暂不支持选择图片');
          selected = await nativeCall(wx.chooseMedia.bind(wx), { count, mediaType: ['image'], sourceType: ['album', 'camera'] });
        } else {
          if (typeof wx.chooseMessageFile !== 'function') throw new Error('当前微信版本暂不支持选择文件');
          selected = await nativeCall(wx.chooseMessageFile.bind(wx), { count, type: 'file', extension: ['pdf', 'txt', 'md', 'jpg', 'jpeg', 'png', 'webp'] });
        }
        if (selectionCurrent(owner, generation)) await appendFiles(selected.tempFiles || [], choice.tapIndex === 0 ? 'image' : 'file', owner, generation);
      } catch (failure) { if (selectionCurrent(owner, generation) && !failure.cancelled) error(message(failure, '文件选择未完成，请重试')); }
      finally { if (generation === selectionGeneration) choosing = false; }
    },
    appendFiles, removeAttachment, selectPDFPage,
    previewPDFPage(id) {
      if (reconcile() || !current()) return;
      const item = entries.get(id);
      if (item && item.originalPDF && item.path && item.status === 'ready') {
        wx.previewImage({ current: item.path, urls: [item.path], fail: () => { if (current()) error('暂时无法预览，仍可还原 PDF'); } });
      }
    },
    async retryAttachment(id) {
      if (reconcile() || !current() || locked()) return;
      const item = entries.get(id); if (!item) return;
      if (item.status === 'delete_error') return removeAttachment(id);
      if (item.status === 'upload_error') return prepareAndUpload(item);
    },
    async modelTap() { const activated = await activate(); if (activated && activeOwner(activated.account) && !locked() && !catalog.length) await loadModels(); },
    selectModel(index) {
      if (reconcile() || !current() || locked()) return;
      const value = Number(index); if (Number.isInteger(value) && state.assistantModels[value]) { chosenModel = state.assistantModels[value].model_code; renderModels(); error(''); }
    },
    async retryModels() { const activated = await activate(); if (activated && activeOwner(activated.account)) await loadModels(); },
    history() { return openTasks(false); },
    resumeTask() { return openTasks(true); },
    submit,
    voice, cancelVoice, openVoiceSettings,
  };
}

module.exports = { initialAgentHomeData, createAgentHomeController, AGENT_HOME_LIMITS };
export {};
