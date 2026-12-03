const test = require('node:test');
const assert = require('node:assert/strict');
const { dropAt } = require('../miniprogram/utils/collection-touch-drag');
const rows = [
  { collection_id: 'a', owner_id: 'me' },
  { collection_id: 'b', owner_id: 'me' },
  { collection_id: 'a1', owner_id: 'me', parent_id: 'a' },
  { collection_id: 'c', owner_id: 'them' },
];
const rect = id => ({ top: 100, bottom: 160, left: 0, right: 320, dataset:{id} });
const hit = (source, id, y) => dropAt(rows, source, [rect(id)], {clientX:150,clientY:y});
test('row edges order siblings, a folder center accepts a child and invalid targets do not move anything', () => {
  assert.deepEqual(hit(rows[1], 'a', 103), {id:'a', mode:'before'});
  assert.deepEqual(hit(rows[1], 'a', 157), {id:'a', mode:'after'});
  assert.deepEqual(hit(rows[1], 'a', 130), {id:'a', mode:'inside'});
  assert.deepEqual(hit(rows[2], 'b', 130), {id:'b', mode:'inside'});
  assert.deepEqual(hit(rows[0], 'b', 130), {id:'b', mode:'inside'});
  assert.equal(hit(rows[0], 'a1', 130), null);
  assert.equal(hit(rows[2], 'a', 130), null);
  assert.equal(hit(rows[1], 'c', 130), null);
  assert.equal(hit(rows[1], 'b', 130), null);
});
