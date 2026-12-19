'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const {prepareDesign} = require('../miniprogram/pages/agentdetail/design-view.js');

test('核对图纸入口和费用按当前选择刷新，缺失用量不作免费承诺', () => {
  const p = { total: 4, completed: 0, can_review_plan: true, batch_token: 'a'.repeat(32),
    unit_stones: 20, full_batch_count: 4, full_batch_max_stones: 80, full_batch_token: 'b'.repeat(32),
    estimate: { balance: 60, daily_remaining: 1, seconds_per_image: 81 },
    items: [1,2,3,4].map(n=>({ id:'D1P1R'+n, floor:'一层', room:'卧室'+n, label:'卧室'+n, kind:'room_render', status:'pending' })) };
  const snap = { status:'completed', intent:{ plan:{workflow:'design_document'} }, design_progress:p };
  const d = prepareDesign(snap, x=>x);
  assert.equal(d.view().canReviewPlan, true);
  assert.equal(d.rows[0].floor, '一层');
  assert.equal(d.rows[0].kind, 'room_render');
  assert.equal(d.rows[0].room, '卧室1');
  assert.match(d.batch.selection([], true).designBatch.estimate, /余额不足/);
  assert.match(d.batch.selection([], true).designBatch.estimate, /至少 2 批/);
  assert.match(d.batch.selection([], true).designBatch.estimate, /约 6 分钟/);
  const single = d.batch.selection(['D1P1R1']).designBatch.estimate;
  assert.match(single, /约 2 分钟/);
  assert.doesNotMatch(single, /不足/);
  delete p.estimate;
  assert.match(prepareDesign(snap, x=>x).batch.selection([], true).designBatch.estimate, /未获取/);
  snap.usage = {unknown:true};
  assert.equal(prepareDesign(snap, x=>x).view().canReviewPlan, false);
});

const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
function reviewPage(ext, sample = '') {
  const form = { token: 'a'.repeat(32), sample, can_add:true, style_locked: !!sample, unit:20,
    style: { name:'新宋式', description:'原木', materials:['木材'] },
    floors: [1,2].map(page=>({id:'D1P'+page,page,name:page+'层',locked:!!sample && page===1,
      rooms:[{ id:'D1P'+page+'R1', name:'书房', locked:!!sample && page===1, box:{x:2,y:3,width:30,height:28} }]})) };
  const task = 'run_'+'1'.repeat(32);
  let account = 'owner', page;
  const saved=[], downloads=[], modals=[];
  const api = {reviewPlan: async (no, edit) => {
    assert.equal(no,task); if (edit) {saved.push(JSON.parse(JSON.stringify(edit)));return {saved:true};} return form;
  }, getRun: async ()=>({design_progress:{batch_token:form.token,items:[{artifact:{artifact_id:sample,preview_url:'https://example.invalid/sample'}}]}})};
  const wx = { getStorageSync:key=>key==="userInfo"?{id:7}:account, downloadFile(o){downloads.push(o);return {abort(){}};},
    showModal(opts){modals.push(opts);opts.success({confirm:true});}, showToast(){},navigateBack(){},
    getFileSystemManager:()=>({unlink(){}}) };
  const filename=path.resolve(__dirname,'../miniprogram/pages/agentdetail/plan-review.'+ext);
  vm.runInNewContext(fs.readFileSync(filename,'utf8').replace(/export \{\};\s*$/, ''), {
    Page:p=>{page=p;page.setData=data=>Object.assign(page.data,data);},wx,
    require:name=>name.endsWith('agent-api')?api:{generateRequestParams:()=>({}),paramsToHeaders:()=>({})}
  });
  return {page,task,form,saved,modals,downloads,change:()=>{account='other';}};
}
const event=(index,field,value)=>({currentTarget:{dataset:{index,field}},detail:{value}});
for (const ext of ['js','ts']) {
  test(ext+' 修改房间和风格只更新核对表，切层时忽略旧预览',async()=>{
    const {page,task,saved,downloads}=reviewPage(ext);
    await page.onLoad({task});
    page.selectFloor(event(1));
    downloads[0].success({statusCode:200,tempFilePath:'old'});
    downloads[1].success({statusCode:200,tempFilePath:'right'});
    assert.equal(page.data.preview,'right');
    page.editRoom(event(0,'name','北侧衣帽间'));
    page.editRoom(event(0,'width','20.5'));
    page.editStyle(event(0,'lighting','暖白'));
    page.addRoom();
    assert.equal(page.data.form.floors[1].rooms.length,2);
    page.removeRoom(event(1));
    await page.savePlan();
    assert.equal(saved.length,1);
    assert.equal(saved[0].floors[1].rooms[0].name,'北侧衣帽间');
    assert.equal(saved[0].floors[1].rooms[0].box.width,20.5);
    assert.equal(saved[0].style.lighting,'暖白');
    assert.equal(saved[0].floors[0].rooms[0].name,'书房');
    assert.equal(JSON.stringify(saved).includes('right'), false);
  });
  test(ext+' 拒绝越界框和切账号后保存，已交付样图需明确认可',async()=>{
    const a=reviewPage(ext,'art_'+'1'.repeat(32));
    await a.page.onLoad({task:a.task});
    a.page.editRoom(event(0,'name','拒绝篡改'));
    assert.equal(a.page.data.form.floors[0].rooms[0].name,'书房');
    await a.page.savePlan();
    assert.equal(a.saved.length,0);
    a.page.toggleSample();
    a.page.selectFloor(event(1));
    a.page.editRoom(event(0,'x','91'));
    await a.page.savePlan();assert.equal(a.saved.length,0);
    a.page.editRoom(event(0,'x','20'));
    await a.page.savePlan();assert.equal(a.saved[0].accept_sample,a.form.sample);
    const b=reviewPage(ext);
    await b.page.onLoad({task:b.task});b.change();
    await b.page.savePlan();assert.equal(b.saved.length,0);
  });
}
test('样图等待认可时先核对，确认后才显示下一批费用',()=>{
  const p={completed:1,total:2,can_review_plan:true,sample_pending:true,batch_token:'a'.repeat(32),unit_stones:20,
    items:[{kind:'color_plan',id:'D1P1',label:'一层彩平',status:'completed'},
      {kind:'room_render',id:'D1P1R1',label:'一层·门厅',status:'pending'}]};
  const snapshot={status:'completed',intent:{plan:{workflow:'design_document'}},design_progress:p};
  const blocked=prepareDesign(snapshot,x=>x);
  assert.equal(blocked.batch,null);
  assert.equal(blocked.view().canReviewPlan,true);
  p.sample_pending=false;
  assert.equal(prepareDesign(snapshot,x=>x).batch.eligible.length,1);
});
