'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { fitNoteMedia, fitNoteBlocks, groupNoteImages, noteVideoMetadata } = require('../miniprogram/utils/project-note-media');

test('a lone video takes the tagged cover image as its poster, and other cases are left alone', () => {
  const media = fitNoteMedia([{ media_id: 'c', kind: 'image', local_path: '/tmp/c.jpg', note_role: 'cover' }, { media_id: 'v', kind: 'video', local_path: '/tmp/v.mp4', width: 1280, height: 720 }]);
  const source = [{ kind: 'video', media_id: 'v', key: 'a' }, { kind: 'paragraph', text: '说明', key: 'b' }];
  const fitted = fitNoteBlocks(source, media, { windowWidth: 375, windowHeight: 667 });
  assert.equal(fitted[0].poster, '/tmp/c.jpg');
  assert.equal(fitted[0].frameWidth, media[1].frameWidth);
  assert.equal(fitted[1].text, '说明');
  assert.equal('poster' in fitNoteBlocks(source, [media[1]], { windowWidth: 375 })[0], false, '没有封面图时和原来一样');
  const two = [{ kind: 'video', media_id: 'v', key: 'a' }, { kind: 'video', media_id: 'w', key: 'c' }, { kind: 'paragraph', text: '说明', key: 'b' }];
  assert.equal('poster' in fitNoteBlocks(two, [...media, { media_id: 'w', kind: 'video' }], { windowWidth: 375 })[0], false, '两个视频时不猜哪一个用封面');
  assert.equal(fitNoteBlocks(fitted, [{ ...media[0], local_path: '' }, media[1]], { windowWidth: 375 })[0].poster, '', '封面加载失败后重排，旧地址要清掉');
});

test('the document template gives videos inside an article a poster attribute', () => {
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/components/project-note-document/note-document.wxml'), 'utf8');
  const article = template.slice(template.indexOf("<block wx:if=\"{{format === 'article_v2'}}\">"), template.indexOf("<rich-text wx:elif=\"{{format === 'rich_text'}}\""));
  assert.equal((article.match(/<video /g) || []).length, 2);
  assert.equal((article.match(/poster="\{\{item\.poster \|\| ''\}\}"/g) || []).length, 2);
});

test('only consecutive images become a swipe gallery and text or video preserves document boundaries', () => {
  const images = [{ media_id: 'a', kind: 'image', width: 1600, height: 900 }, { media_id: 'b', kind: 'image', width: 900, height: 1600 }];
  const blocks = [images[0], images[1], { kind: 'paragraph', text: '一层说明' }, images[0], { kind: 'video', media_id: 'v' }, images[1]];
  const grouped = groupNoteImages(blocks, images, { windowWidth: 375, windowHeight: 667 });
  assert.deepEqual(grouped.map(item => item.kind), ['gallery', 'paragraph', 'image', 'video', 'image']);
  assert.deepEqual(grouped[0].items.map(item => item.media_id), ['a', 'b']);
  assert.ok(grouped[0].frameHeight <= Math.floor(667 * 0.62));
  assert.equal(blocks.length, 6);
});

test('gallery regrouping after resize retains every image and its caption', () => {
  const media = fitNoteMedia([{ media_id: 'a', kind: 'image', width: 1600, height: 900 }, { media_id: 'b', kind: 'image', width: 900, height: 1600 }]);
  const source = [{ kind: 'image', media_id: 'a', caption: '入口' }, { kind: 'image', media_id: 'b', caption: '庭院' }];
  const portrait = fitNoteBlocks(source, media, { windowWidth: 375, windowHeight: 667 });
  const landscape = fitNoteBlocks(portrait, media, { windowWidth: 667, windowHeight: 375 });
  assert.equal(landscape.length, 1);
  assert.deepEqual(landscape[0].items.map(item => item.caption), ['入口', '庭院']);
  assert.ok(landscape[0].frameHeight < portrait[0].frameHeight);
});

test('standalone media and galleries have stable unique rendering keys after resize', () => {
  const media = [{ media_id: 'a', kind: 'image' }, { media_id: 'v', kind: 'video' }, { media_id: 'b', kind: 'image' }, { media_id: 'c', kind: 'image' }, { media_id: 'file', kind: 'document' }];
  const first = groupNoteImages(media, media, { windowWidth: 375, windowHeight: 667 });
  const resized = groupNoteImages(media, media, { windowWidth: 667, windowHeight: 375 });
  assert.ok(fitNoteMedia(media).every(item => item.key));
  assert.ok(first.every(item => item.key));
  assert.equal(new Set(first.map(item => item.key)).size, first.length);
  assert.deepEqual(first.map(item => item.key), resized.map(item => item.key));
});

test('wide videos preserve ratio while tall clips fill the document width', () => {
  const source = [
    { media_id: 'wide', kind: 'video', width: 1920, height: 1080 },
    { media_id: 'portrait', kind: 'video', width: 1080, height: 1920 },
    { media_id: 'square', kind: 'video', width: 1080, height: 1080 },
  ];
  for (const window of [{ windowWidth: 375, windowHeight: 667 }, { windowWidth: 320, windowHeight: 568 }, { windowWidth: 844, windowHeight: 390 }]) {
    const frames = fitNoteMedia(source, window);
    for (let index = 0; index < frames.length; index++) {
      const frame = frames[index], original = source[index];
      assert.equal(frame.frameWidth, Math.floor(window.windowWidth * 636 / 750));
      if (original.height > original.width) {
        assert.equal(frame.frameFit, 'cover');
        assert.ok(frame.frameHeight <= Math.floor(window.windowHeight * 0.62));
      } else {
        assert.equal(frame.frameFit, 'contain');
        assert.ok(Math.abs(frame.frameWidth / frame.frameHeight - original.width / original.height) < 0.02);
      }
      assert.equal(frame.width, original.width);
      assert.equal(frame.height, original.height);
    }
  }
  assert.equal(source[0].frameWidth, undefined);
});

test('images retain their original dimensions and very wide frames have no artificial minimum height', () => {
  const frames = fitNoteMedia([
    { media_id: 'drawing', kind: 'image', width: 800, height: 5000 },
    { media_id: 'wide-video', kind: 'video', width: 4000, height: 400 },
  ], { windowWidth: 375, windowHeight: 667 });
  assert.equal(frames[0].width, 800);
  assert.equal(frames[0].height, 5000);
  assert.ok(frames[1].frameHeight < 120);
});

test('missing dimensions use a bounded landscape frame and metadata corrects a portrait video', () => {
  const window = { windowWidth: 375, windowHeight: 667 };
  const fallback = fitNoteMedia([{ media_id: 'video-one', kind: 'video' }], window);
  assert.ok(Math.abs(fallback[0].frameWidth / fallback[0].frameHeight - 16 / 9) < 0.02);
  const media = noteVideoMetadata(fallback, { currentTarget: { dataset: { id: 'video-one' } }, detail: { width: 1080, height: 1920 } }, window);
  assert.ok(media[0].frameHeight > media[0].frameWidth);
  assert.ok(media[0].frameHeight <= Math.floor(667 * 0.62));
  const blocks = fitNoteBlocks([{ kind: 'heading', text: '方案' }, { kind: 'video', media_id: 'video-one', height: 200 }], media);
  assert.equal(blocks[1].frameHeight, media[0].frameHeight);
  assert.equal(blocks[0].text, '方案');
});

test('invalid metadata cannot replace stored dimensions or affect an unrelated video', () => {
  const media = [{ media_id: 'video-one', kind: 'video', width: 1920, height: 1080 }];
  for (const [id, width, height] of [['video-one', -1, 0], ['video-one', Infinity, 300], ['other', 1080, 1920]]) {
    const result = noteVideoMetadata(media, { currentTarget: { dataset: { id } }, detail: { width, height } }, { windowWidth: 375, windowHeight: 667 });
    assert.equal(result[0].width, 1920);
    assert.equal(result[0].height, 1080);
  }
});
