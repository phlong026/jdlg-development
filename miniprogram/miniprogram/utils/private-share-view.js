'use strict';

// Keep one event ID across a lost response. Reading and formal confirmation
// are independent of the upload, which only retries for the same visible account.
function sendRenderedShareView(attempt, isCurrent, send) {
  if (!isCurrent() || attempt.sent) return;
  if (attempt.pending) return attempt.pending;
  clearTimeout(attempt.timer);
  attempt.timer = null;
  attempt.pending = Promise.resolve().then(async () => {
    if (!isCurrent()) return;
    try {
      await send(attempt.eventID);
      attempt.sent = true;
    } catch (error) {
      const status = Number(error?.statusCode || 0);
      if (!isCurrent() || (status > 0 && status < 500 && status !== 408 && status !== 429)) return;
      const delays = [1000, 4000, 30000];
      const retry = attempt.retries || 0;
      attempt.retries = retry + 1;
      attempt.timer = setTimeout(() => {
        attempt.timer = null;
        sendRenderedShareView(attempt, isCurrent, send);
      }, delays[Math.min(retry, delays.length - 1)]);
      // Node's test process must not be kept alive by a background retry.
      attempt.timer?.unref?.();
    }
  }).finally(() => { attempt.pending = null; });
  return attempt.pending;
}

function cancelRenderedShareView(attempt) {
  if (!attempt) return;
  clearTimeout(attempt.timer);
  attempt.timer = null;
}

module.exports = { sendRenderedShareView, cancelRenderedShareView };
