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
  await api.previewContent('document one', 7, 60000);
  assert.equal(metadata.total_pages, 3);
  assert.equal(page, '/tmp/page-1.jpg');
  assert.equal(calls[0].options.header.signedPath, '/api/v1/miniprogram/workbench/contents/document%20one/document-preview');
  assert.equal(calls[0].options.timeout, 60000);
  assert.equal(calls[1].options.header.signedPath, '/api/v1/miniprogram/workbench/contents/document%20one/document-preview/pages/2');
  assert.equal(calls[1].options.timeout, 60000);
  assert.equal(calls[2].options.timeout, 60000);
  assert.equal(calls[2].options.method, 'POST');
});

function pageHarness(apiOverrides = {}, wxOverrides = {}) {
  let definition;
  const downloads = [], opened = [], dataPatches = [];
  const api = Object.assign({
    getDocumentPreview: async () => ({ title: '验收手册', total_pages: 3 }),
    downloadDocumentPreviewPage: async (_id, page) => { downloads.push(page); return '/tmp/page-' + page + '.jpg'; },
    getContent: async id => ({ content_id: id, owner_id: 'owner-a', type: 'document', body_format: 'document_v1', status: 'draft', revision: 2, version: 0, media: [{ media_id: 'source-one', kind: 'document', title: '验收手册.pdf', mime: 'application/pdf' }] }),
    downloadWorkbenchMedia: async () => '/tmp/source.pdf',
  }, apiOverrides);
  const storage = { token: 'account-one' };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.js'), 'utf8'), {
    exports: {}, Page: value => { definition = value; }, require: name => name.endsWith('/document-customer-share') || name.endsWith('/document-forward') ? require('../miniprogram/utils/' + name.split('/').pop()) : api, Promise, JSON, Error, Object, String, Number, Array, Date, Math, encodeURIComponent,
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
  let contentReads = 0;
  const denied = Object.assign(new Error('没有权限'), { statusCode: 403 });
  const h = pageHarness({
    downloadDocumentPreviewPage: async (_id, page) => {
      if (page === 1) return '/tmp/page-1.jpg';
      return new Promise(resolve => { finishPage = resolve; });
    },
    getContent: async id => {
      if (++contentReads > 1) throw denied;
      return { content_id: id, owner_id: 'owner-a', type: 'document', body_format: 'document_v1', status: 'draft', revision: 2, version: 0,
        media: [{ media_id: 'source-one', kind: 'document', title: '验收手册.pdf', mime: 'application/pdf' }] };
    },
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
  assert.match(template, /open-type="share">分享预览/);
  const typedSource = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.ts'), 'utf8');
  assert.doesNotMatch(typedSource, /@ts-nocheck/);
});
test('the private preview explicitly publishes one customer card, blocks double taps and can revoke it', async () => {
  let current = { content_id: 'document-one', owner_id: 'owner-a', type: 'document', body_format: 'document_v1', status: 'draft', revision: 2, version: 0,
    media: [{ media_id: 'source-one', kind: 'document' }] };
  const calls = [], dialogs = [], navigations = [];
  const h = pageHarness({
    getContent: async () => current,
    previewContent: async (_id, revision, timeout) => { calls.push(['preview', revision, timeout]); return { preview_token: 'preview-one' }; },
    mutationKey: prefix => prefix + '-key',
    publishContent: async () => {
      calls.push(['publish']);
      current = { ...current, status: 'published', revision: 3, version: 1 };
      return { content: current };
    },
    revokeContent: async (_id, revision, reason) => {
      calls.push(['revoke', revision, reason]);
      current = { ...current, status: 'revoked', revision: 4 };
      return current;
    },
  }, {
    showModal(options) { dialogs.push(options); },
    navigateTo(options) { navigations.push(options.url); },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  const first = h.page.shareDocumentWithCustomer();
  await h.page.shareDocumentWithCustomer();
  assert.equal(dialogs.length, 1);
  assert.deepEqual(calls, []);
  dialogs[0].success({ confirm: true });
  await first;
  assert.deepEqual(calls, [['preview', 2, 60000], ['publish']]);
  assert.equal(navigations[0], '/pages/contentreader/contentreader?content_id=document-one&content_version=1');

  h.page.revokeCustomerAccess();
  assert.match(dialogs[1].content, /已经发出的文档卡片/);
  dialogs[1].success({ confirm: true, content: '资料失效' });
  await tick();
  assert.deepEqual(calls.at(-1), ['revoke', 3, '资料失效']);
  assert.equal(h.page.data.status, 'revoked');
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
});


test('a failed conversion keeps the authorized original available to forward', async () => {
  const sent = [];
  const h = pageHarness({
    getDocumentPreview: async () => { throw new Error('文档转换暂时失败'); },
  }, { shareFileMessage(options) { sent.push([options.fileName, options.filePath]); options.success(); } });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.error, '文档转换暂时失败');
  await h.page.forwardOriginal();
  assert.deepEqual(sent, [['验收手册.pdf', '/tmp/source.pdf']]);
  assert.equal(h.page.data.forwardStatus, '');
});

test('read-only access still previews the document without exposing publishing or forwarding', async () => {
  const h = pageHarness({
    getContent: async id => ({ content_id: id, owner_id: 'owner-a', type: 'document', body_format: 'document_v1', read_only: true }),
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.pages.length, 1);
  assert.equal(h.page.data.ownerID, '');
  assert.equal(h.page.data.status, '');
  assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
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

  const denied = Object.assign(new Error('文档不可访问'), { statusCode: 403 });
  const recipient = pageHarness({ getDocumentPreview: async () => { throw denied; } });
  recipient.page.onLoad({ id: 'doc/one' });
  await recipient.page.onShow();
  assert.equal(recipient.page.data.accessDenied, true);
  assert.deepEqual(recipient.downloads, []);
  assert.equal(Object.keys(recipient.page.onShareAppMessage()).length, 0);
});
