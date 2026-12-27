const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '../miniprogram');
const markup = fs.readFileSync(path.join(root, 'pages/index/index.wxml'), 'utf8');
const styles = fs.readFileSync(path.join(root, 'pages/index/index.scss'), 'utf8');
const compiledStyles = fs.readFileSync(path.join(root, 'pages/index/index.wxss'), 'utf8');
const rules = new Map([...styles.matchAll(/([^{}\n]+)\s*\{([^{}]*)\}/g)].map(match => [match[1].trim(), match[2].trim()]));
const value = (selector, property) => {
  const match = rules.get(selector).match(new RegExp(`${property}:\\s*([\\d.]+)rpx;`));
  assert.ok(match, `${selector} 缺少 ${property}`);
  return Number(match[1]);
};

for (const width of [320, 375, 390, 430]) {
  // 按元素分别换算到像素，覆盖窄屏取整后列间距不足的情况。
  const px = (selector, property) => Math.round(value(selector, property) * width / 750);
  const cardWidth = px('.service-card', 'width');
  const gridWidth = px('.service-cards', 'width');
  assert.ok(gridWidth <= width && gridWidth < 3 * cardWidth, '四张业务卡每行最多两列');
  assert.ok(gridWidth - 2 * cardWidth >= 8, '两列业务卡间至少留出 8px');
  assert.ok(px('.service-cards', 'row-gap') >= 8, '两行业务卡间至少留出 8px');
  assert.ok(px('.service-cards', 'padding-bottom') >= 10, '四张卡片下方保留间距');
  const formBottom = px('.estimate-note', 'top') + px('.estimate-note', 'height');
  assert.ok(formBottom < px('.cost-estimator', 'height'), '隐私协议入口不得覆盖精选案例');
}
assert.match(markup, /class="cost-card-art"><mini-icon name="calculator"[^>]+aria-hidden="true"/);
assert.match(styles, /env\(safe-area-inset-bottom\)/);
assert.doesNotMatch(styles, /filter:\s*blur|image-rendering:\s*pixelated/);
for (const source of [styles, compiledStyles]) {

  assert.match(source, /\.field-chevron\s*\{[^}]*display:\s*flex/s);
  assert.match(source, /\.supplier-ai-image\s*\{[^}]*width:\s*60rpx[^}]*height:\s*60rpx/s);
  assert.match(source, /\.supplier-option-arrow\s*\{[^}]*display:\s*flex/s);
  assert.doesNotMatch(source, /\.cost-copy\s*\{/);
}
assert.match(markup, /aria-label="别墅工程"/);
assert.match(markup, /aria-label="室内装修"/);
assert.doesNotMatch(markup, /点击按钮视为同意/);
assert.match(markup, /data-url="\/pages\/privacy\/privacy\?type=privacy"/);
assert.doesNotMatch(markup, /估算结果仅供参考/);
for (const stylesheet of [styles, compiledStyles]) {
  for (const selector of ['home-canvas', 'assistant-section', 'assistant-entry', 'service-cards', 'service-card']) {
    const rule = stylesheet.split('.' + selector + ' {')[1]?.split('}')[0];
    assert.ok(rule, selector);
    assert.doesNotMatch(rule, /position:\s*absolute/, selector + ' 必须随内容向下排布');
    if (selector !== 'service-card') assert.doesNotMatch(rule, /(?:^|\s)height:/, selector + ' 高度须跟随内容');
  }
  assert.match(stylesheet, /\.service-cards\s*\{[^}]*display:\s*flex;[^}]*flex-wrap:\s*wrap;/);
  const entryStyle = stylesheet.match(/\.assistant-section\s*\{([^}]+)\}/)?.[1] || '';
  assert.match(entryStyle, /position:\s*relative/, 'The assistant section must paint above the taller home background');
  assert.match(entryStyle, /z-index:\s*1\b/);
}
console.log('Restored cards, estimator and cases do not overlap, with safe bottom padding');
