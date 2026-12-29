'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const routes = require('../miniprogram/app.json').tabBar.list.map(item => item.pagePath);

test('20轮切换四入口，各自仅在原生滚动位置丢失时恢复，不覆盖新手势、换号或已切走页面', () => {
  let current, token = 'a', offset, callback;
  const scrolls = [];
  const wx = {
    getStorageSync: () => token,
    createSelectorQuery: () => ({
      selectViewport() { return this; },
      scrollOffset(fn) { callback = () => fn({ scrollTop: offset }); return this; },
      exec() {},
    }),
    pageScrollTo: options => scrolls.push([current.route, options.scrollTop, options.duration]),
  };
  function load(route) {
    let definition;
    const mocks = { HOME_ASSETS: {}, resolveAssetPath: x => x, initialAgentHomeData: () => ({}), cityOptionsMap: { 福建: [] } };
    const code = fs.readFileSync(path.join(__dirname, '../miniprogram', route + '.js'), 'utf8');
    vm.runInNewContext(code, {
      exports: {}, Page: p => { definition = p; }, Component: c => { definition = c; },
      wx, getApp: () => ({ globalData: {} }), getCurrentPages: () => [current], require: () => mocks,
    });
    return { ...definition, ...definition.methods, route, setData(values) { Object.assign(this.data, values); } };
  }
  const pages = routes.map(load);
  const bars = routes.map(() => load('custom-tab-bar/index'));
  for (let round = 0; round < 20; round++) {
    pages.forEach((page, index) => {
      current = page;
      const position = (index + 1) * 100;
      const before = scrolls.length;
      callback = null;
      offset = round % 2 ? 0 : position;
      const bar = bars[index];
      bar.pageLifetimes.show.call(bar);
      callback?.();
      assert.equal(bar.data.current, index);
      if (offset) assert.equal(scrolls.length, before);
      else assert.deepEqual(scrolls.at(-1), [page.route, position, 0]);
      page.setData = () => assert.fail('滚动不向视图发送数据');
      page.onPageScroll({ scrollTop: position });
    });
  }
  current = pages[0];
  const bar = bars[0];
  bar.pageLifetimes.show.call(bar);
  current.onPageScroll({ scrollTop: 50 });
  callback();
  bar.pageLifetimes.show.call(bar);
  current = pages[1];
  callback();
  token = 'b';
  current = pages[0];
  callback = null;
  bar.pageLifetimes.show.call(bar);
  callback?.();
  assert.equal(scrolls.length, 40);
});
