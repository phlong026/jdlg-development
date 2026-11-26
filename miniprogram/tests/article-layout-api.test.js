'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const HEADER = 'X-JDLG-Article-Layout';

function loadAPI(file, token = 'test-session') {
  const requests = [];
  const module = { exports: {} };
  vm.runInNewContext(readFileSync(path.join(__dirname, '../miniprogram/utils', file), 'utf8'), {
    module,
    wx: {
      getStorageSync: key => key === 'token' ? token : '',
      request(request) {
        requests.push(request);
        request.success({ statusCode: 200, data: { code: 0, data: {} } });
      },
    },
    require(name) {
      assert.match(name, /parameter$/);
      return {
        generateRequestParams: (session, _body, route) => ({ session, route }),
        paramsToHeaders: ({ session, route }) => ({ 'signed-session': session, 'signed-path': route }),
      };
    },
  });
  return { api: module.exports, requests };
}

test('article draft detail, managed version, preview and save advertise background layout', async () => {
  const { api, requests } = loadAPI('phase3-api.js');
  await api.getContent('article-0001');
  await api.getManagedContentVersion('article-0001', 2);
  await api.previewContent('article-0001', 5);
  await api.saveContent({ title: '草稿标题', expected_revision: 5 }, 'article-0001');
  await api.request(api.WORKBENCH + '/contents/article-0001', 'GET', {}, { order: 'original layout' });
  await api.workbenchContext();

  assert.deepEqual(requests.map(req => [req.method, req.header[HEADER]]), [
    ['GET', 'backgrounds-v1'],
    ['GET', 'backgrounds-v1'],
    ['POST', 'backgrounds-v1'],
    ['PATCH', 'backgrounds-v1'],
    ['GET', 'backgrounds-v1'],
    ['GET', undefined],
  ]);
  assert.equal(requests[4].header['signed-path'], api.WORKBENCH + '/contents/article-0001?order=original%20layout');
  assert.ok(requests.every(req => req.header['signed-session'] === 'test-session'));
});

test('public article and collection article reads advertise background layout independently of login', async () => {
  const article = '/contents/article-0001/versions/2';
  const collectionArticle = '/project-collections/collection-0001/versions/3/items/0/content';
  for (const token of ['', 'test-session']) {
    const { api, requests } = loadAPI('tracking/api.js', token);
    await api.request(article, 'GET', {}, undefined, true);
    await api.request(collectionArticle, 'GET', {}, undefined, true);
    await api.request('/project-collections/collection-0001/versions/3/items/0', 'GET', {}, undefined, true);
    await api.request('/config');
    assert.deepEqual(requests.map(req => req.header[HEADER]), ['backgrounds-v1', 'backgrounds-v1', undefined, undefined]);
    assert.equal(requests[0].header['signed-path'], token ? api.ROOT + article : undefined);
    assert.equal(requests[1].header['signed-path'], token ? api.ROOT + collectionArticle : undefined);
  }
});
