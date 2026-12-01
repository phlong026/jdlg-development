'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {cases} = require('../v3-page-verification/page-cases.json');
const priorPage = require('../v3-page-verification/evidence/page-results.json').results;
const directory = process.argv[2];
const read = key => JSON.parse(fs.readFileSync(path.join(directory,key+'.json'),'utf8')).results;
const [control,estimated,measured] = ['no','estimated','measured'].map(read);
const close = (a,b,message) => assert.ok(Math.abs(a-b)<0.00001,message+' '+a+' / '+b);
const round6 = n => Math.round(n * 1e6) / 1e6;
const round2 = n => Number(n.toFixed(2));

// 独立重算这四份房间均为估算模式、首层各有一个客餐厅、层高 3m 的可涂净墙。
function firstLivingNet(sample) {
  const floor = sample.floors[0];
  assert.equal(floor.rooms[1],1);
  const weights = [12,20,8,5,6];
  const roomArea = round6(floor.area * 20 / floor.rooms.reduce((s,n,i)=>s+n*weights[i],0));
  const length = Math.sqrt(roomArea*1.5);
  const width = roomArea/length;
  const background = width*3;
  const openings = 0.9*2.1 + 1.5*Math.min(Math.max(0.4*width,0.6),1.8);
  const rawWall = 2*(length+width)*3;
  return {gross:round6(rawWall)-round6(background),net:round6(rawWall-openings)-round6(background)};
}

const summary=cases.map((sample,i)=>{
  const off=control[i], auto=estimated[i], actual=measured[i];
  const first=firstLivingNet(sample);
  for(const r of [auto,actual]) {
    assert.equal(r.sample,sample.sample);
    const deduction=Math.min(first.net,r.checks.tileQuantity*first.net/first.gross);
    for(const key of ['primer','putty','latex']) close(off.checks.paint[key].quantity-r.checks.paint[key].quantity,deduction,key+' 首层扣减');
    assert.deepEqual(off.checks.paint.tv_background,r.checks.paint.tv_background);
    if(off.checks.paint.art_upgrade.included) close(off.checks.paint.art_upgrade.quantity-r.checks.paint.art_upgrade.quantity,deduction,'艺术漆与已贴砖净面互斥');
    // 其他五空间应逐项一致，而不仅是小计相等。
    assert.deepEqual(off.spaces.filter(s=>s.name!=='客餐厅'),r.spaces.filter(s=>s.name!=='客餐厅'));
  }
  assert.equal(priorPage[i].sample,sample.sample);
  return {sample:sample.sample,quotation:sample.quotation,previousPageTotal:priorPage[i].total,previousWorkbook:sample.workbook,controlTotal:off.total,
    estimatedTotal:auto.total,measuredTotal:actual.total,estimatedTileArea:round2(auto.checks.tileQuantity),
    measuredTileArea:actual.checks.tileQuantity,estimatedTileAmount:auto.checks.tileAmount,measuredTileAmount:actual.checks.tileAmount,
    firstLivingNet:round2(first.net),livingLatexNo:round2(off.checks.paint.latex.quantity),
    livingLatexEstimated:round2(auto.checks.paint.latex.quantity),livingLatexMeasured:round2(actual.checks.paint.latex.quantity),
    estimatedDiffToQuotation:round2(auto.total-sample.quotation),measuredDiffToQuotation:round2(actual.total-sample.quotation),
    estimatedPercentToQuotation:round2(100*(auto.total/sample.quotation-1)),
    measuredPercentToQuotation:round2(100*(actual.total/sample.quotation-1)),
    estimatedDiffToOldWorkbook:round2(auto.total-sample.workbook),measuredDiffToOldWorkbook:round2(actual.total-sample.workbook)};
});
fs.writeFileSync(path.join(directory,'comparison.json'),JSON.stringify(summary,null,2)+'\n');
