'use strict';

// Only the page's foreground render callback can start a view. Once displayed,
// keep the original receipt independent of the page or its private document.
// Each POST also rechecks current access to the exact version on the server.
function sendAccountShareView(attempt, storage, token, actorID, send) {
  if (!token || !Number.isSafeInteger(actorID) || actorID <= 0 || (attempt.userID && attempt.userID !== actorID)) return;
  attempt.userID = actorID;
  return sendRenderedShareView(attempt, () => {
    const account = storage.getStorageSync('userInfo') || {};
    return storage.getStorageSync('token') === token && Number(account.id || account.actor_id) === actorID;
  }, send);
}

function sendRenderedShareView(attempt, isCurrent, send) {
  if (attempt.sent || attempt.rejected || attempt.timedOut || !isCurrent()) return;
  const now = typeof wx !== 'undefined' ? wx.getPerformance?.()?.now?.() ?? Date.now() : Date.now();
  if (attempt.startedAt == null) {
    attempt.startedAt = now;
    attempt.displayedAt = new Date().toISOString();
  }
  if (now < attempt.startedAt || now - attempt.startedAt >= 90000) {
    attempt.timedOut = true;
    cancelRenderedShareView(attempt);
    return;
  }
  // A foreground recheck can finish before the earlier request fails.
  // After it settles, the old page epoch can no longer schedule a retry.
  if (attempt.pending) return attempt.pending.then(() => {
    if (!attempt.pending && !attempt.timer) return sendRenderedShareView(attempt, isCurrent, send);
  });
  clearTimeout(attempt.timer);
  attempt.timer = null;
  // Dispatch during the render callback, before onHide can invalidate it.
  attempt.pending = (async () => {
    try {
      await send(attempt.eventID, attempt.displayedAt);
      attempt.sent = true;
    } catch (error) {
      const status = Number(error?.statusCode || 0);
      if (status > 0 && status < 500 && status !== 408 && status !== 429) {
        attempt.rejected = status;
        return;
      }
      if (!isCurrent()) return;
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
  })().finally(() => { attempt.pending = null; });
  return attempt.pending;
}

function cancelRenderedShareView(attempt) {
  if (!attempt) return;
  clearTimeout(attempt.timer);
  attempt.timer = null;
}

module.exports = { sendAccountShareView, sendRenderedShareView, cancelRenderedShareView };
