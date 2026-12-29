'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const applyPageData = require('./apply-page-data');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const root = path.join(__dirname, '../miniprogram/pages');
const wxmlCompiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';

function loadEditor(apiOverrides = {}, wxOverrides = {}, timerOverrides = {}) {
  let definition;
  const navigations = [];
  const navigationOptions = [];
  const toasts = [];
  const modals = [], backs = [];
  const actionSheets = [];
  const mediaChoosers = [];
  const clipboards = [], imagePreviews = [], mediaPreviews = [], scrolls = [];
  let aiStreamOptions = null;
  let sessionToken = 'session-token';
  const api = {
    workbenchAuthorization: async () => ({ allowed: true, status: 'active' }),
    mutationKey: prefix => `${prefix}-key`,
    saveContent: async () => ({ content_id: 'content-one', revision: 2, version: 0, status: 'draft' }),
    previewContent: async () => ({ preview_token: 'preview-one', content: { title: '服务端预览', body_format: 'article_v2', body: '{"schema":1,"blocks":[{"kind":"paragraph","text":"正文"}]}' } }),
    downloadWorkbenchMedia: async () => '',
    ...apiOverrides,
  };
  const wx = {
    hideShareMenu() {},
    getStorageSync: key => key === 'token' ? sessionToken : '',
    navigateTo: options => { navigations.push(options.url); navigationOptions.push(options); },
    showToast: options => toasts.push(options),
    showModal: options => modals.push(options),
    navigateBack: options => backs.push(options),
    showActionSheet: options => actionSheets.push(options),
    chooseMedia: options => mediaChoosers.push(options),
    setClipboardData: options => { clipboards.push(options.data); options.success?.(); },
    previewImage: options => imagePreviews.push(options),
    previewMedia: options => mediaPreviews.push(options),
    getWindowInfo: () => ({ windowWidth: 375 }),
    createVideoContext: () => ({ pause() {} }),
    pageScrollTo: options => scrolls.push(options),
    ...wxOverrides,
  };
  // 图片条混入模块要和页面共用同一套定时器，用例替换定时器时两边才一致。
  const timers = { setInterval, clearInterval, ...timerOverrides };
  vm.runInNewContext(
    fs.readFileSync(path.join(root, 'contentedit/contentedit.js'), 'utf8'),
    {
      Page: page => { definition = page; }, wx, Promise, JSON, Set, Map, ...timers,
      require: id => {
        if (id.includes('phase3-api')) return api;
        if (id.includes('ai-stream')) return { startAIStream: options => { aiStreamOptions = options; return { abort() {} }; } };
        if (id.includes('writing-policy')) return require(path.join(__dirname, '../miniprogram/utils/writing-policy.js'));
        if (id.includes('content-presentation')) return require(path.join(__dirname, '../miniprogram/utils/content-presentation.js'));
        if (id.includes('article-editor')) return require(path.join(__dirname, '../miniprogram/utils/article-editor.js'));
        if (id.includes('gallery-strip')) return require('./load-page-mixin')(path.join(__dirname, '../miniprogram/utils/gallery-strip.js'), { wx, ...timers });
        return { preserveLayoutBody: (_layout, fallback) => fallback, renderArticleDocument: () => [] };
      },
    },
  );
  const page = {
    ...definition,
    data: { ...definition.data },
    _token: 'session-token',
    _epoch: 1,
    _visible: true,
    setData(values) { applyPageData(this.data, values); },
  };
  return { page, navigations, navigationOptions, toasts, modals, backs, actionSheets, mediaChoosers, clipboards, imagePreviews, mediaPreviews, scrolls, aiStream: () => aiStreamOptions, token(value) { sessionToken = value; } };
}

test('draft preview opens only body-order deduped foreground images', () => {
  const { page, imagePreviews } = loadEditor();
  const first = { kind: 'image', media_id: 'image-native-first', url: 'https://example.test/first.jpg' };
  const second = { kind: 'image', media_id: 'image-native-second', url: 'https://example.test/second.jpg' };
  const video = { kind: 'video', media_id: 'video-native-third', url: 'https://example.test/third.mp4' };
  page.setData({ presentationView: { kind: 'article', blocks: [first, { kind: 'paragraph', text: '图间说明' }, video, second], media: [first, video, first, second] } });
  page.openImage({ currentTarget: { dataset: { mediaId: 'image-native-second' } } });
  assert.equal(imagePreviews.length, 1);
  assert.equal(imagePreviews[0].current, second.url);
  assert.deepEqual(Array.from(imagePreviews[0].urls), [first.url, second.url]);

  page.setData({ presentationView: { kind: 'article', blocks: [first, second], media: [first, second] } });
  page.openImage({ currentTarget: { dataset: { mediaId: 'video-native-third' } } });
  assert.equal(imagePreviews.length, 1, '视频不进入图片相册');

  page.openImage({ detail: { mediaId: 'image-native-first' }, currentTarget: { dataset: {} } });
  assert.equal(imagePreviews.length, 2);
  assert.equal(imagePreviews[1].current, first.url, '保留组件 openimage detail.mediaId 契约');
});

test('draft preview falls back to the page gallery when one body image has no path', async () => {
  const downloads = [];
  const { page, imagePreviews, toasts } = loadEditor({
    downloadWorkbenchMedia: async id => {
      downloads.push(id);
      throw new Error('暂时无法下载');
    },
  });
  page._token = 'session-token';
  page._epoch = 4;
  const ready = { kind: 'image', media_id: 'image-ready-01', url: '/tmp/image-ready-01.jpg' };
  const pending = { kind: 'image', media_id: 'image-pending-02', url: '' };
  page.setData({
    id: 'draft-one', owner_id: 'owner-a', presentation: 'gallery', preview: { preview_token: 'preview-one' },
    presentationView: { kind: 'article', blocks: [ready, pending], media: [ready, pending] },
  });

  await page.openImage({ currentTarget: { dataset: { mediaId: 'image-ready-01' } } });

  let viewer = page.data.galleryImagePreview;
  assert.equal(imagePreviews.length, 0, '缺图的正文图集不得交给原生预览');
  assert.equal(toasts.length, 0, '不得用 toast 掩盖缺图');
  assert.equal(viewer.index, 0);
  assert.equal(viewer.images.length, 2, '两张前景图都登记为图库槽位');
  assert.deepEqual(Array.from(viewer.images, image => image.mediaID), ['image-ready-01', 'image-pending-02']);
  assert.deepEqual(Array.from(viewer.images, image => image.status), ['ready', 'idle']);
  assert.deepEqual(downloads, [], '已就绪的图片不重复下载');

  await page.onGalleryPreviewChange({ detail: { current: 1 } });
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.index, 1);
  assert.deepEqual(downloads, ['image-pending-02'], '滑到未就绪图片时只取当前一张');
  assert.equal(viewer.images.length, 2, '单图失败不缩小图库');
  assert.equal(viewer.images[1].status, 'error');

  await page.onGalleryPreviewChange({ detail: { current: 0 } });
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.index, 0);
  assert.equal(viewer.images[0].path, '/tmp/image-ready-01.jpg', '失败后仍可回滑到已就绪图片');
});

test('tapping an undownloaded body image opens the page gallery at that image without trusting its url', async () => {
  const downloads = [];
  let finish;
  const { page, imagePreviews } = loadEditor({
    downloadWorkbenchMedia: id => {
      downloads.push(id);
      return new Promise(resolve => { finish = resolve; });
    },
  });
  page._token = 'session-token';
  page._epoch = 2;
  const ready = { kind: 'image', media_id: 'image-ready-01', url: '/tmp/image-ready-01.jpg' };
  const pending = { kind: 'image', media_id: 'image-pending-02', url: '' };
  page.setData({ id: 'draft-one', owner_id: 'owner-a', presentationView: { kind: 'article', blocks: [ready, pending], media: [ready, pending] } });

  const opening = page.openImage({ currentTarget: { dataset: { mediaId: 'image-pending-02', url: 'https://workbench.test/media/image-pending-02' } } });

  let viewer = page.data.galleryImagePreview;
  assert.equal(imagePreviews.length, 0);
  assert.equal(viewer.index, 1);
  assert.equal(viewer.images.length, 2);
  assert.equal(viewer.images[1].path, '', '需附凭据的 URL 不得冒充已就绪原图');
  assert.equal(viewer.images[1].status, 'loading');
  assert.deepEqual(downloads, ['image-pending-02']);

  finish('/tmp/image-pending-02.jpg');
  await opening;
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.images[1].path, '/tmp/image-pending-02.jpg');
  assert.equal(viewer.images[1].status, 'ready');
});

test('imported gallery and video editors keep separate copy and tags when saved and reopened', async t => {
  for (const kind of ['gallery', 'video']) {
    await t.test(kind, async () => {
      const title = kind === 'gallery' ? '图文样本标题' : '视频样本标题';
      const description = '请选择 #A1 户型，色号 #FFAA00 作为参考。 C# 与 #未标注 保持原样。';
      const tags = ['乡居', '庭院 设计', '建筑'];
      const assetKind = kind === 'gallery' ? 'image' : 'video';
      const media = [{ media_id: 'imported-media', kind: assetKind }];
      let content = {
        content_id: 'imported-draft', revision: 1, version: 0, status: 'draft', rights: 'authorized',
        owner_id: 'owner-a', title, body_format: 'article_v2', tags, presentation: kind, media,
        body: JSON.stringify({ schema: 1, blocks: [
          { kind: 'paragraph', text: description }, { kind: assetKind, media_id: 'imported-media' },
        ] }),
      };
      const api = {
        workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
        getContent: async () => content,
        listWorkbenchMedia: async () => ({ items: media }),
        saveContent: async (input, id) => {
          assert.equal(id, 'imported-draft');
          content = { ...content, ...JSON.parse(JSON.stringify(input)), revision: 2 };
          return content;
        },
      };
      const reopen = async expectedBody => {
        const { page } = loadEditor(api);
        page.onLoad({ id: 'imported-draft' });
        await page.load();
        assert.equal(page.data.error, '');
        assert.equal(page.data.presentation, kind);
        assert.equal(page.data.title, title);
        assert.equal(page.data.postText, expectedBody);
        assert.deepEqual(Array.from(page.data.galleryTags), tags);
        assert.equal(page.data.tagsText, tags.join(' '));
        return page;
      };
      const page = await reopen(description);
      const editedDescription = description + ' 编辑保存附注。';
      page.editPostText({ detail: { value: editedDescription } });
      await page.saveDraft();
      assert.equal(content.revision, 2);
      assert.equal(content.title, title);
      assert.equal(JSON.parse(content.body).blocks.find(block => block.kind === 'paragraph').text, editedDescription);
      assert.deepEqual(content.tags, tags);
      page.onUnload();
      await reopen(editedDescription);
    });
  }
});

test('imported gallery and video editors save an empty tag list after the last chip is removed', async t => {
  // 保存时的标签以标签控件为准：全部删掉后不能退回去拆原始标签文本，否则删掉的标签又回来、带空格的还被拆开。
  for (const kind of ['gallery', 'video']) {
    await t.test(kind, async () => {
      const assetKind = kind === 'gallery' ? 'image' : 'video';
      const media = [{ media_id: 'imported-media', kind: assetKind }];
      let content = {
        content_id: 'imported-draft', revision: 1, version: 0, status: 'draft', rights: 'authorized',
        owner_id: 'owner-a', title: '样本标题', body_format: 'article_v2', tags: ['乡居', '庭院 设计', '建筑'], presentation: kind, media,
        body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '正文' }, { kind: assetKind, media_id: 'imported-media' }] }),
      };
      const api = {
        workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
        getContent: async () => content,
        listWorkbenchMedia: async () => ({ items: media }),
        saveContent: async (input, id) => {
          content = { ...content, ...JSON.parse(JSON.stringify(input)), revision: 2 };
          return content;
        },
      };
      const { page } = loadEditor(api);
      page.onLoad({ id: 'imported-draft' });
      await page.load();
      assert.equal(page.data.presentation, kind);
      assert.equal(page.data.galleryTags.length, 3);
      while (page.data.galleryTags.length) page.removeGalleryTag({ currentTarget: { dataset: { index: 0 } } });
      await page.saveDraft();
      assert.equal(content.revision, 2, 'save reached the server');
      assert.deepEqual(content.tags, []);
      page.onUnload();
    });
  }
});

test('video settings append a tag without splitting or replacing existing tags after save and reopen', { skip: !fs.existsSync(wxmlCompiler) }, async () => {
  const file = './pages/contentedit/contentedit.wxml';
  const compiled = spawnSync(wxmlCompiler, [file, './components/content-presentation/content-presentation.wxml'], {
    cwd: path.dirname(root), encoding: 'utf8', timeout: 10000, maxBuffer: 4 * 1024 * 1024,
  });
  assert.equal(compiled.status, 0, compiled.stderr);
  const context = { window: {}, console };
  vm.runInNewContext(compiled.stdout, context);
  const nodes = node => node && typeof node === 'object' ? [node, ...(node.children || []).flatMap(nodes)] : [];
  const initialTags = ['庭院 设计', '一', '二', '三', '四', '五', '六', '七', '八'];
  const media = [{ media_id: 'imported-media', kind: 'video' }];
  let content = {
    content_id: 'imported-draft', revision: 1, version: 0, status: 'draft', rights: 'authorized',
    owner_id: 'owner-a', title: '视频样本标题', body_format: 'article_v2', tags: initialTags, presentation: 'video', media,
    body: JSON.stringify({ schema: 1, blocks: [{ kind: 'video', media_id: 'imported-media' }] }),
  };
  const api = {
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
    getContent: async () => content,
    listWorkbenchMedia: async () => ({ items: media }),
    saveContent: async (input, id) => {
      assert.equal(id, 'imported-draft');
      content = { ...content, ...JSON.parse(JSON.stringify(input)), revision: 2 };
      return content;
    },
  };
  const reopen = async () => {
    const { page } = loadEditor(api);
    page.onLoad({ id: 'imported-draft' });
    await page.load();
    page.toggleSettings();
    return page;
  };
  const settings = page => {
    const tree = context.$gwx(file)({ ...page.data, __profileAccessMounted: true });
    return nodes(nodes(tree).find(node => node.attr?.class === 'settings-card'));
  };
  const page = await reopen();
  const sharedInput = settings(page).find(node => node.attr?.bindinput === 'setTags');
  if (sharedInput) {
    page[sharedInput.attr.bindinput]({ detail: { value: sharedInput.attr.value + ' 新话题' } });
  } else {
    const open = settings(page).find(node => node.attr?.bindtap === 'openGalleryTagInput');
    assert.ok(open, 'video settings exposes the tag add control');
    page[open.attr.bindtap]();
    const input = settings(page).find(node => node.attr?.bindconfirm === 'addGalleryTag');
    assert.ok(input, 'video settings renders the single-tag input');
    const event = { detail: { value: '新话题' } };
    page[input.attr.bindinput](event);
    page[input.attr.bindconfirm](event);
  }
  await page.saveDraft();
  const expected = [...initialTags, '新话题'];
  assert.equal(content.revision, 2);
  assert.deepEqual(content.tags, expected);
  page.onUnload();
  const next = await reopen();
  assert.deepEqual(Array.from(next.data.galleryTags), expected);
  assert.equal(settings(next).some(node => node.attr?.bindtap === 'openGalleryTagInput'), false, 'full list protects retained tags');
});

test('editor exposes separate draft, preview, publish and published-reader actions', async () => {
  let saves = 0;
  let previews = 0;
  const { page, navigations } = loadEditor({
    saveContent: async () => { saves += 1; return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async () => { previews += 1; return { preview_token: 'preview-one', content: { title: '预览', body_format: 'article_v2', body: '{"schema":1,"blocks":[{"kind":"paragraph","text":"正文"}]}' } }; },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });

  await page.saveDraft();
  assert.equal(saves, 1);
  assert.equal(previews, 0, '保存草稿不应强制进入预览');

  page.setData({ status: 'published', version: 3, id: 'content-one' });
  page.openPublished();
  assert.equal(navigations[0], '/pages/contentreader/contentreader?content_id=content-one&content_version=3');
});

test('inline AI streaming cannot save preview or publish a partial introduction', async () => {
  let saves = 0, previews = 0, publishes = 0;
  const { page } = loadEditor({
    saveContent: async () => { saves += 1; return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async () => { previews += 1; return { preview_token: 'preview-one' }; },
    publishContent: async () => { publishes += 1; return {}; },
  });
  page.setData({ presentation: 'gallery', title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'image', media_id: 'image-one' }, { kind: 'paragraph', text: 'AI 半截内容' }], aiInlineStreaming: true });
  await page.saveDraft();
  await page.saveAndPreview();
  await page.publish();
  assert.equal(saves, 0);
  assert.equal(previews, 0);
  assert.equal(publishes, 0);
});

test('inline AI streaming disables and debounces every destructive management action', () => {
  const { page, modals } = loadEditor();
  page.setData({ id: 'content-one', revision: 2, version: 1, status: 'published', pinned: false, moreExpanded: false, aiInlineStreaming: true });
  page.toggleMore();
  page.togglePinned();
  page.revoke();
  page.setData({ version: 0, status: 'draft' });
  page.deleteDraft();
  assert.equal(page.data.moreExpanded, false);
  assert.equal(page.data.pinned, false);
  assert.equal(modals.length, 0);

  page.setData({ aiInlineStreaming: false, version: 1, status: 'published' });
  page.revoke();
  page.setData({ aiInlineStreaming: true });
  modals[0].success({ confirm: true, content: '测试撤回' });
  assert.equal(page.data.busy, false, '弹窗打开后开始生成也不得撤回');

  page.setData({ aiInlineStreaming: false, version: 0, status: 'draft' });
  page.deleteDraft();
  page.setData({ aiInlineStreaming: true });
  modals[1].success({ confirm: true });
  assert.equal(page.data.busy, false, '弹窗打开后开始生成也不得删除');

  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(wxml, /class="plain-action editor-more"[\s\S]*disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
  assert.match(wxml, /bindtap="revoke" disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
  assert.match(wxml, /bindtap="togglePinned" disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
  assert.match(wxml, /bindtap="deleteDraft" disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
});

test('inline AI conflict also blocks revoke and delete at markup and handler boundaries', async () => {
  let revokes = 0, deletes = 0;
  const { page, modals } = loadEditor({
    revokeContent: async () => { revokes += 1; return {}; },
    deleteContentDraft: async () => { deletes += 1; return {}; },
  });
  page.setData({ id: 'content-one', revision: 2, version: 1, status: 'published', aiInlineConflict: true });
  page.revoke();
  await page.revokeContent('原因');
  page.setData({ version: 0, status: 'draft' });
  page.deleteDraft();
  await page.deleteDraftConfirmed();
  assert.equal(modals.length, 0);
  assert.equal(revokes, 0);
  assert.equal(deletes, 0);
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(wxml, /bindtap="revoke" disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
  assert.match(wxml, /bindtap="deleteDraft" disabled="\{\{busy \|\| aiInlineStreaming \|\| aiInlineConflict\}\}"/);
});

test('publish saves the latest draft, requests a current preview token, then publishes without opening preview', async () => {
  const calls = [];
  const { page, navigations } = loadEditor({
    saveContent: async draft => { calls.push(['save', draft.title]); return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async (id, revision) => { calls.push(['preview', id, revision]); return { preview_token: 'preview-current', content: { title: '庭院方案', body_format: 'article_v2', body: '{"schema":1,"blocks":[{"kind":"paragraph","text":"正文"}]}' } }; },
    publishContent: async (id, revision, token) => { calls.push(['publish', id, revision, token]); return { content: { content_id: id, revision: 3, version: 1, status: 'published' } }; },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });

  await page.publish();

  assert.deepEqual(calls, [
    ['save', '庭院方案'],
    ['preview', 'content-one', 2],
    ['publish', 'content-one', 2, 'preview-current'],
  ]);
  assert.equal(page.data.status, 'published');
  assert.equal(page.data.preview, null, '发布完不应强制渲染预览页');
  assert.equal(navigations.length, 0, '阅读页跳转由现有延迟逻辑触发');
});

test('publishing a video without a cover is blocked until one is chosen and saved', async () => {
  const calls = [];
  const { page } = loadEditor({
    saveContent: async () => { calls.push('save'); return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async () => { calls.push('preview'); return { preview_token: 'preview-one', content: { title: '邀请函', body_format: 'article_v2', body: '{"schema":1,"blocks":[{"kind":"paragraph","text":"正文"}]}' } }; },
    publishContent: async (id, revision, token) => { calls.push('publish'); return { content: { content_id: id, revision: 3, version: 1, status: 'published' } }; },
  });
  page.setData({ presentation: 'video', context: { presentation_formats: ['video'], video_editor_fields: true }, owner_id: 'owner-a', rights: 'own', title: '邀请函', blocks: [{ kind: 'video', media_id: 'video-one', caption: '' }] });

  await page.publish();
  assert.deepEqual(calls, [], '无封面不得保存或发布');
  assert.match(page.data.error, /封面/, '必须提示先选封面');

  page.setData({ pendingVideoCover: { path: 'wxfile://frame.jpg' } });
  await page.publish();
  assert.deepEqual(calls, [], '封面选了但未保存同样不能发布');
  assert.match(page.data.error, /保存/);

  page.setData({ pendingVideoCover: null, cover_media_id: 'cover-one' });
  await page.publish();
  assert.deepEqual(calls, ['save', 'preview', 'publish'], '补上封面后发布正常走通');
  assert.equal(page.data.status, 'published');
});

test('publish stops after save when the user changes the draft during the request', async () => {
  let finishSave;
  let previews = 0;
  const { page } = loadEditor({
    saveContent: () => new Promise(resolve => { finishSave = resolve; }),
    previewContent: async () => { previews += 1; return { preview_token: 'must-not-run' }; },
  });
  page.setData({ title: '原标题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });
  const pending = page.publish();
  page.setData({ title: '保存期间改了标题' });
  finishSave({ content_id: 'content-one', revision: 2, version: 0, status: 'draft' });
  await pending;
  assert.equal(previews, 0);
  assert.match(page.data.notice, /未保存修改/);
});

test('an unbound publisher can keep editing a saved draft and is not reported as published', async () => {
  let publications = 0;
  const { page } = loadEditor({
    saveContent: async () => ({ content_id: 'content-one', revision: 2, version: 0, status: 'draft' }),
    previewContent: async () => ({ preview_token: 'preview-current' }),
    publishContent: async () => {
      publications++;
      throw Object.assign(new Error('当前发布账号未绑定微信，请先绑定微信后再发布'), { statusCode: 428 });
    },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '保留正文' }] });
  await page.publish();
  assert.equal(publications, 1);
  assert.match(page.data.error, /当前发布账号未绑定微信/);
  assert.equal(page.data.title, '庭院方案');
  assert.equal(page.data.blocks[0].text, '保留正文');
  assert.equal(page.data.status, 'draft');
  assert.equal(page.data.busy, false);
  assert.notEqual(page.data.denied, true);
});

test('an uncertain publish retry reuses the saved revision and preview token instead of creating another draft revision', async () => {
  let saves = 0, previews = 0, publications = 0;
  const { page } = loadEditor({
    saveContent: async () => { saves += 1; return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async () => { previews += 1; return { preview_token: 'preview-current' }; },
    publishContent: async id => {
      publications += 1;
      if (publications === 1) throw new Error('网络超时，结果待确认');
      return { content: { content_id: id, revision: 3, version: 1, status: 'published' } };
    },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });

  await page.publish();
  assert.match(page.data.error, /结果待确认/);
  await page.publish();

  assert.equal(saves, 1);
  assert.equal(previews, 1);
  assert.equal(publications, 2);
  assert.equal(page.data.status, 'published');
});

test('a 409 publish conflict discards the checkpoint and asks the next retry to validate again', async () => {
  let saves = 0, previews = 0, publications = 0;
  const { page } = loadEditor({
    saveContent: async () => { saves += 1; return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
    previewContent: async () => { previews += 1; return { preview_token: `preview-${previews}` }; },
    publishContent: async id => {
      publications += 1;
      if (publications === 1) { const error = new Error('预览已过期'); error.statusCode = 409; throw error; }
      return { content: { content_id: id, revision: 3, version: 1, status: 'published' } };
    },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });

  await page.publish();
  assert.match(page.data.error, /校验已过期/);
  await page.publish();

  assert.equal(saves, 2);
  assert.equal(previews, 2);
  assert.equal(publications, 2);
});

test('a 409 from an opened preview clears its stale token so retry saves and validates again', async () => {
  const calls = [];
  let publications = 0;
  const { page } = loadEditor({
    saveContent: async () => { calls.push('save'); return { content_id: 'content-one', revision: 3, version: 0, status: 'draft' }; },
    previewContent: async (id, revision) => { calls.push(['preview', id, revision]); return { preview_token: 'preview-fresh' }; },
    publishContent: async (id, revision, token) => {
      calls.push(['publish', id, revision, token]);
      publications += 1;
      if (publications === 1) { const error = new Error('预览已过期'); error.statusCode = 409; throw error; }
      return { content: { content_id: id, revision: 4, version: 1, status: 'published' } };
    },
  });
  page.setData({
    id: 'content-one', revision: 2, title: '庭院方案', owner_id: 'owner-a',
    blocks: [{ kind: 'paragraph', text: '正文' }],
    preview: { preview_token: 'preview-stale' }, previewBlocks: [{ kind: 'paragraph', text: '正文' }],
    previewCover: { media_id: 'cover-stale' }, previewLayoutBlocks: [{ kind: 'layout' }], previewLayoutReadOnly: true,
  });

  await page.publish();
  assert.equal(page.data.preview, null, '过期的可选预览不能继续被发布重试复用');
  assert.equal(page.data.previewBlocks.length, 0);
  assert.equal(page.data.previewCover, null);
  assert.equal(page.data.previewLayoutBlocks.length, 0);
  assert.equal(page.data.previewLayoutReadOnly, false);

  await page.publish();

  assert.deepEqual(calls, [
    ['publish', 'content-one', 2, 'preview-stale'],
    'save',
    ['preview', 'content-one', 3],
    ['publish', 'content-one', 3, 'preview-fresh'],
  ]);
  assert.equal(page.data.status, 'published');
});

test('edits made after the publish request stay unsaved and do not get mistaken for the published snapshot', async () => {
  let finishPublish;
  const { page, navigations, toasts } = loadEditor({
    saveContent: async () => ({ content_id: 'content-one', revision: 2, version: 0, status: 'draft' }),
    previewContent: async () => ({ preview_token: 'preview-current' }),
    publishContent: () => new Promise(resolve => { finishPublish = resolve; }),
  });
  page.setData({ title: '请求时标题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '请求时正文' }] });
  const pending = page.publish();
  await new Promise(resolve => setImmediate(resolve));
  page.setData({ title: '发布请求后新改的标题' });
  finishPublish({ content: { content_id: 'content-one', revision: 3, version: 1, status: 'published' } });
  await pending;

  assert.equal(page.data.status, 'published', '服务端真实成功必须反映');
  assert.equal(page.data.title, '发布请求后新改的标题', '新输入不得丢失');
  assert.match(page.data.notice, /已发布.*未保存修改/);
  assert.notEqual(page._savedSignature, page.draftSignature(), '当前新输入不得被标记为已发布');
  assert.equal(navigations.length, 0, '有新修改时不自动跳走');
  page.openPublished();
  assert.match(toasts.at(-1).title, /尚未发布/);
});

test('returning from preview keeps edits and forces direct publish to request a new token', async () => {
  let publications = 0;
  let previews = 0;
  const { page } = loadEditor({
    previewContent: async () => { previews += 1; return { preview_token: 'fresh-preview' }; },
    publishContent: async id => { publications += 1; return { content: { content_id: id, revision: 3, version: 1, status: 'published' } }; },
  });
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '保留正文' }], preview: { preview_token: 'old-preview' }, previewBlocks: [{ text: '旧预览' }] });
  page.returnToEdit();
  assert.equal(page.data.title, '庭院方案');
  assert.equal(page.data.blocks[0].text, '保留正文');
  assert.equal(page.data.preview, null);
  assert.equal(page.data.previewBlocks.length, 0);
  await page.publish();
  assert.equal(previews, 1);
  assert.equal(publications, 1);
});

test('new content type opens its chooser once after authorization without triggering for saved content', () => {
  const { page } = loadEditor();
  let selections = 0;
  page.chooseMedia = () => { selections += 1; };
  page.onLoad({ action: 'media' });
  page.performCreateAction();
  assert.equal(selections, 0);
  page._loaded = true;
  page.setData({ context: { enabled: true, can_manage: true, media_upload_configured: true } });
  page.performCreateAction();
  page.performCreateAction();
  assert.equal(selections, 1);
  page.onLoad({ id: 'saved-content', action: 'media' });
  page.performCreateAction();
  assert.equal(selections, 1);
});

test('new video notes wait for the add card before opening a source chooser', () => {
  const { page, actionSheets, mediaChoosers } = loadEditor();
  page._loaded = true;
  page.setData({ owner_id: 'owner-a', context: { enabled: true, can_manage: true, media_upload_configured: true, video_resumable_upload: true } });
  page.onLoad({ kind: 'video' });
  page.performCreateAction();
  assert.equal(page.data.presentation, 'video');
  assert.equal(mediaChoosers.length, 0);
  assert.equal(actionSheets.length, 0);

  page.chooseVideoSource();
  actionSheets[0].success({ tapIndex: 0 });
  assert.deepEqual(Array.from(mediaChoosers[0].mediaType), ['video']);
});

test('editor back preserves a preview before considering page exit', () => {
  const { page } = loadEditor();
  page.setData({ preview: { preview_token: 'preview' }, title: '未退出' });
  page.handleBack();
  assert.equal(page.data.preview, null);
  assert.equal(page.data.title, '未退出');
});

test('back warns about edits made while a new draft was being saved', async () => {
  let finish;
  const saved = new Promise(resolve => { finish = resolve; });
  const { page, modals, backs } = loadEditor({ saveContent: () => saved });
  page.setData({ title: '提交时标题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '提交正文' }] });
  const saving = page.saveDraft();
  page.setField({ currentTarget: { dataset: { field: 'title' } }, detail: { value: '保存期间继续输入' } });
  finish({ content_id: 'new-content', revision: 1, version: 0, status: 'draft' });
  await saving;
  page.handleBack();
  assert.equal(backs.length, 0);
  assert.equal(modals.length, 1);
  modals[0].success({ confirm: false });
  assert.equal(backs.length, 0);
  assert.equal(page.data.title, '保存期间继续输入');
});

test('back exits a saved draft without a redundant confirmation', async () => {
  const { page, modals, backs } = loadEditor();
  page.setData({ title: '庭院方案', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });
  await page.saveDraft();
  page.handleBack();
  assert.equal(modals.length, 0);
  assert.equal(backs.length, 1);
});

test('AI writing prefill stays account-scoped and never overwrites a saved draft', () => {
  const { page } = loadEditor();
  page.receivePrefill({ title: 'AI 标题', text: 'AI 正文' });
  assert.equal(page.data.title, '', '服务端上下文加载前不能提前写入草稿');

  page._loaded = true;
  page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a' });
  page.applyPendingPrefill();
  assert.equal(page.data.title, 'AI 标题');
  assert.equal(page.data.blocks[0].text, 'AI 正文');

  page.setData({ title: '', blocks: [{ kind: 'paragraph', text: '' }] });
  page.receivePrefill({ title: '其他账号标题', text: '其他账号正文' }, 'other-session');
  assert.equal(page.data.title, '');

  page.receivePrefill({ title: 'AI 标题', text: 'AI 正文' });
  assert.equal(page.data.title, 'AI 标题');
  assert.equal(page.data.blocks[0].text, 'AI 正文');

  page.setData({ id: 'saved-content', title: '已保存标题', blocks: [{ kind: 'paragraph', text: '已保存正文' }] });
  page.receivePrefill({ title: '迟到标题', text: '迟到正文' });
  assert.equal(page.data.title, '已保存标题');
  assert.equal(page.data.blocks[0].text, '已保存正文');
});

test('new article editor generates AI text in the same draft without opening another page', () => {
  const editor = loadEditor();
  const { page, navigationOptions } = editor;
  page._loaded = true;
  page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a', presentation: 'article', title: '返回原编辑器' });

  page.openAIWriting();
  assert.equal(navigationOptions.length, 0);
  assert.ok(editor.aiStream());
  editor.aiStream().onDone('同一草稿中的正文');
  assert.equal(page.data.title, '返回原编辑器');
  assert.equal(page.data.blocks[0].text, '同一草稿中的正文');
});

test('inline article AI appends to a full draft and restores the exact original blocks', () => {
  const editor = loadEditor();
  const { page, navigationOptions } = editor;
  page._loaded = true;
  const original = [{ kind: 'heading', level: 2, text: '原有小标题' }, { kind: 'paragraph', text: '原有正文' }];
  page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a', presentation: 'article', title: '原有标题', blocks: original });

  page.openAIWriting();
  editor.aiStream().onDone('采用的 AI 正文');
  assert.equal(page.data.title, '原有标题');
  assert.deepEqual(page.data.blocks.map(block => block.text), ['原有小标题', '原有正文', '采用的 AI 正文']);
  page.restoreInlineAIOriginal();
  assert.equal(JSON.stringify(page.data.blocks), JSON.stringify(original));
  assert.equal(navigationOptions.length, 0);
});

test('inline article AI rejects late revision and account results without overwriting', () => {
  const saved = loadEditor();
  saved.page._loaded = true;
  saved.page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a', presentation: 'article', title: '标题', revision: 1, blocks: [{ kind: 'paragraph', text: '原正文' }] });
  saved.page.openAIWriting();
  saved.page.setData({ revision: 2 });
  saved.aiStream().onDone('不应覆盖保存内容');
  assert.equal(saved.page.data.blocks[0].text, '原正文');

  const switched = loadEditor();
  switched.page._loaded = true;
  switched.page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a', presentation: 'article', title: '当前标题', blocks: [{ kind: 'paragraph', text: '当前正文' }] });
  switched.page.openAIWriting();
  switched.token('session-two');
  switched.aiStream().onDone('上一账号正文');
  assert.equal(switched.page.data.blocks.length, 1);
  assert.equal(switched.page.data.blocks[0].text, '当前正文');
});

test('block insert menu offers heading, quote and list blocks that serialize correctly', () => {
  const { page, actionSheets } = loadEditor();
  page.showInsertMenu();
  assert.equal(actionSheets.length, 1, '插入块应通过动作面板提供全部文本块类型');
  actionSheets[0].success({ tapIndex: 1 });
  assert.equal(page.data.blocks[page.data.blocks.length - 1].kind, 'heading');

  page.insertBlock('quote');
  page.insertBlock('list-ordered');
  const blocks = page.data.blocks;
  assert.equal(blocks[blocks.length - 2].kind, 'quote');
  assert.equal(blocks[blocks.length - 1].kind, 'list');
  assert.equal(blocks[blocks.length - 1].ordered, true);

  page.setData({ title: '块类型方案', owner_id: 'owner-a', blocks: [
    { kind: 'heading', level: 2, text: '户型布局' },
    { kind: 'quote', text: '业主希望保留老宅门头' },
    { kind: 'list', ordered: true, items: ['一层客厅', '二层主卧'] },
    { kind: 'paragraph', text: '正文' },
  ] });
  const input = page.draftInput();
  assert.ok(input, '六种块的草稿应可提交');
  const doc = JSON.parse(input.draft.body);
  assert.equal(doc.blocks[0].kind, 'heading');
  assert.equal(doc.blocks[0].level, 2);
  assert.equal(doc.blocks[1].kind, 'quote');
  assert.equal(doc.blocks[2].kind, 'list');
  assert.equal(doc.blocks[2].ordered, true);
  assert.deepEqual(doc.blocks[2].items, ['一层客厅', '二层主卧']);
});

test('heading blocks switch between H2 and H3 and text blocks convert without losing text', () => {
  const { page } = loadEditor();
  page.setData({ blocks: [{ kind: 'paragraph', text: '南立面设计说明' }] });
  page.convertBlock({ currentTarget: { dataset: { index: 0, to: 'heading' } } });
  assert.equal(page.data.blocks[0].kind, 'heading');
  assert.equal(page.data.blocks[0].level, 2);
  assert.equal(page.data.blocks[0].text, '南立面设计说明');

  page.setHeadingLevel({ currentTarget: { dataset: { index: 0, level: '3' } } });
  assert.equal(page.data.blocks[0].level, 3);

  page.convertBlock({ currentTarget: { dataset: { index: 0, to: 'quote' } } });
  assert.equal(page.data.blocks[0].kind, 'quote');
  assert.equal(page.data.blocks[0].text, '南立面设计说明');

  page.convertBlock({ currentTarget: { dataset: { index: 0, to: 'paragraph' } } });
  assert.equal(page.data.blocks[0].kind, 'paragraph');
  assert.equal(page.data.blocks[0].text, '南立面设计说明');
});

test('list blocks support item editing, add, remove and ordered toggle', () => {
  const { page, toasts } = loadEditor();
  page.setData({ blocks: [{ kind: 'list', ordered: false, items: [''] }] });

  page.editListItem({ currentTarget: { dataset: { index: 0, itemIndex: 0 } }, detail: { value: '一层客厅' } });
  page.addListItem({ currentTarget: { dataset: { index: 0 } } });
  page.editListItem({ currentTarget: { dataset: { index: 0, itemIndex: 1 } }, detail: { value: '二层主卧' } });
  assert.deepEqual([...page.data.blocks[0].items], ['一层客厅', '二层主卧']);

  page.removeListItem({ currentTarget: { dataset: { index: 0, itemIndex: 0 } } });
  assert.deepEqual([...page.data.blocks[0].items], ['二层主卧']);

  page.removeListItem({ currentTarget: { dataset: { index: 0, itemIndex: 0 } } });
  assert.deepEqual([...page.data.blocks[0].items], [''], '最后一项删除后保留空位而不是空列表');

  page.toggleListOrdered({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.blocks[0].ordered, true);

  page.setData({ blocks: [{ kind: 'list', ordered: false, items: Array.from({ length: 100 }, () => '项') }] });
  page.addListItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.blocks[0].items.length, 100, '列表项不得超过服务端上限 100');
  assert.ok(toasts.some(toast => /100/.test(toast.title)));
});

test('image and video blocks expose caption editing that survives serialization', () => {
  const { page } = loadEditor();
  page.setData({ title: '图注方案', owner_id: 'owner-a', blocks: [{ kind: 'image', media_id: 'media-1', caption: '' }] });
  page.editCaption({ currentTarget: { dataset: { index: 0 } }, detail: { value: '南立面效果图' } });
  assert.equal(page.data.blocks[0].caption, '南立面效果图');

  const input = page.draftInput();
  const doc = JSON.parse(input.draft.body);
  assert.equal(doc.blocks[0].caption, '南立面效果图');
  assert.equal(doc.blocks[0].media_id, 'media-1');
});

test('multi-select media uploads serially and batches state updates with failure tally', async () => {
  const uploaded = [];
  let calls = 0;
  const { page, mediaChoosers } = loadEditor({
    uploadWorkbenchMedia: async (filePath, kind) => {
      calls += 1;
      if (calls === 2) throw new Error('第二个文件上传失败');
      uploaded.push({ filePath, kind });
      return { media_id: `media-${calls}`, kind };
    },
  });
  page.setData({ context: { enabled: true, can_manage: true, media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [] });

  page.chooseMedia();
  assert.equal(mediaChoosers.length, 1, 'chooseMedia 应仍由按钮触发');
  assert.equal(mediaChoosers[0].count, 9, '相册应放开多选（对齐黑谷 9 张）');
  assert.deepEqual(Array.from(mediaChoosers[0].sizeType), ['original'], '选图必须保留原件供上传与点击查看');
  mediaChoosers[0].success({ type: 'image', tempFiles: [
    { tempFilePath: 'tmp://one.jpg', fileType: 'image' },
    { tempFilePath: 'tmp://two.jpg', fileType: 'image' },
    { tempFilePath: 'tmp://three.jpg', fileType: 'image' },
  ] });
  await new Promise(resolve => setImmediate(resolve));

  assert.equal(calls, 3, '三个文件都应逐个尝试上传');
  assert.equal(uploaded.length, 2);
  assert.equal(page.data.media.length, 2, '失败的文件不进入素材列表');
  assert.deepEqual(page.data.blocks.map(block => block.kind), ['image', 'image']);
  assert.equal(page.data.busy, false, '批量结束后释放 busy');
  assert.match(page.data.notice, /2.*1/);
  assert.ok(page.data.notice.indexOf('失败') >= 0);
});

test('image upload keeps the original while using a compressed local thumbnail for display', async () => {
  const uploads = [];
  const compressions = [];
  const { page } = loadEditor({
    uploadWorkbenchMedia: async (filePath, _kind, _owner, _rights, _originalName, coverBase64) => {
      uploads.push({ filePath, coverBase64 });
      return { media_id: 'image-one', kind: 'image' };
    },
  }, {
    compressImage(options) {
      compressions.push({ src: options.src, quality: options.quality, compressedWidth: options.compressedWidth, compressedHeight: options.compressedHeight });
      options.success({ tempFilePath: 'tmp://one-compressed.jpg' });
    },
    getImageInfo(options) { options.success({ width: 1920, height: 1200 }); },
    getFileInfo(options) { options.success({ size: 16 }); },
    getFileSystemManager() {
      return { readFile(options) { assert.equal(options.filePath, 'tmp://one-compressed.jpg'); assert.equal(options.encoding, 'base64'); options.success({ data: 'Y29tcHJlc3NlZA==' }); } };
    },
  });
  page.setData({ authorization: { allowed: true }, authorizationLoading: false, presentation: 'gallery', context: { media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [], media: [] });

  await page.uploadMediaBatch([{ tempFilePath: 'tmp://one-original.jpg' }], 'image');

  assert.deepEqual(compressions, [{ src: 'tmp://one-original.jpg', quality: 72, compressedWidth: 480, compressedHeight: undefined }]);
  assert.deepEqual(uploads, [{ filePath: 'tmp://one-original.jpg', coverBase64: 'Y29tcHJlc3NlZA==' }], '一次请求应保存原图并附带压缩预览');
  assert.equal(page.data.media[0].thumbnail_path, 'tmp://one-compressed.jpg');
  assert.equal(page.data.media[0].local_path, 'tmp://one-original.jpg');
  await page.openGalleryImage({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  const preview = page.data.galleryImagePreview;
  assert.equal(preview.images[preview.index].path, 'tmp://one-original.jpg', '点击缩略图应查看原图');
});

test('image upload falls back to the original preview when local compression fails', async () => {
  let uploads = 0;
  const { page } = loadEditor({
    uploadWorkbenchMedia: async (_path, _kind, _owner, _rights, _name, coverBase64) => {
      uploads += 1;
      assert.equal(coverBase64, '');
      return { media_id: 'image-one', kind: 'image' };
    },
  }, {
    compressImage(options) { options.fail({ errMsg: 'compressImage:fail unsupported' }); },
  });
  page.setData({ presentation: 'gallery', context: { media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [], media: [] });

  await page.uploadMediaBatch([{ tempFilePath: 'tmp://one-original.jpg' }], 'image');

  assert.ok(!page.data.media[0].thumbnail_path);
  assert.equal(page.data.media[0].local_path, 'tmp://one-original.jpg');
  assert.equal(page.data.blocks[0].media_id, 'image-one');
  assert.equal(page.data.error, '');
  assert.equal(uploads, 1, '压缩失败不得重复上传原图');
});

test('oversized compressed previews stay local and are omitted from the upload request', async () => {
  let uploadedCover = 'not-called';
  const { page } = loadEditor({
    uploadWorkbenchMedia: async (_path, _kind, _owner, _rights, _name, coverBase64) => {
      uploadedCover = coverBase64;
      return { media_id: 'image-large', kind: 'image' };
    },
  }, {
    compressImage(options) { options.success({ tempFilePath: 'tmp://large-compressed.jpg' }); },
    getFileInfo(options) { options.success({ size: 256 * 1024 + 1 }); },
    getFileSystemManager() { return { readFile() { throw new Error('超限压缩图不应读入 base64'); } }; },
  });
  page.setData({ presentation: 'gallery', context: { media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [], media: [] });

  await page.uploadMediaBatch([{ tempFilePath: 'tmp://large-original.jpg' }], 'image');

  assert.equal(uploadedCover, '');
  assert.equal(page.data.media[0].thumbnail_path, 'tmp://large-compressed.jpg');
});

test('small images are compressed for transport without being enlarged', async () => {
  let compression;
  const { page } = loadEditor({
    uploadWorkbenchMedia: async () => ({ media_id: 'image-small', kind: 'image' }),
  }, {
    getImageInfo(options) { options.success({ width: 320, height: 200 }); },
    compressImage(options) { compression = options; options.success({ tempFilePath: 'tmp://small-compressed.jpg' }); },
    getFileInfo(options) { options.success({ size: 10 }); },
    getFileSystemManager() { return { readFile(options) { options.success({ data: 'c21hbGw=' }); } }; },
  });
  page.setData({ presentation: 'gallery', context: { media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [], media: [] });

  await page.uploadMediaBatch([{ tempFilePath: 'tmp://small-original.jpg' }], 'image');

  assert.equal(compression.compressedWidth, undefined);
  assert.equal(compression.compressedHeight, undefined);
});

test('video chooser consumes the top-level media type and explains service upgrade when needed', async () => {
  const { page, mediaChoosers } = loadEditor();
  page._token = 'session-token';
  page._epoch = 3;
  page.setData({ presentation: 'video', context: { media_upload_configured: true, video_resumable_upload: true }, owner_id: 'owner-a', rights: 'own' });
  let upload;
  page.uploadMediaBatch = (files, type) => { upload = { files, type }; };
  page.chooseMedia();
  assert.equal(mediaChoosers[0].sizeType, undefined, '纯视频选择不应改变原有参数');
  mediaChoosers[0].success({ type: 'video', tempFiles: [{ tempFilePath: 'tmp://video.mp4', size: 99 }] });
  assert.equal(upload.type, 'video');
  assert.equal(upload.files[0].fileType, undefined, '不得依赖 MediaFile 上不存在的 fileType');

  page.chooseMedia();
  mediaChoosers[1].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.equal(page.data.notice, '', '退出选片不显示消息');

  page.setData({ context: { media_upload_configured: true, video_resumable_upload: false } });
  page.chooseMedia();
  assert.equal(page.data.error, '当前版本暂不支持本地上传，请从素材库选择视频');
  assert.equal(mediaChoosers.length, 2, '服务未升级时不应打开本地视频选择器');
});

test('native media chooser ignores success after account or content ownership changes', () => {
  const { page, mediaChoosers, token } = loadEditor();
  let uploads = 0;
  page.uploadMediaBatch = () => { uploads += 1; };
  page.setData({ id: 'draft-one', presentation: 'video', context: { media_upload_configured: true, video_resumable_upload: true }, owner_id: 'owner-a', rights: 'own' });

  page.chooseMedia();
  token('account-two');
  mediaChoosers[0].success({ type: 'video', tempFiles: [{ tempFilePath: 'tmp://old-account.mp4' }] });
  assert.equal(uploads, 0);

  token('session-token');
  page.chooseMedia();
  page.setData({ owner_id: 'owner-b' });
  mediaChoosers[1].success({ type: 'video', tempFiles: [{ tempFilePath: 'tmp://old-owner.mp4' }] });
  assert.equal(uploads, 0);

  page.setData({ owner_id: 'owner-a' });
  page.chooseMedia();
  page._epoch += 1;
  mediaChoosers[2].success({ type: 'video', tempFiles: [{ tempFilePath: 'tmp://same-account.mp4' }] });
  assert.equal(uploads, 1, '同账号返回时应使用回调当下 epoch，不被 onShow 误丢弃');
});

test('video owner stays available in content settings and validation opens the actionable fields', () => {
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.doesNotMatch(wxml, /video-workspace-head/);
  assert.match(wxml, /wx:if="\{\{fieldErrors\.owner_id\}\}" class="field-error"/);
  assert.match(wxml, /wx:if="\{\{context\.owner_choices\.length > 1\}\}"[^>]*class="field"[\s\S]*bindchange="setOwner"/);

  const { page, scrolls } = loadEditor();
  page.setData({ presentation: 'video', context: { media_upload_configured: true, video_resumable_upload: true, owner_choices: [{ owner_id: 'one' }, { owner_id: 'two' }] }, owner_id: '' });
  page.chooseMedia();
  assert.equal(page.data.settingsExpanded, true);
  assert.equal(page.data.fieldErrors.owner_id, '请选择内容归属');
  assert.equal(scrolls.at(-1).scrollTop, 0);

  page.setData({ owner_id: 'one', title: '', blocks: [], context: { presentation_formats: ['video'], video_editor_fields: true } });
  assert.equal(page.draftInput(), null);
  assert.equal(page.data.fieldErrors.video, '请添加主视频');
  assert.equal(scrolls.at(-1).scrollTop, 0);
});

test('empty gallery exposes AI assistance and both social editors use one compact copy group', () => {
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(wxml, /presentation === 'gallery'[\s\S]*class="editor-copy-group gallery-copy-group"[\s\S]*bindtap="openAIWriting"[\s\S]*AI写正文/);
  assert.match(wxml, /class="editor-copy-group video-copy-group"/);
  assert.match(wxml, /class="compact-intro"/);
  assert.match(style, /\.compact-intro\s*\{[^}]*min-height:\s*72rpx/);
  assert.doesNotMatch(style.match(/textarea\.compact-intro\s*\{[^}]*\}/)[0], /(?:^|[;{])\s*(?:max-)?height:/, '正文随内容增高，不固定或截断高度');
  assert.doesNotMatch(wxml, /class="panel video-title-card"/);
  assert.doesNotMatch(wxml, /class="copy-card video-copy-card"[^>]*>\s*<text class="field-label">视频介绍/);
});

test('long imported gallery body can edit its last paragraph, save, reload and preview without losing text', async () => {
  const paragraphs = Array.from({ length: 10 }, (_, index) => `第${index + 1}段：${'客餐厅、厨房和走廊保持同色系通铺。🙂'.repeat(150)}`);
  paragraphs.push('原始最后一段');
  const originalText = paragraphs.join('\n\n');
  assert.ok(originalText.length > 10000);
  const media = [{ media_id: 'image-one', kind: 'image', width: 1200, height: 900 }];
  let stored = {
    content_id: 'content-one', title: '完整长图文', owner_id: 'owner-a', rights: 'own',
    revision: 1, version: 0, status: 'draft', body_format: 'article_v2', media,
    body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'image-one' }, ...paragraphs.map(text => ({ kind: 'paragraph', text }))] }),
  };
  assert.ok(Buffer.byteLength(stored.body) > 65536 && Buffer.byteLength(stored.body) < 100000, '覆盖原请求大小边界，同时保持在现有导入大小范围内');
  const { page } = loadEditor({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'], presentation_formats: ['gallery', 'video', 'article'] }),
    getContent: async () => stored,
    listWorkbenchMedia: async () => ({ items: media }),
    saveContent: async draft => {
      stored = { ...stored, ...draft, revision: stored.revision + 1 };
      return stored;
    },
  });
  page.setData({ id: 'content-one' });
  await page.load();
  assert.equal(page.data.postText, originalText);

  const edited = originalText.replace('原始最后一段', '最后一段已修改：没有门槛石，没有拼色。🙂');
  page.editPostText({ detail: { value: edited } });
  await page.saveDraft();
  assert.equal(page.data.notice, '草稿已保存');
  assert.equal(JSON.parse(stored.body).blocks.at(-1).text, edited, '保留全部文字和原有换行，不强制切段');

  await page.load();
  assert.equal(page.data.postText, edited, '重新进入编辑器仍能读取已修改的最后一段');
  const preview = await page.previewView({ content: stored });
  const published = require('../miniprogram/utils/content-presentation').buildContentPresentation(stored, media, { windowWidth: 390, windowHeight: 844 });
  assert.equal(preview.presentation.bodyText, edited);
  assert.equal(published.bodyText, edited);
  assert.equal(published.bodyExpandable, false, '图文正文完整呈现，不采用视频简介的折叠规则');
});

test('body size validation counts Unicode characters and leaves oversized edits intact', () => {
  const { page } = loadEditor();
  page.setData({ title: '长正文', owner_id: 'owner-a' });
  const withinLimit = '🙂'.repeat(60000);
  page.editPostText({ detail: { value: withinLimit } });
  assert.ok(page.draftInput(), '不能把 UTF-16 代理对误算成两个字符');

  const oversized = '长'.repeat(100000) + '\n最后一段仍保留';
  page.editPostText({ detail: { value: oversized } });
  assert.equal(page.draftInput(), null);
  assert.match(page.data.error, /正文超过可保存长度/);
  assert.equal(page.data.postText, oversized);
  assert.equal(page.data.blocks[0].text, oversized);
});

test('typing a long gallery body leaves the media cards and repeated keyboard height alone', () => {
  const { page } = loadEditor();
  const first = { kind: 'image', media_id: 'image-first', caption: '图注' };
  const second = { kind: 'image', media_id: 'image-second' };
  page.setData({ presentation: 'gallery', blocks: [first, second], cover_media_id: first.media_id });
  const updates = [];
  const setData = page.setData;
  page.setData = function (patch) { updates.push(patch); setData.call(this, patch); };

  const text = '长正文\n'.repeat(800) + '尾段原样保留';
  page.editPostText({ detail: { value: text } });
  assert.equal(page.data.postText, text);
  assert.equal(page.data.blocks[0].caption, '图注');
  assert.equal(page.data.blocks[2].text, text);
  assert.equal(page.data.cover_media_id, first.media_id);
  for (const key of ['renderedBlocks', 'imageBlocks', 'videoBlocks']) {
    assert.equal(Object.hasOwn(updates[0], key), false);
  }

  page.onEditorKeyboardHeight({ detail: { height: 300 } });
  page.onEditorKeyboardHeight({ detail: { height: 300 } });
  assert.equal(updates.filter(patch => patch.keyboardHeight === 300).length, 1);
  page.onEditorKeyboardHeight({ detail: { height: 0 } });
  assert.equal(page.data.keyboardHeight, 0);

  // A legacy draft may interleave text and images. Moving the text to the end must refresh media indices.
  setData.call(page, { blocks: [first, { kind: 'paragraph', text }, second] });
  page.editPostText({ detail: { value: text+'。' } });
  assert.equal(page.data.imageBlocks[1].blockIndex, 1);
});

test('typing keeps the fixed editor dock clear of the keyboard and restores it on return', () => {
  const { page } = loadEditor();
  page.onEditorKeyboardHeight({ detail: { height: 320 } });
  assert.equal(page.data.keyboardHeight, 320);
  page.onEditorKeyboardHeight({ detail: { height: 0 } });
  assert.equal(page.data.keyboardHeight, 0);
  page.onEditorKeyboardHeight({ detail: { height: 280 } });
  page.onHide();
  assert.equal(page.data.keyboardHeight, 0);

  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(wxml, /wx:if="\{\{keyboardHeight === 0\}\}" class="editor-actions(?: [^"]+)?"/);
  const socialInputs = wxml.match(/<textarea class="compact-intro(?: [^"]+)?"[^>]+\/>/g);
  assert.equal(socialInputs.length, 2);
  const [galleryBody, videoBody] = socialInputs;
  assert.match(galleryBody, /class="compact-intro gallery-body-input"/);
  assert.doesNotMatch(galleryBody, /auto-height/);
  assert.match(galleryBody, /cursor-spacing="24"/);
  assert.match(videoBody, /cursor-spacing="140" disable-default-padding auto-height/);
  for (const input of socialInputs) {
    assert.match(input, /maxlength="-1"/);
    assert.match(input, /bindkeyboardheightchange="onEditorKeyboardHeight"/);
  }
  const style = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(style, /textarea\.gallery-body-input\s*\{[^}]*\bheight:\s*240rpx/);
  assert.match(wxml, /bindinput="editBlock"[^>]+item.kind === 'quote' \? 10000 : -1/);
});

test('social editors omit repeated helper and AI success copy while keeping recovery and business guidance', () => {
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.doesNotMatch(wxml, />从手机或素材库选择</);
  assert.doesNotMatch(wxml, /placeholder="需要时再补充"/);
  assert.doesNotMatch(wxml, /\? '已设封面' : '设封面'/);
  assert.match(wxml, /aiInlineNotice === '已生成' && aiInlineCanRestore/);
  assert.match(wxml, />恢复原介绍</);
  assert.match(wxml, />恢复原正文</);
  assert.match(wxml, />此内容需在管理后台编辑</);
  assert.doesNotMatch(wxml, /版权来源|自有素材|已获授权/);
  assert.match(wxml, /class="inline-ai-error">\{\{aiInlineError\}\}/);
});

test('video copy actions copy only the requested generated field and explain empty copy', () => {
  const { page, clipboards, toasts } = loadEditor();
  page.setData({ shareCopy: '转发这条视频', momentsCopy: '' });
  page.copyVideoField({ currentTarget: { dataset: { field: 'shareCopy' } } });
  assert.deepEqual(clipboards, ['转发这条视频']);
  page.copyVideoField({ currentTarget: { dataset: { field: 'momentsCopy' } } });
  assert.match(toasts.at(-1).title, /还没有可复制/);
});

test('long video titles remain editable in place and middle deletions are saved in order', async () => {
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(wxml, /<textarea class="video-title-input" value="\{\{title\}\}"[^>]*auto-height[^>]*maxlength="80"[^>]*bindinput="setField"/);
  let savedTitle;
  const { page } = loadEditor({
    saveContent: async draft => {
      savedTitle = draft.title;
      return { content_id: 'video-draft', revision: 2, version: 0, status: 'draft' };
    },
  });
  const title = '双拼乡墅，' + '想回乡建房的朋友可以参考'.repeat(5);
  const edited = title.replace('朋友可以', '邻居');
  page.setData({ presentation: 'video', owner_id: 'owner-a', context: { presentation_formats: ['video'] }, title, blocks: [{ kind: 'video', media_id: 'video-one' }] });
  page.setField({ currentTarget: { dataset: { field: 'title' } }, detail: { value: edited, cursor: 15 } });
  await page.saveDraft();
  assert.equal(savedTitle, edited);
  assert.equal(page.data.title, edited);
});

test('video title and body suggestions expose one copy action and leave draft fields intact', () => {
  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const videoCopy = wxml.slice(wxml.indexOf('class="editor-copy-group video-copy-group"'), wxml.indexOf('class="video-media-card"'));
  assert.match(videoCopy, /bindtap="chooseVideoAI"[^>]*>[\s\S]*AI辅助/);
  assert.match(videoCopy, /field: 'title', copyOnly: true/);
  assert.match(videoCopy, /field: 'body', copyOnly: true/);
  assert.match(wxml, /wx:if="\{\{copyOnly\}\}"[^>]*bindtap="copyAIWritingSuggestion">复制<\/button>/);

  const { page, aiStream, clipboards, token, actionSheets } = loadEditor();
  page.setData({
    presentation: 'video', context: { enabled: true, can_manage: true },
    title: '原标题', postText: '原正文', blocks: [{ kind: 'paragraph', text: '原正文' }],
  });
  const originalBlocks = JSON.stringify(page.data.blocks);
  const generate = (target, text) => {
    page.chooseVideoAI();
    assert.deepEqual(Array.from(actionSheets.at(-1).itemList), ['优化标题', '写介绍']);
    actionSheets.at(-1).success({ tapIndex: target === 'title' ? 0 : 1 });
    aiStream().onDone(text);
  };
  generate('title', '新标题');
  page.copyAIWritingSuggestion();
  generate('body', '新正文');
  page.copyAIWritingSuggestion();
  token('another-session');
  page.copyAIWritingSuggestion();
  assert.deepEqual(clipboards, ['新标题', '新正文']);
  assert.equal(page.data.title, '原标题');
  assert.equal(page.data.postText, '原正文');
  assert.equal(JSON.stringify(page.data.blocks), originalBlocks);
});

test('batch upload aborts without state changes when the page token changes mid-flight', async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  const { page, token } = loadEditor({
    uploadWorkbenchMedia: async () => { await gate; return { media_id: 'media-x', kind: 'image' }; },
  });
  page.setData({ context: { enabled: true, can_manage: true, media_upload_configured: true }, owner_id: 'owner-a', rights: 'own', blocks: [] });
  const pending = page.uploadMediaBatch([{ tempFilePath: 'tmp://one.jpg', fileType: 'image' }]);
  token('another-session');
  release();
  await pending;
  assert.equal(page.data.media.length, 0, '账号切换后不得再写入旧会话的上传结果');
  assert.equal(page.data.busy, false);
});

test('editor wxml wires the new block editing affordances', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(editorWxml, /bindtap="showInsertMenu"/);
  assert.match(editorWxml, /bindinput="editListItem"/);
  assert.match(editorWxml, /bindinput="editCaption"/);
  assert.match(editorWxml, /bindtap="toggleListOrdered"/);
  assert.match(editorWxml, /bindtap="setHeadingLevel"/);
  assert.match(editorWxml, /bindtap="convertBlock"/);
  assert.match(editorWxml, /bindtap="addListItem"/);
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(editorStyle, /\.list-editor|\.list-item-row/);
  assert.match(editorStyle, /\.caption-input/);
});

test('gallery exposes direct thumbnail actions and video options stay folded', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(editorWxml, /class="gallery-thumbs"/);
  assert.doesNotMatch(editorWxml, /class="(?:social-editor-toolbar|gallery-selected-tools)"/);
  assert.match(editorWxml, /bindtap="openGalleryImage" bindlongpress="beginGalleryDrag"/);
  assert.match(editorWxml, /catchtap="openGalleryImageActions"/);
  assert.doesNotMatch(editorWxml, /class="editor-gallery"/, '有图后不再占用一屏显示大图编辑区');
  assert.doesNotMatch(editorWxml, /wx:for="\{\{imageBlocks\}\}"[^>]*class="gallery-item"/);
  assert.match(editorStyle, /\.gallery-thumbs/);
  assert.match(editorWxml, /class="field gallery-tags-field"/);
  assert.doesNotMatch(editorWxml, />笔记设置</);
  assert.match(editorWxml, /bindtap="openVideoOptions"[^>]*><text>更多选项<\/text>/);
  assert.doesNotMatch(editorWxml, /class="video-layout-card"/);
});

function galleryFixture(page, paths = ['/tmp/a.jpg', '/tmp/b.jpg']) {
  const images = paths.map((_, index) => ({
    kind: 'image', media_id: 'image-' + 'abcdef'[index], caption: ['北立面', '南立面'][index] || '',
  }));
  const media = images.map((image, index) => ({ ...image, local_path: paths[index], thumbnail_path: `/tmp/${image.media_id}-thumb.jpg` }));
  // 拖动排序只在授权通过后才开始（与 PR #64 的门控一致），夹具里按已授权的会话准备。
  page.setData({
    authorization: { allowed: true }, authorizationLoading: false,
    id: 'draft-one', title: '原草稿', owner_id: 'owner-a', presentation: 'gallery', cover_media_id: 'image-a',
    blocks: [...images, { kind: 'paragraph', text: '正文' }], media,
    imageBlocks: images.map((image, blockIndex) => ({ ...image, blockIndex, asset: media[blockIndex] })),
  });
  return images.map(image => ({ currentTarget: { dataset: { mediaId: image.media_id } } }));
}

test('the full-screen gallery keeps all six photos in draft order and retries only the failed photo', async () => {
  const downloads = [];
  const { page, backs, imagePreviews } = loadEditor({
    saveContent: async () => assert.fail('看大图不应保存草稿'),
    downloadWorkbenchMedia: async id => {
      const firstAttempt = !downloads.includes(id);
      downloads.push(id);
      if (id === 'image-f' && firstAttempt) throw new Error('暂时无法下载');
      return `/tmp/${id}.jpg`;
    },
  });
  const [, second, , , , sixth] = galleryFixture(page, ['/tmp/a.jpg', '/tmp/b.jpg', '/tmp/c.jpg', '/tmp/d.jpg', '', '']);

  await page.openGalleryImage(second);

  let viewer = page.data.galleryImagePreview;
  const openedCount = viewer?.images.length ?? imagePreviews[0]?.urls.length;
  assert.equal(openedCount, 6, '四张原图就绪时，仍应能滑到另两张');
  assert.equal(viewer.index, 1);
  assert.equal(viewer.images[1].path, '/tmp/b.jpg');
  assert.deepEqual(Array.from(viewer.images, image => image.mediaID), ['image-a', 'image-b', 'image-c', 'image-d', 'image-e', 'image-f']);
  assert.deepEqual(downloads, []);

  await page.onGalleryPreviewChange({ detail: { current: 4 } });
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.index, 4);
  assert.equal(viewer.images[4].path, '/tmp/image-e.jpg');

  await page.onGalleryPreviewChange({ detail: { current: 5 } });
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.index, 5);
  assert.equal(viewer.images.length, 6);
  assert.equal(viewer.images[5].status, 'error');

  await page.retryGalleryPreviewImage();
  viewer = page.data.galleryImagePreview;
  assert.equal(viewer.images[5].path, '/tmp/image-f.jpg');
  assert.deepEqual(downloads, ['image-e', 'image-f', 'image-f']);

  page.handleBack();
  assert.equal(page.data.galleryImagePreview, null);
  assert.deepEqual(backs, [], '退出全屏应保留当前编辑页');

  await page.openGalleryImage(sixth);
  assert.equal(page.data.galleryImagePreview.index, 5);
  assert.equal(page.data.galleryImagePreview.images.length, 6);
  assert.equal(page.data.preview, null);
});

test('fast swipes prioritize the visible photo when a download slot becomes available', async () => {
  const pending = new Map();
  const { page } = loadEditor({
    downloadWorkbenchMedia: id => new Promise(resolve => pending.set(id, resolve)),
  });
  const [first] = galleryFixture(page, ['', '', '', '']);
  const swipe = current => page.onGalleryPreviewChange({ detail: { current } });

  const firstDownload = page.openGalleryImage(first);
  const secondDownload = swipe(1);
  swipe(2);
  swipe(3);
  assert.deepEqual([...pending.keys()], ['image-a', 'image-b']);

  pending.get('image-a')('/tmp/a.jpg');
  await firstDownload;
  assert.equal(page.data.galleryImagePreview.index, 3);
  assert.deepEqual([...pending.keys()], ['image-a', 'image-b', 'image-d']);
  assert.equal(page.data.galleryImagePreview.images[2].status, 'idle');

  pending.get('image-d')('/tmp/d.jpg');
  pending.get('image-b')('/tmp/b.jpg');
  await secondDownload;
  assert.equal(page.data.galleryImagePreview.images[3].path, '/tmp/d.jpg');
});

test('retry waits for an available download slot when both slots are occupied', async () => {
  const pending = new Map();
  let failFirst = true;
  const { page } = loadEditor({
    downloadWorkbenchMedia: id => {
      if (id === 'image-a' && failFirst) {
        failFirst = false;
        return Promise.reject(new Error('暂时无法下载'));
      }
      return new Promise(resolve => pending.set(id, resolve));
    },
  });
  const [first] = galleryFixture(page, ['', '', '']);
  const swipe = current => page.onGalleryPreviewChange({ detail: { current } });
  await page.openGalleryImage(first);
  assert.equal(page.data.galleryImagePreview.images[0].status, 'error');

  const secondDownload = swipe(1);
  const thirdDownload = swipe(2);
  swipe(0);
  page.retryGalleryPreviewImage();
  assert.deepEqual([...pending.keys()], ['image-b', 'image-c']);

  pending.get('image-b')('/tmp/b.jpg');
  await secondDownload;
  assert.equal(pending.has('image-a'), true, '第一个空闲槽应执行之前点击的重试');
  pending.get('image-a')('/tmp/a.jpg');
  pending.get('image-c')('/tmp/c.jpg');
  await thirdDownload;
  assert.equal(page.data.galleryImagePreview.images[0].path, '/tmp/a.jpg');
});

async function openImportedGallery(count = 3, apiOverrides = {}, noteID = 'fixture-note') {
  const ids = Array.isArray(count) ? count : ['fixture-image-1', 'fixture-image-2', 'fixture-image-3'].slice(0, count);
  const media = Array.from(new Set(ids)).reverse().map(media_id => ({ media_id, kind: 'image', width: 300, height: 400 }));
  let stored = {
    content_id: noteID, owner_id: 'fixture-owner', revision: 1, version: 0, status: 'draft',
    title: '编号图片测试', body_format: 'article_v2', rights: 'authorized', source_url: 'https://example.invalid/fixture-note', media,
    cover: media.find(asset => asset.media_id === ids[0]),
    body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: ids.map(media_id => ({ kind: 'image', media_id })) }),
  };
  const runtime = loadEditor({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['fixture-owner'] }),
    getContent: async id => { assert.equal(id, noteID); return stored; },
    listWorkbenchMedia: async () => ({ items: media }),
    downloadWorkbenchCover: async id => `/tmp/thumb-${id}.png`,
    downloadWorkbenchMedia: async id => `/tmp/${id}.png`,
    saveContent: async draft => {
      stored = { ...stored, ...draft, revision: stored.revision + 1 };
      return stored;
    },
    previewContent: async () => ({ preview_token: 'fixture-preview', content: stored }),
    ...apiOverrides,
  });
  runtime.page.onLoad({ id: noteID });
  await runtime.page.load();
  await new Promise(resolve => setImmediate(resolve));
  return { ...runtime, ids, stored: () => stored };
}

const galleryTap = (mediaId, occurrence = {}) => ({ currentTarget: { dataset: { mediaId, ...occurrence } } });
const galleryChange = current => ({ detail: { current, source: 'touch' } });

test('imported gallery preview keeps every photo swipeable when only thumbnails are loaded', async () => {
  const { page, ids } = await openImportedGallery();
  assert.deepEqual(Array.from(page.data.imageBlocks, image => image.media_id), ids);
  assert.ok(page.data.imageBlocks.every(image => image.asset.thumbnail_path && !image.asset.local_path));

  await page.openGalleryImage(galleryTap(ids[0]));
  assert.equal(page.data.galleryImagePreview.images.length, 3, 'tapping the first thumbnail must allow swiping to all three imported images');
  assert.deepEqual(Array.from(page.data.galleryImagePreview.images, image => image.mediaID), ids);
  assert.equal(page.data.galleryImagePreview.index, 0);
  assert.equal(page.data.galleryImagePreview.images[0].path, '/tmp/fixture-image-1.png');
  page.closeGalleryImagePreview();

  await page.openGalleryImage(galleryTap(ids[1]));
  assert.equal(page.data.galleryImagePreview.index, 1);
  await page.onGalleryPreviewChange(galleryChange(2));
  assert.equal(page.data.galleryImagePreview.images[2].path, '/tmp/fixture-image-3.png');
  await page.onGalleryPreviewChange(galleryChange(0));
  assert.equal(page.data.galleryImagePreview.index, 0, 'last to first');
  await page.onGalleryPreviewChange(galleryChange(2));
  assert.equal(page.data.galleryImagePreview.index, 2, 'first to last');
  assert.equal(page.data.preview, null, 'editor thumbnails do not save or open the publishing preview');
});

test('imported gallery opens repeated photos from the tapped position in editor and inline preview', async () => {
  const ids = ['fixture-image-1', 'fixture-image-2', 'fixture-image-1'];
  const { page } = await openImportedGallery(ids);
  assert.deepEqual(Array.from(page.data.imageBlocks, image => image.media_id), ids);
  await page.openGalleryImage(galleryTap(ids[2], { index: 2 }));
  assert.equal(page.data.galleryImagePreview.index, 2, 'the third thumbnail must start on the second occurrence of the source');
  assert.equal(new Set(page.data.galleryImagePreview.images.map(image => image.key)).size, 3, 'fullscreen carousel is keyed by position, not source id');
  assert.deepEqual(Array.from(page.data.galleryImagePreview.images, image => image.mediaID), ids);
  page.handleBack();

  await page.saveAndPreview();
  page.onContentGalleryChange(galleryChange(2));
  const inline = page.data.presentationView;
  assert.equal(new Set(inline.media.map(image => image.errorKey)).size, 3, 'each reference carries its own event identity');
  await page.openImage(galleryTap(ids[2], { errorKey: inline.media[2].errorKey }));
  assert.equal(page.data.galleryImagePreview.index, 2);
  page.handleBack();
  assert.equal(page.data.presentationView.galleryIndex, 2);

  const template = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(template, /wx:for="\{\{imageBlocks\}\}" wx:key="blockIndex"/);
  assert.match(template, /class="gallery-image-button"[^>]*data-index="\{\{index\}\}"[^>]*bindtap="openGalleryImage"/);
  assert.match(template, /wx:for="\{\{galleryImagePreview.images\}\}" wx:key="key"/);
});

test('a recovered original forwards to the inline preview at the same position', async () => {
  let secondAttempts = 0;
  const { page, ids } = await openImportedGallery(3, {
    downloadWorkbenchMedia: async id => {
      if (id === 'fixture-image-2' && ++secondAttempts < 3) {
        throw Object.assign(new Error('fixture timeout or expired original'), { statusCode: secondAttempts === 1 ? 504 : 410 });
      }
      if (id === 'fixture-image-3') throw new Error('fixture unrelated timeout');
      return `/tmp/fresh-${id}.png`;
    },
  });
  await page.saveAndPreview();
  const second = () => page.data.presentationView.media[1];
  const third = () => page.data.presentationView.media[2];
  assert.equal(second().url, '');
  assert.ok(page.data.presentationMediaErrors[second().errorKey]);
  await page.openImage(galleryTap(ids[0]));
  await page.onGalleryPreviewChange(galleryChange(1));
  assert.equal(page.data.galleryImagePreview.images[1].status, 'error');
  await page.retryGalleryPreviewImage();
  assert.equal(page.data.galleryImagePreview.images[1].path, '/tmp/fresh-fixture-image-2.png');
  page.handleBack();
  assert.equal(page.data.presentationView.galleryIndex, 1);
  assert.equal(second().url, '/tmp/fresh-fixture-image-2.png');
  assert.equal(page.data.presentationMediaErrors[second().errorKey], undefined);
  assert.ok(page.data.presentationMediaErrors[third().errorKey]);
  assert.equal(page.data.previewBlocks[1].asset.local_path, second().url);
});

test('late originals stay ignored after switching notes and reopening a failed preview', async () => {
  for (const expired of [false, true]) {
    let finish;
    let attempts = 0;
    const { page, ids } = await openImportedGallery(3, {
      downloadWorkbenchMedia: async id => {
        if (id !== 'fixture-image-2') return `/tmp/${id}.png`;
        if (++attempts === 2) return new Promise((resolve, reject) => {
          finish = () => expired ? reject(Object.assign(new Error('fixture stale response'), { statusCode: 403 })) : resolve('/tmp/previous-note.png');
        });
        throw new Error('fixture initial timeout');
      },
    });
    await page.saveAndPreview();
    const stale = page.openImage(galleryTap(ids[1]));
    page.onHide();
    const other = (await openImportedGallery(3, {
      downloadWorkbenchMedia: async id => `/tmp/other-note-${id}.png`,
    }, 'fixture-other-note')).page;
    await other.saveAndPreview();
    await other.openImage(galleryTap(ids[1]));
    assert.equal(other.data.galleryImagePreview.images[1].path, '/tmp/other-note-fixture-image-2.png');
    other.handleBack();
    await page.checkWorkbenchAuthorization(page._epoch);
    await page.openImage(galleryTap(ids[1]));
    assert.equal(page.data.galleryImagePreview.images[1].status, 'error');
    finish();
    await stale;
    page.handleBack();
    assert.equal(other.data.presentationView.media[1].url, '/tmp/other-note-fixture-image-2.png');
    assert.equal(page.data.presentationView.media[1].url, '');
    assert.equal(page.data.presentationView.galleryIndex, 1);
    assert.equal(page.data.authorization.allowed, true);
    assert.ok(page.data.presentationMediaErrors[page.data.presentationView.media[1].errorKey]);
  }
});

test('returning from fullscreen keeps the inline slide and wraps only with several photos', async () => {
  const { page, ids, stored } = await openImportedGallery();
  await page.saveAndPreview();
  const preview = () => page.data.presentationView;
  assert.deepEqual(Array.from(preview().media, image => image.media_id), ids);
  assert.equal(preview().galleryIndex, 0);
  page.onContentGalleryChange(galleryChange(2));
  assert.equal(preview().galleryIndex, 2);
  page.onContentGalleryChange(galleryChange(0));
  assert.equal(preview().galleryIndex, 0);
  page.onContentGalleryChange(galleryChange(1));

  await page.openImage(galleryTap(ids[1]));
  assert.equal(page.data.galleryImagePreview?.index, 1, 'fullscreen starts at the visible inline slide');
  assert.deepEqual(Array.from(page.data.galleryImagePreview.images, image => image.mediaID), ids);
  await page.onGalleryPreviewChange(galleryChange(2));
  page.handleBack();
  assert.equal(page.data.galleryImagePreview, null);
  assert.equal(preview().galleryIndex, 2, 'closing fullscreen keeps the last viewed photo in the note');

  const wxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const swipers = wxml.match(/<swiper\s+(?:[^>"]|"[^"]*")*>/g);
  const checkCircular = (handler, condition) => {
    const swiper = swipers.find(tag => tag.includes(`bindchange="${handler}"`));
    assert.ok(swiper?.includes(`circular="{{${condition}}}"`), `${handler} wraps only when more than one slide exists`);
  };
  assert.match(wxml, /class="preview studio-preview"[^\n]+galleryCircular: true/);
  checkCircular('onContentGalleryChange', 'galleryCircular && view.media.length > 1');
  checkCircular('onGalleryPreviewChange', 'galleryImagePreview.images.length > 1');
  const saved = stored();
  assert.deepEqual(JSON.parse(saved.body).blocks.filter(block => block.kind === 'image').map(block => block.media_id), ids);
  const reopened = loadEditor({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: [saved.owner_id] }),
    getContent: async () => saved,
    listWorkbenchMedia: async () => ({ items: saved.media }),
    downloadWorkbenchCover: async id => `/tmp/thumb-${id}.png`,
  }).page;
  reopened.onLoad({ id: saved.content_id });
  await reopened.load();
  assert.deepEqual(Array.from(reopened.data.imageBlocks, image => image.media_id), ids);
});

test('a single-photo imported note still previews exactly one photo', async () => {
  const { page, ids } = await openImportedGallery(1);
  await page.saveAndPreview();
  assert.equal(page.data.presentationView.media.length, 1);
  await page.openImage(galleryTap(ids[0]));
  const gallery = page.data.galleryImagePreview;
  assert.equal(gallery?.images.length, 1);
  assert.equal(gallery.index, 0);
  assert.equal(gallery.images[0].path, '/tmp/fixture-image-1.png');
  page.onGalleryPreviewChange(galleryChange(1));
  assert.equal(page.data.galleryImagePreview.index, 0);
});

test('a pending original download cannot update a different account or a closed viewer', async () => {
  for (const interrupt of ['account', 'close']) {
    let finishDownload;
    const { page, token } = loadEditor({
      downloadWorkbenchMedia: id => {
        assert.equal(id, 'image-b');
        return new Promise(resolve => { finishDownload = resolve; });
      },
    });
    const [, second] = galleryFixture(page, ['', '']);
    const pending = page.openGalleryImage(second);
    assert.equal(page.data.galleryImagePreview?.images[1].status, 'loading');
    if (interrupt === 'account') token('other-account');
    else page.closeGalleryImagePreview();
    finishDownload('/tmp/b.jpg');
    await pending;

    assert.notEqual(page.data.galleryImagePreview?.images[1].path, '/tmp/b.jpg');
    assert.equal(page.data.media[1].local_path, '');
    if (interrupt === 'close') assert.equal(page.data.galleryImagePreview, null);
  }
});

test('thumbnail menu edits the intended caption, changes cover and confirms before removing the image', () => {
  const { page, actionSheets, modals, imagePreviews } = loadEditor();
  const [, second] = galleryFixture(page);
  const choose = label => {
    page.openGalleryImageActions(second);
    const action = actionSheets.at(-1);
    const tapIndex = action.itemList.indexOf(label);
    assert.ok(tapIndex >= 0);
    action.success({ tapIndex });
  };
  choose('设为封面');
  assert.equal(page.data.cover_media_id, 'image-b');
  choose('编辑图片说明');
  assert.equal(page.data.galleryCaptionID, 'image-b');
  page.editCaption({ currentTarget: { dataset: { index: 1 } }, detail: { value: '庭院立面' } });
  assert.equal(page.data.blocks[1].caption, '庭院立面');
  choose('向前移一张');
  assert.equal(page.data.blocks[0].caption, '庭院立面');
  assert.equal(page.data.galleryCaptionID, 'image-b');
  choose('移除图片');
  modals.at(-1).success({ confirm: false });
  assert.equal(page.data.blocks.length, 3);
  choose('移除图片');
  modals.at(-1).success({ confirm: true });
  assert.deepEqual(Array.from(page.data.blocks, block => block.media_id), ['image-a', undefined]);
  assert.equal(page.data.cover_media_id, 'image-a');
  assert.equal(page.data.galleryCaptionID, '');
  assert.equal(page.data.media.length, 2);
  assert.equal(page.data.galleryImagePreview, null);
  assert.equal(imagePreviews.length, 0);
});

// 图片条拖动排序的回归用例：锁定现有行为，抽成公共模块前后都要通过。
const stripQuery = (frame, row, thumbs) => () => {
  const chain = () => { const self = {}; self.fields = () => self; self.boundingClientRect = () => self; return self; };
  return { select: chain, selectAll: chain, exec: callback => callback([frame, row, thumbs]) };
};
const STRIP = stripQuery(
  { left: 10, right: 365, top: 100, bottom: 180, width: 355, scrollLeft: 0 }, { width: 200 },
  [{ left: 10, width: 79 }, { left: 94, width: 79 }],
);
const stripTouch = clientX => ({ identifier: 7, clientX, clientY: 130 });
const dragEvent = (mediaId, clientX) => ({ currentTarget: { dataset: { mediaId } }, touches: [stripTouch(clientX)], changedTouches: [stripTouch(clientX)] });
const blockMediaIDs = page => Array.from(page.data.blocks, block => block.media_id);

test('long-press drag reorders thumbnails and marks the draft dirty only when the drop index changes', () => {
  const { page } = loadEditor({}, { createSelectorQuery: STRIP });
  galleryFixture(page);
  page.startGalleryTouch();
  page.beginGalleryDrag(dragEvent('image-a', 30));
  assert.equal(page.data.galleryDragFrom, 0);
  page.moveGalleryDrag({ touches: [stripTouch(114)] });
  page.finishGalleryDrag(dragEvent('image-a', 114));
  assert.deepEqual(blockMediaIDs(page), ['image-b', 'image-a', undefined]);
  assert.equal(page.data.imageBlocks[0].media_id, 'image-b');
  assert.equal(page.data.galleryDragFrom, -1);
  assert.deepEqual(Array.from(page.data.galleryShifts), []);
  assert.equal(page.data.notice, '有未保存修改');

  page.setData({ notice: '' });
  page.startGalleryTouch();
  page.beginGalleryDrag(dragEvent('image-a', 114));
  page.finishGalleryDrag(dragEvent('image-a', 114));
  assert.deepEqual(blockMediaIDs(page), ['image-b', 'image-a', undefined], '原地松手不换位');
  assert.equal(page.data.notice, '');
});

test('dragging does not start while the editor is busy or with a single image', () => {
  const { page } = loadEditor({}, { createSelectorQuery: STRIP });
  galleryFixture(page);
  page.setData({ busy: true });
  page.startGalleryTouch();
  page.beginGalleryDrag(dragEvent('image-a', 30));
  assert.equal(page._galleryDrag, undefined);
  assert.equal(page.data.galleryDragFrom, -1);
  page.setData({ busy: false, imageBlocks: page.data.imageBlocks.slice(0, 1) });
  page.beginGalleryDrag(dragEvent('image-a', 30));
  assert.equal(page.data.galleryDragFrom, -1);
});

test('a drag that outlives its account is dropped without touching the draft', () => {
  const { page, token } = loadEditor({}, { createSelectorQuery: STRIP });
  galleryFixture(page);
  page.startGalleryTouch();
  page.beginGalleryDrag(dragEvent('image-a', 30));
  token('other-account');
  page.finishGalleryDrag(dragEvent('image-a', 114));
  assert.deepEqual(blockMediaIDs(page), ['image-a', 'image-b', undefined]);
  assert.equal(page.data.galleryDragFrom, -1);
});

test('late photo actions cannot mutate another account, draft or unloaded page', () => {
  for (const invalidate of [
    runtime => runtime.token('account-two'),
    runtime => runtime.page.setData({ id: 'draft-two' }),
    runtime => runtime.page.onUnload(),
  ]) {
    const runtime = loadEditor();
    const { page, actionSheets, modals } = runtime;
    const [, second] = galleryFixture(page);
    page.openGalleryImageActions(second);
    const action = actionSheets[0];
    action.success({ tapIndex: action.itemList.indexOf('移除图片') });
    invalidate(runtime);
    modals[0].success({ confirm: true });
    action.success({ tapIndex: action.itemList.indexOf('设为封面') });
    assert.equal(page.data.cover_media_id, 'image-a');
    assert.equal(page.data.blocks.length, 3);
  }
});

test('adding or replacing a video uses one guarded chooser for phone or media library', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(editorWxml, /class="video-add-card"[^>]*bindtap="chooseVideoSource"[^>]*aria-label="\{\{videoBlocks.length \? '更换视频' : '添加视频'\}\}"[^>]*>\s*<text class="video-add-plus"[^>]*>\+<\/text>\s*<\/button>/);
  assert.doesNotMatch(editorWxml, /class="video-empty-actions"/);

  const { page, actionSheets } = loadEditor();
  let phoneSelections = 0;
  let librarySelections = 0;
  page.chooseMedia = () => { phoneSelections += 1; };
  page.openMediaPicker = () => { librarySelections += 1; };
  page.setData({ presentation: 'video', videoBlocks: [] });
  page.chooseVideoSource();
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['从手机选择', '从素材库选择']);
  actionSheets[0].success({ tapIndex: 0 });
  page.setData({ blocks: [{ kind: 'video', media_id: 'first' }], videoBlocks: [{ media_id: 'first' }] });
  page.chooseVideoSource();
  actionSheets[1].success({ tapIndex: 1 });
  assert.equal(phoneSelections, 1);
  assert.equal(librarySelections, 1);

  page.setData({ busy: true });
  page.chooseVideoSource();
  assert.equal(actionSheets.length, 2, '忙碌时不应重复打开来源选择');
});

test('a late video source choice cannot start work for another account, draft or unloaded page', () => {
  for (const invalidate of [
    runtime => runtime.token('account-two'),
    runtime => runtime.page.setData({ title: '新草稿' }),
    runtime => runtime.page.onUnload(),
  ]) {
    const runtime = loadEditor();
    const { page, actionSheets } = runtime;
    let phoneSelections = 0;
    let librarySelections = 0;
    page.chooseMedia = () => { phoneSelections += 1; };
    page.openMediaPicker = () => { librarySelections += 1; };
    page.setData({ id: 'draft-one', title: '原草稿', owner_id: 'owner-a', presentation: 'video', videoBlocks: [] });

    page.chooseVideoSource();
    invalidate(runtime);
    actionSheets[0].success({ tapIndex: 0 });
    actionSheets[0].success({ tapIndex: 1 });

    assert.equal(phoneSelections, 0);
    assert.equal(librarySelections, 0);
  }
});

test('native article drafts expose a secondary preview without changing the save and publish footer', { skip: !fs.existsSync(wxmlCompiler) }, () => {
  const file = './pages/contentedit/contentedit.wxml';
  const compiled = spawnSync(wxmlCompiler, [file, './components/content-presentation/content-presentation.wxml'], {
    cwd: path.dirname(root), encoding: 'utf8', timeout: 10000, maxBuffer: 4 * 1024 * 1024,
  });
  assert.equal(compiled.status, 0, compiled.stderr || compiled.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(compiled.stdout, context);
  const { page } = loadEditor();
  // 编辑器正文只在授权通过后渲染，这里验证的是正文。
  const initial = { ...page.data, __profileAccessMounted: true, loading: false, presentation: 'article', status: 'draft', authorization: { allowed: true }, authorizationLoading: false };
  const render = overrides => context.$gwx(file)({ ...initial, ...overrides });
  const allNodes = node => node && typeof node === 'object'
    ? [node, ...(node.children || []).flatMap(allNodes)] : [];
  const hasClass = (node, name) => String(node.attr && node.attr.class || '').split(/\s+/).includes(name);
  const previewButtons = node => allNodes(node).filter(item => item.tag === 'wx-button' && item.attr.bindtap === 'saveAndPreview');
  const noticeNodes = node => allNodes(node).filter(item => hasClass(item, 'notice'));
  const completedSocialAI = (presentation, id, result) => {
    const editor = loadEditor();
    editor.page._loaded = true;
    editor.page.setData({
      id, revision: id ? 2 : 0, loading: false, authorization: { allowed: true }, authorizationLoading: false, context: { owners: ['owner-a'] }, owner_id: 'owner-a', presentation,
      title: '庭院记录', postText: '原介绍', blocks: [{ kind: 'paragraph', text: '原介绍' }],
    });
    editor.page.openAIWriting();
    editor.aiStream().onDone(result);
    assert.equal(editor.page.data.aiInlineNotice, '已生成');
    assert.equal(editor.page.data.aiInlineCanRestore, result !== '原介绍');
    return editor.page.data;
  };

  for (const id of ['', 'article-one']) {
    const tree = render({ id });
    const hero = allNodes(tree).find(node => hasClass(node, 'editor-hero'));
    const buttons = previewButtons(hero);
    assert.equal(buttons.length, 1, `${id || 'new article'} needs an actual rendered preview action`);
    assert.equal(hasClass(buttons[0], 'primary'), false, '预览保持次要操作');
    const busyHero = allNodes(render({ id, busy: true })).find(node => hasClass(node, 'editor-hero'));
    assert.equal(previewButtons(busyHero)[0].attr.disabled, true);
  }
  for (const presentation of ['article', 'gallery', 'video']) {
    for (const id of ['', 'saved-content']) {
      const footer = allNodes(render({ presentation, id })).find(node => hasClass(node, 'editor-actions'));
      const actions = presentation === 'gallery' ? ['saveAndPreview', 'saveDraft', 'publish'] : ['saveDraft', 'publish'];
      assert.deepEqual(Array.from(allNodes(footer).filter(node => node.tag === 'wx-button'), node => node.attr.bindtap), actions);
    }
  }
  for (const presentation of ['gallery', 'video']) {
    assert.equal(noticeNodes(render({ presentation, notice: '有未保存修改' })).length, 0, `${presentation} dirty state must stay compact`);
    assert.equal(noticeNodes(render({ presentation, notice: '分享链接已复制' })).length, 1, `${presentation} operation result must remain visible`);
    for (const id of ['', `${presentation}-one`]) {
      const unchanged = allNodes(render(completedSocialAI(presentation, id, '原介绍')))
        .find(node => hasClass(node, 'inline-ai-feedback'));
      assert.ok(unchanged, `${presentation}/${id || 'new'} unchanged AI result needs completion feedback`);
      assert.equal(allNodes(unchanged).filter(node => node.tag === 'wx-text').length, 1);
      assert.equal(allNodes(unchanged).filter(node => node.tag === 'wx-button' && node.attr.bindtap === 'restoreInlineAIOriginal').length, 0);

      const changed = allNodes(render(completedSocialAI(presentation, id, '新介绍')))
        .find(node => hasClass(node, 'inline-ai-feedback'));
      assert.ok(changed, `${presentation}/${id || 'new'} changed AI result needs restore`);
      assert.equal(allNodes(changed).filter(node => node.tag === 'wx-text').length, 0, '有恢复按钮时不重复显示完成文案');
      assert.equal(allNodes(changed).filter(node => node.tag === 'wx-button' && node.attr.bindtap === 'restoreInlineAIOriginal').length, 1);
    }
  }
  assert.equal(noticeNodes(render({ presentation: 'article', notice: '有未保存修改' })).length, 1, 'article dirty notice stays unchanged');
  for (const blocked of [
    { deleted: true }, { documentReadOnly: true }, { legacyReadOnly: true },
    { __profileAccessMounted: false }, { loading: true }, { loginRequired: true },
    { denied: true }, { disabled: true }, { preview: { preview_token: 'current-preview' } },
  ]) {
    for (const id of ['', 'article-one']) {
      assert.equal(previewButtons(render({ id, ...blocked })).length, 0, `blocked article exposed preview: ${JSON.stringify(blocked)}`);
    }
  }
});

test('gallery and video editors follow the approved compact note layout', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  const editorJson = fs.readFileSync(path.join(root, 'contentedit/contentedit.json'), 'utf8');

  assert.match(editorWxml, /variant="workbench"/);
  assert.match(editorWxml, /'新建图文笔记'/);
  assert.match(editorWxml, /'新建视频笔记'/);
  assert.match(editorJson, /"mini-icon"/);
  assert.match(editorWxml, /class="gallery-note-actions"[\s\S]*bindtap="openPublished"[\s\S]*is="editor-management-actions"/);
  assert.match(editorWxml, /class="gallery-add-tile"[^>]*aria-label="添加图片"/);
  assert.match(editorWxml, /name="edit"[\s\S]*AI辅助/);
  assert.match(editorWxml, /class="video-options-mask"/);
  assert.match(editorWxml, /class="video-options-sheet"/);
  assert.doesNotMatch(editorWxml, /class="preview-link"/);
  assert.match(editorStyle, /\.gallery-thumb,\s*button\.gallery-add-tile\s*\{[^}]*width:\s*158rpx[^}]*height:\s*158rpx/);
  assert.match(editorStyle, /\.gallery-copy-group\s+\.intro-field,\s*\.video-copy-group\s+\.intro-field\s*\{[^}]*border-top:\s*0/);
  assert.match(editorStyle, /\.video-title-input\s*\{[^}]*font-size:\s*40rpx[^}]*font-weight:\s*600/);
  assert.match(editorStyle, /\.video-add-card\s*\{[^}]*border:\s*1rpx dashed/);
  assert.match(editorStyle, /\.editor-copy-group\s*\{[^}]*border:\s*0/);
  assert.match(editorStyle, /\.video-media-card\s*\{[^}]*border:\s*0/);
});

test('video options open on demand and Back returns from a section before closing the menu', () => {
  const { page, backs } = loadEditor();
  page.setData({ presentation: 'video' });
  page.openVideoOptions();
  assert.equal(page.data.videoOptionsPanel, 'menu');
  page.openVideoOptions({ currentTarget: { dataset: { panel: 'share' } } });
  assert.equal(page.data.videoOptionsPanel, 'share');
  page.handleBack();
  assert.equal(page.data.videoOptionsPanel, 'menu');
  page.handleBack();
  assert.equal(page.data.videoOptionsPanel, '');
  assert.equal(backs.length, 0);
});

test('the video options menu reveals only the selected settings section', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const start = editorWxml.indexOf('class="video-options-sheet"');
  const end = editorWxml.indexOf('<block wx:if="{{mediaExpanded}}">', start);
  const sheet = editorWxml.slice(start, end);
  assert.match(sheet, /wx:if="\{\{videoOptionsPanel === 'menu'\}\}"/);
  assert.match(sheet, /data-panel="share" bindtap="openVideoOptions"/);
  assert.match(sheet, /data-panel="display" bindtap="openVideoOptions"/);
  assert.match(sheet, /wx:elif="\{\{videoOptionsPanel === 'share'\}\}"[\s\S]*data-field="shareCopy"/);
  assert.match(sheet, /wx:elif="\{\{videoOptionsPanel === 'display'\}\}"[\s\S]*>标准视频</);
  assert.match(sheet, /bindtap="saveAndPreview"/);
  assert.match(sheet, /bindtap="openPublished"/);
  assert.match(sheet, /template is="editor-management-actions"/);
  assert.doesNotMatch(editorWxml, /bindtap="toggleVideoShare"|bindtap="toggleVideoDisplay"/);
  assert.match(sheet, /data-field="shareCopy"/);
  assert.match(sheet, /data-field="momentsCopy"/);
  assert.match(sheet, />阅读样式</);
  assert.match(sheet, />标准视频</);
  assert.match(sheet, />沉浸视频</);
  assert.match(sheet, /仅影响小程序内的阅读效果/);
  assert.match(sheet, /bindtap="openVideoSettings"[^>]*><text>更多设置</);
  assert.doesNotMatch(sheet, /视频短注释/);
  assert.doesNotMatch(editorWxml, /视频短注释/);
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(editorStyle, /\.video-sheet-head\s*\{[^}]*justify-content:\s*center[^}]*position:\s*relative/);
  assert.match(editorStyle, /\.video-options-sheet \.video-copy-card textarea\s*\{[^}]*min-height:\s*72rpx/);
  assert.match(editorStyle, /\.video-layout-options button\.selected\s*\{[^}]*background:\s*#a87943[^}]*color:\s*#fff/);
});

test('video settings open from more options and keep tags and ownership', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(editorWxml, /wx:if="\{\{presentation !== 'gallery' && \(presentation !== 'video' \|\| settingsExpanded\)\}\}" class="settings-card"/);
  assert.match(editorWxml, /settingsExpanded[\s\S]*内容归属[\s\S]*>标签</);
  assert.doesNotMatch(editorWxml, /版权来源|版权与归属|自有素材|已获授权|bindchange="setRights"/);

  const { page } = loadEditor();
  page.setData({ presentation: 'video', videoOptionsPanel: 'menu', settingsExpanded: false });
  page.openVideoSettings();
  assert.equal(page.data.videoOptionsPanel, '');
  assert.equal(page.data.settingsExpanded, true);
});

test('gallery reports a dirty draft beside its thumbnails', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.doesNotMatch(editorWxml, /busy \? '保存中' : '已保存'/);
  assert.match(editorWxml, /wx:if="\{\{notice === '有未保存修改'\}\}" class="gallery-dirty" role="status">未保存</);

  const { page } = loadEditor();
  page._savedSignature = page.draftSignature();
  page.setField({ currentTarget: { dataset: { field: 'title' } }, detail: { value: '修改后的标题' } });
  assert.notEqual(page._savedSignature, page.draftSignature());
  assert.equal(page.data.notice, '有未保存修改');
});

test('editor footer keeps preview optional and exposes save and direct publish together', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.match(editorWxml, /class="editor-actions[^"]*"[^>]*>[\s\S]*class="gallery-preview-button"[^>]*bindtap="saveAndPreview"[^>]*>预览笔记</);
  assert.doesNotMatch(editorWxml, /class="preview-link"/);
  assert.match(editorWxml, /bindtap="saveDraft"[^>]*>保存草稿</);
  assert.match(editorWxml, /bindtap="publish"[^>]*>发布</);
  assert.doesNotMatch(editorWxml, />预览发布</);
});

test('editor errors stay visible and the import form shows rights wording', () => {
  const { page, toasts } = loadEditor();
  page._loaded = true;
  page.setData({ context: { owners: ['owner-a'] }, owner_id: 'owner-a', title: '标题', blocks: [{ kind: 'paragraph', text: '正文' }] });
  const launch = { token: 'session-token', contentID: '', revision: 0, signature: page.draftSignature(), state: '', message: '', channel: null };
  page.setData({ title: '期间已修改' });
  page.receiveWritingReturn({ title: 'AI', text: '不应采用' }, launch);
  // 拒收 toast 必须带原因，只写"未采用"用户不知道下一步
  assert.ok(toasts.some(toast => /已发生变化/.test(toast.title)));

  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  assert.doesNotMatch(editorWxml, /版权来源/);
  assert.ok(editorWxml.indexOf('素材权属') < 0, '旧措辞不得残留');
  const workbenchWxml = fs.readFileSync(path.join(root, 'contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(workbenchWxml, /版权来源/);
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  assert.match(editorStyle, /\.error,\s*\.notice\s*\{[^}]*position:\s*sticky/);
});

test('U6 button baseline lands on content pages that lacked it', () => {
  for (const pageName of ['contentwriting', 'nativereferences', 'projectnotes']) {
    const style = fs.readFileSync(path.join(root, `${pageName}/${pageName}.wxss`), 'utf8');
    assert.match(style, /button\s*\{[^}]*display:\s*flex[^}]*align-items:\s*center/, `${pageName} 应有按钮垂直居中基线`);
  }
});

test('editor and reader implement the selected warm-gold content studio hierarchy', () => {
  const editorWxml = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const editorStyle = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxss'), 'utf8');
  const readerWxml = fs.readFileSync(path.join(root, 'contentreader/contentreader.wxml'), 'utf8');
  const readerStyle = fs.readFileSync(path.join(root, 'contentreader/contentreader.wxss'), 'utf8');

  assert.match(editorWxml, /class="editor-hero"/);
  assert.match(editorWxml, /bindtap="saveDraft"/);
  assert.match(editorWxml, /bindtap="saveAndPreview"/);
  assert.match(editorWxml, /bindtap="openPublished"/);
  assert.match(editorWxml, /bindtap="openAIWriting"/);
  assert.match(editorStyle, /#a87943/i);
  assert.match(editorStyle, /position:\s*sticky/);

  assert.doesNotMatch(readerWxml, /class="reader-brand"/, '阅读页不再展示品牌头');
  assert.match(readerWxml, /class="note-top"/);
  assert.match(readerWxml, /open-type="share"/);
  assert.match(readerWxml, /bindtap="openNoteMore"/);
  assert.match(readerWxml, /class="note-interaction-dock"/);
  assert.match(readerStyle, /#a87943/i);
  assert.match(readerStyle, /\.note-interaction-dock\s*\{[^}]*position:\s*fixed/);
});

test('cover picker returns an image without changing body blocks and rejects a stale return', async () => {
  const harness = loadEditor();
  const { page, navigationOptions } = harness;
  page.setData({ blocks: [{ kind: 'paragraph', text: '原正文' }], preview: { preview_token: 'old' } });
  page.openCoverPicker();
  assert.equal(navigationOptions[0].url, '/pages/nativereferences/nativereferences?picker=media&kind=image');
  await navigationOptions[0].events.selectMaterial({ kind: 'media', asset: { media_id: 'image-a', kind: 'image' } });
  assert.equal(page.data.cover_media_id, 'image-a');
  assert.equal(page.data.blocks.length, 1);
  assert.equal(page.data.blocks[0].text, '原正文');
  assert.equal(page.data.preview, null);
  page.openCoverPicker();
  harness.token('other-account');
  await navigationOptions[1].events.selectMaterial({ kind: 'media', asset: { media_id: 'image-other', kind: 'image' } });
  assert.equal(page.data.cover_media_id, 'image-a');
});

test('adding an uploaded asset to the body remains independent of the cover picker', () => {
  const { page } = loadEditor();
  page.setData({ media: [{ media_id: 'image-a', kind: 'image' }], blocks: [{ kind: 'paragraph', text: '原正文' }], cover_media_id: '' });
  page.addMediaBlock({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.blocks.length, 2);
  assert.equal(page.data.blocks[1].media_id, 'image-a');
  assert.equal(page.data.cover_media_id, '');
});

test('published reader action does not imply unsaved edits have been published', () => {
  const {page,navigations,toasts}=loadEditor();
  page.setData({id:'content-one',status:'published',version:2,title:'原稿'});
  page._savedSignature=page.draftSignature();page.setData({title:'未保存修改'});page.openPublished();
  assert.equal(navigations.length,0);assert.match(toasts[0].title,/修改.*未发布/);
});


test('editor previews portrait video edge to edge, preserves original-ratio full screen, and pauses on exit', () => {
  const paused = [];
  const { page, toasts } = loadEditor({}, { createVideoContext: id => ({ pause: () => paused.push(id) }) });
  page.setData({ media: [{ media_id: 'video-one', kind: 'video', local_path: '/private/video.mp4', poster_path: '/private/poster.jpg', width: 1080, height: 1920 }] });
  page.openEditorVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  const { id } = page.data.editorVideoPreview;
  const event = detail => ({ currentTarget: { dataset: { previewId: id } }, detail });
  assert.equal(page.data.editorVideoPreview.src, '/private/video.mp4');
  assert.equal(page.data.editorVideoPreview.poster, '/private/poster.jpg');
  assert.equal(page.data.editorVideoPreview.fit, 'cover');
  page.editorVideoFullscreen(event({ fullScreen: true }));
  assert.equal(page.data.editorVideoPreview.fit, 'contain');
  page.editorVideoFullscreen(event({ fullScreen: false }));
  assert.equal(page.data.editorVideoPreview.fit, 'cover');
  page.onHide();
  assert.equal(paused.length, 1);
  assert.equal(page.data.editorVideoPreview, null);
  page.openEditorVideo({ currentTarget: { dataset: { mediaId: 'missing' } } });
  assert.match(toasts[0].title, /视频未加载/);
  page.openEditorVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  page.editorVideoFailure(event({}));
  assert.ok(page.data.editorVideoPreview, 'stale video failures cannot close a reopened player');
});


test('library videos without a thumbnail use a touchable preview card without an inline native video layer', () => {
  const { page } = loadEditor();
  page.setData({ media: [{ media_id: 'library-video', kind: 'video', local_path: '/private/library.mp4' }] });
  page.openEditorVideo({ currentTarget: { dataset: { mediaId: 'library-video' } } });
  assert.equal(page.data.editorVideoPreview.src, '/private/library.mp4');
  const id = page.data.editorVideoPreview.id;
  page.editorVideoMetadata({ currentTarget: { dataset: { previewId: id } }, detail: { width: 1920, height: 1080 } });
  assert.equal(page.data.editorVideoPreview.fit, 'contain');
  const template = fs.readFileSync(path.join(root, 'contentedit/contentedit.wxml'), 'utf8');
  const thumbnail = template.slice(template.indexOf('class="video-thumbnail"'), template.indexOf('class="video-add-card"'));
  assert.ok(thumbnail.includes('bindtap="openEditorVideo"'));
  assert.doesNotMatch(thumbnail, /<video\b/, 'a controls=false native video would intercept the full-screen preview tap');
});

test('draft video hydration skips the original and tapping the card requests managed playback', async () => {
  let finishPlayback;
  const mediaReads = [], ticketReads = [];
  const { page } = loadEditor({
    downloadWorkbenchMedia: async id => { mediaReads.push(id); return 'wxfile://original'; },
    workbenchVideoPlayback(id) { ticketReads.push(id); return new Promise(resolve => { finishPlayback = resolve; }); },
  });
  const media = [{ media_id: 'video-one', kind: 'video' }];
  const blocks = [{ kind: 'video', media_id: 'video-one' }];
  page._loaded = true;
  page.setData({ presentation: 'video', media, blocks });
  await page.hydratePrivatePaths(1, media, new Set(['video-one']));
  assert.deepEqual(mediaReads, []);
  assert.deepEqual(ticketReads, []);
  const tap = { currentTarget: { dataset: { mediaId: 'video-one' } } };
  const hidden = page.openEditorVideo(tap);
  assert.deepEqual(ticketReads, ['video-one']);
  page.onHide();
  finishPlayback({ url: 'https://example.test/old-ticket' });
  await hidden;
  assert.equal(page.data.editorVideoPreview, null);
  const reopened = page.openEditorVideo(tap);
  finishPlayback({ url: 'https://example.test/fresh-ticket' });
  await reopened;
  assert.equal(page.data.editorVideoPreview.src, 'https://example.test/fresh-ticket');
  assert.deepEqual(mediaReads, []);
});


test('cancelling the gallery picker is silent while denied access still reports an error', () => {
  const { page, mediaChoosers, toasts } = loadEditor();
  page.setData({
    presentation: 'gallery', owner_id: 'owner-a', context: { media_upload_configured: true },
    blocks: [{ kind: 'image', media_id: 'existing-image' }], notice: '有未保存修改',
  });
  const original = page.data.blocks;

  page.chooseMedia();
  mediaChoosers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.equal(page.data.blocks, original);
  assert.equal(page.data.notice, '有未保存修改');
  assert.equal(page.data.error, '');
  assert.equal(toasts.length, 0);

  page.chooseMedia();
  mediaChoosers[1].fail({ errMsg: 'chooseMedia:fail auth deny' });
  assert.match(page.data.error, /检查权限/);
});

test('image upload survives the picker returning after its success callback', async () => {
  let finish;
  const { page } = loadEditor({ uploadWorkbenchMedia: () => new Promise(resolve => { finish = resolve; }) });
  page.setData({ presentation: 'gallery', owner_id: 'owner-a', rights: 'own', blocks: [] });
  const pending = page.uploadMediaBatch([{ tempFilePath: 'tmp://one.jpg' }], 'image');
  page._epoch += 1;
  finish({ media_id: 'image-one', kind: 'image' });
  await pending;
  assert.equal(page.data.imageBlocks.length, 1);
  assert.equal(page.data.imageBlocks[0].asset.local_path, 'tmp://one.jpg');
  assert.equal(page.data.busy, false);
  assert.equal(page.data.notice, '', '上传成功不应留下持久成功横幅');
});

test('gallery hydration uses optimized thumbnails and only downloads originals when opened', async () => {
  const coverDownloads = [], originalDownloads = [];
  const { page } = loadEditor({
    downloadWorkbenchCover: async id => { coverDownloads.push(id); return `/tmp/${id}-thumb.jpg`; },
    downloadWorkbenchMedia: async id => { originalDownloads.push(id); return `/tmp/${id}-original.jpg`; },
  });
  const images = [
    { kind: 'image', media_id: 'image-a', caption: '' },
    { kind: 'image', media_id: 'image-b', caption: '' },
  ];
  const media = images.map(image => ({ ...image, local_path: '' }));
  page._loaded = true;
  page.setData({ presentation: 'gallery', blocks: images, media, imageBlocks: images.map((image, blockIndex) => ({ ...image, blockIndex, asset: media[blockIndex] })) });

  await page.hydrateGalleryThumbnails(1, media, new Set(images.map(image => image.media_id)));
  assert.deepEqual(coverDownloads, ['image-a', 'image-b']);
  assert.deepEqual(originalDownloads, []);
  assert.equal(page.data.imageBlocks[0].asset.thumbnail_path, '/tmp/image-a-thumb.jpg');

  await page.openGalleryImage({ currentTarget: { dataset: { mediaId: 'image-b' } } });
  assert.deepEqual(originalDownloads, ['image-b']);
  assert.equal(page.data.galleryImagePreview.index, 1);
  assert.deepEqual(Array.from(page.data.galleryImagePreview.images, image => image.path), ['', '/tmp/image-b-original.jpg']);
});

test('image upload ignores results after changing owner or unloading', async () => {
  for (const change of [page => page.setData({ owner_id: 'owner-b' }), page => page.onUnload()]) {
    let finish;
    const { page } = loadEditor({ uploadWorkbenchMedia: () => new Promise(resolve => { finish = resolve; }) });
    page.setData({ presentation: 'gallery', owner_id: 'owner-a', rights: 'own', blocks: [] });
    const pending = page.uploadMediaBatch([{ tempFilePath: 'tmp://one.jpg' }], 'image');
    change(page);
    finish({ media_id: 'image-one', kind: 'image' });
    await pending;
    assert.equal(page.data.imageBlocks.length, 0);
  }
});

test('typing gallery copy during upload is preserved when images finish', async () => {
  let finish;
  const { page } = loadEditor({ uploadWorkbenchMedia: () => new Promise(resolve => { finish = resolve; }) });
  page.setData({ presentation: 'gallery', owner_id: 'owner-a', rights: 'own', blocks: [] });
  const pending = page.uploadMediaBatch([{ tempFilePath: 'tmp://one.jpg' }], 'image');
  page.editPostText({ detail: { value: '上传时继续填写的正文' } });
  finish({ media_id: 'image-one', kind: 'image' });
  await pending;
  assert.equal(page.data.postText, '上传时继续填写的正文');
  assert.equal(page.data.imageBlocks.length, 1);
});

test('content save survives same-account background return without losing the saved identity', async () => {
  let finish;
  const { page } = loadEditor({ saveContent: () => new Promise(resolve => { finish = resolve; }) });
  page._loaded = true;
  page.setData({ title: '原题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });
  const saving = page.saveDraft();
  page.onHide(); page.onShow();
  assert.equal(page.data.busy, true, '同一保存仍在途时不能解锁再次创建');
  page.setField({ currentTarget: { dataset: { field: 'title' } }, detail: { value: '请求中的新输入' } });
  finish({ content_id: 'content-saved', revision: 1, status: 'draft', version: 0 });
  await saving;
  assert.equal(page.data.id, 'content-saved');
  assert.equal(page.data.revision, 1);
  assert.equal(page.data.title, '请求中的新输入');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /未保存/);
});

test('late content save cannot apply another account or an unloaded page', async () => {
  for (const invalidation of ['account', 'unload']) {
    let finish;
    const runtime = loadEditor({ saveContent: () => new Promise(resolve => { finish = resolve; }) });
    const { page } = runtime;
    page._loaded = true;
    page.setData({ title: '原题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '正文' }] });
    const saving = page.saveDraft();
    if (invalidation === 'account') runtime.token('another-account'); else page.onUnload();
    finish({ content_id: 'foreign-save', revision: 2, version: 0, status: 'draft' });
    await saving;
    assert.equal(page.data.id, '');
  }
});

test('media and cover pickers carry the target content owner', () => {
  const { page, navigations } = loadEditor();
  page.setData({ owner_id: 'owner-company' });
  page.openMediaPicker(); page.openCoverPicker();
  assert.ok(navigations.every(url => url.includes('owner=owner-company')));
});

test('dragging a gallery image preserves its caption and cover without opening preview on release', async () => {
  const rect = { left: 0, top: 100, width: 540, right: 540, bottom: 175, scrollLeft: 0 };
  const images = Array.from({ length: 6 }, (_, index) => ({
    kind: 'image', media_id: 'image-' + index, caption: '注释' + index,
  }));
  const query = {
    select() { return this; }, selectAll() { return this; },
    fields() { return this; }, boundingClientRect() { return this; },
    exec(callback) { callback([rect, { width: 540 }, images.map((_, index) => ({ left: index * 90, width: 80 }))]); },
  };
  const { page, token } = loadEditor({}, { createSelectorQuery: () => query });
  const blocks = [...images, { kind: 'paragraph', text: '正文' }];
  const media = images.map(image => ({ ...image, local_path: '/tmp/' + image.media_id + '.jpg' }));
  page.setData({ presentation: 'gallery', authorization: { allowed: true }, authorizationLoading: false, blocks, media, cover_media_id: 'image-5', imageBlocks: images.map((item, index) => ({ ...item, blockIndex: index, asset: media[index] })) });
  const start = () => page.beginGalleryDrag({ currentTarget: { dataset: { mediaId: 'image-5' } }, touches: [{ identifier: 1, clientX: 485, clientY: 130 }] });
  const move = () => page.moveGalleryDrag({ touches: [{ identifier: 1, clientX: 133, clientY: 130 }] });
  const finish = () => page.finishGalleryDrag({ changedTouches: [{ identifier: 1, clientX: 133, clientY: 130 }] });

  start();
  page.finishGalleryDrag({
    touches: [{ identifier: 2, clientX: 133, clientY: 130 }],
    changedTouches: [{ identifier: 1, clientX: 485, clientY: 130 }],
  });
  assert.deepEqual(page.data.blocks, blocks, 'a different finger cannot set the drop position');
  start(); move();
  assert.equal(page.data.galleryDragFrom, 5);
  assert.deepEqual(Array.from(page.data.galleryShifts), [0, 90, 90, 90, 90, 0], 'the tiles between source and destination make room before touchend');
  assert.equal(page.data.galleryDragOffset, -352, 'the dragged card tracks the original grab point');
  assert.deepEqual(page.data.blocks, blocks, 'dragging only changes visual positions');
  page.cancelGalleryDrag(); finish();
  assert.equal(page.data.galleryDragFrom, -1);
  assert.deepEqual(page.data.blocks, blocks);
  start(); move(); token('other-account'); finish();
  assert.deepEqual(page.data.blocks, blocks);
  token('session-token'); start(); move(); finish();
  assert.deepEqual(Array.from(page.data.blocks, block => block.media_id), ['image-0', 'image-5', 'image-1', 'image-2', 'image-3', 'image-4', undefined]);
  assert.equal(page.data.blocks[1].caption, '注释5');
  assert.equal(page.data.cover_media_id, 'image-5');
  assert.equal(page.data.blocks.at(-1).text, '正文');
  const tap = { currentTarget: { dataset: { mediaId: 'image-5' } } };
  await page.openGalleryImage(tap);
  assert.equal(page.data.galleryImagePreview, null);
  page.startGalleryTouch();
  await page.openGalleryImage(tap);
  const viewer = page.data.galleryImagePreview;
  assert.equal(viewer.images[viewer.index].path, '/tmp/image-5.jpg');
});

test('holding a gallery image at the edge scrolls without more touch events', () => {
  let tick;
  const scrollRequests = [];
  const node = { scrollEnabled: true, scrollTo: options => scrollRequests.push(options.left) };
  const rect = { left: 0, top: 100, width: 225, right: 225, bottom: 180, scrollLeft: 0, node };
  const images = Array.from({ length: 5 }, (_, index) => ({ kind: 'image', media_id: 'image-' + index, blockIndex: index }));
  const query = {
    select() { return this; }, selectAll() { return this; },
    fields() { return this; }, boundingClientRect() { return this; },
    exec(callback) { callback([rect, { width: 530 }, images.map((_, index) => ({ left: index * 90, width: 80 }))]); },
  };
  const { page } = loadEditor({}, { createSelectorQuery: () => query }, {
    setInterval: callback => { tick = callback; return 1; },
    clearInterval: () => { tick = null; },
  });
  page.setData({ presentation: 'gallery', authorization: { allowed: true }, authorizationLoading: false, blocks: images, imageBlocks: images });
  page.beginGalleryDrag({ currentTarget: { dataset: { mediaId: 'image-2' } }, touches: [{ identifier: 1, clientX: 220, clientY: 135 }] });
  assert.equal(node.scrollEnabled, false, 'the scroll-view cannot take over the active drag');
  assert.equal(typeof tick, 'function');
  tick(); tick();
  page.galleryDragScroll({ detail: { scrollLeft: 20 } });
  tick();
  assert.deepEqual(scrollRequests, [20, 40, 60], 'a delayed scroll event does not rewind the requested offset');
  page.galleryDragScroll({ detail: { scrollLeft: 60 } });
  assert.equal(page.data.galleryDragOffset, 60, 'the image stays under the finger while the strip scrolls');
  assert.deepEqual(Array.from(page.data.galleryShifts), [0, 0, 0, -90, 0]);
  page.finishGalleryDrag({ changedTouches: [{ identifier: 1, clientX: 220, clientY: 240 }] });
  assert.deepEqual(page.data.blocks, images, 'releasing outside the strip cancels the rearrangement');
  assert.equal(node.scrollEnabled, true, 'ordinary swiping resumes when the drag ends');
  assert.equal(tick, null);
});

function videoCoverFixture({ existing = false, respond, upload, save } = {}) {
  const samples = [1000, 3500, 6500, 9000].map(time_ms => ({
    time_ms, jpeg_base64: 'AQID', recommended: time_ms === 3500,
  }));
  const writes = [];
  const { page, token, mediaChoosers, toasts } = loadEditor({
    videoCoverFrames: respond || (async (_id, _owner, time) => ({
      duration_ms: 10000,
      frames: time === undefined ? samples : [{ time_ms: time, jpeg_base64: 'AQID', recommended: false }],
    })),
    uploadWorkbenchMedia: upload || (async () => ({ media_id: 'frame-image', kind: 'image' })),
    saveContent: save || (async () => ({ content_id: 'content-one', revision: 2, version: 0, status: 'draft' })),
  }, {
    env: { USER_DATA_PATH: 'wxfile://user' },
    getFileSystemManager: () => ({
      writeFile: options => { writes.push(options); options.success(); },
      unlink: () => {},
    }),
  });
  page.setData({
    context: { video_cover_frames: true, media_upload_configured: true, video_editor_fields: true, presentation_formats: ['video'] },
    presentation: 'video', title: '庭院方案', owner_id: 'owner-a', rights: 'own',
    id: existing ? 'content-one' : '', revision: existing ? 1 : 0,
    cover_media_id: existing ? 'old-cover' : '',
    media: [{ media_id: 'clip', kind: 'video' }, { media_id: 'old-cover', kind: 'image', local_path: 'old.jpg' }],
    blocks: [{ kind: 'video', media_id: 'clip' }],
  });
  return { page, writes, token, samples, mediaChoosers, toasts };
}

test('an album photo replaces the video cover independently of failed frame extraction', async () => {
  const uploads = [], drafts = [];
  const { page, mediaChoosers } = videoCoverFixture({
    existing: true,
    respond: async () => { throw new Error('视频选帧暂不可用'); },
    upload: async (...args) => { uploads.push(args); return { media_id: 'album-image', kind: 'image' }; },
    save: async draft => {
      drafts.push(draft);
      if (drafts.length === 1) throw new Error('网络暂时中断');
      return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' };
    },
  });
  await page.openVideoCoverPicker();
  assert.match(page.data.videoCoverPicker.error, /选帧暂不可用/);
  page.chooseVideoCoverFromAlbum();
  const picker = mediaChoosers[0];
  assert.equal(picker.count, 1);
  assert.equal(picker.mediaType.join(','), 'image');
  assert.equal(picker.sourceType.join(','), 'album');
  page._epoch += 1; // 系统相册返回会更新页面读取代次。
  picker.success({ tempFiles: [{ tempFilePath: 'tmp://photo.png' }] });
  assert.equal(page.data.videoCoverPath, 'tmp://photo.png');
  assert.equal(page.data.cover_media_id, 'old-cover');
  assert.equal(page.data.videoCoverPicker, null);
  assert.equal(uploads.length, 0);

  await page.saveDraft();
  assert.equal(page.data.pendingVideoCover.path, 'tmp://photo.png');
  await page.saveDraft();
  assert.deepEqual(uploads[0].slice(0, 4), ['tmp://photo.png', 'image', 'owner-a', 'own']);
  assert.notEqual(uploads[0][4], '视频封面.jpg');
  assert.equal(uploads.length, 1);
  assert.equal(drafts[1].cover_media_id, 'album-image');
  assert.equal(drafts[1].media_ids.join(','), 'clip');
  assert.equal(page.data.cover_media_id, 'album-image');
  assert.equal(page.data.pendingVideoCover, null);
});

test('album selection works with frame extraction disabled and ignores cancel or a stale account', async () => {
  const { page, mediaChoosers, toasts, token } = videoCoverFixture({ existing: true });
  page.setData({ context: { ...page.data.context, video_cover_frames: false } });
  await page.openVideoCoverPicker();
  assert.ok(page.data.videoCoverPicker);
  page.chooseVideoCoverFromAlbum();
  mediaChoosers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.equal(toasts.length, 0);
  assert.equal(page.data.videoCoverPath, 'old.jpg');

  page.chooseVideoCoverFromAlbum();
  token('another-account');
  mediaChoosers[1].success({ tempFiles: [{ tempFilePath: 'tmp://stale.png' }] });
  assert.equal(page.data.videoCoverPath, 'old.jpg');
  assert.equal(page.data.pendingVideoCover, null);
});

test('a pending automatic frame cannot overwrite an album cover', async () => {
  let finish;
  const { page, mediaChoosers, samples } = videoCoverFixture({
    respond: () => new Promise(resolve => { finish = resolve; }),
  });
  const load = page.loadVideoCoverCandidates(true);
  page.chooseVideoCoverFromAlbum();
  mediaChoosers[0].success({ tempFiles: [{ tempFilePath: 'tmp://photo.jpg' }] });
  assert.equal(page.data.videoCoverAutoLoading, false);
  finish({ duration_ms: 10000, frames: samples });
  await load;
  await page.openVideoCoverPicker();
  assert.equal(page.data.videoCoverPicker.preview, 'tmp://photo.jpg');
  assert.equal(page.data.videoCoverPicker.canConfirm, false);
  assert.equal(page.data.pendingVideoCover.path, 'tmp://photo.jpg');
});

test('a video upload renders five candidate thumbnails beneath the video and clicking the fifth updates its preview', { skip: !fs.existsSync(wxmlCompiler) }, async () => {
  const timepoints = [1000, 3000, 5000, 7000, 9000];
  const calls = [];
  const { page, writes } = videoCoverFixture({
    respond: async (id, owner, time) => {
      calls.push({ id, owner, time });
      const frames = (time === undefined ? timepoints : [time]).map(time_ms => ({
        time_ms, jpeg_base64: Buffer.from(String(time_ms)).toString('base64'), recommended: time_ms === 5000,
      }));
      return { duration_ms: 10000, frames };
    },
  });
  const launch = { token: 'session-token', id: '', signature: page.draftSignature(false), handled: false, replaceVideo: true };
  await page.receivePickedMedia({ kind: 'media', asset: { kind: 'video', media_id: 'uploaded-clip' } }, launch);
  await page.loadVideoCoverCandidates();
  assert.equal(writes.length, 6, 'five thumbnail files and the initial video cover');
  assert.deepEqual(writes.slice(0, 5).map(write => Buffer.from(write.data, 'base64').toString()), timepoints.map(String));

  const file = './pages/contentedit/contentedit.wxml';
  const compiled = spawnSync(wxmlCompiler, [file, './components/content-presentation/content-presentation.wxml'], {
    cwd: path.dirname(root), encoding: 'utf8', timeout: 10000, maxBuffer: 4 * 1024 * 1024,
  });
  assert.equal(compiled.status, 0, compiled.stderr || compiled.stdout);
  const context = { window: {}, console };
  vm.runInNewContext(compiled.stdout, context);
  const allNodes = node => node && typeof node === 'object' ? [node, ...(node.children || []).flatMap(allNodes)] : [];
  const render = () => allNodes(context.$gwx(file)({
    ...page.data, __profileAccessMounted: true, __profileAccessReady: true, loading: false, authorizationLoading: false,
  }));
  const isClass = (node, name) => String(node.attr?.class || '').split(/\s+/).includes(name);
  const buttons = () => render().filter(node => isClass(node, 'video-cover-candidate'));
  assert.deepEqual(Array.from(buttons(), node => Number(node.attr['data-time'])), timepoints);
  assert.equal(buttons().length, 5);
  const clicked = buttons()[4];
  page.selectVideoCoverFrame({ currentTarget: { dataset: { time: clicked.attr['data-time'], inline: clicked.attr['data-inline'] } } });
  assert.equal(page.data.pendingVideoCover.time, 9000);
  assert.equal(page.data.videoCoverPath, writes[4].filePath);
  assert.ok(isClass(buttons()[4], 'selected'));
  assert.ok(render().find(node => isClass(node, 'video-thumbnail')).children.some(node => node.tag === 'wx-image' && node.attr.src === writes[4].filePath));
  assert.equal(calls.length, 2, 'selecting a ready thumbnail needs no new network request');

  page.setData({ context: { ...page.data.context, video_cover_frames: false } });
  await page.openVideoCoverPicker();
  const actions = render().find(node => isClass(node, 'video-cover-picker-actions'));
  assert.deepEqual(Array.from(actions.children, node => node.attr.bindtap), ['chooseVideoCoverFromAlbum', 'chooseVideoCoverImage']);
});

test('an unavailable opening frame preserves all five candidates and can select a generated frame', async () => {
  const times = [1000, 3000, 5000, 7000, 9000];
  const { page, writes } = videoCoverFixture({
    respond: async (_id, _owner, time) => {
      if (time === 0) throw new Error('开头画面暂不可用');
      return { duration_ms: 10000, frames: times.map(time_ms => ({ time_ms, jpeg_base64: 'AQID', recommended: time_ms === 5000 })) };
    },
  });
  await page.loadVideoCoverCandidates(true);
  assert.equal(page.data.videoCoverCandidates.frames.length, 5);
  assert.equal(page.data.videoCoverCandidates.error, '');
  assert.equal(page.data.pendingVideoCover.time, 5000);
  assert.equal(page.data.videoCoverPath, writes[2].filePath);
  assert.equal(page.data.videoCoverAutoLoading, false);
});

test('a failed candidate has an actionable retry and a replaced frame cannot select the new video cover', async () => {
  const { page, samples } = videoCoverFixture();
  await page.loadVideoCoverCandidates(true);
  const frame = page.data.videoCoverCandidates.frames[0];
  const event = { currentTarget: { dataset: { time: frame.time, path: frame.path, inline: true } } };
  page.reportVideoCoverImageError(event);
  assert.equal(page.data.videoCoverCandidates.frames[0].loadFailed, true);
  assert.match(page.data.videoCoverCandidates.error, /加载失败/);
  await page.selectVideoCoverFrame(event);
  assert.equal(page.data.videoCoverCandidates.frames.length, samples.length);
  assert.notEqual(page.data.videoCoverCandidates.frames[0].path, frame.path);
  page.selectVideoCoverFrame(event);
  assert.equal(page.data.pendingVideoCover.time, 0, 'ignore a click from the previous frame strip');
});

test('video AI writing waits for the automatic cover to settle', () => {
  const { page, actionSheets } = loadEditor();
  page.setData({ presentation: 'video', videoCoverAutoLoading: true });
  page.chooseVideoAI();
  assert.equal(actionSheets.length, 0);

  page.setData({ videoCoverAutoLoading: false });
  page.chooseVideoAI();
  assert.equal(actionSheets.length, 1);
});

test('video cover uses the first frame on a new note and uploads only the chosen frame when saving', async () => {
  const uploads = [], drafts = [];
  const { page, writes } = videoCoverFixture({
    upload: async (...args) => { uploads.push(args); return { media_id: 'frame-image', kind: 'image' }; },
    save: async draft => { drafts.push(draft); return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' }; },
  });
  await page.loadVideoCoverCandidates(true);
  assert.equal(writes.length, 5);
  assert.equal(page.data.pendingVideoCover.time, 0);
  assert.equal(uploads.length, 0);
  await page.openVideoCoverPicker();
  page.selectVideoCoverFrame({ currentTarget: { dataset: { time: 6500 } } });
  page.confirmVideoCoverFrame();
  assert.equal(page.data.pendingVideoCover.time, 6500);
  await page.saveDraft();
  assert.equal(uploads.length, 1);
  assert.equal(uploads[0][0], writes[2].filePath);
  assert.equal(drafts[0].cover_media_id, 'frame-image');
  assert.equal(drafts[0].media_ids.join(','), 'clip');
  assert.equal(page.data.pendingVideoCover, null);
  assert.equal(page.draftSignature(), page._savedSignature);
});

test('existing video cover updates only after confirm and manual seeking matches the returned frame', async () => {
  const { page } = videoCoverFixture({ existing: true });
  await page.openVideoCoverPicker();
  assert.equal(page.data.videoCoverPicker.preview, 'old.jpg');
  assert.equal(page.data.videoCoverPicker.canConfirm, false);
  page.showManualVideoCover();
  await page.seekVideoCoverFrame({ detail: { value: 4200 } });
  assert.equal(page.data.videoCoverPicker.position, 4200);
  assert.equal(page.data.cover_media_id, 'old-cover');
  assert.equal(page.data.pendingVideoCover, null);
  page.closeVideoCoverPicker();
  assert.equal(page.data.videoCoverPath, 'old.jpg');
  await page.openVideoCoverPicker();
  page.showManualVideoCover();
  await page.seekVideoCoverFrame({ detail: { value: 5200 } });
  page.confirmVideoCoverFrame();
  assert.equal(page.data.pendingVideoCover.time, 5200);
  assert.equal(page.data.cover_media_id, 'old-cover', '确认后仍需保存才会写入封面编号');
});

test('late candidate response cannot select a cover for a different video or account', async () => {
  let finish;
  const { page, token, samples, writes } = videoCoverFixture({
    respond: () => new Promise(resolve => { finish = resolve; }),
  });
  const load = page.loadVideoCoverCandidates(true);
  token('another-account');
  page.setData({ blocks: [{ kind: 'video', media_id: 'another-clip' }] });
  finish({ duration_ms: 10000, frames: samples });
  await load;
  assert.equal(page.data.pendingVideoCover, null);
  assert.equal(writes.length, 0);
});

test('a manually selected cover survives a failed save and its upload is reused on retry', async () => {
  const uploads = [], saves = [];
  const { page } = videoCoverFixture({
    upload: async path => { uploads.push(path); return { media_id: 'frame-image', kind: 'image' }; },
    save: async draft => {
      saves.push(draft);
      if (saves.length === 1) throw new Error('网络暂时中断');
      return { content_id: 'content-one', revision: 2, version: 0, status: 'draft' };
    },
  });
  await page.loadVideoCoverCandidates(true);
  await page.openVideoCoverPicker();
  page.showManualVideoCover();
  await page.seekVideoCoverFrame({ detail: { value: 4200 } });
  page.confirmVideoCoverFrame();
  const selected = page.data.pendingVideoCover;
  assert.equal(selected.time, 4200);
  await page.saveDraft();
  assert.equal(page.data.pendingVideoCover, selected);
  assert.equal(page.data.error, '网络暂时中断');
  await page.saveDraft();
  assert.deepEqual(uploads, [selected.path]);
  assert.equal(saves.length, 2);
  assert.equal(saves[0].cover_media_id, 'frame-image');
  assert.deepEqual(saves[1], saves[0]);
  assert.equal(page.data.cover_media_id, 'frame-image');
  assert.equal(page.data.pendingVideoCover, null);
});

test('adding a video from the material library generates candidates for the current draft', async () => {
  const calls = [];
  const { page, samples } = videoCoverFixture({
    respond: async (id, owner, time) => {
      calls.push([id, owner, time]);
      return { duration_ms: 10000, frames: time === undefined ? samples : [{ time_ms: time, jpeg_base64: 'AQID' }] };
    },
  });
  page.setData({ blocks: [] });
  const launch = { token: 'session-token', id: '', signature: page.draftSignature(false), handled: false };
  await page.receivePickedMedia({ kind: 'media', asset: { kind: 'video', media_id: 'new-clip' } }, launch);
  await page.loadVideoCoverCandidates();
  assert.equal(page.data.pendingVideoCover.video, 'new-clip');
  assert.equal(page.data.pendingVideoCover.time, 0);
  await page.openVideoCoverPicker();
  assert.deepEqual(calls, [['new-clip', 'owner-a', undefined], ['new-clip', 'owner-a', 0]]);
  assert.deepEqual(Array.from(page.data.videoCoverPicker.frames, frame => frame.time), samples.map(frame => frame.time_ms));
  assert.equal(page.data.videoCoverPicker.frames.find(frame => frame.recommended).time, 3500);
});

test('replacing the video of an existing note generates candidates without replacing its saved cover', async () => {
  const { page } = videoCoverFixture({ existing: true });
  const launch = { token: 'session-token', id: 'content-one', signature: page.draftSignature(false), replaceVideo: true, handled: false };
  await page.receivePickedMedia({ kind: 'media', asset: { kind: 'video', media_id: 'new-clip' } }, launch);
  await page.loadVideoCoverCandidates();
  assert.equal(page.videoCoverSourceID(), 'new-clip');
  assert.equal(page.data.cover_media_id, 'old-cover');
  assert.equal(page.data.videoCoverPath, 'old.jpg');
  assert.equal(page.data.pendingVideoCover, null);
});

test('manual cover remains available when no automatic thumbnails could be generated', async () => {
  const { page } = videoCoverFixture({
    existing: true,
    respond: async (_id, _owner, time) => ({
      duration_ms: 10000,
      frames: time === undefined ? [] : [{ time_ms: time, jpeg_base64: 'AQID', recommended: false }],
    }),
  });
  await page.openVideoCoverPicker();
  assert.equal(page.data.videoCoverPicker.frames.length, 0);
  assert.equal(page.data.videoCoverPicker.preview, 'old.jpg');
  await page.showManualVideoCover();
  assert.equal(page.data.videoCoverPicker.position, 5000);
  assert.equal(page.data.videoCoverPicker.canConfirm, true);
  assert.equal(page.data.pendingVideoCover, null);
});

test('seven selected photos reserve seven slots, and retry only uploads the failed file in its original slot', async () => {
  const attempts = [];
  const requests = [];
  const { page } = loadEditor({
    uploadWorkbenchMedia(path, kind, owner, rights, name, cover, onProgress) {
      attempts.push(path);
      return new Promise((resolve, reject) => requests.push({ resolve, reject, onProgress }));
    },
  });
  const paths = Array.from({ length: 7 }, (_, i) => '/temp/photo-' + i + '.jpg');
  page.setData({ presentation: 'gallery', title: '庭院', owner_id: 'owner-a', blocks: [] });
  const upload = page.uploadMediaBatch(paths.map(tempFilePath => ({ tempFilePath })), 'image');
  assert.deepEqual(Array.from(page.data.galleryUploadSlots, row => row.path), paths);
  for (let i = 0; i < 7; i++) {
    requests[i].onProgress(42);
    assert.equal(page.data.galleryUploadSlots[i].progress, 42);
    if (i === 2) requests[i].reject(new Error('网络中断'));
    else requests[i].resolve({ kind: 'image', media_id: 'image-' + i });
    await new Promise(resolve => setImmediate(resolve));
  }
  await upload;
  const failed = page.data.galleryUploadSlots[2];
  assert.equal(failed.state, 'failed');
  assert.match(failed.error, /网络中断/);
  assert.equal(page.draftInput(), null, '不能静默丢弃失败的图片');
  const event = { currentTarget: { dataset: { key: failed.key } } };
  const retry = page.retryGalleryUpload(event);
  page.retryGalleryUpload(event);
  assert.deepEqual(attempts, paths.concat(paths[2]));
  requests[7].resolve({ kind: 'image', media_id: 'image-2' });
  await retry;
  assert.equal(page.data.galleryUploadSlots.length, 0);
  assert.deepEqual(Array.from(page.draftInput().draft.media_ids), paths.map((_, i) => 'image-' + i));
});

test('gallery directs format failures to the failed image and previews a converted HEIF as JPEG', async () => {
  const attempts = [];
  const { page, toasts } = loadEditor({
    async uploadWorkbenchMedia(path) {
      attempts.push(path);
      if (path === '/bad.tiff') throw Object.assign(new Error('图片格式不支持，请使用 JPG、PNG、GIF、WebP 或 HEIC/HEIF'), { statusCode: 400 });
      return { kind: 'image', media_id: 'heif-as-jpeg', converted_from_heif: true };
    },
    async downloadWorkbenchCover() { return '/converted-cover.jpg'; },
  });
  page.setData({ presentation: 'gallery', title: '庭院', owner_id: 'owner-a', blocks: [] });
  await page.uploadMediaBatch([
    { tempFilePath: '/bad.tiff' },
    { tempFilePath: '/large.heic', size: 10 * 1024 * 1024 + 1 },
    { tempFilePath: '/new.heic' },
  ], 'image');
  assert.deepEqual(attempts, ['/bad.tiff', '/new.heic']);
  assert.equal(page.data.galleryUploadSlots[0].error, '图片格式不支持，请转为 JPG 或 PNG');
  assert.equal(page.data.galleryUploadSlots[1].error, '单张原图最大 10 MB，请换一张较小的图片');
  for (const row of page.data.galleryUploadSlots.filter(item => item.state === 'failed')) {
    page.removeGalleryUpload({ currentTarget: { dataset: { key: row.key } } });
  }
  assert.equal(page.data.media[0].thumbnail_path, '/converted-cover.jpg');
  assert.equal(page.data.media[0].local_path, undefined, 'the converted asset must not read the original HEIF path');
  assert.match(toasts.at(-1).title, /已转为 JPG/);
});

test('gallery tags add and remove individual topics, preserve internal spaces and reject duplicates', () => {
  const { page, toasts } = loadEditor();
  page.setData({ presentation: 'gallery', title: '庭院', owner_id: 'owner-a', blocks: [{ kind: 'image', media_id: 'image-one' }] });
  for (const value of ['现代 简约', '庭院', '庭院']) {
    page.openGalleryTagInput();
    page.editGalleryTag({ detail: { value } });
    page.addGalleryTag();
  }
  assert.deepEqual(Array.from(page.draftInput().draft.tags), ['现代 简约', '庭院']);
  assert.match(toasts.at(-1).title, /已有|已添加|重复|已存在/);
  page.removeGalleryTag({ currentTarget: { dataset: { index: 0 } } });
  assert.deepEqual(Array.from(page.draftInput().draft.tags), ['庭院']);
});

test('removing an unsuccessful upload retains the successful pictures', async () => {
  const { page } = loadEditor({ uploadWorkbenchMedia: async path => {
    if (path === '/bad.jpg') throw new Error('格式不支持');
    return { kind: 'image', media_id: 'good' };
  } });
  page.setData({ presentation: 'gallery', title: '庭院', owner_id: 'owner-a', blocks: [] });
  await page.uploadMediaBatch([{ tempFilePath: '/bad.jpg' }, { tempFilePath: '/ok.jpg' }], 'image');
  page.removeGalleryUpload({ currentTarget: { dataset: { key: page.data.galleryUploadSlots[0].key } } });
  assert.deepEqual(Array.from(page.draftInput().draft.media_ids), ['good']);
});

test('a gallery with an unsuccessful new photo cannot publish an older preview checkpoint', async () => {
  let published = 0;
  const { page } = loadEditor({
    uploadWorkbenchMedia: async () => { throw new Error('网络中断'); },
    publishContent: async () => { published++; return {}; },
  });
  page.setData({ id: 'existing', owner_id: 'owner-a', title: '原稿', presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'existing-image' }] });
  page._directPublishCheckpoint = { token: page._token, id: page.data.id, revision: page.data.revision, signature: page.draftSignature(), previewToken: 'old' };
  await page.uploadMediaBatch([{ tempFilePath: '/new.jpg' }], 'image');
  await page.publish();
  assert.equal(published, 0);
  assert.match(page.data.error, /重试或移除/);
});

test('a lost first gallery draft response can be retried from save, preview or publish without creating another note', async () => {
  for (const action of ['saveDraft', 'saveAndPreview', 'publish']) {
    let sequence = 0;
    const requests = [], records = new Map();
    const { page } = loadEditor({
      mutationKey: prefix => prefix + '-' + (++sequence),
      saveContent: async (draft, id) => {
        requests.push({ id, key: draft.idempotency_key });
        const key = draft.idempotency_key || 'unkeyed-' + requests.length;
        if (!records.has(key)) records.set(key, { content_id: 'note-' + (records.size + 1), revision: 1, version: 0, status: 'draft' });
        if (requests.length === 1) throw new Error('创建响应丢失');
        return records.get(key);
      },
      publishContent: async id => ({ content: { content_id: id, revision: 2, version: 1, status: 'published' } }),
    }, {}, { setTimeout() {} });
    page.setData({ title: '庭院', owner_id: 'owner-a', presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'one' }] });
    await page.saveDraft();
    assert.equal(page.data.id, '');
    await page[action]();
    assert.equal(records.size, 1, action);
    assert.ok(requests[0].key);
    assert.equal(requests[1].key, requests[0].key);
    assert.equal(page.data.id, 'note-1');
  }
});

test('a changed first-save payload, owner or account gets a new create key and a known note is patched without it', async () => {
  let n = 0;
  const keys = [];
  const { page, token } = loadEditor({
    mutationKey: prefix => prefix + '-' + (++n),
    saveContent: async (draft, id) => {
      keys.push(draft.idempotency_key);
      if (!id) throw new Error('超时');
      return { content_id: id, revision: 2, version: 0, status: 'draft' };
    },
  });
  page.setData({ title: '庭院', owner_id: 'owner-a', presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'one' }] });
  await page.saveDraft();
  page.setData({ title: '新方案' }); await page.saveDraft();
  page.setData({ owner_id: 'owner-b' }); await page.saveDraft();
  token('second-token'); page._token = 'second-token'; await page.saveDraft();
  assert.ok(keys.slice(0, 4).every(Boolean));
  assert.equal(new Set(keys.slice(0, 4)).size, 4);
  page.setData({ id: 'known-note', revision: 1 }); await page.saveDraft();
  assert.equal(keys[4], undefined);
});


for (const statusCode of [401, 403]) {
  test('editor saving after live ' + statusCode + ' hides creator controls and preserves the unsaved draft', async () => {
    const { page } = loadEditor({ saveContent: async () => { throw Object.assign(new Error('机构授权已到期'), { statusCode }); } });
    page._loaded = true;
    page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false,
      title: '未保存标题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '未保存正文' }],
      preview: { preview_token: 'old-preview' }, moreExpanded: true });
    await page.saveDraft();
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.preview, null);
    assert.equal(page.data.moreExpanded, false);
    assert.equal(page.data.busy, false);
    assert.equal(page.data.title, '未保存标题');
    assert.equal(page.data.blocks[0].text, '未保存正文');
  });
}

for (const statusCode of [401, 403]) {
  test('a live ' + statusCode + ' while uploading gallery photos returns to the gate and abandons the batch', async () => {
    const attempts = [];
    const { page } = loadEditor({
      uploadWorkbenchMedia: async path => { attempts.push(path); throw Object.assign(new Error('机构授权已到期'), { statusCode }); },
    });
    page._loaded = true;
    page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false,
      presentation: 'gallery', title: '庭院', owner_id: 'owner-a', blocks: [] });
    await page.uploadMediaBatch(['/temp/photo-0.jpg', '/temp/photo-1.jpg'].map(tempFilePath => ({ tempFilePath, size: 2048 })), 'image');
    assert.equal(attempts.length, 1, '被拒后不再继续后面的图片');
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page._galleryBatch, null, '在途批次作废');
    assert.equal(page.data.galleryUploadSlots.length, 0, '占位槽一并清掉，重试/移除与保存不会被残留槽位挡住');
    assert.match(page.data.notice, /未完成的图片已放弃/);
    assert.equal(page.data.busy, false);
    // 重新核对通过后，这份草稿仍然能提交（槽位不会把它锁死）。
    page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false, denied: false, loginRequired: false,
      rights: 'own', blocks: [{ kind: 'image', media_id: 'image-a', caption: '' }], media: [{ kind: 'image', media_id: 'image-a', local_path: '/tmp/a.jpg' }] });
    assert.ok(page.draftInput(), '重新授权后草稿仍可提交');
  });

  test('a live ' + statusCode + ' on video preview, cover frames and thumbnails returns to the gate', async () => {
    const denied = () => Object.assign(new Error('机构授权已到期'), { statusCode });
    const { page, toasts } = loadEditor({ workbenchVideoPlayback: async () => { throw denied(); } });
    page._loaded = true;
    page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false, id: 'content-one', owner_id: 'owner-a',
      presentation: 'video', context: { video_cover_frames: true }, media: [{ kind: 'video', media_id: 'video-a', local_path: '' }], blocks: [{ kind: 'video', media_id: 'video-a' }] });
    await page.openEditorVideo({ currentTarget: { dataset: { mediaId: 'video-a' } } });
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.editorVideoPreview, null);
    assert.deepEqual(toasts, [], '被拒时不弹「视频暂不可播放」');

    const { page: coverPage } = loadEditor({ videoCoverFrames: async () => { throw denied(); } });
    coverPage._loaded = true;
    coverPage.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false, id: 'content-one', owner_id: 'owner-a', rights: 'own',
      presentation: 'video', context: { video_cover_frames: true }, media: [{ kind: 'video', media_id: 'video-a', local_path: '/tmp/video-a.mp4' }], blocks: [{ kind: 'video', media_id: 'video-a' }] });
    await coverPage.loadVideoCoverCandidates(true);
    assert.equal(coverPage.data.authorization, null);
    assert.equal(coverPage.data.denied, statusCode === 403);
    assert.equal(coverPage.data.videoCoverCandidates, null);
    assert.equal(coverPage.data.videoCoverPicker, null);
    assert.equal(coverPage.data.videoCoverAutoLoading, false);

    const { page: thumbnailPage } = loadEditor({ downloadWorkbenchCover: async () => { throw denied(); } });
    thumbnailPage._loaded = true;
    thumbnailPage.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false });
    await thumbnailPage.loadGalleryThumbnailPaths([{ kind: 'image', media_id: 'image-a' }], new Set(['image-a']));
    assert.equal(thumbnailPage.data.authorization, null);
    assert.equal(thumbnailPage.data.denied, statusCode === 403);
  });
}

test('renewing a denied editor rechecks current owner scope and resumes the unsaved draft', async () => {
  let reads = 0;
  const { page } = loadEditor({
    saveContent: async () => { throw Object.assign(new Error('授权到期'), { statusCode: 403 }); },
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
    getContent: async () => { reads++; return { title: '服务端旧标题' }; },
  });
  page._loaded = true;
  page.setData({ id: 'content-one', revision: 2, authorization: { allowed: true }, authorizationLoading: false,
    title: '未保存标题', owner_id: 'owner-a', blocks: [{ kind: 'paragraph', text: '未保存正文' }] });
  await page.saveDraft();
  await page.retry();
  assert.equal(reads, 1);
  assert.equal(page.data.denied, false);
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.title, '未保存标题');
  assert.equal(page.data.blocks[0].text, '未保存正文');
});

test('an editor grant alone cannot restore a revoked content owner scope', async () => {
  const { page } = loadEditor({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['different-owner'] }),
  });
  page._loaded = true;
  page.setData({ owner_id: 'owner-a', title: '保留草稿' });
  page.handleAuthorizationFailure({ statusCode: 403, message: '内容归属已撤销' });
  await page.retry();
  assert.equal(page.data.denied, true);
  assert.equal(page.data.authorization?.allowed === true, false);
  assert.equal(page.data.title, '保留草稿');
});

test('an account switch clears the prior editor resource denial before loading the new owner', async () => {
  const { page, token } = loadEditor({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-b'] }),
    listWorkbenchMedia: async () => ({ items: [] }),
  });
  page._loaded = true;
  page.setData({ owner_id: 'owner-a', title: '旧账号未保存草稿' });
  page.handleAuthorizationFailure({ statusCode: 403, message: '旧账号授权已撤销' });
  assert.equal(page._resourceAuthorizationDenied, true);
  const load = page.load; let loading;
  page.load = function(...args) { loading = load.apply(this, args); return loading; };
  token('session-two'); page.onShow(); await loading;
  assert.equal(page._resourceAuthorizationDenied, false);
  assert.equal(page.data.denied, false);
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.owner_id, 'owner-b');
  assert.equal(page.data.title, '');
});

test('编辑预览滑动沿用媒体列表和输入，忽略滑动后的程序回写', async () => {
  const {page} = loadEditor();
  const media = ['picture-one','picture-two'].map(media_id => ({kind:'image', media_id, url:'wxfile://'+media_id}));
  const content = {presentation:'gallery', title:'九图排版', media};
  const presentationView = require('../miniprogram/utils/content-presentation').buildContentPresentation(content, media, {});
  page.setData({title:'正在编辑',preview:{content}, presentationView});
  page.onContentGalleryChange({detail:{current:1,source:'touch'}});
  page.onContentGalleryChange({detail:{current:0,source:''}});
  assert.equal(page.data.presentationView.galleryIndex,1);
  assert.equal(page.data.presentationView.media,presentationView.media);
  assert.equal(page.data.title,'正在编辑');
  page.setData({preview:null});
  page.openGalleryPreview(media.map(row=>({mediaID:row.media_id, path:row.url})),0);
  const slots = page.data.galleryImagePreview.images;
  await page.onGalleryPreviewChange({detail:{current:1,source:'touch'}});
  page.onGalleryPreviewChange({detail:{current:0,source:''}});
  assert.equal(page.data.galleryImagePreview.index,1);
  assert.equal(page.data.galleryImagePreview.images,slots);
});
