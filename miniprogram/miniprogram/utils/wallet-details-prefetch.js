'use strict';

// A navigation-time request handoff. It is deliberately memory-only and
// single-use so a different account, filter, or stale page can never reuse it.
const API_BASE_URL = 'https://api.jiadilingguang.com';
const DETAILS_PATH = '/api/v1/miniprogram/user/stones/details';
const MAX_AGE_MS = 8000;
let pending = null;

function request(token, body) {
  return new Promise((resolve, reject) => {
    wx.request({
      url: API_BASE_URL + DETAILS_PATH,
      method: 'POST',
      header: { token, 'Content-Type': 'application/json' },
      data: body,
      timeout: 8000,
      success: response => {
        const result = response.data || {};
        if (response.statusCode === 200 && result.code === 0) resolve(result.data || {});
        else reject(Object.assign(new Error(result.msg || '获取明细失败'), { statusCode: response.statusCode }));
      },
      fail: reject,
    });
  });
}

function bodyFor(type) {
  const body = { page: 1, page_size: 20, fast: true };
  if (type && type !== 'all') body.type = type;
  return body;
}

function keyFor(token, type) {
  return String(token || '') + '\u0000' + String(type || 'all');
}

function prefetchStoneDetails(token, type = 'all') {
  token = String(token || '');
  if (!token) return null;
  const key = keyFor(token, type);
  const now = Date.now();
  if (pending && pending.key === key && now - pending.startedAt <= MAX_AGE_MS) return pending.promise;
  const body = bodyFor(type);
  const entry = { key, startedAt: now, promise: request(token, body), timer: null };
  pending = entry;
  // Keep a successful response until the destination page takes it. The
  // rejection handler is consumed so a failed prefetch never creates an
  // unhandled promise in the mini-program runtime.
  entry.timer = setTimeout(() => {
    if (pending === entry) pending = null;
  }, MAX_AGE_MS);
  entry.promise.then(() => {}, () => {
    if (pending === entry) pending = null;
    if (entry.timer) clearTimeout(entry.timer);
  });
  return entry.promise;
}

function takeStoneDetailsPrefetch(token, type = 'all') {
  token = String(token || '');
  const entry = pending;
  pending = null;
  if (entry && entry.timer) clearTimeout(entry.timer);
  if (!entry || entry.key !== keyFor(token, type) || Date.now() - entry.startedAt > MAX_AGE_MS) return null;
  return entry.promise;
}

function clearStoneDetailsPrefetch() {
  if (pending && pending.timer) clearTimeout(pending.timer);
  pending = null;
}

module.exports = { prefetchStoneDetails, takeStoneDetailsPrefetch, clearStoneDetailsPrefetch };
