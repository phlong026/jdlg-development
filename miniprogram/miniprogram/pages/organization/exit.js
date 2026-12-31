'use strict';
const {id} = require('./presentation');
const labels = {
  inventory:'停用前盘点', preview:'确认交接范围', processing:'交接处理中', unknown:'办理结果待核对',
  rejected:'本次未执行', review:'有事项待核对', failed:'有事项未完成', ready:'交接核对完成', disabled:'成员已停用', reactivated:'成员已复启',
};
const statuses = {
  pending:'待办理', processing:'处理中', review:'待核对', failed:'未完成', success:'已完成', transferred:'已转接',
  verified:'已核对', checked:'已核对', retained:'已保留', skipped:'无需转接', closed:'已结束', completed:'已完成', succeeded:'已完成',
};
const list = value => Array.isArray(value) ? value : [];
const count = n => Number.isSafeInteger(n) && n >= 0;
function presentExit(raw,user,queried=false) {
  if (!user || id(raw?.user_id)!==user || !Object.prototype.hasOwnProperty.call(labels,raw.state)) {
    throw Error('交接记录与当前成员不一致，请重新核对');
  }
  const {state,name,used_seats,seat_limit,seat_enabled,customers,tasks,consultations,tickets,callbacks,
    operation_id,business_no,to_name,target_customers,crm_done,consult_done,block_reason,message} = raw;
  const blocked = !!block_reason || raw.can_handover === false;
  const counts = [customers,tasks,consultations,tickets,callbacks].every(count);
  const zero = counts && !customers && !tasks && !consultations && !tickets && !callbacks;
  const needsRecipient = raw.needs_recipient === true || !!(customers || tasks);
  const recipients = [{user_id:0,label:'请选择接收人'}];
  if (state==='inventory') {
    for (const candidate of list(raw.recipients)) {
      const target = id(candidate.user_id);
      if (!target || target===user || !candidate.name) continue;
      recipients.push({user_id:target,label:candidate.name + (candidate.group_name ? ' · '+candidate.group_name : '')+' · ID '+target});
    }
  }
  const canResume = !blocked && !!operation_id &&
    (state==='processing' || (raw.retryable===true && (['review','failed'].includes(state) || state==='unknown' && queried)));
  const canFinish = !blocked && state==='ready' && !!operation_id && counts && (crm_done===true || zero) &&
    (consultations===0 || consult_done===consultations);
  const items = list(raw.items).map(x=>({key:x.key,number:x.consultation_no || '原单待核对',status:x.status,label:statuses[x.status] || '待核对',
    attempts:x.attempts,message:x.message || ''}));
  return {
    reason:raw.reason || '',user_id:user, name, state, title:labels[state], blocked, block_reason, counts, zero, needsRecipient, recipients,
    message:state==='rejected' ? '原预览已失效，本次未执行，请重新核对。' : message,
    used_seats, seat_limit, seat_enabled, customers, tasks, consultations, tickets, callbacks, items,
    operation_id, business_no, to_name, target_customers, crm_done, consult_done,
    capacity: !count(used_seats) ? '待核对' : used_seats+' / '+(raw.unlimited_seats || !seat_limit ? '不限' : seat_limit),
    full:!raw.unlimited_seats && seat_limit>0 && used_seats>=seat_limit,
    receivingTotal: count(target_customers) && count(customers) ? target_customers+customers : null,
    canResume, canFinish, canPreview:!blocked && state==='inventory' && counts,
  };
}
function exitInput(data,action,preview) {
  const {exit:d,exitReason,exitRecipient,exitSeat} = data;
  if (!d || d.blocked) return;
  const reason = exitReason.trim();
  const key = ()=>'exit-'+Date.now().toString(36)+'-'+Math.random().toString(36).slice(2,12);
  if (action==='preview' && d.canPreview) {
    const to = d.needsRecipient ? d.recipients[exitRecipient]?.user_id : 0;
    if (d.needsRecipient && !to) throw Error('请选择本机构的有效接收人');
    if (!reason) throw Error('请填写停用原因');
    return {operation_id:key(),to_user_id:to,reason};
  }
  if (action==='start' && d.state==='preview' && preview?.preview_token && preview.operation_id===d.operation_id) return preview;
  if ((action==='finish' && d.canFinish) || (action==='resume' && d.canResume)) return {operation_id:d.operation_id};
  if (action==='reactivate' && d.state==='disabled') {
    if (!reason) throw Error('请填写复启原因');
    if (exitSeat && d.full) throw Error('名额已满，暂不能开通设计业务');
    return {operation_id:key(),reason,enable_seat:exitSeat};
  }
}
module.exports = {presentExit,exitInput};
