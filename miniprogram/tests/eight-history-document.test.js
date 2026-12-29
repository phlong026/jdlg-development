'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { load, mount, settle } = require('./eight-history-runtime');

// Use the real preview, media and transport functions. Control only the signing
// fixture and the point at which WeChat delivers each asynchronous response.
function documentReader(extension) {
  const storage = { token: 'one' }, downloads = [], opens = [], reads = [];
  let definition, source = 'first', revision = 1;
  const wx = {
    getStorageSync: key => storage[key] || '', hideShareMenu() {},
    request(request) {
      const path = request.header.signedPath;
      const [id, preview] = path.split('/contents/')[1].split('/');
      reads.push([storage.token, path]);
      const data = preview ? { total_pages: 1, title: id } : {
        content_id: id, type: 'document', body_format: 'document_v1', revision,
        status: 'published', version: 2, owner_id: storage.token,
        media: [{ kind: 'document', media_id: source + '/原件', title: '方案.PDF' }],
      };
      request.success({ statusCode: 200, data: { code: 0, data } });
    },
    downloadFile: request => downloads.push(request),
    openDocument: options => opens.push(options),
  };
  const api = load('utils/phase3-api.js', { wx }, { './parameter': {
    generateRequestParams: (token, body, signedPath) => ({ token, signedPath }),
    paramsToHeaders: data => data,
  } });
  load('pages/documentpreview/documentpreview.' + extension,
    { wx, Page: value => { definition = value; } }, { '../../utils/phase3-api': api });
  const page = mount(definition);
  const finish = (i, filePath) => downloads[i].success({ statusCode: 200, tempFilePath: filePath });
  return { page, storage, opens, reads, downloads, finish, replace: id => { source = id; revision++; } };
}

async function display(h, id) {
  const i = h.downloads.length;
  h.page.onLoad({ id });
  const showing = h.page.onShow();
  await settle();
  assert.equal(h.downloads[i].header.signedPath, '/api/v1/miniprogram/workbench/contents/' + id + '/document-preview/pages/1');
  h.finish(i, 'wxfile://' + id + '.jpg');
  await showing;
  assert.equal(h.page.data.pages[0].local_path, 'wxfile://' + id + '.jpg');
}

test('同账号换文档或退到后台后，旧打开器的延迟失败不能覆盖当前页面', async () => {
  for (const extension of ['js', 'ts']) {
    for (const action of ['replace', 'hide', 'switch-account', 'retry']) {
      const h = documentReader(extension);
      await display(h, 'old');
      const opening = h.page.openOriginal();
      await settle();
      h.finish(1, 'wxfile://old.pdf');
      await opening;
      assert.equal(h.opens[0].filePath, 'wxfile://old.pdf');
      assert.equal(h.opens[0].fileType, 'pdf');
      assert.equal(h.opens[0].showMenu, false);
      if (action !== 'retry') h.page.onHide();
      if (action === 'switch-account') h.storage.token = 'two';
      if (action === 'replace' || action === 'switch-account') await display(h, 'new');
      const retry = action === 'retry' && h.page.openOriginal();
      h.opens[0].fail();
      assert.equal(h.page.data.originalError, '', extension + ' ' + action);
      if (action === 'hide') await display(h, 'new');
      const current = retry || h.page.openOriginal();
      await settle();
      h.finish(h.downloads.length - 1, 'wxfile://new.pdf');
      await current;
      assert.equal(h.opens.length, 2);
      h.opens[1].fail();
      assert.equal(h.page.data.originalError, '原文件无法打开，请稍后重试');
      assert.equal(h.page.data.pages[0].local_path, retry ? 'wxfile://old.jpg' : 'wxfile://new.jpg');
    }
  }
});

test('切号后原文件下载与首图跨次返回，旧账号不能打开文件或覆盖现有预览', async () => {
  for (const extension of ['js', 'ts']) {
    const h = documentReader(extension);
    h.page.onLoad({ id: 'same' });
    const stalePage = h.page.onShow();
    await settle();
    const staleFile = h.page.openOriginal();
    await settle();
    assert.deepEqual(h.downloads.map(r => r.header.token), ['one', 'one']);
    h.page.onHide();
    h.storage.token = 'two';
    await display(h, 'same');
    assert.equal(h.downloads[2].header.token, 'two');
    h.finish(1, 'wxfile://stale.pdf');
    h.downloads[0].success({ statusCode: 403 });
    await Promise.all([staleFile, stalePage]);
    assert.deepEqual(h.opens, []);
    assert.equal(h.page.data.ownerID, 'two');
    assert.equal(h.page.data.pages[0].local_path, 'wxfile://same.jpg');
    assert.equal(h.page.data.accessDenied, false);
    assert.equal(h.page.data.originalAction, '');
    assert.equal(h.page.data.originalError, '');
  }
});

test('原文件超时后重新获取来源，重试遭到拒绝时清空预览并关闭分享', async () => {
  for (const extension of ['js', 'ts']) {
    const h = documentReader(extension);
    await display(h, 'same');
    const first = h.page.openOriginal();
    await settle();
    h.downloads[1].fail({ errMsg: 'downloadFile:fail timeout' });
    await first;
    assert.match(h.page.data.originalError, /超时/);
    assert.equal(h.page.data.accessDenied, false);
    h.replace('changed');
    const retry = h.page.openOriginal();
    await h.page.openOriginal();
    await settle();
    assert.equal(h.reads.length, 4);
    assert.equal(h.downloads.length, 3);
    for (const [i, id] of [[1, 'first'], [2, 'changed']]) {
      const request = h.downloads[i];
      const expected = '/api/v1/miniprogram/workbench/media/' + encodeURIComponent(id + '/原件');
      assert.equal(request.header.signedPath, expected);
      assert.equal(new URL(request.url).pathname, expected);
    }
    h.downloads[2].success({ statusCode: 403, data: { msg: '授权已撤销' } });
    await retry;
    assert.equal(h.page.data.accessDenied, true);
    assert.equal(h.page.data.error, '授权已撤销');
    assert.equal(h.page.data.ownerID, '');
    assert.equal(h.page.data.pages.length, 0);
    await h.page.openOriginal();
    await h.page.shareDocumentWithCustomer();
    assert.equal(h.reads.length, 4);
    assert.equal(h.downloads.length, 3);
    assert.deepEqual(h.opens, []);
  }
});
