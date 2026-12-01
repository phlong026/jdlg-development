'use strict';

const assert = require('node:assert/strict');
const { run } = require('../v3-page-verification/verify-native.cjs');
const { cases } = require('../v3-page-verification/page-cases.json');
const previous = require('../wall-tile-verification/evidence/estimated.json').results;
const { estimateRenovation } = require('../../../miniprogram/miniprogram/utils/renovation-pricing');
const { DEFAULT_RENOVATION_QUOTA_ID, resolveRenovationQuota } = require('../../../miniprogram/miniprogram/utils/renovation-quota');

const quota = resolveRenovationQuota(DEFAULT_RENOVATION_QUOTA_ID);
assert.equal(quota.id, 'quanzhou-selfbuilt-villa-2026-12-v1');
const reference = new Map();
const pageChecks = new Map();

// 用配置独立组装房型，让完整计价引擎逐档计算，用来对照原生页面显示的三档金额。
function quickReference(area) {
  const { quick } = quota;
  const count = Math.max(quick.floors.min, Math.min(quick.floors.max, Math.ceil(area / quick.floors.areaPerFloor)));
  const evenArea = Math.round(area / count * 100) / 100;
  const floors = Array.from({ length: count }, (_, index) => {
    const rooms = { ...quick.roomsPerFloor };
    if (index === 0) rooms.kitchen += quick.roomsOnce.kitchen;
    if (index === count - 1) rooms.balcony += quick.roomsOnce.balcony;
    return {
      index, name: '第' + (index + 1) + '层', rooms, height: null,
      area: index === count - 1 ? Number((area - evenArea * (count - 1)).toFixed(2)) : evenArea,
    };
  });
  const rooms = {};
  for (const id of Object.keys(quick.roomsPerFloor)) rooms[id] = floors.reduce((sum, floor) => sum + floor.rooms[id], 0);
  const input = {
    province: '福建', city: '泉州', area, quotaId: quota.id, floorCount: count,
    floors, rooms, width: null, depth: null, height: quick.height, houseType: quick.houseType,
    style: quick.style, villaScope: { ...quota.defaults.scope },
  };
  const tiers = {};
  let sameWork;
  for (const [key, standard] of Object.entries(quick.standards)) {
    const result = estimateRenovation({ ...input, standard }, { fees: quota.defaults.fees });
    assert.equal(result.spaces.length, 6);
    const rows = result.spaces.flatMap(space => space.groups.flatMap(group => group.items));
    const work = rows.map(item => [item.id, item.quantity, item.laborAuxUnitPrice, item.included]);
    if (sameWork) assert.deepEqual(work, sameWork, '快估三档采用同样的工程量和工辅单价');
    sameWork = work;
    assert.equal(rows.find(item => item.id === 'common.openings.entrance_door').included, false);
    const fees = Object.fromEntries(result.fees.map(fee => [fee.id, fee.amount]));
    tiers[key] = { standard, engineering: result.engineeringAmount, fees, total: result.totalAmount };
  }
  return { floors, rooms, tiers };
}

const samples = cases.map(sample => {
  const expected = quickReference(sample.area);
  reference.set(sample.sample, expected);
  return {
    ...sample,
    range: Object.fromEntries(Object.entries(expected.tiers).map(([key,tier]) => [key,tier.total])),
    scope: { ...sample.scope, firstFloorWallTile: 'yes' },
  };
});

run({
  cases: samples,
  pendingCount: 10,
  async afterRange({mini, page, sample, range, get, money, rangeAmount, waitRoute, resultRoute}) {
    assert.match(await (await get(page, '#v3-range')).text(), /标准档/);
    const label = await (await get(page, '#quota-reference')).text();
    assert.match(label, /泉州自建别墅/);
    assert.match(label, /待确认项暂未计价/);
    pageChecks.set(sample.sample, { label });
    if (sample.sample === 'B') {
      const region = await page.$('picker');
      await region.trigger('change', { value: [0, 1] });
      await page.waitFor(150);
      assert.match(await region.text(), /漳州/);
      const alternate = await (await get(page, '#quota-reference')).text();
      assert.match(alternate, /参照泉州自建别墅/);
      for (const key of ['low', 'central', 'high']) {
        assert.equal(await rangeAmount(page, key), range[key]);
      }
      pageChecks.get(sample.sample).alternate = { city: '漳州', label: alternate };
      await region.trigger('change', { value: [0, 0] });
      await page.waitFor(150);
      assert.match(await region.text(), /泉州/);
    }
    // 原表单仅地区、面积时立即生成一次，对照同一份标准档快估与实际报价。
    if (sample.sample === 'A') {
      await (await get(page, '#v3-generate')).tap();
      const resultPage = await waitRoute(mini, resultRoute);
      const report = await get(resultPage, 'renovation-report');
      const total = money(await (await report.$('.total-meta')).text());
      const engineering = money(await (await report.$('.ring-hole')).text());
      assert.equal(total, range.central);
      assert.equal(engineering, reference.get(sample.sample).tiers.central.engineering);
      pageChecks.get(sample.sample).untouchedStandard = { total, engineering };
      await mini.navigateBack();
      await waitRoute(mini, '/pages/renovationbudget/index');
    }
  },
  async beforeGenerate({page, get, sample, mini, showInScroll, shot}) {
    assert.equal(await (await get(page, '#v3-firstFloorWallTileArea')).value(), '');
    const pending = await get(page, '#v3-entranceDoor-pending');
    assert.match(await pending.attribute('class'), /selected/);
    const include = await get(page, '#v3-entranceDoor-yes');
    await include.tap();
    assert.match(await include.attribute('class'), /selected/);
    if (sample.sample === 'A') {
      await showInScroll(page, include, 65);
      await shot(mini, 'entrance-door');
    }
  },
  async afterReport({sample, report}) {
    const caption = await (await report.$('.quantity-basis')).text();
    assert.match(caption, /泉州自建别墅/);
    pageChecks.get(sample.sample).reportBasis = caption;
  },
  verifyRecord(sample, record, result) {
    const { input } = record;
    const prior = previous.find(row => row.sample === sample.sample);
    assert.equal(input.quotaId, quota.id);
    assert.deepEqual([input.area, input.province, input.city, input.standard, input.houseType, input.height, input.style],
      [sample.area, '福建', '泉州', 'standard', 'new', 3, '现代简约']);
    assert.equal(input.floorCount, sample.floors.length);
    assert.deepEqual(input.floors.map(floor => ({
      area: floor.area, rooms: ['bedroom','living','kitchen','bathroom','balcony'].map(key => floor.rooms[key]),
    })), sample.floors);
    for (const [key, value] of Object.entries(sample.scope)) assert.equal(input.villaScope[key], value);
    assert.equal(Number(input.villaScope.spans), sample.spans);
    assert.equal(input.villaScope.entranceDoor, 'yes');
    assert.equal(input.villaScope.firstFloorWallTileArea, '');
    assert.ok(record.report.dynamicNotes.some(note => note.includes('定额：泉州自建别墅')));
    const estimate = estimateRenovation(input);
    assert.equal(estimate.engineeringAmount, result.engineering);
    assert.equal(estimate.totalAmount, result.total);
    assert.deepEqual(estimate.spaces, record.report.renovation.spaces);
    assert.deepEqual(result.spaces, prior.spaces, '四户标准档同范围的各行与上一版金额一致');
    assert.deepEqual(result.fees, prior.fees);
    assert.equal(result.total, prior.total);
    const rows = estimate.spaces.flatMap(space => space.groups.flatMap(group => group.items));
    const door = rows.find(row => row.id === 'common.openings.entrance_door');
    assert.equal(door.included, true);
    assert.ok(door.amount > 0);
    const quick = reference.get(sample.sample);
    return {
      quotaId: record.input.quotaId, quotaName: quota.name, quick, page: pageChecks.get(sample.sample),
      entranceDoor: { included: door.included, quantity: door.quantity, amount: door.amount },
      previousPrecise: prior.total,
    };
  },
}).catch(error => { console.error(error); process.exitCode = 1; });
