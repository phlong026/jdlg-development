'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram');
const source = file => fs.readFileSync(path.join(root, file + '.js'), 'utf8');
const id = 'document-one';
const draft = { content_id: id, owner_id: 'designer', type: 'document', body_format: 'document_v1',
  status: 'draft', revision: 5, version: 0, title: '住宅方案', media: [] };

function preview() {
  let page, content = draft, hidden = 0;
  const reads = [], transfers = [], dialogs = [], routes = [];
  const wx = {
    getStorageSync: key => key === 'token' ? 'owner-session' : '',
    hideShareMenu() { hidden++; },
    showModal(options) { dialogs.push(options); },
    navigateTo({ url }) { routes.push(url); },
  };
  const api = {
    getContent: async () => content,
    getDocumentPreview: async () => ({ total_pages: 2, title: draft.title }),
    async downloadDocumentPreviewPage(key, pageNo) {
      reads.push([key, pageNo]);
      if (reads.length === 1) throw new Error('首页加载失败');
      return 'wxfile://private-first.jpg';
    },
    async previewContent(...args) { transfers.push(['validate', ...args]); return { preview_token: 'private-check' }; },
    mutationKey: action => action + '-key',
    async publishContent(...args) {
      transfers.push(['publish', ...args]);
      content = { ...draft, status: 'published', version: 1, revision: 6 };
      return { content };
    },
  };
  vm.runInNewContext(source('pages/documentpreview/documentpreview'), {
    wx, Page: value => { page = value; },
    require: name => name.endsWith('/phase3-api') ? api : require('../miniprogram/utils/document-customer-share'),
  });
  page.setData = patch => {
    for (const [key, value] of Object.entries(patch)) {
      if (key === 'pages[0]') page.data.pages[0] = value;
      else page.data[key] = value;
    }
  };
  page.onLoad({ id });
  return { page, api, reads, transfers, dialogs, routes,
    readOnly() { content = { ...draft, read_only: true }; },
    privateOnly() {
      assert.ok(hidden > 0);
      assert.equal(page.onShareAppMessage, undefined);
      assert.equal(page.onShareTimeline, undefined);
      assert.equal(page.forwardOriginal, undefined);
    },
  };
}

// H13 now hands off to the published reader. A recovered private bitmap is
// never the outbound card, even for the owner.
test('document preview retries page one, then explicit confirmation opens one fixed-version customer card', async () => {
  const h = preview(), { page } = h;
  await page.onShow();
  assert.equal(page.data.pageError, '首页加载失败');
  assert.equal(page.data.pages.length, 0);
  assert.equal(page.data.loadingPage, false);
  h.privateOnly();
  await Promise.all([page.retryNextPage(), page.retryNextPage()]);
  assert.deepEqual(h.reads, [[id, 1], [id, 1]]);
  assert.equal(page.data.pageError, '');
  assert.equal(page.data.pages.length, 1);
  assert.equal(page.data.pages[0].page, 1);
  assert.equal(page.data.pages[0].local_path, 'wxfile://private-first.jpg');
  h.privateOnly();
  const canceled = page.shareDocumentWithCustomer();
  h.dialogs.shift().success({ confirm: false });
  await canceled;
  assert.equal(page.data.customerAction, '');
  const publishing = page.shareDocumentWithCustomer();
  await page.shareDocumentWithCustomer();
  assert.equal(h.dialogs.length, 1);
  assert.deepEqual(h.transfers, []);
  assert.deepEqual(h.routes, []);
  h.dialogs[0].success({ confirm: true });
  await publishing;
  assert.deepEqual(h.transfers, [
    ['validate', id, 5, 60000],
    ['publish', id, 5, 'private-check', 'document-customer-share-key'],
  ]);
  assert.deepEqual(h.routes, ['/pages/contentreader/contentreader?content_id=document-one&content_version=1']);
  h.privateOnly();
  await verifyTrackedCard(h.routes[0]);
});

test('the native first-page retry button resolves the failed download without enabling private sharing',
  { skip: !process.env.WXML_COMPILER && '设置 WXML_COMPILER 后核对原生重试按钮' }, async () => {
    const file = './pages/documentpreview/documentpreview.wxml';
    const ctx = vm.createContext({ window: {}, console });
    vm.runInContext(execFileSync(process.env.WXML_COMPILER, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
    const render = ctx.$gwx(file), { page } = preview();
    const buttons = node => !node?.tag || node.attr?.hidden ? [] :
      (node.tag === 'wx-button' && !node.attr.disabled ? [node.attr] : []).concat((node.children || []).flatMap(buttons));
    const visible = () => buttons(render({ ...page.data, __profileAccessMounted: true }));
    await page.onShow();
    const retry = visible().find(button => button.bindtap === 'retryNextPage');
    assert.ok(retry);
    assert.ok(!visible().some(button => button.openType === 'share'));
    await page[retry.bindtap]();
    assert.ok(!visible().some(button => button.bindtap === retry.bindtap || button.openType === 'share'));
    assert.ok(visible().some(button => button.bindtap === 'shareDocumentWithCustomer'));
  });

test('lost permission while retrying the first preview clears ownership and prevents publishing', async () => {
  const h = preview(), { page } = h;
  await page.onShow();
  h.api.downloadDocumentPreviewPage = async () => { throw Object.assign(new Error('无权预览'), { statusCode: 403 }); };
  await page.retryNextPage();
  assert.equal(page.data.accessDenied, true);
  assert.equal(page.data.ownerID, '');
  assert.equal(page.data.pages.length, 0);
  assert.equal(page.data.hasMore, false);
  await page.shareDocumentWithCustomer();
  h.privateOnly();
  assert.deepEqual([h.dialogs, h.transfers, h.routes], [[], [], []]);
});

test('the recovered private page cannot publish after its owner loses write access', async () => {
  const h = preview(), { page } = h;
  await page.onShow();
  await page.retryNextPage();
  const publishing = page.shareDocumentWithCustomer();
  h.readOnly();
  h.dialogs[0].success({ confirm: true });
  await publishing;
  assert.equal(page.data.customerAction, '');
  assert.ok(page.data.originalError);
  h.privateOnly();
  assert.deepEqual([h.transfers, h.routes], [[], []]);
});

// Exercise the real public reader and its tracking wrapper. Only WeChat, the
// clock callbacks and API responses are fixtures, including the share token.
async function verifyTrackedCard(url) {
  const route = 'pages/contentreader/contentreader', options = Object.fromEntries(new URL(url, 'https://example.invalid').searchParams);
  const storage = { token: 'owner-session', share_tracking_instance_v1: 'fixture',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'fixture' } };
  const wx = {
    getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    getPerformance: () => ({ now: () => 1000 }),
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }), hideShareMenu() {}, showShareMenu() {}, showToast() {},
  };
  const shares = [], downloads = [];
  let finish, definition;
  const api = {
    resolveReaderOptions: async input => input,
    getDocumentPreview: async () => ({ total_pages: 2, title: draft.title }),
    async downloadDocumentPreviewPage(...args) { downloads.push(args); return 'wxfile://public-cover.jpg'; },
    async request(endpoint, method, body) {
      if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'fixture' };
      if (endpoint === '/entry') return { entry_token: 'entry', account: 42, route_key: body.route_key, content_id: body.content_id,
        session_id: 'session', content_version: body.content_version, content_accessible: true, expires_at: new Date(Date.now() + 60000).toISOString() };
      if (endpoint.startsWith('/contents/')) return { ...draft, status: 'published', version: 1, revision: 6 };
      if (endpoint === '/shares' && body.channel === 'app_message') {
        shares.push(body);
        return new Promise(resolve => { finish = () => resolve({ share_id: 'card', share_token: 'customer-ticket',
          expires_at: new Date(Date.now() + 60000).toISOString() }); });
      }
      if (endpoint === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      throw new Error('Unexpected request ' + endpoint);
    },
  };
  const common = { wx, console, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {} };
  const mod = { exports: {} };
  vm.runInNewContext(source('utils/tracking/index'), { ...common, module: mod,
    require: name => name === './api' ? api : require(path.join(root, 'utils/tracking', name)) });
  const tracking = mod.exports;
  const imports = { '../../utils/tracking/index': tracking, '../../utils/tracking/api': api,
    '../../utils/content-presentation': require('../miniprogram/utils/content-presentation'), '../../utils/shareImage': require('../miniprogram/utils/shareImage') };
  vm.runInNewContext(source(route), { ...common, Page: value => { definition = value; }, require: name => imports[name] || {} });
  const page = { ...tracking.wrapPage(definition), route,
    setData(patch, callback) { Object.assign(this.data, patch); callback?.call(this); } };
  await tracking.refreshConfig();
  tracking.getSDK().appShow({});
  page.onLoad(options);
  page.onShow();
  page.onReady();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(downloads, [[id, 1, 1]]);
  assert.equal(shares.length, 1);
  assert.equal(shares[0].content_version, 1);
  assert.equal(page.onShareAppMessage().path, undefined, '签发前不可直发');
  finish();
  await new Promise(resolve => setImmediate(resolve));
  const card = page.onShareAppMessage();
  assert.equal(card.path, url + '&st=customer-ticket');
  assert.equal(card.imageUrl, 'wxfile://public-cover.jpg');
}
