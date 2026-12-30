'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { stripVTControlCharacters } = require('node:util');
const { crc32 } = require('node:zlib');

const schema = 'jdlg.agent_release_evidence.v1';
const shaPattern = /^[a-f0-9]{40}$/;
const digestPattern = /^[a-f0-9]{64}$/;
const mainLimit = 2 * 1024 * 1024;
const mainReserve = 224 * 1024;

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

// 工程预算只约束新上传，历史 v1 证明仍按创建时的结构复核。
function validatePackageBudget(receipt, app) {
  const { total } = validateOfficialReceipt(receipt);
  const sizes = new Map(receipt.size.packages.map(item => [item.name, item.size]));
  const roots = app.subPackages ?? app.subpackages ?? [];
  const expected = ['main', ...roots.map(item => '/' + item.root + '/')];
  if (new Set(expected).size !== expected.length || sizes.size !== expected.length + 1 ||
    expected.some(name => !sizes.has(name) || sizes.get(name) <= 0)) fail('微信回执必须包含主包及 app.json 声明的全部分包，大小均须为正数');
  if (expected.reduce((sum, name) => sum + sizes.get(name), 0) !== total) fail('微信回执的主包与分包大小之和不等于总大小');
  const remaining = mainLimit - sizes.get('main');
  if (remaining < mainReserve) fail('主包仅剩 ' + remaining + ' 字节，工程预算要求至少预留 224 KiB（229376 字节）');
  return sizes;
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
  const result = spawnSync(command, args, { encoding: 'utf8', stdio: options.capture || options.wechat ? 'pipe' : 'inherit', timeout: options.timeout || 180000, cwd: options.cwd, env: options.env || process.env });
  if (result.error) throw result.error;
  if (options.wechat) {
    process.stdout.write(result.stdout);
    process.stderr.write(result.stderr);
    // 开发者工具可能打印错误后仍以 0 退出。
    const log = stripVTControlCharacters(result.stdout + '\n' + result.stderr).toLowerCase();
    if (log.includes('✖') || log.includes('[error]') || log.includes('error:')) fail(options.message);
  }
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

function readCliOutput(file) {
  const stat = fs.lstatSync(file, { throwIfNoEntry: false });
  if (!stat || !stat.isFile() || !stat.size) fail('微信 CLI 未生成有效文件 ' + path.basename(file));
  return fs.readFileSync(file);
}

function requireUnusedUploadPaths(output, receiptFile) {
  if (fs.lstatSync(receiptFile, { throwIfNoEntry: false })) fail('微信回执文件已存在，拒绝把旧回执绑定到本次上传');
  if (fs.lstatSync(output, { throwIfNoEntry: false })) fail('发布证明文件已存在，拒绝覆盖历史证据');
}

// 校验容器结构，不解码像素或判断二维码能否扫描。
function hasPngData(image) {
  if (image.length < 33 || image.subarray(0, 8).toString('hex') !== '89504e470d0a1a0a') return false;
  let dataBytes = 0;
  for (let p = 8; p + 12 <= image.length;) {
    const size = image.readUInt32BE(p);
    const type = image.toString('latin1', p + 4, p + 8);
    const end = p + 8 + size;
    if (end + 4 > image.length || crc32(image.subarray(p + 4, end)) !== image.readUInt32BE(end)) return false;
    if (p === 8) {
      if (type !== 'IHDR' || size !== 13 || image.readInt32BE(16) <= 0 || image.readInt32BE(20) <= 0) return false;
    } else if (type === 'IHDR') return false;
    if (type === 'IDAT') dataBytes += size;
    if (type === 'IEND') return size === 0 && dataBytes > 0 && end + 4 === image.length;
    p = end + 4;
  }
  return false;
}

function hasJpegData(image) {
  if (image.length < 4 || image.readUInt16BE(0) !== 0xffd8) return false;
  let components = 0, scanned = false;
  for (let p = 2; p < image.length;) {
    if (image[p++] !== 0xff) return false;
    while (image[p] === 0xff) p++;
    const marker = image[p++];
    if (marker === 0xd9) return scanned && p === image.length;
    if (p + 2 > image.length) return false;
    const length = image.readUInt16BE(p);
    if (length < 2 || p + length > image.length) return false;
    if (marker >= 0xc0 && marker <= 0xc2) { // SOF，顺序或渐进编码
      components = image[p + 7];
      if (!components || length !== 8 + components * 3 || !image.readUInt16BE(p + 3) || !image.readUInt16BE(p + 5)) return false;
    }
    if (marker !== 0xda) { p += length; continue; }
    const count = image[p + 2]; // SOS 之后必须有图像数据，再到下一标记
    if (!count || count > components || length !== 6 + count * 2) return false;
    p += length;
    let hasData = false;
    while (p < image.length) {
      if (image[p] !== 0xff) { hasData = true; p++; }
      else if (image[p + 1] === 0) { hasData = true; p += 2; }
      else if (image[p + 1] >= 0xd0 && image[p + 1] <= 0xd7) p += 2;
      else break;
    }
    if (!hasData) return false;
    scanned = true;
  }
  return false;
}

function previewPackages(cli, staged, app) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'jdlg-agent-preview-'));
  try {
    const qr = path.join(directory, 'preview.png');
    const info = path.join(directory, 'preview.json');
    run(cli, ['preview', '--project', staged.projectDir, '--qr-format', 'image', '--qr-output', qr, '--info-output', info],
      { wechat: true, timeout: 600000, message: '微信开发者工具预览失败' });
    // 官方 CLI 即便指定 .png 也可能输出 JPEG。
    const image = readCliOutput(qr);
    if (!hasPngData(image) && !hasJpegData(image)) fail('微信预览二维码图片格式无效或不完整');
    const sizes = validatePackageBudget(JSON.parse(readCliOutput(info).toString('utf8')), app);
    process.stdout.write('官方预览主包 ' + sizes.get('main') + ' 字节，剩余 ' + (mainLimit - sizes.get('main')) + ' 字节\n');
    return sizes;
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
}

function checkedFrozenInput(staged, pending) {
  const input = digestUploadInput(staged.miniprogramRoot, staged.configFile);
  if (input.sha256 !== pending.upload_input.sha256 || fs.existsSync(path.join(staged.projectDir, 'project.private.config.json'))) {
    fail('冻结上传目录与发布前检查摘要不匹配');
  }
  return input;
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
  requireUnusedUploadPaths(output, receiptFile);
  const cli = options.cli || '/Applications/wechatwebdevtools.app/Contents/MacOS/cli';
  const temporary = fs.realpathSync(os.tmpdir());
  if (temporary === repo || temporary.startsWith(repo + path.sep)) fail('预览和冻结目录必须位于 Git 仓库之外');
  const staged = stageUploadProject(paths);
  try {
    checkedFrozenInput(staged, pending);
    const app = JSON.parse(fs.readFileSync(path.join(staged.miniprogramRoot, 'app.json'), 'utf8'));
    const preview = previewPackages(cli, staged, app);
    checkedFrozenInput(staged, pending);
    requireUnusedUploadPaths(output, receiptFile);
    try {
      run(cli, ['upload', '--project', staged.projectDir, '--version', pending.version, '--desc', pending.description, '--info-output', receiptFile],
        { wechat: true, timeout: 600000, message: '微信开发者工具上传失败' });
      const receipt = JSON.parse(readCliOutput(receiptFile).toString('utf8'));
      const uploaded = validatePackageBudget(receipt, app);
      for (const [name, size] of preview) {
        if (uploaded.get(name) !== size) fail('微信上传与预览的分包大小不一致 ' + name);
      }
      const done = finalizeReleaseManifest(pending, receipt);
      verifyReleaseEvidence(done, receipt, checkedFrozenInput(staged, pending), releaseExpectation(pending));
      atomicWrite(output, done);
    } catch (error) {
      fail(error.message + '。已调用上传，请核对微信后台与回执，勿自动重试');
    }
  } finally {
    staged.cleanup();
  }
  process.stdout.write('上传并绑定发布证明成功 ' + output + '\n');
}

module.exports = { digestUploadInput, validateOfficialReceipt, validatePackageBudget, createReleaseManifest, finalizeReleaseManifest, verifyReleaseEvidence, projectPaths, stageUploadProject, releaseExpectation };

if (require.main === module) {
  try { main(process.argv.slice(2)); }
  catch (error) { process.stderr.write(error.message + '\n'); process.exitCode = 1; }
}
