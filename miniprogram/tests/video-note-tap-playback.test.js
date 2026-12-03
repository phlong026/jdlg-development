'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const root = path.join(__dirname, '../miniprogram');

test('the note preview and share reader enable picture playback toggles only for a standalone video note', () => {
  for (const page of ['contentreader', 'contentedit', 'projectnotes']) {
    const source = fs.readFileSync(path.join(root, 'pages', page, page + '.wxml'), 'utf8');
    assert.equal((source.match(/tap-to-toggle=/g) || []).length, 1, page);
    assert.match(source, /<article-video-player\b[^>]*class="presentation-video"[^>]*tap-to-toggle="{{true}}"/, page);
  }
});

test('the entire picture stays tappable when a note is paused', () => {
  const source = fs.readFileSync(path.join(root, 'components/article-video-player/article-video-player.wxml'), 'utf8');
  assert.match(source, /wx:if="{{tapToToggle}}" class="article-player__picture"[^>]*catchtap="togglePicturePlayback"/);
});
