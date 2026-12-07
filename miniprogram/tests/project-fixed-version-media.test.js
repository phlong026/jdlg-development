'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));
const project = { project_id: 'project-one', name: '项目', revision: 1 };
const version = media => ({ project_id: project.project_id, version_id: 'version-one', note_id: 'note-one', title: '固定方案', revision: 1, body_format: 'plain', body: '正文应先显示', media });

function reader(fixed, overrides = {}) {
  let definition, token = 'session-token';
  const previews = [];
  const api = Object.assign({
    workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构' }),
    getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
    getProjectNoteVersion: async () => fixed,
    downloadProjectNoteMedia: async (_project, id) => '/tmp/' + id + '.jpg',
  }, overrides);
  const wx = { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '', getWindowInfo: () => ({ windowWidth: 375, windowHeight: 667 }), hideShareMenu() {}, createVideoContext: () => ({ pause() {} }), showModal: options => options.success({ confirm: true }), previewImage: options => previews.push(options) };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), {
    Page: value => { definition = value; }, wx,
    require(id) {
      if (id === '../../utils/phase3-api') return api;
      if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
      return require(path.resolve(root, 'pages/projectnotes', id + '.js'));
    }, Promise, JSON, Object, String, Number, Error, Date, Map, Set, console, encodeURIComponent, decodeURIComponent, setTimeout, clearTimeout,
  });
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { Object.assign(this.data, values); if (done) done(); } }, definition);
  page._visible = true; page._token = token; page._epoch = 1; page._targetVersionID = fixed.version_id;
  page.loadJoinRequests = async () => {};
  page.setToken = value => { token = value; };
  page.previews = previews;
  return page;
}

const mediaTap = (page, id, src) => ({ currentTarget: { dataset: { id, context: page.data.versionMediaContext, src: src || '' } } });

test('M07 fixed-version body appears before a slow image finishes', async () => {
  let finish;
  const page = reader(version([{ media_id: 'image-one', kind: 'image' }]), {
    downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }),
  });
  const opening = page.openProject(project.project_id, 1);
  await tick();
  try {
    assert.equal(page.data.versionView && page.data.versionView.body, '正文应先显示');
    assert.equal(page.data.busy, false);
    assert.equal(page.data.versionMedia[0].preview_loading, true);
  } finally { finish('/tmp/image-one.jpg'); await opening; await page._versionMediaPromise; }
  assert.equal(page.data.versionMedia[0].local_path, '/tmp/image-one.jpg');
});

test('M07 one image failure keeps the body and other assets, and retries only that image', async () => {
  const downloads = []; let failing = true;
  const fixed = version(['image-one', 'image-two', 'image-three'].map(media_id => ({ media_id, kind: 'image' })));
  const page = reader(fixed, { downloadProjectNoteMedia: async (_project, id) => {
    downloads.push(id);
    if (id === 'image-one' && failing) throw new Error('暂时无法下载');
    return '/tmp/' + id + '.jpg';
  } });
  await page.openProject(project.project_id, 1); await page._versionMediaPromise;
  assert.equal(page.data.versionView.body, fixed.body);
  assert.deepEqual(downloads, ['image-one', 'image-two', 'image-three']);
  assert.ok(page.data.versionMedia[0].preview_error);
  assert.equal(page.data.versionMedia[1].local_path, '/tmp/image-two.jpg');
  failing = false;
  await page.loadFixedVersionMedia(mediaTap(page, 'image-one'));
  assert.deepEqual(downloads, ['image-one', 'image-two', 'image-three', 'image-one']);
  assert.equal(page.data.versionMedia[0].preview_error, '');
});

test('M07 media 404 is isolated only after the exact version remains authorized', async () => {
  let reads = 0;
  const fixed = version([{ media_id: 'image-one', kind: 'image' }]);
  const page = reader(fixed, {
    getProjectNoteVersion: async () => { reads++; return fixed; },
    downloadProjectNoteMedia: async () => { throw Object.assign(new Error('文件缺失'), { statusCode: 404 }); },
  });
  await page.openProject(project.project_id, 1); await page._versionMediaPromise;
  assert.equal(reads, 2);
  assert.equal(page.data.versionView.body, fixed.body);
  assert.ok(page.data.versionMedia[0].preview_error);
});

test('M07 media authorization loss gates protected text and ignores other late downloads', async () => {
  for (const statusCode of [401, 403]) {
    const downloads = []; let finish;
    const page = reader(version(['image-one', 'image-two', 'image-three'].map(media_id => ({ media_id, kind: 'image' }))), {
      downloadProjectNoteMedia: async (_project, id) => {
        downloads.push(id);
        if (id === 'image-one') throw Object.assign(new Error('访问失效'), { statusCode });
        return new Promise(resolve => { finish = resolve; });
      },
    });
    await page.openProject(project.project_id, 1); await tick();
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.authorizationDenied, statusCode === 403);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.versionView.body, '正文应先显示');
    assert.equal(page.data.versionMedia.some(item => !!item.local_path), false);
    assert.deepEqual(downloads, ['image-one', 'image-two']);
    finish('/tmp/late.jpg'); await page._versionMediaPromise;
    assert.equal(page.data.versionMedia.some(item => !!item.local_path), false);
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.loginRequired, statusCode === 401);
  }
});

test('M07 a 404 followed by failed access revalidation cannot leave the body visible', async () => {
  for (const statusCode of [403, 404, 0]) {
    let reads = 0;
    const fixed = version([{ media_id: 'image-one', kind: 'image' }]);
    const page = reader(fixed, {
      getProjectNoteVersion: async () => { if (++reads > 1) throw Object.assign(new Error('无法核验'), { statusCode }); return fixed; },
      downloadProjectNoteMedia: async () => { throw Object.assign(new Error('文件缺失'), { statusCode: 404 }); },
    });
    await page.openProject(project.project_id, 1); await page._versionMediaPromise;
    if (statusCode === 403) {
      assert.equal(page.data.authorization, null);
      assert.equal(page.data.authorizationDenied, true);
      assert.equal(page.data.versionMedia.some(item => !!item.local_path), false);
    } else {
      assert.equal(page.data.versionView, null);
      assert.equal(page.data.versionMedia.length, 0);
      assert.equal(page.data.projectLoadFailed, true);
    }
  }
});

test('M07 videos download only after an explicit play action and failures are individually retryable', async () => {
  const downloads = [];
  const page = reader(version([{ media_id: 'video-one', kind: 'video' }, { media_id: 'image-one', kind: 'image' }]), {
    downloadProjectNoteMedia: async (_project, id) => { downloads.push(id); return '/tmp/' + id + (id.startsWith('video') ? '.mp4' : '.jpg'); },
  });
  await page.openProject(project.project_id, 1); await page._versionMediaPromise;
  assert.deepEqual(downloads, ['image-one']);
  assert.equal(page.data.versionMedia[0].local_path, '');
  await page.loadFixedVersionMedia(mediaTap(page, 'video-one'));
  assert.deepEqual(downloads, ['image-one', 'video-one']);
  assert.equal(page.data.versionMedia[0].play_requested, true);
  page.fixedVersionMediaError(mediaTap(page, 'video-one', '/tmp/video-one.mp4'));
  assert.equal(page.data.versionMedia[0].local_path, '');
  assert.ok(page.data.versionMedia[0].preview_error);
  assert.equal(page.data.versionMedia[1].local_path, '/tmp/image-one.jpg');
  await page.loadFixedVersionMedia(mediaTap(page, 'video-one'));
  assert.equal(downloads.filter(id => id === 'video-one').length, 2);
});

test('M07 foreground resumes an interrupted image only after access revalidation', async () => {
  let finish, downloads = 0, checks = 0;
  const page = reader(version([{ media_id: 'image-one', kind: 'image' }]), {
    getProjectNoteProject: async () => { checks++; return { project, notes: [], versions: [] }; },
    downloadProjectNoteMedia: () => { downloads++; return new Promise(resolve => { finish = resolve; }); },
  });
  await page.openProject(project.project_id, 1);
  page.onHide(); await page.onShow();
  assert.equal(checks, 2);
  assert.equal(downloads, 1, 'reuse the already-running request after checking access');
  finish('/tmp/image-one.jpg'); await page._versionMediaPromise;
  assert.equal(page.data.versionMedia[0].local_path, '/tmp/image-one.jpg');
});

test('M07 stale media callbacks after account or version changes and unload cannot restore old content', async () => {
  for (const change of ['account', 'version', 'unload']) {
    let finish;
    const first = version([{ media_id: 'image-one', kind: 'image' }]);
    const second = { ...first, version_id: 'version-two', body: '第二版正文', media: [] };
    const page = reader(first, {
      getProjectNoteVersion: async (_project, id) => id === first.version_id ? first : second,
      downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }),
    });
    await page.openProject(project.project_id, 1);
    const oldMedia = page._versionMediaPromise;
    if (change === 'account') { page.setToken('new-account'); page.clearProtected(); }
    else if (change === 'unload') page.onUnload();
    else { page._targetVersionID = second.version_id; await page.openProject(project.project_id, page._epoch); }
    finish('/tmp/old-private.jpg'); await oldMedia;
    assert.equal(page.data.versionMedia.length, 0);
    assert.equal(page.data.versionView && page.data.versionView.body, change === 'version' ? second.body : null);
  }
});

test('M07 retry after a failed foreground access check restarts the stopped image queue', async () => {
  let finish, checks = 0;
  const downloads = [];
  const fixed = version(['image-one', 'image-two', 'image-three'].map(media_id => ({ media_id, kind: 'image' })));
  const page = reader(fixed, {
    getProjectNoteProject: async () => { if (++checks === 2) throw new Error('断网'); return { project, notes: [], versions: [] }; },
    downloadProjectNoteMedia: (_project, id) => {
      downloads.push(id);
      return id === 'image-one' ? new Promise(resolve => { finish = resolve; }) : Promise.resolve('/tmp/' + id + '.jpg');
    },
  });
  await page.openProject(project.project_id, 1);
  page.onHide(); await page.onShow();
  assert.equal(page.data.accessRecheckRequired, true);
  assert.equal(page.data.versionMedia[0].local_path, '');
  await page.retryProjectAccess();
  assert.equal(page.data.accessRecheckRequired, false);
  finish('/tmp/image-one.jpg'); await page._versionMediaPromise;
  assert.equal(downloads.filter(id => id === 'image-one').length, 1);
  assert.ok(page.data.versionMedia.every(item => item.local_path && !item.preview_loading));
});

test('M07 a pending video resumes after foreground access checks without autoplay', async () => {
  let finish, downloads = 0;
  const page = reader(version([{ media_id: 'video-one', kind: 'video' }]), {
    downloadProjectNoteMedia: () => { downloads++; return new Promise(resolve => { finish = resolve; }); },
  });
  await page.openProject(project.project_id, 1);
  const started = page.loadFixedVersionMedia(mediaTap(page, 'video-one'));
  await tick(); page.onHide(); await page.onShow();
  assert.equal(downloads, 1);
  finish('/tmp/video-one.mp4'); await started; await page._versionMediaPromise;
  assert.equal(page.data.versionMedia[0].local_path, '/tmp/video-one.mp4');
  assert.equal(page.data.versionMedia[0].play_requested, false);
});

test('M07 foreground revocation clears cached media and discards an in-flight download', async () => {
  let finish, checks = 0;
  const page = reader(version([{ media_id: 'image-one', kind: 'image' }, { media_id: 'image-two', kind: 'image' }]), {
    getProjectNoteProject: async () => { if (++checks > 1) throw Object.assign(new Error('已移除成员'), { statusCode: 403 }); return { project, notes: [], versions: [] }; },
    downloadProjectNoteMedia: (_project, id) => id === 'image-one' ? Promise.resolve('/tmp/first.jpg') : new Promise(resolve => { finish = resolve; }),
  });
  await page.openProject(project.project_id, 1); await tick();
  assert.equal(page.data.versionMedia[0].local_path, '/tmp/first.jpg');
  page.onHide(); await page.onShow();
  assert.equal(page.data.versionView, null);
  assert.equal(page.data.versionMedia.length, 0);
  finish('/tmp/late.jpg'); await page._versionMediaPromise;
  assert.equal(page.data.versionMedia.length, 0);
});

test('M07 old native media events cannot affect a newly opened version with the same asset', async () => {
  const first = version([{ media_id: 'image-one', kind: 'image' }, { media_id: 'video-one', kind: 'video', width: 100, height: 100 }]);
  const second = { ...first, version_id: 'version-two' };
  const page = reader(first, { getProjectNoteVersion: async (_project, id) => id === first.version_id ? first : second });
  await page.openProject(project.project_id, 1); await page._versionMediaPromise;
  const oldImage = mediaTap(page, 'image-one', '/tmp/image-one.jpg');
  const oldMetadata = { ...mediaTap(page, 'video-one'), detail: { width: 1920, height: 1080 } };
  page._targetVersionID = second.version_id; await page.openProject(project.project_id, page._epoch); await page._versionMediaPromise;
  page.fixedVersionMediaError(oldImage); await page.openImage(oldImage); page.onNoteVideoMetadata(oldMetadata);
  assert.equal(page.data.versionMedia[0].local_path, '/tmp/image-one.jpg');
  assert.equal(page.data.versionMedia[1].width, 100);
  assert.equal(page.previews.length, 0);
  await page.openImage(mediaTap(page, 'image-one', '/tmp/image-one.jpg'));
  assert.equal(page.previews.length, 1);
});

test('M07 layout articles keep their text and offer deferred video actions before downloading', async () => {
  const fixed = version([{ media_id: 'video-one', kind: 'video' }]);
  fixed.body_format = 'article_v2';
  fixed.body = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '布局正文' }, { kind: 'video', media_id: 'video-one' }], layout_html: '<section><p>布局正文</p><jd-video data-media-id="video-one"></jd-video></section>' });
  const page = reader(fixed);
  await page.openProject(project.project_id, 1); await page._versionMediaPromise;
  assert.ok(page.data.versionBlocks.some(item => item.kind === 'layout' && item.html.includes('布局正文')));
  assert.equal(page.data.versionMediaActions[0].media_id, 'video-one');
  await page.loadFixedVersionMedia(mediaTap(page, 'video-one'));
  assert.ok(page.data.versionBlocks.some(item => item.kind === 'video' && item.media_id === 'video-one'));
  assert.equal(page.data.versionMediaActions.length, 0);
});

test('M07 managed attachment controls are opt-in and identify their version context', () => {
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  const management = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(document, /template name="managed-note-asset"/);
  assert.match(document, /data-context="\{\{mediaContext\}\}"/);
  assert.match(document, /bindtap="loadFixedVersionMedia"/);
  assert.match(document, /binderror="fixedVersionMediaError"/);
  assert.match(management, /managedMedia: true, mediaContext: versionMediaContext/);
  for (const page of ['projectnoteview', 'projectpackageview']) {
    const markup = fs.readFileSync(path.join(root, `pages/${page}/${page}.wxml`), 'utf8');
    assert.doesNotMatch(markup, /managedMedia:\s*true/);
  }
});
