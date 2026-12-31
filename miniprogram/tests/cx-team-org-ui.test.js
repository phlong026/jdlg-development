'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {execFileSync} = require('node:child_process');
const {presentExit} = require('../miniprogram/pages/organization/exit');

const root = path.resolve(__dirname, '../miniprogram');
const team = './pages/designercrm/team/team', org = './pages/organization/manage';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const wcsc = path.join(path.dirname(compiler), 'wcsc');
const options = {cwd:root,encoding:'utf8',maxBuffer:8*1024*1024,timeout:10000};
const native = fs.existsSync(compiler) ? test : test.skip;
let runtime;
function render(file, data) {
  if (!runtime) {
    const files = [team+'.wxml',org+'.wxml','./pages/organization/templates.wxml'];
    runtime = vm.createContext({window:{},console});
    vm.runInContext(execFileSync(compiler,files,options),runtime);
  }
  return runtime.$gwx(file+'.wxml')({ready:true,__profileAccessMounted:true,...data});
}
function text(node) {
  return typeof node==='object' && node ? (node.children||[]).map(text).join('') : String(node ?? '');
}
function nodes(node) {
  if (!node || typeof node!=='object') return [];
  return [node,...(node.children||[]).flatMap(nodes)];
}
const find = (tree,key,value) => nodes(tree).filter(node=>node.attr?.[key]===value);
const hasClass = (node,value) => String(node?.attr?.class || '').split(' ').includes(value);
const byClass = (tree,value) => nodes(tree).filter(node=>hasClass(node,value));
const member = {username:'design-01',name:'陈设计师',customers:48,today:6,overdue:2,won:4,active:true};

native('A03/N01–03 关注数字前置，三项分别打开，交接表头与名单按授权同步切换',()=>{
  for (const canHandover of [false,true]) {
    const alerts=['overdue','uncontacted','unassigned'].map((key,i)=>({key,value:[8,5,3][i]}));
    const overview={customers:286,memberCount:1,alerts,members:[member],metrics:[]};
    const tree=render(team,{view:'overview',personal:true,canHandover,overview});
    assert.equal(find(tree,'role','tab').length,3);
    assert.match(text(tree),/8 位.*5 位.*3 位.*同一客户.*286 位/);
    assert.deepEqual(find(tree,'bindtap','showQueue').map(n=>n.attr['data-queue']),['overdue','uncontacted','unassigned','all']);
    for (const list of [tree,render(team,{view:'members',rows:[member],canHandover})]) {
      const rows=byClass(list,'team-row');
      assert.equal(rows.length,2);
      for (const row of rows) assert.equal(hasClass(row,'handover-row'),canHandover);
      assert.equal(find(list,'catchtap','startHandover').length,Number(canHandover));
    }
  }
});
native('O01–03 四个筛选同排，待分配与已有负责人各有对应操作，未授权时只读',()=>{
  const rows=[{id:'one',assignable:true,name:'许女士',contactPreference:'online'},{id:'two',ownerUsername:'staff',canRemind:true,name:'黄先生'}];
  const view={view:'customers',rows,queue:'all'};
  const tree=render(team,{...view,canAssign:true,canRemind:true});
  assert.deepEqual(find(byClass(tree,'filters')[0],'bindchange','choose').map(n=>n.attr['data-key']),['owner','stage','source','intent']);
  const [one,two]=find(tree,'bindtap','openDetail');
  assert.match(text(one),/仅在线/);
  assert.equal(hasClass(find(one,'catchtap','startAssign')[0],'primary'),true);
  assert.equal(find(one,'catchtap','startRemind').length,0);
  assert.equal(find(two,'catchtap','startAssign').length,0);
  assert.equal(hasClass(find(two,'catchtap','startRemind')[0],'outline'),true);
  assert.match(text(render(team,view)),/未获分配权限.*未获站内提醒权限/);
});
native('P03 记录保留服务端顺序，缺少客户编号时不展示可点击档案',()=>{
  const tree=render(team,{view:'person',member,section:'followups',rows:[
    {id:'log-1',kind:'业务变更'},{id:'log-2',customerId:'two',customerName:'黄先生',kind:'报价'}]});
  assert.equal(find(tree,'role','tab').length,3);
  assert.match(text(tree),/业务变更.*未关联档案.*黄先生.*报价/);
  assert.deepEqual(find(tree,'bindtap','openDetail').map(n=>n.attr['data-id']),['two']);
});
native('Q01–03/R01 管理档案双操作只有一个主按钮，预览与确认清楚展示接收人',()=>{
  const customer={id:'one',name:'许女士',ownerName:'周设计师',next:'2026-12-31 17:00 · 报价'};
  const tree=render(team,{view:'detail',customer,canRemind:true,canTransfer:true});
  assert.match(text(tree),/管理视角.*周设计师.*17:00/);
  assert.equal(hasClass(find(tree,'catchtap','startTransfer')[0],'outline'),true);
  assert.equal(hasClass(find(tree,'catchtap','startRemind')[0],'primary'),true);
  const assign={view:'detail',operation:'assign',operationCustomer:customer,operationReceivers:[{label:'李设计师'}],operationTarget:0};
  const initial=render(team,assign);
  assert.equal(find(initial,'bindtap','confirmOperation').length,0);
  assert.equal(hasClass(find(initial,'bindtap','previewOperation')[0],'primary'),true);
  const preview=render(team,{...assign,operationPreviewHash:'ok',operationPreview:{target:{customers:35,today:3,overdue:1}}});
  assert.match(text(find(preview,'bindtap','confirmOperation')[0]),/李设计师/);
  assert.equal(find(preview,'bindtap','previewOperation').length,0);
});
native('Y01–03 成员交接说明按权限显示，空组与未分组人数分开，顾问绑定状态可见',()=>{
  const overview={summary:{unassigned:1,active_people:9}},groups=[{id:7,name:'三组',member_count:0,expanded:false}];
  const home={view:'home',overview,groups};
  assert.match(text(render(org,{...home,canHandover:true})),/成员管理.*离职交接.*组织架构/);
  assert.doesNotMatch(text(render(org,home)),/离职交接/);
  assert.match(text(render(org,{view:'tree',overview,groups})),/未分组 1 人.*三组.*空组/);
  const mine=render(org,{view:'mine',member:{personal_crm:{bound:false},crmText:'顾问绑定待核对',seat_enabled:true}});
  assert.match(text(mine),/设计师席位.*顾问绑定待核对.*实际管理权限/);
});
native('Y04–06 调组查询优先，完整批次可核对，变更记录先列人员和权限再列依据',()=>{
  const impact=[{label:'原组',value:'设计一组'},{label:'目标组',value:'设计二组'},{label:'待审批',value:'1'}];
  const preview=render(org,{view:'regroup',previewData:{action:'regroup',impact}});
  assert.match(text(preview),/原组.*设计一组.*目标组.*设计二组.*待审批.*1.*原负责人/);
  assert.equal(find(preview,'bindtap','commit').length,0);
  const business_no='ORG-'+'2'.repeat(80);
  const result=render(org,{result:{state:'processing',business_no}});
  assert.ok(text(result).includes(business_no));
  assert.equal(hasClass(find(result,'bindtap','checkStatus')[0],'primary'),true);
  assert.equal(hasClass(find(result,'bindtap','resume')[0],'outline'),true);
  const event=render(org,{view:'events',selectedEvent:{target_user_id:5,affected:{nickname:'许佳'},removed:'转交客户',after:'查看客户',business_no}});
  assert.match(text(byClass(event,'sheet')[0]),/许佳.*收回权限.*转交客户.*变更后权限.*查看客户.*业务编号/);
});
native('Y07–10/R02–03 盘点先看原单，失败单优先，结果未知先查询，核对后才可停用',()=>{
  const raw={user_id:9,name:'李夏',to_name:'王宁',operation_id:'exit-9',customers:12,target_customers:26,tasks:4,consultations:2,tickets:1,callbacks:1,
    items:[{key:'b',consultation_no:'ZX-B',status:'verified'},{key:'a',consultation_no:'ZX-A',status:'failed'}]};
  const show=(state,data={},queried=false)=>render(org,{view:'exit',exit:presentExit({...raw,state,...data},9,queried)});
  assert.match(text(show('inventory')),/ZX-A.*选择接收人/);
  assert.match(text(show('preview')),/26 → 38 位.*未完成任务/);
  assert.match(text(show('failed',{retryable:true})),/ZX-A.*未完成.*ZX-B.*已核对.*继续办理原批次/);
  const unknown=show('unknown',{retryable:true});
  assert.equal(find(unknown,'bindtap','submitExit').length,0);
  assert.match(text(unknown),/查询原批次/);
  assert.equal(find(show('unknown',{retryable:true},true),'data-action','resume').length,1);
  assert.equal(find(show('ready',{crm_done:true,consult_done:1}),'data-action','finish').length,0);
  assert.equal(find(show('ready',{crm_done:true,consult_done:2,items:[]}),'data-action','finish').length,1);
  assert.match(text(show('disabled')),/不转回原客户.*同时开通设计业务/);
});
test('微信原生样式通过编译，操作按钮均分可用宽度且有窄屏触控区',{skip:!fs.existsSync(wcsc)},()=>{
  const css=files=>execFileSync(wcsc,files,options).replaceAll('%%HERESUFFIX%%','');
  const crm=css([team+'.wxss','./pages/designercrm/base.wxss']);
  const manage=css([org+'.wxss']);
  assert.match(crm,/\.operation-actions wx-button *\{[^}]*width:0[^}]*flex:1[^}]*min-width:0[^}]*min-height:44px/);
  assert.match(manage,/\.actions wx-button *\{[^}]*width:0[^}]*flex:1[^}]*min-width:0[^}]*min-height:44px/);
});
native('O01/Q01 中文仅在线与接口枚举一致，未知值不推断为可回电',()=>{
  const detail=contactPreference=>text(render(team,{view:'detail',customer:{id:'one',contactPreference}}));
  for (const contactPreference of ['online','仅在线','仅在线沟通']) {
    const list=render(team,{view:'customers',rows:[{id:'one',contactPreference}]});
    assert.match(text(list),/仅在线/);
    assert.match(detail(contactPreference),/联系偏好仅在线/);
    assert.doesNotMatch(detail(contactPreference),/回电/);
  }
  assert.match(detail('account_phone'),/账号绑定号码回电/);
  assert.match(detail('provided_phone'),/本次号码回电/);
  assert.match(detail('other'),/联系偏好待核对/);
  assert.doesNotMatch(detail(''),/联系偏好|回电/);
});
native('I03 成员和访客顺序固定，第二行保留原建档入口，长名单随整页自然滚动',()=>{
  const people=[{label:'赵女士',converted:false,shares:1},{label:'王先生',converted:true,shares:1,canOpen:true}];
  const members=Array.from({length:8},(_,i)=>({name:'成员'+i,username:'d'+i}));
  const show=items=>render(team,{view:'intents',personal:true,intents:{members,items,visitors:426,high:72,converted:24,unconverted:48,rateText:'33.3%'}});
  const tree=show(people);
  assert.match(text(tree),/高意向未转客户48 位.*设计师获客情况.*成员0.*高意向访客.*赵女士.*王先生/);
  const rows=byClass(byClass(tree,'tight')[0],'line');
  assert.equal(rows.length,2);
  assert.equal(rows[0].attr.role,'');
  assert.equal(rows[1].attr.role,'button');
  assert.equal(rows[1].attr.bindtap,'openIntent');
  assert.equal(rows[1].attr['data-index'],1);
  assert.match(text(rows[1]),/王先生.*已转客户 ›/);
  const long=show([...people,...people]);
  assert.equal(find(long,'scroll-y',true).length,0);
  assert.match(text(long),/设计师获客情况.*成员0.*高意向访客.*赵女士.*王先生/);
  assert.equal(find(long,'bindtap','openMember').length,8);
  assert.equal(byClass(byClass(long,'tight')[0],'line').length,4);
});

test('团队和组织的操作、图标、进度和状态用品牌棕与中性底，内部提醒显示灰锁',()=>{
  for (const page of [team,org]) {
    const css=fs.readFileSync(path.join(root,page+'.wxss'),'utf8');
    for (const entry of css.matchAll(/background:\s*(#[0-9a-f]+)/gi)) {
      assert.ok(['#fff','#f3efe9','#f7f6f3','#744125','#dfd4c7'].includes(entry[1]),page+' 底色 '+entry[1]);
    }
    assert.match(css,/\.outline\s*\{[^}]*#dfd4c7/);
    const wxml=fs.readFileSync(path.join(root,page+'.wxml'),'utf8');
    for (const entry of wxml.matchAll(/color="(#[0-9a-f]+)"/gi)) {
      assert.ok(['#744125','#5f564e'].includes(entry[1]),page+' 控件 '+entry[1]);
    }
  }
  const teamUI=fs.readFileSync(path.join(root,team+'.wxml'),'utf8');
  assert.match(teamUI,/name="lock-on"[^>]*color="#5f564e"/);
  assert.equal(require(path.join(root,team+'.json')).usingComponents['mini-icon'],'/components/mini-icon/mini-icon');
});
test('团队实名阅读确认键与组织权限控件使用品牌棕',()=>{
  const source=fs.readFileSync(path.join(root,team+'.js'),'utf8');
  assert.match(source,/confirmColor:\s*'#744125'/);
  const markup=fs.readFileSync(path.join(root,org+'.wxml'),'utf8');
  const controls=markup.match(/<(?:switch|radio)\b[^>]+>/g);
  assert.ok(controls.length>0);
  assert.ok(controls.every(item=>item.includes('color="#744125"')));
});
