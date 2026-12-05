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
    chooseMessageFile: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/received.pdf', name: '方案.pdf', fileType: 'pdf', size: 20 }] }),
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
    assert.deepEqual(calls, [['files', [{ tempFilePath: '/tmp/photo.jpg', fileType: 'image', name: '', size: 10, thumbTempFilePath: '' }]], ['finish', '']]);
});

test('chat record entries pass the selected media kind and extension allowlist', async () => {
  const observed = [];
  const actions = [];
  for (const [choice, method, expected] of [
    [0, 'chooseMedia', { mediaType: ['image', 'video'], sourceType: ['album', 'camera'] }],
    [2, 'chooseMessageFile', { type: 'image', extension: ['jpg', 'jpeg', 'png', 'webp', 'gif'] }],
    [3, 'chooseMessageFile', { type: 'video', extension: ['mp4', 'mov'] }],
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

test('project note menu follows graphic notes and exposes permission states', () => {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-note-actions.js'), 'utf8'), {
    module, exports: module.exports, Object, String, Boolean, Array,
  });
  const menu = module.exports.buildProjectNoteMenu({
    note: { note_id: 'note-one' }, activeShare: { share_token: 'token-one' }, frozenVersion: { version_id: 'version-one' },
    noteBody: '方案说明', images: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image' }],
  });
  assert.deepEqual(JSON.parse(JSON.stringify(menu.map(item => item.key))), [
    'share', 'edit', 'copy', 'collection', 'text', 'images', 'word', 'poster', 'link', 'settings', 'delete',
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(menu.map(item => item.label))), [
    '分享给好友', '编辑笔记', '创建副本', '加入合集', '复制文案', '保存图片', '导出 Word', '生成海报', '复制链接', '笔记设置', '删除笔记',
  ]);
  assert.equal(menu.find(item => item.key === 'copy').disabled, false);
  assert.equal(menu.find(item => item.key === 'delete').danger, true);

  const restricted = module.exports.buildProjectNoteMenu({
    note: { note_id: 'note-one' }, noteBody: '', images: [],
  });
  for (const key of ['share', 'collection', 'images', 'word', 'poster', 'link', 'settings']) {
    assert.equal(restricted.find(item => item.key === key).disabled, true, key);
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
      if (id === '../../utils/article-document') return require(path.join(root, 'utils/article-document.js'));
      if (id === '../../utils/content-presentation') return require(path.join(root, 'utils/content-presentation.js'));
      if (id === '../../utils/project-note-media') return require(path.join(root, 'utils/project-note-media.js'));
      if (id === '../../utils/project-note-actions') return require(path.join(root, 'utils/project-note-actions.js'));
      if (id === '../../utils/project-note-upload-picker') return require(path.join(root, 'utils/project-note-upload-picker.js'));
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
    project: { project_id: 'project-one' },
    notes: [{ note_id: 'note-one', revision: 3, title: '原方案', body: '正文', body_format: 'plain', media_ids: ['media-one'], cover_media_id: 'media-one' }],
    versions: [], shares: [{ share_id: 'old', version_id: 'old-version', share_token: 'old-token' }],
    active_share: { share_id: 'old', version_id: 'old-version', share_token: 'old-token' },
  }, '', null, null, 'editor');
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
      tempFiles: [{ tempFilePath: '/tmp/received.pdf', name: '方案.pdf', fileType: 'pdf', size: 1024 }],
    }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 } });
  await page.chooseNoteMedia();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(uploads, [['project-one', '/tmp/received.pdf']]);
  assert.equal(page.data.noteMedia[0].media_id, 'doc-one');
  assert.equal(page.data.noteMedia[0].kind, 'document');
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
  assert.match(page.data.error, /仅支持/);
});
