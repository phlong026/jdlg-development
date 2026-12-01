const { test } = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const { createDefaultRenovationInput, estimateRenovation } = require('../miniprogram/utils/renovation-pricing');
const { DEFAULT_RENOVATION_QUOTA_ID: quotaId, resolveRenovationQuota } = require('../miniprogram/utils/renovation-quota');

const getRow = (estimate, id) => estimate.spaces.flatMap(s => s.groups.flatMap(g => g.items)).find(i => i.id === id);
const door = 'common.openings.entrance_door';

test('新预算绑定泉州定额，按明确的入户门范围计价，未知版本不可转用现行定额', () => {
  const quota = resolveRenovationQuota(quotaId);
  assert.equal(quota.name, '泉州自建别墅');
  assert.equal(quota.id, quotaId);
  assert.deepEqual(quota.defaults.fees, { management: true, design: true, tax: false });
  assert.deepEqual(quota.quick.standards, { low: 'economy', central: 'standard', high: 'quality' });
  assert.throws(() => estimateRenovation({ ...createDefaultRenovationInput(), quotaId: 'unavailable' }), /定额/);
  const input = { ...createDefaultRenovationInput(), quotaId };
  const quick = estimateRenovation(input);
  assert.equal(quick.input.quotaId, quotaId);
  assert.equal(quick.pricingVersion, 'renovation-itemized-v3');
  assert.equal(getRow(quick, door).included, false);
  assert.deepEqual(quick.fees.map(f => f.included), [true, true, false]);
  for (const choice of ['yes', 'no', 'pending']) {
    const r = estimateRenovation({ ...input, villaScope: { entranceDoor: choice } });
    assert.equal(getRow(r, door).amount, choice === 'yes' ? 13750 : 0);
  }
  assert.throws(() => estimateRenovation({ ...input, villaScope: { entranceDoor: 'typo' } }), /入户门|entranceDoor/);
});

test('478a1d6c的V2、初期V3、校准V3每项数量、金额、几何、输入与费用快照保持一致', () => {
  const scenarios = [
    [null, 'ad1a97a92390b9b9814fcd9a02edcb74c104bd84745d8229d5b185901efd933c'],
    [{water:'labor', art:'yes'}, 'd9c3d32458b7e9fadad2e9dc20c0a47cf49f14918e6391b4432effdb1984de23'],
    [{calibrationVersion:2, firstFloorWallTile:'yes', rail:'yes', spans:2, art:'yes', window:'yes', water:'full'}, '5440abd900039807017bd45bbc499a7cf848654818ee922561a28c6803800f64'],
  ];
  for (const [scope, expectedHash] of scenarios) {
    const input = { ...createDefaultRenovationInput(), standard:'quality', houseType:'old', area:325, height:3.3, floorCount:3, width:null, depth:null };
    if (scope) input.villaScope = scope;
    const selected = { fees:{tax:true}, quantities:{'bedroom.ceiling.putty':12.3} };
    const legacy = estimateRenovation(input, selected);
    const hash = crypto.createHash('sha256').update(JSON.stringify(legacy)).digest('hex');
    assert.equal(hash, expectedHash);
    if (scope && scope.calibrationVersion === 2) {
      const standard = { ...input, standard: 'standard' };
      const reference = estimateRenovation(standard, selected);
      const pinned = estimateRenovation({ ...standard, quotaId, villaScope: { ...scope, entranceDoor:'yes' } }, selected);
      assert.deepEqual(pinned.spaces, reference.spaces);
      assert.deepEqual(pinned.fees, reference.fees);
      assert.equal(pinned.totalAmount, reference.totalAmount);
    }
  }
});

test('四份已核算标案按固定定额复算，经验墙量及手填实量与归档逐项一致', () => {
  const cases = require('../../docs/renovation-budget/v3-page-verification/page-cases.json').cases;
  const roomKeys = ['bedroom', 'living', 'kitchen', 'bathroom', 'balcony'];
  const archive = {
    A: { wall: 176, auto: 743822, measured: 744507 },
    B: { wall: 201, auto: 716777, measured: 715730 },
    C: { wall: 200, auto: 1247612, measured: 1247223 },
    D: { wall: 172, auto: 817103, measured: 817855 },
  };
  for (const c of cases) {
    const reference = archive[c.sample];
    const floors = c.floors.map(floor => ({
      area: floor.area, rooms: Object.fromEntries(roomKeys.map((key, i) => [key, floor.rooms[i]])),
    }));
    const input = { ...createDefaultRenovationInput(), area: c.area, floorCount: floors.length, floors, width: null, depth: null };
    for (const [wallArea, expected] of [['', reference.auto], [reference.wall, reference.measured]]) {
      const villaScope = { ...c.scope, spans: c.spans, calibrationVersion: 2, firstFloorWallTile:'yes', firstFloorWallTileArea:wallArea };
      const previous = estimateRenovation({ ...input, villaScope });
      const pinned = estimateRenovation({ ...input, quotaId, villaScope: { ...villaScope, entranceDoor:'yes' } });
      assert.equal(pinned.totalAmount, expected, c.sample);
      assert.deepEqual(pinned.spaces, previous.spaces);
      assert.deepEqual(pinned.fees, previous.fees);
    }
  }
});

test('定额目录包含全部68项原基础价目，返回的历史版本不可被调用方修改', () => {
  const quota = resolveRenovationQuota(quotaId);
  const items = quota.baseSpaces.flatMap(s => s.groups.flatMap(g => g.items));
  assert.equal(items.length, 68);
  assert.equal(new Set(items.map(i => i.id)).size, 68);
  assert.deepEqual(quota.region, { province:'福建', city:'泉州' });
  assert.equal(Reflect.set(items[0], 'laborAuxUnitPrice', 999), false);
  assert.equal(Reflect.set(quota.geometry.areaWeights, 'living', 999), false);
  assert.equal(Reflect.set(quota.defaults.scope, 'entranceDoor', 'yes'), false);
});

test('泉州定额的装修档次调整采购主材，原工艺工辅价跨档一致，旧房加成独立保留', () => {
  const input = { ...createDefaultRenovationInput(), quotaId, villaScope: { entranceDoor:'yes' } };
  const standard = getRow(estimateRenovation(input), 'living.floor.tile');
  for (const [level, factor] of [['economy', 0.7], ['quality', 1.2]]) {
    const actual = getRow(estimateRenovation({ ...input, standard:level }), 'living.floor.tile');
    assert.equal(actual.laborAuxUnitPrice, standard.laborAuxUnitPrice);
    assert.ok(Math.abs(actual.materialUnitPrice - standard.materialUnitPrice * factor) < 0.000002);
    const oldHouse = getRow(estimateRenovation({ ...input, standard:level, houseType:'old' }), 'living.floor.tile');
    assert.ok(Math.abs(oldHouse.laborAuxUnitPrice - 115 * 1.1087) < 0.000002);
    const supplier = getRow(estimateRenovation({ ...input, standard:level, villaScope: { window:'yes',windowQuote:6888 } }), 'common.openings.window_quote');
    assert.equal(supplier.amount, 6888);
  }
});
