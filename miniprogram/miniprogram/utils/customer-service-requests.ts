// @ts-nocheck
'use strict';

const ORIGIN = 'https://api.jiadilingguang.com';
const BASE = '/api/v1/miniprogram/customer-service/requests';

function consultationID(value) {
  const id = Number(value);
  if (!Number.isSafeInteger(id) || id <= 0) throw Object.assign(new Error('咨询编号无效'), { statusCode: 400 });
  return id;
}

function consultationKey(prefix) {
  return `${prefix}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 12)}`;
}

const CONSULTATION_ATTACHMENT_ID = /^ca_[a-f0-9]{32}$/;
const CONSULTATION_ATTACHMENT_MAX_BYTES = 10 * 1024 * 1024;

function consultationAttachmentID(value) {
  const id = String(value || '');
  if (!CONSULTATION_ATTACHMENT_ID.test(id)) {
    throw Object.assign(new Error('咨询附件编号无效'), { statusCode: 400 });
  }
  return id;
}

function consultationFailure(message, details) {
  return Object.assign(new Error(message), details || {});
}

function queryString(values) {
  const fields = Object.keys(values || {}).filter(key => values[key] !== undefined && values[key] !== '')
    .map(key => encodeURIComponent(key) + '=' + encodeURIComponent(String(values[key])));
  return fields.length ? '?' + fields.join('&') : '';
}

function request(path, method = 'GET', body = {}, extraHeaders = {}, timeout = 15000) {
  const token = String(wx.getStorageSync('token') || '');
  if (!token) return Promise.reject(Object.assign(new Error('请先登录后查看咨询'), { statusCode: 401 }));
  const signer = require('./parameter');
  const device = require('./deviceFingerprint').getCachedDeviceFingerprint() || '';
  const headers = signer.paramsToHeaders(signer.generateRequestParams(token, body, path, device));
  const current = () => token === String(wx.getStorageSync('token') || '');
  return new Promise((resolve, reject) => wx.request({
    url: ORIGIN + path,
    method,
    data: body,
    timeout,
    header: { ...headers, 'Content-Type': 'application/json', ...extraHeaders },
    success(response) {
      if (!current()) {
        reject(consultationFailure('登录账号已变更，请重新打开咨询', { statusCode: 401, code: 'CONSULTATION_ACCOUNT_CHANGED' }));
        return;
      }
      const result = response.data || {};
      if (response.statusCode >= 200 && response.statusCode < 300 && result.code === 0) {
        resolve(result.data);
        return;
      }
      reject(Object.assign(new Error(result.msg || (response.statusCode === 404 ? '咨询不存在或接口尚未部署' : '咨询请求失败')),
        { statusCode: response.statusCode, code: result.code }));
    },
    fail() {
      reject(consultationFailure(current()
        ? method === 'GET' ? '咨询暂时无法加载，请稍后重试' : '提交结果暂未确认，请先刷新核对'
        : '登录账号已变更，请重新打开咨询', {
        networkError: current(), statusCode: current() ? undefined : 401, code: current() ? undefined : 'CONSULTATION_ACCOUNT_CHANGED',
      }));
    },
  }));
}

function uploadConsultationAttachment(filePath) {
  const token = String(wx.getStorageSync('token') || '');
  const path = BASE + '/attachments';
  if (!token) return Promise.reject(consultationFailure('请先登录后上传咨询图片', { statusCode: 401 }));
  if (typeof filePath !== 'string' || !filePath || filePath.length > 2048 || filePath.includes('\0')) {
    return Promise.reject(consultationFailure('请选择有效的咨询图片', { statusCode: 400 }));
  }
  const signer = require('./parameter');
  const device = require('./deviceFingerprint').getCachedDeviceFingerprint() || '';
  const header = signer.paramsToHeaders(signer.generateRequestParams(token, {}, path, device));
  const current = () => token === String(wx.getStorageSync('token') || '');
  return new Promise((resolve, reject) => wx.uploadFile({
    url: ORIGIN + path,
    filePath,
    name: 'file',
    timeout: 100000,
    header,
    success(response) {
      if (!current()) {
        reject(consultationFailure('登录账号已变更，图片未提交', { statusCode: 401, code: 'CONSULTATION_ACCOUNT_CHANGED' }));
        return;
      }
      let envelope;
      try { envelope = JSON.parse(response.data || ''); } catch (_) { envelope = null; }
      const result = envelope && typeof envelope === 'object' ? envelope : {};
      if (!(response.statusCode >= 200 && response.statusCode < 300) || result.code !== 0) {
        reject(consultationFailure(result.msg || '图片上传失败，可点击重试', { statusCode: response.statusCode }));
        return;
      }
      const item = result.data || {};
      let valid = false;
      try { consultationAttachmentID(item.attachment_id); valid = true; } catch (_) { valid = false; }
      if (!valid || item.status !== 'ready' || typeof item.name !== 'string' ||
        !['image/jpeg', 'image/png'].includes(item.mime_type) ||
        !Number.isSafeInteger(item.file_size) || item.file_size <= 0 || item.file_size > CONSULTATION_ATTACHMENT_MAX_BYTES ||
        !Number.isSafeInteger(item.width) || item.width <= 0 || !Number.isSafeInteger(item.height) || item.height <= 0 ||
        !/^[a-f0-9]{64}$/.test(String(item.sha256 || ''))) {
        reject(consultationFailure('图片上传回执无效，请重试', { statusCode: 502, code: 'CONSULTATION_ATTACHMENT_INVALID_RESPONSE' }));
        return;
      }
      resolve(item);
    },
    fail() {
      reject(consultationFailure(current() ? '图片上传失败，可点击重试' : '登录账号已变更，图片未提交', current()
        ? { networkError: true, code: 'CONSULTATION_ATTACHMENT_UPLOAD_FAILED' }
        : { statusCode: 401, code: 'CONSULTATION_ACCOUNT_CHANGED' }));
    },
  }));
}

function downloadConsultationAttachment(id, attachmentID, variant = 'original') {
  const requestID = consultationID(id);
  const idPart = consultationAttachmentID(attachmentID);
  const variantName = variant === 'thumbnail' ? 'thumbnail' : 'original';
  const path = `${BASE}/${requestID}/attachments/${idPart}?variant=${variantName}`;
  const token = String(wx.getStorageSync('token') || '');
  if (!token) return Promise.reject(consultationFailure('请先登录后查看咨询图片', { statusCode: 401 }));
  const signer = require('./parameter');
  const device = require('./deviceFingerprint').getCachedDeviceFingerprint() || '';
  const header = signer.paramsToHeaders(signer.generateRequestParams(token, {}, path, device));
  const current = () => token === String(wx.getStorageSync('token') || '');
  return new Promise((resolve, reject) => wx.downloadFile({
    url: ORIGIN + path,
    header,
    timeout: 60000,
    success(response) {
      if (!current()) {
        reject(consultationFailure('登录账号已变更，图片未打开', { statusCode: 401, code: 'CONSULTATION_ACCOUNT_CHANGED' }));
        return;
      }
      if (response.statusCode >= 200 && response.statusCode < 300 && response.tempFilePath) {
        resolve(response.tempFilePath);
        return;
      }
      reject(consultationFailure(response.statusCode === 404 ? '咨询图片不存在或无权读取' : '咨询图片加载失败，请重试', {
        statusCode: response.statusCode, code: 'CONSULTATION_ATTACHMENT_DOWNLOAD_FAILED',
      }));
    },
    fail() {
      reject(consultationFailure(current() ? '咨询图片加载失败，请重试' : '登录账号已变更，图片未打开', current()
        ? { networkError: true, code: 'CONSULTATION_ATTACHMENT_DOWNLOAD_FAILED' }
        : { statusCode: 401, code: 'CONSULTATION_ACCOUNT_CHANGED' }));
    },
  }));
}

function listConsultationRequests(query) {
  return request(BASE + queryString({ page: 1, page_size: 20, ...query }));
}

function getConsultationRequest(id) {
  return request(BASE + '/' + consultationID(id));
}

function createConsultationRequest(input, readerEntryToken) {
  const headers = require('./tracking/consultation').optionalConsultationHeaders(BASE, {}, readerEntryToken);
  return request(BASE, 'POST', input, headers);
}

function followUpConsultation(id, input) {
  return request(BASE + '/' + consultationID(id) + '/messages', 'POST', input);
}

function cancelConsultation(id, input) {
  return request(BASE + '/' + consultationID(id) + '/cancel', 'POST', input);
}

function confirmConsultationResolved(id, input) {
  return request(BASE + '/' + consultationID(id) + '/confirm-resolution', 'POST', input);
}

function reopenConsultation(id, input) {
  return request(BASE + '/' + consultationID(id) + '/reopen', 'POST', input);
}

function revokeConsultationContact(id, input) {
  return request(BASE + '/' + consultationID(id) + '/revoke-contact', 'POST', input);
}

function rescheduleConsultationCallback(id, input) {
  return request(BASE + '/' + consultationID(id) + '/callback', 'POST', input);
}

module.exports = {
  BASE,
  consultationID,
  consultationKey,
  consultationAttachmentID,
  request,
  listConsultationRequests,
  getConsultationRequest,
  createConsultationRequest,
  followUpConsultation,
  uploadConsultationAttachment,
  downloadConsultationAttachment,
  cancelConsultation,
  confirmConsultationResolved,
  reopenConsultation,
  revokeConsultationContact,
  rescheduleConsultationCallback,
};

export {};
