'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const completeProfile = { nickname: '已登记用户', avatar: 'https://static.jiadilingguang.com/avatar.jpg' };

function loadPage(relativePath, { token = '', userInfo, shareImages } = {}) {
  let page;
  const requests = [];
  const prefetchedImages = [];
  const storage = { token, userInfo };
  const sourcePath = path.join(root, relativePath);
  const sourceDir = path.dirname(sourcePath);
  const requireStub = name => {
    if (name.endsWith('/agent-home')) return require('./home-agent-stub');
    if (name.includes('profile-validation')) return require(path.join(root, 'components/nickname-guard/profile-validation.js'));
    if (shareImages && name.endsWith('/shareImage')) return shareImages;
    if (name.endsWith('/asset')) return { resolveAssetPath: value => value, normalizeCosUrl: value => value };
    if (name.endsWith('/cloudImage')) return { prepareCloudImage: value => Promise.resolve(value) };
    if (name.endsWith('/homeAssets')) return { HOME_ASSETS: {} };
    if (name.endsWith('/costRegions')) return { cityOptionsMap: { '福建': ['泉州'] } };
    if (name.endsWith('/reportNavigation')) return { discardReportLoginReturn() {}, resumeReportAfterLogin() {} };
    if (name.endsWith('/perf')) return {
      getPageCache: () => undefined,
      setPageCache() {},
      prefetchImages: values => { prefetchedImages.push(...values); return Promise.resolve(); },
    };
    if (name.endsWith('/enterpriseWechat')) return {
      DEFAULT_ENTERPRISE_SERVICE_PHONE: '', DEFAULT_ENTERPRISE_WECHAT_QRCODE: '',
      DEFAULT_CUSTOMER_SERVICE_CORP_ID: '', DEFAULT_CUSTOMER_SERVICE_URL: '',
      openEnterpriseCustomerServiceChat: () => Promise.resolve({ opened: false }),
      resolveEnterpriseWechatServiceConfig: () => ({}), tryOpenCustomerServiceDirect: () => Promise.resolve(false),
    };
    if (name.endsWith('/phase3-api')) return { request: () => Promise.resolve({}) };
    return require(path.resolve(sourceDir, name));
  };
  vm.runInNewContext(fs.readFileSync(sourcePath, 'utf8'), {
    exports: {}, require: requireStub, Page: value => { page = value; }, console,
    setTimeout, clearTimeout,
    wx: {
      getStorageSync: key => storage[key],
      request: options => { requests.push(options); return { abort() {} }; },
      getSystemInfoSync: () => ({}),
      getWindowInfo: () => ({}), getDeviceInfo: () => ({}), getAppBaseInfo: () => ({}),
      getMenuButtonBoundingClientRect: () => ({ bottom: 0 }),
      showToast() {}, navigateTo() {}, switchTab() {},
    },
  });
  page.data = JSON.parse(JSON.stringify(page.data));
  page.setData = values => Object.assign(page.data, values);
  return { page, requests, prefetchedImages, storage };
}

test('anonymous home and template square prefetch list images without protected detail requests', () => {
  const home = loadPage('pages/index/index.js');
  home.page.prefetchFeaturedGroups([{ case1: { id: 11, thumbnail: 'https://img/11.jpg' } }]);
  assert.deepEqual(home.requests, []);
  assert.deepEqual(home.prefetchedImages, ['https://img/11.jpg']);

  const square = loadPage('pages/template/template.js');
  square.page.warmLeadingCards([{ id: 12, image: 'https://img/12.jpg', targetType: 'template', cardKey: 'template:12' }]);
  assert.deepEqual(square.requests, []);
  assert.deepEqual(square.prefetchedImages, ['https://img/12.jpg']);
});

test('registered users retain home and template protected-detail warming', () => {
  const session = { token: 'valid-account', userInfo: completeProfile };
  const home = loadPage('pages/index/index.js', session);
  home.page.prefetchFeaturedGroups([{ case1: { id: 21, thumbnail: 'https://img/21.jpg' } }]);
  assert.equal(home.requests.length, 1);
  assert.match(home.requests[0].url, /\/templates\/21$/);

  const square = loadPage('pages/template/template.js', session);
  square.page.warmLeadingCards([{ id: 22, image: 'https://img/22.jpg', targetType: 'template', cardKey: 'template:22' }]);
  assert.equal(square.requests.length, 1);
  assert.match(square.requests[0].url, /\/templates\/22$/);
});

test('warming detail data does not download unseen preview or original galleries', () => {
  const session = { token: 'valid-account', userInfo: completeProfile };
  const payload = { thumbnail: 'https://img/thumb.jpg', preview_url: 'https://img/preview.jpg', images: ['https://img/original.jpg'] };
  const home = loadPage('pages/index/index.js', session);
  home.page.prefetchFeaturedGroups([{ case1: { id: 31, thumbnail: 'https://img/list.jpg' } }]);
  home.requests[0].success({ statusCode: 200, data: { code: 0, data: payload } });
  assert.deepEqual(home.prefetchedImages, ['https://img/list.jpg']);
  for (const targetType of ['template', 'inspiration']) {
    const square = loadPage('pages/template/template.js', session);
    square.page.warmLeadingCards([{ id: 32, image: 'https://img/list.jpg', targetType, cardKey: targetType + ':32' }]);
    square.requests[0].success({ statusCode: 200, data: { code: 0, data: payload } });
    assert.deepEqual(square.prefetchedImages, ['https://img/list.jpg']);
  }
});

test('the template square shares a fixed-format cover for its list in both channels', () => {
  const { page } = loadPage('pages/template/template.js');
  const chat = page.onShareAppMessage();
  assert.equal(chat.path, '/pages/template/template');
  assert.match(chat.imageUrl, /\/assets\/share\/home-chat\.jpg$/);
  const timeline = page.onShareTimeline();
  assert.equal(timeline.title, chat.title);
  assert.match(timeline.imageUrl, /\/assets\/share\/home-timeline-v2\.jpg$/);
});

test('an inspiration detail fills the friend cover and retains the whole image in Moments', async () => {
  const calls = [];
  const photo = 'https://img/inspiration.png';
  const { page } = loadPage('pages/inspirationdetail/inspirationdetail.js', {
    shareImages: {
      contentShareFallbackImage: timeline => timeline ? 'square-default' : 'chat-default',
      prepareShareCardImage: async (url, fit) => { calls.push([url, fit]); return 'chat-fitted'; },
      prepareTimelineShareImage: async (url, fit) => { calls.push([url, fit]); return 'square-fitted'; },
    },
  });
  page.data.inspirationId = 23;
  page.applyDetail({ title: '乡墅灵感', images: [photo] });
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, photo);
  assert.equal(page.onShareTimeline().imageUrl, photo);
  assert.equal((await share.promise).imageUrl, 'chat-fitted');
  assert.equal(page.onShareTimeline().imageUrl, 'square-fitted');
  assert.equal(share.path, '/pages/inspirationdetail/inspirationdetail?id=23');
  assert.deepEqual(calls.map(([url, fit]) => [url, fit]), [[photo, 'cover'], [photo, 'contain-soft'], [photo, 'cover']]);
});

test('inspiration share uses the public cover even when no local share image can be created', async () => {
  const photo = 'https://img/inspiration-cover.jpg';
  const { page } = loadPage('pages/inspirationdetail/inspirationdetail.js', {
    shareImages: {
      contentShareFallbackImage: timeline => timeline ? 'square-default' : 'chat-default',
      prepareShareCardImage: async () => '',
      prepareTimelineShareImage: async () => '',
    },
  });
  page.data.inspirationId = 23;
  page.applyDetail({ title: '乡墅灵感', images: ['', photo] });
  const chat = page.onShareAppMessage();
  assert.equal(chat.imageUrl, photo);
  assert.equal(page.onShareTimeline().imageUrl, photo);
  assert.equal((await chat.promise).imageUrl, photo);
  page.applyDetail({ title: '无图灵感', images: [] });
  assert.equal(page.onShareAppMessage().imageUrl, 'chat-default');
  assert.equal(page.onShareTimeline().imageUrl, 'square-default');
});

test('inspiration friend share retains the public image when preparing it times out', async () => {
  const photo = 'https://img/inspiration-timeout.jpg';
  const { page } = loadPage('pages/inspirationdetail/inspirationdetail.js', {
    shareImages: {
      contentShareFallbackImage: () => 'default',
      prepareShareCardImage: () => new Promise(() => {}),
      prepareTimelineShareImage: async () => '',
    },
  });
  page.data.inspirationId = 23;
  page.applyDetail({ title: '乡墅灵感', cover_image: photo });
  const chat = page.onShareAppMessage();
  assert.equal(chat.imageUrl, photo);
  assert.equal((await chat.promise).imageUrl, photo);
  assert.equal(page.onShareTimeline().imageUrl, photo);
});
