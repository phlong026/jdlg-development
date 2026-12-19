// @ts-nocheck
'use strict';
const api = require('./phase3-api');
const base = projectID => '/api/v1/miniprogram/project-notes/member-projects/' + encodeURIComponent(projectID);
const versionPath = (projectID, versionID) => base(projectID) + '/versions/' + encodeURIComponent(versionID);
const mediaPath = (projectID, versionID, mediaID) => versionPath(projectID, versionID) + '/media/' + encodeURIComponent(mediaID);
module.exports = {
  directory: (projectID, query) => api.request(base(projectID), 'GET', {}, query || {}),
  version: (projectID, versionID) => api.request(versionPath(projectID, versionID)),
  view: (projectID, versionID, eventID, actorID, displayedAt) => api.request(versionPath(projectID, versionID) + '/views', 'POST', { event_id: eventID, actor_id: actorID, displayed_at: displayedAt }),
  async playback(projectID, versionID, mediaID) {
    const value = await api.request(mediaPath(projectID, versionID, mediaID) + '/playback', 'POST', {});
    return Object.assign({}, value, { url: String(value.url || '').startsWith('/') ? api.ORIGIN + value.url : value.url });
  },
  // 缩略图与预览图很小；整文件（文档上限 20MiB，视频上限 500MiB）15 秒在弱网下常常不够。
  download(projectID, versionID, mediaID, variant) {
    const route = mediaPath(projectID, versionID, mediaID) + (variant ? '?variant=' + encodeURIComponent(variant) : '');
    return new Promise((resolve, reject) => wx.downloadFile({
      url: api.ORIGIN + route, header: api.authHeaders(route, {}), timeout: variant ? 15000 : 120000,
      success(response) { if (response.statusCode === 200 && response.tempFilePath) resolve(response.tempFilePath); else reject(Object.assign(new Error('项目素材加载失败'), { statusCode: response.statusCode })); },
      // 失败时带上是否超时，阅读页据此在弱网下把并发降为逐个；提示文案不变。
      fail(error) { reject(Object.assign(new Error('项目素材下载失败，请重试'), { networkError: true, timedOut: /timed? ?out/i.test(String(error && error.errMsg || '')) })); },
    }));
  },
};
