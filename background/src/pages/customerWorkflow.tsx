import React,{useEffect,useRef,useState} from 'react';
import {crm,CRMError,dateTime,lifecycleNames,sourceNames,type Account,type Attachment,type Customer,type Detail,type ReviewCase} from '../api/wecomCustomers';

const caseNames:Record<string,string>={report:'共用电话独立报备',deal:'成交确认',archive:'无效归档',dispute:'归属争议',duplicate:'重复档案核实'};
export const hasRecordedPool=(c:Customer)=>!c.mergedInto&&!['won','archived','pending'].includes(c.lifecycle)&&(!!c.poolAt||c.lifecycle==='pool');
export type CustomerMutationGate=()=>null|(()=>void);
export type PoolEvidence={customerId:string;version:number};
export const hasPoolEvidence=(c:Customer,evidence?:PoolEvidence)=>!c.mergedInto&&!['won','archived','pending'].includes(c.lifecycle)&&evidence?.customerId===c.id&&evidence.version===c.version;
const message=(e:unknown)=>e instanceof Error?e.message:'操作失败';
export function Evidence({files,selected,change}:{files:Attachment[];selected:string[];change:(ids:string[])=>void}){
 return <fieldset><legend>关联凭证</legend>{files.length?files.map(f=><label className="crm-check" key={f.id}><input type="checkbox" checked={selected.includes(f.id)} onChange={e=>change(e.target.checked?[...selected,f.id]:selected.filter(id=>id!==f.id))}/>{f.name}</label>):<p className="crm-caption">请先返回详情上传附件。有效出图、报价和成交确认需要凭证。</p>}</fieldset>;
}

export function WorkflowDetails({governance=false,detail,poolEvidence,supervisor,saved,starting,beginMutation,parentPending,canEdit}:{governance?:boolean;detail:Detail;poolEvidence?:PoolEvidence;supervisor:boolean;saved:()=>void;starting?:()=>void;beginMutation?:CustomerMutationGate;parentPending?:boolean;canEdit?:()=>boolean}){
 const c=detail.customer;const pool=hasRecordedPool(c)||hasPoolEvidence(c,poolEvidence);const [action,setAction]=useState(''),[reason,setReason]=useState(''),[owner,setOwner]=useState(''),[owners,setOwners]=useState<Account[]>([]),[selected,setSelected]=useState<string[]>([]),[busy,setBusy]=useState(false),[error,setError]=useState('');
 const [targetId,setTargetId]=useState(''),[target,setTarget]=useState<Customer|null>(null),[sourceId,setSource]=useState(''),[followupId,setFollowup]=useState(''),[caseId,setCase]=useState(''),[approve,setApprove]=useState(true);
 const [snapshot,setSnapshot]=useState<Detail|null>(null),[conflict,setConflict]=useState(false),[latest,setLatest]=useState<{detail:Detail;target:Customer|null}|null>(null),[notice,setNotice]=useState('');
 const operation=useRef({busy:false,alive:true,epoch:0,target:c.id,action:'',conflict:false});
 if(operation.current.target!==c.id){operation.current.target=c.id;operation.current.epoch++;operation.current.busy=false;operation.current.action='';}
 operation.current.conflict=conflict;const epoch=operation.current.epoch;
 const current=()=>operation.current.alive&&operation.current.epoch===epoch&&operation.current.target===c.id;
 useEffect(()=>{operation.current.alive=true;return()=>{operation.current.alive=false;operation.current.epoch++}},[]);
 useEffect(()=>{setAction('');setSnapshot(null);setConflict(false);setLatest(null);setError('');setNotice('');setBusy(false)},[c.id]);
 useEffect(()=>{if(!supervisor)return;const ctl=new AbortController();crm<Account[]>('/owners',{signal:ctl.signal}).then(v=>{if(!ctl.signal.aborted)setOwners(v)}).catch(e=>{if(!ctl.signal.aborted)setError(message(e))});return()=>ctl.abort()},[supervisor]);
 const mutate=async(write:()=>Promise<unknown>)=>{if(!current()||operation.current.busy||operation.current.conflict)return;const release=beginMutation?.();if(beginMutation&&!release)return;operation.current.busy=true;setBusy(true);setError('');starting?.();
  try{await write()}catch(e){if(current()){setError(message(e));if(e instanceof CRMError&&(e.status===409||e.status===403)){operation.current.conflict=true;setConflict(true)}operation.current.busy=false;setBusy(false)}return}finally{release?.()}
  if(!current())return;operation.current.action='';setAction('');setSnapshot(null);setReason('');setSelected([]);setNotice('本次操作已保存，无需重复提交。');operation.current.busy=false;setBusy(false);
  try{saved()}catch{setError('本次操作已保存，但界面更新失败，请重新读取核对。')}
 };
 const upload=async(file?:File)=>{if(!file||!current()||operation.current.busy||pool)return;if(file.size>2*1024*1024){setError('附件不能超过 2MB');return}
  await mutate(async()=>{const data=await new Promise<string>((resolve,reject)=>{const r=new FileReader();r.onload=()=>resolve(String(r.result).split(',')[1]);r.onerror=reject;r.readAsDataURL(file)});if(!current())return;await crm('/customers/'+encodeURIComponent(c.id)+'/attachments',{method:'POST',body:{name:file.name,base64:data}})})
 };
 const download=async(f:Attachment)=>{try{const blob=await crm<Blob>('/customers/'+encodeURIComponent(c.id)+'/attachments/'+encodeURIComponent(f.id),{download:true});if(!current())return;const url=URL.createObjectURL(blob),link=document.createElement('a');link.href=url;link.download=f.name;link.click();setTimeout(()=>URL.revokeObjectURL(url),1000)}catch(e){if(current())setError(message(e))}};
 const returnOnly=governance&&action==='decision'&&detail.cases?.some(r=>String(r.id)===caseId&&['deal','archive'].includes(r.kind));
 const submit=(e:React.FormEvent)=>{e.preventDefault();if(!current()||operation.current.busy||operation.current.conflict||!action||operation.current.action!==action||!snapshot)return;
  let path='/customers/'+encodeURIComponent(c.id)+'/'+action;let body:Record<string,unknown>={version:snapshot.customer.version,reason};
  if(action==='request'){path='/customers/'+encodeURIComponent(c.id)+'/requests';body={kind:caseId,content:reason,attachmentIds:selected}}
  if(action==='transfer'||action==='release'){path='/customers/'+encodeURIComponent(c.id)+'/transfer';body={...body,ownerUsername:owner,release:action==='release'}}
  if(action==='merge'){if(!target||target.id!==targetId){setError('请先读取并核对目标主档');return}body={...body,targetId:target.id,targetVersion:target.version}}
  if(action==='unlink')body={...body,sourceId};if(action==='review-followup')body={...body,followupId:Number(followupId)};
  if(action==='decision'){path='/cases/'+encodeURIComponent(caseId)+'/decision';body={...body,approve:returnOnly?false:approve,ownerUsername:owner}}
  return mutate(()=>crm(path,{method:'POST',body}));
 };
 const choose=(next:string)=>{if(operation.current.busy||!current()||canEdit&&!canEdit())return;if(next)starting?.();operation.current.epoch++;operation.current.action=next;operation.current.conflict=false;setAction(next);setSnapshot(detail);setReason('');setOwner('');setSelected([]);setSource('');setFollowup('');setApprove(true);setError('');setNotice('');setConflict(false);setLatest(null);setCase(next==='request'?'deal':'');setTarget(null);setTargetId('')};
 const readTarget=async()=>{if(!current()||operation.current.busy||!targetId)return;operation.current.busy=true;setBusy(true);setError('');const requested=targetId;
  try{const d=await crm<Detail>('/customers/'+encodeURIComponent(requested),{review:governance?'merge-review':undefined});if(!current())return;if(d.customer.id!==requested)throw new Error('目标已合并或标识不一致，请打开当前主档后重新选择');setTarget(d.customer)}catch(e){if(current()){setTarget(null);setError(message(e))}}finally{if(current()){operation.current.busy=false;setBusy(false)}}
 };
 const compare=async()=>{if(!current()||operation.current.busy)return;operation.current.busy=true;setBusy(true);setLatest(null);setError('');
  try{const [source,destination]=await Promise.all([crm<Detail>('/customers/'+encodeURIComponent(c.id),{review:governance?'merge-review':undefined}),action==='merge'&&targetId?crm<Detail>('/customers/'+encodeURIComponent(targetId),{review:governance?'merge-review':undefined}):Promise.resolve(null)]);if(!current())return;if(source.customer.id!==c.id||destination&&destination.customer.id!==targetId)throw new Error('档案已合并或标识变化，请返回列表打开当前主档核对');setLatest({detail:source,target:destination?.customer||null})}catch(e){if(current())setError(message(e))}finally{if(current()){operation.current.busy=false;setBusy(false)}}
 };
 const adopt=(keep:boolean)=>{if(!current()||operation.current.busy||!latest)return;if(action==='decision'&&!latest.detail.cases.some(x=>String(x.id)===caseId&&x.status==='pending')){setError('该申请已处理或不属于最新档案，请取消本次操作后核对');return}setSnapshot(latest.detail);setSelected(ids=>ids.filter(id=>latest.detail.attachments.some(file=>file.id===id)));if(sourceId&&!latest.detail.sources.some(source=>source.id===sourceId))setSource('');if(followupId&&!latest.detail.followups.some(row=>String(row.id)===followupId&&row.effective))setFollowup('');if(action==='merge')setTarget(latest.target);if(!keep){setReason('');setOwner('');setSelected([]);setSource('');setFollowup('');setApprove(true)}setConflict(false);setLatest(null);setError('');setNotice(keep?'已采用核对后的版本，请核对当前操作后再次提交。':'已载入最新版本，请重新填写本次操作。')};
 return <section className="crm-workflow"><h3>档案状态与来源</h3><p><strong>{lifecycleNames[c.lifecycle]||c.lifecycle}</strong>{c.lifecycle==='pending'?(c.ownerUsername||c.ownerId?' · 已分配，待补齐 5 项资料后开始保护':' · 先确认归属，再补齐 5 项资料即可开始保护'):c.lifecycle==='legacy'?' · 核实资料后由主管纳入保护规则':''}</p>
  {(detail.sources||[]).map(s=><div className="crm-source-row" key={s.id}><strong>{sourceNames[s.kind]||s.kind}</strong><span>{s.name} {s.phone}</span><small>{s.externalId} · {dateTime(s.createdAt)}{s.submittedBy&&' · 提交人 '+s.submittedBy}{s.channel&&' · 渠道 '+s.channel}</small>{s.summary&&<p>{s.summary}</p>}</div>)}
  {!governance&&<><h3>客户附件</h3><p className="crm-caption">PDF、JPG、PNG，每份不超过 2MB，最多 20 份。</p>{(detail.attachments||[]).map(f=><p key={f.id}><button disabled={busy||parentPending} onClick={()=>download(f)}>{f.name}</button> · {Math.ceil(f.size/1024)} KB</p>)}</>}
  {!governance&&!pool&&<label className="crm-file-input">上传凭证<input type="file" accept=".pdf,.jpg,.jpeg,.png" disabled={busy||parentPending} onChange={e=>{upload(e.target.files?.[0]);e.target.value=''}}/></label>}
  <h3>主管处理</h3>{(detail.cases||[]).map(r=><article className="crm-source-row" key={r.id}><strong>#{r.id} {caseNames[r.kind]} · {{pending:'待处理',approved:'已通过',rejected:'已驳回'}[r.status]||r.status}</strong><p>{r.content}</p>{r.decision&&<p>处理依据：{r.decision}</p>}{supervisor&&r.status==='pending'&&<button disabled={busy||parentPending} onClick={()=>{if(operation.current.busy||canEdit&&!canEdit())return;choose('decision');setCase(String(r.id))}}>{governance&&['deal','archive'].includes(r.kind)?'退回失效申请':'处理申请'}</button>}</article>)}
  <div className="crm-actions">{!governance&&!pool&&<button disabled={busy||parentPending} onClick={()=>choose('request')}>提交申请</button>}{supervisor&&<>{!governance&&<><button disabled={busy||parentPending} onClick={()=>choose('transfer')}>分配 / 交接</button>{c.lifecycle==='protected'&&<button disabled={busy||parentPending} onClick={()=>choose('release')}>释放公海</button>}</>}<button disabled={busy||parentPending} onClick={()=>choose('merge')}>关联同一客户</button>{detail.sources?.some(s=>s.originCustomerId!==c.id)&&<button disabled={busy||parentPending} onClick={()=>choose('unlink')}>解除来源关联</button>}{c.lifecycle==='legacy'&&<button disabled={busy||parentPending} onClick={()=>choose('activate')}>确认历史纳管</button>}{['won','archived'].includes(c.lifecycle)&&<button disabled={busy||parentPending} onClick={()=>choose('restore')}>恢复开发</button>}<button disabled={busy||parentPending} onClick={()=>choose('review-followup')}>审核跟进有效性</button></>}</div>
  {error&&<p role="alert" className="crm-feedback">{error}</p>}{notice&&<p role="status" className="crm-note">{notice}</p>}
  {conflict&&<div className="crm-note"><p>操作存在版本、访问权限或业务状态冲突，输入已保留。读取最新档案后再决定，系统不会自动重提。</p><button type="button" disabled={busy||parentPending} onClick={compare}>读取最新档案核对</button>{latest&&<><p>本档案版本 {latest.detail.customer.version}；归属 {latest.detail.customer.ownerUsername||latest.detail.customer.ownerId||'未分配'}；状态 {lifecycleNames[latest.detail.customer.lifecycle]}；姓名 {latest.detail.customer.name}；电话 {latest.detail.customer.phone}。</p>{latest.target&&<p>目标主档 {latest.target.id}；版本 {latest.target.version}；归属 {latest.target.ownerUsername||latest.target.ownerId||'未分配'}；状态 {lifecycleNames[latest.target.lifecycle]}。</p>}<button type="button" disabled={busy||parentPending} onClick={()=>adopt(true)}>已核对，保留操作输入</button><button type="button" disabled={busy||parentPending} onClick={()=>adopt(false)}>载入最新版本并重新填写</button></>}</div>}
  {action&&<form className="crm-form crm-workflow-form" onSubmit={submit}><h3>{action==='request'?'提交主管申请':action==='decision'?'处理申请 #'+caseId:'确认本次操作'}</h3>
   {action==='request'&&<><label>申请类型<select disabled={busy||parentPending} value={caseId} onChange={e=>setCase(e.target.value)}>{Object.entries(caseNames).filter(([k])=>k!=='report').map(([k,v])=><option key={k} value={k}>{v}</option>)}</select></label><Evidence files={(snapshot||detail).attachments||[]} selected={selected} change={setSelected}/></>}
   {!returnOnly&&['transfer','decision'].includes(action)&&<label>归属账号{action==='decision'?'（仅归属争议可调整）':''}<select disabled={busy||parentPending} required={action==='transfer'} value={owner} onChange={e=>setOwner(e.target.value)}><option value="">请选择</option>{owners.filter(a=>a.enabled).map(a=><option value={a.username} key={a.username}>{a.displayName} · {a.username}</option>)}</select></label>}
   {returnOnly&&<p>仅可退回已失效的业务申请，正常审批请在小程序办理。</p>}
   {!returnOnly&&action==='decision'&&<label>处理结果<select disabled={busy||parentPending} value={approve?'yes':'no'} onChange={e=>setApprove(e.target.value==='yes')}><option value="yes">通过</option><option value="no">驳回</option></select></label>}
   {action==='merge'&&<><label>保留的主档 ID<input required disabled={busy||parentPending} value={targetId} onChange={e=>{setTargetId(e.target.value);setTarget(null)}} placeholder="从目标客户详情复制档案 ID"/></label><button type="button" disabled={busy||parentPending} onClick={readTarget}>读取目标主档</button>{target&&<p>保留：{target.name} / {target.phone} / 归属 {target.ownerUsername||target.ownerId||'未分配'} / {lifecycleNames[target.lifecycle]}。本档案成为来源，历史记录保留。</p>}</>}
   {action==='unlink'&&<label>来源<select disabled={busy||parentPending} required value={sourceId} onChange={e=>setSource(e.target.value)}><option value="">请选择</option>{(snapshot||detail).sources.filter(s=>s.originCustomerId!==c.id).map(s=><option key={s.id} value={s.id}>{sourceNames[s.kind]} · {s.name}</option>)}</select></label>}
   {action==='review-followup'&&<label>不计入续期的跟进<select disabled={busy||parentPending} required value={followupId} onChange={e=>setFollowup(e.target.value)}><option value="">请选择</option>{(snapshot||detail).followups.filter(f=>f.effective).map(f=><option key={f.id} value={f.id}>#{f.id} {f.content.slice(0,40)}</option>)}</select><small>保留原记录及审核理由，重新计算当前认领期间的保护到期时间。</small></label>}
   {action==='activate'&&<p>核实 5 项资料和归属后，首次开始 90 天保护；不能重复激活。</p>}<label>说明 / 核实依据<textarea disabled={busy||parentPending} required maxLength={2000} value={reason} onChange={e=>setReason(e.target.value)}/></label>
   {action==='release'&&<p>释放后所有授权渠道均可认领，该操作会记录原归属。</p>}
   <footer className="crm-form-footer"><button type="button" onClick={()=>{if(!operation.current.busy)choose('')}} disabled={busy||parentPending}>取消</button><button className="crm-primary" disabled={busy||conflict}>{busy?'正在处理…':'确认提交'}</button></footer>
  </form>}<p className="crm-caption">档案 ID：{c.id}</p>
 </section>;
}

interface WorkbenchData{totals:Record<string,number>;pending:Customer[];historical:Customer[];handover:Customer[];duplicates:Customer[][];cases:ReviewCase[];sourceCount:number;customerCount:number}
export function WorkflowWorkbench({open}:{open:(id:string)=>void}){
 const [data,setData]=useState<WorkbenchData|null>(null),[error,setError]=useState('');useEffect(()=>{const ctl=new AbortController();crm<WorkbenchData>('/workbench',{signal:ctl.signal}).then(value=>{if(!ctl.signal.aborted)setData(value)}).catch(e=>{if(!ctl.signal.aborted)setError(message(e))});return()=>ctl.abort()},[]);
 const first=data&&(['pending','historical','handover','duplicates','cases'] as const).find(k=>data[k].length>0);
 return <section className="crm-panel crm-exception-workbench">
  <h2>主管待处理</h2>
  {error&&<p role="alert">{error}</p>}
  {!data&&!error?<p>正在汇总…</p>:data&&<>
   <p className="crm-caption">客户主档 {data.customerCount} 位 · 来源记录 {data.sourceCount} 条</p>
   {(['pending','historical','handover'] as const).map(k=>
    <details key={k} open={first===k} data-has-items={data[k].length>0}>
     <summary>{{pending:'待完善与分配',historical:'历史客户核实',handover:'负责人停用 / 交接'}[k]}
      <strong>{data.totals[k]}</strong><small>本批最多 200 条</small>
     </summary>
     {data[k].map(c=><button className="crm-account-row" key={c.id} onClick={()=>open(c.id)}>
      <strong>{c.name||'档案 '+c.id}</strong>
      <span>{c.phone||'电话待补充'} · {c.ownerUsername||c.ownerId||'未分配'}</span>
      <span className="crm-open-record">核对档案</span>
     </button>)}
    </details>)}
   <details open={first==='duplicates'} data-has-items={data.duplicates.length>0}>
    <summary>疑似重复客户<strong>{data.totals.duplicates} 组</strong><small>本批最多 100 组</small></summary>
    <p>按电话或微信提示，每组最多展示 20 位。核实姓名、地址和归属后再关联，相同电话不会自动抢占归属。</p>
    {data.duplicates.map((group,i)=><div className="crm-source-row" key={i}>
     {group.map(c=><button className="crm-account-row" key={c.id} onClick={()=>open(c.id)}>{c.name} · {c.phone} · {lifecycleNames[c.lifecycle]} · {c.id}</button>)}
    </div>)}
   </details>
   <details open={first==='cases'} data-has-items={data.cases.length>0}>
    <summary>待审核申请<strong>{data.cases.length}</strong><small>最多展示 200 条</small></summary>
    {data.cases.map(r=><button className="crm-account-row" key={r.id} onClick={()=>open(r.customerId)}>#{r.id} {caseNames[r.kind]} · {r.content}</button>)}
   </details>
  </>}
 </section>;
}

export function validCustomerID(id:unknown):id is string {
 return typeof id==='string'&&id.length>0&&id.length<=128&&id===id.trim()&&!/[/\\%;?#\r\n]/.test(id)&&id!=='.'&&id!=='..';
}
interface Notice{id:string;customerId:string|null;content:string;seen:boolean;createdAt:string}
export function NoticePanel({open}:{open:(id:string)=>void}){
 const [items,setItems]=useState<Notice[]>([]),[error,setError]=useState(''),[loading,setLoading]=useState(true),[pending,setPending]=useState<string[]>([]);
 const state=useRef({alive:true,request:0,pending:new Set<string>(),seen:new Set<string>()});
 const load=async()=>{const id=++state.current.request;setLoading(true);setError('');try{const result=await crm<Notice[]>('/notices');if(state.current.alive&&id===state.current.request)setItems(result.map(n=>state.current.seen.has(n.id)?{...n,seen:true}:n))}catch(e){if(state.current.alive&&id===state.current.request)setError(message(e))}finally{if(state.current.alive&&id===state.current.request)setLoading(false)}};
 useEffect(()=>{state.current.alive=true;load();return()=>{state.current.alive=false;state.current.request++}},[]);
 const seen=async(id:string)=>{if(!state.current.alive||state.current.pending.has(id)||state.current.seen.has(id))return;state.current.pending.add(id);setPending([...state.current.pending]);setError('');try{await crm('/notices/'+encodeURIComponent(id)+'/seen',{method:'POST',body:{}});if(!state.current.alive)return;state.current.seen.add(id);setItems(v=>v.map(i=>i.id===id?{...i,seen:true}:i))}catch(e){if(state.current.alive)setError(message(e))}finally{state.current.pending.delete(id);if(state.current.alive)setPending([...state.current.pending])}};
 return <section className="crm-panel crm-notice-panel">
  <h2>我的提醒</h2>
  <p className="crm-caption">最近 100 条通知。已读仅标记阅读，不代表已完成跟进。</p>
  {error&&<p role="alert">{error}<button disabled={loading} onClick={load}>重新读取提醒</button></p>}
  {loading?<p>正在读取提醒…</p>:items.length?items.map(n=>
   <div key={n.id} className="crm-action-row" data-unread={!n.seen}>
    <div><strong>{n.seen?'':'● '}{n.content}</strong><p>{dateTime(n.createdAt)}</p>
     {!validCustomerID(n.customerId)&&<p className="crm-notice-locked">
      <strong>当前不可查档</strong> · 客户移交或进入公海后，以当前权限为准。
     </p>}
    </div>
    {validCustomerID(n.customerId)&&<button onClick={()=>{if(validCustomerID(n.customerId))open(n.customerId)}}>查看客户</button>}
    {!n.seen&&<button disabled={pending.includes(n.id)} onClick={()=>seen(n.id)}>已读</button>}
   </div>):!error&&<p>暂无提醒</p>}
 </section>;
}

export function SourceSyncStatus(){const [data,setData]=useState<{total:number;delivered:number;failed:number;pending:number;historyPending:number;messagePending:number;enabled:boolean}|null>(null),[error,setError]=useState('');useEffect(()=>{const ctl=new AbortController();crm<any>('/source-sync',{signal:ctl.signal}).then(value=>{if(!ctl.signal.aborted)setData(value)}).catch(e=>{if(!ctl.signal.aborted)setError(message(e))});return()=>ctl.abort()},[]);return <section className="crm-panel"><h2>小程序来源接入</h2>{error?<p role="alert">{error}</p>:data?<p>原始线索 {data.total} · 已接入 {data.delivered} · 待接入 {data.pending} · 失败 {data.failed} · 待导入历史跟进 {data.historyPending} · 待同步公开消息 {data.messagePending}。{data.enabled?'系统自动补接历史跟进、公开咨询及新增线索，失败后自动重试。':'尚未启用统一接入。'}</p>:<p>正在读取…</p>}<p>原始咨询记录保留供核对，分配、跟进和成交请统一在客户档案中处理。</p></section>}

interface PushData {failures:unknown[];uncertain:unknown[]}
export function PushStatus(){
 const [counts,setCounts]=useState<{failures:number;uncertain:number}|null>(null);
 const [failed,setFailed]=useState(false);
 const [loading,setLoading]=useState(true);
 const pending=useRef<AbortController|null>(null);
 const load=async()=>{
  if(pending.current)return;
  const request=new AbortController();pending.current=request;
  setLoading(true);setFailed(false);setCounts(null);
  try{
   const data=await crm<PushData>('/push-status',{signal:request.signal});
   if(request.signal.aborted)return;
   if(!Array.isArray(data?.failures)||!Array.isArray(data.uncertain))throw Error('历史状态不完整');
   setCounts({failures:Math.min(data.failures.length,20),uncertain:Math.min(data.uncertain.length,20)});
  }catch{
   if(!request.signal.aborted)setFailed(true);
  }finally{
   if(pending.current===request){pending.current=null;setLoading(false)}
  }
 };
 useEffect(()=>{load();return()=>{pending.current?.abort();pending.current=null}},[]);
 return <section className="crm-panel crm-push-history">
  <div className="crm-section-heading"><h2>客户提醒</h2><button type="button" disabled={loading} onClick={load}>刷新提醒状态</button></div>
  <p className="crm-note">当前版本仅站内提醒，未开启企业微信消息推送。</p>
  <p className="crm-caption">企微历史记录仅供核对。本批次展示历史失败和待核实记录，最多各 20 条。</p>
  {loading&&<p>正在读取历史状态…</p>}
  {failed&&<p role="alert">历史状态读取失败，请刷新核对。</p>}
  {counts&&<p role="status">
   <span data-alert={counts.failures>0}>历史失败 {counts.failures} 条</span> · <span data-alert={counts.uncertain>0}>待核实 {counts.uncertain} 条</span>
  </p>}
 </section>;
}
