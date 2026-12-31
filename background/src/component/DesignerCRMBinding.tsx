import React, { useEffect, useRef, useState } from 'react';
import { crm } from '../api/wecomCustomers';

interface Profile {
  designerUserId: number;
  nickname: string;
  organizationId: number;
  organizationName: string;
}
interface Binding extends Profile {
  linkVersion: number;
  bindingId: string;
}
interface Props {
  userId: number;
  username: string;
  version: number;
  canBind: boolean;
}

export default function DesignerCRMBinding({ userId, username, version, canBind }: Props) {
  const [binding, setBinding] = useState<Binding | null | undefined>(undefined);
  const [candidate, setCandidate] = useState<Profile | null>(null);
  const [value, setValue] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  const pending = useRef<AbortController | null>(null);
  const path = '/access/designers/' + userId;

  useEffect(() => {
    const controller = new AbortController();
    pending.current = controller;
    setBinding(undefined);
    setError('');
    setValue('');
    setCandidate(null);
    crm<{ binding: Binding | null }>(path, { signal: controller.signal }).then(data => {
      if (!controller.signal.aborted) setBinding(data.binding);
    }).catch(e => {
      if (!controller.signal.aborted) setError(e.message);
    }).finally(() => {
      if (pending.current === controller) pending.current = null;
    });
    return () => {
      pending.current?.abort();
      pending.current = null;
    };
  }, [path, version, revision]);

  async function act(action: 'preview' | 'bind' | 'unbind') {
    if (pending.current || binding === undefined) return;
    if (action !== 'unbind' && (!canBind || binding)) return;
    const profile = binding || candidate;
    if (action === 'preview') {
      if (!Number.isSafeInteger(Number(value)) || Number(value) <= 0 || String(Number(value)) !== value) {
        setError('请输入正整数用户 ID');
        return;
      }
    } else {
      if (!profile || (action === 'unbind' ? !binding : String(profile.designerUserId) !== value)) return;
      const target = profile.organizationName + ' · ' + (profile.nickname || '未设置昵称') + '（ID ' + profile.designerUserId + '）';
      const question = action === 'bind'
        ? '确认将顾问账号 ' + username + ' 绑定至 ' + target + '？该设计师将能查看和跟进本账号负责的客户。'
        : '解除 ' + target + ' 与顾问账号 ' + username + ' 的绑定？设计师将无法再通过该账号管理客户，原档案和跟进记录保留。';
      if (!window.confirm(question)) return;
    }

    const controller = new AbortController();
    pending.current = controller;
    const signal = controller.signal;
    setBusy(true);
    setError('');
    setNotice('');
    setCandidate(null);
    try {
      if (action === 'preview') {
        const result = await crm<Profile>(path + '/preview/' + value, { signal });
        if (signal.aborted) return;
        if (String(result.designerUserId) !== value || !result.organizationId) throw new Error('账号信息不一致，请重新核对');
        setCandidate(result);
      } else if (profile) {
        const body = {
          action, userId, version: binding?.linkVersion ?? version,
          designerUserId: profile.designerUserId, organizationId: profile.organizationId,
          bindingId: binding?.bindingId,
        };
        await crm('/access/designers', { method: 'POST', body, signal });
        if (signal.aborted) return;
        setNotice(action === 'bind' ? '设计师已绑定。' : '设计师绑定已解除，客户归属保持不变。');
        setRevision(n => n + 1);
      }
    } catch (e) {
      if (signal.aborted) return;
      if (action !== 'preview') setBinding(undefined);
      setError(e instanceof Error ? e.message : '暂时无法确认操作结果，请重新读取');
    } finally {
      if (!signal.aborted) {
        pending.current = null;
        setBusy(false);
      }
    }
  }

  const person = binding || candidate;
  return <section className="crm-panel" aria-label="设计师小程序绑定">
    <h2>设计师小程序绑定</h2>
    <p>顾问账号 <strong>{username}</strong> 只可绑定一位设计师。更换设计师需要先解除绑定。重新保存顾问权限后，原绑定失效，需要重新核对。</p>
    {notice && <p className="crm-note" role="status">{notice}</p>}
    {error && <div className="crm-feedback" role="alert">{error} <button type="button" disabled={busy} onClick={() => setRevision(n => n + 1)}>重新读取</button></div>}
    {binding === undefined && !error && <p>正在读取绑定…</p>}
    {binding === null && !canBind && <p>请先保存「仅客户管理」和「顾问」权限，并启用后台及客户访问。</p>}
    {binding && (binding.linkVersion !== version || !canBind) && <p className="crm-note">授权已失效或暂时无法确认。授权版本变化后，请解除原关联并重新核对。</p>}
    {binding === null && canBind && <div className="crm-form">
      <label>设计师小程序用户 ID
        <input type="text" inputMode="numeric" autoComplete="off" value={value} disabled={busy} maxLength={16}
          placeholder="从工作台机构成员列表查看" onChange={e => { setValue(e.target.value.trim()); setCandidate(null); setError(''); setNotice(''); }} />
      </label>
      <button type="button" disabled={!value || busy} onClick={() => act('preview')}>核对设计师</button>
    </div>}
    {person && <>
      <div className="crm-binding-preview" role="status">
        <div><span>顾问账号</span><strong>{username}</strong><span>管理用户 ID {userId}</span></div>
        <div>
          <span>小程序设计师 · {binding ? '已关联' : '待确认'}</span>
          <strong>{person.nickname || '未设置昵称'}（ID {person.designerUserId}）</strong>
          <span>{person.organizationName || '原机构不可用'}（机构 ID {person.organizationId}）</span>
        </div>
      </div>
      <div className="crm-form-footer">
        {binding
          ? <button type="button" disabled={busy} onClick={() => act('unbind')}>解除绑定</button>
          : <button type="button" className="crm-primary" disabled={busy || !canBind} onClick={() => act('bind')}>确认绑定</button>}
      </div>
    </>}
  </section>;
}
