const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

test('装修报告仍提供本报告的装修标准选择', () => {
  const markup = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/renovationbudget/result.wxml'), 'utf8');
  assert.match(markup, /<picker[^>]+mode="selector"[^>]+bindchange="onStandardChange"/);
  assert.match(markup, /<mini-icon[^>]+name="chevron-down"[^>]+aria-hidden="true"/);
});
