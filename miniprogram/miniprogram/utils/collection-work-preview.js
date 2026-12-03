'use strict';

// Cold video thumbnails share a single frame extractor. Coalesce the same fixed
// work across the editor and its preview, and only start requests for visible rows.
class CollectionWorkPreviews {
  constructor(download) {
    this.download = download;
    this.pending = new Map();
    this.running = false;
    this.closed = false;
  }

  read(item, current) {
    if (this.closed || !current()) return Promise.resolve('');
    const key = JSON.stringify([item.content_id, Number(item.content_version || 0)]);
    return new Promise(resolve => {
      if (!this.pending.has(key)) this.pending.set(key, { item, subscribers: [] });
      this.pending.get(key).subscribers.push({ current, resolve });
      this.pump();
    });
  }

  async fetch(job) {
    const needed = () => !this.closed && job.subscribers.some(subscriber => subscriber.current());
    for (let attempt = 0; attempt < 2 && needed(); attempt++) {
      try {
        return await this.download(job.item, task => { this.task = task; });
      } catch (error) {
        const delay = error.retryAfterMs ?? 1000;
        if (this.closed || attempt || error.statusCode !== 429 || delay > 5000) return '';
        await new Promise(resolve => {
          const timer = setTimeout(resolve, Math.max(0, delay));
          this.cancelDelay = () => { clearTimeout(timer); resolve(); };
        });
        this.cancelDelay = null;
      } finally {
        this.task = null;
      }
    }
    return '';
  }

  async pump() {
    if (this.running || this.closed) return;
    this.running = true;
    try {
      for (const [key, job] of this.pending) {
        this.active = job;
        const url = await this.fetch(job);
        this.active = null;
        this.pending.delete(key);
        for (const subscriber of job.subscribers) subscriber.resolve(!this.closed && subscriber.current() ? url : '');
      }
    } finally {
      this.running = false;
    }
  }

  discardInactive() {
    if (this.active && !this.active.subscribers.some(subscriber => subscriber.current())) {
      this.cancelDelay?.();
      this.task?.abort?.();
    }
  }

  close() {
    this.closed = true;
    this.cancelDelay?.();
    this.task?.abort?.();
    for (const job of this.pending.values()) {
      for (const subscriber of job.subscribers) subscriber.resolve('');
    }
    this.pending.clear();
  }
}

module.exports = { CollectionWorkPreviews };
