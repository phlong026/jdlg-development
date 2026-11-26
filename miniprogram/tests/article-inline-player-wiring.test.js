'use strict';

const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const root = path.join(__dirname, '../miniprogram');
const read = file => readFileSync(path.join(root, file), 'utf8');

test('imported article videos use the inline player in the editor and both preview pages', () => {
  const component = '/components/article-video-player/article-video-player';
  for (const page of ['contentedit', 'contentreader', 'projectnotes']) {
    const directory = `pages/${page}/${page}`;
    const wxml = read(directory + '.wxml');
    const components = JSON.parse(read(directory + '.json')).usingComponents;
    assert.equal(components['article-video-player'], component);
    assert.equal(components['article-layout-part'], '/components/article-layout-part/article-layout-part');
    assert.match(wxml, /<article-layout-part wx:if="{{item.regions}}" class="article-layout" part="{{item}}"/);
    assert.match(wxml, /<article-video-player wx:elif="{{item.inlineArticle}}" id="{{item.domId}}" asset="{{item}}"[^>]*bindtimeupdate="videoProgress"/);
    assert.match(wxml, /<video wx:else[^>]*class="presentation-article-video"/);
  }
  assert.match(read('pages/contentedit/contentedit.wxml'), /article-layout-preview[\s\S]*<article-video-player[^>]*data-editor="{{true}}"[^>]*bindloadedmetadata="onContentVideoMetadata"/);
});
