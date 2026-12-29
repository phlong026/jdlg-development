'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function apiHarness(download) {
  const calls = [];
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/phase3-api.js'), 'utf8'), {
    module, exports: module.exports, Promise, JSON, Error, Object, String, Number, Date, encodeURIComponent,
    wx: {
      getStorageSync: key => key === 'token' ? 'session-token' : 'device-one',
      request(options) { calls.push({ kind: 'request', options }); options.success({ statusCode: 200, data: { code: 0, data: { title: '验收手册', total_pages: 3 } } }); },
      downloadFile(options) { calls.push({ kind: 'download', options }); if (download) return download(options); options.success({ statusCode: 200, tempFilePath: '/tmp/page-1.jpg' }); },
    },
    require: id => id === './document-first-page' ? require('../miniprogram/utils/document-first-page') : id === './parameter' ? {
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
    exports: {}, Page: value => { definition = value; }, require: name => name.endsWith('/document-customer-share') ? require('../miniprogram/utils/document-customer-share') : api, Promise, JSON, Error, Object, String, Number, Array, Date, Math, encodeURIComponent,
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

test('document preview consumes the tap handoff without downloading the first page twice', async () => {
  let handoffs = 0;
  let directLoads = 0;
  const h = pageHarness({
    take: id => {
      handoffs++;
      return Promise.resolve({ localPath: '/tmp/prefetched-page.jpg', metadata: { content_id: id, title: '预取文档', total_pages: 2, read_only: true } });
    },
    getDocumentFirstPage: async () => {
      directLoads++;
      return { localPath: '/tmp/direct-page.jpg', metadata: { content_id: 'document-one', title: '直接请求', total_pages: 2, read_only: true } };
    },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(handoffs, 1);
  assert.equal(directLoads, 0);
  assert.equal(h.page.data.pages[0].local_path, '/tmp/prefetched-page.jpg');
  assert.equal(h.page.data.title, '预取文档');
});

test('document preview prefetch is deduplicated per account and never handed to another account', async () => {
  let account = 'account-one';
  let calls = 0;
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/document-preview-prefetch.js'), 'utf8'), {
    module, exports: module.exports, Map, Promise, Date, String, Number,
    wx: { getStorageSync: key => key === 'token' ? account : '' },
  });
  const loader = async id => ({ id, call: ++calls });
  const first = module.exports.start('document-one', loader);
  assert.strictEqual(module.exports.start('document-one', loader), first);
  assert.deepEqual(await module.exports.take('document-one'), { id: 'document-one', call: 1 });
  assert.equal(module.exports.take('document-one'), null);
  account = 'account-two';
  module.exports.start('document-one', loader);
  assert.deepEqual(await module.exports.take('document-one'), { id: 'document-one', call: 2 });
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
  assert.equal(h.opened[0].showMenu, false);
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
  assert.doesNotMatch(template, /open-type="share"|分享预览|转发原文件/);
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
  assert.equal(h.page.onShareAppMessage, undefined);
});


test('a failed conversion keeps the authorized original available for local viewing', async () => {
  const h = pageHarness({
    getDocumentPreview: async () => { throw new Error('文档转换暂时失败'); },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.error, '文档转换暂时失败');
  await h.page.openOriginal();
  assert.equal(h.opened[0].filePath, '/tmp/source.pdf');
  assert.equal(h.opened[0].showMenu, false);
  assert.equal(h.page.forwardOriginal, undefined);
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
  assert.equal(h.page.onShareAppMessage, undefined);
});

test('private document preview hides sharing and still checks access to old preview links', async () => {
  let menusHidden = 0;
  const { page } = pageHarness({}, { hideShareMenu() { menusHidden++; } });
  page.onLoad({ id: 'doc/one' });
  await page.onShow();
  await page.onReachBottom();
  assert.ok(menusHidden > 0);
  assert.equal(page.data.pages[0].local_path, '/tmp/page-1.jpg');
  assert.equal(page.onShareAppMessage, undefined);
  const template = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.wxml'), 'utf8');
  assert.doesNotMatch(template, /open-type="share"|分享预览/);
  assert.match(template, /bindtap="shareDocumentWithCustomer"/);

  const denied = Object.assign(new Error('文档不可访问'), { statusCode: 403 });
  const recipient = pageHarness({ getDocumentPreview: async () => { throw denied; } });
  recipient.page.onLoad({ id: 'doc/one' });
  await recipient.page.onShow();
  assert.equal(recipient.page.data.accessDenied, true);
  assert.deepEqual(recipient.downloads, []);
  assert.equal(recipient.page.onShareAppMessage, undefined);
});

test('saving a page for Moments rechecks access, then stores the current image', async () => {
  const saved = [], modals = [], toasts = [];
  const h = pageHarness({}, {
    showModal(options) { modals.push(options); options.success({ confirm: true }); },
    saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); },
    showToast(options) { toasts.push(options); },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  await h.page.savePageForMoments({ currentTarget: { dataset: { page: 1 } } });
  assert.match(modals[0].content, /朋友圈/);
  assert.deepEqual(h.downloads, [1, 1], '带出小程序前按当前授权重新下载这一页');
  assert.deepEqual(saved, ['/tmp/page-1.jpg']);
  assert.ok(toasts.some(toast => toast.title === '已保存到相册'));
  assert.equal(h.page.data.savingPage, 0);
});

test('declining the confirm or a denied album save leaves the page state clean', async () => {
  const deny = Object.assign(new Error('拒绝'), { errMsg: 'saveImageToPhotosAlbum:fail auth deny' });
  const declined = pageHarness({}, {
    showModal(options) { options.success({ confirm: false }); },
    saveImageToPhotosAlbum(options) { options.success(); },
    showToast() {},
  });
  declined.page.onLoad({ id: 'document-one' });
  await declined.page.onShow();
  await declined.page.savePageForMoments({ currentTarget: { dataset: { page: 1 } } });
  assert.deepEqual(declined.downloads, [1], '取消确认后不额外取图');
  assert.equal(declined.page.data.savingPage, 0);

  const deniedSave = pageHarness({}, {
    showModal(options) { options.success({ confirm: true }); },
    saveImageToPhotosAlbum(options) { options.fail(deny); },
    showToast() {},
  });
  deniedSave.page.onLoad({ id: 'document-one' });
  await deniedSave.page.onShow();
  await deniedSave.page.savePageForMoments({ currentTarget: { dataset: { page: 1 } } });
  assert.equal(deniedSave.page.data.savingPage, 0);
  assert.equal(deniedSave.page.data.accessDenied, false, '相册权限失败不等于文档访问失效');
  assert.equal(deniedSave.page.data.pages.length, 1);
});

test('permission loss during the save recheck clears the protected preview', async () => {
  const denied = Object.assign(new Error('没有权限'), { statusCode: 403 });
  let reads = 0;
  const h = pageHarness({ downloadDocumentPreviewPage: async (_id, page) => {
    if (++reads > 1) throw denied;
    return '/tmp/page-' + page + '.jpg';
  } }, {
    showModal(options) { options.success({ confirm: true }); },
    saveImageToPhotosAlbum(options) { options.success(); },
    showToast() {},
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  await h.page.savePageForMoments({ currentTarget: { dataset: { page: 1 } } });
  assert.equal(h.page.data.pages.length, 0);
  assert.equal(h.page.data.accessDenied, true);
  assert.equal(h.page.data.savingPage, 0);
});

// Private files can now be opened locally. Only a published reader can issue a customer card.
test('history regression switching accounts during an original download discards its file and UI callbacks', async () => {
  let finish;
  const h = pageHarness({ downloadWorkbenchMedia: () => new Promise(resolve => { finish = resolve; }) });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  const pending = h.page.openOriginal();
  await tick();
  assert.equal(h.page.data.originalAction, 'open');
  const before = h.dataPatches.length;
  h.storage.token = 'account-two';
  finish('/tmp/old-account.pdf');
  await pending;
  assert.deepEqual(h.opened, []);
  assert.equal(h.dataPatches.length, before);
});

test('history regression original retry rechecks document access before a second download', async () => {
  let reads = 0, downloads = 0;
  const h = pageHarness({
    getContent: async id => {
      if (++reads === 3) throw Object.assign(new Error('已撤权'), { statusCode: 403 });
      return { content_id: id, owner_id: 'owner-a', type: 'document', body_format: 'document_v1', media: [{ kind: 'document', media_id: 'source-one' }] };
    },
    downloadWorkbenchMedia: async () => { downloads++; throw new Error('下载中断'); },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.pages.length, 1);
  await h.page.openOriginal();
  assert.equal(h.page.data.originalError, '下载中断');
  await h.page.openOriginal();
  assert.deepEqual([reads, downloads], [3, 1]);
  assert.equal(h.page.data.accessDenied, true);
  assert.equal(h.page.data.pages.length, 0);
  assert.deepEqual(h.opened, []);
});

test('history regression switching documents while an original is pending never opens the replaced file', async () => {
  let finish;
  const h = pageHarness({ downloadWorkbenchMedia: () => new Promise(resolve => { finish = resolve; }) });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  const old = h.page.openOriginal();
  await tick();
  h.page.onHide();
  h.page.onLoad({ id: 'document-two' });
  await h.page.onShow();
  assert.equal(h.page.data.pages.length, 1);
  const before = h.dataPatches.length;
  finish('/tmp/previous-document.pdf');
  await old;
  assert.deepEqual(h.opened, []);
  assert.equal(h.dataPatches.length, before);
});

test('history regression reopening the same document ignores the older first page even when it finishes last', async () => {
  const pending = [];
  const h = pageHarness({
    downloadDocumentPreviewPage: (id, page) => new Promise(resolve => pending.push({ id, page, resolve })),
  });
  h.page.onLoad({ id: 'document-one' });
  const old = h.page.onShow();
  await tick();
  h.page.onHide();
  const fresh = h.page.onShow();
  await tick();
  assert.deepEqual(pending.map(p => [p.id, p.page]), [['document-one', 1], ['document-one', 1]]);
  pending[1].resolve('/tmp/new-first.jpg');
  await fresh;
  pending[0].resolve('/tmp/obsolete-first.jpg');
  await old;
  assert.deepEqual(Array.from(h.page.data.pages, p => p.local_path), ['/tmp/new-first.jpg']);
  assert.equal(h.page.data.loadingPage, false);
  assert.equal(h.page.onShareAppMessage, undefined);
});

test('history regression a first-page image decoding error retries that exact page without enabling private sharing', async () => {
  const reads = [];
  const h = pageHarness({
    downloadDocumentPreviewPage: async (id, page) => {
      reads.push([id, page]);
      return reads.length === 1 ? '/tmp/bad.jpg' : '/tmp/recovered.jpg';
    },
  });
  h.page.onLoad({ id: 'document-one' });
  await h.page.onShow();
  assert.equal(h.page.data.pages[0].local_path, '/tmp/bad.jpg');
  const event = { currentTarget: { dataset: { page: 1, src: '/tmp/bad.jpg' } } };
  const wxml = fs.readFileSync(path.join(root, 'pages/documentpreview/documentpreview.wxml'), 'utf8');
  assert.ok(wxml.includes('binderror="pageImageError"') && wxml.includes('bindtap="retryPreviewPage"'));
  h.page.pageImageError(event);
  assert.equal(h.dataPatches.at(-1)['pages[0].error'], '该页显示失败');
  assert.equal(h.page.onShareAppMessage, undefined);
  await h.page.retryPreviewPage(event);
  assert.deepEqual(reads, [['document-one', 1], ['document-one', 1]]);
  assert.equal(h.page.data.pages.length, 1);
  assert.equal(h.page.data.pages[0].local_path, '/tmp/recovered.jpg');
  assert.equal(h.page.data.pages[0].error, '');
  assert.equal(h.page.data.loadingPage, false);
  assert.equal(h.page.onShareAppMessage, undefined);
});

test('history regression private original download preserves HTTP status, reports native progress and allows a larger transfer timeout', async () => {
  let download, progress, request;
  const wx = {
    getStorageSync: () => 'session',
    downloadFile(options) { download = options; return { onProgressUpdate(fn) { progress = fn; } }; },
    request(options) { request = options; options.success({ statusCode: 200, data: { code: 0 } }); },
  };
  const module = { exports: {} };
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/phase3-api.js'), 'utf8');
  vm.runInNewContext(source, { module, exports: module.exports, wx, require() { return { paramsToHeaders: args => args, generateRequestParams: token => ({ token }) }; } });
  const api = module.exports;
  const seen = [];
  const read = api.downloadWorkbenchMedia('a/b', { timeout: 120000, onProgress: value => seen.push(value) });
  assert.equal(download.timeout, 120000);
  assert.equal(download.header.token, 'session');
  assert.ok(download.url.endsWith('/workbench/media/a%2Fb'));
  progress({ progress: 20 });
  assert.deepEqual(seen, [20]);
  download.success({ statusCode: 403 });
  await assert.rejects(read, error => error.statusCode === 403);
  const timeout = api.downloadWorkbenchMedia('asset', { timeout: 120000 });
  download.fail({ errMsg: 'downloadFile:fail timeout' });
  await assert.rejects(timeout, /超时/);
  await api.previewContent('doc', 5, 60000);
  assert.equal(request.timeout, 60000);
  await api.previewContent('note', 2);
  assert.equal(request.timeout, 10000);
});

test('a page with authorized metadata needs one call and restores temp pages only after revalidation', async () => {
  let detailCalls = 0, firstCalls = 0, revision = 7;
  const meta = () => ({content_id:'doc-1',title:'受控样本',total_pages:9,owner_id:'owner-a',status:'draft',revision,version:2,read_only:false});
  const h = pageHarness({
    getDocumentFirstPage:async()=>{ firstCalls++; return {localPath:'/tmp/first.jpg',metadata:meta()}; },
    getContent:async()=>{detailCalls++;throw new Error('No additional GET on a modern service');},
    getDocumentPreview:async()=>meta(),
  });
  h.page.onLoad({id:'doc-1'});await h.page.onShow();
  assert.equal(h.page.data.pages[0].local_path,'/tmp/first.jpg');
  assert.equal(h.page.data.ownerID,'owner-a');
  for(let i=0;i<4;i++)await h.page.onReachBottom();
  h.page.onHide();assert.equal(h.page.data.pages.length,0);
  const recheck=h.page.onShow();
  assert.equal(h.page.data.pages.length,0);
  await recheck;assert.equal(h.page.data.pages.length,5);
  assert.equal(firstCalls,1);assert.equal(detailCalls,0);
  h.page.onHide();revision++;await h.page.onShow();
  assert.equal(h.page.data.pages.length,1);
  h.page.onHide();h.storage.token='another-account';await h.page.onShow();
  assert.equal(h.page.data.pages.length,1);
});

test('a denied first-page request cannot fall back to a stale authorized version',async()=>{
  const h=pageHarness({getDocumentFirstPage:async()=>{throw Object.assign(new Error('权限失效'),{statusCode:403});}});
  h.page.onLoad({id:'doc-1'});await h.page.onShow();
  assert.equal(h.page.data.accessDenied,true);
  assert.equal(h.page.data.pages.length,0);
  assert.deepEqual(h.downloads,[]);
});

test('download headers decode UTF-8 and reject a mismatched version without reusing its page count', async () => {
  const {readFirstPage} = require('../miniprogram/utils/document-first-page');
  const metadata = { content_id:'doc',version:5,total_pages:3,title:'项目 方案',width:800,height:600 };
  const download = async receive => {
    receive({'x-document-preview':encodeURIComponent(JSON.stringify(metadata))});
    return 'wxfile://page-1';
  };
  assert.deepEqual((await readFirstPage(download,'doc',5)).metadata,metadata);
  await assert.rejects(readFirstPage(download,'doc',4),{statusCode:404});
  await assert.rejects(readFirstPage(download,'other',5),{statusCode:404});
  assert.equal((await readFirstPage(async ()=>'wxfile://page-1','doc',5)).metadata,undefined);
});

test('download task headers provide metadata independently of the success callback',async()=>{
  const data={content_id:'doc-1',read_only:false,revision:3,version:1,total_pages:9};
  const {api,calls}=apiHarness(options=>({
    onHeadersReceived(receive){
      receive({header:{'X-Document-Preview':encodeURIComponent(JSON.stringify(data))}});
      options.success({statusCode:200,tempFilePath:'wxfile://one.jpg'});
    },
  }));
  const first=await api.getDocumentFirstPage('doc-1');
  assert.equal(calls.length,1);
  assert.deepEqual(first,{localPath:'wxfile://one.jpg',metadata:data});
});

test('old preview services retain read-only viewing on a temporary detail failure, never after denial',async()=>{
  for (const statusCode of [503,403]) {
    const h=pageHarness({getContent:async()=>{throw Object.assign(new Error('detail'),{statusCode});}});
    h.page.onLoad({id:'doc-1'});await h.page.onShow();
    assert.equal(h.page.data.pages.length,statusCode===503?1:0);
    assert.equal(h.page.data.accessDenied,statusCode===403);
    assert.equal(h.page.data.ownerID,'');
  }
});

test('a stale native document failure cannot mark a new opening or a hidden preview as broken', async () => {
  const viewers = [];
  const h = pageHarness({}, {openDocument(options) { viewers.push(options); }});
  h.page.onLoad({id:'doc-a'});
  await h.page.onShow();
  await h.page.openOriginal();
  await h.page.openOriginal();
  viewers[0].fail();
  assert.equal(h.page.data.originalError, '');
  h.page.onHide();
  viewers[1].fail();
  assert.equal(h.page.data.originalError, '');
});

test('unused document handoffs are bounded and a changed account discards the previous session', async () => {
  let session = 'one';
  const mod = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/document-preview-prefetch.js'), 'utf8'), {
    module: mod, wx: { getStorageSync: () => session },
  });
  const { start, take } = mod.exports;
  for (let n = 0; n < 5; n++) await start('doc-' + n, async id => id);
  assert.equal(take('doc-0'), null);
  assert.equal(await take('doc-4'), 'doc-4');
  session = 'two';
  assert.equal(take('doc-3'), null);
  session = 'one';
  assert.equal(take('doc-3'), null);
});

test('direct document entry does not touch storage without a pending navigation', () => {
  const mod = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/document-preview-prefetch.js'), 'utf8'), { module: mod });
  assert.equal(mod.exports.take('no-handoff'), null);
});

test('document handoff expires after eight seconds and an older failure cannot evict a fresh attempt', async () => {
  const mod = { exports: {} };
  let now = 100;
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/document-preview-prefetch.js'), 'utf8'), {
    module: mod, wx: { getStorageSync: () => 'account' }, Date: { now: () => now },
  });
  const { start, take } = mod.exports;
  let rejectFirst;
  const first = start('doc', () => new Promise((_, reject) => { rejectFirst = reject; }));
  now += 7999;
  assert.equal(start('doc', () => assert.fail('duplicate request')), first);
  now++;
  const second = start('doc', async () => 'fresh');
  assert.notEqual(second, first);
  rejectFirst(new Error('earlier failure'));
  await assert.rejects(first, /earlier failure/);
  assert.equal(await take('doc'), 'fresh');
  assert.equal(take('doc'), null);
});

test('document handoff cannot expose a previous login after switching away and back', async () => {
  const mod = { exports: {} };
  let session = 'one';
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/document-preview-prefetch.js'), 'utf8'), {
    module: mod, wx: { getStorageSync: () => session },
  });
  const { start, take } = mod.exports;
  let complete;
  const stale = start('doc', () => new Promise(resolve => { complete = resolve; }));
  session = 'two';
  assert.equal(take('doc'), null);
  session = 'one';
  complete('old private data');
  assert.equal(await stale, null);
  assert.equal(take('doc'), null);
});
