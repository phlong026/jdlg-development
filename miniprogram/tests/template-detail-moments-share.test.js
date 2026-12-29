const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');

const root = path.resolve(__dirname, '../miniprogram');

function loadPage({ detail, accountDetail, accountResponses, prepareShareCardImage, prepareTimelineShareImage, requestError, commentRequest, token = '' } = {}) {
  let definition;
  const toasts = [];
  const requests = [];
  const navigations = [];
  const errors = [];
  const signed = [];
  const evicted = [];
  let accountRequestIndex = 0;
  const wx = {
    getStorageSync: key => key === 'token' ? token : '',
    setBackgroundColor() {},
    getMenuButtonBoundingClientRect: () => ({ top: 24, height: 32 }),
    getSystemInfoSync: () => ({ statusBarHeight: 20, windowWidth: 375 }),
    request(options) {
      requests.push(options);
      if (commentRequest && options.url.includes('/comments')) {
        commentRequest(options);
        return;
      }
      if (requestError) {
        options.fail(requestError);
        return;
      }
      if (options.url.endsWith('/detail') && Array.isArray(accountResponses)) {
        const response = accountResponses[Math.min(accountRequestIndex, accountResponses.length - 1)];
        accountRequestIndex += 1;
        if (response.fail) {
          options.fail(response.fail);
          return;
        }
        options.success({ statusCode: response.statusCode, data: response.data });
        return;
      }
      const responseDetail = options.url.endsWith('/detail') ? accountDetail : detail;
      if (options.url.endsWith('/detail') && !responseDetail) {
        options.success({ statusCode: 428, data: { code: 428, msg: '请先补充头像和昵称' } });
        return;
      }
      options.success({ statusCode: 200, data: { code: 0, data: responseDetail } });
    },
    showToast(options) { toasts.push(options); },
    navigateTo(options) { navigations.push(options.url); },
  };
  const dependency = new Proxy({}, {
    get: (_, key) => {
      if (key === 'resolveAssetPath' || key === 'normalizeCosUrl') return value => value;
      if (key === 'contentShareFallbackImage') return timeline => timeline ? 'https://static.example.com/timeline-default.jpg' : 'https://static.example.com/share-default.jpg';
      if (key === 'prepareShareCardImage') return prepareShareCardImage || (async value => `local:${value}`);
      if (key === 'prepareTimelineShareImage') return prepareTimelineShareImage || (async value => `timeline:${value}`);
      if (key === 'clearPageCache') return cacheKey => evicted.push(cacheKey);
      if (key === 'getPageCache') return () => null;
      if (key === 'setPageCache' || key === 'prefetchImages') return () => {};
      if (key === 'getCachedDeviceFingerprint') return () => '';
      if (key === 'generateRequestParams') return (token, body, apiPath) => { signed.push({ token, body, apiPath }); return { token, apiPath }; };
      if (key === 'paramsToHeaders') return params => params;
      return () => ({});
    },
  });
  const source = fs.readFileSync(path.join(root, 'pages/templatesquaredetails/templatesquaredetails.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {},
    require: id => id.endsWith('/templateBudget') ? require('../miniprogram/utils/templateBudget') : dependency,
    Page(value) { definition = value; },
    wx,
    console: { log() {}, warn() {}, error(...args) { errors.push(args); } },
    Promise,
    Date,
    Math,
    setTimeout,
    clearTimeout,
  });
  return { definition, toasts, requests, errors, navigations, wx, signed, evicted };
}

function createPage(definition, data = {}) {
  const page = {
    ...definition,
    data: { ...definition.data, ...data },
    setData(values, callback) {
      Object.assign(this.data, values);
      if (callback) callback();
    },
  };
  return page;
}

const detail = {
  id: 21,
  name: '新闽派三层别墅',
  description: '模板描述',
  preview_url: 'https://static.example.com/first.jpg',
  images: [
    'https://static.example.com/first.jpg',
    'https://static.example.com/second.jpg',
  ],
  is_free: true,
};

test('模板详情在评论列表前提供常驻输入框', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');
  const comments = wxml.slice(wxml.indexOf('class="comment-card"'), wxml.indexOf('class="template-action-bar"'));
  assert.match(comments, /<textarea\b[\s\S]*?bindinput="onCommentInput"[\s\S]*?maxlength="300"/);
  assert.match(comments, /class="comment-send"\s+wx:if="\{\{commentHasText\}\}"/);
  assert.match(comments, /bindtap="submitComment"[\s\S]*?class="comment-list"/);
  assert.match(comments, /item\.userName[\s\S]*?item\.content[\s\S]*?item\.createdAt/);
  assert.doesNotMatch(wxml, /写评论|comment-modal/);
});

test('模板详情按确认稿布置互动与主操作', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');
  assert.match(wxml, /class="status-badge[\s\S]*?wx:if="\{\{!isExhibitionTemplate\}\}"/);
  assert.doesNotMatch(wxml, /仅展示/);
  const headline = wxml.slice(wxml.indexOf('class="headline-card"'), wxml.indexOf('class="designer-card"'));
  assert.match(headline, /class="template-desc"[\s\S]*?class="recent-view-count"/);
  assert.doesNotMatch(headline, /template-desc-block"\s+wx:if=/);
  assert.doesNotMatch(headline, /点赞|收藏|转发/);
  const footer = wxml.slice(wxml.indexOf('class="template-action-bar"'), wxml.indexOf('class="enterprise-modal"'));
  assert.match(footer, /class="action-metrics-row"[\s\S]*?点赞[\s\S]*?收藏[\s\S]*?分享[\s\S]*?下载/);
  assert.match(footer, /<mini-icon name="\{\{explicitLiked \? 'thumb-up-filled' : 'thumb-up'\}\}"/);
  const iconStyles = fs.readFileSync(path.join(root, 'components/mini-icon/mini-icon.wxss'), 'utf8');
  assert.match(iconStyles, /\.mi-thumb-up\s*\{[^}]*mask-image:/);
  assert.match(iconStyles, /\.mi-thumb-up-filled\s*\{[^}]*mask-image:/);
  assert.match(footer, /class="action-primary-row"[\s\S]*?另存为图文笔记[\s\S]*?primaryActionText/);
});

test('评论输入包含实际内容时才显示发送按钮', () => {
  const page = createPage(loadPage().definition);
  assert.equal(page.data.commentHasText, false);
  page.onCommentInput({ detail: { value: ' \n ' } });
  assert.equal(page.data.commentHasText, false);
  page.onCommentInput({ detail: { value: '想了解这个户型' } });
  assert.equal(page.data.commentHasText, true);
});

test('发送中的评论只提交一次，成功后显示完整正文和刚刚', async () => {
  let pending;
  const { definition, requests } = loadPage({ token: 'test-token', commentRequest: options => { pending = options; } });
  const page = createPage(definition, { templateId: 21, template: detail });
  page.onCommentInput({ detail: { value: '  第一行\n第二行  ' } });

  const submission = page.submitComment();
  void page.submitComment();
  assert.equal(requests.length, 1);
  assert.equal(pending.method, 'POST');
  assert.equal(pending.data.content, '第一行\n第二行');
  pending.success({ statusCode: 200, data: { code: 0, data: {
    id: 8,
    author_name: '业主',
    content: pending.data.content,
    created_at: '0001-01-01T00:00:00Z',
    comment_count: 1,
  } } });
  await submission;

  assert.equal(page.data.commentDraft, '');
  assert.equal(page.data.commentHasText, false);
  assert.equal(page.data.commentSubmitting, false);
  assert.equal(page.data.localComments[0].content, '第一行\n第二行');
  assert.equal(page.data.localComments[0].createdAt, '刚刚');
  assert.equal(page.data.commentCount, 1);
});

test('评论发送失败或访客未登录时保留草稿', async () => {
  const failed = loadPage({ token: 'test-token', commentRequest: options => options.fail(new Error('网络不可用')) });
  const visitor = loadPage();
  for (const { definition } of [failed, visitor]) {
    const page = createPage(definition, { templateId: 21, template: detail });
    page.onCommentInput({ detail: { value: '保留这条草稿' } });
    await page.submitComment();
    assert.equal(page.data.commentDraft, '保留这条草稿');
    assert.equal(page.data.commentSubmitting, false);
    assert.equal(page.data.localComments.length, 0);
  }
  assert.equal(visitor.requests.length, 0);
  assert.equal(visitor.toasts[0].title, '请先登录后评论');
});

test('评论请求失败时可重试，成功返回空列表时清除旧计数', async () => {
  let attempts = 0;
  const { definition } = loadPage({ commentRequest: options => {
    if (attempts++ === 0) options.fail(new Error('网络不可用'));
    else options.success({ statusCode: 200, data: { code: 0, data: { list: [], total: 0 } } });
  } });
  const page = createPage(definition, { templateId: 21, commentCount: 3 });
  await page.loadComments();
  assert.equal(page.data.commentsLoadFailed, true);
  await page.loadComments();
  assert.equal(page.data.commentsLoadFailed, false);
  assert.equal(page.data.commentCount, 0);
});

test('评论列表使用现有会话签名，401 和 428 显示对应入口', async () => {
  const endpoint = '/api/v1/miniprogram/templates/21/comments?page=1&page_size=20';
  for (const [statusCode, accessStatus] of [[401, 'login'], [428, 'profile']]) {
    const { definition, requests } = loadPage({ token: 'test-token', commentRequest: options => {
      options.success({ statusCode, data: { code: statusCode } });
    } });
    const page = createPage(definition, { templateId: 21, template: detail });
    await page.loadComments();
    assert.equal(requests[0].url, `https://api.jiadilingguang.com${endpoint}`);
    assert.equal(requests[0].header.token, 'test-token');
    assert.equal(requests[0].header.apiPath, endpoint);
    assert.equal(page.data.commentsAccessStatus, accessStatus);
    assert.equal(page.data.commentsLoadFailed, false);
  }
});

test('logged-in readers load the same public detail projection without profile-gated endpoint', async () => {
  const { definition, requests } = loadPage({ detail, token: 'incomplete-profile-token' });
  const page = createPage(definition);

  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(requests[0].url, 'https://api.jiadilingguang.com/api/v1/miniprogram/templates/21');
  assert.equal(requests[0].header.token, undefined);
  assert.equal(requests.some(request => request.url.endsWith('/templates/21/detail')), true);
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.template.name, detail.name);
});

test('a complete logged-in account upgrades the public preview with its unlock and download state', async () => {
  const accountDetail = {
    ...detail,
    images: [...detail.images, 'https://static.example.com/original.jpg'],
    unlocked: true,
    can_download_images: true,
    user_phone_verified: true,
    user_recharge_member: true,
    download_action_text: '下载当前图片',
  };
  const { definition, requests } = loadPage({ detail: { ...detail, unlocked: false }, accountDetail, token: 'complete-profile-token' });
  const page = createPage(definition);

  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(requests[0].url, 'https://api.jiadilingguang.com/api/v1/miniprogram/templates/21');
  assert.equal(requests.some(request => request.url === 'https://api.jiadilingguang.com/api/v1/miniprogram/templates/21/detail'), true);
  assert.equal(page.data.unlocked, true);
  assert.equal(page.data.canDownloadImages, true);
  assert.equal(page.data.userPhoneVerified, true);
  assert.equal(page.data.userRechargeMember, true);
  assert.equal(page.data.downloadActionText, '下载当前图片');
  assert.deepEqual(Array.from(page.data.imageList), accountDetail.images);
});

test('账号权益增强 500 时保留公开正文、记录脱敏诊断并可重试恢复', async () => {
  const accountDetail = {
    ...detail,
    unlocked: true,
    can_download_images: true,
    user_phone_verified: true,
    user_recharge_member: true,
  };
  const { definition, requests, errors } = loadPage({
    detail,
    token: 'secret-account-token',
    accountResponses: [
      { statusCode: 500, data: { code: 500, msg: '数据库包含用户私密信息' } },
      { statusCode: 200, data: { code: 0, data: accountDetail } },
    ],
  });
  const page = createPage(definition);

  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.template.name, detail.name);
  assert.equal(page.data.accountEnhancementState, 'retryable');
  assert.equal(page.data.accountEnhancementError, '账号权益暂未同步，不影响浏览，可重试。');
  assert.equal(errors.length, 1);
  const diagnostic = JSON.stringify(errors[0]);
  assert.match(diagnostic, /模板账号权益同步失败/);
  assert.match(diagnostic, /"templateId":21/);
  assert.match(diagnostic, /"statusCode":500/);
  assert.doesNotMatch(diagnostic, /secret-account-token|数据库包含用户私密信息/);

  await page.retryTemplateAccountEnhancement();

  assert.equal(requests.filter(request => request.url.endsWith('/templates/21/detail')).length, 2);
  assert.equal(page.data.accountEnhancementState, 'ready');
  assert.equal(page.data.accountEnhancementError, '');
  assert.equal(page.data.unlocked, true);
  assert.equal(page.data.canDownloadImages, true);
});

test('朋友圈分享把当前第二张图的短标识与封面绑定到同一模板', async () => {
  const { definition } = loadPage();
  const page = createPage(definition, {
    templateId: 21,
    template: detail,
    templateName: detail.name,
    imageList: detail.images,
    publicShareImages: detail.images,
    currentImageIndex: 1,
    contentReady: true,
  });

  await page.prepareCurrentShareImages();
  const share = page.onShareTimeline();

  assert.equal(share.title, `${detail.name}\n建别墅从这里开始`);
  assert.equal(share.imageUrl, `timeline:${detail.images[1]}`);
  assert.match(share.query, /^id=21&image_ref=[a-z0-9]+$/);
  assert.doesNotMatch(share.query, /https|static\.example/);
  const friendShare = page.onShareAppMessage();
  assert.equal(friendShare.imageUrl, `local:${detail.images[1]}`);
  assert.match(friendShare.path, /^\/pages\/templatesquaredetails\/templatesquaredetails\?id=21&image_ref=[a-z0-9]+$/);
});

test('从朋友圈打开时按图片短标识恢复同一模板的同一张图', async () => {
  const { definition } = loadPage({ detail });
  const sourcePage = createPage(definition, {
    templateId: 21,
    imageList: detail.images,
    publicShareImages: detail.images,
    currentImageIndex: 1,
  });
  const imageRef = sourcePage.buildShareImageRef(detail.images[1]);
  const page = createPage(definition);

  page.onLoad({ id: '21', image_ref: imageRef });
  await new Promise(resolve => setImmediate(resolve));
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.currentImageIndex, 1);
  assert.equal(page.data.contentReady, true);
  assert.equal(page.getCurrentShareSourceUrl(), detail.images[1]);
});

test('图片短标识过期时明确提示并回退当前模板第一张图', async () => {
  const { definition, toasts } = loadPage({ detail });
  const page = createPage(definition);

  page.onLoad({ id: '21', image_ref: 'expired' });
  await new Promise(resolve => setImmediate(resolve));
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.currentImageIndex, 0);
  assert.equal(page.data.contentReady, true);
  assert.equal(toasts.some(item => item.title === '分享图片已更新，已展示该模板最新图片'), true);
});

test('模板加载失败时不开放朋友圈，也不泄漏旧模板内容', async () => {
  const { definition } = loadPage({ requestError: new Error('offline') });
  const page = createPage(definition, {
    template: { id: 99, name: '旧模板' },
    templateName: '旧模板',
    imageList: ['old.jpg'],
    contentReady: true,
  });

  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.template, null);
  assert.equal(Object.keys(page.onShareTimeline()).length, 0);
});

test('快速切换图片时较慢的旧封面结果不能覆盖新图', async () => {
  const pendingFriend = new Map();
  const pendingTimeline = new Map();
  const { definition } = loadPage({
    prepareShareCardImage(url) {
      return new Promise(resolve => pendingFriend.set(url, resolve));
    },
    prepareTimelineShareImage(url) {
      return new Promise(resolve => pendingTimeline.set(url, resolve));
    },
  });
  const page = createPage(definition, {
    templateId: 21,
    template: detail,
    templateName: detail.name,
    imageList: detail.images,
    publicShareImages: detail.images,
    currentImageIndex: 0,
    contentReady: true,
  });

  const first = page.prepareCurrentShareImages();
  page.data.currentImageIndex = 1;
  const second = page.prepareCurrentShareImages();
  pendingFriend.get(detail.images[1])('local:second');
  pendingTimeline.get(detail.images[1])('timeline:second');
  await second;
  pendingFriend.get(detail.images[0])('local:first');
  pendingTimeline.get(detail.images[0])('timeline:first');
  await first;

  assert.equal(page.data.shareImageUrl, 'local:second');
  assert.equal(page.data.timelineShareImageUrl, 'timeline:second');
  assert.equal(page.onShareTimeline().imageUrl, 'timeline:second');
  assert.equal(page.onShareAppMessage().imageUrl, 'local:second');
  assert.equal(page.onShareTimeline().query, `id=21&image_ref=${page.buildShareImageRef(detail.images[1])}`);
});

test('朋友圈方图失败时使用同一张公开实图，好友转发继续使用已生成的封面', async () => {
  let timelineAvailable = false;
  const { definition } = loadPage({
    prepareShareCardImage: async () => 'local:friend',
    prepareTimelineShareImage: async () => timelineAvailable ? 'local:timeline-square' : '',
  });
  const page = createPage(definition, {
    templateId: 21,
    template: detail,
    templateName: detail.name,
    imageList: detail.images,
    publicShareImages: detail.images,
    currentImageIndex: 0,
    contentReady: true,
  });

  await page.prepareCurrentShareImages();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.timelineShareReady, true);
  assert.equal(page.onShareAppMessage().imageUrl, 'local:friend');
  assert.equal(page.onShareTimeline().imageUrl, detail.images[0]);

  timelineAvailable = true;
  await page.prepareCurrentShareImages();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.timelineShareReady, true);
  assert.equal(page.onShareTimeline().imageUrl, 'local:timeline-square');
});

test('朋友圈同步回调在方图准备期间也给出选中的公开实图', async () => {
  let resolveSquare;
  const { definition } = loadPage({
    prepareTimelineShareImage: () => new Promise(resolve => { resolveSquare = resolve; }),
  });
  const selected = detail.images[1];
  const page = createPage(definition, {
    templateId: 21, contentReady: true, imageList: detail.images, publicShareImages: detail.images, currentImageIndex: 1,
  });

  const preparing = page.prepareCurrentShareImages();
  assert.equal(page.data.timelineShareReady, true);
  const unprepared = page.onShareTimeline();
  assert.equal(unprepared.imageUrl, selected);
  assert.equal(unprepared.query, 'id=21&image_ref=' + page.buildShareImageRef(selected));
  assert.equal(unprepared.promise, undefined);
  resolveSquare('wxfile://same-square.jpg');
  await preparing;
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://same-square.jpg');
});

test('模板好友裁切公开图铺满，朋友圈仍展示整张公开图', async () => {
  const fits = [];
  const { definition } = loadPage({
    detail,
    prepareShareCardImage: async (url, fit) => { fits.push([url, fit]); return 'wxfile://whole-chat.jpg'; },
    prepareTimelineShareImage: async (url, fit) => { fits.push([url, fit]); return 'wxfile://whole-timeline.jpg'; },
  });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(fits, [[detail.images[0], 'cover'], [detail.images[0], 'contain-soft']]);
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://whole-chat.jpg');
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://whole-timeline.jpg');
});

test('好友封面超时也不阻塞模板、账号权益或朋友圈，并使用同一张公开图', async () => {
  const { definition, requests } = loadPage({
    detail,
    token: 'test-token',
    prepareShareCardImage: () => new Promise(() => {}),
  });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.timelineShareReady, true);
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, detail.images[0]);
  assert.ok(share.promise instanceof Promise);
  assert.equal((await share.promise).imageUrl, detail.images[0]);
  assert.equal(page.onShareTimeline().imageUrl, `timeline:${detail.images[0]}`);
  assert.ok(requests.some(request => request.url.endsWith('/templates/21/detail')));
});

test('生成中的微信好友封面使用本次转发选中的模板实图', async () => {
  const selected = 'https://static.example.com/front.webp';
  const pending = new Map();
  const { definition } = loadPage({
    prepareShareCardImage(url) {
      if (!pending.has(url)) {
        let finish;
        const promise = new Promise(resolve => { finish = resolve; });
        pending.set(url, { promise, finish });
      }
      return pending.get(url).promise;
    },
  });
  const page = createPage(definition, {
    templateId: 21, contentReady: true, imageList: [selected, detail.images[1]],
    publicShareImages: [selected, detail.images[1]],
  });
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, selected);
  page.onSwiperChange({ detail: { current: 1 } });
  pending.get(selected)?.finish('wxfile://share-images/front.jpg');
  const prepared = await share.promise;
  assert.equal(prepared?.imageUrl, 'wxfile://share-images/front.jpg');
  assert.equal(prepared.path, share.path);
  assert.equal(prepared.title, share.title);
  assert.match(share.path, new RegExp('image_ref=' + page.buildShareImageRef(selected) + '$'));
});

test('选中的公开 WebP 转换失败时，使用原始公开图并保留对应的定位', async () => {
  const selected = 'https://static.example.com/front.webp';
  const publicCover = 'https://static.example.com/thumbnail.jpg';
  const { definition } = loadPage({
    detail: { ...detail, preview_url: selected, images: [selected], thumbnail: publicCover },
    prepareShareCardImage: async () => { throw new Error('模拟系统转换失败'); },
  });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, selected);
  assert.equal((await share.promise).imageUrl, selected);
  assert.match(share.path, new RegExp('image_ref=' + page.buildShareImageRef(selected) + '$'));
});

test('一张图片转换失败时，其他公开图也不能与它的图片定位配对', async () => {
  const selected = 'https://static.example.com/front.webp';
  const publicCover = 'https://static.example.com/thumbnail.jpg';
  const { definition } = loadPage({
    detail: { ...detail, preview_url: selected, images: [selected], thumbnail: publicCover },
    prepareShareCardImage: async url => url === publicCover ? 'wxfile://backup-chat.jpg' : '',
    prepareTimelineShareImage: async url => url === publicCover ? 'wxfile://backup-square.jpg' : '',
  });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  const chat = page.onShareAppMessage();
  assert.equal(chat.imageUrl, selected);
  assert.equal((await chat.promise).imageUrl, selected);
  assert.equal(page.onShareTimeline().imageUrl, selected);
  assert.match(chat.path, new RegExp('image_ref=' + page.buildShareImageRef(selected) + '$'));
  assert.equal(page.onShareTimeline().query, 'id=21&image_ref=' + page.buildShareImageRef(selected));
});

test('解锁后当前原图仅用于账号展示，转发封面和短标识仍使用公开预览', async () => {
  const publicDetail = { ...detail, is_free: false, price: 30, images: [] };
  const privateOriginal = 'https://static.example.com/private-original.jpg';
  const accountDetail = { ...publicDetail, unlocked: true, images: [privateOriginal] };
  const prepared = [];
  const { definition } = loadPage({
    detail: publicDetail,
    accountDetail,
    token: 'test-token',
    prepareShareCardImage: async url => { prepared.push(url); return ''; },
  });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(Array.from(page.data.imageList), [detail.preview_url, privateOriginal]);

  page.onSwiperChange({ detail: { current: 1 } });
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, detail.preview_url);
  assert.equal(share.path, `/pages/templatesquaredetails/templatesquaredetails?id=21&image_ref=${page.buildShareImageRef(detail.preview_url)}`);
  assert.equal((await share.promise).imageUrl, detail.preview_url);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.onShareTimeline().imageUrl, `timeline:${detail.preview_url}`);
  assert.ok(prepared.length > 0 && prepared.every(url => url === detail.preview_url));
});

test('没有公开预览的模板使用通用好友封面和模板 ID', async () => {
  const { definition } = loadPage({ detail: { ...detail, preview_url: '', images: [] } });
  const page = createPage(definition);
  page.onLoad({ id: '21' });
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(page.data.contentReady, true);
  assert.equal(page.onShareAppMessage().imageUrl, 'https://static.example.com/share-default.jpg');
  assert.equal(page.onShareAppMessage().path, '/pages/templatesquaredetails/templatesquaredetails?id=21');
  assert.equal(Object.keys(page.onShareTimeline()).length, 0);
});

test('TypeScript 与 JavaScript 都保留模板分享图片标识和内容就绪保护', () => {
  for (const extension of ['ts', 'js']) {
    const source = fs.readFileSync(path.join(root, `pages/templatesquaredetails/templatesquaredetails.${extension}`), 'utf8');
    assert.match(source, /buildShareImageRef/);
    assert.match(source, /requestedShareImageRef/);
    assert.match(source, /contentReady/);
    assert.match(source, /image_ref/);
    assert.match(source, /prepareTimelineShareImage/);
    assert.match(source, /timelineShareImageUrl/);
  }
});

test('display-only template opts into the hidden prompt by passing only its ID and public references', async () => {
  const publicDetail = { ...detail, has_original_task: false, has_make_same_prompt: false, creator: 'admin' };
  const h = loadPage({ detail: publicDetail });
  const page = createPage(h.definition, { templateId: 21, loading: false });
  await page.loadTemplateDetail();
  // A configuration saved after the visitor opened the detail takes effect on the next tap.
  publicDetail.has_make_same_prompt = true;
  await page.startUseTemplateFlow('make_same');
  assert.match(h.navigations[0], /[?&]templateId=21(?:&|$)/);
  assert.match(h.navigations[0], /[?&]templateReferenceOnly=1(?:&|$)/);
  assert.doesNotMatch(h.navigations[0], /prompt=/);
  publicDetail.has_make_same_prompt = false;
  await page.startUseTemplateFlow('make_same');
  assert.doesNotMatch(h.navigations[1], /templateId=/);
});

test('a paid display template with an override still needs unlock before navigating', async () => {
  const h = loadPage({ detail: { ...detail, is_free: false, price: 10, has_make_same_prompt: true, creator: 'admin' } });
  const page = createPage(h.definition, { templateId: 21, loading: false });
  await page.loadTemplateDetail();
  await page.startUseTemplateFlow('make_same');
  assert.equal(h.navigations.length, 0);
  assert.equal(page.data.primaryActionText, '解锁后做同款');
  assert.equal(h.toasts[0]?.title, '请先登录后解锁模板');
});

test('模板好友卡片预热读取当前封面且保留分享回调', () => {
  const { definition } = loadPage({
    prepareShareCardImage() { throw new Error('预热读取不生成封面'); },
  });
  const page = createPage(definition, { templateId: 21, template: detail, templateName: detail.name });
  assert.equal(page.getFriendSharePayload(), null);
  page.setData({ contentReady: true, selectedAction: 'make_same' });
  page.getPublicShareSourceUrl = () => detail.preview_url;
  const card = page.getFriendSharePayload();
  assert.equal(card.title, detail.name);
  assert.equal(card.imageUrl, detail.preview_url);
  assert.match(card.path, /^\/pages\/templatesquaredetails\/templatesquaredetails\?id=21&image_ref=/);
  assert.equal(card.promise, undefined);
  let successes = 0;
  let retries = 0;
  page.handleShareSuccess = () => { successes++; };
  page.retryTrackedSharing = () => { retries++; };
  card.success();
  page.onTapShareTemplate();
  assert.equal(successes, 1);
  assert.equal(retries, 1);
  assert.equal(page.data.selectedAction, '');
  const wxml = fs.readFileSync(path.join(root, 'pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');
  assert.match(wxml, /open-type="{{trackedFriendReady \? 'share' : ''}}" bindtap="onTapShareTemplate" disabled="{{!contentReady \|\| trackedFriendPending}}"/);
});

function purchasePage() {
  const h = loadPage({ token: 'buyer' });
  const page = createPage(h.definition, { token: 'buyer', templateId: 21, price: 10, isFree: false, unlocked: false });
  const modals = [];
  let loading = 0;
  h.wx.showModal = modal => modals.push(modal);
  h.wx.showLoading = () => loading++;
  h.wx.hideLoading = () => loading--;
  h.wx.request = options => h.requests.push(options);
  return { ...h, page, modals, loading: () => loading,
    async confirm() { modals[0].success({ confirm: true }); await new Promise(setImmediate); } };
}

test('解锁确认价进入签名，重复点击只允许一笔在途请求', async () => {
  const h = purchasePage();
  const first = h.page.ensureTemplateUsable();
  const duplicate = h.page.ensureTemplateUsable();
  assert.equal(h.modals.length, 1);
  assert.match(h.modals[0].content, /10 灵石/);
  await h.confirm();
  assert.equal(h.requests.length, 1);
  const request = h.requests[0];
  assert.match(request.url, /templates\/21\/unlock$/);
  assert.equal(request.data.expected_price, 10);
  assert.equal(h.signed[0].body, request.data);
  assert.equal(h.signed[0].token, 'buyer');
  assert.equal(request.timeout, 15000);
  request.success({ statusCode: 200, data: { code: 0, data: { unlocked: true } } });
  assert.equal(await first, true);
  assert.equal(await duplicate, false);
  assert.equal(h.page.data.unlocked, true);
  assert.equal(h.loading(), 0);
});

test('解锁确认期间换号、换模板、变价或页面卸载均不发起扣款', async () => {
  for (const change of [
    h => { h.wx.getStorageSync = () => 'other'; },
    h => h.page.setData({ templateId: 33 }),
    h => h.page.setData({ price: 12 }),
    h => h.page.onUnload(),
  ]) {
    const h = purchasePage();
    const pending = h.page.ensureTemplateUsable();
    change(h);
    await h.confirm();
    assert.equal(h.requests.length, 0);
    assert.equal(await pending, false);
  }
});

test('解锁在途切号或收到不完整成功回执，不赋予新账号权益', async () => {
  for (const changeAccount of [true, false]) {
    const h = purchasePage();
    const pending = h.page.ensureTemplateUsable();
    await h.confirm();
    if (changeAccount) h.wx.getStorageSync = () => 'other';
    h.requests[0].success({ statusCode: 200, data: { code: 0, data: changeAccount ? { unlocked: true } : {} } });
    assert.equal(await pending, false);
    assert.equal(h.page.data.unlocked, false);
    assert.equal(h.loading(), 0);
  }
});

test('价格冲突强制刷新并重新确认，旧单冲突保留核对提示，两者均不自动扣款', async () => {
  for (const reason of ['price_changed', 'order_conflict']) {
    const h = purchasePage();
    let reloads = 0;
    h.page.loadTemplateDetail = async () => { reloads++; h.page.setData({price: 12}); };
    const pending = h.page.ensureTemplateUsable();
    await h.confirm();
    const msg = reason === 'price_changed' ? '模板价格已变更，请刷新后重新确认' : '请联系客服核对';
    h.requests[0].success({statusCode:409,data:{code:409,msg,data:{reason}}});
    assert.equal(await pending, false);
    assert.equal(h.page.data.unlocked, false);
    assert.equal(h.requests.length, 1);
    assert.equal(reloads, reason === 'price_changed' ? 1 : 0);
    assert.deepEqual(h.evicted, reason === 'price_changed' ? ['template-detail:public:21'] : []);
    assert.match(h.toasts.at(-1).title, reason === 'price_changed' ? /价格/ : /核对/);
    const next = h.page.ensureTemplateUsable();
    assert.match(h.modals[1].content, reason === 'price_changed' ? /12 灵石/ : /10 灵石/);
    h.modals[1].success({confirm:false});
    assert.equal(await next, false);
    assert.equal(h.loading(), 0);
  }
});

test('提交解锁后隐藏，旧结果不会写页面，返回时主动核对账号权益', async () => {
  const h = purchasePage();
  h.page.detailLoadedToken = 'buyer';
  h.page.setData({ template:detail });
  const pending = h.page.ensureTemplateUsable();
  await h.confirm();
  h.page.onHide();
  h.requests[0].success({statusCode:200,data:{code:0,data:{unlocked:true}}});
  assert.equal(await pending,false);
  assert.equal(h.page.data.unlocked,false);
  let refreshed = 0;
  h.page.loadTemplateDetail = async () => { refreshed++; };
  h.page.onShow();
  assert.equal(refreshed,1);
  assert.equal(h.loading(),0);
});

test('快速切换模板仅为最终选中图片生成两种封面，退出后取消排队的封面', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const calls = [];
  const prepare = async url => { calls.push(url); return 'prepared:' + url; };
  const { definition } = loadPage({ prepareShareCardImage: prepare, prepareTimelineShareImage: prepare });
  const images = ['a.jpg', 'b.jpg', 'c.jpg'].map(name => 'https://static.example.com/' + name);
  const page = createPage(definition, { imageList: images, publicShareImages: images, contentReady: true });
  for (const current of [1, 2, 1, 0, 2]) {
    page.onSwiperChange({ detail: { current } });
    t.mock.timers.tick(40);
  }
  assert.equal(page.data.currentImageIndex, 2);
  assert.equal(calls.length, 0);
  t.mock.timers.tick(500);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, [images[2], images[2]]);
  assert.equal(page.onShareTimeline().imageUrl, 'prepared:' + images[2]);
  page.onSwiperChange({ detail: { current: 1 } });
  page.onHide();
  t.mock.timers.tick(500);
  assert.equal(calls.length, 2);
});

test('详情只挂载当前清晰图，首图成功后再加载相邻图，保留全屏原图和分享指定视角', async () => {
  const images = Array.from({ length: 6 }, (_, i) => 'https://static.example.com/clear-' + i + '.jpg');
  const h = loadPage({ detail: { ...detail, images, preview_url: images[0] } });
  const page = createPage(h.definition);
  page.onLoad({ id: '21', image_ref: page.buildShareImageRef(images[3]) });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.currentImageIndex, 3);
  assert.equal(page.data.heroNeighborsReady, false);
  const load = index => page.onHeroImageLoad({ currentTarget: { dataset: { index, src: images[index] } } });
  load(1);
  assert.equal(page.data.heroNeighborsReady, false);
  load(3);
  assert.equal(page.data.heroNeighborsReady, true);
  const wxml = fs.readFileSync(path.join(root, 'pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');
  assert.match(wxml, /wx:if="{{index === currentImageIndex[\s\S]*heroNeighborsReady/);
  assert.match(wxml, /bindload="onHeroImageLoad"/);
  let preview;
  h.wx.previewImage = options => { preview = options; };
  page.onPreviewImage({ currentTarget: { dataset: { index: 3 } } });
  assert.equal(preview.current, images[3]);
  assert.deepEqual(Array.from(preview.urls), images);
  assert.equal(preview.showmenu, false);
});

test('离开已解锁账号后立即撤下原图，过期权益响应不能覆盖当前公开内容', async () => {
  const h = loadPage({ detail, token: 'old-user' });
  const page = createPage(h.definition, { templateId: 21, token: 'old-user', unlocked: true,
    imageList: ['https://img/private.jpg'], mainImage: 'https://img/private.jpg', canDownloadImages: true,
    template: { ...detail, unlocked: true, images: ['https://img/private.jpg'] } });
  page.detailLoadedToken = 'old-user';
  h.wx.getStorageSync = () => '';
  page.onShow();
  assert.equal(page.data.unlocked, false);
  assert.equal(page.data.canDownloadImages, false);
  assert.equal(page.data.imageList.length, 0);
  assert.equal(page.data.template, null);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(Array.from(page.data.imageList), detail.images);
});

test('图片直达只预热一个方向，向前、向后及首尾切换保留上一张和目标图', () => {
  const h = loadPage();
  const images = Array.from({ length: 6 }, (_, i) => 'https://example.org/hero-' + i + '.jpg');
  const page = createPage(h.definition, { imageList: images, currentImageIndex: 3 });
  page.onHeroImageLoad({ currentTarget: { dataset: { index: 3, src: images[3] } } });
  assert.equal(page.data.heroPreviousIndex, -1);
  assert.equal(page.data.heroNextIndex, 4);
  for (const [current,previous,ahead] of [[4,3,5],[3,4,2],[2,3,1],[1,2,0],[0,1,5],[5,0,4],[0,5,1]]) {
    page.onSwiperChange({ detail: { current } });
    assert.equal(page.data.currentImageIndex, current);
    assert.equal(page.data.heroPreviousIndex, previous);
    assert.equal(page.data.heroNextIndex, ahead);
  }
  page.onHide();
});
