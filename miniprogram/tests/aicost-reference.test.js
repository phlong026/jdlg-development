const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { compileReader } = require('../scripts/compile-content-reader');

const file = path.resolve(__dirname, '../miniprogram/pages/aicost/reference');
const input = {
  footprintArea: 142, buildingArea: 380, floorCount: 3,
  foundationType: '桩基础', structureType: '框架结构', basementType: '全地下室',
  roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型',
};

function setup(options = { id: '987', imageIndex: '1', buildingArea: '888' }) {
  let page, saved;
  const requests = [], consultations = [], adjustments = [], hiddenMenus = [];
  const source = fs.readFileSync(file + '.js', 'utf8');
  vm.runInNewContext(source, {
    exports: {}, Page(config) { page = config; },
    require(request) {
      if (request === '../../utils/buildingEstimate') return require('../miniprogram/utils/buildingEstimate');
      if (request === '../../utils/templateBudget') return {
        ...require('../miniprogram/utils/templateBudget'),
        savedTemplateEstimate: () => saved,
        adjustTemplateBudget: ctx => adjustments.push(ctx),
        consultTemplate: (...args) => consultations.push(args),
      };
      throw new Error(request);
    },
    wx: {
      request(options) {
        const task = { ...options, aborted: false, abort() { task.aborted = true; } };
        requests.push(task);
        return task;
      },
      hideShareMenu(options) { hiddenMenus.push(Array.from(options.menus)); },
      showShareMenu() { assert.fail('参考价页不应开启分享'); },
    },
  });
  page = { ...page, data: structuredClone(page.data), setData(patch) { Object.assign(this.data, patch); } };
  page.onLoad(options);
  const detail = {
    id: Number(options.id), name: '三层新中式', preview_url: 'first.jpg', images: JSON.stringify([{ image: 'second.jpg' }]),
    budget_reference: { version: 6, master: { id: 'J02', name: '三层参考', ...input }, rates: {} },
  };
  const resolve = (data = detail) => requests.at(-1).success({ statusCode: 200, data: { code: 0, data } });
  return { page, requests, consultations, adjustments, hiddenMenus, detail, resolve, remember(value) { saved = value; } };
}

test('参考价页按模板 ID 重新取价，保留选中图片且从不使用 URL 中的金额或面积', () => {
  const h = setup();
  const request = h.requests[0];
  assert.equal(request.method, 'GET');
  assert.equal(request.url, 'https://api.jiadilingguang.com/api/v1/miniprogram/templates/987');
  assert.ok(request.timeout > 0);
  assert.equal(request.header?.token, undefined);
  h.resolve();
  assert.equal(h.page.data.price, '80.99万元');
  assert.equal(h.page.data.amount, '809,865 元');
  assert.equal(h.page.data.image, 'https://api.jiadilingguang.com/second.jpg');
  assert.equal(h.page.data.version, 6);
  assert.equal(h.page.data.lines.length, 7);
  assert.equal(h.page.data.lines[0].amountText, '待核');
  assert.equal(h.page.data.lines[6].amountText, '228,123 元');
  assert.equal(h.page.data.showDetails, false);
  h.page.onToggleDetails();
  assert.equal(h.page.data.showDetails, true);
  h.page.onAdjust();
  assert.equal(h.adjustments[0].imageIndex, 1);
  h.page.onConsult();
  assert.equal(h.consultations[0][1].buildingArea, 380);
  assert.equal(h.consultations[0][0].image, 'https://api.jiadilingguang.com/second.jpg');
  h.remember({ ...input, buildingArea: 400, province: '福建', city: '泉州' });
  h.page.onShow();
  assert.equal(h.page.data.hasAdjustment, true);
  assert.equal(h.page.data.price, '80.99万元');
  h.page.onConsult();
  assert.equal(h.consultations[1][1].buildingArea, 400);
  assert.equal(h.consultations[1][2], '福建 · 泉州');
});

test('原图册精装价和主要工程按各自范围显示，按发布价表计算各工程', () => {
  const h = setup({ id: '188' });
  h.detail.budget_reference.master.catalogPrice = 3960000;
  h.detail.budget_reference.rates.全地下室 = 1800;
  h.resolve();
  assert.equal(h.page.data.catalogPrice, '396.00万元');
  assert.equal(h.page.data.amount, '823,284 元');
  assert.equal(h.page.data.lines[6].amountText, '241,542 元');
  assert.equal(h.page.data.image, 'https://api.jiadilingguang.com/first.jpg');
});

test('未关联、下架、错图或请求失败时不报虚价，支持重试并在卸载时取消请求', () => {
  const bad = setup({ id: '0' });
  assert.equal(bad.requests.length, 0);
  assert.ok(bad.page.data.error);
  for (const change of [{ budget_reference: undefined }, { id: 999 }, { images: [] }]) {
    const h = setup();
    h.resolve({ ...h.detail, ...change });
    assert.ok(h.page.data.error);
    assert.equal(h.page.data.price, '');
    h.page.onAdjust();
    h.page.onConsult();
    assert.equal(h.adjustments.length + h.consultations.length, 0);
  }
  const h = setup();
  h.requests[0].fail({ errMsg: 'request:fail timeout' });
  assert.ok(h.page.data.error);
  h.page.onRetry();
  assert.equal(h.requests.length, 2);
  h.page.onUnload();
  assert.equal(h.requests[1].aborted, true);
  h.resolve();
  assert.equal(h.page.data.price, '');
});

test('参考价页提供价格范围与明细，禁用转发，微信运行文件来自同一 TS 源码', () => {
  const h = setup();
  h.page.onShow();
  h.resolve();
  h.page.onShow();
  assert.deepEqual(h.hiddenMenus, [
    ['shareAppMessage', 'shareTimeline'],
    ['shareAppMessage', 'shareTimeline'],
  ]);
  assert.equal(h.page.onShareAppMessage, undefined);
  assert.equal(h.page.onShareTimeline, undefined);
  const wxml = fs.readFileSync(file + '.wxml', 'utf8');
  assert.doesNotMatch(wxml, /open-type\s*=\s*["']share["']/);
  for (const phrase of ['桩基待核', '精装交付价', '主要工程参考价', '查看费用明细', '按我家调整预算', '咨询设计师', '室内装修', '庭院']) {
    assert.ok(wxml.includes(phrase), phrase);
  }
  assert.equal(fs.readFileSync(file + '.js', 'utf8'), compileReader(fs.readFileSync(file + '.ts', 'utf8'), file + '.ts'));
});

test('资料守卫重挂同一页面后可重新获取价格，旧请求返回时不覆盖新报价', () => {
  const h = setup();
  h.page.onUnload();
  h.page.data.loading = false;
  h.page.onLoad({ id: '987', imageIndex: '0' });
  assert.equal(h.requests.length, 2);
  h.resolve();
  h.requests[0].success({ statusCode: 200, data: { code: 0, data: { ...h.detail, name: '已失效的旧请求' } } });
  assert.equal(h.page.data.title, '三层新中式');
  assert.equal(h.page.data.image, 'https://api.jiadilingguang.com/first.jpg');
});
