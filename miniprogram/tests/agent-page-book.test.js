'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const task = 'run_' + '1'.repeat(32);
const clone = value => JSON.parse(JSON.stringify(value));
const tick = () => new Promise(resolve => setImmediate(resolve));

function book(patch = {}) {
  return Object.assign({ task_no: task, title: '四层新宋式设计方案', revision: 3, status: 'running', current: 2, done: 1, total: 3,
    pages: [
      { number: 1, kind: 'cover', title: '封面', status: 'passed', locked: true, attempts: 1, version: 1, checks: ['文本完整'], sections: [] },
      { number: 2, kind: 'intro', title: '设计说明', status: 'running', locked: false, attempts: 1, version: 0, checks: [], sections: [{ index: 0, title: '设计说明', content: '保留原户型结构。' }] },
      { number: 3, kind: 'room', title: '一层·接待区', target_id: 'D1P1R1', status: 'pending', locked: false, attempts: 0, version: 0, checks: [], sections: [{ index: 1, title: '空间说明', content: '长桌与楼梯位置保持一致。' }] },
    ] }, patch);
}

function loadApi() {
  let token = 'token-a';
  const calls = [];
  const module = { exports: {} };
  const wx = { getStorageSync(key) { return key === 'token' ? token : key === 'device_fingerprint' ? 'device' : ''; },
    request(options) { calls.push(options); return { abort() {} }; } };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/agent-api.js'), 'utf8'), { module, exports: module.exports, wx, console, Promise, Set, Map, Date, Uint8Array, encodeURIComponent,
    require(id) {
      if (id === './agent-references') return require(path.join(root, 'utils/agent-references.js'));
      if (id === './parameter') return { generateRequestParams(value, body, signedPath) { return { token:value, body:JSON.stringify(body), signedPath }; }, paramsToHeaders(value) { return value; } };
      throw new Error('unexpected dependency ' + id);
    } });
  return { api: module.exports, calls, setToken(value) { token = value; } };
}

test('page-book API validates the complete outline and signs revision-bound actions', async () => {
  const h = loadApi();
  const read = h.api.getPageBook(task);
  assert.equal(h.calls[0].url, 'https://api.jiadilingguang.com/api/v1/miniprogram/agent/runs/' + task + '/page-book');
  h.calls[0].success({ statusCode:200, data:{ code:0, data:book() } });
  assert.equal((await read).pages[2].target_id, 'D1P1R1');

  const edit = h.api.updatePageBook(task, { action:'edit', revision:3, page:3, section:1, text:'修改后的说明' });
  assert.deepEqual(clone(h.calls[1].data), { action:'edit', revision:3, page:3, section:1, text:'修改后的说明' });
  h.calls[1].success({ statusCode:200, data:{ code:0, data:book({revision:4}) } });
  assert.equal((await edit).revision, 4);

  for (const input of [
    {action:'retry',revision:3}, {action:'finish',revision:-1}, {action:'edit',revision:3,page:3,section:1,text:''},
    {action:'start',revision:3,page:1}, {action:'delete',revision:3},
  ]) await assert.rejects(h.api.updatePageBook(task, input), error => error.statusCode === 400);
  assert.equal(h.calls.length, 2);
});

test('page-book API rejects gaps, unknown state and misplaced sections', async () => {
  for (const broken of [
    value => { value.pages[2].number = 4; }, value => { value.pages[0].status = 'unknown'; },
    value => { value.pages[1].sections[0].index = -1; }, value => { value.done = 3; },
    value => { value.previous_revision = 1; },
    value => { value.status = 'failed'; value.previous_revision = value.revision; },
    value => { value.status = 'failed'; value.previous_revision = '1'; },
    value => { value.status = 'failed'; value.previous_revision = 0; },
    value => { value.archived = 'yes'; }, value => { value.review_note = 'x'.repeat(501); },
  ]) {
    const h = loadApi(), value = book(); broken(value);
    const pending = h.api.getPageBook(task);
    h.calls[0].success({ statusCode:200, data:{code:0,data:value} });
    await assert.rejects(pending, error => error.code === 'AGENT_INVALID_RESPONSE');
  }
});

function harness(ext, initial = book(), manual = false, previous = {}) {
  const calls = { actions:[], requests:[], downloads:[], previews:[], documents:[], navigation:[], removed:[], timers:[] };
  let definition;
  const storage = { token:'token-a', userInfo:{id:7,token:'token-a'} };
  const api = { getPageBook: () => Promise.resolve(clone(initial)), updatePageBook: (no, input) => { calls.actions.push(clone(input)); return Promise.resolve(book({revision:4,status:input.action === 'finish' ? 'completed' : 'paused'})); } };
  const wx = {
    getStorageSync:key => clone(storage[key] || ''), getDeviceInfo:()=>({platform:'devtools'}),
    request:options=>{calls.requests.push(options);const verified=!manual||options.method==='POST';options.success({statusCode:200,data:{code:0,data:verified?
      {enterprise_wechat_verified:true,enterprise_wechat_contact:'项目顾问'}:{enterprise_wechat_verified:false,enterprise_wechat_bind_ticket:'private-ticket'}}});return {abort(){}};},
    navigateBack:options=>calls.navigation.push(['back',options.delta]), switchTab:options=>calls.navigation.push(['home',options.url]), showToast(){},
    previewImage:options=>calls.previews.push(options), openDocument:options=>{calls.documents.push(options); options.success?.();},
    getFileSystemManager:()=>({unlink:options=>calls.removed.push(options.filePath),readFile:options=>options.success({data:new Uint8Array([37,80,68,70,45]).buffer})}),
    downloadFile(options) { calls.downloads.push(options); return { abort(){} }; },
  };
  let source = fs.readFileSync(path.join(root, 'pages/agentdetail/page-book.' + ext), 'utf8');
  if (ext === 'ts') source = require('../scripts/compile-content-reader').compileReader(source.replace(/\nexport \{\};\n?$/, '\n'), 'page-book.ts');
  vm.runInNewContext(source, { wx, console, Page:value=>{definition=value;}, getCurrentPages:()=>[previous,{}], setTimeout:(fn,delay)=>{calls.timers.push(delay);return calls.timers.length;}, clearTimeout(){}, Uint8Array,
    require(id) {
      if (id.endsWith('/agent-api')) return api;
      if (id.endsWith('/parameter')) return {generateRequestParams:(token,body,fullPath)=>({token,fullPath}),paramsToHeaders:value=>value};
      throw new Error('unexpected dependency ' + id);
    } }, {filename:'page-book.'+ext});
  const page = Object.assign({}, definition, {data:clone(definition.data),setData(patch){Object.assign(this.data,clone(patch));}});
  return { page, calls, storage, wx, api };
}

for (const ext of ['ts','js']) {
  test(ext + ': paused page-book previews passed pages and binds every mutation to revision', async () => {
    const h = harness(ext,book({status:'paused',current:0})); h.page.onLoad({task_no:task}); await tick();
    assert.equal(h.page.data.pages.length,3); assert.equal(h.page.data.selected.number,1);
    assert.equal(h.calls.timers.at(-1),3500,'paused worker settles its current page with low-frequency polling');
    assert.equal(h.calls.downloads.length,1); assert.match(h.calls.downloads[0].url,/page-book\/pages\/1\?version=1$/);
    h.calls.downloads[0].success({statusCode:200,tempFilePath:'/tmp/page-1.png'});
    assert.equal(h.page.data.preview,'/tmp/page-1.png');
    h.page.selectPage({currentTarget:{dataset:{page:3}}});
    h.page.openEditor({currentTarget:{dataset:{section:1}}});
    h.page.editText({detail:{value:'新的空间说明'}}); await h.page.saveEdit();
    assert.deepEqual(h.calls.actions[0],{action:'edit',revision:3,page:3,section:1,text:'新的空间说明'});
    h.page.data.selected.status='failed';h.page.data.status='paused';
    await h.page.retryPage(); assert.deepEqual(h.calls.actions[1],{action:'retry',revision:4,page:3});
  });

  test(ext + ': running book permits locking passed pages but serializes editing and retry until paused', async () => {
    const h=harness(ext);h.page.onLoad({task_no:task});await tick();
    h.page.data.pages[2].status='passed';h.page.selectPage({currentTarget:{dataset:{page:3}}});
    h.page.openEditor({currentTarget:{dataset:{section:1}}});await h.page.retryPage();
    assert.equal(h.page.data.editorOpen,false);assert.equal(h.calls.actions.length,0);
    await h.page.toggleLock();assert.equal(h.calls.actions[0].action,'lock');
  });

  test(ext + ': page-book can pause, resume, lock and finish without client-side regeneration', async () => {
    const h=harness(ext,book({status:'ready',current:3,done:3,pages:book().pages.map(page=>({...page,status:'passed',version:1}))}));
    h.page.onLoad({task_no:task}); await tick();
    await h.page.finishBook(); assert.equal(h.calls.actions[0].action,'finish');
    h.page.data.busy=false;h.page.data.book=book({status:'paused'});h.page.data.revision=3;await h.page.resumeBook();assert.equal(h.calls.actions[1].action,'resume');
    h.page.data.book=book();h.page.data.revision=3;h.page.data.selected=h.page.data.book.pages[0];await h.page.toggleLock();assert.equal(h.calls.actions[2].action,'unlock');
    const pdfDownloads=h.calls.downloads.filter(item=>/page-book\/pdf/.test(item.url));
    assert.equal(pdfDownloads.length,1,'completed PDF is downloaded once for opening');
    assert.match(pdfDownloads[0].url,/page-book\/pdf\?revision=4$/);
  });

  test(ext + ': complete PDF waits for explicit phone approval and keeps the private ticket outside page data', async () => {
    const finished=book({status:'completed',current:3,done:3,pages:book().pages.map(page=>({...page,status:'passed',version:1}))});
    const h=harness(ext,finished,true);h.page.onLoad({task_no:task});await tick();
    await h.page.openPDF();assert.equal(h.page.data.authOpen,true);assert.equal(h.calls.downloads.filter(item=>/\/pdf/.test(item.url)).length,0);
    assert.doesNotMatch(JSON.stringify(h.page.data),/private-ticket/);
    await h.page.authorizePhone({detail:{code:'phone-code'}});await tick();
    assert.equal(h.calls.requests[1].data.ticket,'private-ticket');
    assert.equal(h.calls.downloads.filter(item=>/\/pdf/.test(item.url)).length,1);
  });

  test(ext + ': failed edits open only the previous approved PDF after phone verification', async () => {
    const h=harness(ext,book({status:'failed',revision:8,previous_revision:4}),true);
    await h.page.onLoad({task_no:task});
    await h.page.openPDF();
    assert.equal(h.page.data.authOpen,true);
    assert.equal(h.calls.downloads.filter(item=>/\/pdf/.test(item.url)).length,0);
    await h.page.authorizePhone({detail:{code:'phone-code'}});
    const downloads=h.calls.downloads.filter(item=>/\/pdf/.test(item.url));
    assert.equal(downloads.length,1);
    assert.match(downloads[0].url,/page-book\/pdf\?revision=4$/);
    assert.ok(downloads[0].url.endsWith(downloads[0].header.fullPath));
    downloads[0].success({statusCode:200,tempFilePath:'/tmp/approved.pdf'});
    assert.equal(h.page.data.status,'failed');
    assert.match(h.page.data.message,/上次/);
    assert.equal(h.calls.actions.length,0);
    const missing=harness(ext,book({status:'failed'}));
    await missing.page.onLoad({task_no:task});
    await missing.page.openPDF();
    assert.equal(missing.calls.requests.length,0);
  });

  test(ext + ': merge failure with all pages checked retries merge without rerendering a page', async () => {
    const completePages=book().pages.map(page=>({...page,status:'passed',version:1}));
    const h=harness(ext,book({status:'failed',current:0,done:3,error:'整册校验失败',pages:completePages}));
    h.page.onLoad({task_no:task});await tick();await h.page.finishBook();
    assert.deepEqual(h.calls.actions[0],{action:'finish',revision:3});
  });

  test(ext + ': archived recovery displays review guidance and blocks every mutation', async () => {
    const value=book({archived:true,review_note:'设计参考 · 效果图尺寸待核',status:'outline'}),h=harness(ext,value);
    h.page.onLoad({task_no:task});await tick();assert.equal(h.page.data.archived,true);assert.match(h.page.data.reviewNote,/尺寸待核/);
    await h.page.startBook();await h.page.retryPage();await h.page.toggleLock();await h.page.finishBook();
    assert.equal(h.calls.actions.length,0);
  });
}

test('native page-book view exposes stable controls, safe navigation and a full-width editor', () => {
  const app = JSON.parse(fs.readFileSync(path.join(root,'app.json')));
  assert.ok(app.subPackages.find(group=>group.root==='pages/agentdetail').pages.includes('page-book'));
  const markup=fs.readFileSync(path.join(root,'pages/agentdetail/page-book.wxml'),'utf8');
  for(const id of ['pageBookStart','pageBookPause','pageBookResume','pageBookRetry','pageBookLock','pageBookFinish','pageBookPreview','pageBookOutline','pageBookSaveEdit']) assert.match(markup,new RegExp('id="'+id+'"'));
  assert.match(markup,/aria-label="返回上一页"/); assert.match(markup,/bindlongpress="goHome"/);
  assert.match(markup,/class="editor-text"/); assert.match(markup,/本页自检/); assert.match(markup,/固定页序/);
  const detail=fs.readFileSync(path.join(root,'pages/agentdetail/agentdetail.wxml'),'utf8');
  assert.match(detail,/page-book\?task_no=\{\{taskNo\}\}/);
});

for (const ext of ['ts','js']) {
  test(ext + ': polling does not invalidate an in-flight preview of the same revision', async () => {
    const h=harness(ext,book({current:1}));
    await h.page.onLoad({task_no:task});
    assert.equal(h.calls.downloads.length,1);
    await h.page.reload(false);
    h.calls.downloads[0].success({statusCode:200,tempFilePath:'/tmp/slow.png'});
    assert.equal(h.page.data.preview,'/tmp/slow.png');
    assert.equal(h.page.data.previewError,'');
    h.page.previewFailed();
    h.page.loadPreview();
    assert.equal(h.calls.downloads.length,2);
  });
  test(ext + ': a late cancelled download cannot hide the new request for the same page', async () => {
    const h=harness(ext,book({current:1}));
    await h.page.onLoad({task_no:task});h.page.onHide();h.page.onShow();await tick();
    assert.equal(h.calls.downloads.length,2);
    h.calls.downloads[0].fail();
    h.calls.downloads[1].success({statusCode:200,tempFilePath:'/tmp/new.png'});
    assert.equal(h.page.data.preview,'/tmp/new.png');
    assert.equal(h.page.data.previewError,'');
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': reloading a newer outline never submits old text with the new revision', async () => {
    const h = harness(ext, book({ status: 'paused' }));
    await h.page.onLoad({ task_no: task });
    h.page.selectPage({ currentTarget: { dataset: { page: 3 } } });
    h.page.openEditor({ currentTarget: { dataset: { section: 1 } } });
    h.page.editText({ detail: { value: '未提交的旧版本修改' } });
    h.page.applyBook(book({ status: 'paused', revision: 4 }));
    await h.page.saveEdit();
    assert.equal(h.calls.actions.length, 0);
    assert.equal(h.page.data.editorOpen, true);
    assert.equal(h.page.data.editText, '未提交的旧版本修改');
    assert.match(h.page.data.error, /新进度|版本/);
    h.page.closeEditor();
    h.page.openEditor({ currentTarget: { dataset: { section: 1 } } });
    await h.page.saveEdit();
    assert.equal(h.calls.actions.length, 1);
    assert.equal(h.calls.actions[0].revision, 4);
  });

  test(ext + ': switching accounts during PDF validation cannot open another account’s file', async () => {
    const finished = book({ status: 'completed', done: 3, pages: book().pages.map(p => ({...p, status: 'passed', version: 1})) });
    const h = harness(ext, finished);
    let afterRead;
    h.wx.getFileSystemManager = () => ({
      unlink: options => h.calls.removed.push(options.filePath),
      readFile: options => { afterRead = options.success; },
    });
    await h.page.onLoad({ task_no: task });
    await h.page.openPDF();
    const pdf = h.calls.downloads.find(item => item.url.includes('/page-book/pdf?'));
    pdf.success({ statusCode: 200, tempFilePath: '/tmp/previous-account.pdf' });
    h.storage.token = 'token-b';
    h.storage.userInfo = { id: 12, token: h.storage.token };
    afterRead({ data: new Uint8Array([37, 80, 68, 70, 45]).buffer });
    assert.equal(h.calls.documents.length, 0);
    assert.deepEqual(h.calls.removed, ['/tmp/previous-account.pdf']);
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': returning while a pause is pending cannot roll the book back to running', async () => {
    const { page, api } = harness(ext, book());
    await page.onLoad({ task_no: task });
    let finish;
    const reads = [];
    api.getPageBook = () => new Promise(resolve => reads.push(resolve));
    api.updatePageBook = () => new Promise(resolve => { finish = resolve; });
    const oldRead = page.reload();
    const pause = page.pauseBook();
    page.onHide();
    page.onShow();
    finish(book({ revision: 4, status: 'paused' }));
    await pause;
    reads.forEach(resolve => resolve(book()));
    await oldRead;
    await tick();
    assert.equal(page.data.revision, 4);
    assert.equal(page.data.status, 'paused');
    assert.equal(page.data.busy, false);
    assert.equal(reads.length, 1);
    api.getPageBook = async () => book({ revision: 3 });
    await page.reload();
    assert.equal(page.data.revision, 4);
    api.getPageBook = async () => book({ task_no: 'run_' + '2'.repeat(32), revision: 8 });
    await page.reload();
    assert.equal(page.data.status, 'paused');
    assert.equal(page.data.revision, 4);
  });

  test(ext + ': a conflict refreshes after the edit lock and preserves unsaved text', async () => {
    const { page, api } = harness(ext, book({status: 'paused'}));
    await page.onLoad({ task_no: task });
    page.selectPage({currentTarget: {dataset: {page: 3}}});
    page.openEditor({currentTarget: {dataset: {section: 1}}});
    page.editText({detail: {value: '最新修改'}});
    let reads = 0;
    api.updatePageBook = async () => { throw {statusCode: 409}; };
    api.getPageBook = async () => {
      assert.equal(page.data.busy, false);
      reads++;
      return book({revision: 5, status: 'paused'});
    };
    await page.saveEdit();
    await tick();
    assert.equal(reads, 1);
    assert.equal(page.data.revision, 5);
    assert.equal(page.data.editText, '最新修改');
    assert.equal(page.data.editorOpen, true);
    await page.saveEdit();
    assert.equal(reads, 1);
  });
}

// The actual profile wrapper retains the native page on token renewal and
// reuses its instance on account/entry changes. Drive the real profile callback,
// not just the isolated page lifecycle, with all network replies under test control.
async function guardedBook(value = book()) {
  const h = harness('js', value);
  const { wx, api, storage, calls } = h;
  const profiles = [], module = { exports: {} };
  wx.setStorageSync = (key, data) => { storage[key] = clone(data); };
  wx.request = options => {
    (options.url.endsWith('/profile') ? profiles : calls.requests).push(options);
    return { abort() {} };
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/profile-access.js'), 'utf8'), {
    wx, console, module, exports: module.exports,
    require(id) {
      if (id === './parameter') return { generateRequestParams: token => ({token}), paramsToHeaders: v => v };
      if (id.endsWith('/profile-validation')) return require(path.join(root, 'components/nickname-guard/profile-validation.js'));
      throw new Error('unexpected dependency ' + id);
    },
  }, { filename: 'profile-access.js' });
  const definition = module.exports.wrapProfileAccess(h.page);
  const page = Object.assign({}, definition, {
    route: 'pages/agentdetail/page-book',
    data: clone(definition.data),
    setData(patch, cb) { Object.assign(this.data, clone(patch)); cb?.(); },
  });
  const grant = async id => {
    const pending = profiles.shift();
    assert.equal(pending?.header.token, storage.token);
    pending.success({statusCode: 200, data: {code: 0, data: {id}}});
    await tick();
  };
  const renew = token => { page.onHide(); storage.token = token; page.onShow(); };
  api.getPageBook = async no => clone({...value, task_no: no});
  api.updatePageBook = async (no, input) => {
    calls.actions.push(clone(input));
    return book({task_no: no, status: 'paused', revision: input.revision + 1});
  };
  page.onLoad({ task_no: task });
  page.onShow();
  page.onReady();
  await grant(7);
  return { ...h, page, grant, renew };
}

test('page-book profile gate renews the same account only after verification and rechecks the book', async () => {
  const {page, calls, renew, grant, storage, api} = await guardedBook();
  let reads = 0;
  api.getPageBook = async () => { reads++; return book({revision: 5}); };
  renew('rotated');
  storage.userInfo = {id: 7, token: 'rotated'};
  await page.pauseBook();
  assert.equal(calls.actions.length, 0);
  assert.equal(reads, 0);
  await grant(7);
  assert.equal(page.current(), true);
  assert.equal(reads, 1);
  await page.pauseBook();
  assert.deepEqual(calls.actions, [{action: 'pause', revision: 5}]);
  assert.equal(page.data.status, 'paused');
  assert.equal(page.data.revision, 6);
});

test('page-book token refresh keeps a draft but fences its revision until a successful new read', async () => {
  const {page, api, calls, renew, grant} = await guardedBook(book({status:'paused'}));
  page.openEditor({currentTarget: {dataset: {section: 0}}});
  page.editText({detail: {value: '只保留这段草稿'}});
  let reply;
  api.getPageBook = () => new Promise(resolve => { reply = resolve; });
  renew('rotated');
  await grant(7);
  assert.equal(typeof reply, 'function');
  await page.saveEdit();
  assert.equal(calls.actions.length, 0);
  reply(book({status: 'paused', revision: 5}));
  await tick();
  await page.saveEdit();
  assert.equal(calls.actions.length, 0);
  assert.equal(page.data.editorOpen, true);
  assert.equal(page.data.editText, '只保留这段草稿');
  assert.match(page.data.error, /新进度|版本/);
  page.closeEditor();
  page.openEditor({currentTarget: {dataset: {section: 0}}});
  page.editText({detail: {value: '核对后更新'}});
  await page.saveEdit();
  assert.deepEqual(calls.actions, [{action: 'edit', revision: 5, page: 2, section: 0, text: '核对后更新'}]);
});

for (const swap of ['account', 'task']) {
  test('page-book late preview callbacks cannot remove the matching page of a new ' + swap, async () => {
    const {page, calls, renew, grant} = await guardedBook(book({current: 1}));
    const old = calls.downloads[0];
    if (swap === 'account') renew('another');
    else page.queueProfileEntry({task_no: 'run_' + '2'.repeat(32)});
    await grant(swap === 'account' ? 9 : 7);
    assert.equal(calls.downloads.length, 2);
    calls.downloads[1].success({statusCode: 200, tempFilePath: '/tmp/new.png'});
    old.fail();
    assert.equal(page.data.preview, '/tmp/new.png');
    assert.equal(page.data.previewError, '');
    assert.deepEqual(calls.removed, []);
    old.success({statusCode: 200, tempFilePath: '/tmp/old.png'});
    assert.equal(page.data.preview, '/tmp/new.png');
    assert.deepEqual(calls.removed, ['/tmp/old.png']);
  });
}

const finishedBook = () => book({status: 'completed', done: 3, pages: book().pages.map(p => ({...p, status:'passed', version:1}))});
const verifiedDownload = {statusCode: 200, data: {code: 0, data: {enterprise_wechat_verified: true, enterprise_wechat_contact: '顾问'}}};
for (const outcome of ['allow', 'deny', 'failure']) {
  test('page-book old PDF approval cannot affect the next account on ' + outcome, async () => {
    const {page, calls, renew, grant} = await guardedBook(finishedBook());
    const old = page.openPDF();
    renew('another');
    await grant(8);
    const fresh = page.openPDF();
    const current = page._authRequest;
    if (outcome === 'failure') calls.requests[0].fail();
    else calls.requests[0].success(outcome === 'allow' ? verifiedDownload :
      {statusCode: 200, data: {code: 0, data: {enterprise_wechat_bind_ticket: 'old-ticket'}}});
    await old;
    assert.equal(page._authRequest, current);
    assert.equal(page.data.busy, true);
    assert.equal(page.data.authOpen, false);
    assert.equal(page.data.error, '');
    assert.equal(calls.downloads.filter(x => x.url.includes('/pdf?')).length, 0);
    calls.requests[1].success(verifiedDownload);
    await fresh;
    const pdf = calls.downloads.filter(x => x.url.includes('/pdf?'));
    assert.equal(pdf.length, 1);
    assert.equal(pdf[0].header.token, 'another');
  });
}

for (const stage of ['download', 'read', 'open']) {
  test('page-book stale PDF ' + stage + ' callbacks leave the new session untouched', async () => {
    const {page, calls, renew, grant, wx} = await guardedBook(finishedBook());
    const reads = [];
    wx.getFileSystemManager = () => ({unlink: x => calls.removed.push(x.filePath), readFile: x => reads.push(x)});
    wx.openDocument = x => calls.documents.push(x);
    const open = async () => {
      const pending = page.openPDF();
      calls.requests.at(-1).success(verifiedDownload);
      await pending;
      return calls.downloads.at(-1);
    };
    const old = await open();
    const header = {data: new Uint8Array([37,80,68,70,45]).buffer};
    if (stage !== 'download') old.success({statusCode: 200, tempFilePath: '/tmp/a.pdf'});
    if (stage === 'open') reads[0].success(header);
    renew('another');
    await grant(8);
    const fresh = await open();
    if (stage === 'download') old.fail();
    if (stage === 'read') reads[0].success(header);
    if (stage === 'open') calls.documents[0].success();
    assert.equal(page.data.busy, true);
    assert.equal(page.data.error, '');
    assert.equal(calls.documents.length, stage === 'open' ? 1 : 0);
    fresh.success({statusCode: 200, tempFilePath: '/tmp/b.pdf'});
    reads.at(-1).success(header);
    calls.documents.at(-1).success();
    assert.equal(page.data.busy, false);
    assert.equal(page.data.error, '');
    assert.deepEqual(calls.removed, stage === 'download' ? [] : ['/tmp/a.pdf']);
  });
}

test('page-book renewed session keeps a same-revision edit and ignores the old save response', async () => {
  const {page, api, calls, renew, grant} = await guardedBook(book({status: 'paused'}));
  page.openEditor({currentTarget: {dataset: {section: 0}}});
  page.editText({detail: {value: '保留这段'}});
  const update = api.updatePageBook;
  let reply;
  api.updatePageBook = () => new Promise(resolve => { reply = resolve; });
  const old = page.saveEdit();
  renew('rotated');
  await grant(7);
  reply(book({status: 'paused', revision: 90}));
  await old;
  assert.equal(page.data.revision, 3);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.editorOpen, true);
  assert.equal(page.data.editText, '保留这段');
  api.updatePageBook = update;
  await page.saveEdit();
  assert.deepEqual(calls.actions, [{action: 'edit', revision: 3, page: 2, section: 0, text: '保留这段'}]);
});

test('page-book old phone verification cannot start a PDF download after the user changes', async () => {
  const {page, calls, renew, grant} = await guardedBook(finishedBook());
  const ask = page.openPDF();
  calls.requests[0].success({statusCode: 200, data: {code: 0, data: {enterprise_wechat_bind_ticket: 'prior-ticket'}}});
  await ask;
  const old = page.authorizePhone({detail: {code: 'allow'}});
  assert.equal(calls.requests[1].data.ticket, 'prior-ticket');
  renew('another');
  await grant(8);
  calls.requests[1].success(verifiedDownload);
  await old;
  assert.equal(calls.downloads.filter(x => x.url.includes('/pdf?')).length, 0);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.authOpen, false);
  await page.authorizePhone({detail: {code: 'stale'}});
  assert.equal(calls.requests.length, 2);
});

test('page-book storage token refresh alone cannot renew an unverified session', async () => {
  const {page, calls, storage} = harness('js');
  await page.onLoad({task_no: task});
  page.onHide();
  storage.token = 'unverified';
  storage.userInfo = {id: 7, token: storage.token};
  page.onShow();
  await page.pauseBook();
  assert.equal(page.current(), false);
  assert.equal(calls.actions.length, 0);
});

for (const ext of ['ts', 'js']) {
  test(ext + ': a stale image component error cannot remove a later preview', async () => {
    const { page, calls } = harness(ext, book({current: 1}));
    await page.onLoad({task_no: task});
    calls.downloads[0].success({statusCode: 200, tempFilePath: '/tmp/first.png'});
    const renderError = () => ({ currentTarget: { dataset: { request: page.data.previewGeneration } } });
    const old = renderError();
    page.previewFailed();
    page.loadPreview();
    calls.downloads[1].success({statusCode: 200, tempFilePath: '/tmp/second.png'});
    page.previewFailed(old);
    assert.equal(page.data.preview, '/tmp/second.png');
    assert.equal(calls.removed.includes('/tmp/second.png'), false);
    page.previewFailed(renderError());
    assert.equal(page.data.preview, '');
    assert.equal(calls.removed.includes('/tmp/second.png'), true);
    assert.match(fs.readFileSync(path.join(root, 'pages/agentdetail/page-book.wxml'), 'utf8'),
      /<image\b[^>]*data-request="{{previewGeneration}}"[^>]*binderror="previewFailed"/);
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': the reader opens a finished page, keeps the chosen page during polling and resumes at the actual gap', async () => {
    const h = harness(ext);
    await h.page.onLoad({ task_no: task });
    assert.equal(h.page.data.current, 2);
    assert.equal(h.page.data.selectedNumber, 1);
    assert.equal(h.calls.downloads.length, 1);
    h.page.nextPage();
    await h.page.reload(false);
    assert.equal(h.page.data.selectedNumber, 2);
    const paused = book({ status: 'paused', done: 2, current: 0 });
    paused.pages[1].status = 'pending';
    Object.assign(paused.pages[2], { status: 'passed', version: 2 });
    h.page.applyBook(paused);
    assert.equal(h.page.data.resumeLabel, '从第 2 页继续');
    assert.equal(h.calls.actions.length, 0);
  });

  test(ext + ': the table of contents keeps same-name alternatives separate and binds thumbnails by exact target', async () => {
    const outline = book({status:'outline', done:0, current:0, total:5});
    const base = outline.pages[2];
    outline.pages.push({...base, number:4, target_id:'D1P1R2', title:'一层·书房'},
      {...base, number:5, target_id:'D1P2R1'});
    for (const page of outline.pages) Object.assign(page, {status:'pending', version:0});
    const detail = {route:'pages/agentdetail/agentdetail', getBookPresentation(no) {
      assert.equal(no, task);
      return {prompt:'请整理成册', rows:[
        {id:'D2P1R1', floor:'一层', room:'接待区', kind:'room_render', thumbnail:'https://example.invalid/foreign'},
        {id:'D1P1R1', floor:'一层', room:'接待区', kind:'room_render', thumbnail:'https://example.invalid/right'},
        {id:'D1P1R2', floor:'一层', room:'书房', kind:'room_render', thumbnail:'http://example.invalid/unsafe'},
      ]};
    }};
    const {page, calls} = harness(ext, outline, false, detail);
    await page.onLoad({task_no:task});
    assert.deepEqual(clone(page.data.chapters.map(c => c.range)), ['01 – 02','03 – 04','05']);
    assert.equal(page.data.coverThumbnail, 'https://example.invalid/right');
    assert.equal(page.data.chapters[2].thumbnail, '');
    assert.doesNotMatch(JSON.stringify(page.data), /foreign|unsafe/);
    page.openOutline();
    page.selectOutline({currentTarget:{dataset:{page:3}}});
    assert.equal(page.data.selectedThumbnail, 'https://example.invalid/right');
    assert.equal(page.data.outlineOpen, false);
    page.nextPage();
    assert.equal(page.data.selectedThumbnail, '');
    assert.equal(calls.actions.length, 0, 'reading a chapter may not start the job');
    page.applyBook({...outline, archived:true});
    assert.doesNotMatch(JSON.stringify(page.data), /example.invalid|请整理成册/);
  });
}

const readerCompiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('native reader separates preview navigation from progress, preserves page editing and hides mutations on archives',
  {skip:!fs.existsSync(readerCompiler)}, async () => {
    const file = './pages/agentdetail/page-book.wxml', ctx = vm.createContext({window:{},console});
    vm.runInContext(require('node:child_process').execFileSync(readerCompiler,[file],{cwd:root,encoding:'utf8',timeout:10000}), ctx);
    const render = ctx.$gwx(file), {page, calls} = harness('js');
    const view = () => JSON.stringify(render({...page.data,__profileAccessMounted:true}));
    await page.onLoad({task_no:task});
    calls.downloads[0].success({statusCode:200,tempFilePath:'/tmp/cover.png'});
    assert.match(view(), /正在生成第 2 页/);
    assert.match(view(), /pageBookPreview/);
    page.openOutline();
    assert.match(view(), /方案册目录/);
    assert.doesNotMatch(view(), /D1P1R1/);
    page.selectOutline({currentTarget:{dataset:{page:3}}});
    page.applyBook(book({status:'paused'}));
    page.openEditor({currentTarget:{dataset:{section:1}}});
    assert.match(view(), /修改本页文字/);
    assert.match(view(), /保存本页/);
    page.closeEditor();
    page.applyBook(book({status:'completed',archived:true}));
    assert.match(view(), /下载归档 PDF/);
    assert.doesNotMatch(view(), /retryPage|toggleLock|openEditor/);
  });

test('a matching reception room may illustrate the outline, but editing still shows only the selected room', async () => {
  const value = book({status:'outline', current:0, done:0, total:4});
  value.pages[2].title = '一层·储物间';
  value.pages.push({...value.pages[2], number:4, target_id:'D1P1R2', title:'一层·接待区'});
  const detail = { route:'pages/agentdetail/agentdetail', getBookPresentation() {
    return {prompt:'整理成册', rows:[
      {id:'D1P1R1',floor:'一层',room:'储物间',kind:'room_render',thumbnail:'https://example.invalid/store'},
      {id:'D1P1R2',floor:'一层',room:'接待区',kind:'room_render',thumbnail:'https://example.invalid/reception'},
    ]};
  }};
  const {page} = harness('js', value, false, detail);
  await page.onLoad({task_no:task});
  assert.equal(page.data.coverThumbnail,'https://example.invalid/reception');
  page.selectPage({currentTarget:{dataset:{page:3}}});
  assert.equal(page.data.selectedThumbnail,'https://example.invalid/store');
  const direct = harness('js', value, false, {...detail,route:'pages/agentdetail/other'});
  await direct.page.onLoad({task_no:task});
  assert.equal(direct.page.data.coverThumbnail,'');
});

test('native book keeps confirmation in the activity line and reports only true running and merging states',
  {skip:!fs.existsSync(readerCompiler)}, async () => {
    const file = './pages/agentdetail/page-book.wxml', ctx = vm.createContext({window:{},console});
    vm.runInContext(require('node:child_process').execFileSync(readerCompiler,[file],{cwd:root,encoding:'utf8',timeout:10000}), ctx);
    const render = ctx.$gwx(file);
    const value = book({status:'outline',current:0,done:0});
    value.pages = value.pages.map(page => ({...page,status:'pending',version:0}));
    const {page, calls} = harness('js',value,false,{route:'pages/agentdetail/agentdetail'});
    await page.onLoad({task_no:task});
    const screen = () => JSON.stringify(render({...page.data,__profileAccessMounted:true}));
    assert.match(screen(), /确认并开始编排/);
    assert.match(screen(), /继续提问/);
    assert.doesNotMatch(screen(), /正在编排|正在生成|home-icon|确认目录并开始生成/);
    page.openOutline();
    assert.doesNotMatch(screen(), /查看逐页状态/);
    page.closeOutline();
    page.applyBook({...value,status:'ready',done:3,pages:value.pages.map(p=>({...p,status:'passed',version:1}))});
    assert.match(screen(), /合并并检查 PDF/);
    assert.doesNotMatch(screen(), /正在合并 PDF/);
    assert.deepEqual(calls.actions,[]);
    await page.finishBook();
    assert.deepEqual(calls.actions,[{action:'finish',revision:3}]);
  });

test('leaving an outline for the composer never starts the book and cannot return across accounts', async () => {
  const queued = [];
  const detail = {route:'pages/agentdetail/agentdetail',queueBookComposer(id,action) {
    queued.push([id,action]);return ()=>{};
  }};
  const {page,calls,storage}=harness('js',book({status:'outline'}),false,detail);
  await page.onLoad({task_no:task});
  page.continueChat({currentTarget:{dataset:{action:'attach'}}});
  assert.deepEqual(queued,[[task,'attach']]);
  assert.deepEqual(calls.navigation,[['back',1]]);
  storage.userInfo.id=8;
  page.continueChat({currentTarget:{dataset:{action:'voice'}}});
  assert.equal(queued.length,1);
  assert.deepEqual(calls.actions,[]);
});

test('21–28 use archive and shared microphone artwork and distinguish paging arrows from row links', () => {
  const base = path.join(root,'pages/agentdetail/page-book');
  const view = fs.readFileSync(base+'.wxml','utf8'), style=fs.readFileSync(base+'.scss','utf8');
  assert.ok(style.includes('@import "../../styles/agent-controls";'));
  for (const [icon,size] of [['archive',32],['mic',40],['plus',42],['close',38],['order-list',32]]) {
    assert.ok(view.includes('name="'+icon+'" size="'+size+'rpx"'),icon);
  }
  const arrows = [...view.matchAll(/name="chevron-right" size="(\d+)rpx"/g)].map(match=>match[1]);
  assert.equal(arrows.filter(size=>size==='38').length,1);
  assert.ok(arrows.length > 1 && arrows.every(size=>size==='28'||size==='38'));
  assert.doesNotMatch(style, /\.mic-head|\.nav-tools|\.sheet-head button\.close/);
});
