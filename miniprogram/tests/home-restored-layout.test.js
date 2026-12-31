const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');

const root = path.resolve(__dirname, '../miniprogram');
const markup = fs.readFileSync(path.join(root, 'pages/index/index.wxml'), 'utf8');

test('原山水首页保留四大金刚，并把可交互的估算表单放在精选案例前', () => {
  const hero = markup.slice(0, markup.indexOf('<view class="cost-estimator"'));
  const entries = [...hero.matchAll(/class="service-card(?: cost-card)?"[^>]+data-(?:url|topic)="([^"]+)"[^>]+aria-label="([^"]+)"/g)];
  assert.deepEqual(entries.map(match => [match[2], match[1]]), [
    ['乡村别墅', 'villa'],
    ['城市更新', 'renovation'],
    ['造价测算', '/pages/aicost/aicost'],
    ['综合设计', 'design'],
  ]);
  assert.match(hero, /src="\{\{heroBgImage\}\}"/);
  assert.doesNotMatch(hero, /class="assistant-orb"/);
  assert.match(hero, /class="assistant-entry-brand"[^>]*bindtap="onAssistantShortcutTap"[^>]*data-url="\/pages\/aigenerate\/aigenerate\?source=index"[^>]*aria-label="AI设计"/);
  assert.match(hero, /aria-label="每日签到"/);
  assert.match(hero, /aria-label="邀请好友"/);
  const formStart = markup.indexOf('<view class="cost-estimator"');
  const casesStart = markup.indexOf('<view class="case-section"');
  assert.ok(formStart > markup.indexOf('aria-label="综合设计"'));
  assert.ok(casesStart > formStart);
  const form = markup.slice(formStart, casesStart);
  for (const text of ['建房造价快速估算', '项目类型', '别墅工程', '室内装修', '所在地区', '建筑面积', '装修面积', '继续填写']) {
    assert.ok(form.includes(text), `缺少表单内容: ${text}`);
  }
  for (const handler of ['onQuickProjectChange', 'onQuickRegionChange', 'onQuickAreaInput', 'onQuickEstimate']) {
    assert.ok(form.includes(`="${handler}"`), `缺少交互绑定: ${handler}`);
  }
  assert.doesNotMatch(markup, /building-report-entry|先想清楚怎么住|service-grid|brand-backdrop/);
});

test('助手两个快捷入口只保留图标及居中主标题', () => {
  const buttons = [...markup.matchAll(/<view class="assistant-shortcut"[^>]*>([\s\S]*?)<\/view>/g)];
  assert.equal(buttons.length, 2);
  assert.deepEqual(buttons.map(([, content]) => content.replace(/<[^>]+>/g, '').trim()), ['拍照出方案', 'AI 生图工具']);
  assert.ok(buttons[0][1].includes('class="assistant-camera" aria-hidden="true"'));
  assert.match(buttons[1][1], /<mini-icon name="image"/);
  for (const ext of ['scss', 'wxss']) {
    const styles = fs.readFileSync(path.join(root, 'pages/index/index.' + ext), 'utf8');
    assert.match(styles, /\.assistant-shortcut\s*\{[^}]*justify-content:\s*center;/);
  }
});
