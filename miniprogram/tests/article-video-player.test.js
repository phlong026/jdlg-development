'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const componentPath = path.join(__dirname, '../miniprogram/components/article-video-player/article-video-player');
const sample = {
  media_id: 'portrait-a',
  url: 'https://example.test/video-a.mp4',
  width: 216,
  height: 384,
  duration_ms: 84000
};

function createPlayer(t, methods) {
  const originalComponent = global.Component;
  const originalWx = global.wx;
  let registration;
  global.Component = definition => { registration = definition; };
  t.after(() => {
    global.Component = originalComponent;
    global.wx = originalWx;
    delete require.cache[require.resolve(componentPath)];
  });
  const calls = [];
  const fullContext = {
    play() { calls.push('play'); },
    pause() { calls.push('pause'); },
    seek(time) { calls.push(['seek', time]); },
    requestFullScreen(options) { calls.push(['fullscreen', options]); }
  };
  global.wx = {
    createVideoContext(id, scope) {
      assert.equal(id, 'article-video');
      assert.equal(scope, instance);
      return methods === undefined ? fullContext : methods;
    }
  };
  require(componentPath);
  const events = [];
  const instance = {
    data: { ...registration.data },
    setData(updates) { Object.assign(this.data, updates); },
    triggerEvent(type, detail) { events.push([type, detail]); },
    ...registration.methods
  };
  const setAsset = asset => {
    instance.data.asset = asset;
    registration.properties.asset.observer.call(instance, asset);
  };
  const key = () => instance.data.sources[0].key;
  const emit = (type, detail = {}, sourceKey = key()) => instance.handleVideoEvent({
    type, detail, currentTarget: { dataset: { sourceKey } }
  });
  const slide = (value, commit = false, sourceKey = key()) => {
    const method = commit ? 'seekChanged' : 'seekChanging';
    instance[method]({ detail: { value }, currentTarget: { dataset: { sourceKey } } });
  };
  setAsset(sample);
  registration.lifetimes.attached.call(instance);
  return { instance, calls, events, setAsset, key, emit, slide, properties: registration.properties };
}

const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';

test('note playback keeps one video when the portrait, landscape and comments layouts switch', { skip: !fs.existsSync(compiler) }, t => {
  const { instance, emit, key, properties } = createPlayer(t);
  const file = './components/article-video-player/article-video-player.wxml';
  const runtime = { window: {}, console };
  const source = execFileSync(compiler, [file], { cwd: path.resolve(__dirname, '../miniprogram'), encoding: 'utf8', timeout: 10000 });
  vm.runInNewContext(source, runtime);
  const render = runtime.$gwx(file);
  const tree = data => render({ ...instance.data, ...data }).children[0];
  const bar = node => node.children.find(item => item.attr.class === 'article-player__toolbar');
  const video = node => node.children.find(item => item.tag === 'wx-video').attr;
  const frame = tree({});
  assert.equal(frame.attr.style, 'width:216px;height:384px');
  assert.equal(bar(frame).children[0].attr.activeColor, '#e8bc78');
  assert.equal(bar(frame).children[1].children[0], '00:00 / 01:24');

  for (const field of ['noteStage', 'noteCompact', 'noteLandscape', 'noteLandscapeHeight']) assert.ok(properties[field], field);
  emit('play');
  emit('timeupdate', { currentTime: 21 });
  const stage = { noteStage: true, tapToToggle: true, showMuteButton: true, objectFit: 'cover' };
  const portrait = tree(stage);
  assert.equal(portrait.attr.style, 'width:100%;height:100%');
  assert.equal(video(portrait).objectFit, 'cover');
  const controls = bar(portrait).children;
  assert.deepEqual(Array.from(controls, node => node.attr.ariaLabel || node.children[0]),
    ['暂停', '00:21', '视频进度', '01:24', '静音', '全屏']);
  assert.equal(controls[2].attr.activeColor, '#ffffff');
  assert.doesNotMatch(JSON.stringify(portrait), /全屏观看/);

  const wide = { ...stage, noteLandscape: true, noteLandscapeHeight: 210, objectFit: 'contain' };
  const landscape = tree(wide);
  assert.equal(video(landscape).objectFit, 'contain');
  assert.match(video(landscape).style, /height:210px/);
  assert.match(JSON.stringify(landscape), /全屏观看/);
  assert.equal((JSON.stringify(landscape).match(/"catchtap":"enterFullscreen"/g) || []).length, 2);

  emit('pause');
  const comments = tree({ ...wide, noteCompact: true });
  assert.equal(comments.children.filter(item => item.tag === 'wx-video').length, 1);
  assert.equal(video(comments)['data-source-key'], key());
  assert.equal(video(comments).src, video(portrait).src);
  assert.doesNotMatch(JSON.stringify(comments), /全屏观看|wx-button|210px/);
  assert.match(JSON.stringify(comments), /togglePicturePlayback/);
  assert.equal(bar(comments).children.length, 1);
  assert.equal(bar(comments).children[0].attr.value, 250);
  assert.equal(bar(comments).children[0].attr.bindchange, 'seekChanged');
  assert.equal(bar(tree(wide)).children[2].attr.value, 250);

  emit('fullscreenchange', { fullScreen: true });
  const full = tree(wide);
  assert.equal(video(full).controls, true);
  assert.doesNotMatch(JSON.stringify(full), /全屏观看|wx-slider|210px/);
});

test('video metadata drives progress and time without changing the article frame', t => {
  const { instance, emit, events } = createPlayer(t);
  assert.equal(instance.data.durationLabel, '01:24');
  assert.equal(instance.data.frameWidth, 216);
  assert.equal(instance.data.frameHeight, 384);
  const metadata = { duration: 88.5, width: 576, height: 1024 };
  emit('loadedmetadata', metadata);
  assert.equal(instance.data.duration, 88.5);
  assert.equal(instance.data.durationLabel, '01:28');
  assert.equal(instance.data.frameHeight, 384);
  assert.equal(events[0][1], metadata);
  emit('timeupdate', { currentTime: 27.1, duration: 88.5 });
  assert.equal(instance.data.timeLabel, '00:27');
  assert.equal(instance.data.progress, 306);
});

test('drags preview a bounded time and seek only when released', t => {
  const { instance, emit, calls, slide } = createPlayer(t);
  slide(750);
  emit('timeupdate', { duration: 84, currentTime: 1.5 });
  assert.equal(instance.data.timeLabel, '01:03');
  assert.deepEqual(calls, []);
  slide(2000, true);
  assert.deepEqual(calls, [['seek', 84]]);
  assert.equal(instance.data.progress, 1000);
  slide(-40, true);
  assert.deepEqual(calls.at(-1), ['seek', 0]);
  slide('invalid', true);
  assert.equal(calls.length, 2);
  emit('timeupdate', { duration: 84, currentTime: 21 });
  assert.equal(instance.data.timeLabel, '00:21');
});

test('native lifecycle events remain available to the host and button requests use video context', t => {
  const { instance, emit, events, calls } = createPlayer(t);
  const detail = { original: true };
  instance.togglePlayback();
  emit('play', detail);
  emit('waiting', detail);
  assert.equal(instance.data.playing, true);
  instance.togglePlayback();
  emit('pause', detail);
  assert.equal(instance.data.playing, false);
  instance.enterFullscreen();
  const fullscreen = { fullScreen: true, direction: 'vertical' };
  emit('fullscreenchange', fullscreen);
  assert.equal(instance.data.fullscreen, true);
  emit('fullscreenchange', { fullScreen: false });
  emit('ended', detail);
  assert.equal(instance.data.progress, 1000);
  instance.togglePlayback();
  instance.pause();
  emit('ratechange', detail);
  emit('error', detail);
  assert.deepEqual(calls, ['play', 'pause', ['fullscreen', {}], ['seek', 0], 'play', 'pause']);
  assert.deepEqual(events.map(event => event[0]), [
    'play', 'waiting', 'pause', 'fullscreenchange', 'fullscreenchange', 'ended', 'ratechange', 'error'
  ]);
  assert.equal(events[3][1], fullscreen);
  assert.equal(events.at(-1)[1], detail);
});

test('exposes play to the host without changing source or progress', t => {
  const { instance, emit, calls, key } = createPlayer(t);
  const activeKey = key();
  emit('timeupdate', { currentTime: 12 });
  instance.play();
  assert.deepEqual(calls, ['play']);
  assert.equal(instance.data.timeLabel, '00:12');
  assert.equal(key(), activeKey);
});

test('changing sources rejects late media and slider events, clears metadata and disables unknown-duration seeks', t => {
  const { instance, setAsset, emit, events, calls, key, slide } = createPlayer(t);
  const firstKey = key();
  emit('play');
  emit('timeupdate', { currentTime: 35.5, duration: 84 });
  slide(900);
  setAsset({ media_id: 'landscape-b', url: 'https://example.test/video-b.mp4', height: 185 });
  assert.notEqual(key(), firstKey);
  emit('timeupdate', { currentTime: 80, duration: 90 }, firstKey);
  emit('pause', {}, firstKey);
  assert.equal(instance.data.durationLabel, '--:--');
  assert.equal(instance.data.progress, 0);
  assert.equal(instance.data.playing, false);
  assert.equal(events.length, 2);
  slide(500, true);
  assert.deepEqual(calls, []);
  assert.equal(instance.data.frameWidth, 0);
  setAsset({ ...sample, height: 300 });
  const renewedKey = key();
  assert.notEqual(renewedKey, firstKey);
  assert.equal(instance.data.frameHeight, 300);
  emit('timeupdate', { currentTime: 14 });
  setAsset({ ...sample, width: 186, height: 330 });
  assert.equal(instance.data.frameWidth, 186);
  assert.equal(instance.data.frameHeight, 330);
  assert.equal(instance.data.timeLabel, '00:14');
  assert.equal(key(), renewedKey);
  slide(600, true, firstKey);
  assert.deepEqual(calls, []);
  slide(250, true);
  assert.deepEqual(calls, [['seek', 21]]);
});

test('uses native controls when context features are unavailable', t => {
  const { instance } = createPlayer(t, { play() {}, pause() {} });
  instance.enterFullscreen();
  assert.equal(instance.data.nativeControls, true);
});

test('uses native controls when same-layer rendering fails', t => {
  const { instance, emit } = createPlayer(t);
  assert.equal(instance.data.nativeControls, false);
  emit('rendererror');
  assert.equal(instance.data.nativeControls, true);
  const markup = fs.readFileSync(componentPath + '.wxml', 'utf8');
  assert.match(markup, /controls="{{nativeControls \|\| fullscreen}}"/);
  assert.match(markup, /bindrendererror="handleVideoEvent"/);
  assert.match(markup, /bindchanging="seekChanging" bindchange="seekChanged"/);
});

test('picture taps pause and resume the current note without moving its playback position', t => {
  const { instance, emit, key, calls, slide } = createPlayer(t);
  instance.data.tapToToggle = true;
  const tap = () => instance.togglePicturePlayback({ currentTarget: { dataset: { sourceKey: key() } } });

  emit('play');
  emit('timeupdate', { currentTime: 18.25 });
  instance.togglePicturePlayback({ currentTarget: { dataset: { sourceKey: 'old' } } });
  assert.deepEqual(calls, []);
  tap();
  assert.deepEqual(calls, ['pause']);
  assert.equal(instance.data.timeLabel, '00:18');

  emit('pause');
  tap();
  assert.deepEqual(calls, ['pause', 'play']);
  assert.equal(instance.data.timeLabel, '00:18');

  emit('play');
  slide(500, true);
  instance.toggleMute();
  assert.equal(instance.data.muted, true);
  instance.enterFullscreen();
  assert.equal(instance.data.playing, true);
  assert.deepEqual(calls, ['pause', 'play', ['seek', 42], ['fullscreen', {}]]);
});

test('a video note offers replay only at the end and replays from zero', t => {
  const { instance, emit, key, calls, setAsset, slide } = createPlayer(t);
  instance.data.tapToToggle = true;
  emit('play');
  emit('timeupdate', { currentTime: 26 });
  emit('pause');
  assert.equal(instance.data.ended, false);
  instance.togglePlayback();
  assert.deepEqual(calls, ['play']);
  assert.equal(instance.data.timeLabel, '00:26');

  emit('play');
  emit('ended');
  assert.equal(instance.data.ended, true);
  instance.togglePicturePlayback({ currentTarget: { dataset: { sourceKey: key() } } });
  assert.deepEqual(calls, ['play', ['seek', 0], 'play']);
  assert.equal(instance.data.timeLabel, '00:00');
  assert.equal(instance.data.ended, false);

  emit('ended');
  slide(500, true);
  assert.equal(instance.data.ended, false);
  instance.togglePlayback();
  assert.deepEqual(calls.slice(-2), [['seek', 42], 'play']);

  emit('ended');
  setAsset({ ...sample, media_id: 'portrait-b' });
  assert.equal(instance.data.ended, false);
});
