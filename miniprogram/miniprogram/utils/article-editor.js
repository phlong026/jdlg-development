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
    if (block.kind === 'image' || block.kind === 'video') return { kind: block.kind, media_id: block.media_id, caption: block.caption || '' };
    if (block.kind === 'heading') return { kind: 'heading', level: block.level === 3 ? 3 : 2, text: String(block.text || '').trim() };
    if (block.kind === 'quote') return { kind: 'quote', text: String(block.text || '').trim() };
    if (block.kind === 'list') return { kind: 'list', ordered: !!block.ordered, items: (block.items || []).filter(Boolean) };
    return { kind: 'paragraph', text: String(block.text || '').trim() };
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

module.exports = { textBlock, headingBlock, quoteBlock, listBlock, mediaIDs, articleDocument, editableBlocks, articleBody, meaningfulBlocks };
