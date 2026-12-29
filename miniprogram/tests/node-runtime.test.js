'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { readdirSync, readFileSync } = require('node:fs');
const path = require('node:path');
const { checkRuntime, checkRun } = require('../scripts/node-runtime');

test('the selected Node executable contains the V8 baseline prologue fix', () => {
  const pin = readFileSync(path.join(__dirname, '../../.nvmrc'), 'utf8').trim();
  assert.doesNotThrow(() => checkRuntime(process.versions, pin));
});

test('an old Node or an unpatched V8 embedder fails even if the pin is rolled back', () => {
  for (const node of ['24.14.1', '24.19.0', '24.21.0']) {
    assert.throws(() => checkRuntime({ node, v8: '13.6.233.17-node.53' }, node), /24\.22/);
  }
  const node = '24.22.0';
  assert.doesNotThrow(() => checkRuntime({ node, v8: '13.6.233.17-node.54' }, node));
  for (const v8 of ['13.6.233.17-node.44', '13.6.233.17-node.53', '13.6.233.17', '']) {
    assert.throws(() => checkRuntime({ node, v8 }, node), /V8/);
  }
  assert.throws(() => checkRuntime({ node, v8: '13.6.233.17-node.54' }, '24.24.0'), /nvm/);
});

test('stream regression fails on a dead child, an incomplete run, or an unexpected skip', () => {
  const stdout = '# tests 25\n# pass 25\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n';
  const pass = { status: 0, signal: null, stdout };
  assert.doesNotThrow(() => checkRun(pass));
  for (const result of [
    { ...pass, signal: 'SIGSEGV', status: null },
    { ...pass, status: 1 },
    { ...pass, error: new Error('timeout') },
    { ...pass, stdout: '' },
    { ...pass, stdout: stdout.replaceAll('25', '24') },
    { ...pass, stdout: stdout.replace('# pass 25', '# pass 24') },
    ...['skipped','todo','cancelled','fail'].map(key => ({ ...pass, stdout: stdout.replace(key + ' 0', key + ' 1') })),
  ]) assert.throws(() => checkRun(result));
});

test('native full-suite validation also rejects a truncated or skipped run', () => {
  const stdout = '# tests 4147\n# pass 4147\n# fail 0\n# cancelled 0\n# skipped 0\n# todo 0\n';
  const full = { status: 0, signal: null, stdout };
  assert.doesNotThrow(() => checkRun(full, 4147));
  assert.throws(() => checkRun({ ...full, stdout: stdout.replaceAll('4147', '4146') }, 4147));
  assert.throws(() => checkRun({ ...full, stdout: stdout.replace('skipped 0', 'skipped 1') }, 4147));
  assert.throws(() => checkRun({ ...full, stdout: stdout.replace('# todo 0', '') }, 4147));
});

test('native WXML tests honor the selected compiler and never silently pass without it', () => {
  const bad = [];
  for (const file of readdirSync(__dirname)) {
    if (!file.endsWith('.test.js') || file === path.basename(__filename)) continue;
    const src = readFileSync(path.join(__dirname, file), 'utf8');
    if (!src.includes('/Applications/wechatwebdevtools.app/')) continue;
    if (!src.includes('process.env.WXML_COMPILER') || /!fs\.existsSync\(\w*(?:compiler|wcc)\)\)\s*return\s*;/i.test(src)) {
      bad.push(file);
    }
  }
  assert.deepEqual(bad, []);
});
