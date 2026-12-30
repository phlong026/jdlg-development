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
    assert.ok(config.packOptions.include.some(rule => rule.type === 'folder' && rule.value === 'pages/contentreader/assets/team-share'));
    for (const asset of ['note-chat.jpg','note-timeline.jpg']) assert.ok(fs.existsSync(path.join(root,'pages/contentreader/assets/team-share',asset)));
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
  const data = { __profileAccessMounted: true, loading: false, contentReady: true, content, presentationView: buildContentPresentation(content, [], {}), consentAvailable: true, consentChoicePending: true, consentNotice: '访问分析说明', guideVisible: true, trackedFriendReady: true };
  const output = JSON.stringify(render(data));
  assert.match(output, /乡墅方案标题/); assert.match(output, /房屋方案完整正文/);
  assert.ok(output.indexOf('房屋方案完整正文') < output.indexOf('访问分析说明'));
  assert.doesNotMatch(output, /链接导入的可编辑草稿|请在发布前核对/);
  assert.doesNotMatch(output, /复制原文/, '分享阅读页不再展示内容来源块');
  assert.match(output, /"openType":"share"/, '已发布图文可直接发送给好友');
  const firstVisit = JSON.stringify(render({ ...data, guideVisible: false }));
  assert.match(firstVisit, /咨询平台顾问/);
  assert.doesNotMatch(firstVisit, /准备追踪卡片|发送追踪卡片|普通分享（不记录访问）/);
  const sender = { ...data, readerShareControls: true, readerTrackingAllowed: true };
  const unavailable = JSON.stringify(render({ ...sender, trackedFriendReady: false, readerShareStatus: 'failed', noteMenuOpen: true }));
  assert.match(unavailable, /分享给好友/);
  assert.match(unavailable, /retryTrackedSharing/);
  assert.doesNotMatch(unavailable, /"openType":"share"|准备追踪卡片|普通分享/);
  const ready = JSON.stringify(render({ ...sender, readerShareStatus: 'ready' }));
  assert.equal(ready.match(/"openType":"share"/g)?.length, 1);
  assert.doesNotMatch(ready, /准备追踪卡片|普通分享/);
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
    documentHasMore: true, documentLoadingPage: false, documentPageError: '', managementPreview: false, trackedFriendReady: true,
  }));
  assert.match(output, /庭院施工预算/);
  assert.match(output, /wxfile:\/\/document-page-1\.jpg/);
  assert.match(output, /继续加载/);
  assert.match(output, /"openType":"share"/);
  assert.doesNotMatch(output, /查看原文件|转发原文件|下载原文件/);
});

test('team graphic and video notes render the same native comment and action controls', { skip: !fs.existsSync(compiler) }, () => {
  const file = './pages/contentreader/contentreader.wxml';
  const source = execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  const runtime = { window: {}, console }; vm.createContext(runtime); vm.runInContext(source, runtime);
  const render = runtime.$gwx(file);
  for (const kind of ['gallery','video']) {
    const state={
      __profileAccessMounted:true, contentReady:true, teamReader:true, managementPreview:true,
      content:{title:'团队笔记'}, presentationView:{kind,media:[]}, trackedFriendReady:true,
      interactionAvailable:true, likeCount:3, favoriteCount:2, commentCount:1, commentComposerOpen:kind==='gallery',
      comments:[{comment_id:'note-comment',text:'团队评论文字',author:{nickname:'同事'}}],
    };
    const output=JSON.stringify(render(state));
    assert.match(output,/note-interaction-dock/);
    assert.match(output,/toggleNoteLike/);
    assert.match(output,/toggleNoteFavorite/);
    assert.match(output,/"openType":"share"/);
    const comments=JSON.stringify(render({...state,videoCommentsOpen:kind==='video',commentComposerOpen:true}));
    assert.match(comments,/团队评论文字/);
    assert.match(comments,/submitNoteComment/);
    assert.match(comments,/评论仅对有权阅读这篇团队笔记的成员可见/);
    assert.doesNotMatch(comments,/评论将随当前笔记版本公开展示|咨询平台顾问/);
    assert.doesNotMatch(output,/评论将随当前笔记版本公开展示|咨询平台顾问/);
  }
});
