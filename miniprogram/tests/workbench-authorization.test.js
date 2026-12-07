'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { resolve, reject, promise }; }

function apiRuntime(response) {
  const calls = [];
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/phase3-api.js'), 'utf8'), {
    module, exports: module.exports,
    wx: {
      getStorageSync: key => key === 'token' ? 'wechat-session' : 'device',
      request(options) { calls.push(options); options.success({ statusCode: 200, data: { code: 0, data: response } }); },
    },
    require: () => ({ generateRequestParams: (token, _body, signedPath) => ({ token, signedPath }), paramsToHeaders: value => value }),
  });
  return { api: module.exports, calls };
}

test('institution entitlement uses a signed dedicated endpoint, never certification or account balance', async () => {
  const h = apiRuntime({ allowed: true, status: 'active', organization_id: 5, organization_name: '测试公司', starts_at: '2026-11-23T16:00:00Z', expires_at: '2027-11-23T16:00:00Z' });
  const value = await h.api.workbenchAuthorization();
  assert.equal(h.calls[0].url, 'https://api.jiadilingguang.com/api/v1/miniprogram/workbench-authorization');
  assert.equal(h.calls[0].header.signedPath, '/api/v1/miniprogram/workbench-authorization');
  assert.equal(h.calls[0].header.token, 'wechat-session');
  assert.equal(value.allowed, true);
  assert.equal(value.starts_text, '2026.11.24');
  assert.equal(value.expires_text, '2027.11.23');
});

test('unknown or contradictory authorization data fails closed and invalid dates are not invented', () => {
  const { api } = apiRuntime({});
  for (const value of [{}, { allowed: true, status: 'unknown' }, { allowed: true, status: 'expired' }, { allowed: false, status: 'active' }, { allowed: 'true', status: 'active' }]) {
    assert.equal(api.presentWorkbenchAuthorization(value).allowed, false);
  }
  assert.equal(api.authorizationDate('not-a-date'), '');
  assert.equal(api.presentWorkbenchAuthorization({ allowed: false, status: 'member_disabled' }).title, '工作台账号授权已停用');
});

function pageRuntime(name, authorization) {
  let definition, token = 'wechat-session';
  const calls = [];
  const api = {
    workbenchAuthorization: authorization,
    mySharesContext: async () => ({ can_view: false, owners: [] }),
    workbenchContext: async () => { calls.push('context'); return { enabled: true, can_manage: true, owners: ['designer-101'] }; },
    listContents: async () => { calls.push('contents'); return { items: [] }; },
    listProjectNoteProjects: async () => { calls.push('projects'); return { items: [] }; },
    listMyVisits: async () => { calls.push('visits'); return { items: [] }; },
    listMyVisitors: async () => { calls.push('customers'); return { items: [] }; },
    listMyContentStats: async () => { calls.push('materials'); return { items: [] }; },
    listMyShares: async () => { calls.push('shares'); return { items: [] }; },
    listWorkbenchMedia: async () => { calls.push('media'); return { items: [] }; },
    importCapabilities: async () => ({ enabled: false }),
    writingPrompts: async () => { calls.push('prompts'); return { prompts: [] }; },
  };
  const sandbox = {
    Page(value) { definition = value; }, console, setTimeout, clearTimeout,
    wx: { getStorageSync: key => key === 'token' ? token : '', hideShareMenu() {}, createVideoContext: () => ({ pause() {} }), getWindowInfo: () => ({ windowWidth: 375 }), showToast() {} },
    require(id) {
      if (id === '../../utils/phase3-api') return api;
      if (id === './projectnotes-core') { vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), sandbox); return {}; }
      if (id === '../../utils/ai-stream') return { startAIStream: () => { calls.push('writing'); return { abort() {} }; } };
      // 纯函数模块按真实实现加载；接口与流式通道仍走上面的桩，页面在授权通过前不该调用它们。
    if (['../../utils/article-document', '../../utils/content-presentation', '../../utils/project-note-media', '../../utils/writing-policy',
      '../../utils/article-editor', '../../utils/customer-link-api', '../../utils/project-note-actions', '../../utils/project-note-upload-picker',
      '../../utils/document-customer-share', '../../utils/resumable-video-upload', '../../utils/asset', '../../utils/tracking/routes',
      '../../utils/workbench-organization', '../../utils/wechat-voice', '../../utils/project-note-layout', '../../utils/gallery-strip',
      './visitor-presentation'].includes(id)) return require(path.resolve(root, 'pages', name, id));
      if (id === '../../utils/protected-media') return {};
      throw new Error('Unexpected require ' + id);
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages', name, name + '.js'), 'utf8'), sandbox);
  const page = { ...definition, data: structuredClone(definition.data), setData(patch) { Object.assign(this.data, patch); } };
  page.onLoad({});
  return { page, calls, token(value) { token = value; } };
}

for (const name of ['projectnotes', 'contentworkbench', 'sharevisits', 'contentedit', 'contentwriting']) {
  for (const status of ['unauthorized', 'expired', 'organization_disabled', 'member_disabled']) {
    test(name + ' deep link blocks ' + status + ' before requesting creator data', async () => {
      const h = pageRuntime(name, async () => ({ allowed: false, status, title: '工作台授权不可用', message: '请联系管理员' }));
      await h.page.onShow(); await tick();
      assert.equal(h.page.data.authorization.allowed, false);
      assert.equal(h.page.data.authorization.status, status);
      assert.equal(h.page.data.authorizationLoading, false);
      assert.deepEqual(h.calls, []);
    });
  }
  test(name + ' cannot reuse a prior grant when its authorization check fails', async () => {
    const h = pageRuntime(name, async () => { throw new Error('网络不可用'); });
    h.page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false });
    await h.page.onShow(); await tick();
    assert.equal(h.page.data.authorization?.allowed === true, false);
    assert.deepEqual(h.calls, []);
  });
  test(name + ' ignores a late authorization response after switching WeChat accounts', async () => {
    const old = deferred();
    const h = pageRuntime(name, () => old.promise);
    const pending = h.page.onShow();
    h.token('another-wechat-session');
    old.resolve({ allowed: true, status: 'active' });
    await pending; await tick();
    assert.equal(h.page.data.authorization?.allowed === true, false);
    assert.deepEqual(h.calls, []);
  });
}

test('customer tracking drops all private tabs when a live request is revoked', async () => {
  const h = pageRuntime('sharevisits', async () => ({ allowed: true, status: 'active' }));
  await h.page.onShow(); await tick();
  h.page.setData({ customerVisits: [{ private: true }], customers: [{ private: true }], materials: [{ private: true }], items: [{ private: true }] });
  assert.equal(h.page.authorizationFailure({ statusCode: 403, message: '机构授权已暂停' }), true);
  assert.equal(h.page.data.authorization, null);
  for (const key of ['customerVisits', 'customers', 'materials', 'items']) assert.equal(h.page.data[key].length, 0);
});
