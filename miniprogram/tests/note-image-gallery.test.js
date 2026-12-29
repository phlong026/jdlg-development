'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const componentRoot = path.join(__dirname, '../miniprogram/components/note-image-gallery/note-image-gallery');
const componentPath = componentRoot + '.js';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const flush = () => new Promise(resolve => setImmediate(resolve));

function loadDefinition(t) {
  let definition;
  const originalComponent = global.Component;
  global.Component = value => { definition = value; };
  t.after(() => {
    global.Component = originalComponent;
    delete require.cache[componentPath];
  });
  require(componentPath);
  assert.ok(definition, 'note-image-gallery should register a Component');
  return definition;
}

const applyPageData = require('./apply-page-data');

function createGallery(t) {
  const definition = loadDefinition(t);
  const setDataCalls = [];
  const instance = {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values, callback) {
      const keys = Object.keys(values);
      setDataCalls.push(keys);
      applyPageData(this.data, values);
      if (callback) callback();
    },
    ...definition.methods,
  };
  return { instance, definition, setDataCalls };
}

function loadRecorder() {
  const calls = [];
  const pending = [];
  let active = 0;
  let maxActive = 0;
  const load = (id, variant) => {
    calls.push({ id, variant });
    active += 1;
    if (active > maxActive) maxActive = active;
    let resolveTask;
    let rejectTask;
    const promise = new Promise((resolve, reject) => {
      resolveTask = resolve;
      rejectTask = reject;
    });
    pending.push({
      id,
      variant,
      resolve(value) { active -= 1; resolveTask(value); },
      reject(error) { active -= 1; rejectTask(error); },
    });
    return promise;
  };
  return {
    load,
    calls,
    pending,
    get active() { return active; },
    get maxActive() { return maxActive; },
  };
}

function images(count, prefix = 'image') {
  return Array.from({ length: count }, (_, index) => ({ id: `${prefix}-${index}` }));
}

test('cold open with nine images locates currentID, preserves order and loads only the selected slide', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const input = images(9);
  const opening = instance.open({
    images: input,
    currentID: 'image-4',
    load: recorder.load,
    isCurrent: () => true,
  });

  assert.equal(instance.data.open, true);
  assert.equal(instance.data.index, 4);
  assert.equal(instance.data.images.length, 9);
  assert.deepEqual(instance.data.images.map(image => image.id), input.map(image => image.id));
  assert.deepEqual(recorder.calls, [{ id: 'image-4', variant: 'preview' }]);
  assert.equal(instance.data.images[4].status, 'loading');
  assert.equal(instance.data.images[0].src, '');
  assert.equal(instance.data.images[8].src, '');

  recorder.pending[0].resolve('wxfile://authorized/image-4');
  assert.equal(await opening, true);
  assert.equal(instance.data.images[4].src, 'wxfile://authorized/image-4');
  assert.equal(instance.data.images[4].status, 'ready');
  assert.equal(instance.data.images[0].src, '');
});

test('a middle start requests slides on demand and sliding back reuses the loaded slide', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const opening = instance.open({
    images: images(9),
    currentID: 'image-3',
    load: recorder.load,
    isCurrent: () => true,
  });
  recorder.pending[0].resolve('wxfile://authorized/image-3');
  assert.equal(await opening, true);

  const toFour = instance.onChange({ detail: { current: 4 } });
  assert.equal(instance.data.index, 4);
  assert.deepEqual(recorder.calls.map(call => call.id), ['image-3', 'image-4']);
  recorder.pending[1].resolve('wxfile://authorized/image-4');
  assert.equal(await toFour, true);

  const back = instance.onChange({ detail: { current: 3 } });
  assert.equal(await back, true);
  assert.equal(recorder.calls.length, 2);
  assert.equal(instance.data.images[3].src, 'wxfile://authorized/image-3');
  assert.equal(instance.data.images[4].src, 'wxfile://authorized/image-4');

  const toFive = instance.onChange({ detail: { current: 5 } });
  assert.equal(recorder.calls.length, 3);
  assert.equal(recorder.calls[2].id, 'image-5');
  recorder.pending[2].resolve('wxfile://authorized/image-5');
  assert.equal(await toFive, true);
  assert.equal(instance.data.images[5].src, 'wxfile://authorized/image-5');
});

test('a single-image gallery uses one slot and close is idempotent', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  let closes = 0;
  const opening = instance.open({
    images: [{ id: 'only' }],
    currentID: 'only',
    load: recorder.load,
    isCurrent: () => true,
    onClose: () => { closes += 1; },
  });

  assert.equal(instance.data.images.length, 1);
  assert.equal(instance.data.index, 0);
  assert.deepEqual(recorder.calls, [{ id: 'only', variant: 'preview' }]);
  recorder.pending[0].resolve('wxfile://authorized/only');
  assert.equal(await opening, true);

  instance.close();
  instance.close();
  assert.equal(closes, 1);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
});

test('startOriginal upgrades only the current slide and keeps its preview as an immediate placeholder', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const input = [
    { id: 'a', preview: 'wxfile://authorized/preview-a' },
    { id: 'b', preview: 'wxfile://authorized/preview-b' },
    { id: 'c', preview: 'wxfile://authorized/preview-c' },
  ];
  const opening = instance.open({
    images: input,
    currentID: 'b',
    startOriginal: true,
    load: recorder.load,
    isCurrent: () => true,
  });

  assert.equal(instance.data.index, 1);
  assert.equal(instance.data.images[1].variant, 'original');
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/preview-b');
  assert.equal(instance.data.images[0].variant, 'preview');
  assert.equal(instance.data.images[2].variant, 'preview');
  assert.deepEqual(recorder.calls, [{ id: 'b', variant: 'original' }]);

  const toC = instance.onChange({ detail: { current: 2 } });
  assert.equal(await toC, true);
  assert.equal(instance.data.images[2].src, 'wxfile://authorized/preview-c');
  assert.equal(recorder.calls.length, 1);

  recorder.pending[0].resolve('wxfile://authorized/original-b');
  assert.equal(await opening, true);
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/original-b');
  assert.equal(instance.data.images[1].variant, 'original');
  assert.equal(instance.data.images[2].src, 'wxfile://authorized/preview-c');
  assert.equal(instance.data.index, 2);
});

test('viewOriginal upgrades the current slide without downloading the other slides', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const opening = instance.open({
    images: images(3),
    currentID: 'image-0',
    load: recorder.load,
    isCurrent: () => true,
  });
  recorder.pending[0].resolve('wxfile://authorized/preview-0');
  assert.equal(await opening, true);

  const upgrade = instance.viewOriginal();
  assert.deepEqual(recorder.calls[1], { id: 'image-0', variant: 'original' });
  assert.equal(instance.data.images[0].variant, 'original');
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-0');
  assert.equal(instance.data.images[1].status, 'idle');
  assert.equal(instance.data.images[2].status, 'idle');

  recorder.pending[1].resolve('wxfile://authorized/original-0');
  assert.equal(await upgrade, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/original-0');

  const toOne = instance.onChange({ detail: { current: 1 } });
  recorder.pending[2].resolve('wxfile://authorized/preview-1');
  assert.equal(await toOne, true);
  const back = instance.onChange({ detail: { current: 0 } });
  assert.equal(await back, true);
  assert.equal(recorder.calls.length, 3);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/original-0');
});

test('a failed preview shows a retry action while other slides remain independently usable', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const opening = instance.open({
    images: images(3),
    currentID: 'image-0',
    load: recorder.load,
    isCurrent: () => true,
  });
  recorder.pending[0].reject(new Error('expired'));
  assert.equal(await opening, false);
  assert.equal(instance.data.images[0].status, 'error');
  assert.equal(instance.data.images[0].src, '');
  assert.match(instance.data.images[0].error, /失败/);

  const toOne = instance.onChange({ detail: { current: 1 } });
  assert.deepEqual(recorder.calls[1], { id: 'image-1', variant: 'preview' });
  recorder.pending[1].resolve('wxfile://authorized/preview-1');
  assert.equal(await toOne, true);
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/preview-1');
  assert.equal(instance.data.images[0].status, 'error');

  const back = instance.onChange({ detail: { current: 0 } });
  assert.equal(await back, false);
  assert.equal(recorder.calls.length, 2);

  const retry = instance.retry();
  assert.deepEqual(recorder.calls[2], { id: 'image-0', variant: 'preview' });
  recorder.pending[2].resolve('wxfile://authorized/preview-0');
  assert.equal(await retry, true);
  assert.equal(instance.data.images[0].status, 'ready');
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-0');
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/preview-1');
});

test('a failed original keeps the preview visible and retries only the current original', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const opening = instance.open({
    images: [{ id: 'a', preview: 'wxfile://authorized/preview-a' }, { id: 'b' }],
    currentID: 'a',
    load: recorder.load,
    isCurrent: () => true,
  });
  assert.equal(await opening, true);
  assert.equal(recorder.calls.length, 0);

  const upgrade = instance.viewOriginal();
  assert.deepEqual(recorder.calls, [{ id: 'a', variant: 'original' }]);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-a');
  recorder.pending[0].reject(new Error('expired'));
  assert.equal(await upgrade, false);
  assert.equal(instance.data.images[0].status, 'error');
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-a');
  assert.match(instance.data.images[0].error, /原图/);

  const toB = instance.onChange({ detail: { current: 1 } });
  assert.deepEqual(recorder.calls[1], { id: 'b', variant: 'preview' });
  recorder.pending[1].resolve('wxfile://authorized/preview-b');
  assert.equal(await toB, true);
  assert.equal(instance.data.index, 1);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-a');

  const back = instance.onChange({ detail: { current: 0 } });
  assert.equal(await back, false);
  assert.equal(recorder.calls.length, 2);

  const retry = instance.retry();
  assert.deepEqual(recorder.calls[2], { id: 'a', variant: 'original' });
  recorder.pending[2].resolve('wxfile://authorized/original-a');
  assert.equal(await retry, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/original-a');
  assert.equal(instance.data.images[0].status, 'ready');
});

test('rapid swipes cap active loads, prioritize the visible slide and apply late responses to their own slots', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  const opening = instance.open({
    images: images(5),
    currentID: 'image-0',
    load: recorder.load,
    isCurrent: () => true,
  });
  assert.equal(recorder.calls.length, 1);
  assert.equal(recorder.maxActive, 1);

  const toOne = instance.onChange({ detail: { current: 1 } });
  const toTwo = instance.onChange({ detail: { current: 2 } });
  assert.deepEqual(recorder.calls.map(call => call.id), ['image-0', 'image-1']);
  assert.equal(recorder.maxActive, 2);
  assert.equal(recorder.active, 2);

  recorder.pending[1].resolve('wxfile://authorized/preview-1');
  assert.equal(await toOne, true);
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/preview-1');
  assert.equal(instance.data.images[0].src, '');
  assert.equal(recorder.calls.length, 3);
  assert.deepEqual(recorder.calls[2], { id: 'image-2', variant: 'preview' });

  recorder.pending[0].resolve('wxfile://authorized/preview-0');
  assert.equal(await opening, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/preview-0');
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/preview-1');
  assert.equal(instance.data.images[2].src, '');

  recorder.pending[2].resolve('wxfile://authorized/preview-2');
  assert.equal(await toTwo, true);
  assert.equal(instance.data.images[2].src, 'wxfile://authorized/preview-2');
  assert.equal(instance.data.images[3].src, '');
  assert.ok(recorder.maxActive <= 2);
});

test('rapid swipes keep only the latest waiting page', async t => {
  const { instance } = createGallery(t);
  const loads = loadRecorder();
  instance.open({
    images: images(6),
    currentID: 'image-0',
    load: loads.load,
    isCurrent: () => true,
  });

  instance.onChange({ detail: { current: 1 } });
  instance.onChange({ detail: { current: 2 } });
  instance.onChange({ detail: { current: 3 } });
  instance.onChange({ detail: { current: 4 } });
  assert.deepEqual(loads.calls.map(call => call.id), ['image-0', 'image-1']);

  loads.pending[0].resolve('wxfile://authorized/0');
  await flush();
  assert.deepEqual(loads.calls.map(call => call.id), ['image-0', 'image-1', 'image-4']);

  loads.pending[1].resolve('wxfile://authorized/1');
  await flush();
  assert.equal(loads.calls.length, 3);
  assert.deepEqual(loads.calls[2], { id: 'image-4', variant: 'preview' });
});

test('closing settles pending work and a reopened gallery does not resurrect the old preview', async t => {
  const { instance } = createGallery(t);
  const oldRecorder = loadRecorder();
  let closes = 0;
  const openingOld = instance.open({
    images: [{ id: 'old' }],
    currentID: 'old',
    load: oldRecorder.load,
    isCurrent: () => true,
    onClose: () => { closes += 1; },
  });
  instance.close();
  instance.close();
  assert.equal(closes, 1);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(await openingOld, false);

  const newRecorder = loadRecorder();
  const openingNew = instance.open({
    images: [{ id: 'new' }],
    currentID: 'new',
    load: newRecorder.load,
    isCurrent: () => true,
  });
  newRecorder.pending[0].resolve('wxfile://authorized/new');
  assert.equal(await openingNew, true);
  oldRecorder.pending[0].resolve('wxfile://authorized/old');
  await flush();

  assert.equal(instance.data.open, true);
  assert.equal(instance.data.index, 0);
  assert.equal(instance.data.images.length, 1);
  assert.equal(instance.data.images[0].id, 'new');
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/new');
});

test('a late response after the page context stops being current closes and clears the gallery', async t => {
  const { instance } = createGallery(t);
  const recorder = loadRecorder();
  let current = true;
  let closes = 0;
  const opening = instance.open({
    images: images(2),
    currentID: 'image-0',
    load: recorder.load,
    isCurrent: () => current,
    onClose: () => { closes += 1; },
  });
  current = false;
  recorder.pending[0].resolve('wxfile://authorized/late');
  assert.equal(await opening, false);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(closes, 1);

  instance.close();
  assert.equal(closes, 1);

  const moved = instance.onChange({ detail: { current: 1 } });
  assert.equal(await moved, false);
  assert.equal(recorder.calls.length, 1);
});

test('a throwing isCurrent after open closes exactly once and clears the gallery', async t => {
  const { instance } = createGallery(t);
  const loads = loadRecorder();
  let current = true;
  let closes = 0;
  const opening = instance.open({
    images: [{ id: 'a' }],
    currentID: 'a',
    load: loads.load,
    isCurrent: () => {
      if (!current) throw new Error('gone');
      return true;
    },
    onClose: () => { closes += 1; },
  });
  current = false;
  loads.pending[0].resolve('wxfile://authorized/a');
  assert.equal(await opening, false);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(closes, 1);

  instance.close();
  assert.equal(closes, 1);
});

test('open validates isCurrent before opening or drawing cached sources', async t => {
  const { instance } = createGallery(t);
  const calls = [];
  const base = {
    images: [{ id: 'cached', preview: 'wxfile://authorized/cached' }],
    load: (id, variant) => {
      calls.push({ id, variant });
      return Promise.resolve('unexpected');
    },
  };

  assert.equal(await instance.open({ ...base, isCurrent: () => false }), false);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(calls.length, 0);

  assert.equal(await instance.open({ ...base, isCurrent: () => { throw new Error('gone'); } }), false);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(calls.length, 0);
});

test('open replacing an active gallery closes A exactly once and ignores A native events', async t => {
  const { instance } = createGallery(t);
  const oldLoads = loadRecorder();
  let oldCloses = 0;
  instance.open({
    images: [{ id: 'old' }],
    currentID: 'old',
    load: oldLoads.load,
    isCurrent: () => true,
    onClose: () => { oldCloses += 1; },
  });
  const oldGeneration = instance.data.generation;

  const newLoads = loadRecorder();
  let newCloses = 0;
  const opening = instance.open({
    images: [{ id: 'new' }],
    currentID: 'new',
    load: newLoads.load,
    isCurrent: () => true,
    onClose: () => { newCloses += 1; },
  });
  const newGeneration = instance.data.generation;

  assert.equal(oldCloses, 1);
  assert.notEqual(oldGeneration, newGeneration);
  assert.equal(newLoads.calls.length, 1);

  const stale = {
    currentTarget: {
      dataset: {
        id: 'old',
        src: 'wxfile://authorized/old',
        generation: oldGeneration,
      },
    },
  };
  instance.onBeforeLeave(stale);
  instance.onImageError(stale);
  instance.onScale({ currentTarget: stale.currentTarget, detail: { scale: 2 } });
  instance.onChange({ currentTarget: stale.currentTarget, detail: { current: 3 } });

  assert.equal(instance.data.open, true);
  assert.equal(newCloses, 0);
  assert.equal(oldCloses, 1);

  newLoads.pending[0].resolve('wxfile://authorized/new');
  assert.equal(await opening, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/new');

  instance.onImageTap();
  instance.onImageTap();
  assert.equal(instance.data.zoomed, true);
  instance.onScale({ currentTarget: stale.currentTarget, detail: { scale: 2 } });
  instance.onScale({ currentTarget: stale.currentTarget, detail: { scale: 1 } });
  assert.equal(instance.data.zoomed, true);

  oldLoads.pending[0].resolve('wxfile://authorized/old');
  await flush();
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/new');
});

test('a swipe or zoom that discovers a stale page context closes once and clears the gallery', async t => {
  const { instance } = createGallery(t);
  let current = true;
  let closes = 0;
  const opening = instance.open({
    images: [
      { id: 'a', preview: 'wxfile://authorized/a' },
      { id: 'b', preview: 'wxfile://authorized/b' },
    ],
    currentID: 'a',
    isCurrent: () => current,
    onClose: () => { closes += 1; },
  });
  assert.equal(await opening, true);

  current = false;
  assert.equal(await instance.onChange({ detail: { current: 1 } }), false);
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(closes, 1);

  instance.close();
  assert.equal(closes, 1);

  current = true;
  closes = 0;
  const reopened = instance.open({
    images: [{ id: 'c', preview: 'wxfile://authorized/c' }],
    currentID: 'c',
    isCurrent: () => current,
    onClose: () => { closes += 1; },
  });
  assert.equal(await reopened, true);

  instance.onImageTap();
  instance.onImageTap();
  assert.equal(instance.data.zoomed, true);

  current = false;
  instance.onScale({ detail: { scale: 2 } });
  assert.equal(instance.data.open, false);
  assert.equal(instance.data.images.length, 0);
  assert.equal(closes, 1);

  instance.close();
  assert.equal(closes, 1);
});

test('a shared original/preview decode failure invalidates both and retry remounts before loading', async t => {
  const { instance, setDataCalls } = createGallery(t);
  const loads = loadRecorder();
  const invalidations = [];
  const opening = instance.open({
    images: [{
      id: 'shared',
      preview: 'wxfile://authorized/shared',
      original: 'wxfile://authorized/shared',
    }],
    currentID: 'shared',
    startOriginal: true,
    load: loads.load,
    isCurrent: () => true,
    invalidate: (id, variant, failedSrc) => invalidations.push({ id, variant, failedSrc }),
  });
  assert.equal(await opening, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/shared');
  assert.equal(loads.calls.length, 0);

  const errorEvent = {
    currentTarget: {
      dataset: { id: 'shared', src: 'wxfile://authorized/shared' },
    },
  };
  instance.onImageError(errorEvent);
  assert.equal(instance.data.images[0].src, '');
  assert.equal(instance.data.images[0].preview, '');
  assert.equal(instance.data.images[0].original, '');
  assert.equal(instance.data.images[0].status, 'error');
  assert.deepEqual(invalidations.map(item => item.variant).sort(), ['original', 'preview']);
  assert.ok(invalidations.every(item => item.id === 'shared' && item.failedSrc === 'wxfile://authorized/shared'));

  await flush();
  assert.equal(loads.calls.length, 0);

  instance.onImageError(errorEvent);
  await flush();
  assert.equal(invalidations.length, 2);
  assert.equal(loads.calls.length, 0);

  setDataCalls.length = 0;
  const retry = instance.retry();
  assert.equal(instance.data.images[0].status, 'loading');
  assert.ok(setDataCalls.flat().includes('images[0].src'));
  assert.deepEqual(loads.calls, [{ id: 'shared', variant: 'original' }]);
  assert.equal(loads.active, 1);

  loads.pending[0].resolve('wxfile://authorized/shared-new');
  assert.equal(await retry, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/shared-new');
  assert.equal(instance.data.images[0].original, 'wxfile://authorized/shared-new');
  assert.equal(instance.data.images[0].status, 'ready');
});

test('per-image updates use local dynamic setData paths instead of the whole images array', async t => {
  const { instance, setDataCalls } = createGallery(t);
  const loads = loadRecorder();
  const opening = instance.open({
    images: images(6),
    currentID: 'image-1',
    load: loads.load,
    isCurrent: () => true,
  });
  setDataCalls.length = 0;

  loads.pending[0].resolve('wxfile://authorized/image-1');
  assert.equal(await opening, true);

  const keys = setDataCalls.flat();
  assert.ok(keys.includes('images[1].src'));
  assert.ok(keys.includes('images[1].status'));
  assert.ok(!keys.includes('images'));
});

test('repeated close and open keeps at most two unfinished loaders', async t => {
  const { instance } = createGallery(t);
  const loads = loadRecorder();
  const openOne = id => instance.open({
    images: [{ id }],
    currentID: id,
    load: loads.load,
    isCurrent: () => true,
  });

  openOne('first');
  instance.close();
  openOne('second');
  instance.close();
  const opening = openOne('third');

  assert.equal(loads.calls.length, 2);
  assert.equal(loads.active, 2);
  assert.equal(loads.maxActive, 2);

  loads.pending[0].resolve('wxfile://authorized/first');
  await flush();
  assert.equal(loads.calls.length, 3);
  assert.deepEqual(loads.calls[2], { id: 'third', variant: 'preview' });
  assert.equal(loads.maxActive, 2);

  loads.pending[1].resolve('wxfile://authorized/second');
  loads.pending[2].resolve('wxfile://authorized/third');
  assert.equal(await opening, true);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/third');
  assert.ok(loads.maxActive <= 2);
});

test('the first pinch has a mounted native zoom surface; only it or a zoomed drag stops the native swiper', () => {
  const wxml = fs.readFileSync(componentRoot + '.wxml', 'utf8');
  const zoom = wxml.match(/<movable-area\b[^>]*>/)[0];
  assert.doesNotMatch(zoom, /wx:if="/, 'do not mount the pinch target during touchstart');
  for (const surface of [zoom, wxml.match(/<movable-view\b[^>]*>/)[0]]) {
    assert.match(surface, /data-mount="\{\{imageMount\}\}"/, '翻回同一张图时忽略旧节点的缩放手势');
  }
  assert.match(zoom, /scale-area="\{\{true\}\}"/);
  assert.match(zoom, /data-zoomed="\{\{zoomed\}\}"/);
  assert.match(zoom, /bindtouchmove="\{\{gesture\.routeTouchMove\}\}"/);
  assert.match(wxml, /<movable-view[^>]*direction="\{\{zoomed [^"]*'all'[^"]*'none'\}\}"[^>]*scale="\{\{true\}\}"/);
  const module = {exports:{}};
  vm.runInNewContext(fs.readFileSync(componentRoot + '.wxs', 'utf8'), {module});
  const touch = (fingerCount, zoomed = false) => ({touches: Array.from({length:fingerCount}, () => ({})), currentTarget: {dataset:{zoomed}}});
  const route = module.exports.routeTouchMove;
  assert.notEqual(route(touch(1)), false, 'at 1× let the swiper see a single finger');
  assert.equal(route(touch(2)), false, 'two fingers interact with the existing zoom surface');
  assert.equal(route(touch(1, true)), false, 'a single finger at >1× pans instead of changing slides');
  assert.notEqual(route(touch(1, false)), false, 'when fit is restored the swiper can move');
});

test('first fit opens the cached light preview and zoom requests only the current original once', async t => {
  const { instance, setDataCalls } = createGallery(t);
  const loads = loadRecorder();
  assert.equal(await instance.open({
    images: [{ id: 'a', preview: 'wxfile://authorized/a-small' }, { id: 'b', preview: 'wxfile://authorized/b-small' }],
    currentID: 'a', load: loads.load, isCurrent: () => true, originalOnZoom: true,
  }), true);
  assert.deepEqual(loads.calls, []);
  const before = setDataCalls.length;
  instance.onGalleryTouchStart({ touches: [{}, {}] });
  assert.equal(setDataCalls.length, before, 'the first touch does not mount or replace the original image node');
  instance.onScale({ detail: { scale: 1.1 } });
  assert.equal(instance.data.zoomed, true);
  assert.deepEqual(loads.calls, []);
  instance.onScale({ detail: { scale: 1.5 } });
  instance.onScale({ detail: { scale: 2 } });
  assert.deepEqual(loads.calls, [{ id: 'a', variant: 'original' }]);
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/a-small');
  loads.pending[0].resolve('wxfile://authorized/a-original');
  await flush();
  assert.equal(instance.data.images[0].src, 'wxfile://authorized/a-original');
  instance.onScale({ detail: { scale: 1 } });
  assert.equal(instance.data.zoomed, false);
  await instance.onChange({ detail: { current: 1 } });
  assert.equal(instance.data.images[1].src, 'wxfile://authorized/b-small');
  assert.deepEqual(loads.calls, [{ id: 'a', variant: 'original' }]);
  instance.onScale({ detail: { scale: 2 }, currentTarget: { dataset: { index: 0 } } });
  assert.equal(instance.data.zoomed, false, 'delayed scale from previous slide is ignored');
  assert.equal(loads.calls.length, 1);
  const stale = { currentTarget: { dataset: { index: 1, generation: instance.data.generation, mount: instance.data.imageMount } } };
  await instance.onChange({ detail: { current: 0 } });
  await instance.onChange({ detail: { current: 1 } });
  instance.onScale({ ...stale, detail: { scale: 2 } });
  assert.equal(instance.data.zoomed, false, '翻回同一张图后旧手势不能再次触发放大');
  assert.equal(loads.calls.length, 1);
  instance.onScale({ detail: { scale: 1.1 } });
  instance.onZoomTouchEnd({ ...stale, touches: [] });
  assert.equal(instance.data.zoomScale, 1, '旧手势结束不能打断当前的双指缩放');
});

test('reader zoom keeps the rendered preview under the original until its image load event', { skip: !fs.existsSync(compiler) }, async t => {
  const { instance } = createGallery(t);
  const file = './components/note-image-gallery/note-image-gallery';
  const runtime = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file + '.wxml', file + '.wxs'], {
    cwd: path.join(__dirname, '../miniprogram'), encoding: 'utf8', timeout: 10000,
  }), runtime);
  const render = runtime.$gwx(file + '.wxml');
  function zoomImages(node = render(instance.data)) {
    if (node.tag === 'wx-movable-view') return Array.from(node.children, child => child.attr);
    return Array.from(node.children || []).flatMap(zoomImages);
  }
  const preview = 'https://example.test/shared-image/a/reader-preview';
  const original = 'https://example.test/shared-image/a';
  const loads = loadRecorder();
  const options = { images: [{ id: 'a', preview }], originalOnZoom: true, load: loads.load };
  for (const gesture of ['pinch', 'double tap']) {
    await instance.open(options);
    assert.deepEqual(zoomImages().map(image => image.src), [preview]);
    if (gesture === 'pinch') {
      instance.onScale({ detail: { scale: 1.8 } });
      instance.onZoomTouchEnd({ touches: [] });
    } else {
      instance.onImageTap();
      instance.onImageTap();
    }
    const scale = instance.data.zoomScale;
    loads.pending.at(-1).resolve(original);
    await flush();
    const layers = zoomImages();
    assert.deepEqual(layers.map(image => image.src), [preview, original], '拿到签名地址时原图还没有加载完成');
    assert.deepEqual(layers.map(image => image.ariaHidden), [false, true]);
    assert.match(layers[1].style, /opacity:\s*0/);
    assert.match(JSON.stringify(render(instance.data)), /正在加载原图/);
    const imageEvent = layer => ({ currentTarget: { dataset: {
      id: layer['data-id'], src: layer['data-src'], index: layer['data-index'],
      generation: layer['data-generation'], mount: layer['data-mount'],
    } } });
    assert.equal(layers[1]['data-mount'], instance.data.imageMount);
    instance[layers[1].bindload](imageEvent(layers[1]));
    assert.deepEqual(zoomImages().map(image => image.ariaHidden), [true, false]);
    assert.match(zoomImages()[1].style, /opacity:\s*1/);
    assert.doesNotMatch(JSON.stringify(render(instance.data)), /正在加载原图/);
    instance[layers[0].binderror](imageEvent(layers[0]));
    assert.deepEqual(zoomImages().map(image => image.src), [original], '预览失效不影响已可见的原图');
    assert.equal(instance.data.zoomScale, scale);
    instance.close();
  }
  assert.deepEqual(loads.calls, Array(2).fill({ id: 'a', variant: 'original' }));
});

test('an original decode failure and retry never unmount the zoomed preview', async t => {
  const { instance, setDataCalls } = createGallery(t);
  const loads = loadRecorder();
  const options = { images: [{ id: 'a', preview: 'small' }, { id: 'b', preview: 'other' }], originalOnZoom: true, load: loads.load };
  await instance.open(options);
  instance.onScale({ detail: { scale: 2 } });
  loads.pending[0].resolve('first');
  await flush();
  const event = { currentTarget: { dataset: { id: 'a', index: 0, src: 'first', generation: instance.data.generation } } };
  instance.onImageError(event);
  assert.equal(instance.data.images[0].src, 'small');
  assert.match(instance.data.images[0].error, /原图/);
  setDataCalls.length = 0;
  const retry = instance.retry();
  assert.ok(!setDataCalls.flat().includes('images[0].src'), '原图重试不清空预览图');
  loads.pending[1].resolve('second');
  await retry;
  instance.onOriginalLoad(event);
  assert.equal(instance.data.originalReady, false, '旧地址的回调不能显示重试中的原图');
  const current = { currentTarget: { dataset: { ...event.currentTarget.dataset, src: 'second', mount: instance.data.imageMount } } };
  instance.onOriginalLoad(current);
  assert.equal(instance.data.originalReady, true);
  await instance.onChange({ detail: { current: 1 } });
  instance.onOriginalLoad(current);
  assert.equal(instance.data.originalReady, false);
  await instance.onChange({ detail: { current: 0 } });
  instance.onOriginalLoad(current);
  assert.equal(instance.data.originalReady, false, '翻回时新挂载的原图仍需等待加载');
  instance.onImageError(current);
  assert.equal(instance.data.images[0].src, 'second', '上次展示同一张图的失效事件不影响新图层');
  instance.close();
  await instance.open({ images: [{ id: 'a', preview: 'small', original: 'second' }], startOriginal: true });
  instance.onOriginalLoad(current);
  assert.equal(instance.data.originalReady, false);
});

test('pinch scale, retained native fit and double tap preserve the active slot and restore the swiper', async t => {
  const { instance } = createGallery(t);
  const loads = loadRecorder();
  const opening = instance.open({
    images: [
      { id: 'a', preview: 'wxfile://authorized/a' },
      { id: 'b', preview: 'wxfile://authorized/b' },
    ],
    currentID: 'a',
    load: loads.load,
    isCurrent: () => true,
  });
  assert.equal(await opening, true);

  instance.onGalleryTouchStart({ touches: [{}] });
  assert.equal(instance.data.zoomed, false);

  instance.onGalleryTouchStart({ touches: [{}, {}] });
  assert.equal(instance.data.zoomed, false);
  instance.onScale({ detail: { scale: 2.4 } });
  assert.equal(instance.data.zoomed, true);
  assert.equal(instance.data.zoomScale, 1, 'the native gesture owns intermediate scales');
  instance.onZoomTouchEnd({ touches: [] });
  assert.equal(instance.data.zoomScale, 2.4, 'sync the native value once for the next command');

  instance.onImageTap();
  instance.onImageTap();
  assert.equal(instance.data.zoomed, false);
  assert.equal(instance.data.zoomScale, 1);

  instance.onImageTap();
  instance.onImageTap();
  assert.equal(instance.data.zoomed, true);
  assert.equal(instance.data.zoomScale, 2);

  instance.onScale({ detail: { scale: 2.4 } });
  instance.onScale({ detail: { scale: 1 } });
  assert.equal(instance.data.zoomed, false);

  const toB = instance.onChange({ detail: { current: 1 } });
  assert.equal(await toB, true);
  assert.equal(instance.data.index, 1);
  assert.deepEqual(loads.calls, []);
});

test('the movable mount scale event does not cancel a double-tap zoom', async t => {
  const { instance } = createGallery(t);
  const opening = instance.open({
    images: [{ id: 'a', preview: 'wxfile://authorized/a' }],
    currentID: 'a',
    isCurrent: () => true,
  });
  assert.equal(await opening, true);

  instance.onImageTap();
  instance.onImageTap();
  assert.equal(instance.data.zoomed, true);

  instance.onScale({ detail: { scale: 1 } });
  assert.equal(instance.data.zoomed, true);

  instance.onScale({ detail: { scale: 2 } });
  instance.onScale({ detail: { scale: 1 } });
  assert.equal(instance.data.zoomed, false);
});

test('closing fullscreen lets the native page-container restore vertical reading scroll', () => {
  for (const [file, state] of [
    [componentRoot + '.wxml', 'open'],
    [path.join(__dirname, '../miniprogram/pages/contentedit/contentedit.wxml'), 'galleryImagePreview'],
  ]) {
    const source = fs.readFileSync(file, 'utf8');
    const wrapper = source.match(/<page-container\b[^>]*>/g).find(tag => tag.includes('close-on-slide-down'));
    assert.ok(wrapper.includes(state));
    assert.doesNotMatch(wrapper, new RegExp('wx:if="[^"]*' + state), 'native must receive show=false before unmount');
    assert.match(wrapper, new RegExp('show="[^"]*' + state));
  }
});

test('gallery reserves capsule space only on readers that draw under the system status bar', t => {
  const { definition } = createGallery(t);
  const pageDir = path.join(__dirname, '../miniprogram/pages');
  const reader = path.join(pageDir, 'contentreader/contentreader');
  const underStatusBar = JSON.parse(fs.readFileSync(reader + '.json')).navigationStyle === 'custom';
  const galleryTag = fs.readFileSync(reader + '.wxml', 'utf8').match(/<note-image-gallery[^>]*>/)[0];
  assert.equal(galleryTag.includes('custom-navigation="{{true}}"'), underStatusBar);
  assert.doesNotMatch(fs.readFileSync(path.join(pageDir, 'teamcollection/teamcollection.wxml'), 'utf8'), /<note-image-gallery/);
  assert.equal(definition.properties.customNavigation.value, false);
});

test('component exposes the stable fullscreen contract and the current image is addressable', t => {
  const { instance, definition } = createGallery(t);
  assert.ok(Array.isArray(definition.data.images));
  assert.equal(typeof instance.open, 'function');
  assert.equal(typeof instance.onChange, 'function');
  assert.equal(typeof instance.viewOriginal, 'function');
  assert.equal(typeof instance.retry, 'function');
  assert.equal(typeof instance.close, 'function');
  assert.equal(typeof instance.onGalleryTouchStart, 'function');
  assert.equal(typeof instance.onScale, 'function');
  assert.equal(typeof instance.onZoomTouchEnd, 'function');

  const wxml = fs.readFileSync(componentRoot + '.wxml', 'utf8');
  assert.match(wxml, /<page-container/);
  assert.match(wxml, /bindbeforeleave="onBeforeLeave"/);
  assert.match(wxml, /<swiper[^>]*bindchange="onChange"/);
  assert.match(wxml, /<movable-area/);
  assert.match(wxml, /<movable-view/);
  assert.match(wxml, /mode="aspectFit"/);
  assert.match(wxml, /id="note-gallery-current-image"/);
  assert.match(wxml, /data-id="\{\{image\.id\}\}"/);
  assert.match(wxml, /data-generation="\{\{generation\}\}"/);
  assert.match(wxml, /bindtap="close"/);
  assert.match(wxml, /bindtap="retry"/);
  assert.match(wxml, /bindtap="viewOriginal"/);
  assert.match(wxml, /binderror="onImageError"/);
  assert.match(wxml, /bindtouchstart="onGalleryTouchStart"/);
  assert.match(wxml, /bindtouchend="onZoomTouchEnd"/);
  assert.match(wxml, /itemIndex === index - 1 \|\| itemIndex === index \+ 1/);
  assert.ok(wxml.includes('{{index + 1}} / {{images.length}}'));

  const json = JSON.parse(fs.readFileSync(componentRoot + '.json', 'utf8'));
  assert.equal(json.component, true);
  const wxss = fs.readFileSync(componentRoot + '.wxss', 'utf8');
  assert.match(wxss, /background:\s*#000/);
});

test('九图从第五张快滑时只铺相邻预览，切换首帧和回滑不露空图或邻页原图', { skip: !fs.existsSync(compiler) }, async t => {
  const { instance } = createGallery(t);
  const file = './components/note-image-gallery/note-image-gallery';
  const runtime = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file + '.wxml', file + '.wxs'], {
    cwd: path.join(__dirname, '../miniprogram'), encoding: 'utf8', timeout: 10000,
  }), runtime);
  const render = runtime.$gwx(file + '.wxml');
  function sources(node = render(instance.data)) {
    if (node.tag === 'wx-image') return [node.attr.src];
    return Array.from(node.children || []).flatMap(sources);
  }
  const input = images(9).map(({ id }) => ({ id, preview: 'wxfile://' + id, original: 'wxfile://large-' + id }));
  const recorder = loadRecorder();
  await instance.open({ images: input, currentID: 'image-4', load: recorder.load });
  const frames = [];
  const write = instance.setData.bind(instance);
  instance.setData = (values, done) => {
    write(values, done);
    frames.push(sources());
  };
  for (const index of [4, 5, 6, 5, 4, 3]) {
    frames.length = 0;
    await instance.onChange({ detail: { current: index, source: 'touch' } });
    const target = input.slice(index - 1, index + 2).map(image => image.preview);
    assert.deepEqual(sources(), target);
    for (const frame of frames) assert.ok(frame.includes(input[index].preview), '切换索引和挂载已就绪图片必须同步');
  }
  await instance.viewOriginal();
  await instance.onChange({ detail: { current: 4, source: 'touch' } });
  assert.deepEqual(sources(), input.slice(3, 6).map(image => image.preview));
  await instance.onChange({ detail: { current: 3, source: '' } });
  assert.equal(instance.data.index, 4, '旧的程序回写事件不能重置手势位置');
  assert.deepEqual(recorder.calls, []);
});
