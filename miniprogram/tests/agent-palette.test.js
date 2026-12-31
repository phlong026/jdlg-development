'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { renderMarkdown } = require('../miniprogram/utils/agent-markdown');
const css = ['agentdetail', 'review-sheets'].map(name => fs.readFileSync(path.join(__dirname, '../miniprogram/pages/agentdetail', name + '.wxss'), 'utf8')).join('\n');

function color(selector, property = 'color') {
  const block = css.split('}').map(rule => rule.split('*/').pop().trim()).find(rule => rule.startsWith(selector + ' {'));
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
    ['voice or stop', '#ffffff', color('.send-button', 'background'), 4.5],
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
