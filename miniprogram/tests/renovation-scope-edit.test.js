const test = require('node:test');
const assert = require('node:assert/strict');
const { createDefaultRenovationInput, estimateRenovation } = require('../miniprogram/utils/renovation-pricing');
const { writeRenovationReport, readRenovationReport } = require('../miniprogram/utils/renovation-report');

function item(quote, id) {
  return quote.spaces.flatMap(space => space.groups.flatMap(group => group.items)).find(line => line.id === id);
}

function resultPage(t, villaScope, selections = {}) {
  const storage = new Map([['token', 'local'], ['userInfo', { id: 42 }]]);
  const messages = [];
  global.wx = {
    getStorageSync: key => storage.get(key),
    setStorageSync: (key, value) => storage.set(key, value),
    showToast: event => messages.push(event.title),
  };
  let page;
  global.Page = config => { page = { ...config, data: { ...config.data }, setData(values) { Object.assign(this.data, values); } }; };
  const pagePath = require.resolve('../miniprogram/pages/renovationbudget/result');
  delete require.cache[pagePath];
  require(pagePath);
  t.after(() => { delete global.Page; delete global.wx; delete require.cache[pagePath]; });
  const input = { ...createDefaultRenovationInput(), villaScope };
  writeRenovationReport(estimateRenovation(input, selections), selections);
  page.onLoad();
  const open = id => page.onItemEdit({ detail: { item: item(page.data.record.report.renovation, id) } });
  return { page, input, messages, open };
}

test('an unavailable scope row cannot save a zero override or silently drop subsequent work', async t => {
  const id = 'common.base.plaster';
  const { page, open, input, messages } = resultPage(t, { plaster: 'pending' }, { excludedItems: [id] });
  open(id);
  assert.equal(page.data.itemDrawerVisible, false);
  assert.match(messages.pop(), /施工范围/);
  await page.applyItemEdit({id, quantity: 0, included: true});
  assert.equal(readRenovationReport().selections.quantities, undefined);
  const restored = readRenovationReport();
  restored.input.villaScope.plaster = 'yes';
  const active = estimateRenovation(restored.input, {});
  assert.ok(item(active, id).amount > 0);
  assert.equal(input.villaScope.plaster, 'pending');
  writeRenovationReport(estimateRenovation(restored.input, restored.selections), restored.selections);
  page.loadReport(); open(id);
  assert.equal(page.data.itemDrawerVisible, true); // Direct exclusion of eligible work remains reversible.
  page.onItemIncludedChange({ detail: { value: ['included'] } });
  await page.confirmItemEdit();
  assert.equal(item(readRenovationReport().report.renovation, id).amount, item(active, id).amount);
});

test('a supplier window quote stays one package across previous overrides, tap editing and removal/reinclusion', async t => {
  const id = 'common.openings.window_quote';
  const {page, open} = resultPage(t, {window: 'yes', windowQuote: 20000}, { quantities: {[id]: 2} });
  assert.equal(item(page.data.report.renovation, id).amount, 20000);
  open(id);
  assert.equal(page.data.editingQuantityLocked, true);
  page.onItemQuantityInput({ detail: { value: '2' } });
  assert.equal(page.data.editingQuantity, '1');
  page.onItemIncludedChange({ detail: { value: [] } });
  await page.confirmItemEdit();
  assert.equal(item(readRenovationReport().report.renovation, id).amount, 0);
  assert.equal(readRenovationReport().selections.quantities[id], undefined);
  open(id);
  page.onItemIncludedChange({ detail: { value: ['included'] } });
  await page.confirmItemEdit();
  assert.equal(item(readRenovationReport().report.renovation, id).amount, 20000);
});
