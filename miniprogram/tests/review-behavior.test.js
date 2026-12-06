'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const settle = () => new Promise(resolve => setImmediate(resolve));
function load(relative, globals, imports = {}) {
  const file = path.join(root, relative);
  const nativeRequire = createRequire(file);
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
    ...globals, setTimeout, clearTimeout, console, module, exports: module.exports,
    require: name => Object.hasOwn(imports, name) ? imports[name] : nativeRequire(name),
  }, { filename: file });
  return module.exports;
}
function instance(definition, route) {
  return { ...definition, route, data: structuredClone(definition.data), setData(patch, cb) {
    for (const [key, value] of Object.entries(patch)) {
      const match = key.match(/^pages\[(\d+)\](\.error)?$/);
      if (!match) this.data[key] = value;
      else if (match[2]) this.data.pages[+match[1]].error = value;
      else this.data.pages[+match[1]] = value;
    }
    cb?.();
  } };
}
function reader() {
  const requests = [], downloads = [], events = [];
  let name = '';
  const wx = {
    getStorageSync: () => '', setStorageSync() {}, getWindowInfo: () => ({ windowWidth: 375 }),
    createVideoContext: () => ({ pause() {} }), hideShareMenu: () => events.push('hide'),
    showShareMenu: request => events.push([...request.menus]),
    downloadFile: request => downloads.push(request),
    createVideoDecoder: () => ({
      start({ source }) { name = source; },
      getFrameData: () => ({ width: 1, height: 1, data: new Uint8Array([1, 2, 3, 255]).buffer }),
      remove() {},
    }),
    createOffscreenCanvas: () => ({ getContext: () => ({
      createImageData: () => ({ data: new Uint8ClampedArray(4) }), putImageData() {},
    }) }),
    canvasToTempFilePath: request => request.success({ tempFilePath: name + '.jpg' }),
    getFileSystemManager: () => ({ unlink() {} }),
  };
  const api = {
    resolveReaderOptions: async options => options, mediaURL: value => value,
    request: pathname => new Promise((resolve, reject) => requests.push({ pathname, resolve, reject })),
  };
  const routes = require(path.join(root, 'utils/tracking/routes.js'));
  const tracking = load('utils/tracking/index.js', { wx }, { './core': {}, './api': {}, './routes': routes });
  tracking.refreshConfig = async () => ({ enabled: false });
  const frame = load('utils/video-share-frame.js', { wx });
  let definition;
  load('pages/contentreader/contentreader.js', { wx, Page: value => { definition = value; } }, {
    '../../utils/tracking/index': tracking, '../../utils/tracking/api': api,
    '../../utils/protected-media': { resolveProtectedMediaURL: async value => value },
    '../../utils/video-share-frame': frame,
    '../../utils/note-reader-actions': { data: {}, methods: {} },
    '../../utils/note-interactions': { data: {}, methods: {} },
  });
  const page = instance(tracking.wrapPage(definition), 'pages/contentreader/contentreader');
  const note = id => ({ content_id: id, version: 1, title: id, body: '视频笔记',
    media: [{ kind: 'video', media_id: id, url: 'https://fixture.example/' + id }] });
  const open = async id => { page.onLoad({ content_id: id, content_version: 1 }); page.onShow(); await settle(); };
  return { page, requests, downloads, events, note, open };
}
const both = ['shareAppMessage', 'shareTimeline'];
test('video page restores button and native menus on an ordinary first-frame failure', async () => {
  const h = reader();
  await h.open('video_ordinary');
  h.requests[0].resolve(h.note('video_ordinary'));
  await settle();
  assert.equal(h.page.data.videoSharePreparing, true);
  h.downloads[0].fail(new Error('download failed'));
  await settle();
  assert.equal(h.page.data.videoSharePreparing, false);
  assert.deepEqual(h.events.at(-1), both);
  assert.match(h.page.onShareAppMessage().path, /video_ordinary/);
  assert.match(h.page.onShareAppMessage().imageUrl, /fallback|home-/);
});
test('old video completion cannot unlock or overwrite a new note while the new frame is pending', async () => {
  const h = reader();
  await h.open('video_older');
  h.requests[0].resolve(h.note('video_older'));
  await settle();
  h.page.acceptExternalEntry({ content_id: 'video_newer', content_version: 1 });
  await settle();
  h.requests[1].resolve(h.note('video_newer'));
  await settle();
  assert.equal(h.downloads.length, 2);
  const before = h.events.length;
  h.downloads[0].success({ statusCode: 200, tempFilePath: '/tmp/older' });
  await settle();
  assert.equal(h.page.data.videoSharePreparing, true);
  assert.equal(h.events.length, before);
  assert.match(h.page.onShareAppMessage().path, /video_newer/);
  assert.match(h.page.onShareAppMessage().imageUrl, /fallback|home-/);
  h.downloads[1].success({ statusCode: 200, tempFilePath: '/tmp/newer' });
  await settle();
  assert.equal(h.page.data.videoSharePreparing, false);
  assert.deepEqual(h.events.at(-1), both);
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/newer.jpg');
  assert.equal(h.page.onShareTimeline().imageUrl, '/tmp/newer.jpg');
});
test('failed foreground revalidation after cancelling unfinished capture preserves sharing for retained video', async () => {
  const h = reader();
  await h.open('video_return');
  h.requests[0].resolve(h.note('video_return'));
  await settle();
  assert.equal(h.page.data.videoSharePreparing, true);
  assert.equal(h.downloads.length, 1);
  h.page.onHide();
  h.page.onShow();
  await settle();
  assert.equal(h.requests.length, 2);
  h.requests[1].reject(Object.assign(new Error('temporary network error'), { networkError: true }));
  h.downloads[0].success({ statusCode: 200, tempFilePath: '/tmp/cancelled' });
  await settle();
  assert.equal(h.page.data.contentReady, true);
  assert.match(h.page.data.error, /内容刷新失败/);
  assert.equal(h.downloads.length, 1, 'no replacement frame download was started');
  assert.deepEqual({ preparing: h.page.data.videoSharePreparing, menu: h.events.at(-1) },
    { preparing: false, menu: both }, 'retained video should no longer have a disabled share button or hidden native menus');
});

function document(token, { allow = true, failPage1 = false } = {}) {
  const storage = { token };
  const calls = [], opened = [];
  const id = 'doc/original';
  const wp = '/api/v1/miniprogram/workbench';
  const documentPath = wp + '/contents/' + encodeURIComponent(id);
  function record(request, kind) {
    const url = new URL(request.url);
    const signedPath = request.header.signedPath;
    assert.equal(signedPath, url.pathname + url.search);
    calls.push([kind, signedPath, request.header.token]);
    if (!allow) { request.success({ statusCode: 403, data: { msg: '没有权限' } }); return; }
    if (kind === 'request') {
      const data = url.pathname.endsWith('/document-preview')
        ? { total_pages: 2, title: '验收原件' }
        : { media: [{ kind: 'document', media_id: 'original-asset', title: '验收原件.pdf' }] };
      request.success({ statusCode: 200, data: { code: 0, data } });
      return;
    }
    if (url.pathname.endsWith('/pages/1') && failPage1) {
      failPage1 = false;
      request.fail();
      return;
    }
    const filename = url.pathname.endsWith('/original-asset') ? '/original.pdf' : '/page-' + url.pathname.split('/').at(-1) + '.jpg';
    request.success({ statusCode: 200, tempFilePath: '/tmp/' + token + filename });
  }
  const wx = {
    getStorageSync: key => storage[key] || '', hideShareMenu() {},
    request: value => record(value, 'request'), downloadFile: value => record(value, 'download'),
    openDocument: value => opened.push(value),
  };
  const signer = {
    generateRequestParams: (token, _body, signedPath) => ({ token, signedPath }),
    paramsToHeaders: value => value,
  };
  const api = load('utils/phase3-api.js', { wx }, { './parameter': signer });
  let definition;
  load('pages/documentpreview/documentpreview.js', { wx, Page: value => { definition = value; } },
    { '../../utils/phase3-api': api });
  return { id, documentPath, wp, storage, calls, opened, page: instance(definition, 'pages/documentpreview/documentpreview') };
}
async function follow(h, options = { id: h.id }) {
  h.page.onLoad(options);
  await h.page.onShow();
}
test('document card preserves original resource and a fresh recipient signs independently', async () => {
  const sender = document('sender');
  await follow(sender);
  await sender.page.onReachBottom();
  const card = sender.page.onShareAppMessage();
  assert.equal(card.imageUrl, '/tmp/sender/page-1.jpg');
  assert.equal(card.path, '/pages/documentpreview/documentpreview?id=doc%2Foriginal');
  const sharedURL = new URL(card.path, 'https://fixture.example');
  const sharedOptions = Object.fromEntries(sharedURL.searchParams);
  assert.deepEqual(sharedOptions, { id: sender.id });
  await sender.page.openOriginal();
  assert.equal(sender.opened[0].filePath, '/tmp/sender/original.pdf');
  assert.equal(sender.opened[0].showMenu, true);
  assert.deepEqual(sender.calls.at(-1), ['download', sender.wp + '/media/original-asset', 'sender']);
  sender.storage.token = 'changed-account';
  assert.equal(Object.keys(sender.page.onShareAppMessage()).length, 0);

  const denied = document('recipient-denied', { allow: false });
  await follow(denied, sharedOptions);
  assert.deepEqual(denied.calls, [['request', denied.documentPath + '/document-preview', 'recipient-denied']]);
  assert.equal(denied.page.data.pages.length, 0);
  assert.match(denied.page.data.error, /没有权限/);
  assert.equal(Object.keys(denied.page.onShareAppMessage()).length, 0);

  const allowed = document('recipient-allowed');
  await follow(allowed, sharedOptions);
  assert.deepEqual(allowed.calls, [
    ['request', allowed.documentPath + '/document-preview', 'recipient-allowed'],
    ['download', allowed.documentPath + '/document-preview/pages/1', 'recipient-allowed'],
  ]);
  assert.equal(allowed.page.data.pages[0].local_path, '/tmp/recipient-allowed/page-1.jpg');
});
test('the document retry action wired in WXML restores share after a page-one download failure', async () => {
  const h = document('sender', { failPage1: true });
  await follow(h);
  assert.match(h.page.data.pageError, /文档预览页加载失败/);
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  const wxml = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.wxml'), 'utf8');
  const retry = wxml.match(/\{\{pageError\}\}[^\n]*bindtap="(\w+)"/)[1];
  assert.equal(retry, 'retryNextPage');
  await h.page[retry]();
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/sender/page-1.jpg');
  assert.equal(h.calls.filter(([kind]) => kind === 'download').length, 2);
});
test('a failed first-page image display disables document sharing until re-download succeeds', async () => {
  const h = document('sender');
  await follow(h);
  const event = { currentTarget: { dataset: { page: 1 } } };
  h.page.pageImageError(event);
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  await h.page.retryPreviewPage(event);
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/sender/page-1.jpg');
});

test('a completed video task does not open native menus before the first onShow', async () => {
  const h = reader();
  h.page.onLoad({ content_id: 'video_pre_show', content_version: 1 });
  await settle();
  h.requests[0].resolve(h.note('video_pre_show'));
  await settle();
  assert.equal(h.page.data.videoSharePreparing, true);
  h.downloads[0].fail(new Error('download failed'));
  await settle();
  assert.equal(h.page.data.videoSharePreparing, false);
  assert.equal(h.events.some(Array.isArray), false, 'native menus must wait until the reader is visible');
  h.page.onShow();
  assert.deepEqual(h.events.at(-1), both);
});

test('a cancelled in-flight document preview cannot replace the new first page after reopening', async () => {
  const h = document('sender');
  const actual = h.page.setData;
  const pending = [];
  const freshPage = load('pages/documentpreview/documentpreview.js', {
    wx: { getStorageSync: () => 'sender', hideShareMenu() {} },
    Page: definition => Object.assign(h.page, definition, { setData: actual }),
  }, { '../../utils/phase3-api': {
    getDocumentPreview: async () => ({ title: '验收原件', total_pages: 2 }),
    downloadDocumentPreviewPage: () => new Promise(resolve => pending.push(resolve)),
  } });
  assert.ok(freshPage);
  h.page.onLoad({ id: h.id });
  const first = h.page.onShow();
  await settle();
  assert.equal(pending.length, 1);
  h.page.onHide();
  const second = h.page.onShow();
  await settle();
  assert.equal(pending.length, 2);
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  pending[1]('/tmp/new-page-1.jpg');
  await second;
  pending[0]('/tmp/cancelled-page-1.jpg');
  await first;
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/new-page-1.jpg');
});
