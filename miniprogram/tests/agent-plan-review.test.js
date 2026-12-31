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
function reviewPage(ext, sample = '', previous) {
  const form = { token: 'a'.repeat(32), sample, can_add:true, style_locked: !!sample, unit:20,
    style: { name:'新宋式', description:'原木', materials:['木材'] },
    floors: [1,2].map(page=>({id:'D1P'+page,page,name:page+'层',locked:!!sample && page===1,
      rooms:[{ id:'D1P'+page+'R1', name:'书房', locked:!!sample && page===1, box:{x:2,y:3,width:30,height:28} }]})) };
  const task = 'run_'+'1'.repeat(32);
  let account = 'owner', page;
  const saved=[], downloads=[], modals=[], backs=[];
  const api = {reviewPlan: async (no, edit) => {
    assert.equal(no,task); if (edit) {saved.push(JSON.parse(JSON.stringify(edit)));return {saved:true};} return form;
  }, getRun: async ()=>({design_progress:{batch_token:form.token,items:[{id:'D1P1R1',floor:'一层',room:'书房',kind:'room_render',artifact:{artifact_id:sample,preview_url:'https://example.invalid/sample'}}]}})};
  const wx = { getStorageSync:key=>key==="userInfo"?{id:7}:account, downloadFile(o){downloads.push(o);return {abort(){}};},
    showModal(opts){modals.push(opts);opts.success({confirm:true});}, showToast(){},navigateBack(options){backs.push(options);options?.success?.();},
    getFileSystemManager:()=>({unlink(){}}) };
  const filename=path.resolve(__dirname,'../miniprogram/pages/agentdetail/plan-review.'+ext);
  vm.runInNewContext(fs.readFileSync(filename,'utf8').replace(/export \{\};\s*$/, ''), {
    Page:p=>{page=p;page.setData=data=>Object.assign(page.data,data);},wx,
    getCurrentPages:()=>previous?[previous,page]:[page],
    require:name=>name.endsWith('agent-api')?api:{generateRequestParams:()=>({}),paramsToHeaders:()=>({})}
  });
  return {page,task,form,saved,modals,downloads,backs,change:()=>{account='other';}};
}
const event=(index,field,value)=>({currentTarget:{dataset:{index,field}},detail:{value}});
for (const ext of ['js','ts']) {
  test(ext+' 从风格和样图可返回原视图，保留房间编辑，不代替用户保存或授权',async()=>{
    const h=reviewPage(ext);
    await h.page.onLoad({task:h.task});
    h.page.selectFloor(event(1));
    h.page.editRoom(event(0,'name','阅读室'));
    h.page.selectTab(event(1));
    h.page.showStyleField(event(0,'lighting'));
    assert.equal(h.page.data.scrollTarget,'style-lighting');
    h.page.backToEdit();
    assert.equal(h.page.data.tab,0);
    assert.equal(h.page.data.room.name,'阅读室');
    assert.equal(h.backs.length,0);
    h.page.backToEdit();
    assert.equal(h.backs.length,1);
    assert.equal(h.saved.length,0);
    const sample=reviewPage(ext,'art_'+'8'.repeat(32));
    await sample.page.onLoad({task:sample.task});
    sample.page.selectTab(event(1));
    sample.page.backToEdit();
    assert.equal(sample.page.data.tab,2);
    assert.ok(!sample.form.accept_sample);
    assert.equal(sample.saved.length,0);
  });
  test(ext+' 空图纸可重读，风格直达仍须确认样图；无效楼层不进入空编辑器',async()=>{
    const missing=reviewPage(ext);
    missing.form.floors=[];
    await missing.page.onLoad({task:missing.task});
    assert.equal(missing.page.data.form,null);
    assert.ok(missing.page.data.error.includes('图纸'));
    assert.equal(missing.downloads.length,0);
    const h=reviewPage(ext,'art_'+'7'.repeat(32));
    await h.page.onLoad({task:h.task,tab:'style'});
    assert.equal(h.page.data.tab,1);
    await h.page.savePlan();
    assert.equal(h.page.data.tab,2);
    assert.equal(h.saved.length,0);
    assert.equal(h.modals.length,0);
  });
  test(ext+' 平面定位默认收起编辑；增删、切层和校验失败时定位到当前编辑项',async()=>{
    const {page,task,saved,modals}=reviewPage(ext);
    await page.onLoad({task});
    assert.equal(page.data.tab,0);
    assert.equal(page.data.editingRoom,false);
    assert.equal(page.data.marker,'left:2%;top:3%;width:30%;height:28%;');
    page.toggleRoomEditor();
    assert.equal(page.data.editingRoom,true);
    page.selectFloor(event(1));
    assert.equal(page.data.editingRoom,false);
    page.addRoom();
    assert.equal(page.data.roomIndex,1);
    assert.equal(page.data.editingRoom,true);
    page.selectTab(event(1));
    assert.equal(page.data.editingRoom,false);
    await page.savePlan();
    assert.equal(page.data.tab,0);
    assert.equal(page.data.editingRoom,true);
    assert.equal(page.data.roomIndex,1);
    assert.equal(modals.length,0);
    assert.equal(saved.length,0);
    await page.removeRoom(event(1));
    assert.equal(page.data.roomIndex,0);
    assert.equal(page.data.editingRoom,false);
    page.data.form.uncertain = [{id:'D1P1R3',label:'待核门厅'}];
    await page.savePlan();
    assert.equal(saved.length,0);
    page.toggleUncertain();
    await page.savePlan();
    assert.equal(modals.length,1);
    assert.equal(modals[0].confirmColor,'#744125');
    assert.equal(modals[0].cancelColor,'#744125');
    assert.equal(saved.length,1);
    assert.equal(saved[0].reviewed_uncertain,true);
  });
  test(ext+' 风格页只展示真实效果图与有效色值，编辑前后不改原有材料及色板结构',async()=>{
    const previous={route:'pages/agentdetail/agentdetail', getBookPresentation:no=>no===h.task?{rows:[
      {kind:'color_plan',thumbnail:'https://example.invalid/plan'},
      {kind:'room_render',thumbnail:'https://example.invalid/style'}]}:null};
    const h=reviewPage(ext,'',previous);
    h.form.style.palette=[{name:'浅茶',hex:'#c1a082'},{name:'无色值',hex:'red;display:none'}];
    await h.page.onLoad({task:h.task});
    h.page.selectTab(event(1));
    assert.equal(h.page.data.styleImage,'https://example.invalid/style');
    assert.equal(h.page.data.swatches[0].color,'#c1a082');
    assert.equal(h.page.data.swatches[1].color,'');
    assert.equal(h.page.data.swatches[1].index,1);
    assert.equal(h.page.data.editingStyle,false);
    h.page.toggleStyleEditor();
    assert.equal(h.page.data.editingStyle,true);
    h.page.editStyle(event(0,'lighting','暖色'));
    assert.equal(h.saved.length,0);
    await h.page.savePlan();
    assert.equal(h.saved[0].style.lighting,'暖色');
    assert.equal(h.saved[0].style.palette[1].hex,'red;display:none');
    assert.deepEqual(h.saved[0].style.materials,['木材']);
    assert.equal(JSON.stringify(h.saved).includes('https://'),false);
    h.change();h.page.onShow();
    assert.equal(h.page.data.styleImage,'');
    assert.equal(h.page.data.swatches.length,0);
  });
  test(ext+' 样图单独显示，明确选择后才允许保存；风格锁定与预览失败都不能绕过',async()=>{
    const h=reviewPage(ext,'art_'+'2'.repeat(32));
    await h.page.onLoad({task:h.task});
    assert.equal(h.page.data.tab,2);
    assert.equal(h.page.data.sampleLabel,'一层 · 书房');
    assert.ok(!h.page.data.form.accept_sample);
    h.page.selectTab(event(1));
    h.page.toggleStyleEditor();
    assert.equal(h.page.data.editingStyle,false);
    h.page.editStyle(event(0,'name','不得生效'));
    assert.equal(h.page.data.form.style.name,'新宋式');
    await h.page.savePlan();
    assert.equal(h.page.data.tab,2);
    assert.equal(h.saved.length,0);
    h.page.toggleSample();
    assert.equal(h.modals.length,0);
    assert.equal(h.saved.length,0);
    h.page.sampleFailed();
    assert.ok(!h.page.data.form.accept_sample);
    await h.page.savePlan();
    assert.equal(h.saved.length,0);
  });
  test(ext+' 样图只交给来源一致的当前会话，输入入口不会提交、改写草稿或打开麦克风',async()=>{
    const sample='art_'+'3'.repeat(32), selected=[];
    let source=sample;
    const previous={route:'pages/agentdetail/agentdetail', data:{canContinue:true,draft:'已有草稿'},
      current:()=>true,
      getBookPresentation:()=>({rows:[{kind:'room_render',artifactId:source}],prompt:'想先看一张图。'}),
      queueSampleEdit:(task,id)=>{assert.equal(task,h.task);assert.equal(h.backs.length,0);selected.push(id);}};
    const h=reviewPage(ext,sample,previous);
    await h.page.onLoad({task:h.task});
    assert.equal(h.page.data.samplePrompt,'想先看一张图。');
    h.page.editSample();
    assert.equal(h.backs.length,1);
    assert.deepEqual(selected,[sample]);
    assert.equal(previous.data.draft,'已有草稿');
    assert.equal(h.saved.length,0);
    source='art_'+'4'.repeat(32);
    const other=reviewPage(ext,sample,previous);
    await other.page.onLoad({task:other.task});
    assert.equal(other.page.data.samplePrompt,'');
    other.page.editSample();
    assert.deepEqual(selected,[sample]);
    other.change();other.page.editSample();
    assert.equal(other.backs.length,1);
  });
  test(ext+' 确认框打开后样图失效时不能再提交核对结果',async()=>{
    const h=reviewPage(ext,'art_'+'6'.repeat(32));
    await h.page.onLoad({task:h.task});
    h.page.toggleSample();
    const saving=h.page.savePlan();
    assert.equal(h.modals.length,1);
    h.page.sampleFailed();
    await saving;
    assert.equal(h.saved.length,0);
    assert.equal(h.page.data.saving,false);
    assert.match(h.page.data.error,/加载失败/);
  });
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
test('核对页按需打开房间、风格编辑，保留场景专属操作和真实预览',()=>{
  const dir=path.resolve(__dirname,'../miniprogram/pages/agentdetail');
  const read=ext=>fs.readFileSync(path.join(dir,'plan-review.'+ext),'utf8');
  const markup=read('wxml');
  for (const name of ['图纸与房间','整套设计风格','编辑名称和范围','保存调整','保存风格','沿用这套风格','说说想改的地方']) {
    assert.ok(markup.includes(name),name);
  }
  for(const handler of ['selectFloor','selectRoom','toggleRoomEditor','toggleStyleEditor','toggleSample','editSample','savePlan','toggleUncertain','removeRoom','showOriginal','sampleFailed']) {
    assert.ok(markup.includes('="'+handler+'"'),handler);
  }
  assert.match(markup,/wx:if="\{\{editingRoom\}\}"[\s\S]*?bindinput="editRoom"/);
  assert.match(markup,/wx:if="\{\{editingStyle\}\}"[\s\S]*?bindinput="editStyle"/);
  assert.ok(markup.includes('style="{{marker}}"'));
  assert.ok(markup.includes('name="chevron-left" size="48rpx" color="#744125"'));
  for (const ext of ['scss','wxss']) {
    assert.ok(read(ext).includes('background: #e8ded1; color: #796754;'));
    assert.ok(read(ext).includes('button.button-hover'));
  }
  assert.doesNotMatch(markup,/src="https?:|\/screens\/|\.png"/);
  assert.equal(read('ts').replace(/^\/\/ @ts-nocheck\n/,'').replace(/\nexport \{\};\n?$/,'\n'),read('js'));
  assert.equal(read('scss'),read('wxss').replace('agent-send.wxss"', 'agent-send"').replace('agent-controls.wxss"', 'agent-controls"'));
});

const wcc = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('18–20 原生核对页按真实楼层、样图和风格锁定切换可用操作', {skip:!fs.existsSync(wcc)}, async()=>{
  const file='./pages/agentdetail/plan-review.wxml', ctx=vm.createContext({window:{},console});
  vm.runInContext(require('node:child_process').execFileSync(wcc,[file],{cwd:path.resolve(__dirname,'../miniprogram'),encoding:'utf8',timeout:10000}),ctx);
  const render=ctx.$gwx(file);
  function screen(page) {
    const nodes=[];
    function visit(node) { nodes.push(node); for(const child of node.children || []) visit(child); }
    visit(render({...page.data,__profileAccessMounted:true}));
    return {text:nodes.filter(n=>typeof n==='string').join(''),
      actions:name=>nodes.filter(n=>n.attr?.bindtap===name && !n.attr.disabled).map(n=>n.attr),
      edits:name=>nodes.filter(n=>n.attr?.bindinput===name && !n.attr.disabled).map(n=>n.attr),
      images:nodes.filter(n=>n.tag==='wx-image').map(n=>n.attr.src)};
  }
  const h=reviewPage('js');
  await h.page.onLoad({task:h.task});
  h.page.selectFloor(event(1));
  h.downloads[1].success({statusCode:200,tempFilePath:'floor-two'});
  const rooms=screen(h.page);
  assert.ok(rooms.text.includes('2层 · 1 个空间'));
  assert.deepEqual(rooms.images,['floor-two']);
  assert.equal(rooms.actions('selectFloor').length,2);
  assert.equal(rooms.actions('goHome').length,0);
  assert.equal(rooms.actions('showOriginal').length,1);
  assert.equal(rooms.actions('selectTab').length,0);
  assert.equal(rooms.edits('editRoom').length,0);
  h.page.toggleRoomEditor();
  assert.equal(screen(h.page).edits('editRoom').length,5);
  assert.equal(screen(h.page).actions('selectTab').length,1);
  h.page.selectTab(event(1));
  assert.ok(screen(h.page).text.includes('木材'));
  assert.equal(screen(h.page).actions('toggleStyleEditor').length,1);
  assert.equal(screen(h.page).actions('selectTab').length,0);
  h.page.toggleStyleEditor();
  assert.equal(screen(h.page).edits('editStyle').length,4);
  const a=reviewPage('js','art_'+'c'.repeat(32));
  await a.page.onLoad({task:a.task});
  const sample=screen(a.page);
  assert.deepEqual(sample.images,['https://example.invalid/sample']);
  assert.equal(sample.actions('editSample').length,1);
  assert.equal(sample.actions('toggleSample').length,1);
  assert.equal(sample.actions('savePlan').length,0);
  a.page.toggleSample();
  assert.equal(screen(a.page).actions('savePlan').length,1);
  a.page.selectTab(event(1));
  assert.equal(screen(a.page).actions('toggleStyleEditor').length,0);
  assert.ok(screen(a.page).text.includes('风格已锁定'));
});

test('18–20 use aligned floor tabs, edit and sample controls without splitting the sample action', () => {
  const base = path.resolve(__dirname, '../miniprogram/pages/agentdetail/plan-review');
  const view = fs.readFileSync(base+'.wxml','utf8'), css = fs.readFileSync(base+'.scss','utf8');
  assert.ok(css.includes('@import "../../styles/agent-controls";'));
  const tab = css.split('.review-page .floor {')[1].split('}')[0];
  for (const spec of ['height: 84rpx','font-size: 29rpx','font-weight: 400','border-bottom: 4rpx']) assert.ok(tab.includes(spec),spec);
  const shared = fs.readFileSync(path.resolve(__dirname, '../miniprogram/styles/agent-controls.scss'),'utf8');
  assert.match(shared,/\.review-page button\.primary(?:\s*,[^{}]*)?\s*\{[^}]*min-height: 92rpx;[^}]*border-radius: 52rpx/);
  assert.match(css,/\.review-page \.link \{[^}]*font-size: 27rpx; font-weight: 500/);
  assert.ok(view.includes('name="check" size="26rpx"'));
  assert.ok(view.includes('name="edit" size="32rpx"'));
  assert.ok(view.includes('name="plus" size="32rpx"'));
  assert.doesNotMatch(view, /name="chevron-right" size="(?!28rpx)/);
  const chat = view.split('class="sample-chat"')[1].split('</button>')[0];
  assert.ok(chat.includes('name="mic" size="40rpx"'));
  assert.ok(chat.includes('name="plus" size="42rpx"'));
  assert.deepEqual(chat.match(/bindtap="[^"]+"/g),['bindtap="editSample"']);
});
