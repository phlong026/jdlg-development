// @ts-nocheck
// A deliberately small Markdown subset renderer for model replies.
//
// rich-text drops class names, so every block carries its own inline style.
// Model output is untrusted: all text is HTML-escaped before any tag is added,
// and only http(s) links survive. Keeping this local (no third-party parser)
// matters because the mini program main package sits near its 2MB cap.
'use strict';

const COLORS = {
  text: '#382619',
  muted: '#71543c',
  border: '#e5dace',
  codeBg: '#f4ece1',
  accent: '#764723',
};

function escapeHTML(value) {
  return String(value)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeHref(raw) {
  const url = String(raw || '').trim();
  if (/^https?:\/\//i.test(url)) return escapeHTML(url);
  return '';
}

function inline(text) {
  let out = escapeHTML(text);
  // Inline code first so its contents keep markdown characters literal.
  out = out.replace(/`([^`]+)`/g, (_m, code) =>
    '<span style="font-family:monospace;background:' + COLORS.codeBg + ';padding:1px 4px;border-radius:4px;font-size:26rpx">' + code + '</span>');
  out = out.replace(/\*\*([^*]+)\*\*/g, '<strong style="font-weight:600">$1</strong>');
  out = out.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em style="font-style:italic">$2</em>');
  out = out.replace(/~~([^~]+)~~/g, '<span style="text-decoration:line-through">$1</span>');
  out = out.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_m, label, href) => {
    const url = safeHref(href);
    // rich-text cannot navigate, so the URL is shown next to the label and the
    // user can copy it.
    if (!url) return label;
    return '<span style="color:' + COLORS.accent + ';text-decoration:underline">' + label + '</span>' +
      '<span style="color:' + COLORS.muted + ';font-size:22rpx"> (' + url + ')</span>';
  });
  return out;
}

function paragraph(lines) {
  const body = lines.map(inline).join('<br/>');
  return '<p style="margin:0 0 21rpx;line-height:1.62;font-size:32rpx;color:' + COLORS.text + '">' + body + '</p>';
}

function heading(level, text) {
  // Dynamic native rich-text nodes do not reliably convert rpx. Scale with
  // the surrounding 32rpx chat body so the heading retains its hierarchy.
  const size = (level === 1 ? 38 : level === 2 ? 35 : 33) / 32;
  return '<p style="margin:0 0 0.6em;font-size:' + size + 'em;font-weight:600;line-height:1.5;color:#2f1d0f">' + inline(text) + '</p>';
}

function listItem(text, ordered, index) {
  const marker = ordered ? index + '.' : '•';
  return '<p style="margin:0 0 10rpx;padding-left:32rpx;text-indent:-32rpx;line-height:1.6;font-size:30rpx;color:' + COLORS.text +
    '"><span style="color:' + COLORS.accent + '">' + marker + '</span> ' + inline(text) + '</p>';
}

function table(rows) {
  const cells = (line) => line.replace(/^\s*\|/, '').replace(/\|\s*$/, '').split('|').map((cell) => cell.trim());
  const isDivider = (line) => /^\s*\|?[\s:|-]+\|?\s*$/.test(line) && line.indexOf('-') >= 0;
  const head = cells(rows[0]);
  const body = rows.slice(1).filter((line) => !isDivider(line)).map(cells);
  const cellStyle = 'padding:10rpx 12rpx;border:1rpx solid ' + COLORS.border + ';font-size:25rpx;line-height:1.6;color:' + COLORS.text;
  const headStyle = cellStyle + 'background:' + COLORS.codeBg + ';font-weight:600;color:#654421';
  const headHTML = head.map((cell) => '<td style="' + headStyle + '">' + inline(cell) + '</td>').join('');
  const bodyHTML = body.map((row) =>
    '<tr>' + row.map((cell) => '<td style="' + cellStyle + '">' + inline(cell) + '</td>').join('') + '</tr>').join('');
  return '<table style="width:100%;border-collapse:collapse;margin:8rpx 0 18rpx;table-layout:fixed"><thead><tr>' +
    headHTML + '</tr></thead><tbody>' + bodyHTML + '</tbody></table>';
}

function codeBlock(lines) {
  const body = lines.map(escapeHTML).join('<br/>');
  return '<pre style="margin:12rpx 0 18rpx;padding:18rpx;border-radius:12rpx;background:' + COLORS.codeBg +
    ';font-family:monospace;font-size:24rpx;line-height:1.6;color:#472f1b;white-space:pre-wrap;word-break:break-all">' + body + '</pre>';
}

function quote(lines) {
  const body = lines.map(inline).join('<br/>');
  return '<p style="margin:8rpx 0 16rpx;padding:10rpx 0 10rpx 18rpx;border-left:4rpx solid ' + COLORS.border +
    ';color:' + COLORS.muted + ';font-size:26rpx;line-height:1.7">' + body + '</p>';
}

/**
 * Renders the Markdown subset the assistant actually emits: headings, bold,
 * italic, strike, inline code, fenced code, ordered/unordered lists, tables,
 * quotes and rules. Anything else falls through as escaped text.
 */
function renderMarkdown(source) {
  const text = String(source == null ? '' : source).replace(/\r\n?/g, '\n');
  if (!text.trim()) return '';
  const lines = text.split('\n');
  const html = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (/^\s*```/.test(line)) {
      const fence = line.trim().slice(3);
      const body = [];
      i += 1;
      while (i < lines.length && !/^\s*```/.test(lines[i])) { body.push(lines[i]); i += 1; }
      i += 1; // closing fence
      html.push(codeBlock(body.length ? body : [fence]));
      continue;
    }
    if (!line.trim()) { i += 1; continue; }
    const head = /^\s*(#{1,3})\s+(.*)$/.exec(line);
    if (head) { html.push(heading(head[1].length, head[2].trim())); i += 1; continue; }
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      html.push('<hr style="border:0;border-top:1rpx solid ' + COLORS.border + ';margin:20rpx 0"/>');
      i += 1; continue;
    }
    if (/^\s*>/.test(line)) {
      const body = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) { body.push(lines[i].replace(/^\s*>\s?/, '')); i += 1; }
      html.push(quote(body));
      continue;
    }
    if (/^\s*\|/.test(line) && i + 1 < lines.length && /^\s*\|?[\s:|-]*-[\s:|-]*\|?\s*$/.test(lines[i + 1])) {
      const rows = [];
      while (i < lines.length && /^\s*\|/.test(lines[i])) { rows.push(lines[i]); i += 1; }
      html.push(table(rows));
      continue;
    }
    if (/^\s*[-*+]\s+/.test(line)) {
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        html.push(listItem(lines[i].replace(/^\s*[-*+]\s+/, ''), false, 0));
        i += 1;
      }
      continue;
    }
    if (/^\s*\d+[.)]\s+/.test(line)) {
      let n = 1;
      while (i < lines.length && /^\s*\d+[.)]\s+/.test(lines[i])) {
        html.push(listItem(lines[i].replace(/^\s*\d+[.)]\s+/, ''), true, n));
        n += 1; i += 1;
      }
      continue;
    }
    const para = [];
    while (i < lines.length && lines[i].trim() &&
      !/^\s*(#{1,3}\s|```|>|\||[-*+]\s|\d+[.)]\s)/.test(lines[i]) &&
      !/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(lines[i])) {
      para.push(lines[i]);
      i += 1;
    }
    if (para.length) html.push(paragraph(para));
    else { html.push(paragraph([lines[i]])); i += 1; }
  }
  return html.join('');
}

/** Plain-text fallback for copy actions and list previews. */
function markdownToPlain(source, keepEdges = false) {
  const plain = String(source == null ? '' : source)
    .replace(/\r\n?/g, '\n')
    .replace(/```[\s\S]*?```/g, (block) => block.replace(/```\w*/g, ''))
    .replace(/^[ \t]*#{1,3}[ \t]+/gm, '')
    .replace(/^[ \t]*>[ \t]?/gm, '')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/~~([^~]+)~~/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^[ \t]*[-*+][ \t]+/gm, '')
    .replace(/^[ \t]*\d+[.)][ \t]+/gm, '')
    .replace(/\n{3,}/g, '\n\n');
  return keepEdges ? plain : plain.trim();
}

module.exports = { renderMarkdown, markdownToPlain };
