'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const loadPageMixin = require('./load-page-mixin');

const file = path.join(__dirname, '../miniprogram/utils/gallery-strip.js');
const frame = () => ({
  left: 10, right: 365, top: 100, bottom: 180, width: 355, scrollLeft: 0,
  node: { scrollEnabled: true, scrollTo: options => frames.push(options.left) },
});
let frames = [];

function runtime(options = {}) {
  frames = [];
  const timers = [], cleared = [], pending = [];
  const layout = options.layout || { frame: frame(), row: { width: 700 }, thumbs: [{ left: 10, width: 79 }, { left: 94, width: 79 }, { left: 178, width: 79 }] };
  const wx = options.native === false ? {} : {
    createSelectorQuery: () => {
      const chain = () => { const self = {}; self.fields = () => self; self.boundingClientRect = () => self; return self; };
      return { select: chain, selectAll: chain, exec: options.deferExec ? callback => pending.push(callback) : callback => callback([layout.frame, layout.row, layout.thumbs]) };
    },
  };
  const strip = loadPageMixin(file, {
    wx, setInterval: callback => { timers.push(callback); return timers.length; }, clearInterval: id => cleared.push(id),
  });
  const items = ['a', 'b', 'c'].map(media_id => ({ media_id }));
  const page = {
    ...strip.methods, data: { ...strip.data, busy: false }, _token: 'token-a', reorders: [],
    setData(values) { Object.assign(this.data, values); },
    galleryStripItems() { return items; },
    galleryStripReorder(from, to) { const [moved] = items.splice(from, 1); items.splice(to, 0, moved); page.reorders.push([from, to]); },
    ...options.page,
  };
  // deferExec：把测量结果推迟到 flush() 再交回，用来模拟测量期间页面状态发生变化。
  const flush = () => pending.splice(0).forEach(callback => callback([layout.frame, layout.row, layout.thumbs]));
  return { page, items, timers, cleared, flush };
}
const touch = (clientX, clientY = 130, identifier = 7) => ({ identifier, clientX, clientY });
const begin = (page, clientX) => page.beginGalleryDrag({ currentTarget: { dataset: { mediaId: 'a' } }, touches: [touch(clientX)], changedTouches: [touch(clientX)] });
const finish = (page, clientX, clientY) => page.finishGalleryDrag({ changedTouches: [touch(clientX, clientY)] });

test('pages can start from the default hooks and must supply items and the reorder write-back', () => {
  const bare = loadPageMixin(file, { wx: {} });
  assert.deepEqual(Object.keys(bare.data).sort(), ['galleryDragFrom', 'galleryDragOffset', 'galleryScrollLeft', 'galleryShifts']);
  // data 来自另一个沙箱，原型不同，按序列化结果比较。
  assert.equal(JSON.stringify(bare.data), JSON.stringify({ galleryDragFrom: -1, galleryDragOffset: 0, galleryShifts: [], galleryScrollLeft: 0 }));
  const page = { data: { busy: true }, ...bare.methods };
  assert.equal(page.galleryStripCanDrag(), false, '默认忙碌时既不开始拖动，也不落位');
  assert.equal(page.galleryStripDropAllowed(), false);
  page.data.busy = false;
  assert.equal(page.galleryStripCanDrag(), true);
  assert.equal(page.galleryStripDropAllowed(), true);
  assert.equal(page.galleryStripSignature(), '');
  assert.equal(page.galleryStripAccountCurrent(undefined), true);
  assert.equal(bare.methods.galleryStripItems().length, 0);
  assert.doesNotThrow(() => bare.methods.galleryStripReorder(0, 1));
});

test('dragging onto another slot previews the shift and then reorders through the page hook', () => {
  const { page, items } = runtime();
  page.startGalleryTouch();
  assert.equal(page._galleryLongPressed, false);
  begin(page, 30);
  assert.equal(page.data.galleryDragFrom, 0, '按下的那张进入拖动态');
  assert.equal(page._galleryLongPressed, true, '长按后记下，随后的点击不再当作看大图');
  page.moveGalleryDrag({ touches: [touch(198)] });
  assert.deepEqual(Array.from(page.data.galleryShifts), [0, -84, -84], '其余各张预览让位');
  assert.equal(page.data.galleryDragOffset, 168);
  finish(page, 198);
  assert.deepEqual(page.reorders, [[0, 2]]);
  assert.deepEqual(Array.from(items, item => item.media_id), ['b', 'c', 'a']);
  assert.equal(page.data.galleryDragFrom, -1);
  assert.deepEqual(Array.from(page.data.galleryShifts), []);
  assert.equal(page.data.galleryDragOffset, 0);
});

test('dropping in place, outside the strip, or after the draft changed leaves the order alone', () => {
  const inPlace = runtime().page;
  begin(inPlace, 30);
  finish(inPlace, 30);
  assert.deepEqual(inPlace.reorders, []);

  const outside = runtime().page;
  begin(outside, 30);
  outside.moveGalleryDrag({ touches: [touch(198, 400)] });
  assert.deepEqual(Array.from(outside.data.galleryShifts), [0, 0, 0], '拖出条外时各张回到原位');
  finish(outside, 198, 400);
  assert.deepEqual(outside.reorders, []);
  assert.equal(outside.data.galleryDragFrom, -1);

  let signature = 'one';
  const changed = runtime({ page: { galleryStripSignature: () => signature } }).page;
  begin(changed, 30);
  signature = 'two';
  finish(changed, 198);
  assert.deepEqual(changed.reorders, []);
});

test('a busy editor, a single image, a missing native query or another account blocks the drag', () => {
  const busy = runtime().page;
  busy.data.busy = true;
  begin(busy, 30);
  assert.equal(busy.data.galleryDragFrom, -1);

  const single = runtime({ page: { galleryStripItems: () => [{ media_id: 'a' }] } }).page;
  begin(single, 30);
  assert.equal(single.data.galleryDragFrom, -1);

  const noNative = runtime({ native: false }).page;
  begin(noNative, 30);
  assert.equal(noNative.data.galleryDragFrom, -1);

  const switched = runtime({ deferExec: true });
  begin(switched.page, 30);
  switched.page._token = 'token-b';
  switched.flush();
  assert.equal(switched.page.data.galleryDragFrom, -1, '测量回来时账号已换，拖动作废');
  assert.equal(switched.page._galleryDrag, null);
});

test('holding at the edge scrolls the strip through the scroll view node and restores it afterwards', () => {
  const { page, timers, cleared } = runtime();
  begin(page, 30);
  const drag = page._galleryDrag;
  assert.equal(drag.scrollView.scrollEnabled, false, '拖动期间只让边缘滚动移动图片条');
  assert.equal(timers.length, 1, '条可以滚动时启动边缘滚动计时');
  page.moveGalleryDrag({ touches: [touch(350)] });
  page.scrollGalleryAtEdge(drag);
  page.scrollGalleryAtEdge(drag);
  assert.deepEqual(frames, [20, 40]);
  page.galleryDragScroll({ detail: { scrollLeft: 40 } });
  assert.equal(drag.scrollLeft, 40, '滚动事件回传实际位置用于拖动预览');
  page.cancelGalleryDrag();
  assert.equal(drag.scrollView.scrollEnabled, true);
  assert.deepEqual(cleared, [1]);
  assert.equal(page._galleryDrag, null);
});

test('a release from another finger does not finish the drag and an unloaded page is not redrawn', () => {
  const page = runtime().page;
  begin(page, 30);
  page.finishGalleryDrag({ changedTouches: [touch(198, 130, 9)] });
  assert.ok(page._galleryDrag, '别的手指松开不打断拖动');
  page._unloaded = true;
  page.cancelGalleryDrag();
  assert.equal(page._galleryDrag, null);
  assert.equal(page.data.galleryDragFrom, 0, '页面已卸载时不再写界面');
});
