'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram/pages');
const advisor = './customerservice/customerservice';
const requests = './customerservice/requests/requests';
const my = './my/my';
const inbox = './messagecenter/messagecenter';
const settings = './settings/settings';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const native = fs.existsSync(compiler) ? test : test.skip;
let runtime;
function render(file, data) {
  if (!runtime) {
    const files = [advisor, requests, my, inbox, settings].map(file => file + '.wxml');
    runtime = vm.createContext({ window: {}, console });
    vm.runInContext(execFileSync(compiler, files, {
      cwd: root, encoding: 'utf8', timeout: 10000, maxBuffer: 8 * 1024 * 1024,
    }), runtime);
  }
  return runtime.$gwx(file + '.wxml')({ ...data, __profileAccessMounted: true });
}
function content(node) {
  return node && typeof node === 'object' ? (node.children || []).map(content).join('') : String(node ?? '');
}
function mount(file, wx = {}) {
  let page;
  const helpers = { resolveAssetPath: value => value, blockUnsafeText: () => false };
  vm.runInNewContext(fs.readFileSync(path.join(root, file + '.js'), 'utf8'), {
    exports: {}, require: () => helpers, Page: value => { page = value; },
    wx: { getStorageSync: () => 'current', showToast() {}, ...wx },
    console, setTimeout, clearTimeout,
  });
  page.setData = patch => Object.assign(page.data, patch);
  page.touchFlow = page.recordEvent = () => {};
  return page;
}

native('A01 三种起点各有简单说明，无历史数据时不显示未读或虚构客户', () => {
  const page = mount(advisor);
  const text = content(render(advisor, { ...page.data, advisorWelcome: true }));
  assert.match(text, /近期准备建房.*选层数、户型和风格.*先看看案例.*浏览模板广场.*还没想清楚.*从家里几口人聊起/);
  assert.match(text, /找人工.*我的咨询/);
  assert.doesNotMatch(text, /有新回复|继续上次咨询/);
});

test('D01 原生三选明确在线会提交、回电还需确认，取消后没有写入', async () => {
  let sheet;
  const page = mount(advisor, { showActionSheet: options => { sheet = options; options.fail(); } });
  page.createLead = () => assert.fail('取消不应创建咨询');
  await page.handoffHuman();
  assert.match(sheet.alertText, /怎么联系你/);
  assert.equal(sheet.itemColor, '#744125');
  assert.match(sheet.itemList[0], /提交在线咨询.*不打电话/);
  assert.match(sheet.itemList[1], /账号手机号.*选时间/);
  assert.match(sheet.itemList[2], /填写.*号码.*仅本单/);
  assert.equal(page.handoffPending, false);
});

native('D02 自填号码只展示掩码，模板来源也能选时，取消清掉掩码', async () => {
  const page = mount(advisor, {
    showActionSheet: options => options.success({ tapIndex: 2 }),
    showModal: options => options.success({ confirm: true, content: '13800001234' }),
  });
  page.templateConsultation = {};
  page.setData({ source: 'template_budget', inputText: '这套方案能加一层吗？' });
  page.createLead = () => assert.fail('选时取消不应创建咨询');
  const pending = page.handoffHuman();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.callbackEditorVisible, true);
  const text = content(render(advisor, page.data));
  assert.match(text, /本次填写.*138 \*\*\*\* 1234.*预约日期.*回电时间.*北京时间/);
  assert.match(text, /仅.*本单.*长期业务联系/);
  assert.doesNotMatch(JSON.stringify(page.data), /13800001234/);
  page.cancelCallbackTime();
  await pending;
  assert.doesNotMatch(JSON.stringify(page.data), /\*\*\*\* 1234/);
});

native('E02 未核对到结果先查原单，返回顾问保留原草稿与重试提示', async () => {
  const page = mount(advisor, {
    showActionSheet: options => options.success({ tapIndex: 0 }), showModal() {},
  });
  page.buildCompleteDemandText = () => '';
  page.setData({ inputText: '如何调整入口', replyAttachments: [{ status: 'ready', attachment_id: 'image1' }] });
  page.createLead = async () => { throw Object.assign(new Error('测试回执未收到'), { statusCode: 503 }); };
  await page.handoffHuman();
  const result = render(advisor, page.data);
  assert.match(content(result), /还没核对到结果.*如何调整入口.*仅在线咨询.*1 张图片.*请先查原单.*去我的咨询核对.*返回顾问/);
  assert.doesNotMatch(JSON.stringify(result), /bindtap":"handoffHuman|咨询已进入站内处理/);
  page.backToAdvisor();
  assert.equal(page.data.receiptUncertain, true);
  assert.equal(page.data.inputText, '如何调整入口');
  assert.equal(page.data.replyAttachments.length, 1);
  assert.match(content(render(advisor, page.data)), /待核对.*提交人工咨询/);
});

native('F01 首屏只展示一份问题和真实状态，展开资料可复制编号，换单或换账号自动收起', () => {
  let token = 'first', copied = '';
  const page = mount(requests, { getStorageSync: () => token, hideShareMenu() {}, setClipboardData: entry => { copied = entry.data; } });
  page.onLoad({ id: '42' });
  const question = '二层阳台能改成露台吗？';
  const request = { id: 42, consultation_no: 'ZX42', question, status: 'pending', kind: 'design_consultation',
    source: 'home_mascot', source_version: 4, contact_method: 'online', created_at: '2026-12-31T09:00:00Z',
    messages: [{ id: 1, sender_type: 'customer', visibility: 'public', body: question, source_version: 4 },
      { id: 2, visibility: 'internal', body: '不公开的内容' }] };
  page.applyConsultation(request);
  const renderPage = () => content(render(requests, page.data));
  const compact = renderPage();
  assert.equal(compact.split(question).length - 1, 1);
  assert.match(compact, /待分配.*我的咨询.*刷新.*咨询资料.*发送/);
  assert.doesNotMatch(compact, /首条公开回复|暂无|ZX42|提交入口|只展示客户可见|不公开的内容|最多 9 张/);
  page.toggleInfo();
  assert.match(renderPage(), /ZX42.*复制.*建房设计咨询.*首页顾问.*V4.*仅在线沟通/);
  assert.doesNotMatch(renderPage(), /首条公开回复|暂无/);
  page.copyNumber();
  assert.equal(copied, 'ZX42');
  page.applyConsultation({ ...request, first_response_at: '2026-12-31T09:06:00Z' });
  assert.match(renderPage(), /首条公开回复/);
  page.applyConsultation({ ...request, source_version: undefined, version: 13, context: { content_version: 3 } });
  assert.match(renderPage(), /来源版本V3/);
  assert.doesNotMatch(renderPage(), /V13/);
  page.applyConsultation({ ...request, context: { budget_version: 3 } });
  assert.match(renderPage(), /来源版本V4/);
  page.applyConsultation({ ...request, id: 43, consultation_no: 'ZX43' });
  assert.doesNotMatch(renderPage(), /ZX43/);
  page.onLoad({ id: '43' });
  page.toggleInfo();
  page.loadConsultation = () => {};
  token = 'second';
  page.onShow();
  assert.equal(page.data.infoOpen, false);
  assert.equal(page.data.consultation, null);
  page.copyNumber();
  assert.equal(copied, 'ZX42');
});

native('F01 原问题与首条不一致时保留两者、历史图片和各自版本，编辑不覆盖草稿', () => {
  const page = mount(requests);
  page.onLoad({ id: '42' });
  const request = { id: 42, question: '原始需求', status: 'awaiting_customer', contact_method: 'online', source_version: 3 };
  page.applyConsultation(request);
  assert.match(content(render(requests, page.data)), /原始需求/);
  page.loadAttachmentThumbnails = () => {};
  page.applyConsultation({ ...request, messages: [
    { id: 1, sender_type: 'customer', visibility: 'public', body: '后来补充', source_version: 2, attachments: [{ attachment_id: 'photo' }] },
    { id: 2, sender_type: 'staff', visibility: 'public', body: '请核对', sender_name: '张顾问' },
  ] });
  page.onReplyInput({ detail: { value: '未发送的草稿' } });
  page.toggleInfo();
  page.setData({ replyAttachments: [{ local_id: 'a1', status: 'failed' }] });
  const tree = render(requests, page.data);
  assert.match(content(tree), /待你补充.*V3.*原始需求.*V2.*后来补充.*查看原图.*张顾问.*请核对.*最多 9 张.*重试/);
  assert.match(JSON.stringify(tree), /retryReplyAttachment/);
  assert.match(JSON.stringify(tree), /removeReplyAttachment/);
  assert.match(JSON.stringify(tree), /send-reply primary-action/, '微信选图重试时仍可定位原提交按钮');
  assert.match(content(tree), /点击重试.*补图/, '上传后补图按钮排在预览图右边');
  assert.equal(JSON.stringify(tree).split('chooseReplyAttachments').length - 1, 1);
  assert.equal(page.data.replyText, '未发送的草稿');
});

native('F01 长问题和同文追问各保留一次，输入区随键盘收放，不能因查看资料丢失输入', () => {
  const page = mount(requests);
  page.onLoad({ id: '42' });
  const question = '房屋开间'.repeat(250) + '\n二楼能加阳台吗？';
  const message = { sender_type: 'customer', body: question, visibility: 'public' };
  page.applyConsultation({ id: 42, status: 'processing', contact_method: 'online', question,
    messages: [{ ...message, id: 1 }, { ...message, id: 2 }] });
  page.onReplyInput({ detail: { value: '草稿' } });
  page.onKeyboardChange({ detail: { height: 268 } });
  page.toggleInfo();
  const tree = render(requests, page.data);
  assert.equal(content(tree).split(question).length - 1, 2);
  assert.match(JSON.stringify(tree), /bottom: 268px/);
  assert.equal(JSON.stringify(tree).split('sendFollowUp').length - 1, 1);
  page.onReplyBlur();
  assert.equal(page.data.keyboardHeight, 0);
  assert.equal(page.data.replyText, '草稿');
  assert.doesNotMatch(content(tree), /等待平台分配/);
});

native('咨询列表无文字问题可按类型进入，已确认解决和已取消不会再提示等待分配', () => {
  const page = mount(requests);
  page.onLoad({});
  const requestsList = ['resolved', 'cancelled'].map((status, index) => {
    page.applyConsultation({ id: index + 1, status, kind: 'support', consultation_no: 'ZX' + index,
      contact_method: 'online', resolution_confirmed_at: !index ? '2026-12-31T08:00:00Z' : null });
    return page.data.consultation;
  });
  const tree = render(requests, { ...page.data, loading: false, consultation: null, requests: requestsList, total: 2 });
  assert.match(content(tree), /全部咨询 · 2.*已确认解决.*售后与账号支持.*已取消.*售后与账号支持/);
  assert.doesNotMatch(content(tree), /等待平台分配|暂无/);
  assert.equal(content(tree).split('查看详情').length - 1, 2);
  assert.equal(JSON.stringify(tree).split('openDetail').length - 1, 2);
});

native('F02 当前预约按北京时间显示，确认按钮回显新时间，撤回两种范围分别解释', () => {
  const page = mount(requests);
  page.onLoad({ id: '42' });
  page.applyConsultation({ id: 42, status: 'processing', contact_method: 'provided_phone',
    callback_status: 'scheduled', callback_due_at: '2027-01-05T22:00:00Z' });
  page.toggleCallbackEditor();
  page.setData({ callbackDate: '2027-01-07', callbackTime: '15:30' });
  const text = content(render(requests, page.data));
  assert.match(text, /当前预约.*北京时间.*2027-01-06 06:00.*本次号码回电/);
  assert.match(text, /新日期.*新时间.*确认改到 2027-01-07 15:30/);
  assert.match(text, /撤回本单.*不影响其他预约.*撤回全部.*长期授权.*所有未完成/);
  page.applyConsultation({ id: 42, status: 'processing', contact_method: 'online', callback_status: 'none' });
  assert.doesNotMatch(content(render(requests, page.data)), /修改回电时间|撤回本单|撤回全部/);
});

test('G03 撤销前显示原问题、编号与状态，保留或切单后确认都不写入', () => {
  let dialog;
  const page = mount(requests, { showModal: options => { dialog = options; } });
  page.onLoad({ id: '42' });
  page.applyConsultation({ id: 42, consultation_no: 'ZX42', question: '阳台能改吗？', status: 'pending' });
  page.runAction = () => assert.fail('不应撤销');
  page.cancelConsultation();
  assert.match(dialog.content, /阳台能改吗？.*ZX42.*待分配.*不能再追问/s);
  assert.equal(dialog.confirmText, '确认撤销');
  assert.equal(dialog.cancelText, '保留咨询');
  assert.equal(dialog.cancelColor, '#5f564e');
  dialog.success({ confirm: false });
  page.cancelConsultation();
  page.applyConsultation({ id: 43, status: 'accepted' });
  dialog.success({ confirm: true });
  page.applyConsultation({ id: 44, consultation_no: 'ZX44', question: '长问题\n'.repeat(80), status: 'processing' });
  page.cancelConsultation();
  assert.equal(dialog.content.split('\n').length, 3);
  assert.match(dialog.content, /…\nZX44 · 处理中。\n.*不能再追问/);
});

test('咨询资料和回电、授权、消息入口沿用棕色操作，图片不附加彩色底', () => {
  const read = file => fs.readFileSync(path.join(root, file), 'utf8');
  const colors = [advisor, requests, inbox, settings].map(file => read(file + '.scss')).join('\n');
  assert.doesNotMatch(colors, /#(?:e1f0fa|255e85|e8f0f6|e6f3ec|eff8fe|edf5fc|fce9e5|dcedfa|3178ab|0358c8)/i);
  for (const name of ['browse', 'build', 'fuzzy', 'pending', 'records', 'shield', 'stop-call', 'villa']) {
    const svg = read('customerservice/art/' + name + '.svg');
    assert.match(svg, /#744125|#5f564e/i);
  }
  assert.match(read(my + '.scss'), /\.care-entry\s*\{\s*background:\s*#f3efe9/);
});

native('我的咨询和消息中心使用不同图标，客户管理只强调可用的工作台入口', () => {
  const page = mount(my);
  const { serviceMenuItems } = page.data;
  const consultation = serviceMenuItems.find(item => item.action === 'consultations');
  assert.notEqual(consultation.icon, serviceMenuItems.find(item => item.action === 'message').icon);
  assert.match(consultation.meta, /客服回复/);
  const items = [{ action: 'customers', label: '客户意向' },
    { action: 'customerManagement', label: '客户管理' },
    { action: 'teamCustomers', label: '机构客户管理', available: false }];
  const output = JSON.stringify(render(my, { ...page.data, showWorkbenchSection: true, workbenchMenuItems: items }));
  assert.equal(output.split('care-entry').length - 1, 2);
  assert.match(output, /onWorkbenchMenuTap/);
  assert.match(output, /onAccountMenuTap/);
  assert.doesNotMatch(content(render(my, { ...page.data, showWorkbenchSection: false })), /客户管理/);
});

native('X03 仅未读、有效的咨询回复或待确认通知强调原单，不推断外显单号', () => {
  const item = { kind: 'consultation_update', notification_id: 'test', categoryLabel: '咨询进度',
    title: '你的咨询有新回复', body: '可将露台改成书房。', timeLabel: '10:30', route_key: 'pages/customerservice/requests?id=1' };
  const notice = patch => render(inbox, { messages: [{ ...item, ...patch }] });
  assert.match(content(notice({})), /咨询进度.*未读.*你的咨询有新回复.*可将露台改成书房。.*查看原咨询/);
  assert.match(JSON.stringify(notice({})), /care-priority/);
  assert.match(JSON.stringify(notice({ title: '请确认咨询是否解决' })), /care-priority/);
  assert.doesNotMatch(JSON.stringify(notice({ title: '咨询已受理' })), /care-priority/);
  assert.match(content(notice({ read_at: '2027-01-01' })), /咨询进度.*已读/);
  assert.doesNotMatch(JSON.stringify(notice({ read_at: '2027-01-01' })), /care-priority/);
  assert.doesNotMatch(JSON.stringify(notice({ cancelled_at: '2027-01-01' })), /care-priority|查看原咨询/);
  assert.doesNotMatch(content(notice({})), /尾号/);
});

native('X04 长期授权与本次回电分开说明，状态未核实时不显示关闭或撤回', () => {
  const display = patch => content(render(settings, patch)).split('业务联系授权')[1].split('权限管理')[0];
  assert.match(display({ contactReady: true }), /长期联系已关闭.*仅本次回电.*同意长期联系.*全部撤回.*未完成.*自填号码/);
  assert.match(display({ contactReady: true, contactGranted: true }), /长期联系已开启.*全部撤回/);
  assert.doesNotMatch(display({ contactReady: true, contactGranted: true }), /同意长期联系/);
  assert.match(display({ contactReady: false }), /待核实.*重新读取/);
  assert.doesNotMatch(display({ contactReady: false }), /已关闭|全部撤回|同意长期联系/);
  assert.match(display({ contactReady: false, contactBusy: true }), /读取中/);
});
