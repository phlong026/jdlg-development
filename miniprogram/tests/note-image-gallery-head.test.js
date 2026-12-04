'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const componentRoot = path.join(__dirname, '../miniprogram/components/note-image-gallery/note-image-gallery');

test('the gallery head reuses the shared navigation bar for status-bar and capsule insets', () => {
  const wxml = fs.readFileSync(componentRoot + '.wxml', 'utf8');
  const head = wxml.slice(wxml.indexOf('<view class="note-gallery__head">'), wxml.indexOf('<swiper '));
  const nav = head.match(/<navigation-bar[\s\S]*?<\/navigation-bar>/);
  assert.ok(nav, '自定义导航页面应使用公共 navigation-bar');

  assert.match(nav[0], /wx:if="\{\{customNavigation\}\}"/);
  assert.match(nav[0], /back="\{\{false\}\}"/);
  assert.match(nav[0], /background="transparent"/);
  assert.match(nav[0], /<button slot="left"[^>]*class="note-gallery__back"[^>]*bindtap="close"[^>]*aria-label="返回"/);
  assert.match(nav[0], /<text slot="center" class="note-gallery__counter">\{\{index \+ 1\}\} \/ \{\{images\.length\}\}<\/text>/);
  assert.equal((nav[0].match(/bindtap="close"/g) || []).length, 1, '导航栏左槽只保留一个返回按钮');

  const toolbar = head.match(/<view wx:else class="note-gallery__toolbar">[\s\S]*?<\/view>/);
  assert.ok(toolbar, '非自定义导航页面保留原头部');
  assert.match(toolbar[0], /class="note-gallery__counter"/);
  assert.equal((toolbar[0].match(/bindtap="close"/g) || []).length, 1, '回退头部同样只有一个返回按钮');
  assert.equal((head.match(/bindtap="close"/g) || []).length, 2, '两个分支各保留一个返回按钮');
  assert.doesNotMatch(head, /note-gallery__head-space/);

  const json = JSON.parse(fs.readFileSync(componentRoot + '.json', 'utf8'));
  assert.equal(json.usingComponents['navigation-bar'], '/components/navigation-bar/navigation-bar');
});

test('the head styles stop depending on safe-area-inset-top and keep the back button tappable', () => {
  const wxss = fs.readFileSync(componentRoot + '.wxss', 'utf8');
  const headRule = wxss.match(/\.note-gallery__head\s*\{([^}]*)\}/)[1];
  const counterRule = wxss.match(/\.note-gallery__counter\s*\{([^}]*)\}/)[1];

  assert.doesNotMatch(headRule, /env\(safe-area-inset-top\)/);
  assert.doesNotMatch(headRule, /pointer-events:\s*none/);
  assert.match(headRule, /position:\s*absolute/);
  assert.match(headRule, /padding:\s*0/);
  assert.doesNotMatch(counterRule, /flex:\s*1/);
  assert.doesNotMatch(wxss, /\.note-gallery__head-space\s*\{/);
});
