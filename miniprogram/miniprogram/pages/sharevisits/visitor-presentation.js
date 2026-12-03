'use strict';

function visitorPresentation(visitor = {}) {
  const key = visitor.visitor_key || '';
  const account = /^u:([1-9]\d*)$/.exec(key);
  const state = visitor.identity_state || (account ? 'identified' : 'anonymous');
  if (state === 'deleted') {
    return { nickname: '已删除账号', identity_state: state, identity_label: '账号已删除', avatar: '', can_copy_name: false };
  }
  if (state !== 'identified' || !account) {
    // 小程序、网页和服务端备用随机访问标识分别是 48 位 hex、32 位 hex 和 32 位 base64url。
    const randomKey = /^a:(?:[a-f\d]{48}|[\w-]{32})$/i.test(key);
    const nickname = randomKey ? '匿名访客 · 访问编号 …' + key.slice(-6) : '匿名访客';
    return { nickname, identity_state: 'anonymous', identity_label: '匿名访问', avatar: '', can_copy_name: false };
  }
  const name = (visitor.nickname || '').trim();
  const fallback = '用户 #' + account[1] + ' · 未设置昵称';
  return { nickname: name || fallback, identity_state: state, identity_label: '已登录账号', avatar: visitor.avatar_url || '', can_copy_name: !!name };
}

module.exports = { visitorPresentation };
