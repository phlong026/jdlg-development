'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/pages/designercrm/report/report');
const report = {
  name: '测试客户', wechat: 'sample', phone: '059512345678', address: '示例镇示例村',
  buildingArea: 268.35, buildingType: '新建', expectedBuildTime: '明年春天', remark: '两层',
};
const manual = { ...report, id: 'manual-a', version: 0, addedTimeSource: 'manual' };
const failure = (statusCode, message) => Object.assign(new Error(message), { statusCode });

function harness(overrides = {}, query = {}) {
  let token = 'sample-a', page;
  const calls = [], urls = [];
  const api = {
    access: async () => ({ allowed: true }),
    detail: async () => ({ customer: manual }),
    report: async data => { calls.push(data); return manual; },
    editReport: async (...args) => { calls.push(args); return manual; },
    ...overrides,
  };
  const wx = {
    getStorageSync(key) { assert.equal(key, 'token'); return token; },
    navigateBack() { urls.push('back'); },
    redirectTo({ url }) { urls.push(url); },
    setNavigationBarTitle() {},
    showToast() {},
  };
  vm.runInNewContext(fs.readFileSync(root + '.js', 'utf8'), {
    Page(p) { page = p; },
    require(name) { assert.equal(name, '../api'); return api; },
    wx,
  });
  page.setData = patch => {
    for (const [key, value] of Object.entries(patch)) {
      if (key.startsWith('form.')) page.data.form[key.slice(5)] = value;
      else page.data[key] = value;
    }
  };
  page.onLoad(query);
  return { page, calls, urls, switchAccount(value = 'sample-b') { token = value; } };
}

function fill(page, values = report) {
  for (const [field, value] of Object.entries(values)) {
    if (field === 'buildingType') page.chooseType({ currentTarget: { dataset: { type: value } } });
    else page.input({ currentTarget: { dataset: { field } }, detail: { value: String(value) } });
  }
}

test('新客户报备规范化地址、座机与面积，连续提交只发一次，成功转到原生详情', async () => {
  const { page, calls, urls } = harness();
  await page.onShow();
  fill(page, { ...report, phone: '+86 (0595) 1234-5678', address: ' 示例镇示例村 ', buildingArea: '268.350' });
  await Promise.all([page.submit(), page.submit()]);
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [report]);
  assert.deepEqual(urls, ['/pages/designercrm/detail/detail?id=manual-a']);
});

test('报备必填项、手机号、面积、需求类型与文本长度在提交前校验', async () => {
  for (const invalid of [
    { name: '  ' }, { phone: '123' }, { address: '' }, { buildingArea: 0 }, { buildingArea: 1000001 },
    { buildingArea: '123.001' }, { buildingArea: '1e2' }, { buildingType: '拆除' },
    { expectedBuildTime: '' }, { wechat: 'a'.repeat(81) }, { remark: 'a'.repeat(2001) },
  ]) {
    const { page, calls } = harness();
    await page.onShow();
    fill(page, { ...report, ...invalid });
    await page.submit();
    assert.equal(calls.length, 0, JSON.stringify(invalid));
    assert.ok(page.data.error);
  }
});

test('修改手工客户保留版本零，更新时不传归属与其他额外字段，成功返回详情', async () => {
  const { page, calls, urls } = harness({}, { id: manual.id });
  await page.onShow();
  assert.equal(page.data.form.address, manual.address);
  fill(page, { phone: '0086 13900001234', buildingType: '翻建', remark: '', ownerId: 'other' });
  await page.submit();
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [[manual.id, 0, { ...report, phone: '13900001234', buildingType: '翻建', remark: '' }]]);
  assert.deepEqual(urls, ['back']);
});

test('拒绝无授权、非手工来源、详情错配或缺少可用版本，禁止退化为新增', async () => {
  for (const override of [
    { access: async () => ({ allowed: false }) },
    { detail: async () => ({ customer: { ...manual, addedTimeSource: 'miniprogram' } }) },
    { detail: async () => ({ customer: { ...manual, id: 'another' } }) },
    { detail: async () => ({ customer: { ...manual, version: null } }) },
  ]) {
    const { page, calls } = harness(override, { id: manual.id });
    await page.onShow();
    assert.notEqual(page.data.state, 'ready');
    assert.equal(page.data.form.phone, '');
    fill(page);
    await page.submit();
    assert.deepEqual(calls, []);
  }
});

test('账号切换后清空草稿、拒绝提交，迟到的客户详情不能覆盖已换号页面', async () => {
  const first = harness();
  await first.page.onShow();
  fill(first.page);
  first.switchAccount();
  await first.page.submit();
  assert.deepEqual(first.calls, []);
  assert.equal(first.page.data.form.phone, '');
  let resolve;
  const second = harness({ detail: () => new Promise(done => { resolve = done; }) }, { id: manual.id });
  const loading = second.page.onShow();
  await new Promise(done => setImmediate(done));
  second.switchAccount();
  resolve({ customer: manual });
  await loading;
  assert.equal(second.page.data.form.phone, '');
  assert.notEqual(second.page.data.state, 'ready');
});

test('报备中途会话失效或权限收回时清空资料，409 冲突提示核实且不自动重试', async () => {
  for (const status of [401, 403, 409]) {
    let n = 0;
    const { page, urls } = harness({ report: async () => { n++; throw failure(status, '该号码已有客户档案'); } });
    await page.onShow();
    fill(page);
    await page.submit();
    assert.equal(n, 1);
    assert.deepEqual(urls, []);
    if (status === 409) assert.match(page.data.error, /已有客户档案/);
    else {
      assert.notEqual(page.data.state, 'ready');
      assert.equal(page.data.form.phone, '');
    }
  }
});

test('网络超时、回执不完整或提交期间离开均先核对，不能重复提交', async () => {
  for (const result of ['timeout', 'invalid', 'hide']) {
    let n = 0;
    const { page, urls } = harness({ report: async () => {
      n++;
      if (result === 'timeout') throw failure(0, 'timeout');
      if (result === 'hide') { page.onHide(); return manual; }
      return {};
    } });
    await page.onShow();
    fill(page);
    await page.submit();
    await page.onShow();
    await page.submit();
    assert.equal(n, 1);
    assert.deepEqual(urls, []);
    assert.match(page.data.error, /核对/);
  }
});

test('页面只在资料门禁内展示表单，敏感字段不缓存到本地', () => {
  const markup = fs.readFileSync(root + '.wxml', 'utf8');
  assert.match(markup, /^<block wx:if="\{\{__profileAccessMounted\}\}">/);
  assert.match(markup, /<login-guard id="profileAccessGuard"/);
  assert.match(markup, /bindsubmit="submit"/);
  assert.doesNotMatch(fs.readFileSync(root + '.js', 'utf8'), /setStorage|console\./);
  assert.equal(JSON.parse(fs.readFileSync(root + '.json')).usingComponents['login-guard'], '/components/login-guard/login-guard');
});

test('手工档案发生版本冲突后须先重新加载，不覆盖其他人已保存的资料', async () => {
  const versions = [];
  let version = 0;
  const { page, urls } = harness({
    detail: async () => ({ customer: { ...manual, version, name: version ? '已更新客户' : manual.name } }),
    editReport: async (_, sentVersion) => {
      versions.push(sentVersion);
      if (!version) { version++; throw failure(409, '客户资料已更新，请刷新核对'); }
      return manual;
    },
  }, { id: manual.id });
  await page.onShow();
  await page.submit();
  assert.equal(page.data.state, 'failed');
  assert.match(page.data.error, /刷新/);
  await page.submit();
  assert.deepEqual(versions, [0]);
  await page.reload();
  assert.equal(page.data.form.name, '已更新客户');
  await page.submit();
  assert.deepEqual(versions, [0, 1]);
  assert.deepEqual(urls, ['back']);
});

test('离开后返回须重新核验设计师身份，收回授权后不保留原填写信息', async () => {
  let allowed = true;
  const { page, calls } = harness({ access: async () => ({ allowed }) });
  await page.onShow();
  fill(page);
  page.onHide();
  allowed = false;
  await page.onShow();
  assert.equal(page.data.state, 'blocked');
  assert.equal(page.data.form.phone, '');
  await page.submit();
  assert.deepEqual(calls, []);
});

test('YJ114 共号核实仅提交当前表单与原因，成功后提示本人申请编号',async()=>{
  const calls=[];
  const {page}=harness({report:async()=>{throw failure(409,'请核对报备')},
    requestReview:async(data,reason)=>{calls.push([data,reason]);return {id:341};}});
  await page.onShow();fill(page);
  await page.submit();
  assert.equal(page.data.review,true);
  await page.submitReview();assert.equal(calls.length,0);
  page.setData({reason:'两户共用一个家庭号码'});
  await page.submitReview();assert.equal(calls.length,1);
  assert.equal(calls[0][1],'两户共用一个家庭号码');
  assert.equal(page.data.form.phone,'');assert.match(page.data.error,/341/);
});
