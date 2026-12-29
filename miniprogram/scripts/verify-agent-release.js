'use strict';

// node scripts/verify-agent-release.js [--require-wcc] [trusted source directory containing app.json]
// Run this checkout's tests even when an older candidate ships older or missing tests.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const args = process.argv.slice(2);
const requireWCC = args[0] === '--require-wcc';
if (requireWCC) args.shift();
const root = path.resolve(args[0] || path.join(__dirname, '../miniprogram'));
if (!fs.existsSync(path.join(root, 'app.json'))) throw new Error('找不到候选小程序 app.json，目录为 ' + root);

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'agent-release-'));
function run(names, reporter) {
  const files = names.map(name => {
    const file = 'agent-' + name + '.test.js';
    const target = path.join(temp, 'tests', file);
    fs.copyFileSync(path.join(__dirname, '../tests', file), target);
    return target;
  });
  const result = spawnSync(process.execPath, ['--test', '--test-reporter=' + reporter, ...files],
    { cwd: temp, stdio: 'inherit', timeout: 120000 });
  if (result.error) throw result.error;
  return result.status === 0;
}
try {
  if (requireWCC && !process.env.WXML_COMPILER) throw new Error('发布检查要求设置 WXML_COMPILER');
  fs.mkdirSync(path.join(temp, 'tests'));
  fs.symlinkSync(__dirname, path.join(temp, 'scripts'), 'junction');
  fs.symlinkSync(root, path.join(temp, 'miniprogram'), 'junction');
  console.log('甲第助手发布检查', root);
  if (!run(['release'], 'spec') || !run(['home', 'pages', 'plan-review', 'deliverables', 'page-book', 'api'], 'dot')) process.exitCode = 1;
} finally {
  fs.rmSync(temp, { recursive: true, force: true });
}
