const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('./report-runtime')('typescript');

const taskNo = 'draw-task-fixture';
const images = ['https://example.test/one.png', 'https://example.test/two.png'];
const ok = (status, result = {}) => ({
  statusCode: 200,
  data: { code: 0, data: { task_no: taskNo, scene: 'ai_draw_single', status, result } },
});
const settle = () => new Promise(resolve => setImmediate(resolve));

function harness(extension, context, useProfileGuard = false, realDownloadConfig = false) {
  context.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });
  const requests = [];
  let page;
  let receiveTask;
  const wx = {
    getStorageSync: key => key === 'token' ? 'test-session' : undefined,
    setStorageSync() {},
    removeStorageSync() {},
    request(options) {
      if (options.url.endsWith('/ai/task/status')) requests.push(options);
    },
  };
  const modules = {
    '../../utils/parameter': { generateRequestParams: () => ({}), paramsToHeaders: x => x },
    '../../utils/asset': { resolveAssetPath: x => x },
    '../../utils/aiError': { sanitizeAIGenerationErrorMessage: x => x },
    '../../utils/perf': { prefetchImages() {} },
    '../../utils/shareImage': { prepareShareCardImage() {}, prefetchShareCardImage() {} },
  };
  const profileAccess = { exports: {} };
  if (useProfileGuard) {
    vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/utils/profile-access.js'), 'utf8'), {
      wx, module: profileAccess,
      require: name => require(path.join(__dirname, '../miniprogram/utils', name)),
    });
  }
  let source = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/generatedetails/generatedetails.' + extension), 'utf8');
  if (extension === 'ts') {
    source = ts.transpileModule(source, {
      compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2018 },
    }).outputText;
  }
  vm.runInNewContext(source, {
    exports: {}, wx, console, setTimeout, clearTimeout, setInterval, clearInterval,
    require: name => modules[name],
    Page(definition) {
      page = {
        ...(useProfileGuard ? profileAccess.exports.wrapProfileAccess(definition) : definition),
        route: 'pages/generatedetails/generatedetails',
        setData(patch, callback) { Object.assign(this.data, patch); callback?.(); },
        getOpenerEventChannel: () => ({ on: (_, callback) => { receiveTask = callback; } }),
        selectComponent: () => ({
          check() {
            page.onProfileAccessGranted({ detail: { token: 'test-session', profile: { id: 1 } } });
            return Promise.resolve(true);
          },
        }),
        initNavLayout() {},
        loadTemplateTabConfig() {},
        prepareCurrentShareImage() {},
        prefetchResultShareImages() {},
        ...(realDownloadConfig ? {} : { loadEnterpriseWechatConfig() {} }),
      };
    },
  });
  return {
    page, requests, wx,
    open(options = { task_no: taskNo }) { page.onLoad(options); page.onShow(); page.onReady?.(); },
    sendInitialTask(data) { receiveTask(data); },
  };
}

for (const extension of ['js', 'ts']) {
  test(extension + ': 待核图片只查原单，旧任务已结算图片与核对后的实际灵石仍可查看', async context => {
    const { page, requests, open } = harness(extension, context);
    open();
    await settle();
    const pending = { image_review_pending: true, requested_count: 2, generated_count: 1,
      images: images.slice(0, 1), charged_stones: 40 };
    for (const result of [
      pending,
      { ...pending, pending_image_slots: [2], error_code: 'provider_outcome_unknown', settlement_status: 'uncertain' },
    ]) {
      requests.at(-1).success(ok('running', result));
      await settle();
      assert.equal(page.data.statusText, '结果待核对');
      assert.equal(page.data.stonesLabel, '已先扣，待结算');
      assert.match(page.data.resultSummary, /待核对.*请勿重复提交/);
      assert.doesNotMatch(page.data.resultSummary, /实际扣费|已退回|再试一次/);
      assert.deepEqual(Array.from(page.data.taskData.resultImages), images.slice(0, 1));
      context.mock.timers.tick(3000);
      await settle();
    }
    assert.equal(requests.length, 3);
    for (const request of requests) {
      assert.ok(request.url.endsWith('/ai/task/status'));
      assert.equal(request.data.task_no, taskNo);
    }
    requests[2].success(ok('success', { ...pending, refunded_stones: 20, stones_used: 20 }));
    await settle();
    assert.equal(page.data.statusText, '已完成');
    assert.equal(page.data.displayStones, 20);
    assert.match(page.data.resultSummary, /成功生成1张，已退回20灵石，实际扣费20灵石/);
    assert.deepEqual(Array.from(page.data.taskData.resultImages), images.slice(0, 1));
  });

  test(`${extension}: draw running and uncertain statuses never display final consumption`, async context => {
    const { page, requests, open } = harness(extension, context);
    open();
    await settle();
    const first = ok('running');
    first.data.data.stones_used = 40;
    requests[0].success(first);
    await settle();
    assert.equal(page.data.statusText, '生成中');
    assert.equal(page.data.stonesLabel, '已先扣，待结算');
    assert.equal(page.data.displayStones, 40);
    assert.doesNotMatch(page.data.resultSummary, /成功|实际扣费/);
    context.mock.timers.tick(3000);
    await settle();
    requests[1].success(ok('running', { settlement_status: 'uncertain', charged_stones: 40 }));
    await settle();
    assert.equal(page.data.statusText, '结果待核对');
    assert.equal(page.data.stonesLabel, '已先扣，待结算');
    context.mock.timers.tick(3000);
    await settle();
    requests[2].success(ok('success', { requested_count: 2, generated_count: 1, images: images.slice(0, 1), charged_stones: 40, refunded_stones: 20, stones_used: 20 }));
    await settle();
    assert.equal(page.data.statusText, '已完成');
    assert.equal(page.data.stonesLabel, '实际消耗');
    assert.equal(page.data.displayStones, 20);
    assert.match(page.data.resultSummary, /成功生成1张，已退回20灵石，实际扣费20灵石/);
  });

  test(`${extension}: malformed replies and network failures keep the same draw task polling`, async context => {
    const { page, requests, open } = harness(extension, context);
    open();
    await settle();
    const replies = [
      request => request.success({ statusCode: 200, data: null }),
      request => request.success({ statusCode: 200, data: { code: 0, data: null } }),
      request => request.success(ok('success')),
      request => request.success(ok('unknown')),
      request => request.success({ statusCode: 502, data: 'Bad Gateway' }),
      request => request.fail({ errMsg: 'request:fail timeout' }),
      request => request.success(ok('processing')),
    ];
    for (const [index, respond] of replies.entries()) {
      assert.equal(requests[index].data.task_no, taskNo);
      respond(requests[index]);
      assert.equal(requests.length, index + 1);
      await settle();
      assert.notEqual(page.data.taskData.status, 'success');
      context.mock.timers.tick(index < 2 ? 3000 : index < 6 ? 4000 : 5000);
      await settle();
    }
    requests.at(-1).success(ok('success', { images }));
    await settle();
    assert.deepEqual(Array.from(page.data.taskData.resultImages), images);
    assert.equal(page.data.taskData.status, 'success');
    context.mock.timers.tick(10000);
    await settle();
    assert.equal(requests.length, replies.length + 1);
  });

  test(`${extension}: repeated completed replies without images reach the existing empty result state`, async context => {
    const { page, requests, open } = harness(extension, context);
    open();
    await settle();
    for (let index = 0; index < 3; index += 1) {
      requests[index].success(ok('success'));
      await settle();
      context.mock.timers.tick(3000);
      await settle();
    }
    assert.equal(page.data.taskData.status, 'success');
    assert.equal(page.data.taskData.resultImages.length, 0);
    assert.equal(requests.length, 3);
    assert.match(page.data.resultSummary, /同步/);
    assert.doesNotMatch(page.data.resultSummary, /成功生成0张/);
    page.retryTaskStatus();
    await settle();
    requests[3].success(ok('success', { images }));
    await settle();
    assert.equal(page.data.taskData.resultImages.length, 2);
  });

  test(`${extension}: a late response from before foreground recovery cannot replace the result`, async context => {
    const { page, requests, open, sendInitialTask } = harness(extension, context, true);
    open();
    await settle();
    const stale = requests.at(-1);
    page.onProfileAccessAppHide();
    page.onHide();
    context.mock.timers.tick(10000);
    page.onShow();
    await settle();
    requests.at(-1).success(ok('success', { images }));
    await settle();
    stale.success(ok('processing'));
    sendInitialTask({ task_no: taskNo, scene: 'ai_draw_single', status: 'pending', result: {} });
    context.mock.timers.tick(10000);
    await settle();
    assert.equal(page.data.taskData.status, 'success');
    assert.deepEqual(Array.from(page.data.taskData.resultImages), images);
    assert.equal(requests.length, 2);
  });

  test(`${extension}: leaving after a retry is scheduled cancels it and returning queries immediately`, async context => {
    const { page, requests, open } = harness(extension, context);
    open();
    await settle();
    requests.at(-1).success(ok('processing'));
    await settle();
    page.onHide();
    context.mock.timers.tick(10000);
    await settle();
    assert.equal(requests.length, 1);
    page.onShow();
    await settle();
    assert.equal(requests.length, 2);
    requests.at(-1).success(ok('failed'));
    await settle();
    context.mock.timers.tick(10000);
    await settle();
    assert.equal(page.data.taskData.status, 'failed');
    assert.equal(requests.length, 2);
  });

  for (const [scene, no, result] of [
    ['ai_video', 'v120', { url: 'https://example.test/video.mp4' }],
    ['ai_cost_doc', 'cost_120', { excel_url: 'https://example.test/estimate.xlsx' }],
  ]) {
    test(`${extension}: the shared detail page accepts completed ${scene} results`, async context => {
      const { page, requests, open } = harness(extension, context);
      open({ task_no: no, task_type: scene });
      await settle();
      assert.equal(requests[0].data.task_type, scene);
      requests[0].success({ statusCode: 200, data: { code: 0, data: { task_no: no, scene, status: 'success', result } } });
      await settle();
      context.mock.timers.tick(10000);
      assert.equal(requests.length, 1);
      assert.equal(page.data.taskData.status, 'success');
      assert.equal(page.data.taskData.taskKind, scene.slice(3));
      assert.equal(page.data.taskData.result, result);
    });
  }
}

test('only an image result can share the public drawing tool and the private task never opens in Moments', context => {
  const { page } = harness('js', context);
  assert.equal(page.getFriendSharePayload(), null);
  page.data.taskData = { taskKind: 'cost_doc', status: 'success', task_no: taskNo, imageUrl: images[0] };
  assert.equal(page.getFriendSharePayload(), null);
  page.data.taskData = { taskKind: 'image', status: 'success', task_no: taskNo, resultImages: images, user_prompt: '简洁别墅' };
  const share = page.getFriendSharePayload();
  assert.equal(share.path, '/pages/aigenerate/aigenerate?prompt=' + encodeURIComponent('简洁别墅'));
  assert.equal(share.imageUrl, images[0]);
  assert.equal(page.onShareTimeline, undefined);
  const wxml = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/generatedetails/generatedetails.wxml'), 'utf8');
  assert.match(wxml, /open-type="{{trackedFriendReady \? 'share' : ''}}" bindtap="retryTrackedSharing" disabled="{{trackedFriendPending}}"/);
});

test('成果快滑只准备新选中的有效封面，忽略旧回写和重复通知', t => {
  const {page} = harness('js', t);
  page.data.taskData.resultImages = images;
  page.data.currentResultImageIndex = 0;
  const selected = [];
  page.prepareCurrentShareImage = url => selected.push(url);
  for (const [current,source] of [[1,'touch'], [1,'touch'], [0,''], [9,'touch']]) {
    page.onResultSwiperChange({ detail: { current, source } });
  }
  assert.equal(page.data.currentResultImageIndex, 1);
  assert.deepEqual(selected, [images[1]]);
});

for (const extension of ['ts', 'js']) {
  test(`${extension}: 下载复核迟到回包不能跨页或跨账号续传，返回后仅恢复当前一次轮询`, async context => {
    const { page, wx } = harness(extension, context, false, true);
    const configs = [], downloads = [];
    wx.request = options => configs.push(options);
    page.resumePendingEnterpriseWechatDownload = async () => { downloads.push(true); };
    page.performAuthorizedImageDownload = async () => { downloads.push(true); };
    const verified = { statusCode: 200, data: { code: 0, data: {
      enterprise_wechat_verified: true, enterprise_wechat_contact: '测试'
    } } };
    page.data.pendingDownloadType = 'image';
    page.data.showEnterpriseWechatModal = true;
    page.startEnterpriseWechatAutoCheck();
    page.onHide();
    configs[0].success(verified);
    await settle();
    context.mock.timers.tick(5000);
    assert.equal(configs.length, 1);
    assert.equal(downloads.length, 0);
    assert.equal(page.data.enterpriseWechatVerified, false);
    page.onShow();
    assert.equal(configs.length, 2);
    configs[1].success(verified);
    await settle();
    assert.equal(downloads.length, 1);
    context.mock.timers.tick(5000);
    assert.equal(configs.length, 2);
    const pending = page.onDownloadVerifiedImage(0);
    wx.getStorageSync = () => 'new-account';
    configs[2].success(verified);
    await pending;
    assert.equal(downloads.length, 1);
    page.onUnload();
  });
}
