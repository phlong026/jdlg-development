const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const component = path.join(__dirname, '../miniprogram/components/quote-type-switch');

test('报价切换朗读当前类型、展开状态和菜单选项，箭头不参与朗读', () => {
  const markup = fs.readFileSync(path.join(component, 'index.wxml'), 'utf8');
  assert.match(markup, /aria-expanded="{{open}}"/);
  assert.match(markup, /aria-label="[^"]*{{labels\[kind\][^"]*"/);
  for (const kind of ['building', 'renovation']) {
    assert.match(markup, new RegExp('aria-checked="{{kind === \'' + kind + '\'}}"'));
  }
  assert.match(markup, /<mini-icon[^>]+name="chevron-down"[^>]+aria-hidden="true"/);
  assert.doesNotMatch(markup, /[⌄✓]/);
});
