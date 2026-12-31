'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const read = name => fs.readFileSync(path.join(root, name), 'utf8');

function loadMessageRoute() {
  const context = {
    exports: {},
    require: () => ({ request() {} }),
    Page() {},
    wx: {},
    console,
    Date,
    setTimeout,
    clearTimeout,
  };
  vm.runInNewContext(read('pages/messagecenter/messagecenter.js') + '\n;globalThis.consultationRouteForTest=consultationRoute;', context);
  return item => context.consultationRouteForTest(item);
}

function loadPage(overrides = {}) {
  let definition;
  const calls = [];
  let keySequence = 0;
  const wx = {
    getStorageSync(key) { return key === 'token' ? 'account-a' : ''; },
    navigateTo() {},
    showToast() {},
    showModal(options) { options.success({ confirm: true }); },
    hideShareMenu() {},
    previewImage() {},
  };
  const api = {
    consultationKey(prefix) { return `${prefix}_test_${++keySequence}`; },
    async listConsultationRequests() { return { list: [], total: 0 }; },
    async getConsultationRequest(id) { calls.push(['get', id]); return { id, status: 'processing', version: 4, messages: [] }; },
    async followUpConsultation(id, input) { calls.push(['followup', id, input]); return { id, status: 'processing', version: 5, messages: [] }; },
    async cancelConsultation(id, input) { calls.push(['cancel', id, input]); return { id, status: 'cancelled', version: 5 }; },
    async confirmConsultationResolved(id, input) { calls.push(['confirm', id, input]); return { id, status: 'resolved', version: 5 }; },
    async reopenConsultation(id, input) { calls.push(['reopen', id, input]); return { id, status: 'processing', version: 5 }; },
    async revokeConsultationContact(id, input) { calls.push(['revoke', id, input]); return { id, contact_method: 'online', version: 5 }; },
    async rescheduleConsultationCallback(id, input) { calls.push(['callback', id, input]); return { id, callback_status: 'scheduled', version: 5 }; },
    uploadConsultationAttachment(filePath) {
      calls.push(['upload', filePath]);
      return new Promise((resolve, reject) => wx.uploadFile({
        filePath,
        success(response) {
          try {
            const envelope = JSON.parse(response.data || '');
            if (response.statusCode === 200 && envelope.code === 0) resolve(envelope.data);
            else reject(new Error(envelope.msg || '图片上传失败'));
          } catch (error) { reject(error); }
        },
        fail: error => reject(Object.assign(new Error('图片上传失败，可点击重试'), { networkError: true, cause: error })),
      }));
    },
    downloadConsultationAttachment(id, attachmentID, variant) {
      return new Promise((resolve, reject) => wx.downloadFile({
        url: `/api/v1/miniprogram/customer-service/requests/${id}/attachments/${attachmentID}?variant=${variant}`,
        header: { token: 'account-a' },
        success(response) {
          if (response.statusCode === 200 && response.tempFilePath) resolve(response.tempFilePath);
          else reject(new Error('咨询图片加载失败，请重试'));
        },
        fail: error => reject(Object.assign(new Error('咨询图片加载失败，请重试'), { networkError: true, cause: error })),
      }));
    },
    ...overrides,
  };
  vm.runInNewContext(read('pages/customerservice/requests/requests.js'), {
    exports: {},
    Page(value) { definition = value; },
    require(name) {
      if (name.endsWith('/customer-service-requests')) return api;
      if (name.endsWith('/navigation-bar/navigation-bar')) return {};
      throw new Error(`Unexpected dependency: ${name}`);
    },
    wx,
    console,
    Date,
    Math,
    Promise,
    setTimeout,
    clearTimeout,
  });
  const page = {
    ...definition,
    data: { ...definition.data },
    setData(value) { Object.assign(this.data, value); },
  };
  return { page, calls, wx };
}

test('message center accepts only the exact numeric consultation route', () => {
  const route = loadMessageRoute();
  assert.equal(route({ kind: 'consultation_update', route_key: 'pages/customerservice/requests/requests?id=42' }), '/pages/customerservice/requests/requests?id=42');
  assert.equal(route({ kind: 'consultation_update', route_key: 'pages/customerservice/requests?id=42' }), '/pages/customerservice/requests/requests?id=42');
  for (const bad of [
    { kind: 'browse', route_key: 'pages/customerservice/requests/requests?id=42' },
    { kind: 'consultation_update', route_key: 'pages/customerservice/requests/requests?id=42&extra=1' },
    { kind: 'consultation_update', route_key: 'https://evil.example/pages/customerservice/requests/requests?id=42' },
    { kind: 'consultation_update', route_key: 'pages/customerservice/requests/requests?id=abc' },
    { kind: 'consultation_update', route_key: 'pages/customerservice/requests/requests?id=42#fragment' },
    { kind: 'consultation_update', route_key: 'pages\\customerservice\\requests?id=42' },
    { kind: 'consultation_update', route_key: 'pages/customerservice/requests/requests?id=0' },
  ]) assert.equal(route(bad), '', JSON.stringify(bad));
});

test('咨询列表和详情使用已注册的分包路由，旧消息 route_key 仍返回新路由', () => {
  const app=JSON.parse(read('app.json'));
  const pkg=app.subPackages.find(item=>item.root==='pages/customerservice');
  assert.ok(pkg.pages.includes('requests/requests'));
  for (const file of ['pages/my/my.js','pages/customerservice/customerservice.js','pages/customerservice/requests/requests.js']) {
    assert.doesNotMatch(read(file),/\/pages\/customerservice\/requests(?:['"?])/);
    assert.match(read(file),/\/pages\/customerservice\/requests\/requests/);
  }
  const route=loadMessageRoute();
  assert.equal(route({kind:'consultation_update',route_key:'pages/customerservice/requests?id=42'}),
    '/pages/customerservice/requests/requests?id=42');
});

test('my consultations loads by id, hides internal notes and formats public time', async () => {
  const { page } = loadPage({
    async getConsultationRequest(id) {
      return {
        id, status: 'processing', version: 4,
        messages: [
          { id: 1, visibility: 'public', sender_type: 'staff', body: '公开回复', created_at: '2026-12-31T02:00:00Z' },
          { id: 2, visibility: 'internal', sender_type: 'staff', body: '内部备注', created_at: '2026-12-31T02:01:00Z' },
        ],
      };
    },
  });
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  assert.equal(page.data.consultation.id, 42);
  assert.deepEqual(page.data.consultation.messages.map(item => item.body), ['公开回复']);
  assert.match(page.data.consultation.messages[0].created_text, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
});

test('follow-up keeps version and idempotency on failed retry, then uses a new key after success', async () => {
  let attempts = 0;
  const { page, calls } = loadPage({
    async followUpConsultation(id, input) {
      attempts++;
      calls.push(['followup', id, input]);
      if (attempts === 1) throw Object.assign(new Error('network'), { networkError: true });
      return { id, status: 'processing', version: 5, messages: [] };
    },
  });
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  page.setData({ replyText: '请继续说明窗户做法' });
  await page.sendFollowUp();
  assert.ok(page.data.error);
  page.data.actionBusy = false;
  await page.sendFollowUp();
  const first = calls.filter(row => row[0] === 'followup')[0];
  const retry = calls.filter(row => row[0] === 'followup')[1];
  assert.equal(retry[2].idempotency_key, first[2].idempotency_key);
  assert.equal(retry[2].version, 4);
  page.data.consultation.version = 5;
  page.setData({ replyText: '请再补充排水做法' });
  await page.sendFollowUp();
  const next = calls.filter(row => row[0] === 'followup')[2];
  assert.notEqual(next[2].idempotency_key, first[2].idempotency_key);
});

test('reading a notification never marks the consultation resolved', async () => {
  const { page, calls } = loadPage();
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  assert.equal(calls.filter(row => row[0] === 'confirm').length, 0);
  assert.equal(page.data.consultation.status, 'processing');
  assert.equal(page.data.canConfirmResolved, false);
});

test('cancel, reopen, contact revocation and callback reschedule are explicit commands', async () => {
  const { page, calls } = loadPage();
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  page.data.actionBusy = false;
  await page.cancelConsultation();
  assert.equal(calls.find(row => row[0] === 'cancel')[2].version, 4);

  page.data.consultation.status = 'resolved';
  page.data.consultation.can_reopen = true;
  page.data.consultation.resolution_confirmed_at = '2026-12-31T10:00:00+08:00';
  page.data.actionBusy = false;
  await page.reopenConsultation();
  assert.ok(calls.some(row => row[0] === 'reopen'));

  page.data.consultation.contact_method = 'provided_phone';
  page.data.consultation.contact_revoked_at = null;
  page.data.consultation.can_revoke = true;
  page.data.actionBusy = false;
  await page.revokeContact('request');
  assert.ok(calls.some(row => row[0] === 'revoke' && row[2].scope === 'request'));

  page.data.consultation.status = 'processing';
  page.data.consultation.callback_status = 'no_answer';
  page.data.consultation.callback_due_at = '2026-12-31T10:00:00+08:00';
  page.data.consultation.can_reschedule = true;
  page.data.callbackDate = '2027-01-01';
  page.data.callbackTime = '10:00';
  page.data.actionBusy = false;
  await page.saveCallbackReschedule();
  const callback = calls.find(row => row[0] === 'callback');
  assert.equal(callback[2].consent, true);
  assert.equal(callback[2].due_at, '2027-01-01T10:00:00+08:00');
});

test('我的咨询按单号去重，翻页时新单插入不重复展示上一页末行', async () => {
  const { page } = loadPage({
    async listConsultationRequests({ page }) {
      if (page === 1) return { list: Array.from({ length: 20 }, (_, i) => ({ id: 22 - i })), total: 22 };
      return { list: [{ id: 3 }, { id: 2, latest_public_reply: '第二页的回复' }, { id: 1 }], total: 23 };
    },
  });
  page.onLoad({});
  await page.loadConsultation(true);
  page.onLoadMore();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(Array.from(page.data.requests, item => item.id), Array.from({ length: 22 }, (_, i) => 22 - i));
  assert.equal(page.data.requests[20].latest_public_reply, '第二页的回复');
  assert.equal(page.data.hasMore, false);
});

test('pagination failure rolls back the page so the same page can be retried', async () => {
  let pageCalls = 0;
  const { page } = loadPage({
    async listConsultationRequests({ page }) {
      pageCalls++;
      if (page === 2) throw new Error('network');
      return { list: [{ id: page, status: 'pending', question: 'q' }], total: 21 };
    },
  });
  page.onLoad({});
  await page.loadConsultation(true);
  page.data.loading = false;
  page.onLoadMore();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page._page, 1);
  assert.ok(page.data.error);
});

const attachment = id => ({
  attachment_id: id, name: '现场原图.png', mime_type: 'image/png', file_size: 1024,
  width: 800, height: 600, sha256: 'a'.repeat(64), status: 'bound',
});

test('咨询选图取消不上传，上传失败保留本张供重试且不产生追问', async () => {
  const { page, calls, wx } = loadPage();
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  wx.chooseMedia = options => options.fail({ errMsg: 'chooseMedia:fail cancel' });
  await page.chooseReplyAttachments();
  assert.equal(calls.some(row => row[0] === 'upload'), false);
  assert.equal(page.data.replyAttachments.length, 0);

  wx.chooseMedia = options => options.success({ tempFiles: [{ tempFilePath: 'wxfile://site.png', size: 1024 }] });
  wx.uploadFile = options => options.fail({ errMsg: 'uploadFile:fail network' });
  await page.chooseReplyAttachments();
  assert.equal(page.data.replyAttachments.length, 1);
  assert.equal(page.data.replyAttachments[0].status, 'failed');
  assert.ok(page.data.attachmentError);
  assert.equal(calls.some(row => row[0] === 'followup'), false);

  wx.uploadFile = options => options.success({
    statusCode: 200,
    data: JSON.stringify({ code: 0, data: { attachment_id: attachment('ca_00000000000000000000000000000001').attachment_id,
      name: '现场原图.png', mime_type: 'image/png', file_size: 1024, width: 800, height: 600,
      sha256: 'a'.repeat(64), status: 'ready' } }),
  });
  await page.retryReplyAttachment({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.replyAttachments[0].status, 'ready');
  await page.sendFollowUp();
  const sent = calls.find(row => row[0] === 'followup');
  assert.equal(sent[2].body, '');
  assert.deepEqual([...sent[2].attachments], ['ca_00000000000000000000000000000001']);
  assert.equal(page.data.replyAttachments.length, 0);
});

test('追问中任何一张图失败均保留整份草稿，移除失败图后才可发出', async () => {
  const ready = { status: 'ready', attachment_id: 'ca_00000000000000000000000000000007' };
  const failed = { status: 'failed', tempFilePath: 'wxfile://failed.png' };
  for (const [replyText, replyAttachments] of [['请看附件', [failed]], ['', [ready, failed]]]) {
    const { page, calls, wx } = loadPage();
    const toasts = [];
    wx.showToast = item => toasts.push(item.title);
    page.onLoad({ id: '42' });
    await page.loadConsultation();
    page.setData({ replyText, replyAttachments });
    await page.sendFollowUp();
    assert.equal(calls.some(row => row[0] === 'followup'), false);
    assert.match(toasts.at(-1), /重试或移除/);
    assert.deepEqual(page.data.replyAttachments, replyAttachments);
    assert.equal(page.data.replyText, replyText);
    page.removeReplyAttachment({ currentTarget: { dataset: { index: replyAttachments.length - 1 } } });
    await page.sendFollowUp();
    assert.equal(calls.filter(row => row[0] === 'followup').length, 1);
    assert.equal(page.data.replyAttachments.length, 0);
  }
});

test('追问带首尾空白和图，提交中不能删除图片，成功后清空已发送的草稿', async () => {
  const { page, calls } = loadPage();
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  const ready = { status: 'ready', attachment_id: 'ca_00000000000000000000000000000008' };
  page.setData({ replyText: '  请看现场图  ', replyAttachments: [ready] });
  const sending = page.sendFollowUp();
  page.removeReplyAttachment({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.replyAttachments.length, 1);
  await sending;
  const input = calls.find(row => row[0] === 'followup')[2];
  assert.equal(input.body, '请看现场图');
  assert.deepEqual([...input.attachments], [ready.attachment_id]);
  assert.equal(page.data.replyText, '');
  assert.equal(page.data.replyAttachments.length, 0);
  await page.sendFollowUp();
  assert.equal(calls.filter(row => row[0] === 'followup').length, 1);
});

test('页面退出或账号变更时中止追问批量上传，不再上传下一张', async () => {
  for (const leave of ['unload', 'switch']) {
    const uploads = [];
    let finish;
    const { page, wx } = loadPage({
      async uploadConsultationAttachment(file) {
        uploads.push(file);
        if (uploads.length === 1) await new Promise(resolve => { finish = resolve; });
        return attachment('ca_00000000000000000000000000000009');
      },
    });
    page.onLoad({ id: '42' });
    await page.loadConsultation();
    wx.chooseMedia = options => options.success({ tempFiles: [
      { tempFilePath: 'wxfile://first.png', size: 1024 },
      { tempFilePath: 'wxfile://second.png', size: 1024 },
    ] });
    const choosing = page.chooseReplyAttachments();
    if (leave === 'unload') page.onUnload();
    else wx.getStorageSync = key => key === 'token' ? 'account-b' : '';
    finish();
    await choosing;
    assert.deepEqual(uploads, ['wxfile://first.png']);
  }
});

test('同单附件回看使用当前账号授权下载，迟到下载不能写入换号后的页面', async () => {
  const item = attachment('ca_00000000000000000000000000000002');
  let finishDownload;
  let token = 'account-a';
  const { page, calls, wx } = loadPage({
    async getConsultationRequest(id) {
      return { id, status: 'processing', version: 4,
        messages: [{ id: 1, visibility: 'public', sender_type: 'customer', body: '', attachments: [item], created_at: '2026-12-31T02:00:00Z' }] };
    },
  });
  wx.getStorageSync = key => key === 'token' ? token : '';
  wx.downloadFile = options => {
    calls.push(['download', options.url, options.header]);
    finishDownload = () => options.success({ statusCode: 200, tempFilePath: '/tmp/original-consultation.png' });
  };
  page.onLoad({ id: '42' });
  const loading = page.loadConsultation();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(finishDownload);
  assert.match(calls.find(row => row[0] === 'download')[1], /[?&]variant=thumbnail/);
  assert.ok(calls.find(row => row[0] === 'download')[2].token);
  token = 'account-b';
  finishDownload();
  await loading;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.consultation.messages[0].attachments[0].local_url, '');
});

test('附件原图点击后先下载原图再预览，不使用缩略图代替', async () => {
  const item = { ...attachment('ca_00000000000000000000000000000003'), local_url: '/tmp/thumb.png' };
  const previews = [];
  const { page, calls, wx } = loadPage({
    async getConsultationRequest(id) {
      return { id, status: 'processing', version: 4,
        messages: [{ id: 1, visibility: 'public', sender_type: 'customer', body: '', attachments: [item], created_at: '2026-12-31T02:00:00Z' }] };
    },
    async downloadConsultationAttachment(id, attachmentID, variant) {
      calls.push(['download', id, attachmentID, variant]);
      return '/tmp/original-consultation.png';
    },
  });
  wx.previewImage = options => previews.push(options);
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  await page.openAttachment({ currentTarget: { dataset: { attachmentId: item.attachment_id } } });
  assert.equal(calls.find(row => row[0] === 'download' && row[3] === 'original')[3], 'original');
  assert.equal(previews[0].current, '/tmp/original-consultation.png');
  assert.equal(previews[0].urls.length, 1);
  assert.equal(previews[0].urls[0], '/tmp/original-consultation.png');
});

test('追问选图超过大小限制不上传，九张上限和移除失败项可继续编辑', async () => {
  const { page, calls, wx } = loadPage();
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  wx.chooseMedia = options => options.success({ tempFiles: [{ tempFilePath: 'wxfile://large.png', size: 10 * 1024 * 1024 + 1 }] });
  wx.uploadFile = () => { throw new Error('oversize must not upload'); };
  await page.chooseReplyAttachments();
  assert.equal(page.data.replyAttachments[0].status, 'failed');
  assert.match(page.data.replyAttachments[0].error, /10 MiB/);
  assert.equal(calls.some(row => row[0] === 'upload'), false);
  page.removeReplyAttachment({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.replyAttachments.length, 0);

  page.setData({
    replyAttachments: Array.from({ length: 9 }, (_, index) => ({
      local_id: `ready-${index}`, tempFilePath: `wxfile://${index}.png`, name: `${index}.png`, status: 'ready',
      attachment_id: `ca_${String(index + 1).padStart(32, '0')}`,
    })),
  });
  let opened = false;
  wx.chooseMedia = () => { opened = true; };
  await page.chooseReplyAttachments();
  assert.equal(opened, false);
});

test('追问页换号后清空附件，旧账号迟到上传回执不能写回', async () => {
  let token = 'account-a';
  let finishUpload;
  const { page, calls, wx } = loadPage();
  wx.getStorageSync = key => key === 'token' ? token : '';
  wx.chooseMedia = options => options.success({ tempFiles: [{ tempFilePath: 'wxfile://old.png', size: 1024 }] });
  wx.uploadFile = options => {
    calls.push(['upload', options.filePath]);
    finishUpload = () => options.success({
      statusCode: 200,
      data: JSON.stringify({ code: 0, data: { ...attachment('ca_00000000000000000000000000000005'), status: 'ready' } }),
    });
  };
  page.onLoad({ id: '42' });
  await page.loadConsultation();
  const choosing = page.chooseReplyAttachments();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(finishUpload);
  token = 'account-b';
  page.onShow();
  finishUpload();
  await choosing;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.replyAttachments.length, 0);
  assert.equal(page.data.attachmentBusy, false);
});

test('my page only adds the consultation service without replacing the existing layout', () => {
  const my = read('pages/my/my.js');
  const template = read('pages/my/my.wxml');
  assert.match(my, /action: 'consultations', label: '我的咨询'/);
  assert.match(template, /账号与服务/);
  assert.doesNotMatch(template, /我的咨询[\s\S]*设计师工作台/);
});

test('本期客服入口不再直接拉起企业微信或使用原生客服按钮', () => {
  const entries = [
    'pages/index/index', 'pages/topupcenter/topupcenter', 'pages/designerhome/designerhome',
    'pages/real/real', 'pages/aicostresult/aicostresult', 'pages/renovationbudget/result',
    'pages/generatedetails/generatedetails', 'pages/report/reader', 'pages/customerservice/customerservice',
  ];
  const sourceOnly = new Set(['pages/report/reader']);
  for (const entry of entries) {
    for (const extension of ['ts', 'js']) {
      assert.doesNotMatch(read(`${entry}.${extension}`), /tryOpenCustomerServiceDirect|openEnterpriseCustomerServiceChat|wx\.openCustomerServiceChat/, `${entry}.${extension}`);
    }
    if (!sourceOnly.has(entry)) assert.doesNotMatch(read(`${entry}.wxml`), /open-type="contact"|bindcontact=/, entry);
  }
  assert.match(read('pages/generatedetails/generatedetails.wxml'), /data-action="support"[^>]*>咨询完整方案</);
  assert.doesNotMatch(read('pages/generatedetails/generatedetails.wxml'), /添加微信获取完整方案/);
});

test('原生 WXML 编译后按账号门禁呈现咨询列表和详情操作', {
  skip: !process.env.WXML_COMPILER && '设置 WXML_COMPILER 后核对原生咨询页面',
}, () => {
  const { execFileSync } = require('node:child_process');
  const file = 'miniprogram/pages/customerservice/requests/requests.wxml';
  const compiled = execFileSync(process.env.WXML_COMPILER, [file], {
    cwd: path.join(__dirname, '..'), encoding: 'utf8', timeout: 10000,
  });
  const context = { window: {}, console };
  vm.runInNewContext(compiled, context);
  const render = context.$gwx(file);
  const locked = JSON.stringify(render({ __profileAccessMounted: false }));
  assert.doesNotMatch(locked, /我的咨询|咨询编号|提交追问/);

  const common = {
    __profileAccessMounted: true, loginRequired: false, loading: false, error: '',
    hasMore: false, requests: [],
  };
  const list = JSON.stringify(render({
    ...common,
    requests: [{
      id: 73, consultation_no: 'CS-20261230-0073', status_label: '处理中',
      question: '请帮我看一下三层面宽十二米的布局', kind_label: '建房设计咨询',
      created_text: '2026-12-30 19:30', owner_text: '平台顾问', latest_public_reply: '二层原图已核对',
    }],
  }));
  assert.match(list, /我的咨询/);
  assert.match(list, /CS-20261230-0073/);
  assert.match(list, /新建咨询/);
  assert.match(list, /最近回复：二层原图已核对/);

  const detail = JSON.stringify(render({
    ...common,
    consultationId: 73,
    consultation: {
      id: 73, consultation_no: 'CS-20261230-0073', status_label: '处理中',
      question: '请帮我看一下三层面宽十二米的布局', kind_label: '建房设计咨询',
      source_label: '设计师主页', owner_text: '平台顾问', created_text: '2026-12-30 19:30',
      contact_label: '仅在线沟通', first_response_text: '2026-12-30 19:42',
      messages: [{
        id: 1, sender_type: 'staff', sender_name: '原接待甲', body: '已收到，我们先核对尺寸。', created_text: '2026-12-30 19:42',
        attachments: [{ attachment_id: attachment('ca_00000000000000000000000000000004').attachment_id, local_url: '', load_error: '' }],
      }],
      can_reply: true, can_cancel: true, can_reopen: false, can_confirm_resolved: false,
      can_revoke: false, can_reschedule: false,
    },
    replyText: '', replyAttachments: [], attachmentBusy: false, attachmentError: '', openingAttachment: '',
  }));
  assert.match(detail, /沟通记录/);
  assert.match(detail, /原接待甲/);
  assert.match(detail, /已收到，我们先核对尺寸/);
  assert.match(detail, /提交追问/);
  assert.match(detail, /取消咨询/);
  assert.match(detail, /查看原图/);
  assert.match(detail, /添加图片/);

  for (const closed of [
    {label:'已提交解决结果', reopen:true, confirm:true},
    {label:'已取消', reopen:false, confirm:false},
  ]) {
    const rendered = JSON.stringify(render({
      ...common,
      consultationId: 73,
      consultation: {
        id: 73, consultation_no: 'CS-20261230-0073', status_label: closed.label,
        question: '已结束咨询', kind_label: '建房设计咨询', source_label: '设计师主页',
        owner_text: '平台顾问', created_text: '2026-12-30 19:30', contact_label: '仅在线沟通',
        messages: [{id:1,sender_type:'staff',body:'历史解决结果',created_text:'2026-12-30 19:42',
          attachments:[{attachment_id:attachment('ca_00000000000000000000000000000004').attachment_id,local_url:'',load_error:''}]}],
        can_reply:false, can_cancel:false, can_reopen:closed.reopen,
        can_confirm_resolved:closed.confirm, can_revoke:false, can_reschedule:false,
      },
      replyText:'', replyAttachments:[], attachmentBusy:false, attachmentError:'', openingAttachment:'',
    }));
    assert.doesNotMatch(rendered, /提交追问|添加图片|取消咨询/);
    assert.match(rendered, /历史解决结果/);
    assert.match(rendered, /查看原图/);
    if (closed.reopen) assert.match(rendered, /重新打开/);
    if (closed.confirm) assert.match(rendered, /确认已经解决/);
  }
});

test('GV005 两个撤回按钮按真实事件区分范围，取消零写入', async () => {
  for (const scope of ['request','all']) {
    const { page, calls, wx } = loadPage();
    page.onLoad({ id:'42' });
    await page.loadConsultation();
    page.data.consultation.can_revoke = true;
    page.data.actionBusy = false;
    const event = {currentTarget:{dataset:{scope}}};
    for (const confirm of [false,true]) {
      wx.showModal = options => {
        assert.match(options.title, scope==='all' ? /全部/ : /本单/);
        assert.match(options.content, scope==='all' ? /所有未完成/ : /不影响其他/);
        options.success({confirm});
      };
      page.revokeContact(event);
      await new Promise(resolve=>setImmediate(resolve));
      assert.deepEqual(calls.filter(x=>x[0]==='revoke').map(x=>x[2].scope),confirm ? [scope] : []);
    }
  }
});

test('GV036 公开回复、结果待确认和客户确认分开显示，重开清除确认',async()=>{
 let item;
 const {page}=loadPage({async getConsultationRequest(id){return {id,version:1,...item};}});
 page.onLoad({id:'42'});
 for(const [status,confirmed,label,confirm] of [['awaiting_customer',null,'待你补充',false],['resolved',null,'处理结果待确认',true],['resolved','2026-12-31T03:30:00Z','已确认解决',false],['processing',null,'处理中',false]]){
  item={status,resolution_confirmed_at:confirmed};await page.loadConsultation();
  assert.equal(page.data.consultation.status_label,label);
  assert.equal(page.data.canConfirmResolved,confirm);
 }
});
