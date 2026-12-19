'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {buildContentPresentation} = require('../miniprogram/utils/content-presentation');

test('reader gallery fills the viewport while editor and video keep their media frame', () => {
  const content = {title:'庭院记录', presentation:'gallery', body:'正文'};
  const media = [{media_id:'image-one',kind:'image',url:'wxfile://one',width:1500,height:1000}];
  const window = {windowWidth:390,windowHeight:844};
  assert.equal(buildContentPresentation(content,media,window,{fullWidthGallery:true}).media[0].width,390);
  assert.equal(buildContentPresentation(content,media,window).media[0].width,354);
  const video = [{media_id:'video-one',kind:'video',url:'wxfile://video',width:1500,height:1000}];
  assert.equal(buildContentPresentation({...content,presentation:'video'},video,window,{fullWidthGallery:true}).media[0].width,354);
});

test('presentation formats timestamps and hides invalid server values', () => {
  const content = {title:'记录',body:'正文',published_at:'2026-11-09T05:25:19.153277048Z'};
  const value = buildContentPresentation(content,[],{windowWidth:390});
  assert.match(value.publishedAt,/^2026-11-09 \d{2}:25$/);
  assert.equal(buildContentPresentation({...content,published_at:'bad date'},[],{}).publishedAt,'');
});

test('long gallery copy keeps every paragraph and reserves space below the fixed interaction dock', () => {
  const paragraphs = Array.from({ length: 60 }, (_, index) => `第${index + 1}段：${'详细设计说明'.repeat(50)}`);
  paragraphs.push('正文最后一段：所有细节均可读。');
  const content = {
    title: '长图文', body_format: 'article_v2',
    body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'image-one' }, ...paragraphs.map(text => ({ kind: 'paragraph', text }))] }),
  };
  const view = buildContentPresentation(content, [{ media_id: 'image-one', kind: 'image', url: 'wxfile://one' }], { windowWidth: 390, windowHeight: 844 });
  assert.equal(view.bodyText, paragraphs.join('\n\n'));
  assert.equal(view.bodyExpandable, false);

  const styles = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentreader/contentreader.wxss'), 'utf8');
  const reader = styles.match(/\.reader\s*\{([^}]+)\}/)[1];
  assert.match(reader, /padding: 0 18px 112px;/, '不支持安全区变量时也保留底栏上方的滚动空间');
  assert.match(reader, /padding: 0 18px calc\(env\(safe-area-inset-bottom\) \+ 112px\)/);
  assert.doesNotMatch(reader, /(?:^|[;{])\s*(?:max-)?height:/);
  const presentation = fs.readFileSync(path.join(__dirname, '../miniprogram/components/content-presentation/content-presentation.wxss'), 'utf8');
  const body = presentation.match(/^\.presentation-body\s*\{([^}]+)\}/m)[1];
  assert.match(body, /white-space: pre-wrap/);
  assert.match(body, /overflow-wrap: anywhere/);
  assert.doesNotMatch(body, /line-clamp|overflow:\s*hidden|(?:^|;)\s*(?:max-)?height:/);
});

test('reading a landscape gallery uses the reference opening height, real tags and a stable pager', () => {
  const content = { title:'庭院', presentation:'gallery', tags:['乡村别墅', '#庭院', '庭院', '  '] };
  const media = [{kind:'image', media_id:'wide', width:1600, height:1000}, {kind:'image', media_id:'tall', width:900, height:1600}];
  const screen = {windowWidth:426, windowHeight:923};
  const render = galleryIndex => buildContentPresentation(content,media,screen,{prefix:'reader', fullWidthGallery:true,galleryIndex});
  assert.equal(render(0).galleryHeight,329);
  assert.equal(render(1).galleryHeight,329);
  assert.deepEqual(render(0).topics,['#乡村别墅','#庭院']);
  assert.ok(buildContentPresentation(content,media,screen).galleryHeight>329, '编辑器保留已有布局');
});

test('reading video adapts to metadata and preserves the player identity across layouts', () => {
  const content = {title:'看庭院',presentation:'video',body:'从庭院走进家，光线正好。'};
  const view = (width,height) => buildContentPresentation(content,[{kind:'video',media_id:'clip',width,height}],{windowWidth:390,windowHeight:844},{prefix:'reader',immersiveVideo:true,fullWidthVideo:true});
  const wide = view(1920,1080), tall = view(1080,1920);
  assert.equal(wide.landscape,true);
  assert.equal(wide.media[0].height,219);
  assert.equal(tall.landscape,false);
  assert.equal(tall.media[0].fitMode,'cover');
  assert.equal(tall.media[0].domId,wide.media[0].domId);
  assert.equal(tall.bodyExpandable,true);
});

test('recent gallery timestamps use the local calendar date and keep the time', () => {
  const now = new Date();
  const yesterday = new Date(now.getFullYear(),now.getMonth(),now.getDate()-1,16,20);
  const view = buildContentPresentation({presentation:'gallery',published_at:yesterday.toISOString()}, [], {}, {prefix:'reader',fullWidthGallery:true});
  assert.equal(view.publishedAt,'昨天 16:20');
  const empty = buildContentPresentation({presentation:'gallery',published_at:'bad'},[],{}, {prefix:'reader',fullWidthGallery:true});
  assert.equal(empty.publishedAt,'');
});
