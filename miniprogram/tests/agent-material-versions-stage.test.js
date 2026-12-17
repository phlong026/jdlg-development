'use strict';
const assert=require('node:assert/strict');
const test=require('node:test');
const {materialVersionPanel,initial}=require('../miniprogram/utils/agent-material-version-panel');
const art=i=>'art_'+i.toString(16).padStart(32,'0');
const rows=[{slot_id:'f1',type:'floor_plan',name:'一层平面',image_id:art(1)},
 {slot_id:'r1',type:'room',floor_slot_id:'f1',name:'一层厅',image_id:art(2)},
 {slot_id:'f2',type:'floor_plan',name:'二层平面',image_id:art(3)},
 {slot_id:'r2',type:'room',floor_slot_id:'f2',name:'二层卧室',image_id:art(4)}];
const reviewed={slots:rows.map(s=>({slot_id:s.slot_id,type:s.type,artifact_id:s.image_id})),names:rows.map(s=>s.name)};
const list=(high,low=high)=>Array.from({length:high-low+1},(_,i)=>({version:high-i,created_at:'2026-12-17T17:00:00Z'}));
const cv='conv_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
function page(api,{enabled,modal=async()=>true,open=async()=>{}}={}){
 const actor={id:7},p={data:{...initial,materialOpen:true,artifacts:[{artifact_id:art(5),title:'私有替换图'}]},_conversationID:cv,_identity:actor,_materialReview:reviewed,
   _allowed:true,current(){return p._allowed},sameAccount(){return p._allowed},releasePreview(){p._materialFile=null},
   setData(update){p.data={...p.data,...update}},closeMaterials(){p.setData({materialOpen:false})}};
 Object.assign(p,materialVersionPanel(api,{reserve:()=>({open})},modal,enabled));
 return p;
}
test('normal build does not probe archived versions or offer saving',async()=>{
 let calls=0;const p=page({listMaterialVersions:async()=>{calls++;return {can_save:true,versions:[]}}});
 await p.probeMaterialVersions();p.openMaterialVersions();await p.saveReviewedMaterialVersion();
 assert.equal(p.data.versionOpen,false);assert.equal(p.data.versionCanSave,false);assert.equal(calls,0);
});
test('faulty/absent server capability hides feature; read-only never saves',async()=>{
 const absent=page({listMaterialVersions:async()=>{throw Error('404')}},{enabled:true});await absent.probeMaterialVersions();assert.equal(absent.data.versionEnabled,false);
 const p=page({listMaterialVersions:async()=>({version:7,versions:list(7)})},{enabled:true});
 await p.probeMaterialVersions();p.openMaterialVersions();await p.editLatestMaterialVersion();await p.saveReviewedMaterialVersion();
 assert.equal(p.data.versionOpen,true);assert.equal(p.data.versionCanSave,false);assert.equal(p.data.versionEditing,null);
});
test('page 1 shows V7 and page 2 can read V1 without mixing scopes',async()=>{
 const opened=[];
 const p=page({
  listMaterialVersions:async(conversation,cursor)=>{assert.equal(conversation,cv);return cursor ? {versions:list(1)}:{versions:list(7,2),next_cursor:'cursor'};},
  getMaterialVersionPDF:async(conversation,version)=>{assert.equal(conversation,cv);return {version}},
 },{enabled:true,open:async pdf=>opened.push(pdf.version)});
 await p.probeMaterialVersions();p.openMaterialVersions();
 assert.deepEqual(p.data.versionRows.map(r=>r.version),[7,6,5,4,3,2]);await p.readMaterialVersion({currentTarget:{dataset:{version:7}}});
 await p.moreMaterialVersions();assert.deepEqual(p.data.versionRows.map(r=>r.version),[7,6,5,4,3,2,1]);assert.equal(p.data.versionHasOlder,false);
 await p.readMaterialVersion({currentTarget:{dataset:{version:1}}});assert.deepEqual(opened,[7,1]);
});
test('initial save requires confirmation, shows how rooms attach and retries exactly the same request',async()=>{
 const sent=[],notices=[];let allow=false;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:sent.length>=2?list(1):[]}),
  saveMaterialVersion:async(conversation,command)=>{assert.equal(conversation,cv);sent.push(command);if(sent.length===1)throw Error('uncertain');return {version:1};}},
  {enabled:true,modal:async options=>{notices.push(options.content);return allow;}});
 await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();assert.equal(sent.length,0);
 allow=true;await p.saveReviewedMaterialVersion();assert.equal(sent.length,1);assert.equal(p.data.versionPending,true);assert.equal(p.data.versionOpen,true);
 await p.retryMaterialVersionSave();assert.equal(sent.length,2);assert.deepEqual(sent[0],sent[1]);
 assert.match(sent[0].request_id,/^[a-f0-9]{32}$/);
 assert.deepEqual(sent[0].slots,rows);assert.equal(sent[0].base_version,0);
 assert.match(notices[1],/一层平面：一层厅\n二层平面：二层卧室/);assert.equal(p.data.versionRows[0].version,1);
});
test('edits submit only the explicitly changed room against current base',async()=>{
 const sent=[];let n=7;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:list(n)}),getMaterialVersion:async()=>({version:7,slots:rows}),
  saveMaterialVersion:async(_,command)=>{sent.push(command);n++;return{version:n};}},{enabled:true});
 await p.probeMaterialVersions();p.openMaterialVersions();await p.editLatestMaterialVersion();
 p.editMaterialVersionSlot({currentTarget:{dataset:{field:'name',id:'r2'}},detail:{value:'二层客房'}});
 p.editMaterialVersionSlot({currentTarget:{dataset:{field:'replacement',id:'r2'}},detail:{value:1}});
 await p.saveEditedMaterialVersion();assert.deepEqual(sent[0].changes,[{slot_id:'r2',name:'二层客房',image_id:art(5)}]);
 assert.equal(sent[0].base_version,7);assert.equal(sent[0].slots,undefined);assert.equal(p.data.versionRows[0].version,8);
});
test('replaced account and dismissed lifecycle drop late data and do not auto-save',async()=>{
 let finish,opened=0;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:list(7)}),getMaterialVersionPDF:async()=>new Promise(r=>{finish=r;})},
  {enabled:true,open:async()=>opened++});
 await p.probeMaterialVersions();p.openMaterialVersions();
 const read=p.readMaterialVersion({currentTarget:{dataset:{version:7}}});
 p._allowed=false;p.resetMaterialVersions();finish({version:7});await read;
 assert.equal(opened,0);assert.equal(p.data.versionOpen,false);assert.equal(p.data.versionRows.length,0);
});
test('same page and same actor can manually retry after background; no automatic request or cross-conversation reuse',async()=>{
 const commands=[];
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:[]}),
   saveMaterialVersion:async(_,cmd)=>{commands.push(cmd);throw Error('unknown');}},{enabled:true});
 await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();assert.equal(commands.length,1);
 p.resetMaterialVersions();await p.probeMaterialVersions();p.openMaterialVersions();
 assert.equal(commands.length,1);assert.equal(p.data.versionPending,true);assert.match(p.data.versionNotice,/手动确认/);
 await p.retryMaterialVersionSave();assert.deepEqual(commands,[commands[0],commands[0]]);
 p.resetMaterialVersions();p._conversationID='conv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';await p.probeMaterialVersions();p.openMaterialVersions();
 await p.retryMaterialVersionSave();assert.equal(commands.length,2);assert.equal(p.data.versionPending,false);
});
test('retained version metadata remains visible but withdrawn sources cannot enter edit or open any PDF',async()=>{
 let opened=0;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:list(7)}),
  getMaterialVersion:async()=>({version:7,source_status:'needs_review',slots:[]}),
  getMaterialVersionPDF:async()=>{throw Object.assign(Error('unresolved'),{statusCode:409});}
 },{enabled:true,open:async()=>opened++});
 await p.probeMaterialVersions();p.openMaterialVersions();
 assert.equal(p.data.versionRows[0].version,7);
 await p.editLatestMaterialVersion();
 assert.equal(p.data.versionEditing,null);assert.match(p.data.versionNotice,/来源待核/);
 await p.readMaterialVersion({currentTarget:{dataset:{version:7}}});
 assert.equal(opened,0);assert.equal(p.data.versionRows[0].sourceHeld,true);assert.match(p.data.versionNotice,/来源待核/);
});

test('committed same ID now restricted resolves pending without PDF, editing or a second retry',async()=>{
 const commands=[];let viewRequests=0,detailRequests=0;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:commands.length===0?[]:list(1)}),
  saveMaterialVersion:async(_,cmd)=>{
    commands.push(cmd);
    if(commands.length===1)throw Error('already committed; network response cut before client');
    return {version:1,created_at:'2026-12-17T17:00:00Z',source_status:'needs_review',slots:[]};
  },
  getMaterialVersionPDF:async()=>{viewRequests++;},
  getMaterialVersion:async()=>{detailRequests++;},
 },{enabled:true});
 await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();assert.equal(p.data.versionPending,true);
 p.resetMaterialVersions();await p.probeMaterialVersions();p.openMaterialVersions();
 assert.equal(commands.length,1);await p.retryMaterialVersionSave();
 assert.equal(commands.length,2);assert.deepEqual(commands[0],commands[1]);
 assert.equal(p.data.versionPending,false);assert.equal(p.data.versionRows[0].version,1);
 assert.equal(p.data.versionRows[0].sourceHeld,true);assert.match(p.data.versionNotice,/来源待核/);
 await p.readMaterialVersion({currentTarget:{dataset:{version:1}}});
 await p.editLatestMaterialVersion();await p.retryMaterialVersionSave();
 assert.equal(viewRequests,0);assert.equal(detailRequests,0);assert.equal(commands.length,2);
});

test('restricted successful confirmation survives a lagging or failed list, without opening, resaving or leaking across accounts',async()=>{
 for (const outcome of ['stale','failed']) {
  let gets=0,saves=0,opens=0;
  const p=page({listMaterialVersions:async()=>{
    gets++;if (gets>1 && outcome==='failed')throw Error('read timed out');
    return {can_save:true,versions:[]};
   },saveMaterialVersion:async()=>{
    saves++;return {version:1,created_at:'2026-12-17T17:00:00Z',source_status:'needs_review',slots:[]};
   },getMaterialVersionPDF:async()=>{opens++;}},{enabled:true});
  await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();
  assert.deepEqual(p.data.versionRows,[{version:1,date:'2026-12-17 17:00',sourceHeld:true}]);
  assert.match(p.data.versionNotice,/来源待核/);assert.equal(p.data.versionPending,false);
  await p.readMaterialVersion({currentTarget:{dataset:{version:1}}});await p.retryMaterialVersionSave();
  assert.equal(saves,1);assert.equal(opens,0);
  p._allowed=false;p.resetMaterialVersions();assert.equal(p._versionReceipt,null);assert.deepEqual(p.data.versionRows,[]);
 }
});
test('a mismatched returned version number is not accepted as a successful save',async()=>{
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:[]}),
  saveMaterialVersion:async()=>({version:7,created_at:'2026-12-17T17:00:00Z',source_status:'needs_review',slots:[]})},{enabled:true});
 await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();
 assert.equal(p.data.versionPending,true);assert.deepEqual(p.data.versionRows,[]);
 assert.equal(p._versionReceipt ?? null,null);
});

test('definitively stale unreserved edit clears pending, reloads the new version, and never retries or edits automatically',async()=>{
 let reads=0,edits=0;
 const writes=[];
 const p=page({listMaterialVersions:async()=>{
    reads++;return {can_save:true,versions:reads===2?list(7):list(reads===1?7:8)};
   },getMaterialVersion:async(_,version)=>{
    edits++;return {version,slots:rows};
   },saveMaterialVersion:async(_,cmd)=>{
    writes.push(cmd);throw Object.assign(Error('This request never started, stale baseline'),{statusCode:409,code:40917});
   }},{enabled:true});
 await p.probeMaterialVersions();p.openMaterialVersions();await p.editLatestMaterialVersion();
 p.editMaterialVersionSlot({currentTarget:{dataset:{field:'name',id:'r2'}},detail:{value:'新房间名'}});
 await p.saveEditedMaterialVersion();
 assert.equal(writes.length,1);assert.equal(writes[0].base_version,7);
 assert.equal(p.data.versionPending,false);assert.equal(p.data.versionEditing,null);
 assert.equal(p.data.versionNeedLatest,true);assert.match(p.data.versionNotice,/读取最新版本/);
 await p.retryMaterialVersionSave();await p.editLatestMaterialVersion();
 assert.equal(writes.length,1);assert.equal(edits,1);
 await p.refreshMaterialVersions();assert.equal(p.data.versionNeedLatest,false);
 assert.equal(p.data.versionRows[0].version,8);assert.equal(writes.length,1);assert.equal(edits,1);
 await p.editLatestMaterialVersion();assert.equal(p.data.versionEditing.version,8);
 assert.equal(p.data.versionEditing.slots[3].name,'二层卧室');assert.equal(writes.length,1);
});
test('generic conflict still retries the identical command after a newer version is listed',async()=>{
 let lr=0;
 const writes=[];
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:list(++lr===1?7:9)}),
   getMaterialVersion:async(_,version)=>({version,slots:rows}),
   saveMaterialVersion:async(_,cmd)=>{
    writes.push(cmd);
    if(writes.length===1)throw Object.assign(Error('lost or pending'),{statusCode:409,code:409});
    return {version:8,created_at:'2026-12-17T18:08:00Z',source_status:'verified',slots:rows};
   }},{enabled:true});
 await p.probeMaterialVersions();p.openMaterialVersions();await p.editLatestMaterialVersion();
 p.editMaterialVersionSlot({currentTarget:{dataset:{field:'name',id:'r2'}},detail:{value:'新房间名'}});
 await p.saveEditedMaterialVersion();assert.equal(p.data.versionPending,true);
 await p.loadEarlierVersions(true);assert.equal(p.data.versionRows[0].version,9);assert.equal(p.data.versionPending,true);
 await p.retryMaterialVersionSave();assert.deepEqual(writes[0],writes[1]);assert.equal(p.data.versionPending,false);
 assert.equal(writes.length,2);assert.equal(writes[0].base_version,7);
});
test('generic bad input after an ambiguous attempted save is not proof that nothing was committed',async()=>{
 let saves=0;
 const p=page({listMaterialVersions:async()=>({can_save:true,versions:[]}),
   saveMaterialVersion:async()=>{saves++;throw Object.assign(Error('source no longer valid'),{statusCode:400,code:400});}},{enabled:true});
 await p.probeMaterialVersions();await p.saveReviewedMaterialVersion();
 assert.equal(saves,1);assert.equal(p.data.versionPending,true);
});
