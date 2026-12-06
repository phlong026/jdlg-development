'use strict';

function textBlock(text = '') { return { kind: 'paragraph', text }; }
function headingBlock(level = 2) { return { kind: 'heading', level: level === 3 ? 3 : 2, text: '' }; }
function quoteBlock() { return { kind: 'quote', text: '' }; }
function listBlock(ordered = false) { return { kind: 'list', ordered: !!ordered, items: [''] }; }
function mediaIDs(blocks) { return [...new Set((blocks || []).filter(block => block.media_id).map(block => block.media_id))]; }

function articleDocument(content) {
  if (!content || content.body_format !== 'article_v2') return null;
  try { return JSON.parse(content.body); } catch (_) { return null; }
}

function articleBodyDocument(body) {
  try { return JSON.parse(body); } catch (_) { return null; }
}

function editableBlocks(content) {
  const document = articleDocument(content);
  if (!document || typeof document.layout_html === 'string' && document.layout_html.trim()) return null;
  const blocks = Array.isArray(document.blocks) && document.blocks.length ? document.blocks : [textBlock('')];
  const hasCustomStyle = blocks.some(block => {
    const style = block.style || {};
    return !!style.align && style.align !== 'left' || !!style.font_size || !!style.border
      || Number(style.spacing_before || 0) !== 0 || Number(style.spacing_after || 0) !== 0;
  });
  if (hasCustomStyle) return null;
  return blocks.map(block => {
    if (block.kind === 'heading') return { kind: 'heading', level: block.level === 3 ? 3 : 2, text: String(block.text || '') };
    if (block.kind === 'quote') return { kind: 'quote', text: String(block.text || '') };
    if (block.kind === 'list') return { kind: 'list', ordered: !!block.ordered, items: (block.items || []).map(String) };
    if (block.kind === 'image' || block.kind === 'video') return { kind: block.kind, media_id: String(block.media_id || ''), caption: String(block.caption || '') };
    return { kind: 'paragraph', text: String(block.text || '') };
  });
}

function articleBody(blocks, presentation, includePresentation, videoFields, draftOnly) {
  const document = { schema: 1, blocks: (blocks || []).map(block => {
    const style = canonicalStyle(block.style);
    const output = Object.keys(style).length ? { style } : {};
    if (block.kind === 'image' || block.kind === 'video') return { ...output, kind: block.kind, media_id: block.media_id, caption: block.caption || '' };
    if (block.kind === 'heading') return { ...output, kind: 'heading', level: block.level === 3 ? 3 : 2, text: String(block.text || '').trim() };
    if (block.kind === 'quote') return { ...output, kind: 'quote', text: String(block.text || '').trim() };
    if (block.kind === 'list') return { ...output, kind: 'list', ordered: !!block.ordered, items: (block.items || []).filter(Boolean) };
    return { ...output, kind: 'paragraph', text: String(block.text || '').trim() };
  }) };
  if (includePresentation) document.presentation = presentation;
  if (presentation === 'video' && videoFields) {
    document.video_layout = videoFields.videoLayout;
    document.share_copy = videoFields.shareCopy;
    document.moments_copy = videoFields.momentsCopy;
  }
  if (draftOnly) document.draft_only = true;
  return JSON.stringify(document);
}

function meaningfulBlocks(blocks) {
  return (blocks || []).some(block => block.kind === 'image' || block.kind === 'video'
    || String(block.text || '').trim() || (block.items || []).some(item => String(item || '').trim()));
}

function canonicalStyle(style) {
  const value = style || {};
  const output = {};
  if (value.align && value.align !== 'left') output.align = value.align;
  if (value.font_size) output.font_size = value.font_size;
  if (Number(value.spacing_before || 0)) output.spacing_before = Number(value.spacing_before || 0);
  if (Number(value.spacing_after || 0)) output.spacing_after = Number(value.spacing_after || 0);
  if (value.border) output.border = value.border;
  return output;
}

function canonicalArticleDocument(content) {
  const document = typeof content === 'string' ? articleBodyDocument(content) : content;
  if (!document || typeof document !== 'object' || !Array.isArray(document.blocks)) return null;
  const blocks = document.blocks.map(block => {
    const output = { kind: String(block.kind || '') };
    if (block.kind === 'paragraph' || block.kind === 'quote') output.text = String(block.text || '').trim();
    if (block.kind === 'heading') {
      output.text = String(block.text || '').trim();
      const level = Number(block.level || 2);
      if (level !== 2) output.level = level;
    }
    if (block.kind === 'image' || block.kind === 'video') {
      output.media_id = String(block.media_id || '');
      output.caption = String(block.caption || '').trim();
    }
    if (block.kind === 'list') {
      output.ordered = !!block.ordered;
      output.items = (block.items || []).map(item => String(item || '').trim());
    }
    const style = canonicalStyle(block.style);
    if (Object.keys(style).length) output.style = style;
    return output;
  });
  return {
    presentation: String(document.presentation || '') === 'article' ? '' : String(document.presentation || ''),
    video_layout: String(document.video_layout || ''),
    share_copy: String(document.share_copy || '').trim(),
    moments_copy: String(document.moments_copy || '').trim(),
    draft_only: !!document.draft_only,
    layout_html: String(document.layout_html || ''),
    blocks,
  };
}

function canonicalMediaIDs(ids) {
  return [...new Set((ids || []).map(id => String(id || '')).filter(Boolean))];
}

function canonicalProjectNote(note) {
  if (!note || typeof note !== 'object') return null;
  const format = String(note.body_format || 'plain');
  return {
    title: String(note.title || '').trim(),
    body_format: format,
    content: format === 'article_v2' ? canonicalArticleDocument(note.body) : String(note.body || ''),
    cover_media_id: String(note.cover_media_id || ''),
    media_ids: canonicalMediaIDs(note.media_ids),
  };
}

function canonicalNoteSignature(note) {
  return JSON.stringify(canonicalProjectNote(note));
}

function canonicalNotesEqual(left, right) {
  return canonicalNoteSignature(left) === canonicalNoteSignature(right);
}

module.exports = {
  textBlock, headingBlock, quoteBlock, listBlock, mediaIDs, articleDocument, editableBlocks, articleBody, meaningfulBlocks,
  canonicalArticleDocument, canonicalNoteSignature, canonicalNotesEqual,
};
