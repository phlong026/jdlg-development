'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');

const sharing = require('../miniprogram/utils/document-customer-share');

const document = (overrides = {}) => ({
  content_id: 'document-one', owner_id: 'owner-a', type: 'document', body_format: 'document_v1',
  body: '{"schema":1,"media_id":"asset-one"}', title: '庭院方案', rights: 'own', tags: [],
  media: [{ media_id: 'asset-one', kind: 'document' }], revision: 2, version: 0, status: 'draft',
  ...overrides,
});

test('a private document becomes one stable published reader version', async () => {
  const calls = [];
  const current = document();
  const api = {
    getContent: async id => { calls.push(['get', id]); return current; },
    previewContent: async (id, revision, timeout) => { calls.push(['preview', id, revision, timeout]); return { preview_token: 'preview-one' }; },
    mutationKey: prefix => prefix + '-key',
    publishContent: async (id, revision, token, key) => {
      calls.push(['publish', id, revision, token, key]);
      return { content: document({ status: 'published', version: 1, revision: 3 }) };
    },
  };
  const result = await sharing.ensureDocumentPublished(api, current, () => true);
  assert.equal(result.version, 1);
  assert.deepEqual(calls, [
    ['get', 'document-one'], ['preview', 'document-one', 2, 60000],
    ['publish', 'document-one', 2, 'preview-one', 'document-customer-share-key'],
  ]);
  assert.equal(sharing.documentReaderURL(result), '/pages/contentreader/contentreader?content_id=document-one&content_version=1');
});

test('an already published document reuses its immutable version', async () => {
  const calls = [];
  const published = document({ status: 'published', version: 4, revision: 7 });
  const result = await sharing.ensureDocumentPublished({
    getContent: async () => { calls.push('get'); return published; },
    previewContent: async () => { calls.push('preview'); },
  }, published, () => true);
  assert.equal(result.version, 4);
  assert.deepEqual(calls, ['get']);
});

test('a retry after a lost publish response discovers and reuses the published version', async () => {
  const calls = [];
  const published = document({ status: 'published', version: 1, revision: 3 });
  const result = await sharing.ensureDocumentPublished({
    getContent: async () => published,
    previewContent: async () => { calls.push('preview'); },
  }, document({ status: 'draft', version: 0, revision: 2 }), () => true);
  assert.equal(result.version, 1);
  assert.deepEqual(calls, []);
});

test('a revoked document cannot silently open a new customer card', async () => {
  const calls = [];
  const revoked = document({ status: 'revoked', version: 2, revision: 6 });
  const api = {
    getContent: async () => revoked,
    previewContent: async () => { calls.push('preview'); },
  };
  await assert.rejects(sharing.ensureDocumentPublished(api, revoked, () => true), /重新上传/);
  assert.deepEqual(calls, []);
});

test('stale callbacks and a mismatched document identity cannot publish', async () => {
  await assert.rejects(sharing.ensureDocumentPublished({
    getContent: async () => document({ owner_id: 'owner-b' }),
  }, document(), () => true), /已更新/);
  const result = await sharing.ensureDocumentPublished({ getContent: async () => document() }, document(), () => false);
  assert.equal(result, undefined);
});

test('confirmation stays bound to the exact document revision', async () => {
  await assert.rejects(sharing.ensureDocumentPublished({
    getContent: async () => document({ revision: 3 }),
  }, document({ revision: 2 }), () => true), /已更新/);
});
