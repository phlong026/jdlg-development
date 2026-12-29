// @ts-nocheck
'use strict';
const CONV = /^conv_[0-9a-f]{32}$/, RUN = /^run_[0-9a-f]{32}$/;
// A legacy completed run may still be asking for a quote or another batch.
const stages = { queued: '等待执行', validating: '校验资料中', preparing_files: '读取资料中', understanding: '理解需求中', waiting_tool: '准备工具中', executing_tool: '使用工具中', waiting_child_task: '等待处理结果', finalizing: '整理结果中', retry_waiting: '稍后继续', cancel_requested: '取消中', completed: '本轮结束', failed: '未完成', cancelled: '已取消' };
const states = {
  working:   { label: '进行中', action: '查看进度', filter: 'working' },
  waiting:   { label: '待确认', action: '去确认', filter: 'waiting' },
  partial:   { label: '部分完成', action: '查看缺项', filter: 'attention' },
  unknown:   { label: '结果待核实', action: '核对结果', filter: 'attention' },
  failed:    { label: '未完成', action: '查看原因', filter: 'attention' },
  completed: { label: '已完成', action: '查看成果', filter: 'ended' },
  cancelled: { label: '已取消', action: '查看记录', filter: 'ended' },
};
const has = (obj, key) => typeof key === 'string' && Object.prototype.hasOwnProperty.call(obj, key);

function taskSummary(item) {
  if (!item || typeof item.conversation_id !== 'string' || !CONV.test(item.conversation_id)
    || typeof item.last_run_task_no !== 'string' || !RUN.test(item.last_run_task_no) || !has(stages, item.last_run_status)) return null;
  const status = item.last_run_status, explicit = has(states, item.task_state);
  const pending = status === 'retry_waiting' && item.image_confirmation_pending === true;
  const state = pending ? 'waiting' : explicit ? item.task_state : has(states, status) ? status : 'working';
  const config = states[state];
  const result = item.has_deliverable === true || (item.has_deliverable == null && item.cover_artifact?.task_no === item.last_run_task_no);
  const title = typeof item.title === 'string' ? item.title.trim() : '';
  const total = item.design_total, done = item.design_completed ?? 0, retry = item.retry_count;
  const counts = [];
  if (Number.isSafeInteger(total) && total > 0 && total <= 10000 && Number.isSafeInteger(done) && done >= 0 && done <= total) {
    counts.push(done + '/' + total + ' 张');
  }
  if ((state === 'partial' || state === 'failed') && Number.isSafeInteger(retry) && retry > 0 && retry <= 10000) {
    counts.push(retry + ' 项可补做');
  }
  return {
    conversation_id: item.conversation_id, task_no: item.last_run_task_no,
    // Server titles can be truncated in the middle of a batch authorization.
    title: title.startsWith('空间核验 ') ? '核对效果图与原始户型' : title.startsWith('按计划出图 ') ? '按已确认的计划出图' : title.startsWith('整套出图 ') ? '按已确认的整套方案出图' : title.slice(0, 120) || '助手会话',
    icon: total > 0 ? 'image' : result ? 'file' : 'comment',
    status, task_state: state, status_label: pending ? '待确认绘图' : explicit && (state !== 'completed' || result) ? config.label : stages[status],
    filter: config.filter, progress: counts.join(' · '),
    action: state === 'completed' && !result ? '打开对话' : config.action,
    remind: state !== 'cancelled' && (state !== 'completed' || result),
  };
}

function taskURL(task) {
  return '/pages/agentdetail/agentdetail?conversation_id=' + task.conversation_id + '&task_no=' + task.task_no;
}

module.exports = { taskSummary, taskURL };
export {};
