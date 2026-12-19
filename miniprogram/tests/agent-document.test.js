'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ORIGIN = 'https://api.jiadilingguang.com';
const doc = { document_no: 'doc_' + 'a'.repeat(32), title: '黄总私宅方案', version_no: 2 };

function harness(extension, config = {}) {
  const calls = { requests: [], downloads: [], opened: [], states: [] };
  const storage = { token: 'doc-token', device_fingerprint: 'device-fixture' };
  let visible = true;
  const auth = {
    generateRequestParams(token, body, apiPath, device) { return { token, 'token-signature': 'sig', sin: JSON.stringify(body), 'md5-signature': apiPath, pass: device, tm: 'ts' }; },
    paramsToHeaders: value => value,
  };
  const verified = { enterprise_wechat_verified: true, enterprise_wechat_contact: 'contact' };
  const wx = {
    getStorageSync: key => storage[key],
    request(options) {
      calls.requests.push(options);
      let data = options.url.endsWith('/download-config') ? (config.authorized === false ? { enterprise_wechat_verified: false, enterprise_wechat_bind_ticket: 'bind' } : verified)
        : options.url.endsWith('/verify-phone') ? (config.verifyFails ? { enterprise_wechat_verified: false } : verified) : {};
      options.success({ statusCode: config.deny ? 403 : 200, data: { code: config.deny ? 403 : 0, data } });
      return { abort() {} };
    },
    downloadFile(options) {
      calls.downloads.push(options);
      if (config.fileFail) options.success({ statusCode: 404 });
      else options.success({ statusCode: 200, tempFilePath: '/tmp/owned.pdf' });
      return { abort() {} };
    },
    openDocument(options) { calls.opened.push(options); options.success(); },
  };
  const module = { exports: {} };
  let source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/agent-document.' + extension), 'utf8');
  if (extension === 'ts') source = source.replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  vm.runInNewContext(source, { module, wx, require: name => { assert.equal(name, './parameter'); return auth; } });
  const controller = module.exports.createAgentDocumentViewer({ isCurrent: () => visible, onState: state => calls.states.push({ ...state }) });
  return { controller, calls, storage, hide() { visible = false; controller.close(); } };
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: opens the authorized PDF in WeChat viewer and signs the full proxy path`, async () => {
    const h = harness(extension);
    await h.controller.open(doc);
    assert.equal(h.calls.requests.length, 1);
    assert.equal(h.calls.downloads.length, 1);
    assert.equal(h.calls.opened.length, 1);
    const expected = '/api/v1/miniprogram/agent/task/download-document-file?document_no=' + doc.document_no;
    assert.equal(h.calls.downloads[0].url, ORIGIN + expected);
    assert.equal(h.calls.downloads[0].header['md5-signature'], expected);
    assert.equal(h.calls.opened[0].filePath, '/tmp/owned.pdf');
    assert.equal(h.calls.opened[0].fileType, 'pdf');
  });

  test(`${extension}: unverified user must authorize phone before downloading`, async () => {
    const h = harness(extension, { authorized: false });
    await h.controller.open(doc);
    assert.equal(h.calls.downloads.length, 0);
    assert.ok(h.calls.states.some(s => s.documentAuthOpen === true));
    await h.controller.open(doc);
    assert.equal(h.calls.downloads.length, 0);
    await h.controller.authorizePhone('');
    assert.equal(h.calls.requests.length, 2); // the second open() already fetched config
    await h.controller.authorizePhone('phone-code');
    const verify = h.calls.requests.find(r => r.url.endsWith('/verify-phone'));
    assert.equal(verify.data.code, 'phone-code');
    assert.equal(h.calls.downloads.length, 1);
    assert.equal(h.calls.opened.length, 1);
  });

  test(`${extension}: rejects invalid document number without any request`, async () => {
    const h = harness(extension);
    await h.controller.open({ document_no: '../secret' });
    assert.equal(h.calls.requests.length, 0);
    assert.equal(h.calls.downloads.length, 0);
    assert.ok(h.calls.states.some(s => /无效/.test(s.documentError || '')));
  });

  test(`${extension}: download failure never calls openDocument`, async () => {
    const h = harness(extension, { fileFail: true });
    await h.controller.open(doc);
    assert.equal(h.calls.opened.length, 0);
    assert.ok(h.calls.states.some(s => /无法|失败/.test(s.documentError || '')));
  });
}
