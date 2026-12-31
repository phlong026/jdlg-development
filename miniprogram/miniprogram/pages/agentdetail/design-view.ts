// @ts-nocheck
'use strict';

const statuses = { completed: '已出图', running: '生成中', pending: '待生成', unavailable: '暂不可用', failed: '可补做', unknown: '待核实' };
const roomChecks = { pass: '空间已核对', review: '空间待核实', repair: '发现空间问题' };
const visualGrades = { A: '视觉通过', B: '基本符合，需复核', C: '视觉待核', D: '结构冲突' };
const facingLabels = { a: '面向图上', b: '面向图右', c: '面向图下', d: '面向图左', unknown: '朝向待核' };
const frameLabels = { match: '镜头符合规划', different: '镜头与规划不同', uncertain: '镜头待核' };
const dimensionLabels = { checked: '原图尺寸链已核对', unverified: '原图尺寸链未核实', conflict: '原图尺寸链冲突' };
const jointLabels = { pass: '联合通过', review: '联合待核', conflict: '联合冲突' };
const acceptanceLabels = { pass: '空间验收通过', review: '证据不足，需补充', conflict: '空间冲突', pending: '空间验收待核实' };

function displayNote(note, limit) {
  if (typeof note !== 'string') return '';
  const value = note.trim();
  return value && Array.from(value).length <= limit && !/[\u0000-\u001f\u007f]/.test(value) ? value : '';
}

// A camera's visual score and the PDF's availability cannot sign off a room.
function acceptanceDisplay(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const { status, required, covered, views, verified } = raw;
  if (!['pass', 'review', 'conflict'].includes(status)
    || ![required, covered, views, verified].every(n => Number.isSafeInteger(n) && n >= 0)
    || covered > required || verified > views
    || (status === 'pass' && (!required || !views || required !== covered || views !== verified))) return null;
  const metrics = [];
  if (required) metrics.push('构件覆盖 ' + covered + '/' + required);
  if (views) metrics.push('镜头通过 ' + verified + '/' + views);
  return { status, evidence: metrics.join(' · '), notes: raw.notes };
}

function workflowDisplay(progress, rows) {
  const waiting = progress.room_workflow === 'awaiting_evidence', controlled = progress.room_workflow === 'controlled';
  const rooms = rows.filter(row => row.kind === 'room_render');
  if (!waiting && !controlled && !rooms.some(row => row.acceptance)) return null;
  const labels = [];
  const conflict = rooms.some(row => row.acceptance === 'conflict');
  const passed = !waiting && rooms.length > 0 && rooms.every(row => row.acceptance === 'pass');
  if (conflict) labels.push(acceptanceLabels.conflict);
  if (waiting) labels.push('待补资料');
  else if (rooms.some(row => row.acceptance === 'review')) labels.push(acceptanceLabels.review);
  if (!labels.length) labels.push(passed ? acceptanceLabels.pass :
    rooms.some(row => row.status !== 'completed') ? '空间自动预检' : acceptanceLabels.pending);
  return { label: labels.join(' · '), status: conflict ? 'repair' : passed ? 'pass' : 'review',
    note: waiting || controlled ? displayNote(progress.room_workflow_note, 512) : '' };
}

function visualDisplay(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const { grade, score, coverage, facing, framing, dimensions, joint } = raw;
  const known = (options, key) => typeof key === 'string' && Object.prototype.hasOwnProperty.call(options, key);
  if (![score, coverage].every(n => Number.isInteger(n) && n >= 0 && n <= 100)
    || !known(visualGrades, grade) || !known(facingLabels, facing) || !known(frameLabels, framing)
    || !known(dimensionLabels, dimensions) || (joint !== undefined && !known(jointLabels, joint))) return null;
  return {
    grade: grade + ' · ' + visualGrades[grade],
    metrics: '一致性 ' + score + ' 分 · 证据覆盖 ' + coverage + '%',
    camera: facingLabels[facing] + ' · ' + frameLabels[framing],
    checks: dimensionLabels[dimensions] + (joint ? ' · ' + jointLabels[joint] : ''),
  };
}

const secure = url => typeof url === 'string' && url.startsWith('https://') && url.length <= 8192 ? url : '';
function title(item) {
  const name = item.room && item.floor ? item.floor + ' · ' + item.room : item.label;
  if (!item.view_index || !validDelivery(item)) return name;
  // Keep the camera number visible even when a long room name is truncated.
  const lens = '镜头 ' + item.view_index + '/' + item.view_count;
  const suffix = '（' + lens + '）';
  return lens + ' · ' + (name.endsWith(suffix) ? name.slice(0, -suffix.length) : name);
}

function marker(box) {
  if (!box) return '';
  const { x, y, width, height } = box;
  if (![x, y, width, height].every(Number.isFinite) || x < 0 || y < 0 || width <= 0 || height <= 0
    || x + width > 1 || y + height > 1) return '';
  const percent = value => Math.round(value * 10000) / 100 + '%';
  return 'left:' + percent(x) + ';top:' + percent(y) + ';width:' + percent(width) + ';height:' + percent(height);
}

const validTarget = id => /^D[1-9][0-9]{0,2}P[1-9][0-9]{0,2}(R[1-9][0-9]{0,2})?$/.test(id);
const validToken = token => typeof token === 'string' && /^[0-9a-f]{32}$/.test(token);

function validDelivery({ id, kind, view_index: index, view_count: count }) {
  if (!index && !count) return validTarget(id);
  const base = id.slice(0, -2);
  return kind === 'room_render' && (count === 2 || count === 3)
    && Number.isInteger(index) && index >= 1 && index <= count && id.endsWith('V' + index)
    && base.includes('R') && validTarget(base);
}

function isBatchCommand(prompt) {
  const [command, token] = String(prompt || '').trim().split(/\s+/, 2);
  return (command === '按计划出图' || command === '整套出图' || command === '空间核验') && validToken(token);
}

// The raw authorization only belongs in the frozen request, not in a chat
// bubble, conversation history, or an editable composer after reconnecting.
function displayPrompt(prompt, design) {
  const text = String(prompt || '').trim();
  if (text.startsWith('空间核验 ') || (text.startsWith('空间核验') && isBatchCommand(text))) {
    return text.split(/\s+/)[2] === '0' ? '检查效果图与原始户型的一致性' : '核验空间并按授权修复问题图';
  }
  if (text.startsWith('整套出图 ') || (text.startsWith('整套出图') && isBatchCommand(text))) return '按已确认的整套方案出图';
  if (!isBatchCommand(prompt)) return prompt || '';
  const ids = prompt.trim().split(/\s+/).slice(2);
  const labels = ids.map(id => design && design.rows.find(row => row.id === id));
  return ids.length && ids.length <= 3 && labels.every(Boolean)
    ? '按计划出图 · ' + labels.map(row => row.label).join('、')
    : '按已确认的计划出图';
}


const reviewLabels = {
  ready: '空间一致性检查', checking: '核对原始户型', repairing: '局部重绘中', rechecking: '复核重绘结果',
  publishing: '正在重新编排方案册', completed: '空间核验完成', needs_review: '有空间待核实', stopped: '空间核验已暂停',
};
const issueLabels = { repair: '待修正', uncertain: '待核实', repairing: '重绘中', repaired: '已修正', unresolved: '未通过' };

// Keep the server-issued authorization outside page data, like the batch token.
function prepareReview(snapshot, rows) {
  const raw = snapshot.design_progress.spatial_review;
  if (!raw || snapshot.intent.plan.workflow !== 'design_document' || snapshot.intent.plan.expected_output !== 'pdf'
    || !Object.prototype.hasOwnProperty.call(reviewLabels, raw.status) || !Number.isSafeInteger(raw.total)
    || raw.total < 1 || raw.total > rows.length || !rows.every(row => row.status === 'completed')) return null;
  const { status, total, checked = 0, repaired = 0, attempts = 0 } = raw;
  // Attempts reset with each new budget. Repaired rooms carry over between batches.
  if (![checked, repaired, attempts].every(n => Number.isSafeInteger(n) && n >= 0) || checked > total || repaired > total || attempts > 3) return null;
  const issues = [];
  for (const issue of Array.isArray(raw.issues) ? raw.issues.slice(0, total) : []) {
    const row = issue && rows.find(item => item.id === issue.target_id);
    if (!row || !Object.prototype.hasOwnProperty.call(issueLabels, issue.status)) continue;
    issues.push({ id: row.id, label: row.label, state: issueLabels[issue.status], available: row.available,
      reason: typeof issue.reason === 'string' ? issue.reason.slice(0, 160) : '' });
  }
  const { review_token: token, repair_count: count, unit_stones: unit, max_stones: max } = raw;
  const offer = ['ready', 'needs_review', 'stopped', 'completed'].includes(status)
    && ['completed', 'cancelled', 'failed'].includes(snapshot.status) && validToken(token)
    && !snapshot.usage?.unknown && snapshot.error_code !== 'provider_outcome_unknown'
    && Number.isSafeInteger(count) && count >= 0 && count <= 3 && Number.isSafeInteger(unit) && unit >= 0
    && Number.isSafeInteger(max) && max === count * unit ? { token, count, unit, max } : null;
  return { offer, view: { status, title: reviewLabels[status], total, checked, repaired, attempts, issues,
    running: ['checking', 'repairing', 'rechecking', 'publishing'].includes(status) } };
}

function batchEstimate(info, count, price) {
  if (!info || !Number.isSafeInteger(info.balance) || !Number.isSafeInteger(info.daily_remaining)) {
    return '余额与额度未获取。绘图之外的模型用量另计。';
  }
  const batches = Math.ceil(count / 3);
  const balance = '余额 ' + info.balance + ' 灵石' + (price > info.balance ? '（余额不足）' : '');
  const duration = count && Number.isSafeInteger(info.seconds_per_image) && info.seconds_per_image > 0
    ? '按近期记录估算，绘图约 ' + Math.ceil(info.seconds_per_image * count / 60) + ' 分钟'
    : '暂未估算耗时';
  const remaining = '近 24 小时还可运行 ' + info.daily_remaining + ' 次';
  const need = count ? '，出图至少 ' + batches + ' 批' + (batches > info.daily_remaining ? '（额度不足）' : '') : '';
  return balance + '。' + remaining + need + '。' + duration + '，不含排队和成册。模型用量另计。';
}

function prepareBatch(snapshot, rows, itemsByID) {
  if (snapshot.design_progress.sample_pending === true) return null;
  const { batch_token: token, unit_stones: unit } = snapshot.design_progress;
  if (!['completed', 'failed', 'cancelled'].includes(snapshot.status) || !validToken(token)
    || !Number.isSafeInteger(unit) || unit < 0 || !Number.isSafeInteger(unit * 3)) return null;
  const eligible = rows.filter(row => row.status === 'pending' || row.status === 'failed');
  if (!eligible.length || !eligible.every(row => validDelivery(itemsByID.get(row.id)))) return null;
  const failures = eligible.filter(row => row.status === 'failed');
  const allowed = new Set(eligible.map(row => row.id));
  const { full_batch_token: fullToken, full_batch_count: count, full_batch_max_stones: cost } = snapshot.design_progress;
  const full = validToken(fullToken) && count === eligible.length && Number.isSafeInteger(cost) && cost === count * unit
    && rows.every(row => row.status === 'completed' || allowed.has(row.id))
    && !snapshot.usage?.unknown && snapshot.error_code !== 'provider_outcome_unknown'
    ? { token: fullToken, count, cost } : null;
  // Summaries are for display only. Authorization still uses the original ordered targets.
  const groups = new Map();
  if (full) for (const row of eligible) {
    const floor = row.floor || '其他';
    if (!groups.has(floor)) groups.set(floor, { floor, count: 0, examples: [] });
    const group = groups.get(floor);
    group.count++;
    if (group.examples.length < 3) group.examples.push(row.room || row.label);
  }
  const byFloor = Array.from(groups.values(), ({ floor, count, examples }) => ({
    floor, count, label: examples.join('、') + (count > examples.length ? '等' : ''),
  }));
  function selection(ids, whole = false) {
    const picks = [];
    for (const id of ids) {
      const row = eligible.find(candidate => candidate.id === id);
      if (row && !picks.some(pick => pick.id === id) && picks.length < 3) picks.push({ id, label: row.label });
    }
    const batch = { picks, unit, cost: picks.length * unit, failedCount: failures.length,
      fullReview: !!full && eligible.some(row => row.requiresStructureReview),
      whole: !!(full && whole), full: full ? { count, cost, groups: byFloor } : null };
    batch.estimate = batchEstimate(snapshot.design_progress.estimate,
      batch.whole ? full.count : picks.length, batch.whole ? full.cost : batch.cost);
    const display = rows.map(row => ({ ...row, selectable: allowed.has(row.id), order: picks.findIndex(pick => pick.id === row.id) + 1 }));
    return { designBatch: batch, designRows: display };
  }
  return { token, unit, eligible, failures, full, selection };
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
  const rows = items.map(item => {
    const question = item.kind === 'room_render' && item.status === 'unavailable' && typeof item.question === 'string'
      ? item.question.trim().slice(0, 512) : '';
    const completedRoom = item.kind === 'room_render' && item.status === 'completed' && item !== revising;
    let checked = completedRoom
      && typeof item.room_check === 'string' && Object.prototype.hasOwnProperty.call(roomChecks, item.room_check) ? item.room_check : '';
    const result = completedRoom && acceptanceDisplay(item.room_acceptance);
    const raw = item.room_visual;
    const visual = checked || result ? visualDisplay(raw) : null;
    const legacyNotes = checked && item.room_notes;
    // Never infer delivery approval from an individual rendering's score.
    const uncertain = raw != null && (!visual || raw.grade !== 'A' || raw.framing !== 'match'
      || raw.dimensions === 'conflict' || raw.facing === 'unknown' || (raw.joint && raw.joint !== 'pass'));
    if (checked === 'pass' && uncertain) checked = 'review';
    let acceptance = '';
    if (completedRoom && (item.room_acceptance != null || progress.room_workflow === 'controlled')) {
      acceptance = result?.status || 'pending';
      if (checked === 'repair' || visual && (raw.grade === 'D' || raw.joint === 'conflict' || raw.dimensions === 'conflict')) acceptance = 'conflict';
      else if (acceptance === 'pass' && (checked === 'review' || uncertain)) acceptance = 'pending';
      checked = acceptance === 'conflict' ? 'repair' : acceptance === 'pass' ? 'pass' : 'review';
    }
    const notes = checked ? [result?.notes, visual && raw.notes, legacyNotes]
      .flatMap(list => Array.isArray(list) ? list.slice(0, 8) : []).map(note => displayNote(note, 60)).filter(Boolean) : [];
    return {
      floor: item.floor || '', room: item.room || '', kind: item.kind,
      id: item.id, label: title(item), status: item === revising ? 'running' : item.status,
      available: !!(item.status === 'completed' && item.artifact && artifacts.has(item.artifact.artifact_id)),
      requiresStructureReview: item.requires_structure_review === true,
      question, state: question ? '待补资料' : item === revising ? '修改中' : terminal && item.status === 'running' ? '未完成' : statuses[item.status],
      acceptance, roomEvidence: result?.evidence || '',
      visual, roomCheck: checked, roomCheckText: acceptanceLabels[acceptance] || roomChecks[checked] || '',
      roomNotesText: [...new Set(notes)].slice(0, 3).join(' · '),
    };
  });
  const roomWorkflow = workflowDisplay(progress, rows);
  // Each camera is billed as one drawing, but its room is counted only once.
  const rooms = new Set(items.filter((item, i) => item.kind === 'room_render' && !rows[i].question)
    .map(item => item.view_index && validDelivery(item) ? item.id.slice(0, -2) : item.id)).size;
  const stages = [{ label: '识别户型', value: floors.size + ' 层' + (rooms ? '，' + rooms + ' 个空间' : ''), status: 'completed' }];
  for (const [kind, label] of [['color_plan', '绘制彩平'], ['room_render', '生成效果图']]) {
    const group = items.filter((item, i) => item.kind === kind && !rows[i].question);
    if (!group.length) continue;
    const done = group.filter(item => item.status === 'completed').length;
    const running = !terminal && group.some(item => item === revising || item.status === 'running');
    const status = running ? 'running' : done === group.length ? 'completed' : 'pending';
    stages.push({ label, value: '已生成 ' + done + ' 张', status });
  }
  const waiting = rows.filter(row => row.question).length;
  // Keep held rooms in the delivery checklist, outside image counts and fees.
  const imageTotal = items.length - waiting;
  const imageCount = imageTotal ? completed + '/' + imageTotal + ' 张' : '待补资料';
  if (waiting) stages.push({ label: '待补资料', value: waiting + ' 间', status: 'pending' });
  const unknown = items.filter(item => item.status === 'unknown').length;
  const active = !terminal && items.find(item => item.status === 'running');
  const plans = items.filter(item => item.kind === 'color_plan');
  const drawn = plans.length && plans.every(item => item.status === 'completed') && plans.length === floors.size;
  let summary = '';
  if (revising) summary = '正在修改' + revising.label + '。';
  else if (active) {
    const current = active.room ? (active.floor || '') + active.room : active.label;
    summary = (drawn ? floors.size + ' 层彩平已完成，' : '') + '正在生成' + current + '。';
  } else if (completed === items.length) summary = '整套 ' + completed + ' 张图已生成。';
  else if (completed === imageTotal) summary = completed ? '已出 ' + completed + ' 张图。' : '当前房间需要补充资料。';
  else if (completed) summary = '已出 ' + completed + ' 张图，还剩 ' + (imageTotal - completed) + ' 张。';
  else summary = '已整理出 ' + imageTotal + ' 项出图需求。';

  if (waiting) summary += (imageTotal ? '另有 ' : '共 ') + waiting + ' 间待补资料，详情见出图清单。';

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
    const check = rows.find(row => row.id === id);
    return { id, label: title(item), room: item.room || '', floor: check.floor, kind: item.kind, artifact: art, planURL,
      visual: check.visual, roomCheck: check.roomCheck, roomCheckText: check.roomCheckText, roomNotesText: check.roomNotesText,
      roomEvidence: check.roomEvidence,
      planID: pairedURL ? pair.artifact_id : '', planTask: pairedURL ? pair.task_no : '',
      boxStyle: planURL ? marker(item.box) : '' };
  }
  const planTabs = request.workflow === 'floorplan_color'
    ? rows.filter(row => row.kind === 'color_plan' && row.available).map(row => ({id: row.id, label: row.floor || row.label}))
    : [];
  const available = rows.filter(row => row.available).length;
  const questionId = rows.find(row => row.question)?.id || '';
  function view(selectedID) {
    const current = feature(selectedID) || (revising && feature(revising.id)) || (latest && feature(latest.id));
    let hint = '';
    if (revising && current && revising.id === current.id) hint = '下方为修改前的原图。';
    else if (active && current && current.room && !selectedID) hint = '先看看' + current.room + '的效果。';
    return { total: items.length, imageTotal, imageCount, completed, available, planTabs, questionId, stages, summary, hint, unknown, feature: current || null,
      roomWorkflow, referenceOnly: !!roomWorkflow && roomWorkflow.status !== 'pass',
      canReviewPlan: progress.can_review_plan === true && snapshot.status === 'completed' && !unknown
        && !snapshot.usage?.unknown && snapshot.error_code !== 'provider_outcome_unknown' && validToken(progress.batch_token),
      planConfirmed: progress.plan_confirmed === true, samplePending: progress.sample_pending === true,
      automatic: !terminal && progress.full_batch_active === true,
      paused: snapshot.status === 'completed' && progress.full_batch_paused === true && completed < items.length
        && !unknown && !snapshot.usage?.unknown };
  }
  return { rows, artifacts, view, feature, batch: prepareBatch(snapshot, rows, ids), review: prepareReview(snapshot, rows) };
}

module.exports = { prepareDesign, displayPrompt, isBatchCommand, validDelivery };
export {};
