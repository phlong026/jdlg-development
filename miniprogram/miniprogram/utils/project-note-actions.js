'use strict';

const labels = {
  share: '分享给好友', edit: '编辑笔记', copy: '创建副本', collection: '加入合集',
  text: '复制文案', images: '保存图片', word: '导出 Word', poster: '生成海报',
  link: '复制链接', settings: '笔记设置', delete: '删除笔记',
};

function buildProjectNoteMenu(state) {
  const value = state || {};
  const note = value.note && value.note.note_id ? value.note : null;
  const text = String(value.noteBody || '').trim();
  const images = (value.images || []).filter(item => item && item.kind === 'image' && item.local_path);
  const hasShare = !!(value.activeShare && value.activeShare.share_token);
  const hasVersion = !!(value.frozenVersion && value.frozenVersion.version_id);
  const busy = !!value.busy;
  return [
    { key: 'share', disabled: !hasShare || busy },
    { key: 'edit', disabled: !note || busy },
    { key: 'copy', disabled: !note || busy },
    { key: 'collection', disabled: true },
    { key: 'text', disabled: !text, divider: true },
    { key: 'images', disabled: !images.length },
    { key: 'word', disabled: !hasVersion || busy },
    { key: 'poster', disabled: true },
    { key: 'link', disabled: !hasShare },
    { key: 'settings', disabled: true },
    { key: 'delete', disabled: !note || busy, danger: true },
  ].map(item => Object.assign({ label: labels[item.key], icon: item.key }, item));
}

function noteReadableText(title, body) {
  const raw = String(body || '').trim();
  let readable = raw;
  if (/^\s*[\[{]/.test(raw)) {
    try {
      const document = JSON.parse(raw);
      readable = (document && document.blocks || []).map(block => block.text || (block.items || []).join('\n') || '').filter(Boolean).join('\n\n');
    } catch (_) { readable = raw; }
  }
  return [String(title || '').trim(), readable].filter(Boolean).join('\n\n');
}

module.exports = { buildProjectNoteMenu, noteReadableText };
