import React, { useEffect, useRef, useState } from 'react';
import { getHomeAgentPolicy, saveHomeAgentPolicy, type HomeAgentChoice, type HomeAgentPolicy } from '../api/ai';

const capabilities = { text: '文字', image_input: '图片输入', pdf_input: 'PDF 输入', function_call: '工具调用' };
const effortLabels: Record<string, string> = { minimal: '最低', low: '低', medium: '中', high: '高', xhigh: '极高', max: '最高', none: '无' };

export default function AgentHomePolicy() {
    const [policy, setPolicy] = useState<HomeAgentPolicy | null>(null);
    const [draft, setDraft] = useState<HomeAgentChoice>({ model_code: '', reasoning_effort: '' });
    const [revision, reload] = useState(0);
    const [error, setError] = useState('');
    const [saved, setSaved] = useState(false);
    const [saving, setSaving] = useState(false);
    const busy = useRef(false);
    const mounted = useRef(false);

    const apply = (next: HomeAgentPolicy) => {
        setPolicy(next);
        setDraft({ model_code: next.model_code, reasoning_effort: next.reasoning_effort });
    };

    useEffect(() => {
        let current = true;
        mounted.current = true;
        setError('');
        getHomeAgentPolicy().then(next => { if (current) apply(next); })
            .catch(err => { if (current) setError(err?.message || '读取设置失败'); });
        return () => { current = false; mounted.current = false; };
    }, [revision]);

    const edit = (next: HomeAgentChoice) => { setDraft(next); setError(''); setSaved(false); };
    const labelFor = (item: HomeAgentPolicy['options'][number]) => item.display_name === item.model_id ?
        item.model_id : `${item.display_name} · ${item.model_id}`;
    const model = policy?.options.find(item => item.model_code === draft.model_code);
    const efforts = model?.reasoning_efforts.filter(Boolean) || [];
    const supported = Object.entries(capabilities).filter(([key]) => model?.capabilities.includes(key)).map(([, label]) => label);
    const valid = !!model && (!draft.reasoning_effort || efforts.includes(draft.reasoning_effort));
    const changed = !!policy && (draft.model_code !== policy.model_code || draft.reasoning_effort !== policy.reasoning_effort);
    const save = async () => {
        if (!valid || !changed || busy.current) return;
        busy.current = true;
        setSaving(true); setError(''); setSaved(false);
        try {
            const next = await saveHomeAgentPolicy(draft);
            if (mounted.current) {
                apply(next);
                if (next.model_code === draft.model_code && next.reasoning_effort === draft.reasoning_effort) setSaved(true);
                else setError('当前设置已变化，已显示服务器的最新配置');
            }
        } catch (err) {
            if (mounted.current) setError(err instanceof Error ? err.message : '保存失败，请核对设置');
        } finally {
            busy.current = false;
            if (mounted.current) setSaving(false);
        }
    };

    return <section className="section-card aip-card" aria-label="首页 AI 助手">
        <div className="aip-card-head"><h3>首页 AI 助手</h3><span className="aip-card-sub">仅对新任务生效</span></div>
        {!policy && !error && <p role="status">正在读取设置…</p>}
        {error && <p role="alert">{error} <button type="button" className="aip-link" disabled={saving}
            onClick={() => { setPolicy(null); setError(''); reload(value => value + 1); }}>重新读取</button></p>}
        {policy && !policy.options.length && <p>没有可用的助手模型，请先核对模型目录与供应商配置。</p>}
        {policy && policy.options.length > 0 && <div className="aip-settings-row">
            <label htmlFor="agent-home-model">模型型号
                <select id="agent-home-model" value={draft.model_code} disabled={saving}
                    onChange={e => edit({ model_code: e.target.value, reasoning_effort: '' })}>
                    {!model && <option value={draft.model_code} disabled>{draft.model_code ? '原型号不可用，请重选' : '请选择型号'}</option>}
                    {policy.options.map(item => {
                        const label = labelFor(item);
                        const duplicate = policy.options.some(other => other.model_code !== item.model_code && labelFor(other) === label);
                        return <option key={item.model_code} value={item.model_code}>{duplicate ? `${label}（${item.model_code}）` : label}</option>;
                    })}
                </select>
            </label>
            <label htmlFor="agent-home-effort">思考等级
                <select id="agent-home-effort" value={draft.reasoning_effort} disabled={saving || !model || (!efforts.length && !draft.reasoning_effort)}
                    onChange={e => edit({ ...draft, reasoning_effort: e.target.value })}>
                    <option value="">模型默认</option>
                    {draft.reasoning_effort && !efforts.includes(draft.reasoning_effort) &&
                        <option value={draft.reasoning_effort} disabled>原等级不可用，请重选</option>}
                    {efforts.map(value => <option key={value} value={value}>{effortLabels[value] || value}</option>)}
                </select>
            </label>
            {model && <small className="aip-dim">支持：{supported.join('、') || '未声明'}{!efforts.length && '；未配置可调等级，使用模型默认'}</small>}
            <button type="button" className="aip-btn primary" onClick={save} disabled={!valid || !changed || saving}>
                {saving ? '保存中…' : '保存设置'}
            </button>
            {saved && <span role="status">设置已保存</span>}
        </div>}
    </section>;
}
