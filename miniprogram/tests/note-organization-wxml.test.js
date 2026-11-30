'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const compiler = '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const root = path.join(__dirname, '../miniprogram');
function renderer(file, imports = []) {
  const result = spawnSync(compiler, [file, ...imports], { cwd: root, encoding: 'utf8', timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  return data => JSON.stringify(context.$gwx(file)(data));
}
test('native note-list render exposes both floating actions and hides them during selection', { skip: !fs.existsSync(compiler) }, () => {
  const render = renderer('./pages/contentworkbench/contentworkbench.wxml', ['./pages/contentworkbench/content-card.wxml']);
  const data = { __profileAccessMounted: true, view: 'studio', loading: false, context: { owner_choices: [] }, items: [{ content_id: 'note-first' }], visibleItems: [], organizationTags: [], organizing: false };
  const normal = render(data);
  assert.match(normal, /organization-floating/); assert.match(normal, /加入合集/); assert.match(normal, /移出合集/);
  const selecting = render({ ...data, organizing: true, organizeMode: 'remove', selectedNoteCount: 2 });
  assert.doesNotMatch(selecting, /organization-floating/); assert.match(selecting, /选择移出位置/);
  assert.doesNotMatch(render({ ...data, loginRequired: true }), /organization-floating/);
});
test('tag sheet renders preservation as a fixed rule and identifies partial ownership', { skip: !fs.existsSync(compiler) }, () => {
  const render = renderer('./components/note-organization/note-organization.wxml');
  const data = { visible: true, title: '添加标签', isTags: true, mode: 'tags-add', items: [{}, {}, {}], rows: [{ tag_id: 'yard', name: '庭院', existing_count: 1, checked: true }], actionText: '为3篇添加1个标签' };
  const visible = render(data);
  assert.match(visible, /保留每篇笔记原有的其他标签/); assert.match(visible, /1\/3 篇已有/);
  assert.doesNotMatch(visible, /checkbox-group/);
  assert.doesNotMatch(render({ ...data, visible: false }), /庭院|已有|添加标签/);
});
