// @ts-nocheck
'use strict';
// AI 流式生成通道（B6 抽取自 chat 页）：复用 /ai/chat/stream SSE 端点与跨块解析，
// 支持通用聊天及采用工作台机构权益和现价的内容写作。
const { generateRequestParams, paramsToHeaders } = require('./parameter');
const { getCachedDeviceFingerprint } = require('./deviceFingerprint');

const API_BASE_URL = 'https://api.jiadilingguang.com';
const STREAM_PATH = '/api/v1/miniprogram/ai/chat/stream';
const WRITING_PATH = '/api/v1/miniprogram/workbench/writing';

function startQuotedWriting(options, token, deviceID) {
  let phase = 'quote';
  let requestTask;
  const finish = (callback, ...args) => {
    if (phase === 'done') return;
    phase = 'done';
    requestTask = null;
    if (callback) callback(...args);
  };
  const begin = stones => {
    if (phase !== 'confirm') return;
    if (token !== String(wx.getStorageSync('token') || '') || options.onStart && options.onStart() === false) {
      finish(options.onCancel);
      return;
    }
    if (phase !== 'confirm') return;
    phase = 'stream';
    const task = openAIStream({
      ...options,
      onChunk(text) {
        if (phase === 'stream' && token === String(wx.getStorageSync('token') || '') && options.onChunk) options.onChunk(text);
      },
      onDone: text => finish(options.onDone, text),
      onError: (message, status) => finish(options.onError, message, status),
    }, token, deviceID, WRITING_PATH + '/stream', stones);
    if (phase === 'stream') requestTask = task;
  };
  const path = WRITING_PATH + '/quote';
  const headers = paramsToHeaders(generateRequestParams(token, {}, path, deviceID));
  const task = wx.request({
    url: API_BASE_URL + path,
    method: 'GET',
    header: headers,
    timeout: 10000,
    success(response) {
      if (phase !== 'quote') return;
      if (token !== String(wx.getStorageSync('token') || '')) { finish(options.onCancel); return; }
      const payload = response.data || {};
      const { stones, included } = payload.data || {};
      const valid = Number.isSafeInteger(stones) && (included === true && stones === 0 || included === false && stones > 0);
      if (response.statusCode !== 200 || payload.code !== 0 || !valid) {
        finish(options.onError, payload.msg || '暂时无法获取 AI 写作报价，请稍后重试', response.statusCode);
        return;
      }
      phase = 'confirm';
      requestTask = null;
      if (included) { begin(0); return; }
      wx.showModal({
        title: '确认 AI 写作',
        content: `本次生成将消耗 ${stones} 灵石`,
        confirmText: '确认生成',
        success: result => {
          if (phase !== 'confirm') return;
          if (result.confirm) begin(stones);
          else finish(options.onCancel);
        },
        fail: () => { if (phase === 'confirm') finish(options.onCancel); },
      });
    },
    fail: () => {
      if (phase === 'quote') finish(options.onError, '暂时无法获取 AI 写作报价，请检查网络后重试');
    },
  });
  if (phase === 'quote') requestTask = task;
  return {
    abort() {
      const active = requestTask;
      finish();
      if (active) active.abort();
    },
  };
}

function arrayBufferToString(buffer) {
  const bytes = new Uint8Array(buffer);
  // UTF-8 解码：微信基础库 TextDecoder 可用性不稳定，手写多字节还原。
  const replacement = '\uFFFD';
  const isContinuation = value => value >= 0x80 && value <= 0xBF;
  let out = '';
  let i = 0;
  while (i < bytes.length) {
    const first = bytes[i];
    if (first < 0x80) { out += String.fromCharCode(first); i += 1; continue; }

    let length = 0;
    let secondMin = 0x80;
    let secondMax = 0xBF;
    if (first >= 0xC2 && first <= 0xDF) length = 2;
    else if (first >= 0xE0 && first <= 0xEF) {
      length = 3;
      if (first === 0xE0) secondMin = 0xA0;
      if (first === 0xED) secondMax = 0x9F;
    } else if (first >= 0xF0 && first <= 0xF4) {
      length = 4;
      if (first === 0xF0) secondMin = 0x90;
      if (first === 0xF4) secondMax = 0x8F;
    } else {
      out += replacement;
      i += 1;
      continue;
    }

    if (i + 1 >= bytes.length) { out += replacement; break; }
    const second = bytes[i + 1];
    if (second < secondMin || second > secondMax) {
      out += replacement;
      i += 1;
      continue;
    }

    let valid = true;
    let consumed = 2;
    for (; consumed < length; consumed++) {
      if (i + consumed >= bytes.length) {
        out += replacement;
        i = bytes.length;
        valid = false;
        break;
      }
      if (!isContinuation(bytes[i + consumed])) {
        out += replacement;
        i += consumed;
        valid = false;
        break;
      }
    }
    if (!valid) continue;

    if (length === 2) {
      out += String.fromCharCode(((first & 0x1F) << 6) | (second & 0x3F));
    } else if (length === 3) {
      out += String.fromCharCode(((first & 0x0F) << 12) | ((second & 0x3F) << 6) | (bytes[i + 2] & 0x3F));
    } else {
      const codePoint = ((first & 0x07) << 18) | ((second & 0x3F) << 12) |
        ((bytes[i + 2] & 0x3F) << 6) | (bytes[i + 3] & 0x3F);
      const surrogate = codePoint - 0x10000;
      out += String.fromCharCode(0xD800 + (surrogate >> 10), 0xDC00 + (surrogate & 0x3FF));
    }
    i += length;
  }
  return out;
}

/**
 * 就地发起 AI 流式生成。回调均为可选；返回 requestTask（含 abort）。
 * events: { onChunk(text), onDone(fullText), onError(message, statusCode?) }
 */
function startAIStream(options) {
  const token = String(wx.getStorageSync('token') || '');
  const deviceID = getCachedDeviceFingerprint() || '';
  return options.workbenchWriting
    ? startQuotedWriting(options, token, deviceID)
    : openAIStream(options, token, deviceID, options.path || STREAM_PATH);
}

function openAIStream(options, token, deviceID, path, expectedStones) {
  const body = options.requestBody || {
    messages: options.messages || [],
    system_prompt: options.systemPrompt || '',
    ...(options.sessionNo ? { session_no: options.sessionNo } : {}),
  };
  if (expectedStones !== undefined) body.expected_stones = expectedStones;
  const params = generateRequestParams(token, JSON.stringify(body), path, deviceID);
  const headers = paramsToHeaders(params);

  let fullContent = '';
  let pendingBytes = new Uint8Array(0);
  let settled = false;
  let completed = false;

  const finish = (ok, message, statusCode) => {
    if (settled) return;
    settled = true;
    if (ok && options.onDone) options.onDone(fullContent);
    if (!ok && options.onError) options.onError(message || '生成失败，请重试', statusCode);
  };

  const processLine = line => {
    if (settled || completed || !line.startsWith('data:')) return;
    const payload = line.substring(5).trim();
    if (!payload) return;
    if (payload === '[DONE]') {
      completed = true;
      if (!options.requireDone) finish(true);
      return;
    }
    try {
      const data = JSON.parse(payload);
      if (options.onEvent && options.onEvent(data) === false) {
        completed = true;
        finish(true);
        return;
      }
      if (data.type === 'content' && data.content) {
        fullContent += data.content;
        if (options.onChunk) options.onChunk(fullContent);
      } else if (data.type === 'done') {
        completed = true;
        if (!options.requireDone) finish(true);
      } else if (data.type === 'error') {
        finish(false, data.error || '生成失败，请重试');
      }
    } catch (_) { /* 忽略无法解析的单行，不能把协议错误当正文 */ }
  };

  const processBytes = (bytes, flushTail = false) => {
    if (settled) return;
    const combined = new Uint8Array(pendingBytes.length + bytes.length);
    combined.set(pendingBytes);
    combined.set(bytes, pendingBytes.length);
    const lines = [];
    let start = 0;
    for (let index = 0; index < combined.length; index++) {
      if (combined[index] === 10) {
        lines.push(arrayBufferToString(combined.slice(start, index).buffer));
        start = index + 1;
      }
    }
    if (flushTail && start < combined.length) {
      lines.push(arrayBufferToString(combined.slice(start).buffer));
      pendingBytes = new Uint8Array(0);
    } else {
      pendingBytes = combined.slice(start);
    }
    for (const line of lines) {
      processLine(line);
      if (settled) break;
    }
  };

  const requestTask = wx.request({
    url: API_BASE_URL + path,
    method: 'POST',
    header: { ...headers, 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    data: body,
    enableChunked: true,
    success: res => {
      if (res.statusCode === 402 && res.data) {
        const data = res.data || {};
        const required = Number((data.data || {}).required || 0);
        const current = Number((data.data || {}).current || 0);
        finish(false, `当前生成需要 ${required} 灵石，你的余额为 ${current} 灵石，请先充值后再试。`, 402);
        return;
      }
      if (res.statusCode === 200 && res.data && typeof res.data === 'object' && res.data.code !== undefined && res.data.code !== 0) {
        finish(false, res.data.msg || '生成失败，请重试', res.statusCode);
        return;
      }
      if (res.statusCode !== 200) {
        const message = res.data && typeof res.data === 'object' && res.data.msg;
        finish(false, message || (res.statusCode === 403 ? '工作台授权已失效，请联系管理员后重试。' : res.statusCode === 401 ? '登录已失效，请重新登录。' : `生成失败：${res.statusCode}`), res.statusCode);
        return;
      }
      processBytes(new Uint8Array(0), true);
      if (!settled) finish(!options.requireDone || completed, '生成尚未完成，请重试');
    },
    fail: err => finish(false, `网络错误：${(err && err.errMsg) || '请稍后重试'}`),
  });

  requestTask.onChunkReceived(res => {
    try {
      processBytes(new Uint8Array(res.data));
    } catch (_) { /* 网络块异常不中断整体流 */ }
  });

  return requestTask;
}

module.exports = { startAIStream, arrayBufferToString };
export {};
