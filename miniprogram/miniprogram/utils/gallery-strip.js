'use strict';

// 图片条的长按拖动排序。内容创作的图文笔记编辑器和项目笔记的图文布局共用这一份逻辑。
// 页面把 data 展开进自己的 data，把 methods 和页面方法并列：
//   Page({ data: { ...galleryStrip.data, ... }, ...galleryStrip.methods, ...页面方法 })
// 页面必须实现：
//   galleryStripItems()             返回 [{ media_id }]，顺序即显示顺序
//   galleryStripReorder(from, to)   把新顺序写回页面，调用时 from 不等于 to
// 页面可以覆盖：
//   galleryStripCanDrag()             现在能否开始拖动，默认不忙碌时可以
//   galleryStripDropAllowed()         松手时能否落位，默认不忙碌时可以
//   galleryStripSignature()           拖动期间内容没变的凭据，默认空串
//   galleryStripAccountCurrent(token) 账号没变，默认与 this._token 比较
// 图片条在页面里用固定类名：.gallery-thumbs 是滚动容器，.gallery-thumb-row 是内容行，.gallery-thumb 是每一张。
const data = {
  galleryDragFrom: -1, galleryDragOffset: 0, galleryShifts: [], galleryScrollLeft: 0,
};

const methods = {
  galleryStripItems() { return []; },
  galleryStripReorder() {},
  galleryStripCanDrag() { return !this.data.busy; },
  galleryStripDropAllowed() { return !this.data.busy; },
  galleryStripSignature() { return ''; },
  galleryStripAccountCurrent(token) { return token === this._token; },
  startGalleryTouch() { this._galleryLongPressed = false; },
  beginGalleryDrag(event) {
    const mediaID = String(event.currentTarget.dataset.mediaId || '');
    const images = this.galleryStripItems();
    const from = images.findIndex(image => image.media_id === mediaID);
    const touch = (event.changedTouches || [])[0] || (event.touches || [])[0];
    if (!touch || !Number.isFinite(touch.clientX) || !Number.isFinite(touch.clientY)) return;
    // 长按过就记下来：随后的点击不应再触发看大图，哪怕这次没能开始拖动。
    this._galleryLongPressed = true;
    if (!this.galleryStripCanDrag() || images.length < 2 || from < 0 || !wx.createSelectorQuery) return;
    this.cancelGalleryDrag();
    const drag = { token: this._token, touchID: touch.identifier, startX: touch.clientX, point: touch,
      signature: this.galleryStripSignature(), from, to: from, timer: null };
    this._galleryDrag = drag;
    const query = wx.createSelectorQuery();
    query.select('.gallery-thumbs').fields({ rect: true, size: true, scrollOffset: true, node: true });
    query.select('.gallery-thumb-row').boundingClientRect();
    query.selectAll('.gallery-thumb').boundingClientRect();
    query.exec(([frame, row, thumbs]) => {
      if (this._galleryDrag !== drag) return;
      if (!frame || !row || !thumbs || thumbs.length !== images.length
        || !this.galleryStripAccountCurrent(drag.token) || drag.signature !== this.galleryStripSignature()) { this.cancelGalleryDrag(); return; }
      drag.frame = frame;
      drag.startScrollLeft = drag.scrollLeft = Number(frame.scrollLeft) || 0;
      drag.maxScroll = Math.max(0, row.width - frame.width);
      drag.centers = thumbs.map(thumb => thumb.left + thumb.width / 2);
      if (typeof frame.node?.scrollTo === 'function') {
        // 拖动换位期间只让边缘滚动移动图片条。
        drag.scrollView = frame.node;
        drag.scrollView.scrollEnabled = false;
      }
      this.setData({ galleryDragFrom: from, galleryScrollLeft: drag.scrollLeft });
      this.updateGalleryDrop(drag);
      if (drag.maxScroll) drag.timer = setInterval(() => this.scrollGalleryAtEdge(drag), 50);
    });
  },
  moveGalleryDrag(event) {
    const drag = this._galleryDrag;
    if (!drag) return;
    const touch = (event.touches || []).find(touch => touch.identifier === drag.touchID);
    if (!touch || !Number.isFinite(touch.clientX) || !Number.isFinite(touch.clientY)) return;
    drag.point = touch;
    this.updateGalleryDrop(drag);
  },
  scrollGalleryAtEdge(drag) {
    if (this._galleryDrag !== drag || drag.to < 0) return;
    const { clientX } = drag.point;
    const { width, left, right } = drag.frame;
    const edge = Math.min(36, width / 4);
    const step = clientX < left + edge ? -20 : clientX > right - edge ? 20 : 0;
    if (!step) return;
    // 已请求位置用于连续滚动，滚动事件回传的实际位置用于拖动预览。
    const previous = drag.requestedLeft ?? drag.scrollLeft;
    const requestedLeft = Math.max(0, Math.min(drag.maxScroll, previous + step));
    if (requestedLeft === previous) return;
    drag.requestedLeft = requestedLeft;
    if (drag.scrollView) drag.scrollView.scrollTo({ left: requestedLeft, animated: false });
    else this.setData({ galleryScrollLeft: requestedLeft });
  },
  galleryDragScroll(event) {
    const drag = this._galleryDrag;
    if (!drag || !drag.frame) return;
    drag.scrollLeft = Math.max(0, Math.min(drag.maxScroll, Number(event.detail.scrollLeft) || 0));
    this.updateGalleryDrop(drag);
  },
  updateGalleryDrop(drag) {
    if (!drag.frame || !drag.point) return;
    const { clientX, clientY } = drag.point;
    const frame = drag.frame;
    const offset = clientX - drag.startX + drag.scrollLeft - drag.startScrollLeft;
    let to = -1;
    if (clientX >= frame.left - 24 && clientX <= frame.right + 24 && clientY >= frame.top - 24 && clientY <= frame.bottom + 24) {
      const center = drag.centers[drag.from] + offset;
      to = drag.centers.reduce((best, slot, index) => Math.abs(slot - center) < Math.abs(drag.centers[best] - center) ? index : best, drag.from);
    }
    if (drag.to === to && this.data.galleryDragOffset === offset) return;
    const visual = { galleryDragOffset: offset };
    if (drag.to !== to) {
      // 长按的那张在松手前保持挂载，只平移其余各张来预览新顺序。
      visual.galleryShifts = drag.centers.map((slot, index) => {
        if (to < 0 || index === drag.from) return 0;
        if (index > drag.from && index <= to) return drag.centers[index - 1] - slot;
        if (index < drag.from && index >= to) return drag.centers[index + 1] - slot;
        return 0;
      });
    }
    drag.to = to;
    this.setData(visual);
  },
  cancelGalleryDrag() {
    const drag = this._galleryDrag;
    if (!drag) return;
    this._galleryDrag = null;
    if (drag.timer !== null) clearInterval(drag.timer);
    if (drag.scrollView) drag.scrollView.scrollEnabled = true;
    if (!this._unloaded) this.setData({ galleryDragFrom: -1, galleryDragOffset: 0, galleryShifts: [] });
  },
  finishGalleryDrag(event) {
    const drag = this._galleryDrag;
    if (!drag) return;
    const touch = (event.changedTouches || []).find(touch => touch.identifier === drag.touchID);
    if (!touch) return;
    this.moveGalleryDrag({ touches: [touch] });
    this.cancelGalleryDrag();
    if (!drag.frame || !this.galleryStripDropAllowed() || !this.galleryStripAccountCurrent(drag.token)
      || drag.signature !== this.galleryStripSignature() || drag.to < 0 || drag.from === drag.to) return;
    this.galleryStripReorder(drag.from, drag.to);
  },
};

module.exports = { data, methods };
