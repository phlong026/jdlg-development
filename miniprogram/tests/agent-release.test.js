'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram');
const route = 'pages/agentdetail/page-book';
const app = JSON.parse(fs.readFileSync(path.join(root, 'app.json'), 'utf8'));
const routes = app.pages.concat((app.subPackages || app.subpackages || [])
  .flatMap(group => group.pages.map(page => path.posix.join(group.root, page))));

test('逐页方案册仅注册一次，发布包内页面、组件和事件均可用', () => {
  assert.equal(routes.filter(item => item === route).length, 1);
  for (const ext of ['.wxml', '.wxss', '.js', '.json']) {
    assert.ok(fs.statSync(path.join(root, route + ext)).size, route + ext);
  }
  const config = JSON.parse(fs.readFileSync(path.join(root, route + '.json'), 'utf8'));
  for (const component of ['login-guard', 'navigation-bar', 'mini-icon']) {
    assert.ok(fs.statSync(path.join(root, config.usingComponents[component] + '.js')).size, component);
  }
  let page;
  vm.runInNewContext(fs.readFileSync(path.join(root, route + '.js'), 'utf8'), {
    exports: {}, Page: value => { page = value; }, require: () => ({}),
  }, { filename: route + '.js', timeout: 3000 });
  page = require('../miniprogram/utils/profile-access').wrapProfileAccess(page);
  const handlers = ['selectPage', 'startBook', 'pauseBook', 'resumeBook', 'retryPage', 'toggleLock', 'finishBook', 'openPDF'];
  const markup = fs.readFileSync(path.join(root, route + '.wxml'), 'utf8');
  for (const action of handlers) assert.ok(markup.includes('bindtap="' + action + '"'), action);
  for (const binding of markup.matchAll(/\b(?:bind|catch):?\w+="(\w+)"/g)) {
    assert.equal(typeof page[binding[1]], 'function', binding[1]);
  }
});

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('原生逐页方案册按授权和进度启用操作，归档不能改稿', {
  skip: !process.env.WXML_COMPILER && !fs.existsSync(compiler),
}, () => {
  const file = './' + route + '.wxml';
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
  const render = ctx.$gwx(file);
  function active(node) {
    if (!node?.tag || node.attr?.hidden) return [];
    const { bindtap, disabled, ariaDisabled } = node.attr || {};
    return (bindtap && !disabled && !ariaDisabled ? [bindtap] : []).concat((node.children || []).flatMap(active));
  }
  const selected = { number: 1, status: 'passed', sections: [{ index: 0 }] };
  const controls = patch => active(render({ __profileAccessMounted: true, loading: false, book: {},
    selected, pages: [selected], selectedNumber: 1, total: 1, done: 1, ...patch }));
  for (const [status, action] of Object.entries({
    outline: 'startBook', running: 'pauseBook', paused: 'resumeBook', failed: 'finishBook', ready: 'finishBook', completed: 'openPDF',
  })) {
    assert.ok(controls({ status }).includes(action), status);
    assert.ok(!controls({ status, busy: true }).includes(action), status + ' busy');
    assert.ok(!controls({ status, __profileAccessMounted: false }).includes(action), status + ' guarded');
  }
  const editable = controls({ status: 'paused' });
  const archived = controls({ status: 'completed', archived: true });
  assert.ok(archived.includes('openPDF'));
  for (const action of ['toggleLock', 'retryPage', 'openEditor']) {
    assert.ok(editable.includes(action), action);
    assert.ok(!archived.includes(action), action + ' archived');
  }
});
