'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ORIGIN = 'https://api.jiadilingguang.com';
const tick = () => new Promise(resolve => setImmediate(resolve));
const artifact = { artifact_id: 'art_' + 'a'.repeat(32), child_task_no: 'agt_' + 'b'.repeat(28), image_index: 2, download_image_index: 1, preview_url: 'https://example.invalid/watermarked.png' };

function harness(extension, config = {}) {
  const calls = { requests: [], downloads: [], albums: [], states: [], modals: [], settings: [], saved: 0, aborts: 0 };
  const storage = { token: 'download-token', device_fingerprint: 'device-fixture' };
  let visible = true;
  const auth = {
    generateRequestParams(token, body, apiPath, device) { return { token, 'token-signature': 'token-signature', sin: JSON.stringify(body), 'md5-signature': apiPath, pass: device, tm: 'timestamp' }; },
    paramsToHeaders: value => value,
  };
  const verified = { enterprise_wechat_verified: true, enterprise_wechat_contact: 'verified-contact' };
  const wx = {
    getStorageSync: key => storage[key],
    request(options) {
      calls.requests.push(options);
      if (config.holdRequest && options.url.endsWith(config.holdRequest)) return { abort() { calls.aborts++; } };
      let data = options.url.endsWith('/download-config') ? (config.authorized === false ? { enterprise_wechat_verified: false, enterprise_wechat_bind_ticket: 'bind-ticket' } : verified)
        : options.url.endsWith('/verify-phone') ? (config.verifyFails ? { enterprise_wechat_verified: false } : verified)
        : { url: 'https://example.invalid/private-original-signed' };
      if (config.denyPermission && options.url.endsWith('/download-original')) options.success({ statusCode: 403, data: { code: 403 } });
      else options.success({ statusCode: 200, data: { code: 0, data } });
      return { abort() { calls.aborts++; } };
    },
    downloadFile(options) {
      calls.downloads.push(options);
      if (!config.holdDownload) options.success({ statusCode: config.fileStatus || 200, tempFilePath: '/tmp/owned-original.png' });
      return { abort() { calls.aborts++; } };
    },
    saveImageToPhotosAlbum(options) {
      calls.albums.push(options);
      if (config.albumDenied) options.fail({ errMsg: 'saveImageToPhotosAlbum:fail auth deny' });
      else options.success();
    },
    showModal: options => calls.modals.push(options), openSetting: options => calls.settings.push(options),
  };
  const module = { exports: {} };
  let source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/agent-download.' + extension), 'utf8');
  if (extension === 'ts') source = source.replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  vm.runInNewContext(source, { module, wx, require: name => { assert.equal(name, './parameter'); return auth; } });
  const controller = module.exports.createAgentDownload({ isCurrent: () => visible, onState: state => calls.states.push({ ...state }), onSaved: () => calls.saved++ });
  return { controller, calls, storage, hide() { visible = false; controller.close(); } };
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: original image uses complete-list index and independently signs the full proxy query`, async () => {
    const h = harness(extension); await h.controller.save(artifact);
    assert.equal(h.calls.requests.length, 2); assert.equal(h.calls.downloads.length, 1); assert.equal(h.calls.albums.length, 1);
    const check = h.calls.requests[1];
    assert.equal(check.data.task_no, artifact.child_task_no); assert.equal(check.data.image_index, 1);
    const download = h.calls.downloads[0], expectedPath = '/api/v1/miniprogram/user/ai/task/download-original-file?task_no=' + artifact.child_task_no + '&image_index=1';
    assert.equal(download.url, ORIGIN + expectedPath); assert.equal(download.header['md5-signature'], expectedPath); assert.equal(download.header.sin, '{}');
    assert.equal(download.header.token, h.storage.token); assert.equal(download.header.pass, 'device-fixture');
    for (const key of ['token', 'token-signature', 'sin', 'md5-signature', 'pass', 'tm']) assert.ok(download.header[key]);
    assert.notEqual(download.url, artifact.preview_url); assert.equal(h.calls.albums[0].filePath, '/tmp/owned-original.png'); assert.equal(h.calls.saved, 1);
  });

  test(`${extension}: unverified user must authorize phone; cancelled authorization never downloads and pending image remains selected`, async () => {
    const h = harness(extension, { authorized: false }); await h.controller.save(artifact);
    assert.equal(h.calls.downloads.length, 0); assert.ok(h.calls.states.some(state => state.downloadAuthOpen === true));
    await h.controller.authorizePhone(''); assert.equal(h.calls.requests.length, 1); assert.equal(h.calls.albums.length, 0);
    await h.controller.authorizePhone('phone-one-time-code');
    const verify = h.calls.requests.find(item => item.url.endsWith('/verify-phone'));
    assert.deepEqual(JSON.parse(JSON.stringify(verify.data)), { code: 'phone-one-time-code', ticket: 'bind-ticket' });
    assert.equal(h.calls.downloads.length, 1); assert.match(h.calls.downloads[0].url, /image_index=1$/); assert.equal(h.calls.saved, 1);
  });

  test(`${extension}: failed phone verification and rejected permission/file cannot save preview or original`, async () => {
    const verify = harness(extension, { authorized: false, verifyFails: true }); await verify.controller.save(artifact); await verify.controller.authorizePhone('code');
    assert.equal(verify.calls.downloads.length, 0); assert.equal(verify.calls.albums.length, 0);
    const permission = harness(extension, { denyPermission: true }); await permission.controller.save(artifact); assert.equal(permission.calls.downloads.length, 0); assert.equal(permission.calls.albums.length, 0);
    const file = harness(extension, { fileStatus: 401 }); await file.controller.save(artifact); assert.equal(file.calls.albums.length, 0); assert.equal(file.calls.saved, 0);
  });

  test(`${extension}: hide or token change during download invalidates stale completion before album side effect`, async () => {
    for (const action of ['hide', 'token']) {
      const h = harness(extension, { holdDownload: true }); const save = h.controller.save(artifact); await tick();
      assert.equal(h.calls.downloads.length, 1);
      if (action === 'hide') h.hide(); else h.storage.token = 'different-account-token';
      h.calls.downloads[0].success({ statusCode: 200, tempFilePath: '/tmp/stale-original.png' }); await save;
      assert.equal(h.calls.albums.length, 0); assert.equal(h.calls.saved, 0);
      if (action === 'hide') assert.ok(h.calls.aborts > 0);
    }
  });

  test(`${extension}: close during permission lookup never starts later download; repeated taps share one active attempt`, async () => {
    const h = harness(extension, { holdRequest: '/download-original' }); const save = h.controller.save(artifact); await tick();
    await h.controller.save(artifact); assert.equal(h.calls.requests.length, 2);
    h.controller.close(); h.calls.requests[1].success({ statusCode: 200, data: { code: 0, data: { url: 'https://example.invalid/raw' } } }); await save;
    assert.equal(h.calls.downloads.length, 0); assert.equal(h.calls.albums.length, 0);
  });

  test(`${extension}: album denial requires explicit settings action and invalid download identifiers never call APIs`, async () => {
    const h = harness(extension, { albumDenied: true }); await h.controller.save(artifact);
    assert.equal(h.calls.saved, 0); assert.equal(h.calls.modals.length, 1); assert.equal(h.calls.settings.length, 0);
    h.calls.modals[0].success({ confirm: true }); assert.equal(h.calls.settings.length, 1);
    const invalid = harness(extension); await invalid.controller.save({ ...artifact, child_task_no: 'run_' + 'a'.repeat(32) }); await invalid.controller.save({ ...artifact, download_image_index: 3 });
    assert.equal(invalid.calls.requests.length, 0); delete invalid.storage.token; await invalid.controller.save(artifact); assert.equal(invalid.calls.requests.length, 0);
  });
}
