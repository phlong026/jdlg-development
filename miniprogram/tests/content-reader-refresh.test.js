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
  assert.doesNotMatch(requested, /wxfile:\/\/cover\.jpg/);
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
  assert.doesNotMatch(immersive, /开启声音|原比例全屏|写评论/);
  assert.match(immersive, /"bindinput":"setCommentText"/);
  assert.match(immersive, /"bindtap":"submitNoteComment"/);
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

    request: async path => {
      assert.match(path, options.readPath || /^\/contents\//);
      reads += 1;
      if (reads === 1) return options.firstContent || { title: '已显示正文', body: '旧正文', media: [] };
      return new Promise((resolve, reject) => { pendingReads.push({ resolve, reject }); });
    },
  };
  let plays = 0, pauses = 0;
  const video = { pause() { pauses += 1; }, play() { plays += 1; } };
  const shareMenus = [];
  const wx = {
    previewImage: options.previewImage,
    showToast: options.showToast,
    hideShareMenu() { shareMenus.push([]); }, showShareMenu({ menus }) { shareMenus.push(Array.from(menus)); }, nextTick(callback) { callback(); },
    getWindowInfo: () => ({ windowWidth: 400, windowHeight: 800, statusBarHeight: 20 }),
    createVideoContext: () => video,
    createVideoDecoder: options.captureVideoFirstFrame ? () => ({}) : undefined,
    createOffscreenCanvas: options.captureVideoFirstFrame ? () => ({}) : undefined,
    getStorageSync: key => options.storage?.[key] || null,
    navigateTo: options.navigateTo || (() => {}),
    downloadFile(request) {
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
    setTimeout, clearTimeout,
    require: name => name.includes('tracking/index') ? tracking
      : name.includes('tracking/api') ? api
      : name.includes('protected-media') ? { resolveProtectedMediaURL: async (value, signed) => { options.onResolveMedia?.(value, signed); if (options.resolveMedia) return options.resolveMedia(value, signed); if (options.mediaError) throw options.mediaError; if (options.failMedia || options.failVideoMedia && /video/.test(value)) throw new Error('cdn unavailable'); return options.mediaPaths?.[value] || value; } }
      : name.endsWith('/shareImage') ? require(path.join(root, 'utils/shareImage'))
      : name.endsWith('/video-share-frame') ? { captureVideoFirstFrame: options.captureVideoFirstFrame || (async () => '') }
      : name.includes('content-presentation') ? require(path.join(root, 'utils/content-presentation'))
      : name.includes('article-document') ? { renderArticleDocument: () => [] }
      : name.includes('phase3-api') ? { WORKBENCH: '/api/v1/miniprogram/workbench', workbenchVideoPlayback: options.workbenchVideoPlayback, request: options.workbenchRequest || (async path => { assert.equal(path, '/api/v1/miniprogram/workbench/contents/content-0001/versions/1'); return options.managedContent; }) }
      : { createVideoTracker: () => ({}) },
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    selectComponent: selector => selector.startsWith('#reader-media-') ? video : null,
    setData(values, callback) {
      for (const [key, value] of Object.entries(values)) {
        const match = key.match(/^documentPages\[(\d+)\]$/);
        if (match) this.data.documentPages[Number(match[1])] = value;
        else this.data[key] = value;
      }
      if (callback) callback.call(this);
    },
    options: { content_id: 'content-0001', content_version: '1' },
    hasConfirmedContentReaderAccess: () => options.confirmedAccess === true,
    pausePlayers() {}, observePlayers() {},
  });
  return {
    page,
    finish: (value, index = 0) => pendingReads[index].resolve(value),
    fail: (error, index = 0) => pendingReads[index].reject(error),
    plays: () => plays, pauses: () => pauses,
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
  assert.deepEqual(previewCalls[0].urls, [
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-1',
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-2',
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/image-3',
  ]);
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

test('a customer gallery requests one display ticket at a time and renews the tapped original', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const previews = [];
  const ids = ['image-one', 'image-two'];
  const ticket = (id, count) => origin + '/api/v1/shared-image/' + id + '?exp=9&sig=ticket' + count;
  let issued = 0;
  const { page, signedMediaCalls } = harness({
    apiOrigin: origin,
    confirmedAccess: true,
    issueMediaTicket: id => ticket(id, ++issued),
    previewImage: value => previews.push(value),
    firstContent: {
      title: '工作台已发布两图笔记', body: '正文', presentation: 'gallery', requires_login: true,
      media: ids.map(id => ({ media_id: id, kind: 'image', url: origin + '/api/v1/miniprogram/tracking/media/' + id })),
    },
  });
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.deepEqual(signedMediaCalls, ['image-one']);
  assert.equal(page.data.presentationView.media[0].reader_url, ticket('image-one', 1) + '&variant=preview');
  assert.equal(page.data.presentationView.media[1].reader_url, '');
  await page.onContentGalleryChange({ detail: { current: 1 }, currentTarget: { dataset: { tracking: false } } });
  await tick();
  assert.deepEqual(signedMediaCalls, ids);
  assert.equal(page.data.presentationView.media[1].reader_url, ticket('image-two', 2) + '&variant=preview');
  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-two', tracking: false } }, type: 'tap' });
  assert.deepEqual(signedMediaCalls, [...ids, 'image-two']);
  assert.equal(previews[0].current, ticket('image-two', 3));
});

test('workbench details display authorized images and open a selected original without waiting for other originals', async () => {
  const origin = 'https://api.jiadilingguang.com';
  const ids = Array.from({ length: 9 }, (_, i) => String(i).repeat(32));
  const reads = [], previews = [];
  const { page, signedMediaCalls } = harness({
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
  await page.loadContent();
  await tick();
  assert.equal(page.data.contentReady, true);
  const mediaBase = origin + '/api/v1/miniprogram/workbench/media/';
  assert.deepEqual(reads, [[mediaBase + ids[0] + '?variant=preview', true]]);
  assert.equal(page.data.presentationView.media[0].reader_url, 'wxfile://' + ids[0] + '-preview.jpg');
  assert.equal(page.data.presentationView.media[1].reader_url, '');
  await page.openImage({ currentTarget: { dataset: { mediaId: ids[0], tracking: false } }, type: 'tap' });
  assert.deepEqual(reads[1], [mediaBase + ids[0], true]);
  assert.equal(reads.length, 2, '其余八张原图不应拦住这张');
  assert.equal(previews[0].current, 'wxfile://' + ids[0] + '.jpg');
  assert.deepEqual(signedMediaCalls, []);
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
    const { page, signedMediaCalls } = harness({
      apiOrigin: origin,
      readPath: /^\/project-collections\//,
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
    assert.equal(page.data.contentReady, false, String(statusCode));
    assert.equal(page.data.presentationView, null);
  }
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
  const { page } = harness({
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
  assert.match(after.html, /<img src="http:\/\/tmp\/downloaded-image"(?: style="[^"]*")?>/);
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
  if(presentation==='article') {
    assert.ok(!signedMediaCalls.includes('video-one'),'长文视频点击后才申请播放地址');
    const inline=page.renderedMedia().find(asset=>asset.kind==='video');
    void page.playContentVideo({currentTarget:{dataset:{domId:inline.domId,playerKey:inline.playerKey}}});
    await tick();
  }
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

test('a mixed article warms each share cover once and requests the selected original separately', async () => {
  const origin='https://api.jiadilingguang.com';
  const raw=id=>origin+'/api/v1/miniprogram/tracking/media/'+id;
  const downloads=[],previews=[],tickets=[];
  const {page}=harness({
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
  await page.openImage({type:'tap',currentTarget:{dataset:{mediaId:'first-image',tracking:false}}});
  assert.equal(tickets.filter(id=>id==='first-image').length,2);
  assert.match(previews[0].current,/\/shared-image\/first-image\?exp=9&sig=ticket\d+$/);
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
  await tick();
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
  await tick();
  page.pageVisible=false;
  storage.token='different-account';
  finishTicket(origin+'/api/v1/shared-video/old-ticket');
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
