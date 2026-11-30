'use strict';

Component({
  properties: {
    src: { type: String, value: '', observer() { this.syncSource(); } },
  },
  data: { players: [], closeTop: 12, closeLeft: 12 },
  lifetimes: {
    attached() {
      this._attached = this._foreground = true;
      this.positionClose();
      this.syncSource();
    },
    detached() { this._attached = this._foreground = false; },
  },
  pageLifetimes: {
    show() { this._foreground = true; },
    hide() { this._foreground = false; this.dismiss('close'); },
    resize() { this.positionClose(); },
  },
  methods: {
    positionClose() {
      if (!this._attached || typeof wx.getWindowInfo !== 'function') return;
      const { safeArea, statusBarHeight } = wx.getWindowInfo();
      this.setData({ closeTop: 12 + Math.max(safeArea?.top || 0, statusBarHeight || 0), closeLeft: 12 + (safeArea?.left || 0) });
    },
    syncSource() {
      if (!this._attached || !this._foreground) return;
      const src = this.data.src;
      if (src === this.data.players[0]?.src) return;
      // Remount the native video so delayed errors retain the original source key.
      this._playerKey = (this._playerKey || 0) + 1;
      this.setData({ players: src ? [{ key: this._playerKey, src }] : [] });
    },
    dismiss(eventName) {
      if (!this.data.players.length) return;
      this.setData({ players: [] });
      this.triggerEvent(eventName);
    },
    close() { this.dismiss('close'); },
    handleError(event) {
      const player = this.data.players[0];
      if (this._attached && this._foreground && player && String(player.key) === String(event.currentTarget.dataset.playerKey)) {
        this.dismiss('error');
      }
    },
  },
});
