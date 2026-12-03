'use strict';

const MAX_DEPTH = 3;

function collectionHierarchy(collections) {
  const folders = new Map(collections.filter(row => row.status !== 'deleted').map(row => [row.collection_id, row]));
  const children = new Map();
  for (const row of folders.values()) {
    const parent = row.parent_id || '';
    if (!children.has(parent)) children.set(parent, []);
    children.get(parent).push(row);
  }
  const paths = new Map();
  const heights = new Map();
  function visit(folder, ancestors) {
    if (ancestors.length >= MAX_DEPTH || paths.has(folder.collection_id)) return 0;
    const path = ancestors.concat(folder);
    paths.set(folder.collection_id, path);
    let height = 1;
    for (const child of children.get(folder.collection_id) || []) {
      height = Math.max(height, 1 + visit(child, path));
    }
    heights.set(folder.collection_id, height);
    return height;
  }
  for (const folder of children.get('') || []) visit(folder, []);
  function canCreate(parent) {
    const path = parent && paths.get(parent.collection_id);
    return !!path && path.length < MAX_DEPTH && parent.status !== 'revoked';
  }
  function canMove(source, target) {
    if (!source || source.status === 'revoked' || !paths.has(source.collection_id)) return false;
    if (!target) return !!source.parent_id;
    const path = paths.get(target.collection_id);
    return canCreate(target) && target.owner_id === source.owner_id && source.parent_id !== target.collection_id &&
      !path.some(row => row.collection_id === source.collection_id) && path.length + heights.get(source.collection_id) <= MAX_DEPTH;
  }
  return { children, paths, canCreate, canMove };
}

function dropAt(collections, source, rects, point, hierarchy) {
  const rect = rects.find(box => point.clientY >= box.top && point.clientY <= box.bottom &&
    point.clientX >= box.left && point.clientX <= box.right);
  if (!rect) return null;
  const id = rect.dataset.id;
  const target = collections.find(item => item.collection_id === id);
  if (!target || id === source.collection_id || target.owner_id !== source.owner_id || target.status === 'deleted' || source.status === 'revoked') return null;
  const fraction = (point.clientY - rect.top) / (rect.bottom - rect.top);
  if ((source.parent_id || '') === (target.parent_id || '') && (fraction <= .28 || fraction >= .72)) {
    return { id, mode: fraction < .5 ? 'before' : 'after' };
  }
  return (hierarchy || collectionHierarchy(collections)).canMove(source, target) ? { id, mode: 'inside' } : null;
}

module.exports = { collectionHierarchy, dropAt };
