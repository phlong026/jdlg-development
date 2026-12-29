'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const schema = 'jdlg.agent_release_evidence.v1';
const shaPattern = /^[a-f0-9]{40}$/;
const digestPattern = /^[a-f0-9]{64}$/;

function fail(message) {
  throw new Error(message);
}

function sha256(data) {
  return crypto.createHash('sha256').update(data).digest('hex');
}

function regularFiles(root) {
  const files = [];
  function walk(folder) {
    for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
      if (entry.name === '.DS_Store' || entry.name === 'node_modules') continue;
      const file = path.join(folder, entry.name);
      if (entry.isSymbolicLink()) fail('上传输入不能包含符号链接：' + file);
      if (entry.isDirectory()) walk(file);
      else if (entry.isFile()) files.push(file);
    }
  }
  walk(root);
  return files.sort((a, b) => a.localeCompare(b, 'en'));
}

function digestUploadInput(miniprogramRoot, projectConfig) {
  miniprogramRoot = path.resolve(miniprogramRoot);
  projectConfig = path.resolve(projectConfig);
  if (!fs.statSync(miniprogramRoot).isDirectory() || !fs.statSync(projectConfig).isFile()) fail('小程序目录或项目配置不可用');
  const projectDir = path.dirname(projectConfig);
  const metadata = ['project.config.json', 'package.json', 'package-lock.json']
    .map(name => path.join(projectDir, name)).filter(file => fs.existsSync(file));
  const files = [...metadata, ...regularFiles(miniprogramRoot)];
  const hash = crypto.createHash('sha256');
  let bytes = 0;
  for (const file of files) {
    const data = fs.readFileSync(file);
    const name = metadata.includes(file) ? path.basename(file) : 'miniprogram/' + path.relative(miniprogramRoot, file).split(path.sep).join('/');
    hash.update(String(Buffer.byteLength(name))).update('\0').update(name);
    hash.update(String(data.length)).update('\0').update(data);
    bytes += data.length;
  }
  return { sha256: hash.digest('hex'), files: files.length, bytes };
}

function validateOfficialReceipt(receipt) {
  const size = receipt && receipt.size;
  if (!size || !Number.isSafeInteger(size.total) || size.total <= 0 || !Array.isArray(size.packages) || !size.packages.length) fail('微信官方上传回执缺少有效分包体积');
  const names = new Set();
  for (const item of size.packages) {
    if (!item || typeof item.name !== 'string' || !item.name || !Number.isSafeInteger(item.size) || item.size < 0 || names.has(item.name)) fail('微信官方上传回执的分包列表无效');
    names.add(item.name);
  }
  const total = size.packages.find(item => item.name === 'TOTAL');
  if (!total || total.size !== size.total) fail('微信官方上传回执的总大小不一致');
  return { total: size.total, packages: size.packages.length };
}

function validateCommit(value, label) {
  if (!shaPattern.test(value || '')) fail(label + '必须是完整的 40 位 Git 提交');
}

function createReleaseManifest({ version, description, appid, sourceCommit, backendCommit, productionBaseCommit, productionBaseIsAncestor, input, compiler }) {
  if (!/^\d+\.\d+\.\d+$/.test(version || '')) fail('体验版版本号必须使用三段数字');
  if (typeof description !== 'string' || !description.trim() || description.length > 200) fail('上传说明不能为空且不能超过 200 字');
  if (!/^wx[a-f0-9]{16}$/.test(appid || '')) fail('小程序 AppID 无效');
  validateCommit(sourceCommit, '小程序源码提交');
  validateCommit(backendCommit, '后端提交');
  validateCommit(productionBaseCommit, '生产基线提交');
  if (sourceCommit !== backendCommit) fail('前后端必须来自同一候选提交');
  if (!productionBaseIsAncestor) fail('候选提交不包含当前生产基线');
  if (!input || !digestPattern.test(input.sha256) || !Number.isSafeInteger(input.files) || input.files <= 0 || !Number.isSafeInteger(input.bytes) || input.bytes <= 0) fail('上传输入摘要无效');
  if (!compiler || typeof compiler.path !== 'string' || !path.isAbsolute(compiler.path) || !digestPattern.test(compiler.sha256)) fail('WCC 编译器证据无效');
  const manifest = {
    schema,
    status: 'preflight_passed',
    version,
    description: description.trim(),
    appid,
    source: { commit: sourceCommit },
    backend: { commit: backendCommit },
    production_base: { commit: productionBaseCommit, ancestor_of_candidate: true },
    upload_input: { ...input },
    checks: { agent_entry: 'passed', wcc: 'passed', typecheck: 'passed' },
    compiler,
    upload: null,
  };
  return { ...manifest, preflight_sha256: sha256(Buffer.from(canonicalJSON(manifest))) };
}

function canonicalJSON(value) {
  if (Array.isArray(value)) return '[' + value.map(canonicalJSON).join(',') + ']';
  if (value && typeof value === 'object') return '{' + Object.keys(value).sort().map(key => JSON.stringify(key) + ':' + canonicalJSON(value[key])).join(',') + '}';
  return JSON.stringify(value);
}

function releaseExpectation(manifest) {
  return {
    version: manifest.version,
    description: manifest.description,
    appid: manifest.appid,
    sourceCommit: manifest.source && manifest.source.commit,
    backendCommit: manifest.backend && manifest.backend.commit,
    productionBaseCommit: manifest.production_base && manifest.production_base.commit,
    productionBaseIsAncestor: manifest.production_base && manifest.production_base.ancestor_of_candidate === true,
    compiler: manifest.compiler,
  };
}

function pendingManifest(manifest) {
  const expected = releaseExpectation(manifest);
  return createReleaseManifest({ ...expected, input: manifest.upload_input });
}

function assertExpectedRelease(actual, expected) {
  if (!expected || typeof expected !== 'object') fail('发布复核缺少当前项目与 Git 期望值');
  const fields = ['version', 'description', 'appid', 'sourceCommit', 'backendCommit', 'productionBaseCommit'];
  for (const field of fields) if (actual[field] !== expected[field]) fail('发布证明的 ' + field + ' 与当前复核输入不匹配');
  if (expected.productionBaseIsAncestor !== true || actual.productionBaseIsAncestor !== true) fail('当前生产基线不是候选提交的祖先');
  if (!expected.compiler || actual.compiler.path !== expected.compiler.path || actual.compiler.sha256 !== expected.compiler.sha256) fail('发布证明中的 WCC 与当前编译器不匹配');
}

function finalizeReleaseManifest(manifest, receipt) {
  if (!manifest || manifest.schema !== schema || manifest.status !== 'preflight_passed') fail('发布前清单无效');
  const prepared = pendingManifest(manifest);
  if (canonicalJSON(prepared) !== canonicalJSON(manifest)) fail('发布前清单字段被篡改或不完整');
  const summary = validateOfficialReceipt(receipt);
  return {
    ...manifest,
    status: 'uploaded',
    upload: {
      preflight_sha256: prepared.preflight_sha256,
      official_receipt_sha256: sha256(Buffer.from(canonicalJSON(receipt))),
      official_receipt: summary,
      command: { version: manifest.version, description: manifest.description, appid: manifest.appid },
    },
  };
}

function verifyReleaseEvidence(manifest, receipt, input, expected) {
  if (!manifest || manifest.schema !== schema || manifest.status !== 'uploaded' || !manifest.upload) fail('上传证明未完成');
  const prepared = pendingManifest(manifest);
  const actualPrepared = { ...manifest, status: 'preflight_passed', upload: null };
  if (canonicalJSON(actualPrepared) !== canonicalJSON(prepared)) fail('发布证明字段被篡改或不完整');
  const expectedUploadKeys = ['command', 'official_receipt', 'official_receipt_sha256', 'preflight_sha256'];
  if (Object.keys(manifest.upload).sort().join('\0') !== expectedUploadKeys.sort().join('\0') ||
    manifest.upload.preflight_sha256 !== prepared.preflight_sha256) fail('发布前清单与上传证明不匹配');
  if (manifest.upload.command.version !== manifest.version || manifest.upload.command.description !== manifest.description || manifest.upload.command.appid !== manifest.appid || Object.keys(manifest.upload.command).sort().join('\0') !== ['appid', 'description', 'version'].join('\0')) fail('上传命令与发布前清单不匹配');
  assertExpectedRelease(releaseExpectation(manifest), expected);
  const receiptSummary = validateOfficialReceipt(receipt);
  if (canonicalJSON(receiptSummary) !== canonicalJSON(manifest.upload.official_receipt)) fail('微信官方上传回执摘要与发布证明不匹配');
  const receiptDigest = sha256(Buffer.from(canonicalJSON(receipt)));
  if (receiptDigest !== manifest.upload.official_receipt_sha256) fail('微信官方上传回执与发布证明不匹配');
  if (!input || input.sha256 !== manifest.upload_input.sha256 || input.files !== manifest.upload_input.files || input.bytes !== manifest.upload_input.bytes) fail('当前上传输入与发布证明不匹配');
  return { version: manifest.version, commit: manifest.source.commit, receipt_sha256: receiptDigest };
}

function run(command, args, options = {}) {
  const result = spawnSync(command, args, { encoding: 'utf8', stdio: options.capture ? 'pipe' : 'inherit', timeout: options.timeout || 180000, cwd: options.cwd, env: options.env || process.env });
  if (result.error) throw result.error;
  if (result.status !== 0) fail(options.message || command + ' 执行失败');
  return (result.stdout || '').trim();
}

function git(repo, ...args) {
  return run('git', args, { cwd: repo, capture: true, message: 'Git 校验失败' });
}

function atomicWrite(file, value) {
  const target = path.resolve(file);
  fs.mkdirSync(path.dirname(target), { recursive: true });
  const temp = target + '.tmp-' + process.pid;
  fs.writeFileSync(temp, JSON.stringify(value, null, 2) + '\n', { mode: 0o600 });
  fs.renameSync(temp, target);
}

function argumentsOf(argv) {
  const out = { command: argv[0] || '' };
  for (let i = 1; i < argv.length; i += 2) {
    const key = argv[i];
    if (!key.startsWith('--') || i + 1 >= argv.length) fail('参数必须使用 --name value');
    out[key.slice(2)] = argv[i + 1];
  }
  return out;
}

function projectPaths(project) {
  const projectDir = path.resolve(project || path.join(__dirname, '..'));
  const configFile = path.join(projectDir, 'project.config.json');
  const config = JSON.parse(fs.readFileSync(configFile, 'utf8'));
  const miniprogramRoot = path.resolve(projectDir, config.miniprogramRoot || 'miniprogram');
  if (!miniprogramRoot.startsWith(projectDir + path.sep)) fail('miniprogramRoot 必须位于项目目录内');
  return { projectDir, configFile, miniprogramRoot, appid: config.appid };
}

function stageUploadProject(paths) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'jdlg-agent-upload-'));
  for (const name of ['project.config.json', 'package.json', 'package-lock.json']) {
    const source = path.join(paths.projectDir, name);
    if (fs.existsSync(source)) fs.copyFileSync(source, path.join(directory, name));
  }
  const relativeRoot = path.relative(paths.projectDir, paths.miniprogramRoot);
  const target = path.join(directory, relativeRoot);
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.cpSync(paths.miniprogramRoot, target, { recursive: true, filter: source => !['.DS_Store', 'node_modules'].includes(path.basename(source)) });
  const staged = projectPaths(directory);
  return { ...staged, cleanup: () => fs.rmSync(directory, { recursive: true, force: true }) };
}

function compilerEvidence() {
  const candidates = [process.env.WXML_COMPILER, '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc'].filter(Boolean);
  const file = candidates.find(candidate => path.isAbsolute(candidate) && fs.existsSync(candidate));
  if (!file) fail('未找到 WCC。请设置 WXML_COMPILER，发布前不能跳过原生模板编译');
  return { path: file, sha256: sha256(fs.readFileSync(file)) };
}

function preflight(options) {
  if (!options.version || !options.desc || !options['backend-commit'] || !options['production-base']) fail('prepare/upload 必须提供 --version、--desc、--backend-commit 和 --production-base');
  const paths = projectPaths(options.project);
  const repo = git(paths.projectDir, 'rev-parse', '--show-toplevel');
  if (git(repo, 'status', '--porcelain=v1')) fail('候选仓库存在未提交改动，不能把前后端绑定到一个确定提交');
  const sourceCommit = git(repo, 'rev-parse', 'HEAD');
  const backendCommit = git(repo, 'rev-parse', options['backend-commit'] || '');
  const productionBaseCommit = git(repo, 'rev-parse', options['production-base'] || '');
  const productionBaseIsAncestor = spawnSync('git', ['merge-base', '--is-ancestor', productionBaseCommit, sourceCommit], { cwd: repo }).status === 0;
  const compiler = compilerEvidence();
  const env = { ...process.env, WXML_COMPILER: compiler.path };
  run(process.execPath, [path.join(__dirname, 'verify-agent-release.js'), '--require-wcc', paths.miniprogramRoot], { cwd: paths.projectDir, env, message: '甲第助手入口或 WCC 发布检查失败' });
  run(process.execPath, [path.join(__dirname, 'typecheck.js'), path.join(paths.projectDir, 'tsconfig.json')], { cwd: paths.projectDir, env, message: '小程序类型检查失败' });
  return createReleaseManifest({
    version: options.version, description: options.desc, appid: paths.appid, sourceCommit, backendCommit,
    productionBaseCommit, productionBaseIsAncestor,
    input: digestUploadInput(paths.miniprogramRoot, paths.configFile), compiler,
  });
}

function main(argv) {
  const options = argumentsOf(argv);
  if (!['prepare', 'upload', 'verify'].includes(options.command)) fail('用法：prepare、upload 或 verify');
  const paths = projectPaths(options.project);
  const repo = git(paths.projectDir, 'rev-parse', '--show-toplevel');
  if (options.command === 'verify') {
    if (!options.manifest || !options.receipt || !options.version || !options.desc || !options['backend-commit'] || !options['production-base']) fail('verify 必须提供 --manifest、--receipt、--version、--desc、--backend-commit 和 --production-base');
    const manifest = JSON.parse(fs.readFileSync(path.resolve(options.manifest), 'utf8'));
    const receipt = JSON.parse(fs.readFileSync(path.resolve(options.receipt), 'utf8'));
    if (git(repo, 'status', '--porcelain=v1')) fail('候选仓库存在未提交改动，发布证明复核失败');
    const sourceCommit = git(repo, 'rev-parse', 'HEAD');
    const backendCommit = git(repo, 'rev-parse', options['backend-commit']);
    const productionBaseCommit = git(repo, 'rev-parse', options['production-base']);
    const productionBaseIsAncestor = spawnSync('git', ['merge-base', '--is-ancestor', productionBaseCommit, sourceCommit], { cwd: repo }).status === 0;
    const expected = { version: options.version, description: options.desc.trim(), appid: paths.appid, sourceCommit, backendCommit, productionBaseCommit, productionBaseIsAncestor, compiler: compilerEvidence() };
    const result = verifyReleaseEvidence(manifest, receipt, digestUploadInput(paths.miniprogramRoot, paths.configFile), expected);
    process.stdout.write('发布证明有效 ' + result.version + ' ' + result.commit.slice(0, 12) + '\n');
    return;
  }
  if (!options.output) fail('必须用 --output 指定仓库外的发布证明文件');
  const output = path.resolve(options.output);
  if (output === repo || output.startsWith(repo + path.sep)) fail('发布证明必须写到 Git 仓库之外');
  if (fs.existsSync(output)) fail('发布证明文件已存在，拒绝覆盖历史证据');
  if (options.command === 'upload' && options.receipt && path.resolve(options.receipt) === output) {
    fail('微信回执和发布证明必须分开保存');
  }
  const pending = preflight(options);
  if (options.command === 'prepare') {
    atomicWrite(output, pending);
    process.stdout.write('发布前检查通过，尚未上传 ' + output + '\n');
    return;
  }
  if (!options.receipt) fail('上传必须用 --receipt 指定仓库外的微信官方回执');
  const receiptFile = path.resolve(options.receipt);
  if (receiptFile === repo || receiptFile.startsWith(repo + path.sep)) fail('微信回执必须写到 Git 仓库之外');
  if (fs.existsSync(receiptFile)) fail('微信回执文件已存在，拒绝把旧回执绑定到本次上传');
  const cli = options.cli || '/Applications/wechatwebdevtools.app/Contents/MacOS/cli';
  const staged = stageUploadProject(paths);
  try {
    const stagedInput = digestUploadInput(staged.miniprogramRoot, staged.configFile);
    if (stagedInput.sha256 !== pending.upload_input.sha256) fail('冻结上传目录与发布前检查摘要不匹配');
    run(cli, ['upload', '--project', staged.projectDir, '--version', pending.version, '--desc', pending.description, '--info-output', receiptFile], { timeout: 600000, message: '微信开发者工具上传失败' });
    const receipt = JSON.parse(fs.readFileSync(receiptFile, 'utf8'));
    const done = finalizeReleaseManifest(pending, receipt);
    verifyReleaseEvidence(done, receipt, stagedInput, releaseExpectation(pending));
    atomicWrite(output, done);
  } finally {
    staged.cleanup();
  }
  process.stdout.write('上传并绑定发布证明成功 ' + output + '\n');
}

module.exports = { digestUploadInput, validateOfficialReceipt, createReleaseManifest, finalizeReleaseManifest, verifyReleaseEvidence, projectPaths, stageUploadProject, releaseExpectation };

if (require.main === module) {
  try { main(process.argv.slice(2)); }
  catch (error) { process.stderr.write(error.message + '\n'); process.exitCode = 1; }
}
