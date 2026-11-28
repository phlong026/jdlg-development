'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const organization = require('../miniprogram/utils/note-organization');

const notes = [{ content_id: 'note-first', version: 2, status: 'published', owner_id: 'owner-a' }, { content_id: 'note-second', version: 0, status: 'draft', owner_id: 'owner-a' }];
const collections = [
  { collection_id: 'root-first', title: '自建房案例', owner_id: 'owner-a', revision: 3, items: [] },
  { collection_id: 'child-first', parent_id: 'root-first', title: '两层别墅', owner_id: 'owner-a', revision: 4, items: [{ content_id: 'note-first', content_version: 1 }] },
  { collection_id: 'root-second', title: '客户参考', owner_id: 'owner-a', revision: 5, items: [] },
];

test('choosing a child does not create an extra parent membership and adds a draft by reference', () => {
  const input = organization.collectionMutation(collections, notes, ['child-first'], 'add');
  assert.deepEqual(input.changes, [{ collection_id: 'child-first', expected_revision: 4, operation: 'add' }]);
  assert.deepEqual(input.items, [{ content_id: 'note-first', content_version: 2 }, { content_id: 'note-second', content_version: 0 }]);
});

test('membership saves remove deselected destinations and preserve selected ones atomically', () => {
  const input = organization.collectionMutation(collections, [notes[0]], ['root-second'], 'membership');
  assert.deepEqual(input.changes, [
    { collection_id: 'child-first', expected_revision: 4, operation: 'remove' },
    { collection_id: 'root-second', expected_revision: 5, operation: 'add' },
  ]);
});

test('removing only targets chosen collections containing a selected note', () => {
  const input = organization.collectionMutation(collections, notes, ['child-first', 'root-second'], 'remove');
  assert.deepEqual(input.changes, [{ collection_id: 'child-first', expected_revision: 4, operation: 'remove' }]);
});

test('search matches child paths while keeping the parent context and owner isolation', () => {
  const rows = organization.collectionRows(collections, {}, '两层', 'owner-a');
  assert.deepEqual(rows.map(row => [row.collection_id, row.depth, row.path_title]), [
    ['root-first', 0, '自建房案例'], ['child-first', 1, '自建房案例 / 两层别墅'],
  ]);
  assert.equal(organization.collectionRows(collections, {}, '', 'other-owner').length, 0);
});

test('mixed tag ownership reports counts without treating partial ownership as all selected', () => {
  const rows = organization.tagRows([{ tag_id: 'style', name: '新中式' }, { tag_id: 'yard', name: '庭院' }], [
    { content_id: 'note-first', tag_ids: ['style', 'yard'] }, { content_id: 'note-second', tag_ids: ['style'] },
  ], notes);
  assert.deepEqual(rows.map(row => [row.tag_id, row.existing_count]), [['style', 2], ['yard', 1]]);
});

test('read-only legacy entries cannot be sent to native note mutations', () => {
  assert.equal(organization.canOrganize({ ...notes[0], read_only: true }), false);
  assert.equal(organization.canOrganize({ ...notes[0], status: 'revoked' }), false);
  assert.equal(organization.canOrganize(notes[1]), true);
});

test('saving an already checked destination replaces an older pinned version with the current note version', () => {
  const input = organization.collectionMutation(collections, [notes[0]], ['child-first'], 'membership');
  assert.deepEqual(input.changes, [{ collection_id: 'child-first', expected_revision: 4, operation: 'add' }]);
});

test('active children remain reachable beneath a revoked, non-selectable parent', () => {
  const items = collections.map(item => item.collection_id === 'root-first' ? { ...item, status: 'revoked' } : item);
  const rows = organization.collectionRows(items, { 'root-first': true }, '', 'owner-a');
  assert.equal(rows.find(row => row.collection_id === 'root-first').disabled, true);
  assert.equal(rows.find(row => row.collection_id === 'root-first').can_create, false);
  assert.equal(rows.find(row => row.collection_id === 'child-first').depth, 1);
  assert.equal(organization.collectionMutation(items, [notes[0]], ['child-first'], 'membership').changes.some(change => change.collection_id === 'root-first'), false);
});

test('capacity validation counts unique notes and preserves existing tag capacity', () => {
  const full = { ...collections[0], items: Array.from({ length: 500 }, (_, i) => ({ content_id: 'existing-' + i })) };
  assert.match(organization.validateCollectionMutation({ items: [{ content_id: 'new-note' }], changes: [{ collection_id: full.collection_id, operation: 'add' }] }, [full]), /500/);
  assert.equal(organization.validateCollectionMutation({ items: [{ content_id: 'existing-1' }], changes: [{ collection_id: full.collection_id, operation: 'add' }] }, [full]), '');
  const assignments = [{ content_id: notes[0].content_id, tag_ids: Array.from({ length: 20 }, (_, i) => 'tag-' + i) }];
  assert.match(organization.validateTagAddition(['new-tag'], assignments, [notes[0]]), /20/);
  assert.equal(organization.validateTagAddition(['tag-1'], assignments, [notes[0]]), '');
});
