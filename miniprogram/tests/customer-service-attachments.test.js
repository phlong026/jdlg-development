'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const unifiedPath = '/api/v1/miniprogram/customer-service/requests';
const attachmentID = 'ca_00000000000000000000000000000031';
const receipt = id => ({
  attachment_id: id, name: '现场.png', mime_type: 'image/png', file_size: 1024,
  width: 800, height: 600, sha256: 'a'.repeat(64), status: 'ready',
});

function pageHarness(options = {}) {
  let definition;
  const requests = [], redirects = [], toasts = [];
  const storage = options.storage || new Map([['token', 'account-a']]);
  let sequence = 0;
  const consultationRequests = {
    BASE: unifiedPath,
    consultationKey: () => `request_${++sequence}`,
    uploadConsultationAttachment: options.upload || (async () => receipt(attachmentID)),
  };
  const wx = {
    getStorageSync(key) { return storage.has(key) ? storage.get(key) : key === 'token' ? 'signed-account' : {}; },
    setStorageSync(key, value) { storage.set(key, value); },
    removeStorageSync(key) { storage.delete(key); },
    request(options) { requests.push(options); options.success({ statusCode: 200, data: { code: 0, data: { id: 73, consultation_no: 'CS-20261230-0073' } } }); },
    showToast(value) { toasts.push(value.title); },
    redirectTo(value) { redirects.push(value.url); },
  };
  const dependencies = {
    '../../utils/buildingEstimate': { estimateTotalCost: () => ({}), formatYuan: value => String(value) },
    '../../utils/templateBudget': {
      TemplateConsultation: {}, isTemplateBudgetContext: () => false, receiveTemplateConsultation() {}, referenceInput: () => ({}),
    },
    '../../utils/asset': { resolveAssetPath: value => value },
    '../../utils/parameter': { generateRequestParams: () => ({ sign: 'ok' }), paramsToHeaders: value => value },
    '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => '' },
    '../../utils/promptReview': { blockUnsafeText: () => false },
    '../../utils/ai-stream': { startAIStream: () => ({ abort() {} }) },
    '../../utils/crypto-js/src/sha256.js': require('../miniprogram/utils/crypto-js/src/sha256.js'),
    '../../utils/customer-service-requests': consultationRequests,
    '../../utils/tracking/consultation': { optionalConsultationHeaders: (_path, headers) => headers },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/customerservice/customerservice.js'), 'utf8'), {
    exports: {}, require: name => {
      if (dependencies[name]) return dependencies[name];
      throw new Error('Unexpected dependency ' + name);
    }, Page: value => { definition = value; }, wx,
    console, Date, Math, Set, Promise, setTimeout: () => 1, clearTimeout() {},
  });
  const page = {
    ...definition,
    data: { ...definition.data, demandForm: {}, consultationPlan: {} },
    buildCompleteDemandText: () => '请根据现场图片继续咨询',
    setData(value) { Object.assign(this.data, value); },
  };
  page.touchFlow = page.recordEvent = page.resetSilenceTimers = () => {};
  return { page, requests, redirects, toasts, storage, wx, consultationRequests };
}

function selectOneImage(wx) {
  wx.chooseMedia = options => options.success({ tempFiles: [{ tempFilePath: 'wxfile://site.png', size: 1024 }] });
}

test('首页顾问选图失败可重试，附件随人工咨询提交且不上传给 AI 接口', async () => {
  let attempts = 0;
  const h = pageHarness({
    upload: async () => {
      if (++attempts === 1) throw Object.assign(new Error('upload network'), { networkError: true });
      return receipt(attachmentID);
    },
  });
  h.page.onLoad({ source: 'home_mascot' });
  h.wx.chooseMedia = options => options.fail({ errMsg: 'chooseMedia:fail cancel' });
  await h.page.chooseConsultationAttachments();
  assert.equal(attempts, 0);
  assert.equal(h.page.data.replyAttachments.length, 0);

  selectOneImage(h.wx);
  await h.page.chooseConsultationAttachments();
  assert.equal(h.page.data.replyAttachments[0].status, 'failed');
  await assert.rejects(h.page.createLead('handoff_human', { contactMethod: 'online' }), /未上传成功/);
  assert.equal(h.requests.length, 0);

  await h.page.retryConsultationAttachment({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(h.page.data.replyAttachments[0].status, 'ready');
  await h.page.createLead('handoff_human', { contactMethod: 'online' });
  assert.equal(h.requests.length, 1);
  assert.ok(h.requests[0].url.endsWith(unifiedPath));
  assert.deepEqual([...h.requests[0].data.attachments], [attachmentID]);
  assert.equal(h.page.data.replyAttachments.length, 0);
  assert.equal([...h.storage.keys()].some(key => key.startsWith('consultationAttachments:')), false);
});

test('未确认附件咨询重开后恢复原图编号和原幂等键，成功后清理草稿', async () => {
  const storage = new Map([['token', 'account-a']]);
  let sequence = 0;
  let keys;
  const upload = async () => receipt(attachmentID);
  const first = pageHarness({ storage, upload });
  keys = { consultationKey: () => `request_${++sequence}` };
  first.consultationRequests.consultationKey = keys.consultationKey;
  first.page.onLoad({ source: 'home_mascot' });
  selectOneImage(first.wx);
  await first.page.chooseConsultationAttachments();
  first.wx.request = options => {
    first.requests.push(options);
    options.success({ statusCode: 503, data: { code: 503, msg: '回包中断' } });
  };
  await assert.rejects(first.page.createLead('handoff_human', { contactMethod: 'online' }));
  const originalKey = first.requests[0].data.idempotency_key;
  assert.equal(originalKey, 'request_1');

  const reopened = pageHarness({ storage, upload });
  reopened.consultationRequests.consultationKey = keys.consultationKey;
  reopened.page.onLoad({ source: 'home_mascot' });
  assert.equal(reopened.page.data.replyAttachments[0].attachment_id, attachmentID);
  reopened.page.buildCompleteDemandText = () => '请根据现场图片继续咨询';
  await reopened.page.createLead('handoff_human', { contactMethod: 'online' });
  assert.equal(reopened.requests[0].data.idempotency_key, originalKey);
  assert.deepEqual([...reopened.requests[0].data.attachments], [attachmentID]);
  assert.equal([...storage.keys()].some(key => key.startsWith('consultationHandoff:')), false);
  assert.equal([...storage.keys()].some(key => key.startsWith('consultationAttachments:')), false);
});

test('切换账号会清掉当前附件草稿，旧账号迟到上传不能写回新页面', async () => {
  let resolveUpload;
  const h = pageHarness({
    upload: () => new Promise(resolve => { resolveUpload = resolve; }),
  });
  h.page.onLoad({ source: 'home_mascot' });
  selectOneImage(h.wx);
  const choosing = h.page.chooseConsultationAttachments();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.replyAttachments[0].status, 'uploading');
  h.storage.set('token', 'account-b');
  h.page.onShow();
  resolveUpload(receipt(attachmentID));
  await choosing;
  assert.equal(h.page.data.replyAttachments.length, 0);
  assert.equal(h.page.data.attachmentBusy, false);
  assert.deepEqual(h.redirects, ['/pages/customerservice/customerservice']);
});

function apiHarness() {
  let storageToken = 'account-a';
  const calls = [];
  const wx = {
    getStorageSync(key) { return key === 'token' ? storageToken : key === 'device_fingerprint' ? 'device' : ''; },
    uploadFile(options) { calls.push({ type: 'upload', options }); },
    downloadFile(options) { calls.push({ type: 'download', options }); },
  };
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/customer-service-requests.js'), 'utf8'), {
    module, exports: module.exports, wx,
    require(name) {
      if (name === './parameter') return {
        generateRequestParams: (token, body, requestPath, device) => ({ token, body, path: requestPath, device }),
        paramsToHeaders: value => value,
      };
      if (name === './deviceFingerprint') return { getCachedDeviceFingerprint: () => 'device' };
      throw new Error('Unexpected dependency ' + name);
    }, console, Promise,
  });
  return { api: module.exports, calls, wx, setToken(value) { storageToken = value; } };
}

test('附件上传按 multipart 单文件签名，拒绝不完整回执和换号后的迟到回执', async () => {
  const h = apiHarness();
  const uploading = h.api.uploadConsultationAttachment('wxfile://site.png');
  const upload = h.calls[0].options;
  assert.equal(upload.name, 'file');
  assert.equal(upload.filePath, 'wxfile://site.png');
  assert.ok(upload.url.endsWith('/requests/attachments'));
  assert.equal(upload.header.token, 'account-a');
  assert.equal(Object.keys(upload.header.body).length, 0);
  upload.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: receipt(attachmentID) }) });
  assert.equal((await uploading).attachment_id, attachmentID);

  const invalid = h.api.uploadConsultationAttachment('wxfile://site.png');
  h.calls[1].options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { attachment_id: attachmentID, status: 'ready' } }) });
  await assert.rejects(invalid, error => error.code === 'CONSULTATION_ATTACHMENT_INVALID_RESPONSE');

  const stale = h.api.uploadConsultationAttachment('wxfile://site.png');
  h.setToken('account-b');
  h.calls[2].options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: receipt(attachmentID) }) });
  await assert.rejects(stale, error => error.code === 'CONSULTATION_ACCOUNT_CHANGED');
});

test('缩略图与原图均通过当前账号授权下载，签名路径包含对应 variant', async () => {
  const h = apiHarness();
  const thumbnail = h.api.downloadConsultationAttachment(73, attachmentID, 'thumbnail');
  assert.match(h.calls[0].options.url, /\/73\/attachments\//);
  assert.match(h.calls[0].options.url, /variant=thumbnail/);
  assert.match(h.calls[0].options.header.path, /variant=thumbnail/);
  h.calls[0].options.success({ statusCode: 200, tempFilePath: '/tmp/thumb.png' });
  assert.equal(await thumbnail, '/tmp/thumb.png');

  const original = h.api.downloadConsultationAttachment(73, attachmentID, 'original');
  assert.match(h.calls[1].options.url, /variant=original/);
  h.calls[1].options.success({ statusCode: 200, tempFilePath: '/tmp/original.png' });
  assert.equal(await original, '/tmp/original.png');
});

test('原生客服 WXML 编译后保留输入区并显示附件状态', {
  skip: !process.env.WXML_COMPILER && '设置 WXML_COMPILER 后核对原生客服附件控件',
}, () => {
  const { execFileSync } = require('node:child_process');
  const h = pageHarness();
  const file = 'miniprogram/pages/customerservice/customerservice.wxml';
  const compiled = execFileSync(process.env.WXML_COMPILER, [file], {
    cwd: path.join(__dirname, '..'), encoding: 'utf8', timeout: 10000,
  });
  const context = { window: {}, console };
  vm.runInNewContext(compiled, context);
  const render = context.$gwx(file);
  const rendered = JSON.stringify(render({
    ...h.page.data,
    __profileAccessMounted: true,
    replyAttachments: [{
      local_id: 'local-1', tempFilePath: 'wxfile://site.png', name: '现场.png',
      status: 'ready', error: '', attachment_id: attachmentID,
    }],
  }));
  assert.match(rendered, /"class":"composer-add"/);
  assert.match(rendered, /随咨询提交/);
  assert.match(rendered, /提交人工咨询/);
  assert.match(rendered, /handoffHuman/);
  assert.match(rendered, /补图/);
  assert.match(rendered, /图片仅随人工咨询交给工作人员/);
});

test('选完图未发起人工提交时不恢复图片，不会带到别人的设计咨询', async () => {
  const first = pageHarness();
  first.page.onLoad({ source: 'designer_home', designer_user_id: 73 });
  selectOneImage(first.wx);
  await first.page.chooseConsultationAttachments();
  first.page.onUnload();
  for (const id of [73, 74]) {
    const h = pageHarness({ storage: first.storage });
    h.page.onLoad({ source: 'designer_home', designer_user_id: id });
    assert.equal(h.page.data.replyAttachments.length, 0);
  }
});

test('未确认带图咨询只在原业务对象恢复，同一账号刷新登录后沿用原请求，草稿不保存明文凭据、联系方式和原话', async () => {
  const storage = new Map([['token', 'token-initial'], ['userInfo', { id: 17, token: 'token-initial' }]]);
  const first = pageHarness({ storage });
  const target = { source: 'designer_home', designer_user_id: 73 };
  first.page.onLoad(target);
  selectOneImage(first.wx);
  await first.page.chooseConsultationAttachments();
  const method = { contactMethod: 'provided_phone', phone: '13800000007', callbackDueAt: '2027-01-02T17:00:00+08:00' };
  first.wx.request = options => {
    first.requests.push(options);
    options.success({ statusCode: 503, data: { code: 503, msg: '回包中断' } });
  };
  await assert.rejects(first.page.createLead('handoff_human', method));
  const other = pageHarness({ storage });
  other.page.onLoad({ ...target, designer_user_id: 74 });
  assert.equal(other.page.data.replyAttachments.length, 0);
  storage.set('token', 'refreshed');
  storage.set('userInfo', { id: 17, token: 'refreshed' });
  const reopened = pageHarness({ storage });
  reopened.consultationRequests.consultationKey = () => 'should_not_generate_a_new_key';
  reopened.page.onLoad(target);
  assert.equal(reopened.page.data.replyAttachments[0]?.attachment_id, attachmentID);
  const drafts = [...storage.entries()].filter(([key]) => key.startsWith('consultation'));
  assert.doesNotMatch(JSON.stringify(drafts), /13800000007|token-initial|现场图片继续咨询|wxfile:/);
  await reopened.page.createLead('handoff_human', method);
  assert.equal(reopened.requests[0].data.idempotency_key, first.requests[0].data.idempotency_key);
  assert.equal(reopened.requests[0].data.session_no, first.requests[0].data.session_no);
});

test('多选上传期间退出并切换账号时不再上传剩余图片', async () => {
  let finish, uploads = 0;
  const h = pageHarness({ upload: () => {
    uploads++;
    return uploads === 1 ? new Promise(resolve => { finish = resolve; }) : Promise.resolve(receipt(attachmentID));
  } });
  h.page.onLoad({ source: 'home_mascot' });
  h.wx.chooseMedia = options => options.success({ tempFiles: ['1', '2'].map(n => ({tempFilePath: 'wxfile://' + n, size: 1024})) });
  const choosing = h.page.chooseConsultationAttachments();
  await new Promise(resolve => setImmediate(resolve));
  h.page.onUnload();
  h.storage.set('token', 'account-b');
  finish(receipt(attachmentID));
  await choosing;
  assert.equal(uploads, 1);
});

test('有生成需求或对话历史时，随图提交仍保留当前输入的具体问题', async () => {
  const h = pageHarness();
  h.page.onLoad({source: 'home_mascot'});
  h.page.setData({inputText: '二层南窗需要多宽？'});
  selectOneImage(h.wx);
  await h.page.chooseConsultationAttachments();
  await h.page.createLead('handoff_human', {contactMethod: 'online'});
  assert.match(h.requests[0].data.question, /二层南窗需要多宽/);
  assert.match(h.requests[0].data.question, /请根据现场图片继续咨询/);
});
