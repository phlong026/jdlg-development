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

test('homepage keeps the released content-creation entry beside the assistant', () => {
  assert.match(wxml, /class="assistant-entry"/);
  assert.match(wxml, /甲地AI助手/);
  assert.match(wxml, /历史记录/);
  assert.match(wxml, /placeholder="描述你的需求"/);
  assert.match(wxml, /assistantModelLabel/);
  assert.match(wxml, /onAssistantSubmit/);
  assert.match(wxml, /class="workbench-entry"[^>]+data-url="\/pages\/contentworkbench\/contentworkbench\?source=index_entry"/);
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
      '.workbench-entry {',
    ]) {
      assert.ok(source.includes(selector), `missing style selector: ${selector}`);
    }
  }
});

test('the assistant uses one surface with a compact input and clearly labeled actions', () => {
  assert.match(wxml, /class="assistant-input"[\s\S]*?placeholder="描述你的需求"[\s\S]*?disable-default-padding[\s\S]*?bindinput="onAssistantPromptInput"/);
  assert.match(wxml, /onAssistantAttach[^>]*>[\s\S]*?<text>添加附件<\/text>/);
  assert.match(wxml, /assistantPrompt \|\| assistantAttachments\.length \? 'assistant-send-ready'/);
  const styleBlock = (source, selector) => source.split(selector + ' {')[1].split('}')[0];
  for (const source of [scss, wxss]) {
    assert.match(styleBlock(source, '.assistant-entry'), /position:\s*relative;[\s\S]*z-index:\s*1;/, 'the card sits above the overlapping hero image');
    assert.doesNotMatch(styleBlock(source, '.assistant-composer'), /\b(?:background|border|box-shadow|min-height):/);
    assert.match(styleBlock(source, '.assistant-input'), /min-height:\s*56rpx;/);
    assert.match(source, /\.assistant-add-button,\s*\.assistant-model-button,\s*\.assistant-mic-button,\s*\.assistant-send-button \{[^}]*min-height:\s*44px;/);
    assert.match(styleBlock(source, '.assistant-toolbar'), /border-top:/);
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
