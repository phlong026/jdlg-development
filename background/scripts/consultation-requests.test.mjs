import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import test from 'node:test';
import ts from 'typescript';
import { environment, deferred } from './helpers/crm-harness.mjs';

const compile = path => ts.transpileModule(fs.readFileSync(new URL(path, import.meta.url), 'utf8'), {
  compilerOptions: { target: ts.ScriptTarget.ES2020, module: ts.ModuleKind.CommonJS },
}).outputText;
const displayNameModule = { exports: {} };
vm.runInNewContext(compile('../src/utils/displayName.ts'), displayNameModule);
const source = fs.readFileSync(new URL('../src/pages/consultationRequestLogic.ts', import.meta.url), 'utf8');
const sandbox = { exports: {}, require(name) {
  if (name === '../utils/displayName') return displayNameModule.exports;
  throw new Error(`Unexpected dependency: ${name}`);
} };
vm.runInNewContext(ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2020, module: ts.ModuleKind.CommonJS },
}).outputText, sandbox);
const logic = sandbox.exports;
const plain = value => JSON.parse(JSON.stringify(value));

test('consultation messages keep public replies separate from private notes and unknown visibility', () => {
  const messages = [
    { id: 1, sender_type: 'customer', visibility: 'public', body: '原问题' },
    { id: 2, sender_type: 'staff', visibility: 'internal', body: '内部核对' },
    { id: 3, sender_type: 'staff', visibility: 'public', body: '公开回复' },
    { id: 4, sender_type: 'staff', body: '旧接口未标记' },
  ];
  const split = logic.splitConsultationMessages(messages);
  assert.deepEqual(plain(split.public.map(item => item.id)), [1, 3]);
  assert.deepEqual(plain(split.internal.map(item => item.id)), [2, 4]);
  assert.equal(logic.publicTimelineText(split), '原问题\n公开回复');
});

test('consultation public timeline follows event time and keeps the first question before claim', () => {
  const item = {
    created_at: '2026-12-30T10:00:00+08:00', accepted_at: '2026-12-30T10:02:00+08:00',
    resolved_at: null, resolution_confirmed_at: null, resolution_note: '',
    messages: [
      { id: 1, sender_type: 'customer', visibility: 'public', body: '原问题', created_at: '2026-12-30T10:00:00+08:00' },
      { id: 3, sender_type: 'customer', visibility: 'public', body: '接单后的补充', created_at: '2026-12-30T10:01:30+08:00' },
      { id: 4, sender_type: 'staff', sender_name: '客服甲', visibility: 'public', body: '公开回复', created_at: '2026-12-30T10:03:00+08:00' },
      { id: 2, sender_type: 'staff', visibility: 'internal', body: '内部记录', created_at: '2026-12-30T10:00:30+08:00' },
    ],
  };
  assert.deepEqual(plain(logic.consultationPublicTimeline(item).map(entry => entry.key)), ['message-1', 'message-3', 'accepted', 'message-4']);
  assert.equal(logic.consultationPublicTimeline(item)[0].label, '客户提交咨询');
  const sameTime = { ...item, accepted_at: item.created_at, messages: item.messages.map(message => ({ ...message, created_at: item.created_at })) };
  assert.deepEqual(plain(logic.consultationPublicTimeline(sameTime).map(entry => entry.key)), ['message-1', 'accepted', 'message-3', 'message-4']);
  assert.equal(logic.consultationPublicTimeline({ ...item, messages: [] })[0].key, 'created');
});

test('consultation attachments stay with their explicit message visibility', () => {
  const publicAttachment = { attachment_id: 'ca_11111111111111111111111111111111', name: '客户现场.png', status: 'bound' };
  const internalAttachment = { attachment_id: 'ca_22222222222222222222222222222222', name: '内部核对.png', status: 'bound' };
  const unknownAttachment = { attachment_id: 'ca_33333333333333333333333333333333', name: '旧接口附件.png', status: 'bound' };
  const item = {
    created_at: '2026-12-30T10:00:00+08:00', accepted_at: null, resolved_at: null,
    resolution_confirmed_at: null, resolution_note: '',
    messages: [
      { id: 1, sender_type: 'customer', visibility: 'public', body: '', created_at: '2026-12-30T10:00:00+08:00', attachments: [publicAttachment] },
      { id: 2, sender_type: 'staff', visibility: 'internal', body: '内部记录', created_at: '2026-12-30T10:01:00+08:00', attachments: [internalAttachment] },
      { id: 3, sender_type: 'staff', body: '旧接口未标记', created_at: '2026-12-30T10:02:00+08:00', attachments: [unknownAttachment] },
    ],
  };
  const split = logic.splitConsultationMessages(item.messages);
  assert.deepEqual(plain(split.public[0].attachments), [publicAttachment]);
  assert.deepEqual(plain(split.internal[0].attachments), [internalAttachment]);
  assert.deepEqual(plain(logic.consultationPublicTimeline(item)[0].attachments), [publicAttachment]);
  assert.deepEqual(plain(logic.consultationTimelineAttachments(split.internal[1])), []);
  assert.deepEqual(plain(logic.consultationTimelineAttachments(split.internal[0])), [internalAttachment]);
});

test('consultation attachment labels expose availability and readable file sizes', () => {
  assert.equal(logic.consultationAttachmentStatus('bound'), '可查看原图');
  assert.equal(logic.consultationAttachmentStatus('ready'), '上传处理中');
  assert.equal(logic.consultationAttachmentStatus('expired'), '附件已失效');
  assert.equal(logic.consultationAttachmentStatus(undefined), '附件状态待核对');
  assert.equal(logic.formatConsultationAttachmentSize(0), '大小待核对');
  assert.equal(logic.formatConsultationAttachmentSize(512), '512 B');
  assert.equal(logic.formatConsultationAttachmentSize(1536), '1.5 KB');
  assert.equal(logic.formatConsultationAttachmentSize(10 * 1024 * 1024), '10 MB');
});

test('consultation queue filters distinguish callback and support and never invent counts', () => {
  assert.equal(logic.consultationQueueParams('callback').status, 'callback');
  assert.equal(logic.consultationQueueParams('support').kind, undefined);
  assert.equal(logic.consultationQueueParams('support').status, 'support_queue');
  assert.equal(logic.consultationQueueParams('pending').status, 'pending');
  assert.equal(logic.consultationQueueParams('accepted').status, 'awaiting_first');
  assert.equal(logic.queueCount({}, 'pending'), 0);
  assert.equal(logic.queueCount({ pending: 3, overdue: 2 }, 'overdue'), 2);
  assert.equal(logic.queueCount({ service: { callback_due: 5 } }, 'callback'), 5);
});

test('consultation mutation uses current version and a stable explicit idempotency key', () => {
  const item = { id: 9, version: 4 };
  assert.deepEqual(plain(logic.consultationMutation(item, 'action-00000001', { body: '  回复  ' })),
    { idempotency_key: 'action-00000001', version: 4, body: '回复' });
  assert.equal(logic.canMutateConsultation({ status: 'resolved', version: 1 }), false);
  assert.equal(logic.canMutateConsultation({ status: 'cancelled', version: 1 }), false);
  assert.equal(logic.canMutateConsultation({ status: 'awaiting_customer', version: 1 }), true);
});

test('consultation callback validates recipient, due time and result without accepting free-form status', () => {
  const dueAt = new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString();
  assert.throws(() => logic.consultationCallbackInput({ version: 2 }, 'callback-0000001', { due_at: '', recipient_id: 0, note: '' }));
  assert.throws(() => logic.consultationCallbackInput({ version: 2 }, 'callback-0000001', { due_at: dueAt, recipient_id: 0, note: '客户同意改约' }));
  assert.deepEqual(plain(logic.consultationCallbackInput({ version: 2 }, 'callback-0000001', { due_at: dueAt, recipient_id: 7, note: '客户同意改约' })),
    { idempotency_key: 'callback-0000001', version: 2, due_at: dueAt, recipient_id: 7, note: '客户同意改约' });
  assert.throws(() => logic.consultationCallbackResult({ version: 2 }, 'result-0000001', { outcome: 'done', note: '' }));
  assert.deepEqual(plain(logic.consultationCallbackResult({ version: 2 }, 'result-0000001', { outcome: 'connected', note: ' 已说明 ' })),
    { idempotency_key: 'result-0000001', version: 2, outcome: 'connected', note: '已说明' });
});

test('consultation context renders only known references and never turns URLs into links', () => {
  const rows = logic.consultationContextRows({
    content_id: 'content-1', content_version: 3, order_no: 'O-8', organization_id: 99,
    source_url: 'https://invalid.example/private', nested: { secret: 'x' },
  });
  assert.deepEqual(plain(rows), [
    ['内容编号', 'content-1'], ['内容版本', 'V3'], ['订单号', 'O-8'],
  ]);
});

test('consultation management timeline labels server events and keeps callback outcomes separate', () => {
  assert.equal(logic.consultationEventLabels.transferred, '咨询转交');
  assert.equal(logic.consultationEventLabels.callback_number_revealed, '预约时段内取号');
  assert.equal(logic.consultationEventLabels.callback_result, '登记回电结果');
  const rows = logic.consultationEventRows([
    { id: 1, request_id: 9, actor_id: 20, actor_type: 'staff', action: 'transferred', note: '值班交接', created_at: '2026-12-31T10:00:00+08:00' },
    { id: 2, request_id: 9, actor_id: 1, actor_type: 'customer', action: 'future_event', note: '', created_at: '2026-12-31T10:01:00+08:00' },
  ]);
  assert.deepEqual(plain(rows.map(row => row.label)), ['咨询转交', '操作记录']);
  assert.deepEqual(plain(rows.map(row => row.actor)), ['工作人员', '客户']);
});

test('consultation display names never expose generated wx login names or blank account names', () => {
  assert.equal(logic.consultationCustomerName({ nickname: '', username: 'wx_generated', user_id: 28 }), '微信用户 #28');
  assert.equal(logic.consultationCustomerName({ nickname: '林女士', username: 'wx_generated', user_id: 28 }), '林女士');
  assert.equal(logic.consultationStaffName(''), '平台客服');
});

test('consultation page keeps duplicate guards, version conflicts and fixed API routes', () => {
  const page = fs.readFileSync(new URL('../src/pages/consultationRequests.tsx', import.meta.url), 'utf8');
  const api = fs.readFileSync(new URL('../src/api/consultationRequests.ts', import.meta.url), 'utf8');
  const routes = fs.readFileSync(new URL('../src/routes/index.tsx', import.meta.url), 'utf8');
  const nav = fs.readFileSync(new URL('../src/component/navConfig.ts', import.meta.url), 'utf8');
  assert.match(page, /actionLock\.current = action/);
  assert.match(page, /saved\.id !== item\.id/);
  assert.match(page, /status\?: number \}\)\?\.status === 409/);
  assert.match(page, /visibility: 'public'/);
  assert.match(page, /visibility: 'internal'/);
  assert.match(page, /detail\.contact_method !== 'online'/);
  assert.match(page, /consultationEventRows\(detail\.events\)/);
  assert.match(page, /callbackOutcomeLabels\[detail\.callback_result/);
  assert.match(page, /attachmentPreviewRequest\.current/);
  assert.match(page, /URL\.revokeObjectURL/);
  assert.match(page, /downloadConsultationAttachment\(item\.id, attachment, 'original'\)/);
  assert.match(page, /consultationTimelineAttachments/);
  assert.doesNotMatch(page, /dangerouslySetInnerHTML|openCustomerServiceChat|contact_method === 'phone'/);
  assert.match(api, /\/api\/v1\/management\/consultation-requests/);
  assert.match(api, /credentials: 'include'/);
  assert.match(api, /variant=\$\{variant\}/);
  for (const endpoint of ['/claim', '/messages', '/transfer', '/resolve', '/callback', '/callback/reveal', '/callback/result', '/receivers']) {
    assert.match(api, new RegExp(endpoint.replaceAll('/', '\\/')));
  }
  assert.match(routes, /path: '\/consultation-requests'/);
  assert.match(nav, /path: '\/consultation-requests', label: '咨询接待'/);
});

test('consultation attachment download uses the authorized management route and rejects active content', async () => {
  const requestModule = { get: async () => {}, post: async () => {} };
  const tokenModule = { tokenUtils: { getToken: () => 'test-session-token' } };
  let expired = 0;
  const sessionModule = { expireSession: () => { expired += 1; } };
  const apiSandbox = {
    exports: {}, AbortSignal, Blob,
    require(name) {
      if (name === '../utils/request') return requestModule;
      if (name === '../config/api') return { API_BASE_URL: 'https://admin.example' };
      if (name === '../utils/token') return tokenModule;
      if (name === '../utils/session') return sessionModule;
      throw new Error(`Unexpected dependency: ${name}`);
    },
  };
  vm.runInNewContext(compile('../src/api/consultationRequests.ts'), apiSandbox);
  const api = apiSandbox.exports;
  const attachment = { attachment_id: 'ca_11111111111111111111111111111111', mime_type: 'image/png', file_size: 3 };
  const calls = [];
  apiSandbox.fetch = async (url, options) => {
    calls.push({ url, options });
    return new Response(new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }), { status: 200 });
  };
  const blob = await api.downloadConsultationAttachment(9, attachment, 'original');
  assert.equal(blob.size, 3);
  assert.equal(calls[0].url, 'https://admin.example/api/v1/management/consultation-requests/9/attachments/ca_11111111111111111111111111111111?variant=original');
  assert.equal(calls[0].options.credentials, 'include');
  assert.equal(calls[0].options.headers.Authorization, 'Bearer test-session-token');

  apiSandbox.fetch = async () => new Response(new Blob([new Uint8Array([1])], { type: 'image/png' }), { status: 200 });
  await assert.rejects(() => api.downloadConsultationAttachment(9, attachment, 'original'), /大小无效/);

  apiSandbox.fetch = async () => new Response(new Blob([new Uint8Array([1, 2])], { type: 'image/jpeg' }));
  const preview = await api.downloadConsultationAttachment(9, attachment, 'thumbnail');
  assert.equal(preview.size, 2);
  assert.equal(preview.type, 'image/jpeg');
  await assert.rejects(() => api.downloadConsultationAttachment(9, attachment, 'original'), /响应与记录不一致/);
  apiSandbox.fetch = async () => new Response(new Blob([new Uint8Array(128 * 1024 + 1)], { type: 'image/jpeg' }));
  await assert.rejects(() => api.downloadConsultationAttachment(9, attachment, 'thumbnail'), /大小无效/);

  apiSandbox.fetch = async () => new Response('<script>alert(1)</script>', {
    status: 200, headers: { 'Content-Type': 'text/html' },
  });
  await assert.rejects(() => api.downloadConsultationAttachment(9, attachment, 'original'), /图片格式|图片响应/);
  apiSandbox.fetch = async () => new Response('expired', { status: 401 });
  await assert.rejects(() => api.downloadConsultationAttachment(9, attachment, 'original'), /未授权|重新登录/);
  assert.equal(expired, 1);
});

test('平台确认受理机构只开放给本人的无归属设计咨询，既有设计师和其他接待人不可覆盖',()=>{
  const item={kind:'design_consultation',status:'pending',routing_state:'platform',version:1};
  const admin={id:7,scope:'platform_admin'};
  assert.equal(logic.canRouteToOrganization(item,admin),true);
  assert.equal(logic.canRouteToOrganization({...item,owner_id:7},admin),true);
  for(const patch of [{owner_id:8},{kind:'support'},{routing_state:'manual_review'},{status:'resolved'},
    {status:'closed'},{status:'manual_review'},{status:'unknown'},{organization_evidence:'manual'},{organization_group_id:'2'},{status:'cancelled'},{designer_user_id:55},{organization_id:2}])
    assert.equal(logic.canRouteToOrganization({...item,...patch},admin),false);
  assert.equal(logic.canRouteToOrganization(item,{...admin,scope:'crm_only'}),false);
  assert.equal(logic.canRouteToOrganization(item,null),false);
});

test('确认机构只提交原咨询版本、核实后的组和原因，错误回执不能显示已确认',async()=>{
  let call, receipt={id:18,version:2,organization_id:7,organization_evidence:'platform_review',organization_group_id:'4',routing_state:'organization'};
  const ctx={exports:{},require(name){return name==='../utils/request'?{post:async(path,body)=>{call={path,body};return {data:receipt}}}:{};}};
  vm.runInNewContext(compile('../src/api/consultationRequests.ts'),ctx);
  const body=logic.consultationMutation({version:1},'org-review-0800',{organization_id:7,group_id:12,expected_organization_version:9,reason:' 已核实 '});
  const post=()=>ctx.exports.confirmConsultationOrganization(18,body);
  assert.equal(await post(),receipt);
  assert.deepEqual(plain(call),{path:'/api/v1/management/consultation-requests/18/organization',body:{version:1,
    idempotency_key:'org-review-0800',organization_id:7,group_id:12,expected_organization_version:9,reason:'已核实'}});
  for(const patch of [{id:19},{organization_id:8},{version:1},{version:undefined},{organization_evidence:''},{organization_group_id:''},{routing_state:'platform'}]){
    receipt={id:18,version:2,organization_id:7,organization_evidence:'platform_review',organization_group_id:'4',routing_state:'organization',...patch};
    await assert.rejects(post(),/核对/);
  }
});

test('GV031/GV034 待补派回电与平台接待独立，显示转入原因和交回时间',()=>{
 assert.equal(logic.consultationQueueParams('callback_unassigned').status,'callback_unassigned');
 assert.equal(logic.mayOpenConsultation({owner_id:7,callback_needs_seat:true},55),true);
 assert.equal(logic.mayOpenConsultation({owner_id:7,callback_recipient_id:55},55),true);
 assert.equal(logic.mayOpenConsultation({owner_id:7,callback_recipient_id:56},55),false);
 assert.equal(logic.consultationEventLabels.return_platform,'设计师交回平台');
 assert.equal(logic.consultationEventLabels.callback_assigned,'补派回电坐席');
});

test('GV007 取号后再读校验，撤销、改约、坐席变化、迟到和过期均不显示旧号码',()=>{
  const now=Date.now();
  const fresh={id:17,callback_recipient_id:41,status:'processing',contact_method:'provided_phone',callback_status:'in_progress',
    callback_due_at:new Date(now).toISOString()};
  const receipt={request_id:17,phone:'fixture',due_at:fresh.callback_due_at,expires_at:new Date(now+60000).toISOString(),station_only:true};
  assert.equal(logic.authorizedCallbackPhone(fresh,receipt,41,now),'fixture');
  for(const mutate of [{contact_revoked_at:'revoked'},{contact_method:'online'},{callback_recipient_id:22},
    {callback_status:'scheduled'},{status:'resolved'},{id:18},{callback_due_at:'2026-01-01'}]){
    assert.equal(logic.authorizedCallbackPhone({...fresh,...mutate},receipt,41,now),'');
  }
  assert.equal(logic.authorizedCallbackPhone(fresh,receipt,41,now+62000),'');
  assert.equal(logic.authorizedCallbackPhone(undefined,receipt,41,now),'');
});

test('咨询队列在窄屏提供三个常用入口和其余队列，支持全部与补派且保留原默认筛选', () => {
  const mobile = logic.consultationQueueGroups(true);
  assert.deepEqual(plain(mobile.primary.map(item => item.key)), ['all', 'pending', 'accepted']);
  assert.equal(logic.consultationQueueParams('all').status, 'all');
  assert.equal(logic.consultationQueueParams('unknown').status, 'pending');
  assert.equal(logic.queueCount({ total: 8 }, 'all'), 8);
  for (const compact of [true, false]) {
    const { primary, more } = logic.consultationQueueGroups(compact);
    const keys = [...primary, ...more].map(item => item.key);
    assert.equal(keys.length, new Set(keys).size);
    assert.deepEqual(plain(keys.sort()), plain(logic.consultationQueues.map(item => item.key).sort()));
    assert.ok(keys.includes('callback_unassigned'));
  }
});

test('接待摘要优先提示撤回，未知授权不推断为填写号码，首答与内部记录分开', () => {
  assert.equal(logic.consultationContactLabel({ contact_method: 'account_phone', contact_revoked_at: 'revoked' }), '回电授权已撤回');
  assert.equal(logic.consultationContactLabel({ contact_method: 'online' }), '仅在线');
  assert.equal(logic.consultationContactLabel({ contact_method: 'account_phone' }), '账号绑定号码回电');
  assert.equal(logic.consultationContactLabel({ contact_method: 'provided_phone' }), '本次填写号码回电');
  assert.equal(logic.consultationContactLabel({ contact_method: 'unknown' }), '联系偏好待核对');
  const messages = [
    { id: 1, sender_type: 'customer', visibility: 'public', body: '客户原话' },
    { id: 2, sender_type: 'staff', visibility: 'public', body: '公开内容' },
    { id: 3, sender_type: 'staff', visibility: 'internal', body: '仅内部' },
    { id: 4, sender_type: 'staff', body: '未核实' },
  ];
  assert.equal(logic.latestConsultationReply(messages)?.body, '公开内容');
  assert.equal(logic.latestConsultationReply([messages[0], messages[2]]), undefined);
});

test('接待详情只有负责人能进入转交与结果页，手机与桌面切换不会把内部草稿切成公开回复', () => {
  assert.equal(logic.consultationPane('handoff', false, true), 'conversation');
  assert.equal(logic.consultationPane('handoff', true, true), 'handoff');
  assert.equal(logic.consultationPane('internal', true, true), 'internal');
  assert.equal(logic.consultationPane('internal', true, false), 'conversation');
  assert.equal(logic.consultationPane('callback', false, true), 'callback');
});

test('接待详情仅保留有值的档案和时间，不把单号放在客户原话前面', () => {
  const item = { consultation_no: 'ZX123', version: 3, source_version: 0, context: { title: ' ', content_id: 'A12' } };
  assert.deepEqual(plain(logic.consultationProfileRows(item)), [['咨询编号', 'ZX123'], ['咨询版本', '3'], ['内容编号', 'A12']]);
  const full = logic.consultationProfileRows({ ...item, first_response_at: '2026-12-30T10:00:00+08:00' });
  assert.ok(full.some(([key, value]) => key === '首条公开回复' && value.includes('2026')));
  assert.ok(!full.some(([key]) => key === '解决时间'));
});

test('时间线首问只显示一次，保留附件和另发的补充，内部记录不带入', () => {
  const created_at = '2026-12-30T10:00:00+08:00';
  const first = { id: 1, sender_type: 'customer', visibility: 'public', body: '窗户调整', created_at, attachments: [{ name: '现场.png' }] };
  const more = { id: 2, sender_type: 'customer', visibility: 'public', body: '补充尺寸', created_at: '2026-12-30T10:03:00+08:00' };
  const internal = { ...more, id: 3, visibility: 'internal', body: '内部记录' };
  const item = { question: first.body, created_at, messages: [first, more, internal] };
  const entries = logic.consultationPublicTimeline(item);
  assert.deepEqual(plain(entries.map(entry => entry.body)), ['窗户调整','补充尺寸']);
  assert.equal(entries[0].attachments[0].name, '现场.png');
  assert.deepEqual(plain(logic.consultationPublicTimeline({...item, messages:[more,internal]}).map(entry=>entry.body)), ['窗户调整','补充尺寸']);
});

test('待首答按已分配、处理中或已接单且没有首答时间判断，转交不重复首答', () => {
  const assigned = { status: 'processing', owner_id: 8, first_response_at: null };
  const transferred = { ...assigned, status: 'accepted', first_response_at: '2026-12-30T10:00:00+08:00' };
  assert.equal(logic.awaitingFirstConsultationReply(assigned), true);
  assert.equal(logic.consultationBadge(assigned).label, '待首答');
  assert.equal(logic.awaitingFirstConsultationReply(transferred), false);
  assert.equal(logic.consultationBadge(transferred).label, '已接单');
  assert.equal(logic.awaitingFirstConsultationReply({ ...assigned, owner_id: 0 }), false);
  assert.equal(logic.awaitingFirstConsultationReply({ ...assigned, status: 'resolved' }), false);
  assert.equal(logic.consultationBadge({ ...assigned, callback_needs_seat: true }).label, '回电待补派');
});

test('待首答不能使用概览已接单计数，仅选中并读到本次列表总数时显示', () => {
  const overview = { accepted: 6, processing: 3 };
  assert.equal(logic.queueCount(overview, 'accepted'), undefined);
  assert.equal(logic.queueCount(overview, 'accepted', 2), 2);
  assert.equal(logic.queueCount(overview, 'accepted', 0), 0);
  assert.equal(logic.queueCount(overview, 'processing', 2), 3);
});


const callbackView = async (owner=7) => {
  const env=environment(), receipt=deferred();
  const item={id:8,version:1,owner_id:owner,user_id:10,callback_recipient_id:7,status:'processing',contact_method:'provided_phone',
    callback_status:'in_progress',callback_due_at:new Date().toISOString(),consultation_no:'ZX-8',created_at:new Date().toISOString(),
    question:owner===7?'图纸咨询':'仅可办理回电，原咨询由其他人员接待',messages:[]};
  env.consultationApi={
    getConsultationOverview:async()=>({total:1}),getConsultationList:async()=>({list:[item],total:1}),
    getConsultationDetail:async()=>item,getConsultationReceivers:async()=>[],
    revealConsultationCallback:async()=>receipt.promise
  };
  const h=await env.mount('consultationRequests.tsx');
  h.button('接待详情').props.onClick();await h.flush();
  return {h,env,reveal:()=>receipt.resolve({request_id:item.id,station_only:true,due_at:item.callback_due_at,
    expires_at:new Date(Date.now()+60000).toISOString(),phone:'测试号码'})};
};

for (const action of ['切换面板','blur','visibilitychange','保持当前页']) test('回电号码在途时'+action+'，返回后只在连续可见时展示',async()=>{
  const {h,env,reveal}=await callbackView();
  try {
    h.button('回电安排').props.onClick();h.render();
    h.button('在预约时段内取号').props.onClick();h.render();
    if(action==='切换面板'){
      h.button('客户对话').props.onClick();h.render();
      h.button('回电安排').props.onClick();h.render();
    }else if(action!=='保持当前页')env.dispatch(action);
    reveal();await h.flush();
    assert.equal(h.text().includes('测试号码'),action==='保持当前页');
    env.dispatch('blur');await h.flush();
    assert.doesNotMatch(h.text(),/测试号码/);
  }finally{h.unmount()}
});

test('纯回电坐席只显示回电，脱敏说明不能当作客户提问和待首答',async()=>{
  const {h}=await callbackView(10);
  try {
    assert.equal(h.find(n=>n.props?.className==='consultation-callback').props.hidden,false);
    assert.doesNotMatch(h.text(),/内部记录|客户提交咨询|尚未首答|完整资料|客户对话/);
    assert.match(h.text(),/仅可办理回电/);
    assert.equal(h.all(n=>n.type==='blockquote').length,0);
  }finally{h.unmount()}
});
