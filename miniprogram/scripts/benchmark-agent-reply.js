'use strict';

// CPU-only: real page handlers and Markdown, no network, disk writes or WeChat bridge.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { performance } = require('node:perf_hooks');
const vm = require('node:vm');
const markdown = require('../miniprogram/utils/agent-markdown');
const references = require('../miniprogram/utils/agent-references');
const versions = require('../miniprogram/utils/agent-material-version-panel');
const file = path.resolve(__dirname, '../miniprogram/pages/agentdetail/agentdetail.js');
let definition;
vm.compileFunction(fs.readFileSync(file, 'utf8'), ['Page', 'require'], { filename: file })(
  page => { definition = page; },
  id => id === '../../utils/agent-markdown' ? markdown : id === '../../utils/agent-material-version-panel' ? versions : id === '../../utils/agent-references' ? references : {}
);

function makePage() {
  return {
    ...definition, data: { ...definition.data }, _taskNo: 'run_' + '1'.repeat(32),
    _snapshot: { status: 'understanding', assistant_message: { content_text: '' } },
    setData(patch) { Object.assign(this.data, patch); },
  };
}

const delta = '## 二层书房\n\n**材料建议**　' +
  '青石板地面与橡木饰面组合，书房保留西侧落地窗及进门通道。'.repeat(5) +
  '\n\n- 门宽以现场复核为准\n- 灯光 3000K 💡\n\n';

function benchmark(name, bytes, exercise, verify) {
  const elapsed = [];
  for (let i = 0; i < 9; i++) {
    const start = performance.now();
    const result = exercise();
    const ms = performance.now() - start;
    verify(result);
    if (i >= 2) elapsed.push(ms);
  }
  elapsed.sort((a, b) => a - b);
  console.log(JSON.stringify({ name, bytes, samples: elapsed.length,
    median_ms: +elapsed[3].toFixed(3), max_ms: +elapsed[6].toFixed(3) }));
}

console.log(JSON.stringify({ node: process.version, platform: process.platform, arch: process.arch,
  delta_bytes: Buffer.byteLength(delta), warmups: 2 }));
for (const count of [16, 64, 128]) {
  const expected = delta.repeat(count);
  const html = markdown.renderMarkdown(expected);
  const plain = markdown.markdownToPlain(expected);
  benchmark('reply-stream-' + count, Buffer.byteLength(expected), () => {
    const page = makePage();
    const frame = { event: 'message.delta', data: { task_no: page._taskNo, delta } };
    for (let i = 0; i < count; i++) assert.equal(page.applyEvent(frame), true);
    return page;
  }, page => {
    assert.equal(page._snapshot.assistant_message.content_text, expected);
    assert.equal(page.data.answerHtml, html);
    assert.equal(page.data.answerPlain, plain);
    assert.equal(page.data.answerHasMore, true);
  });
}

// Four long turns, enough to evict earlier material under the 760 KiB budget.
const page = makePage();
page._snapshot.status = 'completed';
page._snapshot.assistant_message.content_text = delta.repeat(192);
page.renderAnswer();
page.archiveTurn();
const last = page.data.turns[0];
const prior = [2, 3, 4].map(i => ({ ...last, taskNo: 'run_' + String(i).repeat(32) }));
const expectedTurns = prior.concat(last);
const payload = Buffer.byteLength(JSON.stringify(expectedTurns));
while (Buffer.byteLength(JSON.stringify(expectedTurns)) > 760 * 1024) expectedTurns.shift();
assert.ok(expectedTurns.length > 0 && expectedTurns.length < 4);
benchmark('archive-four-long-turns', payload, () => {
  page.data.turns = prior;
  page.archiveTurn();
  return page.data.turns;
}, turns => assert.deepEqual(turns, expectedTurns));
