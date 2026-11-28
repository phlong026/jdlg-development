'use strict';
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
module.exports = function organizationRuntime(wx, api = {}) {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/utils/workbench-organization.js'), 'utf8'), {
    module, wx, require: name => name === './note-organization' ? require('../miniprogram/utils/note-organization') : api,
    Set, Map, Array, String, Number, Object, Promise,
  });
  return module.exports;
};
