'use strict';

const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const { readFileSync } = require('node:fs');
const path = require('node:path');

const root = path.resolve(__dirname, '..');

// Node 24 kept V8 13.6.233.17 across the fix. The embedder revision changed
// with the backport in https://github.com/nodejs/node/pull/65753.
function checkRuntime({ node, v8 }, pin) {
  const release = /^24\.(\d+)\.\d+$/.exec(node);
  assert.ok(release && Number(release[1]) >= 22, '项目需要带有 V8 修复的 Node 24.22.0 或更高的 24.x，请在仓库根目录运行 nvm install 和 nvm use');
  const engine = /^13\.6\.233\.17-node\.(\d+)$/.exec(v8);
  assert.ok(engine && Number(engine[1]) >= 54, '缺少已核验的 V8 修复，请检查当前 node 可执行文件');
  assert.equal(node, pin, 'Node 与仓库 .nvmrc 不一致，请运行 nvm install 和 nvm use');
}

function checkRun({ status, signal, error, stdout }, minimum = 25) {
  if (error) throw error;
  assert.equal(signal, null, '测试进程收到信号 ' + signal);
  assert.equal(status, 0, '测试进程退出异常');
  const totals = Object.fromEntries([...stdout.matchAll(/^# (tests|pass|fail|cancelled|skipped|todo) (\d+)$/gm)]
    .map(([, key, count]) => [key, Number(count)]));
  assert.ok(totals.tests >= minimum, '回归测试不完整，至少需要 ' + minimum + ' 项');
  assert.equal(totals.pass, totals.tests);
  for (const key of ['fail', 'cancelled', 'skipped', 'todo']) assert.equal(totals[key], 0, key);
}

if (require.main === module) {
  checkRuntime(process.versions, readFileSync(path.join(root, '../.nvmrc'), 'utf8').trim());
  console.log('Node', process.version, 'V8', process.versions.v8, process.platform, process.arch);
  if (process.argv[2] === '--full') {
    const result = spawnSync(process.execPath, ['--test', '--test-reporter=tap', ...process.argv.slice(3)],
      { cwd: root, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
    process.stdout.write(result.stdout || '');
    process.stderr.write(result.stderr || '');
    checkRun(result, 4147);
  } else if (process.argv[2] === '--repeat-stream') {
    for (let run = 1; run <= 30; run++) {
      const result = spawnSync(process.execPath, ['--test', '--test-reporter=tap', 'tests/agent-stream.test.js'],
        { cwd: root, encoding: 'utf8', timeout: 60_000 });
      try {
        checkRun(result);
      } catch (error) {
        console.error('流式回归第', run, '轮失败', result.stdout, result.stderr);
        throw error;
      }
    }
    console.log('30/30 agent-stream runs passed');
  }
}

module.exports = { checkRuntime, checkRun };
