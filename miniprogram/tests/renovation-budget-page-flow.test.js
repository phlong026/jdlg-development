const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const ts = require('./report-runtime')('typescript');
const pricing = require('../miniprogram/utils/renovation-pricing');
const geometry = require('../miniprogram/utils/renovation-geometry');
const costRegions = require('../miniprogram/utils/costRegions');

const root = path.join(__dirname, '../miniprogram/pages/renovationbudget');

function loadPage(name, overrides = {}) {
  let definition;
  const writes = [];
  const navigations = [];
  const toasts = [];
  const reportHelpers = {
    getBudgetAccountId: () => 9,
    requestBudgetLogin: () => {},
    readBuildingPrefill: () => null,
    writeRenovationReport: async (estimate, selections) => {
      writes.push({ estimate, selections });
      return { input: estimate.input, selections, report: { version: 5, quoteType: 'renovation' } };
    },
    readRenovationReport: () => { throw new Error('missing'); },
    estimateToSnapshot: estimate => ({ version: 5, quoteType: 'renovation', renovation: estimate }),
    ...overrides.reportHelpers,
  };
  const code = ts.transpileModule(fs.readFileSync(path.join(root, `${name}.ts`), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText;
  vm.runInNewContext(code, {
    exports: {},
    Page(value) { definition = value; },
    require(request) {
      if (request === '../../utils/renovation-v3') return require('../miniprogram/utils/renovation-v3');
      if (request === '../../utils/renovation-quota') return require('../miniprogram/utils/renovation-quota');
      if (request === '../../utils/renovation-pricing') return pricing;
      if (request === '../../utils/renovation-geometry') return geometry;
      if (request === '../../utils/renovation-report') return reportHelpers;
      if (request === '../../utils/costRegions') return costRegions;
      if (request === './invite-share') return require('../miniprogram/pages/renovationbudget/invite-share');
      if (request === '../../utils/costEstimateShare') return { createCostEstimateShare: async () => ({ report_id: 'public-1' }) };
      if (request === '../../utils/enterpriseWechat') return {
        DEFAULT_CUSTOMER_SERVICE_CORP_ID: 'corp', DEFAULT_CUSTOMER_SERVICE_URL: 'url',
        tryOpenCustomerServiceDirect: async () => true,
      };
      throw new Error(`unexpected import ${request}`);
    },
    wx: {
      showToast(args) { toasts.push(args.title); }, showModal() {},
      navigateTo(args) { navigations.push(args.url); },
      redirectTo(args) { navigations.push(args.url); },
      navigateBack(args = {}) { navigations.push(`back:${args.delta || 1}`); }, getStorageSync() { return 'token'; },
    },
    getCurrentPages: overrides.getCurrentPages || (() => []),
    console,
    setTimeout,
  });
  const page = {
    ...definition,
    data: { ...definition.data },
    setData(values) { Object.assign(this.data, values); },
    selectComponent() { return null; },
  };
  return { page, writes, navigations, toasts, reportHelpers };
}

function loadMeasurementEditor(input) {
  let definition;
  const toasts = [];
  const code = ts.transpileModule(fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-measurement-editor/index.ts'), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText;
  vm.runInNewContext(code, {
    exports: {}, Component(value) { definition = value; },
    require(request) { if (request === '../../utils/renovation-geometry') return geometry; throw new Error(`unexpected import ${request}`); },
    wx: { showToast(args) { toasts.push(args.title); } }, console,
  });
  const events = [];
  const component = {
    ...definition.methods,
    data: { ...definition.data, visible: true, input },
    setData(values) { Object.assign(this.data, values); },
    triggerEvent(name, detail) { events.push({ name, detail }); },
  };
  component.resetDraft();
  return { component, events, toasts };
}

test('装修报价结果联系设计师只进入站内咨询', async () => {
  const h = loadPage('result');
  await h.page.onContactDesigner();
  assert.deepEqual(h.navigations, ['/pages/customerservice/customerservice?source=renovation_budget']);
  assert.equal(h.toasts.length, 0);
});

test('renovation form keeps price fields blank until the user supplies them', () => {
  const { page } = loadPage('index');
  assert.equal(page.data.area, '');
  assert.equal(page.data.width, '');
  assert.equal(page.data.depth, '');
  assert.equal(page.data.houseType, 'new');
  assert.equal(page.data.standard, 'standard');
  assert.equal(page.data.provinceOptions[page.data.regionIndex[0]], '福建');
  assert.equal(page.data.regionOptions[1][page.data.regionIndex[1]], '泉州');
});

test('homepage renovation handoff prefills the editable region and area without requiring a saved report', () => {
  let historyReads = 0;
  const { page } = loadPage('index', { reportHelpers: {
    readBuildingPrefill() { historyReads += 1; return null; },
  } });
  page.onLoad({ source: 'home_quick_estimate', province: '浙江', city: '杭州', area: '128.5' });
  assert.equal(historyReads, 0);
  assert.equal(page.data.province, '浙江');
  assert.equal(page.data.city, '杭州');
  assert.equal(page.data.area, '128.5');
  assert.equal(page.data.floors[0].area, 128.5);
});

test('首页 URL 中编码的省市名和装修面积一同带入', () => {
  const { page } = loadPage('index');
  page.onLoad({ source: 'home_quick_estimate', province: encodeURIComponent('广东'), city: encodeURIComponent('深圳'), area: '500' });
  assert.equal(page.data.province, '广东');
  assert.equal(page.data.city, '深圳');
  assert.equal(page.data.regionOptions[1][page.data.regionIndex[1]], '深圳');
  assert.equal(page.data.area, '500');
  assert.equal(page.data.floorCount, '4');
  assert.equal(page.data.floors[0].area, 125);
  assert.equal(page.data.villaRange.basis, '参照泉州自建别墅');
});

test('邀请和普通装修入口不会从建房历史带入参数', () => {
  let historyReads = 0;
  const { page } = loadPage('index', { reportHelpers: {
    readBuildingPrefill() {
      historyReads += 1;
      return { province: '广东', city: '深圳', area: 500, floorCount: 4, height: 3.6 };
    },
  } });
  page.onLoad();
  assert.equal(historyReads, 0);
  assert.equal(page.data.area, '');
  assert.equal(page.data.floorCount, '1');
});

test('分层设置实时显示合计和差额，主动均分只改变面积', () => {
  const { page } = loadPage('index');
  page.onAreaInput({ detail: { value: '100' } });
  page.onChooseFloorCount({ detail: { value: '1' } });
  page.openFloorDrawer();
  page.onFloorAreaInput({ detail: { value: '30' } });
  page.onFloorHeightInput({ detail: { value: '3.6' } });
  assert.equal(page.data.floorAreaSum, 80);
  assert.equal(page.data.floorAreaDifference, 20);
  page.onDistributeFloorAreas();
  assert.equal(page.data.floorAreaSum, 100);
  assert.equal(page.data.floorAreaDifference, 0);
  assert.equal(page.data.floors[0].height, '3.6');
  page.confirmFloors();
  assert.equal(page.data.floors[0].height, 3.6);
});

test('室内风格可跳过，其他描述与旧风格随报价恢复', async () => {
  const { page, writes } = loadPage('index');
  const choose = value => page.onStyleTap({ currentTarget: { dataset: { value } } });
  assert.equal(page.data.style, '');
  for (const style of ['现代简约', '新中式', '意式轻奢', '中古风', '原木风', '法式静奢', '其他']) {
    assert.ok(page.data.styleOptions.includes(style));
  }
  page.onAreaInput({ detail: { value: '100' } });
  choose('其他');
  page.onCustomStyleInput({ detail: { value: '  柔和棕色、暖木  ' } });
  await page.onGenerateReport();
  const input = writes[0].estimate.input;
  assert.equal(input.style, '其他：柔和棕色、暖木');
  page.applyReportRecord({ input, selections: {} });
  assert.equal(page.data.style, '其他');
  assert.equal(page.data.customStyle, '柔和棕色、暖木');
  choose('其他');
  assert.equal(page.data.style, '');
  page.applyReportRecord({ input: { ...input, style: '轻奢' }, selections: {} });
  assert.equal(page.data.style, '轻奢');
  assert.equal(page.data.customStyle, '');
});

test('blank optional width and depth are recorded as null and do not block generation', async () => {
  const { page, writes } = loadPage('index');
  page.onAreaInput({ detail: { value: '100' } });
  await page.onGenerateReport();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].estimate.input.width, null);
  assert.equal(writes[0].estimate.input.depth, null);
});

test('three floor areas keep the exact entered total by assigning the rounding remainder to the last floor', () => {
  const { page } = loadPage('index');
  page.onChooseFloorCount({ detail: { value: '2' } });
  page.onAreaInput({ detail: { value: '100' } });
  assert.equal(page.data.floors.reduce((sum, floor) => sum + Number(floor.area), 0), 100);
  assert.deepEqual(Array.from(page.data.floors, floor => floor.area), [33.33, 33.33, 33.34]);
});

test('area changes preserve custom floor rooms, heights, and same-id measurement values', () => {
  const { page } = loadPage('index');
  Object.assign(page.data, {
    area: '100', floorCount: '2', rooms: { bedroom: 3, living: 1, kitchen: 1, bathroom: 1, balcony: 0 },
    floors: [
      { index: 0, name: '1层', area: 40, height: 3.2, rooms: { bedroom: 1, living: 1, kitchen: 1, bathroom: 1, balcony: 0 } },
      { index: 1, name: '2层', area: 60, height: null, rooms: { bedroom: 2, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } },
    ],
  });
  const input = page.buildInput(); const target = input.measurement.floors[1].spaces.find(space => space.type === 'bedroom');
  target.doorArea = 1.25; page.data.measurement = input.measurement;
  page.onAreaInput({ detail: { value: '120' } });
  assert.deepEqual(Array.from(page.data.floors, floor => floor.rooms.bedroom), [1, 2]);
  assert.deepEqual(Array.from(page.data.floors, floor => floor.area), [48, 72]);
  assert.equal(page.data.floors[0].height, 3.2);
  assert.equal(page.data.measurement.floors[1].spaces.find(space => space.id === target.id).doorArea, 1.25);
});

test('floor confirmation rejects a zero-area floor even when the overall sum matches', () => {
  const { page, toasts } = loadPage('index');
  page.data.area = '50'; page.data.floorCount = '2'; page.data.floorDrawerVisible = true;
  page.data.floors = [{ index: 0, name: '1层', area: 50, rooms: { bedroom: 1, living: 1, kitchen: 1, bathroom: 1, balcony: 0 } }, { index: 1, name: '2层', area: 0, rooms: { bedroom: 1, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } }];
  page.confirmFloors();
  assert.equal(page.data.floorDrawerVisible, true);
  assert.match(toasts[0], /第2层面积/);
});

test('floor confirmation rejects an empty positive-area floor unless the whole house has zero rooms', () => {
  const first = loadPage('index'); first.page.data.area = '100'; first.page.data.floorCount = '2'; first.page.data.floorDrawerVisible = true;
  first.page.data.floors = [
    { index: 0, area: 50, height: null, rooms: { bedroom: 1, living: 1, kitchen: 1, bathroom: 1, balcony: 0 } },
    { index: 1, area: 50, height: null, rooms: { bedroom: 0, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } },
  ];
  first.page.confirmFloors();
  assert.equal(first.page.data.floorDrawerVisible, true);
  assert.match(first.toasts[0], /第2层.*空间/);
  const commonOnly = loadPage('index'); commonOnly.page.data.area = '100'; commonOnly.page.data.floorCount = '2'; commonOnly.page.data.floorDrawerVisible = true;
  commonOnly.page.data.floors = [0, 1].map(index => ({ index, area: 50, height: null, rooms: { bedroom: 0, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } }));
  commonOnly.page.confirmFloors();
  assert.equal(commonOnly.page.data.floorDrawerVisible, false);
});

test('全屋户型在手填分层后只做汇总', () => {
  const { page } = loadPage('index');
  page.data.manualFloors = true;
  page.data.rooms = { bedroom: 3, living: 1, kitchen: 1, bathroom: 1, balcony: 0 };
  page.data.floors = [{ index: 0, name: '1层', area: 50, rooms: { bedroom: 0, living: 1, kitchen: 1, bathroom: 1, balcony: 0 } }, { index: 1, name: '2层', area: 50, rooms: { bedroom: 3, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } }];
  page.onRoomChange({ currentTarget: { dataset: { field: 'bedroom', delta: '-1' } } });
  assert.equal(page.data.rooms.bedroom, 3);
  assert.equal(page.data.floors[1].rooms.bedroom, 3);
});

test('closing floor settings discards the unconfirmed floor draft', () => {
  const { page } = loadPage('index');
  page.data.area = '100'; page.data.floorCount = '2'; page.data.floors = [{ index: 0, name: '1层', area: 50, rooms: { bedroom: 2, living: 1, kitchen: 1, bathroom: 1, balcony: 0 } }, { index: 1, name: '2层', area: 50, rooms: { bedroom: 1, living: 1, kitchen: 0, bathroom: 1, balcony: 1 } }];
  page.openFloorDrawer();
  page.onFloorAreaInput({ detail: { value: '80' } });
  page.closeFloorDrawer();
  assert.deepEqual(Array.from(page.data.floors, floor => Number(floor.area)), [50, 50]);
});

test('valid form estimates, writes the account report, then opens the private result', async () => {
  const { page, writes, navigations } = loadPage('index');
  page.onAreaInput({ detail: { value: '100' } });
  await page.onGenerateReport();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].estimate.totalAmount > 0, true);
  assert.equal(writes[0].estimate.input.area, 100);
  assert.deepEqual(navigations, ['/pages/renovationbudget/result']);
});

test('form uses the existing login prompt and does not calculate for an anonymous account', async () => {
  let prompted = 0;
  const { page, writes } = loadPage('index', { reportHelpers: {
    getBudgetAccountId: () => 0,
    requestBudgetLogin: () => { prompted += 1; },
  } });
  page.onAreaInput({ detail: { value: '100' } });
  await page.onGenerateReport();
  assert.equal(prompted, 1);
  assert.equal(writes.length, 0);
});

test('private result recalculates item quantity and persists a new private record', async () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput(), {
    excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false },
  });
  const writes = [];
  const record = {
    input: estimate.input,
    selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } },
    report: { version: 5, quoteType: 'renovation', renovation: estimate },
  };
  const loaded = loadPage('result', { reportHelpers: {
    readRenovationReport: () => record,
    writeRenovationReport: async (nextEstimate, selections) => {
      writes.push({ nextEstimate, selections });
      return { ...record, selections, report: { ...record.report, renovation: nextEstimate } };
    },
  } });
  loaded.page.onLoad();
  await loaded.page.applyItemEdit({ id: 'bedroom.ceiling.primer', quantity: 25, included: false });
  assert.equal(writes.length, 1);
  assert.equal(writes[0].selections.quantities['bedroom.ceiling.primer'], 25);
  assert.equal(writes[0].selections.excludedItems.includes('bedroom.ceiling.primer'), true);
});

test('result parameter update keeps optional width and depth blank', async () => {
  const estimate = pricing.estimateRenovation({ ...pricing.createDefaultRenovationInput(), width: null, depth: null }, {
    excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false },
  });
  const writes = [];
  const record = { input: estimate.input, selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const { page } = loadPage('result', { reportHelpers: {
    readRenovationReport: () => record,
    writeRenovationReport: async (nextEstimate, selections) => {
      writes.push(nextEstimate); return { ...record, input: nextEstimate.input, selections, report: { ...record.report, renovation: nextEstimate } };
    },
  } });
  page.onLoad();
  page.onParametersEdit();
  page.data.parameterDraft = { ...page.data.parameterDraft, area: '100', width: '', depth: '', floorCount: '1', height: '3' };
  await page.confirmParameters();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].input.width, null);
  assert.equal(writes[0].input.depth, null);
});

test('result parameter update resizes estimated floors when area and floor count change', async () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput());
  const record = { input: estimate.input, selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const writes = [];
  const { page } = loadPage('result', { reportHelpers: {
    readRenovationReport: () => record,
    writeRenovationReport: async (nextEstimate, selections) => { writes.push(nextEstimate); return { ...record, input: nextEstimate.input, selections, report: { ...record.report, renovation: nextEstimate } }; },
  } });
  page.onLoad(); page.onParametersEdit();
  Object.assign(page.data.parameterDraft, { area: '120', floorCount: '2' });
  await page.confirmParameters();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].input.floors.length, 2);
  assert.equal(writes[0].input.floors.reduce((sum, floor) => sum + floor.area, 0), 120);
  assert.equal(writes[0].input.floors.every(floor => Object.values(floor.rooms).some(Number)), true);
});

test('missing fee selections preserve the approved management and design defaults with tax off', () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput(), {
    excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false },
  });
  const record = { input: estimate.input, selections: { excludedItems: [], quantities: {}, fees: {} }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const { page } = loadPage('result', { reportHelpers: { readRenovationReport: () => record } });
  page.onLoad();
  assert.deepEqual(Array.from(page.data.feeRows, fee => [fee.id, fee.included]), [['management', true], ['design', true], ['tax', false]]);
});

test('building form and renovation report stay in their own quote flows', () => {
  for (const page of ['aicost/aicost', 'renovationbudget/result']) {
    const source = path.join(__dirname, '../miniprogram/pages', page);
    assert.doesNotMatch(fs.readFileSync(source + '.wxml', 'utf8'), /quote-type-switch/);
    assert.doesNotMatch(fs.readFileSync(source + '.json', 'utf8'), /quote-type-switch/);
  }
});

test('returning from result synchronizes edited input and preserves selections on regeneration', async () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput(), { excludedItems: ['bedroom.ceiling.primer'], quantities: { 'bedroom.ceiling.primer': 20 }, fees: { management: true, design: false, tax: false } });
  const record = { input: estimate.input, selections: { excludedItems: ['bedroom.ceiling.primer'], quantities: { 'bedroom.ceiling.primer': 20 }, fees: { management: true, design: false, tax: false } }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const formLoaded = loadPage('index', { reportHelpers: { readRenovationReport: () => record } }); const form = formLoaded.page;
  const result = loadPage('result', { reportHelpers: { readRenovationReport: () => record }, getCurrentPages: () => [form, { route: 'pages/renovationbudget/result' }] });
  form.route = 'pages/renovationbudget/index';
  result.page.onLoad(); result.page.onReturnModify();
  assert.equal(form.data.area, '100');
  assert.equal(form.data.selections.quantities['bedroom.ceiling.primer'], 20);
  assert.equal(form.data.selections.fees.design, false);
  assert.equal(result.navigations[0], 'back:1');
  await form.onGenerateReport();
  assert.equal(formLoaded.writes[0].selections.quantities['bedroom.ceiling.primer'], 20);
  assert.equal(formLoaded.writes[0].selections.fees.design, false);
});

test('explicit cold restore reads the private report while ordinary form load never consumes it', () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput(), { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } });
  const record = { input: estimate.input, selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  let reads = 0;
  const ordinary = loadPage('index', { reportHelpers: { readRenovationReport() { reads += 1; return record; } } }).page;
  ordinary.onLoad(); assert.equal(reads, 0);
  const restored = loadPage('index', { reportHelpers: { readRenovationReport() { reads += 1; return record; } } }).page;
  restored.onLoad({ restore: 'report' });
  assert.equal(reads, 1); assert.equal(restored.data.area, '100');
});

test('result without a form in the stack opens an explicitly restored form', () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput(), { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } });
  const record = { input: estimate.input, selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } }, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const result = loadPage('result', { reportHelpers: { readRenovationReport: () => record }, getCurrentPages: () => [{ route: 'pages/renovationbudget/result' }] });
  result.page.onLoad(); result.page.onReturnModify();
  assert.equal(result.navigations[0], '/pages/renovationbudget/index?restore=report');
});

test('report component preserves a legitimate zero total and readonly suppresses every edit event', () => {
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-report/index.js'), 'utf8');
  assert.match(source, /report:\s*\{\s*type:\s*Object/);
  assert.match(source, /readonly:\s*\{\s*type:\s*Boolean/);
  assert.match(source, /triggerEvent\(['"]itemedit['"]/);
  assert.match(source, /triggerEvent\(['"]feesedit['"]/);
  assert.match(source, /triggerEvent\(['"]parametersedit['"]/);
  let definition;
  vm.runInNewContext(source, { Component(value) { definition = value; }, require: () => require('../miniprogram/utils/renovation-final-price') });
  const events = [];
  const component = {
    ...definition.methods,
    data: { ...definition.data, readonly: true, report: { estimatedTotalCost: 'not-a-number', estimatedUnitCost: '0.00元/㎡', basicInfo: Array.from({ length: 10 }, (_, index) => ({ label: `L${index}`, value: `V${index}` })), costBreakdown: [], renovation: { totalAmount: 0, spaces: [] } } },
    setData(values) { Object.assign(this.data, values); }, triggerEvent(name, detail) { events.push({ name, detail }); },
  };
  component.refresh();
  assert.equal(component.data.totalWan, '0.00');
  assert.equal(component.data.totalAmountText, '¥0');
  assert.equal(component.data.basicInfo.length, 10);
  const markup = fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-report/index.wxml'), 'utf8');
  assert.match(markup, /readonly && basicInfo\.length/);
  assert.match(markup, /房屋信息/);
  component.onItemTap({ currentTarget: { dataset: { item: { id: 'x' } } } }); component.onFeesTap(); component.onParametersTap();
  assert.deepEqual(events, []);
  component.data.readonly = false; component.onItemTap({ currentTarget: { dataset: { item: { id: 'x' } } } }); component.onFeesTap(); component.onParametersTap();
  assert.deepEqual(events.map(event => event.name), ['itemedit', 'feesedit', 'parametersedit']);

  const input = { ...pricing.createDefaultRenovationInput(), houseType: 'old', standard: 'quality' };
  const oldQuality = pricing.estimateRenovation(input, { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } });
  component.data.report = { estimatedUnitCost: '0元/㎡', basicInfo: [], costBreakdown: [], renovation: oldQuality };
  component.refresh();
  const renderedItem = component.data.viewSpaces[0].groups[0].items[0];
  const sourceItem = oldQuality.spaces[0].groups[0].items[0];
  assert.equal(renderedItem.unitPriceText, Number((sourceItem.materialUnitPrice + sourceItem.laborAuxUnitPrice).toFixed(6)));
  assert.match(String(renderedItem.unitPriceText), /^\d+(?:\.\d{1,6})?$/);
});

test('report starts with compact groups and the detail button opens the selected space without recalculating', () => {
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-report/index.js'), 'utf8'), {
    Component(value) { definition = value; },
    require: () => require('../miniprogram/utils/renovation-final-price'),
  });
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput());
  const component = { ...definition.methods, data: { ...definition.data, detailsExpanded: false,
    report: { costBreakdown: [], renovation: estimate }, activeSpace: 2 }, setData(values) { Object.assign(this.data, values); } };
  component.refresh();
  assert.equal(component.data.viewSpaces.flatMap(space => space.groups).some(group => group.expanded), false);
  component.data.detailsExpanded = true;
  definition.properties.detailsExpanded.observer.call(component);
  assert.equal(component.data.activeSpace, 2);
  assert.equal(component.data.viewSpaces[2].groups[0].expanded, true);
  assert.equal(component.data.viewSpaces[0].groups[0].expanded, false);
  const { page } = loadPage('result');
  page.toggleCostDetails(); assert.equal(page.data.showCostDetails, true);
  page.toggleCostDetails(); assert.equal(page.data.showCostDetails, false);
  const markup = fs.readFileSync(path.join(root, 'result.wxml'), 'utf8');
  assert.match(markup, /details-expanded="\{\{showCostDetails\}\}"/);
  assert.match(markup, /custom-back="\{\{true\}\}" bind:back="onReturnModify"/);
});

test('private result native sharing only shares the blank form entry and never publishes its prices', () => {
  const { page } = loadPage('result');
  page.data.record = { report: { estimatedTotalCost: '9.78万元' } };
  const share = page.onShareAppMessage();
  assert.equal(share.path, '/pages/renovationbudget/index');
  assert.match(share.title, /装修报价/);
  assert.match(share.imageUrl, /\/renovationbudget\/assets\/invite-chat\.jpg$/);
  assert.equal(JSON.stringify(share).includes('9.78'), false);
  assert.equal(typeof page.onShareTimeline, 'undefined');
});

test('装修表单分享选择打包的装修邀请图，且不携带表单内容', () => {
  const { page } = loadPage('index');
  page.data.area = '500';
  const chat = page.onShareAppMessage();
  const timeline = page.onShareTimeline();
  assert.equal(chat.path, '/pages/renovationbudget/index');
  assert.equal(timeline.query, '');
  assert.match(chat.title, /装修报价/);
  assert.equal(JSON.stringify(chat).includes('500'), false);
  assert.deepEqual(timeline, page.getTimelineSharePayload());
  for (const [payload, filename] of [[chat, 'invite-chat.jpg'], [timeline, 'invite-timeline.jpg']]) {
    assert.equal(payload.imageUrl, '/pages/renovationbudget/assets/' + filename);
    const asset = fs.readFileSync(path.join(root, 'assets', filename));
    assert.equal(asset.readUInt16BE(0), 0xffd8);
    assert.ok(asset.length < 100 * 1024);
  }
});

test('floor confirmation rejects a room total above the pricing limit before generation', () => {
  const { page } = loadPage('index');
  page.data.area = '100'; page.data.floorCount = '2'; page.data.floorDrawerVisible = true;
  page.data.floors = [0, 1].map(index => ({ index, area: 50, rooms: { bedroom: 30, living: 0, kitchen: 0, bathroom: 0, balcony: 0 } }));
  page.confirmFloors();
  assert.equal(page.data.floorDrawerVisible, true);
  assert.equal(page.data.rooms.bedroom, 3);
});

test('the result standard selector recalculates while preserving selected quantities and fees', async () => {
  const { page, writes } = loadPage('result');
  const input = pricing.createDefaultRenovationInput();
  const selections = { excludedItems: ['bedroom.ceiling.primer'], quantities: { 'bedroom.ceiling.primer': 20 }, fees: { management: true, design: false, tax: false } };
  page.data.record = { input, selections, report: {} };
  await page.onStandardChange({ detail: { value: '2' } });
  assert.equal(writes[0].estimate.input.standard, 'quality');
  assert.equal(writes[0].selections.fees.design, false);
  assert.equal(writes[0].selections.quantities['bedroom.ceiling.primer'], 20);
});

test('multiple floors receive room counts instead of placing every room on the first floor', () => {
  const { page } = loadPage('index');
  page.data.area = '120';
  page.onFloorCountInput({ detail: { value: '3' } });
  assert.equal(page.data.floors.length, 3);
  assert.equal(page.data.floors.every(floor => Object.values(floor.rooms).some(Number)), true);
  assert.equal(page.data.floors.reduce((sum, floor) => sum + floor.rooms.bedroom, 0), page.data.rooms.bedroom);
});

test('500㎡案例先填楼层或先填户型均可生成同一报价', async () => {
  const reports = [];
  for (const floorsFirst of [true, false]) {
    const { page, writes, toasts } = loadPage('index');
    page.onAreaInput({ detail: { value: '500' } });
    const setFloors = () => page.onFloorCountInput({ detail: { value: '4' } });
    if (floorsFirst) setFloors();
    for (const [field, additions] of Object.entries({ bedroom: 5, living: 3, bathroom: 5, balcony: 4 })) {
      for (let index = 0; index < additions; index += 1) {
        page.onRoomChange({ currentTarget: { dataset: { field, delta: 1 } } });
      }
    }
    if (!floorsFirst) setFloors();
    await page.onGenerateReport();
    assert.deepEqual(toasts, []);
    assert.equal(writes.length, 1);
    reports.push(writes[0].estimate);
  }
  assert.deepEqual(reports[0], reports[1]);
});

test('提交保留分层草稿并定位面积差、层数差和无功能楼层', async () => {
  const { page, writes, toasts } = loadPage('index');
  page.onAreaInput({ detail: { value: '500' } });
  page.onFloorCountInput({ detail: { value: '4' } });
  page.data.floors[0].area = 100;
  await page.onGenerateReport();
  assert.match(toasts.at(-1), /475.*差25/);
  assert.equal(page.data.floors[0].area, 100);
  assert.equal(page.data.floorDrawerVisible, true);
  assert.equal(writes.length, 0);
  page.closeFloorDrawer();
  page.data.floors[0].area = 125;
  const fourthFloor = page.data.floors.pop();
  await page.onGenerateReport();
  assert.match(toasts.at(-1), /4层.*3层/);
  assert.equal(writes.length, 0);
  page.closeFloorDrawer();
  page.data.floors.push({ ...fourthFloor, rooms: {} });
  await page.onGenerateReport();
  assert.match(toasts.at(-1), /第4层.*空间/);
  assert.equal(page.data.activeFloor, 3);
  assert.equal(writes.length, 0);
  page.onFloorRoomChange({ currentTarget: { dataset: { field: 'bedroom', delta: 1 } } });
  page.confirmFloors();
  assert.equal(page.data.floorDrawerVisible, false);
  await page.onGenerateReport();
  assert.equal(writes.length, 1);
});

test('手工分层在改总面积或增层时保留已有层的面积、层高和房间', () => {
  const { page } = loadPage('index');
  page.onAreaInput({ detail: { value: '100' } });
  page.openFloorDrawer();
  page.onFloorHeightInput({ detail: { value: '3.6' } });
  page.confirmFloors();
  const firstFloor = JSON.stringify(page.data.floors[0]);
  page.onAreaInput({ detail: { value: '140' } });
  page.onFloorCountInput({ detail: { value: '2' } });
  assert.equal(JSON.stringify(page.data.floors[0]), firstFloor);
  assert.equal(page.data.floors.length, 2);
  assert.equal(page.data.floors[1].area, '');
});

test('measurement editor derives measured area, inherits the whole-house height, and cancel drops its draft', () => {
  const input = pricing.createDefaultRenovationInput();
  const loaded = loadMeasurementEditor(input);
  loaded.component.onModeTap({ currentTarget: { dataset: { mode: 'measured' } } });
  loaded.component.data.draft.floors.forEach(floor => floor.spaces.forEach(space => { space.length = '3'; space.width = '2'; }));
  loaded.component.confirm();
  assert.equal(loaded.events.length, 1);
  assert.equal(loaded.events[0].name, 'confirm');
  assert.equal(loaded.events[0].detail.input.area, 54);
  assert.equal(loaded.events[0].detail.input.measurement.floors[0].spaces[0].height, null);
  assert.equal(loaded.events[0].detail.input.floors[0].height, null);
  loaded.component.cancel();
  assert.equal(loaded.component.data.draft, null);
  assert.equal(loaded.events[1].name, 'cancel');
});

test('报价结果可启用精测，面积更新为实测空间合计', async () => {
  const estimate = pricing.estimateRenovation(pricing.createDefaultRenovationInput());
  const record = { input: estimate.input, selections: {}, report: estimate };
  const { page, writes } = loadPage('result', { reportHelpers: { readRenovationReport: () => record } });
  page.onLoad();
  page.onMeasurementEdit();
  assert.equal(page.data.measurementDrawerVisible, true);
  const loaded = loadMeasurementEditor(page.data.measurementEditorInput);
  loaded.component.onModeTap({ currentTarget: { dataset: { mode: 'measured' } } });
  loaded.component.data.draft.floors.forEach(floor => floor.spaces.forEach(space => { space.length = '2'; space.width = '2'; }));
  loaded.component.confirm();
  await page.onMeasurementConfirm(loaded.events[0]);
  assert.equal(writes[0].estimate.input.area, 36);
  assert.equal(writes[0].estimate.input.measurement.mode, 'measured');
});

test('measurement editor keeps invalid measured values open for correction', () => {
  const loaded = loadMeasurementEditor(pricing.createDefaultRenovationInput());
  loaded.component.onModeTap({ currentTarget: { dataset: { mode: 'measured' } } });
  loaded.component.confirm();
  assert.equal(loaded.events.length, 0);
  assert.ok(loaded.component.data.draft);
  assert.match(loaded.toasts[0], /长度/);
});

test('measurement editor rejects out-of-range dimensions without losing the draft', () => {
  const loaded = loadMeasurementEditor(pricing.createDefaultRenovationInput());
  loaded.component.onModeTap({ currentTarget: { dataset: { mode: 'measured' } } });
  loaded.component.data.draft.floors.forEach(floor => floor.spaces.forEach(space => { space.length = '2'; space.width = '2'; }));
  loaded.component.data.draft.floors[0].spaces[0].length = '1000'; loaded.component.data.draft.floors[0].spaces[0].width = '1000';
  loaded.component.confirm();
  assert.equal(loaded.events.length, 0);
  assert.equal(loaded.component.data.draft.floors[0].spaces[0].length, '1000');
  assert.match(loaded.toasts[0], /(面积|工程量)/);
});

test('form applies measured geometry as read-only total area and keeps it when returning from result', () => {
  const base = pricing.createDefaultRenovationInput();
  const measurement = geometry.createMeasurementDraft(base);
  measurement.mode = 'measured';
  measurement.floors.forEach(floor => floor.spaces.forEach(space => { space.length = 2; space.width = 2; }));
  const resolved = geometry.resolveRenovationGeometry({ ...base, measurement });
  const { page } = loadPage('index');
  const record = { input: resolved.input, selections: { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } } };
  page.applyReportRecord(record);
  page.onAreaInput({ detail: { value: '100' } });
  page.onChooseFloorCount({ detail: { value: '2' } });
  assert.equal(page.data.measurement.mode, 'measured');
  assert.equal(page.data.area, '36');
  assert.equal(page.data.floorCount, '1');
});

test('measurement source text exposes mixed estimates and old results as historical reference', () => {
  const base = pricing.createDefaultRenovationInput(); const measurement = geometry.createMeasurementDraft(base); measurement.mode = 'measured';
  measurement.floors.forEach(floor => floor.spaces.forEach(space => { space.length = 2; space.width = 2; }));
  const resolved = geometry.resolveRenovationGeometry({ ...base, measurement });
  const selections = { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } };
  const estimate = pricing.estimateRenovation(resolved.input, selections);
  const mixedRecord = { input: estimate.input, selections, quantityBasis: estimate.geometrySummary, report: { version: 5, quoteType: 'renovation', renovation: { ...estimate, quantityBasis: 'mixed' } } };
  const mixed = loadPage('result', { reportHelpers: { readRenovationReport: () => mixedRecord } }); mixed.page.onLoad();
  assert.match(mixed.page.data.measurementBasisText, /含估算项/);
  const oldRecord = { input: { ...pricing.createDefaultRenovationInput(), measurement: undefined }, selections, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const old = loadPage('result', { reportHelpers: { readRenovationReport: () => oldRecord } }); old.page.onLoad();
  assert.equal(old.page.data.measurementBasisText, '历史参考报价');
});

test('estimated measurement draft retains same-id values when form structure changes', () => {
  const { page } = loadPage('index');
  page.onAreaInput({ detail: { value: '100' } });
  const input = page.buildInput();
  input.measurement.floors[0].spaces[0].doorArea = 1.5;
  page.data.measurement = input.measurement;
  page.onAreaInput({ detail: { value: '120' } });
  assert.equal(page.data.measurement.floors[0].spaces[0].doorArea, 1.5);
  assert.equal(page.data.measurement.mode, 'estimated');
});

test('floor settings keep an optional raw floor height and measured floor area cannot be edited directly', () => {
  const { page } = loadPage('index');
  page.data.area = '100'; page.data.floors = [{ ...page.data.floors[0], area: 100, height: null }];
  page.openFloorDrawer();
  page.onFloorHeightInput({ detail: { value: '3.6' } });
  page.confirmFloors();
  assert.equal(page.data.floors[0].height, 3.6);
  assert.equal(page.data.measurement.floors[0].height, 3.6);
  page.data.measurement.mode = 'measured';
  page.onFloorAreaInput({ detail: { value: '80' } });
  assert.equal(page.data.floors[0].area, 100);
});

test('changing whole-house height recalculates inherited measured wall quantities without filling room height', async () => {
  const base = pricing.createDefaultRenovationInput();
  const measurement = geometry.createMeasurementDraft(base); measurement.mode = 'measured';
  measurement.floors.forEach(floor => floor.spaces.forEach(space => { space.length = 2; space.width = 2; }));
  const input = geometry.resolveRenovationGeometry({ ...base, measurement }).input;
  const selections = { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } };
  const estimate = pricing.estimateRenovation(input, selections);
  const record = { input, selections, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const writes = [];
  const { page } = loadPage('result', { reportHelpers: {
    readRenovationReport: () => record,
    writeRenovationReport: async (nextEstimate, nextSelections) => { writes.push(nextEstimate); return { ...record, input: nextEstimate.input, selections: nextSelections, report: { ...record.report, renovation: nextEstimate } }; },
  } });
  page.onLoad(); page.onParametersEdit(); page.onParameterInput({ currentTarget: { dataset: { field: 'height' } }, detail: { value: '4' } });
  await page.confirmParameters();
  const findQuantity = current => current.spaces.flatMap(space => space.groups).flatMap(group => group.items).find(item => item.id === 'bedroom.wall.primer').quantity;
  assert.equal(writes.length, 1);
  assert.ok(findQuantity(writes[0]) > findQuantity(estimate));
  assert.equal(writes[0].input.measurement.floors[0].spaces[0].height, null);
});

test('restoring automatic quantity removes only the override and preserves exclusion and fees', async () => {
  const input = pricing.createDefaultRenovationInput();
  const selections = { excludedItems: ['bedroom.ceiling.primer'], quantities: { 'bedroom.ceiling.primer': 20 }, fees: { management: false, design: true, tax: true } };
  const estimate = pricing.estimateRenovation(input, selections);
  const record = { input: estimate.input, selections, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const loaded = loadPage('result', { reportHelpers: {
    readRenovationReport: () => record,
    writeRenovationReport: async (nextEstimate, nextSelections) => ({ ...record, input: nextEstimate.input, selections: nextSelections, report: { ...record.report, renovation: nextEstimate } }),
  } });
  loaded.page.onLoad();
  loaded.page.onItemEdit({ detail: { item: { id: 'bedroom.ceiling.primer', quantity: 20, included: false } } });
  await loaded.page.onRestoreAutoQuantity();
  assert.equal('bedroom.ceiling.primer' in loaded.page.data.record.selections.quantities, false);
  assert.deepEqual(Array.from(loaded.page.data.record.selections.excludedItems), ['bedroom.ceiling.primer']);
  assert.equal(loaded.page.data.record.selections.fees.tax, true);
});

test('failed result saves keep item and measurement drawers open for retry', async () => {
  const input = pricing.createDefaultRenovationInput();
  const selections = { excludedItems: [], quantities: {}, fees: { management: true, design: true, tax: false } };
  const estimate = pricing.estimateRenovation(input, selections);
  const record = { input: estimate.input, selections, report: { version: 5, quoteType: 'renovation', renovation: estimate } };
  const loaded = loadPage('result', { reportHelpers: { readRenovationReport: () => record, writeRenovationReport: async () => { throw new Error('offline'); } } });
  loaded.page.onLoad();
  loaded.page.onItemEdit({ detail: { item: { id: 'bedroom.ceiling.primer', quantity: 20, included: true } } });
  await loaded.page.confirmItemEdit();
  assert.equal(loaded.page.data.itemDrawerVisible, true);
  loaded.page.onMeasurementEdit();
  await loaded.page.onMeasurementConfirm({ detail: { input } });
  assert.equal(loaded.page.data.measurementDrawerVisible, true);
  assert.equal(loaded.toasts.filter(value => value === '保存失败，请重试').length, 2);
});


test('报告只渲染最终价格，空间和附加费用的显示同时按最终报价', () => {
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-report/index.js'), 'utf8'), {
    Component(value) { definition = value; },
    require: () => require('../miniprogram/utils/renovation-final-price'),
  });
  const original = require('./fixtures/renovation-dynamic-v2.json')[0].report;
  const finalTotal = Math.round(original.renovation.totalAmount * 95) / 100;
  const component = { ...definition.methods, data: { ...definition.data, report: {
    ...original, renovation: { ...original.renovation, pricingVersion: 'renovation-final-v3', totalAmount: finalTotal },
  } }, setData(values) { Object.assign(this.data, values); } };
  component.refresh();
  const shown = value => `¥${value.toLocaleString('zh-CN', { maximumFractionDigits: 2 })}`;
  assert.equal(component.data.totalAmountText, shown(finalTotal));
  assert.equal(component.data.viewSpaces[0].amountText, shown(Math.round(original.renovation.spaces[0].amount * 95) / 100));
  assert.equal(component.data.feeRows[0].amountText, shown(Math.round(original.costBreakdown[3].amount * 95) / 100));
  const largeArea = pricing.estimateRenovation({ ...pricing.createDefaultRenovationInput(), standard: 'economy' }, {
    quantities: { 'living.wall.latex': 10000 },
  });
  component.data.report = { renovation: { ...largeArea, pricingVersion: 'renovation-final-v3', totalAmount: Math.round(largeArea.totalAmount * 95) / 100 } };
  component.refresh();
  const paint = component.data.viewSpaces.find(space => space.id === 'living').groups.find(group => group.id === 'wall')
    .items.find(item => item.id === 'living.wall.latex');
  assert.equal(paint.unitPriceText, Number((paint.materialUnitPrice + paint.laborAuxUnitPrice).toFixed(6)));
  assert.ok(Math.abs(paint.unitPriceText * paint.quantity - Number(paint.amountText.replace(/[¥,]/g, ''))) <= 0.5);
  component.data.report = { ...original, renovation: { ...original.renovation, pricingVersion: 'renovation-final-v3', totalAmount: finalTotal } };
  component.refresh();
  const baseItem = original.renovation.spaces[0].groups[0].items[0];
  const viewItem = component.data.viewSpaces[0].groups[0].items[0];
  assert.equal(viewItem.materialUnitPrice, Number((baseItem.materialUnitPrice * 0.95).toFixed(6)));
  assert.equal(Number((viewItem.materialUnitPrice + viewItem.laborAuxUnitPrice).toFixed(6)), viewItem.unitPriceText);
  const { page } = loadPage('result');
  page.setData({ record: { input: pricing.createDefaultRenovationInput(), selections: {} } });
  page.onItemEdit({ detail: { item: viewItem } });
  assert.equal(page.data.editingItem.materialUnitPrice, viewItem.materialUnitPrice);
  assert.equal(page.data.editingItem.laborAuxUnitPrice, viewItem.laborAuxUnitPrice);
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname, '../miniprogram/components/renovation-report/index.wxml'), 'utf8'), /优惠|原价|折扣/);
});

test('面积参考和大额项目复用原表单，房屋风格、标准、计数器和地区都带入预算', () => {
  const { page } = loadPage('index');
  page.onLoad({ source: 'home_quick_estimate', area: '399', province: '浙江', city: '杭州' });
  assert.ok(page.data.villaRange);
  assert.equal(page.data.villaScopeOpen, false);
  page.onStyleTap({ currentTarget: { dataset: { value: '新中式' } } });
  page.onStandardTap({ currentTarget: { dataset: { value: 'quality' } } });
  page.onHouseTypeTap({ currentTarget: { dataset: { value: 'old' } } });
  page.onChooseFloorCount({ detail: { value: '2' } });
  page.onRoomChange({ currentTarget: { dataset: { field: 'bathroom', delta: '1' } } });
  page.onVillaChoice({ currentTarget: { dataset: { field: 'plaster', value: 'yes' } } });
  page.onVillaQuantity({ currentTarget: { dataset: { field: 'plasterArea' } }, detail: { value: '0' } });
  const input = page.buildInput();
  assert.equal(input.style, '新中式'); assert.equal(input.standard, 'quality'); assert.equal(input.houseType, 'old');
  assert.equal(input.city, '杭州'); assert.equal(input.floorCount, 3); assert.equal(input.rooms.bathroom, 4);
  assert.equal(input.villaScope.plaster, 'yes'); assert.equal(Number(input.villaScope.plasterArea), 0);
  for (const field of ['area', 'floors', 'bathrooms', 'designRate', 'managementRate', 'extra']) assert.ok(!(field in input.villaScope));
  const record = { version: 3, input, selections: page.data.selections };
  const restored = loadPage('index').page;
  restored.applyReportRecord(record);
  assert.equal(restored.buildInput().villaScope.plaster, 'yes');
  assert.equal(restored.data.style, '新中式');
  delete input.villaScope;
  delete input.quotaId;
  restored.applyReportRecord({ version: 2, input, selections: page.data.selections });
  assert.equal(restored.data.villaScope, null);
  assert.equal(restored.data.villaRange, null);
  assert.ok(!('villaScope' in restored.buildInput()));
  assert.equal(pricing.estimateRenovation(restored.buildInput()).pricingVersion, 'renovation-dynamic-v2');
});

test('只填面积的标准快估等于同定额默认输入生成的逐项报价，手动户型保持优先', async () => {
  const { page, writes } = loadPage('index');
  page.onLoad({ source: 'home_quick_estimate', area: '399', province: '福建', city: '泉州' });
  const displayed = Number(page.data.villaRange.central.replace(/,/g, ''));
  assert.equal(page.data.floorCount, '3');
  assert.equal(page.data.villaScope.entranceDoor, 'pending');
  assert.match(page.data.villaRange.basis, /泉州自建别墅/);
  await page.onGenerateReport();
  assert.equal(writes[0].estimate.input.quotaId, 'quanzhou-selfbuilt-villa-2026-12-v1');
  assert.equal(writes[0].estimate.totalAmount, displayed);
  assert.equal(writes[0].estimate.spaces.length, 6);
  page.onFloorCountInput({ detail: { value: '2' } });
  page.onAreaInput({ detail: { value: '530' } });
  assert.equal(page.data.floorCount, '2');
});

test('新报价带入首层客餐厅墙砖范围和实量，恢复此前报价时保留原定额', () => {
  const { page } = loadPage('index');
  page.onAreaInput({ detail: { value: '399' } });
  assert.equal(page.data.villaScope.calibrationVersion, 2);
  assert.equal(page.data.villaScope.firstFloorWallTile, 'pending');
  page.toggleVillaScope();
  page.onVillaChoice({ currentTarget: { dataset: { field: 'firstFloorWallTile', value: 'yes' } } });
  page.onVillaQuantity({ currentTarget: { dataset: { field: 'firstFloorWallTileArea' } }, detail: { value: '36.5' } });
  const input = page.buildInput();
  assert.equal(input.villaScope.firstFloorWallTileArea, '36.5');
  const { page: restored } = loadPage('index');
  restored.applyReportRecord({ input, selections: { quantities: { 'living.wall.first_floor_tile': 42, 'living.wall.putty': 10 } } });
  assert.equal(restored.buildInput().villaScope.firstFloorWallTile, 'yes');
  assert.equal(restored.buildInput().villaScope.firstFloorWallTileArea, '36.5');
  restored.onVillaQuantity({ currentTarget: { dataset: { field: 'firstFloorWallTileArea' } }, detail: { value: '27' } });
  assert.equal(restored.data.selections.quantities['living.wall.first_floor_tile'], undefined);
  assert.equal(restored.data.selections.quantities['living.wall.putty'], 10);
  delete input.villaScope.calibrationVersion;
  delete input.villaScope.firstFloorWallTile;
  delete input.villaScope.firstFloorWallTileArea;
  delete input.quotaId;
  restored.applyReportRecord({ input, selections: {} });
  assert.equal(restored.buildInput().villaScope.calibrationVersion, undefined);
  assert.equal(restored.buildInput().villaScope.firstFloorWallTile, undefined);
});

test('原生表单保留装修风格、样式与生成报价按钮，仅新增折叠施工范围和面积参考', () => {
  const form = fs.readFileSync(path.join(root, 'index.wxml'), 'utf8');
  for (const handler of ['onHouseTypeTap','onRegionChange','onAreaInput','onChooseFloorCount','openFloorDrawer','onRoomChange','onStyleTap','onStandardTap','onGenerateReport']) assert.ok(form.includes(handler));
  assert.match(form, /生成报价/);
  assert.match(form, /大额施工项目/);
  assert.match(form, /id="v3-central"/);
  assert.doesNotMatch(form, /saveV3|toggleV3Detail|管理及主材服务费率|操作台/);
});

test('生成报价沿用原登录入口并把施工范围、房屋参数和风格一起交给计价', async () => {
  const { page, writes, navigations } = loadPage('index');
  page.onAreaInput({ detail: { value: '120' } });
  page.onStyleTap({ currentTarget: { dataset: { value: '原木风' } } });
  page.onVillaChoice({ currentTarget: { dataset: { field: 'art', value: 'yes' } } });
  page.onVillaQuantity({ currentTarget: { dataset: { field: 'artArea' } }, detail: { value: '24' } });
  await page.onGenerateReport();
  assert.deepEqual(navigations, ['/pages/renovationbudget/result']);
  assert.equal(writes.length, 1);
  assert.equal(writes[0].estimate.pricingVersion, 'renovation-itemized-v3');
  assert.equal(writes[0].estimate.input.style, '原木风');
  assert.equal(writes[0].estimate.input.villaScope.art, 'yes');
  assert.equal(Number(writes[0].estimate.input.villaScope.artArea), 24);
});
