'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const completeProfile = { nickname: '已登记用户', avatar: 'https://static.jiadilingguang.com/avatar.jpg' };

function loadPage(relativePath, { token = '', userInfo, shareImages, perf } = {}) {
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
    if (name.endsWith('/perf')) return perf || {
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
  page.setData = values => require('./apply-page-data')(page.data, values);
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

test('卡片投影 · anonymous home warms featured images and the template square lets native lazy loading fetch visible images', () => {
  const home = loadPage('pages/index/index.js');
  home.page.prefetchFeaturedGroups([{ case1: { id: 11, thumbnail: 'https://img/11.jpg' } }]);
  assert.deepEqual(home.requests, []);
  assert.deepEqual(home.prefetchedImages, ['https://img/11.jpg']);

  const square = loadPage('pages/template/template.js');

  square.page.cardsProjection = true;
  square.page.warmLeadingCards([{ id: 12, image: 'https://img/12.jpg', targetType: 'template', cardKey: 'template:12' }]);
  assert.deepEqual(square.requests, []);
  assert.deepEqual(square.prefetchedImages, []);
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

test('卡片投影 · the template square loads the default scene in server pages and stops at the reported total', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  page.cardsProjection = true;
  const first = page.loadTemplates(true);
  assert.deepEqual({ ...requests[0].data }, { view: 'cards', main_tab: 'scene', page: 1, page_size: 12 });
  respondWithTemplates(requests[0], Array.from({ length: 12 }, (_, index) => index + 1), 13);
  await first;
  assert.equal(page.data.displayCards.length, 12);
  assert.equal(page.data.hasMore, true);

  const next = page.onReachBottom();
  assert.deepEqual({ ...requests[1].data }, { view: 'cards', main_tab: 'scene', page: 2, page_size: 12 });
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

test('卡片投影 · template keyword and subcategory browsing retain exact category filtering', async () => {
  for (const keyword of ['', '外观']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.cardsProjection = true;
    page.data.subTabs = [{ value: 'villa_exterior', label: '乡墅外观' }];
    page.data.searchKeyword = keyword;
    const pending = page.loadTemplates(true);
    assert.match(requests[0].url, keyword ? /\/templates\/search$/ : /\/templates$/);
    assert.equal(requests[0].data.page_size, 12);
    assert.equal(requests[0].data.sub_tab, 'villa_exterior');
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

test('卡片投影 · warming detail data does not download unseen preview or original galleries', () => {
  const session = { token: 'valid-account', userInfo: completeProfile };
  const payload = { thumbnail: 'https://img/thumb.jpg', preview_url: 'https://img/preview.jpg', images: ['https://img/original.jpg'] };
  const home = loadPage('pages/index/index.js', session);
  home.page.prefetchFeaturedGroups([{ case1: { id: 31, thumbnail: 'https://img/list.jpg' } }]);
  home.requests[0].success({ statusCode: 200, data: { code: 0, data: payload } });
  assert.deepEqual(home.prefetchedImages, ['https://img/list.jpg']);
  for (const targetType of ['template', 'inspiration']) {
    const square = loadPage('pages/template/template.js', session);
    square.page.cardsProjection = true;
    square.page.warmLeadingCards([{ id: 32, image: 'https://img/list.jpg', targetType, cardKey: targetType + ':32' }]);
    square.requests[0].success({ statusCode: 200, data: { code: 0, data: payload } });
    assert.deepEqual(square.prefetchedImages, []);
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

test('square filters exact tags on the server and carries the same insert boundary through cache and retry', async () => {
  for (const keyword of ['', '外观']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.exactPaging = true;
    page.data.subTabs = [{ value: 'villa', label: '别墅' }];
    page.data.thirdTabs = [{ value: 'garden', label: '庭院' }];
    page.data.currentThirdTabIndex = 0;
    page.data.searchKeyword = keyword;
    const first = page.loadTemplates(true);
    const data = { main_tab: 'scene', sub_tab: 'villa', third_tab: 'garden', square_exact: 1, page: 1, page_size: 12, ...(keyword ? { keyword } : {}) };
    assert.deepEqual({ ...requests[0].data }, data);
    const send = (request, ids) => request.success({ statusCode: 200, data: { code: 0, data: {
      total: 13, snapshot_id: '9007199254740997', list: ids.map(id => ({id, main_tab:'scene',sub_tab:'villa',third_tab:'garden'}))
    } } });
    send(requests[0], Array.from({length:12},(_,i)=>i+1));
    await first;
    await page.loadTemplates(true);
    const second = page.onReachBottom();
    const next = {...data, page: 2, snapshot_id: '9007199254740997'};
    assert.deepEqual({...requests[1].data}, next);
    requests[1].fail({errMsg:'timeout'});
    await second;
    const retry = page.retryTemplateList();
    assert.deepEqual({...requests[2].data}, next);
    send(requests[2], [501]);
    await retry;
    assert.equal(page.data.hasMore, false);
    assert.deepEqual(Array.from(page.data.displayCards, c=>c.id), [...Array.from({length:12},(_,i)=>i+1),501]);
  }
});

test('卡片投影 · square filters exact tags on the server and carries the same insert boundary through cache and retry', async () => {
  for (const keyword of ['', '外观']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.cardsProjection = true;
    page.exactPaging = true;
    page.data.subTabs = [{ value: 'villa', label: '别墅' }];
    page.data.thirdTabs = [{ value: 'garden', label: '庭院' }];
    page.data.currentThirdTabIndex = 0;
    page.data.searchKeyword = keyword;
    const first = page.loadTemplates(true);
    const data = { view: 'cards', main_tab: 'scene', sub_tab: 'villa', third_tab: 'garden', square_exact: 1, page: 1, page_size: 12, ...(keyword ? { keyword } : {}) };
    assert.deepEqual({ ...requests[0].data }, data);
    const send = (request, ids) => request.success({ statusCode: 200, data: { code: 0, data: {
      total: 13, snapshot_id: '9007199254740997', list: ids.map(id => ({id, main_tab:'scene',sub_tab:'villa',third_tab:'garden'}))
    } } });
    send(requests[0], Array.from({length:12},(_,i)=>i+1));
    await first;
    await page.loadTemplates(true);
    const second = page.onReachBottom();
    const next = {...data, page: 2, snapshot_id: '9007199254740997'};
    assert.deepEqual({...requests[1].data}, next);
    requests[1].fail({errMsg:'timeout'});
    await second;
    const retry = page.retryTemplateList();
    assert.deepEqual({...requests[2].data}, next);
    send(requests[2], [501]);
    await retry;
    assert.equal(page.data.hasMore, false);
    assert.deepEqual(Array.from(page.data.displayCards, c=>c.id), [...Array.from({length:12},(_,i)=>i+1),501]);
  }
});

test('a legacy square server cannot turn the first 500 non-matches into an empty result', async () => {
  const {page,requests} = loadPage('pages/template/template.js');
  page.data.searchKeyword='外观';
  page.data.subTabs=[{value:'villa',label:'别墅'}];
  const pending=page.loadTemplates(true);
  const send=(request,list)=>request.success({statusCode:200,data:{code:0,data:{total:501,list}}});
  send(requests[0], Array.from({length:500},(_,i)=>({id:i+1,main_tab:'scene',sub_tab:''})));
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(requests.length,2);
  assert.equal(requests[1].data.page,2);
  send(requests[1],[{id:501,main_tab:'scene',sub_tab:'villa'}]);
  await pending;
  assert.deepEqual(Array.from(page.data.displayCards,c=>c.id),[501]);
  assert.equal(page.data.hasMore,false);
});

test('卡片投影 · a legacy square server cannot turn the first 500 non-matches into an empty result', async () => {
  const {page,requests} = loadPage('pages/template/template.js');
  page.cardsProjection = true;
  page.data.searchKeyword='外观';
  page.data.subTabs=[{value:'villa',label:'别墅'}];
  // Old installations can ignore the labels. Keep the next-page action
  // available across every empty page, including the 501st result.
  for (let n = 1; n <= 42; n++) {
    const pending = n === 1 ? page.loadTemplates(true) : page.onReachBottom();
    const request = requests[n - 1];
    assert.equal(request.data.page, n);
    assert.equal(request.data.page_size, 12);
    const list = Array.from({length: Math.min(12, 501 - (n - 1) * 12)}, (_, i) => {
      const id = (n - 1) * 12 + i + 1;
      return { id, main_tab: 'scene', sub_tab: id === 501 ? 'villa' : '' };
    });
    request.success({statusCode:200,data:{code:0,data:{total:501,list}}});
    await pending;
    if (n < 42) assert.equal(page.data.hasMore, true);
  }
  assert.deepEqual(Array.from(page.data.displayCards,c=>c.id),[501]);
  assert.equal(page.data.hasMore,false);
});

test('an unavailable template list still lets the inspiration entry open its own content', async () => {
  const {page, requests} = loadPage('pages/template/template.js');
  page.exactPaging = true;
  page.data.mainTabs = [{value:'inspiration',label:'灵感'}];
  page.data.currentMainTabIndex = 0;
  page.data.subTabs = [];
  const first = page.loadTemplates(true);
  requests[0].fail({errMsg:'timeout'});
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 2);
  assert.match(requests[1].url,/\/inspirations$/);
  requests[1].success({statusCode:200,data:{code:0,data:{list:[{id:702,title:'灵感',images:['/cover']}],total:1}}});
  await first;
  assert.equal(page.data.displayCards[0].targetType, 'inspiration');
  assert.equal(page.data.displayCards[0].id, 702);
});

test('rank expiry requires a fresh first page instead of reusing cached results or mixing orders', async () => {
  const {page,requests} = loadPage('pages/template/template.js');
  page.exactPaging = true;
  const first = page.loadTemplates(true);
  const row = {id:3, main_tab:'scene'};
  requests[0].success({statusCode:200,data:{code:0,data:{list:[row],total:1,has_more:true,snapshot_id:'432'}}});
  await first;
  assert.equal(page.data.hasMore, true);
  const next = page.onReachBottom();
  requests[1].success({statusCode:409,data:{code:409}});
  await next;
  assert.equal(page.data.listRetryMode, 'first');
  const retry = page.retryTemplateList();
  assert.equal(requests[2].data.page, 1);
  assert.equal(requests[2].data.snapshot_id, undefined);
  requests[2].success({statusCode:200,data:{code:0,data:{list:[{...row,id:4}],total:1,has_more:false,snapshot_id:'987'}}});
  await retry;
  assert.deepEqual(Array.from(page.data.displayCards, c=>c.id), [4]);
});

test('a fully withdrawn middle page keeps later cards reachable in the same order', async () => {
  const {page,requests} = loadPage('pages/template/template.js');
  page.exactPaging = true;
  const reply = (n, ids, more) => requests[n].success({statusCode:200,data:{code:0,data:{
    list:ids.map(id => ({id,main_tab:'scene'})),total:2,has_more:more,snapshot_id:'123'
  }}});
  const first = page.loadTemplates(true);
  reply(0,[10],true);
  await first;
  const next = page.onReachBottom();
  reply(1,[],true);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests[2].data.page, 3);
  assert.equal(requests[2].data.snapshot_id, '123');
  reply(2,[25],false);
  await next;
  assert.deepEqual(Array.from(page.data.displayCards, c=>c.id), [10,25]);
  assert.equal(page.data.page, 4);
  assert.equal(page.data.hasMore,false);
});

test('综合设计的每个真实分类分别保留排序快照，任一过期都从首屏重取', async () => {
  for (const keyword of ['', '设计']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.exactPaging = true;
    page.data.searchKeyword = keyword;
    const groups = ['creative', 'design_assist', 'villa_exterior'];
    page.data.subTabs = [{ label: '综合设计', value: '__home_design__', memberValues: groups }];
    const first = page.loadTemplates(true);
    assert.deepEqual(requests.map(r => r.data.sub_tab), groups);
    const reply = (r, i, more) => r.success({ statusCode: 200, data: { code: 0, data: {
      list: [{ id: r.data.page * 10 + i, main_tab: 'scene', sub_tab: groups[i] }],
      total: 5, has_more: more, snapshot_id: '900719925474099' + i,
    } } });
    requests.forEach((r, i) => {
      assert.equal(r.data.page_size, 4);
      assert.equal(r.data.square_exact, 1);
      assert.equal(r.data.keyword || '', keyword);
      reply(r, i, i !== 1);
    });
    await first;
    await page.loadTemplates(true);
    assert.deepEqual(Array.from(page.data.displayCards, c => c.id), [10, 11, 12]);
    const next = page.onReachBottom();
    assert.deepEqual(requests.slice(3).map(r => r.data.snapshot_id), ['9007199254740990', '9007199254740992']);
    reply(requests[3], 0, false);
    requests[4].success({ statusCode: 409, data: { code: 409 } });
    await next;
    assert.equal(page.data.listRetryMode, 'first');
    // A stale rank may include withdrawn cards. Clear every group, including the successful response.
    assert.equal(page.data.contentReady, false);
    assert.deepEqual(Array.from(page.data.displayCards), []);
    const retry = page.retryTemplateList();
    assert.deepEqual(requests.slice(5).map(r => r.data.sub_tab), groups);
    requests.slice(5).forEach((r, i) => {
      assert.equal(r.data.snapshot_id, undefined);
      assert.equal(r.data.page, 1);
      reply(r, i, false);
    });
    await retry;
    assert.equal(page.data.hasMore, false);
  }
});

test('精确分页的首屏缓存严格区分原始搜索词和每页条数，防止套用其他查询的快照', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  page.exactPaging = true;
  const filters = [['Villa', 12], ['villa', 12], ['villa', 8]];
  for (const [i, [keyword, pageSize]] of filters.entries()) {
    page.data.searchKeyword = keyword;
    page.data.pageSize = pageSize;
    const load = page.loadTemplates(true);
    assert.equal(requests.length, i + 1);
    assert.equal(requests[i].data.keyword, keyword);
    assert.equal(requests[i].data.page_size, pageSize);
    requests[i].success({ statusCode: 200, data: { code: 0, data: {
      list: [{ id: 700 + i, main_tab: 'scene' }], total: 13, has_more: true, snapshot_id: String(10 + i),
    } } });
    await load;
    assert.equal(page.data.displayCards[0].id, 700 + i);
    await page.loadTemplates(true);
    assert.equal(requests.length, i + 1);
  }
});


test('template filters and search send all labels and advance server pages beyond 500 rows', async () => {
  for (const keyword of ['', '外观']) {
    const { page, requests } = loadPage('pages/template/template.js');
    page.cardsProjection = true;
    page.data.subTabs = [{ value: 'villa', label: '别墅' }];
    page.data.thirdTabs = [{ value: 'modern', label: '现代' }];
    page.data.currentThirdTabIndex = 0;
    page.data.searchKeyword = keyword;
    for (let n = 1; n <= 44; n++) {
      const loading = n === 1 ? page.loadTemplates(true) : page.onReachBottom();
      const request = requests[n - 1];
      assert.deepEqual({ ...request.data }, { view: 'cards', main_tab: 'scene', sub_tab: 'villa', third_tab: 'modern',
        ...(keyword ? { keyword } : {}), page: n, page_size: 12 });
      const list = Array.from({ length: Math.min(12, 520 - (n - 1) * 12) }, (_, i) => ({
        id: (n - 1) * 12 + 1 + i, main_tab: 'scene', sub_tab: 'villa', third_tab: 'modern',
      }));
      request.success({ statusCode: 200, data: { code: 0, data: { list, total: 520 } } });
      await loading;
    }
    assert.deepEqual(Array.from(page.data.displayCards, card => card.id), Array.from({ length: 520 }, (_, i) => i + 1));
    assert.equal(page.data.hasMore, false);
    await page.onReachBottom();
    assert.equal(requests.length, 44);
  }
});

test('旧服务忽略搜索标签且整页无匹配时，仍能继续浏览下一页', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  page.cardsProjection = true;
  page.data.searchKeyword = '外观';
  page.data.subTabs = [{ value: 'villa', label: '乡墅' }];
  const pending = page.loadTemplates(true);
  respondWithTemplates(requests[0], Array.from({ length: 12 }, (_, i) => i + 1), 13);
  await pending;
  assert.equal(page.data.displayCards.length, 0);
  assert.equal(page.data.hasMore, true);
  const wxml = fs.readFileSync(path.join(root, 'pages/template/template.wxml'), 'utf8');
  assert.match(wxml, /hasMore && pageSize > displayCards.length[^>]+bindtap="onReachBottom"/);
  const next = page.onReachBottom();
  requests[1].success({ statusCode: 200, data: { code: 0, data: {
    list: [{ id: 13, main_tab: 'scene', sub_tab: 'villa' }], total: 13,
  } } });
  await next;
  assert.equal(page.data.displayCards[0].id, 13);
  assert.equal(page.data.hasMore, false);
});

function inspirationSearch() {
  const { page, requests } = loadPage('pages/template/template.js');
  page.cardsProjection = true;
  Object.assign(page.data, {
    mainTabs: [{value: 'inspiration', label: '灵感'}], currentMainTabIndex: 0,
    subTabs: [], thirdTabs: [], searchKeyword: '庭院', loading: false,
  });
  return {page, requests};
}

test('旧服务灵感搜索不丢失下一页的模板，也不在最后一页混入备用来源', async () => {
  const { page, requests } = inspirationSearch();
  const first = page.loadTemplates(true);
  respondWithTemplates(requests[0], Array.from({ length: 12 }, (_, i) => i + 1), 25);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 1);
  await first;
  assert.equal(page.data.hasMore, true);
  const second = page.onReachBottom();
  requests[1].success({statusCode: 200, data: {code: 0, data: {
    list: [{id: 13, main_tab: 'inspiration', name: '庭院'}], total: 25,
  }}});
  await second;
  const last = page.onReachBottom();
  respondWithTemplates(requests[2], [25], 25);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 3);
  await last;
  assert.deepEqual(Array.from(page.data.displayCards, row => row.id), [13]);
  assert.equal(page.data.hasMore, false);
});

test('灵感模板全无匹配时从备用来源的第一页开始，后续不再混用模板页码', async () => {
  const {page, requests} = inspirationSearch();
  const first = page.loadTemplates(true);
  respondWithTemplates(requests[0], Array.from({length: 12}, (_, i) => i+1), 13);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests.length, 1);
  await first;
  const next = page.onReachBottom();
  respondWithTemplates(requests[1], [13], 13);
  await new Promise(resolve => setImmediate(resolve));
  assert.match(requests[2].url, /\/inspirations$/);
  assert.equal(requests[2].data.page, 1);
  requests[2].success({statusCode: 200, data: {code: 0, data: {list: [{id: 51, title: '庭院'}], total: 13}}});
  await next;
  assert.equal(page.data.displayCards[0].targetType, 'inspiration');
  const last = page.onReachBottom();
  assert.match(requests[3].url, /\/inspirations$/);
  assert.equal(requests[3].data.page, 2);
  requests[3].success({statusCode: 200, data: {code: 0, data: {list: [{id: 63, title: '庭院'}], total: 13}}});
  await last;
  assert.deepEqual(Array.from(page.data.displayCards, row => row.id), [51, 63]);
  assert.equal(page.data.hasMore, false);
});

test('a detail opened while square JSON is warming joins one public request and retries after failure', async () => {
  const perf = require('../miniprogram/utils/perf');
  for (const outcome of ['ok', 'network-error', 'wrong-id', 'evicted']) {
    perf.clearPageCaches();
    const square = loadPage('pages/template/template.js', { perf, token: 'local-test', userInfo: completeProfile });
    square.page.cardsProjection = true;
    const card = { targetType: 'template', id: 21 };
    square.page.prefetchCardDetail(card);
    square.page.prefetchCardDetail(card);
    assert.equal(square.requests.length, 1);
    const detail = loadPage('pages/templatesquaredetails/templatesquaredetails.js', { perf });
    Object.assign(detail.page, {
      loadComments() {}, loadTemplateRecentViews() {}, loadLikedState() {}, prepareCurrentShareImages() {},
    });
    detail.page.data.templateId = 21;
    const loading = detail.page.loadTemplateDetail();
    assert.equal(detail.requests.length, 0, outcome);
    const response = { id: 21, preview_url: 'https://img/first.jpg', name: 'public' };
    if (outcome === 'evicted') perf.clearPageCaches();
    if (outcome === 'network-error') square.requests[0].fail?.({ errMsg: 'timeout' });
    else square.requests[0].success({ statusCode: 200, data: { code: 0, data: { ...response, id: outcome === 'wrong-id' ? 22 : 21 } } });
    square.requests[0].complete?.();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(detail.requests.length, outcome === 'ok' ? 0 : 1, outcome);
    if (detail.requests.length) {
      assert.equal(perf.getPageCache('template-detail:public:21'), null);
      detail.requests[0].success({ statusCode: 200, data: { code: 0, data: response } });
    }
    await loading;
    assert.equal(detail.page.data.contentReady, true);
    assert.equal(detail.page.data.mainImage, response.preview_url);
    assert.equal(perf.getPageCache('template-detail:public:21:pending'), null);
  }
  perf.clearPageCaches();
});

test('公开详情预热有独立时限，等待者超时后只重试一次且不会存下旧回执', async () => {
  const perf = require('../miniprogram/utils/perf');
  perf.clearPageCaches();
  const square = loadPage('pages/template/template.js', { perf, token: 'local-test', userInfo: completeProfile });
  const card = { targetType: 'template', id: 21 };
  const detail = loadPage('pages/templatesquaredetails/templatesquaredetails.js', { perf });
  Object.assign(detail.page, {
    loadComments() {}, loadTemplateRecentViews() {}, loadLikedState() {}, prepareCurrentShareImages() {},
  });
  detail.page.data.templateId = 21;
  square.page.prefetchCardDetail(card);
  assert.ok(square.requests[0].timeout > 0 && square.requests[0].timeout < 11000);
  const first = detail.page.loadTemplateDetail();
  assert.equal(detail.requests.length, 0);
  square.requests[0].fail({ errMsg: 'timeout' });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(detail.requests.length, 1);
  assert.ok(detail.requests[0].timeout > 0 && detail.requests[0].timeout <= 15000);
  const fresh = { id: 21, preview_url: 'https://img/fresh.jpg' };
  detail.requests[0].success({ statusCode: 200, data: { code: 0, data: fresh } });
  await first;
  square.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 21, preview_url: 'https://img/stale.jpg' } } });
  assert.equal(perf.getPageCache('template-detail:public:21').preview_url, fresh.preview_url);
  assert.equal(detail.page.data.mainImage, fresh.preview_url);
  perf.clearPageCaches();
});

test('卡片投影和精确分页并用时，综合设计的各组保留独立快照和请求时限', async () => {
  const { page, requests } = loadPage('pages/template/template.js');
  page.exactPaging = true;
  page.cardsProjection = true;
  const groups = ['creative', 'design_assist', 'villa_exterior'];
  page.data.subTabs = [{ label: '综合设计', value: '__home_design__', memberValues: groups }];
  const first = page.loadTemplates(true);
  const complete = (r, i, more) => {
    assert.equal(r.data.sub_tab, groups[i]);
    assert.equal(r.data.view, 'cards');
    assert.equal(r.data.square_exact, 1);
    assert.ok(r.timeout > 0 && r.timeout <= 15000);
    r.success({ statusCode: 200, data: { code: 0, data: {
      list: [{ id: 10 * r.data.page + i, main_tab: 'scene', sub_tab: groups[i] }],
      total: 5, has_more: more, snapshot_id: '900719925474099' + i,
    } } });
  };
  requests.forEach((r, i) => complete(r, i, i === 1));
  await first;
  const next = page.onReachBottom();
  assert.equal(requests.length, 4);
  assert.equal(requests[3].data.snapshot_id, '9007199254740991');
  complete(requests[3], 1, false);
  await next;
  assert.equal(page.data.hasMore, false);
  assert.deepEqual(Array.from(page.data.displayCards, card => card.id), [10, 11, 12, 21]);
});
