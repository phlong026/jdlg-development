'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram/pages/utilitytooldetail');
const source = fs.readFileSync(path.join(root, 'utilitytooldetail.js'), 'utf8');

function harness() {
  let page, token = 'A';
  const requests = [], downloads = [], opened = [], paused = [], toasts = [], loading = [], timers = new Map();
  function record(list, options) {
    const task = { ...options, aborted: false, abort() { this.aborted = true; options.fail?.({ errMsg: 'abort' }); } };
    list.push(task);
    return task;
  }
  const wx = {
    getStorageSync: key => key === 'token' ? token : undefined,
    request: options => record(requests, options),
    downloadFile: options => record(downloads, options),
    openDocument: options => opened.push(options),
    createVideoContext(id, owner) {
      assert.equal(owner, page);
      return { pause: () => paused.push(id) };
    },
    showLoading: () => loading.push('show'),
    hideLoading: () => loading.push('hide'),
    showToast: options => toasts.push(options.title),
    navigateBack: () => { throw new Error('late navigation after leaving'); },
  };
  vm.runInNewContext(source, {
    wx, console, Page(def) { page = { ...def, setData(patch) { Object.assign(this.data, patch); } }; },
    setTimeout(fn) { timers.set(1, fn); return 1; }, clearTimeout(id) { timers.delete(id); },
  });
  return {
    page, requests, downloads, opened, paused, toasts, loading, timers,
    switchAccount() { token = 'B'; },
    enter(id = '17') { page.onLoad({ id }); page.onShow?.(); },
    async detail(request = requests.at(-1), value = {}) {
      request.success({ statusCode: 200, data: { code: 0, data: { title: '附件', category: 'local_norm', file_url: 'https://example.org/tool.pdf', ...value } } });
      await new Promise(resolve => setImmediate(resolve));
    },
  };
}

for (const event of ['onHide', 'onUnload', 'switchAccount']) {
  test('utility detail ignores a completed download after ' + event, async () => {
    const h = harness(); h.enter(); await h.detail(); h.page.downloadFile();
    assert.equal(h.downloads.length, 1);
    if (event === 'switchAccount') h.switchAccount();
    else h.page[event]?.();
    h.downloads[0].success({ statusCode: 200, tempFilePath: '/stale.pdf' });
    assert.equal(h.opened.length, 0);
    if (event !== 'switchAccount') {
      assert.equal(h.downloads[0].aborted, true);
      assert.deepEqual(h.loading, ['show', 'hide']);
    }
    assert.deepEqual(h.toasts, []);
  });
}

test('utility detail resumes an interrupted load, keeps the new result and pauses its video when hidden', async () => {
  const h = harness(); h.enter();
  assert.equal(h.requests.length, 1);
  h.page.onHide?.(); h.page.onShow?.();
  assert.equal(h.requests[0].aborted, true);
  assert.equal(h.requests.length, 2);
  await h.detail(h.requests[1], { title: '新教程', category: 'video_tutorial', video_url: 'https://example.org/new.mp4' });
  await h.detail(h.requests[0], { title: '过期内容' });
  assert.equal(h.page.data.tool.title, '新教程');
  h.page.onHide(); h.page.onShow();
  assert.equal(h.requests.length, 2);
  assert.deepEqual(h.paused, ['utilityVideo']);
  assert.match(fs.readFileSync(path.join(root, 'utilitytooldetail.wxml'), 'utf8'), /<video\s+[^>]*id="utilityVideo"/);
  assert.deepEqual(h.toasts, []);
});

test('utility download coalesces repeated taps, supports retry, and does not let an older callback affect a new attempt', async () => {
  const h = harness(); h.enter(); await h.detail(); h.page.downloadFile(); h.page.downloadFile();
  assert.equal(h.downloads.length, 1);
  h.downloads[0].fail({ errMsg: 'timeout' });
  assert.deepEqual(h.toasts, ['下载失败']);
  h.page.downloadFile();
  h.downloads[0].success({ statusCode: 200, tempFilePath: '/old.pdf' });
  h.downloads[1].success({ statusCode: 200, tempFilePath: '/current.pdf' });
  assert.deepEqual(h.opened.map(o => o.filePath), ['/current.pdf']);
  assert.deepEqual(h.loading, ['show', 'hide', 'show', 'hide']);
  h.page.onHide(); h.opened[0].fail();
  assert.deepEqual(h.toasts, ['下载失败']);
});

test('utility invalid-entry timer cannot navigate away from a different page', () => {
  const h = harness(); h.enter('0'); h.page.onUnload?.();
  assert.equal(h.timers.size, 0);
});

test('utility detail drops a resolved response queued just before leaving or changing account', async () => {
  const h = harness(); h.enter();
  const delivered = h.detail(h.requests[0], { title: '旧账号工具' });
  h.page.onHide();
  h.switchAccount();
  h.page.onShow();
  await delivered;
  assert.equal(h.page.data.tool, null);
  assert.equal(h.page.data.loading, true);
  assert.equal(h.requests.length, 2);
  await h.detail(h.requests[1], { title: '新账号工具' });
  assert.equal(h.page.data.tool.title, '新账号工具');
  assert.deepEqual(h.toasts, []);
});
