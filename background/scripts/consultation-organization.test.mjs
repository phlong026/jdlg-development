import assert from 'node:assert/strict';
import test from 'node:test';
import {environment, deferred} from './helpers/crm-harness.mjs';

function detail(id) {
  return {organization:{id,name:'机构'+id,status:'active',enabled:true,migration_status:'ready',governance_version:6},
    owner:{user_id:100},policy:{owner_permissions:['view','assign']},
    groups:[{id:11,organization_id:id,name:'设计一组',enabled:true},{id:12,organization_id:id,name:'已停组',enabled:false},
      {id:13,organization_id:id+1,name:'别家组',enabled:true}]};
}
async function setup(getOrganizationGovernanceDetail) {
  const env=environment(), actions=[];
  env.organizationApi={getOrganizationGovernanceDetail};
  const h=await env.mount('consultationOrganization.tsx','ConsultationOrganization',{
    number:'ZX-001', disabled:false, onConfirm:x=>actions.push(x)});
  const lookup=async id=>{
    h.change('机构编号',String(id));h.button('核对机构').props.onClick();await h.flush();
  };
  return {env,h,actions,lookup};
}
test('平台核实 · 只列本机构有效组，确认前展示原单、机构、组并保留接待权',async()=>{
  const {env,h,actions,lookup}=await setup(async id=>detail(id));
  await lookup(7);
  assert.match(h.text(),/设计一组/); assert.doesNotMatch(h.text(),/已停组|别家组/);
  assert.ok(h.button('确认受理机构').props.disabled);
  h.change('受理组','11'); h.change('核实依据',' 业主确认所在区域 ');
  assert.match(h.text(),/本次受理组.*机构7.*设计一组/);
  env.confirmResult=false;h.button('确认受理机构').props.onClick();assert.equal(actions.length,0);
  env.confirmResult=true;h.button('确认受理机构').props.onClick();
  assert.match(env.confirmations.at(-1),/ZX-001.*机构7.*设计一组/);
  assert.deepEqual(structuredClone(actions),[{organization_id:7,group_id:11,expected_organization_version:6,reason:'业主确认所在区域'}]);
});
test('平台核实 · 切换机构不套用旧组，迟到查询、停用和未迁移均不能转入',async()=>{
  const old=deferred();
  const {h,lookup}=await setup(async id=>{
    if(id===7)return old.promise;
    const result=detail(id);
    if(id===9)result.organization.enabled=false;
    if(id===10)result.organization.migration_status='conflict';
    if(id===11)result.policy.owner_permissions=[];
    return result;
  });
  await lookup(7);await lookup(8);old.resolve(detail(7));await h.flush();
  assert.match(h.text(),/机构8/);assert.doesNotMatch(h.text(),/机构7/);
  for(const id of [9,10,11]){await lookup(id);assert.doesNotMatch(h.text(),/确认受理机构|设计一组/);}
  h.unmount();
});
