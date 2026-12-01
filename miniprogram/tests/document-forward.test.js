'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { forwardOriginalDocument } = require('../miniprogram/utils/document-forward');

function setup() {
  const calls = [], messages = [];
  const asset = { kind: 'document', media_id: 'asset-1', title: '原始方案.PDF', mime: 'application/pdf' };
  const item = { content_id: 'content-1', owner_id: 'designer-a', title: '客户方案' };
  const doc = { ...item, type: 'document', media: [asset] };
  const api = {
    async getContent(id) { calls.push(['detail', id]); return doc; },
    async downloadWorkbenchMedia(id, options) { calls.push(['download', id]); options.onProgress(24); return 'wxfile://tmp-1'; },
  };
  const platform = {
    shareFileMessage(args) { calls.push(['share', args.filePath, args.fileName]); args.success(); },
    openDocument(args) { calls.push(['open', args.filePath, args.fileType, args.showMenu]); args.success(); },
    showModal(args) { calls.push(['modal', args.title, args.confirmText]); args.success({ confirm: true }); },
    showToast(args) { calls.push(['toast', args.title]); },
  };
  const context = { api, item, platform, isCurrent: () => true, onStatus: message => messages.push(message) };
  return { calls, messages, doc, context };
}

test('private transfer reports progress and sends the unchanged original filename', async () => {
  const { context, calls, messages } = setup();
  await forwardOriginalDocument(context);
  assert.deepEqual(calls, [['detail', 'content-1'], ['download', 'asset-1'], ['share', 'wxfile://tmp-1', '原始方案.PDF']]);
  assert.ok(messages.some(message => message.includes('24%')));
  assert.equal(messages.at(-1), '');
});

test('download retry checks current management rights again and stops on revocation', async () => {
  const { context, calls, doc } = setup();
  let reads = 0;
  context.api.getContent = async () => ++reads === 1 ? doc : { ...doc, read_only: true };
  context.api.downloadWorkbenchMedia = async () => { throw new Error('连接超时'); };
  await forwardOriginalDocument(context);
  assert.equal(reads, 2);
  assert.match(calls[0][1], /下载/);
  assert.ok(!calls.some(([stage]) => ['open', 'share'].includes(stage)));
});

test('native share failure offers the already downloaded file in the menu-enabled document viewer', async () => {
  const { context, calls } = setup();
  context.platform.shareFileMessage = ({ fail }) => fail({ errMsg: 'shareFileMessage:fail denied' });
  await forwardOriginalDocument(context);
  assert.equal(calls.filter(([stage]) => stage === 'download').length, 1);
  assert.ok(calls.some(([stage,title]) => stage === 'modal' && title.includes('转发')));
  assert.deepEqual(calls.at(-1), ['open', 'wxfile://tmp-1', 'pdf', true]);
});

test('source change while fallback is open prevents showing the old file', async () => {
  const { context, calls, doc } = setup();
  context.platform.shareFileMessage = ({ fail }) => fail({ errMsg: 'shareFileMessage:fail' });
  context.platform.showModal = ({ success }) => { doc.media = [{ ...doc.media[0], media_id: 'asset-2' }]; success({ confirm: true }); };
  await forwardOriginalDocument(context);
  assert.ok(!calls.some(([stage]) => stage === 'open'));
});

test('WeChat cancellation exits quietly; unsupported native share offers the viewer', async () => {
  const cancelled = setup();
  cancelled.context.platform.shareFileMessage = ({ fail }) => fail({ errMsg: 'shareFileMessage:fail cancel' });
  await forwardOriginalDocument(cancelled.context);
  assert.ok(!cancelled.calls.some(([stage]) => ['modal', 'toast', 'open'].includes(stage)));
  const unsupported = setup();
  delete unsupported.context.platform.shareFileMessage;
  await forwardOriginalDocument(unsupported.context);
  assert.deepEqual(unsupported.calls.at(-1), ['open', 'wxfile://tmp-1', 'pdf', true]);
});

test('an account change during download suppresses stale UI and prevents transferring the file', async () => {
  const { context, calls, messages } = setup();
  let active = true;
  context.isCurrent = () => active;
  context.api.downloadWorkbenchMedia = async (_, { onProgress }) => { active = false; onProgress(42); return '/stale.pdf'; };
  await forwardOriginalDocument(context);
  assert.ok(!messages.some(message => message.includes('42%')));
  assert.deepEqual(calls, [['detail', 'content-1']]);
});

test('private original download preserves HTTP status, reports native progress and allows a larger transfer timeout', async () => {
  let download, progress, request;
  const wx = {
    getStorageSync: () => 'session',
    downloadFile(options) { download = options; return { onProgressUpdate(fn) { progress = fn; } }; },
    request(options) { request = options; options.success({ statusCode: 200, data: { code: 0 } }); },
  };
  const module = { exports: {} };
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/phase3-api.js'), 'utf8');
  vm.runInNewContext(source, { module, exports: module.exports, wx, require() { return { paramsToHeaders: args => args, generateRequestParams: token => ({ token }) }; } });
  const api = module.exports;
  const seen = [];
  const read = api.downloadWorkbenchMedia('a/b', { timeout: 120000, onProgress: value => seen.push(value) });
  assert.equal(download.timeout, 120000);
  assert.equal(download.header.token, 'session');
  assert.ok(download.url.endsWith('/workbench/media/a%2Fb'));
  progress({ progress: 20 });
  assert.deepEqual(seen, [20]);
  download.success({ statusCode: 403 });
  await assert.rejects(read, error => error.statusCode === 403);
  const timeout = api.downloadWorkbenchMedia('asset', { timeout: 120000 });
  download.fail({ errMsg: 'downloadFile:fail timeout' });
  await assert.rejects(timeout, /超时/);
  await api.previewContent('doc', 5, 60000);
  assert.equal(request.timeout, 60000);
  await api.previewContent('note', 2);
  assert.equal(request.timeout, 10000);
});
