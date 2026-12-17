'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');

const componentPath = path.join(__dirname, '../miniprogram/components/article-layout-part/article-layout-part');
const background = {
  kind: 'background', key: 'cover-1', html: '<p>原段落</p>', style: 'border-radius:10px', url: 'wxfile://private-cover',
  intrinsicWidth: 400, intrinsicHeight: 200,
  backgroundSize: '150%', backgroundPosition: '40% 25%', backgroundRepeat: 'no-repeat'
};

function createLayout(t) {
  let definition;
  const originalComponent = global.Component;
  const originalWx = global.wx;
  global.Component = registration => { definition = registration; };
  global.wx = { nextTick: callback => callback() };
  t.after(() => {
    global.Component = originalComponent;
    global.wx = originalWx;
    delete require.cache[componentPath + '.js'];
  });
  require(componentPath);
  const queries = [];
  const instance = {
    data: { ...definition.data },
    setData(data, done) { Object.assign(this.data, data); if (done) done(); },
    createSelectorQuery() {
      return {
        selectAll() { return this; },
        boundingClientRect(callback) { this.measure = callback; return this; },
        exec() { queries.push(this.measure); }
      };
    },
    ...definition.methods
  };
  const setPart = part => {
    instance.data.part = part;
    definition.properties.part.observer.call(instance, part);
  };
  const rect = (regionIndex, width, height) => ({ dataset: { regionIndex }, width, height });
  const image = (regionIndex, detail, generation = instance.data.layoutGeneration) => ({
    detail,
    currentTarget: { dataset: { regionIndex, layoutGeneration: generation } }
  });
  setPart({ html: '<p>仅有正文</p>' });
  definition.lifetimes.ready.call(instance);
  return { instance, queries, setPart, rect, image, definition };
}

test('calculates background-size and percent position from the measured portrait viewport', t => {
  const { instance, queries, setPart, rect } = createLayout(t);
  assert.equal(queries.length, 0);
  setPart({ regions: [{ kind: 'layout', html: '<p>上一段</p>' }, background] });
  queries.shift()([rect(1, 360, 100)]);
  assert.deepEqual(instance.data.backgrounds[1].tiles.map(item => item.style), [
    'width:540px;height:270px;left:-72px;top:-42.5px'
  ]);
});

test('cover matches the frame without distortion and resize recalculates the crop', t => {
  const { instance, queries, setPart, rect, definition } = createLayout(t);
  setPart({ regions: [{
    ...background, intrinsicWidth: 160, intrinsicHeight: 320, backgroundSize: 'cover', backgroundPosition: 'center bottom'
  }] });
  queries.shift()([rect(0, 300, 180)]);
  assert.equal(instance.data.backgrounds[0].tiles[0].style, 'width:300px;height:600px;left:0px;top:-420px');
  definition.pageLifetimes.resize.call(instance);
  queries.shift()([rect(0, 140, 180)]);
  assert.equal(instance.data.backgrounds[0].tiles[0].style, 'width:140px;height:280px;left:0px;top:-100px');
});

test('uses decoded image dimensions and ignores late measurements and load events of replaced regions', t => {
  const { instance, queries, setPart, rect, image } = createLayout(t);
  const unknown = { ...background, intrinsicWidth: 0, intrinsicHeight: 0, backgroundSize: '100%' };
  setPart({ regions: [unknown] });
  const prior = instance.data.layoutGeneration;
  const late = queries.shift();
  setPart({ regions: [{ ...unknown, key: 'new', url: 'wxfile://replacement' }] });
  late([rect(0, 500, 300)]);
  queries.shift()([rect(0, 150, 100)]);
  assert.equal(instance.data.backgrounds[0]?.tiles?.length || 0, 0);
  instance.onImageLoad(image(0, { width: 400, height: 600 }, prior));
  assert.equal(queries.length, 0);
  instance.onImageLoad(image(0, { width: 250, height: 100 }));
  queries.shift()([rect(0, 150, 100)]);
  assert.equal(instance.data.backgrounds[0].tiles[0].style, 'width:150px;height:60px;left:0px;top:10px');
  instance.onImageLoad(image(0, { width: 250, height: 100 }));
  assert.equal(queries.length, 0);
});

test('failed or missing images preserve the overlay and never schedule another request', t => {
  const { instance, queries, setPart, rect, image } = createLayout(t);
  setPart({ regions: [background, { ...background, key: 'missing', url: '' }] });
  queries.shift()([rect(0, 200, 100), rect(1, 200, 100)]);
  assert.equal(instance.data.backgrounds[1]?.tiles?.length || 0, 0);
  instance.onImageError(image(0));
  assert.equal(instance.data.backgrounds[0].failed, true);
  assert.equal(instance.data.part.regions[0].html, '<p>原段落</p>');
  assert.equal(queries.length, 0);
});

test('foreground slots keep the background shell and emit tappable media events', t => {
  const { instance, definition } = createLayout(t);
  const events = [];
  instance.triggerEvent = (name, detail) => events.push({ name, detail });
  const generation = instance.data.layoutGeneration;
  instance.onForegroundTap({ currentTarget: { dataset: { mediaId: 'image-inside', layoutGeneration: generation } } });
  instance.onForegroundLongPress({ currentTarget: { dataset: { mediaId: 'image-inside', layoutGeneration: generation } } });
  instance.onForegroundTap({ currentTarget: { dataset: { mediaId: 'stale-image', layoutGeneration: generation - 1 } } });
  assert.deepEqual(events, [
    { name: 'openimage', detail: { mediaId: 'image-inside' } },
    { name: 'originalimage', detail: { mediaId: 'image-inside' } }
  ]);
  assert.equal(typeof definition.methods.onForegroundTap, 'function');
  assert.equal(typeof definition.methods.onForegroundLongPress, 'function');
  const wxml = fs.readFileSync(componentPath + '.wxml', 'utf8');
  assert.match(wxml, /region\.foreground/);
  assert.match(wxml, /class="article-background__surface"/);
  assert.match(wxml, /class="article-background__clip"/);
  assert.match(wxml, /<image[^>]*src="\{\{segment\.url\}\}"/);
  assert.match(wxml, /data-media-id="\{\{segment\.media_id\}\}"/);
  assert.match(wxml, /bindtap="onForegroundTap"/);
  assert.match(wxml, /bindlongpress="onForegroundLongPress"/);
  assert.match(wxml, /article-background__foreground-placeholder/);
  assert.equal(definition.properties.packagePreview.value, false, 'other readers preserve their existing placeholder and dimensions');
  assert.match(wxml, /bindtap="onForegroundTap"[^>]*><text>\{\{packagePreview \? '查看原图' : '图片准备中/);
  assert.match(wxml, /packagePreview \? 'aspectFit' : 'widthFix'/);
  assert.match(wxml, /packagePreview \? ';height:' \+ segment\.height \+ 'px'/);
  const wxss = fs.readFileSync(componentPath + '.wxss', 'utf8');
  assert.match(wxss, /\.article-background__foreground-image[\s\S]*z-index:\s*1/);
});

test('retains horizontal tiling with bounded native image count for tiny repeats', t => {
  const { instance, queries, setPart, rect } = createLayout(t);
  const tile = { ...background, intrinsicWidth: 50, intrinsicHeight: 30, backgroundSize: 'auto', backgroundPosition: '0% 0%' };
  setPart({ regions: [
    { ...tile, backgroundRepeat: 'repeat-x' },
    { ...tile, backgroundSize: '1px 1px', backgroundRepeat: 'repeat' }
  ] });
  queries.shift()([rect(0, 110, 80), rect(1, 110, 80)]);
  assert.deepEqual(instance.data.backgrounds[0].tiles.map(item => item.style), [
    'width:50px;height:30px;left:0px;top:0px',
    'width:50px;height:30px;left:50px;top:0px',
    'width:50px;height:30px;left:100px;top:0px'
  ]);
  assert.ok(instance.data.backgrounds[1].tiles.length <= 36);
});
