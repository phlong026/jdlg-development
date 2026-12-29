'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/agent-api.js'), 'utf8');
const RUN = 'run_' + '1'.repeat(32);
const CONV = 'conv_' + '2'.repeat(32);
const ATT = 'att_' + '3'.repeat(32);
const ART = 'art_' + '4'.repeat(32);
const clone = value => JSON.parse(JSON.stringify(value));
async function drain() { for (let i = 0; i < 20; i++) await Promise.resolve(); }

function harness() {
  let token = 'account-a';
  const calls = [], uploads = [], fsCalls = [], gates = [], files = new Set(), directories = new Set();
  let fileSize = 1024;
  let holdCopy = false;
  let pendingCopy;
  let uploadThrows = false;
  const filesystem = {
    getFileInfo(options) { fsCalls.push('info'); options.success({ size: fileSize }); },
    mkdir(options) { fsCalls.push('mkdir'); directories.add(options.dirPath); options.success({}); },
    copyFile(options) {
      fsCalls.push('copy');
      const complete = () => { files.add(options.destPath); options.success({}); };
      if (holdCopy) pendingCopy = complete; else complete();
    },
    unlink(options) { fsCalls.push('unlink'); files.delete(options.filePath); options.success({}); },
    rmdir(options) { fsCalls.push('rmdir'); directories.delete(options.dirPath); for (const item of files) if (item.startsWith(options.dirPath + '/')) files.delete(item); options.success({}); },
  };
  const wx = {
    env: { USER_DATA_PATH: '/private-user-data' },
    getStorageSync(key) { return key === 'token' ? token : key === 'device_fingerprint' ? 'test-device' : ''; },
    getFileSystemManager() { return filesystem; },
    request(options) { calls.push(options); return { abort() {} }; },
    uploadFile(options) {
      if (uploadThrows) throw new Error('SECRET_NATIVE_URL_AND_FILE_PATH');
      const upload = { options, aborted: 0, progress: null };
      uploads.push(upload);
      return { abort() { upload.aborted++; options.fail({ errMsg: 'abort' }); }, onProgressUpdate(handler) { upload.progress = handler; } };
    },
  };
  const mod = { exports: {} };
  vm.runInNewContext(source, {
    module: mod, exports: mod.exports, wx, Promise, Date, Set, Map, Uint8Array, encodeURIComponent,
    require(id) {
      if (id === './agent-references') return require('../miniprogram/utils/agent-references');
      if (id === './parameter') return {
        generateRequestParams(value, body, signedPath, device) { return { token: value, signature_path: signedPath, signature_body: JSON.stringify(body), device }; },
        paramsToHeaders(value) { return { ...value }; },
      };
      if (id === './profile-request-guard') return { handleProfileAccessResponse(...args) { gates.push(args); } };
      throw new Error('unexpected require: ' + id);
    },
  });
  return { api: mod.exports, calls, uploads, fsCalls, gates, files, directories,
    changeToken(value) { token = value; }, size(value) { fileSize = value; }, holdCopy() { holdCopy = true; }, finishCopy() { pendingCopy(); }, throwUpload() { uploadThrows = true; } };
}

function receipt(status = 'queued') { return { conversation_id: CONV, task_no: RUN, status, title: '别墅方案', reused: false }; }
function snapshot() { return { ...receipt(), last_event_id: '9007199254740993', user_message: { content_text: '需求' }, assistant_message: { content_text: '' }, attachments: [], steps: [], artifacts: [] }; }
function createBody() { return { client_request_id: 'request_12345', conversation_id: CONV, prompt: '保留结构，调整屋顶', attachment_ids: [ATT], model_code: 'design', source_artifact_id: ART }; }
function success(call, data) { call.success({ statusCode: 200, data: { code: 0, data } }); }
function uploaded(upload) { upload.options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { attachment_id: ATT, file_name: '设计需求.pdf', status: 'ready' } }) }); }

test('Agent API signs the final encoded GET path and keeps opaque cursors as strings', async () => {
  const h = harness();
  const pending = h.api.listConversations({ cursor: 'opaque+/= 中文', limit: 5 });
  const call = h.calls[0];
  assert.equal(call.url, 'https://api.jiadilingguang.com/api/v1/miniprogram/agent/conversations?cursor=opaque%2B%2F%3D%20%E4%B8%AD%E6%96%87&limit=5');
  assert.equal(call.header.signature_path, call.url.replace('https://api.jiadilingguang.com', ''));
  assert.equal(call.header.signature_body, '{}');
  assert.deepEqual(clone(call.data), {});
  assert.equal(call.timeout, 20000);
  success(call, { items: [], next_cursor: '', has_more: false });
  assert.deepEqual(clone(await pending), { items: [], next_cursor: '', has_more: false });
});

test('Agent API accepts the same one-character and 64-character model codes as Go', async () => {
  for (const modelCode of ['a', 'a'.repeat(64)]) {
    const h = harness();
    const models = h.api.listModels();
    success(h.calls[0], { models: [{ model_code: modelCode, display_name: '模型', capabilities: ['text'] }], default_model_code: modelCode });
    assert.equal((await models).default_model_code, modelCode);
    const create = h.api.createRun({ ...createBody(), model_code: modelCode });
    success(h.calls[1], receipt());
    assert.equal((await create).task_no, RUN);
  }
});

test('Agent API validates identifiers and input before any network request', async () => {
  const h = harness();
  const cases = [
    () => h.api.getRun('../other'), () => h.api.getAttachment('att_other'),
    () => h.api.getConversation(CONV, { limit: 6 }), () => h.api.listConversations({ limit: 51 }),
    () => h.api.createRun({ ...createBody(), prompt: '中'.repeat(3000) }),
    () => h.api.createRun({ ...createBody(), attachment_ids: [ATT, ATT] }),
    () => h.api.createRun({ ...createBody(), model_code: 'a'.repeat(65) }),
    () => h.api.createRun({ ...createBody(), user_id: 99 }),
  ];
  for (const invoke of cases) await assert.rejects(invoke(), error => error.statusCode === 400);
  assert.equal(h.calls.length, 0);
});

test('Agent API rejects old-account ordinary success and failure callbacks', async () => {
  for (const callback of ['success', 'fail']) {
    const h = harness();
    const pending = h.api.getRun(RUN);
    h.changeToken('account-b');
    if (callback === 'success') success(h.calls[0], snapshot()); else h.calls[0].fail({ errMsg: 'SECRET_URL' });
    await assert.rejects(pending, error => error.sessionChanged === true && !error.message.includes('SECRET'));
  }
});

test('Agent create freezes one payload and preserves the idempotency key after an unknown network outcome', async () => {
  const h = harness();
  const payload = createBody();
  const expected = clone(payload);
  const first = h.api.createRun(payload);
  payload.prompt = 'changed after dispatch'; payload.attachment_ids.push('att_' + '9'.repeat(32));
  assert.deepEqual(clone(h.calls[0].data), expected);
  h.calls[0].fail({ errMsg: 'timeout SECRET' });
  await assert.rejects(first, error => h.api.isUncertainCreateError(error) && error.networkError && !error.message.includes('SECRET'));
  await drain();
  assert.equal(h.calls.length, 1, 'no automatic paid mutation retry');
  const second = h.api.createRun(expected);
  assert.equal(h.calls[1].data.client_request_id, expected.client_request_id);
  success(h.calls[1], { ...receipt(), reused: true });
  assert.equal((await second).reused, true);
});

test('Agent create distinguishes known rejections from unresolved responses without leaking raw errors', async () => {
  for (const [status, body, expected] of [[409, { code: 409 }, 'rejected'], [429, { code: 429 }, 'rejected'], [503, { code: 'SECRET_PROVIDER', msg: 'SECRET_RAW_BODY' }, 'unknown'], [408, {}, 'unknown'], [200, { code: 0, data: {} }, 'unknown']]) {
    const h = harness();
    const pending = h.api.createRun(createBody());
    h.calls[0].success({ statusCode: status, data: body, header: { 'Retry-After': '3' } });
    await assert.rejects(pending, error => error.outcome === expected && !JSON.stringify({ message: error.message, code: error.code }).includes('SECRET'));
  }
});

test('Agent snapshot and conversation detail keep complete DTOs and decimal event ids', async () => {
  const h = harness();
  const run = h.api.getRun(RUN);
  assert.ok(h.calls[0].url.endsWith('/runs/' + RUN + '?view_version=2'));
  assert.equal(h.calls[0].header.signature_path, '/api/v1/miniprogram/agent/runs/' + RUN + '?view_version=2');
  success(h.calls[0], snapshot());
  assert.equal((await run).last_event_id, '9007199254740993');
  const detail = h.api.getConversation(CONV, { cursor: 'opaque' });
  const value = { conversation: { conversation_id: CONV }, runs: [receipt()], messages: [{ content_text: '全文🌳' }], artifacts: [{ image_index: 2, download_image_index: 1 }], next_cursor: '', has_more: false };
  success(h.calls[1], value);
  assert.deepEqual(clone(await detail), value);
  const cancel = h.api.cancelRun(RUN);
  success(h.calls[2], receipt('cancel_requested'));
  assert.equal((await cancel).status, 'cancel_requested', 'cancellation request is not terminal cancellation');
});

test('Agent IDs are distinct and match the server idempotency contract', () => {
  const h = harness();
  const values = new Set(Array.from({ length: 100 }, () => h.api.newClientRequestID()));
  assert.equal(values.size, 100);
  for (const value of values) assert.match(value, /^[A-Za-z0-9_-]{8,64}$/);
});

test('Agent upload preserves filename suffix, signs an empty multipart body and removes staged files', async () => {
  const h = harness();
  const operation = h.api.uploadAttachment({ filePath: '/tmp/no-extension', fileName: '设计需求.pdf', conversationId: CONV });
  const progress = [];
  operation.onProgress(value => progress.push(value.progress));
  await drain();
  assert.equal(h.uploads.length, 1);
  const upload = h.uploads[0];
  assert.ok(upload.options.filePath.endsWith('/设计需求.pdf'));
  assert.ok(upload.options.filePath.startsWith('/private-user-data/agent-upload-'));
  assert.equal(upload.options.name, 'file');
  assert.equal(upload.options.timeout, 100000);
  assert.equal(upload.options.header.signature_body, '{}');
  assert.equal(upload.options.header['Content-Type'], undefined);
  assert.deepEqual(clone(upload.options.formData), { purpose: 'user_input', conversation_id: CONV });
  upload.progress({ progress: 30, totalBytesSent: 300, totalBytesExpectedToSend: 1000 });
  assert.deepEqual(progress, [30]);
  uploaded(upload);
  assert.equal((await operation.promise).attachment_id, ATT);
  await drain();
  assert.equal(h.files.size, 0); assert.equal(h.directories.size, 0);
});

test('Agent upload captures the account before its first microtask and never stages another account input', async () => {
  const h = harness();
  const operation = h.api.uploadAttachment({ filePath: '/tmp/a', fileName: 'a.pdf' });
  h.changeToken('account-b');
  await assert.rejects(operation.promise, error => error.sessionChanged === true);
  assert.equal(h.fsCalls.length, 0); assert.equal(h.uploads.length, 0);
});

test('Agent upload abort before prepare and during native copy leaves no staged file or upload', async () => {
  for (const mode of ['before_prepare', 'during_copy']) {
    const h = harness();
    if (mode === 'during_copy') h.holdCopy();
    const operation = h.api.uploadAttachment({ filePath: '/tmp/a', fileName: 'a.pdf' });
    if (mode === 'during_copy') await drain();
    operation.abort();
    await assert.rejects(operation.promise, error => error.aborted === true);
    if (mode === 'during_copy') h.finishCopy();
    await drain();
    assert.equal(h.files.size, 0); assert.equal(h.directories.size, 0); assert.equal(h.uploads.length, 0);
    if (mode === 'before_prepare') assert.equal(h.fsCalls.length, 0);
  }
});

test('Agent upload suppresses progress and results from a switched account', async () => {
  for (const kind of ['progress', 'success']) {
    const h = harness();
    const operation = h.api.uploadAttachment({ filePath: '/tmp/a', fileName: 'a.pdf' });
    let progress = 0; operation.onProgress(() => progress++);
    await drain();
    h.changeToken('account-b');
    if (kind === 'progress') h.uploads[0].progress({ progress: 50 }); else uploaded(h.uploads[0]);
    await assert.rejects(operation.promise, error => error.sessionChanged === true);
    await drain();
    assert.equal(progress, 0); assert.equal(h.files.size, 0); assert.equal(h.directories.size, 0);
  }
});

test('Agent upload rejects unsafe names and extension-specific size limits before copying', async () => {
  for (const fileName of ['../a.pdf', 'a\\b.pdf', 'x.exe', 'a\n.pdf', '中'.repeat(100) + '.pdf']) {
    const h = harness();
    await assert.rejects(h.api.uploadAttachment({ filePath: '/tmp/a', fileName }).promise);
    assert.equal(h.fsCalls.length, 0); assert.equal(h.uploads.length, 0);
  }
  for (const [fileName, size] of [['a.pdf', (20 << 20) + 1], ['a.png', (10 << 20) + 1], ['a.md', (2 << 20) + 1]]) {
    const h = harness(); h.size(size);
    await assert.rejects(h.api.uploadAttachment({ filePath: '/tmp/a', fileName }).promise, error => error.statusCode === 413);
    assert.deepEqual(h.fsCalls, ['info']); assert.equal(h.uploads.length, 0);
  }
});

test('Agent upload failures clean private files and native exceptions stay private', async () => {
  for (const kind of ['network', 'malformed', 'server', 'native_throw']) {
    const h = harness();
    if (kind === 'native_throw') h.throwUpload();
    const operation = h.api.uploadAttachment({ filePath: '/tmp/a', fileName: 'a.pdf' });
    const rejected = assert.rejects(operation.promise, error => !error.message.includes('SECRET'));
    await drain();
    if (kind === 'network') h.uploads[0].options.fail({ errMsg: 'SECRET' });
    if (kind === 'malformed') h.uploads[0].options.success({ statusCode: 200, data: '{SECRET' });
    if (kind === 'server') h.uploads[0].options.success({ statusCode: 401, data: '{"code":401,"msg":"SECRET"}' });
    await rejected; await drain();
    assert.equal(h.files.size, 0); assert.equal(h.directories.size, 0);
    if (kind === 'server') assert.equal(h.gates.length, 1);
  }
});

test('single-task notification registration signs the owned task and rejects a mismatched receipt', async () => {
  const { api, calls } = harness();
  const template = 'task_notice_template_123456789';
  const config = api.getNotificationSettings(RUN);
  assert.ok(calls[0].url.endsWith('/agent/notification-settings?task_no=' + RUN));
  success(calls[0], { enabled: true, template_id: template, subscribed: false });
  assert.equal((await config).template_id, template);
  const post = api.subscribeRun(RUN, template);
  assert.ok(calls[1].url.endsWith('/agent/runs/' + RUN + '/subscribe'));
  assert.equal(calls[1].method, 'POST');
  assert.equal(calls[1].header.signature_body, JSON.stringify({ template_id: template }));
  success(calls[1], { task_no: 'run_' + '2'.repeat(32), subscribed: true });
  await assert.rejects(post, { code: 'AGENT_INVALID_RESPONSE' });
  await assert.rejects(api.subscribeRun(RUN, ''));
  await assert.rejects(api.getNotificationSettings('bad'));
  assert.equal(calls.length, 2);
});

test('notification settings fail closed and consent cannot cross a login change', async () => {
  const { api, calls, changeToken } = harness();
  const config = api.getNotificationSettings();
  success(calls[0], { enabled: true, template_id: '', subscribed: false });
  await assert.rejects(config, { code: 'AGENT_INVALID_RESPONSE' });
  const post = api.subscribeRun(RUN, 'task_notice_template_123456789');
  changeToken('other-login');
  success(calls[1], { task_no: RUN, subscribed: true });
  await assert.rejects(post, { sessionChanged: true });
});

test('image confirmation signs the exact quote once on the same task', async () => {
  const h = harness();
  const quote = { quote_id: 'b'.repeat(64), count: 2, unit_stones: 7 };
  await assert.rejects(h.api.confirmImages(RUN, { ...quote, count: 4 }));
  await assert.rejects(h.api.confirmImages(RUN, { ...quote, unit_stones: -1 }));
  assert.equal(h.calls.length, 0);
  const pending = h.api.confirmImages(RUN, { ...quote, total: 14, user_id: 99 });
  const call = h.calls[0];
  assert.equal(call.header.signature_path, '/api/v1/miniprogram/agent/runs/' + RUN + '/confirm-images');
  assert.deepEqual(JSON.parse(call.header.signature_body), quote);
  success(call, receipt('understanding'));
  assert.equal((await pending).task_no, RUN);
});

test('material check uses only signed references, rejects inconsistent replies and does not resend', async () => {
  const h=harness(), slots=[{slot_id:'s1', type:'room',artifact_id:ART}];
  const route='/api/v1/miniprogram/agent/conversations/'+CONV+'/check-materials';
  assert.equal(typeof h.api.checkMaterials,'function','signed check API required');
  const check=h.api.checkMaterials(CONV,slots);
  assert.equal(h.calls[0].method,'POST'); assert.equal(h.calls[0].header.signature_path,route);
  assert.deepEqual(JSON.parse(h.calls[0].header.signature_body),{slots});
  const ok={complete:true, slots:[{slot_id:'s1', status:'ready'}]};
  success(h.calls[0],ok); assert.deepEqual(clone(await check),ok);
  for(const data of [{...ok,complete:false},{...ok,slots:[]},{...ok,slots:[{slot_id:'s2',status:'ready'}]},{...ok,slots:[{slot_id:'s1',status:'unknown'}]}]){
    const wrong=h.api.checkMaterials(CONV,slots);
    success(h.calls.at(-1),data); await assert.rejects(wrong);
  }
  const n=h.calls.length;
  await assert.rejects(h.api.checkMaterials(CONV,[{...slots[0],preview_url:'https://example.invalid/private'}]));
  await assert.rejects(h.api.checkMaterials(CONV,[...slots,...slots]));
  assert.equal(h.calls.length,n); assert.equal(h.uploads.length,0);
});

test('private PDF preview is a signed explicit-only request and rejects stale account responses', async () => {
  const h=harness(), slot={slot_id:'s1',type:'room',artifact_id:ART};
  const ticket='1900000000.'+'1'.repeat(64);
  assert.equal(typeof h.api.previewMaterials,'function');
  const pending=h.api.previewMaterials(CONV,[slot],['一层大厅'],ticket);
  assert.equal(h.calls.length,1);
  const call=h.calls[0];
  assert.equal(call.header.signature_path,'/api/v1/miniprogram/agent/conversations/'+CONV+'/preview-materials');
  assert.deepEqual(JSON.parse(call.header.signature_body),{slots:[slot],names:['一层大厅'],ticket});
  assert.equal(call.responseType,'arraybuffer');
  h.changeToken('different');
  call.success({statusCode:200,data:new Uint8Array([37,80,68,70,45,49,46,55]).buffer});
  await assert.rejects(pending,/登录账号/);
  assert.equal(h.calls.length,1);
});

test('private version API signs GET and explicit POST, validates selected version and discards switched account bytes', async () => {
  const h=harness(),cursor='2.'+'a'.repeat(64),stamp='2026-12-17T17:00:00Z';
  const list=h.api.listMaterialVersions(CONV,cursor);
  const p='/api/v1/miniprogram/agent/conversations/'+CONV+'/material-versions';
  assert.equal(h.calls[0].header.signature_path,p+'?cursor='+cursor);
  success(h.calls[0],{can_save:true,versions:[{version:1,created_at:stamp}]});
  assert.equal((await list).versions[0].version,1);
  const saveBody={save:true,request_id:'a'.repeat(32),base_version:6,changes:[{slot_id:'r1',name:'客厅'}]};
  const saved=h.api.saveMaterialVersion(CONV,saveBody);
  assert.equal(h.calls[1].method,'POST');assert.equal(h.calls[1].header.signature_path,p);assert.equal(h.calls[1].header.signature_body,JSON.stringify(saveBody));assert.equal(h.calls[1].timeout,82000);
  const slot={slot_id:'f1',type:'floor_plan',name:'一层',image_id:ART};
  success(h.calls[1],{version:7,created_at:stamp,slots:[slot]});
  assert.equal((await saved).version,7);
  const wrong=h.api.getMaterialVersion(CONV,7);
  success(h.calls[2],{version:1,created_at:stamp,slots:[slot]});
  await assert.rejects(wrong,e=>e.code==='AGENT_INVALID_RESPONSE');
  const pdf=h.api.getMaterialVersionPDF(CONV,7);assert.equal(h.calls[3].header.signature_path,p+'/7/pdf');
  h.changeToken('account-b');h.calls[3].success({statusCode:200,data:Uint8Array.from([37,80,68,70,45,1,2,3]).buffer});
  await assert.rejects(pdf,e=>e.sessionChanged===true);
});

test('private PDF glyph feedback only accepts bounded case-insensitive slot and field headers', async () => {
  const slot={slot_id:'s1',type:'room',artifact_id:ART};
  for (const [value,valid] of [['1:note',true],['1:title',true],['2:title',false],['0:title',false],['1:private',false],['1:title extra',false]]) {
    const h=harness(), p=h.api.previewMaterials(CONV,[slot],['主卧'], '1900000000.'+'1'.repeat(64));
    h.calls[0].success({statusCode:422,header:{'x-AGENT-preview-Text':value},data:new ArrayBuffer(12)});
    await assert.rejects(p,err=>err.statusCode===422 && (valid
      ? err.previewText.slot===1 && err.previewText.field===value.split(':')[1] : !err.previewText));
  }
});

test('committed same-key archive restriction is valid metadata only, not a transport failure',async()=>{
  const h=harness(),stamp='2026-12-17T17:00:00Z';
  const cmd={save:true,request_id:'a'.repeat(32),base_version:6,changes:[{slot_id:'r1',name:'一层客厅'}]};
  const confirmation=h.api.saveMaterialVersion(CONV,cmd);
  success(h.calls[0],{version:7,created_at:stamp,source_status:'needs_review',slots:[]});
  const safe=await confirmation;
  assert.equal(safe.version,7);assert.equal(safe.source_status,'needs_review');assert.equal(safe.slots.length,0);
  const unsafe=h.api.getMaterialVersion(CONV,7);
  success(h.calls[1],{version:7,created_at:stamp,source_status:'needs_review',slots:[{slot_id:'f1',type:'floor_plan',name:'一层',image_id:ART}]});
  await assert.rejects(unsafe,e=>e.code==='AGENT_INVALID_RESPONSE');
});

test('restricted archive state rejects extra top-level storage references and the wrong saved version',async()=>{
 const h=harness(),stamp='2026-12-17T17:00:00Z';
 const command={save:true,request_id:'b'.repeat(32),base_version:6,changes:[{slot_id:'r1',name:'一层客厅'}]};
 const unexpected=h.api.saveMaterialVersion(CONV,command);
 success(h.calls[0],{version:7,created_at:stamp,source_status:'needs_review',slots:[],image_id:ART});
 await assert.rejects(unexpected,e=>e.code==='AGENT_INVALID_RESPONSE');
 const wrong=h.api.saveMaterialVersion(CONV,command);
 success(h.calls[1],{version:6,created_at:stamp,source_status:'needs_review',slots:[]});
 await assert.rejects(wrong,e=>e.code==='AGENT_INVALID_RESPONSE');
});

test('only explicitly selected project notes, public templates and an independent public query are sent on create', async () => {
  const h = harness();
  const body = { ...createBody(), source_artifact_id:'', web_query: '防滑等级', project_note_ids:['note_1234'], template_ids:[5, 9] };
  const pending = h.api.createRun(body);
  success(h.calls[0], receipt()); await pending;
  assert.deepEqual(clone(h.calls[0].data), body);
  for (const invalid of [
    {conversation_id:''}, {web_query:'\n跨行'}, {web_query:'字'.repeat(67)}, {web_query:1}, {project_note_ids:['abc/1234']},
    {project_note_ids:['note_1234', 'note_1234']}, {template_ids:[0]}, {template_ids:[1,1]}, {template_ids:[1,2,3,4,5,6,7,8]},
  ]) await assert.rejects(h.api.createRun({...body,...invalid}), e => e.outcome === 'rejected');
  assert.equal(h.calls.length, 1);
});

test('public templates and explicit single personal preference use signed routes and exact scopes', async () => {
  const h = harness();
  const search = h.api.searchTemplates('中式 & 挑空');
  const call = h.calls.at(-1);
  assert.equal(call.header.signature_path, '/api/v1/miniprogram/templates/search?keyword=' + encodeURIComponent('中式 & 挑空') + '&page=1&page_size=8');
  success(call, {list:[{id:51,name:'木色中式'}]}); await search;
  const read = h.api.listPreferences();
  assert.match(h.calls.at(-1).url, /\/agent\/preferences$/); success(h.calls.at(-1), {items:[]}); await read;
  const save = h.api.savePersonalPreference('先说结论');
  assert.equal(h.calls.at(-1).method,'PUT');
  assert.deepEqual(clone(h.calls.at(-1).data), {key:'personal_preference', value:{text:'先说结论'}});
  success(h.calls.at(-1),h.calls.at(-1).data); await save;
  const remove = h.api.deletePersonalPreference();
  assert.match(h.calls.at(-1).url, /\/agent\/preferences\/personal_preference$/);
  assert.equal(h.calls.at(-1).method,'DELETE');
  success(h.calls.at(-1),{deleted:true}); await remove;
  await assert.rejects(h.api.savePersonalPreference('人'.repeat(513)));
  assert.equal(h.calls.length,4);
});
