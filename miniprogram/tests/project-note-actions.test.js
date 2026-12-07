'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function loadPicker(nativeOverrides = {}) {
  const native = Object.assign({
    showActionSheet: options => options.success({ tapIndex: Number(nativeOverrides.__choice || 0) }),
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/photo.jpg', fileType: 'image', size: 10 }] }),
    chooseMessageFile: options => options.success({ tempFiles: [{ path: '/tmp/wxfile://received', name: '方案.pdf', type: 'file', size: 20 }] }),
  }, nativeOverrides);
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-note-upload-picker.js'), 'utf8'), {
    module, exports: module.exports, native, Promise, String, Number, Object, Array, Date,
  });
  return { native, picker: module.exports };
}

test('project upload picker keeps native media and filters chat records by entry type', async () => {
  const native = { chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/photo.jpg', fileType: 'image', size: 10 }] }) };
  const calls = [];
  const pending = new Promise(resolve => {
    require(path.join(root, 'utils/project-note-upload-picker.js')).pickProjectNoteUpload(
      native,
      0,
      () => true,
      files => calls.push(['files', files]),
      error => { calls.push(['finish', error || '']); resolve(); },
    );
  });
  await pending;
  assert.deepEqual(calls, [['files', [{ tempFilePath: '/tmp/photo.jpg', fileType: 'image', name: 'photo.jpg', entry: 'album', size: 10, thumbTempFilePath: '' }]], ['finish', '']]);
});

test('chat record entries pass the selected media kind and extension allowlist', async () => {
  const observed = [];
  const actions = [];
  for (const [choice, method, expected] of [
    [0, 'chooseMedia', { mediaType: ['image', 'video'], sourceType: ['album', 'camera'] }],
    [2, 'chooseMessageFile', { type: 'image', extension: ['jpg', 'jpeg', 'png', 'webp', 'gif'] }],
    [3, 'chooseMessageFile', { type: 'video', extension: ['mp4'] }],
    [4, 'chooseMessageFile', { type: 'file', extension: ['pdf', 'docx', 'pptx'] }],
  ]) {
    const { native, picker } = loadPicker({ showActionSheet: options => actions.push(options.itemList) });
    const original = native[method];
    native[method] = options => {
      observed.push([method, options]);
      original(options);
    };
    const uploaded = [];
    const pending = picker.pickProjectNoteUpload(native, choice, () => true, files => uploaded.push(...files), error => {
      if (error) throw error;
    });
    await pending;
    const options = observed.at(-1)[1];
    for (const key of Object.keys(expected)) assert.deepEqual(JSON.parse(JSON.stringify(options[key])), expected[key]);
    if (method === 'chooseMessageFile') assert.equal(options.count, 9);
  }
  assert.equal(actions.length, 0, '四项上传入口已在外层完成选择，不应出现二级动作面板');
});

test('the album chooser can be limited to one media kind for a note layout', async () => {
  const seen = [];
  const { native, picker } = loadPicker({
    chooseMedia: options => { seen.push(options.mediaType); options.success({ tempFiles: [{ tempFilePath: '/tmp/photo.jpg', fileType: 'image', size: 10 }] }); },
  });
  await picker.pickProjectNoteUpload(native, 0, () => true, () => {}, () => {}, ['image']);
  assert.deepEqual(JSON.parse(JSON.stringify(seen)), [['image']]);
});

test('native chat file callback keeps type file and the safe basename', async () => {
  const uploaded = [];
  const { native, picker } = loadPicker({
    chooseMessageFile: options => options.success({
      tempFiles: [{ path: '/tmp/wxfile://no-suffix', type: 'file', name: '../聊天记录/方案.pdf', size: 30 }],
    }),
  });
  await picker.pickProjectNoteUpload(native, 4, () => true, files => uploaded.push(...files), error => {
    if (error) throw error;
  });
  assert.deepEqual(JSON.parse(JSON.stringify(uploaded)), [{
    tempFilePath: '/tmp/wxfile://no-suffix', fileType: 'file', name: '方案.pdf', entry: 'file',
    size: 30, thumbTempFilePath: '',
  }]);
});

test('project note menu follows graphic notes and exposes permission states', () => {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-note-actions.js'), 'utf8'), {
    module, exports: module.exports, Object, String, Boolean, Array,
  });
  const state = {
    selectedProject: { project_id: 'project-one', owner_id: 'owner-a' }, owners: ['owner-a'], workbenchCanManage: true,
    note: { note_id: 'note-one' }, activeShare: { share_token: 'token-one' }, frozenVersion: { version_id: 'version-one' },
    noteBody: '方案说明', noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image' }],
  };
  const menu = module.exports.buildProjectNoteMenu(state);
  assert.deepEqual(JSON.parse(JSON.stringify(menu.map(item => item.key))), [
    'share', 'edit', 'copy', 'text', 'images', 'word', 'link', 'delete',
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(menu.map(item => item.label))), [
    '分享给好友', '编辑笔记', '创建副本', '复制文案', '保存图片', '导出 Word', '复制链接', '删除笔记',
  ]);
  assert.equal(menu.find(item => item.key === 'copy').disabled, false);
  assert.equal(menu.find(item => item.key === 'delete').danger, true);
  assert.equal(menu.find(item => item.key === 'share').disabled, true);
  assert.equal(menu.find(item => item.key === 'link').disabled, true);

  assert.deepEqual(JSON.parse(JSON.stringify(module.exports.buildProjectNoteMenu({ ...state, workbenchCanManage: false }).map(item => item.key))), [
    'share', 'text', 'images', 'link',
  ]);
  const sendable = module.exports.buildProjectNoteMenu({ ...state, noteSendReady: true });
  assert.equal(sendable.find(item => item.key === 'share').disabled, false);
  assert.equal(sendable.find(item => item.key === 'link').disabled, false);
  const noExtras = module.exports.buildProjectNoteMenu({ ...state, noteMedia: [], noteBody: '', activeShare: null, frozenVersion: null });
  for (const key of ['collection', 'poster', 'settings', 'images', 'text', 'share', 'link', 'word']) {
    assert.ok(!noExtras.some(item => item.key === key), key);
  }
});

test('note copy text parses only declared structured bodies', () => {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-note-actions.js'), 'utf8'), {
    module, exports: module.exports, Object, String, Boolean, Array, JSON,
  });
  assert.equal(module.exports.noteReadableText('报价', '[120, 240]', 'plain'), '报价\n\n[120, 240]');
  assert.equal(module.exports.noteReadableText('方案', '{"schema":1,"blocks":[{"text":"外墙"}]}', 'article_v2'), '方案\n\n外墙');
  assert.equal(module.exports.noteReadableText('方案', '[broken', 'article_v2'), '方案\n\n[broken');
});

test('long safe names preserve their extension in both upload paths', async () => {
  const { picker } = loadPicker();
  const longName = 'A'.repeat(209) + '.pdf';
  const normalizedName = picker.safeChatName(longName);
  assert.equal(normalizedName, 'A'.repeat(196) + '.pdf');
  assert.equal(Buffer.byteLength(normalizedName, 'utf8'), 200);

  const mixedName = '外墙A'.repeat(70) + '.docx';
  const mixedSafeName = picker.safeChatName(mixedName);
  assert.ok(mixedSafeName.endsWith('.docx'));
  assert.ok(Buffer.byteLength(mixedSafeName, 'utf8') <= 200);
  assert.equal(Buffer.from(mixedSafeName, 'utf8').toString('utf8'), mixedSafeName);

  const upload = async (choose, tapIndex) => {
    const uploads = [];
    const native = { chooseMessageFile: options => options.success({
      tempFiles: [{ path: '/tmp/wxfile://no-suffix', type: 'file', name: longName, size: 30 }],
    }) };
    const page = pageHarness({
      uploadProjectNoteMedia: async (_projectID, filePath, originalName) => {
        uploads.push([filePath, originalName]);
        return { media_id: 'doc-long', kind: 'document', mime: 'application/pdf', title: originalName };
      },
    }, Object.assign({ chooseMessageFile: options => {
      native.chooseMessageFile(options);
    } }, tapIndex !== undefined ? { showActionSheet: options => options.success({ tapIndex }) } : {}));
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
    await choose(page);
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(uploads, [['/tmp/wxfile://no-suffix', normalizedName]]);
    assert.equal(page.data.noteMedia[0].title, normalizedName);
  };
  await upload(page => page.chooseNoteDocument());
  await upload(page => page.chooseNoteMedia(), 3);
});

test('note copy follows the unsaved draft format in paired plain cases', async () => {
  const copied = [];
  const page = pageHarness({}, { setClipboardData: options => copied.push(options.data) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    note: { note_id: 'note-one', revision: 3, body: '[120, 240]', body_format: 'plain' },
    noteTitle: '报价', noteBody: '[120, 240]', noteBlocks: [{ kind: 'paragraph', text: '[120, 240]' }],
  });
  page.copyProjectNoteText();
  assert.deepEqual(copied, ['报价\n\n[120, 240]']);

  page.setNoteBlocks([{ kind: 'heading', level: 2, text: '庭院方案' }, { kind: 'paragraph', text: '主花园保留海棠' }]);
  page.copyProjectNoteText();
  assert.equal(page.data.note.body_format, 'plain');
  assert.equal(page.data.noteStructuredEdited, true);
  assert.deepEqual(copied, ['报价\n\n[120, 240]', '报价\n\n庭院方案\n\n主花园保留海棠']);
});

test('video uploads accept only MP4 in dedicated and composite entry paths', async () => {
  const picker = require(path.join(root, 'utils/project-note-upload-picker.js'));
  const uploadName = [];
  const pageFor = (wxOverrides = {}) => pageHarness({
    uploadProjectNoteMedia: async (_projectID, filePath, originalName) => {
      uploadName.push(originalName);
      return { media_id: 'video-one', kind: 'video', mime: 'video/mp4', title: originalName };
    },
  }, wxOverrides);

  const rejectedPage = pageFor();
  rejectedPage._visible = true; rejectedPage._token = 'session-token'; rejectedPage._epoch = 1;
  rejectedPage.setData({ selectedProject: { project_id: 'project-one' } });
  const source = { tempFilePath: '/tmp/wxfile://no-suffix', fileType: 'video', entry: 'video', name: '../聊天记录/施工现场.mov', size: 1024 };
  await rejectedPage.uploadNoteMedia([source]);
  assert.deepEqual(uploadName, []);
  assert.equal(rejectedPage.data.error, '视频仅支持 MP4，MOV 及其他格式请先转换。');

  for (const file of [
    { tempFilePath: '/tmp/album-video.mov', fileType: 'video', entry: 'album', size: 1024 },
  ]) {
    const rejected = pageFor();
    rejected._visible = true; rejected._token = 'session-token'; rejected._epoch = 1;
    rejected.setData({ selectedProject: { project_id: 'project-one' } });
    await rejected.uploadNoteMedia([file]);
    assert.equal(uploadName.length, 0);
    assert.equal(rejected.data.error, '视频仅支持 MP4，MOV 及其他格式请先转换。');
  }

  for (const throughComposite of [false, true]) {
    const sheets = [];
    const native = {
      showActionSheet: options => {
        sheets.push(options.itemList);
        options.success({ tapIndex: 2 });
      },
      chooseMessageFile: options => options.success({
        tempFiles: [{ path: '/tmp/wxfile://no-suffix', type: 'video', name: '../聊天记录/施工现场.mp4', size: 1024 }],
      }),
    };
    const acceptedPage = throughComposite ? pageFor(native) : pageFor();
    acceptedPage._visible = true; acceptedPage._token = 'session-token'; acceptedPage._epoch = 1;
    acceptedPage.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
    if (!throughComposite) {
      await picker.pickProjectNoteUpload(native, 3, () => true, files => acceptedPage.uploadNoteMedia(files), error => {
        if (error) throw error;
      });
      await new Promise(resolve => setImmediate(resolve));
    } else {
      await acceptedPage.chooseNoteMedia();
      await new Promise(resolve => setImmediate(resolve));
    }
    assert.deepEqual(uploadName, ['施工现场.mp4']);
    assert.equal(acceptedPage.data.noteMedia[0].mime, 'video/mp4');
    if (throughComposite) assert.equal(JSON.stringify(sheets), JSON.stringify([['拍摄或相册', '微信聊天图片', '微信聊天视频（MP4）', '微信聊天文件']]));
    uploadName.length = 0;
  }
});

test('chat callbacks are judged by entry, returned type and safe basename', async () => {
  const accepted = [
    { entry: 'image', fileType: 'image', name: '../现场 图.png', tempFilePath: '/tmp/no-ext', size: 1, expected: 'image' },
    { entry: 'video', fileType: 'video', name: '../../施工.mp4', tempFilePath: '/tmp/no-ext', size: 1, expected: 'video' },
    { entry: 'file', fileType: 'file', name: '../方案.pdf', tempFilePath: '/tmp/no-suffix', size: 1, expected: 'document' },
  ];
  for (const file of accepted) {
    const page = pageHarness({ uploadProjectNoteMedia: async () => ({ media_id: 'media-ok', kind: file.expected, mime: 'application/pdf' }) });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ selectedProject: { project_id: 'project-one' } });
    await page.uploadNoteMedia([file]);
    assert.equal(page.data.noteMedia.length, 1);
    assert.equal(page.data.noteMedia[0].kind, file.expected);
  }

  const rejected = [
    { entry: 'file', fileType: 'exe', name: '伪装.pdf', tempFilePath: '/tmp/wxfile' },
    { entry: 'image', fileType: 'video', name: '伪装.png', tempFilePath: '/tmp/no-ext' },
    { entry: 'video', fileType: 'image', name: '伪装.mp4', tempFilePath: '/tmp/no-ext' },
    { entry: 'image', fileType: 'image', name: '伪装.exe', tempFilePath: '/tmp/no-ext' },
    { entry: 'video', fileType: 'video', name: '伪装.gif', tempFilePath: '/tmp/no-ext' },
  ];
  for (const file of rejected) {
    const uploads = [];
    const page = pageHarness({ uploadProjectNoteMedia: async () => { uploads.push(1); return {}; } });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ selectedProject: { project_id: 'project-one' } });
    await page.uploadNoteMedia([file]);
    assert.equal(uploads.length, 0);
    assert.match(page.data.error, /请选择|仅支持/);
  }
});

function pageHarness(apiOverrides = {}, wxOverrides = {}) {
  let definition;
  const wx = Object.assign({
    getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: 101 } : '',
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 667 }),
    showToast() {}, showModal() {}, showActionSheet() {}, setClipboardData() {},
    saveImageToPhotosAlbum() {}, openDocument() {}, hideShareMenu() {}, showShareMenu() {},
    navigateTo() {}, navigateBack() {}, previewImage() {}, createVideoContext: () => ({ pause() {} }),
  }, wxOverrides);
  const context = {
    Page(value) { definition = value; }, wx,
    require(id) {
      if (id === '../../utils/phase3-api') return apiOverrides;
      if (id === '../../utils/article-editor') return require(path.join(root, 'utils/article-editor.js'));
      if (id === '../../utils/article-document') return require(path.join(root, 'utils/article-document.js'));
      if (id === '../../utils/content-presentation') return require(path.join(root, 'utils/content-presentation.js'));
      if (id === '../../utils/project-note-media') return require(path.join(root, 'utils/project-note-media.js'));
      if (id === '../../utils/project-note-actions') return require(path.join(root, 'utils/project-note-actions.js'));
      if (id === '../../utils/project-note-upload-picker') return require(path.join(root, 'utils/project-note-upload-picker.js'));
      if (id === '../../utils/project-note-layout') return require(path.join(root, 'utils/project-note-layout.js'));
      if (id === '../../utils/gallery-strip') return require(path.join(root, 'utils/gallery-strip.js'));
      if (id === '../../utils/shareImage') return require(path.join(root, 'utils/shareImage.js'));
      if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
      if (id === '../../utils/writing-policy') return require(path.join(root, 'utils/writing-policy.js'));
      if (id === './projectnotes-core') {
        vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), context);
        return {};
      }
      throw new Error(`unexpected require ${id}`);
    },
    console, Promise, JSON, Error, Object, String, Number, Boolean, Date, Map, Set, encodeURIComponent, decodeURIComponent, setTimeout, clearTimeout,
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.js'), 'utf8'), context);
  return Object.assign({
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values, done) { Object.assign(this.data, values); if (done) done(); },
  }, definition);
}

test('project note copy reuses the private project copy API and drops share state', async () => {
  const calls = [];
  const page = pageHarness({
    copyProjectNote: async (id, revision) => {
      calls.push([id, revision]);
      return { note_id: 'note-copy', revision: 1, title: '原方案', body: '正文', body_format: 'plain', media_ids: ['media-one'], cover_media_id: 'media-one' };
    },
    getProjectNoteProject: async () => ({
      project: { project_id: 'project-one' },
      notes: [{ note_id: 'note-copy', revision: 1, title: '原方案', body: '正文', body_format: 'plain', media_ids: ['media-one'], cover_media_id: 'media-one' }],
      versions: [], shares: [],
    }),
  }, { showModal: options => options.success({ confirm: true }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({
    project: { project_id: 'project-one', owner_id: 'owner-a' },
    notes: [{ note_id: 'note-one', revision: 3, title: '原方案', body: '正文', body_format: 'plain', media_ids: ['media-one'], cover_media_id: 'media-one' }],
    versions: [], shares: [{ share_id: 'old', version_id: 'old-version', share_token: 'old-token' }],
    active_share: { share_id: 'old', version_id: 'old-version', share_token: 'old-token' },
  }, '', null, null, 'editor');
  page.setData({ workbenchCanManage: true, owners: ['owner-a'] });
  page.openNoteMore();
  await page.selectProjectNoteMenu({ currentTarget: { dataset: { key: 'copy' } } });
  assert.deepEqual(calls, [['note-one', 3]]);
  assert.equal(page.data.note.note_id, 'note-copy');
  assert.equal(page.data.activeShare, null);
});

test('chat file entry feeds the existing upload queue and accepts a safe document', async () => {
  const uploads = [];
  const page = pageHarness({
    uploadProjectNoteMedia: async (projectID, filePath) => {
      uploads.push([projectID, filePath]);
      return { media_id: 'doc-one', kind: 'document', mime: 'application/pdf', title: '方案.pdf' };
    },
  }, {
    showActionSheet: options => options.success({ tapIndex: 3 }),
    chooseMessageFile: options => options.success({
      tempFiles: [{ tempFilePath: '/tmp/received', name: '方案.pdf', fileType: 'file', size: 1024 }],
    }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
  await page.chooseNoteMedia();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(uploads, [['project-one', '/tmp/received']]);
  assert.equal(page.data.noteMedia[0].media_id, 'doc-one');
  assert.equal(page.data.noteMedia[0].kind, 'document');
});

test('a failed chat document retry keeps its validated entry type and original name', async () => {
  const calls = [];
  const page = pageHarness({
    uploadProjectNoteMedia: async (_projectID, filePath, originalName) => {
      calls.push([filePath, originalName]);
      if (calls.length === 1) throw Object.assign(new Error('网络异常：timeout'), { networkError: true, errMsg: 'uploadFile:fail timeout' });
      return { media_id: 'doc-one', kind: 'document', mime: 'application/pdf', title: '方案.pdf' };
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/no-suffix', fileType: 'file', entry: 'file', name: '方案.pdf', size: 1024 }]);
  assert.deepEqual(calls, [['/tmp/no-suffix', '方案.pdf']]);
  assert.equal(page.data.mediaUploadFailures[0].entry, 'file');

  await page.retryNoteMediaFailures();
  assert.deepEqual(calls, [['/tmp/no-suffix', '方案.pdf'], ['/tmp/no-suffix', '方案.pdf']]);
  assert.equal(page.data.noteMedia[0].media_id, 'doc-one');
  assert.equal(page.data.noteMedia[0].kind, 'document');
  assert.equal(page.data.mediaUploadFailures.length, 0);
});

test('chat document precheck rejects unsupported or oversized files before upload', async () => {
  const uploads = [];
  const page = pageHarness({
    uploadProjectNoteMedia: async () => { uploads.push('upload'); return {}; },
  }, {
    showActionSheet: options => options.success({ tapIndex: 3 }),
    chooseMessageFile: options => options.success({
      tempFiles: [{ tempFilePath: '/tmp/received.exe', name: '程序.exe', fileType: 'exe', size: 1024 }],
    }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' } });
  await page.chooseNoteMedia();
  assert.equal(uploads.length, 0);
  assert.match(page.data.error, /请选择|仅支持/);
});

test('cancelled source and chat pickers release the media picker lock', async () => {
  const actions = [];
  const pickers = [];
  const page = pageHarness({}, {
    showActionSheet: options => actions.push(options),
    chooseMedia: options => pickers.push(options),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' } });
  page.chooseNoteMedia();
  actions[0].fail({ errMsg: 'showActionSheet:fail cancel' });
  assert.equal(page._mediaPicker, null);
  assert.match(page.data.notice, /已取消/);

  page.chooseNoteMedia();
  actions[1].success({ tapIndex: 0 });
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.equal(page._mediaPicker, null);

  page.chooseNoteMedia();
  actions[2].success({ tapIndex: 0 });
  assert.equal(pickers.length, 2);
  pickers[1].success({ tempFiles: [{ tempFilePath: '/tmp/reopened.jpg', fileType: 'image', size: 1 }] });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page._mediaPicker, null);
});

test('dedicated document picker reuses chat normalization, upload name and cancellation lock', async () => {
  const uploads = [];
  const page = pageHarness({
    uploadProjectNoteMedia: async (_projectID, filePath, originalName) => {
      uploads.push([filePath, originalName]);
      return { media_id: 'doc-one', kind: 'document', mime: 'application/pdf', title: originalName };
    },
  }, {
    chooseMessageFile: options => options.success({
      tempFiles: [{ path: '/tmp/wxfile://no-suffix', type: 'file', name: '../../聊天记录/方案.pdf', size: 1024 }],
    }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
  await page.chooseNoteDocument();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(uploads, [['/tmp/wxfile://no-suffix', '方案.pdf']]);
  assert.equal(page.data.noteMedia[0].kind, 'document');
  assert.equal(page._mediaPicker, null);

  const cancelPage = pageHarness({}, {
    chooseMessageFile: options => options.fail({ errMsg: 'chooseMessageFile:fail cancel' }),
  });
  cancelPage._visible = true; cancelPage._token = 'session-token'; cancelPage._epoch = 1;
  cancelPage.setData({ selectedProject: { project_id: 'project-one' } });
  cancelPage.chooseNoteDocument();
  assert.equal(cancelPage._mediaPicker, null);
  assert.match(cancelPage.data.notice, /已取消/);
  cancelPage.chooseNoteDocument();
});

test('note send actions follow the current send gate and never copy a stale token', async () => {
  const copied = [];
  const note = { note_id: 'note-one', revision: 2, project_id: 'project-one', title: '方案', body: '正文', body_format: 'plain', media_ids: [] };
  const version = {
    note_id: note.note_id, revision: note.revision, project_id: note.project_id,
    title: note.title, body: note.body, body_format: note.body_format, cover: null, media: [],
    project_snapshot: { name: '', location: '', building_area: 0, floors: 0, style: '' },
  };
  const state = {
    selectedProject: { project_id: 'project-one', name: '', owner_id: 'owner-a' },
    owners: ['owner-a'], workbenchCanManage: true, note, frozenVersion: version,
    activeShare: { share_id: 'share-one', version_id: version.version_id, share_token: 'current-token' },
    noteTitle: note.title, noteBody: note.body, noteSendReady: true,
  };
  const page = pageHarness({}, { setClipboardData: options => copied.push(options.data) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData(state);
  page.openNoteMore();
  assert.equal(page.data.noteMenu.find(item => item.key === 'share').disabled, false);
  assert.equal(page.data.noteMenu.find(item => item.key === 'link').disabled, false);
  await page.selectProjectNoteMenu({ currentTarget: { dataset: { key: 'link', token: 'current-token' } } });
  assert.deepEqual(copied, ['pages/projectnoteview/projectnoteview?pns=current-token']);

  page.setData({ ...state, noteBody: '新的修改', noteSendReady: false });
  page.closeNoteMore();
  page.openNoteMore();
  assert.equal(page.data.noteMenuOpen, true);
  assert.equal(page.data.noteMenu.find(item => item.key === 'share').disabled, true);
  assert.equal(page.data.noteMenu.find(item => item.key === 'link').disabled, true);
  await page.selectProjectNoteMenu({ currentTarget: { dataset: { key: 'link', token: 'current-token' } } });
  assert.equal(JSON.stringify(page.onShareAppMessage({ target: { dataset: { kind: 'note-send', token: 'current-token' } } })), '{}');
  assert.deepEqual(copied, ['pages/projectnoteview/projectnoteview?pns=current-token']);
});
