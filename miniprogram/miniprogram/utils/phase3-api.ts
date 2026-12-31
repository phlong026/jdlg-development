// @ts-nocheck
'use strict';

const ORIGIN = 'https://api.jiadilingguang.com';
const WORKBENCH = '/api/v1/miniprogram/workbench';
const IMPORTS = WORKBENCH + '/imports';
const MY_SHARES = '/api/v1/miniprogram/tracking/my-shares';
const MY_VISITORS = '/api/v1/miniprogram/tracking/my-visitors';
const MY_VISITS = '/api/v1/miniprogram/tracking/my-visits';
const MY_CONTENT_STATS = '/api/v1/miniprogram/tracking/my-content-stats';
const PROJECT_NOTES = '/api/v1/miniprogram/project-notes';
let mutationSequence = 0;

function authHeaders(path, body, json = true) {
  const token = String(wx.getStorageSync('token') || '');
  if (!token) throw Object.assign(new Error('请先登录'), { statusCode: 401 });
  const auth = require('./parameter');
  const device = String(wx.getStorageSync('device_fingerprint') || '');
  const headers = auth.paramsToHeaders(auth.generateRequestParams(token, body || {}, path, device));
  if (json) headers['Content-Type'] = 'application/json';
  return headers;
}

function queryString(values) {
  const fields = [];
  Object.keys(values || {}).forEach(key => {
    const value = values[key];
    if (value !== undefined && value !== null && String(value) !== '') fields.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(value)));
  });
  return fields.length ? '?' + fields.join('&') : '';
}

function responseError(response, fallback) {
  const data = response && response.data || {};
  return Object.assign(new Error(data.msg || fallback), { statusCode: response && response.statusCode || 0, code: data.code, authorization: data.data && data.data.authorization });
}

function request(path, method = 'GET', body = {}, query = {}, timeout = 10000, networkMessage = '网络不可用，请检查连接', crmGrant) {
  const fullPath = path + queryString(query);
  const layoutHeaders = path === WORKBENCH + '/contents' || path.startsWith(WORKBENCH + '/contents/')
    ? { 'X-JDLG-Article-Layout': 'backgrounds-v1' } : {};
  if (crmGrant && path.startsWith('/api/v1/miniprogram/designer-crm/team/')) layoutHeaders['X-CRM-Grant-Version'] = String(crmGrant);
  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + fullPath, method, data: body, header: Object.assign(authHeaders(fullPath, body), layoutHeaders), timeout,
    success(response) {
      const data = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && data.code === 0) resolve(data.data || {});
      else reject(responseError(response, '请求失败，请稍后重试'));
    },
    fail() { reject(Object.assign(new Error(networkMessage), { networkError: true })); },
  }));
}

// All fields and chunks share one 20s server deadline. Leave 10s for the
// signed request, commit and response. Never retry a write automatically.
function moderatedPost(path, body) {
  return request(path, 'POST', body, {}, 30000, '提交结果未确认，请先刷新核对');
}

// Company dates use China business time. Expiry is exclusive; the last included
// day is displayed without letting the device clock decide access rights.
function authorizationDate(value, exclusiveEnd = false) {
  const timestamp = Date.parse(String(value || ''));
  if (!Number.isFinite(timestamp)) return '';
  const date = new Date(timestamp + 8 * 60 * 60 * 1000 - (exclusiveEnd ? 1 : 0));
  return [date.getUTCFullYear(), String(date.getUTCMonth() + 1).padStart(2, '0'), String(date.getUTCDate()).padStart(2, '0')].join('.');
}

function presentWorkbenchAuthorization(value) {
  const input = value || {};
  const titles = {
    active: '机构授权生效中', unauthorized: '设计师工作台未授权', not_started: '工作台授权尚未生效',
    expired: '工作台授权已到期', organization_disabled: '机构授权已暂停',
    member_disabled: '工作台账号授权已停用', account_banned: '当前账号已被封禁',
  };
  const known = Object.prototype.hasOwnProperty.call(titles, input.status);
  const allowed = known && input.status === 'active' && input.allowed === true;
  const status = known && (input.status !== 'active' || allowed) ? input.status : 'unavailable';
  return Object.assign({}, input, {
    allowed, status,
    title: allowed ? titles.active : (titles[status] || '暂时无法确认工作台授权'),
    message: String(input.message || (allowed ? '授权期内工作台功能无需额外付费' : '请联系平台管理员开通或恢复工作台授权。')),
    starts_text: authorizationDate(input.starts_at), expires_text: authorizationDate(input.expires_at, true),
  });
}

async function workbenchAuthorization() {
  return presentWorkbenchAuthorization(await request('/api/v1/miniprogram/workbench-authorization'));
}

async function workbenchContext(query) {
  const context = await request(WORKBENCH + '/context', 'GET', {}, query);
  const owners = context.owners || [];
  const labels = new Map((context.owner_choices || []).map(item => [item.owner_id, String(item.display_name || '').trim()]));
  // Keep presentation aligned with authorized IDs, including during a staged server rollout.
  return Object.assign({}, context, {
    owner_choices: owners.map((owner_id, index) => ({
      owner_id,
      display_name: labels.get(owner_id) || (owners.length === 1 ? '我的内容' : '内容归属 ' + (index + 1)),
    })),
  });
}
function listContents(query) { return request(WORKBENCH + '/contents', 'GET', {}, query); }
function getContent(id) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id)); }
function getManagedContentVersion(id, version) {
  return request(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/versions/' + encodeURIComponent(version));
}
function getDocumentPreview(id) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/document-preview', 'GET', {}, {}, 60000); }
function listWorkbenchMedia(query) { return request(WORKBENCH + '/media', 'GET', {}, query); }
function saveContent(draft, id) { return request(WORKBENCH + '/contents' + (id ? '/' + encodeURIComponent(id) : ''), id ? 'PATCH' : 'POST', draft); }
function deleteCreatedContent(id, revision) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/delete', 'POST', { expected_revision: Number(revision) }); }
function deleteContentDraft(id, revision) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id), 'DELETE', { expected_revision: Number(revision) }); }
function previewContent(id, revision, timeout) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/preview', 'POST', { expected_revision: revision }, {}, timeout); }
function publishContent(id, revision, previewToken, key) { return moderatedPost(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/publish', { expected_revision: revision, preview_token: previewToken, idempotency_key: key }); }
function revokeContent(id, revision, reason, key) { return request(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/revoke', 'POST', { expected_revision: revision, reason, idempotency_key: key }); }
function mySharesContext() { return request(MY_SHARES + '/context'); }
function listMyShares(query) { return request(MY_SHARES, 'GET', {}, query); }
function deleteMyShare(id) { return request(MY_SHARES + '/' + encodeURIComponent(id), 'DELETE'); }
function listMyShareVisits(id, query) { return request(MY_SHARES + '/' + encodeURIComponent(id) + '/visits', 'GET', {}, query); }
function listMyVisitors(query) { return request(MY_VISITORS, 'GET', {}, query); }
function listMyVisits(query) { return request(MY_VISITS, 'GET', {}, query); }
function listMyVisitorEntries(visitor, query) { return request(MY_VISITORS + '/entries', 'GET', {}, Object.assign({ visitor: visitor }, query || {})); }
function convertMyVisitorToLead(visitor, window = {}) { return request(MY_VISITORS + '/lead', 'POST', { visitor }, window); }
function listMyContentStats(query) { return request(MY_CONTENT_STATS, 'GET', {}, query); }
function importCapabilities() { return request(IMPORTS + '/capabilities'); }
function listImports() { return request(IMPORTS); }
function submitImport(input) { return request(IMPORTS, 'POST', input); }
function reuseContent(input) { return request(WORKBENCH + '/reuse-content', 'POST', input); }
function getImport(id) { return request(IMPORTS + '/' + encodeURIComponent(id)); }
function retryImport(id) { return request(IMPORTS + '/' + encodeURIComponent(id) + '/retry', 'POST', {}); }
function deleteImport(id) { return request(IMPORTS + '/' + encodeURIComponent(id), 'DELETE'); }

function listNativeReferenceCandidates(query) { return request(WORKBENCH + '/native-reference-candidates', 'GET', {}, query); }
function listNativeReferences(query) { return request(WORKBENCH + '/native-references', 'GET', {}, query); }
function saveNativeReference(id, version, key) { return request(WORKBENCH + '/native-references', 'POST', { content_id: id, content_version: Number(version), idempotency_key: key }); }
function deleteNativeReference(id) { return request(WORKBENCH + '/native-references/' + encodeURIComponent(id), 'DELETE'); }
function getNativeReferenceTarget(id) { return request(WORKBENCH + '/native-references/' + encodeURIComponent(id) + '/target'); }

function projectNotePath(path) { return PROJECT_NOTES + path; }
function listProjectNoteProjects(query) { return request(projectNotePath('/projects'), 'GET', {}, query); }
function createProjectNoteProject(input) { return request(projectNotePath('/projects'), 'POST', input); }
function updateProjectNoteProject(id, patch) { return request(projectNotePath('/projects/' + encodeURIComponent(id)), 'PATCH', patch); }
function getProjectNoteHistory(id, type, query) { return request(projectNotePath('/projects/' + encodeURIComponent(id) + '/history/' + encodeURIComponent(type)), 'GET', {}, query); }
function getSharedProjectNoteHistory(token, type, query) { return request(projectNotePath('/shared/' + encodeURIComponent(token) + '/history/' + encodeURIComponent(type)), 'GET', {}, query); }
function getProjectNoteFeedback(id, feedbackID) { return request(projectNotePath('/projects/' + encodeURIComponent(id) + '/feedback/' + encodeURIComponent(feedbackID))); }
function getProjectNote(id, noteID) { return request(projectNotePath('/projects/' + encodeURIComponent(id) + '/notes/' + encodeURIComponent(noteID))); }
function getProjectNoteProject(id) { return request(projectNotePath('/projects/' + encodeURIComponent(id))); }
function listProjectNoteMembers(projectID, query) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/members'), 'GET', {}, query); }
function listProjectNoteVersionShares(projectID, versionID, query) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/versions/' + encodeURIComponent(versionID) + '/shares'), 'GET', {}, query); }
function getProjectNoteVersion(projectID, versionID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/versions/' + encodeURIComponent(versionID))); }
function createProjectInvitation(projectID, expiresAt, key) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-invitations'), 'POST', { expires_at: expiresAt, idempotency_key: key }); }
function listProjectInvitations(projectID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-invitations')); }
function revokeProjectInvitation(projectID, invitationID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-invitations/' + encodeURIComponent(invitationID)), 'DELETE'); }
function revokeAllProjectInvitations(projectID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-invitations/revoke-all'), 'POST', {}); }
function getProjectInvitation(token) { return request(projectNotePath('/member-invitations/' + encodeURIComponent(token))); }
function applyProjectInvitation(token, key) { return request(projectNotePath('/member-invitations/' + encodeURIComponent(token) + '/apply'), 'POST', { idempotency_key: key }); }
function listProjectJoinRequests(projectID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-requests')); }
function approveProjectJoinRequest(projectID, requestID, key) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/member-requests/' + encodeURIComponent(requestID) + '/approve'), 'POST', { idempotency_key: key }); }
function revokeProjectNoteMember(projectID, accountID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/members/' + encodeURIComponent(accountID)), 'DELETE', {}); }
function setProjectNoteConfirmer(projectID, accountID) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/confirmer'), 'PUT', { account_id: Number(accountID) }); }
function createProjectNote(projectID, draft) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/notes'), 'POST', draft); }
function copyProjectNote(noteID, revision) { return request(projectNotePath('/notes/' + encodeURIComponent(noteID) + '/copy'), 'POST', { expected_revision: Number(revision) }); }
function deleteProjectNoteProject(projectID, revision) { return request(projectNotePath('/projects/' + encodeURIComponent(projectID)), 'DELETE', { expected_revision: Number(revision) }); }
function deleteProjectNote(noteID, revision) { return request(projectNotePath('/notes/' + encodeURIComponent(noteID)), 'DELETE', { expected_revision: Number(revision) }); }
function saveProjectNote(noteID, draft) { return request(projectNotePath('/notes/' + encodeURIComponent(noteID)), 'PATCH', draft); }
function freezeProjectNoteVersion(noteID, revision) { return request(projectNotePath('/notes/' + encodeURIComponent(noteID) + '/versions'), 'POST', { expected_revision: Number(revision) }); }
// mode 省略或 'live'：实时链接，客户打开始终是这篇笔记最新发出的版本；'fixed'：固定在所选版本，服务端用「不带 mode」表示。
function createProjectNoteShare(versionID, expiresAt, key, mode) { return request(projectNotePath('/versions/' + encodeURIComponent(versionID) + '/shares'), 'POST', Object.assign({ expires_at: expiresAt, idempotency_key: key }, mode === 'fixed' ? {} : { mode: mode || 'live' })); }
function revokeProjectNoteShare(shareID) { return request(projectNotePath('/shares/' + encodeURIComponent(shareID) + '/revoke'), 'POST', {}); }
function resolveProjectNoteFeedback(feedbackID, reply, key) { return moderatedPost(projectNotePath('/feedback/' + encodeURIComponent(feedbackID) + '/resolve'), { reply, idempotency_key: key }); }
function getSharedProjectNote(token) { return request(projectNotePath('/shared/' + encodeURIComponent(token))); }
async function getSharedProjectNoteMediaPlayback(token, id, identity, versionID) {
  const playback = await request(projectNotePath('/shared/' + encodeURIComponent(token) + '/media/' + encodeURIComponent(id) + '/playback'), 'POST', {
    actor_id: identity && identity.actor_id,
    operation_id: identity && identity.operation_id,
    version_id: versionID,
  });
  const url = String(playback && playback.url || '');
  return Object.assign({}, playback, { url: url.startsWith('/') ? ORIGIN + url : url });
}
function openSharedProjectNote(token, eventID, versionID, identity) { return request(projectNotePath('/shared/' + encodeURIComponent(token) + '/open'), 'POST', { event_id: eventID, acknowledged: true, version_id: versionID, actor_id: identity && identity.actor_id, operation_id: identity && identity.operation_id }); }
function viewSharedProjectNote(token, eventID, versionID, actorID, displayedAt) { return request(projectNotePath('/shared/' + encodeURIComponent(token) + '/views'), 'POST', { event_id: eventID, version_id: versionID, actor_id: actorID, displayed_at: displayedAt, profile_confirmed: true }); }
function addSharedProjectNoteFeedback(token, text, key, satisfaction, versionID, identity) { return moderatedPost(projectNotePath('/shared/' + encodeURIComponent(token) + '/feedback'), { text, idempotency_key: key, satisfaction: satisfaction || '', version_id: versionID, actor_id: identity && identity.actor_id, operation_id: identity && identity.operation_id }); }
function confirmSharedProjectNote(token, key, versionID, identity) { return request(projectNotePath('/shared/' + encodeURIComponent(token) + '/confirm'), 'POST', { idempotency_key: key, version_id: versionID, actor_id: identity && identity.actor_id, operation_id: identity && identity.operation_id }); }
function setSharedProjectNoteLike(token, active, key, versionID, identity) { return request(projectNotePath('/shared/' + encodeURIComponent(token) + '/like'), 'POST', { active: !!active, idempotency_key: key, version_id: versionID, actor_id: identity && identity.actor_id, operation_id: identity && identity.operation_id }); }

// 下载失败时带上原因：调用方据此区分「超时」（多半是弱网）和其它失败，提示文案不变。
function downloadFailure(message, error) {
  return Object.assign(new Error(message), { networkError: true, timedOut: /timed? ?out/i.test(String(error && error.errMsg || '')) });
}
function downloadProjectNoteFile(path, timeout, message) {
  return new Promise((resolve, reject) => wx.downloadFile({
    url: ORIGIN + path, header: authHeaders(path, {}), timeout,
    success(response) {
      if (response.statusCode >= 200 && response.statusCode < 300 && response.tempFilePath) resolve(response.tempFilePath);
      else reject(responseError(response, message));
    },
    fail(error) { reject(downloadFailure(message, error)); },
  }));
}
// 缩略图与预览图很小；整文件（文档与原图上限 20MiB，视频上限 500MiB）15 秒在弱网下常常不够。
function downloadProjectNoteMedia(projectID, mediaID, variant, timeout) {
  const path = projectNotePath('/projects/' + encodeURIComponent(projectID) + '/media/' + encodeURIComponent(mediaID)) + queryString({ variant });
  return downloadProjectNoteFile(path, timeout || (variant ? 15000 : 120000), '固定版本素材加载失败');
}
function downloadContentWord(id, version) {
  return downloadProjectNoteFile(WORKBENCH + '/contents/' + encodeURIComponent(id) + '/versions/' + Number(version) + '/export.docx', 30000, 'Word 导出失败，请重试');
}
function downloadProjectNoteWord(projectID, versionID) {
  return downloadProjectNoteFile(projectNotePath('/projects/' + encodeURIComponent(projectID) + '/versions/' + encodeURIComponent(versionID) + '/export.docx'), 30000, 'Word 导出失败，请重试');
}
function downloadSharedProjectNoteWord(token) {
  return downloadProjectNoteFile(projectNotePath('/shared/' + encodeURIComponent(token) + '/export.docx'), 30000, 'Word 导出失败，请确认分享仍有效');
}

function uploadProjectNoteMedia(projectID, filePath, originalName, onTask) {
  const path = projectNotePath('/projects/' + encodeURIComponent(projectID) + '/media');
  return new Promise((resolve, reject) => {
    const task = wx.uploadFile({
      url: ORIGIN + path, filePath, name: 'file', header: authHeaders(path, {}, false),
      formData: originalName ? { original_name: String(originalName) } : {}, timeout: 900000,
      success(response) {
        let data = {};
        try { data = JSON.parse(response.data || '{}'); } catch (_) { reject(Object.assign(new Error('私有素材上传响应无法读取'), { statusCode: response.statusCode })); return; }
        if (response.statusCode >= 200 && response.statusCode < 300 && data.code === 0) resolve(data.data || {});
        else reject(Object.assign(new Error(data.msg || '私有素材上传失败'), { statusCode: response.statusCode }));
      },
      fail(error) { reject(Object.assign(new Error(error && error.errMsg ? '网络异常：' + error.errMsg : '网络异常，请检查网络后重试'), { networkError: true, errMsg: String(error && error.errMsg || '') })); },
    });
    if (typeof onTask === 'function') onTask(task);
  });
}

function downloadSharedProjectNoteMedia(token, id, identity, versionID, variant) {
  const path = projectNotePath('/shared/' + encodeURIComponent(token) + '/media/' + encodeURIComponent(id));
  const query = queryString({ variant, actor_id: identity && identity.actor_id, operation_id: identity && identity.operation_id, version_id: versionID });
  return new Promise((resolve, reject) => wx.downloadFile({
    url: ORIGIN + path + query, header: authHeaders(path + query, {}), timeout: variant ? 15000 : 120000,
    success(response) {
      if (response.statusCode >= 200 && response.statusCode < 300 && response.tempFilePath) resolve(response.tempFilePath);
      else reject(responseError(response, '私有附件加载失败'));
    },
    fail(error) { reject(downloadFailure('私有附件加载失败', error)); },
  }));
}

function downloadWorkbenchMedia(id, options = {}) {
  const path = WORKBENCH + '/media/' + encodeURIComponent(id);
  return new Promise((resolve, reject) => {
    const task = wx.downloadFile({
      url: ORIGIN + path, header: authHeaders(path, {}), timeout: options.timeout || 15000,
      success(response) {
        if (response.statusCode >= 200 && response.statusCode < 300 && response.tempFilePath) resolve(response.tempFilePath);
        else reject(responseError(response, '私有媒体下载失败'));
      },
      fail(error) {
        const timeout = String(error?.errMsg || '').toLowerCase().includes('timeout');
        reject(Object.assign(new Error(timeout ? '文件下载超时，请检查网络后重试' : '文件下载失败，请检查网络后重试'), { networkError: true }));
      },
    });
    if (options.onProgress && task?.onProgressUpdate) task.onProgressUpdate(event => options.onProgress(event.progress));
  });
}

async function workbenchVideoPlayback(id) {
  const playback = await request(WORKBENCH + '/media/' + encodeURIComponent(id) + '/playback', 'POST');
  const url = String(playback.url || '');
  const expiresAt = String(playback.expires_at || '');
  if (!/^\/api\/v1\/shared-video\/[0-9a-f]{32}\?exp=[1-9]\d*&sig=[0-9a-f]{64}$/.test(url) || !Number.isFinite(Date.parse(expiresAt))) {
    throw new Error('视频播放地址不可用');
  }
  return { url: ORIGIN + url, expires_at: expiresAt };
}

function videoCoverFrames(id, owner, time) {
  const body = { owner_id: owner };
  if (time !== undefined) body.time_ms = time;
  return request(WORKBENCH + '/media/' + encodeURIComponent(id) + '/video-cover-frames', 'POST', body, {}, 30000);
}

function downloadWorkbenchCover(id) {
  const path = WORKBENCH + '/media/' + encodeURIComponent(id) + '/cover';
  return downloadProjectNoteFile(path, 30000, '封面缩略图加载失败');
}

function downloadWorkbenchContentPreviewCover(id, version, defer = false) {
  const query = '?version=' + Math.max(0, Number(version) || 0) + (defer ? '&defer=1' : '');
  const path = WORKBENCH + '/contents/' + encodeURIComponent(id) + '/preview-cover' + query;
  return new Promise((resolve, reject) => wx.downloadFile({
    url: ORIGIN + path, header: authHeaders(path, {}), timeout: 15000,
    success(response) {
      if (response.statusCode === 200 && response.tempFilePath) {
        resolve({ state: 'ready', path: response.tempFilePath });
        return;
      }
      if (response.statusCode === 202) {
        const headers = response.header || response.headers || {};
        const seconds = Number(headers['Retry-After'] || headers['retry-after']) || 1;
        resolve({ state: 'pending', retryAfterMs: Math.min(3000, Math.max(1000, seconds * 1000)) });
        return;
      }
      reject(responseError(response, '视频封面加载失败'));
    },
    fail() { reject(new Error('视频封面加载失败，请检查网络后重试')); },
  }));
}

function downloadDocumentPreviewPage(id, page, rendition, receiveHeaders) {
  const path = WORKBENCH + '/contents/' + encodeURIComponent(id) + '/document-preview/pages/' + Number(page) + (rendition === 'thumb' ? '?variant=thumb' : '');
  return new Promise((resolve, reject) => {
    const task = wx.downloadFile({
      url: ORIGIN + path, header: authHeaders(path, {}), timeout: 60000,
      success(response) {
        if (receiveHeaders && response.header) receiveHeaders(response.header);
        if (response.statusCode >= 200 && response.statusCode < 300 && response.tempFilePath) resolve(response.tempFilePath);
        else reject(responseError(response, '文档预览页加载失败'));
      },
      fail() { reject(new Error('文档预览页加载失败，请检查网络后重试')); },
    });
    if (receiveHeaders && task?.onHeadersReceived) task.onHeadersReceived(event => receiveHeaders(event.header));
  });
}

function getDocumentFirstPage(id) {
  return require('./document-first-page').readFirstPage(receive => downloadDocumentPreviewPage(id, 1, undefined, receive), id);
}

function uploadWorkbenchMedia(filePath, kind, owner, rights, originalName, coverBase64, onProgress) {
  const path = WORKBENCH + '/media';
  return new Promise((resolve, reject) => {
    const task = wx.uploadFile({
      url: ORIGIN + path, filePath, name: 'file', header: authHeaders(path, {}, false),
      formData: Object.assign({ owner_id: owner, rights, kind }, originalName ? { original_name: String(originalName) } : {}, coverBase64 ? { cover_base64: String(coverBase64) } : {}), timeout: 60000,
      success(response) {
        let data = {};
        try { data = JSON.parse(response.data || '{}'); } catch (_) { reject(new Error('媒体上传响应无法读取')); return; }
        if (response.statusCode >= 200 && response.statusCode < 300 && data.code === 0) resolve(data.data || {});
        else reject(Object.assign(new Error(data.msg || '媒体上传失败'), { statusCode: response.statusCode }));
      },
      fail(error) { reject(new Error(error && error.errMsg || '媒体上传失败，请检查网络后重试')); },
    });
    if (onProgress && task?.onProgressUpdate) task.onProgressUpdate(event => onProgress(event.progress));
  });
}

function beginVideoUpload(input) { return request(WORKBENCH + '/media-uploads', 'POST', input); }
function videoUploadStatus(id) { return request(WORKBENCH + '/media-uploads/' + encodeURIComponent(id)); }
function completeVideoUpload(id) { return request(WORKBENCH + '/media-uploads/' + encodeURIComponent(id) + '/complete', 'POST', {}); }
function uploadVideoPart(id, part, bytes) {
  const path = WORKBENCH + '/media-uploads/' + encodeURIComponent(id) + '/parts/' + encodeURIComponent(part);
  // Keep the existing signed multipart contract without creating a local .part file.
  const boundary = 'jdlg-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2);
  const prefix = '--' + boundary + '\r\n' +
    'Content-Disposition: form-data; name="file"; filename="chunk.part"\r\n' +
    'Content-Type: application/octet-stream\r\n\r\n';
  const suffix = '\r\n--' + boundary + '--\r\n';
  const body = new Uint8Array(prefix.length + bytes.byteLength + suffix.length);
  for (let i = 0; i < prefix.length; i += 1) body[i] = prefix.charCodeAt(i);
  body.set(new Uint8Array(bytes), prefix.length);
  const suffixStart = prefix.length + bytes.byteLength;
  for (let i = 0; i < suffix.length; i += 1) body[suffixStart + i] = suffix.charCodeAt(i);

  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + path, method: 'POST', data: body.buffer, timeout: 120000,
    header: { ...authHeaders(path, {}, false), 'Content-Type': 'multipart/form-data; boundary=' + boundary },
    success(response) {
      const data = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && data.code === 0) resolve(data.data || {});
      else reject(responseError(response, '视频分片上传失败，请重试'));
    },
    fail(error) {
      const timedOut = String(error && error.errMsg || '').toLowerCase().includes('timeout');
      reject(Object.assign(new Error(timedOut ? '视频分片传输超时，请重试' : '视频分片传输失败，请检查网络后重试'), { networkError: true }));
    },
  }));
}

function mutationKey(prefix) {
  mutationSequence += 1;
  return prefix + '-' + Date.now() + '-' + mutationSequence;
}

// 服务端 Prompt 注册表（B5）：业务措辞可运营调整而无需发版。
async function writingPrompts() {
  return request(WORKBENCH + '/writing-prompts');
}

function getDesignerCRMAccess() {
  return request('/api/v1/miniprogram/designer-crm/access');
}
function getTeamCRMAccess() {
  return request('/api/v1/miniprogram/designer-crm/team/access');
}
function getOrganizationControlAccess() {
  return request('/api/v1/miniprogram/organization-control/access');
}
function designerCRMTarget(visitor) {
  // Use the numeric part only so client and server agree on the signed path.
  if (!/^u:[1-9][0-9]*$/.test(visitor)) return Promise.reject(new Error('访客身份未确认'));
  return request('/api/v1/miniprogram/designer-crm/visitors/' + visitor.slice(2));
}

module.exports = {
  getDesignerCRMAccess, getTeamCRMAccess, getOrganizationControlAccess, designerCRMTarget,
  workbenchAuthorization, presentWorkbenchAuthorization, authorizationDate,
  downloadContentWord, ORIGIN, WORKBENCH, MY_SHARES, PROJECT_NOTES, authHeaders, request, beginVideoUpload, videoUploadStatus, uploadVideoPart, completeVideoUpload, workbenchContext, writingPrompts, listContents, getContent, getManagedContentVersion, getDocumentPreview, getDocumentFirstPage, listWorkbenchMedia,
  saveContent, deleteCreatedContent, deleteContentDraft, previewContent, publishContent, revokeContent, mySharesContext, listMyShares, deleteMyShare, listMyVisitors, listMyVisits, listMyVisitorEntries, convertMyVisitorToLead, listMyContentStats, listMyShareVisits,
  importCapabilities, listImports, submitImport, reuseContent, getImport, retryImport, deleteImport,
  downloadWorkbenchMedia, workbenchVideoPlayback, videoCoverFrames, downloadWorkbenchCover, downloadWorkbenchContentPreviewCover, downloadDocumentPreviewPage, uploadWorkbenchMedia, mutationKey,
  getProjectNoteHistory, getSharedProjectNoteHistory, getProjectNoteFeedback, getProjectNote, listProjectNoteProjects, createProjectNoteProject, updateProjectNoteProject, getProjectNoteProject,
  createProjectInvitation, listProjectInvitations, revokeProjectInvitation, revokeAllProjectInvitations, getProjectInvitation, applyProjectInvitation, listProjectJoinRequests, approveProjectJoinRequest,
  listProjectNoteMembers, listProjectNoteVersionShares, revokeProjectNoteMember,
  setProjectNoteConfirmer, copyProjectNote, deleteProjectNoteProject, deleteProjectNote, createProjectNote, saveProjectNote, freezeProjectNoteVersion, createProjectNoteShare,
  revokeProjectNoteShare, resolveProjectNoteFeedback, getSharedProjectNote, openSharedProjectNote, viewSharedProjectNote,
  addSharedProjectNoteFeedback, confirmSharedProjectNote, setSharedProjectNoteLike, downloadSharedProjectNoteMedia, getSharedProjectNoteMediaPlayback,
  uploadProjectNoteMedia,
  getProjectNoteVersion, downloadProjectNoteMedia, downloadProjectNoteWord, downloadSharedProjectNoteWord,
  listNativeReferenceCandidates, listNativeReferences, saveNativeReference, deleteNativeReference, getNativeReferenceTarget,
};
