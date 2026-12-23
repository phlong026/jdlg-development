const assert = require('assert');
const fs = require('fs');
const path = require('path');

const root = path.resolve(__dirname, '..', 'miniprogram');
const listPage = fs.readFileSync(path.join(root, 'pages/release/publishablematerials.js'), 'utf8');
const listWxml = fs.readFileSync(path.join(root, 'pages/release/publishablematerials.wxml'), 'utf8');
const publishPage = fs.readFileSync(path.join(root, 'pages/release/designerworkpublish.js'), 'utf8');
const publishWxml = fs.readFileSync(path.join(root, 'pages/release/designerworkpublish.wxml'), 'utf8');
const appConfig = fs.readFileSync(path.join(root, 'app.json'), 'utf8');

function testPublishableMaterialsUsesTrustedPresentation() {
  assert.ok(listPage.includes('presentation'));
  assert.ok(listPage.includes("presentation === 'video'"));
  assert.ok(listPage.includes('item && item.type'));
  assert.ok(listPage.includes("label: '全部'"));
  assert.ok(listPage.includes("label: '视频'"));
  assert.ok(listPage.includes('已授权 · 可分享'));
  assert.ok(listWxml.includes('加载更多'));
}
function testDesignerPublishBoundariesAreExplicit() {
  assert.ok(publishPage.includes('视频创建暂未开放'));
  assert.ok(publishPage.includes('草稿保存暂未开放'));
  assert.ok(publishWxml.includes('关联项目'));
  assert.ok(publishWxml.includes('替换封面'));
  assert.ok(publishWxml.includes('{{form.name.length}}/40'));
  assert.ok(publishWxml.includes('{{form.description.length}}/300'));
  assert.ok(appConfig.includes('publishablematerials'));
}

testPublishableMaterialsUsesTrustedPresentation();
testDesignerPublishBoundariesAreExplicit();
console.log('publishable materials and designer publish page tests passed');
