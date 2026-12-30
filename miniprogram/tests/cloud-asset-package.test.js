const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const root = path.resolve(__dirname, '..');
const runtimeRoot = path.join(root, 'miniprogram');
const manifest = require('../assets-cloud-manifest.json');
const { resolveAssetPath } = require('../miniprogram/utils/asset');

function isIgnored(config, name) {
  return config.packOptions.ignore.some(rule => rule.type === 'folder'
    ? name.startsWith(rule.value + '/') : name === rule.value);
}

test('云端发布清单锁定所有图片原件，运行时解析到相同版本', () => {
  assert.equal(manifest.assets.length, 45);
  for (const item of manifest.assets) {
    const bytes = fs.readFileSync(path.join(runtimeRoot, item.path));
    assert.equal(bytes.length, item.bytes);
    assert.equal(crypto.createHash('sha256').update(bytes).digest('hex'), item.sha256);
    assert.equal(resolveAssetPath('/' + item.path), item.url);
    assert.ok(item.url.startsWith(manifest.baseUrl + '/'));
  }
});

test('两个工程入口保留导航图和本地分享图，并排除云图', () => {
  const app = require('../miniprogram/app.json');
  const nativeIcons = new Set(app.tabBar.list.flatMap(item => [item.iconPath, item.selectedIconPath]));
  assert.equal(nativeIcons.size, 5);
  for (const file of ['project.config.json', 'miniprogram/project.config.json']) {
    const config = JSON.parse(fs.readFileSync(path.join(root, file)));
    const shareImages = ['pages/renovationbudget/assets/invite-chat.jpg', 'pages/renovationbudget/assets/invite-timeline.jpg'];
    assert.deepEqual(config.packOptions.include, [
      { type: 'folder', value: 'pages/contentreader/assets/team-share' },
      ...['components/content-presentation/content-presentation.wxml', ...shareImages].map(value => ({ type: 'file', value })),
    ]);
    for (const name of ['pages/contentreader/assets/team-share/note-chat.jpg', 'pages/contentreader/assets/team-share/note-timeline.jpg']) {
      assert.equal(isIgnored(config, name), false);
      assert.ok(fs.statSync(path.join(runtimeRoot, name)).size < 160 * 1024);
    }
    for (const name of shareImages) {
      assert.equal(isIgnored(config, name), false);
      assert.ok(fs.statSync(path.join(runtimeRoot, name)).size < 100 * 1024);
    }
    for (const item of manifest.assets) {
      assert.equal(isIgnored(config, item.path), !nativeIcons.has(item.path), `${file}: ${item.path}`);
    }
  }
});

test('团队转发的两张本地封面与 8.0.140 逐字节相同，仅由阅读分包携带', () => {
  const app = require('../miniprogram/app.json');
  const reader = app.subPackages.find(pkg => pkg.root === 'pages/contentreader');
  assert.ok(reader?.pages.includes('contentreader'));
  for (const [name, sha256] of [
    ['note-chat.jpg', '8446dcde63cac7cd2ccb2a96d126c308637ec3368d935c1285f15ccd7ffce54f'],
    ['note-timeline.jpg', 'b9f7d4db56dbd2a351fec50c1d34c65110b6f53f95ea9aa913ad9b06501e9e99'],
  ]) {
    const file = path.join('assets/team-share', name);
    assert.equal(fs.existsSync(path.join(runtimeRoot, file)), false);
    const bytes = fs.readFileSync(path.join(runtimeRoot, reader.root, file));
    assert.equal(crypto.createHash('sha256').update(bytes).digest('hex'), sha256);
  }
});

test('聊天页和邀请海报通过云端地址加载图片，不遗留被排除的包内路径', () => {
  for (const page of ['customerservice', 'specadvisor']) {
    const markup = fs.readFileSync(path.join(runtimeRoot, 'pages', page, page + '.wxml'), 'utf8');
    assert.doesNotMatch(markup, /src=["']\/?assets\//);
  }
  const invite = fs.readFileSync(path.join(runtimeRoot, 'pages/Invitefriends/Invitefriends.ts'), 'utf8');
  assert.match(invite, /INVITE_POSTER_LOGO\s*=\s*resolveAssetPath\(/);
});
