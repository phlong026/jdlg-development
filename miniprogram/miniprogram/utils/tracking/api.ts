// @ts-nocheck
'use strict';
const ROOT = '/api/v1/miniprogram/tracking';
const ORIGIN = 'https://api.jiadilingguang.com';
function authenticatedHeaders(path, body = {}) {
  const token = String(wx.getStorageSync?.('token') || '');
  if (!token) return {};
  const auth = require('../parameter');
  const loginDevice = String(wx.getStorageSync?.('device_fingerprint') || '');
  return auth.paramsToHeaders(auth.generateRequestParams(token, body, path, loginDevice));
}
function request(suffix, method = 'GET', body = {}, credential, authenticated = false, timeout = 8000) {
  const operation = suffix.split('?')[0];
  const path = ROOT + suffix;
  let header = { 'Content-Type': 'application/json' };
  if (operation.startsWith('/contents/') ||
      (operation.startsWith('/project-collections/') && operation.endsWith('/content'))) {
    header['X-JDLG-Article-Layout'] = 'backgrounds-v1';
  }
  if (credential) header['X-Tracking-Token'] = credential;
  if (authenticated) {
    // Existing session authentication binds pass to the already-cached login device value.
    // Never generate/fingerprint a device here; this value never enters analytics or anonymous IDs.
    header = Object.assign(header, authenticatedHeaders(path, body));
  }
  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + ROOT + suffix, method, data: body, header, timeout,
    success(response) {
      const result = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && result.code === 0) resolve(result.data || {});
      else reject(Object.assign(new Error('访问记录服务暂不可用'), {
        statusCode: response.statusCode,
        code: Number.isInteger(result.code) ? result.code : undefined,
        requiresLogin: result.data?.requires_login === true || Object.keys(response.header || {}).some(key => key.toLowerCase() === 'x-content-requires-login' && String(response.header[key]) === '1'),
        operation
      }));
    }, fail: () => reject(Object.assign(new Error('访问记录网络不可用'), {
      networkError: true, operation
    }))
  }));
}
function mediaURL(value) { const url=String(value||''); return url.startsWith(ROOT+'/media/') || /^\/api\/v1\/miniprogram\/tracking\/project-collections\/[A-Za-z0-9_-]{8,128}\/versions\/[1-9]\d*\/items\/\d+\/media\/[A-Za-z0-9_-]+$/.test(url) ? ORIGIN+url : /^https:\/\//.test(url) ? url : ''; }
async function resolveReaderOptions(options) {
  if (options.content_id || !options.scene) return options;
  let scene; try { scene=decodeURIComponent(String(options.scene)); } catch (_) { throw new Error('扫码入口无效'); }
  if (!/^[A-Za-z0-9_-]{32}$/.test(scene)) throw new Error('扫码入口无效');
  const entry=await request('/share-entry','POST',{scene});
  if(entry.route_key!=='pages/contentreader/contentreader'||!entry.content_id||!entry.content_version||!entry.share_token)throw new Error('扫码内容不可访问');
  return {...options,content_id:entry.content_id,content_version:entry.content_version,st:entry.share_token};
}
async function signedMediaURL(assetID) {
  const id = String(assetID || '');
  if (!/^[A-Za-z0-9_-]{8,128}$/.test(id)) return '';
  const out = await request('/media/' + id + '/signed', 'POST', {}, undefined, true);
  const value = String((out && out.url) || '');
  if (!value) return '';
  return value.startsWith('/') ? ORIGIN + value : value;
}

function downloadDocumentPreviewPage(contentID, version, page, receiveHeaders) {
  const id=String(contentID||''),number=Number(version),pageNumber=Number(page);
  if(!/^[A-Za-z0-9_-]{8,128}$/.test(id)||!Number.isSafeInteger(number)||number<1||!Number.isSafeInteger(pageNumber)||pageNumber<1){
    return Promise.reject(Object.assign(new Error('文档页码无效'),{statusCode:400}));
  }
  const suffix='/contents/'+encodeURIComponent(id)+'/versions/'+number+'/document-preview/pages/'+pageNumber;
  const path=ROOT+suffix;
  return new Promise((resolve,reject)=> {
    const task = wx.downloadFile({
      url:ORIGIN+path,header:authenticatedHeaders(path),timeout:60000,
      success(result) {
        if (receiveHeaders && result.header) receiveHeaders(result.header);
        if(result.statusCode===200&&result.tempFilePath)resolve(result.tempFilePath);
        else reject(Object.assign(new Error('文档页面加载失败'),{statusCode:result.statusCode,requiresLogin:result.statusCode===401||result.statusCode===428||Object.keys(result.header||{}).some(key=>key.toLowerCase()==='x-content-requires-login'&&String(result.header[key])==='1'),operation:suffix}));
      },
      fail:()=>reject(Object.assign(new Error('文档页面加载失败'),{networkError:true})),
    });
    if (receiveHeaders && task?.onHeadersReceived) task.onHeadersReceived(event => receiveHeaders(event.header));
  });
}

function getDocumentFirstPage(id, version) {
  return require('../document-first-page').readFirstPage(receive => downloadDocumentPreviewPage(id, version, 1, receive), id, version);
}

function getDocumentPreview(contentID, version) {
  const id=String(contentID||''),number=Number(version);
  if(!/^[A-Za-z0-9_-]{8,128}$/.test(id)||!Number.isSafeInteger(number)||number<1){
    return Promise.reject(Object.assign(new Error('文档入口无效'),{statusCode:400}));
  }
  const suffix='/contents/'+encodeURIComponent(id)+'/versions/'+number+'/document-preview';
  return request(suffix, 'GET', {}, undefined, true, 60000);
}

module.exports = { request, ROOT, ORIGIN, mediaURL, resolveReaderOptions, signedMediaURL, getDocumentPreview, getDocumentFirstPage, downloadDocumentPreviewPage };
export {};
