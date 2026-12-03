'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');
const { buildContentPresentation } = require('../miniprogram/utils/content-presentation');
const root = path.resolve(__dirname, '../miniprogram');
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const editorHint = '链接导入的可编辑草稿，请在发布前核对正文、排版和媒体。';

test('reader release carries its shared template with the page', () => {
  const source = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8');
  assert.match(source.split('\n')[0], /^<block wx:if=/);
  assert.ok(source.includes('<template name="content-presentation">'));
  for (const file of ['../project.config.json', 'project.config.json']) {
    const config = JSON.parse(fs.readFileSync(path.join(root, file)));
    assert.ok(config.packOptions.include.some(rule => rule.type === 'file' && rule.value === 'components/content-presentation/content-presentation.wxml'));
  }
});

test('published rendering hides the import editor hint but preserves actual source attribution', () => {
  const content = { title: '乡墅方案', body_format: 'plain', body: '完整方案正文', source_note: editorHint };
  assert.equal(buildContentPresentation(content, [], {}).sourceNote, '');
  assert.equal(buildContentPresentation({ ...content, source_note: '摄影：设计团队' }, [], {}).sourceNote, '摄影：设计团队');
  assert.equal(content.source_note, editorHint, 'published record is never rewritten');
});

test('native shared reader displays title and body before analytics and never exposes editor guidance', { skip: !fs.existsSync(compiler) }, () => {
  const file = './pages/contentreader/contentreader.wxml';
  const source = execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  const runtime = { window: {}, console }; vm.createContext(runtime); vm.runInContext(source, runtime);
  const render = runtime.$gwx(file);
  const content = { title: '乡墅方案标题', body_format: 'plain', body: '房屋方案完整正文', source_note: editorHint, source_url: 'https://example.test/original' };
  const data = { __profileAccessMounted: true, loading: false, contentReady: true, content, presentationView: buildContentPresentation(content, [], {}), consentAvailable: true, consentChoicePending: true, consentNotice: '访问分析说明', guideVisible: true };
  const output = JSON.stringify(render(data));
  assert.match(output, /乡墅方案标题/); assert.match(output, /房屋方案完整正文/);
  assert.ok(output.indexOf('房屋方案完整正文') < output.indexOf('访问分析说明'));
  assert.doesNotMatch(output, /链接导入的可编辑草稿|请在发布前核对/);
  assert.doesNotMatch(output, /复制原文/, '分享阅读页不再展示内容来源块');
  assert.match(output, /"openType":"share"/, '已发布图文可直接发送给好友');
  const firstVisit = JSON.stringify(render({ ...data, guideVisible: false }));
  assert.match(firstVisit, /咨询平台顾问/);
  assert.doesNotMatch(firstVisit, /准备追踪卡片|发送追踪卡片|普通分享（不记录访问）/);
  const sender = JSON.stringify(render({ ...data, readerShareControls: true, readerTrackingAllowed: true, readerShareStatus: 'failed' }));
  assert.match(sender, /重新准备追踪卡片/);
  assert.doesNotMatch(sender, /发送追踪卡片/);
  assert.match(sender, /普通分享（不记录访问）/);
  const designer = { ...data, readerShareControls: true, readerTrackingAllowed: true };
  const beforePreparing = JSON.stringify(render({ ...designer, readerShareStatus: '' }));
  assert.match(beforePreparing, /准备追踪卡片/);
  assert.doesNotMatch(beforePreparing, /发送追踪卡片/);
  const ready = JSON.stringify(render({ ...designer, readerShareStatus: 'ready' }));
  assert.match(ready, /已生成可追踪卡片/);
  assert.match(ready, /发送追踪卡片/);
  assert.match(ready, /普通分享（不记录访问）/);
  assert.doesNotMatch(JSON.stringify(render({ ...data, managementPreview: true })), /咨询平台顾问/);
  assert.doesNotMatch(JSON.stringify(render({ ...data, managementPreview: true })), /"openType":"share"/);
  const gated = JSON.stringify(render({ ...data, __profileAccessMounted: false }));
  assert.doesNotMatch(gated, /乡墅方案标题|房屋方案完整正文/);
  const invalid = JSON.stringify(render({ ...data, contentReady: false, error: '内容数据不完整，请重试。' }));
  assert.doesNotMatch(invalid, /房屋方案完整正文|reader-guide|reader-actions/);
});

test('published document template renders page images and a native share action without original-file controls', { skip: !fs.existsSync(compiler) }, () => {
  const file = './pages/contentreader/contentreader.wxml';
  const source = execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  const runtime = { window: {}, console }; vm.createContext(runtime); vm.runInContext(source, runtime);
  const render = runtime.$gwx(file);
  const output = JSON.stringify(render({
    __profileAccessMounted: true, loading: false, contentReady: true, isDocument: true,
    content: { title: '庭院施工预算' }, presentationView: { kind: 'document', media: [] },
    documentTitle: '庭院施工预算', documentTotalPages: 2,
    documentPages: [{ page: 1, local_path: 'wxfile://document-page-1.jpg', error: '' }],
    documentHasMore: true, documentLoadingPage: false, documentPageError: '', managementPreview: false,
  }));
  assert.match(output, /庭院施工预算/);
  assert.match(output, /wxfile:\/\/document-page-1\.jpg/);
  assert.match(output, /继续加载/);
  assert.match(output, /"openType":"share"/);
  assert.doesNotMatch(output, /查看原文件|转发原文件|下载原文件/);
});
