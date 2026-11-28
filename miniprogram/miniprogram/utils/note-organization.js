'use strict';

function canOrganize(item) {
  return !!item && !!item.content_id && !!item.owner_id && !item.read_only
    && item.status !== 'deleted' && item.status !== 'revoked'
    && !String(item.content_id).startsWith('legacy:');
}

function noteReference(item) {
  return { content_id: item.content_id, content_version: Number(item.content_version ?? (item.status === 'draft' ? 0 : item.version)) || 0 };
}

function collectionRows(collections, expanded = {}, search = '', owner = '') {
  const available = collections.filter(item => item.status !== 'deleted' && (!owner || item.owner_id === owner));
  const childrenByParent = new Map();
  for (const item of available) {
    if (!item.parent_id || item.status === 'revoked') continue;
    if (!childrenByParent.has(item.parent_id)) childrenByParent.set(item.parent_id, []);
    childrenByParent.get(item.parent_id).push(item);
  }
  const query = String(search).trim().toLocaleLowerCase();
  const rows = [];
  for (const parent of available.filter(item => !item.parent_id)) {
    const children = childrenByParent.get(parent.collection_id) || [];
    const matches = item => !query || (parent.title + ' / ' + item.title).toLocaleLowerCase().includes(query);
    const visibleChildren = children.filter(matches);
    if (query && !parent.title.toLocaleLowerCase().includes(query) && !visibleChildren.length) continue;
    const open = !!query || !!expanded[parent.collection_id];
    rows.push({ ...parent, depth: 0, path_title: parent.title, has_children: children.length > 0, expanded: open, disabled: parent.status === 'revoked', can_create: parent.status !== 'revoked' });
    if (open) visibleChildren.forEach(child => rows.push({ ...child, depth: 1, path_title: parent.title + ' / ' + child.title, has_children: false }));
  }
  return rows;
}

function collectionMutation(collections, notes, selectedIDs, mode) {
  const selected = new Set(selectedIDs), ids = new Set(notes.map(item => item.content_id));
  const changes = [];
  for (const collection of collections) {
    if (collection.status === 'revoked' || collection.status === 'deleted') continue;
    if (mode !== 'membership' && !selected.has(collection.collection_id)) continue;
    const present = (collection.items || []).some(item => ids.has(item.content_id));
    const allPresent = notes.every(note => (collection.items || []).some(item => item.content_id === note.content_id && Number(item.content_version) === noteReference(note).content_version));
    let operation = '';
    if (mode === 'remove' && selected.has(collection.collection_id) && present) operation = 'remove';
    if (mode === 'add' && selected.has(collection.collection_id) && !allPresent) operation = 'add';
    if (mode === 'membership') {
      if (selected.has(collection.collection_id) && !allPresent) operation = 'add';
      else if (!selected.has(collection.collection_id) && present) operation = 'remove';
    }
    if (operation) changes.push({ collection_id: collection.collection_id, expected_revision: collection.revision, operation });
  }
  return { items: notes.map(noteReference), changes };
}

function validateCollectionMutation(input, collections) {
  if (input.changes.length > 20) return '每次最多调整20个合集，请分批保存';
  for (const change of input.changes) {
    if (change.operation !== 'add') continue;
    const collection = collections.find(item => item.collection_id === change.collection_id);
    const ids = new Set((collection?.items || []).map(item => item.content_id));
    input.items.forEach(item => ids.add(item.content_id));
    if (ids.size > 500) return '“' + collection.title + '”最多容纳500篇笔记，请减少所选内容';
  }
  return '';
}

function validateTagAddition(selectedIDs, assignments, notes) {
  if (selectedIDs.length > 20) return '每次最多操作20个标签';
  for (const note of notes) {
    const current = assignments.find(item => item.content_id === note.content_id);
    if (new Set((current?.tag_ids || []).concat(selectedIDs)).size > 20) return '部分笔记添加后将超过20个标签，请减少所选标签';
  }
  return '';
}

function tagRows(tags, assignments, notes) {
  const selected = new Set(notes.map(item => item.content_id));
  return tags.map(tag => ({ ...tag, existing_count: assignments.filter(item => selected.has(item.content_id) && (item.tag_ids || []).includes(tag.tag_id)).length }));
}

module.exports = { canOrganize, noteReference, collectionRows, collectionMutation, tagRows, validateCollectionMutation, validateTagAddition };
