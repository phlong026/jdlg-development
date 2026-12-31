'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), vm = require('node:vm'), path = require('node:path');
const root = path.join(__dirname, '../miniprogram');
const task = 'run_' + 'a'.repeat(32);
const event = page => ({currentTarget:{dataset:{page}}});
const tick = () => new Promise(resolve => setImmediate(resolve));
function fixture() {
  const items = ['D1P2','D1P2R1','D1P3','D1P3R1'].map((id,i) => ({
    id, kind:i % 2 ? 'room_render' : 'color_plan', floor:'二层', label:i % 2 ? '主卧' : '二层彩平', status:'completed',
    artifact:{artifact_id:'art_' + String(i).repeat(32), version_no:i + 1, preview_url:'https://private.invalid/should-not-be-downloaded'},
  }));
  return { task_no:task, status:'completed', design_progress:{items, completed:4, total:4, pdf_state:'generated'},
    documents:[{title:'二层方案',version_no:3,current_run:true}] };
}
function harness(ext, q = fixture(), opts = {}) {
  const calls = { requests:[], downloads:[], shares:[], saves:[], removed:[], aborted:0 };
  const storage = { token:'fixture-token', userInfo:{id:7} };
  let def;
  const verified = {enterprise_wechat_verified:true,enterprise_wechat_contact:'contact'};
  const wx = {
    getStorageSync: key => storage[key],
    getDeviceInfo: () => ({platform:'windows'}),
    request(o) {
      calls.requests.push(o);
      const data = opts.manual && o.method === 'GET' ? {enterprise_wechat_bind_ticket:'private-ticket'} : verified;
      o.success({statusCode:200,data:{code:0,data}});
      return {abort(){}};
    },
    downloadFile(o) {
      calls.downloads.push(o);
      if (!opts.hold) o.success({statusCode:opts.status || 200,tempFilePath:'/tmp/package.zip'});
      return {abort(){calls.aborted++;}};
    },
    getFileSystemManager: () => ({
      readFile(o) {o.success({data:new Uint8Array(opts.bad ? [0,1,2,3] : [80,75,3,4]).buffer});},
      unlink(o) {calls.removed.push(o.filePath);o.success?.();},
    }),
    shareFileMessage(o) {calls.shares.push(o);o.success?.();o.complete?.();},
    saveFileToDisk(o) {calls.saves.push(o);o.success?.();o.complete?.();},
  };
  let src = fs.readFileSync(path.join(root,'pages/agentdetail/deliverables.'+ext),'utf8');
  src = src.replace(/^\/\/ @ts-nocheck\n/,'').replace(/\nexport \{\};\n?$/,'\n');
  vm.runInNewContext(src, {wx, Page:x=>{def=x;}, console, setTimeout, clearTimeout,
    require(name) {
      if (name === './design-view') return require(path.join(root,'pages/agentdetail', name));
      if (name.endsWith('/agent-api')) return {getRun:async id=>{assert.equal(id,task);return q;}};
      if (name.endsWith('/parameter')) return {generateRequestParams:(token,body,fullPath)=>({token,fullPath}),paramsToHeaders:x=>x};
      throw new Error(name);
    },
  });
  const p = {...def, data:JSON.parse(JSON.stringify(def.data)), setData(next){Object.assign(this.data,next);}};
  return {p,calls,storage, async start(){p.onLoad({task});p.onShow();await tick();}};
}

for (const ext of ['ts','js']) {
  test(ext + ': export groups alternate plans by exact page, obtains the original bundle and waits for a second user action', async () => {
    const h = harness(ext), {p,calls} = h;
    await h.start();
    assert.equal(p.data.rows.length, 4);
    assert.equal(p.data.floors.length, 2);
    assert.equal(p.data.rows[3].version, 4);
    await p.preparePackage();await tick();
    const url = '/api/v1/miniprogram/agent/runs/'+task+'/deliverables';
    assert.equal(calls.downloads[0].header.fullPath, url);
    assert.equal(calls.downloads[0].url, 'https://api.jiadilingguang.com'+url);
    assert.equal(p.data.ready,true);assert.equal(calls.shares.length,0);assert.equal(calls.saves.length,0);
    assert.doesNotMatch(JSON.stringify(p.data), /private-ticket|fixture-token|tmp\/package|private.invalid/);
    p.sharePackage();assert.equal(calls.shares.length,1);
    p.savePackage();assert.equal(calls.saves.length,1);
    p.selectFloor(event('D1P2'));assert.equal(p.data.rows.length,2);assert.equal(p.data.ready,false);
    p.selectFloor(event('D1P2&task=other'));assert.equal(p.data.selectedPage,'D1P2');
    await p.preparePackage();await tick();
    assert.equal(calls.downloads[1].header.fullPath, url+'?page=D1P2');
    assert.equal(calls.removed.length,1);
    assert.equal(p.data.ready, true);
    h.storage.userInfo.id = 9;
    p.sharePackage();assert.equal(calls.shares.length,1);
    assert.equal(p.data.ready,false,'account changes must remove a prepared ZIP');
    assert.equal(p.data.rows.length,0,'account changes must remove room names');
    p.onHide();assert.equal(p.data.ready,false);assert.equal(p.data.rows.length,0);
  });
  test(ext + ': pending PDF, incomplete or inconsistent items never masquerade as a finished set', async () => {
    const q=fixture();q.design_progress.pdf_state='pending';
    const h=harness(ext,q);await h.start();
    await h.p.preparePackage();assert.equal(h.calls.downloads.length,0);
    h.p.selectFloor(event('D1P3'));await h.p.preparePackage();await tick();assert.equal(h.calls.downloads.length,1);
    for (const change of [q=>{q.status='failed';}, q=>{q.design_progress.items[1].status='pending';},
      q=>{q.design_progress.items[2].id='D1P2';}, q=>{q.design_progress.items[1].id='../../invalid';}]) {
      const invalid=fixture();change(invalid);
      const x=harness(ext,invalid);await x.start();await x.p.preparePackage();
      assert.equal(x.calls.downloads.length,0);assert.ok(x.p.data.error);
    }
  });
  test(ext + ': phone approval is bound to selected package and never stored in page data', async () => {
    const h = harness(ext,fixture(),{manual:true}), {p,calls}=h;await h.start();
    await p.preparePackage();assert.equal(calls.downloads.length,0);assert.equal(p.data.authOpen,true);
    assert.doesNotMatch(JSON.stringify(p.data),/private-ticket/);
    await p.authorizePhone({detail:{}});assert.equal(calls.downloads.length,0);
    await p.authorizePhone({detail:{code:'phone-code'}}); await tick();
    assert.equal(calls.requests[1].data.ticket,'private-ticket');assert.equal(calls.downloads.length,1);
    assert.equal(p.data.ready,true);assert.equal(calls.shares.length,0);
  });
  test(ext + ': hidden page aborts a download, rejects a late file, and rejects non-ZIP and HTTP failure bodies',async()=>{
    const h=harness(ext,fixture(),{hold:true});await h.start();
    void h.p.preparePackage();await tick();void h.p.preparePackage();await tick();
    assert.equal(h.calls.downloads.length,1);
    h.p.onHide();assert.equal(h.calls.aborted,1);
    h.calls.downloads[0].success({statusCode:200,tempFilePath:'/tmp/expired.zip'});await tick();
    assert.equal(h.p.data.ready,false);assert.deepEqual(h.calls.removed,['/tmp/expired.zip']);
    for(const opts of [{bad:true},{status:403},{status:409},{status:413},{status:429},{status:503}]) {
      const x=harness(ext,fixture(),opts);await x.start();await x.p.preparePackage();await tick();
      assert.ok(x.p.data.error);assert.equal(x.p.data.ready,false);assert.equal(x.calls.shares.length,0);
    }
  });
}

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('native package page requires access and a user gesture for each file handoff', {skip:!fs.existsSync(compiler)}, async()=>{
  const file='./pages/agentdetail/deliverables.wxml', ctx=vm.createContext({window:{},console});
  vm.runInContext(require('node:child_process').execFileSync(compiler,[file],{cwd:root,encoding:'utf8',timeout:10000}),ctx);
  const render=ctx.$gwx(file), h=harness('js');await h.start();
  const screen=mounted=>JSON.stringify(render({...h.p.data,__profileAccessMounted:mounted}));
  assert.doesNotMatch(screen(false), /preparePackage|主卧/);
  assert.match(screen(true),/goBack/);assert.match(screen(true),/goHome/);
  assert.match(screen(true),/preparePackage/);assert.match(screen(true),/主卧/);assert.doesNotMatch(screen(true),/sharePackage/);
  await h.p.preparePackage();await tick();assert.match(screen(true),/sharePackage/);assert.match(screen(true),/savePackage/);
});

for (const ext of ['ts','js']) {
  test(ext + ': full and floor packages retain both views and reject an incomplete room', async () => {
    const snap = fixture(), progress = snap.design_progress;
    const first = progress.items[1];
    Object.assign(first, {id:'D1P2R1V1', view_index:1, view_count:2});
    progress.items.splice(2, 0, {...first, id:'D1P2R1V2', view_index:2, artifact:{...first.artifact,artifact_id:'art_'+'a'.repeat(32)}});
    progress.completed = progress.total = 5;
    const h = harness(ext, snap);
    await h.start();
    assert.equal(h.p.data.rows.length, 5);
    await h.p.preparePackage(); await tick();
    h.p.selectFloor(event('D1P2'));
    assert.equal(h.p.data.rows.length, 3);
    assert.equal(h.p.data.rows[2].id, 'D1P2R1V2');
    await h.p.preparePackage(); await tick();
    assert.equal(h.calls.downloads.length, 2);
    progress.items.splice(2,1);
    progress.total = progress.completed = 4;
    const partial = harness(ext,snap);
    await partial.start();
    assert.equal(partial.p.data.rows.length, 0);
  });
}
