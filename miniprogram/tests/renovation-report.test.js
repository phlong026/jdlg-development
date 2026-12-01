const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('./report-runtime')('typescript');
const pricing = require('../miniprogram/utils/renovation-pricing');
const finalPricing = require('../miniprogram/utils/renovation-final-price');
const utils = path.join(__dirname, '../miniprogram/utils');
const plain = value => JSON.parse(JSON.stringify(value));
const legacyRecord = require('./fixtures/renovation-reference-v1.json');

test('新版仍按六个部位与原六项费用保存，区分待确认范围，历史版本拒绝新分组', () => {
  const h = load();
  const estimate = pricing.estimateRenovation({
    ...pricing.createDefaultRenovationInput(),
    villaScope: { window: 'pending', water: 'labor', calibrationVersion: 2, firstFloorWallTile: 'pending' },
  });
  const record = h.api.writeRenovationReport(estimate, {});
  const report = record.report;
  assert.equal(record.version, 3);
  assert.equal(h.api.readRenovationReport().input.villaScope.water, 'labor');
  assert.deepEqual(plain(report.dynamicNotes), ['待确认：全屋配套外窗', '待确认：首层客餐厅墙面贴砖', '水电仅计工辅（不含可辨认主材）']);
  assert.equal(report.renovation.quantityBasis, 'estimated');
  assert.equal(report.costBreakdown.length, 6);
  assert.equal(report.renovation.spaces.length, 6);
  assert.equal(report.renovation.totalAmount, estimate.totalAmount);
  const entrance = report.renovation.spaces.at(-1).groups.flatMap(group => group.items).find(row => row.id === 'common.openings.entrance_door');
  assert.equal(entrance.unit, '樘');
  assert.equal(entrance.amount, 13750);
  assert.equal(h.validator({ ...report, dynamicNotes: ['私人备注'] }), false);
  assert.equal(h.validator({ ...report, dynamicNotes: [], renovation: { ...report.renovation, pricingVersion: 'renovation-dynamic-v2' } }), false);
});

test('报价存档固定价目版本并披露异地参照，入户门默认为待确认', () => {
  const h = load();
  const quotaId = 'quanzhou-selfbuilt-villa-2026-12-v1';
  const input = { ...pricing.createDefaultRenovationInput(), province: '福建', city: '漳州', quotaId };
  h.api.writeRenovationReport(pricing.estimateRenovation(input), {});
  const record = h.api.readRenovationReport();
  assert.equal(record.input.quotaId, quotaId);
  assert.ok(record.report.dynamicNotes.includes('定额：参照泉州自建别墅'));
  assert.ok(record.report.dynamicNotes.includes('待确认：入户门'));
  const again = pricing.estimateRenovation(record.input, record.selections);
  assert.equal(again.totalAmount, record.report.renovation.totalAmount);
  assert.equal(h.validator(record.report), true);
});

function load() {
  const client = { exports: {}, require: name => name === './renovation-final-price' ? finalPricing : {} };
  vm.runInNewContext(ts.transpileModule(fs.readFileSync(path.join(utils, 'costEstimateShare.ts'), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText, client);
  const storage = new Map([['token', 'owner-token'], ['userInfo', { id: 7, token: 'owner-token' }]]);
  const calls = [];
  const context = { module: { exports: {} }, require(name) {
    if (name === './costEstimateShare') return client.exports;
    if (name === './renovation-final-price') return finalPricing;
    if (name === './renovation-v3') return require('../miniprogram/utils/renovation-v3');
    throw new Error(name);
  }, wx: {
    getStorageSync: key => storage.get(key),
    setStorageSync: (key, value) => storage.set(key, plain(value)),
    showModal: options => calls.push(options),
    navigateTo: options => calls.push(options),
  } };
  vm.runInNewContext(fs.readFileSync(path.join(utils, 'renovation-report.js'), 'utf8'), context);
  return { api: context.module.exports, storage, calls, wx: context.wx, validator: client.exports.isCostEstimateShareResult };
}

test('real pricing output produces the strict v5 snapshot and preserves amounts and quantities', () => {
  const h = load();
  for (const standard of ['economy', 'standard', 'quality']) {
    const estimate = pricing.estimateRenovation({ ...pricing.createDefaultRenovationInput(), standard, width: null });
    const report = h.api.estimateToSnapshot(estimate);
    assert.equal(h.validator(report), true);
    assert.equal(report.renovation.totalAmount, Math.round(estimate.totalAmount * 95) / 100);
    assert.deepEqual(plain(report.renovation.spaces), estimate.spaces);
    assert.equal(report.costBreakdown.reduce((sum, item) => sum + item.amount, 0), estimate.totalAmount);
    assert.equal(report.basicInfo.find(item => item.label === '面宽').value, '未填写');
    estimate.spaces[0].groups[0].items[0].quantity = 999;
    assert.notEqual(report.renovation.spaces[0].groups[0].items[0].quantity, 999);
  }
});

test('zero-count room keeps the complete group snapshot and passes strict item formulas', () => {
  const h = load();
  const input = pricing.createDefaultRenovationInput();
  input.rooms.bedroom = 0;
  const estimate = pricing.estimateRenovation(input);
  const report = h.api.estimateToSnapshot(estimate);
  assert.equal(h.validator(report), true);
  const bedroom = report.renovation.spaces.find(space => space.id === 'bedroom');
  assert.equal(bedroom.groups.length, 4);
  assert.ok(bedroom.groups.flatMap(group => group.items).every(item => item.included === false && item.amount === 0));
});

test('private cache is isolated by the current account and never writes the building cache', () => {
  const h = load(); const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput());
  const selections = { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } };
  const record = h.api.writeRenovationReport(estimate, selections);
  assert.equal(record.userID, 7);
  assert.equal(h.api.readRenovationReport().report.renovation.totalAmount, record.report.renovation.totalAmount);
  assert.equal(h.storage.has('aicostEstimateResult:7'), false);
  selections.excludedItems.push('later-edit');
  assert.deepEqual(plain(h.api.readRenovationReport().selections.excludedItems), []);
  h.storage.set('userInfo', { id: 8, token: 'owner-token' });
  assert.throws(() => h.api.readRenovationReport(), /重新测算/);
  h.storage.set('renovationBudgetResult:8', record);
  assert.throws(() => h.api.readRenovationReport(), /重新测算/);
  h.storage.set('userInfo', { id: 7, token: 'stale-token' });
  assert.equal(h.api.getBudgetAccountId(), 0);
  assert.throws(() => h.api.writeRenovationReport(estimate, selections), /登录/);
});

test('new dynamic reports keep private measurement provenance while old v1 reports retain their frozen prices', () => {
  const h = load();
  h.storage.set('renovationBudgetResult:7', plain(legacyRecord));
  const before = JSON.stringify(h.storage.get('renovationBudgetResult:7'));
  const old = h.api.readRenovationReport();
  assert.equal(old.report.renovation.pricingVersion, 'renovation-reference-v1');
  assert.equal(old.report.renovation.totalAmount, 97814);
  assert.equal(JSON.stringify(h.storage.get('renovationBudgetResult:7')), before);
  const estimate = pricing.estimateRenovation(old.input, old.selections);
  const saved = h.api.writeRenovationReport(estimate, old.selections);
  assert.equal(saved.version, 2);
  assert.equal(saved.report.renovation.pricingVersion, 'renovation-final-v3');
  assert.deepEqual(plain(saved.quantityBasis), plain(estimate.geometrySummary));
  assert.equal('measurement' in saved.report.renovation, false);
  assert.equal('geometrySummary' in saved.report.renovation, false);
  assert.equal(h.validator(saved.report), true);
});

test('new snapshots retain the engineering details of existing public fixtures', () => {
  const h = load();
  const cases = require('./fixtures/renovation-dynamic-v2.json');
  for (const fixture of cases) {
    const estimate = pricing.estimateRenovation(fixture.input, fixture.selections);
    const snapshot = h.api.estimateToSnapshot(estimate);
    assert.equal(h.validator(fixture.report), true);
    assert.deepEqual(plain(snapshot.basicInfo), fixture.report.basicInfo, fixture.name);
    assert.deepEqual(plain(snapshot.renovation.spaces), fixture.report.renovation.spaces, fixture.name);
    assert.deepEqual(Array.from(snapshot.costBreakdown, item => item.amount), fixture.report.costBreakdown.map(item => item.amount));
    assert.equal(h.validator(snapshot), true);
    assert.equal(Buffer.byteLength(JSON.stringify(snapshot)) < 64 * 1024, true);
    if (fixture.name === '实测12㎡') {
      assert.equal(estimate.input.area, 12);
      assert.equal(estimate.engineeringAmount, 10039);
      assert.equal(estimate.totalAmount, 11445);
    }
  }
});

test('public height information follows actual floor or room overrides without exposing raw room dimensions', () => {
  const h = load();
  const input = plain(require('./fixtures/renovation-dynamic-v2.json')[0].input);
  input.measurement.floors[0].height = 4;
  let report = h.api.estimateToSnapshot(pricing.estimateRenovation(input));
  assert.equal(report.basicInfo.find(item => item.label === '层高').value, '4m');
  const second = plain(input.measurement.floors[0]); second.index = 1;
  second.spaces[0].id = '1.bedroom.0'; second.height = 3;
  input.measurement.floors.push(second);
  report = h.api.estimateToSnapshot(pricing.estimateRenovation(input));
  assert.equal(report.basicInfo.find(item => item.label === '层高').value, '分层/空间设置');
  assert.equal('measurement' in report.renovation, false);
});

test('storage failures surface before opening a result and corrupt snapshots are rejected', () => {
  const h = load(); const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput());
  h.wx.setStorageSync = () => { throw new Error('quota'); };
  assert.throws(() => h.api.writeRenovationReport(estimate, {}), /保存/);
  h.storage.set('renovationBudgetResult:7', { version: 1, userID: 7, input: estimate.input, selections: {}, report: { version: 5 } });
  assert.throws(() => h.api.readRenovationReport(), /重新测算/);
});

test('login prompt follows the existing flow', () => {
  const h = load();
  h.api.requestBudgetLogin();
  assert.equal(h.calls[0].content, '登录后可保存本次测算结果');
  h.calls[0].success({ confirm: true });
  assert.equal(h.calls[1].url, '/pages/login/login?from=ai-action');
});

test('装修风格选填，与各项工程量及费用无关', () => {
  const { api } = load();
  const base = pricing.createDefaultRenovationInput();
  const selections = { fees: { management: true, design: true, tax: true } };
  const initial = pricing.estimateRenovation(base, selections);
  for (const style of ['', '奶油风', '意式轻奢', '中古风', '原木风', '法式静奢', '其他：木色']) {
    const estimate = pricing.estimateRenovation({ ...base, style }, selections);
    assert.deepEqual({ ...estimate, input: initial.input }, initial);
    const record = api.writeRenovationReport(estimate, selections);
    assert.equal(record.input.style, style);
    assert.equal(record.report.basicInfo.find(item => item.label === '室内风格').value, style || '未填写');
    assert.equal(api.readRenovationReport().input.style, style);
  }
});


test('新装修报价将全部费用汇总后一次乘 95%，按分存入结果和分享快照', () => {
  const h = load();
  for (const { input, selections, report: historical } of require('./fixtures/renovation-dynamic-v2.json')) {
    const estimate = pricing.estimateRenovation(input, selections);
    const record = h.api.writeRenovationReport(estimate, selections);
    const expectedTotal = Math.round(historical.renovation.totalAmount * 95) / 100;
    assert.equal(record.report.renovation.pricingVersion, 'renovation-final-v3');
    assert.equal(record.report.renovation.totalAmount, expectedTotal);
    assert.equal(record.report.estimatedUnitCost, `${(expectedTotal / estimate.input.area).toFixed(2)}元/㎡`);
    assert.deepEqual(plain(record.report.renovation.spaces), historical.renovation.spaces);
    assert.equal(h.api.readRenovationReport().report.renovation.totalAmount, expectedTotal);
    assert.equal(h.validator(historical), true);
    assert.equal(h.validator(record.report), true);
    assert.equal(h.validator({ ...record.report, estimatedUnitCost: '原价 2,999 元/㎡' }), false);
    assert.equal(h.validator({ ...record.report, estimatedTotalCost: '0.00万元' }), false);
    record.report.renovation.totalAmount = historical.renovation.totalAmount;
    assert.equal(h.validator(record.report), false);
  }
});
