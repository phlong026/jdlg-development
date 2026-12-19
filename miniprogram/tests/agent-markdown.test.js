'use strict';
// The assistant replies in Markdown; the detail page renders it through
// rich-text, which only honours inline styles. These cases lock the subset the
// model actually emits and the escaping that keeps untrusted text inert.

const test = require('node:test');
const assert = require('node:assert');
const { renderMarkdown, markdownToPlain } = require('../miniprogram/utils/agent-markdown');

test('renders headings, emphasis and inline code', () => {
  const html = renderMarkdown('# 方案\n\n**加粗** 和 *斜体* 与 `code`');
  assert.match(html, /font-size:1\.1875em/);
  assert.match(html, /font-size:32rpx/);
  assert.match(html, /font-weight:600">加粗/);
  assert.match(html, /font-style:italic">斜体/);
  assert.match(html, /font-family:monospace[^>]*>code</);
});

test('renders unordered and ordered lists with markers', () => {
  const html = renderMarkdown('- 一层\n- 二层\n\n1. 先识别\n2. 再出图');
  assert.match(html, /•<\/span> 一层/);
  assert.match(html, /•<\/span> 二层/);
  assert.match(html, /1\.<\/span> 先识别/);
  assert.match(html, /2\.<\/span> 再出图/);
});

test('renders a material table with header styling', () => {
  const html = renderMarkdown('| 材料 | 位置 |\n| --- | --- |\n| 橡木 | 客厅 |\n| 岩板 | 厨房 |');
  assert.match(html, /<table/);
  assert.match(html, /background:#f4ece1;font-weight:600/);
  assert.match(html, /橡木/);
  assert.match(html, /岩板/);
  assert.strictEqual((html.match(/<tr>/g) || []).length, 3);
});

test('renders fenced code and quotes without leaking markdown', () => {
  const html = renderMarkdown('```\nconst a = 1 < 2;\n```\n\n> 引用一句');
  assert.match(html, /<pre/);
  assert.match(html, /const a = 1 &lt; 2;/);
  assert.match(html, /border-left:4rpx/);
});

test('escapes raw HTML from the model', () => {
  const html = renderMarkdown('<img src=x onerror="alert(1)">\n\n<script>bad()</script>');
  assert.ok(!html.includes('<img'), 'raw img tag must not survive');
  assert.ok(!html.includes('<script'), 'raw script tag must not survive');
  assert.match(html, /&lt;img/);
  assert.match(html, /&lt;script/);
});

test('drops unsafe link targets but keeps the label', () => {
  const html = renderMarkdown('[点我](javascript:alert(1))');
  assert.ok(!html.includes('javascript:'), 'javascript URL must be removed');
  assert.match(html, /点我/);
  const safe = renderMarkdown('[官网](https://example.com/a)');
  assert.match(safe, /text-decoration:underline">官网/);
  assert.match(safe, /example\.com/);
});

test('keeps a partially streamed table readable', () => {
  // Streaming can stop mid-table; the renderer must not throw.
  const html = renderMarkdown('| 材料 | 位置 |\n| --- | --- |\n| 橡木');
  assert.match(html, /<table/);
  assert.match(html, /橡木/);
});

test('empty and whitespace input render nothing', () => {
  assert.strictEqual(renderMarkdown(''), '');
  assert.strictEqual(renderMarkdown('   \n\n'), '');
});

test('plain text fallback strips markdown syntax', () => {
  const plain = markdownToPlain('## 标题\n\n**粗** 与 `代码`\n\n- 列表项\n\n[链接](https://x.test)');
  assert.strictEqual(plain, '标题\n\n粗 与 代码\n\n列表项\n\n链接');
});
