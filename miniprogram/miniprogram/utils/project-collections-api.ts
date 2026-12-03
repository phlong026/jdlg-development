// @ts-nocheck
'use strict';

const ORIGIN = 'https://api.jiadilingguang.com';
const WORKBENCH = '/api/v1/miniprogram/workbench';
const PUBLIC = '/api/v1/miniprogram/tracking';
const MAX_ITEMS = 500;

function queryString(query = {}) {
  const parts = [];
  Object.keys(query).forEach(key => {
    const value = query[key];
    if (value !== undefined && value !== null && value !== '') parts.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(value)));
  });
  return parts.length ? '?' + parts.join('&') : '';
}

function request(path, method = 'GET', body = {}, authenticated = true) {
  let header = { 'Content-Type': 'application/json' };
  if (authenticated) {
    const token = String(wx.getStorageSync('token') || '');
    if (token) {
      const signer = require('./parameter');
      const device = String(wx.getStorageSync('device_fingerprint') || '');
      header = Object.assign(header, signer.paramsToHeaders(signer.generateRequestParams(token, body, path, device)));
    }
  }
  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + path, method, data: body, header, timeout: 10000,
    success(response) {
      const result = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && result.code === 0) resolve(result.data || {});
      else reject(Object.assign(new Error(result.msg || '项目合集暂不可用'), { statusCode: response.statusCode, code: result.code, data: result.data }));
    },
    fail() { reject(Object.assign(new Error('网络不可用，请检查连接'), { networkError: true })); },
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
  return request(collectionPath(id) + '/publish', 'POST', { expected_revision: Number(revision), preview_token: previewToken, idempotency_key: key });
}
function previewCollectionChapters(id, revision, chapterIDs) {
  return request(collectionPath(id) + '/chapters/preview', 'POST', { expected_revision: Number(revision), chapter_ids: chapterIDs });
}
function publishCollectionChapters(id, revision, previewToken, key) {
  return request(collectionPath(id) + '/chapters/publish', 'POST', { expected_revision: Number(revision), preview_token: previewToken, idempotency_key: key });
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
function readPublishedCollection(id, version) { return request(publicCollectionPath(id, version)); }
function openPublishedItem(id, version, position) { return request(publicCollectionPath(id, version) + '/items/' + Number(position)); }
function mutationKey(prefix) { return prefix + '-' + Date.now() + '-' + Math.random().toString(36).slice(2, 10); }
function mediaURL(value, rendition) {
  const url = String(value || '');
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
  readPublishedCollection, openPublishedItem, mutationKey, mediaURL,
};
export {};
