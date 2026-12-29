'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('native reader keeps the article beside a transient error but hides it after access is lost', { skip: !fs.existsSync(compiler) }, () => {
  const source = require('node:child_process').execFileSync(compiler, ['./components/content-presentation/content-presentation.wxml', './pages/contentreader/contentreader.wxml'], { cwd: root, encoding: 'utf8', timeout: 10000 });
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(source, context);
  const render = context.$gwx('./pages/contentreader/contentreader.wxml');
  const data = { __profileAccessMounted: true, loading: false, contentReady: true, error: '刷新失败，请重试', content: { title: '已验证正文', body: '保留的文章文字' }, presentationView: { kind: 'article', title: '已验证正文', sourceNote: '', publishedAt: '', blocks: [{ key: 'paragraph-0', kind: 'paragraph', text: '保留的文章文字', className: 'article-block' }] }, mediaErrors: {}, media: [], articleBlocks: [] };
  const retained = JSON.stringify(render(data));
  assert.match(retained, /保留的文章文字/);
  assert.match(retained, /刷新失败，请重试/);
  const blocked = JSON.stringify(render({ ...data, contentReady: false, content: null }));
  assert.doesNotMatch(blocked, /保留的文章文字|已验证正文/);
  assert.match(blocked, /刷新失败，请重试/);

  const videoView = { kind: 'video', videoLayout: 'channels', title: '视频', bodyText: '', poster: 'wxfile://cover.jpg', nativePoster: '', media: [{ domId: 'reader-media-0', playerKey: 'reader-player-0', media_id: 'video-one', errorKey: 'readerMedia0', url: 'wxfile://video.mp4', width: 300, height: 180 }] };
  const videoData = { ...data, error: '', content: { title: '视频' }, presentationView: videoView, videoStarted: {} };
  const covered = JSON.stringify(render(videoData));
  assert.match(covered, /wxfile:\/\/cover\.jpg/);
  assert.doesNotMatch(covered, /"tag":"wx-article-video-player"/, '封面初态不创建播放器');
  const requested = JSON.stringify(render({ ...videoData, videoStarted: { 'reader-player-0': true } }));
  assert.match(requested, /wxfile:\/\/cover\.jpg/, 'keep the same cover while mounting the player');
  const presented = JSON.stringify(render({ ...videoData, videoStarted: { 'reader-player-0': true }, videoFrameReady: true }));
  assert.doesNotMatch(presented, /wxfile:\/\/cover\.jpg/);
  assert.match(requested, /"tag":"wx-article-video-player"/, '点击后创建播放器');
  const immersive = JSON.stringify(render({
    ...videoData,
    presentationView: { ...videoView, immersiveVideo: true, media: [{ ...videoView.media[0], fitMode: 'cover' }] },
    videoStarted: { 'reader-player-0': true }, videoCanFollow: true, interactionAvailable: true, comments: [], commentCount: 0,
  }));
  assert.match(immersive, /"class":"reader reader-video"/);
  assert.match(immersive, /"objectFit":"cover"/);
  assert.match(immersive, /"autoplay":true/);
  assert.match(immersive, /"tapToToggle":true/);
  assert.match(immersive, /"showMuteButton":true/);
  assert.doesNotMatch(immersive, /开启声音|原比例全屏|video-comment-sheet/);
  assert.match(immersive, /"bindtap":"openNoteInput"/);
  const composing = JSON.stringify(render({ ...videoData, videoCommentsOpen:true, commentComposerOpen:true }));
  assert.match(composing, /"bindinput":"setCommentText"/);
  assert.match(composing, /"bindtap":"submitNoteComment"/);
  assert.match(immersive, /"bindtap":"toggleNoteLike"/);
  assert.match(immersive, /"bindtap":"toggleNoteFavorite"/);
  const style = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxss'), 'utf8');
  assert.match(style, /\.reader-video \.reader-navigation \{ margin-bottom: 0; \}/);

});

function harness(options = {}) {
  let definition;
  const pendingReads = [];
  let reads = 0;
  const trackingCalls = { resolve: 0, refresh: 0, preheat: 0 };
  const signedMediaCalls = [];
  const gallerySessions = [];
  let galleryCloseCalls = 0;
  const gallery = {
    get opens() { return gallerySessions; },
    get closeCalls() { return galleryCloseCalls; },
    open(session) { gallerySessions.push(session); },
    close() { galleryCloseCalls += 1; },
  };
  let pagePauses = 0;
  const tracking = {
    captureEntryValidity: () => () => true,
    resolvePageOptions() { trackingCalls.resolve += 1; },
    refreshConfig: async () => { trackingCalls.refresh += 1; return options.refreshConfig ? options.refreshConfig() : { enabled: false }; },
    consented: () => false,
    emit() {},
    block(_page, blocked) { options.onTrackingBlock?.(blocked); },
    preheatTimelineShare() { trackingCalls.preheat += 1; },
  };
  const api = {
    ORIGIN: options.apiOrigin || (options.shareCover ? 'https://example.test' : ''),
    ROOT: '/api/v1/miniprogram/tracking',
    resolveReaderOptions: async options => options,
    mediaURL: options.mediaURL || (value => value),
    signedMediaURL: async id => { signedMediaCalls.push(id); const value = options.issueMediaTicket ? await options.issueMediaTicket(id) : options.signedMedia?.[id]; if (value instanceof Error) throw value; return value || ''; },
    downloadDocumentPreviewPage: async (_id, _version, page) => {
      const response = options.documentDownloads?.[page];
      if (response instanceof Error) throw response;
      if (response && response.statusCode !== 200) throw Object.assign(new Error('文档页面加载失败'), { statusCode: response.statusCode });
      return response?.tempFilePath || `wxfile://document-page-${page}.jpg`;
    },
    getDocumentPreview: async () => options.documentPreview || { title: '公开文档', total_pages: 2 },

    request: async (path, ...args) => {
      if (path.endsWith('/playback') && options.issueCollectionTicket) return options.issueCollectionTicket(path, ...args);
      assert.match(path, options.readPath || /^\/contents\//);
      reads += 1;
      if (reads === 1) return options.firstContent || { title: '已显示正文', body: '旧正文', media: [] };
      if (options.repeatContentRead) return options.repeatContentRead(path, ...args);
      return new Promise((resolve, reject) => { pendingReads.push({ resolve, reject }); });
    },
  };
  let plays = 0, pauses = 0;
  const video = { pause() { pauses += 1; }, play() { plays += 1; } };
  const shareMenus = [];
  const wx = {
    getNetworkType: options.getNetworkType,
    previewImage: options.previewImage,
    pageScrollTo: options.pageScrollTo,
    showToast: options.showToast,
    hideShareMenu() { shareMenus.push([]); }, showShareMenu({ menus }) { shareMenus.push(Array.from(menus)); }, nextTick(callback) { callback(); },
    getWindowInfo: () => ({ windowWidth: 400, windowHeight: 800, statusBarHeight: 20 }),
    createVideoContext: () => video,
    createVideoDecoder: options.captureVideoFirstFrame ? () => ({}) : undefined,
    createOffscreenCanvas: options.captureVideoFirstFrame ? () => ({}) : undefined,
    getStorageSync: key => options.storage?.[key] || null,
    navigateTo: options.navigateTo || (() => {}),
    downloadFile(request) {
      if (request.url.includes('/reader-poster') && options.readVideoPoster) {
        options.readVideoPoster(request);
        return;
      }
      if (request.url.includes('/share-cover?')) {
        options.shareCover(request);
        return;
      }
      const page = Number(String(request.url).match(/\/pages\/(\d+)$/)?.[1]);
      const response = options.documentDownloads?.[page];
      if (response instanceof Error) { request.fail(response); return; }
      request.success(response || { statusCode: 200, tempFilePath: `wxfile://document-page-${page}.jpg` });
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.js'), 'utf8'), {
    Page: value => { definition = value; }, wx, Promise, Object, Array, String, Number, Math, Error, encodeURIComponent,
    setTimeout: options.setTimeout || setTimeout, clearTimeout: options.clearTimeout || clearTimeout,
    require: name => name.includes('tracking/index') ? tracking
      : name.includes('tracking/api') ? api
      : name.includes('project-collections-api') ? options.teamApi || {}
      : name.includes('protected-media') ? { resolveProtectedMediaURL: async (value, signed) => { options.onResolveMedia?.(value, signed); if (options.resolveMedia) return options.resolveMedia(value, signed); if (options.mediaError) throw options.mediaError; if (options.failMedia || options.failVideoMedia && /video/.test(value)) throw new Error('cdn unavailable'); return options.mediaPaths?.[value] || value; } }
      : name.endsWith('/shareImage') ? require(path.join(root, 'utils/shareImage'))
      : name.endsWith('/video-share-frame') ? { captureVideoFirstFrame: options.captureVideoFirstFrame || (async () => '') }
      : name.includes('content-presentation') ? require(path.join(root, 'utils/content-presentation'))
      : name.includes('article-document') ? { renderArticleDocument: () => [] }
      : name.includes('phase3-api') ? { WORKBENCH: '/api/v1/miniprogram/workbench', workbenchContext: options.workbenchContext, workbenchVideoPlayback: options.workbenchVideoPlayback, request: options.workbenchRequest || (async path => { assert.equal(path, '/api/v1/miniprogram/workbench/contents/content-0001/versions/1'); return options.managedContent; }) }
      : { createVideoTracker: () => ({}) },
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    selectComponent: selector => selector === '#noteImageGallery' ? gallery : selector.startsWith('#reader-media-') ? video : null,
    setData(values, callback) {
      for (const [key, value] of Object.entries(values)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        let target = this.data;
        for (const name of parts.slice(0, -1)) target = target[name];
        target[parts.at(-1)] = value;
      }
      if (callback) callback.call(this);
    },
    options: { content_id: 'content-0001', content_version: '1' },
    hasConfirmedContentReaderAccess: () => options.confirmedAccess === true,
    pausePlayers() { pagePauses += 1; }, observePlayers() {},
    loadNoteInteractions: options.loadNoteInteractions,
  });
  return {
    page, gallery,
    finish: (value, index = 0) => pendingReads[index].resolve(value),
    fail: (error, index = 0) => pendingReads[index].reject(error),
    plays: () => plays, pauses: () => pauses, pagePauses: () => pagePauses,
    trackingCalls, shareMenus, signedMediaCalls,
  };
}

test('a named article renders images and cover through account-bound shared-image tickets', async () => {
  const sourceImage = 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/' + 'i'.repeat(32);
  const sourceCover = 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/' + 'c'.repeat(32);
  const { page, signedMediaCalls } = harness({
    confirmedAccess: true,
    signedMedia: {
      'image-one': 'https://api.jiadilingguang.com/api/v1/shared-image/image-ticket?exp=1&sig=x',
      'cover-one': 'https://api.jiadilingguang.com/api/v1/shared-image/cover-ticket?exp=1&sig=y',
    },
    firstContent: {
      title: '工作台长文', presentation: 'article', body: '正文', requires_login: true,
      cover: { media_id: 'cover-one', url: sourceCover },
      media: [{ media_id: 'image-one', kind: 'image', url: sourceImage }],
    },
  });
  await page.loadContent();
  await tick(); // Image hydration follows the first body render.
  assert.deepEqual(signedMediaCalls, ['cover-one', 'image-one']);
  assert.match(page.data.content.cover.url, /\/shared-image\/cover-ticket/);
  assert.match(page.data.media[0].url, /\/shared-image\/image-ticket/);
  assert.equal(page.data.media[0].local_path, undefined, 'native image consumes the no-header ticket URL directly');
});

test('gallery displays copy and only its first preview without waiting for analytics configuration', async () => {
  let finishConfiguration;
  const resolved = [];
  const { page } = harness({
    apiOrigin: 'https://api.jiadilingguang.com',
    refreshConfig: () => new Promise(resolve => { finishConfiguration = resolve; }),
    mediaURL: value => value.startsWith('/') ? 'https://api.jiadilingguang.com' + value : value,
    onResolveMedia: value => resolved.push(value),
    firstContent: {
      title: '九图乡墅',
      body_format: 'article_v2',
      body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [
        { kind: 'paragraph', text: '先显示这段正文' },
        ...Array.from({ length: 9 }, (_, index) => ({ kind: 'image', media_id: 'image-' + (index + 1) })),
      ] }),
      media: Array.from({ length: 9 }, (_, index) => ({ media_id: 'image-' + (index + 1), kind: 'image', url: '/api/v1/miniprogram/tracking/media/image-' + (index + 1) })),
    },
  });
  let settled = false;
  const loading = page.loadContent().then(() => { settled = true; });
  await tick();
  assert.equal(page.data.contentReady, true, '图集首屏不应被埋点配置阻塞');
  assert.equal(page.data.presentationView.bodyText, '先显示这段正文');
  assert.equal(page.data.presentationView.media[0].reader_url, 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-1?variant=preview');
  assert.equal(page.data.presentationView.media[1].reader_url, '', '第二张不应在首屏请求');
  assert.deepEqual(resolved, [], '公开图集首屏不应提前下载任何原图');
  assert.equal(settled, true);
  finishConfiguration({ enabled: false });
  await loading;
});

test('gallery loads each later preview on swipe and requests originals only after explicit image open', async () => {
  const previewCalls = [];
  const { page } = harness({
    apiOrigin: 'https://api.jiadilingguang.com',
    mediaURL: value => value.startsWith('/') ? 'https://api.jiadilingguang.com' + value : value,
    previewImage: value => previewCalls.push(value),
    firstContent: {
      title: '三图笔记', presentation: 'gallery', body: '正文',
      media: Array.from({ length: 3 }, (_, index) => ({ media_id: 'image-' + (index + 1), kind: 'image', url: '/api/v1/miniprogram/tracking/media/image-' + (index + 1) })),
    },
  });
  await page.loadContent();
  page.onContentGalleryChange({ detail: { current: 1 }, currentTarget: { dataset: { tracking: false } } });
  assert.equal(page.data.presentationView.media[1].reader_url, 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-2?variant=preview');
  assert.equal(page.data.presentationView.media[2].reader_url, '');
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2', tracking: false } }, detail: {}, type: 'tap' });
  assert.equal(previewCalls.length, 1);
  assert.equal(previewCalls[0].current, 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-2');
  assert.deepEqual(Array.from(previewCalls[0].urls), [
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-1',
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-2',
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-3',
  ]);
});

for (const presentation of ['gallery', 'article']) test('public ' + presentation + ' fullscreen follows distinct foreground image IDs in body order', async () => {
  const urls = ['https://example.test/first.jpg', 'https://example.test/second.jpg'];
  const previews = [];
  const { page } = harness({
    previewImage: options => previews.push(options),
    firstContent: {
      title: '重复引用第一张照片', body_format: 'article_v2',
      body: JSON.stringify({ schema: 1, presentation, blocks: [
        { kind: 'image', media_id: 'image-first' },
        { kind: 'image', media_id: 'image-second' },
        { kind: 'image', media_id: 'image-first' },
      ] }),
      media: ['image-first', 'image-second'].map((media_id, i) => ({ media_id, kind: 'image', url: urls[i] })),
    },
  });
  await page.loadContent();
  await tick(); // Image hydration follows the first body render.
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-second', tracking: false } } });
  assert.equal(previews.length, 1);
  assert.equal(previews[0].current, urls[1]);
  assert.deepEqual(Array.from(previews[0].urls), urls);
});

test('native failure to open the gallery original releases tracking and tells the reader to retry', async () => {
  const blocked = [], toasts = [];
  const { page } = harness({
    onTrackingBlock: value => blocked.push(value),
    showToast: toast => toasts.push(toast.title),
    previewImage: options => options.fail({ errMsg: 'previewImage:fail' }),
    firstContent: { title: '图文笔记', body: '正文', media: [{ media_id: 'image-one', kind: 'image', url: 'https://example.test/one.jpg' }] },
  });
  await page.loadContent();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-one' } }, type: 'tap' });
  assert.deepEqual(blocked, [true, false]);
  assert.deepEqual(toasts, ['原图加载失败，请重试']);
  assert.equal(page.data.contentReady, true);
});

test('a resolved public gallery original is included in the native preview URLs', async () => {
  const previews = [];
  const remote = 'https://example.test/one.jpg';
  const local = 'wxfile://resolved-one.jpg';
  const { page } = harness({
    mediaPaths: { [remote]: local },
    previewImage: value => previews.push(value),
    firstContent: { title: '图文笔记', presentation: 'gallery', media: [{ media_id: 'image-one', kind: 'image', url: remote }] },
  });
  await page.loadContent();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-one', tracking: false } }, type: 'tap' });
  assert.deepEqual(JSON.parse(JSON.stringify(previews[0])), { current: local, urls: [local], showmenu: false });
});

test('gallery follows article block order and ignores a stale original-image response after revalidation starts', async () => {
  const finishOriginal = [];
  const previewCalls = [];
  const { page } = harness({
    apiOrigin: 'https://api.jiadilingguang.com',
    mediaURL: value => value.startsWith('/') ? 'https://api.jiadilingguang.com' + value : value,
    previewImage: value => previewCalls.push(value),
    resolveMedia: value => new Promise(resolve => { finishOriginal.push(() => resolve(value)); }),
    firstContent: {
      title: '顺序图集', body_format: 'article_v2',
      body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [
        { kind: 'image', media_id: 'image-two' }, { kind: 'image', media_id: 'image-one' },
      ] }),
      media: [
        { media_id: 'image-one', kind: 'image', url: '/api/v1/miniprogram/tracking/media/image-one' },
        { media_id: 'image-two', kind: 'image', url: '/api/v1/miniprogram/tracking/media/image-two' },
      ],
    },
  });
  await page.loadContent();
  assert.equal(page.data.presentationView.media[0].media_id, 'image-two');
  assert.match(page.data.presentationView.media[0].reader_url, /image-two\?variant=preview$/);
  const opening = page.openImage({ currentTarget: { dataset: { mediaId: 'image-two', tracking: false } }, detail: {}, type: 'tap' });
  page.loadSequence += 1;
  finishOriginal.forEach(finish => finish());
  await opening;
  assert.equal(previewCalls.length, 0, '旧版本原图回包不能覆盖新一轮阅读');
});

test('a protected gallery opens all nine slots from the tapped fifth image and authorizes only the current view', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const ids = Array.from({ length: 9 }, (_, index) => 'image-' + (index + 1));
  const previews = [];
  const ticket = (id, count) => origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket' + count;
  let issued = 0;
  const { page, gallery, signedMediaCalls } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    storage: { token: 'reader-account' },
    issueMediaTicket: id => ticket(id, ++issued),
    previewImage: value => previews.push(value),
    firstContent: {
      title: '工作台已发布九图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ids.map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(signedMediaCalls, ['image-1'], '首页只申请第一张预览');
  assert.equal(page.data.presentationView.media[0].reader_url, ticket('image-1', 1) + '&variant=preview');
  assert.equal(page.data.presentationView.media[1].reader_url, '');

  await page.openImage({ currentTarget: { dataset: { tracking: false } }, detail: { mediaId: 'image-5' }, type: 'tap' });
  assert.equal(gallery.opens.length, 1, '受保护图集交给共享原生 swiper');
  const session = gallery.opens[0];
  assert.equal(session.images.length, 9, '九个正文槽位全部保留，不因懒载丢图');
  assert.deepEqual(Array.from(session.images, image => image.id), ids);
  assert.equal(session.currentID, 'image-5', '从点击的第五张开始');
  assert.equal(session.startOriginal, false, '点开先显示轻图，不自动申请原图');
  assert.equal(session.originalOnZoom, true, '只有确实查看细节或点查看原图，才申请当前原图');
  assert.equal(session.images.find(image => image.id === 'image-5').original, undefined, '不得把原图地址交给组件');
  assert.deepEqual(signedMediaCalls, ['image-1'], '打开时不得抢载其余原图');
  assert.equal(previews.length, 0, '受保护图集不调用 wx.previewImage');

  const original = await session.load('image-5', 'original');
  assert.equal(original, ticket('image-5', 2));
  assert.deepEqual(signedMediaCalls, ['image-1', 'image-5'], '只申请所点原图');
  const swiped = await session.load('image-6', 'preview');
  assert.equal(swiped, ticket('image-6', 3) + '&variant=preview');
  assert.deepEqual(signedMediaCalls, ['image-1', 'image-5', 'image-6'], '滑动后只申请当张预览');
});

test('a protected image tap after a session change does not open the previous reader preview', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const storage = { token: 'reader-account' };
  const { page, gallery, signedMediaCalls } = harness({
    apiOrigin: origin, confirmedAccess: true, storage,
    firstContent: { title: '已发布分享', body: '正文', presentation: 'gallery', requires_login: true,
      media: [{ media_id: 'image-one', kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/image-one' }] },
  });
  page.pageVisible = true;
  await page.loadContent(); await tick();
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(signedMediaCalls, ['image-one']);
  storage.token = 'another-account';
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-one' } }, detail: {}, type: 'tap' });
  assert.equal(gallery.opens.length, 0);
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.deepEqual(signedMediaCalls, ['image-one']);
});

test('a shared gallery discards an authorization that resolves after the account changed', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const storage = { token: 'account-a' };
  let finishOriginal;
  const ticket = id => origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket';
  const { page, gallery, signedMediaCalls } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    storage,
    issueMediaTicket: id => id === 'image-1' ? ticket(id) : new Promise(resolve => { finishOriginal = resolve; }),
    firstContent: {
      title: '两图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ['image-1', 'image-2'].map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2', tracking: false } }, type: 'tap' });
  const session = gallery.opens[0];
  const pending = session.load('image-2', 'original');
  storage.token = 'account-b';
  assert.equal(session.isCurrent(), false, '账号变化后旧会话立即过期');
  finishOriginal(ticket('image-2'));
  await assert.rejects(pending);
  assert.equal(page.data.presentationView.media[1].reader_url, '', '旧账号回包不能进入正文视图');
  const callsBefore = signedMediaCalls.slice();
  const staleResult = await session.load('image-1', 'original').catch(() => '');
  assert.equal(staleResult, '', '旧会话不能向新账号要原图');
  assert.deepEqual(signedMediaCalls, callsBefore);
});

test('leaving the page closes the shared gallery and releases content tracking', async () => {
  const blocked = [];
  const origin = 'https://api.jiadilingguang.com';
  const { page, gallery } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    storage: { token: 'reader-account' },
    onTrackingBlock: value => blocked.push(value),
    issueMediaTicket: id => Promise.resolve(origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket'),
    firstContent: {
      title: '两图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ['image-1', 'image-2'].map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2' } }, type: 'tap' });
  assert.deepEqual(blocked, [true]);
  gallery.opens[0].onClose();
  assert.deepEqual(blocked, [true, false], '关闭共享图集恢复页面追踪');
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2' } }, type: 'tap' });
  assert.deepEqual(blocked, [true, false, true]);
  page.onHide();
  assert.equal(gallery.closeCalls, 1, '离开页面关闭共享图集');
  assert.deepEqual(blocked, [true, false, true, false]);
  assert.equal(page.pageVisible, false);
});

test('a revoked shared gallery authorization closes the swiper and returns to the reader', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const blocked = [];
  const { page, gallery } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    storage: { token: 'reader-account' },
    onTrackingBlock: value => blocked.push(value),
    issueMediaTicket: id => {
      if (id === 'image-1') return Promise.resolve(origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket');
      return Promise.reject(Object.assign(new Error('revoked'), { statusCode: 403 }));
    },
    firstContent: {
      title: '两图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ['image-1', 'image-2'].map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2' } }, type: 'tap' });
  await assert.rejects(gallery.opens[0].load('image-2', 'original'));
  assert.equal(gallery.closeCalls, 1);
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.deepEqual(blocked, [true, false]);
});

for (const statusCode of [401, 428]) test('a shared gallery returns to the reader login gate when its original ticket is rejected ' + statusCode, async () => {
  const origin = 'https://api.jiadilingguang.com';
  const { page, gallery } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    storage: { token: 'reader-account' },
    issueMediaTicket: id => id === 'image-1'
      ? Promise.resolve(origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket')
      : Promise.reject(Object.assign(new Error('login required'), { statusCode })),
    firstContent: {
      title: '两图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ['image-1', 'image-2'].map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-2', tracking: false } }, type: 'tap' });
  await assert.rejects(gallery.opens[0].load('image-2', 'original'));
  assert.equal(gallery.closeCalls, 1);
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
});

test('workbench details keep nine slots from the tapped fifth image and read only its original', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const ids = Array.from({ length: 9 }, (_, i) => String(i).repeat(32));
  const reads = [], previews = [];
  const { page, gallery, signedMediaCalls } = harness({
    apiOrigin: origin,
    mediaURL: value => origin + value,
    onResolveMedia: (url, signed) => reads.push([url, signed]),
    resolveMedia: async (url, signed) => {
      if (!signed || !url.startsWith(origin + '/api/v1/miniprogram/workbench/media/')) {
        throw Object.assign(new Error('public image route denied'), { statusCode: 401 });
      }
      return 'wxfile://' + url.split('/').at(-1).replace('?variant=preview', '-preview') + '.jpg';
    },
    previewImage: value => previews.push(value),
    managedContent: {
      title: '九图工作台笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ids.map(id => ({ media_id: id, kind: 'image', url: '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  page.options.workbench_preview = '1';
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  const mediaBase = origin + '/api/v1/miniprogram/workbench/media/';
  assert.deepEqual(reads, [[mediaBase + ids[0] + '?variant=preview', true]]);
  assert.equal(page.data.presentationView.media[0].reader_url, 'wxfile://' + ids[0] + '-preview.jpg');
  assert.equal(page.data.presentationView.media[1].reader_url, '');
  await page.openImage({ currentTarget: { dataset: { mediaId: ids[4], tracking: false } }, type: 'tap' });
  const session = gallery.opens[0];
  assert.equal(session.images.length, 9, '工作台固定版本保留九个槽位');
  assert.equal(session.currentID, ids[4]);
  assert.equal(session.startOriginal, true);
  assert.equal(reads.length, 1, '打开时不得抢载其余八张');
  assert.equal(await session.load(ids[4], 'original'), 'wxfile://' + ids[4] + '.jpg');
  assert.deepEqual(reads[1], [mediaBase + ids[4], true], '所点原图走作者签名工作台路径');
  assert.equal(reads.length, 2);
  assert.equal(await session.load(ids[5], 'preview'), 'wxfile://' + ids[5] + '-preview.jpg');
  assert.deepEqual(reads[2], [mediaBase + ids[5] + '?variant=preview', true]);
  assert.equal(previews.length, 0);
  assert.deepEqual(signedMediaCalls, []);
});

const workbenchGalleryOrigin = 'https://api.jiadilingguang.com';
const fixedWorkbenchNote = '/api/v1/miniprogram/workbench/contents/content-0001/versions/1';
const workbenchGalleryIDs = ['1', '2', '3'].map(value => value.repeat(32));
const galleryFailure = statusCode => Object.assign(new Error('素材或笔记请求失败'), { statusCode });
const tapReaderImage = mediaId => ({ currentTarget: { dataset: { mediaId, tracking: false } }, type: 'tap' });

async function openWorkbenchGalleryFixture({ readMedia, rereadNote, ...options } = {}) {
  const note = {
    content_id: 'content-0001', version: 1, title: '合集里的三图笔记', requires_login: true,
    body: '正文', presentation: 'gallery',
    media: workbenchGalleryIDs.map(media_id => ({ kind: 'image', media_id, url: workbenchGalleryOrigin + '/api/v1/miniprogram/tracking/media/' + media_id })),
  };
  const noteReads = [];
  const fixture = harness({
    apiOrigin: workbenchGalleryOrigin, confirmedAccess: true, storage: { token: 'reader-account' }, ...options,
    workbenchRequest: async path => {
      noteReads.push(path);
      assert.equal(path, fixedWorkbenchNote);
      if (noteReads.length > 1 && rereadNote) return rereadNote(note);
      return note;
    },
    resolveMedia: async (url, signed) => {
      assert.equal(signed, true);
      const parsed = new URL(url);
      const id = parsed.pathname.split('/').at(-1);
      assert.equal(parsed.pathname, '/api/v1/miniprogram/workbench/media/' + id);
      const variant = parsed.searchParams.get('variant') || 'original';
      if (readMedia) await readMedia(id, variant);
      return 'wxfile://' + id + '-' + variant;
    },
  });
  fixture.page.options.workbench_preview = '1';
  fixture.page.pageVisible = true;
  await fixture.page.loadContent();
  await tick();
  return { ...fixture, noteReads };
}

test('an unmounted protected gallery never passes header-dependent originals to native preview', async () => {
  const previews = [], toasts = [];
  const { page, gallery } = await openWorkbenchGalleryFixture({
    previewImage: value => previews.push(value), showToast: value => toasts.push(value.title),
  });
  page.selectComponent = () => null;
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  await tick();
  assert.deepEqual(previews, []);
  assert.equal(toasts.length, 1);
  assert.equal(gallery.opens.length, 0);
  assert.equal(page.data.contentReady, true);
});

test('reopening the same note ignores an earlier gallery media denial and keeps the new session readable', async () => {
  let denyOld;
  const { page, gallery, noteReads } = await openWorkbenchGalleryFixture({
    readMedia(id, variant) {
      if (id === workbenchGalleryIDs[1] && variant === 'original') {
        return new Promise((_, reject) => { denyOld = reject; });
      }
    },
  });
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  const first = gallery.opens[0];
  const lateDenial = assert.rejects(first.load(workbenchGalleryIDs[1], 'original'));
  first.onClose();
  await page.openImage(tapReaderImage(workbenchGalleryIDs[2]));
  const second = gallery.opens[1];
  const currentWhilePending = [first.isCurrent(), second.isCurrent()];
  denyOld(galleryFailure(403));
  await lateDenial;
  assert.deepEqual(currentWhilePending, [false, true]);
  assert.equal(second.isCurrent(), true);
  assert.equal(page.data.contentReady, true);
  assert.equal(gallery.closeCalls, 0);
  assert.deepEqual(noteReads, [fixedWorkbenchNote]);
  assert.equal(await second.load(workbenchGalleryIDs[2], 'original'), 'wxfile://' + workbenchGalleryIDs[2] + '-original');
});

for (const status of [404, 410]) test('one missing workbench file ' + status + ' leaves the verified note and other slides readable', async () => {
  const { page, gallery, noteReads } = await openWorkbenchGalleryFixture({
    readMedia(id) { if (id === workbenchGalleryIDs[1]) throw galleryFailure(status); },
  });
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  const session = gallery.opens[0];
  await assert.rejects(session.load(workbenchGalleryIDs[1], 'original'));
  assert.deepEqual(noteReads, [fixedWorkbenchNote, fixedWorkbenchNote]);
  assert.equal(page.data.content?.title, '合集里的三图笔记');
  assert.equal(page.data.contentReady, true);
  assert.equal(session.isCurrent(), true);
  assert.equal(gallery.closeCalls, 0);
  assert.equal(await session.load(workbenchGalleryIDs[2], 'preview'), 'wxfile://' + workbenchGalleryIDs[2] + '-preview');
});

test('a missing first workbench display image leaves later slides available after verifying the same note', async () => {
  const { page, gallery, noteReads } = await openWorkbenchGalleryFixture({
    readMedia(id, variant) { if (id === workbenchGalleryIDs[0] && variant === 'preview') throw galleryFailure(404); },
  });
  assert.deepEqual(noteReads, [fixedWorkbenchNote, fixedWorkbenchNote]);
  assert.equal(page.data.contentReady, true);
  assert.ok(page.data.mediaErrors[page.data.presentationView.media[0].errorKey]);
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  assert.equal(await gallery.opens[0].load(workbenchGalleryIDs[1], 'original'), 'wxfile://' + workbenchGalleryIDs[1] + '-original');
});

test('a workbench media 404 followed by fixed note revocation closes the gallery and clears the note', async () => {
  const { page, gallery, noteReads } = await openWorkbenchGalleryFixture({
    readMedia(id) { if (id === workbenchGalleryIDs[1]) throw galleryFailure(404); },
    rereadNote() { throw galleryFailure(403); },
  });
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  await assert.rejects(gallery.opens[0].load(workbenchGalleryIDs[1], 'original'));
  assert.deepEqual(noteReads, [fixedWorkbenchNote, fixedWorkbenchNote]);
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.equal(gallery.closeCalls, 1);
});

test('a fixed note recheck started by a closed gallery cannot clear a later gallery', async () => {
  let rejectRead;
  const { page, gallery } = await openWorkbenchGalleryFixture({
    readMedia(id) { if (id === workbenchGalleryIDs[1]) throw galleryFailure(404); },
    rereadNote() { return new Promise((_, reject) => { rejectRead = reject; }); },
  });
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  const first = gallery.opens[0];
  const lateCheck = assert.rejects(first.load(workbenchGalleryIDs[1], 'original'));
  await tick();
  assert.equal(typeof rejectRead, 'function');
  first.onClose();
  await page.openImage(tapReaderImage(workbenchGalleryIDs[2]));
  rejectRead(galleryFailure(403));
  await lateCheck;
  const next = gallery.opens[1];
  assert.equal(first.isCurrent(), false);
  assert.equal(next.isCurrent(), true);
  assert.equal(page.data.contentReady, true);
  assert.equal(gallery.closeCalls, 0);
});

for (const status of [401, 428]) test('workbench protected bytes ' + status + ' close the gallery and remove the previously visible reader', async () => {
  const { page, gallery } = await openWorkbenchGalleryFixture({
    readMedia(id) { if (id === workbenchGalleryIDs[1]) throw galleryFailure(status); },
  });
  const gates = [];
  page.requestContentReaderLogin = key => gates.push(JSON.parse(key));
  await page.openImage(tapReaderImage(workbenchGalleryIDs[1]));
  await assert.rejects(gallery.opens[0].load(workbenchGalleryIDs[1], 'original'));
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.equal(gallery.closeCalls, 1);
  assert.equal(gates.length, 1);
  assert.deepEqual(gates[0].slice(0, 2), ['content-0001', 1]);
});

test('published gallery requires an active reader session when requesting its image ticket', async () => {
  for (const statusCode of [401, 428, 503]) {
    const { page } = harness({
      confirmedAccess: true,
      signedMedia: { 'image-one': Object.assign(new Error('signing request failed'), { statusCode }) },
      firstContent: {
        title: '工作台已发布图文', body: '正文', presentation: 'gallery', requires_login: true,
        media: [{ media_id: 'image-one', kind: 'image', url: 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-one' }],
      },
    });
    await page.loadContent();
    await tick();
    assert.equal(page.data.contentReady, statusCode === 503);
    if (statusCode === 503) assert.equal(page.data.presentationView.media[0].reader_url, '');
  }
});

test('a protected cover does not leave the note visible when its authorization is revoked', async () => {
  const cover = { media_id: 'cover-one', url: 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/cover-one' };
  const { page } = harness({
    confirmedAccess: true,
    signedMedia: { 'cover-one': Object.assign(new Error('access revoked'), { statusCode: 403 }) },
    firstContent: { title: '仅封面的图文', body: '已撤回正文', presentation: 'article', requires_login: true, cover, media: [] },
  });
  await page.loadContent();
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
});

test('protected collection gallery checks its contextual image and clears content on access loss', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const source = origin + '/api/v1/miniprogram/tracking/project-collections/collection-one/versions/1/items/0/media/image-one';
  for (const statusCode of [401, 403, 404]) {
    let rejectImage;
    const repeatedPaths = [];
    const { page, signedMediaCalls } = harness({
      apiOrigin: origin,
      readPath: /^\/project-collections\/collection-one\/versions\/1\/items\/0\/content$/,
      repeatContentRead(path, method, _body, _credential, authenticated) {
        repeatedPaths.push(path);
        assert.equal(method, 'GET');
        assert.equal(authenticated, true);
        throw Object.assign(new Error('固定合集入口已失效'), { statusCode });
      },
      confirmedAccess: true,
      resolveMedia: (value, signed) => {
        assert.equal(value, source + '?variant=preview');
        assert.equal(signed, true);
        return new Promise((_, reject) => { rejectImage = reject; });
      },
      firstContent: {
        content_id: 'content-0001', version: 1, title: '授权图文', body: '仅授权用户可见', presentation: 'gallery', requires_login: true,
        media: [{ media_id: 'image-one', kind: 'image', url: source }],
      },
    });
    Object.assign(page.options, { collection_id: 'collection-one', collection_version: '1', item_position: '0' });
    await page.loadContent();
    assert.equal(page.data.contentReady, true);
    assert.deepEqual(signedMediaCalls, [], '合集素材请求必须保留合集入口');
    rejectImage(Object.assign(new Error('media access lost'), { statusCode }));
    await tick();
    if (statusCode === 404) assert.deepEqual(repeatedPaths, ['/project-collections/collection-one/versions/1/items/0/content']);
    assert.equal(page.data.contentReady, false, String(statusCode));
    assert.equal(page.data.presentationView, null);
  }
});

test('a collection gallery keeps the collection item route for the first preview, tapped original and swiped preview', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const ids = Array.from({ length: 9 }, (_, index) => 'image-' + (index + 1));
  const source = id => origin + '/api/v1/miniprogram/tracking/project-collections/collection-one/versions/1/items/0/media/' + id;
  const reads = [];
  const { page, gallery, signedMediaCalls } = harness({
    apiOrigin: origin,
    readPath: /^\/project-collections\//,
    confirmedAccess: true,
    storage: { token: 'reader-account' },
    resolveMedia: (value, signed) => {
      reads.push([value, signed]);
      return 'wxfile://' + value.split('/').at(-1).replace('?variant=preview', '-preview');
    },
    firstContent: {
      content_id: 'content-0001', version: 1, title: '合集九图', presentation: 'gallery', requires_login: true,
      media: ids.map(id => ({ media_id: id, kind: 'image', url: source(id) })),
    },
  });
  Object.assign(page.options, { collection_id: 'collection-one', collection_version: '1', item_position: '0' });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(reads, [[source('image-1') + '?variant=preview', true]], '首页预览走合集素材路径');

  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-5', tracking: false } }, type: 'tap' });
  const session = gallery.opens[0];
  assert.equal(session.images.length, 9);
  assert.equal(session.currentID, 'image-5');
  assert.equal(session.startOriginal, true, '保持合集入口原有查看原图体验');
  assert.equal(session.originalOnZoom, false, '合集不切换到直达分享的预览策略');
  assert.deepEqual(reads.length, 1, '打开时只保留已有预览');

  assert.equal(await session.load('image-5', 'original'), 'wxfile://image-5');
  assert.deepEqual(reads[1], [source('image-5'), true], '所点原图仍走合集素材路径');
  assert.equal(await session.load('image-6', 'preview'), 'wxfile://image-6-preview');
  assert.deepEqual(reads[2], [source('image-6') + '?variant=preview', true], '滑动预览仍走合集素材路径');
  assert.deepEqual(signedMediaCalls, [], '合集不得改用单笔记签名路由');
});

test('authorized management preview reads exact version without initializing tracking or share preheat', async () => {
  const { page, trackingCalls } = harness({ managedContent: { title: '历史固定版', body: '不可变正文', media: [] } });
  page.managementPreview = true;
  page.options = { management_preview: '1', content_id: 'content-0001', content_version: '1' };
  await page.loadContent();
  assert.equal(page.data.content.title, '历史固定版');
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(trackingCalls, { resolve: 0, refresh: 0, preheat: 0 });
  assert.equal(Object.keys(page.getFriendSharePayload()).length, 0);
});

test('workbench preview of a published video requires the signed management version before loading interactions', async () => {
  const workbenchPaths = [];
  const { page, trackingCalls } = harness({
    workbenchRequest: async path => {
      workbenchPaths.push(path);
      return { title:'已发布视频', presentation:'video', cover: { url:'https://example.test/video-cover.jpg' }, media:[{ kind:'video', media_id:'video-one', url:'https://example.test/video.mp4' }] };
    },
  });
  let interactions = 0;
  page.loadNoteInteractions = () => { interactions++; };
  page.options = { workbench_preview:'1', content_id:'content-0001', content_version:'1' };
  await page.loadContent();
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(workbenchPaths, ['/api/v1/miniprogram/workbench/contents/content-0001/versions/1']);
  assert.equal(page.data.workbenchPreview, true);
  assert.equal(page.data.presentationView.kind, 'video');
  assert.equal(interactions, 1);
  assert.equal(trackingCalls.refresh, 0, 'preview must not start analytics configuration');
  assert.match(page.getFriendSharePayload().path, /content_id=content-0001&content_version=1$/);
  assert.doesNotMatch(page.getFriendSharePayload().path, /workbench_preview/);
});

test('an untrusted workbench preview flag cannot fall back to the public reader after management access is denied', async () => {
  const denied = Object.assign(new Error('forbidden'), { statusCode: 403 });
  const { page, trackingCalls } = harness({
    firstContent: { title: '不应泄漏的公开接口正文', body: 'secret', media: [] },
    workbenchRequest: async () => { throw denied; },
  });
  page.options = { workbench_preview: '1', content_id: 'content-0001', content_version: '1' };
  await page.loadContent();
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.equal(page.data.error, '内容暂不可访问，可能已撤回或无权限。请重试。');
  assert.deepEqual(trackingCalls, { resolve: 0, refresh: 0, preheat: 0 });
});

test('published document loads its first page, appends pages on demand and remains shareable', async () => {
  const { page, shareMenus } = harness({
    firstContent: { content_id: 'content-0001', version: 1, type: 'document', title: '施工预算', body_format: 'document_v1', body: JSON.stringify({ schema: 1, media_id: 'private-original' }), media: [] },
    documentPreview: { title: '施工预算', total_pages: 2 },
  });
  page.pageVisible = true;
  await page.loadContent();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.isDocument, true);
  assert.equal(page.data.documentPages.length, 1);
  assert.equal(page.data.documentPages[0].page, 1);
  assert.equal(page.data.documentPages[0].local_path, 'wxfile://document-page-1.jpg');
  assert.equal(page.data.documentHasMore, true);
  assert.deepEqual(shareMenus, [], 'the tracking wrapper owns the native menu');
  assert.equal(page.getTimelineSharePayload().query, undefined);
  assert.match(page.getFriendSharePayload().path, /content_id=content-0001&content_version=1$/);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://document-page-1.jpg');
  await page.loadNextDocumentPage();
  assert.equal(page.data.documentPages[1].local_path, 'wxfile://document-page-2.jpg');
  assert.equal(page.data.documentHasMore, false);
});

test('a gallery waits for its persisted chat cover before idly prewarming timeline cover', async () => {
  const downloads = [];
  const { page } = harness({
    firstContent: { title: '九图笔记', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'image-one' }] }), media: [{ kind: 'image', media_id: 'image-one', url: 'https://example.test/original.jpg' }] },
    shareCover: request => downloads.push(request),
  });
  page.pageVisible = true;
  await page.loadContent();
  page.startGalleryShare();
  await tick();
  assert.equal(downloads.length, 1, '冷启只请求服务端 600×480 好友封面');
  assert.match(downloads[0].url, /format=chat-cover$/);
  assert.equal(page.getFriendSharePayload().imageUrl, 'https://example.test/original.jpg', '封面未就绪时保留同步原图回退');
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://chat-cover.jpg' });
  await tick();
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://chat-cover.jpg');
  assert.equal(downloads.length, 2, '好友封面就绪后才预热 600×600 朋友圈封面');
  assert.match(downloads[1].url, /format=timeline-cover$/);
});

test('the old video prepares its exact published frame before enabling sharing on a client without a decoder', async () => {
  const downloads = [];
  const { page, shareMenus } = harness({
    firstContent: { title:'历史视频', presentation:'video', media:[{ kind:'video', media_id:'video-one', url:'https://example.test/video.mp4' }] },
    shareCover: request => downloads.push(request),
    captureVideoFirstFrame: async () => { throw Error('the downloaded server frame takes precedence'); },
  });
  page.pageVisible = true;
  await page.loadContent();
  assert.equal(page.data.videoSharePreparing, true);
  assert.deepEqual(shareMenus, []);
  assert.equal(Object.keys(page.getFriendSharePayload()).length, 0);
  assert.match(downloads[0].url, /\/contents\/content-0001\/versions\/1\/share-cover\?format=chat-cover&defer=1$/);
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://video-chat.jpg' });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.videoSharePreparing, false);
  assert.deepEqual(shareMenus, [], 'a finished cover must not reveal an untracked menu');
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://video-chat.jpg');
  assert.match(downloads[1].url, /format=timeline-cover&defer=1$/);
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://video-moments.jpg' });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://video-moments.jpg');
});

test('a failed video frame remains retryable instead of enabling a branded card', async () => {
  const downloads = [];
  const { page, shareMenus } = harness({
    firstContent: { title:'历史视频', presentation:'video', media:[{ kind:'video', media_id:'video-one', url:'https://example.test/video.mp4' }] },
    shareCover: request => downloads.push(request),
  });
  page.pageVisible = true;
  await page.loadContent();
  downloads[0].fail({ errMsg: 'downloadFile:fail timeout' });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, true);
  assert.deepEqual(shareMenus, []);
  assert.equal(Object.keys(page.getFriendSharePayload()).length, 0);
  const retry = page.retryVideoShareCover();
  assert.equal(page.data.videoSharePreparing, true);
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://video-retry.jpg' });
  await retry;
  assert.equal(page.data.videoShareUnavailable, false);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://video-retry.jpg');
  downloads[2].fail({ errMsg: 'downloadFile:fail timeout' });
});

test('a reader can enlarge loaded pages after rotating the screen', async () => {
  const previews = [];
  const { page } = harness({
    firstContent: { content_id: 'content-0001', version: 1, type: 'document', title: '图纸', body_format: 'document_v1' },
    previewImage: options => previews.push(options),
  });
  page.pageVisible = true;
  await page.loadContent();
  page.onResize();
  assert.equal(page.data.presentationView.kind, 'document');
  const tap = { currentTarget: { dataset: { page: 1 } } };
  page.enlargeDocumentPage(tap);
  assert.equal(previews[0].current, 'wxfile://document-page-1.jpg');
  assert.deepEqual(Array.from(previews[0].urls), ['wxfile://document-page-1.jpg']);
  assert.equal(previews[0].showmenu, false);
  page.setData({ contentReady: false });
  page.enlargeDocumentPage(tap);
  assert.equal(previews.length, 1);
});

test('returning from fullscreen keeps the pages of the same verified version', async () => {
  const content = { content_id: 'content-0001', version: 1, type: 'document', title: '图纸', body_format: 'document_v1' };
  const { page, finish } = harness({ firstContent: content });
  await page.loadContent();
  await page.loadNextDocumentPage();
  const refresh = page.loadContent();
  await tick();
  finish(content);
  await refresh;
  assert.equal(page.data.documentPages.length, 2);
  assert.equal(page.data.documentHasMore, false);
});

test('switching cards clears old document pages and a revoked page download clears the reader', async () => {
  const forbidden = Object.assign(new Error('revoked'), { statusCode: 404 });
  const { page, shareMenus } = harness({
    firstContent: { content_id: 'content-0001', version: 1, type: 'document', title: '施工预算', body_format: 'document_v1', body: '{}', media: [] },
    documentDownloads: { 2: forbidden },
  });
  page.pageVisible = true;
  await page.loadContent();
  await page.loadNextDocumentPage();
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.content, null);
  assert.deepEqual(Array.from(page.data.documentPages), []);
  assert.deepEqual(shareMenus, []);
  page.setData({ isDocument: true, documentPages: [{ page: 8, local_path: 'old' }] });
  page.acceptExternalEntry({ content_id: 'content-0002', content_version: '2' });
  assert.equal(page.data.isDocument, false);
  assert.deepEqual(Array.from(page.data.documentPages), []);
});

test('article reader renders downloaded backgrounds and inline images around the native video', async () => {
  const background = 'https://example.test/background.jpg';
  const inlineImage = 'https://example.test/inline.jpg';
  const video = 'https://example.test/video.mp4';
  const previews = [];
  const { page } = harness({
    previewImage: options => previews.push(options),
    mediaPaths: { [background]: 'wxfile://downloaded-background', [inlineImage]: 'http://tmp/downloaded-image' },
    firstContent: {
      title: '原位图文',
      body_format: 'article_v2',
      body: JSON.stringify({
        schema: 1,
        layout_html: '<section data-background-media-id="background-one"><p>背景上的标题</p></section><jd-video data-media-id="video-one"></jd-video><img data-media-id="inline-image">',
        blocks: [{ kind: 'image', media_id: 'background-one' }, { kind: 'video', media_id: 'video-one' }, { kind: 'image', media_id: 'inline-image' }],
      }),
      media: [
        { media_id: 'background-one', kind: 'image', url: background },
        { media_id: 'video-one', kind: 'video', url: video },
        { media_id: 'inline-image', kind: 'image', url: inlineImage },
      ],
    },
  });
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  const [before, player, after] = page.data.articleBlocks;
  assert.match(before.html, /background-image:url.*wxfile:\/\/downloaded-background.*背景上的标题/);
  assert.equal(player.kind, 'video');
  assert.equal(player.url, '');
  await page.playContentVideo({currentTarget:{dataset:{domId:player.domId,playerKey:player.playerKey}}});
  assert.equal(page.data.articleBlocks[1].url,video);
  assert.equal(after.kind, 'image');
  assert.equal(after.media_id, 'inline-image');
  assert.equal(after.url, 'http://tmp/downloaded-image');
  await page.openImage({ currentTarget: { dataset: { mediaId: after.media_id, tracking: false } }, type: 'tap' });
  assert.equal(previews.length, 1);
  assert.equal(previews[0].current, 'http://tmp/downloaded-image');
  assert.deepEqual(Array.from(previews[0].urls), [previews[0].current]);
});

test('reader keeps gallery copy visible and defers protected media failure to the image request', async () => {
  const { page } = harness({
    failMedia: true,
    firstContent: { title: '乡墅日记', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [{ kind: 'paragraph', text: '保留整条文案' }, { kind: 'image', media_id: 'image-one' }] }), media: [{ media_id: 'image-one', kind: 'image', url: 'https://example.test/image.jpg' }] },
  });
  await page.loadContent();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.presentationView.bodyText, '保留整条文案');
  assert.equal(page.data.presentationView.media.length, 1);
  assert.equal(page.data.presentationView.media[0].reader_url, 'https://example.test/image.jpg');
  assert.equal(page.data.mediaErrors[page.data.presentationView.media[0].errorKey], undefined);
});

for (const invalidContent of [{}, { title: '空内容', body_format: 'unsupported', body: '不支持' }]) {
  test('reader rejects unusable content without rendering source or consultation shell: ' + JSON.stringify(invalidContent), async () => {
    const { page } = harness({ firstContent: invalidContent });
    await page.loadContent();
    assert.equal(page.data.contentReady, false);
    assert.equal(page.data.content, null);
    assert.match(page.data.error, /内容.*完整|内容.*支持/);
  });
}

test('reader keeps video copy when authenticated media fails and uses the authenticated cover as poster', async () => {
  const { page } = harness({
    failVideoMedia: true,
    firstContent: {
      title: '新中式别墅',
      body_format: 'article_v2',
      body: JSON.stringify({ schema: 1, presentation: 'video', video_layout: 'channels', share_copy: '分享文案', moments_copy: '朋友圈文案', blocks: [{ kind: 'paragraph', text: '视频介绍' }, { kind: 'video', media_id: 'video-one' }] }),
      cover: { media_id: 'cover-one', kind: 'image', url: 'https://example.test/cover.jpg' },
      media: [{ media_id: 'video-one', kind: 'video', url: 'https://example.test/video.mp4' }],
    },
  });
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.presentationView.bodyText, '视频介绍');
  assert.equal(page.data.presentationView.poster, 'https://example.test/cover.jpg');
  assert.equal(page.data.presentationView.nativePoster, 'https://example.test/cover.jpg');
  assert.equal(page.data.presentationView.shareCopy, '分享文案');
  assert.match(page.data.mediaErrors[page.data.presentationView.media[0].errorKey], /加载失败/);
});

test('reader creates a covered video after one tap, preserves it through pause or reflow, and restores the cover on error', () => {
  const { page, plays } = harness();
  page.setData({
    videoStarted: {},
    content: { title: '视频', body_format: 'article_v2', body: JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'video-one' }] }) },
    media: [{ media_id: 'video-one', kind: 'video', url: 'wxfile://video.mp4', width: 1920, height: 1080 }],
    presentationView: { kind: 'video', galleryIndex: 0, descriptionExpanded: false },
  });
  const target = { dataset: { domId: 'reader-media-0', playerKey: 'reader-player-0', tracking: false } };
  page.playContentVideo({ currentTarget: target });
  assert.equal(plays(), 1);
  assert.equal(page.data.videoStarted['reader-player-0'], true, '点击封面后先创建播放器');
  page.videoState({ type: 'play', currentTarget: target });
  assert.equal(page.data.videoStarted['reader-player-0'], true);
  page.videoState({ type: 'pause', currentTarget: target });
  page.rebuildPresentation(0);
  assert.equal(page.data.videoStarted['reader-player-0'], true, 'metadata/layout rebuild must preserve playback state');
  page.videoState({ type: 'error', currentTarget: { dataset: { ...target.dataset, errorKey: 'readerMedia0' } } });
  assert.equal(page.data.videoStarted['reader-player-0'], undefined, '播放失败后应退回可重试封面');
});

test('reader keeps verified content visible while foreground refresh is pending', async () => {
  const { page, finish } = harness();
  page.pageVisible = true;
  await page.loadContent();
  assert.equal(page.data.content.title, '已显示正文');
  assert.equal(page.data.contentReady, true);
  const pending = page.loadContent();
  await tick();
  assert.equal(page.data.loading, false, '刷新期间不切回整页加载态');
  assert.equal(page.data.content.title, '已显示正文');
  finish({ title: '新正文', body: '更新内容', media: [] });
  await pending;
  assert.equal(page.data.content.title, '新正文');
});

for (const response of [{ statusCode: 403 }, { statusCode: 200, code: 403 }]) test('reader removes verified inaccessible content: ' + JSON.stringify(response), async () => {
  const { page, fail } = harness();
  page.pageVisible = true;
  await page.loadContent();
  page.setData({ media: [{ media_id: 'old-media' }], articleBlocks: [{ key: 'old-block' }] });
  const pending = page.loadContent();
  await tick();
  const forbidden = Object.assign(new Error('forbidden'), response);
  fail(forbidden);
  await pending;
  assert.equal(page.data.content, null);
  assert.deepEqual(Array.from(page.data.media), []);
  assert.deepEqual(Array.from(page.data.articleBlocks), []);
  assert.equal(page.data.contentReady, false);
  assert.match(page.data.error, /不可访问/);
});

for (const [label, refreshError, message] of [
  ['network failure', Object.assign(new Error('offline'), { networkError: true }), /网络/],
  ['server failure', Object.assign(new Error('server unavailable'), { statusCode: 503 }), /稍后/],
  ['media download failure', Object.assign(new Error('media unavailable'), { code: 'MEDIA_DOWNLOAD_FAILED', networkError: true }), /素材/],
]) {
  test(`reader keeps verified content after a quiet refresh ${label}`, async () => {
    const { page, fail } = harness();
    page.pageVisible = true;
    await page.loadContent();
    page.setData({ media: [{ media_id: 'old-media' }], articleBlocks: [{ key: 'old-block' }] });
    const pending = page.loadContent();
    await tick();
    fail(refreshError);
    await pending;
    assert.equal(page.data.content.title, '已显示正文');
    assert.equal(page.data.contentReady, true);
    assert.equal(page.data.media[0].media_id, 'old-media');
    assert.equal(page.data.articleBlocks[0].key, 'old-block');
    assert.match(page.data.error, message);
  });
}

test('reader ignores an older refresh that completes after a newer successful refresh', async () => {
  const { page, finish } = harness();
  page.pageVisible = true;
  await page.loadContent();
  const older = page.loadContent();
  await tick();
  const newer = page.loadContent();
  await tick();
  finish({ title: '最新正文', body: 'new', media: [] }, 1);
  await newer;
  finish({ title: '迟到旧正文', body: 'old', media: [] }, 0);
  await older;
  assert.equal(page.data.content.title, '最新正文');
});

test('media account boundary failure clears non-gallery content instead of becoming a retry placeholder', async () => {
 const {page}=harness({mediaError:Object.assign(new Error('account changed'),{code:'MEDIA_IDENTITY_CHANGED'}),firstContent:{title:'旧账户内容',presentation:'article',body_format:'rich_text',body:'<p>正文</p>',media:[{media_id:'image-one',kind:'image',url:'https://example.test/image.jpg'}]}});
 await page.loadContent();
  await tick(); // Image hydration follows the first body render.
 assert.equal(page.data.contentReady,false);assert.equal(page.data.content,null);
});


test('video reader starts on first visit and tracks when the player enters or exits fullscreen', async () => {
  const { page, pauses } = harness({
    firstContent: { title: '竖屏视频', body_format: 'article_v2',
      body: JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'video-one' }] }),
      media: [{ media_id: 'video-one', kind: 'video', url: 'https://example.test/video.mp4', width: 1080, height: 1920 }] },
  });
  page.pageVisible = true;
  await page.loadContent();
  await tick();
  const video = page.data.presentationView.media[0];
  const currentTarget = { dataset: { domId: video.domId, playerKey: video.playerKey, errorKey: video.errorKey } };
  assert.equal(video.width, 400);
  assert.equal(video.fitMode, 'cover');
  assert.equal(page.data.videoStarted[video.playerKey], true);
  page.pageVisible = false;
  page.videoState({ type: 'play', currentTarget });
  assert.equal(pauses(), 1, 'a native autoplay event cannot play audio on a hidden page');
  page.videoFullscreen({ currentTarget, detail: { fullScreen: true } });
  assert.equal(page.fullscreenMedia, video.playerKey);
  page.videoFullscreen({ currentTarget, detail: { fullScreen: false } });
  assert.equal(page.fullscreenMedia, '');
});

for (const presentation of ['video', 'article']) test('verified '+presentation+' copy renders before analytics, cover and media tickets settle', async () => {
  const origin='https://api.jiadilingguang.com';
  const mediaURL=(id)=>origin+'/api/v1/miniprogram/tracking/media/'+id;
  let finishConfig;
  const pending=new Map();
  const video={media_id:'video-one',kind:'video',url:mediaURL('video-one')};
  const media=presentation==='video'?[video]:[video,{media_id:'late-image',kind:'image',url:mediaURL('late-image')}];
  const {page,signedMediaCalls}=harness({
    apiOrigin:origin, confirmedAccess:true, storage:{token:'reader-account'},
    refreshConfig:()=>new Promise(resolve=>{finishConfig=resolve;}),
    issueMediaTicket:id=>new Promise(resolve=>pending.set(id,resolve)),
    firstContent:{title:'先显示正文',body:'可立即阅读的文案',presentation,requires_login:true,cover:{media_id:'cover-one',url:mediaURL('cover-one')},media},
  });
  page.pageVisible=true;
  const load=page.loadContent();
  await tick();
  assert.equal(page.data.contentReady,true);
  assert.equal(page.data.content.title,'先显示正文');
  assert.equal(page.renderedMedia().find(asset=>asset.kind==='video').url,'');
  assert.ok(!signedMediaCalls.includes('video-one'),'受保护视频不在首屏申请播放地址');
  const inline=page.renderedMedia().find(asset=>asset.kind==='video');
  void page.playContentVideo({currentTarget:{dataset:{domId:inline.domId,playerKey:inline.playerKey}}});
  await tick();
  assert.ok(signedMediaCalls.includes('video-one'));
  pending.get('video-one')(origin+'/api/v1/shared-video/video-ticket?exp=9&sig=ticket');
  await tick();
  const ready=page.renderedMedia().find(asset=>asset.kind==='video');
  assert.match(ready.url,/\/shared-video\//);
  assert.equal(page.data.videoStarted[ready.playerKey],true);
  finishConfig({enabled:false});
  for (const [id,finish] of pending) if(id!=='video-one')finish(origin+'/api/v1/shared-image/'+id+'?exp=9&sig=ticket');
  await load;
});

for (const preview of ['workbench_preview', 'management_preview']) test(preview+' uses the authorized playback endpoint and rejects a bare protected source', async () => {
  const origin='https://api.jiadilingguang.com';
  const raw=origin+'/api/v1/miniprogram/tracking/media/video-one';
  const privateTicket=origin+'/api/v1/shared-video/workbench-ticket?exp=9&sig=ticket';
  const authorized=[];
  const {page,signedMediaCalls}=harness({
    apiOrigin:origin,
    managedContent:{title:'工作台视频',presentation:'video',body:'说明',media:[{media_id:'video-one',kind:'video',url:raw}]},
    async workbenchVideoPlayback(id){
      authorized.push(id);
      if(authorized.length===1)throw Object.assign(new Error('temporarily unavailable'),{statusCode:503});
      return {url:privateTicket};
    },
  });
  page.pageVisible=true;
  page.options[preview]='1';
  page.managementPreview=preview==='management_preview';
  await page.loadContent();
  assert.equal(page.data.contentReady,true);
  let video=page.mainVideo();
  assert.equal(video.url,'');
  const event={currentTarget:{dataset:{domId:video.domId,playerKey:video.playerKey}}};
  await page.playContentVideo(event);
  assert.equal(page.mainVideo().url,'');
  await page.playContentVideo(event);
  assert.equal(page.mainVideo().url,privateTicket);
  assert.deepEqual(signedMediaCalls,[]);
  assert.deepEqual(authorized,['video-one','video-one']);
});

test('an incoming protected video requests its prepared image before optional share work and playback', async () => {
  const origin = 'https://api.jiadilingguang.com', downloads = [], optional = [];
  const {page, signedMediaCalls, plays} = harness({
    confirmedAccess:true, storage:{token:'reader-account'}, apiOrigin:origin,
    readVideoPoster: request => downloads.push(request),
    shareCover: () => assert.fail('reader must not invoke the old cold video cover'),
    signedMedia: {'video-one':origin+'/api/v1/shared-video/video-ticket?exp=9&sig=ticket'},
    firstContent:{content_id:'content-0001',version:1,title:'收件视频',presentation:'video',body:'先看这句',requires_login:true,reader_poster_video_id:'video-one',reader_poster_prebuilt:true,
      media:[{kind:'video',media_id:'video-one',url:origin+'/api/v1/miniprogram/tracking/media/video-one'}]},
    workbenchContext: async () => { optional.push('poster'); return {}; },
    loadNoteInteractions: async () => { optional.push('comments'); },
  });
  page.pageVisible=true; page.options.st='original_share'; page.players={};
  await page.loadContent(); await tick();
  assert.deepEqual(signedMediaCalls,['video-one']);
  assert.equal(page.data.contentReady,true);
  assert.equal(plays(),0);
  assert.deepEqual(optional,[]);
  assert.equal(downloads.length,1);
  assert.match(downloads[0].url,/\/reader-poster\?exp=9&sig=ticket&prebuilt=1$/);
  downloads[0].success({statusCode:204}); await tick();
  assert.deepEqual(optional,['poster','comments']);
  assert.equal(page.data.contentReady,true);
  assert.equal(page.data.videoShareUnavailable,false,'a missing frame must not block a permitted generic card');
  assert.ok(page.getFriendSharePayload().imageUrl);
  const primary=page.mainVideo();
  await page.playContentVideo({currentTarget:{dataset:{domId:primary.domId,playerKey:primary.playerKey}}});
  assert.equal(plays(),1);
  assert.deepEqual(signedMediaCalls,['video-one','video-one']);
});

for(const outcome of ['first image','preview timeout','hide']) test('an incoming gallery schedules optional work after '+outcome,async()=>{
  const origin='https://api.jiadilingguang.com', optional=[], timers=new Map();
  let timerID=0;
  const {page,signedMediaCalls}=harness({
    confirmedAccess:true, storage:{token:'reader-account'}, apiOrigin:origin,
    signedMedia:{'image-one':origin+'/api/v1/shared-image/image-ticket?exp=9&sig=ticket'},
    firstContent:{title:'收件图文',presentation:'gallery',body:'先看文字',requires_login:true,
      media:[{kind:'image',media_id:'image-one',url:origin+'/api/v1/miniprogram/tracking/media/image-one'}]},
    workbenchContext:async()=>{optional.push('poster');return {};}, loadNoteInteractions:async()=>{optional.push('comments');},
    setTimeout:(fn,ms)=>{timers.set(++timerID,{fn,ms});return timerID;}, clearTimeout:id=>timers.delete(id),
    shareCover: request=>request.fail({errMsg:'downloadFile:fail timeout'}),
  });
  page.pageVisible=true;page.options.st='original_share';
  await page.loadContent();await tick();
  assert.equal(page.data.contentReady,true);assert.deepEqual(signedMediaCalls,['image-one']);
  assert.deepEqual(optional,[]);
  assert.equal(timers.size,1);
  if(outcome==='hide') page.onHide();
  else if(outcome==='preview timeout') {
    const {fn,ms}=[...timers.values()][0];assert.ok(ms>0&&ms<=1500);fn();
  } else {
    page.onContentVideoMetadata({type:'load',detail:{},currentTarget:{dataset:{mediaId:'image-one',tracking:false}}});
  }
  await tick();
  assert.deepEqual(optional,outcome==='hide'?[]:['poster','comments']);
  assert.equal(timers.size,0);
});

test('opening a coverless video never downloads a local share frame on failed server lookup', async () => {
  const downloads=[];
  let captures=0;
  const {page}=harness({
    shareCover:request=>downloads.push(request),
    captureVideoFirstFrame:async()=>{captures++;return '';},
    firstContent:{title:'历史视频',presentation:'video',media:[{kind:'video',media_id:'video-one',url:'https://example.test/video.mp4'}]},
  });
  page.pageVisible=true;
  await page.loadContent();
  await tick();
  downloads[0].fail({errMsg:'downloadFile:fail timeout'});
  await tick();
  assert.equal(captures,0);
  assert.equal(page.data.videoShareUnavailable,true);
});

test('a mixed article keeps its three image slots and authorizes the selected original only after the tap', async () => {
  const origin='https://api.jiadilingguang.com';
  const raw=id=>origin+'/api/v1/miniprogram/tracking/media/'+id;
  const downloads=[],previews=[],tickets=[];
  const {page,gallery,pagePauses}=harness({
    apiOrigin:origin, confirmedAccess:true, storage:{token:'reader-account'},
    shareCover:request=>downloads.push(request),
    previewImage:preview=>previews.push(preview),
    issueMediaTicket:async id=>{
      tickets.push(id);
      return origin+'/api/v1/shared-image/'+id+'?exp=9&sig=ticket'+tickets.length;
    },
    firstContent:{title:'图文视频',body:'先阅读正文',presentation:'article',requires_login:true,
      cover:{media_id:'cover-one',url:raw('cover-one')},
      media:[{media_id:'video-one',kind:'video',url:raw('video-one')},...['first-image','second-image','third-image'].map(media_id=>({media_id,kind:'image',url:raw(media_id)}))]},
  });
  page.pageVisible=true;
  await page.loadContent();
  await tick();
  const image=page.renderedMedia().find(asset=>asset.media_id==='first-image');
  assert.match(image.url,/variant=preview/);
  assert.equal(downloads.length,2,'one chat and one timeline cover may be in flight');
  const pausesBefore=pagePauses();
  await page.openImage({type:'tap',currentTarget:{dataset:{mediaId:'first-image'}}});
  const session=gallery.opens[0];
  assert.deepEqual(Array.from(session.images, item=>item.id),['first-image','second-image','third-image'],'视频不进入图片槽位');
  assert.equal(session.currentID,'first-image');
  assert.equal(session.startOriginal,true);
  assert.equal(tickets.filter(id=>id==='first-image').length,1,'点击前没有获取原图');
  const original=await session.load('first-image','original');
  assert.match(original,/\/shared-image\/first-image\?exp=9&sig=ticket\d+$/);
  assert.equal(tickets.filter(id=>id==='first-image').length,2,'点击后只补所点原图');
  assert.equal(previews.length,0);
  assert.ok(pagePauses()>pausesBefore,'打开共享图集暂停正文视频');
});

for(const statusCode of [401,403])test('a video playback ticket denial clears a previously verified protected note '+statusCode,async()=>{
  const origin='https://api.jiadilingguang.com';
  const {page}=harness({
    apiOrigin:origin, confirmedAccess:true, storage:{token:'reader-account'},
    signedMedia:{'video-one':Object.assign(new Error('denied'),{statusCode})},
    firstContent:{title:'受保护视频',body:'说明',presentation:'video',requires_login:true,media:[{media_id:'video-one',kind:'video',url:origin+'/api/v1/miniprogram/tracking/media/video-one'}]},
  });
  page.pageVisible=true;
  await page.loadContent();
  const primary=page.mainVideo();
  await page.playContentVideo({currentTarget:{dataset:{domId:primary.domId,playerKey:primary.playerKey}}});
  assert.equal(page.data.contentReady,false);
  assert.equal(page.data.presentationView,null);
});

test('an account change or hide while a ticket is pending never installs it in the video player',async()=>{
  const origin='https://api.jiadilingguang.com';
  const storage={token:'reader-account'};
  let finishTicket;
  const {page,plays}=harness({
    apiOrigin:origin, confirmedAccess:true, storage,
    issueMediaTicket:()=>new Promise(resolve=>{finishTicket=resolve;}),
    firstContent:{title:'受保护视频',body:'说明',presentation:'video',requires_login:true,media:[{media_id:'video-one',kind:'video',url:origin+'/api/v1/miniprogram/tracking/media/video-one'}]},
  });
  page.pageVisible=true;
  await page.loadContent();
  const primary=page.mainVideo();
  const playing=page.playContentVideo({currentTarget:{dataset:{domId:primary.domId,playerKey:primary.playerKey}}});
  await tick();
  page.pageVisible=false;
  storage.token='different-account';
  finishTicket(origin+'/api/v1/shared-video/old-ticket');
  await playing;
  await tick();
  assert.equal(page.mainVideo().url,'');
  assert.equal(plays(),0);
});

test('a collection-protected video downloads only after a tap through its exact scoped URL',async()=>{
  const origin='https://api.jiadilingguang.com';
  const source=origin+'/api/v1/miniprogram/tracking/project-collections/collection-one/versions/1/items/0/media/video-one';
  const reads=[];
  const {page,signedMediaCalls}=harness({
    apiOrigin:origin, confirmedAccess:true, storage:{token:'reader-account'}, readPath:/^\/project-collections\//,
    resolveMedia:(value,signed)=>{reads.push([value,signed]);return 'wxfile://authorized-video.mp4';},
    firstContent:{content_id:'content-0001',version:1,title:'合集授权视频',body:'说明',presentation:'video',requires_login:true,media:[{media_id:'video-one',kind:'video',url:source}]},
  });
  Object.assign(page.options,{collection_id:'collection-one',collection_version:'1',item_position:'0'});
  page.pageVisible=true;
  await page.loadContent();
  assert.deepEqual(reads,[]);
  const video=page.mainVideo();
  await page.playContentVideo({currentTarget:{dataset:{domId:video.domId,playerKey:video.playerKey}}});
  assert.deepEqual(reads,[[source,true]]);
  assert.deepEqual(signedMediaCalls,[]);
  assert.equal(page.mainVideo().url,'wxfile://authorized-video.mp4');
});


test('video follow uses its verified author ID and ignores responses from an old account', async () => {
  const calls = [], navigation = [];
  const storage = { token: 'account-a', userInfo: { id: 101 } };
  const { page } = harness({
    storage,
    navigateTo: value => navigation.push(value.url),
    workbenchRequest(path, method = 'GET') {
      if (path.endsWith('/context')) return Promise.resolve({ can_manage: false });
      return new Promise(resolve => calls.push({ path, method, resolve }));
    },
    firstContent: { title: '别墅视频', body_format: 'article_v2',
      author: { display_name: '设计师', designer_user_id: '9' },
      body: JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'video-one' }] }),
      media: [{ media_id: 'video-one', kind: 'video', url: 'https://example.test/video.mp4' }] },
  });
  page.pageVisible = true;
  await page.loadContent();
  assert.equal(page.data.videoCanFollow, true);
  assert.equal(calls[0].path, '/api/v1/miniprogram/user/designers/9/follow');
  assert.equal(calls[0].method, 'GET');
  calls[0].resolve({ followed: false });
  await tick();
  page.toggleVideoAuthorFollow();
  assert.equal(calls[1].method, 'POST');
  storage.token = 'account-b';
  calls[1].resolve({ followed: true });
  await tick();
  assert.equal(page.data.videoFollowed, false);
  storage.token = '';
  page.refreshVideoAuthorFollow(page.loadSequence);
  page.toggleVideoAuthorFollow();
  assert.deepEqual(navigation, ['/pages/login/login']);
});

test('team note uses the native gallery with signed local previews and no customer actions', async () => {
  const calls = [];
  const entry = { team_root_id: 'collection-root', team_folder_id: 'folder-child', content_id: 'content-team', content_version: '0' };
  const { page, shareMenus, trackingCalls } = harness({
    teamApi: {
      async readTeamCollectionContent(...args) {
        calls.push(['content', ...args]);
        return {
          content_id: 'content-team', version: 0, title: '团队图文', presentation: 'gallery', body: '团队正文', requires_login: true,
          media: [{ media_id: 'media-team', kind: 'image', url: '/workbench/protected/media-team', width: 800, height: 600 }],
        };
      },
      async downloadTeamCollectionMedia(...args) {
        calls.push(['media', ...args.slice(0, 6)]);
        return 'wxfile://team-image.jpg';
      },
    },
  });
  page.onLoad(entry);
  page.onShow();
  await tick();
  assert.equal(page.data.presentationView?.kind, 'gallery');
  assert.equal(page.data.presentationView.bodyText, '团队正文');
  assert.equal(page.data.presentationView.media[0].url, 'wxfile://team-image.jpg');
  assert.equal(page.data.managementPreview, true);
  assert.deepEqual(calls, [
    ['content', 'collection-root', 'folder-child', 'content-team', 0],
    ['media', 'collection-root', 'folder-child', 'content-team', 0, 'media-team', 'preview'],
  ]);
  assert.equal(trackingCalls.refresh, 0);
  assert.equal(trackingCalls.resolve, 0);
  assert.deepEqual(shareMenus, [[]]);
  assert.equal(Object.keys(page.getFriendSharePayload()).length, 0);
});

test('team video gets a signed poster and waits for a tap before downloading the video', async () => {
  const calls = [], removed = [];
  const { page, plays } = harness({
    teamApi: {
      removeTempFile(path) { removed.push(path); },
      async readTeamCollectionContent(...args) {
        calls.push(['content', ...args]);
        return {
          content_id: 'content-team', version: 2, title: '团队视频', presentation: 'video', body: '视频正文', requires_login: true,
          media: [{ media_id: 'video-team', kind: 'video', url: '/workbench/protected/video-team', width: 720, height: 1280 }],
        };
      },
      async downloadTeamCollectionCover(...args) {
        calls.push(['cover', ...args.slice(0, 4)]);
        return 'wxfile://team-cover.jpg';
      },
      async downloadTeamCollectionMedia(...args) {
        calls.push(['media', ...args.slice(0, 6)]);
        return 'wxfile://team-video.mp4';
      },
    },
  });
  page.onLoad({ team_root_id: 'collection-root', team_folder_id: 'folder-child', content_id: 'content-team', content_version: '2' });
  page.onShow();
  await tick();
  assert.equal(page.data.presentationView?.kind, 'video');
  assert.equal(page.data.presentationView.poster, 'wxfile://team-cover.jpg');
  assert.equal(calls.some(call => call[0] === 'media'), false);
  await page.loadReaderVideo(page.data.presentationView.media[0]);
  assert.equal(page.data.presentationView.media[0].url, 'wxfile://team-video.mp4');
  assert.equal(plays(), 1);
  assert.deepEqual(calls.at(-1), ['media', 'collection-root', 'folder-child', 'content-team', 2, 'video-team', 'original']);
  const asset = page.data.presentationView.media[0];
  page.videoState({ type: 'error', currentTarget: { dataset: {
    mediaId: asset.media_id, playerKey: asset.playerKey, errorKey: asset.errorKey, tracking: false,
  } } });
  await page.loadReaderVideo(page.data.presentationView.media[0]);
  assert.equal(calls.filter(call => call[0] === 'media').length, 2);
  assert.deepEqual(removed, ['wxfile://team-video.mp4']);
});

test('team article renders native text and downloads the first image in body order', async () => {
  const calls = [];
  const first = 'image-first', second = 'image-second';
  const entry = { team_root_id: 'collection-root', team_folder_id: 'folder-child', content_id: 'content-team', content_version: '1' };
  const { page } = harness({
    teamApi: {
      async readTeamCollectionContent() {
        return {
          content_id: 'content-team', version: 1, title: '团队文章', type: 'article', presentation: 'article',
          body_format: 'article_v2', requires_login: true,
          body: JSON.stringify({ schema: 1, presentation: 'article', blocks: [
            { kind: 'paragraph', text: '首段正文' }, { kind: 'image', media_id: first },
            { kind: 'paragraph', text: '第二段正文' }, { kind: 'image', media_id: second },
          ] }),
          media: [second, first].map(media_id => ({ media_id, kind: 'image', url: '/team/media/' + media_id, width: 800, height: 600 })),
        };
      },
      async downloadTeamCollectionMedia(_root, _folder, _id, _version, mediaID) {
        calls.push(mediaID);
        return 'wxfile://' + mediaID;
      },
    },
  });
  page.onLoad(entry);
  page.onShow();
  await tick();
  assert.equal(page.data.presentationView?.kind, 'article');
  assert.equal(page.data.articleBlocks[0].text, '首段正文');
  assert.deepEqual(calls, [first]);
  page.onPageScroll({ scrollTop: 70 });
  await tick();
  assert.deepEqual(calls, [first, second]);
  assert.deepEqual(Array.from(page.data.presentationView.media, media => media.url), ['wxfile://image-first', 'wxfile://image-second']);
});

test('a direct authenticated gallery uses just the chosen lightweight photo and preserves manual originals',async()=>{
  const origin='https://api.jiadilingguang.com',raw=id=>origin+'/api/v1/miniprogram/tracking/media/'+id;
  const {page,signedMediaCalls}=harness({
    confirmedAccess:true,storage:{token:'reader-account'},apiOrigin:origin,
    issueMediaTicket:async id=>origin+'/api/v1/shared-image/'+id+'?exp=9&sig=ticket',
    firstContent:{title:'工作台照片',presentation:'gallery',body:'可先阅读',requires_login:true,reader_preview_media_id:'image-one',
      media:['image-one','image-two'].map(media_id=>({kind:'image',media_id,url:raw(media_id)}))},
    shareCover:request=>request.fail({errMsg:'no share cover'}),
  });
  page.pageVisible=true; page.options.st='old-card-token';
  await page.loadContent();await tick();
  assert.equal(page.data.contentReady,true);
  assert.deepEqual(signedMediaCalls,['image-one']);
  assert.match(page.renderedMedia()[0].reader_url,/\/reader-preview\?exp=9&sig=ticket$/);
  assert.equal(page.renderedMedia()[1].reader_url,'');
  const original=await page.loadSharedGalleryImage('image-one','original',page.galleryImageSlots(),()=>true);
  assert.doesNotMatch(original,/variant=/);
  page.onContentGalleryChange({type:'change',detail:{current:1},currentTarget:{dataset:{tracking:false}}});
  await tick();
  assert.match(page.renderedMedia()[1].reader_url,/variant=preview$/);
});

test('direct text renders before the declared first image ticket with no new credentials', async () => {
  const origin='https://api.jiadilingguang.com',raw=id=>origin+'/api/v1/miniprogram/tracking/media/'+id;
  let finish;
  const {page,signedMediaCalls}=harness({
    confirmedAccess:true,storage:{token:'reader-account'},apiOrigin:origin,
    issueMediaTicket:id=>new Promise(resolve=>{finish=()=>resolve(origin+'/api/v1/shared-image/'+id+'?exp=9&sig=ticket');}),
    firstContent:{title:'设计说明',presentation:'article',body:'标题和正文立即可读',requires_login:true,reader_preview_media_id:'image-one',media:[{media_id:'image-one',kind:'image',url:raw('image-one')}]},
    shareCover:request=>request.fail({errMsg:'no share cover'}),
  });
  page.pageVisible=true;
  const load=page.loadContent();
  await tick();
  assert.equal(page.data.contentReady,true,'content must not wait for the image ticket');
  assert.deepEqual(signedMediaCalls,['image-one']);
  finish();
  await load;await tick();
  assert.match(page.renderedMedia().find(item=>item.kind==='image').url,/\/reader-preview\?exp=9&sig=ticket$/);
});

test('the prepared poster uses a private derivative, and explicit playback uses a new Range ticket',async()=>{
  const origin='https://api.jiadilingguang.com',downloads=[];
  let signed=0;
  const ticket=n=>origin+'/api/v1/shared-video/video-ticket-'+n+'?exp=9&sig=ticket';
  const {page,signedMediaCalls,plays}=harness({
    confirmedAccess:true,storage:{token:'reader-account'},apiOrigin:origin,
    issueMediaTicket:()=>ticket(++signed),
    firstContent:{content_id:'content-0001',version:1,title:'视频海报',presentation:'video',body:'正文',requires_login:true,reader_poster_video_id:'video-one',reader_poster_prebuilt:true,media:[{kind:'video',media_id:'video-one',url:origin+'/api/v1/miniprogram/tracking/media/video-one'}]},
    readVideoPoster:request=>{downloads.push(request.url);request.success({statusCode:200,tempFilePath:'wxfile://reader-variant.jpg'});},
    shareCover:()=>assert.fail('does not regenerate from the unplayed source'),
  });
  page.pageVisible=true;page.options.st='older-card-token';
  await page.loadContent();await tick();
  assert.equal(page.mainVideo().url,'');
  assert.equal(page.data.presentationView.poster,'wxfile://reader-variant.jpg');
  assert.equal(page.data.presentationView.nativePoster,'','no native poster request before the user taps');
  assert.equal(plays(),0);
  assert.deepEqual(downloads,[ticket(1).replace('?','/reader-poster?')+'&prebuilt=1']);
  const primary=page.mainVideo();
  await page.playContentVideo({currentTarget:{dataset:{domId:primary.domId,playerKey:primary.playerKey}}});
  assert.equal(page.mainVideo().url,ticket(2));
  assert.equal(plays(),1);
  assert.deepEqual(signedMediaCalls,['video-one','video-one']);
});

test('gallery follow and video sheet use verified note data and keep playback in place', async () => {
  const {page,gallery} = harness({storage:{userInfo:{id:2}},firstContent:{
    presentation:'gallery',title:'庭院',body:'正文',author:{display_name:'设计师',designer_user_id:'99'},
    media:[{kind:'image',media_id:'garden-one',url:'https://example.test/cover.jpg',width:1600,height:1000}],
  }});
  page.pageVisible=true;
  await page.loadContent();
  assert.equal(page.data.videoCanFollow,true);
  assert.equal(page.data.noteNav.right >= 90,true);
  const original = {kind:'video',media:[{domId:'reader-media-0'}],descriptionExpanded:true};
  page.data.presentationView=original;
  page.data.videoStarted={clip:true};
  page.scrollToNoteComments();
  assert.equal(page.data.videoCommentsOpen,true);
  assert.equal(page.data.presentationView,original);
  assert.equal(page.data.videoStarted.clip,true);
  page.noteSheetTouchStart({touches:[{clientY:112}]});
  page.noteSheetTouchEnd({changedTouches:[{clientY:184}]});
  assert.equal(page.data.videoCommentsOpen,false);
  assert.equal(page.data.presentationView.descriptionExpanded,true);
  assert.equal(page.data.videoStarted.clip,true);
  assert.equal(gallery.opens.length,0);
});

function ninePhotoReader(options = {}) {
  const origin = 'https://api.jiadilingguang.com';
  const media = Array.from({length: 9}, (_, i) => ({
    media_id: 'image-00' + i, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/image-00' + i,
  }));
  const reader = harness({
    apiOrigin: origin, confirmedAccess: true, storage: { token: 'current' },
    issueMediaTicket: id => origin + '/api/v1/shared-image/' + id + '?exp=9&sig=test',
    firstContent: {title: '九图', body: '说明', presentation: 'gallery', media, requires_login: !!options.protected},
    ...options,
  });
  const {page} = reader;
  page.pageVisible = true;
  page.galleryLoaded = new Set();
  const swipe = (current, source = 'touch') => page.onContentGalleryChange({type:'change', detail:{current,source},currentTarget:{dataset:{tracking:false}}});
  const loaded = index => page.onContentVideoMetadata({type:'load', detail:{width:1800,height:1000}, currentTarget:{dataset:{galleryIndex:index, mediaId:media[index].media_id,tracking:true}}});
  return {...reader, swipe, loaded};
}

test('九图快滑只传索引、圆点和当前图，加载及旧回写不能移动画框', async () => {
  const {page, swipe, loaded} = ninePhotoReader();
  await page.loadContent();
  const view = page.data.presentationView, height = view.galleryHeight;
  const calls = [], original = page.setData;
  page.setData = function (data, done) { calls.push(data); original.call(this, data, done); };
  loaded(0);
  for (const index of [4,5,6,5,4,3]) {
    swipe(index);
    loaded(index);
    assert.equal(page.data.presentationView.galleryIndex,index);
    assert.ok(page.data.presentationView.galleryDots.includes(index));
    assert.equal(page.data.presentationView.galleryHeight,height);
  }
  swipe(0, '');
  swipe(99);
  assert.equal(page.data.presentationView.galleryIndex,3);
  assert.equal(calls.filter(patch => patch.media || patch.presentationView || patch.articleBlocks).length,0);
  assert.equal(page.data.presentationView.media,view.media);
});

test('首图就绪后才铺左右获准预览，邻图加载不计阅读，迟到网络结果不改变当前页',async()=>{
  const checks = [];
  const {page, swipe, loaded} = ninePhotoReader({getNetworkType: ({success}) => checks.push(success)});
  await page.loadContent();
  const available = () => page.renderedMedia().flatMap((photo,i)=>photo.reader_url ? [i] : []);
  assert.deepEqual(available(), [0]);
  const views = [];
  page.recordGalleryView = () => views.push(page.data.presentationView.galleryIndex);
  loaded(0);
  swipe(4);
  loaded(4);
  checks[0]({networkType:'wifi'});
  assert.deepEqual(available(),[0,4]);
  checks[1]({networkType:'wifi'});
  assert.deepEqual(available(),[0,3,4,5]);
  loaded(3); loaded(5);
  assert.deepEqual(views,[0,4]);
  assert.equal(checks.length,2);
  swipe(5);
  checks[2]({networkType:'wifi'});
  assert.match(page.renderedMedia()[6].reader_url,/variant=preview$/);
});

test('弱网、已离页和未签名邻图都不发起预取',async()=>{
  for (const mode of ['weak', 'offline', 'hidden', 'protected']) {
    const checks = [];
    const {page,loaded,signedMediaCalls} = ninePhotoReader({protected: mode === 'protected', getNetworkType: ({success}) => checks.push(success)});
    await page.loadContent();
    await tick();
    loaded(0);
    if (mode === 'hidden') page.pageVisible = false;
    checks.forEach(done => done({networkType:mode==='offline'?'none':'wifi',weakNet:mode==='weak'}));
    await tick();
    assert.equal(page.renderedMedia()[1].reader_url,'');
    assert.deepEqual(signedMediaCalls,mode==='protected'?['image-000']:[]);
  }
});

test('受限图片快速翻回时复用同一请求，迟到回包仅更新相应图片，不能重建当前页',async()=>{
  const pending = new Map();
  const {page,swipe,signedMediaCalls} = ninePhotoReader({protected:true, issueMediaTicket:id=>new Promise(resolve=>pending.set(id,resolve))});
  await page.loadContent();
  const view = page.data.presentationView;
  swipe(1); swipe(2); swipe(1);
  assert.deepEqual(signedMediaCalls,['image-000','image-001','image-002']);
  for (const id of ['image-001','image-000','image-002']) pending.get(id)('https://api.jiadilingguang.com/api/v1/shared-image/'+id+'?exp=9&sig=test');
  await tick();
  assert.equal(page.data.presentationView,view);
  assert.equal(view.galleryIndex,1);
  assert.match(view.media[1].reader_url,/image-001.*variant=preview/);
});

for (const team of [false, true]) test((team ? 'team' : 'published') + ' collection grants a scoped video ticket on tap, never falls back on denial', async () => {
  const origin = 'https://api.jiadilingguang.com', calls = [];
  const content = {content_id:'content-0001',version:1,title:'授权视频',body:'说明',presentation:'video',requires_login:true,collection_video_playback:true,
    media:[{media_id:'video-one',kind:'video',url:origin+'/api/v1/miniprogram/tracking/project-collections/collection-one/versions/1/items/0/media/video-one'}]};
  let denies = false, original = 0;
  const issue = async (...args) => {
    calls.push(args);
    if (denies) throw Object.assign(new Error('撤回'), {statusCode:403});
    return {url:'/api/v1/shared-video/current-ticket?exp=9&sig=fixture'};
  };
  const {page,plays,signedMediaCalls} = harness({
    apiOrigin:origin,confirmedAccess:true,storage:{token:'reader-account'},readPath:/^\/project-collections\//,firstContent:content,
    resolveMedia(){original++;},issueCollectionTicket:issue,
    teamApi:{readTeamCollectionContent:async()=>content,downloadTeamCollectionCover:async()=>'wxfile://team-cover.jpg',
      getTeamCollectionVideoPlayback:issue,downloadTeamCollectionMedia(){original++;},removeTempFile(){}},
  });
  if (team) {
    page.onLoad({team_root_id:'collection-one',team_folder_id:'folder-one',content_id:'content-0001',content_version:'1'});
    page.onShow(); await tick();
  } else {
    Object.assign(page.options,{collection_id:'collection-one',collection_version:'1',item_position:'0'});
    page.pageVisible=true; await page.loadContent();
  }
  assert.equal(calls.length,0);
  const media=page.mainVideo(), event={currentTarget:{dataset:{domId:media.domId,playerKey:media.playerKey}}};
  await page.playContentVideo(event);
  assert.equal(plays(),1);
  assert.equal(page.mainVideo().url,origin+'/api/v1/shared-video/current-ticket?exp=9&sig=fixture');
  if (team) assert.deepEqual(calls[0],['collection-one','folder-one','content-0001',1,'video-one']);
  else {
    assert.equal(calls[0][0],'/project-collections/collection-one/versions/1/items/0/media/video-one/playback');
    assert.equal(calls[0][1],'POST');
    assert.equal(calls[0][4],true);
  }
  const data={source:page.mainVideo().url,mediaId:media.media_id,playerKey:media.playerKey,errorKey:media.errorKey,tracking:false};
  page.videoState({type:'play',currentTarget:{dataset:data}});
  assert.equal(page.data.videoFrameReady,false);
  page.videoProgress({detail:{currentTime:0},currentTarget:{dataset:data}});
  page.videoProgress({detail:{currentTime:0.5},currentTarget:{dataset:{...data,source:'stale'}}});
  assert.equal(page.data.videoFrameReady,false);
  page.videoProgress({detail:{currentTime:0.2},currentTarget:{dataset:data}});
  assert.equal(page.data.videoFrameReady,true);
  page.videoState({type:'error',currentTarget:{dataset:data}});
  assert.equal(page.data.videoFrameReady,false);
  denies=true;
  await page.playContentVideo(event);
  assert.equal(page.data.contentReady,false);
  assert.equal(plays(),1);
  assert.equal(calls.length,2);
  assert.equal(original,0);
  assert.deepEqual(signedMediaCalls,[]);
});

test('切账号发生在播放器挂载回调之前，不把上一账号的短时地址交给播放器', async () => {
  const storage={token:'first'};
  const {page,plays}=harness({storage});
  page.pageVisible=true;
  page.readerRenderedAccount=storage.token;
  page.loadSequence=1;
  page.data.content={requires_login:true};
  page.data.contentReady=true;
  let complete;
  const setData=page.setData.bind(page);
  page.setData=(patch,done)=>{setData(patch);if(patch.videoStarted&&done)complete=done;};
  page.startReaderPlayer('reader-media-0','reader-player-0');
  storage.token='next';
  complete();
  assert.equal(plays(),0);
  assert.equal(page.data.contentReady,false);
});

test('ordinary article renders before the last image and tracking configuration resolve',async()=>{
  let finishImage,finishConfig;
  const {page}=harness({
    firstContent:{title:'正文先显示',presentation:'article',body:'阅读正文',media:[{kind:'image',media_id:'last',url:'https://example.test/nine.jpg'}]},
    resolveMedia:()=>new Promise(resolve=>{finishImage=resolve;}),
    refreshConfig:()=>new Promise(resolve=>{finishConfig=resolve;}),
  });
  const reading=page.loadContent();
  await tick();
  assert.equal(page.data.contentReady,true);
  assert.equal(page.data.content.body,'阅读正文');
  assert.equal(page.data.media[0].url,'');
  finishImage('wxfile://preview.jpg');finishConfig({enabled:false});
  await reading;await tick();
  assert.equal(page.data.media[0].url,'wxfile://preview.jpg');
});

for (const retry of [false,true]) test('文档'+(retry?'图片重试':'读取下一页')+'需要重新登录时立即清空旧图',async()=>{
  const downloads = {};
  const {page} = harness({
    firstContent:{content_id:'content-0001',version:1,type:'document',title:'图纸',body_format:'document_v1',media:[]},
    documentDownloads:downloads,
  });
  let gated=0;
  page.requestContentReaderLogin=()=>{gated++;};
  page.pageVisible=true;
  await page.loadContent();
  assert.equal(page.data.documentPages.length,1);
  if(retry){
    downloads[1]=Object.assign(new Error('需要登录'),{requiresLogin:true});
    const event={currentTarget:{dataset:{page:1,src:page.data.documentPages[0].local_path}}};
    page.documentImageError(event);
    await page.retryDocumentImage(event);
  } else {
    downloads[2]={statusCode:428};
    await page.loadNextDocumentPage();
  }
  assert.equal(gated,1);
  assert.equal(page.data.contentReady,false);
  assert.equal(page.data.documentPages.length,0);
  assert.equal(page.data.content,null);
});

test('分享文档保留已加载页面的宽高并忽略过期图片回调',async()=>{
  const {page}=harness({firstContent:{content_id:'content-0001',version:1,type:'document',title:'多页',body_format:'document_v1',media:[]}});
  page.pageVisible=true;
  await page.loadContent(); await page.loadNextDocumentPage();
  const page2=page.data.documentPages[1];
  const load=src=>page.documentImageLoaded({currentTarget:{dataset:{page:2,src}},detail:{width:800,height:1200}});
  load('old.jpg');assert.equal(page2.width,undefined);
  load(page2.local_path);assert.equal(page2.width,800);assert.equal(page2.height,1200);
});

test('分享文档离开即卸下页面，返回时先复核同一版本权限再恢复第 5 页，撤回后不再显示',async()=>{
  const doc={content_id:'content-0001',version:1,type:'document',title:'多页',body_format:'document_v1',media:[]};
  const scroll=[];
  const {page,finish,fail}=harness({firstContent:doc,documentPreview:{title:'多页',total_pages:8},pageScrollTo:event=>scroll.push(event.scrollTop)});
  page.pageVisible=true;page.hasShown=true;
  await page.loadContent();
  for(let n=0;n<4;n++)await page.loadNextDocumentPage();
  page.lastScroll=Date.now();page.onPageScroll({scrollTop:2510});
  assert.equal(page.data.documentPages.length,5);
  page.onHide();assert.equal(page.data.documentPages.length,0);
  page.onShow();await tick();assert.equal(page.data.contentReady,false);
  finish(doc);await tick();
  assert.equal(page.data.documentPages.length,5);assert.deepEqual(scroll,[2510]);
  page.onHide();page.onShow();await tick();
  fail(Object.assign(new Error('已撤回'),{statusCode:404}),1);await tick();
  assert.equal(page.data.documentPages.length,0);assert.equal(page.data.contentReady,false);
  assert.deepEqual(scroll,[2510]);
});

test('同一分享文档换账号后重新获取首页，不能沿用上个账号的阅读位置',async()=>{
  const doc={content_id:'content-0001',version:1,type:'document',title:'多页',body_format:'document_v1',media:[]};
  const storage={token:'account-A'};
  const {page}=harness({firstContent:doc,storage,repeatContentRead:async()=>doc});
  page.pageVisible=true;page.hasShown=true;
  await page.loadContent();await page.loadNextDocumentPage();
  assert.equal(page.data.documentPages.length,2);
  page.onHide();storage.token='account-B';page.onShow();await tick();
  assert.equal(page.data.documentPages.length,1);
});

test('正文首图按正文顺序优先，封面与重复位置只取一次同版预览并局部更新',async()=>{
  const origin='https://api.jiadilingguang.com';
  const makeImage=media_id=>({media_id,kind:'image',url:origin+'/api/v1/miniprogram/tracking/media/'+media_id,width:900,height:600});
  const ids=['photo-a1','photo-b2','photo-c3','photo-d4'];
  const firstContent={title:'长文章',body_format:'article_v2',requires_login:true,cover:makeImage(ids[0]),
    body:JSON.stringify({schema:1,presentation:'article',blocks:[
      {kind:'paragraph',text:'保持这段说明'},...[...ids,ids[0]].map((media_id,i)=>({kind:'image',media_id,caption:'说明'+i}))]}),
    media:ids.slice().reverse().map(makeImage)};
  const {page,signedMediaCalls}=harness({apiOrigin:origin,storage:{token:'account-a'},confirmedAccess:true,firstContent,shareCover:r=>r.fail(),
    issueMediaTicket:async id=>origin+'/api/v1/shared-image/'+id,
    repeatContentRead:async()=>firstContent});
  const send=page.setData.bind(page), updates=[];
  page.setData=(patch,done)=>{if(page.data.contentReady)updates.push(patch);send(patch,done);};
  await page.loadContent();await tick();
  assert.equal(signedMediaCalls[0],ids[0]);
  assert.deepEqual(signedMediaCalls,ids);
  assert.equal(page.data.articleBlocks[0].text,'保持这段说明');
  for(const [i,caption] of [[0,'说明0'],[4,'说明4']]){
    const loaded=page.data.presentationView.media[i];
    assert.equal(loaded.url,origin+'/api/v1/shared-image/'+ids[0]+'?variant=preview');
    assert.equal(page.data.articleBlocks[i+1].url,loaded.url);
    assert.equal(page.data.presentationView.blocks[i+1].url,loaded.url);
    assert.equal(loaded.caption,caption);
    assert.equal(loaded.signed_gallery_image,true);
  }
  assert.equal(page.data.content.cover.url,page.data.presentationView.media[0].url);
  assert.equal(updates.filter(update=>update.media||update.articleBlocks||update.presentationView||update.content).length,0);
  await page.loadContent();await tick();
  assert.deepEqual(signedMediaCalls,[...ids,...ids],'再次读取不能复用旧授权');
});

test('受限合集播放将凭证与播放器一次挂载，换号后禁止请求旧条目的播放地址',async()=>{
  const origin='https://api.jiadilingguang.com',storage={token:'account-a'},tickets=[];
  const content={content_id:'content-0001',version:1,title:'受限视频',presentation:'video',body:'说明',requires_login:true,
    collection_video_playback:true,media:[{media_id:'video-one',kind:'video',url:origin+'/api/v1/miniprogram/tracking/project-collections/collection-one/versions/1/items/0/media/video-one'}]};
  const {page,plays}=harness({apiOrigin:origin,confirmedAccess:true,storage,readPath:/^\/project-collections\//,firstContent:content,
    issueCollectionTicket:async path=>{tickets.push(path);return {url:'/api/v1/shared-video/current-ticket'};}});
  Object.assign(page.options,{collection_id:'collection-one',collection_version:'1',item_position:'0'});
  page.pageVisible=true; await page.loadContent();await tick();
  const video=page.mainVideo(),event={currentTarget:{dataset:{domId:video.domId,playerKey:video.playerKey}}};
  const render=page.setData.bind(page),commits=[];
  page.setData=(patch,done)=>{if(patch.media||patch.presentationView||patch.videoStarted)commits.push(patch);render(patch,done);};
  await page.playContentVideo(event);
  assert.equal(commits.length,1,'从播放地址到播放器显示只需一次视图更新');
  assert.equal(commits[0].videoStarted[video.playerKey],true);
  assert.equal(commits[0].presentationView.media[0].url,origin+'/api/v1/shared-video/current-ticket');
  assert.equal(plays(),1);
  page.videoState({type:'error',currentTarget:{dataset:{source:page.mainVideo().url,mediaId:video.media_id,playerKey:video.playerKey,errorKey:video.errorKey,tracking:false}}});
  storage.token='account-b';
  await page.playContentVideo(event);
  assert.equal(tickets.length,1);
  assert.equal(page.data.contentReady,false);
  assert.equal(plays(),1);
});

test('正文已显示时切换账号，首图迟到须同步撤下旧账号正文且不再签发后续图片',async()=>{
  const origin='https://api.jiadilingguang.com',storage={token:'account-a'},complete=[];
  const media=['photo-a1','photo-a2','photo-a3'].map(media_id=>({media_id,kind:'image',url:origin+'/api/v1/miniprogram/tracking/media/'+media_id}));
  const {page,signedMediaCalls}=harness({apiOrigin:origin,confirmedAccess:true,storage,
    firstContent:{title:'已授权正文',presentation:'article',requires_login:true,body:'只对当前账号显示',media},
    issueMediaTicket:id=>new Promise(resolve=>complete.push(()=>resolve(origin+'/api/v1/shared-image/'+id))),
  });
  await page.loadContent();await tick();
  assert.equal(page.data.contentReady,true);
  assert.equal(complete.length,2);
  storage.token='account-b';
  complete.forEach(finish=>finish());await tick();
  assert.equal(page.data.contentReady,false);
  assert.equal(page.data.content,null);
  assert.equal(page.data.presentationView,null);
  assert.deepEqual(signedMediaCalls,['photo-a1','photo-a2']);
});

for (const poster of [false, true]) test('旧分享卡仅在点击时请求原视频票据，仍从原视频地址播放，预制标记缺失且声明海报为' + poster, async () => {
  const origin = 'https://api.jiadilingguang.com';
  const video = origin + '/api/v1/shared-video/video-ticket?exp=9&sig=ticket';
  const { page, signedMediaCalls, plays } = harness({
    confirmedAccess:true, storage:{token:'reader-account'}, apiOrigin:origin,
    signedMedia:{'video-one':video},
    firstContent:{
      title:'旧版视频', presentation:'video', body:'保留正文', requires_login:true,
      ...(poster ? {reader_poster_video_id:'video-one'} : {}),
      media:[{kind:'video', media_id:'video-one', url:origin+'/api/v1/miniprogram/tracking/media/video-one'}],
    },
    readVideoPoster:() => assert.fail('旧版任务没有预制海报，不应在打开时提取原片'),
    shareCover:() => assert.fail('展示旧卡不生成新的转发封面'),
  });
  page.pageVisible=true;
  page.options.st='older-card-token';
  await page.loadContent(); await tick();
  assert.equal(page.data.contentReady,true);
  assert.equal(page.data.content.body,'保留正文');
  assert.deepEqual(signedMediaCalls,[]);
  assert.equal(plays(),0);
  const primary=page.mainVideo();
  assert.equal(primary.url,'');
  await page.playContentVideo({currentTarget:{dataset:{domId:primary.domId,playerKey:primary.playerKey}}});
  await tick();
  assert.deepEqual(signedMediaCalls,['video-one']);
  assert.equal(page.mainVideo().url,video);
  assert.equal(plays(),1);
});
