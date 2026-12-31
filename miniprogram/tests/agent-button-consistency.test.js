'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const read = name => fs.readFileSync(path.join(__dirname, '../miniprogram', name), 'utf8');
const pages = ['agentdetail/agentdetail', 'agentdetail/plan-review', 'agentdetail/page-book',
  'agentdetail/deliverables', 'agenthistory/agenthistory'];
const detail = read('pages/agentdetail/agentdetail.wxml');
const home = read('pages/index/index.wxml').split('<view class="assistant-section">')[1].split('<view class="service-cards">')[0];

test('助手各页共用主按钮、导航和弹层控件的尺寸与状态', () => {
  for (const page of pages) {
    for (const ext of ['scss', 'wxss']) {
      const css = read('pages/' + page + '.' + ext);
      assert.ok(css.includes('../../styles/agent-controls'), page);
      assert.ok(!css.includes('#7d9a7d'), page);
    }
  }
  const css = read('styles/agent-controls.wxss');
  assert.equal(css, read('styles/agent-controls.scss'));
  for (const selector of ['.nav-tools', '.history-page button.nav-back', '.sheet button.close-sheet',
    '.sheet-head button.close', '.rs-sheet button.rs-primary', 'button.chat-primary', '.sheet button.primary-action',
    '.package-page button.primary', '.page-book button.primary', '.review-page button.primary']) {
    assert.ok(css.includes(selector), selector);
  }
  const rules = css.split('}').find(rule => rule.includes('button.chat-primary'));
  for (const spec of ['min-height: 92rpx', 'font-size: 31rpx', 'border-radius: 52rpx', 'font-weight: 550', 'justify-content: center', 'align-items: center', 'background: #744125', 'color: #fff']) {
    assert.ok(rules.includes(spec), spec);
  }
});

test('首页、会话、样图、评审、成册和下载的输入栏采用统一加号与语音图标', () => {
  for (const markup of [home, ...pages.slice(0,4).map(page => read('pages/' + page + '.wxml'))]) {
    const mics = markup.split('name="mic" size="40rpx"').length - 1;
    assert.equal(mics, markup === detail ? 2 : 1);
    assert.equal(markup.split('name="plus" size="42rpx"').length - 1, mics);
    assert.ok(!markup.includes('mic-head'));
  }
});

test('对话和弹层使用本地图标，计费乘号不受关闭图标替换影响', () => {
  const icons = read('components/mini-icon/mini-icon.wxss');
  for (const name of ['mic', 'refresh', 'chevron-up', 'close', 'check', 'archive', 'book-open', 'circle-alert', 'maximize']) {
    assert.ok(icons.includes('.mi-' + name + ' {'), name);
  }
  for (const symbol of ['›', '⌃', '⌄', '↻', '⤢', '＋', '>×<']) {
    assert.ok(!detail.includes(symbol) && !home.includes(symbol), symbol);
  }
  assert.equal(detail.split('name="close" size="38rpx"').length - 1, detail.split('class="close-sheet"').length - 1);
  assert.ok(detail.includes('张 × {{imageQuote.unit_stones}} 灵石'));
  assert.ok(detail.includes('张 × {{designBatch.unit}} 灵石'));
  assert.ok(detail.includes('张 × {{spatialReview.unit}} 灵石'));
});

test('五个页面的读取失败操作共用描边按钮，保留各自的重新读取事件', () => {
  const handlers = ['refreshTask', 'reload', 'reload', 'reload', 'refresh'];
  pages.forEach((page, i) => {
    const markup = read('pages/' + page + '.wxml');
    assert.ok(markup.includes('class="reload-button" bindtap="' + handlers[i] + '">重新读取</button>'), page);
  });
  const rules = read('styles/agent-controls.wxss').split('}').find(rule => rule.includes('button.reload-button {'));
  for (const spec of ['width: 220rpx', 'max-width: 100%', 'min-height: 85rpx', 'font-size: 27rpx', 'border: 2rpx solid #e6dbcc', 'color: #744125', 'background: #fffdfa']) {
    assert.ok(rules.includes('  ' + spec + ';'), spec);
  }
});

test('个人偏好读取失败和空任务列表沿用相同的读取、刷新控件', () => {
  const history = read('pages/agenthistory/agenthistory.wxml');
  assert.equal(history.split('name="refresh" size="32rpx"').length - 1, 2);
  assert.ok(detail.includes('class="reload-button" bindtap="openPersonalPreference">重新读取</button>'));
});
