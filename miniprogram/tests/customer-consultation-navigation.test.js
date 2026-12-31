'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const note = '咨询用例的私有庭院尺寸';
const image = 'https://example.test/consultation-reference.jpg';
const plan = 'draw-consultation-private';
const draftKey = id => 'jdlg_ai_generate_local_draft_v1:' + id;

// The Mini Program event channel can deliver an event before or after a page
// registers. Keep undelivered events until the receiver registers.
function eventChannel() {
  const listeners = new Map(), pending = new Map();
  const channel = {
    on(name, fn) {
      listeners.set(name, fn);
      for (const value of pending.get(name) || []) fn(value);
      pending.delete(name);
    },
    once(name, fn) {
      channel.on(name, value => { listeners.delete(name); fn(value); });
    },
    emit(name, value) {
      if (listeners.has(name)) listeners.get(name)(value);
      else pending.set(name, [...(pending.get(name) || []), value]);
    },
  };
  return channel;
}

function mount(name, wx, timers) {
  const file = path.join(__dirname, '../miniprogram/pages', name, name + '.js');
  let definition;
  const modules = {
    resolveAssetPath: value => value, sanitizeAIGenerationErrorMessage: value => value,
    generateRequestParams: token => ({ token }), paramsToHeaders: value => value,
    blockUnsafeText: () => false, getCachedDeviceFingerprint: () => '',
  };
  const globals = { wx, console, ...timers, setInterval: () => 1, clearInterval() {} };
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
    ...globals, Page: page => { definition = page; }, exports: {},
    require(id) {
      if (id === '../../utils/crypto-js/src/sha256.js') return require('../miniprogram/utils/crypto-js/src/sha256.js');
      if (id !== '../../utils/consultation-navigation') return modules;
      const exports = {};
      vm.runInNewContext(fs.readFileSync(path.join(path.dirname(file), id + '.js'), 'utf8'), { ...globals, exports });
      return exports;
    },
  });
  return {
    ...definition, data: structuredClone(definition.data),
    setData(fields, rendered) { Object.assign(this.data, fields); rendered?.(); },
    initNavLayout() {}, loadAIPricing() {}, loadTemplateTabConfig() {}, startVisualProgress() {},
    prepareCurrentShareImage() {}, resetSilenceTimers() {}, recordEvent() {}, createLead: async () => ({ id: 1 }),
  };
}

function journey(target, withImage = false) {
  let account = 41, renewed = false, navigation;
  const drafts = new Map(), requests = [], renderCallbacks = [], redirects = [], timers = new Map();
  let sequence = 0;
  const clock = {
    setTimeout(fn) { const id = ++sequence; timers.set(id, fn); return id; },
    clearTimeout(id) { timers.delete(id); },
  };
  const channel = eventChannel();
  const wx = {
    getStorageSync(key) {
      const token = (renewed ? 'renewed-' : 'session-') + account;
      if (key === 'token') return token;
      if (key === 'userInfo') return { id: account, token };
      return drafts.get(key);
    },
    setStorageSync: (key, value) => drafts.set(key, structuredClone(value)),
    removeStorageSync: key => drafts.delete(key),
    navigateTo(options) { navigation = options; }, redirectTo(options) { redirects.push(options.url); }, showToast() {},
    request: options => requests.push(options),
  };
  const source = mount('customerservice', wx, clock);
  source.onLoad({ task_no: plan });
  source.setData({ demandText: note, selectedStyleReference: withImage ? { id: 'style', imageUrl: image, styleValue: 'modern' } : null });
  if (target === 'aigenerate') source.goGenerate();
  else source.onPlanCardTap();
  assert.ok(navigation, 'source should navigate');
  const dest = mount(target, wx, clock);
  dest.getOpenerEventChannel = () => channel;
  const options = Object.fromEntries(new URL('https://fixture.test' + navigation.url).searchParams);
  return {
    dest, options, drafts, requests, redirects,
    refreshSession() { renewed = true; },
    expire() { for (const fn of [...timers.values()]) fn(); },
    changeAccount() { account = 42; },
    navSuccess() { navigation.success?.({ eventChannel: channel }); },
    load() { return dest.onLoad(options); },
    deferRender() {
      dest.setData = function(fields, rendered) { Object.assign(this.data, fields); if (rendered) renderCallbacks.push(rendered); };
    },
    render() { while (renderCallbacks.length) renderCallbacks.shift()(); },
  };
}

for (const withImage of [false, true]) {
  for (const first of ['destination', 'opener']) {
    test('same account receives its consultation ' + (withImage ? 'with image' : 'text only') + ', first ' + first, async () => {
      const j = journey('aigenerate', withImage);
      if (first === 'opener') j.navSuccess();
      await j.load();
      if (first === 'destination') j.navSuccess();
      assert.ok(j.dest.data.promptText.includes(note));
      const draft = j.drafts.get(draftKey(41));
      assert.ok(draft?.promptText.includes(note));
      assert.deepEqual([...draft.referenceImages], withImage ? [image] : []);
      assert.equal(Object.values(j.options).some(v => v.includes(note) || v.includes(image)), false, 'private prefill entered the route');
    });
  }
}

for (const target of ['aigenerate', 'generatedetails']) {
  test('a refreshed login for the same verified account still opens ' + target, async () => {
    const j = journey(target, true);
    await j.load();
    j.refreshSession();
    j.navSuccess();
    j.dest.onShow?.();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(j.redirects.length, 0);
    if (target === 'aigenerate') assert.ok(j.drafts.get(draftKey(41))?.promptText.includes(note));
    else assert.ok(j.requests.some(r => r.data?.task_no === plan && r.header.token === 'renewed-41'));
  });
  for (const stage of ['before destination', 'before opener reply']) {
    test('account change ' + stage + ' prevents consultation material entering ' + target, async () => {
      const j = journey(target, true);
      if (stage === 'before destination') { j.navSuccess(); j.changeAccount(); await j.load(); }
      else { await j.load(); j.changeAccount(); j.navSuccess(); }
      j.dest.onShow?.();
      await new Promise(resolve => setImmediate(resolve));
      assert.ok(!j.dest.data.promptText?.includes(note));
      assert.ok(!j.dest.data.referenceImages?.includes(image));
      assert.ok(!j.dest.data.taskData?.task_no);
      assert.equal(j.drafts.has(draftKey(42)), false);
      assert.equal(j.requests.some(r => r.data?.task_no === plan), false);
      assert.equal(Object.values(j.options).some(v => v.includes(note) || v.includes(image) || v.includes(plan)), false);
    });
  }
}

test('a delayed render cannot save the previous consultation in the new account draft', async () => {
  const j = journey('aigenerate', true);
  j.deferRender();
  await j.load();
  j.navSuccess();
  j.changeAccount();
  j.render();
  assert.equal(j.drafts.has(draftKey(42)), false);
});

for (const first of ['destination', 'opener']) {
  test('the original consultation plan opens only for its customer, first ' + first, async () => {
    const j = journey('generatedetails');
    if (first === 'opener') j.navSuccess();
    await j.load();
    j.dest.onShow();
    if (first === 'destination') j.navSuccess();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(j.dest.data.taskData?.task_no, plan);
    assert.ok(j.requests.some(r => r.data?.task_no === plan && r.header.token === 'session-41'));
    assert.equal(Object.values(j.options).includes(plan), false, 'plan ID entered the route');
  });
}

for (const target of ['aigenerate', 'generatedetails']) {
  for (const orphan of ['missing', 'silent']) {
    test(target + ' reopens a clean consultation when its opener is ' + orphan, async () => {
      const j = journey(target);
      if (orphan === 'missing') j.dest.getOpenerEventChannel = () => undefined;
      await j.load();
      j.expire();
      assert.deepEqual(j.redirects, ['/pages/customerservice/customerservice']);
      assert.equal(j.drafts.size, 0);
      assert.equal(j.requests.length, 0);
    });
  }
}
