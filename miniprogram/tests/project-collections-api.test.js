'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function loadAPI(autoRespond = true) {
  const requests = [];
  const signatures = [];
  const downloads = [];
  const module = { exports: {} };
  const wx = {
    getStorageSync: key => ({ token: 'designer-session', device_fingerprint: 'known-device' })[key] || '',
    downloadFile(options) { downloads.push(options); options.success({ statusCode: 200, tempFilePath: 'wxfile://thumb' }); },
    request(options) {
      requests.push(options);
      if (autoRespond) options.success({ statusCode: 200, data: { code: 0, data: {} } });
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-collections-api.js'), 'utf8'), {
    module, exports: module.exports, wx, Promise, Error, Object, String, Number, JSON, encodeURIComponent,
    require(name) {
      if (name === './phase3-api') return { authHeaders: path => ({ signedPath: path }) };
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
  return { api: module.exports, requests, signatures, downloads };
}

test('collection API signs management and published-reader calls', async () => {
  const { api, requests, signatures } = loadAPI();
  await api.listCandidates({ cursor: 'next page', limit: 20 });
  await api.saveCollection({ title: '案例合集', owner_id: 'owner-a', items: [] });
  await api.previewCollection('collection-1', 3);
  await api.publishCollection('collection-1', 3, 'preview-token', 'publish-key');
	await api.deleteCollection('collection-1', 4);
  await api.readPublishedCollection('collection-1', 2);
  await api.openPublishedItem('collection-1', 2, 0);

	assert.equal(signatures.length, 7);
  assert.equal(signatures[0].route, '/api/v1/miniprogram/workbench/project-collections/candidates?cursor=next%20page&limit=20');
  assert.equal(signatures[0].device, 'known-device');
	assert.match(requests[4].url, /\/workbench\/project-collections\/collection-1\/delete$/);
	assert.equal(requests[4].method, 'POST');
	assert.deepEqual(JSON.parse(JSON.stringify(requests[4].data)), { expected_revision: 4 });
  assert.equal(requests[5].header.token, 'designer-session');
  assert.equal(requests[6].header.token, 'designer-session');
  assert.match(requests[5].url, /\/tracking\/project-collections\/collection-1\/versions\/2$/);
  assert.match(requests[6].url, /\/items\/0$/);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[3].data)), {
    expected_revision: 3,
    preview_token: 'preview-token',
    idempotency_key: 'publish-key',
  });
});

test('collection discovery signs organization member filters and member pagination', async () => {
  const { api, requests, signatures } = loadAPI();
  await api.discoverCollections({ cursor: 'next', limit: 20, member_id: '43' });
  await api.discoverCollectionMembers({ cursor: '43', limit: 50 });
  assert.equal(signatures[0].route, '/api/v1/miniprogram/workbench/project-collections/discover?cursor=next&limit=20&member_id=43');
  assert.equal(signatures[1].route, '/api/v1/miniprogram/workbench/project-collections/discover/members?cursor=43&limit=50');
  assert.match(requests[1].url, /\/discover\/members\?cursor=43&limit=50$/);
});

test('chapter preview and confirmation use separate signed publication endpoints', async () => {
  const { api, signatures, requests } = loadAPI();
  await api.previewCollectionChapters('collection-1', 3, ['chapter-1', 'chapter-2']);
  await api.publishCollectionChapters('collection-1', 3, 'book-preview', 'book-publish-key');
  assert.deepEqual(signatures.map(row => row.route), [
    '/api/v1/miniprogram/workbench/project-collections/collection-1/chapters/preview',
    '/api/v1/miniprogram/workbench/project-collections/collection-1/chapters/publish',
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[0].data)), { expected_revision: 3, chapter_ids: ['chapter-1', 'chapter-2'] });
  assert.deepEqual(JSON.parse(JSON.stringify(requests[1].data)), { expected_revision: 3, preview_token: 'book-preview', idempotency_key: 'book-publish-key' });
});

test('collection API exposes the server message and status for conflict recovery', async () => {
  const { api, requests } = loadAPI(false);
  const pending = api.getCollection('collection-1');
  requests[0].success({ statusCode: 409, data: { code: 409, msg: '合集已更新，请重新读取' } });
  await assert.rejects(pending, error => error.statusCode === 409 && /重新读取/.test(error.message));
});

test('restoring an existing collection submits the revision and a stable retry key', async () => {
  const { api, requests } = loadAPI();
  await api.restoreCollection('collection-1', 7, 'retry-key');
  assert.match(requests[0].url, /\/workbench\/project-collections\/collection-1\/restore$/);
  assert.equal(requests[0].method, 'POST');
  assert.deepEqual(JSON.parse(JSON.stringify(requests[0].data)), { expected_revision: 7, idempotency_key: 'retry-key' });
});

test('collection API retains structured unavailable source details for editor repair', async () => {
  const { api, requests } = loadAPI(false);
  const detail = { reason: 'project_collection_sources_unavailable', unavailable_items: [{ content_id: 'content-0001', content_version: 2 }] };
  const pending = api.saveCollection({ title: '精选' }, 'collection-1');
  requests[0].success({ statusCode: 404, data: { code: 404, msg: '请移除失效作品后重试', data: detail } });
  await assert.rejects(pending, error => {
    assert.equal(error.statusCode, 404);
    assert.equal(error.code, 404);
    assert.equal(error.data, detail);
    assert.match(error.message, /移除失效作品/);
    return true;
  });
});

test('list cover URLs select bounded variants while detail media keeps original URLs', () => {
  const { api } = loadAPI();
  const id = 'a'.repeat(32), stored = '/api/v1/miniprogram/tracking/media/' + id;
  const fixed = '/api/v1/miniprogram/tracking/project-collections/collection1/versions/2/items/3/media/' + id;
  assert.equal(api.mediaURL(stored, 'cover'), api.ORIGIN + stored + '/cover');
  assert.equal(api.mediaURL(stored, 'private-cover'), api.ORIGIN + stored.replace('/tracking/', '/workbench/') + '/cover');
  assert.equal(api.mediaURL(fixed, 'cover'), api.ORIGIN + fixed + '/cover');
  assert.equal(api.mediaURL(fixed + '/cover', 'cover'), api.ORIGIN + fixed + '/cover');
  assert.equal(api.mediaURL(stored), api.ORIGIN + stored);
  assert.equal(api.mediaURL('https://elsewhere.example/unknown.jpg', 'cover'), '');
});


test('work thumbnails read an immutable public version or the signed private draft without requesting a full video', async () => {
  const { api, downloads } = loadAPI();
  assert.equal(await api.downloadItemPreview({ content_id: 'video-123', content_version: 2 }), 'wxfile://thumb');
  assert.match(downloads[0].url, /tracking\/contents\/video-123\/versions\/2\/share-cover\?format=timeline-cover$/);
  assert.deepEqual(Object.keys(downloads[0].header), []);
  await api.downloadItemPreview({ content_id: 'draft-123', content_version: 0 });
  assert.match(downloads[1].url, /workbench\/contents\/draft-123\/preview-cover$/);
  assert.ok(downloads[1].header.signedPath);
  assert.equal(await api.downloadItemPreview({ content_id: 'deleted-123', available: false }), '');
  assert.equal(downloads.length, 2);
});

test('reader directory uses signed opt-in, immutable positions, scoped covers and the old server fallback', async () => {
  const { api, requests, signatures } = loadAPI(false);
  const tag = 'a'.repeat(64), media = 'b'.repeat(32);
  const read = () => api.readPublishedCollection('collection-1', 2, { reader: true, tag });
  const pending = read();
  const base = '/api/v1/miniprogram/tracking/project-collections/collection-1/versions/2';
  assert.equal(signatures[0].route, base + '?view=reader-v1');
  assert.equal(requests[0].header['X-Collection-Tag'], tag);
  const source = {collection_id:'collection-1', version:2, reader_tag:'c'.repeat(64), reader_rows:[
    null, ['视频', 'video', '2026-12-01T00:00:00Z', media, 320, 480],
    ['图集', 'gallery', null, 'external', 640, 360, 'https://static.jiadilingguang.com/a.jpg'],
    ['文档', 'document', null]
  ]};
  requests[0].success({statusCode:200,data:{code:0,data:source}});
  const result = await pending;
  assert.equal(result.items.length, 4);
  assert.equal(result.items[0].available, false);
  assert.equal(result.items[1].presentation, 'video');
  assert.equal(result.items[1].cover.url, base + '/items/1/media/' + media + '/cover');
  assert.equal(result.items[1].cover.media_id, media);
  assert.equal(result.items[2].cover.url, 'https://static.jiadilingguang.com/a.jpg');
  assert.equal(result.items[3].cover, undefined);
  assert.equal(result.reader_rows, undefined);
  const legacy = {collection_id:'collection-1', version:2, items:[{available:true,title:'旧服务'}]};
  const fallback = read();
  requests[1].success({statusCode:200,data:{code:0,data:legacy}});
  assert.equal(await fallback, legacy);
});

test('column reader keeps chapter positions, negative and missing timestamps, legacy URLs and format fallback', async () => {
  const { api, requests } = loadAPI(false);
  const pending = api.readPublishedCollection('collection-1', 2, { reader: true });
  const first = Date.parse('2026-11-01T00:01:00.123Z');
  const base = '/api/v1/miniprogram/tracking/project-collections/collection-1/versions/2';
  const source = {collection_id:'collection-1', version:2, reader_tag:'c'.repeat(64), layout:'chapters',
    chapters:[{title:'第一章',start:0,count:4}], reader_columns:{
      styles:[['video',320,480],['article']], media:['','media-one','','media-two'],
      rows:[null,['视频',0,first],['文章',1,null],['又一条',0,-120000,'https://static.jiadilingguang.com/old.jpg']],
    }};
  requests[0].success({statusCode:200,data:{code:0,data:source}});
  const result = await pending;
  assert.equal(requests[0].header['X-Collection-Format'], 'columns-v1');
  assert.equal(result.reader_columns, undefined);
  assert.deepEqual(result.chapters, source.chapters);
  assert.equal(result.items.length, 4);
  assert.equal(result.items[0].available, false);
  assert.equal(result.items[1].presentation, 'video');
  assert.equal(result.items[1].cover.url, base+'/items/1/media/media-one/cover');
  assert.equal(result.items[1].cover.width, 320);
  assert.equal(Date.parse(result.items[1].published_at), first);
  assert.equal(result.items[2].cover, undefined);
  assert.equal(result.items[2].published_at, null);
  assert.equal(result.items[3].cover.url, 'https://static.jiadilingguang.com/old.jpg');
  assert.equal(Date.parse(result.items[3].published_at), first-120000);
});
