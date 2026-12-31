'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { renderMarkdown } = require('../miniprogram/utils/agent-markdown');
const css = ['styles/agent-controls', 'pages/agentdetail/agentdetail', 'pages/agentdetail/review-sheets', 'styles/agent-send']
  .map(name => fs.readFileSync(path.join(__dirname, '../miniprogram', name + '.wxss'), 'utf8')).join('\n');

function color(selector, property = 'color') {
  const block = css.split('}').map(rule => rule.split('*/').pop().trim()).find(rule => rule.split('{')[0].split(',').some(part => part.trim() === selector));
  assert.ok(block, selector);
  return block.split(' ' + property + ': ')[1].slice(0, 7);
}
function brightness(hex) {
  const linear = [1, 3, 5].map(offset => {
    const s = parseInt(hex.slice(offset, offset + 2), 16) / 255;
    return s <= .04045 ? s / 12.92 : ((s + .055) / 1.055) ** 2.4;
  });
  return .2126 * linear[0] + .7152 * linear[1] + .0722 * linear[2];
}
function contrast(a, b) {
  const first = brightness(a), second = brightness(b);
  return (Math.max(first, second) + .05) / (Math.min(first, second) + .05);
}
test('warm chat theme keeps both speakers distinct and actions readable', () => {
  const darkestCanvas = '#eee4d8';
  const bubble = color('.msg-text', 'background');
  assert.equal(bubble, '#fbe8ce', 'use the approved light apricot message surface');
  assert.equal(color('.msg-text'), '#382619');
  const reply = renderMarkdown('示例').split('color:')[1].slice(0, 7);
  const checks = [
    ['user bubble on the warmest background', color('.msg-text'), darkestCanvas, 7],
    ['user text', color('.msg-text'), bubble, 7],
    ['answer', reply, darkestCanvas, 10],
    ['progress', color('.stage-value'), darkestCanvas, 7],
    ['input', color('.composer-placeholder'), '#fffcf7', 5],
    ['voice or stop', '#ffffff', color('.assistant-send-icon', 'background'), 4.5],
    ['PDF label', '#ffffff', color('.doc-icon', 'background'), 4.5],
    ['PDF action', color('.doc-open'), color('.doc-row', 'background'), 4.5],
    ['PDF phone verification', '#ffffff', color('.rs-sheet button.rs-primary', 'background'), 4.5],
  ];
  for (const [name, foreground, background, minimum] of checks) {
    const ratio = contrast(foreground, background);
    assert.ok(ratio >= minimum, name + ' contrast ' + ratio.toFixed(2));
  }
});

test('daily and design replies use the same conversation measure and relative heading size', () => {
  assert.match(css, /\.msg-body\s*\{[^}]*font-size:\s*31rpx/);
  assert.match(css, /\.msg-text\s*\{[^}]*max-width:\s*87%[^}]*font-size:\s*31rpx/);
  const heading = renderMarkdown('# 邻里交流会').split('>')[0];
  assert.match(heading, /font-size:1\.1875em/);
  assert.match(heading, /margin:0 0 0\.6em/);
});

test('Agent 操作统一品牌棕色，完成、录音、授权与删除均不回退到旧色', () => {
  for (const selector of ['.saved-note', '.mic--recording', '.personal-actions button.remove-preference', '.text-button', '.review-link', '.design-caption button.gallery-link']) {
    assert.equal(color(selector), '#744125', selector);
  }
  for (const selector of ['.assistant-send-icon', '.rs-sheet button.rs-primary', '.check-button', 'button.retry-action:not([size])']) {
    assert.equal(color(selector, 'background'), '#744125', selector);
  }
  const read = file => fs.readFileSync(path.join(__dirname, '../miniprogram', file), 'utf8');
  for (const name of ['agentdetail/agentdetail', 'agentdetail/review-sheets', 'agentdetail/page-book', 'agentdetail/deliverables', 'agentdetail/plan-review', 'agenthistory/agenthistory']) {
    const styles = read('pages/' + name + '.wxss');
    assert.doesNotMatch(styles, /#(?:6f8a6f|4b7541|426336|477041|22684b|07c160|04be02|a2311b|c8482d)\b/i, name);
    if (!name.endsWith('review-sheets')) {
      const template = read('pages/' + name + '.wxml');
      assert.doesNotMatch(template, /<button\b[^>]*\btype="(?:primary|warn)"/, name);
      for (const control of template.match(/<(?:switch|checkbox|radio)\b[^>]+/g) || []) assert.ok(control.includes('color="#744125"'), control);
    }
  }
  for (const file of ['pages/agentdetail/agentdetail.js','utils/agent-download.js','utils/agent-detail-input.js']) {
    const source = read(file);
    for (const body of source.split('wx.showModal({').slice(1)) {
      const options = body.split('success:')[0];
      for (const key of ['confirmColor', 'cancelColor']) assert.ok(options.includes(key + ": '#744125'"), file + ' ' + key);
    }
    for (const line of source.split('\n').filter(row => row.includes('showActionSheet'))) assert.ok(line.includes("itemColor: '#744125'"), file);
  }
});

test('首页、对话、评审页和成果页的发送按钮共用棕底白箭头，不受原生禁用色影响', () => {
  const read = file => fs.readFileSync(path.join(__dirname, '../miniprogram', file), 'utf8');
  for (const page of ['index/index', 'agentdetail/agentdetail', 'agentdetail/plan-review', 'agentdetail/page-book', 'agentdetail/deliverables']) {
    const file = 'pages/' + page;
    const markup = read(file + '.wxml');
    assert.equal(markup.split('assistant-send-arrow').length - 1, page === 'agentdetail/agentdetail' ? 2 : 1, page);
    assert.ok(!markup.includes('↑'), page);
    for (const ext of ['scss', 'wxss']) {
      const styles = read(file + '.' + ext);
      assert.ok(styles.includes('../../styles/agent-send'), page);
      assert.ok(!styles.includes('.assistant-control-disabled .assistant-send-icon'), page);
    }
  }
  const shared = read('styles/agent-send.wxss');
  assert.equal(shared, read('styles/agent-send.scss'));
  assert.ok(shared.includes('.composer button.send-button[disabled]:not([type])'));
  assert.ok(!shared.includes('#e8ded1') && !shared.includes('#796754'));
  assert.ok(!read('pages/agentdetail/review-sheets.wxss').includes('button.send-button[disabled]'));
});
