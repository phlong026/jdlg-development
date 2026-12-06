'use strict';

// 项目笔记「图文 / 视频」布局的纯函数：判断一篇笔记用哪种布局、组装和还原内容文档、给出不能发送的原因。
// 不碰界面和存储，页面逻辑和测试都直接调用。
const { textBlock, editableBlocks, articleDocument, articleBody } = require('./article-editor');

const mediaID = item => String(item && (item.media_id || item.id) || '');
const isCover = item => !!item && item.note_role === 'cover';

function galleryImages(media) { return (media || []).filter(item => item && item.kind === 'image' && !isCover(item)); }
function layoutFiles(media) { return (media || []).filter(item => item && item.kind === 'document'); }
function layoutVideo(media) { return (media || []).find(item => item && item.kind === 'video') || null; }
function layoutCover(media) { return (media || []).find(isCover) || null; }
function editableBlocksOf(note) { return editableBlocks(note) || []; }

// 'gallery' | 'video' | 'legacy'。落到 legacy 的笔记继续用原来的编辑器。
function noteLayoutOf(note, media) {
  const format = String(note && note.body_format || 'plain');
  const items = media || [];
  if (format === 'plain' || format === 'plain_text') {
    const count = kind => items.filter(item => item && item.kind === kind).length;
    const videos = count('video');
    if (!videos && items.length === count('image') + count('document')) return 'gallery';
    if (videos === 1 && items.length === 1) return 'video';
    return 'legacy';
  }
  if (format !== 'article_v2') return 'legacy';
  const document = articleDocument(note), blocks = editableBlocks(note);
  if (!document || !Array.isArray(blocks)) return 'legacy';
  const presentation = String(document.presentation || '');
  const kinds = blocks.map(block => block.kind);
  const isMedia = kind => kind === 'image' || kind === 'video';
  const own = presentation === 'gallery' ? 'image' : presentation === 'video' ? 'video' : '';
  const firstText = kinds.indexOf('paragraph');
  // 新布局只能表达「素材在前、说明在后」：图文穿插、混进别的素材或多个视频的笔记留在原编辑器。
  if (own && kinds.every(kind => kind === own || kind === 'paragraph')
    && !(firstText >= 0 && kinds.slice(firstText).some(isMedia))
    && (own === 'image' || kinds.filter(kind => kind === own).length <= 1)) return presentation;
  return 'legacy';
}

// 打开笔记时还原说明文字：排版文档取段落，纯文字笔记的正文本身就是说明。
function noteDescription(note) {
  if (!note) return '';
  return note.body_format === 'article_v2' ? layoutDescription(editableBlocksOf(note)) : String(note.body || '');
}

// 内容块：图片或视频在前（保持展示顺序，带图片说明），说明文字在最后。文件和封面图不进内容块。
function layoutBlocks(kind, media, description) {
  const text = String(description || '').trim();
  const blocks = kind === 'video'
    ? (layoutVideo(media) ? [{ kind: 'video', media_id: mediaID(layoutVideo(media)), caption: '' }] : [])
    : galleryImages(media).map(item => ({ kind: 'image', media_id: mediaID(item), caption: String(item.caption || '') }));
  return text ? blocks.concat(textBlock(text)) : blocks;
}

// 与内容创作同一个文档函数生成正文，带 presentation。
function layoutBody(kind, media, description) { return articleBody(layoutBlocks(kind, media, description), kind, true); }

function layoutDescription(blocks) {
  return (Array.isArray(blocks) ? blocks : []).filter(block => block.kind === 'paragraph')
    .map(block => String(block.text || '').trim()).filter(Boolean).join('\n\n');
}

// 返回 '' 表示可以保存并发送，否则是一句给用户看的原因。
function layoutSendBlocked({ kind, title, description, media }) {
  if (!String(title || '').trim()) return '写个标题才能发送';
  if (!String(description || '').trim()) return '写点说明才能发送';
  if (kind === 'gallery' && !galleryImages(media).length) return '至少加 1 张图才能发送';
  if (kind === 'video' && !layoutVideo(media)) return '加 1 个视频才能发送';
  return '';
}

// 素材编号按展示顺序排列，封面图排最后，去重。
function layoutMediaIds(media) {
  const items = (media || []).filter(Boolean);
  return [...new Set(items.filter(item => !isCover(item)).concat(items.filter(isCover)).map(mediaID).filter(Boolean))];
}

function layoutCoverId(kind, media) {
  return mediaID(kind === 'video' ? layoutCover(media) : galleryImages(media)[0]) || '';
}

// 打开笔记时把素材整理成编辑器的展示顺序：内容块里的在前并带上图片说明，其余（文件、封面）按原顺序在后。
// kind 为 video 时给已保存的封面图打上 cover 标记：它只当视频的画面，不进正文。
function layoutMedia(note, media, kind) {
  const items = (media || []).map(item => Object.assign({}, item));
  if (kind === 'video' && note && note.cover_media_id) {
    items.forEach(item => { if (mediaID(item) === String(note.cover_media_id)) item.note_role = 'cover'; });
  }
  const blocks = note && note.body_format === 'article_v2' ? editableBlocks(note) : null;
  if (!Array.isArray(blocks)) return items;
  const byID = new Map(items.map(item => [mediaID(item), item]));
  const ordered = [], seen = new Set();
  for (const block of blocks) {
    if (block.kind !== 'image' && block.kind !== 'video') continue;
    const item = byID.get(String(block.media_id || ''));
    if (!item) continue;
    ordered.push(block.kind === 'image' ? Object.assign({}, item, { caption: String(block.caption || '') }) : item);
    seen.add(mediaID(item));
  }
  return ordered.concat(items.filter(item => !seen.has(mediaID(item))));
}

module.exports = {
  galleryImages, layoutFiles, layoutVideo, layoutCover, editableBlocksOf,
  noteLayoutOf, layoutBlocks, layoutBody, layoutDescription, noteDescription, layoutSendBlocked, layoutMediaIds, layoutCoverId, layoutMedia,
};
