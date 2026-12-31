'use strict';

// A reopened detail page in the same WeChat process can query the original
// command. Do not persist CRM identifiers or customer fields to device storage.
const pending=new Map();
function key(access,id) {
  if (!access?.userId || !access.organizationId || !id) return '';
  return [access.organizationId,access.userId,id].join('/');
}
function receipt(access,id) {
  return pending.get(key(access,id)) || '';
}
function remember(access,id,command) {
  const scope=key(access,id);
  if (!scope) return;
  if (command) pending.set(scope,command);
  else pending.delete(scope);
}
module.exports={receipt,remember};
