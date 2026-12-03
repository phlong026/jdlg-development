'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const model = require('../miniprogram/utils/note-organization');
function runtime(api = {}) {
  const context = { module: { exports: {} }, require: name => name === './note-organization' ? model : api,
    wx: { showToast() {} }, Set, Map, Array, String, Number, Promise };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/utils/workbench-organization.js'), 'utf8'), context);
  const mixin = context.module.exports;
  const notes = [1, 2].map(n => ({ content_id: 'note-' + n, owner_id: 'owner-a', status: 'draft', version: 0 }));
  const page = { ...mixin.methods, _epoch: 1, _visible: true,
    data: { ...JSON.parse(JSON.stringify(mixin.data)), items: notes, visibleItems: notes, context: { can_manage: true } },
    current(epoch) { return epoch === this._epoch && this._visible; },
    setData(patch) { Object.assign(this.data, patch); },
    filterItems() { this.data.visibleItems = this.decorateOrganizationRows(this.data.items); } };
  return page;
}
test('floating add/remove actions enter note selection instead of navigating or mutating content', () => {
  const page = runtime();
  page.startOrganization({ currentTarget: { dataset: { mode: 'remove' } } });
  assert.equal(page.data.organizing, true); assert.equal(page.data.organizeMode, 'remove');
  assert.equal(page.data.organizationVisible, false);
  page.toggleOrganizationNote('note-1'); page.continueOrganization();
  assert.equal(page.data.organizationVisible, true);
  assert.equal(page.data.organizationItems[0].content_id, 'note-1');
});
test('selection and private organization metadata are reset when the page is hidden or account changes', () => {
  const page = runtime(); page.startOrganization({ currentTarget: { dataset: { mode: 'add' } } }); page.toggleOrganizationNote('note-1');
  page.resetOrganization();
  assert.equal(page.data.selectedNoteIDs.length, 0); assert.equal(page.data.organizationVisible, false);
  assert.equal(page.data.organizationItems.length, 0); assert.equal(page.data.organizationTags.length, 1);
});
test('a late metadata result cannot change the next account list', async () => {
  let finish;
  const page = runtime({ listContentTags: () => new Promise(resolve => { finish = resolve; }), contentTagAssignments: async () => ({ items: [] }) });
  const pending = page.loadOrganizationMetadata(1); page._epoch = 2;
  finish({ items: [{ tag_id: 'old-tag', name: '旧账号' }] }); await pending;
  assert.equal(page.data.organizationCatalogReady, false);
});

test('unknown classification never presents all notes as unassigned during a failed filter', () => {
  const page = runtime();
  page.setData({ unassignedOnly: true, organizationCatalogReady: false }); page.filterItems();
  assert.equal(page.data.visibleItems.length, 0);
  page.setData({ unassignedOnly: false }); page.filterItems();
  assert.equal(page.data.visibleItems.length, 2);
});

test('a failed tag assignment request leaves the catalog usable to clear an active tag', async () => {
  const page = runtime({
    listContentTags: async () => ({ items: [{ tag_id: 'villa', name: '别墅' }] }),
    contentTagAssignments: async () => { throw new Error('标签关联读取失败'); },
  });
  page.data.tagFilter = 'villa';
  page._listTagResult = 'villa';
  let reloads = 0;
  page.load = () => { reloads++; };
  await page.loadOrganizationMetadata(1, true);
  assert.equal(page.data.organizationMetadataError, '标签关联读取失败');
  assert.equal(page.data.organizationCatalogReady, true);
  assert.equal(page.data.organizationTags[page.data.tagFilterIndex].name, '别墅');
  assert.equal(page.data.visibleItems.length, 2);
  page.setTagFilter({ detail: { value: 0 } });
  assert.equal(page.data.tagFilter, '');
  assert.equal(reloads, 1);
});
