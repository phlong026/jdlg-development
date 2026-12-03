'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function runtime() {
  let definition;
  const modals = [], actionSheets = [], toasts = [];
  const javascript = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8');
  const wx = {
    getStorageSync: () => 'designer-session', hideShareMenu() {},
    showModal(options) { modals.push(options); },
    showActionSheet(options) { actionSheets.push(options); },
    showToast(options) { toasts.push(options.title); },
  };
  vm.runInNewContext(javascript, {
    Page: value => { definition = value; },
    require: name => name.includes('collection-work-preview') ? require('../miniprogram/utils/collection-work-preview') : name.includes('collection-touch-drag') ? require('../miniprogram/utils/collection-touch-drag') : name.includes('protected-media') ? { resolveProtectedMediaURL: async value => value } : {},
    wx, Promise, Date, Math, Object, Array, Set, String, Number, Error, JSON, encodeURIComponent,
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values, callback) { Object.assign(this.data, values); if (callback) callback(); },
  });
  return { page, modals, actionSheets, toasts };
}

const child = { collection_id: 'child-a', title: '待移动子合集', parent_id: 'root-a', owner_id: 'owner-a', revision: 3, status: 'draft' };
const rootA = { collection_id: 'root-a', title: '当前主合集', parent_id: '', owner_id: 'owner-a', revision: 1, status: 'draft' };
const rootB = { collection_id: 'root-b', title: '目标主合集', parent_id: '', owner_id: 'owner-a', revision: 2, status: 'published' };

test('child move uses one visible target list, supports root, and confirms the selected destination', () => {
  const { page, actionSheets } = runtime();
  const changes = [];
  page.changeCollection = (...args) => changes.push(args);
  page.setData({ collections: [child, rootA, rootB] });

  page.moveCollection(child);
  assert.equal(actionSheets.length, 0);
  assert.equal(page.data.movePickerOpen, true);
  assert.deepEqual(Array.from(page.data.movePickerTargets, item => item.id), ['', 'root-b']);
  assert.equal(page.data.movePickerSelectedID, null);

  page.selectMoveCollectionTarget({ currentTarget: { dataset: { id: 'root-b' } } });
  page.confirmMoveCollection();
  assert.equal(page.data.movePickerOpen, false);
  assert.equal(changes.length, 1);
  assert.equal(changes[0][0].collection_id, 'child-a');
  assert.deepEqual(JSON.parse(JSON.stringify(changes[0][1])), { parent_id: 'root-b' });
});

test('a subtree moves when all descendants still fit within three levels and avoids its own descendants', () => {
  const { page } = runtime();
  page.setData({ collections: [child, rootA, rootB] });
  page.moveCollection(rootA);
  assert.deepEqual(Array.from(page.data.movePickerTargets, item => item.id), ['root-b']);
  const grand = { ...child, collection_id: 'grand', parent_id: 'child-a' };
  page.closeMoveCollectionPicker();
  page.setData({ collections: [child, rootA, rootB, grand] });
  page.moveCollection(rootA);
  assert.equal(page.data.movePickerOpen, false);
  page.moveCollection(grand);
  assert.deepEqual(Array.from(page.data.movePickerTargets, item => item.id).sort(), ['', 'root-a', 'root-b']);
});

test('stale revision, page hide, and account change cancel the picker without issuing a move', () => {
  const { page, toasts } = runtime();
  const changes = [];
  page.changeCollection = (...args) => changes.push(args);
  page.visible = true; page.epoch = 1;
  page.setData({ collections: [child, rootA, rootB] });
  page.moveCollection(child);
  page.selectMoveCollectionTarget({ currentTarget: { dataset: { id: 'root-b' } } });
  page.setData({ collections: [{ ...child, revision: 4 }, rootA, rootB] });
  page.confirmMoveCollection();
  assert.equal(changes.length, 0);
  assert.equal(page.data.movePickerOpen, false);
  assert.deepEqual(toasts, ['合集已更新，请重新选择']);

  page.setData({ collections: [child, rootA, rootB] });
  page.moveCollection(child);
  page.onHide();
  assert.equal(page.data.movePickerOpen, false);
  assert.equal(page.data.movePickerTargets.length, 0);

  const accountRuntime = runtime();
  accountRuntime.page.account = 'previous-account';
  accountRuntime.page.loadHome = () => {};
  accountRuntime.page.setData({ collections: [child, rootA, rootB] });
  accountRuntime.page.moveCollection(child);
  accountRuntime.page.onShow();
  assert.equal(accountRuntime.page.data.movePickerOpen, false);
  assert.equal(accountRuntime.page.data.movePickerTargets.length, 0);
});

test('move destination UI is an in-page scrollable sheet with explicit selection and confirmation', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /wx:if="\{\{movePickerOpen\}\}"/);
  assert.match(template, /scroll-view scroll-y class="move-picker-list"/);
  assert.match(template, /bindtap="selectMoveCollectionTarget"/);
  assert.match(template, /bindtap="confirmMoveCollection"/);
  assert.doesNotMatch(template, />更多位置…</);
});
