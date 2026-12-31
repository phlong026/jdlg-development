'use strict';
const stages = { new: '待跟进', following: '跟进中', paused: '暂停跟进', won: '已成交', invalid: '已归档' };
const intents = { high: '高意向', medium: '中意向', low: '低意向' };
const sources = { manual: '手工报备', wecom: '企业微信', miniprogram: '小程序' };
const nextActions = { contact: '联系', quotation: '报价', drawing: '出图' };
const pad = n => String(n).padStart(2, '0');
function localTime(value) {
  if (!value) return '';
  const t = new Date(Date.parse(value) + 8 * 3600000);
  if (!Number.isFinite(t.getTime())) return '';
  return t.getUTCFullYear() + '-' + pad(t.getUTCMonth() + 1) + '-' + pad(t.getUTCDate()) +
    ' ' + pad(t.getUTCHours()) + ':' + pad(t.getUTCMinutes());
}
function planTime(c) {
  const time = localTime(c.nextFollowupAt);
  const label = Object.prototype.hasOwnProperty.call(nextActions, c.nextAction) && nextActions[c.nextAction];
  return time && label ? time + ' · ' + label : time;
}
function present(c) {
  const name = String(c.name || '').trim() || '未命名客户';
  const canFollow = ['new','following','paused'].includes(c.stage) && !['won','archived'].includes(c.lifecycle);
  const next = canFollow && c.stage !== 'paused' && planTime(c);
  const overdue = !!next && Date.parse(c.nextFollowupAt) < Date.now();
  return { ...c, name, initial: Array.from(name)[0], stageText: stages[c.stage] || '待确认',
    intentText: intents[c.intent] || '', sourceText: sources[c.addedTimeSource] || '其他来源',
    last: localTime(c.lastFollowupAt), expires: localTime(c.protectionExpiresAt), canFollow,
    plan: next ? (overdue ? '已逾期 · ' : '下次跟进 · ') + next : canFollow && c.stage !== 'paused' ? '未安排下次跟进' : '',
    overdue };
}
module.exports = { stages, intents, sources, localTime, present, nextActions, planTime };
