const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { compileReader } = require('../scripts/compile-content-reader');
const base = path.resolve(__dirname, '../miniprogram');
const reference = {
  footprintArea: 142, buildingArea: 380, floorCount: 3,
  foundationType: '桩基础', structureType: '框架结构', basementType: '全地下室',
  roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型',
};

test('模板预算沿用现有分项舍入规则，运营价只影响所选项目且不污染默认价', () => {
  const { estimateTotalCost } = require('../miniprogram/utils/buildingEstimate');
  const result = estimateTotalCost(reference);
  assert.equal(result.totalCost, 809865);
  assert.equal(result.breakdown[0].estimable, false);
  const adjusted = { ...reference, footprintArea: 150, buildingArea: 400, windowStandard: '品质型' };
  assert.equal(estimateTotalCost(adjusted).totalCost, 883575);
  const rates = { 全地下室: 1800, 坡屋顶: 200, 真石漆: 435, 标准型: 700, 桩基础: 123, 框架结构: 1000 };
  assert.equal(estimateTotalCost(reference, rates).totalCost, 809865 + (14200 + 380 * 25) * 0.945);
  assert.equal(estimateTotalCost(reference).totalCost, result.totalCost);
  assert.equal(estimateTotalCost({ ...reference, basementType: '无地下室' }, { 无地下室: 500 }).breakdown.length, 6);
});

test('快速预算、结果页和计价工具的 JS 与 TS 同步', () => {
  for (const source of ['utils/buildingEstimate', 'pages/aicost/aicost', 'pages/aicostresult/aicostresult']) {
    const file = path.join(base, source);
    assert.equal(fs.readFileSync(file + '.js', 'utf8'), compileReader(fs.readFileSync(file + '.ts', 'utf8'), file + '.ts'));
  }
});

function fixture(ctx, connected = false) {
  let delivered = false;
  const storage = { token: 'local', userInfo: { id: 7, token: 'local' } };
  const consultations = [], navigation = [], shares = [], remembered = [];
  function load(name) {
    let config;
    const source = fs.readFileSync(path.join(base, 'pages', name, name + '.js'), 'utf8');
    vm.runInNewContext(source, {
      exports: {}, console, Page(definition) { config = definition; },
      require(request) {
        switch (request) {
          case '../../utils/costRegions': return require('../miniprogram/utils/costRegions');
          case '../../utils/asset': return { resolveAssetPath: x => x };
          case '../../utils/cloudImage': return { prepareCloudImage: async () => '' };
          case '../../utils/costEstimateShareImage': return { prepareCostEstimateShareImage: async () => '' };
          case '../../utils/buildingEstimate': return require('../miniprogram/utils/buildingEstimate');
          case '../../utils/templateBudget': return connected ? require('../miniprogram/utils/templateBudget') : {
            ...require('../miniprogram/utils/templateBudget'),
            receiveTemplateBudget: (_, cb) => { cb(delivered ? null : ctx); delivered = true; },
            savedTemplateEstimate: () => remembered.at(-1),
            rememberTemplateEstimate: (_, input) => remembered.push({ ...input }),
            consultTemplate: (...args) => consultations.push(args),
          };
          case '../../utils/enterpriseWechat': return { tryOpenCustomerServiceDirect() { throw Error('不应跳过模板咨询确认'); } };
          case '../../utils/costEstimateShare': return {
            ...require('../miniprogram/utils/costEstimateShare'),
            createCostEstimateShare: async body => { shares.push(body); return { report_id: 'test' }; },
          };
          default: throw new Error(request);
        }
      },
      wx: {
        getStorageSync: key => storage[key],
        setStorageSync: (key, value) => { storage[key] = structuredClone(value); },
        showToast() {}, navigateTo: ({ url }) => navigation.push(url),
        showModal: options => navigation.push(options.title),
      },
    });
    return { ...config, data: structuredClone(config.data),
      setData(patch) { Object.assign(this.data, patch); } };
  }
  const page = load('aicost');
  if (!connected) page.onLoad({ source: 'template_budget', buildingArea: '999' });
  return { page, load, storage, consultations, navigation, shares, remembered };
}
function context(rates = {}) {
  return {
    templateId: 987, image: 'https://img.test/two.jpg', title: '3层新宋式别墅', imageIndex: 1,
    reference: { version: 9, master: { ...reference, id: 'J02', name: '新中式' }, rates },
  };
}

const option = (field, key, value) => ({
  currentTarget: { dataset: { field, options: key + 'Options', indexField: key + 'Index' } },
  detail: { value },
});
test('从模板预填并锁定桩基、框架，修改后显示精确已计额和差额，回看与咨询均带当前图', async () => {
  const h = fixture(context());
  const { page } = h;
  assert.equal(page.data.footprintArea, '142');
  assert.equal(page.data.buildingArea, '380');
  assert.equal(page.data.basementType, '全地下室');
  assert.equal(page.data.templatePreview.amount, '809,865 元');
  page.onOptionChange(option('foundationType', 'foundation', 0));
  page.onOptionChange(option('structureType', 'structure', 0));
  assert.equal(page.data.foundationType, '桩基础');
  assert.equal(page.data.structureType, '框架结构');
  page.onFootprintAreaInput({ detail: { value: '150' } });
  page.onBuildingAreaInput({ detail: { value: '400' } });
  page.onOptionChange(option('windowStandard', 'window', 2));
  assert.equal(page.data.templatePreview.amount, '883,575 元');
  assert.equal(page.data.templatePreview.change, '+73,710 元');
  assert.equal(h.remembered.at(-1).windowStandard, '品质型');
  assert.equal(page.getFriendSharePayload().path, '/pages/aicost/aicost');
  page.onTemplateConsult();
  assert.equal(h.consultations[0][0].imageIndex, 1);
  assert.equal(h.consultations[0][1].buildingArea, 400);
  page.onEstimateCost();
  const saved = h.storage['aicostEstimateResult:7'];
  assert.equal(saved.templateEstimate.context.reference.version, 9);
  assert.equal(saved.estimatedTotalCost, '88.36万元');
  assert.equal(saved.basicInfo.length, 14);
  const report = h.load('aicostresult');
  report.onLoad();
  assert.equal(report.data.templatePreview.change, '+73,710 元');
  page.onBuildingAreaInput({ detail: { value: '420' } });
  await report.onContactService();
  assert.equal(h.consultations[1][1].buildingArea, 400);
  assert.equal(h.consultations[1][0].image, 'https://img.test/two.jpg');
  assert.equal(h.shares.length, 0);
  await report.onPrepareShareReport();
  assert.equal(h.shares[0].templateEstimate, undefined);
  assert.equal(JSON.stringify(h.shares[0]).includes('two.jpg'), false);
  page.onResetTemplate();
  assert.equal(page.data.templatePreview.amount, '809,865 元');
});

test('缺少模板上下文或面积无效时不生成报告或错误咨询', () => {
  const missing = fixture(null);
  missing.page.onEstimateCost();
  missing.page.onTemplateConsult();
  assert.equal(missing.page.data.templateUnavailable, true);
  assert.equal(missing.navigation.length, 0);
  assert.equal(missing.consultations.length, 0);
  const h = fixture(context());
  h.page.onBuildingAreaInput({ detail: { value: '12' } });
  assert.equal(h.page.data.templatePreview, null);
  h.page.onEstimateCost();
  h.page.onTemplateConsult();
  assert.equal(h.consultations.length, 0);
  assert.equal(h.storage['aicostEstimateResult:7'], undefined);
});

test('按发布价表测算，图册精装价不参与建房预算差额', () => {
  const ctx = context({ 标准型: 700 });
  ctx.reference.master.catalogPrice = 3960000;
  const { page, storage } = fixture(ctx);
  assert.equal(page.data.templatePreview.amount, '811,660.5 元');
  assert.equal(page.data.templatePreview.change, '与参考持平');
  page.onEstimateCost();
  assert.equal(storage['aicostEstimateResult:7'].estimatedTotalCost, '81.17万元');
});

test('模板试算界面明确计价范围，保留独立入口和报告咨询动作', () => {
  const form = fs.readFileSync(path.join(base, 'pages/aicost/aicost.wxml'), 'utf8');
  const report = fs.readFileSync(path.join(base, 'pages/aicostresult/aicostresult.wxml'), 'utf8');
  for (const view of [form, report]) {
    assert.ok(view.includes('{{templateImage}}'));
    assert.ok(view.includes('{{templatePreview.amount}}'));
    assert.ok(view.includes('{{templatePreview.change}}'));
    assert.ok(view.includes('桩基待核'));
    assert.ok(view.includes('咨询设计师'));
  }
  assert.ok(form.includes('地上计价建面'));
  assert.ok(form.includes('bindtap="onResetTemplate"'));
  assert.ok(form.includes('bindtap="onTemplateConsult"'));
  assert.ok(form.includes('生成参考造价'));
  assert.ok(report.includes('bindtap="onContactService"'));
});

test('模板地区与楼层只用于沟通，调整地下室即时减价且可恢复，未知风格不猜测', () => {
  const ctx = context();
  ctx.title = '临湖别院';
  ctx.reference.master.name = '庭院别墅';
  const h = fixture(ctx);
  const { page } = h;
  page.onFloorCountInput({ detail: { value: '4' } });
  page.onRegionChange({ detail: { value: [0, 1] } });
  assert.equal(page.data.templatePreview.change, '与参考持平');
  page.onOptionChange(option('basementType', 'basement', 0));
  assert.equal(page.data.templatePreview.change, '−228,123 元');
  page.onTemplateConsult();
  assert.equal(h.consultations[0][1].floorCount, 4);
  assert.equal(h.consultations[0][2], '福建 · 漳州');
  const refreshed = page;
  refreshed.onUnload();
  refreshed.data = structuredClone(h.load('aicost').data);
  refreshed.onLoad({ source: 'template_budget' });
  assert.equal(refreshed.data.templateUnavailable, false);
  assert.equal(refreshed.data.city, '漳州');
  assert.equal(refreshed.data.floorCount, '4');
  assert.equal(refreshed.data.basementType, '无地下室');
  refreshed.onEstimateCost();
  const report = h.storage['aicostEstimateResult:7'];
  assert.equal(report.basicInfo.find(i => i.label === '建筑风格').value, '待设计确认');
  assert.equal(report.basicInfo.find(i => i.label === '首层高度').value, '待设计确认');
  refreshed.onResetTemplate();
  assert.equal(h.remembered.at(-1).basementType, '全地下室');
  assert.equal(refreshed.data.templatePreview.change, '与参考持平');
});

test('资料守卫重挂页面时清除前一账号的本地报告和编辑值，只复用公共模板', () => {
  const h = fixture(context());
  h.page.onBuildingAreaInput({ detail: { value: '400' } });
  h.page.onEstimateCost();
  const report = h.load('aicostresult');
  report.onLoad();
  assert.equal(report.templateEstimate.input.buildingArea, 400);
  report.onUnload();
  assert.equal(report.templateEstimate, null);
  assert.equal(report.reportSnapshot, null);
  h.remembered.length = 0;
  h.page.onUnload();
  h.page.data = structuredClone(h.load('aicost').data);
  h.page.onLoad({ source: 'template_budget' });
  assert.equal(h.page.data.templateUnavailable, false);
  assert.equal(h.page.data.buildingArea, '380');
});

test('面积精度、上限和楼层按发布口径校验，异常值不保留可咨询的旧价', () => {
  const { page, storage, consultations } = fixture(context());
  for (const area of ['', '0', '999.999', '100000.01']) {
    page.onBuildingAreaInput({ detail: { value: area } });
    assert.equal(page.data.templatePreview, null);
    page.onEstimateCost();
    page.onTemplateConsult();
    assert.equal(storage['aicostEstimateResult:7'], undefined);
    assert.equal(consultations.length, 0);
  }
  page.onBuildingAreaInput({ detail: { value: '100000' } });
  assert.ok(page.data.templatePreview);
  page.onFloorCountInput({ detail: { value: '21' } });
  assert.equal(page.data.templatePreview, null);
  page.onFloorCountInput({ detail: { value: '20' } });
  assert.ok(page.data.templatePreview);
});

test('真实事件通道从参考条件带入选中图，匿名咨询后登录保留本次调整，再次换号时清空', () => {
  const b = require('../miniprogram/utils/templateBudget');
  const h = fixture(null, true);
  const { storage, page } = h;
  storage.token = '';
  storage.userInfo = {};
  let channel, route;
  global.wx = {
    getStorageSync: key => storage[key],
    navigateTo(options) {
      route = options.url;
      const listeners = new Map();
      channel = {
        once(name, fn) { listeners.set(name, fn); },
        off(name) { listeners.delete(name); },
        emit(name, value) { const fn = listeners.get(name); listeners.delete(name); fn?.(value); },
      };
      options.success({ eventChannel: channel });
    },
  };
  try {
    const ctx = context();
    b.adjustTemplateBudget(ctx);
    assert.equal(route, '/pages/aicost/aicost?source=template_budget');
    page.getOpenerEventChannel = () => channel;
    page.onLoad({ source: 'template_budget' });
    page.onShow?.();
    page.onBuildingAreaInput({ detail: { value: '400' } });
    page.onTemplateConsult();
    assert.equal(route, '/pages/customerservice/customerservice?source=template_budget');
    storage.token = 'first';
    storage.userInfo = { token: 'first', id: 16 };
    let received;
    b.receiveTemplateConsultation({ getOpenerEventChannel: () => channel }, value => { received = value; });
    assert.equal(received.input.buildingArea, 400);
    assert.equal(received.context.image, ctx.image);
    function remount() {
      page.onUnload();
      page.data = structuredClone(h.load('aicost').data);
      page.onLoad({ source: 'template_budget' });
      page.onShow?.();
    }
    remount();
    assert.equal(page.data.buildingArea, '400');
    assert.equal(b.savedTemplateEstimate(ctx).buildingArea, 400);
    storage.token = 'second';
    storage.userInfo = { token: 'second', id: 42 };
    remount();
    assert.equal(page.data.buildingArea, '380');
    assert.equal(b.savedTemplateEstimate(ctx), undefined);
  } finally { delete global.wx; }
});
