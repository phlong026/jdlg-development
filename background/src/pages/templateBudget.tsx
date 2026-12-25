import React, { useEffect, useRef, useState } from 'react';
import {
    getBudgetConfig, getTemplateDetail, updateBudgetConfig,
    type BudgetConfig, type BudgetMaster, type BudgetCommand, type BudgetSnapshot,
} from '../api/templates';
import './templateBudget.scss';

type TemplateRow = { id: string; name: string; status: string; publishScope?: string; thumbnail?: string; previewUrl?: string };
interface Props {
    templates: TemplateRow[];
    pagination: React.ReactNode;
    filters: React.ReactNode;
    loading: boolean;
    listError: string;
    reloadTemplates: () => void;
    onClose: () => void;
}

const rateGroups = {
    地下室: { 半地下室: 850, 全地下室: 1700 },
    屋顶: { 平屋顶: 105, 组合屋顶: 145, 坡屋顶: 185, 燕尾脊: 185 * (1.15 / 1.05) },
    外墙: { 涂料外墙: 430, 真石漆: 430, 陶瓷砖外墙: 450, 石材外墙: 750, '铝板/金属外立面': 750 },
    门窗: { 经济型: 530, 标准型: 680, 品质型: 1000 },
};
const defaults = Object.assign({}, ...Object.values(rateGroups)) as Record<string, number>;
const tabs = ['预算母版', '批量关联', '统一调价', '版本记录'] as const;
const bindingPageSize = 100;
const currency = (n: number) => n.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + ' 元';
const validAmount = (n: number, max = 100000) => Number.isFinite(n) && n > 0 && n <= max && Number(n.toFixed(2)) === n;
const catalog = (m: BudgetMaster) => m.catalogPrice !== undefined;
const canBind = (t: TemplateRow) => t.status === 'published' && t.publishScope === 'square';
const masterOptions = [
    ['basementType', '地下室', ['无地下室', ...Object.keys(rateGroups.地下室)]],
    ['roofType', '屋顶形式', Object.keys(rateGroups.屋顶)],
    ['facadeStyle', '外墙主材', Object.keys(rateGroups.外墙)],
    ['windowStandard', '门窗档次', Object.keys(rateGroups.门窗)],
] as const;

// 与小程序快速预算保持相同的分项取整顺序。图册价格独立于主要工程试算。
function amount(m: BudgetMaster, rates: BudgetConfig['rates']) {
    if (catalog(m)) return m.catalogPrice!;
    const unit = (key: string) => rates[key] ?? defaults[key];
    const a = m.buildingArea;
    const items = [a * 735, a * unit(m.roofType), a * .25 * unit(m.windowStandard), a * unit(m.facadeStyle), a * 100];
    if (m.basementType !== '无地下室') items.push(m.footprintArea * unit(m.basementType));
    return items.reduce((sum, item) => sum + Math.round(Math.round(item) * 94.5), 0) / 100;
}

function invalid(config: BudgetConfig): string {
    if (config.masters.length > 500 || Object.keys(config.bindings).length > 10000)
        return '最多支持 500 份母版和 10000 套模板，请减少后再保存。';
    for (const m of config.masters) {
        if (!m.name.trim() || m.name.length > 80) return '母版名称需要填写 1 至 80 个字。';
        if (!validAmount(m.footprintArea) || !validAmount(m.buildingArea) || m.buildingArea < m.footprintArea)
            return '面积需大于零且不超过 100000 ㎡，最多两位小数。地上计价建面不能小于建筑占地。';
        if (!Number.isInteger(m.floorCount) || m.floorCount < 1 || m.floorCount > 20) return '地上层数需为 1 至 20 的整数。';
        if (catalog(m) && !validAmount(m.catalogPrice!, 1e9)) return '请核对图册精装交付价，金额需大于零且不超过 10 亿元，最多两位小数。';
        if (masterOptions.some(([key, , options]) => !options.includes(m[key]))) return '请检查母版的工程选项。';
    }
    if (Object.values(config.rates).some(n => !validAmount(n))) return '单价需大于零且不超过 100000 元，最多两位小数。';
    const singleUse = new Set(config.masters.filter(catalog).map(m => m.id));
    const seen = new Set<string>();
    for (const id of Object.values(config.bindings)) {
        if (singleUse.has(id) && seen.has(id)) return '图册母版只能关联一套作品，请先撤销多余的关联。';
        seen.add(id);
    }
    return '';
}

function checkSnapshot(data: BudgetSnapshot) {
    const valid = (c: BudgetConfig) => {
        if (!Array.isArray(c?.masters) || !c.masters.every(m => typeof m?.id === 'string' && m.id && typeof m.name === 'string')) return false;
        const ids = new Set(c.masters.map(m => m.id));
        return ids.size === c.masters.length &&
            !!c.bindings && typeof c.bindings === 'object' && !Array.isArray(c.bindings) &&
            Object.values(c.bindings).every(target => ids.has(target)) &&
            !!c.rates && typeof c.rates === 'object' && !Array.isArray(c.rates) &&
            Object.keys(c.rates).every(key => Object.prototype.hasOwnProperty.call(defaults, key)) && !invalid(c);
    };
    if (!Number.isSafeInteger(data?.revision) || data.revision < 0 || !Number.isSafeInteger(data.published_version) || data.published_version < 0 ||
        !Array.isArray(data.history) || !data.history.every(item => Number.isSafeInteger(item?.version) && typeof item.created_at === 'string') ||
        !valid(data.published) || (data.draft !== null && !valid(data.draft)))
        throw Error('返回的预算配置不完整，请重新加载。');
}

function impacts(previous: BudgetConfig, next: BudgetConfig) {
    const signatures = (config: BudgetConfig) => new Map(config.masters.map(m => [m.id, JSON.stringify([m, amount(m, config.rates)])]));
    const before = signatures(previous), after = signatures(next);
    const ids = new Set([...Object.keys(previous.bindings), ...Object.keys(next.bindings)]);
    return Array.from(ids).filter(id => before.get(previous.bindings[id]) !== after.get(next.bindings[id]));
}

const TemplateBudget: React.FC<Props> = ({ templates, pagination, filters, loading, listError, reloadTemplates, onClose }) => {
    const [tab, setTab] = useState<typeof tabs[number]>('预算母版');
    const [record, setRecord] = useState<BudgetSnapshot | null>(null);
    const [local, setLocal] = useState<BudgetConfig | null>(null);
    const [masterId, setMasterId] = useState('');
    const [bindingPage, setBindingPage] = useState(1);
    const [checked, setChecked] = useState<string[]>([]);
    const [lookupId, setLookupId] = useState('');
    const [found, setFound] = useState<TemplateRow | null>(null);
    const [searching, setSearching] = useState(false);
    const [lookupError, setLookupError] = useState('');
    const [busy, setBusy] = useState(false);
    const [conflict, setConflict] = useState(false);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    const request = useRef(0);
    const writing = useRef(false);
    const alive = useRef(true);
    const dirty = !!local && !!record && JSON.stringify(local) !== JSON.stringify(record.draft || record.published);
    const discard = () => !dirty || window.confirm('有尚未保存的修改，确定放弃这些修改吗？');

    function load(data: BudgetSnapshot) {
        checkSnapshot(data);
        const config = data.draft || data.published;
        setRecord(data);
        setLocal(config);
        setMasterId(id => config.masters.find(m => m.id === id)?.id || config.masters[0]?.id || '');
        setBindingPage(1);
        setChecked([]);
        setConflict(false);
    }
    async function refresh() {
        if (writing.current || !discard()) return;
        const id = ++request.current;
        setBusy(true); setError(''); setNotice('');
        try {
            const data = await getBudgetConfig();
            if (id === request.current) load(data);
        } catch (e: any) {
            if (id === request.current) setError(e.message || '无法读取预算配置，请重试。');
        } finally {
            if (id === request.current) setBusy(false);
        }
    }
    useEffect(() => {
        alive.current = true;
        void refresh();
        return () => { alive.current = false; request.current++; };
    }, []);

    if (!record || !local) return <section className="section-card template-budget">
        <div className="budget-bar"><h4>预算配置</h4><button className="btn-secondary" onClick={onClose}>返回模板列表</button></div>
        {error ? <p role="alert">{error} <button className="btn-secondary" onClick={refresh}>重新加载</button></p> : <p role="status">正在读取预算配置…</p>}
    </section>;

    const master = local.masters.find(m => m.id === masterId);
    const affected = impacts(record.published, local);
    const ratesChanged = Object.keys(defaults).some(key => (local.rates[key] ?? defaults[key]) !== (record.published.rates[key] ?? defaults[key]));
    const rateNotice = ratesChanged ? `调价影响 ${Object.keys(local.bindings).length} 套关联作品的客户试算，图册价不变。` : '';
    const bound = Object.keys(local.bindings).filter(id => local.bindings[id] === masterId);
    const bindingPages = Math.ceil(bound.length / bindingPageSize);
    const currentPage = Math.min(bindingPage, bindingPages);
    const problem = invalid(local);
    const blocked = busy || conflict;
    const multiCatalog = master && catalog(master) && new Set([...bound, ...checked]).size > 1;
    const eligible = templates.filter(canBind);
    const unavailable = loading || !!listError || searching;

    async function findTemplate() {
        if (searching) return;
        const value = lookupId.trim();
        const id = value.startsWith('#') ? value.slice(1) : value;
        setFound(null);
        if (!Number.isSafeInteger(Number(id)) || Number(id) <= 0 || String(Number(id)) !== id) {
            setLookupError('模板编号需为正整数。');
            return;
        }
        setSearching(true); setLookupError('');
        try {
            const result = await getTemplateDetail(id, AbortSignal.timeout(15000));
            if (!alive.current) return;
            if (String(result?.id) !== id) throw Error('返回的作品与所查编号不一致，请核对。');
            setFound({ id, name: result.name, thumbnail: result.thumbnail, previewUrl: result.preview_url,
                status: result.status, publishScope: result.publish_scope });
        } catch (e: any) {
            if (alive.current) setLookupError(e.message || '无法查找作品，请重试。');
        } finally {
            if (alive.current) setSearching(false);
        }
    }

    function patch(fields: Partial<BudgetConfig>) {
        setLocal({ ...local!, ...fields });
        setError(''); setNotice('');
    }
    function updateMaster(fields: Partial<BudgetMaster>) {
        patch({ masters: local!.masters.map(m => m.id === masterId ? { ...m, ...fields } : m) });
    }
    function addMaster() {
        const id = 'M' + Date.now();
        patch({ masters: [...local!.masters, {
            id, name: '新中式三层 · 坡屋顶', footprintArea: 142, buildingArea: 380, floorCount: 3,
            basementType: '全地下室', roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型',
        }] });
        setMasterId(id);
    }
    function removeMaster() {
        if (bound.length || !window.confirm('删除这份母版？')) return;
        const masters = local!.masters.filter(m => m.id !== masterId);
        patch({ masters }); setMasterId(masters[0]?.id || '');
    }
    function associate(ids: string[], target?: string) {
        const bindings = { ...local!.bindings };
        if (target && (multiCatalog || !master || unavailable)) return;
        const replacing = ids.filter(id => bindings[id] && bindings[id] !== target);
        if (replacing.length && !window.confirm(`确认${target ? '更换' : '撤销'} ${replacing.length} 套模板的关联？发布后生效。`)) return;
        for (const id of ids) {
            if (target) bindings[id] = target;
            else delete bindings[id];
        }
        patch({ bindings }); setChecked([]);
        setNotice(`已${target ? '关联' : '撤销关联'} ${ids.length} 套，待保存。`);
    }
    async function write(command: BudgetCommand) {
        if (blocked || writing.current || !alive.current) return;
        if (command.action === 'publish' && (dirty || !record!.draft || problem ||
            !window.confirm(`发布后将更新 ${affected.length} 套作品的默认配置。${rateNotice}历史咨询保留原价。确认发布？`))) return;
        if (command.action === 'rollback' && (dirty || !window.confirm(`按 v${command.version} 重新发布并清空草稿？历史咨询保留原价。`))) return;
        writing.current = true;
        setBusy(true); setError(''); setNotice('');
        try {
            const next = await updateBudgetConfig(command);
            if (!alive.current) return;
            load(next);
            setNotice(command.action === 'save' ? '广场价格未变。' : '广场已更新，历史咨询保留原价。');
        } catch (e: any) {
            if (!alive.current) return;
            const uncertain = !e.status || e.status === 409 || e.status >= 500;
            setConflict(uncertain);
            setError((e.message || '预算操作失败。') + (uncertain ? ' 请重新加载并核对版本后再操作。' : ''));
        } finally {
            writing.current = false;
            if (alive.current) setBusy(false);
        }
    }


    function templateOption(t: TemplateRow) {
        const assigned = local!.masters.find(m => m.id === local!.bindings[t.id]);
        return <label key={t.id}>
            <input type="checkbox" aria-label={`选择模板 ${t.id}`} disabled={!canBind(t)} checked={checked.includes(t.id)}
                onChange={e => setChecked(e.target.checked ? [...checked, t.id] : checked.filter(id => id !== t.id))} />
            {(t.thumbnail || t.previewUrl) && <img alt="" loading="lazy" src={t.thumbnail || t.previewUrl} />}
            <span>#{t.id} {t.name}<small>{!canBind(t) ? '未在广场发布' : assigned ? assigned.name : '未关联'}</small></span>
        </label>;
    }

    function numeric(label: string, value: number | undefined, set: (value: string) => void, unit: string, placeholder = '') {
        return <label key={label}>{label}（{unit}）
            <input aria-label={label} type="number" min="0" step={unit === '层' ? 1 : .01}
                placeholder={placeholder} value={value ?? ''} onChange={e => set(e.target.value)} />
        </label>;
    }

    return <section className="section-card template-budget" aria-label="预算配置">
        <div className="budget-bar">
            <h4>预算配置</h4>
            <span>{record.published_version ? `已发布 v${record.published_version}` : '尚未发布'}{dirty ? ' · 未保存' : record.draft ? ' · 草稿已保存' : ''}</span>
            <button className="btn-secondary" disabled={busy} onClick={() => { if (discard()) onClose(); }}>返回模板列表</button>
        </div>
        <div className="budget-nav">
            {tabs.map(name => <button key={name} aria-pressed={tab === name} onClick={() => setTab(name)}>{name}</button>)}
        </div>
        <fieldset disabled={blocked}>
            {(tab === '预算母版' || tab === '批量关联') && <div className="budget-choose">
                <label>当前母版
                    <select aria-label="当前母版" value={masterId} onChange={e => { setMasterId(e.target.value); setBindingPage(1); }} disabled={!master}>
                        {!master && <option value="">暂无母版</option>}
                        {local.masters.map((m, i) => <option value={m.id} key={m.id}>{i + 1}. {m.name || '未命名'}{catalog(m) ? ' · 图册' : ''}</option>)}
                    </select>
                </label>
                {tab === '预算母版' && <button className="btn-secondary" disabled={local.masters.length >= 500} onClick={addMaster}>新建母版</button>}
                {master && <span>关联 {bound.length} 套</span>}
            </div>}
            {tab === '预算母版' && master && <>
                <div className="budget-fields">
                    <label>母版名称<input aria-label="母版名称" maxLength={80} value={master.name} onChange={e => updateMaster({ name: e.target.value })} /></label>
                    <label>价格口径<select aria-label="价格口径" value={catalog(master) ? 'catalog' : 'estimate'} onChange={e => updateMaster({ catalogPrice: e.target.value === 'catalog' ? 0 : undefined })}>
                        <option value="estimate">主要工程参考价</option><option value="catalog">图册精装交付价</option>
                    </select></label>
                    {catalog(master) && numeric('图册精装交付价', master.catalogPrice || undefined, v => updateMaster({ catalogPrice: Number(v) }), '元', '按原图册录入')}
                </div>
                <p>{catalog(master) ? '核对图册范围和有效期。下方参数仅用于客户试算。' : '框架结构 · 桩基待核 · 不含装修和庭院'}</p>
                <div className="budget-fields">
                    {numeric('建筑占地', master.footprintArea || undefined, v => updateMaster({ footprintArea: Number(v) }), '㎡')}
                    {numeric('地上计价建面', master.buildingArea || undefined, v => updateMaster({ buildingArea: Number(v) }), '㎡')}
                    {numeric('地上层数', master.floorCount || undefined, v => updateMaster({ floorCount: Number(v) }), '层')}
                    {masterOptions.map(([key, label, options]) => <label key={key}>{label}
                        <select aria-label={label} value={master[key]} onChange={e => updateMaster({ [key]: e.target.value })}>
                            {options.map(o => <option key={o}>{o}</option>)}
                        </select>
                    </label>)}
                </div>
                <div className="budget-bar">
                    <strong>{catalog(master) ? '图册精装交付价' : '主要工程试算'}　{problem ? '待核对' : currency(amount(master, local.rates))}</strong>
                    <button className="btn-secondary" onClick={removeMaster} disabled={!!bound.length} title={bound.length ? '请先撤销关联' : ''}>删除母版</button>
                </div>
                {bound.length > 0 && <details><summary>已关联模板</summary>
                    <div className="budget-ids">{bound.slice((currentPage - 1) * bindingPageSize, currentPage * bindingPageSize).map(id =>
                        <button key={id} onClick={() => associate([id])}>撤销 #{id}</button>
                    )}</div>
                    {bindingPages > 1 && <nav className="template-pagination" aria-label="关联分页">
                        <button className="btn-secondary" disabled={currentPage <= 1} onClick={() => setBindingPage(currentPage - 1)}>上一页关联</button>
                        <span>第 {currentPage} / {bindingPages} 页</span>
                        <button className="btn-secondary" disabled={currentPage >= bindingPages} onClick={() => setBindingPage(currentPage + 1)}>下一页关联</button>
                    </nav>}
                </details>}
            </>}
            {tab === '批量关联' && <>
                {filters}
                <div className="budget-choose">
                    <label>模板编号
                        <input aria-label="模板编号" inputMode="numeric" placeholder="跨页查找" disabled={searching}
                            value={lookupId} onChange={e => { setLookupId(e.target.value); setLookupError(''); setFound(null); }} />
                    </label>
                    <button className="btn-secondary" onClick={findTemplate} disabled={searching || !lookupId.trim()}>{searching ? '查找中…' : '查找作品'}</button>
                </div>
                {lookupError && <p role="alert">{lookupError}</p>}
                {found && <div className="budget-templates">{templateOption(found)}</div>}
                <div className="budget-actions">
                    <button className="btn-secondary" disabled={unavailable || !eligible.length}
                        onClick={() => setChecked([...new Set([...checked, ...eligible.map(t => t.id)])])}>全选本页可关联模板</button>
                    <button className="btn-secondary" disabled={!checked.length} onClick={() => setChecked([])}>清空选择</button>
                    <button className="btn-primary" disabled={!master || unavailable || !checked.length || multiCatalog}
                        onClick={() => associate(checked, masterId)}>关联到当前母版</button>
                    <button className="btn-secondary" disabled={unavailable || !checked.some(id => local.bindings[id])}
                        onClick={() => associate(checked.filter(id => local.bindings[id]))}>撤销关联</button>
                </div>
                <p>已选 {checked.length} 套（跨页保留）</p>
                {checked.length > 0 && <details><summary>所选编号</summary><p>{checked.map(id => '#' + id).join('、')}</p></details>}
                {multiCatalog && <p role="alert">图册母版只能关联一套，请减少选择或先解绑。</p>}
                {listError ? <p role="alert">{listError} <button className="btn-secondary" onClick={reloadTemplates}>重新加载模板</button></p> :
                    loading ? <p>正在读取模板…</p> :
                    !templates.length ? <p>本页没有匹配的模板，请调整筛选或翻页。</p> :
                    <div className="budget-templates">{templates.filter(t => t.id !== found?.id).map(templateOption)}</div>}
                {pagination}
            </>}
            {tab === '统一调价' && <>
                <p>{ratesChanged ? '留空用默认价。' : '留空用默认价，图册价不变。'}</p>
                {Object.entries(rateGroups).map(([name, rates]) => <div className="budget-rates" key={name}>
                    <b>{name}</b>
                    <div className="budget-fields">{Object.entries(rates).map(([key, fallback]) =>
                        numeric(`${key}单价`, local.rates[key], value => {
                            const next = { ...local.rates };
                            if (value === '') delete next[key]; else next[key] = Number(value);
                            patch({ rates: next });
                        }, '元/㎡', '默认 ' + Number(fallback.toFixed(2)))
                    )}</div>
                </div>)}
                <details>
                    <summary>固定单价和计算规则</summary>
                    <p>框架结构 735 元/㎡，水电等 100 元/㎡。地下室另计，门窗按地上建面的 25% 估算。各项取整后按 94.5% 计价。</p>
                </details>
            </>}
            {tab === '版本记录' && <>
                {record.history.some(item => item.version !== record.published_version) && <p>回退将重新发布并清空草稿。</p>}
                {record.history.length === 0 && <p>暂时没有版本记录。</p>}
                {record.history.map(item => <div className="budget-bar" key={item.version}>
                    <b>v{item.version}</b><span>{new Date(item.created_at).toLocaleString('zh-CN')}</span>
                    {item.version === record.published_version ? <span>当前生效</span> :
                        <button className="btn-secondary" disabled={dirty} onClick={() => write({ action: 'rollback', revision: record.revision, version: item.version })}>回退至 v{item.version}</button>}
                </div>)}
            </>}
        </fieldset>
        <div className="budget-summary">
            <div className="budget-bar">
                <b>{(dirty || record.draft) && <>发布影响 · {affected.length} 套作品的默认配置</>}</b>
                <div className="budget-actions">
                    <button className="btn-secondary" disabled={busy} onClick={refresh}>重新加载</button>
                    <button className="btn-secondary" disabled={blocked || !dirty || !!problem} onClick={() => write({ action: 'save', revision: record.revision, config: local })}>保存草稿</button>
                    <button className="btn-primary" disabled={blocked || dirty || !!problem || !record.draft} onClick={() => write({ action: 'publish', revision: record.revision })}>发布草稿</button>
                </div>
            </div>
            {rateNotice && <p>{rateNotice}</p>}
            {problem && <p role="alert">{problem}</p>}
            {error && <p role="alert">{error}</p>}
            {(busy || notice) && <p role="status">{busy ? '处理中…' : notice}</p>}
            {!problem && (dirty || record.draft || tab === '统一调价') && local.masters.length > 0 && <details open={tab === '统一调价'}>
                <summary>{affected.length ? '母版价格与涉及模板' : '母版价格'}</summary>
                {local.masters.map(m => {
                    const old = record.published.masters.find(item => item.id === m.id);
                    return <div key={m.id} className="budget-bar">
                        <span>{m.name} · {catalog(m) ? '图册价' : '参考价'}</span>
                        <span>{old && catalog(old) !== catalog(m) && (catalog(old) ? '原图册价 ' : '原参考价 ')}
                            {(dirty || record.draft) && <>{old ? currency(amount(old, record.published.rates)) : '新增'} → </>}<b>{currency(amount(m, local.rates))}</b></span>
                    </div>;
                })}
                {affected.length > 0 && <p>涉及模板 {affected.map(id => '#' + id).join('、')}</p>}
            </details>}
        </div>
    </section>;
};

export default TemplateBudget;
