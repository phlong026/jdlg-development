'use strict';

const assert = require('node:assert/strict');
const { run } = require('../v3-page-verification/verify-native.cjs');
const { cases } = require('../v3-page-verification/page-cases.json');

const mode = process.argv[4];
assert.ok(['estimated', 'measured', 'no'].includes(mode), '模式为 estimated、measured 或 no');
const actualTileArea = { A: 176, B: 201, C: 200, D: 172 };
const scenarioCases = cases.map(input => ({
  ...input,
  scope: { ...input.scope, firstFloorWallTile: mode === 'no' ? 'no' : 'yes' },
}));

run({
  cases: scenarioCases,
  pendingCount: 9,
  async beforeGenerate({mini,page,sample,get,setInput,showInScroll,shot}) {
    const selector = '#v3-firstFloorWallTileArea';
    if (mode === 'no') {
      assert.equal(await page.$(selector), null, '不计入时收起墙砖面积栏');
      return;
    }
    const area = await get(page,selector);
    assert.equal(await area.value(), '', '自动估算的面积栏应为空');
    if (mode === 'measured') await setInput(area,actualTileArea[sample.sample]);
    if (sample.sample === 'A') {
      await showInScroll(page,await get(page,'#v3-firstFloorWallTile-yes'),50);
      await shot(mini,'wall-area');
    }
  },
  async afterReport({mini,page,sample,report,showInScroll,shot}) {
    if (sample.sample !== 'A' || mode === 'no') return;
    const tabs = await report.$$('.space-tab');
    await showInScroll(page,tabs[1]);
    await tabs[1].tap();
    await page.waitFor(250);
    const groups = await report.$$('.group');
    for (const group of groups) {
      const button = await group.$('.group-head');
      if (!(await button.text()).includes('墙面')) continue;
      if (!await group.$('.items')) await button.tap();
      await showInScroll(page,button);
      await shot(mini,'living-wall');
      break;
    }
  },
  verifyRecord(sample,record) {
    const renovation = record.report.renovation;
    assert.equal(record.input.villaScope.calibrationVersion,2);
    const scope = record.input.villaScope;
    const wall = renovation.spaces.find(space => space.id === 'living').groups.find(group => group.id === 'wall');
    const byId = Object.fromEntries(wall.items.map(item => [item.id,item]));
    const tile = byId['living.wall.first_floor_tile'];
    assert.equal(tile.included, mode !== 'no');
    const expected = mode === 'no' ? 0 : mode === 'estimated' ? sample.floors[0].area * 749 / 600.01 : actualTileArea[sample.sample];
    assert.ok(Math.abs(tile.quantity - expected) < 0.00001, '墙砖工程量应按所选口径保留');
    assert.equal(tile.materialUnitPrice,0);
    assert.equal(tile.laborAuxUnitPrice,124);
    assert.equal(tile.amount,Math.round(expected * 124));
    if (mode === 'measured') assert.equal(Number(scope.firstFloorWallTileArea),expected);
    const paint = {};
    for (const suffix of ['primer','putty','latex','art_upgrade','tv_background']) {
      const item = byId['living.wall.'+suffix];
      paint[suffix] = {quantity:item.quantity,amount:item.amount,included:item.included};
    }
    const bedroom = renovation.spaces.find(space => space.id === 'bedroom');
    return {mode,firstFloorBilledArea:sample.floors[0].area,quotedTileArea:actualTileArea[sample.sample],
      tileQuantity:tile.quantity,tileAmount:tile.amount,paint,bedroomAmount:bedroom.amount};
  },
}).catch(error=>{console.error(error);process.exitCode=1});
