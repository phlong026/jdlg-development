import assert from 'node:assert/strict';
import test from 'node:test';
import {environment,deferred} from './helpers/crm-harness.mjs';

const props={userId:12,username:'managed account',version:5,canBind:true};
const candidate={designerUserId:42,nickname:'设计师甲',organizationName:'甲设计院',organizationId:3};
const mount=env=>env.mount('component/DesignerCRMBinding.tsx','default',props);

test('designer binding requires current preview, explicit confirmation and current access version',async()=>{
 const env=environment();const writes=[];
 env.crm=async(path,o={})=>{
  if(o.method){writes.push(o.body);return;}
  if(path==='/access/designers/12/preview/42')return candidate;
  if(path==='/access/designers/12')return {binding:null};
  throw new Error(path);
 };
 const h=await mount(env);
 h.change('设计师小程序用户 ID','42');
 await h.button('核对设计师').props.onClick();await h.flush();
 assert.match(h.text(),/甲设计院/);assert.equal(writes.length,0);
 assert.match(h.text(),/顾问账号.*managed account.*小程序设计师.*设计师甲.*42/);
 env.confirmResult=false;await h.button('确认绑定').props.onClick();assert.equal(writes.length,0);
 env.confirmResult=true;await h.button('确认绑定').props.onClick();await h.flush();
 assert.deepEqual(JSON.parse(JSON.stringify(writes)),[{action:'bind',userId:12,version:5,designerUserId:42,organizationId:3}]);
});
test('changed identity invalidates preview, expired binding can be revoked without active CRM access',async()=>{
 const env=environment(),writes=[];let existing=false;
 env.crm=async(path,o={})=>{
  if(o.method){writes.push(o.body);return;}
  if(path.includes('/preview/'))return candidate;
  return {binding:existing?{...candidate,bindingId:'original',linkVersion:3}:null};
 };
 const h=await mount(env);h.change('设计师小程序用户 ID','42');await h.button('核对设计师').props.onClick();await h.flush();
 h.change('设计师小程序用户 ID','43');assert.doesNotMatch(h.text(),/确认绑定/);
 existing=true;const old=await env.mount('component/DesignerCRMBinding.tsx','default',{...props,canBind:false});
 assert.match(old.text(),/失效/);await old.button('解除绑定').props.onClick();await old.flush();
 assert.equal(writes[0].bindingId,'original');assert.equal(writes[0].action,'unbind');assert.equal(writes[0].designerUserId,42);
});
test('switching account suppresses stale preview responses',async()=>{
 const env=environment(),gate=deferred();
 env.crm=async path=>path.includes('/preview/')?gate.promise:{binding:null};
 const h=await mount(env);h.change('设计师小程序用户 ID','42');
 const pending=h.button('核对设计师').props.onClick();h.unmount();gate.resolve(candidate);await pending;
 assert.equal(env.updatesAfterUnmount,0);
});

test('access panel uses saved staff role only, not unsaved form changes or administrators',async()=>{
 const env=environment();
 env.access.accounts[1].role='admin';
 const h=await env.mount('customerAdminPanels.tsx','AccessPanel',{});
 const card=()=>h.find(n=>n.type==='../component/DesignerCRMBinding');
 h.choose(1);assert.equal(card().props.userId,1);assert.equal(card().props.canBind,true);
 h.choose(2);assert.equal(card().props.userId,2);assert.equal(card().props.canBind,false);
 h.change('客户数据角色','staff');assert.equal(card().props.canBind,false);
});
test('binding failure requires reload and preserves the selected identity boundary',async()=>{
 const env=environment();let writes=0;
 env.crm=async(path,o={})=>{
  if(o.method){writes++;throw new Error('已关联其他设计师');}
  return path.includes('/preview/')?candidate:{binding:null};
 };
 const h=await mount(env);h.change('设计师小程序用户 ID','42');await h.button('核对设计师').props.onClick();await h.flush();
 const click=h.button('确认绑定').props.onClick;
 await Promise.all([click(),click()]);await h.flush();
 assert.equal(writes,1);assert.match(h.text(),/已关联其他设计师/);assert.match(h.text(),/重新读取/);assert.doesNotMatch(h.text(),/确认绑定|设计师已绑定/);
});
