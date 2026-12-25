import assert from 'node:assert/strict';
import test from 'node:test';
import { deferred, environment, lead, textOf } from './helpers/crm-harness.mjs';

const source = 'template_budget';
const current = { ...lead, source, session_no: 'latest', demand_summary: '最新需求摘要' };
const snapshot = {
  template_id: 987, title: '新宋式三层乡墅', image_index: 2, image_url: 'https://static.jiadilingguang.com/public/987.jpg',
  question: '我的地块能适配这个外观吗？', version: 4, master_name: '新中式三层', reference_amount: 809865, estimate_amount: 883575,
  input: { footprintArea: 150, buildingArea: 400, floorCount: 3, basementType: '全地下室', roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '品质型', province: '福建省', city: '泉州市' },
};
const submit = (value = snapshot, changes = {}) => ({
  id: 9, lead_id: current.id, user_id: current.user_id, event_type: 'lead_submit', source, session_no: current.session_no,
  demand_summary: current.demand_summary, created_at: '2026-12-20T11:30:00Z', payload: { template_budget: value }, ...changes,
});

async function detail(events, row = current, readConsultations) {
  const env = environment();
  const calls = [];
  env.leadApi.getCustomerLeadList = async params => { calls.push(params); return { list: [row], total: 1 }; };
  env.leadApi.getCustomerLeadDetail = async () => ({ lead: row, events, followups: [] });
  env.leadApi.getCustomerTemplateConsultations = readConsultations;
  const h = await env.mount('customerLeads.tsx');
  await h.button('详情').props.onClick();
  await h.flush();
  return { h, env, calls, images: h.all(n => n.type === 'img') };
}

test('线索来源支持筛选模板看图咨询，详情显示咨询时的图号、问题、地区、预算版本与客户方案', async () => {
  const { h, images, calls, env } = await detail([submit()]);
  const filter = h.find(n => n.type === 'select' && textOf(n).includes('模板看图咨询'));
  filter.props.onChange({ target: { value: source } }); await h.flush();
  assert.equal(calls.at(-1).source, source);
  assert.equal(images.length, 1);
  assert.equal(images[0].props.src, snapshot.image_url);
  assert.equal(images[0].props.referrerPolicy, 'no-referrer');
  for (const expected of ['新宋式三层乡墅', '#987', '第 3 张', snapshot.question, 'v4', snapshot.master_name, '809,865 元', '883,575 元', '150 ㎡', '400 ㎡', '3 层', '全地下室', '坡屋顶', '真石漆', '品质型', '福建省', '泉州市']) {
    assert.ok(h.text().includes(expected), expected);
  }
  assert.ok(!h.text().includes('图册精装交付价'));
  assert.ok(!h.button('记录跟进').props.disabled);
  assert.deepEqual(env.leadWrites, []);
});

test('同线索再次咨询仅使用最后一次提交，图册交付价与主要工程试算独立显示', async () => {
  const book = { ...snapshot, catalog_price: 3960000, template_id: 188, title: '华章系H01', image_index: 0, image_url: 'https://jiadilingguangcos-1393500756.cos.ap-chongqing.myqcloud.com/book.jpg' };
  const { h, images } = await detail([submit(), submit(book, { id: 10 }), submit(snapshot, { id: 11, event_type: 'welcome_shown' })]);
  assert.equal(images.length, 1);
  assert.equal(images[0].props.src, book.image_url);
  for (const value of ['第 1 张', '华章系H01', '图册精装交付价', '3,960,000 元', '883,575 元', '主要工程']) assert.ok(h.text().includes(value), value);
  assert.ok(!h.text().includes(snapshot.title));
});

test('非本次选图或最新提交缺失快照时只保留需求摘要，不能借用上次的图价', async () => {
  for (const [events, row] of [
    [[submit()], { ...current, source: 'other' }],
    [[submit(snapshot, { source: 'home' })]],
    [[submit(snapshot, { user_id: 999 })]],
    [[submit(snapshot, { lead_id: 999 })]],
    [[submit(snapshot, { session_no: 'old' })]],
    [[submit(snapshot, { demand_summary: '上次需求' })]],
    [[submit(), submit(null, { id: 10 })]],
    [[submit({ ...snapshot, image_index: -1 })]],
    [[submit({ ...snapshot, title: {} })]],
  ]) {
    const { h, images } = await detail(events, row);
    assert.equal(images.length, 0);
    assert.ok(h.text().includes(current.demand_summary));
    assert.ok(!h.text().includes('809,865'));
  }
});

test('直接看图咨询不补造价格，非公开域名、异常链接只显示图号', async () => {
  for (const url of ['https://static.jiadilingguang.com.evil.test/1.jpg', 'http://static.jiadilingguang.com/1.jpg', 'https://static.jiadilingguang.com@evil.test/file', 'https://user@static.jiadilingguang.com/file', 'https://static.jiadilingguang.com:8443/file', 'not-a-link']) {
    const { h, images } = await detail([submit({ template_id: 987, title: snapshot.title, image_index: 0, question: snapshot.question, image_url: url })]);
    assert.equal(images.length, 0);
    assert.ok(h.text().includes('第 1 张'));
    assert.ok(h.text().includes(snapshot.question));
    assert.ok(!h.text().includes('参考价'));
    assert.ok(!h.text().includes('0 元'));
  }
});

test('公开图失效时收起破图，继续显示图号与咨询条件', async () => {
  const { h, images } = await detail([submit()]);
  const image = { hidden: false };
  images[0].props.onError({ currentTarget: image });
  assert.equal(image.hidden, true);
  assert.ok(h.text().includes('第 3 张'));
  assert.ok(h.text().includes(snapshot.question));
});

test('意向设计师只作协调参考，记录跟进仍使用当前负责人', async () => {
  const { h, env } = await detail([submit({ ...snapshot, preferred_designer_id: 82, preferred_designer_name: '  纪设计师  ' })],
    { ...current, assigned_to: '顾问小林' });
  assert.ok(h.text().includes('意向设计师 纪设计师（#82） · 待平台协调'));
  h.button('记录跟进').props.onClick(); await h.flush();
  assert.equal(h.field('负责人').props.value, '顾问小林');
  assert.deepEqual(env.leadWrites, []);
});

test('直接看图咨询未指定设计师或资料不完整时默认平台安排，不沿用历史意向', async () => {
  const old = submit({ ...snapshot, preferred_designer_id: 77, preferred_designer_name: '先前设计师' });
  const unpriced = { template_id: 987, title: snapshot.title, image_index: 0, question: snapshot.question, image_url: snapshot.image_url };
  for (const selection of [{}, { preferred_designer_id: 18 }, { preferred_designer_name: '陈设计师' },
    { preferred_designer_id: -1, preferred_designer_name: '陈设计师' }, { preferred_designer_id: 2, preferred_designer_name: '   ' }]) {
    const { h } = await detail([old, submit({ ...unpriced, ...selection }, { id: 10 })]);
    assert.ok(h.text().includes('意向设计师 平台安排'));
    assert.ok(!h.text().includes('待平台协调') && !h.text().includes('先前设计师') && !h.text().includes('陈设计师'));
  }
});

const past = (id, changes = {}) => submit({
  ...snapshot, version: 2, title: '历史作品 ' + id, question: '保留旧方案 ' + id,
  preferred_designer_id: 18, preferred_designer_name: '初次咨询设计师',
  image_url: 'https://api.jiadilingguang.com/public/987.jpg',
}, { id, session_no: 'old', demand_summary: '历史需求 ' + id, ...changes });
const pageOf = (list, next_before_id = 0) => ({ list, next_before_id });
const click = async (h, label) => { await h.button(label).props.onClick(); await h.flush(); };

test('仅点开历次咨询才读取，来源改变后仍可看原图、问题、意向、条件和历史版本，游标翻页可收起', async () => {
  const requests = [];
  const { h, env } = await detail([], { ...current, source: 'home' }, async (id, before) => {
    requests.push([id, before]);
    return before ? pageOf([past(2)]) : pageOf([past(76), past(48)], 48);
  });
  assert.equal(requests.length, 0);
  assert.ok(!h.text().includes('历史作品'));
  await click(h, '查看历次看图咨询');
  assert.deepEqual(requests, [['1', undefined]]);
  for (const text of ['历史作品 76', '历史作品 48', '保留旧方案 48', '初次咨询设计师（#18）', '预算 v2', '883,575 元', '150 ㎡', '福建省', '真石漆', '按历史版本复算', '仅供沟通']) {
    assert.ok(h.text().includes(text), text);
  }
  assert.equal(h.all(n => n.type === 'img' && n.props.src === 'https://api.jiadilingguang.com/public/987.jpg').length, 2);
  assert.ok(h.text().indexOf('历史作品 76') < h.text().indexOf('历史作品 48'));
  await click(h, '加载更早的咨询');
  assert.deepEqual(requests, [['1', undefined], ['1', 48]]);
  assert.ok(h.text().includes('历史作品 76') && h.text().includes('历史作品 2'));
  assert.equal(h.all(n => n.type === 'button' && textOf(n) === '加载更早的咨询').length, 0);
  await click(h, '收起历次看图咨询');
  assert.ok(!h.text().includes('历史作品'));
  assert.ok(!h.button('记录跟进').props.disabled);
  assert.deepEqual(env.leadWrites, []);
});

test('不同线索、用户、来源、事件以及不前进的游标都不能展示为历史咨询', async () => {
  for (const bad of [pageOf([past(5, { user_id: 88 })]), pageOf([past(5, { lead_id: 99 })]),
    pageOf([past(5, { source: 'other' })]), pageOf([past(5, { event_type: 'welcome_shown' })]),
    pageOf([past(5)], 12), pageOf([past(5), past(5)]), pageOf([], 42), {}]) {
    const { h } = await detail([], current, async () => bad);
    await click(h, '查看历次看图咨询');
    assert.ok(!h.text().includes('历史作品') && !h.text().includes('历史需求'));
    assert.ok(h.button('重新读取咨询'));
  }
});

test('加载历史时避免重复点击，读取失败保留前页，再试原游标，缺失快照只显示该条摘要', async () => {
  const first = deferred(), cursors = [];
  const { h } = await detail([submit()], current, async (_, before) => {
    cursors.push(before);
    if (!before) return first.promise;
    if (cursors.length === 2) throw Error('服务暂不可用');
    return pageOf([past(1, { payload: null })]);
  });
  const open = h.button('查看历次看图咨询').props.onClick;
  const loading = open(); open(); assert.deepEqual(cursors, [undefined]);
  first.resolve(pageOf([past(5)], 5)); await loading; await h.flush();
  await click(h, '加载更早的咨询');
  assert.ok(h.text().includes('服务暂不可用') && h.text().includes('历史作品 5'));
  await click(h, '重新读取咨询');
  assert.deepEqual(cursors, [undefined, 5, 5]);
  assert.ok(h.text().includes('历史需求 1') && !h.text().includes('历史作品 1'));
  assert.equal(h.all(n => n.type === 'img' && n.props.src === snapshot.image_url).length, 1);
});

test('收起后重新展开与切换其他客户时，迟到响应不能回填旧咨询', async () => {
  const env = environment();
  const rows = [current, { ...current, id: 7, user_id: 55, name: '第二位客户' }];
  env.leadApi.getCustomerLeadList = async () => ({ list: rows, total: rows.length });
  env.leadApi.getCustomerLeadDetail = async id => ({ lead: rows.find(r => String(r.id) === id), events: [], followups: [] });
  const reads = [];
  env.leadApi.getCustomerTemplateConsultations = () => { const request = deferred(); reads.push(request); return request.promise; };
  const h = await env.mount('customerLeads.tsx');
  const show = async index => { await h.all(n => n.type === 'button' && textOf(n).trim() === '详情')[index].props.onClick(); await h.flush(); };
  await show(0);
  h.button('查看历次看图咨询').props.onClick(); h.render();
  await click(h, '收起历次看图咨询');
  h.button('查看历次看图咨询').props.onClick(); h.render();
  reads[0].resolve(pageOf([past(87)])); await h.flush();
  assert.ok(!h.text().includes('历史作品 87'));
  await show(1);
  h.button('查看历次看图咨询').props.onClick(); h.render();
  reads[2].resolve(pageOf([past(12, { lead_id: 7, user_id: 55 })])); await h.flush();
  reads[1].resolve(pageOf([past(88)])); await h.flush();
  assert.ok(h.text().includes('历史作品 12') && !h.text().includes('历史作品 88'));
});

test('当前选图可显示服务端补全的 API 域图片，疑似同名域名仍只显示图号', async () => {
  const url = 'https://api.jiadilingguang.com/public/987.jpg';
  assert.equal((await detail([submit({ ...snapshot, image_url: url })])).images[0].props.src, url);
  assert.equal((await detail([submit({ ...snapshot, image_url: 'https://api.jiadilingguang.com.invalid/foo.jpg' })])).images.length, 0);
});
