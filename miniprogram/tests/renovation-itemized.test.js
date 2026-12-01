const { test } = require('node:test');
const assert = require('node:assert/strict');
const { createDefaultRenovationInput, estimateRenovation } = require('../miniprogram/utils/renovation-pricing');

function calculate(scope, overrides = {}, selections) {
  const input = { ...createDefaultRenovationInput(), ...overrides };
  if (scope !== undefined) input.villaScope = scope;
  const result = estimateRenovation(input, selections);
  return { result, items: Object.fromEntries(result.spaces.flatMap(s => s.groups.flatMap(g => g.items.map(i => [i.id, i])))) };
}
const near = (a, b) => assert.ok(Math.abs(a - b) < 1e-5, `${a} != ${b}`);

test('scope enables the calibrated line items on the existing budget while preserving the V2 catalogue and stored style', () => {
  const old = calculate();
  const scope = { water:'full', ceiling:'shaped', spans:'3', art:'pending' };
  const {result, items} = calculate(scope, { style:'欧式' });
  assert.equal(result.pricingVersion,'renovation-itemized-v3');
  assert.equal(result.input.style,'欧式');
  assert.deepEqual(result.input.villaScope,scope);
  assert.equal(old.result.pricingVersion,'renovation-dynamic-v2');
  assert.equal(Object.keys(old.items).length,68);
  assert.equal(old.items['bedroom.ceiling.putty'].laborAuxUnitPrice,28);
  assert.deepEqual(items['common.utilities.switch_wiring'],old.items['common.utilities.switch_wiring']);
  for (const space of ['bedroom','living']) {
    const floor = items[space+'.floor.tile'].quantity;
    const expansion = space === 'bedroom' ? 1112.1/762.85 : 1299/883.7;
    near(items[space+'.ceiling.putty'].quantity, floor * expansion);
    near(items[space+'.ceiling.latex'].quantity, floor * expansion);
    assert.equal(items[space+'.ceiling.primer'].quantity,floor);
    assert.equal(items[space+'.ceiling.latex'].laborAuxUnitPrice,25);
  }
  near(items['common.stair.tread'].quantity,3*316/14);
  near(items['common.stair.tread'].laborAuxUnitPrice,51950/316);
  assert.equal(items['bedroom.wall.latex'].laborAuxUnitPrice,25);
  assert.equal(items['bedroom.wall.art_upgrade'].included,false);
  assert.ok(Object.keys(items).length<=128);
  assert.equal(result.engineeringAmount, Object.values(items).reduce((s,i)=>s+i.amount,0));
  assert.equal(result.totalAmount, result.engineeringAmount + Math.round(result.engineeringAmount*.1) + Math.round(result.engineeringAmount*.04));
});

test('supplier price replaces window and sash measurements, hidden quantities and water material never re-enter the quote', () => {
  const baseScope={water:'labor',window:'yes',windowQuote:'6000',windowArea:'bad',sashes:'bad',fill:'pending',fillArea:-1};
  const {items}=calculate(baseScope,{standard:'quality'},{quantities:{'common.openings.window_area':100,'common.base.fill':300}});
  assert.equal(items['common.openings.window_quote'].amount,6000);
  assert.equal(items['common.openings.window_area'].included,false);
  assert.equal(items['common.openings.window_sash'].included,false);
  assert.equal(items['common.base.fill'].included,false);
  assert.equal(items['common.base.extra'], undefined);
  for(const line of Object.values(items).filter(i=>i.id.startsWith('common.utilities.'))) assert.equal(line.materialUnitPrice,0);
  for (const water of ['off','pending']) {
    const {items} = calculate({ ...baseScope,water });
    for(const line of Object.values(items).filter(i=>i.id.startsWith('common.utilities.'))) assert.equal(line.included,false);
  }
  const zero=calculate({...baseScope,windowQuote:0});
  assert.equal(zero.items['common.openings.window_quote'].amount,0);
});

test('ordinary flat ceilings, manual quantity overrides, opted-out work, and actual first-floor quantities are independent', () => {
  const scope={ceiling:'flat',slab:'yes',slabArea:'',plaster:'yes',plasterArea:'0',spans:'0',window:'yes',windowArea:'10',sashes:'2'};
  const {items}=calculate(scope,{}, {quantities:{'bedroom.ceiling.putty':7},excludedItems:['common.openings.window_sash']});
  assert.equal(items['bedroom.ceiling.putty'].quantity,7);
  near(items['living.ceiling.latex'].quantity,items['living.floor.tile'].quantity);
  assert.equal(items['living.ceiling.suspended'].included,false);
  assert.equal(items['common.base.plaster'].amount,0);
  assert.equal(items['common.stair.tread'].amount,0);
  near(items['common.base.slab'].quantity,100*368/375);
  assert.equal(items['common.openings.window_area'].amount,7000);
  assert.equal(items['common.openings.window_sash'].amount,0);
});

test('new work derives from quantities of the corresponding part and can be edited, excluded or restored', () => {
  const floors = [
    { area: 120, rooms: { bedroom: 1, living: 1, kitchen: 1 } },
    { area: 80, rooms: { bedroom: 1, bathroom: 1, balcony: 1 } },
  ];
  const scope = { ceiling: 'shaped', stairwall: 'yes', rail: 'yes', plaster: 'yes',
    slab: 'yes', fill: 'yes', art: 'yes', artArea: '25', baldoor: 'yes', baldoorArea: '4' };
  const source = {area: 200, floorCount: 2, floors};
  const {items, result} = calculate(scope,source);
  const b = items['bedroom.ceiling.putty'];
  assert.equal(b.amount, Math.round(b.quantity * (54090.8 / 1112.1)));
  near(items['common.base.slab'].quantity,120*368/375);
  near(items['common.base.fill'].quantity,120*115/109.5);
  near(items['common.base.plaster'].quantity,200*3741/1367);
  near(items['common.stair.wall_tile'].quantity,648/11);
  near(items['common.stair.railing'].quantity,64/6);
  near(items['bedroom.wall.art_upgrade'].quantity+items['living.wall.art_upgrade'].quantity,25);
  assert.equal(items['balcony.door.sliding'].amount,3400);
  const changed = calculate(scope,source,{quantities:{'common.stair.wall_tile':0,'living.wall.art_upgrade':4},excludedItems:['common.stair.railing']});
  assert.equal(changed.items['living.wall.art_upgrade'].amount,312);
  assert.equal(changed.items['common.stair.wall_tile'].amount,0);
  assert.equal(changed.items['common.stair.railing'].amount,0);
  assert.deepEqual(scope,result.input.villaScope);
  assert.notEqual(scope,result.input.villaScope);
  assert.equal(calculate(scope,source).result.totalAmount,result.totalAmount);
});

test('a checked balcony door requires an active balcony space under the existing room-count rule', () => {
  const rooms = { ...createDefaultRenovationInput().rooms, balcony: 0 };
  const {items} = calculate({baldoor: 'yes', baldoorArea: 10}, {rooms});
  assert.equal(items['balcony.door.sliding'].included, false);
  assert.equal(items['balcony.door.sliding'].amount, 0);
});

const tileId = 'living.wall.first_floor_tile';
const tvId = 'living.wall.tv_background';
const calibrated = { calibrationVersion: 2, firstFloorWallTile: 'yes', art: 'yes' };

function measuredFloors() {
  const { createMeasurementDraft } = require('../miniprogram/utils/renovation-geometry');
  const rooms = { bedroom: 1, living: 1, kitchen: 0, bathroom: 0, balcony: 0 };
  const floors = [{ area: 60, rooms }, { area: 60, rooms }];
  const input = { ...createDefaultRenovationInput(), floors, area: 120, floorCount: 2 };
  const measurement = createMeasurementDraft(input);
  measurement.mode = 'measured';
  for (const floor of measurement.floors) for (const room of floor.spaces) {
    Object.assign(room, { length: 6, width: 5, height: 3, doorArea: 2, windowArea: 4, tvBackgroundArea: room.type === 'living' ? 10 : 0 });
  }
  return { ...input, measurement };
}

test('实测空间以首层净墙减背景为贴砖上限，洞口与涂装量互斥，保留楼上和卧室', () => {
  const source = measuredFloors();
  const legacy = calculate({ firstFloorWallTile: 'yes' }, source);
  assert.equal(legacy.items[tileId], undefined);
  assert.equal(legacy.items['common.utilities.switch_wiring'].unit, '位');
  const base = calculate({ ...calibrated, firstFloorWallTile: 'no' }, source);
  const { items } = calculate({ ...calibrated, firstFloorWallTileArea: 50 }, source);
  assert.equal(items[tileId].quantity, 50);  // 66㎡毛墙 − 6㎡洞口 − 10㎡电视背景
  assert.equal(items[tileId].amount, 50 * 124);
  assert.equal(items[tileId].materialUnitPrice, 0);
  for (const id of ['primer', 'putty', 'latex', 'art_upgrade']) {
    assert.equal(items['living.wall.' + id].quantity, 60);  // 楼上净墙
    assert.equal(base.items['living.wall.' + id].quantity, 110);
    assert.deepEqual(items['bedroom.wall.' + id], base.items['bedroom.wall.' + id]);
  }
  assert.deepEqual(items[tvId], base.items[tvId]);
  assert.throws(() => calculate({ ...calibrated, firstFloorWallTileArea: 51 }, source), /50.*㎡/);
  assert.throws(() => calculate(calibrated, source, { quantities: { [tileId]: 51 } }), /50.*㎡/);
  const auto = calculate(calibrated, source);
  assert.equal(auto.items[tileId].quantity, 50);
  const edited = calculate({ ...calibrated, firstFloorWallTileArea: 20 }, source, { quantities: { [tileId]: 28, 'living.wall.latex': 110 } });
  assert.equal(edited.items[tileId].quantity, 28);
  assert.equal(edited.items['living.wall.latex'].quantity, 82);
  const noTv = calculate({ ...calibrated, firstFloorWallTileArea: 60 }, source, { excludedItems: [tvId] });
  assert.equal(noTv.items['living.wall.putty'].quantity, 60);
  const exclude = calculate(calibrated, source, { excludedItems: [tileId] });
  assert.equal(exclude.items['living.wall.latex'].quantity, 110);
  const noTile = calculate({ ...calibrated, firstFloorWallTile: 'pending', firstFloorWallTileArea: 'invalid' }, source);
  assert.equal(noTile.items[tileId].included, false);
});

test('普通户型的手填挂贴量可涵盖挑空及门厅过道，涂装最多扣完首层厅', () => {
  const { measurement, ...source } = measuredFloors();
  const full = calculate({ ...calibrated, firstFloorWallTileArea: 201 }, source);
  assert.equal(full.items[tileId].amount, 201 * 124);
  const auto = calculate(calibrated, source);
  const { resolveRenovationGeometry } = require('../miniprogram/utils/renovation-geometry');
  const upper = resolveRenovationGeometry({ ...source, floorCount: 1, area: 60, floors: source.floors.slice(1) }).metrics.byType.living;
  near(full.items['living.wall.latex'].quantity, upper.wallArea);
  near(auto.items[tileId].quantity, 60 * 749 / 600.01);
  const zero = calculate({ ...calibrated, firstFloorWallTileArea: '0' }, source);
  assert.equal(zero.items[tileId].amount, 0);
});

test('新版地面铺贴工料分算，三行水电按合同面积和箱数替换，开槽修补在拆改下独立', () => {
  const waterIDs = ['common.utilities.circuits', 'common.utilities.supply', 'common.utilities.electric_box'];
  for (const water of ['labor', 'full', 'off', 'pending']) {
    const { items, result } = calculate({ ...calibrated, water });
    assert.deepEqual(result.spaces.at(-1).groups[0].items.map(i => i.id), waterIDs);
    const [circuits, supply, box] = waterIDs.map(id => items[id]);
    assert.equal(circuits.quantity, result.input.area);
    assert.equal(supply.quantity, result.input.area);
    assert.equal(box.quantity, result.input.floorCount * 2);
    for (const i of [circuits, supply, box]) assert.equal(i.included, ['full', 'labor'].includes(water));
    if (water === 'labor') {
      assert.deepEqual([circuits, supply, box].map(i => [i.materialUnitPrice, i.laborAuxUnitPrice]), [[0, 60], [0, 30], [0, 100]]);
    }
    if (water === 'full') {
      near(circuits.materialUnitPrice, (399*60+438*65)/837);
      near(circuits.laborAuxUnitPrice, (399*50+438*30)/837);
      near(supply.materialUnitPrice, (399*45+438*50)/837);
      assert.equal(supply.laborAuxUnitPrice, 25);
      assert.equal(box.materialUnitPrice, 200);
      assert.equal(box.laborAuxUnitPrice, 150);
    }
    assert.equal(items['common.protection.channel_repair'].amount, 1800);
    for (const id of ['bedroom.floor.tile', 'living.floor.tile']) {
      near(items[id].materialUnitPrice, 147130 / (1861 * 1.125));
      assert.equal(items[id].laborAuxUnitPrice, 115);
    }
    assert.equal(items['bathroom.floor.tile'].laborAuxUnitPrice, 80);
  }
});

test('四份原单的入户门可独立取消或改量，使用原档次倍率和费用', () => {
  const id = 'common.openings.entrance_door';
  const legacy = calculate({});
  assert.equal(legacy.items[id], undefined);
  const normal = calculate(calibrated);
  assert.deepEqual(normal.items[id], {
    id, name: '入户门', unit: '樘', quantity: 1, materialUnitPrice: 13750,
    laborAuxUnitPrice: 0, amount: 13750, included: true,
  });
  assert.equal(calculate(calibrated, { standard: 'quality' }, { quantities: { [id]: 2 } }).items[id].amount, 33000);
  assert.equal(calculate(calibrated, {}, { excludedItems: [id] }).items[id].amount, 0);
});

test('旧版已存人工改量和费率开关按5f5d7ccc逐部位重算', () => {
  const { result } = calculate({ art: 'yes', water: 'labor', plaster: 'yes', plasterArea: '25' }, {}, {
    quantities: { 'common.utilities.switch_wiring': 125 }, fees: { tax: true, management: false },
  });
  assert.deepEqual(result.spaces.map(s => s.amount), [37409, 40193, 20561, 24500, 1428, 11555]);
  assert.deepEqual(result.fees.map(f => f.amount), [0, 5426, 4612]);
  assert.equal(result.totalAmount, 145684);
});

test('只有楼上有客餐厅时首层挂砖不能计价，手填旧值也不会影响楼上', () => {
  const source = { area: 100, floorCount: 2, floors: [
    { area: 50, rooms: { bedroom: 1 } }, { area: 50, rooms: { living: 1 } },
  ] };
  const selected = calculate({ ...calibrated, firstFloorWallTileArea: 'bad' }, source);
  const omitted = calculate({ ...calibrated, firstFloorWallTile: 'no' }, source);
  assert.equal(selected.items[tileId].included, false);
  assert.equal(selected.items[tileId].amount, 0);
  assert.equal(selected.result.totalAmount, omitted.result.totalAmount);
});

test('手填的全屋艺术漆是确定的净施工量，只在余墙不足时限量，未移给卧室', () => {
  const source = measuredFloors();
  const { items } = calculate({ ...calibrated, firstFloorWallTileArea: 50, artArea: '24' }, source);
  assert.equal(items['bedroom.wall.art_upgrade'].quantity, 12);
  assert.equal(items['living.wall.art_upgrade'].quantity, 12);
  const auto = calculate({ ...calibrated, firstFloorWallTileArea: 50, artArea: '' }, source);
  assert.equal(auto.items['living.wall.art_upgrade'].quantity, 60);
});
