import React,{useEffect,useRef,useState} from 'react';
import {useManagementSession} from '../component/ManagementSession';
import {crm,CRMError,type Customer,type Detail} from '../api/wecomCustomers';
import type {CustomerMutationGate} from './customerWorkflow';

type Preview = {
 designerUserId:number; designerName:string; organizationId:number; organizationName:string;
 groupId:string; bindingId:string; linkVersion:number; sourceRevision:number; grantVersion:number;
};
type Result = Pick<Preview,'organizationId'|'groupId'> & {id:string;ownerUsername:string;version:number};
type Props = {
 customer:Customer; review?:string; parentPending:boolean; beginMutation:CustomerMutationGate;
 starting:()=>void; saved:()=>void; refresh:(message:string)=>void;
};
const positive=(value:number)=>Number.isSafeInteger(value)&&value>0;
const named=(value:string)=>typeof value==='string'&&!!value.trim();
export const validReviewRef=(value:string)=>/^[A-Za-z][A-Za-z0-9_-]{2,63}$/.test(value)&&value.toLowerCase()!=='workbench';
export function needsFirstAssignment({customer:c,sources}:Detail){
 const source=sources?.length===1?sources[0]:null;
 return c.id.startsWith('mini-')&&c.lifecycle==='pending'&&!c.ownerUsername&&!c.ownerId&&!c.mergedInto&&!c.poolAt
  &&Number.isSafeInteger(c.version)&&c.version>=0&&source?.kind==='miniprogram'
  &&source.customerId===c.id&&source.originCustomerId===c.id;
}
function validTarget(value:Preview,id:number){
 return value?.designerUserId===id&&named(value.designerName)&&positive(value.organizationId)
  &&named(value.organizationName)&&named(value.groupId)&&named(value.bindingId)
  &&[value.linkVersion,value.sourceRevision,value.grantVersion].every(positive);
}

export function FirstAssignment({customer,review='',beginMutation,parentPending,starting,saved,refresh}:Props){
 const {user,crmContext}=useManagementSession();
 const account=crmContext?.account;
 const allowed=user?.scope==='platform_admin'&&user.crmNative&&account?.role==='admin'&&account.enabled!==false;
 const scope=JSON.stringify([allowed,user?.id,account?.username,customer.id,customer.version,review]);
 const currentScope=useRef(scope);currentScope.current=scope;
 const initial={ref:validReviewRef(review)?review:'',designer:'',reason:''};
 const [draft,setDraft]=useState(initial);
 const currentDraft=useRef(draft);currentDraft.current=draft;
 const [target,setTarget]=useState<Preview|null>(null);
 const [error,setError]=useState('');
 const [phase,setPhase]=useState<'idle'|'preview'|'save'>('idle');
 const task=useRef<{request?:AbortController;checked?:Preview;scope:string}>({scope});
 useEffect(()=>{
   const active={scope,request:undefined as AbortController|undefined};
   task.current=active;
   setDraft(initial);setError('');setTarget(null);setPhase('idle');
   return ()=>{active.scope='';active.request?.abort()};
 },[scope]);
 const current=()=>allowed&&currentScope.current===scope&&task.current.scope===scope;
 const path='/customers/'+encodeURIComponent(customer.id)+'/first-assignment';
 const designerUserId=Number(draft.designer);
 const input={version:customer.version,designerUserId,reviewRef:draft.ref.trim(),reason:draft.reason.trim()};
 const valid=validReviewRef(input.reviewRef)&&/^[1-9][0-9]*$/.test(draft.designer)&&positive(designerUserId)
   &&!!input.reason&&input.reason.length<=500;
 const change=(patch:Partial<typeof draft>)=>{
   if(!current()||parentPending||phase==='save')return;
   task.current.request?.abort();
   task.current.request=undefined;task.current.checked=undefined;
   setPhase('idle');setTarget(null);setError('');setDraft(d=>({...d,...patch}));
 };
 const preview=async()=>{
   if(!current()||currentDraft.current!==draft||!valid||parentPending||task.current.request)return;
   const request=new AbortController();
   task.current.request=request;task.current.checked=undefined;
   setTarget(null);setError('');setPhase('preview');starting();
   const timer=setTimeout(()=>request.abort(),15000);
   try{
     const data=await crm<Preview>(path+'/preview',{method:'POST',body:input,signal:request.signal});
     if(!current()||task.current.request!==request)return;
     if(request.signal.aborted||!validTarget(data,designerUserId))throw Error('未取得完整的设计师及机构资料，请重新核对');
     task.current.checked=data;setTarget(data);
   }catch(e){
     if(!current()||task.current.request!==request)return;
     if(e instanceof CRMError&&[403,404,409].includes(e.status))refresh('权限或归属已变化，请重新核对最新档案。');
     else setError(e instanceof CRMError?e.message:'未能核对设计师和归属资料，请检查后重新核对。');
   }finally{
     clearTimeout(timer);
     if(current()&&task.current.request===request){task.current.request=undefined;setPhase('idle')}
   }
 };
 const confirm=async()=>{
   if(!current()||currentDraft.current!==draft||!valid||!target||task.current.checked!==target||parentPending||task.current.request)return;
   const {organizationId,groupId,bindingId,linkVersion,sourceRevision,grantVersion}=target;
   if(!window.confirm('确认将档案 '+customer.id+' 首次分配给 '+target.designerName+'（小程序用户 ID '+designerUserId+'）？\n'+target.organizationName+' · '+groupId+' · 核实单 '+input.reviewRef))return;
   const release=beginMutation();if(!release)return;
   const request=new AbortController();task.current.request=request;task.current.checked=undefined;
   setPhase('save');setError('');setTarget(null);starting();
   const timer=setTimeout(()=>request.abort(),20000);
   let issue='';
   try{
     const result=await crm<Result>(path,{method:'POST',body:{...input,organizationId,groupId,bindingId,linkVersion,sourceRevision,grantVersion},signal:request.signal});
     if(result?.id!==customer.id||!named(result.ownerUsername)||result.organizationId!==organizationId
        ||result.groupId!==groupId||!Number.isSafeInteger(result.version)||result.version<=customer.version)throw Error('回执待核对');
   }catch(e){
     issue=e instanceof CRMError&&[403,404,409].includes(e.status)?'权限、档案或设计师归属已变化，请重新核对最新档案。'
      :'首次分配结果未确认，请先核对最新归属，勿重复提交。';
   }finally{clearTimeout(timer);release()}
   if(!current()||task.current.request!==request)return;
   task.current.request=undefined;setPhase('idle');
   if(issue)refresh(issue);else saved();
 };
 if(!current())return null;
 const locked=parentPending||phase==='save';
 return <section className="crm-form crm-workflow-form" aria-label="首次分配">
  <h3>首次分配{customer.name && ' · ' + customer.name}</h3>
  <p className="crm-caption">小程序咨询 · 档案 {customer.id}。请按核实单核对接收人和所属机构。</p>
  <label>核实单号<input required maxLength={64} disabled={locked} value={draft.ref} onChange={e=>change({ref:e.target.value})}/><small>以字母开头，限 3 至 64 位字母、数字、下划线或短横线。请勿填写联系方式。</small></label>
  <label>设计师小程序用户 ID<input required inputMode="numeric" maxLength={16} disabled={locked} value={draft.designer} onChange={e=>change({designer:e.target.value})}/></label>
  <label>分配原因<textarea required rows={2} maxLength={500} disabled={locked} value={draft.reason} onChange={e=>change({reason:e.target.value})}/></label>
  {error&&<p role="alert" className="crm-error">{error}</p>}
  {target&&<div className="crm-assignment-preview" aria-live="polite">
   <dl className="crm-profile">
   <dt>分配前</dt><dd>未分配</dd>
   <dt>拟分配给</dt><dd><strong>{target.designerName}</strong> · ID {target.designerUserId}</dd>
   <dt>所属机构</dt><dd>{target.organizationName} · ID {target.organizationId}</dd>
   <dt>所属组</dt><dd>{target.groupId}</dd>
   </dl>
   <p className="crm-caption">分配后，请接收人到小程序跟进客户。分配本身不计为已联系。</p>
  </div>}
  <div className="crm-actions">{target?<button type="button" className="crm-primary" disabled={locked} onClick={confirm}>确认首次分配</button>
    :<button type="button" className="crm-primary" disabled={!valid||locked||phase==='preview'} onClick={preview}>{phase==='preview'?'正在核对…':phase==='save'?'正在分配…':'核对设计师'}</button>}
   {(target||phase==='preview')&&<button type="button" disabled={locked} onClick={()=>change({})}>取消核对</button>}</div>
 </section>;
}
