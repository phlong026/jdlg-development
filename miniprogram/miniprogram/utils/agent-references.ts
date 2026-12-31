// @ts-nocheck
'use strict';

const noteID = /^[A-Za-z0-9_-]{8,128}$/;
const templateID = id => Number.isSafeInteger(id) && id > 0;

function validWebQuery(value, bytes) {
  return typeof value === 'string' && !!value.trim() && !/[\u0000-\u001f\u007f]/.test(value) && bytes(value) <= 200;
}

// The same whitelist applies to newly created requests and frozen receipt retries.
function validReferences(body, bytes) {
  const { project_note_ids: notes = [], template_ids: templates = [], web_query: query } = body;
  return Array.isArray(notes) && Array.isArray(templates) && notes.length + templates.length <= 8
    && (!notes.length || !!body.conversation_id || !!body.project_id)
    && notes.every(id => typeof id === 'string' && noteID.test(id)) && new Set(notes).size === notes.length
    && templates.every(templateID) && new Set(templates).size === templates.length
    && (query === undefined || validWebQuery(query, bytes));
}

function referenceList(kind, items) {
  const unique = new Map();
  for (const row of Array.isArray(items) ? items : []) {
    if (!row) continue;
    const note = kind === 'project_note', id = note ? row.note_id : row.id;
    if (note ? typeof id !== 'string' || !noteID.test(id) : !templateID(id)) continue;
    const key = kind + ':' + id, title = String((note ? row.title : row.name) || (note ? '未命名笔记' : '未命名模板')).slice(0, 120);
    unique.set(key, { kind, key, id, title });
    if (unique.size === (note ? 60 : 8)) break;
  }
  return [...unique.values()];
}

function referenceBody(items, query) {
  const body = {}, notes = [], templates = [];
  for (const row of items) (row.kind === 'project_note' ? notes : templates).push(row.id);
  if (notes.length) body.project_note_ids = notes;
  if (templates.length) body.template_ids = templates;
  if (query) body.web_query = query;
  return body;
}

function referenceState(items, query) {
  const keys = {};
  for (const row of items) keys[row.key] = true;
  return { referenceItems: items, referenceKeys: keys, webQuery: query };
}

// Never use a provider URL as a mini program route. A project link is available only
// while the same project is bound and its note is still in the authorized context.
function sourceTarget(row, data) {
  if (!row) return null;
  if (row.kind === 'web') {
    const match = typeof row.url === 'string' && row.url.length <= 2048 && /^https?:\/\/([A-Za-z0-9.-]+)(?:[/?#][^\s\\]*)?$/.exec(row.url);
    return match ? { copy: row.url, host: match[1] } : null;
  }
  if (row.kind === 'attachment') return data.attachments.some(item => item.attachment_id === row.id) ? { attachment: row.id } : null;
  let path;
  if (row.kind === 'project_note' && data.projectMemory && data.projectNotes.some(item => item.id === row.id)) {
    path = '/pages/projectnotes/projectnotes?project_id=' + data.projectMemory.project_id + '&note_id=' + row.id;
  }
  if (row.kind === 'template' && templateID(Number(row.id)) && String(Number(row.id)) === String(row.id)) {
    path = '/pages/templatesquaredetails/templatesquaredetails?id=' + row.id;
  }
  return path && path === row.mini_program_path ? { path } : null;
}

function sourceList(snapshot, data, formatTime) {
  const labels = { project_note:'项目笔记', template:'公开模板', web:'公开网页', attachment:'本次附件' };
  const rows = [];
  const raw = Array.isArray(snapshot?.sources) ? snapshot.sources : [];
  raw.slice(0, 32).forEach((row, index) => {
    if (!row || !Object.prototype.hasOwnProperty.call(labels, row.kind)) return;
    const target = sourceTarget(row, data);
    if (!target) return;
    const detail = [labels[row.kind], target.host, typeof row.version === 'string' && row.version ? '版本 ' + row.version.slice(0,8) : '', formatTime(row.checked_at)].filter(Boolean).join(' · ');
    rows.push({ index, kind: row.kind, title: String(row.title || target.host || labels[row.kind]).slice(0,120), detail, action: target.copy ? '复制链接' : '查看 ›' });
  });
  const webNotice = snapshot?.web_status === 'unavailable' ? '联网查证暂不可用，本次未核实公开网页。'
    : snapshot?.web_status === 'empty' ? '本次没有找到可引用的公开网页。' : '';
  const count = snapshot?.source_unavailable_count;
  const unavailable = Number.isSafeInteger(count) && count > 0 ? '有 ' + count + ' 条资料已变化或暂不可用，请重新选择。' : '';
  return { referenceSources: rows, webNotice: webNotice + unavailable };
}

module.exports = { validReferences, validWebQuery, referenceList, referenceBody, referenceState, sourceList, sourceTarget };
export {};
