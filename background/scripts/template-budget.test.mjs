import test from 'node:test';
import assert from 'node:assert/strict';
import { page, deferred, plain, textOf } from './template-test-harness.mjs';

const master = { id: 'new-chinese', name: '新中式三层', footprintArea: 142, buildingArea: 380, floorCount: 3, basementType: '全地下室', roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型' };
const config = { masters: [master], bindings: { 987: master.id }, rates: {} };
const base = { revision: 8, published_version: 3, published: config, draft: null, history: [{ version: 2, created_at: '2026-12-18' }] };
const row = id => ({ id: String(id), name: '作品' + id, status: 'published', publishScope: 'square' });
async function panel({ snapshot = base, write, read, confirm, detail } = {}) {
  const writes = [];
  const budget = { templates: [row(987), row(963), { ...row(87), status: 'draft' }, { ...row(23), publishScope: 'homepage_only' }], onClose() {} };
  const h = await page({ budget, confirm, api: {
    getBudgetConfig: read || (async () => snapshot),
    ...(detail ? { getTemplateDetail: detail } : {}),
    updateBudgetConfig: async cmd => { writes.push(plain(cmd)); return write ? write(cmd) : { ...snapshot, revision: snapshot.revision + 1, draft: cmd.config }; },
  } });
  const field = label => h.find(node => node.props?.['aria-label'] === label && ['input', 'select'].includes(node.type));
  const change = (label, value) => { const n = field(label); assert.ok(!n.props.disabled); n.props.onChange({ target: { value, checked: !!value } }); h.render(); };
  const click = async label => { const b = h.button(label); assert.ok(!b.props.disabled, label); await b.props.onClick(); await h.flush(); };
  return { h, budget, writes, field, change, click, text: () => textOf(h.render()) };
}

test('模板管理提供预算配置入口，未打开时不读取预算', async () => {
  let reads = 0;
  const h = await page({ api: { getBudgetConfig() { reads++; } } });
  h.button('预算配置').props.onClick(); h.render();
  assert.equal(reads, 0);
  assert.equal(h.find(n => typeof n.props?.onClose === 'function' && n.props?.templates).props.templates.length, 1);
});

test('已发布配置不原地变动，试算与小程序分项取整一致，草稿只携带预算字段', async () => {
  const { change, click, text, writes, h } = await panel();
  assert.ok(text().includes('809,865'));
  change('建筑占地', '150'); change('地上计价建面', '400'); change('门窗档次', '品质型');
  assert.ok(text().includes('883,575'));
  assert.equal(h.button('发布草稿').props.disabled, true);
  await click('保存草稿');
  assert.deepEqual(writes, [{ action: 'save', revision: 8, config: { ...config, masters: [{ ...master, footprintArea: 150, buildingArea: 400, windowStandard: '品质型' }] } }]);
  assert.equal(master.buildingArea, 380);
});

test('允许跨页勾选、撤销关联，禁选草稿与仅首页展示模板', async () => {
  const { h, budget, click, field, change, writes } = await panel();
  await click('批量关联');
  assert.ok(field('选择模板 87').props.disabled);
  assert.ok(field('选择模板 23').props.disabled);
  change('选择模板 987', true); await click('撤销关联');
  change('选择模板 963', true);
  budget.templates = [row(970)]; h.render();
  change('选择模板 970', true); await click('关联到当前母版');
  await click('保存草稿');
  assert.deepEqual(writes[0].config.bindings, { 963: master.id, 970: master.id });
});

test('图册精装价单列，禁止一份图册价批量套用', async () => {
  const { h, click, change, text } = await panel();
  change('价格口径', 'catalog'); change('图册精装交付价', '3960000');
  assert.ok(text().includes('3,960,000'));
  await click('批量关联'); change('选择模板 963', true);
  assert.equal(h.button('关联到当前母版').props.disabled, true);
  assert.ok(text().includes('只能关联一套'));
});

test('调价预览区分受影响模板，校验无效值及恢复默认价', async () => {
  const { click, change, h, text, writes } = await panel();
  await click('统一调价');
  change('标准型单价', '-1'); assert.equal(h.button('保存草稿').props.disabled, true);
  change('标准型单价', '780'); assert.ok(text().includes('818,842.5'));
  change('标准型单价', ''); change('坡屋顶单价', '205');
  await click('保存草稿');
  assert.deepEqual(writes[0].config.rates, { 坡屋顶: 205 });
});

test('发布、回退需要明确确认，且只提交已读取版本和操作', async () => {
  let agreed = false;
  const { click, writes } = await panel({ snapshot: { ...base, draft: { ...config, rates: { 标准型: 730 } } }, confirm: () => agreed,
    write: async () => ({ ...base, revision: 9, published_version: 4 }) });
  await click('发布草稿'); assert.equal(writes.length, 0);
  agreed = true; await click('发布草稿');
  await click('版本记录'); agreed = false; await click('回退至 v2'); assert.equal(writes.length, 1);
  agreed = true; await click('回退至 v2');
  assert.deepEqual(writes, [{ action: 'publish', revision: 8 }, { action: 'rollback', revision: 9, version: 2 }]);
});

test('重复点击只写一次，冲突后不能继续覆盖他人草稿', async () => {
  const pending = deferred();
  const { h, change, writes, text } = await panel({ write: () => pending.promise });
  change('建筑占地', '150');
  const save = h.button('保存草稿').props.onClick;
  const request = save(); save(); assert.equal(writes.length, 1);
  pending.reject(Object.assign(Error('版本冲突'), { status: 409 })); await request; await h.flush();
  assert.ok(text().includes('重新加载'));
  assert.equal(h.button('保存草稿').props.disabled, true);
});

test('接口失败和残缺配置不能被当作空草稿覆盖', async () => {
  for (const read of [async () => { throw Error('读取失败'); }, async () => ({ ...base, published: null })]) {
    const { text, h } = await panel({ read });
    assert.ok(text().includes('重新加载'));
    assert.ok(!h.nodes().some(n => n.type === 'button' && textOf(n) === '保存草稿' && !n.props.disabled));
  }
});

test('按编号直接核对跨页作品，响应编号不符时不能误选', async () => {
  const ids = [];
  const { h, change, click, text, writes } = await panel({ detail: async id => {
    ids.push(id);
    return { id: 188, name: '图册原作', status: 'published', publish_scope: 'square' };
  } });
  await click('批量关联');
  change('模板编号', '0'); await click('查找作品'); assert.equal(ids.length, 0);
  change('模板编号', '189'); await click('查找作品'); assert.ok(text().includes('编号不一致'));
  assert.equal(h.nodes().some(node => node.props?.['aria-label'] === '选择模板 188'), false);
  change('模板编号', '#188'); await click('查找作品'); assert.ok(text().includes('图册原作'));
  change('选择模板 188', true); await click('关联到当前母版'); await click('保存草稿');
  assert.deepEqual(ids, ['189', '188']);
  assert.deepEqual(writes[0].config.bindings, { 987: master.id, 188: master.id });
});

test('首次空配置不会生成示例价，只有明确创建并保存时才有母版', async () => {
  const { click, h, writes, text, change } = await panel({ snapshot: {
    revision: 0, published_version: 0, published: { masters: [], bindings: {}, rates: {} }, draft: null, history: [],
  } });
  assert.equal(writes.length, 0);
  assert.equal(h.button('保存草稿').props.disabled, true);
  await click('新建母版');
  assert.ok(text().includes('809,865'));
  change('地上计价建面', '140'); assert.ok(h.button('保存草稿').props.disabled);
  change('地上计价建面', '380'); await click('保存草稿');
  assert.deepEqual(writes[0].config.bindings, {});
  assert.equal(writes[0].config.masters.length, 1);
  assert.equal(writes[0].action, 'save');
});

test('图册绑定独立于试算单价，按同一价格口径比较影响数量', async () => {
  const book = { ...master, id: 'catalog', name: '原图册', catalogPrice: 3960000 };
  const { click, change, text } = await panel({ snapshot: { ...base, published: {
    masters: [...config.masters, book], bindings: { ...config.bindings, 188: book.id }, rates: {},
  } } });
  await click('统一调价'); change('标准型单价', '720');
  assert.ok(text().includes('发布影响 · 1 套作品'));
  assert.ok(text().includes('3,960,000 元 → 3,960,000 元'));
});

test('一份母版关联大量模板时分批渲染，并能翻到最后一页撤销', async () => {
  const bindings = Object.fromEntries(Array.from({ length: 201 }, (_, i) => [i + 1, master.id]));
  const { h, click, writes } = await panel({ snapshot: { ...base, published: { ...config, bindings } } });
  const visibleCount = () => h.nodes().filter(n => n.type === 'button' && textOf(n).startsWith('撤销 #')).length;
  assert.equal(visibleCount(), 100);
  await click('下一页关联'); await click('下一页关联');
  assert.equal(visibleCount(), 1);
  await click('撤销 #201'); await click('保存草稿');
  assert.equal(Object.keys(writes[0].config.bindings).length, 200);
  assert.equal(writes[0].config.bindings['201'], undefined);
});

test('残缺关联或重复母版编号不能覆盖线上配置', async () => {
  for (const published of [
    { ...config, bindings: { 188: 'unknown' } },
    { ...config, masters: [master, master] },
    { ...config, rates: { '不存在项目': 123 } },
  ]) {
    const { text, h } = await panel({ snapshot: { ...base, published } });
    assert.ok(text().includes('返回的预算配置不完整'));
    assert.ok(!h.nodes().some(n => n.type === 'button' && textOf(n) === '发布草稿'));
  }
});

test('只修改客户可选单价时区分展示价影响与另算我家影响，发布前再次说明', async () => {
  let message = '';
  const { click, change, text } = await panel({ confirm: value => { message = value; return false; } });
  await click('统一调价'); change('品质型单价', '1130');
  assert.ok(text().includes('发布影响 · 0 套作品'));
  assert.ok(text().includes('1 套关联作品的客户试算'));
  await click('保存草稿'); await click('发布草稿');
  assert.ok(message.includes('1 套关联作品的客户试算'));
});

test('预算配置只在批量关联显示模板筛选，离开后恢复列表工具', async () => {
  const h = await page();
  h.button('预算配置').props.onClick(); h.render();
  const mounted = h.find(n => typeof n.props?.onClose === 'function' && n.props?.templates);
  assert.ok(mounted.props.filters);
  assert.doesNotMatch(textOf(h.render()), /模板检索与内容运营|添加模板|搜索本页/);
  mounted.props.onClose(); h.render();
  assert.ok(h.button('添加模板'));
  const panelState = await panel();
  panelState.budget.filters = '测试模板筛选';
  assert.doesNotMatch(panelState.text(), /测试模板筛选/);
  await panelState.click('批量关联');
  assert.match(panelState.text(), /测试模板筛选/);
  await panelState.click('统一调价');
  assert.doesNotMatch(panelState.text(), /测试模板筛选/);
});

test('空闲时隐藏重复操作提示和无变化对比，保留试算边界与改价影响', async () => {
  const { click, text, change, h } = await panel();
  assert.match(text(), /框架结构.*桩基.*装修.*庭院/);
  assert.doesNotMatch(text(), /有变化|当前生效配置|仅发布后更新|保存草稿再发布|→|发布影响/);
  change('地上计价建面', '400');
  assert.ok(text().includes('未保存'));
  assert.ok(text().includes('发布影响 · 1 套作品'));
  assert.ok(text().includes('→'));
  assert.equal(h.button('发布草稿').props.disabled, true);
  await click('统一调价');
  assert.ok(h.nodes().some(n => n.type === 'details' && textOf(n).includes('94.5%') && !n.props.open));
  change('标准型单价', '725');
  assert.match(text(), /1 套.*试算.*图册/);
});
