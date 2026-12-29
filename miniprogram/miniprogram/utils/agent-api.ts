// @ts-nocheck
'use strict';

const { generateRequestParams, paramsToHeaders } = require('./parameter');
const { validReferences } = require('./agent-references');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram/agent';
const RUN = /^run_[0-9a-f]{32}$/;
const CONVERSATION = /^conv_[0-9a-f]{32}$/;
const ATTACHMENT = /^att_[0-9a-f]{32}$/;
const ARTIFACT = /^art_[0-9a-f]{32}$/;
const MODEL = /^[a-z][a-z0-9_-]{0,63}$/;
const MAX_SEQUENCE = '18446744073709551615';
const RUN_STATUSES = new Set(['queued', 'validating', 'preparing_files', 'understanding', 'waiting_tool', 'executing_tool', 'waiting_child_task', 'finalizing', 'retry_waiting', 'completed', 'failed', 'cancel_requested', 'cancelled']);
let requestSequence = 0;

function failure(message, details) {
  return Object.assign(new Error(message), details || {});
}

function currentToken() {
  return String(wx.getStorageSync('token') || '');
}

function sessionError() {
  return failure('登录账号已变更，请重新打开任务', { code: 'AGENT_SESSION_CHANGED', sessionChanged: true });
}

function utf8Size(value) {
  let size = 0;
  for (const character of String(value)) {
    const point = character.codePointAt(0);
    size += point <= 0x7f ? 1 : point <= 0x7ff ? 2 : point <= 0xffff ? 3 : 4;
  }
  return size;
}

function validSequence(value) {
  return typeof value === 'string' && /^(0|[1-9]\d{0,19})$/.test(value)
    && (value.length < MAX_SEQUENCE.length || value <= MAX_SEQUENCE);
}

function validID(value, pattern) {
  if (typeof value !== 'string' || !pattern.test(value)) {
    throw failure('任务或资料编号无效', { statusCode: 400, code: 'AGENT_INVALID_INPUT', outcome: 'rejected' });
  }
  return value;
}

function invalidResponse() {
  return failure('助手返回的数据暂不可读取，请刷新后重试', { code: 'AGENT_INVALID_RESPONSE' });
}

function plainObject(value) {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function statusMessage(status) {
  const messages = {
    400: '请检查任务描述、模型和所选资料', 401: '请先登录', 402: '灵石余额不足，尚未开始绘图', 403: '当前账号无权进行此操作',
    404: '任务或相关资料不存在', 408: '请求超时，请稍后重试', 409: '任务状态已变化，请刷新后重试',
    413: '文件超过大小限制', 415: '文件格式不受支持', 422: '请检查提交内容',
    428: '请完成此操作所需的账号验证', 429: '操作较多，请稍后重试',
  };
  return messages[status] || '助手服务暂不可用，请稍后重试';
}

function retryAfter(response) {
  const headers = response && response.header || {};
  const key = Object.keys(headers).find(name => name.toLowerCase() === 'retry-after');
  const seconds = key && /^\d{1,4}$/.test(String(headers[key])) ? Number(headers[key]) : 0;
  return Math.min(30000, Math.max(0, seconds * 1000));
}

function responseError(response, body) {
  const statusCode = Number(response && response.statusCode || 0);
  const code = plainObject(body) && Number.isSafeInteger(body.code) ? body.code : statusCode;
  // Never display proxy HTML, native request URLs, or an unbounded raw body.
  return failure(statusMessage(statusCode), { statusCode, code, retryAfterMs: retryAfter(response) });
}

function createOutcome(error) {
  if (error.outcome) return error;
  const rejected = new Set([400, 401, 403, 404, 409, 413, 415, 422, 428, 429]);
  error.outcome = rejected.has(error.statusCode) && !error.networkError && !error.sessionChanged ? 'rejected' : 'unknown';
  return error;
}

function headersFor(token, path, body, json = true) {
  const device = String(wx.getStorageSync('device_fingerprint') || '');
  const headers = paramsToHeaders(generateRequestParams(token, body, path, device));
  if (json) headers['Content-Type'] = 'application/json';
  return headers;
}

function queryPath(path, query) {
  const values = query || {};
  const parts = [];
  for (const name of Object.keys(values)) {
    if (values[name] !== undefined && values[name] !== null && values[name] !== '') {
      parts.push(encodeURIComponent(name) + '=' + encodeURIComponent(String(values[name])));
    }
  }
  return path + (parts.length ? '?' + parts.join('&') : '');
}

function request(path, method = 'GET', body = {}, query = {}, validate, timeout = 20000) {
  return new Promise((resolve, reject) => {
    const token = currentToken();
    if (!token) { reject(failure('请先登录', { statusCode: 401, outcome: 'rejected' })); return; }
    const fullPath = queryPath(path, query);
    let settled = false;
    const finish = (error, value) => {
      if (settled) return;
      settled = true;
      if (currentToken() !== token) { reject(sessionError()); return; }
      if (error) reject(error); else resolve(value);
    };
    try {
      wx.request({
        url: ORIGIN + fullPath, method, data: body,
        header: headersFor(token, fullPath, body), timeout,
        success(response) {
          if (currentToken() !== token) { finish(sessionError()); return; }
          const envelope = response && response.data;
          if (!(response.statusCode >= 200 && response.statusCode < 300) || !plainObject(envelope) || envelope.code !== 0) {
            finish(responseError(response, envelope)); return;
          }
          const data = envelope.data;
          if (!plainObject(data) || validate && !validate(data)) { finish(invalidResponse()); return; }
          finish(null, data);
        },
        fail(error) {
          finish(error && error.sessionChanged ? sessionError() : failure('网络不可用，请稍后重试', { code: 'AGENT_NETWORK_ERROR', networkError: true }));
        },
      });
    } catch (_) {
      finish(failure('网络请求未能完成，请稍后重试', { code: 'AGENT_NETWORK_ERROR', networkError: true }));
    }
  });
}

function pageQuery(query, maximum) {
  const result = {};
  if (query && query.cursor !== undefined && query.cursor !== '') {
    if (typeof query.cursor !== 'string' || query.cursor.length > 2048 || /[\u0000-\u001f\u007f]/.test(query.cursor)) {
      throw failure('分页参数无效', { statusCode: 400, outcome: 'rejected' });
    }
    result.cursor = query.cursor;
  }
  if (query && query.limit !== undefined) {
    if (!Number.isInteger(query.limit) || query.limit < 1 || query.limit > maximum) throw failure('分页参数无效', { statusCode: 400, outcome: 'rejected' });
    result.limit = query.limit;
  }
  return result;
}

function validPage(data, listName) {
  return Array.isArray(data[listName]) && typeof data.next_cursor === 'string' && typeof data.has_more === 'boolean'
    && (!data.has_more || data.next_cursor !== '');
}

function validReceipt(data) {
  return RUN.test(data.task_no) && CONVERSATION.test(data.conversation_id) && RUN_STATUSES.has(data.status) && typeof data.title === 'string';
}

async function listModels() {
  return request(PREFIX + '/models', 'GET', {}, {}, data => Array.isArray(data.models) && data.models.length <= 100
    && typeof data.default_model_code === 'string'
    && data.models.every(item => plainObject(item) && MODEL.test(item.model_code) && typeof item.display_name === 'string' && Array.isArray(item.capabilities))
    && (data.default_model_code === '' || data.models.some(item => item.model_code === data.default_model_code)));
}

async function getRun(taskNo) {
  validID(taskNo, RUN);
  return request(PREFIX + '/runs/' + taskNo, 'GET', {}, { view_version: 2 }, data => data.task_no === taskNo
    && CONVERSATION.test(data.conversation_id) && RUN_STATUSES.has(data.status) && validSequence(data.last_event_id)
    && plainObject(data.user_message) && plainObject(data.assistant_message)
    && Array.isArray(data.attachments) && Array.isArray(data.steps) && Array.isArray(data.artifacts));
}

const PAGE_BOOK_STATUSES = new Set(['outline', 'running', 'paused', 'failed', 'ready', 'merging', 'completed']);
const PAGE_STATUSES = new Set(['pending', 'running', 'passed', 'failed']);
const PAGE_KINDS = new Set(['cover', 'intro', 'plan', 'room', 'materials', 'comparison']);

function validPageBook(data, taskNo) {
  if (data.task_no !== taskNo || typeof data.title !== 'string' || !data.title.trim() || data.title.length > 256
    || !Number.isSafeInteger(data.revision) || data.revision < 1 || !PAGE_BOOK_STATUSES.has(data.status)
    || !Number.isSafeInteger(data.current) || data.current < 0 || !Number.isSafeInteger(data.done) || data.done < 0
    || !Number.isSafeInteger(data.total) || data.total < 1 || data.total > 256 || data.current > data.total || data.done > data.total
    || !Array.isArray(data.pages) || data.pages.length !== data.total
    || data.archived !== undefined && typeof data.archived !== 'boolean'
    || data.previous_revision !== undefined && (data.status !== 'failed' || !Number.isSafeInteger(data.previous_revision)
      || data.previous_revision < 1 || data.previous_revision >= data.revision)
    || data.review_note !== undefined && (typeof data.review_note !== 'string' || data.review_note.length > 500)) return false;
  let passed = 0;
  for (let i = 0; i < data.pages.length; i++) {
    const page = data.pages[i];
    if (!plainObject(page) || page.number !== i + 1 || !PAGE_KINDS.has(page.kind) || typeof page.title !== 'string'
      || !page.title.trim() || page.title.length > 256 || !PAGE_STATUSES.has(page.status) || typeof page.locked !== 'boolean'
      || !Number.isSafeInteger(page.attempts) || page.attempts < 0 || page.attempts > 100
      || !Number.isSafeInteger(page.version) || page.version < 0 || page.version > 10000
      || !Array.isArray(page.checks) || page.checks.length > 32 || page.checks.some(check => typeof check !== 'string' || check.length > 100)
      || !Array.isArray(page.sections) || page.sections.length > 64) return false;
    if (page.target_id !== undefined && (typeof page.target_id !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(page.target_id))) return false;
    if (page.error !== undefined && (typeof page.error !== 'string' || page.error.length > 500)) return false;
    if (page.sections.some(section => !plainObject(section) || !Number.isSafeInteger(section.index) || section.index < 0
      || typeof section.title !== 'string' || section.title.length > 256 || typeof section.content !== 'string' || utf8Size(section.content) > 32768)) return false;
    if (page.status === 'passed') passed++;
  }
  return data.done === passed && (data.error === undefined || typeof data.error === 'string' && data.error.length <= 500);
}

async function getPageBook(taskNo) {
  validID(taskNo, RUN);
  return request(PREFIX + '/runs/' + taskNo + '/page-book', 'GET', {}, {}, data => validPageBook(data, taskNo));
}

async function updatePageBook(taskNo, input) {
  validID(taskNo, RUN);
  const reject = () => { throw failure('请刷新方案册后重试', { statusCode: 400, outcome: 'rejected' }); };
  if (!plainObject(input) || !Number.isSafeInteger(input.revision) || input.revision < 1) reject();
  const action = input.action;
  if (!['start', 'pause', 'resume', 'retry', 'edit', 'lock', 'unlock', 'finish'].includes(action)) reject();
  const needsPage = ['retry', 'edit', 'lock', 'unlock'].includes(action);
  const keys = action === 'edit' ? ['action', 'revision', 'page', 'section', 'text'] : needsPage ? ['action', 'revision', 'page'] : ['action', 'revision'];
  if (Object.keys(input).length !== keys.length || Object.keys(input).some(key => !keys.includes(key))) reject();
  if (needsPage && (!Number.isSafeInteger(input.page) || input.page < 1 || input.page > 256)) reject();
  if (action === 'edit' && (!Number.isSafeInteger(input.section) || input.section < 0 || typeof input.text !== 'string'
    || !input.text.trim() || utf8Size(input.text) > 32768 || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(input.text))) reject();
  return request(PREFIX + '/runs/' + taskNo + '/page-book', 'POST', { ...input }, {}, data => validPageBook(data, taskNo));
}

async function reviewPlan(taskNo, form) {
  validID(taskNo, RUN);
  const path = PREFIX + '/runs/' + taskNo + '/design-plan';
  if (form) return request(path, 'PUT', form, {}, data => data.saved === true);
  return request(path, 'GET', {}, {}, data => typeof data.token === 'string' && data.token.length === 32
    && plainObject(data.style) && Number.isSafeInteger(data.unit) && data.unit >= 0
    && Array.isArray(data.floors) && data.floors.length > 0 && data.floors.length <= 256
    && data.floors.every(f => plainObject(f) && typeof f.id === 'string' && Array.isArray(f.rooms)));
}

async function listConversations(query) {
  return request(PREFIX + '/conversations', 'GET', {}, pageQuery(query, 50), data => validPage(data, 'items'));
}

async function getConversation(conversationId, query) {
  validID(conversationId, CONVERSATION);
  return request(PREFIX + '/conversations/' + conversationId, 'GET', {}, pageQuery(query, 5), data => plainObject(data.conversation)
    && data.conversation.conversation_id === conversationId && validPage(data, 'runs') && Array.isArray(data.messages) && Array.isArray(data.artifacts));
}

const previewTicket = /^[0-9]{10}\.[a-f0-9]{64}$/;
function normalizedMaterials(conversationId, slots) {
  validID(conversationId, CONVERSATION);
  const invalid = () => { throw failure('请检查所选资料', { statusCode: 400 }); };
  if (!Array.isArray(slots) || slots.length < 1 || slots.length > 12) invalid();
  const seen = new Set();
  const rows = slots.map(row => {
    if (!plainObject(row) || typeof row.slot_id !== 'string' || !/^[A-Za-z0-9_-]{1,32}$/.test(row.slot_id)
      || seen.has(row.slot_id) || !['floor_plan', 'room'].includes(row.type)
      || Object.keys(row).some(key => !['slot_id', 'type', 'attachment_id', 'artifact_id'].includes(key))
      || ('attachment_id' in row && 'artifact_id' in row)) invalid();
    seen.add(row.slot_id);
    const out = { slot_id: row.slot_id, type: row.type };
    if ('attachment_id' in row) { validID(row.attachment_id, ATTACHMENT); out.attachment_id = row.attachment_id; }
    if ('artifact_id' in row) { validID(row.artifact_id, ARTIFACT); out.artifact_id = row.artifact_id; }
    return out;
  });
  return rows;
}

async function checkMaterials(conversationId, slots) {
  const rows = normalizedMaterials(conversationId, slots);
  return request(PREFIX + '/conversations/' + conversationId + '/check-materials', 'POST', { slots: rows }, {}, data =>
    Array.isArray(data.slots) && data.slots.length === rows.length && data.slots.every((item, i) =>
      plainObject(item) && item.slot_id === rows[i].slot_id && ['ready', 'missing', 'unverified', 'duplicate', 'over_limit'].includes(item.status)
      && ((!rows[i].artifact_id && !rows[i].attachment_id) === (item.status === 'missing')))
    && data.complete === data.slots.every(item => item.status === 'ready')
    && (data.preview_ticket === undefined || data.complete && typeof data.preview_ticket === 'string' && previewTicket.test(data.preview_ticket)));
}

async function previewMaterials(conversationId, slots, names, ticket, notes = {}) {
  const rows = normalizedMaterials(conversationId, slots);
  if (rows.some(row => !row.attachment_id && !row.artifact_id) || !Array.isArray(names) || rows.length !== names.length
    || names.some(s => typeof s !== 'string' || Array.from(s).length > 24 || /[\/\\\u0000-\u001f\u007f]/.test(s))
    || typeof ticket !== 'string' || !previewTicket.test(ticket)) throw failure('请重新核对清单和名称', { statusCode: 400 });
  const token = currentToken();
  if (!token) throw sessionError();
  const body = { slots: rows, names: names.slice(), ticket };
  if (!plainObject(notes)) throw invalidResponse();
  const selected = Object.keys(notes);
  if (selected.length) {
    body.notes = {};
    for (const id of selected) {
      const row = rows.find(item => item.slot_id === id);
      if (!row || !row.artifact_id || typeof notes[id] !== 'string' || !notes[id].trim() || Array.from(notes[id]).length > 240) throw invalidResponse();
      body.notes[id] = notes[id];
    }
  }
  const path = PREFIX + '/conversations/' + conversationId + '/preview-materials';
  return new Promise((resolve, reject) => {
    wx.request({
      url: ORIGIN + path, method: 'POST', header: headersFor(token, path, body), data: body,
      responseType: 'arraybuffer', timeout: 45000,
      success(response) {
        if (currentToken() !== token) { reject(sessionError()); return; }
        if (!response || response.statusCode !== 200) {
          const error = responseError(response);
          if (error.statusCode === 422) {
            const headers = response.header || {};
            const key = Object.keys(headers).find(name => name.toLowerCase() === 'x-agent-preview-text');
            const mark = /^([1-9]|1[0-2]):(title|note)$/.exec(key && String(headers[key]) || '');
            if (mark && Number(mark[1]) <= rows.length) error.previewText = { slot: Number(mark[1]), field: mark[2] };
          }
          reject(error); return;
        }
        const bytes = response.data;
        if (Object.prototype.toString.call(bytes) !== '[object ArrayBuffer]' || bytes.byteLength < 8 || bytes.byteLength > 12 * 1024 * 1024
          || new Uint8Array(bytes, 0, 5).join(',') !== '37,80,68,70,45') { reject(invalidResponse()); return; }
        resolve(bytes);
      },
      fail() { reject(currentToken() === token ? failure('网络不可用，请稍后重试') : sessionError()); },
    });
  });
}


const materialVersionID = /^[a-zA-Z0-9_-]{1,32}$/;
const materialVersionCursor = /^[1-9][0-9]{0,9}\.[a-f0-9]{64}$/;
function materialVersionNo(value) { return Number.isSafeInteger(value) && value >= 1 && value <= 64; }
function materialVersionPath(conversation, version) {
  const path = PREFIX + '/conversations/' + validID(conversation, CONVERSATION) + '/material-versions';
  if (version === undefined) return path;
  if (!materialVersionNo(version)) throw failure('无效的方案版本', { statusCode: 400 });
  return path + '/' + version;
}
function materialVersionHeader(data) {
  return plainObject(data) && materialVersionNo(data.version) && typeof data.created_at === 'string'
    && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$/.test(data.created_at)
    && Number.isFinite(Date.parse(data.created_at));
}
function materialVersionDetail(data) {
  if (!materialVersionHeader(data) || !Array.isArray(data.slots)) return false;
  if (data.source_status === 'needs_review') return data.slots.length === 0
    && Object.keys(data).sort().join(',') === 'created_at,slots,source_status,version';
  return (data.source_status === undefined || data.source_status === 'verified') && data.slots.length >= 1 && data.slots.length <= 12
    && data.slots.every(slot => plainObject(slot) && materialVersionID.test(slot.slot_id || '') && ['floor_plan','room'].includes(slot.type)
      && typeof slot.name === 'string' && Array.from(slot.name).length <= 24
      && (ATTACHMENT.test(slot.image_id || '') || ARTIFACT.test(slot.image_id || ''))
      && (slot.type === 'floor_plan' ? !slot.floor_slot_id : materialVersionID.test(slot.floor_slot_id || '')));
}
function normalizeMaterialVersion(data) {
  if (data.source_status !== 'needs_review') return data;
  return {version:data.version,created_at:data.created_at,source_status:'needs_review',slots:[]};
}
async function listMaterialVersions(conversation, cursor = '') {
  if (cursor && !materialVersionCursor.test(cursor)) throw invalidResponse();
  return request(materialVersionPath(conversation), 'GET', {}, {cursor}, data =>
    Array.isArray(data.versions) && data.versions.length <= 6 && data.versions.every(materialVersionHeader)
    && (data.next_cursor === undefined || materialVersionCursor.test(data.next_cursor))
    && (data.can_save === undefined || typeof data.can_save === 'boolean'));
}
async function getMaterialVersion(conversation, version) {
  return normalizeMaterialVersion(await request(materialVersionPath(conversation, version), 'GET', {}, {}, data => materialVersionDetail(data) && data.version === version));
}
async function saveMaterialVersion(conversation, command) {
  if (!plainObject(command) || command.save !== true || !/^[a-f0-9]{32}$/.test(command.request_id || '')) throw invalidResponse();
  return normalizeMaterialVersion(await request(materialVersionPath(conversation), 'POST', command, {}, data => materialVersionDetail(data) && data.version === command.base_version+1, 82000));
}
function getMaterialVersionPDF(conversation, version) {
  const path = materialVersionPath(conversation, version) + '/pdf', token = currentToken();
  return new Promise((resolve, reject) => {
    if (!token) { reject(sessionError()); return; }
    wx.request({
      url: ORIGIN + path, method: 'GET', header: headersFor(token, path, {}), responseType: 'arraybuffer', timeout: 25000,
      success(response) {
        if (currentToken() !== token) { reject(sessionError()); return; }
        if (!response || response.statusCode !== 200) { reject(responseError(response)); return; }
        const bytes = response.data;
        if (Object.prototype.toString.call(bytes) !== '[object ArrayBuffer]' || bytes.byteLength < 8 || bytes.byteLength > 12 * 1024 * 1024
          || new Uint8Array(bytes, 0, 5).join(',') !== '37,80,68,70,45') { reject(invalidResponse()); return; }
        resolve(bytes);
      },
      fail() { reject(currentToken() === token ? failure('网络不可用，请稍后重试') : sessionError()); },
    });
  });
}


function normalizedCreate(input) {
  const reject = () => { throw failure('请检查任务描述、模型和所选资料', { statusCode: 400, code: 'AGENT_INVALID_INPUT', outcome: 'rejected' }); };
  if (!plainObject(input)) reject();
  const allowed = new Set(['client_request_id', 'conversation_id', 'prompt', 'attachment_ids', 'model_code', 'source_artifact_id', 'project_id', 'project_note_ids', 'template_ids', 'web_query']);
  if (Object.keys(input).some(key => !allowed.has(key))) reject();
  const prompt = typeof input.prompt === 'string' ? input.prompt.trim() : '';
  if (!/^[A-Za-z0-9_-]{8,64}$/.test(input.client_request_id || '') || !MODEL.test(input.model_code || '')
    || !prompt || utf8Size(prompt) > 8192 || /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(prompt)) reject();
  const attachments = input.attachment_ids == null ? [] : input.attachment_ids;
  if (!Array.isArray(attachments) || attachments.length > 5 || attachments.some(value => typeof value !== 'string' || !ATTACHMENT.test(value)) || new Set(attachments).size !== attachments.length) reject();
  const conversation = input.conversation_id == null ? '' : input.conversation_id;
  const source = input.source_artifact_id == null ? '' : input.source_artifact_id;
  const project = input.project_id == null ? '' : input.project_id;
  if (conversation !== '' && (typeof conversation !== 'string' || !CONVERSATION.test(conversation))) reject();
  if (source !== '' && (typeof source !== 'string' || !ARTIFACT.test(source) || !conversation)) reject();
  if (typeof project !== 'string' || project && !/^[A-Za-z0-9_-]{8,128}$/.test(project)) throw failure('项目参数无效', { statusCode: 400, outcome: 'rejected' });
  const normalized = { client_request_id: input.client_request_id, conversation_id: conversation, prompt, attachment_ids: attachments.slice(), model_code: input.model_code, source_artifact_id: source };
  if (!validReferences(input, utf8Size)) reject();
  if (input.project_note_ids?.length) normalized.project_note_ids = input.project_note_ids.slice();
  if (input.template_ids?.length) normalized.template_ids = input.template_ids.slice();
  if (input.web_query) normalized.web_query = input.web_query.trim();
  if (project) normalized.project_id = project;
  return normalized;
}

async function createRun(input) {
  try {
    const body = normalizedCreate(input);
    return await request(PREFIX + '/runs', 'POST', body, {}, validReceipt);
  } catch (error) {
    throw createOutcome(error);
  }
}

function validNotificationTemplate(value) {
  return typeof value === 'string' && /^[A-Za-z0-9_-]{8,128}$/.test(value);
}

async function getNotificationSettings(taskNo = '') {
  if (taskNo !== '') validID(taskNo, RUN);
  return request(PREFIX + '/notification-settings', 'GET', {}, { task_no: taskNo }, data =>
    typeof data.enabled === 'boolean' && typeof data.subscribed === 'boolean'
      && (data.enabled ? validNotificationTemplate(data.template_id) : data.template_id === ''));
}

async function subscribeRun(taskNo, templateId) {
  validID(taskNo, RUN);
  if (!validNotificationTemplate(templateId)) throw failure('当前提醒模板不可用', { statusCode: 400 });
  return request(PREFIX + '/runs/' + taskNo + '/subscribe', 'POST', { template_id: templateId }, {},
    data => data.task_no === taskNo && data.subscribed === true);
}

async function confirmImages(taskNo, quote) {
  validID(taskNo, RUN);
  if (!quote || typeof quote.quote_id !== 'string' || !/^[a-f0-9]{64}$/.test(quote.quote_id)
    || !Number.isSafeInteger(quote.count) || quote.count < 1 || quote.count > 3
    || !Number.isSafeInteger(quote.unit_stones) || quote.unit_stones < 0 || !Number.isSafeInteger(quote.count * quote.unit_stones)) {
    throw failure('绘图确认信息已变化，请刷新任务', { statusCode: 400 });
  }
  const body = { quote_id: quote.quote_id, count: quote.count, unit_stones: quote.unit_stones };
  return request(PREFIX + '/runs/' + taskNo + '/confirm-images', 'POST', body, {}, data => validReceipt(data) && data.task_no === taskNo);
}

async function cancelRun(taskNo) {
  validID(taskNo, RUN);
  return request(PREFIX + '/runs/' + taskNo + '/cancel', 'POST', {}, {}, data => validReceipt(data) && data.task_no === taskNo);
}

function validProjectID(value) {
  if (typeof value !== 'string' || !/^[A-Za-z0-9_-]{8,128}$/.test(value)) throw failure('项目编号无效', { statusCode: 400, outcome: 'rejected' });
  return value;
}

async function bindProject(conversationId, projectId) {
  validID(conversationId, CONVERSATION); validProjectID(projectId);
  return request(PREFIX + '/conversations/' + conversationId + '/project-binding', 'POST', { project_id: projectId }, {}, data => data.conversation_id === conversationId && data.project_id === projectId && typeof data.source === 'string');
}

async function getProjectContext(conversationId) {
  validID(conversationId, CONVERSATION);
  return request(PREFIX + '/conversations/' + conversationId + '/project-context', 'GET', {}, {}, data => data.conversation_id === conversationId && typeof data.project_id === 'string');
}

async function searchTemplates(keyword) {
  if (typeof keyword !== 'string' || !keyword.trim() || Array.from(keyword).length > 60) throw failure('请输入不超过 60 字的模板关键词');
  return request('/api/v1/miniprogram/templates/search', 'GET', {}, { keyword: keyword.trim(), page: 1, page_size: 8 }, data => Array.isArray(data.list));
}

const personalKey = 'personal_preference';

async function listPreferences() {
  return request(PREFIX + '/preferences', 'GET', {}, {}, data => Array.isArray(data.items));
}

async function savePersonalPreference(text) {
  if (typeof text !== 'string' || !text.trim() || Array.from(text).length > 512) throw failure('请输入不超过 512 字的个人偏好');
  return request(PREFIX + '/preferences', 'PUT', { key: personalKey, value: { text: text.trim() } }, {},
    data => data.key === personalKey && typeof data.value?.text === 'string');
}

async function deletePersonalPreference() {
  return request(PREFIX + '/preferences/' + personalKey, 'DELETE', {}, {}, data => data.deleted === true);
}

async function listProjectPreferences(projectId) {
  validProjectID(projectId);
  return request(PREFIX + '/projects/' + projectId + '/preferences', 'GET', {}, {}, data => Array.isArray(data.items));
}

async function saveProjectPreference(projectId, key, value) {
  validProjectID(projectId);
  if (typeof key !== 'string' || !/^[a-z][a-z0-9_]{0,63}$/.test(key) || !plainObject(value) && !Array.isArray(value)) throw failure('偏好参数无效', { statusCode: 400, outcome: 'rejected' });
  return request(PREFIX + '/projects/' + projectId + '/preferences', 'PUT', { key, value }, {}, data => data.key === key && (plainObject(data.value) || Array.isArray(data.value)));
}

async function deleteProjectPreference(projectId, key) {
  validProjectID(projectId);
  if (typeof key !== 'string' || !/^[a-z][a-z0-9_]{0,63}$/.test(key)) throw failure('偏好参数无效', { statusCode: 400, outcome: 'rejected' });
  return request(PREFIX + '/projects/' + projectId + '/preferences/' + key, 'DELETE', {}, {}, data => data.deleted === true);
}

async function getAttachment(attachmentId) {
  validID(attachmentId, ATTACHMENT);
  return request(PREFIX + '/attachments/' + attachmentId, 'GET', {}, {}, data => data.attachment_id === attachmentId && typeof data.file_name === 'string');
}

async function pdfReference(attachmentId, page, requestID) {
  validID(attachmentId, ATTACHMENT);
  if (!Number.isInteger(page) || page < 1 || page > 500 || !/^[A-Za-z0-9_-]{8,64}$/.test(requestID || '')) throw failure('请检查 PDF 页码', { statusCode: 400 });
  // Bind all three fields to the signed path without exposing the private file ID there.
  const selection = require('./crypto-js/src/sha256.js')(attachmentId + ':' + page + ':' + requestID).toString();
  return request(PREFIX + '/attachments/pdf-page', 'POST', { attachment_id: attachmentId, page, client_request_id: requestID }, { selection }, data =>
    ATTACHMENT.test(data.attachment_id) && data.attachment_id !== attachmentId && data.status === 'ready'
    && data.file_kind === 'image' && data.mime_type === 'image/png' && typeof data.file_name === 'string'
    && Number.isSafeInteger(data.file_size) && data.file_size > 0 && data.file_size <= 10 * 1024 * 1024);
}

async function deleteAttachment(attachmentId) {
  validID(attachmentId, ATTACHMENT);
  return request(PREFIX + '/attachments/' + attachmentId, 'DELETE', {}, {}, data => data.deleted === true);
}

function newClientRequestID() {
  requestSequence = (requestSequence + 1) % 0x7fffffff;
  // A deduplication identifier, not an authentication credential. Randomness
  // separates simultaneous requests from different devices of the same user.
  return 'agent_' + Date.now().toString(36) + '_' + requestSequence.toString(36) + '_' + Math.random().toString(36).slice(2, 14) + Math.random().toString(36).slice(2, 14);
}

function isUncertainCreateError(error) { return !!error && error.outcome === 'unknown'; }

function uploadName(value) {
  if (typeof value !== 'string') throw failure('请选择有效文件', { statusCode: 400 });
  const name = value.trim();
  if (!name || utf8Size(name) > 200 || /[\\/\u0000-\u001f\u007f\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff]/.test(name)) throw failure('文件名无效', { statusCode: 400 });
  const match = /\.([a-z0-9]+)$/i.exec(name);
  if (!match || match.index === 0) throw failure('文件格式不受支持', { statusCode: 415 });
  const extension = match[1].toLowerCase();
  const limits = { pdf: 20 << 20, png: 10 << 20, jpg: 10 << 20, jpeg: 10 << 20, webp: 10 << 20, txt: 2 << 20, md: 2 << 20 };
  if (!limits[extension]) throw failure('支持 PDF、JPG/PNG/WebP 和 TXT/MD 文件', { statusCode: 415 });
  return { name, limit: limits[extension] };
}

function fsOperation(fs, operation, input) {
  return new Promise((resolve, reject) => {
    try { fs[operation]({ ...input, success: resolve, fail: () => reject(failure('文件读取失败，请重新选择', { code: 'AGENT_LOCAL_FILE_ERROR' })) }); }
    catch (_) { reject(failure('文件读取失败，请重新选择', { code: 'AGENT_LOCAL_FILE_ERROR' })); }
  });
}

function uploadAttachment(input) {
  const token = currentToken();
  const selection = { filePath: input && input.filePath, fileName: input && input.fileName, conversationId: input && input.conversationId };
  let task = null;
  let fs = null;
  let directory = '';
  let directoryCreated = false;
  let stagedFile = '';
  let preparing = true;
  let finished = false;
  let cleaning = false;
  let outcome;
  let resolvePromise;
  let rejectPromise;
  const progressHandlers = new Set();
  const promise = new Promise((resolve, reject) => { resolvePromise = resolve; rejectPromise = reject; });
  const cleanup = async () => {
    if (cleaning || preparing || !finished) return;
    cleaning = true;
    if (fs && stagedFile) { try { await fsOperation(fs, 'unlink', { filePath: stagedFile }); } catch (_) {} }
    if (fs && directoryCreated) { try { await fsOperation(fs, 'rmdir', { dirPath: directory, recursive: true }); } catch (_) {} }
    progressHandlers.clear();
  };
  const finish = (error, data) => {
    if (finished) return;
    finished = true;
    outcome = error;
    // Reject immediately on cancellation even if a native file copy is still
    // completing. The preparation finally block removes any late-created file.
    if (error) rejectPromise(error); else resolvePromise(data);
    void cleanup();
  };
  const unchanged = () => token !== '' && token === currentToken();
  const abort = () => {
    if (finished) return;
    finish(failure('已取消上传', { code: 'AGENT_UPLOAD_ABORTED', aborted: true }));
    if (task && typeof task.abort === 'function') task.abort();
  };

  Promise.resolve().then(async () => {
    try {
      if (finished) return;
      if (!token) throw failure('请先登录', { statusCode: 401 });
      if (!unchanged()) throw sessionError();
      const selected = uploadName(selection.fileName);
      if (typeof selection.filePath !== 'string' || !selection.filePath || selection.filePath.length > 2048 || selection.filePath.includes('\0')) throw failure('请选择有效文件', { statusCode: 400 });
      const conversation = selection.conversationId || '';
      if (conversation) validID(conversation, CONVERSATION);
      if (!wx.env || !wx.env.USER_DATA_PATH || typeof wx.getFileSystemManager !== 'function') throw failure('当前环境无法读取文件，请更新微信后重试', { code: 'AGENT_FILE_UNSUPPORTED' });
      fs = wx.getFileSystemManager();
      const info = await fsOperation(fs, 'getFileInfo', { filePath: selection.filePath });
      if (finished) return;
      if (!unchanged()) throw sessionError();
      if (!Number.isSafeInteger(info.size) || info.size < 1 || info.size > selected.limit) throw failure('文件为空或超过大小限制', { statusCode: 413 });
      directory = wx.env.USER_DATA_PATH + '/agent-upload-' + newClientRequestID();
      await fsOperation(fs, 'mkdir', { dirPath: directory, recursive: false });
      directoryCreated = true;
      if (finished) return;
      if (!unchanged()) throw sessionError();
      stagedFile = directory + '/' + selected.name;
      await fsOperation(fs, 'copyFile', { srcPath: selection.filePath, destPath: stagedFile });
      if (finished) return;
      if (!unchanged()) throw sessionError();
      const path = PREFIX + '/attachments';
      task = wx.uploadFile({
        url: ORIGIN + path, filePath: stagedFile, name: 'file',
        header: headersFor(token, path, {}, false), timeout: 100000,
        formData: conversation ? { purpose: 'user_input', conversation_id: conversation } : { purpose: 'user_input' },
        success(response) {
          if (finished) return;
          if (!unchanged()) { finish(sessionError()); return; }
          let envelope;
          try { envelope = JSON.parse(response.data || ''); } catch (_) { finish(invalidResponse()); return; }
          if (!(response.statusCode >= 200 && response.statusCode < 300) || !plainObject(envelope) || envelope.code !== 0) {
            try { require('./profile-request-guard').handleProfileAccessResponse(response.statusCode, envelope, token); } catch (_) {}
            finish(responseError(response, envelope)); return;
          }
          const data = envelope.data;
          if (!plainObject(data) || !ATTACHMENT.test(data.attachment_id) || typeof data.file_name !== 'string' || data.status !== 'ready') { finish(invalidResponse()); return; }
          finish(null, data);
        },
        fail() { finish(unchanged() ? failure('上传网络异常，请稍后重试', { code: 'AGENT_NETWORK_ERROR', networkError: true }) : sessionError()); },
      });
      if (task && typeof task.onProgressUpdate === 'function') task.onProgressUpdate(progress => {
        if (finished) return;
        if (!unchanged()) { finish(sessionError()); if (task && task.abort) task.abort(); return; }
        const value = { progress: Math.max(0, Math.min(100, Number(progress.progress) || 0)), totalBytesSent: Math.max(0, Number(progress.totalBytesSent) || 0), totalBytesExpectedToSend: Math.max(0, Number(progress.totalBytesExpectedToSend) || 0) };
        for (const handler of progressHandlers) { try { handler(value); } catch (_) {} }
      });
      if (finished && outcome && task && typeof task.abort === 'function') task.abort();
    } catch (error) {
      finish(error && (typeof error.code === 'string' && error.code.startsWith('AGENT_') || error.statusCode >= 400 && error.statusCode < 500)
        ? error : failure('上传暂不可用，请稍后重试', { code: 'AGENT_UPLOAD_ERROR' }));
    }
    finally { preparing = false; await cleanup(); }
  });

  return { promise, abort, onProgress(handler) { if (typeof handler === 'function' && !finished) progressHandlers.add(handler); return () => progressHandlers.delete(handler); } };
}

module.exports = { listMaterialVersions, getMaterialVersion, saveMaterialVersion, getMaterialVersionPDF, reviewPlan, getPageBook, updatePageBook, searchTemplates, listPreferences, savePersonalPreference, deletePersonalPreference, previewMaterials, checkMaterials, listModels, getRun, listConversations, getConversation, createRun, confirmImages, cancelRun, getNotificationSettings, subscribeRun, bindProject, getProjectContext, listProjectPreferences, saveProjectPreference, deleteProjectPreference, getAttachment, pdfReference, deleteAttachment, uploadAttachment, newClientRequestID, isUncertainCreateError };
export {};
