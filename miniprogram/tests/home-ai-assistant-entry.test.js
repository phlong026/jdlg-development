'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const pageDir = path.join(__dirname, '../miniprogram/pages/index');
const wxml = fs.readFileSync(path.join(pageDir, 'index.wxml'), 'utf8');
const ts = fs.readFileSync(path.join(pageDir, 'index.ts'), 'utf8');
const js = fs.readFileSync(path.join(pageDir, 'index.js'), 'utf8');
const scss = fs.readFileSync(path.join(pageDir, 'index.scss'), 'utf8');
const wxss = fs.readFileSync(path.join(pageDir, 'index.wxss'), 'utf8');

test('the homepage shows the assistant above the estimator without a content-creation module', () => {
  assert.match(wxml, /class="assistant-entry"/);
  assert.match(wxml, /aria-label="甲第AI助手"/);
  assert.match(wxml, /class="assistant-entry-title">甲第AI助手</);
  for (const source of [wxml, ts, js]) assert.doesNotMatch(source, /甲地AI助手/);
  for (const source of [ts, js]) assert.match(source, /onAssistantSubmit\(\) \{ return this\._agentHome\?\.submit\(\); \}/);
  assert.match(wxml, /历史记录/);
  assert.match(wxml, /assistantModelLabel/);
  assert.match(wxml, /onAssistantSubmit/);
  assert.doesNotMatch(wxml, /class="workbench-entry"|source=index_entry/);
  assert.ok(wxml.indexOf('aria-label="综合设计"') < wxml.indexOf('class="assistant-entry"'));
  assert.ok(wxml.indexOf('class="assistant-entry"') < wxml.indexOf('class="cost-estimator"'));
});

test('assistant controls and attachment state are represented in the page markup', () => {
  assert.match(wxml, /assistantAttachments\.length > 0/);
  assert.match(wxml, /onAssistantAttach/);
  assert.match(wxml, /onAssistantRemoveAttachment/);
  assert.match(wxml, /onAssistantVoiceTap/);
  assert.match(wxml, /onAssistantHistoryTap/);
});

test('assistant layout styles are present in editable SCSS and runtime WXSS', () => {
  for (const source of [scss, wxss]) {
    for (const selector of [
      '.assistant-entry {',
      '.assistant-composer {',
      '.assistant-toolbar {',
      '.assistant-send-button {',
    ]) {
      assert.ok(source.includes(selector), `missing style selector: ${selector}`);
    }
  }
});

test('the homepage matches the reference with a two-line prompt and nested composer card', () => {
  assert.match(wxml, /class="assistant-input-placeholder" wx:if="\{\{!assistantPrompt\}\}" aria-hidden="true">\s*<text>问问甲第AI助手，<\/text>\s*<text>描述你的需求或上传资料…<\/text>/);
  assert.match(wxml, /class="assistant-input"[\s\S]*?disable-default-padding[\s\S]*?bindinput="onAssistantPromptInput"/);
  assert.match(wxml, /onAssistantAttach[^>]*>\s*<mini-icon name="plus"[^>]*\/>\s*<\/view>/);
  const styleBlock = (source, selector) => source.split(selector + ' {')[1]?.split('}')[0];
  for (const source of [scss, wxss]) {
    assert.match(styleBlock(source, '.assistant-section'), /position:\s*relative;[\s\S]*z-index:\s*1;/);
    assert.match(styleBlock(source, '.assistant-entry'), /background:\s*linear-gradient/);
    assert.match(styleBlock(source, '.assistant-composer'), /background:\s*#fff;/);
    assert.match(styleBlock(source, '.assistant-send-icon'), /background:\s*linear-gradient/);
    assert.doesNotMatch(styleBlock(source, '.assistant-toolbar'), /border-top:/);
  }
});

test('TypeScript source and runtime JavaScript both provide the assistant handlers', () => {
  for (const method of [
    'onAssistantPromptInput',
    'onAssistantHistoryTap',
    'onAssistantModelTap',
    'onAssistantVoiceTap',
    'onAssistantAttach',
    'appendAssistantAttachments',
    'onAssistantRemoveAttachment',
    'onAssistantSubmit',
  ]) {
    assert.ok(ts.includes(method), `TypeScript missing ${method}`);
    assert.ok(js.includes(method), `runtime JavaScript missing ${method}`);
  }
});
