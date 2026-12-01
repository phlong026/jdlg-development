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
