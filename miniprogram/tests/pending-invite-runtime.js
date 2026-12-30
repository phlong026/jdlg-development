'use strict';

const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/pending-invite.js'), 'utf8');

module.exports = function loadInvites(wx, warn = () => {}) {
  const context = { wx, module: { exports: {} }, console: { warn } };
  vm.runInNewContext(source, context, { filename: 'utils/pending-invite.js' });
  return context.module.exports;
};
