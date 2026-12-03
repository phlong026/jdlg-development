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
      getImageInfo() {},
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

function respondWithTemplates(request, ids, total) {
  request.success({ statusCode: 200, data: { code: 0, data: {
    total,
    list: ids.map(id => ({ id, main_tab: 'scene', thumbnail: `https://img/${id}.jpg` })),
  } } });
}

test('the template square loads the default scene in server pages and stops at the reported total', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  const first = page.loadTemplates(true);
  assert.deepEqual({ ...requests[0].data }, { main_tab: 'scene', page: 1, page_size: 12 });
  respondWithTemplates(requests[0], Array.from({ length: 12 }, (_, index) => index + 1), 13);
  await first;
  assert.equal(page.data.displayCards.length, 12);
  assert.equal(page.data.hasMore, true);

  const next = page.onReachBottom();
  assert.deepEqual({ ...requests[1].data }, { main_tab: 'scene', page: 2, page_size: 12 });
  respondWithTemplates(requests[1], [13], 13);
  await next;
  assert.deepEqual(Array.from(page.data.displayCards, card => card.id), Array.from({ length: 13 }, (_, index) => index + 1));
  assert.equal(page.data.hasMore, false);
  await page.onReachBottom();
  assert.equal(requests.length, 2);
});

test('the template square can retry its first page and preserves cards when retrying the next page', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  const first = page.loadTemplates(true);
  requests[0].fail({ errMsg: 'request:fail timeout' });
  await first;
  assert.equal(page.data.listRetryMode, 'first');

  const retryFirst = page.retryTemplateList();
  assert.equal(requests[1].data.page, 1);
  respondWithTemplates(requests[1], Array.from({ length: 12 }, (_, index) => index + 1), 13);
  await retryFirst;
  assert.equal(page.data.listRetryMode, '');

  const next = page.onReachBottom();
  requests[2].success({ statusCode: 503, data: {} });
  await next;
  assert.equal(page.data.listRetryMode, 'more');
  assert.equal(page.data.displayCards.length, 12);
  await page.onReachBottom();
  assert.equal(requests.length, 3);

  const retryNext = page.retryTemplateList();
  assert.equal(requests[3].data.page, 2);
  respondWithTemplates(requests[3], [13], 13);
  await retryNext;
  assert.equal(page.data.listRetryMode, '');
  assert.equal(page.data.displayCards.length, 13);
});

test('template keyword and subcategory browsing retain exact category filtering', async () => {
  for (const keyword of ['', '外观']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.data.subTabs = [{ value: 'villa_exterior', label: '乡墅外观' }];
    page.data.searchKeyword = keyword;
    const pending = page.loadTemplates(true);
    assert.match(requests[0].url, keyword ? /\/templates\/search$/ : /\/templates$/);
    assert.equal(requests[0].data.page_size, 500);
    requests[0].success({ statusCode: 200, data: { code: 0, data: { total: 3, list: [
      { id: 1, main_tab: 'scene', sub_tab: '' },
      { id: 2, main_tab: 'scene', sub_tab: 'villa_exterior' },
      { id: 3, main_tab: 'style', sub_tab: 'villa_exterior' },
    ] } } });
    await pending;
    assert.deepEqual(Array.from(page.data.displayCards, card => card.id), [2]);
  }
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

test('an inspiration card can be prepared synchronously and only the ready button shares', async () => {
  const photo = 'https://img/inspiration.jpg';
  let imageBuilds = 0;
  const { page } = loadPage('pages/inspirationdetail/inspirationdetail.js', {
    shareImages: {
      contentShareFallbackImage: () => 'default',
      prepareShareCardImage: async () => { imageBuilds++; return 'local:chat'; },
      prepareTimelineShareImage: async () => 'local:timeline',
    },
  });
  assert.equal(page.getFriendSharePayload(), null);
  page.data.inspirationId = 23;
  page.applyDetail({ title: '乡墅灵感', cover_image: photo });
  assert.equal(page.getFriendSharePayload().imageUrl, photo);
  assert.equal(page.getFriendSharePayload().path, '/pages/inspirationdetail/inspirationdetail?id=23');
  assert.equal(page.getFriendSharePayload().promise, undefined);
  assert.equal(imageBuilds, 1);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.getFriendSharePayload().imageUrl, 'local:chat');
  assert.equal(imageBuilds, 1);
  const wxml = fs.readFileSync(path.join(root, 'pages/inspirationdetail/inspirationdetail.wxml'), 'utf8');
  assert.match(wxml, /open-type="{{trackedFriendReady \? 'share' : ''}}" bindtap="retryTrackedSharing" disabled="{{!contentReady \|\| trackedFriendPending}}"/);
});

test('我的方案保留原列表 ID，仅分享后端有有效公开模板 ID 的项', async () => {
  const source = fs.readFileSync(path.join(root, 'pages/myplan/myplan.js'), 'utf8');
  const navigations = [];
  const list = [
    { id: '21', status: 'published' },
    { status: 'published' },
    { id: 22, status: 'draft' },
    { id: 0, status: 'published' },
  ];
  let page;
  vm.runInNewContext(source, {
    exports: {}, require: () => ({ resolveAssetPath: value => value, normalizeCosUrl: value => value }),
    Page: definition => { page = definition; },
    wx: {
      request: options => options.success({ statusCode: 200, data: { code: 0, data: { list, total: list.length } } }),
      navigateTo: options => { navigations.push(options.url); },
      stopPullDownRefresh() {},
    },
  });
  page.data.token = 'session';
  page.getAuthHeaders = () => ({});
  page.setData = patch => Object.assign(page.data, patch);
  await page.loadPlans(true);
  assert.deepEqual(Array.from(page.getAllPlans(), plan => plan.id), ['21', 1, 22, 3]);
  for (const id of [21, 1, 22, 3, 0, 'bad']) page.onSharePlan({ currentTarget: { dataset: { id } } });
  assert.deepEqual(navigations, ['/pages/templatesquaredetails/templatesquaredetails?id=21']);
  assert.equal(page.onShareTimeline, undefined);
  const wxml = fs.readFileSync(path.join(root, 'pages/myplan/myplan.wxml'), 'utf8');
  assert.match(wxml, /wx:if="{{plan.publicShareId}}"[^>]*catchtap="onSharePlan" data-id="{{plan.publicShareId}}"/);
});
