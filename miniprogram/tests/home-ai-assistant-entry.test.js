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

test('the unified assistant replaces the old graphic and sits before the service cards', () => {
  assert.equal(wxml.split('class="assistant-entry"').length - 1, 1);
  assert.equal(wxml.split('class="assistant-input"').length - 1, 1);
  for (const source of [wxml, ts, js]) assert.doesNotMatch(source, /coreEntryImage|核心输入区\.png/);
  for (const source of [wxml, scss, wxss]) assert.doesNotMatch(source, /core-entry|ai-hotspot|photo-hotspot|voice-hotspot/);
  assert.match(wxml, /aria-label="甲第AI助手"/);
  assert.match(wxml, /class="assistant-entry-title">甲第 AI 助手</);
  for (const source of [wxml, ts, js]) assert.doesNotMatch(source, /甲地AI助手/);
  for (const source of [ts, js]) assert.match(source, /onAssistantSubmit\(\) \{ return this\._agentHome\?\.submit\(\); \}/);
  assert.match(wxml, /历史记录/);
  assert.match(wxml, /onAssistantSubmit/);
  assert.doesNotMatch(wxml, /class="workbench-entry"|source=index_entry/);
  const order = ['assistant-entry', 'assistant-composer', 'assistant-shortcuts', 'service-cards', 'cost-estimator'];
  let previous = -1;
  for (const name of order) {
    const position = wxml.indexOf('class="' + name + '"');
    assert.ok(position > previous, 'missing or misplaced ' + name);
    previous = position;
  }
});

test('assistant controls and attachment state are represented in the page markup', () => {
  assert.ok(wxml.includes('class="assistant-entry-sparkle" aria-hidden="true"'));
  assert.ok(wxml.includes('class="assistant-camera" aria-hidden="true"'));
  assert.ok(!wxml.includes('homeAssets.sparkles') && !wxml.includes('homeAssets.camera'));
  assert.match(wxml, /assistantAttachments\.length > 0/);
  assert.match(wxml, /onAssistantAttach/);
  assert.match(wxml, /onAssistantRemoveAttachment/);
  assert.match(wxml, /onAssistantVoiceTap/);
  assert.match(wxml, /onAssistantHistoryTap/);
});

test('assistant layout styles are present in editable SCSS and runtime WXSS', () => {
  for (const source of [scss, wxss]) {
    const region=source.slice(source.indexOf('.assistant-section {'));
    for (const name of ['.assistant-mic-recording', '.assistant-entry-history']) {
      assert.ok(region.split(name+' {').slice(1).some(rule => rule.split('}')[0].includes('#744125')),name);
    }
    assert.ok(!region.includes('#2c6354'));
    assert.ok(!region.includes('.assistant-recent'));
    assert.ok(region.includes('.assistant-control-disabled .assistant-send-icon'));
    assert.ok(region.includes('#e8ded1') && region.includes('#796754'));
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

test('the homepage has no model control, placeholder, hidden picker or separator', () => {
  for (const token of ['模型', 'assistantModel', 'assistant-model-', 'onAssistantModel']) {
    assert.ok(!wxml.includes(token), 'unexpected model control: ' + token);
  }
  for (const source of [ts, js]) {
    assert.ok(!source.includes('onAssistantModelChange') && !source.includes('onAssistantModelTap'));
  }
  for (const source of [scss, wxss]) {
    assert.ok(!source.includes('.assistant-model-') && !source.includes('.assistant-add-button::after'));
  }
});

test('the input keeps add on the left and voice/send on the right', () => {
  assert.match(wxml, /class="assistant-input-placeholder" wx:if="\{\{!assistantPrompt\}\}" aria-hidden="true">\s*<text>想设计什么？<\/text>\s*<text>上传一张图纸，或直接说出你的想法<\/text>/);
  assert.doesNotMatch(wxml, /[1一]分钟|问问甲第AI助手/);
  assert.match(wxml, /class="assistant-toolbar-left">\s*<view class="assistant-add-button[\s\S]+?class="assistant-toolbar-right">\s*<view class="assistant-mic-button[\s\S]+?class="assistant-send-button/);
  assert.ok(!wxml.split('class="assistant-toolbar"')[1].split('class="assistant-toolbar-right"')[0].includes('<picker'));
  assert.match(wxml, /class="assistant-input"[\s\S]*?disable-default-padding[\s\S]*?bindinput="onAssistantPromptInput"/);
  assert.match(wxml, /onAssistantAttach[^>]*>\s*<mini-icon name="plus"[^>]*\/>\s*<\/view>/);
  const styleBlock = (source, selector) => source.split(selector + ' {')[1]?.split('}')[0];
  for (const source of [scss, wxss]) {
    assert.match(styleBlock(source, '.assistant-section'), /position:\s*relative;[\s\S]*z-index:\s*1;/);
    assert.match(styleBlock(source, '.assistant-entry'), /background:\s*#f6eee3;/);
    assert.match(styleBlock(source, '.assistant-composer'), /background:\s*#fffdf9;/);
    assert.match(styleBlock(source, '.assistant-send-icon'), /background:\s*#744125;/);
    assert.doesNotMatch(styleBlock(source, '.assistant-toolbar'), /border-top:/);
  }
});

test('TypeScript source and runtime JavaScript both provide the assistant handlers', () => {
  for (const method of [
    'onAssistantPromptInput',
    'onAssistantHistoryTap',
    'onAssistantRetryService',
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
