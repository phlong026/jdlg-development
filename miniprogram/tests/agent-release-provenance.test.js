'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const {
  digestUploadInput,
  validateOfficialReceipt,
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
  const run = require('node:child_process').spawnSync(process.execPath,
    [cli, 'upload', '--output', dest, '--receipt', dest], { encoding: 'utf8' });
  assert.notEqual(run.status, 0);
  assert.match(run.stderr, /回执和发布证明必须分开/);
  assert.equal(fs.existsSync(dest), false);
});
