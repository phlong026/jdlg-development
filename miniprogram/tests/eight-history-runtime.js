'use strict';
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');

const root = path.resolve(__dirname, '../miniprogram');
const settle = () => new Promise(resolve => setImmediate(resolve));

// Only substitute the native bridge and explicitly listed collaborators.
function load(file, globals, imports = {}) {
  const filename = path.join(root, file);
  const local = createRequire(filename);
  let source = fs.readFileSync(filename, 'utf8');
  if (file.endsWith('.ts')) {
    const ts = require('./report-runtime')('typescript');
    source = ts.transpileModule(source, {
      compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
    }).outputText;
  }
  const module = { exports: {} };
  vm.runInNewContext(source, {
    module, exports: module.exports, console, setTimeout, clearTimeout, ...globals,
    require: name => Object.hasOwn(imports, name) ? imports[name] : local(name),
  }, { filename });
  return module.exports;
}

function mount(definition) {
  return {
    ...definition, data: structuredClone(definition.data),
    setData(patch, done) {
      for (const [key, value] of Object.entries(patch)) {
        const parts = key.replaceAll('[', '.').replaceAll(']', '').split('.');
        let row = this.data;
        for (const part of parts.slice(0, -1)) row = row[part];
        row[parts.at(-1)] = value;
      }
      done?.call(this);
    },
  };
}

module.exports = { load, mount, settle };
