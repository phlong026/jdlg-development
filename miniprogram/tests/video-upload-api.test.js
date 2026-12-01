'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

test('video upload API sends an in-memory multipart part with the existing signed contract', async () => {
  const calls = [];
  const signatures = [];
  const sandbox = {
    module: { exports: {} },
    require: () => ({
      generateRequestParams(_token, body, path) {
        signatures.push({ body, path });
        return { path };
      },
      paramsToHeaders: params => ({ signed: params.path }),
    }),
    wx: {
      getStorageSync: () => 'session',
      request(options) {
        calls.push(options);
        options.success({ statusCode: 200, data: { code: 0, data: { upload_id: 'session-one' } } });
      },
      uploadFile() { assert.fail('video parts must not depend on a temporary file') },
    },
  };
  const context = vm.createContext(sandbox);
  // DevTools' native Uint8Array implementation lacks this static method.
  vm.runInContext('Uint8Array.from = undefined;', context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../miniprogram/utils/phase3-api.js'), 'utf8'), context);
  const api = sandbox.module.exports;

  await api.beginVideoUpload({ size: 1000000000, fingerprint: 'a'.repeat(40), owner_id: 'owner' });
  await api.videoUploadStatus('session-one');
  const bytes = Uint8Array.of(0, 255, 13, 10, 128);
  await api.uploadVideoPart('session-one', 0, bytes.buffer);
  await api.completeVideoUpload('session-one');

  assert.equal(calls[0].data.size, 1000000000);
  const request = calls[2];
  assert.equal(request.method, 'POST');
  assert.equal(request.header.signed, '/api/v1/miniprogram/workbench/media-uploads/session-one/parts/0');
  assert.equal(JSON.stringify(signatures[2].body), '{}');
  const [, boundary] = /^multipart\/form-data; boundary=([a-z0-9-]+)$/i.exec(request.header['Content-Type']);
  const prefix = Buffer.from('--' + boundary + '\r\n' +
    'Content-Disposition: form-data; name="file"; filename="chunk.part"\r\n' +
    'Content-Type: application/octet-stream\r\n\r\n');
  const suffix = Buffer.from('\r\n--' + boundary + '--\r\n');
  assert.deepEqual(Buffer.from(request.data), Buffer.concat([prefix, Buffer.from(bytes), suffix]));
  assert.match(calls[3].url, /session-one\/complete$/);
});
