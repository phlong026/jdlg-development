'use strict';

const PROGRESS_MAX = 1000;
const VIDEO_EVENTS = new Set([
  'play', 'pause', 'ended', 'waiting', 'error',
  'loadedmetadata', 'timeupdate', 'ratechange', 'fullscreenchange'
]);

function positiveNumber(value) {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function timeLabel(seconds) {
  const wholeSeconds = Math.floor(seconds);
  const minutes = Math.floor(wholeSeconds / 60);
  const remainder = String(wholeSeconds % 60).padStart(2, '0');
  if (minutes >= 60) {
    return Math.floor(minutes / 60) + ':' + String(minutes % 60).padStart(2, '0') + ':' + remainder;
  }
  return String(minutes).padStart(2, '0') + ':' + remainder;
}

function makeProgress(currentTime, duration) {
  let seconds = Math.max(0, currentTime);
  if (duration > 0) seconds = Math.min(seconds, duration);
  return {
    progress: duration > 0 ? Math.round(seconds / duration * PROGRESS_MAX) : 0,
    timeLabel: timeLabel(seconds)
  };
}

Component({
  properties: {
    asset: {
      type: Object,
      observer(asset) { this.updateAsset(asset); }
    },
    autoplay: Boolean,
    poster: String,
    objectFit: { type: String, value: 'contain' },
    tapToToggle: Boolean,
    showMuteButton: Boolean,
    noteStage: Boolean,
    noteCompact: Boolean,
    noteLandscape: Boolean,
    noteLandscapeHeight: Number
  },
  data: {
    sources: [],
    frameWidth: 0,
    frameHeight: 203,
    duration: 0,
    durationLabel: '--:--',
    timeLabel: '00:00',
    progress: 0,
    playing: false,
    ended: false,
    muted: false,
    fullscreen: false,
    nativeControls: false
  },
  lifetimes: {
    attached() {
      this.updateAsset(this.data.asset);
      if (typeof wx.createVideoContext !== 'function') this.useNativeControls();
    }
  },
  methods: {
    updateAsset(asset) {
      const { media_id: mediaID, url, local_path: localPath, width, height, duration_ms: durationMS } = asset || {};
      const address = localPath || url;
      const frameWidth = positiveNumber(width);
      const frameHeight = positiveNumber(height) || 203;
      const duration = positiveNumber(durationMS) / 1000;
      const previous = this.data.sources[0];
      if (previous && previous.mediaID === mediaID && previous.address === address) {
        const updates = { frameWidth, frameHeight };
        if (!this.data.duration && duration) {
          updates.duration = duration;
          updates.durationLabel = timeLabel(duration);
        }
        this.setData(updates);
        return;
      }
      // Recreate the native node when the source changes so late events keep
      // the old source key, including when the user switches back to it.
      this.sourceGeneration = (this.sourceGeneration || 0) + 1;
      this.scrubbing = false;
      this.setData({
        sources: address ? [{ key: String(this.sourceGeneration), mediaID, address }] : [],
        frameWidth,
        frameHeight,
        duration,
        durationLabel: duration ? timeLabel(duration) : '--:--',
        timeLabel: '00:00',
        progress: 0,
        playing: false,
        ended: false,
        muted: false,
        fullscreen: false
      });
    },
    useNativeControls() {
      if (!this.data.nativeControls) this.setData({ nativeControls: true });
    },
    videoAction(method, ...args) {
      if (!this.data.sources.length) return;
      try {
        const context = wx.createVideoContext('article-video', this);
        if (context && typeof context[method] === 'function') {
          context[method](...args);
          return;
        }
      } catch (_) {
        // Native controls remain available if the custom command cannot run.
      }
      this.useNativeControls();
    },
    togglePlayback() {
      if (this.data.playing) {
        this.pause();
        return;
      }
      if (this.data.ended) {
        this.videoAction('seek', 0);
        this.setData({ ended: false, ...makeProgress(0, this.data.duration) });
      }
      this.play();
    },
    play() {
      this.videoAction('play');
    },
    pause() {
      this.videoAction('pause');
    },
    togglePicturePlayback(event) {
      if (!this.data.fullscreen && this.isCurrentSource(event)) this.togglePlayback();
    },
    toggleMute() {
      this.setData({ muted: !this.data.muted });
    },
    enterFullscreen() {
      this.videoAction('requestFullScreen', {});
    },
    seekChanging(event) {
      this.setSliderTime(event, false);
    },
    seekChanged(event) {
      this.setSliderTime(event, true);
    },
    isCurrentSource(event) {
      const source = this.data.sources[0];
      return source && String(event.currentTarget.dataset.sourceKey) === source.key;
    },
    setSliderTime(event, commit) {
      if (!this.isCurrentSource(event)) return;
      const { value } = event.detail || {};
      const duration = this.data.duration;
      if (commit) this.scrubbing = false;
      if (!duration || !Number.isFinite(value)) return;
      const fraction = Math.max(0, Math.min(PROGRESS_MAX, value)) / PROGRESS_MAX;
      const seconds = duration * fraction;
      this.scrubbing = !commit;
      if (commit) {
        this.setData({ ended: false, ...makeProgress(seconds, duration) });
        this.videoAction('seek', seconds);
      } else {
        this.setData(makeProgress(seconds, duration));
      }
    },
    handleVideoEvent(event) {
      if (!this.isCurrentSource(event)) return;
      const { type, detail } = event;
      if (type === 'rendererror') {
        this.useNativeControls();
        return;
      }
      if (!VIDEO_EVENTS.has(type)) return;
      const payload = detail || {};
      const updates = {};
      const duration = positiveNumber(payload.duration) || this.data.duration;
      if (duration !== this.data.duration) {
        updates.duration = duration;
        updates.durationLabel = timeLabel(duration);
      }
      switch (type) {
        case 'play':
          updates.ended = false;
          updates.playing = true;
          break;
        case 'pause':
        case 'error':
          updates.playing = false;
          break;
        case 'ended':
          this.scrubbing = false;
          Object.assign(updates, { playing: false, ended: true }, makeProgress(duration, duration));
          break;
        case 'fullscreenchange':
          updates.fullscreen = Boolean(payload.fullScreen);
          break;
        case 'timeupdate':
          if (!this.scrubbing && Number.isFinite(payload.currentTime)) {
            Object.assign(updates, makeProgress(payload.currentTime, duration));
          }
          break;
      }
      if (Object.keys(updates).length) this.setData(updates);
      this.triggerEvent(type, detail);
    }
  }
});
