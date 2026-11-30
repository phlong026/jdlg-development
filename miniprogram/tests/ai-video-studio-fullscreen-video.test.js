'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const root = path.join(__dirname, '../miniprogram');
const componentPath = './pages/aivideostudio/components/fullscreen-video/fullscreen-video';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';

function runtime() {
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(root, componentPath + '.js'), 'utf8'), {
    Component: value => { definition = value; },
    wx: { getWindowInfo: () => ({ statusBarHeight: 44, safeArea: { top: 46, left: 10 } }) },
  });
  const events = [];
  const instance = { ...definition.methods, data: { ...definition.data, src: 'https://example.test/first' },
    setData(values) { Object.assign(this.data, values); }, triggerEvent(name, detail) { events.push({ name, detail }); },
  };
  definition.lifetimes.attached.call(instance);
  return { instance, events,
    load(src) { instance.data.src = src; definition.properties.src.observer.call(instance); },
    hide() { definition.pageLifetimes.hide.call(instance); }, show() { definition.pageLifetimes.show.call(instance); },
  };
}

test('mounts a single player and ignores error from a replaced source', () => {
  const { instance, events, load } = runtime();
  const first = instance.data.players[0];
  assert.equal(instance.data.closeTop, 58);
  assert.equal(instance.data.closeLeft, 22);
  load('https://example.test/second');
  assert.equal(instance.data.players.length, 1);
  instance.handleError({ currentTarget: { dataset: { playerKey: first.key } } });
  assert.equal(events.length, 0);
  const latest = instance.data.players[0];
  assert.equal(latest.src, 'https://example.test/second');
  instance.handleError({ currentTarget: { dataset: { playerKey: latest.key } } });
  assert.equal(instance.data.players.length, 0);
  assert.deepEqual(events.map(event => event.name), ['error']);
  assert.equal(events[0].detail, undefined);
});

test('leaving dismisses once and strips the active source before notifying', () => {
  const { instance, events, hide, show } = runtime();
  hide();
  assert.equal(instance.data.players.length, 0);
  instance.close();
  show();
  assert.equal(instance.data.players.length, 0);
  assert.deepEqual(events.map(event => event.name), ['close']);
  assert.equal(events[0].detail, undefined);
});

test('native WXML renders one cover-fit video and a separate close control', { skip: !fs.existsSync(compiler) }, () => {
  const wxml = componentPath + '.wxml';
  const output = spawnSync(compiler, [wxml], { cwd: root, encoding: 'utf8' });
  assert.equal(output.status, 0, output.stderr || output.stdout);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(output.stdout, context);
  const render = context.$gwx(wxml);
  const tree = JSON.stringify(render({ players: [{ key: 1, src: 'https://example.test/clip.mp4' }], closeTop: 58, closeLeft: 22 }));
  assert.equal((tree.match(/"tag":"wx-video"/g) || []).length, 1);
  assert.match(tree, /"objectFit":"cover"/);
  assert.match(tree, /"showFullscreenBtn":false/);
  assert.match(tree, /"tag":"wx-cover-view"/);
  assert.match(tree, /top:58px;left:22px/);
  assert.match(tree, /关闭/);
  assert.doesNotMatch(JSON.stringify(render({ players: [] })), /wx-video/);
});
