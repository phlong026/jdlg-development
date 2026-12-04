'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const component = path.join(__dirname, '../miniprogram/pages/aivideostudio/components/material-sheet/material-sheet.js');
const tick = () => new Promise(resolve => setImmediate(resolve));
const event = dataset => ({ currentTarget: { dataset } });
const plain = value => JSON.parse(JSON.stringify(value));
const media = (id, type) => ({ media_id: id, media_type: type, name: id, url: '/preview/' + id });

function deferred() {
  let resolve, reject;
  const promise = new Promise((ok, fail) => { resolve = ok; reject = fail; });
  return { promise, resolve, reject };
}

function runtime({ target = 'first_frame', capabilities = {}, token = 'owner', api = {}, native = {} } = {}) {
  let definition;
  const events = [];
  const wx = { getStorageSync: () => token, ...native };
  vm.runInNewContext(fs.readFileSync(component, 'utf8'), {
    wx,
    Component(value) { definition = value; },
    require(specifier) {
      if (specifier.endsWith('/ai-video-studio-upload-picker')) return require('../miniprogram/utils/ai-video-studio-upload-picker');
      assert.equal(specifier, '../../../../utils/ai-video-studio-api');
      return { ORIGIN: 'https://fixtures.example', listMedia: async () => ({ items: [] }), ...api };
    },
  });
  const instance = {
    data: { ...plain(definition.data), target, capabilities },
    setData(patch) { Object.assign(this.data, patch); },
    triggerEvent(name, detail) { events.push({ name, detail }); },
    ...definition.methods,
  };
  definition.lifetimes.attached.call(instance);
  return {
    instance,
    events,
    show() { definition.pageLifetimes.show.call(instance); },
    setToken(next) { token = next; },
    setTarget(next) {
      instance.data.target = next;
      definition.properties.target.observer.call(instance, next);
    },
    detach() { definition.lifetimes.detached.call(instance); },
  };
}

test('frame library loads images only and returns the selected material with the original target', async () => {
  const queries = [];
  const h = runtime({
    target: 'last_frame',
    api: { listMedia: async query => { queries.push(plain(query)); return { items: [media('image-1', 'image'), media('video-1', 'video')] }; } },
  });
  await tick();
  assert.deepEqual(queries.map(query => query.media_type), ['image']);
  assert.deepEqual(plain(h.instance.data.items.map(item => item.media_id)), ['image-1']);
  h.instance.selectItem(event({ id: 'image-1' }));
  assert.deepEqual(plain(h.events), [{ name: 'selected', detail: { target: 'last_frame', item: media('image-1', 'image') } }]);
  assert.equal(h.instance.data.activeTarget, '');
});

test('reference filter ignores a late image response and loads the next page of the active type', async () => {
  const initial = deferred();
  const queries = [];
  const h = runtime({
    target: 'reference',
    api: { listMedia: query => {
      queries.push([query.media_type, query.page]);
      if (query.media_type === 'image') return initial.promise;
      return Promise.resolve({ items: [media('audio-' + query.page, 'audio')], has_more: query.page === 1 });
    } },
  });
  h.instance.selectType(event({ type: 'audio' }));
  await tick();
  h.instance.loadMore();
  await tick();
  initial.resolve({ items: [media('old-image', 'image')] });
  await tick();
  assert.deepEqual(queries, [['image', 1], ['audio', 1], ['audio', 2]]);
  assert.deepEqual(plain(h.instance.data.items.map(item => item.media_id)), ['audio-1', 'audio-2']);
});

test('uploaded reference video and audio immediately return their typed result to the editor', async () => {
  for (const type of ['video', 'audio']) {
    let picker;
    let progress;
    const file = deferred();
    const expected = media('new-' + type, type);
    const h = runtime({
      target: 'reference',
      capabilities: { media_upload_enabled: true },
      native: {
        chooseMedia: options => { assert.deepEqual(plain(options.mediaType), ['video']); picker = options; },
        chooseMessageFile: options => { assert.ok(options.extension.includes('mp3')); picker = options; },
      },
      api: { uploadMedia: (filePath, callback) => {
        assert.equal(filePath, '/native/file');
        progress = callback;
        return { promise: file.promise, cancel() {} };
      } },
    });
    h.instance.chooseUpload(event({ type }));
    picker.success({ tempFiles: [type === 'audio' ? { path: '/native/file' } : { tempFilePath: '/native/file' }] });
    progress({ progress: 42 });
    assert.equal(h.instance.data.uploadProgress, 42);
    file.resolve(expected);
    await tick();
    assert.deepEqual(plain(h.events), [{ name: 'selected', detail: { target: 'reference', item: expected } }]);
  }
});

test('cancel and account changes suppress old uploads, selections and cross-account library results', async () => {
  const list = deferred();
  const uploaded = deferred();
  let picker, progress, cancelled = 0;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: { chooseMedia: options => { picker = options; } },
    api: {
      listMedia: () => list.promise,
      uploadMedia: (_, callback) => { progress = callback; return { promise: uploaded.promise, cancel() { cancelled++; } }; },
    },
  });
  h.instance.chooseUpload(event({ type: 'video' }));
  assert.equal(picker, undefined);
  h.instance.chooseUpload(event({ type: 'image' }));
  picker.success({ tempFiles: [{ tempFilePath: '/native/photo' }] });
  await tick();
  h.instance.cancelUpload();
  assert.equal(cancelled, 1);
  progress({ progress: 90 });
  assert.equal(h.instance.data.uploadProgress, 0);
  h.setToken('different-owner');
  h.show();
  uploaded.resolve(media('stale-upload', 'image'));
  list.resolve({ items: [media('stale-list', 'image')] });
  await tick();
  assert.deepEqual(plain(h.instance.data.items), []);
  assert.deepEqual(plain(h.events), [{ name: 'close' }]);
});

test('a native picker from a closed target cannot upload into a new one', async () => {
  let picker, uploads = 0;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: { chooseMedia: options => { picker = options; } },
    api: { uploadMedia: () => { uploads++; } },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  h.setTarget('reference');
  picker.success({ tempFiles: [{ tempFilePath: '/native/old-frame' }] });
  await tick();
  assert.equal(uploads, 0);
  assert.equal(h.instance.data.activeTarget, 'reference');
  assert.equal(h.instance.data.choosing, false);
});

test('lost library permission wipes cached results and aborts the active upload', async () => {
  const list = deferred();
  const uploaded = deferred();
  let picker, cancelled = 0;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: { chooseMedia: options => { picker = options; } },
    api: {
      listMedia: () => list.promise,
      uploadMedia: () => ({ promise: uploaded.promise, cancel() { cancelled++; } }),
    },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  picker.success({ tempFiles: [{ tempFilePath: '/native/photo' }] });
  list.reject(Object.assign(new Error('Forbidden'), { statusCode: 403 }));
  await tick();
  assert.equal(cancelled, 1);
  assert.equal(h.instance.data.accessBlocked, true);
  assert.match(h.instance.data.listError, /无权/);
  assert.deepEqual(plain(h.instance.data.items), []);
  uploaded.resolve(media('late-frame', 'image'));
  await tick();
  assert.deepEqual(h.events, []);
  h.detach();
});

test('native material sheet renders image-only uploads for frames and all three for references', t => {
  const { execFileSync } = require('node:child_process');
  const compiler = process.env.WXML_COMPILER ||
    '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if (!fs.existsSync(compiler)) return t.skip('需要微信 WXML 编译器');
  const template = path.relative(path.join(__dirname, '..'), component.replace(/\.js$/, '.wxml'));
  const compiled = execFileSync(compiler, [template], { cwd: path.join(__dirname, '..'), encoding: 'utf8' });
  const context = { window: {}, console };
  vm.runInNewContext(compiled, context);
  const render = (activeTarget, capabilities) => JSON.stringify(context.$gwx(template)({
    activeTarget, capabilities, items: [], tabs: [{ type: 'image', label: '图片' }, { type: 'audio', label: '音频' }],
  }));
  const capable = { image_upload_enabled: true, media_upload_enabled: true };
  assert.match(render('first_frame', capable), /上传图片/);
  assert.doesNotMatch(render('last_frame', capable), /上传视频|上传音频/);
  assert.match(render('reference', capable), /上传图片.*上传视频.*上传音频/);
  assert.match(render('reference', { image_upload_enabled: false, media_upload_enabled: false }), /暂无法上传/);
  assert.doesNotMatch(render('', capable), /上传图片|我的素材/);
});

test('reference images open the album directly while video and audio keep their existing sources', async () => {
  for (const type of ['image', 'video', 'audio']) {
    let picker;
    let menu;
    let uploaded;
    const h = runtime({
      target: 'reference',
      capabilities: { image_upload_enabled: true, media_upload_enabled: true },
      native: {
        showActionSheet(options) { menu = options; },
        chooseMedia(options) {
          if (type === 'image') {
            assert.deepEqual(plain(options.mediaType), ['image']);
            assert.deepEqual(plain(options.sourceType), ['album']);
            picker = options;
            return;
          }
          assert.fail('wrong source');
        },
        chooseMessageFile(options) { picker = options; },
      },
      api: {
        uploadMedia(filePath, _progress, options) {
          uploaded = { filePath, ...options };
          return { promise: Promise.resolve(media('new-' + type, type)), cancel() {} };
        },
      },
    });
    h.instance.chooseUpload(event({ type }));
    if (type === 'video') {
      assert.ok(menu.itemList.includes('从微信文件选择'));
      menu.success({ tapIndex: 1 });
    } else {
      assert.equal(menu, undefined);
      if (type === 'audio') assert.ok(picker.extension.includes('m4a'));
    }
    picker.success({ tempFiles: [type === 'image'
      ? { tempFilePath: '/album/file', name: '素材', size: 8000 }
      : { path: '/chat/file', name: '素材', size: 8000 }] });
    await tick();
    assert.deepEqual(uploaded, { filePath: type === 'image' ? '/album/file' : '/chat/file', type, name: '素材' });
    assert.equal(h.events[0].detail.item.media_type, type);
  }
});

test('image selection never offers camera or WeChat sources', async () => {
  let picker;
  const h = runtime({
    target: 'reference', capabilities: { image_upload_enabled: true },
    native: {
      showActionSheet() { assert.fail('image must not open a source menu'); },
      chooseMedia(options) { picker = options; },
      chooseMessageFile() { assert.fail('image must not open WeChat files'); },
    },
    api: { uploadMedia: () => ({ promise: Promise.resolve(media('album-image', 'image')), cancel() {} }) },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  assert.deepEqual(plain(picker.sourceType), ['album']);
  picker.success({ tempFiles: [{ tempFilePath: '/album/photo.jpg', size: 1024 }] });
  await tick();
  assert.equal(h.events[0].detail.item.media_id, 'album-image');
});

test('older WeChat image picker fallback is restricted to the album', async () => {
  let picker;
  const h = runtime({
    target: 'first_frame', capabilities: { image_upload_enabled: true },
    native: {
      chooseImage(options) { picker = options; },
      chooseMessageFile() { assert.fail('image fallback must not open WeChat files'); },
    },
    api: { uploadMedia: () => ({ promise: Promise.resolve(media('legacy-album-image', 'image')), cancel() {} }) },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  assert.deepEqual(plain(picker.sourceType), ['album']);
  picker.success({ tempFilePaths: ['/album/legacy.jpg'], tempFiles: [{ path: '/album/legacy.jpg', size: 1024 }] });
  await tick();
  assert.equal(h.events[0].detail.item.media_id, 'legacy-album-image');
});

test('oversize image shows a readable limit before the upload starts', async () => {
  let picker;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: { chooseMedia(options) { picker = options; } },
    api: { uploadMedia() { assert.fail('oversize input sent'); } },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  assert.deepEqual(plain(picker.sizeType), ['compressed']);
  picker.success({ tempFiles: [{ tempFilePath: '/large/image', size: (10 << 20) + 1 }] });
  await tick();
  assert.match(h.instance.data.uploadError, /10 MB/);
  assert.equal(h.instance.data.choosing, false);
});

test('a high-resolution photo is resized once without cropping before upload', async () => {
  let picker, compression, uploadedPath;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: {
      chooseMedia(options) { picker = options; },
      getImageInfo(options) {
        options.success(options.src === '/camera/48mp.jpg' ? { width: 8000, height: 6000 } : { width: 7211, height: 5408 });
      },
      compressImage(options) { compression = options; options.success({ tempFilePath: '/camera/48mp-compressed.jpg' }); },
      getFileInfo(options) { options.success({ size: 8 << 20 }); },
    },
    api: {
      uploadMedia(path) {
        uploadedPath = path;
        return { promise: Promise.resolve(media('resized-photo', 'image')), cancel() {} };
      },
    },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  picker.success({ tempFiles: [{ tempFilePath: '/camera/48mp.jpg', size: 9 << 20 }] });
  await tick();
  await tick();
  assert.equal(compression.src, '/camera/48mp.jpg');
  assert.equal(compression.compressedWidth, 7211);
  assert.equal(compression.compressedHeight, undefined);
  assert.equal(uploadedPath, '/camera/48mp-compressed.jpg');
});

test('cancelling the native image picker finishes quietly without uploading', async () => {
  let picker;
  const h = runtime({
    capabilities: { image_upload_enabled: true },
    native: { chooseMedia(options) { picker = options; } },
    api: { uploadMedia() { assert.fail('cancelled input sent'); } },
  });
  h.instance.chooseUpload(event({ type: 'image' }));
  picker.fail({ errMsg: 'chooseMedia:fail cancel' });
  await tick();
  assert.equal(h.instance.data.choosing, false);
  assert.equal(h.instance.data.uploadError, '');
});
