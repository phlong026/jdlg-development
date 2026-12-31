import test from 'node:test';
import assert from 'node:assert/strict';
import { environment } from './helpers/crm-harness.mjs';

test('platform confirms the exact mini account and current revision before granting a boss role',async()=>{
 const env=environment(),writes=[];
 env.crm=async(path,o={})=>{
 if(o.method){writes.push(o.body);return {saved:true}}
 assert.equal(path,'/access/team/123');return {name:'周院长',userId:123,grant:{version:0}};
 };
 const h=await env.mount('component/CRMTeamAccess.tsx','default',{organization:{id:7,name:'甲机构',expires_at:'2099-01-01T00:00:00+08:00'}});
 h.change('小程序用户 ID','123');
 await h.button('核对账号').props.onClick();await h.flush();
 assert.match(h.text(),/周院长/);
 h.change('客户管理身份','boss');env.confirmResult=false;
 await h.button('保存授权').props.onClick();assert.equal(writes.length,0);
 env.confirmResult=true;await h.button('保存授权').props.onClick();await h.flush();
 assert.equal(writes.length,1);assert.equal(writes[0].role,'boss');assert.equal(writes[0].userId,123);assert.equal(writes[0].organizationId,7);
 assert.deepEqual([...writes[0].permissions],['view']);assert.equal(writes[0].version,0);
 h.change('小程序用户 ID','124');assert.doesNotMatch(h.text(),/周院长/);
});

test('native CRM pilot hides routine CRM and keeps exception handling under the old platform shortcut', async()=>{
 const env=environment();env.session.user={id:8,scope:'platform_admin',crmEnabled:true,crmNative:true};
 env.session.crmContext={account:{role:'admin',username:'manager'}};
 const h=await env.mount('customerManagement.tsx');
 assert.match(h.text(),/客户归属异常/);assert.doesNotMatch(h.text(),/新增客户|跟进待办|客户公海/);
});

test('trial, apply and rollback preserve institution, batch and reviewed rows', async()=>{
 const env=environment(),writes=[];env.confirmResult=true;
 env.crm=async(path,{body})=>{assert.equal(path,'/access/team/backfill');writes.push(body);return {batchId:body.batchId,confirmed:1,missing:0,conflict:0,rolledBack:0,total:1,items:[{customerId:'test',outcome:'confirmed',reason:'证据可核对'}]}};
 const h=await env.mount('component/CRMTeamAccess.tsx','CRMTeamBackfill',{organizationId:7});
 h.change('核对批次号','demo-1');h.change('归属清单','[{"customerId":"test","historyOrganizationId":7,"sourceId":"order"}]');
 assert.ok(h.button('写入已核实归属').props.disabled);
 await h.button('试跑核对').props.onClick();await h.flush();assert.equal(writes[0].rows[0].organizationId,7);
 assert.match(h.text(),/证据可核对/);
 await h.button('写入已核实归属').props.onClick();await h.flush();
 h.change('归属清单','[]');assert.ok(h.button('写入已核实归属').props.disabled);
 await h.button('回退指定批次').props.onClick();await h.flush();
 assert.deepEqual(writes.map(w=>w.operation),['dryRun','apply','rollback']);assert.equal(writes[2].batchId,'7-demo-1');
});

test('a platform operator must supply a customer ID and a case reference for an exception outside the batch',async()=>{
 const env=environment(),calls=[];
 const h=await env.mount('customerManagement.tsx','CRMExceptionLookup',{open:(...args)=>calls.push(args)});
 h.change('档案 ID','record-9');assert.ok(h.button('按单核对').props.disabled);
 h.change('核实单号','review-19');await h.button('按单核对').props.onClick();
 assert.deepEqual(calls,[['record-9','review-19']]);
});

test('the platform can only return an expired business request for resubmission',async()=>{
 const env=environment();
 const h=await env.mount('customerWorkflow.tsx','WorkflowDetails',{detail:{customer:{id:'record-9'},sources:[],followups:[],attachments:[],cases:[{id:3,kind:'deal',status:'pending'}]},supervisor:true,governance:true,changed:()=>{}});
 await h.button('退回失效申请').props.onClick();await h.flush();
 assert.match(h.text(),/仅可退回/);assert.doesNotMatch(h.text(),/处理结果/);
});

for (const [kind, review] of [['report', 'workbench'], ['deal', 'review-116']]) {
 test('merged '+kind+' case requires confirmation and a fresh master read with the original review reference',async()=>{
  const env=environment(),calls=[];
  env.session.user.crmNative=true;
  env.session.crmContext={account:{role:'admin',username:'manager'}};
  const oldCase={id:31,customerId:'old-9',kind,status:'pending',content:'核实原申请'};
  env.crm=async(path,options={})=>{
   if(path==='/employees')return [];
   if(path==='/workbench')return {totals:{},pending:[],historical:[],handover:[],duplicates:[],cases:[oldCase]};
   calls.push([path,options.review,options.method??'GET']);
   const fresh=path==='/customers/master-3';
   return {customer:{id:'master-3',version:fresh?8:5,name:fresh?'现主档':'过期内容',stage:'new',intent:'high'},
     relations:[],followups:[],sources:[],attachments:[],cases:[oldCase]};
  };
  const component=(h,name)=>h.find(n=>n.type?.name===name);
  const page=await env.mount('customerManagement.tsx');
  if(review==='workbench'){
   const workbench=await env.mount('customerWorkflow.tsx','WorkflowWorkbench',component(page,'WorkflowWorkbench').props);
   workbench.find(n=>n.type==='button'&&n.key==='31').props.onClick();
  }else component(page,'CRMExceptionLookup').props.open('old-9',review);
  await page.flush();
  const first=component(page,'CustomerDrawer');
  const drawer=await env.mount('customerManagement.tsx','CustomerDrawer',first.props);
  assert.match(drawer.text(),/old-9.*已合并.*master-3/);
  assert.doesNotMatch(drawer.text(),/过期内容|记录跟进|重新报备并认领/);
  assert.equal(drawer.all(n=>n.type?.name==='WorkflowDetails').length,0);
  env.confirmResult=false;
  drawer.button('重新核对主档').props.onClick();await page.flush();
  assert.equal(component(page,'CustomerDrawer').props.id,'old-9');
  assert.deepEqual(calls,[['/customers/old-9',review,'GET']]);
  env.confirmResult=true;
  drawer.button('重新核对主档').props.onClick();await page.flush();
  const second=component(page,'CustomerDrawer');
  assert.notEqual(second.key,first.key);
  assert.equal(second.props.id,'master-3');
  assert.equal(second.props.review,review);
  drawer.unmount();
  const current=await env.mount('customerManagement.tsx','CustomerDrawer',second.props);
  assert.match(current.text(),/现主档/);
  const details=component(current,'WorkflowDetails').props.detail;
  assert.equal(details.customer.version,8);
  assert.equal(details.cases[0].id,31);
  assert.deepEqual(calls,[['/customers/old-9',review,'GET'],['/customers/master-3',review,'GET']]);
 });
}

test('a mismatched record outside governance or an unsafe returned ID cannot reopen a master',async()=>{
 for(const [native,id] of [[false,'master-3'],[true,'../wrong']]){
  const env=environment();
  env.session.user.crmNative=native;
  env.session.crmContext={account:{role:'admin'}};
  env.crm=async path=>path==='/employees'?[]:{customer:{id}};
  const h=await env.mount('customerManagement.tsx','CustomerDrawer',{id:'old-9',review:'workbench',supervisor:true,reopenMaster:()=>assert.fail('unexpected navigation')});
  assert.match(h.text(),/不一致/);
  assert.doesNotMatch(h.text(),/重新核对主档/);
 }
});
