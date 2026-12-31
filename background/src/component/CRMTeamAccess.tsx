import React, { useEffect, useRef, useState } from 'react';
import { crm } from '../api/wecomCustomers';
import type { WorkbenchOrganization } from '../api/workbenchOrganizations';

type Grant = {
    userId: number; organizationId: number; version: number; enabled: boolean;
    role: 'boss' | 'supervisor' | 'member'; groupId: string; permissions: string[]; expiresAtMs: number;
};
type Preview = {userId:number; name:string; grant:Grant};
const roles = {member:'设计师分组',supervisor:'本组主管',boss:'机构负责人'};
const actions = {approve:'成交与归档审批',remind:'催办',assign:'分配',transfer:'转交',handover:'离职交接'};
const dateValue = (ms:number) => new Date(ms + 28800000).toISOString().slice(0,16);
const formatError = (err:unknown) => err instanceof Error ? err.message : '操作未确认，请重新核对';

export default function CRMTeamAccess({organization}:{organization:WorkbenchOrganization}) {
    const [id, setID] = useState('');
    const [preview, setPreview] = useState<Preview | null>(null);
    const [role,setRole]=useState<Grant['role']>('member');
    const [group,setGroup]=useState('');
    const [permissions,setPermissions]=useState<string[]>([]);
    const [expires,setExpires]=useState('');
    const [busy,setBusy]=useState(false);
    const [notice,setNotice]=useState('');
    const [roster,setRoster]=useState<Preview[]>([]);
    const serial=useRef(0);
    const saving=useRef(false);
    const [revision,refresh]=useState(0);
    useEffect(()=>{
        const controller=new AbortController();
        crm<{items:Preview[]}>('/access/team/organization/'+organization.id,{signal:controller.signal})
            .then(r=>{if(!controller.signal.aborted)setRoster(r.items)})
            .catch(err=>{if(!controller.signal.aborted)setNotice(formatError(err))});
        return ()=>{controller.abort();serial.current++};
    },[organization.id,revision]);
    const inspect = async (value:string) => {
        if(saving.current)return;
        const userId=Number(value);
        if(!Number.isSafeInteger(userId)||userId<=0){setNotice('请输入有效的小程序用户 ID');return}
        const token=++serial.current;
        setID(value);setPreview(null);setNotice('');setBusy(true);
        try{
            const p=await crm<Preview>('/access/team/'+userId);
            if(serial.current!==token)return;
            if(p.userId!==userId)throw new Error('用户身份已变化，请重新核对');
            const g=p.grant;
            if(g.enabled&&g.organizationId!==organization.id)throw new Error('该账号已在其他机构获得授权，请先核实并撤销原授权');
            const same=g.organizationId===organization.id;
            setRole(same?g.role:'member');setGroup(same?g.groupId:'');
            setPermissions(same?(g.permissions||[]).filter(x=>x!=='view'):[]);
            setExpires(dateValue(same&&g.enabled?g.expiresAtMs:Date.parse(organization.expires_at)));
            setPreview(p);
        }catch(err){if(token===serial.current)setNotice(formatError(err))}
        finally{if(token===serial.current)setBusy(false)}
    };
    const submit = async(enabled:boolean) => {
        if(saving.current||!preview||String(preview.userId)!==id.trim())return;
        const expiry=Date.parse(expires+':00+08:00');
        if(enabled&&(role!=='boss'&&!group.trim()||!Number.isFinite(expiry)||expiry<=Date.now())){
            setNotice('请填写有效的小组和未来的授权期限');return;
        }
        if(!window.confirm(organization.name+' · '+(preview.name||id)+'（'+id+'）'+(enabled?' 将设为'+roles[role]+'，确认保存？':' 将失去此项授权，确认撤销？')))return;
        saving.current=true;setBusy(true);
        const token=++serial.current;
        try{
            const body:Grant={userId:preview.userId,organizationId:organization.id,role,groupId:group.trim(),version:preview.grant.version,
                enabled,permissions:role==='member'?[]:['view',...permissions],expiresAtMs:expiry};
            await crm('/access/team',{method:'POST',body});
            if(serial.current===token){setNotice(enabled?'授权已保存，可在小程序重新进入核对。':'已撤销客户管理授权。');refresh(v=>v+1)}
        }catch(err){if(serial.current===token)setNotice(formatError(err))}
        finally{saving.current=false;if(serial.current===token){setBusy(false);setPreview(null)}}
    };
    return <section className="org-card">
        <div className="org-card-title"><div><h2>客户管理权限</h2><p>仅控制本机构的小程序客户视图。设计师分组需要已有工作台成员身份，管理授权不增加设计创作权限。</p></div></div>
        {roster.length>0&&<div className="org-table-wrap"><table className="org-table">
            <thead><tr><th>成员</th><th>身份</th><th>小组</th><th>到期时间（北京时间）</th><th>操作</th></tr></thead>
            <tbody>{roster.map(({userId,name,grant:g})=><tr key={userId}><td>{name||'未设置昵称'} · {userId}</td><td>{roles[g.role]}</td>
                <td>{g.groupId||'未分组'}</td><td>{dateValue(g.expiresAtMs).replace('T',' ')}</td><td><button className="org-link" disabled={busy} onClick={()=>inspect(String(userId))}>核对及调整</button></td></tr>)}</tbody>
        </table></div>}
        <div className="org-actions">
            <label>小程序用户 ID <input inputMode="numeric" disabled={busy} value={id} onChange={e=>{serial.current++;setPreview(null);setID(e.target.value);setNotice('')}}/></label>
            <button className="org-link" disabled={busy} onClick={()=>inspect(id)}>核对账号</button>
        </div>
        {preview&&<fieldset disabled={busy} className="crm-grant-fields">
            <legend>{preview.name||'未设置昵称'} · ID {preview.userId} · {organization.name} · 授权版本 {preview.grant.version}</legend>
            <label>客户管理身份 <select value={role} onChange={e=>{setRole(e.target.value as Grant['role']);setPermissions([])}}>
                <option value="member">设计师分组</option><option value="supervisor">本组主管</option><option value="boss">机构负责人</option>
            </select></label>
            <label>小组名称 <input maxLength={64} value={group} placeholder={role==='boss'?'兼任设计师时可填':'必填'} onChange={e=>setGroup(e.target.value)}/></label>
            <label>截止时间（北京时间） <input type="datetime-local" value={expires} onChange={e=>setExpires(e.target.value)}/></label>
            {role!=='member'&&<div className="org-actions"><span>可查看{role==='boss'?'全机构':'本组'}</span>
            {Object.entries(actions).filter(([k])=>role==='boss'||k!=='handover').map(([k,n])=><label key={k}><input type="checkbox" checked={permissions.includes(k)} onChange={e=>setPermissions(e.target.checked?[...permissions,k]:permissions.filter(x=>x!==k))}/>{n}</label>)}</div>}
            <small>审批须单独授权。分配、催办、转交与离职交接在相应功能上线后生效。</small>
            <div className="org-actions"><button className="org-link" onClick={()=>submit(true)}>保存授权</button>{preview.grant.enabled&&<button className="org-link" onClick={()=>submit(false)}>撤销授权</button>}</div>
        </fieldset>}
        {notice&&<p role="status">{notice}</p>}
        <CRMTeamBackfill key={organization.id} organizationId={organization.id}/>
    </section>;
}

type BatchResult = {
    batchId:string; total:number; confirmed:number; conflict:number; missing:number; rolledBack:number;
    items:{customerId:string;outcome:string;reason:string}[];
};
const outcomes:Record<string,string>={confirmed:'已核实',missing:'缺证据',conflict:'有冲突',rolledBack:'已撤回'};

export function CRMTeamBackfill({organizationId}:{organizationId:number}) {
    const [batch,setBatch]=useState('');
    const [manifest,setManifest]=useState('');
    const [review,setReview]=useState('');
    const [result,setResult]=useState<BatchResult|null>(null);
    const [busy,setBusy]=useState(false);
    const [status,setStatus]=useState('');
    const saving=useRef(false);
    const clear=()=>{setReview('');setResult(null);setStatus('')};
    const batchId=organizationId+'-'+batch.trim();
    const run=async(operation:'dryRun'|'apply'|'rollback')=>{
        if(saving.current)return;
        setStatus('');
        try {
            if(!/^[a-zA-Z0-9_-]+$/.test(batch.trim())||batchId.length>64)throw new Error('批次号请用字母、数字、横线或下划线，含机构前缀最多 64 位');
            let rows:Record<string,unknown>[]|undefined;
            if(operation!=='rollback'){
                const input=JSON.parse(manifest);
                if(!Array.isArray(input)||input.length<1||input.length>200)throw new Error('请提供 1 至 200 行归属清单');
                rows=input.map(row=>{
                    if(!row||typeof row!=='object'||!row.customerId||!row.sourceId||row.organizationId!=null&&row.organizationId!==organizationId)throw new Error('请核对主档、来源和当前机构编号');
                    return {...row,organizationId};
                });
            }
            const key=JSON.stringify({batchId,rows});
            if(operation==='apply'&&key!==review)throw new Error('清单有变化，请重新试跑');
            if(operation!=='dryRun'&&!window.confirm('批次 '+batchId+(operation==='apply'?' 将写入可核实的归属，确认执行？':' 仅撤回未变更的归属，保留原档案和跟进，确认执行？')))return;
            saving.current=true;setBusy(true);clear();
            const r=await crm<BatchResult>('/access/team/backfill',{method:'POST',body:{operation,batchId,rows}});
            if(r.batchId!==batchId||r.total!==r.items.length||r.total!==r.confirmed+r.conflict+r.missing+r.rolledBack)throw new Error('回执未对平，请按批次复核');
            if(operation==='dryRun'&&r.confirmed>0)setReview(key);
            setResult(r);setStatus({dryRun:'试跑完成，尚未写入',apply:'已收到写入回执',rollback:'已收到回退回执'}[operation]);
        }catch(err){setStatus(err instanceof SyntaxError?'归属清单格式错误，请检查 JSON':formatError(err))}
        finally {saving.current=false;setBusy(false)}
    };
    return <details className="crm-grant-fields">
        <summary>历史客户归属核对与回退</summary>
        <p>核对历史单据后粘贴 JSON 数组。每行填写主档 customerId、来源 sourceId、渠道 channel、原机构 historyOrganizationId、当前与原始小组 groupId 和 firstGroupId、当前与原始顾问 ownerUsername 和 originUsername、依据单号 evidence。不要填联系方式或沟通正文。</p>
        <fieldset disabled={busy}>
            <label>核对批次号 <input value={batch} onChange={e=>{setBatch(e.target.value);clear()}}/></label>
            <small>系统自动添加机构前缀 {organizationId}-，同一批次不可用于另一份清单。回退只需填原批次号。</small>
            <label>归属清单 <textarea rows={5} value={manifest} onChange={e=>{setManifest(e.target.value);clear()}}/></label>
            <div className="org-actions">
                <button type="button" className="org-link" onClick={()=>run('dryRun')}>试跑核对</button>
                <button type="button" className="org-link" disabled={!review} onClick={()=>run('apply')}>写入已核实归属</button>
                <button type="button" className="org-link" disabled={!batch.trim()} onClick={()=>run('rollback')}>回退指定批次</button>
            </div>
        </fieldset>
        <p role="status">{busy?'正在核对…':status}</p>
        {result&&<><p>{result.batchId} 共 {result.total} 份，核实 {result.confirmed}，冲突 {result.conflict}，缺证据 {result.missing}，已撤回 {result.rolledBack}</p>
            <ul>{result.items.map(r=><li key={r.customerId}>{r.customerId} · {outcomes[r.outcome]} · {r.reason}</li>)}</ul></>}
    </details>;
}
