'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const root = path.resolve(__dirname, '../miniprogram');
const prefix = '/app/jdlg-agent-material-preview-v1/';
const allowed = [0,1,2].map(i => prefix + 'preview-' + i + '.pdf');
const pdf = () => Uint8Array.from(Buffer.from('%PDF-1.4\nfixture\n%%EOF')).buffer;
function driver(ext, files = new Map()) {
  const events = [], held = new Set();
  const fsApi = {
    mkdir(o) { assert.equal(o.dirPath,prefix.slice(0,-1));o.success(); },
    access(o) { assert.equal(o.path,prefix.slice(0,-1));o.success(); },
    writeFile(o) { events.push(['write',o.filePath]);files.set(o.filePath,o.data);o.success(); },
    stat(o) { o.success({stats:{size:files.get(o.path).byteLength,isFile:()=>true}}); },
    readFile(o) { assert.equal(o.length,8);o.success({data:files.get(o.filePath).slice(0,o.length)}); },
    unlink(o) { events.push(['unlink',o.filePath]);
      if(held.has(o.filePath))return o.fail({errMsg:'unlink:fail permission denied'});
      if(!files.delete(o.filePath))return o.fail({errMsg:'unlink:fail no such file or directory'});
      o.success();
    },
  };
  const wx={env:{USER_DATA_PATH:'/app'},getFileSystemManager:()=>fsApi,
    openDocument(o) { assert.equal(o.fileType,'pdf');assert.equal(o.showMenu,false);events.push(['open',o.filePath]);o.success(); }};
  const exports = {};
  const mod = {exports};
  const code=fs.readFileSync(path.join(root,'utils/agent-preview-files.'+ext),'utf8')
    .replace(/^\/\/ @ts-nocheck\n/,'').replace(/\nexport \{\};\n?$/,'\n');
  vm.runInNewContext(code,{wx,module:mod,exports,setTimeout,clearTimeout});
  return {api:mod.exports,files,events,held,fsApi,wx};
}
for(const ext of ['js','ts']){
  test(ext+': app launch cleans only exact private slots after a crash without enumerating storage',async()=>{
    const foreign=['/app/agent_legacy.pdf',prefix+'preview-4.pdf',prefix+'x.pdf',prefix+'preview-1.pdf.bak','/app/customer.pdf'];
    const files=new Map(foreign.map(name=>[name,pdf()]));
    const old=driver(ext,files), active=old.api.reserve();
    await active.open(pdf(),()=>true);
    assert.equal(files.size,foreign.length+1,'success is not a close callback');
    await old.api.sweep();
    assert.equal(files.size,foreign.length+1,'never delete an active native preview');
    const fresh=driver(ext,files);
    await fresh.api.sweep();
    assert.deepEqual([...files.keys()],foreign);
    assert.deepEqual(fresh.events.map(ev=>ev[1]).sort(),allowed);
    const boot=fs.readFileSync(path.join(root,'app.'+ext),'utf8');
    assert.match(boot,/onLaunch\([^)]*\)[^{]*\{[\s\S]{0,260}agent-preview-files['"]\)\.sweep\(\)/);
  });
  test(ext+': failed cleanup never overwrites a suspect file; successful later sweep recovers it',async()=>{
    const d=driver(ext);
    for(const file of allowed){d.files.set(file,new ArrayBuffer(12));d.held.add(file)}
    await d.api.sweep();
    assert.throws(()=>d.api.reserve());
    assert.ok(d.events.every(ev=>ev[0]==='unlink'));
    d.held.clear();
    await d.api.sweep();
    assert.equal(d.files.size,0);
    const held=[d.api.reserve(),d.api.reserve(),d.api.reserve()];
    assert.throws(()=>d.api.reserve());
    await Promise.all(held.map(r=>r.open(pdf(),()=>true)));
    assert.equal(new Set(d.events.filter(e=>e[0]==='open').map(e=>e[1])).size,3);
    d.held.add(allowed[0]);
    await Promise.all(held.map(r=>r.release()));
    assert.equal(d.files.size,1);
    d.held.clear();await d.api.sweep();assert.equal(d.files.size,0);
  });
  test(ext+': a stale generation and corrupt local files cannot be opened or escape cleanup',async()=>{
    for(const action of ['account','size','header','late','permission','open-failure']){
      const d=driver(ext), lease=d.api.reserve();let ok=true;
      const normal=d.fsApi.writeFile;
      d.fsApi.writeFile=o=>{
        if(action==='header')o.data=new ArrayBuffer(o.data.byteLength);
        if(action==='size')o.data=pdf().slice(0,10);
        if(action==='account')ok=false;
        if(action==='late')lease.release();
        if(action==='permission'){o.fail({errMsg:'private filename'});return;}
        normal(o);
      };
      if(action==='open-failure')d.wx.openDocument=o=>o.fail({errMsg:'private filename'});
      await assert.rejects(lease.open(pdf(),()=>ok));
      await lease.release();
      assert.equal(d.events.filter(e=>e[0]==='open').length,0);
      assert.equal(d.files.size,0);
    }
  });
}

test('late native removal cannot race reuse of any timed-out preview slots',async()=>{
  const d=driver('js'),late=[];
  d.fsApi.unlink=o=>late.push(o); // mimic a native request with no immediate result
  const start=Date.now();
  await d.api.sweep();
  assert.ok(Date.now()-start<4000);
  assert.equal(late.length,3);
  assert.throws(()=>d.api.reserve());
  late.forEach(o=>o.success());
  await d.api.sweep();
  assert.equal(late.length,3);
  assert.throws(()=>d.api.reserve());
});
