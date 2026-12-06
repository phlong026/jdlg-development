'use strict';

const labels = {
  share: '分享给好友', edit: '编辑笔记', copy: '创建副本', collection: '加入合集',
  text: '复制文案', images: '保存图片', word: '导出 Word', poster: '生成海报',
  link: '复制链接', settings: '笔记设置', delete: '删除笔记',
};

function buildProjectNoteMenu(state) {
  const value = state || {};
  const note = value.note && value.note.note_id ? value.note : null;
  const project = value.selectedProject && value.selectedProject.project_id ? value.selectedProject : null;
  const canManage = !!project && value.workbenchCanManage === true
    && (value.owners || []).includes(project.owner_id || '');
  const text = String(value.noteBody || '').trim();
  const images = (value.noteMedia || []).filter(item => item && item.kind === 'image' && item.local_path);
  const hasShare = !!(value.activeShare && value.activeShare.share_token);
  const hasVersion = !!(value.frozenVersion && value.frozenVersion.version_id);
  const busy = !!value.busy || !!value.noteActionBusy;
  const canSend = !!value.noteSendReady;
  const menu = [];
  if (hasShare) menu.push({ key: 'share', disabled: busy || !canSend });
  if (canManage && note) menu.push({ key: 'edit', disabled: busy });
  if (canManage && note) menu.push({ key: 'copy', disabled: busy });
  if (text) menu.push({ key: 'text', disabled: busy, divider: true });
  if (images.length) menu.push({ key: 'images', disabled: busy });
  if (canManage && hasVersion) menu.push({ key: 'word', disabled: busy });
  if (hasShare) menu.push({ key: 'link', disabled: busy || !canSend });
  if (canManage && note) menu.push({ key: 'delete', disabled: busy, danger: true });
  return menu.map(item => Object.assign({ label: labels[item.key], icon: item.key }, item));
}

function noteReadableText(title, body, bodyFormat) {
  const raw = String(body || '').trim();
  let readable = raw;
  if (String(bodyFormat || '') === 'article_v2') {
    try {
      const document = JSON.parse(raw);
      if (document && Array.isArray(document.blocks)) {
        readable = document.blocks.map(block => block.text || (block.items || []).join('\n') || '').filter(Boolean).join('\n\n');
      }
    } catch (_) { readable = raw; }
  }
  return [String(title || '').trim(), readable].filter(Boolean).join('\n\n');
}

module.exports = { buildProjectNoteMenu, noteReadableText };
