'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function loadAPI(autoRespond = true) {
  const requests = [];
  const downloads = [];
  const signatures = [];
  const unlinks = [];
  const storage = { token: 'designer-session', device_fingerprint: 'known-device' };
  const module = { exports: {} };
  const wx = {
    getStorageSync: key => storage[key] || '',
    getFileSystemManager: () => ({ unlink: value => unlinks.push(value.filePath) }),
    downloadFile(options) {
      downloads.push(options);
      if (autoRespond) options.success({ statusCode: 200, tempFilePath: 'wxfile://team-media' });
    },
    request(options) {
      requests.push(options);
      if (autoRespond) options.success({ statusCode: 200, data: { code: 0, data: {} } });
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-collections-api.js'), 'utf8'), {
    module, exports: module.exports, wx, Promise, Error, Object, String, Number, JSON, encodeURIComponent,
    require(name) {
      if (name === './asset') return require('../miniprogram/utils/asset');
      return {
        generateRequestParams(token, body, route, device) {
          signatures.push({ token, body, route, device });
          return { token, pass: 'signed' };
        },
        paramsToHeaders: value => value,
      };
    },
  });
  return { api: module.exports, requests, downloads, signatures, storage, unlinks };
}

test('team collection endpoints use the current workbench identity and expected methods', async () => {
  const { api, requests, signatures } = loadAPI();
  await api.listTeamCollections({ cursor: 'next page', limit: 20, member_id: '43' });
  await api.setCollectionTeamSharing('collection-team', 3, true);
  await api.readTeamCollection('collection-team');
  await api.readTeamCollectionContent('collection-team', 'folder-1', 'content-1', 0);
  await api.copyTeamCollection('collection-team', { owner_id: 'owner-b', idempotency_key: 'copy-key' });

  assert.deepEqual(Array.from(signatures, row => row.route), [
    '/api/v1/miniprogram/workbench/project-collections/team?cursor=next%20page&limit=20&member_id=43',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team-sharing',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team/folders/folder-1/items/content-1/versions/0/content',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team/copy',
  ]);
  assert.deepEqual(Array.from(requests, row => row.method), ['GET', 'POST', 'GET', 'GET', 'POST']);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[1].data)), { expected_revision: 3, enabled: true });
  assert.deepEqual(JSON.parse(JSON.stringify(requests[4].data)), { owner_id: 'owner-b', idempotency_key: 'copy-key' });
  assert.equal(requests[1].header.token, 'designer-session');
});

test('a disabled team switch is sent as an explicit boolean, never a missing field', async () => {
  const { api, requests } = loadAPI();
  await api.setCollectionTeamSharing('collection-team', 4, false);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[0].data)), { expected_revision: 4, enabled: false });
});

test('team media downloads are signed and select preview or original without public URLs', async () => {
  const { api, downloads, signatures } = loadAPI();
  const preview = await api.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'preview');
  const original = await api.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'original');
  const video = await api.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'original', undefined, { kind: 'video' });
  assert.equal(preview, 'wxfile://team-media');
  assert.equal(original, 'wxfile://team-media');
  assert.equal(video, 'wxfile://team-media');
  assert.match(downloads[0].url, /\/team\/folders\/folder-1\/items\/content-1\/versions\/0\/media\/asset-one\?variant=preview$/);
  assert.doesNotMatch(downloads[1].url, /variant=/);
  assert.equal(downloads[0].timeout, 30000, '图片预览沿用短预算');
  assert.equal(downloads[1].timeout, 30000, '原图仍沿用图片预算');
  assert.equal(downloads[2].timeout, 900000, '视频点播使用与视频传输一致的 15 分钟预算');
  assert.equal(downloads[0].header.token, 'designer-session');
  assert.deepEqual(Array.from(signatures, row => row.route), [
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team/folders/folder-1/items/content-1/versions/0/media/asset-one?variant=preview',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team/folders/folder-1/items/content-1/versions/0/media/asset-one',
    '/api/v1/miniprogram/workbench/project-collections/collection-team/team/folders/folder-1/items/content-1/versions/0/media/asset-one',
  ]);
});

test('team media rejects malformed ids and reports access loss or account changes', async () => {
  const { api, downloads } = loadAPI(false);
  await assert.rejects(api.downloadTeamCollectionMedia('short', 'folder-1', 'content-1', 0, 'asset-one', 'preview'), /地址无效/);
  const lost = api.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'preview');
  downloads[0].success({ statusCode: 403 });
  await assert.rejects(lost, error => error.statusCode === 403 && error.accessLost === true);

  const { api: switched, downloads: switchedDownloads, storage, unlinks } = loadAPI(false);
  const pending = switched.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'preview');
  storage.token = 'other-session';
  switchedDownloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://stale' });
  await assert.rejects(pending, error => error.code === 'MEDIA_IDENTITY_CHANGED' && error.tempFilePath === 'wxfile://stale');
  assert.deepEqual(Array.from(unlinks), ['wxfile://stale'], '切号后已落盘的临时文件必须立即删除');
});

test('a late failed download never leaves its temporary file behind', async () => {
  const { api, downloads, unlinks } = loadAPI(false);
  const pending = api.downloadTeamCollectionMedia('collection-team', 'folder-1', 'content-1', 0, 'asset-one', 'preview');
  downloads[0].success({ statusCode: 503, tempFilePath: 'wxfile://partial' });
  await assert.rejects(pending, error => error.statusCode === 503);
  assert.deepEqual(Array.from(unlinks), ['wxfile://partial']);
});

test('team media URLs fail closed instead of exposing an unsigned origin path', () => {
  const { api } = loadAPI();
  const path = '/api/v1/miniprogram/workbench/project-collections/collection-team/team/folders/folder-1/items/content-1/versions/0/media/asset-one';
  assert.equal(api.mediaURL(path, 'cover'), '');
  assert.equal(api.mediaURL('https://api.jiadilingguang.com' + path), '');
  assert.equal(api.mediaURL('/api/v1/miniprogram/workbench/media/' + 'a'.repeat(32)), '');
});

test('team cover requests keep the exact signed workbench context', async () => {
  const { api, requests, downloads, signatures } = loadAPI();
  await api.readTeamCollectionContent('collection-team', 'folder-1', 'content-1', 0);
  assert.equal(requests[0].header['X-JDLG-Article-Layout'], 'backgrounds-v1');
  const file = await api.downloadTeamCollectionCover('collection-team', 'folder-1', 'content-1', 0);
  assert.equal(file, 'wxfile://team-media');
  assert.match(downloads[0].url, /\/team\/folders\/folder-1\/items\/content-1\/versions\/0\/cover$/);
  assert.equal(downloads[0].header.token, 'designer-session');
  assert.ok(downloads[0].url.endsWith(signatures.at(-1).route));
});

test('team playback signs only a POST for the fixed team entry, including a private version 0', async () => {
  const { api, requests, downloads, signatures } = loadAPI();
  await api.getTeamCollectionVideoPlayback('root-collection','child-folder','content-id',0,'media-video');
  assert.equal(requests.length,1);
  assert.equal(requests[0].method,'POST');
  assert.equal(requests[0].url,'https://api.jiadilingguang.com/api/v1/miniprogram/workbench/project-collections/root-collection/team/folders/child-folder/items/content-id/versions/0/media/media-video/playback');
  assert.equal(signatures.length,1);
  assert.equal(downloads.length,0);
  await assert.rejects(api.getTeamCollectionVideoPlayback('root-collection','child-folder','content-id',-1,'media-video'));
  assert.equal(requests.length,1);
});
