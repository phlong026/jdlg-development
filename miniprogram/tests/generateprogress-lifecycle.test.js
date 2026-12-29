'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

test('进度页仅转至详情，缺失编号时离开应清除定时回退，不触发后台轮询或提交', () => {
  let page;
  const timers = new Map(), navigation = [];
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/pages/generateprogress/generateprogress.js'), 'utf8'), {
    exports: {}, Page: p => { page = p; }, require: () => ({}),
    setTimeout: fn => { timers.set(1, fn); return 1; }, clearTimeout: id => timers.delete(id),
    wx: { redirectTo: options => navigation.push(options.url), showToast() {}, request: () => assert.fail('不应请求任务') },
  });
  page.setData = patch => Object.assign(page.data, patch);
  page.onLoad({ task_no: 'valid' });
  page.onShow?.();
  assert.equal(navigation.length, 1);
  assert.match(navigation[0], /generatedetails\?task_no=valid/);
  assert.equal(timers.size, 0);
  page.onLoad({});
  assert.equal(timers.size, 1);
  page.onHide();
  assert.equal(timers.size, 0);
  page.onShow();
  assert.equal(timers.size, 1);
  page.onUnload();
  assert.equal(timers.size, 0);
});
