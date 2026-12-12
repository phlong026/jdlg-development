// @ts-nocheck
'use strict';

const statuses = { completed: '已出图', running: '生成中', pending: '待生成', unavailable: '暂不可用' };
const secure = url => typeof url === 'string' && url.startsWith('https://') && url.length <= 8192 ? url : '';
const title = item => item.room && item.floor ? item.floor + ' · ' + item.room : item.label;

function marker(box) {
  if (!box) return '';
  const { x, y, width, height } = box;
  if (![x, y, width, height].every(Number.isFinite) || x < 0 || y < 0 || width <= 0 || height <= 0
    || x + width > 1 || y + height > 1) return '';
  const percent = value => Math.round(value * 10000) / 100 + '%';
  return 'left:' + percent(x) + ';top:' + percent(y) + ';width:' + percent(width) + ';height:' + percent(height);
}

// Only send the featured drawing and its exact page through setData. Never
// match a room to another plan by floor name.
function prepareDesign(snapshot, artifactView) {
  const progress = snapshot.design_progress;
  if (!progress || !Array.isArray(progress.items) || progress.total !== progress.items.length || !progress.total || progress.total > 256) return null;
  const items = progress.items, ids = new Map(), artifacts = new Map(), floors = new Set();
  let completed = 0, latest = null;
  const terminal = ['completed', 'failed', 'cancelled', 'cancel_requested'].includes(snapshot.status);
  for (const item of items) {
    if (!item || !item.id || typeof item.id !== 'string' || ids.has(item.id) || typeof item.label !== 'string'
      || !['color_plan', 'room_render'].includes(item.kind) || !Object.prototype.hasOwnProperty.call(statuses, item.status)) return null;
    ids.set(item.id, item);
    floors.add(item.floor || item.plan_id || item.id);
    if (item.status !== 'completed') continue;
    completed++;
    const output = item.artifact;
    if (output && /^art_[0-9a-f]{32}$/.test(output.artifact_id) && /^run_[0-9a-f]{32}$/.test(output.task_no)) {
      const art = artifactView(output);
      artifacts.set(art.artifact_id, art);
      const priority = (output.task_no === snapshot.task_no ? 2 : 0) + (item.kind === 'room_render' ? 1 : 0);
      const time = Date.parse(output.created_at) || 0;
      if (!latest || priority > latest.priority || (priority === latest.priority && time >= latest.time)) latest = { id: item.id, priority, time };
    }
  }
  if (completed !== progress.completed) return null;
  // A revision keeps the previous deliverable until the replacement settles.
  // Locate it by the user's selected source, never by a model-suggested title.
  const request = snapshot.intent.plan;
  const revising = !terminal && request.action === 'revise' && request.workflow === 'image' && snapshot.source_artifact
    && items.find(item => item.artifact && item.artifact.artifact_id === snapshot.source_artifact.artifact_id);
  const rows = items.map(item => ({
    id: item.id, label: title(item), status: item === revising ? 'running' : item.status,
    available: !!(item.status === 'completed' && item.artifact && artifacts.has(item.artifact.artifact_id)),
    state: item === revising ? '修改中' : terminal && item.status === 'running' ? '未完成' : statuses[item.status],
  }));
  const stages = [{ label: '解析图纸', value: floors.size + ' 层', status: 'completed' }];
  for (const [kind, label] of [['color_plan', '生成彩平'], ['room_render', '生成空间效果图']]) {
    const group = items.filter(item => item.kind === kind);
    if (!group.length) continue;
    const done = group.filter(item => item.status === 'completed').length;
    const running = !terminal && group.some(item => item === revising || item.status === 'running');
    const status = running ? 'running' : done === group.length ? 'completed' : 'pending';
    stages.push({ label, value: done + '/' + group.length, status });
  }
  const active = !terminal && items.find(item => item.status === 'running');
  const plans = items.filter(item => item.kind === 'color_plan');
  const drawn = plans.length && plans.every(item => item.status === 'completed') && plans.length === floors.size;
  let summary = '';
  if (revising) summary = '正在修改' + revising.label + '。';
  else if (active) {
    const current = active.room ? (active.floor || '') + active.room : active.label;
    summary = (drawn ? floors.size + ' 层彩平已完成，' : '') + '正在生成' + current + '。';
  } else if (completed === items.length) summary = '整套 ' + completed + ' 张图已生成。';
  else if (completed) summary = '已出 ' + completed + ' 张图，还剩 ' + (items.length - completed) + ' 张。';
  else summary = '已整理出 ' + items.length + ' 项出图需求。';

  function feature(id) {
    const item = ids.get(id), art = item && item.artifact && artifacts.get(item.artifact.artifact_id);
    if (!art || item.status !== 'completed') return null;
    const plan = ids.get(item.plan_id);
    const samePage = item.kind === 'room_render' && item.plan_id && item.id.split('R')[0] === item.plan_id
      && (!plan || (plan.kind === 'color_plan' && plan.floor === item.floor));
    const pair = samePage && plan && plan.artifact && artifacts.get(plan.artifact.artifact_id);
    const source = samePage && secure(progress.plans && progress.plans[item.plan_id]);
    const pairedURL = pair && (pair.preview_url || pair.thumbnail_url);
    const planURL = pairedURL || source || '';
    return { id, label: title(item), room: item.room || '', artifact: art, planURL,
      planID: pairedURL ? pair.artifact_id : '', planTask: pairedURL ? pair.task_no : '',
      boxStyle: planURL ? marker(item.box) : '' };
  }
  function view(selectedID) {
    const current = feature(selectedID) || (revising && feature(revising.id)) || (latest && feature(latest.id));
    let hint = '';
    if (revising && current && revising.id === current.id) hint = '下方为修改前的原图。';
    else if (active && current && current.room && !selectedID) hint = '先看看' + current.room + '的效果。';
    return { total: items.length, completed, stages, summary, hint, feature: current || null };
  }
  return { rows, artifacts, view, feature };
}

module.exports = { prepareDesign };
export {};
