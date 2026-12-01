'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const crypto = require('node:crypto');
const automator = require('miniprogram-automator');
const { cases } = require('./page-cases.json');

const [endpoint, output] = process.argv.slice(2);
if (!endpoint || !output || new URL(endpoint).hostname !== '127.0.0.1') {
  throw new Error('请使用专用本地微信模拟器并传入其 WebSocket 地址及输出目录');
}
const formRoute = '/pages/renovationbudget/index';
const resultRoute = '/pages/renovationbudget/result';
const round = x => Number(x.toFixed(2));

async function get(page, selector) {
  await page.waitFor(selector);
  const el = await page.$(selector);
  assert.ok(el, selector);
  return el;
}
async function setInput(el, n) {
  await el.input(String(n));
  assert.equal(Number(await el.value()), n);
}
function money(text) {
  const n = text.replace(/[,，]/g, '').match(/-?\d+(?:\.\d+)?/);
  assert.ok(n, '无法识别金额 ' + text);
  return Number(n[0]);
}
async function rangeAmount(page, key) {
  const raw = await (await get(page,'#v3-'+key)).text();
  const half = raw.length / 2;
  const text = Number.isInteger(half) && raw.slice(0,half) === raw.slice(half) ? raw.slice(0,half) : raw;
  return money(text);
}
async function waitRoute(mini, route) {
  for (let i = 0; i < 70; i++) {
    const page = await mini.currentPage();
    if (page?.path === route.slice(1)) return page;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error('未进入 ' + route);
}
async function shot(mini, filename) {
  await mini.screenshot({path:path.join(output, filename + '.png')});
}
async function showInScroll(page, el, margin = 26) {
  const viewport = await get(page, '.page-scroll');
  const target = (await el.offset()).top - (await viewport.offset()).top + Number(await viewport.property('scrollTop')) - margin;
  await viewport.scrollTo(0, Math.max(0,target));
  await page.waitFor(200);
}
async function homeEntry(mini, area) {
  const home = await mini.reLaunch('/pages/index/index');
  await get(home, '.quick-project--urban');
  const intro = await home.$('.home-intro-close');
  if (intro) await intro.tap();
  await (await home.$('.quick-project--urban')).tap();
  const region = await get(home, '.quick-region');
  assert.match(await region.text(), /请选择/);
  await setInput(await home.$('.quick-area-input'), area);
  const button = await home.$('.quick-estimate');
  assert.equal(await button.text(), '继续填写');
  await button.tap();
  await home.waitFor(1700);
  assert.equal((await mini.currentPage()).path, 'pages/index/index');
  await region.trigger('change', {value:[0,0]});
  await home.waitFor(180);
  assert.match(await region.text(), /福建\s*\/\s*泉州/);
  const card = await home.$('.cost-estimator');
  await mini.pageScrollTo(Math.max(0,(await card.offset()).top + Number(await home.scrollTop()) - 90));
  await home.waitFor(200);
  await shot(mini,'home-area');
  await (await get(home,'.quick-estimate')).tap();
  const form = await waitRoute(mini,formRoute);
  assert.equal(form.query.area,String(area));
  assert.equal(decodeURIComponent(form.query.city),'泉州');
  return form;
}
async function fillFloors(page, source) {
  const select = await get(page, '#v3-floors');
  await select.trigger('change', {value:source.floors.length - 1});
  await page.waitFor(180);
  assert.match(await select.text(),new RegExp(source.floors.length+'层'));
  await (await get(page,'.floor-controls .floor-link')).tap();
  for (const [i, floor] of source.floors.entries()) {
    await (await page.$$('.floor-tab'))[i].tap();
    await setInput(await get(page,'.floor-content input'),floor.area);
    const rows = await page.$$('.floor-room');
    assert.equal(rows.length,5);
    for (const [j, row] of rows.entries()) {
      const field = await row.$('.counter > text');
      const previous = Number(await field.text());
      const buttons = await row.$$('button');
      const difference = floor.rooms[j] - previous;
      for (let n = 0; n < Math.abs(difference); n++) await buttons[difference > 0 ? 1 : 0].tap();
      assert.equal(Number(await field.text()),floor.rooms[j],source.sample + ' 第' + (i + 1) + '层房型');
    }
  }
  await (await get(page,'.floor-actions .primary')).tap();
  await page.waitFor(150);
  assert.equal(await page.$('.floor-drawer'),null,'分层设置未确认');
}
async function fillForm(mini, sample, scenario) {
  const page = sample.sample === 'A' ? await homeEntry(mini,sample.area) : await mini.reLaunch(formRoute);
  const input = await get(page,'#v3-area');
  if (sample.sample === 'A') assert.equal(Number(await input.value()),sample.area);
  else {
    const region = await page.$('picker');
    await region.trigger('change',{value:[0,0]});
    await page.waitFor(180);
    assert.match(await region.text(), /福建\s*\/\s*泉州/);
    await setInput(input,sample.area);
  }
  const range = {};
  for (const key of ['low','central','high']) {
    range[key]=await rangeAmount(page,key);
    assert.equal(range[key],sample.range[key]);
  }
  if (sample.sample==='A') {
    await showInScroll(page,input);
    await shot(mini,'area-range');
  }
  if (scenario.afterRange) await scenario.afterRange({mini,page,sample,range,get,money,rangeAmount,waitRoute,resultRoute});
  await (await get(page,'.segmented.two .segment')).tap();
  await fillFloors(page,sample);
  const style=await get(page,'.chips .chip');
  assert.equal(await style.text(),'现代简约');
  await style.tap();
  const standards=await page.$$('.segmented.three .segment');
  assert.deepEqual(await Promise.all(standards.map(el=>el.text())),['经济型','标准型','品质型']);
  await standards[1].tap();
  assert.match(await standards[1].attribute('class'),/selected/);
  const generate=await get(page,'#v3-generate');
  assert.equal(await generate.text(),'生成报价');
  if (sample.sample==='A') {
    await showInScroll(page,style);
    await shot(mini,'original-form');
  }
  await (await get(page,'#v3-scope')).tap();
  if (sample.sample === 'A') {
    const notes = await Promise.all((await page.$$('.floor-summary')).map(node=>node.text()));
    assert.ok(notes.includes((scenario.pendingCount ?? 8) + ' 项待确认，暂未计价'));
    await showInScroll(page,await get(page,'#v3-scope'));
    await shot(mini,'scope-pending');
  }
  await setInput(await get(page,'#v3-spans'),sample.spans);
  for (const [key,value] of Object.entries(sample.scope)) {
    const choice=await get(page,'#v3-'+key+'-'+value);
    await choice.tap();
    assert.match(await choice.attribute('class'),/selected/,key);
  }
  if (scenario.beforeGenerate) await scenario.beforeGenerate({mini,page,sample,get,setInput,showInScroll,shot});
  await generate.tap();
  return {range, reportPage:await waitRoute(mini,resultRoute)};
}
async function readReport(mini,page,sample,range,scenario) {
  const report=await get(page,'renovation-report');
  const total=money(await (await report.$('.total-meta')).text());
  const engineering=money(await (await report.$('.ring-hole')).text());
  const fees={};
  for (const row of await report.$$('.fee-row')) {
    const [name,raw]=await Promise.all((await row.$$('text')).map(t=>t.text()));
    fees[name]=raw.includes('未计入')?0:money(raw);
  }
  assert.equal(total,engineering+Object.values(fees).reduce((s,v)=>s+v,0));
  await shot(mini,'detail-'+sample.sample);
  const spaces=[];
  const tabs=await report.$$('.space-tab');
  assert.equal(tabs.length,6);
  for (let index = 0; index < tabs.length; index++) {
    const tab = (await report.$$('.space-tab'))[index];
    const name = await tab.text();
    await tab.tap();
    let count, subtotal;
    for (let attempt = 0; attempt < 20; attempt++) {
      const head = await report.$('.space-head');
      [count,subtotal] = await Promise.all((await head.$$('text')).map(t=>t.text()));
      if (count.startsWith(name+' · ')) break;
      if (attempt === 8) await (await report.$$('.space-tab'))[index].tap();
      await page.waitFor(100);
    }
    assert.ok(count.startsWith(name+' · '),'实际打开空间应为'+name+'，读取到'+count);
    const groups=[];
    for (const group of await report.$$('.group')) {
      const button=await group.$('.group-head');
      const [name,price]=await Promise.all((await button.$$('text')).map(t=>t.text()));
      if (!await group.$('.items')) await button.tap();
      const items=[];
      for (const line of await group.$$('.item')) {
        const fields=(await line.text()).split('\n').map(v=>v.trim()).filter(Boolean);
        assert.equal(fields.length,4,'工程明细应包含名称、数量、单价、金额：'+fields);
        items.push(fields);
      }
      groups.push({name,amount:money(price),items});
      if (!scenario.afterReport && sample.sample === 'A' && name === '楼梯工程') {
        await showInScroll(page,button);
        await shot(mini,'common-items-A');
      }
    }
    const amount=money(subtotal);
    assert.equal(amount,groups.reduce((sum,g)=>sum+g.amount,0),name+' 各工种与空间小计');
    spaces.push({name,count,amount,groups});
  }
  assert.equal(engineering,spaces.reduce((sum,s)=>sum+s.amount,0),'六空间工程费');
  if (scenario.afterReport) await scenario.afterReport({mini,page,sample,report,showInScroll,shot});
  return {sample:sample.sample,range,total,engineering,fees,workbook:sample.workbook,quotation:sample.quotation,
    differenceFromWorkbook:round(total-sample.workbook),differenceFromQuotation:round(total-sample.quotation),spaces};
}
function verifySavedItems(result,record) {
  const saved = record.report.renovation;
  assert.equal(saved.pricingVersion, 'renovation-itemized-v3');
  assert.equal(saved.totalAmount, result.total);
  let verified = 0;
  for (const [i,space] of saved.spaces.entries()) {
    const display = result.spaces[i];
    assert.equal(space.name, display.name);
    assert.equal(space.amount, display.amount);
    for (const [j,group] of space.groups.entries()) {
      assert.equal(group.name,display.groups[j].name);
      assert.equal(group.items.length,display.groups[j].items.length);
      for (const [k,item] of group.items.entries()) {
        const [name,quantity,price,amount] = display.groups[j].items[k];
        assert.equal(name,item.name);
        assert.equal(quantity,Number(item.quantity.toFixed(3))+item.unit,name+' 的显示工程量');
        const unitPrice = item.materialUnitPrice + item.laborAuxUnitPrice;
        assert.equal(Number(price),Number(unitPrice.toFixed(6)));
        const expected = item.included ? Math.round(item.quantity * unitPrice) : 0;
        assert.equal(expected,money(amount),name+' 按原始工程量复算');
        assert.equal(item.amount,money(amount));
        verified++;
      }
    }
  }
  assert.equal(verified,88);
}
async function run(scenario = {}) {
  await fs.mkdir(output,{recursive:true});
  const mini=await automator.connect({wsEndpoint:endpoint});
  const profile={id:977335,nickname:'模拟器验收',avatar:'https://example.org/simulator-avatar.png'};
  const localSession=crypto.randomUUID();
  const results=[];
  let isolated = false;
  try {
    const keys=(await mini.callWxMethod('getStorageInfoSync')).keys;
    assert.ok(!keys.includes('token')&&!keys.includes('userInfo'),'须使用独立空白的模拟器项目');
    await mini.mockWxMethod('request',{statusCode:200,data:{code:0,data:profile}});
    isolated = true;
    await mini.callWxMethod('setStorageSync','token',localSession);
    await mini.callWxMethod('setStorageSync','userInfo',profile);
    for(const sample of scenario.cases ?? cases) {
      console.log('开始样本 '+sample.sample);
      const {range,reportPage}=await fillForm(mini,sample,scenario);
      const result=await readReport(mini,reportPage,sample,range,scenario);
      const record=await mini.callWxMethod('getStorageSync','renovationBudgetResult:'+profile.id);
      verifySavedItems(result,record);
      if (scenario.verifyRecord) result.checks = await scenario.verifyRecord(sample,record,result);
      if (process.env.RENOVATION_PRIVATE_EXPORT) await fs.writeFile(path.join(process.env.RENOVATION_PRIVATE_EXPORT,sample.sample+'.json'),JSON.stringify({input:record.input,report:record.report},null,2)+'\n');
      results.push(result);
      console.log(sample.sample+' 工程费 '+result.engineering+'，总价 '+result.total);
    }
    await fs.writeFile(path.join(output,'page-results.json'),JSON.stringify({route:resultRoute,results},null,2)+'\n');
  } finally {
    if (isolated) {
      for (const key of ['token','userInfo','renovationBudgetResult:'+profile.id]) await mini.callWxMethod('removeStorageSync',key);
      await mini.restoreWxMethod('request');
    }
    await mini.disconnect();
  }
}
module.exports = {run};
if (require.main === module) run().catch(error=>{console.error(error);process.exitCode=1});
