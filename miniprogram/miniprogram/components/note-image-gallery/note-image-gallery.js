'use strict';

const MAX_ACTIVE_LOADS = 2;
const PREVIEW = 'preview';
const ORIGINAL = 'original';
const DETAIL_SCALE = 1.25;

function stringValue(value) {
  return typeof value === 'string' ? value : '';
}

function variantOf(image) {
  return image && image.variant === ORIGINAL ? ORIGINAL : PREVIEW;
}

function sourceOf(image, variant) {
  const key = variant === ORIGINAL ? 'original' : 'preview';
  return stringValue(image && image[key]);
}

function sameID(left, right) {
  return String(left) === String(right);
}

Component({
  options: { styleIsolation: 'apply-shared' },
  properties: { customNavigation: { type: Boolean, value: false } },
  data: {
    open: false,
    index: 0,
    images: [],
    zoomed: false,
    zoomScale: 1,
    originalReady: false,
    imageMount: 0,
    generation: 0
  },
  lifetimes: {
    attached() {
      this._detached = false;
      this._activeLoads = 0;
      this._generation = 0;
    },
    detached() {
      this._detached = true;
      this.close();
    }
  },
  methods: {
    open(options) {
      const config = options && typeof options === 'object' ? options : {};
      const input = Array.isArray(config.images) ? config.images : [];
      if (!input.length) {
        this.close();
        return Promise.resolve(false);
      }
      // isCurrent 必须早于任何缓存绘制：页面已经切走时不再闪一帧旧图。
      if (!this._configCurrent(config)) {
        this.close();
        return Promise.resolve(false);
      }

      const images = input.map((item, index) => ({
        id: item && item.id !== undefined ? item.id : String(index),
        preview: stringValue(item && item.preview),
        original: stringValue(item && item.original),
        src: '',
        variant: PREVIEW,
        status: 'idle',
        error: ''
      }));
      let index = images.findIndex(image => sameID(image.id, config.currentID));
      if (index < 0) index = 0;
      if (config.startOriginal) images[index].variant = ORIGINAL;

      const current = images[index];
      const currentSource = sourceOf(current, variantOf(current));
      if (variantOf(current) === ORIGINAL) {
        // 长按/作者原图入口先用已有预览铺底，原图只加载当前这一张。
        current.src = currentSource || current.preview;
        current.status = currentSource ? 'ready' : (current.preview ? 'loading' : 'idle');
      } else {
        current.src = currentSource;
        current.status = currentSource ? 'ready' : 'idle';
      }

      const previous = this._session;
      this._session = null;
      if (previous) this._endSession(previous);

      const generation = (this._generation || 0) + 1;
      this._generation = generation;
      this._session = {
        generation,
        load: typeof config.load === 'function' ? config.load : null,
        isCurrent: typeof config.isCurrent === 'function' ? config.isCurrent : null,
        onClose: typeof config.onClose === 'function' ? config.onClose : null,
        invalidate: typeof config.invalidate === 'function' ? config.invalidate : null,
        originalOnZoom: config.originalOnZoom === true,
        waiting: null,
        inflight: new Map()
      };
      this._resetTap();
      this.setData({ open: true, index, images, zoomed: false, zoomScale: 1, originalReady: false, generation });
      return this._ensureCurrentLoaded();
    },

    onChange(event) {
      if (event && !this._eventCurrent(event)) return Promise.resolve(false);
      const session = this._session;
      if (!this._requireSession(session)) return Promise.resolve(false);
      const detail = event && event.detail ? event.detail : {};
      const index = Number(detail.current);
      if (detail.source === '' || !Number.isInteger(index) || index < 0 || index >= this.data.images.length) {
        return Promise.resolve(false);
      }
      if (index !== this.data.index) {
        this._resetTap();
        // 翻出去又翻回时，地址和下标相同，但已是新的图片节点。
        const next = this.data.images[index];
        const patch = { index, zoomed: false, zoomScale: 1, originalReady: false, imageMount: this.data.imageMount + 1 };
        // 索引与现成的预览同帧切换，避免先展示一次加载提示。
        if (next.preview && !next.src && variantOf(next) === PREVIEW) {
          patch['images[' + index + '].src'] = next.preview;
          patch['images[' + index + '].status'] = 'ready';
        }
        this.setData(patch);
      }
      const image = this.data.images[index];
      const variant = variantOf(image);
      this._keepWaiting(session, index, variant);
      return this._ensureCurrentLoaded();
    },

    viewOriginal() {
      const session = this._session;
      if (!this._requireSession(session)) return Promise.resolve(false);
      const index = this.data.index;
      const image = this.data.images[index];
      if (!image) return Promise.resolve(false);
      if (variantOf(image) !== ORIGINAL) {
        const patch = { variant: ORIGINAL, error: '' };
        if (image.status === 'error') patch.status = 'idle';
        this._patchImage(index, image.id, patch);
      }
      this._keepWaiting(session, index, ORIGINAL);
      return this._ensureCurrentLoaded();
    },

    retry() {
      const session = this._session;
      if (!this._requireSession(session)) return Promise.resolve(false);
      const index = this.data.index;
      const image = this.data.images[index];
      if (!image || image.status !== 'error') return Promise.resolve(false);
      const variant = variantOf(image);
      const imageId = image.id;
      this._keepWaiting(session, index, variant);

      // 只卸载失败的图层。同路径重试也能重新解码，已显示的预览和手势位置不变。
      const keepPreview = variant === ORIGINAL && image.preview && image.src === image.preview;
      return new Promise(resolve => {
        this.setData({
          imageMount: this.data.imageMount + 1,
          ...(keepPreview ? {} : { ['images[' + index + '].src']: '' }),
          ['images[' + index + '].status']: 'idle',
          ['images[' + index + '].error']: ''
        }, () => {
          if (!this._requireSession(session)) {
            resolve(false);
            return;
          }
          resolve(this._requestImage(index, variant, imageId));
        });
      });
    },

    close() {
      const session = this._session;
      if (!session) return;
      this._session = null;
      this._endSession(session);
      this._resetTap();
      if (!this._detached) {
        this.setData({ open: false, index: 0, images: [], zoomed: false, zoomScale: 1, originalReady: false });
      }
    },

    onBeforeLeave(event) {
      if (event && !this._eventCurrent(event)) return;
      this.close();
    },

    onImageTap(event) {
      if (!this._zoomEventCurrent(event) || !this._requireSession(this._session)) return;
      const now = Date.now();
      if (this._tapAt && now - this._tapAt < 300 && this._tapIndex === this.data.index) {
        const zoomed = !this.data.zoomed;
        this._resetTap();
        this._nativeScale = zoomed ? 2 : 1;
        this._ignoreBaseScale = zoomed;
        this.setData({ zoomed, zoomScale: this._nativeScale });
        if (zoomed) this._upgradeZoomImage();
        return;
      }
      this._tapAt = now;
      this._tapIndex = this.data.index;
    },

    onGalleryTouchStart(event) {
      if (!this._zoomEventCurrent(event) || !this._requireSession(this._session)) return;
      const touches = event && event.touches ? event.touches : [];
      if (touches.length < 2) return;
      // The native target already exists. Only reset double-tap detection;
      // changing the tree here would lose the first two fingers.
      this._tapAt = 0;
      this._tapIndex = -1;
      this._ignoreBaseScale = false;
    },

    onZoomTouchEnd(event) {
      if (!this._zoomEventCurrent(event) || !this._requireSession(this._session)) return;
      const touches = event && event.touches ? event.touches : [];
      if (touches.length || !this.data.zoomed || this.data.zoomScale === this._nativeScale) return;
      // Sync once when fingers leave, not on every native frame. This lets a
      // following double tap request 1× even if the pinch started there.
      this.setData({ zoomScale: this._nativeScale });
    },

    onScale(event) {
      if (!this._zoomEventCurrent(event) || !this._requireSession(this._session)) return;
      const scale = Number(event && event.detail && event.detail.scale);
      if (!Number.isFinite(scale) || scale < 1 || scale > 4) return;
      // The native 2× command can still be followed by one queued 1× event.
      if (this._ignoreBaseScale && scale <= 1.05) {
        this._ignoreBaseScale = false;
        return;
      }
      this._ignoreBaseScale = false;
      this._nativeScale = scale;
      if (scale > 1.05) {
        if (!this.data.zoomed) this.setData({ zoomed: true });
        if (scale >= DETAIL_SCALE) this._upgradeZoomImage();
      } else if (this.data.zoomed && scale <= 1.01) {
        this.setData({ zoomed: false, zoomScale: 1 });
      }
    },

    _upgradeZoomImage() {
      const image = this.data.images[this.data.index];
      if (this._session?.originalOnZoom && image?.src && variantOf(image) === PREVIEW) void this.viewOriginal();
    },

    _zoomEventCurrent(event) {
      if (event && !this._eventCurrent(event)) return false;
      const index = event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.index;
      return index === undefined || Number(index) === this.data.index;
    },

    onOriginalLoad(event) {
      if (!this._zoomEventCurrent(event) || !this._requireSession(this._session)) return;
      const dataset = event?.currentTarget?.dataset || {};
      const image = this.data.images[this.data.index];
      if (!image || !sameID(image.id, dataset.id) || !image.original ||
          dataset.src !== image.original || dataset.src !== image.src) return;
      // 签名地址返回时图片仍可能在下载，只有当前原图真正加载成功才覆盖预览。
      this.setData({ originalReady: true });
    },

    onImageError(event) {
      if (!this._zoomEventCurrent(event)) return;
      const session = this._session;
      if (!this._requireSession(session)) return;
      const dataset = event && event.currentTarget ? event.currentTarget.dataset || {} : {};
      const index = this.data.index;
      const image = this.data.images[index];
      if (!image || !sameID(image.id, dataset.id) || !image.src) return;
      if (dataset.src && dataset.src !== image.src) {
        // 原图已在加载或已显示，底层预览失效不能撤掉原图。
        if (dataset.src === image.preview) {
          this._invalidateSource(session, image.id, PREVIEW, dataset.src);
          this._patchImage(index, image.id, { preview: '' });
        }
        return;
      }

      const failedSrc = image.src;
      let failedVariant = variantOf(image);
      if (image.original && failedSrc === image.original) failedVariant = ORIGINAL;
      else if (image.preview && failedSrc === image.preview) failedVariant = PREVIEW;

      const sharedPath = !!image.preview && image.preview === image.original;
      if (sharedPath && failedSrc === image.original) {
        // 同一路径的原图/预览没有可回退价值，两边都失效后再重试。
        this._invalidateSource(session, image.id, ORIGINAL, failedSrc);
        this._invalidateSource(session, image.id, PREVIEW, failedSrc);
        this._patchImage(index, image.id, {
          preview: '',
          original: '',
          src: '',
          status: 'error',
          error: '图片加载失败，可重试'
        });
        return;
      }

      if (failedVariant === ORIGINAL) {
        if (this.data.originalReady) this.setData({ originalReady: false });
        this._invalidateSource(session, image.id, ORIGINAL, failedSrc);
        this._patchImage(index, image.id, {
          original: '',
          src: image.preview,
          status: 'error',
          error: '原图加载失败，可重试'
        });
        return;
      }

      this._invalidateSource(session, image.id, PREVIEW, failedSrc);
      this._patchImage(index, image.id, {
        preview: '',
        src: '',
        status: 'error',
        error: '图片加载失败，可重试'
      });
    },

    _configCurrent(config) {
      const isCurrent = config && typeof config.isCurrent === 'function' ? config.isCurrent : null;
      if (!isCurrent) return true;
      try {
        return isCurrent() !== false;
      } catch (error) {
        return false;
      }
    },

    _eventCurrent(event) {
      const dataset = event && event.currentTarget ? event.currentTarget.dataset : null;
      if (!dataset) return true;
      if (dataset.mount !== undefined && Number(dataset.mount) !== this.data.imageMount) return false;
      const generation = dataset.generation;
      if (generation === undefined || generation === null || generation === '') return true;
      return String(generation) === String(this._generation || 0);
    },

    _sessionCurrent(session) {
      if (!session || this._session !== session || session.ended || !this.data.open) return false;
      if (session.generation !== (this._generation || 0)) return false;
      if (typeof session.isCurrent === 'function') {
        try {
          const isCurrent = session.isCurrent;
          if (isCurrent() === false) return false;
        } catch (error) {
          return false;
        }
      }
      return true;
    },

    _requireSession(session) {
      if (this._sessionCurrent(session)) return true;
      if (session && this._session === session && !session.ended) this.close();
      return false;
    },

    _invalidateSource(session, id, variant, failedSrc) {
      if (!session || typeof session.invalidate !== 'function') return;
      try {
        const invalidate = session.invalidate;
        invalidate(id, variant, failedSrc);
      } catch (error) {
        // 来源侧缓存清理失败不应阻断本地错误状态。
      }
    },

    _patchImage(index, id, patch) {
      const image = this.data.images[index];
      if (!image || !sameID(image.id, id)) return false;
      const values = {};
      for (const key of Object.keys(patch)) {
        // 大笔记只更新当前图片的字段，避免每次 setData 全量 images。
        values['images[' + index + '].' + key] = patch[key];
      }
      if (Object.keys(values).length) this.setData(values);
      return true;
    },

    _applySource(index, id, variant, source) {
      const image = this.data.images[index];
      if (!image || !sameID(image.id, id) || variantOf(image) !== variant) return false;
      const key = variant === ORIGINAL ? 'original' : 'preview';
      const patch = {};
      if (image[key] !== source) patch[key] = source;
      if (image.src !== source || image.status !== 'ready' || image.error) {
        patch.src = source;
        patch.status = 'ready';
        patch.error = '';
      }
      if (Object.keys(patch).length) this._patchImage(index, id, patch);
      return true;
    },

    _ensureCurrentLoaded() {
      const session = this._session;
      if (!this._requireSession(session)) return Promise.resolve(false);
      const index = this.data.index;
      const image = this.data.images[index];
      if (!image) return Promise.resolve(false);
      const variant = variantOf(image);
      const source = sourceOf(image, variant);
      if (source) {
        this._applySource(index, image.id, variant, source);
        return Promise.resolve(true);
      }
      if (image.status === 'error') return Promise.resolve(false);
      return this._requestImage(index, variant, image.id);
    },

    _requestImage(index, variant, imageId) {
      const session = this._session;
      if (!this._requireSession(session)) return Promise.resolve(false);
      const image = this.data.images[index];
      if (!image || !sameID(image.id, imageId) || variantOf(image) !== variant || image.status === 'error') {
        return Promise.resolve(false);
      }
      const source = sourceOf(image, variant);
      if (source) {
        this._applySource(index, image.id, variant, source);
        return Promise.resolve(true);
      }
      this._keepWaiting(session, index, variant);
      const key = index + ':' + variant;
      const existing = session.inflight.get(key);
      if (existing) {
        this._drain();
        return existing.promise;
      }
      const entry = {
        session,
        index,
        variant,
        imageId: image.id,
        key,
        settled: false,
        resolve: null,
        promise: null
      };
      entry.promise = new Promise(resolve => { entry.resolve = resolve; });
      session.inflight.set(key, entry);
      session.waiting = entry;
      this._drain();
      return entry.promise;
    },

    _keepWaiting(session, index, variant) {
      const waiting = session && session.waiting;
      if (!session || session !== this._session) return;
      if (!waiting) return;
      if (waiting.index === index && waiting.variant === variant) return;
      // 快速滑动只保留用户最后停留的那一页。
      session.waiting = null;
      session.inflight.delete(waiting.key);
      this._settle(waiting, false);
    },

    _settle(entry, value) {
      if (!entry || entry.settled) return;
      entry.settled = true;
      if (entry.resolve) entry.resolve(value);
    },

    _drain() {
      const session = this._session;
      if (!session) return;
      while ((this._activeLoads || 0) < MAX_ACTIVE_LOADS && session.waiting) {
        if (!this._requireSession(session)) return;
        const entry = session.waiting;
        session.waiting = null;
        const image = this.data.images[entry.index];
        if (!image || !sameID(image.id, entry.imageId) || variantOf(image) !== entry.variant || image.status === 'error') {
          session.inflight.delete(entry.key);
          this._settle(entry, false);
          continue;
        }
        const source = sourceOf(image, entry.variant);
        if (source) {
          session.inflight.delete(entry.key);
          this._applySource(entry.index, entry.imageId, entry.variant, source);
          this._settle(entry, true);
          continue;
        }
        if (typeof session.load !== 'function') {
          session.inflight.delete(entry.key);
          this._patchImage(entry.index, entry.imageId, {
            src: entry.variant === ORIGINAL ? image.preview : '',
            status: 'error',
            error: entry.variant === ORIGINAL ? '原图加载失败，可重试' : '图片加载失败，可重试'
          });
          this._settle(entry, false);
          continue;
        }
        // 计数挂在组件上而非会话上：关闭后旧 loader 未结束时也占用并发名额。
        this._activeLoads = (this._activeLoads || 0) + 1;
        this._patchImage(entry.index, entry.imageId, { status: 'loading', error: '' });
        let result;
        try {
          const load = session.load;
          result = load(image.id, entry.variant);
        } catch (error) {
          result = Promise.reject(error);
        }
        Promise.resolve(result).then(
          value => this._finish(entry, stringValue(value)),
          () => this._finish(entry, '')
        );
      }
    },

    _finish(entry, url) {
      const session = entry.session;
      if (this._activeLoads > 0) this._activeLoads -= 1;
      if (session.inflight.get(entry.key) === entry) session.inflight.delete(entry.key);

      let current = false;
      if (this._session === session && !session.ended) {
        current = this._sessionCurrent(session);
        if (!current) this.close();
      }

      if (current) {
        const image = this.data.images[entry.index];
        if (image && sameID(image.id, entry.imageId)) {
          if (url) {
            const key = entry.variant === ORIGINAL ? 'original' : 'preview';
            const patch = {};
            patch[key] = url;
            if (variantOf(image) === entry.variant) {
              patch.src = url;
              patch.status = 'ready';
              patch.error = '';
            } else if (entry.variant === PREVIEW && !image.src) {
              // 原图升级期间才到的预览仍可作为铺底，不抢占原图状态。
              patch.src = url;
            }
            this._patchImage(entry.index, entry.imageId, patch);
          } else if (variantOf(image) === entry.variant) {
            this._patchImage(entry.index, entry.imageId, {
              src: entry.variant === ORIGINAL ? image.preview : '',
              status: 'error',
              error: entry.variant === ORIGINAL ? '原图加载失败，可重试' : '图片加载失败，可重试'
            });
          }
        }
      }

      this._settle(entry, !!url && current);
      if (current) this._ensureCurrentLoaded();
      if (this._session) this._drain();
    },

    _endSession(session) {
      if (!session || session.ended) return;
      session.ended = true;
      session.waiting = null;
      for (const entry of session.inflight.values()) this._settle(entry, false);
      session.inflight.clear();
      if (typeof session.onClose === 'function') {
        try {
          const onClose = session.onClose;
          onClose();
        } catch (error) {
          // 页面退出回调不能反过来打断组件关闭。
        }
      }
    },

    _resetTap() {
      this._tapAt = 0;
      this._tapIndex = -1;
      this._nativeScale = 1;
      this._ignoreBaseScale = false;
    }
  }
});
