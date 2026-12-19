'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const available = fs.existsSync(compiler);
const root = path.resolve(__dirname, '../miniprogram');
const { groupNoteImages } = require(path.join(root, 'utils/project-note-media'));
const countRenderedMedia = (node, tag, src) => {
  if (Array.isArray(node)) return node.reduce((count, child) => count + countRenderedMedia(child, tag, src), 0);
  if (!node || typeof node !== 'object') return 0;
  return (node.tag === tag && node.attr && node.attr.src === src ? 1 : 0)
    + Object.values(node.children || {}).reduce((count, child) => count + countRenderedMedia(child, tag, src), 0);
};
function compile(file) {
  const files = /pages\/(?:contentedit|contentreader)\//.test(file) ? [file, './components/content-presentation/content-presentation.wxml'] : [file];
  if (/pages\/contentworkbench\//.test(file)) files.push('./pages/contentworkbench/content-card.wxml');
  // 页面自己带的 .wxs（项目笔记页筛素材用的那个）要和模板一起交给编译器。
  const script = file.replace(/\.wxml$/, '.wxs');
  if (fs.existsSync(path.join(root, script))) files.push(script);
  const result = spawnSync(compiler, files, { cwd: root, encoding: 'utf8', timeout: 10000, maxBuffer: 4 * 1024 * 1024 });
  if (result.error) throw result.error;
  return result;
}

test('project draft preview and both recipient readers render the same ordered document', { skip: !available }, () => {
  const blocks = [
    { key: 'heading', kind: 'heading', text: '空间布局', className: 'article-heading article-heading-2' },
    { key: 'quote', kind: 'quote', text: '保留原有庭院', className: 'article-quote' },
    { key: 'list', kind: 'list', ordered: true, items: ['客厅朝南', '老人房靠近入口'], className: 'article-list' },
    { key: 'image', kind: 'image', media_id: 'image-one', local_path: '/tmp/plan.png', height: 320, caption: '一层平面图' },
  ];
  for (const page of ['projectnotes', 'projectnoteview', 'projectpackageview']) {
    const result = compile(`./pages/${page}/${page}.wxml`);
    assert.equal(result.status, 0, result.stderr || result.stdout);
    const context = { window: {}, console };
    vm.createContext(context);
    vm.runInContext(result.stdout, context);
    const version = { title: '庭院方案', revision: 2, body_format: 'article_v2', body: '{}' };
    const data = {
      __profileAccessMounted: true, loading: false, selectedProject: { name: '示例项目' }, pageView: page === 'projectnotes' ? 'editor' : 'version',
      editorMode: 'preview', noteTitle: version.title, previewBodyFormat: version.body_format, previewBody: version.body, previewBlocks: blocks, previewMedia: [],
      view: { project: { name: '示例项目' }, version }, versionView: { version }, directory: { project: { name: '示例项目' } }, articleBlocks: blocks, media: [],
    };
    const rendered = JSON.stringify(context.$gwx(`./pages/${page}/${page}.wxml`)(data));
    for (const text of ['空间布局', '保留原有庭院', '客厅朝南', '老人房靠近入口', '一层平面图']) assert.ok(rendered.includes(text), page + ': ' + text);
    assert.ok(rendered.indexOf('空间布局') < rendered.indexOf('保留原有庭院'), page + ': block order');
    assert.match(rendered, /article-heading/);
    assert.match(rendered, /article-quote/);
  }
});

test('独立编译的固定资料包保留版本绑定、图库预览与视频按需播放', { skip: !available }, () => {
  const file = './pages/projectpackageview/projectpackageview.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const media = [
    { kind: 'image', media_id: 'cover', local_path: '/tmp/cover-preview.jpg' },
    { kind: 'image', media_id: 'detail', local_path: '' },
    { kind: 'video', media_id: 'video', poster: '/tmp/poster.jpg', frameWidth: 318, frameHeight: 179 },
  ];
  for (const format of ['article_v2', 'plain']) {
    const groups = groupNoteImages(media, media);
    const version = { version_id: 'frozen-v2', body_format: format, title: '院落方案', revision: 2 };
    const tree = context.$gwx(file)({
      __profileAccessMounted: true, pageView: 'version', directory: { project: { name: '田园' } },
      versionView: { version }, media, mediaGroups: groups, articleBlocks: groups, galleryPositions: {},
    });
    const output = JSON.stringify(tree);
    assert.match(output, /package-media-probe/);
    assert.match(output, /"data-version-id":"frozen-v2"/);
    assert.match(output, /onPackagePreviewError/);
    assert.match(output, /查看原图/);
    assert.match(output, /播放视频/);
    assert.doesNotMatch(output, /owner-note-gallery|retryMediaDownloads|"tag":"wx-video"/);
    assert.equal(countRenderedMedia(tree, 'wx-image', '/tmp/cover-preview.jpg'), 1);
    assert.equal(countRenderedMedia(tree, 'wx-image', '/tmp/poster.jpg'), 1);
  }
});

test('an owner can read a live gallery in a separately compiled page package', { skip: !available }, () => {
  const file = './pages/projectnoteview/projectnoteview.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const warnings = [];
  const context = { window: {}, console: { ...console, warn: message => warnings.push(message) } };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const images = Array.from({ length: 4 }, (_, index) => ({
    kind: 'image', media_id: 'photo-' + index, key: 'photo-' + index, local_path: '/tmp/project-photo-' + index + '.jpg',
    caption: '内部图片说明',
  }));
  const attachment = { kind: 'document', media_id: 'file-one', key: 'file-one', title: '方案附件.pdf' };
  const paragraph = { kind: 'paragraph', key: 'note-text', className: 'article-paragraph', text: '给业主看的正式方案说明。' };
  const render = context.$gwx(file);
  const tree = render({
    __profileAccessMounted: true, shareReady: true, galleryNote: true, originalImages: images.map(image => image.media_id), attachments: [attachment],
    view: { project: { name: '现场发布会' }, share: { is_live: true }, version: { title: '现场发布会', revision: 1, body_format: 'article_v2' } },
    articleBlocks: groupNoteImages([...images, paragraph], images), media: [...images, attachment], galleryPositions: {}, feedbackRows: [],
  });
  const output = JSON.stringify(tree);
  assert.match(output, /现场发布会/);
  assert.match(output, /方案资料/);
  assert.match(output, /给业主看的正式方案说明/);
  assert.match(output, /1 \/ 4/);
  assert.match(output, /"data-gallery":"note-gallery-0"[^}]*"data-gallery-item":"note-image-0-1"[^}]*"data-id":"photo-1"/);
  assert.match(output, /"tag":"wx-note-image-gallery","attr":\{[^}]*"id":"projectNoteImageGallery"/);
  assert.match(output, /方案附件\.pdf/);
  assert.doesNotMatch(output, /内部图片说明/);
  for (const image of images) assert.equal(countRenderedMedia(tree, 'wx-image', image.local_path), 1);
  assert.deepEqual(warnings, [], 'the reader package must contain its body templates');
});

test('owner resources show a single attachment row, one Word export and a horizontal original selector', { skip: !available }, () => {
  const file = './pages/projectnoteview/projectnoteview.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const attachments = [{ media_id: 'file-one', kind: 'document', key: 'file-one', title: '美丽乡村促进会简介.docx' }];
  const originalImages = Array.from({ length: 12 }, (_, index) => 'photo-' + (index + 1));
  const data = {
    __profileAccessMounted: true, shareReady: true, originalImages, attachments,
    view: { version: { title: '现场发布会', revision: 1, body_format: 'plain', body: '给业主看的正文' } },
    media: attachments, feedbackRows: [],
  };
  const render = context.$gwx(file);
  const owner = JSON.stringify(render(data));
  const notesEnd = owner.indexOf('给业主看的正文');
  const resourcesStart = owner.indexOf('方案资料');
  assert.ok(notesEnd > -1 && resourcesStart > notesEnd);
  assert.equal(owner.split('美丽乡村促进会简介.docx').length - 1, 1);
  assert.ok(owner.indexOf('美丽乡村促进会简介.docx') > resourcesStart);
  assert.equal(owner.split('exportSharedProjectNoteWord').length - 1, 1);
  assert.match(owner, /导出方案 Word/);
  assert.match(owner, /"tag":"wx-scroll-view","attr":\{[^{}]*"scrollX":true/);
  assert.equal(owner.split('saveOriginalImage').length - 1, 12);
  assert.match(owner, /第12张/);
  assert.doesNotMatch(owner, /下载 Word \/ 原图|保存原图1|reader-downloads/);

  const noImages = JSON.stringify(render({ ...data, originalImages: [] }));
  assert.doesNotMatch(noImages, /保存原图|saveOriginalImage/);
  const preview = JSON.stringify(render({ ...data, canReturnToEditor: true }));
  assert.match(preview, /美丽乡村促进会简介\.docx/);
  assert.doesNotMatch(preview, /导出方案 Word|saveOriginalImage/);
});

test('compiled multi-image preview presents the selected caption and native swiper', { skip: !available }, () => {
  const result = compile('./pages/projectnotes/projectnotes.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  const tree = context.$gwx('./pages/projectnotes/projectnotes.wxml')({
    __profileAccessMounted: true, pageView: 'editor', editorMode: 'preview', selectedProject: { name: '示例项目' }, noteTitle: '庭院方案',
    previewBodyFormat: 'article_v2', galleryPositions: { 'note-gallery-0': 1 }, previewBlocks: [{ kind: 'gallery', key: 'note-gallery-0', frameHeight: 400, hasCaptions: true, items: [
      { media_id: 'image-one', galleryItemKey: 'image-0', local_path: '/tmp/one.png', caption: '第一张的说明' },
      { media_id: 'image-two', galleryItemKey: 'image-1', local_path: '/tmp/two.png', caption: '第二张的说明' },
    ] }],
  });
  const rendered = JSON.stringify(tree);
  assert.match(rendered, /note-gallery-swiper/);
  assert.match(rendered, /第二张的说明/);
  assert.doesNotMatch(rendered, /第一张的说明/);
  assert.match(rendered, /aspectFill/);
  assert.match(rendered, /note-gallery-dot is-current/);
});

test('native project creation asks for the project name in the two note editors', { skip: !available }, () => {
  const file = './pages/projectnotes/projectnotes.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = data => JSON.stringify(context.$gwx(file)({ __profileAccessMounted: true, ...data }));
  const choice = render({ pageView: 'list', noteCreateSheetOpen: true, newProjectNote: true });
  assert.match(choice, /createNoteWithKind/);
  assert.doesNotMatch(choice, /setProjectName/);

  for (const [noteLayout, mediaSection] of [['gallery', 'gallery-strip'], ['video', 'video-card-row']]) {
    const editor = render({ pageView: 'editor', editorMode: 'edit', noteLayout, selectedProject: { project_id: '' },
      newProjectNote: true, noteMedia: [], ownerChoices: [] });
    assert.equal((editor.match(/setProjectName/g) || []).length, 1);
    assert.doesNotMatch(editor, /setNoteTitle|createProjectNoteProject/);
    assert.ok(editor.indexOf(mediaSection) < editor.indexOf('项目名称'));
    assert.ok(editor.indexOf('项目名称') < editor.indexOf('layout-desc-input'));
    assert.match(editor, /保存笔记时一并创建项目/);
    const existing = render({ pageView: 'editor', editorMode: 'edit', noteLayout, selectedProject: { project_id: 'existing' }, noteMedia: [] });
    assert.match(existing, /setNoteTitle/);
    assert.doesNotMatch(existing, /setProjectName/);
  }
});

test('native customer view renders upgraded image and video blocks', { skip: !available }, () => {
  const result = compile('./pages/projectnoteview/projectnoteview.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const blocks = [
    { key: 'paragraph', kind: 'paragraph', text: '旧纯文本升级后的正文' },
    { key: 'image', kind: 'image', media_id: 'old-image', local_path: '/tmp/old-image.png', height: 240 },
    { key: 'video', kind: 'video', media_id: 'old-video', local_path: '/tmp/old-video.mp4', height: 220 },
  ];
  const data = {
    __profileAccessMounted: true, loading: false, shareReady: true, loginRequired: false,
    view: { project: { name: '示例项目' }, share: { share_id: 'share-one' }, version: { version_id: 'version-one', title: '升级方案', revision: 2, body_format: 'article_v2', body: '{"schema":1}' } },
    articleBlocks: blocks,
    media: [
      { media_id: 'old-image', kind: 'image', local_path: '/tmp/old-image.png' },
      { media_id: 'old-video', kind: 'video', local_path: '/tmp/old-video.mp4' },
    ],
    attachments: [],
  };
  const rendered = JSON.stringify(context.$gwx('./pages/projectnoteview/projectnoteview.wxml')(data));
  assert.match(rendered, /旧纯文本升级后的正文/);
  assert.match(rendered, /\/tmp\/old-image\.png/);
  assert.match(rendered, /\/tmp\/old-video\.mp4/);
  assert.ok(rendered.indexOf('/tmp/old-image.png') < rendered.indexOf('/tmp/old-video.mp4'), 'media stays in body-block order');
});

test('native customer view renders comments, the comment bar and the composer for link recipients only', { skip: !available }, () => {
  const result = compile('./pages/projectnoteview/projectnoteview.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = extra => JSON.stringify(context.$gwx('./pages/projectnoteview/projectnoteview.wxml')(Object.assign({
    __profileAccessMounted: true, loading: false, loginRequired: false, error: '', memberMode: false, canReturnToEditor: false, shareReady: true,
    view: { project: { name: '示例项目' }, share: { share_id: 'share-one' }, version: { version_id: 'version-one', title: '升级方案', revision: 2, body_format: 'plain', body: '正文' }, like_count: 3, liked: true },
    articleBlocks: [], media: [], mediaGroups: [], attachments: [], busy: false,
    feedbackRows: [
      { feedback_id: 'f1', text: '二层希望加一个衣帽间', satisfaction_label: '基本满意，需要调整', resolution_reply: '已按衣帽间调整，见第 4 张图。', author_name: '王先生', author_avatar: 'https://public.example/wang.png', author_initial: '王', comment_time: '12-06 20:41' },
      { feedback_id: 'f2', text: '楼梯扶手想换成木色的', satisfaction_label: '', resolution_reply: '', author_name: '微信用户', author_avatar: '', author_initial: '微', comment_time: '12-06 20:52' },
    ],
    satisfactionOptions: [{ value: 'very_satisfied', label: '非常满意' }, { value: 'needs_adjustment', label: '需要调整' }, { value: 'unsatisfied', label: '不太满意' }], satisfaction: 'needs_adjustment',
    feedbackText: '主卧往北缩一点', commentComposerOpen: true, composerKeyboardHeight: 300,
  }, extra)));
  const recipient = render({});
  for (const text of ['评论 2', '王先生', 'https://public.example/wang.png', '12-06 20:41', '基本满意，需要调整', '设计师回复：', '已按衣帽间调整，见第 4 张图。', '微信用户', '主卧往北缩一点', '赞 3', '♥', '写评论', '发送评论', 'composer-pill is-active', 'transform:translateY(-300px)', 'padding-bottom:16rpx']) {
    assert.ok(recipient.includes(text), text);
  }
  const sender = render({ canReturnToEditor: true, commentComposerOpen: false });
  assert.match(sender, /发给客户/);
  for (const text of ['comment-dock', '说点什么', '写评论', '评论 2', 'comment-avatar']) assert.ok(!sender.includes(text), 'sender preview must not contain ' + text);
  assert.doesNotMatch(render({ memberMode: true, shareReady: false, commentComposerOpen: false }), /comment-dock|comment-avatar/);
});

test('native plain PDF preview renders one open action without an unavailable duplicate', { skip: !available }, () => {
  const result = compile('./pages/projectnotes/projectnotes.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const document = { media_id: 'document-one', kind: 'document', local_path: '/tmp/plan.pdf', title: '施工清单.pdf', kind_label: 'PDF' };
  const rendered = JSON.stringify(context.$gwx('./pages/projectnotes/projectnotes.wxml')({
    __profileAccessMounted: true, pageView: 'editor', editorMode: 'preview', selectedProject: { name: '示例项目' },
    previewPresentation: null, previewBodyFormat: 'plain', previewBody: '设计说明见附件', previewBlocks: [], previewMedia: [document],
    previewDocuments: [document], previewMediaGroups: [], galleryPositions: {}, suppressUnavailableAttachments: true,
  }));
  assert.match(rendered, /设计说明见附件/);
  assert.match(rendered, /施工清单\.pdf/);
  assert.equal(rendered.split('施工清单.pdf').length - 1, 1);
  assert.doesNotMatch(rendered, /暂不支持预览/);
});

const richTextMatrix = [
  ['no media', [], [], []],
  ['image', [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }], [], ['/tmp/image-one.png']],
  ['video', [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/video-one.mp4' }], [], ['/tmp/video-one.mp4']],
  ['mixed media', [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' },
    { media_id: 'video-one', kind: 'video', local_path: '/tmp/video-one.mp4' },
  ], [], ['/tmp/image-one.png', '/tmp/video-one.mp4']],
  ['PDF', [{ media_id: 'document-one', kind: 'document', local_path: '/tmp/plan.pdf', title: '施工清单.pdf' }], ['document-one'], []],
  ['image, video and PDF', [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' },
    { media_id: 'video-one', kind: 'video', local_path: '/tmp/video-one.mp4' },
    { media_id: 'document-one', kind: 'document', local_path: '/tmp/plan.pdf', title: '施工清单.pdf' },
  ], ['document-one'], ['/tmp/image-one.png', '/tmp/video-one.mp4']],
];

for (const [name, media, documentIDs, visualPaths] of richTextMatrix) {
  test(`native rich-text ${name} renders with explicit entry capabilities`, { skip: !available }, () => {
    const body = '<p>保留富文本</p>';
    const documents = media.filter(item => documentIDs.includes(item.media_id));
    const groups = groupNoteImages(media, media, { windowWidth: 375, windowHeight: 667 });
    const version = { title: '旧排版方案', revision: 1, body_format: 'rich_text', body };
    for (const page of ['projectnotes', 'projectnoteview', 'projectpackageview']) {
      const result = compile(`./pages/${page}/${page}.wxml`);
      assert.equal(result.status, 0, result.stderr || result.stdout);
      const context = { window: {}, console };
      vm.createContext(context);
      vm.runInContext(result.stdout, context);
      const data = {
        __profileAccessMounted: true, loading: false, loginRequired: false,
        directory: { project: { name: '示例项目' } },
        selectedProject: { name: '示例项目' }, galleryPositions: {}, groups,
      };
      if (page === 'projectnotes') Object.assign(data, {
        pageView: 'editor', editorMode: 'preview', previewPresentation: null,
        previewBodyFormat: 'rich_text', previewBody: body, previewBlocks: [],
        previewMedia: media, previewDocuments: documents, previewMediaGroups: groups,
        suppressUnavailableAttachments: true,
      });
      if (page === 'projectnoteview') Object.assign(data, {
        view: { project: { name: '示例项目' }, version },
        media, mediaGroups: groups, attachments: documents,
      });
      if (page === 'projectpackageview') Object.assign(data, {
        pageView: 'version', versionView: { version }, media, mediaGroups: groups,
        allowAttachments: false, handleVideoErrors: true,
      });
      const tree = context.$gwx(`./pages/${page}/${page}.wxml`)(data);
      const rendered = JSON.stringify(tree);
      assert.match(rendered, /保留富文本/, page);
      assert.doesNotMatch(rendered, /note-gallery-swiper|presentation-gallery|presentation-video/, page);
      for (const visualPath of visualPaths) {
        assert.match(rendered, new RegExp(visualPath.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')), page);
        const tag = visualPath.endsWith('.mp4') ? 'wx-video' : 'wx-image';
        assert.equal(countRenderedMedia(tree, tag, visualPath), 1, page);
      }
      if (documents.length) {
        assert.equal(rendered.split('施工清单.pdf').length - 1, 1, page);
        if (page === 'projectnotes') {
          assert.match(rendered, /bindtap":"openNoteDocument/, page);
          assert.doesNotMatch(rendered, /bindtap":"openAttachment/, page);
          assert.doesNotMatch(rendered, /暂不支持预览/, page);
        } else if (page === 'projectnoteview') {
          assert.match(rendered, /bindtap":"openAttachment/, page);
          assert.doesNotMatch(rendered, /bindtap":"openNoteDocument/, page);
          assert.doesNotMatch(rendered, /暂不支持预览/, page);
        } else {
          assert.doesNotMatch(rendered, /bindtap":"(?:openAttachment|openNoteDocument)/, page);
          assert.match(rendered, /暂不支持预览/, page);
        }
      } else {
        assert.doesNotMatch(rendered, /暂不支持预览/, page);
      }
    }
  });
}

test('project note menu renders independently in edit and preview states', { skip: !available }, () => {
  const result = compile('./pages/projectnotes/projectnotes.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = data => JSON.stringify(context.$gwx('./pages/projectnotes/projectnotes.wxml')(data));
  const menu = [{ key: 'share', label: '分享给好友' }, { key: 'copy', label: '创建副本' }, { key: 'delete', label: '删除笔记' }];
  const edit = render({
    __profileAccessMounted: true, pageView: 'editor', editorMode: 'edit', selectedProject: { name: '示例项目' },
    activeShare: { share_token: 'render-token' },
    note: { revision: 1 }, noteTitle: '庭院方案', noteBody: '正文', noteMenuOpen: true, noteMenu: menu,
  });
  assert.match(edit, /庭院方案/);
  assert.match(edit, /创建副本/);
  assert.match(edit, /data-kind":"note-send/);
  assert.match(edit, /data-token":"render-token/);
  assert.doesNotMatch(edit, /客户阅读效果/);

  const preview = render({
    __profileAccessMounted: true, pageView: 'editor', editorMode: 'preview', selectedProject: { name: '示例项目' },
    noteTitle: '庭院方案', previewBody: '完整发布文案', previewBodyFormat: 'plain', previewMedia: [],
    activeShare: { share_token: 'render-token' },
    noteMenuOpen: true, noteMenu: [{ key: 'share', label: '分享给好友' }, { key: 'copy', label: '创建副本' }],
  });
  assert.match(preview, /客户阅读效果/);
  assert.match(preview, /完整发布文案/);
  assert.match(preview, /创建副本/);
  assert.match(preview, /data-kind":"note-send/);
  assert.match(preview, /data-token":"render-token/);
  assert.doesNotMatch(preview, /记录方案要点/);
});
test('native WXML compiler reproduces the escaped-operator runtime error', { skip: !available }, () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'phase3-wxml-'));
  try {
    const file = path.join(directory, 'conditional.wxml');
    fs.writeFileSync(file, '<view wx:if="{{ready &amp;&amp; enabled}}">内容</view>');
    assert.notEqual(compile(file).status, 0);
    fs.writeFileSync(file, '<view wx:if="{{ready && enabled}}">内容</view>');
    assert.equal(compile(file).status, 0);
  } finally { fs.rmSync(directory, { recursive: true, force: true }); }
});

for (const page of ['my', 'chat', 'contentworkbench', 'contentedit', 'contentreader', 'contentwriting', 'documentpreview', 'nativereferences', 'sharevisits', 'visitdetail', 'messagecenter', 'projectnotes', 'projectnoteview', 'projectcollections', 'collectionreader', 'projectpackage', 'projectpackageview', 'projectinvite']) {
  test('native WXML compiler accepts ' + page, { skip: !available }, () => {
    const result = compile(`./pages/${page}/${page}.wxml`);
    assert.equal(result.status, 0, result.stderr || result.stdout);
  });
}

test('content workbench keeps filters mounted while only the authorized list reloads', { skip: !available }, () => {
  const result = compile('./pages/contentworkbench/contentworkbench.wxml');
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const tree = context.$gwx('./pages/contentworkbench/contentworkbench.wxml')({
    __profileAccessMounted: true, authorization: { allowed: true }, authorizationLoading: false, view: 'studio', loginRequired: false, denied: false, disabled: false,
    loading: true, loadingMore: false, error: '', context: { owner_choices: [
      { owner_id: 'company', display_name: '公司空间' }, { owner_id: 'personal', display_name: '个人空间' },
    ], stones_balance: -1, month_generations: -1 },
    activeProjects: [], hasShareVisitAccess: true, ownerFilter: 'personal', keyword: '庭院',
    categories: [{ key: 'all', label: '全部' }], category: 'all', searchTerm: '', next_cursor: '',
    visibleItems: [{ content_id: 'old-owner-row', title: '旧归属内容', kind: 'article', kind_label: '图文', status: 'draft' }],
  });
  const rendered = JSON.stringify(tree);
  assert.match(rendered, /owner-tabs/);
  assert.match(rendered, /search-row/);
  assert.match(rendered, /content-list-loading/);
  assert.doesNotMatch(rendered, /旧归属内容/);
  assert.doesNotMatch(rendered, /暂无内容|未找到相关内容|暂无这类内容/);
});

for (const kind of ['gallery', 'video', 'article']) {
 test('compiled editor preview and reader share ' + kind + ' content', {skip: !available}, () => {
  const {buildContentPresentation} = require('../miniprogram/utils/content-presentation');
  const blocks = kind === 'article' ? [{kind:'heading',text:'空间布局',level:2},{kind:'quote',text:'保留庭院'},{kind:'paragraph',text:'完整发布文案'}] : [{kind:'paragraph',text:'完整发布文案'}, {kind:kind === 'gallery' ? 'image' : 'video',media_id:'media-one'}];
  if(kind === 'gallery') blocks.push({kind:'image',media_id:'media-two'});
  const content = {title:'原生排版验证',body_format:'article_v2',body:JSON.stringify({schema:1,presentation:kind,blocks}),cover:{media_id:'media-one'}};
  const media = ['media-one','media-two'].map(media_id=>({media_id,kind:kind === 'video' ? 'video':'image',url:'/tmp/'+media_id,reader_url:media_id==='media-one'?'/tmp/'+media_id:'',width:1600,height:900}));
  const presentationView = buildContentPresentation(content,media,{windowWidth:390,windowHeight:844});
  for(const page of ['contentedit','contentreader']) {
   const result = compile(`./pages/${page}/${page}.wxml`);
   assert.equal(result.status,0,result.stderr);
   const context={window:{},console};vm.createContext(context);vm.runInContext(result.stdout,context);
   const data={__profileAccessMounted:true,loading:false,preview:{},contentReady:true,presentationView,mediaErrors:{},presentationMediaErrors:{},content,context:{owner_choices:[]}};
   const rendered=JSON.stringify(context.$gwx(`./pages/${page}/${page}.wxml`)(data));
   assert.ok(rendered.includes('原生排版验证'),page);
   assert.equal(rendered.split('完整发布文案').length-1,1,page+' body once');
   if(kind === 'gallery') {
    assert.match(rendered,/presentation-gallery/);
    assert.match(rendered,/media-one/);
    if(page==='contentreader')assert.doesNotMatch(rendered,/media-two/);
    else assert.match(rendered,/media-two/);
   }
   if(kind === 'video') {assert.match(rendered,/presentation-video/);assert.match(rendered,/player-key/);}
   if(kind === 'article') {assert.match(rendered,/空间布局/);assert.match(rendered,/保留庭院/);}
  }
 });
}

test('article management stays at the top and gallery exposes tags without a note settings module', { skip: !available }, () => {
  const result = compile('./pages/contentedit/contentedit.wxml');
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  const render = context.$gwx('./pages/contentedit/contentedit.wxml');
  const data = { __profileAccessMounted: true, loading: false, id: 'fixture-draft', status: 'draft', version: 0, moreExpanded: true, presentation: 'article', context: { owner_choices: [] }, imageBlocks: [], videoBlocks: [], media: [] };
  const expanded = JSON.stringify(render(data));
  assert.match(expanded, /editor-more/);
  assert.ok(expanded.indexOf('more-menu') < expanded.indexOf('form-panel'), '文章管理操作在长正文之前');
  assert.match(expanded, /删除草稿/);
  assert.doesNotMatch(JSON.stringify(render({ ...data, moreExpanded: false })), /删除草稿/);
  for (const patch of [{ preview: {} }, { deleted: true }, { documentReadOnly: true }, { legacyReadOnly: true }]) {
    const hidden = JSON.stringify(render({ ...data, ...patch }));
    assert.doesNotMatch(hidden, /editor-more|more-menu/);
  }

  const gallery = { ...data, presentation: 'gallery' };
  const folded = JSON.stringify(render(gallery));
  assert.doesNotMatch(folded, /笔记设置/);
  assert.match(folded, /gallery-tags-field[\s\S]*添加标签/);
  assert.match(folded, /gallery-note-actions[\s\S]*删除草稿/);
  const published = JSON.stringify(render({ ...gallery, status: 'published', version: 2 }));
  assert.match(published, /分享已发布笔记[\s\S]*撤回发布/);
  assert.doesNotMatch(published, /删除草稿/);
});

test('workbench filter icon reveals three sort choices with one active selection', { skip: !available }, () => {
  const file = './pages/contentworkbench/contentworkbench.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  const render = context.$gwx(file);
  const data = {
    __profileAccessMounted: true, view: 'studio', category: 'all', sort: 'page_views',
    context: { owner_choices: [] }, visibleItems: [],
    sortOptions: [
      { key: 'created_at', label: '创建时间' },
      { key: 'page_views', label: '查看次数' },
      { key: 'collection', label: '按合集' },
    ],
  };
  const nodes = node => node && typeof node === 'object' ? [node, ...(node.children || []).flatMap(nodes)] : [];
  const collapsed = nodes(render({ ...data, moreFiltersOpen: false }));
  const trigger = collapsed.find(node => node.attr?.bindtap === 'toggleMoreFilters');
  assert.equal(trigger.attr.ariaExpanded, false);
  assert.match(trigger.attr.class, /active/);
  assert.equal(collapsed.some(node => node.attr?.bindtap === 'selectSort'), false);

  const expanded = nodes(render({ ...data, moreFiltersOpen: true }));
  const options = expanded.filter(node => node.attr?.bindtap === 'selectSort');
  assert.deepEqual(Array.from(options, node => [node.attr['data-key'], node.attr.ariaPressed]), [
    ['created_at', false], ['page_views', true], ['collection', false],
  ]);
  assert.equal(expanded.some(node => node.attr?.catchtap === 'closeMoreFilters'), true);
});

test('video editor renders an in-place title and a single add card in both media states', { skip: !available }, () => {
  const file = './pages/contentedit/contentedit.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  const render = context.$gwx(file);
  const title = '双拼乡墅和归乡建房方案'.repeat(5);
  const nodes = node => node && typeof node === 'object' ? [node, ...(node.children || []).flatMap(nodes)] : [];
  for (const hasVideo of [false, true]) {
    const tree = render({
      __profileAccessMounted: true, loading: false, presentation: 'video', title, rights: 'authorized',
      context: { owner_choices: [] }, settingsExpanded: true, media: [],
      videoBlocks: hasVideo ? [{ media_id: 'video-one', asset: { local_path: '/tmp/video.mp4' } }] : [],
    });
    const page = nodes(tree);
    const field = page.find(node => node.tag === 'wx-textarea' && node.attr?.['data-field'] === 'title');
    assert.equal(field.attr.value, title);
    assert.equal(field.attr.autoHeight, true);
    assert.equal(field.attr.bindinput, 'setField');
    const cards = page.filter(node => node.attr?.bindtap === 'chooseVideoSource');
    assert.equal(cards.length, 1);
    assert.equal(cards[0].attr.ariaLabel, hasVideo ? '更换视频' : '添加视频');
    assert.equal(page.some(node => node.attr?.bindtap === 'openEditorVideo'), hasVideo);
    const markup = JSON.stringify(tree);
    assert.doesNotMatch(markup, /版权来源|自有素材|已获授权|视频短注释|来源说明|原文链接/);
    assert.match(markup, /标签/);
  }
  const gallery = JSON.stringify(render({ __profileAccessMounted: true, presentation: 'gallery', settingsExpanded: true, context: { owner_choices: [] } }));
  assert.match(gallery, /标签/);
  assert.doesNotMatch(gallery, /笔记设置|来源说明|原文链接/);
  const article = JSON.stringify(render({ __profileAccessMounted: true, presentation: 'article', settingsExpanded: true, context: { owner_choices: [] } }));
  assert.match(article, /来源说明[\s\S]*原文链接/);
});

test('gallery renders one plus-only add tile after the thumbnails and uses it in the empty state', { skip: !available }, () => {
  const file = './pages/contentedit/contentedit.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  const render = context.$gwx(file);
  const nodes = node => node && typeof node === 'object' ? [node, ...(node.children || []).flatMap(nodes)] : [];
  const images = [{ media_id: 'front' }, { media_id: 'back' }];
  for (const imageBlocks of [[], images]) {
    const tree = render({ __profileAccessMounted: true, presentation: 'gallery', context: { owner_choices: [] }, imageBlocks, galleryDragFrom: -1 });
    const row = nodes(tree).find(node => node.attr?.class === 'gallery-thumb-row');
    const tiles = Array.from(row.children);
    assert.equal(tiles.length, imageBlocks.length + 1);
    for (const tile of tiles.slice(0, -1)) {
      assert.ok(nodes(tile).some(node => node.attr?.bindlongpress === 'beginGalleryDrag'));
    }
    const add = tiles.at(-1);
    assert.equal(add.attr.class, 'gallery-add-tile');
    assert.equal(add.attr.bindtap, 'chooseMedia');
    assert.equal(add.attr.ariaLabel, '添加图片');
    assert.deepEqual(Array.from(add.children[0].children), ['+']);
  }
  const moving = render({
    __profileAccessMounted: true, presentation: 'gallery', context: { owner_choices: [] }, imageBlocks: images,
    cover_media_id: 'front', galleryDragFrom: 0, galleryDragOffset: 74, galleryShifts: [0, -90],
  });
  const [dragged, shifted, add] = nodes(moving).find(node => node.attr?.class === 'gallery-thumb-row').children;
  assert.match(dragged.attr.class, /is-cover gallery-dragging/);
  assert.equal(dragged.attr.style, 'transform: translateX(74px);');
  assert.match(shifted.attr.class, /gallery-reordering/);
  assert.equal(shifted.attr.style, 'transform: translateX(-90px);');
  assert.ok(nodes(dragged).some(node => node.attr?.bindlongpress === 'beginGalleryDrag'));
  assert.equal(add.attr.disabled, true);
});

test('an outdated forwarding status does not expose original-file sharing in the workbench', { skip: !available }, () => {
  const file = './pages/contentworkbench/contentworkbench.wxml';
  const result = compile(file);
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = context.$gwx(file);
  const data = { __profileAccessMounted: true, view: 'studio', loading: false };
  assert.doesNotMatch(JSON.stringify(render({ ...data, forwardStatus: '正在下载原文件 47%' })), /document-forward-progress|正在下载原文件|转发原文件/);
});

test('public collection renders distinct withdrawn and filtered states with curator credit', { skip: !available }, () => {
  const file = './pages/collectionreader/collectionreader.wxml';
  const compiled = compile(file);
  assert.equal(compiled.status, 0);
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(compiled.stdout, ctx);
  const render = availableCount => JSON.stringify(ctx.$gwx(file)({
    __profileAccessMounted: true, collection: { title: '屋面交底', curator_name: '庭院设计师' },
    loading: false, matchingCount: 0, availableCount, typeFilter: 'video',
  }));
  assert.match(render(0), /暂无可浏览的作品/);
  assert.doesNotMatch(render(0), /查看全部作品/);
  assert.match(render(1), /查看全部作品/);
  assert.match(render(1), /庭院设计师/);
});
