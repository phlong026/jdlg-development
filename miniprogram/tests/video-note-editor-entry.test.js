'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const root = path.join(__dirname, '../miniprogram');
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const canCompile = fs.existsSync(compiler);
const video = { content_id: 'video-note', title: '视频笔记', status: 'published', version: 2, revision: 3, presentation: 'video', body_format: 'article_v2' };
const fixtures = [video, { ...video, content_id: 'video-draft', status: 'draft', version: 0 },
  { ...video, content_id: 'video-read-only', read_only: true }, { ...video, content_id: 'video-legacy', body_format: 'plain' },
  { ...video, content_id: 'gallery-note', presentation: 'gallery' }];

function compile(entry, ...includes) {
  const result = spawnSync(compiler, [entry, ...includes], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  return context.$gwx(entry);
}

function workbench() {
  const navigations = [], modals = [];
  let definition;
  const api = {
    workbenchAuthorization: async () => ({ allowed: true, status: 'active' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
    listContents: async () => ({ items: fixtures }),
    importCapabilities: async () => ({ enabled: false }),
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.js'), 'utf8'), {
    Page: value => { definition = value; },
    require(name) {
      if (name.endsWith('/workbench-organization')) return { data: {}, methods: {} };
      if (name.endsWith('/phase3-api')) return api;
      return require(path.join(root, 'pages/contentworkbench', name));
    },
    wx: { getStorageSync: () => 'account-a', navigateTo: ({ url }) => navigations.push(url), showModal: value => modals.push(value) },
    clearTimeout, setTimeout, console,
  });
  const page = { ...definition, data: { ...definition.data, __profileAccessMounted: true },
    setData(updates, cb) {
      for (const [key, value] of Object.entries(updates)) {
        const row = /^(\w+)\[(\d+)\]$/.exec(key);
        if (row) this.data[row[1]][Number(row[2])] = value;
        else this.data[key] = value;
      }
      cb?.();
    } };
  return { page, navigations, modals };
}

test('video title and body labels stay visible with and without a saved video', { skip: !canCompile }, () => {
  const render = compile('./pages/contentedit/contentedit.wxml', './components/content-presentation/content-presentation.wxml');
  for (const hasVideo of [false, true]) {
    const data = { __profileAccessMounted: true, presentation: 'video', title: hasVideo ? '已保存标题' : '', postText: hasVideo ? '已保存正文' : '',
      videoBlocks: hasVideo ? [{ media_id: 'asset-one', asset: { local_path: '/tmp/fixture.mp4' } }] : [] };
    const tree = JSON.stringify(render(data));
    assert.match(tree, /video-field-label[^\n]*?"children":\["视频标题"\]/);
    assert.match(tree, /video-field-label[^\n]*?"children":\["正文"/);
    assert.match(tree, /"bindinput":"setField"/);
    assert.match(tree, /"bindinput":"editPostText"/);
    if (hasVideo) { assert.match(tree, /"value":"已保存标题"/); assert.match(tree, /"value":"已保存正文"/); }
  }
});

test('editable published video offers a separate action and still opens its reader by default', { skip: !canCompile }, async () => {
  const { page, navigations } = workbench();
  await page.load(true);
  const render = compile('./pages/contentworkbench/contentworkbench.wxml', './pages/contentworkbench/content-card.wxml');
  const tree = JSON.stringify(render(page.data));
  assert.equal((tree.match(/"catchtap":"editPublishedVideo"/g) || []).length, 1);
  assert.doesNotMatch(JSON.stringify(render({ ...page.data, organizing: true })), /editPublishedVideo/);
  const event = id => ({ currentTarget: { dataset: { id, status: video.status, version: video.version } } });
  page.openContent(event(video.content_id));
  page.editPublishedVideo(event(video.content_id));
  ['video-draft', 'video-read-only', 'video-legacy', 'gallery-note'].forEach(id => page.editPublishedVideo(event(id)));
  page.setData({ organizing: true });
  page.editPublishedVideo(event(video.content_id));
  assert.deepEqual(navigations, [
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=video-note&content_version=2',
    '/pages/contentedit/contentedit?id=video-note',
  ]);
});

test('deleting the source note explains that the collection entry becomes unavailable', async () => {
  const { page, modals } = workbench();
  await page.load(true);
  page.confirmContentDelete(video.content_id, video.revision, page._epoch);
  assert.match(modals[0].content, /所在合集中的该条内容也会失效/);
  assert.match(modals[0].content, /素材与历史记录保留/);
});
