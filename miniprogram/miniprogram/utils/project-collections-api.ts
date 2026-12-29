// @ts-nocheck
'use strict';

const ORIGIN = 'https://api.jiadilingguang.com';
const WORKBENCH = '/api/v1/miniprogram/workbench';
const PUBLIC = '/api/v1/miniprogram/tracking';
const MAX_ITEMS = 500;
// 图片仍沿用团队读取的短预算；视频点播与仓库内视频上传/传输的 15 分钟惯例对齐。
const TEAM_IMAGE_TIMEOUT_MS = 30000;
const TEAM_VIDEO_TIMEOUT_MS = 900000;

function queryString(query = {}) {
  const parts = [];
  Object.keys(query).forEach(key => {
    const value = query[key];
    if (value !== undefined && value !== null && value !== '') parts.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(value)));
  });
  return parts.length ? '?' + parts.join('&') : '';
}

function request(path, method = 'GET', body = {}, authenticated = true, headers = {}, timeout = 10000) {
  let header = { 'Content-Type': 'application/json', ...headers };
  if (authenticated) {
    const token = String(wx.getStorageSync('token') || '');
    if (token) {
      const signer = require('./parameter');
      const device = String(wx.getStorageSync('device_fingerprint') || '');
      header = Object.assign(header, signer.paramsToHeaders(signer.generateRequestParams(token, body, path, device)));
    }
  }
  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + path, method, data: body, header, timeout,
    success(response) {
      const result = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && result.code === 0) resolve(result.data || {});
      else reject(Object.assign(new Error(result.msg || '项目合集暂不可用'), { statusCode: response.statusCode, code: result.code, data: result.data }));
    },
    fail() { reject(Object.assign(new Error(method === 'POST' && path.endsWith('/publish') ? '发布结果未确认，请先刷新核对' : '网络不可用，请检查连接'), { networkError: true })); },
  }));
}

function collectionPath(id = '') {
  return WORKBENCH + '/project-collections' + (id ? '/' + encodeURIComponent(id) : '');
}

function publicCollectionPath(id, version) {
  return PUBLIC + '/project-collections/' + encodeURIComponent(id) + '/versions/' + Number(version);
}

function workbenchContext() { return request(WORKBENCH + '/context'); }
function listCandidates(query) { return request(collectionPath() + '/candidates' + queryString(query)); }
function listCollections(query) { return request(collectionPath() + queryString(query)); }
function discoverCollections(query) { return request(collectionPath() + '/discover' + queryString(query)); }
function discoverCollectionMembers(query) { return request(collectionPath() + '/discover/members' + queryString(query)); }
function copyPublishedCollection(id, version, input) {
  return request(collectionPath(id) + '/versions/' + Number(version) + '/copy', 'POST', input);
}
async function listAllCollections() {
  const items = [], seen = new Set(), cursors = new Set();
  let cursor = '';
  for (let page = 0; page < 100; page += 1) {
    const result = await listCollections({ limit: 100, cursor });
    for (const item of result.items || []) if (!seen.has(item.collection_id)) { seen.add(item.collection_id); items.push(item); }
    cursor = result.next_cursor || '';
    if (!cursor) return { items, max_items: result.max_items || MAX_ITEMS };
    if (cursors.has(cursor)) throw new Error('合集分页未更新，请重新加载');
    cursors.add(cursor);
  }
  throw new Error('合集数量过多，请联系管理员整理后重试');
}
function organizeCollections(input) { return request(collectionPath() + '/organize', 'POST', input); }
function listContentTags() { return request(WORKBENCH + '/content-tags'); }
function createContentTag(input) { return request(WORKBENCH + '/content-tags', 'POST', input); }
function renameContentTag(id, input) { return request(WORKBENCH + '/content-tags/' + encodeURIComponent(id), 'PATCH', input); }
function deleteContentTag(id, revision) { return request(WORKBENCH + '/content-tags/' + encodeURIComponent(id), 'DELETE', { expected_revision: revision }); }
function contentTagAssignments(ids) { return request(WORKBENCH + '/content-tags/assignments', 'POST', { content_ids: ids }); }
function batchContentTags(input) { return request(WORKBENCH + '/content-tags/batch', 'POST', input); }
function getCollection(id) { return request(collectionPath(id)); }
function saveCollection(input, id) { return request(collectionPath(id), id ? 'PATCH' : 'POST', input); }
function deleteCollectionDraft(id, revision) { return request(collectionPath(id), 'DELETE', { expected_revision: Number(revision) }); }
function deleteCollection(id, revision) { return request(collectionPath(id) + '/delete', 'POST', { expected_revision: Number(revision) }); }
function dissolveCollection(id, revision) { return request(collectionPath(id) + '/dissolve', 'POST', { expected_revision: Number(revision) }); }
function reorderCollection(id, revision, direction, targetID) { return request(collectionPath(id) + '/reorder', 'POST', { expected_revision: Number(revision), direction: Number(direction), ...(targetID ? { target_id: targetID } : {}) }); }
function previewCollection(id, revision) { return request(collectionPath(id) + '/preview', 'POST', { expected_revision: Number(revision) }); }
function publishCollection(id, revision, previewToken, key) {
  return request(collectionPath(id) + '/publish', 'POST', { expected_revision: Number(revision), preview_token: previewToken, idempotency_key: key }, true, {}, 30000);
}
function previewCollectionChapters(id, revision, chapterIDs) {
  return request(collectionPath(id) + '/chapters/preview', 'POST', { expected_revision: Number(revision), chapter_ids: chapterIDs });
}
function publishCollectionChapters(id, revision, previewToken, key) {
  return request(collectionPath(id) + '/chapters/publish', 'POST', { expected_revision: Number(revision), preview_token: previewToken, idempotency_key: key }, true, {}, 30000);
}
function revokeCollection(id, revision, reason, key) {
  return request(collectionPath(id) + '/revoke', 'POST', { expected_revision: Number(revision), reason, idempotency_key: key });
}
function restoreCollection(id, revision, key) {
  return request(collectionPath(id) + '/restore', 'POST', { expected_revision: revision, idempotency_key: key });
}
function moveCollectionItem(sourceID, move) {
  return request(collectionPath(sourceID) + '/move-item', 'POST', move);
}
function teamPath(id = '') {
  return collectionPath(id) + '/team';
}
function validTeamID(value) { return /^[A-Za-z0-9_-]{8,128}$/.test(String(value || '')); }
function teamItemPath(rootID, folderID, contentID, version) {
  return teamPath(rootID) + '/folders/' + encodeURIComponent(String(folderID || '')) + '/items/' + encodeURIComponent(String(contentID || '')) + '/versions/' + Number(version);
}
function listTeamCollections(query) { return request(teamPath() + queryString(query)); }
function setCollectionTeamSharing(id, revision, enabled) {
  return request(teamPath(id) + '-sharing', 'POST', { expected_revision: Number(revision), enabled: enabled === true });
}
function readTeamCollection(rootID) { return request(teamPath(rootID)); }
function readTeamCollectionContent(rootID, folderID, contentID, version) {
  return request(teamItemPath(rootID, folderID, contentID, version) + '/content', 'GET', {}, true, {
    'X-JDLG-Article-Layout': 'backgrounds-v1',
  });
}
function removeTempFile(path) {
  const value = String(path || '');
  if (!value || typeof wx.getFileSystemManager !== 'function') return;
  try {
    const manager = wx.getFileSystemManager();
    if (manager && typeof manager.unlink === 'function') manager.unlink({ filePath: value, fail() {} });
  } catch (_) {}
}
function getTeamCollectionVideoPlayback(rootID, folderID, contentID, version, assetID) {
  if (![rootID, folderID, contentID, assetID].every(validTeamID) || !Number.isSafeInteger(version) || version < 0)
    return Promise.reject(Object.assign(new Error('团队视频地址无效'), { statusCode: 400 }));
  return request(teamItemPath(rootID, folderID, contentID, version) + '/media/' + encodeURIComponent(assetID) + '/playback', 'POST');
}
// 图片及旧服务的视频走签名下载。私有工作台原始地址不可直接交给原生组件。
function downloadTeamCollectionMedia(rootID, folderID, contentID, version, assetID, variant, onTask, options) {
  if (!validTeamID(assetID)) return Promise.reject(Object.assign(new Error('团队素材地址无效'), { statusCode: 400 }));
  const suffix = '/media/' + encodeURIComponent(String(assetID))
    + (variant === 'preview' || variant === 'thumb' ? '?variant=' + encodeURIComponent(variant) : '');
  return downloadTeamFile(rootID, folderID, contentID, version, suffix, onTask, options);
}
function downloadTeamCollectionCover(rootID, folderID, contentID, version, onTask) {
  return downloadTeamFile(rootID, folderID, contentID, version, '/cover', onTask);
}
function downloadTeamFile(rootID, folderID, contentID, version, suffix, onTask, options) {
  const revision = Number(version);
  if (![rootID, folderID, contentID].every(validTeamID) || !Number.isSafeInteger(revision) || revision < 0) {
    return Promise.reject(Object.assign(new Error('团队素材地址无效'), { statusCode: 400 }));
  }
  if (typeof wx.downloadFile !== 'function') return Promise.reject(new Error('当前环境不支持素材下载'));
  const token = String(wx.getStorageSync('token') || '');
  if (!token) return Promise.reject(Object.assign(new Error('请先登录'), { statusCode: 401 }));
  const timeout = options?.kind === 'video' ? TEAM_VIDEO_TIMEOUT_MS : TEAM_IMAGE_TIMEOUT_MS;
  const path = teamItemPath(rootID, folderID, contentID, revision) + suffix;
  const signer = require('./parameter');
  const device = String(wx.getStorageSync('device_fingerprint') || '');
  const header = signer.paramsToHeaders(signer.generateRequestParams(token, {}, path, device));
  return new Promise((resolve, reject) => {
    const task = wx.downloadFile({
      url: ORIGIN + path, header, timeout,
      success(response) {
        if (token !== String(wx.getStorageSync('token') || '')) {
          // 即使下载已完成，账号切换后的临时文件也必须立即清理。
          removeTempFile(response && response.tempFilePath);
          reject(Object.assign(new Error('登录账号已变更'), { code: 'MEDIA_IDENTITY_CHANGED', tempFilePath: response && response.tempFilePath || '' }));
          return;
        }
        const status = Number(response.statusCode || 0);
        if (status >= 200 && status < 300 && response.tempFilePath) { resolve(response.tempFilePath); return; }
        removeTempFile(response && response.tempFilePath);
        if ([401, 403, 404, 410].includes(status)) {
          reject(Object.assign(new Error('团队素材不可访问'), { statusCode: status, accessLost: true }));
          return;
        }
        reject(Object.assign(new Error('团队素材加载失败，请重试'), { statusCode: status }));
      },
      fail() { reject(Object.assign(new Error('网络不可用，请检查连接'), { networkError: true })); },
    });
    if (onTask) onTask(task);
  });
}
function copyTeamCollection(id, input) { return request(teamPath(id) + '/copy', 'POST', input); }
async function downloadItemPreview(item, onTask) {
  if (!item.content_id || item.available === false || typeof wx.downloadFile !== 'function') return Promise.resolve('');
  const version = Number(item.content_version || 0);
  const id = encodeURIComponent(item.content_id);
  const path = version > 0 ? PUBLIC + '/contents/' + id + '/versions/' + version + '/share-cover?format=timeline-cover'
    : WORKBENCH + '/contents/' + id + '/preview-cover';
  const header = version > 0 ? {} : require('./phase3-api').authHeaders(path, {});
  return new Promise((resolve, reject) => {
    const task = wx.downloadFile({
      url: ORIGIN + path, header, timeout: 25000,
      success(response) {
        if (response.statusCode === 429) {
          const seconds = Number(response.header?.['Retry-After'] ?? response.header?.['retry-after'] ?? 1);
          reject(Object.assign(new Error('预览生成繁忙'), { statusCode: 429, retryAfterMs: Number.isFinite(seconds) ? seconds * 1000 : 1000 }));
        } else {
          resolve(response.statusCode === 200 && response.tempFilePath || '');
        }
      },
      fail() { resolve(''); },
    });
    if (onTask) onTask(task);
  });
}
async function readPublishedCollection(id, version, options) {
  const base = publicCollectionPath(id, version);
  if (!options?.reader) return request(base);
  const headers = { 'X-Collection-Format': 'columns-v1' };
  if (options.tag) headers['X-Collection-Tag'] = options.tag;
  const result = await request(base + '?view=reader-v1', 'GET', {}, true, headers);
  // Older servers can return reader_rows or the original full directory.
  const { reader_columns: columns, reader_rows, ...book } = result;
  const rows = columns ? columns.rows : reader_rows;
  if (!Array.isArray(rows)) return result;
  let millis = 0;
  book.items = rows.map((row, position) => {
    if (row === null) return { available: false };
    let [title, presentation, published_at, media_id, width, height, explicitURL] = row;
    let hasCover = row.length >= 6;
    if (columns) {
      const style = columns.styles[row[1]];
      [presentation, width, height] = style;
      hasCover = style.length === 3;
      media_id = columns.media[position];
      explicitURL = row[3];
      if (published_at !== null) {
        millis += published_at;
        published_at = new Date(millis).toISOString();
      }
    }
    const item = { available: true, title, presentation, published_at };
    if (hasCover) {
      // Keep the original item's scoped cover route. Build it only on display.
      item.cover = { media_id, width, height, get url() {
        return explicitURL ?? base + '/items/' + position + '/media/' + encodeURIComponent(media_id) + '/cover';
      } };
    }
    return item;
  });
  return book;
}
function openPublishedItem(id, version, position) { return request(publicCollectionPath(id, version) + '/items/' + Number(position)); }
function mutationKey(prefix) { return prefix + '-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10); }
function mediaURL(value, rendition) {
  const url = String(value || '');
  const teamSource = url.startsWith(ORIGIN + '/') ? url.slice(ORIGIN.length) : url;
  // 团队阅读路径没有公开变体，页面只能走 downloadTeamCollectionMedia 的签名下载；
  // 这里故意返回空串，避免任何调用方把无鉴权地址交给原生图片/视频组件。
  if (/^\/api\/v1\/miniprogram\/workbench\/project-collections\/[A-Za-z0-9_-]{1,128}\/team\/folders\/[A-Za-z0-9_-]{1,128}\/items\/[A-Za-z0-9_-]{1,128}\/versions\/\d+\/(?:media\/[A-Za-z0-9_-]{1,128}|cover)$/.test(teamSource)) return '';
  if (rendition === 'cover' || rendition === 'private-cover') {
    const path = url.startsWith(ORIGIN + '/') ? url.slice(ORIGIN.length) : url;
    const stored = /^\/api\/v1\/miniprogram\/(tracking|workbench)\/media\/([A-Za-z0-9_-]{32})(?:\/cover)?$/.exec(path);
    if (stored) {
      const prefix = rendition === 'private-cover' || stored[1] === 'workbench' ? WORKBENCH : PUBLIC;
      return ORIGIN + prefix + '/media/' + stored[2] + '/cover';
    }
    if (/^\/api\/v1\/miniprogram\/tracking\/project-collections\/[A-Za-z0-9_-]{8,128}\/versions\/[1-9]\d*\/items\/\d+\/media\/[A-Za-z0-9_-]+(?:\/cover)?$/.test(path)) {
      return ORIGIN + path.replace(/(?:\/cover)?$/, '/cover');
    }
    return require('./asset').publicListThumbnail(url);
  }
  if (url.startsWith(PUBLIC + '/media/') || /^\/api\/v1\/miniprogram\/tracking\/project-collections\/[A-Za-z0-9_-]{8,128}\/versions\/[1-9]\d*\/items\/\d+\/media\/[A-Za-z0-9_-]+(?:\/cover)?$/.test(url)) return ORIGIN + url;
  return /^https:\/\//.test(url) ? url : '';
}

module.exports = {
  ORIGIN, WORKBENCH, PUBLIC, MAX_ITEMS, request, workbenchContext,
  listCandidates, listCollections, listAllCollections, organizeCollections, getCollection, saveCollection, deleteCollectionDraft, deleteCollection, dissolveCollection, reorderCollection,
  discoverCollections, discoverCollectionMembers, copyPublishedCollection,
  listContentTags, createContentTag, renameContentTag, deleteContentTag, contentTagAssignments, batchContentTags,
  previewCollection, publishCollection, revokeCollection, restoreCollection, moveCollectionItem, downloadItemPreview,
  previewCollectionChapters, publishCollectionChapters,
  listTeamCollections, setCollectionTeamSharing, readTeamCollection, readTeamCollectionContent, getTeamCollectionVideoPlayback, downloadTeamCollectionMedia, copyTeamCollection, teamItemPath,
  downloadTeamCollectionCover, removeTempFile,
  readPublishedCollection, openPublishedItem, mutationKey, mediaURL,
};
export {};
