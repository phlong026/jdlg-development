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

// Keep list and detail labels on the same Beijing calendar as date filters.
function displayTime(value) {
  if (!value) return '';
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return String(value);
  return new Date(time + 8 * 3600000).toISOString().slice(0, 16).replace('T', ' ');
}

function compactTime(value, now = Date.now()) {
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return '--';
  const day = ms => Math.floor((ms + 8 * 3600000) / 86400000);
  const days = day(now) - day(time);
  const label = displayTime(value);
  return (days === 0 ? '今天' : days === 1 ? '昨天' : label.slice(5,10)) + ' ' + label.slice(-5);
}

// The legacy API uses zero for page views without a valid visible segment.
// Only display a measured zero when the source explicitly confirms it.
function visitDuration(ms, available) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0 || available === false) return '未采集';
  if (ms === 0) return available === true ? '0秒' : '未采集';
  if (ms < 1000) return '不足1秒';
  const total = Math.round(ms / 1000);
  const minutes = Math.floor(total / 60), seconds = total % 60;
  return minutes ? minutes + '分' + (seconds ? seconds + '秒' : '') : seconds + '秒';
}

function visitEnvironmentNote(runtime) {
  try {
    const version = runtime.getAccountInfoSync().miniProgram.envVersion;
    if (version === 'trial' || version === 'develop') {
      return (version === 'trial' ? '体验版' : '开发版') + '的公共页面浏览事件不计入正式统计。';
    }
  } catch (_) { /* Do not infer the runtime from the device. */ }
  return '';
}

module.exports = { visitorPresentation, displayTime, compactTime, visitDuration, visitEnvironmentNote };
