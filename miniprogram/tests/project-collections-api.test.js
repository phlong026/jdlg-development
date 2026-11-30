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
  const module = { exports: {} };
  const wx = {
    getStorageSync: key => ({ token: 'designer-session', device_fingerprint: 'known-device' })[key] || '',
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
  return { api: module.exports, requests, signatures };
}

test('collection API signs management and published-reader calls', async () => {
  const { api, requests, signatures } = loadAPI();
  await api.listCandidates({ cursor: 'next page', limit: 20 });
  await api.saveCollection({ title: '案例合集', owner_id: 'owner-a', items: [] });
  await api.previewCollection('collection-1', 3);
  await api.publishCollection('collection-1', 3, 'preview-token', 'publish-key');
	await api.deleteCollection('collection-1', 4);
  await api.dissolveCollection('collection-1', 5);
  await api.reorderCollection('collection-1', 6, -1);
  await api.readPublishedCollection('collection-1', 2);
  await api.openPublishedItem('collection-1', 2, 0);

	assert.equal(signatures.length, 9);
  assert.equal(signatures[0].route, '/api/v1/miniprogram/workbench/project-collections/candidates?cursor=next%20page&limit=20');
  assert.equal(signatures[0].device, 'known-device');
	assert.match(requests[4].url, /\/workbench\/project-collections\/collection-1\/delete$/);
	assert.equal(requests[4].method, 'POST');
	assert.deepEqual(JSON.parse(JSON.stringify(requests[4].data)), { expected_revision: 4 });
  assert.match(requests[5].url, /\/workbench\/project-collections\/collection-1\/dissolve$/);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[5].data)), { expected_revision: 5 });
  assert.match(requests[6].url, /\/workbench\/project-collections\/collection-1\/reorder$/);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[6].data)), { expected_revision: 6, direction: -1 });
  assert.equal(requests[7].header.token, 'designer-session');
  assert.equal(requests[8].header.token, 'designer-session');
  assert.match(requests[7].url, /\/tracking\/project-collections\/collection-1\/versions\/2$/);
  assert.match(requests[8].url, /\/items\/0$/);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[3].data)), {
    expected_revision: 3,
    preview_token: 'preview-token',
    idempotency_key: 'publish-key',
  });
});

test('collection API exposes the server message and status for conflict recovery', async () => {
  const { api, requests } = loadAPI(false);
  const pending = api.getCollection('collection-1');
  requests[0].success({ statusCode: 409, data: { code: 409, msg: '合集已更新，请重新读取' } });
  await assert.rejects(pending, error => error.statusCode === 409 && /重新读取/.test(error.message));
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
