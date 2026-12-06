'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function apiHarness() {
  const calls = [];
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/phase3-api.js'), 'utf8'), {
    module, exports: module.exports, Promise, JSON, Error, Object, String, Number, Date, encodeURIComponent,
    wx: {
      getStorageSync: key => key === 'token' ? 'session-token' : 'device-one',
      request(options) { calls.push({ kind: 'request', options }); options.success({ statusCode: 200, data: { code: 0, data: { title: '验收手册', total_pages: 3 } } }); },
      downloadFile(options) { calls.push({ kind: 'download', options }); options.success({ statusCode: 200, tempFilePath: '/tmp/page-1.jpg' }); },
    },
    require: id => id === './parameter' ? {
      generateRequestParams: (token, body, apiPath, device) => ({ token, body, apiPath, device }),
      paramsToHeaders: value => ({ signedPath: value.apiPath, token: value.token }),
    } : {},
  });
  return { api: module.exports, calls };
}

test('document preview API signs metadata and individual private page downloads', async () => {
  const { api, calls } = apiHarness();
  const metadata = await api.getDocumentPreview('document one');
  const page = await api.downloadDocumentPreviewPage('document one', 2);
  assert.equal(metadata.total_pages, 3);
  assert.equal(page, '/tmp/page-1.jpg');
  assert.equal(calls[0].options.header.signedPath, '/api/v1/miniprogram/workbench/contents/document%20one/document-preview');
  assert.equal(calls[0].options.timeout, 60000);
  assert.equal(calls[1].options.header.signedPath, '/api/v1/miniprogram/workbench/contents/document%20one/document-preview/pages/2');
  assert.equal(calls[1].options.timeout, 60000);
});

function pageHarness(apiOverrides = {}, wxOverrides = {}) {
  let definition;
  const downloads = [], opened = [], dataPatches = [];
  const api = Object.assign({
    getDocumentPreview: async () => ({ title: '验收手册', total_pages: 3 }),
    downloadDocumentPreviewPage: async (_id, page) => { downloads.push(page); return '/tmp/page-' + page + '.jpg'; },
    getContent: async () => ({ media: [{ media_id: 'source-one', kind: 'document', title: '验收手册.pdf', mime: 'application/pdf' }] }),
    downloadWorkbenchMedia: async () => '/tmp/source.pdf',
  }, apiOverrides);
  const storage = { token: 'account-one' };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.js'), 'utf8'), {
    Page: value => { definition = value; }, require: () => api, Promise, JSON, Error, Object, String, Number, Array, Date, Math, encodeURIComponent,
    wx: {
      getStorageSync: key => storage[key] || '', hideShareMenu() {}, navigateBack() {},
      openDocument(options) { opened.push(options); options.success(); }, showToast() {},
      getWindowInfo() { return { windowHeight: 800 }; },
      createSelectorQuery() {
        return { in() { return this; }, select() { return this; }, boundingClientRect(callback) { this.callback = callback; return this; }, exec() { this.callback({ bottom: 1200 }); } };
      },
      ...wxOverrides,
    },
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values) {
      dataPatches.push(values);
      Object.keys(values).forEach(key => {
        const match = key.match(/^pages\[(\d+)\]$/);
        if (match) this.data.pages[Number(match[1])] = values[key];
        else Object.assign(this.data, { [key]: values[key] });
      });
    },
  });
  return { page, storage, downloads, opened, dataPatches };
}

test('inline preview loads the first page immediately and later pages only near the bottom', async () => {
  const h = pageHarness();
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.deepEqual(h.downloads, [1]);
  assert.equal(JSON.stringify(h.page.data.pages.map(item => [item.page, item.local_path])), JSON.stringify([[1, '/tmp/page-1.jpg']]));
  await h.page.onReachBottom();
  assert.deepEqual(h.downloads, [1, 2]);
  assert.equal(h.page.data.hasMore, true);
  await h.page.loadNextPage();
  assert.deepEqual(h.downloads, [1, 2, 3]);
  assert.equal(h.page.data.hasMore, false);
  assert.ok(h.dataPatches.some(patch => patch['pages[0]']));
  assert.ok(h.dataPatches.some(patch => patch['pages[2]']));
});

test('load-more tap ignores the event object and short pages auto-fill one page at a time', async () => {
  const h = pageHarness({}, {
    createSelectorQuery() {
      return { in() { return this; }, select() { return this; }, boundingClientRect(callback) { this.callback = callback; return this; }, exec() { this.callback({ bottom: 500 }); } };
    },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  await h.page.loadNextPage({ currentTarget: {} });
  assert.deepEqual(h.downloads, [1, 2]);
  await h.page.pageImageLoaded();
  assert.deepEqual(h.downloads, [1, 2, 3]);
});

test('old account page callbacks cannot expose a protected preview', async () => {
  let finish;
  const h = pageHarness({ downloadDocumentPreviewPage: () => new Promise(resolve => { finish = resolve; }) });
  h.page.onLoad({ id: 'document-one' });
  const pending = h.page.onShow();
  await tick();
  h.storage.token = 'account-two';
  finish('/tmp/old-account.jpg');
  await pending;
  assert.equal(h.page.data.pages.length, 0);
});

test('profile-access warm reload can initialize the reused page for a new account', async () => {
  const h = pageHarness();
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  h.page.onUnload();
  h.storage.token = 'account-two';
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.deepEqual(h.downloads, [1, 1]);
  assert.equal(h.page.data.pages[0].local_path, '/tmp/page-1.jpg');
});

test('original document remains available as an explicit fallback', async () => {
  const h = pageHarness();
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  await h.page.openOriginal();
  assert.equal(h.opened.length, 1);
  assert.equal(h.opened[0].filePath, '/tmp/source.pdf');
  assert.equal(h.opened[0].fileType, 'pdf');
});

test('permission loss clears downloaded page paths immediately', async () => {
  const denied = Object.assign(new Error('没有权限'), { statusCode: 403 });
  const h = pageHarness({ downloadDocumentPreviewPage: async (_id, page) => {
    if (page === 2) throw denied;
    h.downloads.push(page);
    return '/tmp/page-' + page + '.jpg';
  } });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.pages.length, 1);
  await h.page.loadNextPage();
  assert.equal(h.page.data.pages.length, 0);
  assert.equal(h.page.data.loading, false);
  assert.match(h.page.data.error, /没有权限/);
});

test('permission loss invalidates a private page download already in flight', async () => {
  let finishPage;
  const denied = Object.assign(new Error('没有权限'), { statusCode: 403 });
  const h = pageHarness({
    downloadDocumentPreviewPage: async (_id, page) => {
      if (page === 1) return '/tmp/page-1.jpg';
      return new Promise(resolve => { finishPage = resolve; });
    },
    getContent: async () => { throw denied; },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  const pendingPage = h.page.loadNextPage();
  await tick();
  await h.page.openOriginal();
  finishPage('/tmp/private-page-2.jpg');
  await pendingPage;
  assert.equal(h.page.data.pages.length, 0);
  assert.match(h.page.data.error, /没有权限/);
});

test('original-file failure does not replace the preview retry error', async () => {
  const h = pageHarness({
    getDocumentPreview: async () => { throw new Error('预览生成失败'); },
    getContent: async () => { throw new Error('原文件下载失败'); },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  await h.page.openOriginal();
  assert.equal(h.page.data.error, '预览生成失败');
  assert.equal(h.page.data.originalError, '原文件下载失败');
});

test('document preview page is registered and renders private lazy page images', () => {
  const app = JSON.parse(fs.readFileSync(path.join(root, 'app.json'), 'utf8'));
  assert.ok(app.subPackages.some(item => item.root === 'pages/documentpreview' && item.pages.includes('documentpreview')));
  const template = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.wxml'), 'utf8');
  assert.match(template, /wx:for="\{\{pages\}\}"/);
  assert.match(template, /lazy-load="\{\{true\}\}"/);
  assert.match(template, /bindtap="openOriginal"/);
  assert.match(template, /bindload="pageImageLoaded"/);
  const typedSource = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.ts'), 'utf8');
  assert.doesNotMatch(typedSource, /@ts-nocheck/);
});

test('a preview card uses page one and opens under the recipient’s own permissions', async () => {
  const { page, storage } = pageHarness();
  page.onLoad({ id: 'doc/one' });
  assert.equal(Object.keys(page.onShareAppMessage()).length, 0);
  await page.onShow();
  await page.onReachBottom();
  const card = page.onShareAppMessage();
  assert.equal(card.imageUrl, '/tmp/page-1.jpg');
  assert.equal(card.title, '验收手册');
  assert.equal(card.path, '/pages/documentpreview/documentpreview?id=doc%2Fone');
  storage.token = 'another-account';
  assert.equal(Object.keys(page.onShareAppMessage()).length, 0);
});

test('a cancelled preview becomes shareable again after a successful refresh', async () => {
  const h = pageHarness();
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  h.page.onHide();
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  h.downloads.length = 0;
  await h.page.onShow();
  const card = h.page.onShareAppMessage();
  assert.equal(card.imageUrl, '/tmp/page-1.jpg');
});

test('a failed first page preview permits sharing only after a successful retry', async () => {
  let failed = true;
  const h = pageHarness({ downloadDocumentPreviewPage: async (_id, page) => {
    if (page === 1 && failed) { failed = false; throw new Error('首页加载失败'); }
    return '/tmp/page-' + page + '.jpg';
  } });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  await h.page.retry();
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/page-1.jpg');
});

test('the rendered retry action restores sharing after a failed first page download', async () => {
  const attempts = [];
  let failed = true;
  const h = pageHarness({ downloadDocumentPreviewPage: async (_id, page) => {
    attempts.push(page);
    if (page === 1 && failed) {
      failed = false;
      throw new Error('首页加载失败');
    }
    return '/tmp/page-' + page + '.jpg';
  } });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.match(h.page.data.pageError, /首页加载失败/);
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
  const template = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.wxml'), 'utf8');
  const retryAction = template.match(/\{\{pageError\}\}[^\n]*bindtap="(\w+)"/)?.[1];
  assert.equal(retryAction, 'retryNextPage');
  await h.page[retryAction]();
  assert.deepEqual(attempts, [1, 1]);
  assert.equal(h.page.onShareAppMessage().imageUrl, '/tmp/page-1.jpg');
});
