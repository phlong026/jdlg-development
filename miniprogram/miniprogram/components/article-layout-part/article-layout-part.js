'use strict';

const MAX_TILES = 36;

function length(token, basis) {
  if (token === '0') return 0;
  if (!/^\d+(?:\.\d+)?(?:px|%)$/.test(token || '')) return null;
  return token.endsWith('%') ? parseFloat(token) / 100 * basis : parseFloat(token);
}

function imageSize(size, box, image) {
  if (size === 'cover' || size === 'contain') {
    const ratios = [box.width / image.width, box.height / image.height];
    const scale = size === 'cover' ? Math.max(...ratios) : Math.min(...ratios);
    return [image.width * scale, image.height * scale];
  }
  const [horizontal, vertical] = (size || '').trim().split(/\s+/);
  const width = length(horizontal, box.width);
  const height = length(vertical, box.height);
  if (width === null && height === null) return [image.width, image.height];
  return [
    width === null ? height * image.width / image.height : width,
    height === null ? width * image.height / image.width : height
  ];
}

function offset(token, gap) {
  if (token === 'center') return gap / 2;
  if (token === 'right' || token === 'bottom') return gap;
  return length(token, gap) ?? 0;
}

function positionAxes(position) {
  const [first, second] = (position || '0% 0%').trim().split(/\s+/);
  if (first === 'top' || first === 'bottom' || second === 'left' || second === 'right') {
    return [second || 'center', first];
  }
  return [first, second || 'center'];
}

function axisTiles(origin, size, extent, repeated) {
  if (!repeated) return { start: origin, count: 1 };
  const remainder = origin % size;
  const start = remainder > 0 ? remainder - size : remainder;
  return { start, count: Math.ceil((extent - start) / size) };
}

function tileStyle(width, height, left, top) {
  const px = value => Math.round(value * 1000) / 1000 + 'px';
  return 'width:' + px(width) + ';height:' + px(height) + ';left:' + px(left) + ';top:' + px(top);
}

function backgroundTiles(region, box, intrinsic) {
  if (!region.url || !(box.width > 0 && box.height > 0) || !(intrinsic.width > 0 && intrinsic.height > 0)) return [];
  const [width, height] = imageSize(region.backgroundSize, box, intrinsic);
  if (!(width > 0 && height > 0)) return [];
  const [horizontal, vertical] = positionAxes(region.backgroundPosition);
  const repeat = region.backgroundRepeat || 'repeat';
  const columns = axisTiles(offset(horizontal, box.width - width), width, box.width, repeat === 'repeat' || repeat === 'repeat-x');
  const rows = axisTiles(offset(vertical, box.height - height), height, box.height, repeat === 'repeat' || repeat === 'repeat-y');
  // Tiny repeating textures must not allocate an unbounded native node tree.
  if (columns.count * rows.count > MAX_TILES) {
    return [{ key: 'fallback', style: tileStyle(box.width, box.height, 0, 0) }];
  }
  const tiles = [];
  for (let row = 0; row < rows.count; row++) {
    for (let col = 0; col < columns.count; col++) {
      tiles.push({
        key: row + '-' + col,
        style: tileStyle(width, height, columns.start + col * width, rows.start + row * height)
      });
    }
  }
  return tiles;
}

Component({
  options: { styleIsolation: 'apply-shared' },
  properties: {
    packagePreview: { type: Boolean, value: false },
    part: {
      type: Object,
      observer() { this.resetLayout(); }
    }
  },
  data: {
    layoutGeneration: 0,
    backgrounds: []
  },
  lifetimes: {
    ready() {
      this.layoutReady = true;
      this.scheduleMeasure();
    },
    detached() {
      this.layoutReady = false;
    }
  },
  pageLifetimes: {
    resize() { this.scheduleMeasure(); },
    show() { this.scheduleMeasure(); }
  },
  methods: {
    resetLayout() {
      this.loadedSizes = new Map();
      this.failedImages = new Set();
      this.setData({ layoutGeneration: this.data.layoutGeneration + 1, backgrounds: [] }, () => this.scheduleMeasure());
    },
    scheduleMeasure() {
      if (!this.layoutReady || this.measureScheduled || !this.data.part?.regions?.some(region => region.kind === 'background' && region.url)) return;
      this.measureScheduled = true;
      wx.nextTick(() => {
        this.measureScheduled = false;
        if (this.layoutReady) this.measureBackgrounds();
      });
    },
    measureBackgrounds() {
      const generation = this.data.layoutGeneration;
      const sequence = this.measureSequence = (this.measureSequence || 0) + 1;
      const regions = this.data.part.regions;
      const query = this.createSelectorQuery();
      query.selectAll('.article-background__clip').boundingClientRect(boxes => {
        if (!this.layoutReady || generation !== this.data.layoutGeneration || sequence !== this.measureSequence) return;
        const backgrounds = [];
        for (const box of boxes || []) {
          const index = Number(box.dataset.regionIndex);
          const region = regions[index];
          if (!region || !region.url) continue;
          if (this.failedImages.has(index)) {
            backgrounds[index] = { failed: true };
            continue;
          }
          const intrinsic = this.loadedSizes.get(index) || { width: region.intrinsicWidth, height: region.intrinsicHeight };
          const tiles = backgroundTiles(region, box, intrinsic);
          if (tiles.length) backgrounds[index] = { tiles };
        }
        if (JSON.stringify(backgrounds) !== JSON.stringify(this.data.backgrounds)) this.setData({ backgrounds });
      });
      query.exec();
    },
    imageRegionIndex(event) {
      const { layoutGeneration, regionIndex } = event.currentTarget.dataset;
      return Number(layoutGeneration) === this.data.layoutGeneration ? Number(regionIndex) : -1;
    },
    foregroundMediaID(event) {
      const { layoutGeneration, mediaId } = event && event.currentTarget && event.currentTarget.dataset || {};
      if (layoutGeneration !== undefined && layoutGeneration !== null && layoutGeneration !== '' && Number(layoutGeneration) !== this.data.layoutGeneration) return '';
      return String(mediaId || '');
    },
    onForegroundTap(event) {
      const mediaId = this.foregroundMediaID(event);
      if (mediaId) this.triggerEvent('openimage', { mediaId });
    },
    onForegroundLongPress(event) {
      const mediaId = this.foregroundMediaID(event);
      if (mediaId) this.triggerEvent('originalimage', { mediaId });
    },
    onImageLoad(event) {
      const index = this.imageRegionIndex(event);
      const region = this.data.part?.regions?.[index];
      if (!region || (region.intrinsicWidth > 0 && region.intrinsicHeight > 0)) return;
      const { width, height } = event.detail;
      const previous = this.loadedSizes.get(index);
      if (!(width > 0 && height > 0) || (previous?.width === width && previous?.height === height)) return;
      this.loadedSizes.set(index, { width, height });
      this.scheduleMeasure();
    },
    onImageError(event) {
      const index = this.imageRegionIndex(event);
      if (index < 0 || this.failedImages.has(index)) return;
      this.failedImages.add(index);
      const backgrounds = this.data.backgrounds.slice();
      backgrounds[index] = { failed: true };
      this.setData({ backgrounds });
    }
  }
});
