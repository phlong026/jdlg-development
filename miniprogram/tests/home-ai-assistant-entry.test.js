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
  assert.match(wxml, /问问甲地AI助手，描述你的需求或上传资料…/);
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
