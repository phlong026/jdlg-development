// @ts-nocheck
'use strict';
const { generateRequestParams, paramsToHeaders } = require('./parameter');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram/user/ai';

// Uses the established original-image permission and download endpoints.
// A preview URL is never accepted as an original or handed to the album.
function createAgentDownload(options) {
  let revision = 0, pending = null, requestTask = null, downloadTask = null, busy = false;
  const current = attempt => !!attempt && attempt.revision === revision
    && attempt.token === String(wx.getStorageSync('token') || '') && options.isCurrent();
  const publish = (attempt, patch) => { if (current(attempt)) options.onState(patch); };
  const stopped = () => Object.assign(new Error('操作已停止'), { stopped: true });
  const failure = status => Object.assign(new Error(status === 401 ? '登录已失效，请重新登录' : status === 403 ? '暂时无法下载此原图，请重新核验权限' : '原图暂时无法下载，请稍后重试'), { statusCode: status });
  const headers = (attempt, path, body) => paramsToHeaders(generateRequestParams(attempt.token, body, path, String(wx.getStorageSync('device_fingerprint') || '')));

  function request(attempt, path, method, body) {
    return new Promise((resolve, reject) => {
      if (!current(attempt)) { reject(stopped()); return; }
      requestTask = wx.request({
        url: ORIGIN + path, method, data: body,
        header: Object.assign(headers(attempt, path, body), { 'Content-Type': 'application/json' }), timeout: 15000,
        success(response) {
          if (!current(attempt)) { reject(stopped()); return; }
          if (response.statusCode === 200 && response.data && response.data.code === 0) resolve(response.data.data || {});
          else reject(failure(Number(response.statusCode) || 0));
        },
        fail() { reject(current(attempt) ? failure(0) : stopped()); },
      });
    });
  }

  async function download(attempt) {
    if (!current(attempt)) return;
    publish(attempt, { downloadAuthOpen: false, downloadBusy: true, downloadError: '' });
    const permission = await request(attempt, PREFIX + '/task/download-original', 'POST', {
      task_no: attempt.taskNo, image_index: attempt.imageIndex,
    });
    if (!current(attempt)) return;
    if (!permission || typeof permission.url !== 'string' || !/^https:\/\//.test(permission.url)) throw failure(0);
    // Sign the final proxy path including its query; downloadFile bypasses the
    // application's wx.request signing wrapper.
    const path = PREFIX + '/task/download-original-file?task_no=' + encodeURIComponent(attempt.taskNo) + '&image_index=' + attempt.imageIndex;
    const file = await new Promise((resolve, reject) => {
      downloadTask = wx.downloadFile({
        url: ORIGIN + path, header: headers(attempt, path, {}), timeout: 60000,
        success(response) {
          if (!current(attempt)) { reject(stopped()); return; }
          if (response.statusCode === 200 && response.tempFilePath) resolve(response.tempFilePath);
          else reject(failure(Number(response.statusCode) || 0));
        },
        fail() { reject(current(attempt) ? failure(0) : stopped()); },
      });
    });
    if (!current(attempt)) return;
    await new Promise((resolve, reject) => wx.saveImageToPhotosAlbum({
      filePath: file,
      success() { resolve(); },
      fail(error) {
        if (current(attempt) && /auth deny|auth denied|authorize/i.test(String(error && error.errMsg || ''))) {
          wx.showModal({ title: '相册权限未开启', content: '开启相册权限后可以保存原图。', confirmText: '去设置', confirmColor: '#744125', cancelColor: '#744125',
            success(result) { if (result.confirm && current(attempt)) wx.openSetting({}); } });
        }
        reject(Object.assign(new Error('图片未保存，可重新点击保存原图'), { album: true }));
      },
    }));
    if (!current(attempt)) return;
    pending = null;
    publish(attempt, { downloadBusy: false, downloadAuthOpen: false, downloadError: '' });
    if (options.onSaved) options.onSaved();
  }

  async function perform(attempt, callback) {
    busy = true;
    try { await callback(); }
    catch (error) {
      if (current(attempt)) publish(attempt, { downloadError: error.message || '保存失败，请重试', downloadBusy: false, downloadVerifying: false });
    } finally {
      if (current(attempt)) {
        busy = false;
        publish(attempt, { downloadBusy: false, downloadVerifying: false });
      }
    }
  }

  return {
    async save(artifact) {
      if (busy || !options.isCurrent()) return;
      const token = String(wx.getStorageSync('token') || '');
      const taskNo = String(artifact && artifact.child_task_no || '');
      const imageIndex = artifact && artifact.download_image_index;
      if (!token || !/^agt_[0-9a-f]{28}$/.test(taskNo) || !Number.isInteger(imageIndex) || imageIndex < 0 || imageIndex > 2) {
        options.onState({ downloadError: token ? '成果信息无效，请刷新任务' : '请先登录', downloadBusy: false });
        return;
      }
      const attempt = pending = { token, revision: ++revision, taskNo, imageIndex, ticket: '' };
      publish(attempt, { downloadError: '', downloadBusy: true, downloadAuthOpen: false });
      await perform(attempt, async () => {
        const config = await request(attempt, PREFIX + '/download-config', 'GET', {});
        if (!current(attempt)) return;
        attempt.ticket = String(config.enterprise_wechat_bind_ticket || '');
        if (config.enterprise_wechat_verified === true && String(config.enterprise_wechat_contact || '').trim()) await download(attempt);
        else publish(attempt, { downloadAuthOpen: true, downloadBusy: false });
      });
    },
    async authorizePhone(code) {
      const attempt = pending;
      if (busy || !current(attempt)) return;
      if (typeof code !== 'string' || !code.trim() || code.length > 1024) {
        publish(attempt, { downloadError: '已取消手机号授权，可稍后再保存', downloadVerifying: false });
        return;
      }
      publish(attempt, { downloadVerifying: true, downloadError: '' });
      await perform(attempt, async () => {
        const config = await request(attempt, PREFIX + '/wecom/verify-phone', 'POST', { code: code.trim(), ticket: attempt.ticket });
        if (!current(attempt)) return;
        if (config.enterprise_wechat_verified !== true || !String(config.enterprise_wechat_contact || '').trim()) throw failure(403);
        await download(attempt);
      });
    },
    close() {
      const wasCurrent = pending && current(pending);
      revision += 1; pending = null; busy = false;
      if (requestTask && typeof requestTask.abort === 'function') requestTask.abort();
      if (downloadTask && typeof downloadTask.abort === 'function') downloadTask.abort();
      requestTask = downloadTask = null;
      if (wasCurrent) options.onState({ downloadAuthOpen: false, downloadBusy: false, downloadVerifying: false, downloadError: '' });
    },
  };
}

module.exports = { createAgentDownload };
export {};
