'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const model = require('../miniprogram/utils/note-organization');
const script = require('node:path').join(__dirname, '../miniprogram/components/note-organization/note-organization.js');
const tick = () => new Promise(resolve => setImmediate(resolve));
function runtime(api, mode = 'add') {
  let definition, token = 'account-a';
  vm.runInNewContext(fs.readFileSync(script, 'utf8'), {
    Component: value => { definition = value; }, require: name => name.endsWith('/note-organization') ? model : api,
    wx: { getStorageSync: () => token, showToast() {}, showModal() {} },
    Set, Map, Array, Object, String, Number, Promise, Error,
  });
  const events = [];
  const props = { visible: true, mode, items: [{ content_id: 'note-first', content_version: 1, owner_id: 'owner-a' }], scopeOwner: '' };
  const instance = { ...definition.methods, properties: props, data: { ...JSON.parse(JSON.stringify(definition.data)), ...props },
    setData(patch) { Object.assign(this.data, patch); }, triggerEvent(name, detail) { events.push({ name, detail }); } };
  return { instance, events, switchAccount: () => { token = 'account-b'; } };
}
const root = { collection_id: 'root-first', title: '案例', owner_id: 'owner-a', revision: 2, items: [] };
test('creating a child retains other selected destinations and checks the new child', async () => {
  const { instance } = runtime({ listAllCollections: async () => ({ items: [root] }), mutationKey: () => 'create-key',
    saveCollection: async input => ({ collection_id: 'child-new', title: input.title, parent_id: input.parent_id, owner_id: input.owner_id, revision: 1, items: [] }) });
  await instance.open();
  instance.toggleCollection({ currentTarget: { dataset: { id: 'root-first' } } });
  instance.startCreate({ currentTarget: { dataset: { parent: 'root-first' } } });
  instance.setCreateName({ detail: { value: '庭院' } });
  await instance.saveCreated();
  assert.deepEqual(Array.from(instance.data.selectedIDs), ['root-first', 'child-new']);
  assert.equal(instance.data.creating, false);
});
test('late creation after account switch cannot populate a picker or emit completion', async () => {
  let finish;
  const { instance, events, switchAccount } = runtime({ listAllCollections: async () => ({ items: [root] }), mutationKey: () => 'create-key',
    saveCollection: () => new Promise(resolve => { finish = resolve; }) });
  await instance.open(); instance.startCreate({ currentTarget: { dataset: {} } }); instance.setCreateName({ detail: { value: '庭院' } });
  const pending = instance.saveCreated(); await tick(); switchAccount();
  finish({ collection_id: 'child-new', owner_id: 'owner-a', revision: 1, items: [] }); await pending;
  assert.equal(instance.data.collections.length, 1);
  assert.equal(events.length, 0);
});
test('batch removal sends only chosen destinations and preserves original note references', async () => {
  const calls = [];
  const { instance, events } = runtime({ listAllCollections: async () => ({ items: [{ ...root, items: [{ content_id: 'note-first', content_version: 1 }] }] }),
    organizeCollections: async input => { calls.push(input); return { affected_count: 1 }; } }, 'remove');
  await instance.open(); instance.toggleCollection({ currentTarget: { dataset: { id: 'root-first' } } }); await instance.apply();
  assert.equal(calls.length, 1); assert.equal(calls[0].changes[0].operation, 'remove');
  assert.equal(calls[0].items[0].content_id, 'note-first');
  assert.equal(events[0].name, 'complete');
});

test('auto-select creation rejects a twenty-first tag before creating a persistent label', async () => {
  let creates = 0;
  const tags = Array.from({ length: 20 }, (_, index) => ({ tag_id: 'tag-' + index, name: '标签' + index }));
  const { instance } = runtime({ listContentTags: async () => ({ items: tags }), contentTagAssignments: async () => ({ items: [] }), mutationKey: () => 'new-tag-key', createContentTag: async () => { creates++; return { tag_id: 'new-tag', name: '庭院' }; } }, 'tags-add');
  await instance.open(); instance.setData({ selectedIDs: tags.map(tag => tag.tag_id) }); instance.renderRows();
  instance.startCreate({ currentTarget: { dataset: {} } }); instance.setCreateName({ detail: { value: '庭院' } }); await instance.saveCreated();
  assert.equal(creates, 0); assert.match(instance.data.error, /20/); assert.equal(instance.data.selectedIDs.length, 20);
});

test('auto-select creation rejects a twenty-first collection change before persisting a directory', async () => {
  let creates = 0;
  const collections = Array.from({ length: 20 }, (_, index) => ({ ...root, collection_id: 'collection-' + index }));
  const { instance } = runtime({ listAllCollections: async () => ({ items: collections }), mutationKey: () => 'new-collection-key', saveCollection: async () => { creates++; return { ...root, collection_id: 'new-collection' }; } });
  await instance.open(); instance.setData({ selectedIDs: collections.map(item => item.collection_id) }); instance.renderRows();
  instance.startCreate({ currentTarget: { dataset: {} } }); instance.setCreateName({ detail: { value: '庭院' } }); await instance.saveCreated();
  assert.equal(creates, 0); assert.match(instance.data.error, /20/); assert.equal(instance.data.selectedIDs.length, 20);
});
