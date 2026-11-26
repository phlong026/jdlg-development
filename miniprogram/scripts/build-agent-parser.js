'use strict';

// Use the same locked compiler as the existing mini-program builds. No npm
// package, browser transport, or runtime dependency is added to the app.
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const ts = require('../tests/report-runtime')('typescript');
const sourceRoot = path.resolve(__dirname, '../../third_party/eventsource-parser');
const outputRoot = path.resolve(__dirname, '../miniprogram/utils/vendor/eventsource-parser');
const pin = JSON.parse(fs.readFileSync(path.join(sourceRoot, 'upstream.json'), 'utf8'));
const check = process.argv.includes('--check');
const outputs = new Map();

if (pin.version !== '4.1.3' || pin.commit !== 'f46b5575f72682527ed936763983bdda0e1283f5') {
  throw new Error('Unexpected Agent SSE parser pin; review an upstream change explicitly.');
}
for (const [file, expected] of Object.entries(pin.sha256)) {
  const content = fs.readFileSync(path.join(sourceRoot, file));
  if (crypto.createHash('sha256').update(content).digest('hex') !== expected) throw new Error('Vendored parser source changed: ' + file);
}
for (const file of ['errors.ts', 'parse.ts', 'index.ts']) {
  const source = fs.readFileSync(path.join(sourceRoot, 'src', file), 'utf8');
  const result = ts.transpileModule(source, {
    fileName: file,
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, rewriteRelativeImportExtensions: true },
    reportDiagnostics: true,
  });
  if (result.diagnostics && result.diagnostics.length) throw new Error('Agent SSE parser compilation failed: ' + file);
  const output = '// Generated from eventsource-parser v4.1.3 (MIT). Do not edit.\n' + result.outputText;
  if (/require\(["'](?:node:|stream|http|https|fs|util|\.\/stream)/.test(output)) throw new Error('Unexpected parser runtime dependency');
  outputs.set(file.replace(/\.ts$/, '.js'), output);
}
outputs.set('LICENSE', fs.readFileSync(path.join(sourceRoot, 'LICENSE'), 'utf8'));
for (const [file, output] of outputs) {
  const destination = path.join(outputRoot, file);
  if (check) {
    if (!fs.existsSync(destination) || fs.readFileSync(destination, 'utf8') !== output) throw new Error('Agent SSE parser source/build mismatch: ' + file);
  } else {
    fs.mkdirSync(outputRoot, { recursive: true });
    fs.writeFileSync(destination, output);
  }
}
