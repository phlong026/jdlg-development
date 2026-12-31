'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const base = path.resolve(__dirname,'../miniprogram/pages/organization');
const evt=(dataset,value)=>({currentTarget:{dataset},detail:{value}});
const input=(page,key,value)=>page.input(evt({key},value));
const toggle=(page,key,value)=>page.toggle(evt({key},value));
const groups=[{id:1,name:'设计一组',member_count:4,supervisor_user_id:2,supervisor_name:'张明',version:3},
  {id:2,name:'设计二组',member_count:4,supervisor_user_id:6,supervisor_name:'黄岚',version:1}];
const crm={requested:true,eligible:true,bound:true};
const me={user_id:1,nickname:'林远',title:'运营专员',employment_status:'active',role:'boss',seat_enabled:false,personal_crm:{},appointment:{permissions:['view','assign','remind','transfer','approve','organization_manage'],expires_at:'2030-01-01T00:00:00+08:00'}};
const chen={user_id:3,nickname:'陈川',title:'设计师',employment_status:'active',group:groups[0],role:'member',seat_enabled:true,certified:true,personal_crm:crm,phone_masked:'138****2681'};
const overview={organization:{id:7,name:'南湖设计院',starts_at:'2026-01-01T00:00:00+08:00',expires_at:'2030-01-01T00:00:00+08:00',unlimited_seats:false,purchased_seats:0,seat_limit:10,used_seats:8,remaining_seats:2,actual_people:9,governance_version:101},owner:me,me,groups,summary:{active_people:9,enabled_seats:8,advisor_ready:8,pending_binding:0,disabled_people:2,unassigned:0},policy:{owner_permissions:me.appointment.permissions,supervisor_permissions:['view','assign','remind','transfer','approve'],policy_version:8}};
const access={capabilities:{organization:{allowed:true,role:'boss',organization_id:7,user_id:1,organization_management:true}}};
const preview={can_commit:true,message:'请核对',preview_token:'proof',impact:{客户数量:4,待办数量:6}};
const ok={state:'succeeded',business_no:'ORG-8'};
function setup(opts={},override={}) {
  let token='a',page;
  const calls=[],nav=[];
  const api={
    access:async()=>access,overview:async()=>overview,member:async()=>chen,
    members:async()=>({list:[chen],total:1,page:1,page_size:20}),
    candidate:async id=>({status:'available',user_id:id,nickname:'赵然',certified:true}),
    preview:async()=>preview,commit:async p=>({...ok,operation_id:p.operation_id}),status:async id=>({...ok,operation_id:id}),
    events:async()=>({list:[],total:0}),...override,
  };
  for(const [k,fn] of Object.entries(api))api[k]=(...args)=>{calls.push([k,...structuredClone(args)]);return fn(...args)};
  const wx={getStorageSync:()=>token,hideShareMenu(){},setNavigationBarTitle(){},navigateTo:o=>nav.push(o.url),redirectTo:o=>nav.push(o.url),
    navigateBack(){},showToast(){},stopPullDownRefresh(){},pageScrollTo(){},switchTab(){}};
  const script=path.join(base,'manage.js');
  vm.runInNewContext(fs.readFileSync(script,'utf8'),{wx,Page:p=>page=p,require:k=>k==='./api'?api:require(path.resolve(base,k)),console,Date,Promise});
  page.data=structuredClone(page.data);
  page.setData=(patch,cb)=>{Object.assign(page.data,patch);if(cb)cb()};
  page.onLoad(opts);
  return {page,calls,api,nav,change:()=>token='b'};
}
const last=(h,k)=>h.calls.filter(x=>x[0]===k).at(-1)?.[1];
test('V041/V042 独立分包注册，未经授权直达任一管理页都不能读取组织',async()=>{
  const app=JSON.parse(fs.readFileSync(path.join(base,'../../app.json')));
  assert.ok(app.subPackages.some(x=>x.root==='pages/organization'&&x.pages.includes('manage')));
  for (const view of ['tree','role','member','add','events','home','regroup']) {
    const h=setup({view,userId:'3'},{access:async()=>({capabilities:{organization:{allowed:true,role:'supervisor',organization_management:true}}})});
    await h.page.onShow();
    assert.equal(h.page.data.denied,true);assert.equal(h.page.data.overview,null);assert.deepEqual(h.calls.map(x=>x[0]),['access']);
  }
});
test('V043/V044 首页按返回值区分名额、在职人数及不限，失败不可显示假零',async()=>{
  const h=setup();await h.page.onShow();
  assert.equal(h.page.data.overview.summary.active_people,9);
  assert.equal(h.page.data.overview.organization.used_seats,8);
  assert.match(h.page.data.expiry,/2029.12.31/);
  h.api.overview=async()=>{throw Error('网络异常')};await h.page.reload();
  assert.equal(h.page.data.ready,false);assert.equal(h.page.data.overview,null);
  h.api.overview=async()=>({...overview,organization:{...overview.organization,unlimited_seats:true,seat_limit:0}});
  await h.page.reload();assert.match(h.page.data.capacity,/不限/);
});
test('V045/V046 建组改名校验，删除有依赖禁止确认，空组预览再提交且不重复',async()=>{
  const a=setup({view:'create'}); await a.page.onShow();
  input(a.page,'name',' 设计一组 ');await a.page.preview();assert.equal(last(a,'preview'),undefined);
  input(a.page,'name','  新三组  ');await a.page.preview();assert.equal(last(a,'preview').name,'新三组');
  const b=setup({view:'rename',groupId:'1'});await b.page.onShow();
  input(b.page,'name','原一组');await b.page.preview();
  assert.equal(last(b,'preview').group_version,3);
  const c=setup({view:'group',groupId:'1'},{preview:async()=>({...preview,can_commit:false,message:'仍有未分配客户'})});
  await c.page.onShow();await c.page.removeGroup(); await c.page.commit();assert.equal(last(c,'commit'),undefined);
  await a.page.commit();await a.page.commit();assert.equal(a.calls.filter(x=>x[0]==='commit').length,1);
});
test('V047/V048 成员筛选保留且请求不含机构 ID，编辑仅提交机构姓名职务',async()=>{
  const h=setup({view:'members',groupId:'2',role:'member',status:'disabled'});await h.page.onShow();
  input(h.page,'keyword',' 3 ');await h.page.search();h.page.onHide();await h.page.onShow();
  const q=last(h,'members');assert.equal(q.keyword,'3');assert.equal(q.group_id,2);assert.equal(q.role,'member');assert.equal(q.employment_status,'disabled');assert.equal(q.organization_id,undefined);
  const b=setup({view:'edit',userId:'3'});await b.page.onShow();input(b.page,'jobTitle','总经理');await b.page.preview();
  assert.equal(last(b,'preview').job_title,'总经理');assert.equal(last(b,'preview').role,undefined);
});
test('V049/V050 添加前不占席，提交沿用原核对并处理剩余名额变化',async()=>{
  const h=setup({view:'add'},{commit:async()=>{throw Object.assign(Error('名额已满'),{statusCode:409})}});
  await h.page.onShow();input(h.page,'account','10');await h.page.lookup();h.page.nextStep();
  h.page.pickGroup(evt({},2));toggle(h.page,'seat',true);toggle(h.page,'crm',true);
  await h.page.preview();const p=last(h,'preview');
  assert.equal(p.action,'onboard');assert.equal(p.group_id,2);assert.equal(p.seat_enabled,true);assert.equal(p.request_crm,true);
  assert.equal(last(h,'commit'),undefined);await h.page.commit();
  assert.deepEqual(last(h,'commit'),{...p,preview_token:'proof'});assert.equal(h.page.data.previewData,null);assert.notEqual(h.page.data.result?.state,'succeeded');
});
test('V051 候选停用、冲突及换号时不允许新增，不显示外机构信息',async()=>{
  for(const status of ['active','disabled','conflict']){
    const h=setup({view:'add'},{candidate:async()=>({status,user_id:3,nickname:'其他机构联系人',organization_name:'其他机构',phone:'13800138000'})});
    await h.page.onShow();input(h.page,'account','3');await h.page.lookup();
    if(status==='conflict') assert.doesNotMatch(JSON.stringify(h.page.data),/其他机构联系人|13800138000/);
    await h.page.nextStep();await h.page.preview();assert.equal(last(h,'preview'),undefined);
    input(h.page,'account','4');assert.equal(h.page.data.candidate,null);
  }
});
test('V052/V053/V054 任命不继承原主管动作，日期取北京时间，角色和上限不可注入',async()=>{
  const h=setup({view:'role',userId:'3'});await h.page.onShow();
  h.page.chooseRole(evt({role:'boss'}));assert.notEqual(h.page.data.form.role,'boss');
  h.page.chooseRole(evt({role:'supervisor'}));input(h.page,'expires','2031-01-01');await h.page.preview();assert.equal(last(h,'preview'),undefined);
  input(h.page,'expires','2029-07-01');h.page.nextStep();
  for(const key of ['assign','remind','handover','organization_manage'])toggle(h.page,key,true);
  await h.page.preview();const draft=last(h,'preview');
  assert.deepEqual(draft.permissions,['view','assign','remind']);assert.equal(draft.action,'replace');assert.equal(draft.previous_user_id,2);
  assert.equal(draft.expires_at_ms,Date.parse('2029-07-01T23:59:59.999+08:00'));
});
test('V055/V061 权限回收后原预览不得提交，清除人员和旧授权',async()=>{
  const h=setup({view:'edit',userId:'3'},{commit:async()=>{throw Object.assign(Error('无权限'),{statusCode:403})}});
  await h.page.onShow();input(h.page,'jobTitle','主管');await h.page.preview();await h.page.commit();
  assert.equal(h.page.data.denied,true);assert.equal(h.page.data.member,null);assert.equal(h.page.data.previewData,null);assert.doesNotMatch(JSON.stringify(h.page.data),/陈川/);
});
test('V056/V057 个人资格与机构角色分开，原页切换身份后清空展示',async()=>{
  const h=setup({view:'mine'},{overview:async()=>({...overview,me:{...me,seat_enabled:true,group:groups[0],personal_crm:crm}})});
  await h.page.onShow();assert.equal(h.page.data.member.role,'boss');assert.equal(h.page.data.member.personal_crm.eligible,true);
  h.page.onHide();assert.equal(h.page.data.member,null);h.change();h.api.access=async()=>({capabilities:{}});await h.page.onShow();assert.equal(h.page.data.denied,true);
});
test('V058/V059 调组提交中按原批次查单与续办，不重复迁移',async()=>{
  let n=0;
  const h=setup({view:'regroup',userId:'3'},{commit:async p=>({...ok,operation_id:p.operation_id,state:n++?'succeeded':'processing'}),status:async id=>({operation_id:id,state:'processing'})});
  await h.page.onShow();h.page.pickGroup(evt({},2));await h.page.preview();const draft=last(h,'preview');
  assert.equal(draft.from_group_id,1);assert.equal(draft.group_id,2);
  await h.page.commit();await h.page.checkStatus();assert.equal(last(h,'status'),draft.operation_id);await h.page.resume();
  assert.deepEqual(h.calls.filter(x=>x[0]==='commit').map(x=>x[1].operation_id),[draft.operation_id,draft.operation_id]);
  assert.equal(h.page.data.result.state,'succeeded');
});
test('V060 只展示本机构流水并锁定回收动作',async()=>{
  const h=setup({view:'events',businessNo:'ORG-8'},{events:async()=>({list:[{business_no:'ORG-8',action_type:'supervisor_permission_revoke',target_user_id:3,reason:'权限回收',platform_note:'内部材料'}],total:1})});
  await h.page.onShow();await h.page.openEvent(evt({index:0}));assert.equal(last(h,'events').business_no,'ORG-8');assert.doesNotMatch(JSON.stringify(h.page.data),/内部材料/);
  const b=setup({view:'role',userId:'3'},{overview:async()=>({...overview,policy:{...overview.policy,supervisor_permissions:['view','assign','remind']}})});
  await b.page.onShow();b.page.chooseRole(evt({role:'supervisor'}));toggle(b.page,'transfer',true);
  assert.equal(b.page.data.permissionOptions.find(x=>x.key==='transfer').locked,true);assert.ok(!b.page.data.form.transfer);
});

test('V059 换任后当前负责人按本机构待办编号核对并续办，不读取前任草稿',async()=>{
  const pending={operation_id:'org-retry-9',state:'processing',business_no:'ORG-9',phone:'13800138000'};
  const h=setup({view:'home'},{overview:async()=>({...overview,pending_operation:pending}),
    resume:async operation_id=>({...ok,operation_id})});
  await h.page.onShow();
  assert.equal(h.page.data.pendingOperation.business_no,'ORG-9');
  assert.doesNotMatch(JSON.stringify(h.page.data),/13800138000/);
  await h.page.reviewPending();
  assert.equal(last(h,'resume'),undefined);
  await h.page.resumePending();
  assert.equal(last(h,'resume'),'org-retry-9');
  assert.equal(last(h,'commit'),undefined);
  assert.equal(h.page.data.result.state,'succeeded');
});

test('V041–V061 微信原生模板逐视图核验，登录前仅挂载登录组件',{skip:!process.env.WXML_COMPILER},async()=>{
  const file='miniprogram/pages/organization/manage.wxml';
  const script=require('node:child_process').execFileSync(process.env.WXML_COMPILER,[file,'miniprogram/pages/organization/templates.wxml'],{cwd:path.resolve(__dirname,'..'),encoding:'utf8',maxBuffer:8*1024*1024});
  const ctx={window:{},console};vm.createContext(ctx);vm.runInContext(script,ctx);
  const render=ctx.$gwx(file);
  const supervisor={...chen,role:'supervisor',appointment:{permissions:['view','remind'],expires_at:'2029-12-01T00:00:00+08:00'}};
  const expected={home:'组织架构',info:'名额',mine:'全机构',tree:'设计一组',group:'编辑小组',create:'小组名称',rename:'设计一组',
    members:'陈川',member:'个人客户管理',edit:'机构内姓名',add:'核对账号',roles:'机构负责人',role:'本组主管',permissions:'离职交接',
    regroup:'目标小组',events:'业务编号'};
  for (const [view,text] of Object.entries(expected)) {
    const h=setup({view,userId:view==='add'?'':'3',groupId:'1'},{member:async()=>view==='permissions'?supervisor:chen});
    await h.page.onShow();
    const blocked=render({...h.page.data,__profileAccessMounted:false});
    assert.equal(blocked.children.length,1);assert.equal(blocked.children[0].attr.id,'profileAccessGuard');
    const html=JSON.stringify(render({...h.page.data,__profileAccessMounted:true}));
    assert.ok(html.includes(text),view+' 渲染缺失 '+text);
  }
});

test('V043/V056 负责人本人不能通过成员入口自行开通业务，名单只说明绑定状态',async()=>{
  const h=setup({view:'mine'});await h.page.onShow();
  assert.equal(h.page.data.member.canActivate,false);
  const a=setup({view:'add',userId:'1'},{member:async()=>me});await a.page.onShow();
  assert.equal(a.page.data.ready,false);
  assert.match(a.page.data.error,/平台/);
  const b=setup({view:'members'});await b.page.onShow();
  assert.equal(b.page.data.rows[0].crmText,'已绑定 · 详情核验可用性');
  assert.equal(b.page.data.rows[0].personal_crm.eligible,undefined);
  const c=setup({view:'member',userId:'3'});await c.page.onShow();
  assert.equal(c.page.data.member.personal_crm.eligible,true);
  assert.match(c.page.data.member.crmText,/已开通/);
});

test('V049/V051 变更已核对 ID 后丢弃原人的组和开通项，未认证不能误报开通',async()=>{
  const h=setup({view:'add'});await h.page.onShow();
  input(h.page,'account','10');await h.page.lookup();h.page.nextStep();
  h.page.pickGroup(evt({},2));toggle(h.page,'seat',true);toggle(h.page,'crm',true);
  h.page.previous();
  input(h.page,'account','11');
  assert.equal(h.page.data.form.groupIndex,0);assert.equal(h.page.data.form.seat,false);
  h.api.candidate=async()=>({status:'available',user_id:11,nickname:'未认证',certified:false});
  await h.page.lookup();h.page.nextStep();toggle(h.page,'seat',true);toggle(h.page,'crm',true);
  assert.equal(h.page.data.form.seat,false);assert.equal(h.page.data.form.crm,false);
});

test('V059/V061 换号及迟到回包不能展示原机构状态，刷新不会重发提交',async()=>{
  let done;
  const wait=new Promise(resolve=>done=resolve);
  const h=setup({view:'regroup',userId:'3'},{commit:async()=>wait});await h.page.onShow();
  h.page.pickGroup(evt({},2));await h.page.preview();const task=h.page.commit();h.page.onHide();
  await h.page.onShow();assert.equal(last(h,'status'),last(h,'commit').operation_id);
  assert.equal(h.calls.filter(x=>x[0]==='commit').length,1);
  h.change();await h.page.checkStatus();done(ok);await task;
  assert.equal(h.page.data.denied,true);assert.equal(h.page.data.member,null);assert.equal(h.page.data.result,null);
});

test('V060 同号事件仅显示脱敏公开说明和有效权限，成员被撤权后的详情入口对应本人',async()=>{
  const h=setup({view:'events',businessNo:'ORG-8'},{events:async()=>({list:[{business_no:'ORG-8',action_type:'permission_revoked',
    target_user_id:3,reason:'机构权限已收回',before:{permissions:['view','assign','transfer'],note:'内部备注'},after:{permissions:['view','assign']}}],total:1}),
    member:async()=>({...chen,role:'supervisor',appointment:{permissions:['view','assign']}})});
  await h.page.onShow();await h.page.openEvent(evt({index:0}));
  const event=h.page.data.selectedEvent;
  assert.equal(event.affected.user_id,3);assert.equal(event.removed,'转交客户');assert.match(event.after,/分配客户/);
  assert.doesNotMatch(JSON.stringify(h.page.data),/内部备注/);
  h.page.go(evt({view:'permissions',userId:event.affected.user_id}));
  assert.equal(h.nav.at(-1),'/pages/organization/manage?view=permissions&userId=3');
});

test('V048 按完整手机号检索只在本次请求带原值，结果页、返回页和切换筛选不展示明文',async()=>{
  const h=setup({view:'members'});await h.page.onShow();
  input(h.page,'keyword','13800138000');await h.page.search();
  assert.equal(last(h,'members').keyword,'13800138000');
  assert.equal(h.page.data.keyword,'138****8000');
  await h.page.filter(evt({status:'pending'}));
  h.page.onHide();await h.page.onShow();
  assert.doesNotMatch(JSON.stringify(h.page.data),/13800138000/);
  assert.equal(last(h,'members').keyword,'13800138000');
  await h.page.filter(evt({key:'all'}));
  assert.equal(last(h,'members').keyword,undefined);
});

test('V052/V060 只调整动作保留现任主管原到期时刻，不延长成当日最后一毫秒',async()=>{
  const end='2029-08-14T04:32:17+08:00';
  const h=setup({view:'permissions',userId:'2'},{member:async()=>({...chen,role:'supervisor',user_id:2,
    appointment:{group_id:1,permissions:['view','assign'],expires_at:end}})});
  await h.page.onShow();toggle(h.page,'remind',true);await h.page.preview();
  assert.equal(last(h,'preview').expires_at_ms,Date.parse(end));
  assert.deepEqual(last(h,'preview').permissions,['view','assign','remind']);
});

test('V061 原主管任期为上海早上 08:00 前时保留原毫秒，新授权最晚按可完整授权的自然日',async()=>{
  const existing=1893455999999;
  const scoped={...overview,organization:{...overview.organization,expires_at:new Date(existing+1).toISOString()}};
  const h=setup({view:'permissions',userId:'2'},{overview:async()=>scoped,member:async()=>({...chen,user_id:2,role:'supervisor',
    appointment:{group_id:1,permissions:['view','assign'],expires_at:new Date(existing).toISOString()}})});
  await h.page.onShow();
  assert.equal(h.page.data.maxDay,'2029-12-31');
  assert.equal(h.page.data.member.expiry,'2030.01.01');
  toggle(h.page,'remind',true);await h.page.preview();
  assert.equal(last(h,'preview').expires_at_ms,existing);
  const limit=Date.parse('2029-12-31T23:59:59.999+08:00');
  const b=setup({view:'role',userId:'3'},{overview:async()=>({...overview,organization:{...overview.organization,expires_at:new Date(limit).toISOString()}})});
  await b.page.onShow();
  assert.equal(b.page.data.maxDay,'2029-12-31');assert.equal(b.page.data.expiry,'2029.12.31');
  b.page.chooseRole(evt({role:'supervisor'}));input(b.page,'expires','2029-12-31');b.page.nextStep();await b.page.preview();
  assert.equal(last(b,'preview').expires_at_ms,limit);
});

test('V052/V054 管理组与个人业务组分开，存量主管只按原任命组和组版本改权或降职',async()=>{
  for(const group of [undefined,groups[1]]) {
    const supervisor={...chen,user_id:2,role:'supervisor',group,appointment:{group_id:1,group_name:'设计一组',
      permissions:['view','assign'],expires_at:'2029-11-01T00:00:00+08:00'}};
    const a=setup({view:'permissions',userId:'2'},{member:async()=>supervisor});
    await a.page.onShow();
    assert.equal(a.page.data.member.groupName,group?.name || '未分组');
    assert.equal(a.page.data.member.scope,'设计一组');
    assert.equal(a.page.data.member.managementGroupId,1);
    toggle(a.page,'remind',true);await a.page.preview();
    assert.equal(last(a,'preview')?.group_id,1);assert.equal(last(a,'preview').group_version,3);
    assert.equal(last(a,'preview').action,'role');assert.deepEqual(last(a,'preview').permissions,['view','assign','remind']);
    const b=setup({view:'role',userId:'2'},{member:async()=>supervisor});
    await b.page.onShow();b.page.chooseRole(evt({role:'member'}));await b.page.preview();
    assert.equal(last(b,'preview')?.group_id,1);assert.equal(last(b,'preview').group_version,3);
    assert.equal(last(b,'preview').role,'member');assert.deepEqual(last(b,'preview').permissions,[]);
  }
  const h=setup({view:'role',userId:'3'},{member:async()=>({...chen,group:undefined})});
  await h.page.onShow();h.page.chooseRole(evt({role:'supervisor'}));input(h.page,'expires','2029-09-01');
  h.page.nextStep();await h.page.preview();assert.equal(last(h,'preview'),undefined);
});

test('V046/V061 移除空组丢回执，返回时先查原批次，不重试移除、不读已删除小组，换号拒绝查单',async()=>{
  for (const changed of [false,true]) {
    let removed=false;
    const h=setup({view:'group',groupId:'1'},{
      overview:async()=>({...overview,groups:removed ? [] : [{...groups[0],member_count:0,supervisor_user_id:0}]}),
      members:async()=>({list:[],total:0}),
      commit:async()=>{removed=true;throw Object.assign(Error('返回断开'),{networkError:true})},
    });
    await h.page.onShow();await h.page.removeGroup();await h.page.commit();h.page.onHide();
    if(changed)h.change();
    await h.page.onShow();
    if(changed){assert.equal(last(h,'status'),undefined);assert.equal(h.page.data.denied,true);continue}
    assert.equal(last(h,'status'),last(h,'commit').operation_id);
    assert.equal(h.page.data.result.state,'succeeded');assert.equal(h.page.data.group,null);
    assert.equal(h.calls.filter(x=>x[0]==='members').length,1);
    assert.equal(h.calls.filter(x=>x[0]==='commit').length,1);
  }
});

test('V061 同一个页面对象卸载后换号重载，延迟名单和变更流水均不可覆盖新账号',async()=>{
  for(const view of ['members','events']) {
    let release,entered,calls=0;
    const pending=new Promise(resolve=>release=resolve), requested=new Promise(resolve=>entered=resolve);
    const first=view==='members'?{...chen,nickname:'旧账号名单'}:{action_type:'profile',reason:'旧账号记录'};
    const second=view==='members'?{...chen,nickname:'新账号名单'}:{action_type:'profile',reason:'新账号记录'};
    const h=setup({view},{[view]:async()=>{if (++calls===1){entered();return pending}return {list:[second],total:1}}});
    const old=h.page.onShow();await requested;
    h.page.onUnload();h.change();h.page.onLoad({view});await h.page.onShow();
    release({list:[first],total:1});await old;
    assert.match(JSON.stringify(h.page.data.rows),/新账号/);assert.doesNotMatch(JSON.stringify(h.page.data),/旧账号/);
  }
});

const exitOrg={...access.capabilities.organization,organization_management:false,permissions:['view','handover']};
const exitSource={user_id:3,name:'李夏',employment_status:'active',seat_enabled:true,used_seats:8,seat_limit:10,
  can_handover:true,needs_recipient:true,recipients:[{user_id:3,name:'本人'},{user_id:4,name:'王宁',group_name:'设计一组'}],
  customers:12,tasks:4,target_customers:0,consultations:2,tickets:1,callbacks:1,state:'inventory',
  crm_done:false,consult_done:0,items:[],retryable:false};
function exitPage(raw=exitSource,actions={},opts={}) {
  return setup({view:'exit',userId:'3'},{
    access:async()=>({capabilities:{organization:exitOrg}}),
    exit:async(user,action,body)=>{
      assert.equal(user,3);
      if(!action) return raw;
      if(actions[action])return actions[action](body);
      if(action==='preview')return {...raw,operation_id:body.operation_id,to_user_id:body.to_user_id,to_name:'王宁',
        target_customers:26,state:'preview',preview_token:'private-proof'};
      throw Error('未预期的交接动作 '+action);
    },...opts,
  });
}
const exitCalls=h=>h.calls.filter(c=>c[0]==='exit').map(c=>c[2]||'read');
const actExit=(h,action)=>h.page.submitExit(evt({action}));
async function prepareExit(h){
  await h.page.onShow();
  h.page.exitField(evt({key:'recipient'},1));
  h.page.exitField(evt({key:'reason'},' 核对交接 '));
  await actExit(h,'preview');
}
test('V064/V066 独立交接权可盘点，排除本人，核对 12+26 及服务端凭证，仅提交同号一次',async()=>{
  const h=exitPage(exitSource,{start:body=>({...exitSource,state:'processing',operation_id:body.operation_id,retryable:true})});
  await prepareExit(h);
  assert.equal(h.page.data.exit.state,'preview');assert.equal(h.page.data.exit.receivingTotal,38);
  assert.equal(h.calls.some(c=>c[0]==='overview'),false);
  assert.doesNotMatch(JSON.stringify(h.page.data),/private-proof/);
  await Promise.all([actExit(h,'start'),actExit(h,'start')]);await actExit(h,'finish');
  assert.deepEqual(exitCalls(h),['read','preview','start']);
  const [p,s]=h.calls.filter(c=>c[0]==='exit'&&c[2]).map(c=>c[3]);
  assert.equal(p.to_user_id,4);assert.equal(p.reason,'核对交接');
  assert.equal(s.operation_id,p.operation_id);assert.equal(s.preview_token,'private-proof');
  assert.equal(h.page.data.exit.used_seats,8);
});
test('V065 主管、无交接权负责人、待改任者均不能发起交接',async()=>{
  for(const v of [{...exitOrg,role:'supervisor'},{...exitOrg,permissions:['view','organization_manage']}]){
    const h=exitPage(exitSource,{},{access:async()=>({capabilities:{organization:v}})});
    await h.page.onShow();assert.equal(h.page.data.denied,true);assert.deepEqual(exitCalls(h),[]);
  }
  const h=exitPage({...exitSource,block_reason:'请先更换主管'});
  await prepareExit(h);assert.deepEqual(exitCalls(h),['read']);assert.match(h.page.data.exit.block_reason,/更换主管/);
});
test('V067/V069 原预览冲突或权限失效，原确认页受阻，不能发第二次操作',async()=>{
  for (const statusCode of [409,403]){
    const h=exitPage(exitSource,{start:()=>{throw Object.assign(Error('请核对变更'),{statusCode})}});
    await prepareExit(h);await actExit(h,'start');await actExit(h,'start');
    assert.deepEqual(exitCalls(h),['read','preview','start']);
    if(statusCode===409)assert.equal(h.page.data.stale,true);
    else {assert.equal(h.page.data.denied,true);assert.doesNotMatch(JSON.stringify(h.page.data),/李夏|王宁/)}
  }
});
test('V068/V070 关闭后找回原号，未核对项不允许完成停用，续办只传原编号',async()=>{
  const original={...exitSource,state:'review',operation_id:'org-existing',crm_done:true,consult_done:1,retryable:true,
    items:[{key:'ZX02',status:'review',message:'需核对',attempts:1,phone:'不得回显'}]};
  const h=exitPage(original,{resume:()=>({...original,state:'ready',consult_done:2,retryable:false,items:[]})});
  await h.page.onShow();h.page.onHide();assert.equal(h.page.data.exit,null);
  await h.page.onShow();assert.doesNotMatch(JSON.stringify(h.page.data),/不得回显/);
  await actExit(h,'finish');await actExit(h,'resume');await actExit(h,'resume');
  assert.deepEqual(exitCalls(h),['read','read','resume']);
  assert.deepEqual(h.calls.at(-1)[3],{operation_id:'org-existing'});
  assert.equal(h.page.data.exit.canFinish,true);
});
test('V071 确认丢回包时只能先查原批次，禁止重发、补办、停用，换号不能读原批次',async()=>{
  const h=exitPage(exitSource,{start:()=>{throw Object.assign(Error('丢回执'),{networkError:true})}});
  await prepareExit(h);await actExit(h,'start');
  assert.equal(h.page.data.exit.state,'unknown');assert.equal(h.page.data.exit.canResume,false);
  for (const action of ['start','resume','finish','preview']) await actExit(h,action);
  assert.deepEqual(exitCalls(h),['read','preview','start']);
  h.page.onHide();h.change();await h.page.onShow();
  assert.equal(h.page.data.denied,true);assert.deepEqual(exitCalls(h),['read','preview','start']);
});
test('V072/V073 零业务不虚构接收人，完成停用后显式核对复启；满额不强开席位',async()=>{
  const none={...exitSource,needs_recipient:false,recipients:[],customers:0,tasks:0,consultations:0,tickets:0,callbacks:0};
  const h=exitPage(none,{start:body=>({...none,state:'ready',operation_id:body.operation_id,crm_done:true}),
    finish:body=>({...none,state:'disabled',employment_status:'disabled',operation_id:body.operation_id,seat_enabled:false,used_seats:7}),
    reactivate:body=>({...none,state:'reactivated',operation_id:body.operation_id})});
  await prepareExit(h);await actExit(h,'start');await actExit(h,'finish');
  assert.equal(h.page.data.exit.used_seats,7);
  h.page.exitField(evt({key:'reason'},'复核重新入职'));h.page.exitField(evt({key:'seat'},true));
  await actExit(h,'reactivate');assert.equal(h.page.data.exit.state,'reactivated');
  const [p,s,f,r]=h.calls.filter(c=>c[0]==='exit'&&c[2]).map(c=>c[3]);
  assert.equal(p.to_user_id,0);assert.equal(s.operation_id,f.operation_id);
  assert.notEqual(r.operation_id,f.operation_id);assert.equal(r.enable_seat,true);
  const b=exitPage({...none,state:'disabled',employment_status:'disabled',seat_enabled:false,used_seats:10});
  await b.page.onShow();b.page.exitField(evt({key:'seat'},true));assert.equal(b.page.data.exitSeat,false);
});

test('V064–V073 原生交接模板按状态区分可用动作和已核对事项', {skip:!process.env.WXML_COMPILER},async()=>{
  const file='miniprogram/pages/organization/manage.wxml';
  const script=require('node:child_process').execFileSync(process.env.WXML_COMPILER,[file,'miniprogram/pages/organization/templates.wxml'],{cwd:path.resolve(__dirname,'..'),encoding:'utf8',maxBuffer:8*1024*1024});
  const ctx={window:{},console};vm.createContext(ctx);vm.runInContext(script,ctx);
  const render=ctx.$gwx(file);
  const expected={inventory:'预览交接范围',processing:'继续办理原批次',failed:'继续办理原批次',ready:'完成停用',unknown:'查询原批次',disabled:'确认复启成员',reactivated:'成员已复启'};
  for (const [state,label] of Object.entries(expected)) {
    const d=exitPage({...exitSource,state,operation_id:'exit-xxx',crm_done:true,consult_done:2,retryable:state==='failed',
      items:[{key:'request:681',consultation_no:'ZX-123',status:'verified',message:'平台接待，保留原接待人',attempts:1}]});
    await d.page.onShow();
    const tree=JSON.stringify(render({...d.page.data,__profileAccessMounted:true}));
    assert.ok(tree.includes(label),state+' '+label);
    if (['failed','processing','ready'].includes(state))assert.match(tree,/ZX-123.*平台接待/);
    assert.doesNotMatch(tree,/request:681/);
    if (state!=='ready')assert.doesNotMatch(tree,/data-action":"finish/);
    if (state==='unknown')assert.doesNotMatch(tree,/submitExit/);
    assert.doesNotMatch(JSON.stringify(render({...d.page.data,__profileAccessMounted:false})),/李夏|王宁|submitExit/);
  }
});

test('V067 Java 明确未受理时告知原预览失效，只有重新盘点后能生成新号',async()=>{
  const h=exitPage(exitSource,{start:body=>({...exitSource,operation_id:body.operation_id,state:'rejected'})});
  await prepareExit(h);await actExit(h,'start');assert.equal(h.page.data.exit.state,'rejected');
  assert.match(h.page.data.exit.message,/未执行/);await actExit(h,'start');await actExit(h,'preview');
  assert.deepEqual(exitCalls(h),['read','preview','start']);
  await h.page.reload();assert.equal(h.page.data.exit.canPreview,true);
});
