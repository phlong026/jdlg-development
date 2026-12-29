'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const read = file => fs.readFileSync(path.join(root, file), 'utf8');
const visit = 'pages/visitdetail/visitdetail';
const profile = 'components/nickname-guard/nickname-guard';

test('P1 visitor project cards encode the selected project and ignore stale rows', () => {
  let page;
  const urls = [];
  vm.runInNewContext(read(visit + '.js'), {
    Page: obj => { page = obj; },
    wx: { navigateTo: ({url}) => urls.push(url) },
    require: id => id.endsWith('/visitor-presentation') ? require(path.join(root, 'pages/sharevisits/visitor-presentation')) : {},
  });
  const rows = read(visit + '.wxml').match(/<view [^>]*bindtap="openCustomerProject"[^>]*>/g);
  assert.equal(rows.length, 2);
  for (const row of rows) assert.ok(row.includes('data-id="{{item.project_id}}"'));
  const id = 'house/&+ 甲';
  page.data.projectActivities = [{project_id: 'first'}, {project_id: id}];
  const event = { currentTarget: { dataset: { id } } };
  page.openCustomerProject(event);
  page.data.projectActivities = [];
  page.openCustomerProject(event);
  assert.deepEqual(urls, ['/pages/projectnotes/projectnotes?project_id=' + encodeURIComponent(id)]);
});

test('P1 visitor detail keeps WXML block and view tags properly nested', () => {
  const stack = [];
  const markup = read(visit + '.wxml').replace(/<!--[\s\S]*?-->/g, '');
  for (const [tag, close, type] of markup.matchAll(/<(\/?)(view|block)\b(?:[^>"']|"[^"]*"|'[^']*')*>/g)) {
    if (close) assert.equal(stack.pop(), type, tag);
    else if (!tag.endsWith('/>')) stack.push(type);
  }
  assert.deepEqual(stack, []);
});

test('P1 content cards keep distinct identified and anonymous visitors separate from page views', () => {
  const ctx = { Page() {}, require: () => ({}) };
  vm.runInNewContext(read('pages/contentworkbench/contentworkbench.js'), ctx);
  const item = {content_id:'abc', page_views:31, identified_count:5, anonymous_count:3};
  const row = ctx.contentRow(item);
  assert.equal(row.view_count, 31);
  assert.equal(row.visitor_count, 8);
  assert.equal(ctx.contentRow({content_id:'abc', page_views:31}, row).visitor_count, 0);
});

function styles(file, selector) {
  const rule = read(file).split('}').find(part => part.split('{')[0].trim().endsWith(selector));
  assert.ok(rule, selector);
  return rule.split('{').at(-1).replace(/\s/g, '');
}

test('P1 reminder actions have bounded widths inside the settings panel', () => {
  const panel = 'pages/messagecenter/messagecenter';
  for (const [name, width] of [['panel-close',72],['panel-action',112]]) {
    assert.ok(read(panel + '.wxml').includes('class="' + name + '"'));
    assert.ok(styles(panel + '.scss', '.' + name).includes('max-width:' + width + 'rpx'));
  }
});

test('P1 empty project package keeps the return action on a separate row', () => {
  const dir = 'pages/projectpackage/projectpackage';
  assert.match(read(dir+'.wxml'), /class="empty-state">\s*<text>[^<]+<\/text>\s*<button class="secondary" bindtap="handleBack"/);
  const rule = styles(dir+'.wxss','.empty-state');
  assert.ok(rule.includes('display:flex') && rule.includes('flex-direction:column'));
});

test('P1 nickname avatar keeps a square border box over native button defaults', () => {
  assert.match(read(profile+'.wxml'), /class="ng-avatar-btn" open-type="chooseAvatar"/);
  const rule = styles(profile+'.scss','.nickname-guard .ng-avatar-btn');
  for (const value of ['width:128rpx','height:128rpx','box-sizing:border-box','border-radius:50%']) assert.ok(rule.includes(value));
});

test('P1 embedded profile confirmation keeps the purpose and hides duplicate welcome copy', () => {
  const markup = read(profile+'.wxml');
  assert.ok(markup.includes('wx:if="{{!embedded}}" class="ng-welcome"'));
  assert.ok(markup.includes('wx:if="{{usageText}}" class="ng-purpose"'));
  assert.ok(!markup.includes('class="ng-desc"'));
});

test('P1 video editor has one reference add action regardless of material count', () => {
  const markup = read('pages/aivideostudio/generate.wxml');
  assert.equal(markup.split('bindtap="chooseReferenceMaterial"').length-1, 1);
  assert.ok(!markup.includes('class="reference-empty"'));
});
