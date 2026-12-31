import test from 'node:test';
import assert from 'node:assert/strict';
import {environment, CRMError, deferred, textOf} from './helpers/crm-harness.mjs';

const customer={id:'mini-:18',version:0,name:'待核实客户',lifecycle:'pending',ownerId:null,ownerUsername:null,stage:'new',intent:'unknown'};
const target={designerUserId:33,designerName:'陈设计师',organizationId:7,organizationName:'甲机构',groupId:'一组',bindingId:'link-37',linkVersion:2,sourceRevision:9,grantVersion:5};
const saved={id:customer.id,ownerUsername:'managed-3',organizationId:7,groupId:'一组',version:1};
const base='/customers/mini-%3A18/first-assignment';
const fields={version:0,designerUserId:33,reviewRef:'CASE-18',reason:'核对咨询单'};
const node=(h,name)=>h.find(n=>n.type?.name===name);
const button=(h,label)=>h.all(n=>n.type==='button'&&textOf(n)===label)[0];
function fixture() {
 const env=environment(),calls=[];
 env.session.user={id:8,scope:'platform_admin',crmNative:true,crmEnabled:true};
 env.session.crmContext={account:{username:'manager',role:'admin',enabled:true}};
 env.customer={...customer};env.sources=[{id:'src',kind:'miniprogram',customerId:customer.id,originCustomerId:customer.id}];
 env.crm=async(path,options={})=>{
   calls.push([path,options]);
   if(path==='/workbench') return {pending:[env.customer],historical:[],handover:[],duplicates:[],cases:[],totals:{pending:1}};
   if(path==='/employees')return [];
   if(path==='/customers/mini-%3A18')return {customer:env.customer,sources:env.sources,relations:[],followups:[],cases:[],attachments:[]};
   if(path===base+'/preview')return env.preview?env.preview():target;
   if(path===base)return env.submit?env.submit():saved;
   throw Error('unexpected CRM request');
 };
 env.calls=calls;env.posts=()=>calls.filter(([,options])=>options.method==='POST');
 return env;
}
async function open(env,lookup=false) {
 const panel=await env.mount('customerManagement.tsx');
 if(lookup){
  const lookup=await env.mount('customerManagement.tsx','CRMExceptionLookup',node(panel,'CRMExceptionLookup').props);
  lookup.change('档案 ID',customer.id);lookup.change('核实单号','CASE-18');lookup.button('按单核对').props.onClick();
 }else{
  const batch=await env.mount('customerWorkflow.tsx','WorkflowWorkbench',node(panel,'WorkflowWorkbench').props);
  batch.choose(customer.id);
 }
 await panel.flush();
 const drawer=await env.mount('customerManagement.tsx','CustomerDrawer',node(panel,'CustomerDrawer').props);
 return {panel,drawer};
}
async function form(env,lookup=false){
 const {panel,drawer}=await open(env,lookup);
 const h=await env.mount('customerFirstAssignment.tsx','FirstAssignment',node(drawer,'FirstAssignment').props);
 return {panel,drawer,h};
}
function fill(h){
 h.change('核实单号','CASE-18');h.change('设计师小程序用户 ID','33');h.change('分配原因','核对咨询单');
}
async function preview(h){await h.button('核对设计师').props.onClick();await h.flush();}
for(const lookup of [false,true])test('首次分配 · '+(lookup?'核实单查档':'待完善与分配')+'按当前单档校验、预览、确认和刷新',async()=>{
 const env=fixture(),{panel,drawer,h}=await form(env,lookup);
 assert.equal(h.field('核实单号').props.value,lookup?'CASE-18':'');
 assert.doesNotMatch(panel.text()+drawer.text(),/分配 \/ 交接|新增客户|查看客户公海|导出/);
 assert.ok(h.button('核对设计师').props.disabled);
 fill(h);await preview(h);
 assert.match(h.text(),/分配前.*未分配.*拟分配给.*陈设计师/);assert.match(h.text(),/分配后.*跟进/);
 assert.equal(env.posts()[0][0],base+'/preview');assert.deepEqual(structuredClone(env.posts()[0][1].body),fields);
 assert.match(h.text(),/陈设计师/);assert.match(h.text(),/甲机构/);assert.match(h.text(),/一组/);assert.doesNotMatch(h.text(),/link-37/);
 env.confirmResult=false;await h.button('确认首次分配').props.onClick();assert.equal(env.posts().length,1);
 env.confirmResult=true;await h.button('确认首次分配').props.onClick();await drawer.flush();await panel.flush();
 assert.match(env.confirmations.at(-1),/陈设计师/);
 assert.deepEqual(env.posts().map(c=>c[0]),[base+'/preview',base]);
 assert.deepEqual(structuredClone(env.posts()[1][1].body),{...fields,organizationId:7,groupId:'一组',bindingId:'link-37',linkVersion:2,sourceRevision:9,grantVersion:5});
 assert.equal(env.calls.filter(([p])=>p==='/customers/mini-%3A18').length,2);
 assert.match(drawer.text(),/已保存|分配成功/);
 assert.ok(node(panel,'WorkflowWorkbench').key.endsWith(':1'));
});
test('首次分配 · 普通员工、不属于双重权限的账号、非小程序或已有归属均无入口',async()=>{
 for(const [scope,role] of [['crm_only','admin'],['platform_admin','staff']]){
   const env=fixture();env.session.user.scope=scope;env.session.crmContext.account.role=role;
   const page=await env.mount('customerManagement.tsx');
   assert.equal(page.all(n=>['WorkflowWorkbench','CRMExceptionLookup'].includes(n.type?.name)).length,0);
 }
 const env=fixture();const {drawer}=await open(env);
 assert.equal(node(drawer,'FirstAssignment').props.customer.id,customer.id);
 for(const patch of [{ownerUsername:'assigned'},{ownerId:'wx1'},{lifecycle:'protected'},{mergedInto:'C'},{poolAt:'2026-12-30'},{version:-1},{manual:true}]){
   env.customer={...customer,...patch};env.sources=[{customerId:customer.id,originCustomerId:customer.id,kind:patch.manual?'manual':'miniprogram'}];
   const h=await env.mount('customerManagement.tsx','CustomerDrawer',drawer.props);
   assert.equal(h.all(n=>n.type?.name==='FirstAssignment').length,0);
 }
});
test('首次分配 · 核实单禁止 workbench、缺少原因或非法用户 ID 不发请求',async()=>{
 const env=fixture(),{h}=await form(env);fill(h);
 for(const [label,value] of [['核实单号',' WoRkBenCh '],['核实单号','123'],['核实单号',''],['分配原因','   '],['设计师小程序用户 ID','0'],['设计师小程序用户 ID','3.3'],['设计师小程序用户 ID','9007199254740992']]){
   fill(h);h.change(label,value);assert.ok(h.button('核对设计师').props.disabled);await preview(h);
 }
 assert.equal(env.posts().length,0);
});
test('首次分配 · 取消、改任一输入、切换平台账号后旧确认均无效',async()=>{
 const env=fixture(),{h,panel}=await form(env);
 for(const [label,value] of [['核实单号','CASE-22'],['分配原因','新原因'],['设计师小程序用户 ID','45'],[null,'']]){
   fill(h);await preview(h);const old=h.button('确认首次分配').props.onClick;
   if(label)h.change(label,value);else {h.button('取消核对').props.onClick();h.render();}
   assert.doesNotMatch(h.text(),/陈设计师/);await old();
 }
 fill(h);await preview(h);const old=h.button('确认首次分配').props.onClick;
 env.session.user={...env.session.user,id:9};h.render();panel.render();
 assert.equal(panel.all(n=>n.type?.name==='CustomerDrawer').length,0);
 assert.doesNotMatch(h.text(),/陈设计师/);await old();
 assert.equal(env.posts().filter(([p])=>p===base).length,0);
});
test('首次分配 · 错人、无机构组或版本不完整均不得确认',async()=>{
 const env=fixture(),{h}=await form(env);fill(h);
 for(const patch of [{designerUserId:41},{designerName:''},{organizationId:0},{organizationName:''},{groupId:' '},{bindingId:''},{bindingId:null},{linkVersion:0},{grantVersion:0},{sourceRevision:0}]){
   env.preview=()=>({...target,...patch});await preview(h);
   assert.equal(button(h,'确认首次分配'),undefined);assert.match(h.text(),/核对|重试/);
 }
});
test('首次分配 · 晚到的预览不能穿过输入变化、切档或卸载',async()=>{
 const env=fixture(),{h}=await form(env);
 for(const action of ['change','switch','unmount']){
   const delayed=deferred();env.preview=()=>delayed.promise;fill(h);
   const click=h.button('核对设计师').props.onClick;const p=click();await click();
   if(action==='change')h.change('分配原因','新原因');
   if(action==='switch'){h.props={...h.props,customer:{...customer,id:'mini-:19'}};await h.flush();}
   if(action==='unmount')h.unmount();
   delayed.resolve(target);await p;
   if(action!=='unmount'){await h.flush();assert.doesNotMatch(h.text(),/陈设计师/);}
 }
 assert.equal(env.posts().length,3);assert.equal(env.updatesAfterUnmount,0);
});
test('首次分配 · 重复提交只写一次，冲突与结果未明均必须重读档案',async()=>{
 for(const result of [new CRMError(409,'归属冲突'),Error('connection failed'),{...saved,id:'other'}]){
   const env=fixture(),{drawer,h}=await form(env);fill(h);await preview(h);
   const delay=deferred();env.submit=()=>delay.promise;
   const commit=h.button('确认首次分配').props.onClick;const p=commit();await commit();drawer.render();
   assert.equal(env.posts().length,2);assert.match(drawer.text(),/正在提交/);
   if(result instanceof Error)delay.reject(result);else delay.resolve(result);
   await p;await drawer.flush();h.render();await commit();
   assert.equal(env.posts().length,2);assert.equal(env.calls.filter(([p])=>p==='/customers/mini-%3A18').length,2);
   assert.doesNotMatch(drawer.text(),/本次操作已保存/);assert.equal(button(h,'确认首次分配'),undefined);
 }
});
test('首次分配 · 上次填写时捕获的预览事件不能匹配新用户 ID',async()=>{
 const env=fixture(),{h}=await form(env);fill(h);
 const previous=h.button('核对设计师').props.onClick;
 h.change('设计师小程序用户 ID','77');await previous();await h.flush();
 assert.equal(env.posts().length,0);assert.equal(button(h,'确认首次分配'),undefined);
});
test('首次分配 · 已分配但仍待完善的档案不继续引导确认归属',async()=>{
 const env=fixture();
 const h=await env.mount('customerWorkflow.tsx','WorkflowDetails',{detail:{customer:{...customer,ownerUsername:'managed-3'},sources:[],attachments:[],cases:[],followups:[]},supervisor:true,governance:true});
 assert.match(h.text(),/已分配/);assert.doesNotMatch(h.text(),/先确认归属|分配 \/ 交接/);
});
test('首次分配 · 待完善列表无姓名时展示可区分的档案标识，点击仍按对应 ID 打开',async()=>{
 const env=fixture();env.customer={...customer,name:''};
 const opened=[];const h=await env.mount('customerWorkflow.tsx','WorkflowWorkbench',{open:id=>opened.push(id)});
 assert.match(h.text(),/mini-:18/);h.choose(customer.id);assert.deepEqual(opened,[customer.id]);
});

test('首次分配 · 对齐服务端，仅允许单条原始小程序来源且三处档案 ID 一致',async()=>{
 const env=fixture();const row=env.sources[0];
 for(const [id, sources] of [[customer.id,[row,row]],[customer.id,[{...row,customerId:'different'}]],[customer.id,[{...row,originCustomerId:'different'}]],[customer.id,[]],['other',[{...row,originCustomerId:'other',customerId:'other'}]]]){
   env.crm=async path=>path==='/employees'?[]:{customer:{...customer,id},sources,relations:[],followups:[],cases:[],attachments:[]};
   const drawer=await env.mount('customerManagement.tsx','CustomerDrawer',{id,review:'CASE-18',supervisor:true});
   assert.equal(drawer.all(n=>n.type?.name==='FirstAssignment').length,0);
 }
});
test('首次分配 · 保存后换号或关闭，不向新档案回写，也不再次提交',async()=>{
 const env=fixture(),{h,drawer}=await form(env);fill(h);await preview(h);
 const pending=deferred();env.submit=()=>pending.promise;
 const confirm=h.button('确认首次分配').props.onClick;const before=env.calls.length;
 const result=confirm();h.unmount();drawer.unmount();pending.resolve(saved);await result;await confirm();
 assert.equal(env.updatesAfterUnmount,0);assert.equal(env.calls.length,before+1);
});
test('首次分配 · 预览返回冲突需重读档案且不保留确认',async()=>{
 const env=fixture(),{drawer,h}=await form(env);fill(h);
 env.preview=()=>{throw new CRMError(409,'归属变化')};
 await preview(h);await drawer.flush();
 assert.equal(button(h,'确认首次分配'),undefined);
 assert.equal(env.calls.filter(([p])=>p==='/customers/mini-%3A18').length,2);
 assert.equal(env.posts().length,1);
});

test('主管队列优先展开第一个有数据的分类，空分类仍可手动打开',async()=>{
 const env=fixture();
 env.crm=async()=>({pending:[],historical:[env.customer],handover:[],duplicates:[],cases:[],totals:{pending:0,historical:1,handover:0,duplicates:0}});
 const opened=[];
 const h=await env.mount('customerWorkflow.tsx','WorkflowWorkbench',{open:id=>opened.push(id)});
 const rows=h.all(n=>n.type==='details');
 assert.equal(rows.length,5);
 assert.deepEqual(rows.filter(n=>n.props.open).map(n=>textOf(n).includes('历史客户核实')),[true]);
 h.find(n=>n.type==='button'&&textOf(n).includes('待核实客户')).props.onClick();
 assert.deepEqual(opened,[customer.id]);
});
