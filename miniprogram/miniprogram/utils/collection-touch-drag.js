'use strict';

function dropAt(collections, source, rects, point) {
  const rect = rects.find(box => point.clientY >= box.top && point.clientY <= box.bottom &&
    point.clientX >= box.left && point.clientX <= box.right);
  if (!rect) return null;
  const id = rect.dataset.id;
  const target = collections.find(item => item.collection_id === id);
  if (!target || id === source.collection_id || target.owner_id !== source.owner_id || target.status === 'deleted') return null;
  const fraction = (point.clientY - rect.top) / (rect.bottom - rect.top);
  const sameParent = (source.parent_id || '') === (target.parent_id || '');
  if (sameParent && (fraction <= .28 || fraction >= .72 || target.parent_id)) {
    return { id, mode: fraction < .5 ? 'before' : 'after' };
  }
  if (!target.parent_id && target.status !== 'revoked' && source.parent_id !== id &&
      !collections.some(item => item.parent_id === source.collection_id && item.status !== 'deleted')) {
    return { id, mode: 'inside' };
  }
  return null;
}

module.exports = { dropAt };
