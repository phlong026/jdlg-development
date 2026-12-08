// @ts-nocheck
'use strict';
const { generateRequestParams, paramsToHeaders } = require('./parameter');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram';

// Opens an assistant-produced proposal PDF in WeChat's built-in viewer.
// The preview URL is never used as the document: the original is fetched
// through the authorized proxy and handed to wx.openDocument.
function createAgentDocumentViewer(options) {
  let revision = 0, pending = null, requestTask = null, downloadTask = null, busy = false;
  const current = attempt => !!attempt && attempt.revision === revision
    && attempt.token === String(wx.getStorageSync('token') || '') && options.isCurrent();
  const publish = (attempt, patch) => { if (current(attempt)) options.onState(patch); };
  const stopped = () => Object.assign(new Error('操作已停止'), { stopped: true });
  const failure = status => Object.assign(new Error(status === 401 ? '登录已失效，请重新登录' : status === 403 ? '请先完成手机号授权验证' : '文档暂时无法打开，请稍后重试'), { statusCode: status });
  const headers = (attempt, path, body) => paramsToHeaders(generateRequestParams(attempt.token, body, path, String(wx.getStorageSync('device_fingerprint') || '')));
  const DOC = /^doc_[0-9a-f]{32}$/;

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

  async function open(attempt) {
    publish(attempt, { documentBusy: true, documentError: '' });
    const path = PREFIX + '/agent/task/download-document-file?document_no=' + encodeURIComponent(attempt.documentNo);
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
    await new Promise((resolve, reject) => wx.openDocument({
      filePath: file, fileType: 'pdf', showMenu: true,
      success() { resolve(); },
      fail() { reject(failure(0)); },
    }));
    if (!current(attempt)) return;
    publish(attempt, { documentBusy: false, documentError: '' });
  }

  async function perform(attempt, callback) {
    busy = true;
    try { await callback(); }
    catch (error) {
      if (current(attempt)) publish(attempt, { documentError: error.message || '打开失败，请重试', documentBusy: false });
    } finally {
      if (current(attempt)) { busy = false; publish(attempt, { documentBusy: false }); }
    }
  }

  return {
    async open(document) {
      if (busy || !options.isCurrent()) return;
      const token = String(wx.getStorageSync('token') || '');
      const documentNo = String(document && document.document_no || '');
      if (!token || !DOC.test(documentNo)) {
        options.onState({ documentError: token ? '文档信息无效，请刷新任务' : '请先登录', documentBusy: false });
        return;
      }
      const attempt = pending = { token, revision: ++revision, documentNo };
      publish(attempt, { documentError: '', documentBusy: true });
      await perform(attempt, async () => {
        const config = await request(attempt, PREFIX + '/user/ai/download-config', 'GET', {});
        if (!current(attempt)) return;
        attempt.ticket = String(config.enterprise_wechat_bind_ticket || '');
        if (config.enterprise_wechat_verified === true && String(config.enterprise_wechat_contact || '').trim()) await open(attempt);
        else publish(attempt, { documentAuthOpen: true, documentBusy: false });
      });
    },
    async authorizePhone(code) {
      const attempt = pending;
      if (busy || !current(attempt)) return;
      if (typeof code !== 'string' || !code.trim() || code.length > 1024) {
        publish(attempt, { documentError: '已取消手机号授权', documentBusy: false });
        return;
      }
      publish(attempt, { documentBusy: true, documentError: '' });
      await perform(attempt, async () => {
        const config = await request(attempt, PREFIX + '/user/ai/wecom/verify-phone', 'POST', { code: code.trim(), ticket: attempt.ticket });
        if (!current(attempt)) return;
        if (config.enterprise_wechat_verified !== true || !String(config.enterprise_wechat_contact || '').trim()) throw failure(403);
        await open(attempt);
      });
    },
    close() {
      const wasCurrent = pending && current(pending);
      revision += 1; pending = null; busy = false;
      if (requestTask && typeof requestTask.abort === 'function') requestTask.abort();
      if (downloadTask && typeof downloadTask.abort === 'function') downloadTask.abort();
      requestTask = downloadTask = null;
      if (wasCurrent) options.onState({ documentAuthOpen: false, documentBusy: false, documentError: '' });
    },
  };
}

module.exports = { createAgentDocumentViewer };
export {};
