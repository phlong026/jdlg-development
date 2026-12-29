const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/index/index.js'), 'utf8');
let config, route, toast, api, tabRequest;
const app = { globalData: {} };
vm.runInNewContext(source, {
  exports: {},
  require: name => {
    if (name.endsWith('agent-home')) return require('./home-agent-stub');
    if (name.endsWith('costRegions')) return require('../miniprogram/utils/costRegions.js');
    if (name.endsWith('homeAssets')) return require('../miniprogram/utils/homeAssets.js');
    return { resolveAssetPath: p => p };
  },
  Page: value => { config = value; },
  getApp: () => app,
  wx: {
    navigateTo: options => { api = 'navigateTo'; route = options.url; },
    switchTab: options => { api = 'switchTab'; route = options.url; tabRequest = options; },
    showToast: options => { toast = options.title; },
  },
  console,
});
function page() {
  route = toast = api = tabRequest = undefined;
  return { ...config, data: { ...config.data }, setData(values) { Object.assign(this.data, values); } };
}
const blank = page();
blank.onQuickEstimate();
assert.equal(route, undefined);
assert.equal(toast, '请选择所在地区');
const selected = page();
selected.onQuickRegionChange({ detail: { value: [0, 0] } });
assert.equal(selected.data.quickRegionText, '福建 / 泉州');
selected.onQuickEstimate();
assert.equal(route, undefined);
assert.equal(toast, '请输入有效的建筑面积');
for (const value of ['0', '-1', 'Infinity', 'abc']) {
  selected.onQuickAreaInput({ detail: { value } });
  selected.onQuickEstimate();
  assert.equal(route, undefined);
}
selected.onQuickAreaInput({ detail: { value: '320' } });
selected.onQuickEstimate();
assert.equal(route, '/pages/aicost/aicost?source=home_quick_estimate&projectType=rural_villa&province=%E7%A6%8F%E5%BB%BA&city=%E6%B3%89%E5%B7%9E&buildingArea=320');
selected.onQuickProjectChange({ currentTarget: { dataset: { type: 'renovation' } } });
assert.equal(selected.data.quickProjectType, 'renovation');
selected.onQuickAreaInput({ detail: { value: '0' } });
selected.onQuickEstimate();
assert.equal(toast, '请输入有效的装修面积');
selected.onQuickAreaInput({ detail: { value: '320' } });
selected.onQuickEstimate();
assert.equal(route, '/pages/renovationbudget/index?source=home_quick_estimate&province=%E7%A6%8F%E5%BB%BA&city=%E6%B3%89%E5%B7%9E&area=320');
selected.onQuickProjectChange({ currentTarget: { dataset: { type: 'unknown' } } });
assert.equal(selected.data.quickProjectType, 'renovation');
selected.onOpenPage({ currentTarget: { dataset: { url: '/pages/template/template' } } });
assert.equal(api, 'switchTab');
selected.onOpenPage({ currentTarget: { dataset: { url: '/pages/aitools/aitools' } } });
assert.equal(api, 'navigateTo');
const markup = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/index/index.wxml'), 'utf8');
for (const name of ['乡村别墅', '城市更新', '造价测算', '综合设计', '在线客服', '拍照出方案', 'AI生图工具']) {
  assert.match(markup, new RegExp(`aria-label="${name}"`));
}
function tapEntry(name) {
  const button = markup.match(new RegExp('<(?:view|image)\\b[^>]*aria-label="' + name + '"[^>]*>'))?.[0];
  assert.ok(button, name);
  const handler = button.match(/bindtap="(\w+)"/)[1];
  const dataset = Object.fromEntries([...button.matchAll(/data-(\w+)="([^"]+)"/g)].map(([, key, value]) => [key, value]));
  const card = page();
  card.data.assistantVoiceStage = 'idle';
  card[handler]({ currentTarget: { dataset } });
}
for (const [name, topic] of [['乡村别墅', 'villa'], ['城市更新', 'renovation'], ['综合设计', 'design']]) {
  tapEntry(name);
  assert.equal(api, 'switchTab', name);
  assert.equal(route, '/pages/template/template');
  assert.equal(app.globalData.homeTemplateEntry.topic, topic);
}
const stale = tabRequest;
const previousEntry = app.globalData.homeTemplateEntry;
tapEntry('综合设计');
const currentEntry = app.globalData.homeTemplateEntry;
assert.notEqual(currentEntry, previousEntry);
stale.fail();
assert.equal(app.globalData.homeTemplateEntry, currentEntry, '旧跳转的失败回调不能清除新选择');
assert.equal(toast, undefined);
tabRequest.fail();
assert.equal(app.globalData.homeTemplateEntry, undefined);
assert.match(toast, /失败/);
for (const [name, target] of [
  ['造价测算', '/pages/aicost/aicost'],
  ['AI设计', '/pages/aigenerate/aigenerate?source=index'],
  ['拍照出方案', '/pages/aigenerate/aigenerate?source=index'],
  ['AI生图工具', '/pages/aitools/aitools'],
]) {
  tapEntry(name);
  assert.equal(api, 'navigateTo');
  assert.equal(route, target);
  assert.equal(app.globalData.homeTemplateEntry, undefined);
}
assert.match(markup, /bindchange="onQuickRegionChange"/);
assert.match(markup, /bindinput="onQuickAreaInput"/);
assert.match(markup, /bindtap="onQuickEstimate"/);
assert.match(markup, /<mini-icon[^>]+name="chevron-down"[^>]+aria-hidden="true"/);
const estimator = markup.slice(markup.indexOf('<view class="cost-estimator"'), markup.indexOf('<nickname-guard'));
assert.doesNotMatch(estimator, /[›×]/u);
assert.doesNotMatch(estimator, /10秒估算|立即估算|点击按钮视为同意/);
assert.match(estimator, /继续即同意[\s\S]*《隐私协议》/);
const assistantStart = markup.indexOf('<view class="assistant-entry"');
const estimatorStart = markup.indexOf('<view class="cost-estimator"');
assert.ok(assistantStart >= 0 && estimatorStart > assistantStart);
const releasedLayout = markup.slice(0, assistantStart) + markup.slice(estimatorStart);
assert.doesNotMatch(releasedLayout, /[🔔›✕✎×💬☎🤖]/u);
for (const name of ['notification', 'chevron-right', 'close', 'comment', 'call']) {
  assert.match(markup, new RegExp(`<mini-icon[^>]+name="${name}"[^>]+aria-hidden="true"`));
}
assert.match(markup, /class="supplier-ai-image"[^>]+src="\{\{homeAssets\.customerService\}\}"[^>]+aria-hidden="true"/);
for (const label of ['关闭功能介绍', '关闭联系服务商', '在线客服', '电话咨询', '智能客服', '关闭企业微信二维码']) {
  assert.match(markup, new RegExp(`aria-label="${label}"`));
}
assert.doesNotMatch(markup, /home-art\.png|project-rural\.png|project-urban\.png/);
for (const name of ['costStats', 'ruralVilla', 'urbanBuilding', 'location', 'ruler', 'estimateButton']) {
  assert.match(markup, new RegExp(`src="\\{\\{homeAssets\\.${name}\\}\\}"`));
}
assert.equal(Object.keys(selected.data.homeAssets).length, 29);
assert.match(selected.data.homeAssets.brandScene, /^https:\/\/static\.jiadilingguang\.com\/assets\/home-releases\/20261010-b52afc7c12b5\//);
assert.match(markup, /placeholder="请输入"/);
assert.match(markup, /quickRegionText \|\| '请选择'/);
assert.match(markup, /<button class="hotspot quick-estimate"[^>]*bindtap="onQuickEstimate"/);
console.log('Home reference navigation, project selection, region, validation and estimate handoff passed');
