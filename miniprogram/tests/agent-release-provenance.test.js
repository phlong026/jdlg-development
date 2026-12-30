'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const {
  digestUploadInput,
  validateOfficialReceipt,
  validatePackageBudget,
  createReleaseManifest,
  finalizeReleaseManifest,
  verifyReleaseEvidence,
  projectPaths,
  stageUploadProject,
  releaseExpectation,
} = require('../scripts/agent-release-provenance');

function fixture() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'agent-release-evidence-'));
  const project = path.join(root, 'miniprogram');
  fs.mkdirSync(path.join(project, 'pages', 'index'), { recursive: true });
  fs.writeFileSync(path.join(project, 'app.json'), '{"pages":["pages/index/index"]}\n');
  fs.writeFileSync(path.join(project, 'pages', 'index', 'index.js'), 'Page({})\n');
  fs.writeFileSync(path.join(root, 'project.config.json'), '{"appid":"wx1234567890abcdef"}\n');
  return { root, project, config: path.join(root, 'project.config.json') };
}

const commit = '1'.repeat(40);
const compiler = { path: '/fixture/wcc', sha256: '2'.repeat(64) };
const receipt = { size: { total: 35, packages: [{ name: 'TOTAL', size: 35 }, { name: 'main', size: 35 }] } };

test('上传输入摘要覆盖项目配置和实际小程序文件，忽略清单输出', () => {
  const f = fixture();
  const first = digestUploadInput(f.project, f.config);
  fs.writeFileSync(path.join(f.root, 'release.json'), '{"ignored":"outside upload input"}');
  assert.equal(digestUploadInput(f.project, f.config).sha256, first.sha256);
  fs.appendFileSync(path.join(f.project, 'pages', 'index', 'index.js'), 'Page({data:{changed:true}})\n');
  assert.notEqual(digestUploadInput(f.project, f.config).sha256, first.sha256);
  fs.rmSync(f.root, { recursive: true });
});

test('上传使用冻结目录，现场源码变化不会改变已冻结内容', () => {
  const f = fixture();
  const staged = stageUploadProject(projectPaths(f.root));
  const frozen = digestUploadInput(staged.miniprogramRoot, staged.configFile);
  fs.appendFileSync(path.join(f.project, 'app.json'), ' ');
  assert.notEqual(digestUploadInput(f.project, f.config).sha256, frozen.sha256);
  assert.equal(digestUploadInput(staged.miniprogramRoot, staged.configFile).sha256, frozen.sha256);
  staged.cleanup();
  fs.rmSync(f.root, { recursive: true });
});

test('官方回执必须有一致且非空的微信分包体积', () => {
  assert.deepEqual(validateOfficialReceipt(receipt), { total: 35, packages: 2 });
  for (const invalid of [
    {},
    { size: { total: 0, packages: [] } },
    { size: { total: 35, packages: [{ name: 'TOTAL', size: 34 }] } },
    { size: { total: 35, packages: [{ name: 'TOTAL', size: 35 }, { name: 'TOTAL', size: 35 }] } },
  ]) assert.throws(() => validateOfficialReceipt(invalid));
});

test('发布清单绑定前后端同一提交、生产祖先、WCC 与上传输入', () => {
  const f = fixture();
  const input = digestUploadInput(f.project, f.config);
  const manifest = createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: '3'.repeat(40),
    productionBaseIsAncestor: true, input, compiler,
  });
  assert.equal(manifest.source.commit, manifest.backend.commit);
  assert.equal(manifest.upload_input.sha256, input.sha256);
  assert.equal(manifest.checks.wcc, 'passed');
  assert.throws(() => createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: '4'.repeat(40), productionBaseCommit: '3'.repeat(40),
    productionBaseIsAncestor: true, input, compiler,
  }), /前后端/);
  assert.throws(() => createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: '3'.repeat(40),
    productionBaseIsAncestor: false, input, compiler,
  }), /生产基线/);
  fs.rmSync(f.root, { recursive: true });
});

test('上传后证据拒绝官方回执篡改与源码漂移', () => {
  const f = fixture();
  const input = digestUploadInput(f.project, f.config);
  const pending = createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: '3'.repeat(40),
    productionBaseIsAncestor: true, input, compiler,
  });
  const done = finalizeReleaseManifest(pending, receipt);
  const expected = releaseExpectation(pending);
  assert.equal(verifyReleaseEvidence(done, receipt, input, expected).version, '8.0.200');
  assert.throws(() => verifyReleaseEvidence(done, { size: { total: 36, packages: [{ name: 'TOTAL', size: 36 }] } }, input, expected), /回执/);
  fs.appendFileSync(path.join(f.project, 'app.json'), ' ');
  assert.throws(() => verifyReleaseEvidence(done, receipt, digestUploadInput(f.project, f.config), expected), /上传输入/);
  fs.rmSync(f.root, { recursive: true });
});

test('复核拒绝 AppID、版本说明、生产基线、检查项、WCC 和命令篡改', () => {
  const f = fixture();
  const input = digestUploadInput(f.project, f.config);
  const pending = createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: '3'.repeat(40), productionBaseIsAncestor: true, input, compiler,
  });
  const done = finalizeReleaseManifest(pending, receipt);
  const expected = releaseExpectation(pending);
  const changes = {
    appid: value => { value.appid = 'wxabcdef1234567890'; },
    version: value => { value.version = '8.0.201'; },
    description: value => { value.description = '被改过的说明'; },
    production_base: value => { value.production_base.commit = '4'.repeat(40); },
    production_ancestor: value => { value.production_base.ancestor_of_candidate = false; },
    checks: value => { value.checks.wcc = 'skipped'; },
    compiler_path: value => { value.compiler.path = '/tmp/fake-wcc'; },
    compiler_digest: value => { value.compiler.sha256 = '9'.repeat(64); },
    upload_command: value => { value.upload.command.version = '8.0.201'; },
    upload_receipt_summary: value => { value.upload.official_receipt.total = 99; },
  };
  for (const [name, change] of Object.entries(changes)) {
    const altered = structuredClone(done);
    change(altered);
    assert.throws(() => verifyReleaseEvidence(altered, receipt, input, expected), undefined, name);
  }
  const wrongExpected = { ...expected, productionBaseIsAncestor: false };
  assert.throws(() => verifyReleaseEvidence(done, receipt, input, wrongExpected), /生产基线/);
  fs.rmSync(f.root, { recursive: true });
});

test('准备清单和上传清单必须逐字段一致', () => {
  const f = fixture();
  const input = digestUploadInput(f.project, f.config);
  const pending = createReleaseManifest({
    version: '8.0.200', description: 'P0 Agent', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: '3'.repeat(40), productionBaseIsAncestor: true, input, compiler,
  });
  for (const change of [
    value => { value.checks.agent_entry = 'skipped'; },
    value => { value.compiler.sha256 = '7'.repeat(64); },
    value => { value.extra = true; },
  ]) {
    const altered = structuredClone(pending);
    change(altered);
    assert.throws(() => finalizeReleaseManifest(altered, receipt), /清单/);
  }
  fs.rmSync(f.root, { recursive: true });
});

test('发布证明与微信回执不允许写到同一文件', () => {
  const cli = path.resolve(__dirname, '../scripts/agent-release-provenance.js');
  const dest = path.join(os.tmpdir(), 'jdlg-release-path-' + process.pid + '.json');
  const run = spawnSync(process.execPath,
    [cli, 'upload', '--output', dest, '--receipt', dest], { encoding: 'utf8' });
  assert.notEqual(run.status, 0);
  assert.match(run.stderr, /回执和发布证明必须分开/);
  assert.equal(fs.existsSync(dest), false);
});

const maxMain = 2 * 1024 * 1024 - 229376;
const app = { pages: ['pages/index/index'], subPackages: [{ root: 'pages/detail', pages: ['index'] }] };
function packageReceipt(main = maxMain, detail = 30) {
  const total = main + detail;
  return { size: { total, packages: [
    { name: 'TOTAL', size: total }, { name: 'main', size: main }, { name: '/pages/detail/', size: detail },
  ] } };
}

test('新上传按冻结配置逐包核验，主包预留 224 KiB 的边界精确到字节', () => {
  assert.doesNotThrow(() => validatePackageBudget(packageReceipt(), app));
  assert.throws(() => validatePackageBudget(packageReceipt(maxMain + 1), app), /224 KiB/);
  for (const invalid of [packageReceipt(0), packageReceipt(35, 0), receipt]) {
    assert.throws(() => validatePackageBudget(invalid, app));
  }
  for (const change of [
    items => { items[1].name = 'other'; },
    items => { items[2].name = 'main'; },
    items => { items[2].name = '/pages/unregistered/'; },
    items => { items[2].size += 1; },
    items => { items.pop(); },
    items => { items.push({ name: '/pages/detail/', size: 1 }); },
  ]) {
    const altered = packageReceipt();
    change(altered.size.packages);
    assert.throws(() => validatePackageBudget(altered, app));
  }
});

test('新预算不影响既有上传证明的复核', () => {
  const historical = packageReceipt(2090556);
  const input = { sha256: '5'.repeat(64), files: 1, bytes: 35 };
  const pending = createReleaseManifest({
    version: '8.0.140', description: '历史版本', appid: 'wx1234567890abcdef', sourceCommit: commit,
    backendCommit: commit, productionBaseCommit: commit, productionBaseIsAncestor: true, input, compiler,
  });
  const done = finalizeReleaseManifest(pending, historical);
  assert.equal(verifyReleaseEvidence(done, historical, input, releaseExpectation(pending)).version, '8.0.140');
});

// 同一个灰度像素的 PNG 和 JPEG，作为真实可解码的 CLI 图片桩。
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACXBIWXMAAAAAAAAAAQCEeRdzAAAACklEQVR4nGNoAAAAggCBd81ytgAAAABJRU5ErkJggg==', 'base64');
const jpeg = Buffer.from('/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAAAP/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AP//Z', 'base64');

// 隔离运行脚本入口。Git、WCC、类型检查和微信 CLI 均为本地桩。
function simulateRelease(t, scenario, command = 'upload', image = scenario === 'jpeg' ? jpeg : png) {
  const f = fixture();
  t.after(() => fs.rmSync(f.root, { recursive: true, force: true }));
  fs.writeFileSync(path.join(f.project, 'app.json'), JSON.stringify(app));
  const outside = fs.mkdtempSync(path.join(os.tmpdir(), 'agent-release-stubs-'));
  t.after(() => fs.rmSync(outside, { recursive: true, force: true }));
  const script = path.join(outside, 'agent-release-provenance.js');
  fs.copyFileSync(require.resolve('../scripts/agent-release-provenance'), script);
  for (const stub of ['verify-agent-release.js', 'typecheck.js']) fs.writeFileSync(path.join(outside, stub), '');
  fs.writeFileSync(path.join(outside, 'git'), `#!/bin/sh
if [ "$2" = "--show-toplevel" ]; then pwd; elif [ "$1" = "rev-parse" ]; then echo ${commit}; fi
`, { mode: 0o700 });
  const cli = path.join(outside, 'local-cli');
  fs.writeFileSync(cli, `#!/usr/bin/env node
const fs = require('node:fs');
const [action, ...args] = process.argv.slice(2);
const arg = flag => args[args.indexOf(flag) + 1];
const mode = process.env.SCENARIO;
const preview = action === 'preview';
fs.appendFileSync(__dirname + '/calls', JSON.stringify({ action, args }) + '\\n');
if (preview && mode === 'exit') process.exit(1);
if (preview && mode === 'reported-error') console.error('✖ Uploading\\n[error] { code: 10 }');
if (preview && mode === 'plain-error') console.log('Error: preview failed');
if (preview && mode === 'ansi-error') console.error('\\x1b[31mError: preview failed\\x1b[0m');
if (!preview && mode === 'upload-plain-error') console.error('Error: 上传失败');
if (!preview && mode === 'upload-ansi-error') console.log('\\x1b[31mError: 上传失败\\x1b[0m');
if (mode === 'jpeg') {
  console.error('(node:1) [DEP0040] DeprecationWarning: The punycode module is deprecated.');
  console.log('0 errors');
  if (!preview) console.log('✔ upload');
}
if (preview && mode !== 'missing-qr') {
  const qr = arg('--qr-output');
  if (mode === 'linked-qr') fs.symlinkSync(__filename, qr);
  else fs.writeFileSync(qr, mode === 'bad-qr' ? 'not an image' : Buffer.from(process.env.IMAGE, 'base64'));
}
if (mode === action + '-drift') fs.appendFileSync(arg('--project') + '/miniprogram/app.json', ' ');
if (preview && mode === 'private-config') fs.writeFileSync(arg('--project') + '/project.private.config.json', '{}');
if (preview && mode === 'stale') fs.writeFileSync(__dirname + '/receipt.json', process.env.RECEIPT);
if (!preview && mode === 'upload-error') console.error('[error] upload failed');
const data = JSON.parse(process.env.RECEIPT);
if (!preview) data.size.packages.reverse();
if (!preview && mode === 'mismatch') {
  data.size.packages[0].size++;
  data.size.packages[1].size--;
}
if (mode === action + '-linked-info') fs.symlinkSync(__filename, arg('--info-output'));
else if (mode !== action + '-no-info') fs.writeFileSync(arg('--info-output'), mode === 'broken-info' ? '{' : JSON.stringify(data));
`, { mode: 0o700 });
  const output = path.join(outside, 'release.json');
  const info = path.join(outside, 'receipt.json');
  const result = spawnSync(process.execPath, [script, command, '--project', f.root, '--cli', cli,
    '--version', '8.0.200', '--desc', '本地桩', '--backend-commit', commit, '--production-base', commit,
    '--receipt', info, '--output', output], {
    env: { ...process.env, PATH: [outside, path.dirname(process.execPath), process.env.PATH].join(path.delimiter),
      WXML_COMPILER: cli, TMPDIR: outside, SCENARIO: scenario, IMAGE: image.toString('base64'),
      RECEIPT: JSON.stringify(packageReceipt(scenario === 'oversize' ? maxMain + 1 : maxMain)) },
    encoding: 'utf8', timeout: 15000,
  });
  const log = path.join(outside, 'calls');
  const calls = fs.existsSync(log) ? fs.readFileSync(log, 'utf8').trim().split('\n').map(JSON.parse) : [];
  const actions = calls.map(call => call.action);
  if (actions[0] === 'preview') {
    const args = calls[0].args;
    const frozen = args[1], qr = args[5], previewInfo = args[7];
    assert.deepEqual(args, ['--project', frozen, '--qr-format', 'image', '--qr-output', qr, '--info-output', previewInfo]);
    assert.match(qr, /\.png$/);
    assert.match(previewInfo, /\.json$/);
    for (const file of [qr, previewInfo]) {
      assert.ok(!file.startsWith(f.root + path.sep) && !file.startsWith(frozen + path.sep));
      assert.ok(!fs.existsSync(file), '预览文件未清理');
    }
    assert.notEqual(frozen, f.root);
    assert.ok(!fs.existsSync(frozen));
    if (calls[1]) assert.equal(calls[1].args[1], frozen);
  }
  return { result, actions, saved: fs.existsSync(output), hasReceipt: fs.existsSync(info) };
}

test('prepare 不调用微信，upload 同目录先预览后仅上传一次，按包名比对', t => {
  const prepared = simulateRelease(t, 'ok', 'prepare');
  assert.equal(prepared.result.status, 0, prepared.result.stderr);
  assert.deepEqual(prepared.actions, []);
  for (const mode of ['ok', 'jpeg']) {
    const uploaded = simulateRelease(t, mode);
    assert.equal(uploaded.result.status, 0, uploaded.result.stderr);
    assert.deepEqual(uploaded.actions, ['preview', 'upload']);
    assert.ok(uploaded.saved && uploaded.hasReceipt);
  }
});

test('预览失败、超预算、文件异常或输入漂移均不能调用上传', t => {
  for (const mode of ['oversize', 'exit', 'reported-error', 'missing-qr', 'linked-qr', 'bad-qr',
    'preview-no-info', 'preview-linked-info', 'broken-info', 'preview-drift', 'private-config', 'stale']) {
    const run = simulateRelease(t, mode);
    assert.equal(run.result.status, 1, mode);
    assert.deepEqual(run.actions, ['preview'], mode);
    assert.equal(run.saved, false, mode);
    assert.equal(run.hasReceipt, mode === 'stale', mode);
  }
});

test('CLI 退出 0 且写入完整文件，普通或带颜色的 Error 仍然阻止发布', t => {
  for (const mode of ['plain-error', 'ansi-error', 'upload-plain-error', 'upload-ansi-error']) {
    const run = simulateRelease(t, mode);
    assert.equal(run.result.status, 1, mode);
    assert.deepEqual(run.actions, mode.startsWith('upload-') ? ['preview', 'upload'] : ['preview'], mode);
    assert.equal(run.saved, false, mode);
  }
});

test('预览图只有头尾、图幅为零、缺图像数据或尾部不全时均禁止上传', t => {
  const zeroPng = Buffer.from(png), zeroJpeg = Buffer.from(jpeg);
  zeroPng.writeUInt32BE(0, 16);
  zeroPng.writeUInt32BE(require('node:zlib').crc32(zeroPng.subarray(12, 29)), 29);
  zeroJpeg.writeUInt16BE(0, jpeg.indexOf(Buffer.from('ffc0', 'hex')) + 5);
  const cases = {
    jpegShell: Buffer.from('ffd8ffd9', 'hex'),
    pngShell: Buffer.concat([png.subarray(0, 8), png.subarray(-12)]),
    zeroPng, zeroJpeg,
    pngNoData: Buffer.concat([png.subarray(0, 33), png.subarray(-12)]),
    jpegNoData: Buffer.concat([jpeg.subarray(0, -3), jpeg.subarray(-2)]),
    clippedPng: png.subarray(0, -1), clippedJpeg: jpeg.subarray(0, -1),
  };
  for (const [mode, image] of Object.entries(cases)) {
    const run = simulateRelease(t, mode, 'upload', image);
    assert.equal(run.result.status, 1, mode);
    assert.deepEqual(run.actions, ['preview'], mode);
    assert.match(run.result.stderr, /图片格式无效或不完整/);
    assert.ok(!run.saved && !run.hasReceipt, mode);
  }
});

test('已调用上传后即使总量相同的分包不一致、回执缺失或目录变化，也不重试或签发证明', t => {
  for (const mode of ['mismatch', 'upload-no-info', 'upload-linked-info', 'upload-drift', 'upload-error']) {
    const run = simulateRelease(t, mode);
    assert.equal(run.result.status, 1, mode);
    assert.deepEqual(run.actions, ['preview', 'upload'], mode);
    assert.match(run.result.stderr, /核对微信后台/);
    assert.equal(run.saved, false);
  }
});
