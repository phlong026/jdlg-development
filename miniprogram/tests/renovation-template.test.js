const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const options = { skip: !fs.existsSync(compiler) && 'Set WXML_COMPILER to the installed WeChat compiler' };
const root = path.resolve(__dirname, '..');
const pricing = require('../miniprogram/utils/renovation-pricing');
const finalPricing = require('../miniprogram/utils/renovation-final-price');
const { createV3Input } = require('../miniprogram/utils/renovation-v3');

function render(file, data) {
  const source = execFileSync(compiler, [file], { cwd: root, encoding: 'utf8' });
  const context = { window: {}, console: { log(error) { throw error; } } };
  vm.runInNewContext(source, context);
  return context.$gwx(file)(data);
}
function text(tree) { return typeof tree === 'string' ? tree : (tree?.children || []).map(text).join('\n'); }

test('装修表单和报告不重复显示估算声明，未计价项目保留可查看入口', options, () => {
  const form = fs.readFileSync(path.join(root, 'miniprogram/pages/renovationbudget/index.wxml'), 'utf8');
  const report = fs.readFileSync(path.join(root, 'miniprogram/pages/renovationbudget/result.wxml'), 'utf8');
  assert.ok(!form.includes('参考估算，以实际方案为准') && !report.includes('参考估算，以实际方案为准'));
  const summary = text(render('miniprogram/components/renovation-report/index.wxml', {
    report: {}, basisText: '按房屋参数估算', pendingScopes: ['楼梯墙贴砖', '全屋配套外窗'],
  }));
  assert.ok(summary.includes('待确认') && summary.includes('未计价'));
  assert.ok(!summary.includes('楼梯墙贴砖'));
  let definition, dialog;
  vm.runInNewContext(fs.readFileSync(path.join(root, 'miniprogram/components/renovation-report/index.js'), 'utf8'), {
    require: () => finalPricing, Component(value) { definition = value; }, wx: { showModal(options) { dialog = options; } },
  });
  definition.methods.showPendingScopes.call({ data: { pendingScopes: ['楼梯墙贴砖', '全屋配套外窗'] } });
  assert.equal(dialog.content, '楼梯墙贴砖、全屋配套外窗');
});

test('新版工程量只在展示时保留三位小数', () => {
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(root, 'miniprogram/components/renovation-report/index.js'), 'utf8'),
    { require: () => finalPricing, Component(value) { definition = value; } });
  const estimate = pricing.estimateRenovation({ ...pricing.createDefaultRenovationInput(), villaScope: { ceiling: 'shaped' } });
  const component = { ...definition.methods, data: { ...definition.data, report: { renovation: estimate } },
    setData(next) { Object.assign(this.data, next); } };
  component.refresh();
  const row = component.data.viewSpaces[0].groups[0].items.find(row => row.id === 'bedroom.ceiling.putty');
  assert.equal(row.quantityText, Number(row.quantity.toFixed(3)) + '㎡');
  assert.equal(row.quantity, estimate.spaces[0].groups[0].items.find(item => item.id === row.id).quantity);
});

test('native WXML compilation accepts the complete renovation pages and shared components', options, () => {
  for (const file of ['pages/renovationbudget/index', 'pages/renovationbudget/result', 'pages/aicost/aicost', 'pages/aicostshare/aicostshare', 'components/renovation-report/index', 'components/renovation-measurement-editor/index']) {
    execFileSync(compiler, [`miniprogram/${file}.wxml`], { cwd: root, stdio: 'pipe' });
  }
});

test('首层贴砖的实量输入只在原施工范围内选中计入时出现', options, () => {
  const file = 'miniprogram/pages/renovationbudget/index.wxml';
  const scope = createV3Input();
  const data = {
    __profileAccessMounted: true,
    villaScopeOpen: true,
    scopeRows: [{ id: 'firstFloorWallTile', name: '首层客餐厅墙面贴砖', calibrated: true, options: [] }],
  };
  const pending = text(render(file, { ...data, villaScope: scope }));
  assert.ok(pending.includes('首层客餐厅墙面贴砖'));
  assert.ok(!pending.includes('贴砖面积'));
  const selected = text(render(file, { ...data, villaScope: { ...scope, firstFloorWallTile: 'yes' } }));
  assert.ok(selected.includes('贴砖面积'));
  assert.ok(!text(render(file, { ...data, villaScope: { firstFloorWallTile: 'yes' } })).includes('首层客餐厅墙面贴砖'));
});

test('装修报价表单直接从新旧房状态开始', () => {
  const file = path.join(root, 'miniprogram/pages/renovationbudget/index');
  const markup = fs.readFileSync(file + '.wxml', 'utf8');
  assert.match(markup, /<navigation-bar title="装修报价"/);
  assert.doesNotMatch(markup, /房屋信息|quote-type-switch/);
  assert.match(markup, /class="sheet">\s*<text class="field-label">房屋状态<\/text>/);
  for (const [kind, label] of [['new', '新房'], ['old', '旧房改造']]) {
    assert.ok(markup.includes('data-value="' + kind + '" bindtap="onHouseTypeTap"'));
    assert.ok(markup.includes('<text>' + label + '</text>'));
  }
});

test('装修表单在总面积区设置楼层，精测由结果页提供', () => {
  const form = fs.readFileSync(path.join(root, 'miniprogram/pages/renovationbudget/index.wxml'), 'utf8');
  const result = fs.readFileSync(path.join(root, 'miniprogram/pages/renovationbudget/result.wxml'), 'utf8');
  assert.match(form, /装修面积[\s\S]*bindtap="openFloorDrawer"[\s\S]*户型/);
  assert.match(form, /floorAreaSum/);
  assert.match(form, /floorAreaDifference/);
  assert.doesNotMatch(form, /面宽|进深|空间尺寸|带入建房参数|renovation-measurement-editor/);
  assert.match(result, /bindtap="onMeasurementEdit"/);
});

test('renovation surfaces use accessible mini icons instead of text glyph controls', () => {
  const files = [
    'miniprogram/pages/renovationbudget/index.wxml',
    'miniprogram/pages/renovationbudget/result.wxml',
    'miniprogram/components/renovation-report/index.wxml',
    'miniprogram/components/renovation-measurement-editor/index.wxml',
  ];
  const source = files.map(file => fs.readFileSync(path.join(root, file), 'utf8')).join('\n');
  for (const glyph of ['>\u2713<', '>\u00d7<', '>\u203a<', '>\u2212<', '>+<', '\u21e7 \u5206\u4eab\u62a5\u544a', "'\u2303'", "'\u2304'"]) {
    assert.equal(source.includes(glyph), false, `legacy glyph remains: ${glyph}`);
  }
  for (const icon of ['check', 'close', 'chevron-right', 'chevron-down', 'plus', 'minus', 'share-up']) {
    assert.match(source, new RegExp(`name=["']${icon}["']`), `missing ${icon} icon`);
  }
  assert.match(source, /aria-label="\u5173\u95ed/);
  assert.match(source, /aria-label="\u51cf\u5c11/);
  assert.match(source, /aria-label="\u589e\u52a0/);
});

test('compiled report displays numeric totals, hides edit controls in public mode, and opens actual item details', options, () => {
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(root, 'miniprogram/components/renovation-report/index.js'), 'utf8'), {
    Component(value) { definition = value; },
    require: () => require('../miniprogram/utils/renovation-final-price'),
  });
  const estimate = pricing.estimateRenovation({ ...pricing.createDefaultRenovationInput(), rooms: { bedroom: 1, living: 0, kitchen: 0, bathroom: 0, balcony: 0 },
    measurement: { version: 1, mode: 'measured', floors: [{ index: 0, height: 3, spaces: [{ id: '0.bedroom.0', type: 'bedroom', name: '卧室1', length: 4, width: 3, height: null,
      doorWidth: 0.9, doorArea: 1.8, windowWidth: 1.5, windowArea: 2.25, curtainBoxLength: 1.5, tvBackgroundArea: null, cabinetLength: null }] }] } });
  const component = { ...definition.methods, data: { ...definition.data, readonly: true, detailsExpanded: false,
    report: { renovation: { ...estimate, quantityBasis: 'mixed' }, estimatedUnitCost: `${estimate.unitAmount}元/㎡`, costBreakdown: [], basicInfo: [{ label: '所在地区', value: '福建 / 泉州' }] } },
    setData(values) { Object.assign(this.data, values); } };
  component.refresh();
  const file = 'miniprogram/components/renovation-report/index.wxml';
  const overview = text(render(file, component.data));
  assert.ok(overview.includes((estimate.totalAmount / 10000).toFixed(2)));
  assert.match(overview, /福建 \/ 泉州/);
  assert.match(overview, /含估算项/);
  assert.doesNotMatch(overview, /修改参数|附加费用|工程量/);
  component.data.detailsExpanded = true;
  component.refresh();
  const detail = text(render(file, component.data));
  assert.match(detail, /顶面墙固/);
  assert.match(detail, /12㎡/);
  assert.match(detail, /¥115/);
  assert.doesNotMatch(detail, /装修参考总价/);
});
