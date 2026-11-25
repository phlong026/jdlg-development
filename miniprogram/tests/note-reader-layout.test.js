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
