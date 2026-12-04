'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const pagePath = path.join(root, 'pages/teamcollection/teamcollection.js');
const tick = () => new Promise(resolve => setImmediate(resolve));
const flush = async (rounds = 4) => { for (let i = 0; i < rounds; i += 1) await tick(); };

function pageRuntime(api, options = {}) {
  let definition = null;
  const storage = { token: options.token || 'session-a', device_fingerprint: 'device-a' };
  const navigations = [], unlinks = [], shares = [], observers = [];
  const wx = {
    getStorageSync: key => storage[key] || '',
    hideShareMenu: value => shares.push(value),
    navigateTo: value => navigations.push(value),
  };
  if (options.observe !== false) {
    wx.createIntersectionObserver = function createIntersectionObserver(component, config) {
      const observer = {
        config: config || {}, callbacks: [], disconnected: false, margins: null,
        disconnect() { this.disconnected = true; },
        relativeToViewport(margins) { this.margins = margins; return this; },
        observe(selector, callback) { this.callbacks.push({ selector, callback }); },
      };
      observers.push(observer);
      return observer;
    };
  }
  vm.runInNewContext(fs.readFileSync(pagePath, 'utf8'), {
    Page: value => { definition = value; },
    require: () => ({ removeTempFile: value => unlinks.push(value), ...api }),
    wx,
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values, callback) {
      this.__setDataCalls = (this.__setDataCalls || 0) + 1;
      for (const [key, value] of Object.entries(values)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        let target = this.data;
        for (const part of parts.slice(0, -1)) target = target[part];
        target[parts.at(-1)] = value;
      }
      if (callback) callback();
    },
  });
  return { page, storage, navigations, unlinks, shares, observers };
}

const rootFolder = {
  collection_id: 'collection-root', parent_id: '', title: '住宅案例', items: [],
};
const childFolder = {
  collection_id: 'collection-child', parent_id: 'collection-root', title: '现代风格',
  items: [
    { content_id: 'content-child-1', content_version: 2, title: '客厅', type: 'gallery', available: true },
    { content_id: 'content-child-2', content_version: 1, title: '餐厅', type: 'article', available: true },
  ],
};
const grandFolder = {
  collection_id: 'collection-grand', parent_id: 'collection-child', title: '法式',
  items: [
    { content_id: 'content-grand-1', content_version: 1, title: '主卧', type: 'gallery', available: true },
    { content_id: 'content-grand-2', content_version: 1, title: '次卧', type: 'video', available: true },
    { content_id: 'content-grand-3', content_version: 1, title: '书房', type: 'article', available: true },
  ],
};
const emptyFolder = { collection_id: 'collection-empty', parent_id: 'collection-grand', title: '空目录', items: [] };
const teamTree = { collection_id: 'collection-root', title: '住宅案例', item_count: 5, folders: [rootFolder, childFolder, grandFolder, emptyFolder] };

test('team page mounts the shared profile gate and keeps the private-workbench policy', () => {
  const template = fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.wxml'), 'utf8');
  const config = JSON.parse(fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.json'), 'utf8'));
  assert.match(template, /^(?:<import src="[^"\n]+"\s*\/>\s*)*<block wx:if="\{\{__profileAccessMounted\}\}">/);
  assert.match(template, /<login-guard id="profileAccessGuard" bind:authenticated="onProfileAccessGranted" bind:gated="onProfileAccessBlocked"\s*\/>\s*$/);
  assert.equal(config.usingComponents['login-guard'], '/components/login-guard/login-guard');
  assert.equal(config.navigationStyle, 'custom');
  assert.match(template, /<navigation-bar title="团队合集" back="\{\{true\}\}"/);
  assert.match(template, /<image wx:if="\{\{item.cover_path\}\}"[^>]+src="\{\{item.cover_path\}\}"/);
  assert.equal(require('../miniprogram/utils/tracking/routes').policy('pages/teamcollection/teamcollection').exclusionReason, 'private-workbench');
  assert.equal(require('../miniprogram/utils/tracking/routes').policy('/pages/teamcollection/teamcollection').collect, false);
});

test('directory counts are recursively deduplicated so a parent without direct items never shows zero', async () => {
  const api = { readTeamCollection: async () => teamTree };
  const { page, shares } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  assert.deepEqual(JSON.parse(JSON.stringify(shares)), [{ menus: ['shareAppMessage', 'shareTimeline'] }]);
  const rootRow = page.data.rows.find(row => row.collection_id === 'collection-root');
  const childRow = page.data.rows.find(row => row.collection_id === 'collection-child');
  assert.equal(rootRow.item_count, 5, '根目录没有直属文章时仍按整棵子树去重汇总');
  assert.equal(childRow.item_count, 5, '子目录包含孙目录的三篇');
  assert.equal(page.data.itemCount, 5);
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-child' } } });
  const grandRow = page.data.rows.find(row => row.collection_id === 'collection-grand');
  assert.equal(grandRow.item_count, 3);
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-grand' } } });
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-empty' } } });
  const emptyRow = page.data.rows.find(row => row.collection_id === 'collection-empty');
  assert.equal(emptyRow.expanded, true);
  assert.equal(emptyRow.empty, true);
});

test('team entries open the existing native reader with the exact folder and version', async () => {
  const { page, navigations } = pageRuntime({ readTeamCollection: async () => teamTree });
  page.onLoad({ collection_id: 'collection-root' });
  await flush();
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-child' } } });
  const tap = (folder, content, version) => page.openItem({ currentTarget: { dataset: { folder, content, version } } });
  tap('collection-child', 'content-child-2', 1);
  tap('collection-root', 'content-child-2', 1);
  tap('collection-child', 'content-child-2', 0);
  assert.deepEqual(navigations.map(call => call.url), [
    '/pages/contentreader/contentreader?team_root_id=collection-root&team_folder_id=collection-child&content_id=content-child-2&content_version=1',
  ]);
});

test('visible cover is signed and a late file after hide is discarded', async () => {
  let finish;
  let aborted = false;
  const calls = [];
  const { page, observers, unlinks } = pageRuntime({
    readTeamCollection: async () => teamTree,
    downloadTeamCollectionCover(...args) {
      calls.push(args.slice(0, 4));
      args[4]({ abort() { aborted = true; } });
      return calls.length === 1 ? Promise.resolve('wxfile://cover-one') : new Promise(resolve => { finish = resolve; });
    },
  });
  page.onLoad({ collection_id: 'collection-root' });
  await flush();
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-child' } } });
  const rows = page.data.rows.filter(row => row.kind === 'item');
  const observe = observers.at(-1).callbacks[0].callback;
  observe({ dataset: { key: rows[0].key }, intersectionRatio: 1 });
  await flush();
  assert.deepEqual(calls[0], ['collection-root', 'collection-child', 'content-child-1', 2]);
  assert.equal(page.data.rows.find(row => row.key === rows[0].key).cover_path, 'wxfile://cover-one');
  observe({ dataset: { key: rows[1].key }, intersectionRatio: 1 });
  page.onHide();
  assert.equal(aborted, true);
  finish('wxfile://cover-late');
  await flush();
  assert.deepEqual(unlinks.sort(), ['wxfile://cover-late', 'wxfile://cover-one']);
});

test('a root denial during foreground refresh clears the previously visible directory', async () => {
  let denied = false;
  const { page } = pageRuntime({ readTeamCollection: async () => {
    if (denied) throw Object.assign(new Error('closed'), { statusCode: 404 });
    return teamTree;
  } });
  page.onLoad({ collection_id: 'collection-root' });
  page.onShow();
  await flush();
  assert.ok(page.data.rows.length);
  page.onHide();
  denied = true;
  page.onShow();
  await flush();
  assert.equal(page.data.denied, true);
  assert.equal(page.data.rows.length, 0);
});

test('an incomplete team entry never calls the API', async () => {
  let reads = 0;
  const { page } = pageRuntime({ readTeamCollection: async () => { reads += 1; } });
  page.onLoad({ collection_id: 'invalid' });
  await flush();
  assert.equal(reads, 0);
  assert.match(page.data.error, /入口不完整/);
});
