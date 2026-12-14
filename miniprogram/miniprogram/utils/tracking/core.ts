// @ts-nocheck
'use strict';
// No WeChat globals: deterministic state machine, also used by contract tests.
const TTL = 72 * 60 * 60 * 1000;
const MAX_QUEUE = 500;
const HEARTBEAT = 10000;
const SESSION_IDLE = 30 * 60 * 1000;
const CONSULTATION_ENTRY_WAIT = 1800;
const TERMINAL_STATUS = [400, 401, 403, 404, 410, 413, 422, 428];
function createTracker(io) {
  let enabled = false, consent = '', suspended = false, foreground = false, active = null;
  let anonymousLink = null;
  let context = null, account = '', epoch = 0, observationEpoch = 0, previous = '', previousSession = '', lastActivity = null;
  let lastEntrySignature = '';
  let opening = null, busy = false, retryAt = 0, attempts = 0;
  let readerConsultation = null;
  let queue = [], dropped = { expired: 0, capacity: 0, rejected: 0, storage: 0 };
  const receipts = { accepted: 0, duplicate: 0, rejected: 0, lastRejection: '', timedOut: 0 };
  try { queue = io.load() || []; if (!Array.isArray(queue)) queue = []; } catch (_) { dropped.storage++; }
  const pages = new Map();
  // Keep a short-lived, in-memory receipt only after an eligible page was
  // displayed. No login, launch token or page reference goes into storage.
  const delayed = new Set();
  const receiptTTL = 90000;
  let identityRevision = 0;
  function validReceipt(open) {
    const elapsed = io.mono() - open.mono;
    if (elapsed >= receiptTTL && !open.sent && !open.cancelled) {
      open.cancelled = true;
      receipts.timedOut++;
    }
    return open.revision === identityRevision && open.session === io.account() && open.consent === consent &&
      enabled && consent && !suspended && elapsed >= 0 && elapsed < receiptTTL && !open.cancelled;
  }
  function recordOpening(open, ctx) {
    if (open.sent || !validReceipt(open) || !ctx?.entry_token || !ctx.session_id || ctx.content_accessible === false ||
        !entryOwners.has(ctx)) return false;
    if (ctx.share_id && open.route === 'pages/collectionreader/collectionreader' && open.body.share_token) {
      ctx.collectionShareToken = open.body.share_token;
    }
    open.sent = true; open.context = ctx;
    delayed.delete(open);
    event({ context: ctx, view: open.view, route: open.route, content: open.content, visible: true }, 'page_view', {
      occurred_at: open.wall, client_monotonic_ms: Math.floor(open.mono), app_state: 'foreground', page_state: 'visible',
      previous_page_view_id: undefined
    });
    void flush();
    return true;
  }
  // Detach a completed display from navigation. A late response may record
  // this one view, never install the old card on the next page.
  function leavePending(p, retain) {
    const pending = p.pendingEntry, open = pending?.opening;
    // A signed reader has a foreground render callback for this account.
    // Its view needs no minimum elapsed time, even on a coarse device clock.
    const rendered = p.renderedAccount && p.renderedAccount === open?.session;
    if (open && !open.sent && p.ready && !p.blocked && !p.entryRejected && validReceipt(open) &&
        (open.left || (p.visible && (rendered || io.mono() > open.mono)))) {
      open.left = true;
      if (!delayed.has(open) && delayed.size >= 32) {
        const oldest = delayed.values().next().value;
        oldest.cancelled = true; delayed.delete(oldest); dropped.capacity++;
      }
      delayed.add(open);
      if (retain) { p.share = ''; p.handoff = ''; return; }
    }
    discardPending(p);
  }
  async function retryReceipt(open) {
    if (!validReceipt(open)) { delayed.delete(open); return; }
    if (open.busy || open.sent || io.mono() < open.retryAt || !foreground) return;
    open.busy = true;
    try {
      const response = await requestEntry(open.body, () => validReceipt(open));
      if (!recordOpening(open, response)) { open.cancelled = true; delayed.delete(open); }
    } catch (error) {
      if (TERMINAL_STATUS.includes(error?.statusCode)) { open.cancelled = true; delayed.delete(open); }
      else open.retryAt = io.mono() + HEARTBEAT;
    } finally { open.busy = false; }
  }
  function retryDelayed(reconnected = false) {
    for (const open of delayed) {
      if (!validReceipt(open)) { delayed.delete(open); continue; }
      if (active?.visible && active.pendingEntry?.opening === open) continue;
      if (reconnected) open.retryAt = 0;
      void retryReceipt(open);
    }
  }
  const entryOwners = new WeakMap();
  let verifiedSession = null, verifiedOwner = null;
  try { if (io.loadDiagnostics) dropped = Object.assign(dropped,io.loadDiagnostics()||{}); } catch (_) {}
  function persist() { try { io.save(queue); if (io.saveDiagnostics) io.saveDiagnostics(dropped); } catch (_) { dropped.storage++; } }
  function prune() {
    const before = queue.length;
    queue = queue.filter(x => x && x.event && x.credential && io.wall() - x.queued_at <= TTL && io.wall() >= x.queued_at);
    dropped.expired += before - queue.length;
    while (queue.length > MAX_QUEUE) {
      let index = queue.findIndex(x => !['page_view', 'page_end', 'share_intent', 'identity_boundary', 'business_action_confirmed'].includes(x.event.event_type));
      queue.splice(index < 0 ? 0 : index, 1); dropped.capacity++;
    }
  }
  function queueOwner(session = io.account()) {
    if (!session) return '';
    if (session === verifiedSession) return verifiedOwner;
    return io.queueAccount ? io.queueAccount(session) || null : session;
  }
  async function requestEntry(body, isCurrent = () => true, mayReadReceipt = () => false) {
    const session = io.account();
    const entry = await io.entry(body, session, isCurrent);
    // The original rendered view or its exact consultation may finish
    // after hide. Neither may change the next page's entry credential.
    if (session !== io.account()) return null;
    if (!isCurrent()) return mayReadReceipt() ? entry : null;
    if (!entry?.entry_token) return entry;
    // The entry response identifies the account even before the profile cache is ready.
    let owner = queueOwner(session);
    if (Number.isSafeInteger(entry.account) && entry.account >= 0) {
      if (Boolean(session) !== (entry.account > 0)) return null;
      owner = entry.account === 0 ? '' : String(entry.account);
      verifiedSession = session;
      verifiedOwner = owner;
    }
    if (owner !== null) entryOwners.set(entry, owner);
    return entry;
  }
  function enqueue(event, ctx) {
    if (!enabled || !consent || suspended || !ctx || !ctx.entry_token) return;
    // Closing an old view can run after login storage has changed.
    const owner = entryOwners.get(ctx);
    if (owner === undefined) return;
    queue.push({ account: owner, event, credential: ctx.entry_token, queued_at: io.wall() }); prune(); persist();
  }
  function event(p, type, extra = {}) {
    if (!p || !p.context) return;
    const ctx = p.context;
    // A designer can issue cards from this context without becoming a reader.
    if ((ctx.is_preview || ctx.is_self_visit) && type !== 'share_intent') return;
    enqueue(Object.assign({ schema_version: 1, sdk_version: '1.0.0', event_id: io.id(), event_type: type,
      occurred_at: new Date(io.wall()).toISOString(), client_monotonic_ms: Math.floor(io.mono()), session_id: ctx.session_id,
      page_view_id: p.view || undefined, route_key: p.route, previous_page_view_id: p.previous || undefined,
      share_id: ctx.share_id || undefined, content_id: p.content.id || undefined,
      content_version: p.content.version || ctx.content_version || undefined, app_state: foreground ? 'foreground' : 'background',
      page_state: p.visible ? 'visible' : 'hidden' }, extra), ctx);
  }
  function sample(p) {
    if (!p || p.start == null) return;
    const now = io.mono(), raw = Math.max(0, now - p.start);
    // A suspended timer is not proof of visibility; never recover an unknown long interval.
    p.start = now;
    if (raw > 15000) { event(p, 'visible_segment', { segment_id: p.segment, seq: ++p.seq, visible_delta_ms: 0, quality_flags: ['sampling_gap'] }); return; }
    if (raw) event(p, 'visible_segment', { segment_id: p.segment, seq: ++p.seq, visible_delta_ms: Math.floor(raw) });
    lastActivity = now;
  }
  function observation(p) {
    return {
      generation: enabled && consent && !suspended && p && p.entryReady && p.view ? epoch + ':' + observationEpoch + ':' + p.view : '',
      active: !!(enabled && consent && !suspended && foreground && p && active === p && p.visible && p.ready && !p.blocked && p.start != null)
    };
  }
  function notifyObservation(p) {
    if (p && p.observers) for (const listener of p.observers) {
      try { listener(observation(p)); } catch (_) { /* Analytics cannot block playback or page lifecycle. */ }
    }
  }
  function discardPending(p) {
    p.share = ''; p.handoff = ''; p.pendingEntry = null;
    // Leaving a page invalidates an unresolved request as well as future retries.
    if (p.entering) { p.request = (p.request || 0) + 1; p.entering = false; }
  }
  function stop(p, end) {
    if (!p) return;
    sample(p); p.start = null;
    if (end && p.view) { event(p, 'page_end'); previous = p.view; previousSession = p.context.session_id; p.view = ''; }
    notifyObservation(p);
  }
  function begin(p, opening = null) {
    if (!enabled || !consent || suspended || !foreground || active !== p || !p.visible || !p.ready || p.blocked || !p.context || !p.entryReady) return;
    // Cached pages own their credential too; business adapters and the next entry
    // must see the same context that is currently receiving visible heartbeats.
    context = p.context;
    if (!p.view) {
      const original = opening && validReceipt(opening);
      p.view = original ? opening.view : io.id();
      p.previous = previousSession === p.context.session_id ? previous : '';
      event(p, 'page_view', original ? { occurred_at: opening.wall, client_monotonic_ms: Math.floor(opening.mono) } : {});
    }
    if (p.start == null) { p.segment = io.id(); p.seq = 0; p.start = io.mono(); }
    lastActivity = io.mono(); notifyObservation(p);
  }
  function boundary(reason, pendingLoginPage = null, keepConsultation = null) {
    if (['disabled', 'identity_change', 'consent_change', 'idle'].includes(reason)) {
      identityRevision++; delayed.clear();
    }
    if (readerConsultation !== keepConsultation) readerConsultation = null;
    const pendingShare = pendingLoginPage ? pendingLoginPage.share : '';
    stop(active, true); epoch++; anonymousLink = null; context = null; previous = ''; previousSession = ''; opening = null; lastActivity = null;
    for (const p of pages.values()) {
      if (reason === 'identity_change' && p.renderedAccount !== undefined && p.renderedAccount !== account) p.ready = false;
      p.view = ''; p.start = null; p.entryReady = false; p.entryRejected = false; p.context = null;
      discardPending(p); if (p === pendingLoginPage) p.share = pendingShare;
      p.shareCache = {}; p.shareIds = {}; p.sharePending = {}; p.timelineStatus = ''; notifyObservation(p);
    }
    if (io.onBoundary) io.onBoundary(reason);
  }
  function checkAccount(showingPage = null) {
    // Check before begin/sample can refresh activity, including warm app/page
    // recovery with an already-ready entry. Zero is a valid monotonic timestamp.
    if (lastActivity !== null && io.mono() - lastActivity > SESSION_IDLE) { lastActivity = null; boundary('idle'); }
    const current = io.account();
    // Observers run synchronously during boundary(); publish the new account
    // first so a nested observation cannot repeat the same identity boundary.
    if (current !== account) {
      const loggingIn = !account && !!current;
      const prior = loggingIn ? context : null;
      const candidate = showingPage || (active && active.visible ? active : null);
      // A login gate can postpone the very first entry. Keep that page's unused
      // share, but never carry a consumed visit or another account's attribution.
      const pendingLoginPage = loggingIn && enabled && consent && candidate && !candidate.context ? candidate : null;
      account = current;
      boundary('identity_change', pendingLoginPage);
      anonymousLink = prior;
    }
  }
  async function enter(p, share, fresh) {
    if (!enabled || !consent || suspended || !p || !p.ready || !p.visible || active !== p || !foreground) return;
    checkAccount();
    if (fresh) {
      const handoff = p.handoff;
      boundary('external_entry');
      // The launch input is consumed only on success, not by the boundary that
      // starts its first request. Retries belong to this exact entry generation.
      p.share = share || '';
      p.handoff = p.share ? handoff || '' : '';
    }
    const version = epoch;
    if (!p.pendingEntry || p.pendingEntry.epoch !== epoch) p.pendingEntry = { epoch, share: p.share || '', handoff: p.handoff || '', shareRevision: p.shareRevision, previous: context || anonymousLink };
    const pending = p.pendingEntry, old = pending.previous;
    const request = (p.request || 0) + 1; p.request = request; p.entering = true;
    const open = pending.opening || (pending.opening = {
      session: account, revision: identityRevision, consent, route: p.route, content: { ...p.content },
      mono: io.mono(), wall: new Date(io.wall()).toISOString(), view: io.id(), retryAt: 0
    });
    if (open.busy || open.sent) { p.entering = false; return; }
    open.busy = true;
    const isCurrent = () => request === p.request && version === epoch && account === io.account() && enabled && consent && !suspended;
    try {
      open.body = { route_key: p.route, content_id: p.content.id || undefined,
        content_version: p.content.version || undefined, share_token: pending.share || undefined,
        collection_id: p.content.collection_id || undefined, collection_version: p.content.collection_version || undefined,
        handoff_token: pending.share && pending.handoff || undefined,
        previous_entry_token: old ? old.entry_token : undefined, consent_version: consent };
      const result = requestEntry(open.body, () => isCurrent() || (open.left && validReceipt(open)),
        () => readerConsultation?.result === result && currentConsultation(readerConsultation, CONSULTATION_ENTRY_WAIT));
      pending.result = result;
      const response = await result;
      if (open.left) {
        const recorded = recordOpening(open, response);
        if (!recorded) delayed.delete(open);
        if (!isCurrent()) return;
        if (recorded) {
          p.context = response; p.entryReady = true; p.view = open.view; p.previous = '';
          p.pendingEntry = null; p.share = ''; p.handoff = '';
          begin(p);
          return response;
        }
        p.entryRejected = true;
        discardPending(p);
        return;
      }
      if (!isCurrent()) return;
      if (!validReceipt(open)) { p.entryRejected = true; discardPending(p); return; }
      if (!response || !response.entry_token || !response.session_id || response.content_accessible === false) { p.entryReady = false; return; }
      // The server can split a session (owner change, idle credential, etc.)
      // even with recent local activity. Invalidate retained contexts and never
      // attach another session's predecessor to this new observation.
      if (old && old.session_id !== response.session_id) {
        boundary('server_session', null, readerConsultation?.result === result ? readerConsultation : null);
      }
      // Keep the original token only inside a verified collection visit. All
      // identity, consent and idle boundaries already clear these contexts.
      if (response.share_id && (p.route === 'pages/collectionreader/collectionreader' || p.content.collection_id)) {
        response.collectionShareToken = pending.share || (old && old.session_id === response.session_id && old.share_id === response.share_id ? old.collectionShareToken : '') || '';
      }
      anonymousLink = null; if (active === p) context = response; p.context = response; p.share = ''; p.handoff = ''; p.pendingEntry = null; p.entryReady = true; begin(p, open); flush();
      return response;
    } catch (error) {
      if (TERMINAL_STATUS.includes(error?.statusCode)) {
        delayed.delete(open); open.cancelled = true;
      } else open.retryAt = io.mono() + HEARTBEAT;
      if (request === p.request && version === epoch) {
        p.entryReady = false;
        p.entryRejected = TERMINAL_STATUS.includes(error?.statusCode);
      }
    } finally {
      open.busy = false;
      // A late completion must not release or invalidate a newer content entry.
      if (request === p.request) {
        p.entering = false;
        if (!p.entryReady && p.route === 'pages/collectionreader/collectionreader') notifyObservation(p);
      }
    }
  }
  function resume(p) {
    if (!p || active !== p || !foreground || !p.visible || !enabled || !consent || suspended) return;
    checkAccount();
    if (p.entryRejected) return;
    const open = p.pendingEntry?.opening;
    if (open?.sent) {
      p.context = open.context; p.entryReady = true; p.view = open.view; p.previous = '';
      discardPending(p);
    } else if (open && !validReceipt(open)) {
      // Reopening a mounted page after the deadline must not fabricate a
      // second, unattributed entry. A new binding resets this rejection.
      p.entryRejected = true;
      discardPending(p);
      return;
    }
    if (!p.entryReady && p.ready && !p.entering) enter(p, p.share, !p.pendingEntry && !!p.share);
    else begin(p);
  }
  function currentConsultation(handoff, maxAge = SESSION_IDLE) {
    if (!handoff || handoff !== readerConsultation) return false;
    const p = handoff.page, age = io.mono() - handoff.started;
    return age >= 0 && age < maxAge && foreground && enabled && consent && !suspended &&
      handoff.account === io.account() && handoff.account === account && pages.get(p.key) === p &&
      active === p && !p.blocked && p.content === handoff.content && p.shareRevision === handoff.shareRevision && handoff.sameReader();
  }
  function beginReaderConsultation(key, expected, sameReader) {
    checkAccount();
    readerConsultation = null;
    const p = pages.get(key);
    if (!p || !account || !foreground || !enabled || !consent || suspended || p !== active || !p.visible ||
        !p.ready || p.blocked || p.route !== 'pages/contentreader/contentreader' ||
        p.content.id !== expected.id || p.content.version !== expected.version ||
        (p.content.collection_id || '') !== (expected.collection_id || '') ||
        Number(p.content.collection_version || 0) !== Number(expected.collection_version || 0)) return null;
    const result = p.entering && p.pendingEntry ? p.pendingEntry.result : null;
    if (!observation(p).active && !result) return null;
    const handoff = {page:p, content:p.content, account, shareRevision:p.shareRevision, started:io.mono(), sameReader, result, token:''};
    readerConsultation = handoff;
    function accept(entry) {
      handoff.result = null;
      if (!currentConsultation(handoff, CONSULTATION_ENTRY_WAIT) || !entry?.entry_token || !entry.session_id ||
          !Number.isSafeInteger(entry.account) || entry.account <= 0 || entry.content_accessible !== true ||
          entry.is_preview === true || entry.is_self_visit === true) return;
      if (entry.route_key === p.route && entry.content_id === expected.id && entry.content_version === expected.version &&
          (entry.collection_id || '') === (expected.collection_id || '') &&
          Number(entry.collection_version || 0) === Number(expected.collection_version || 0)) handoff.token = entry.entry_token;
    }
    if (p.entryReady) accept(p.context);
    return {
      token: () => currentConsultation(handoff) ? handoff.token : '',
      pending: result ? result.then(accept, () => {}) : null,
      close() { if (readerConsultation === handoff) readerConsultation = null; }
    };
  }
  function visibleDirectory(key, id, version) {
    checkAccount();
    const p = pages.get(key);
    if (!foreground || !p || active !== p || !p.visible || p.blocked) return null;
    if (p.route !== 'pages/collectionreader/collectionreader' || (id !== undefined && (p.content.id !== id || p.content.version !== version))) return null;
    return p;
  }
  async function flush() {
    if (!enabled || !consent || suspended || busy || io.wall() < retryAt) return;
    prune();
    const session = io.account();
    const owner = queueOwner(session);
    if (owner === null) { persist(); return; }
    const before = queue.length;
    queue = queue.filter(row => row.account === owner);
    dropped.rejected += before - queue.length;
    persist(); if (!queue.length) return;
    const credential = queue[0].credential;
    const batch = [];
    for (const row of queue) {
      // Preserve A -> B -> A navigation order across credential batches: a
      // later page may reference a PV that has not yet reached the server.
      if (row.credential !== credential) break;
      if (batch.length >= 50 || JSON.stringify(batch.concat(row.event)).length > 48000) break;
      batch.push(row.event);
    }
    if (!batch.length) { queue.shift(); dropped.rejected++; persist(); return; }
    const payload = { batch_id: io.id(), events: batch };
    if (session !== io.account() || owner !== queueOwner(session)) return;
    busy = true; let acknowledged = 0;
    try {
      const result = await io.send(payload, credential);
      const ids = new Set(batch.map(event => event.event_id)), gone = new Set();
      for (const row of result.results || []) {
        if (!ids.has(row?.event_id) || gone.has(row.event_id) || !['accepted', 'duplicate', 'rejected'].includes(row.status)) continue;
        gone.add(row.event_id);
        receipts[row.status]++;
        if (row.status === 'rejected') {
          dropped.rejected++;
          // Store only known contract labels, never arbitrary response text.
          receipts.lastRejection = ['event_id_conflict', 'page_view_binding_conflict', 'previous_page_view_invalid',
            '事件时间超出允许窗口', '分享归因不一致', '分享操作无有效分享标识', '页面内容绑定不一致'].includes(row.reason) ? row.reason : 'other';
        }
      }
      acknowledged = gone.size;
      queue = queue.filter(x => !gone.has(x.event.event_id)); persist(); attempts = 0; retryAt = 0;
    } catch (error) {
      if (TERMINAL_STATUS.includes(error?.statusCode)) {
        const ids = new Set(batch.map(x => x.event_id)); queue = queue.filter(x => !ids.has(x.event.event_id));
        acknowledged = batch.length;
        receipts.rejected += batch.length; receipts.lastRejection = 'http_' + error.statusCode;
        dropped.rejected += batch.length; persist();
      } else { attempts++; retryAt = io.wall() + Math.min(300000, 1000 * 2 ** Math.min(attempts, 8)) * (0.75 + io.random() * 0.5); }
    } finally { busy = false; }
    if (acknowledged > 0 && queue.length) return flush();
  }
  return {
    configure(flag, version, options = {}) {
      checkAccount();
      const next = flag === true && !!version;
      if (next && enabled === (flag === true) && consent === (version || '')) { suspended = false; checkAccount(); resume(active); return; }
      // A changed consent generation also invalidates cached hidden pages;
      // there may be no visible page on which enter() can do that immediately.
      if (next && consent && consent !== version) boundary('consent_change');
      if (!next) {
        // Only a config read awaiting the first explicit choice may retain the
        // current page's unconsumed launch token. Explicit denial/withdrawal,
        // account changes, and leaving this page must discard it permanently.
        const pendingShare = options.awaitConsent === true && flag === true && !consent &&
          active && foreground && active.visible && !active.context && !active.entering ? active.share : '';
        const pendingHandoff = pendingShare && active.handoff;
        stop(active, false); boundary('disabled'); queue = []; persist();
        if (pendingShare) { active.share = pendingShare; active.handoff = pendingHandoff || ''; }
      }
      enabled = flag === true; consent = version || ''; suspended = false; account = io.account();
      if (next && active && foreground && active.visible) enter(active, active.share, true);
    },
    // A failed config fetch is not a server kill switch or withdrawn consent.
    // Pause collection/retries, retaining the bounded, expiring offline queue.
    suspend() { if (!suspended) { readerConsultation = null; stop(active, false); suspended = true; observationEpoch++; for (const p of pages.values()) notifyObservation(p); } },
    register(key, route, content, share, handoff) {
      // Profile verification may complete before this page is registered.
      checkAccount();
      const p = { key, route, content: content || {}, share: share || '', handoff: share ? handoff || '' : '', visible: false, ready: false, view: '', start: null, entryReady: false, shareCache: {}, shareRevision: 0, pendingEntry: null, observers: new Set() };
      pages.set(key, p); return p;
    },
    ready(key, available, content, renderedAccount) {
      const p = pages.get(key); if (!p) return;
      p.renderedAccount = renderedAccount;
      if (readerConsultation?.page === p && available !== true) readerConsultation = null;
      if (content && (p.content.id !== content.id || p.content.version !== content.version || p.content.collection_id !== content.collection_id || p.content.collection_version !== content.collection_version)) {
        stop(p, true);
        // Resolved reader options may carry a newly observed external share.
        // Preserve that newer input, but never rebind an old pending share to
        // a replacement content/version merely because its request failed.
        if (p.pendingEntry && p.shareRevision === p.pendingEntry.shareRevision) { p.share = ''; p.handoff = ''; }
        p.pendingEntry = null; p.content = content; p.entryReady = false; p.entryRejected = false; p.context = null; p.shareCache = {}; p.shareIds = {}; p.sharePending = {}; p.timelineStatus = '';
        p.request = (p.request || 0) + 1; p.entering = false;
      }
      // A failed foreground request may start over on a content reload.
      // Detached, expired receipts have no pending entry to restart.
      if (available !== true && p.entryRejected && p.pendingEntry) { discardPending(p); p.entryRejected = false; }
      p.ready = available === true;
      if (!p.ready) stop(p, false);
      else resume(p);
    },
    show(key) {
      const p = pages.get(key); if (!p) return;
      if (readerConsultation && (p !== readerConsultation.page || !p.visible)) readerConsultation = null;
      checkAccount(p);
      if (active && active !== p) { leavePending(active, false); active.visible = false; stop(active, true); }
      active = p; p.visible = true;
      resume(p);
    },
    hide(key, unload) { const p = pages.get(key); if (!p) return; stop(p, !!unload); leavePending(p, !unload); p.visible = false; if (unload) { pages.delete(key); if (active === p) active = null; } },
    appShow(options) {
      checkAccount(); foreground = true;
      // WeChat may repeat the same launch query on ordinary foreground recovery.
      // Changed externally supplied entry context is observable; identical repeated context alone is not proof of a new visit.
      const external = options && options.path && ((options.query || {}).st || (options.query || {}).scene || [1001, 1011, 1012, 1013, 1038, 1047, 1048, 1049, 1089].includes(options.scene));
      const signature = external ? [options.path,options.scene,(options.query||{}).st||'',(options.query||{}).ht||'',(options.query||{}).scene||''].join('|') : '';
      const changed = !!signature && signature !== lastEntrySignature;
      if (signature) lastEntrySignature = signature;
      if (changed) {
        boundary('external_entry');
        const handoff = (options.query || {}).ht || '';
        if (active && active.route === String(options.path).replace(/^\//, '')) {
          active.share = (options.query || {}).st || '';
          active.handoff = active.share ? handoff : '';
          // App.onShow precedes the target page's binding/profile lifecycle.
          // Even on the same route, this may be a different template/report.
          active.visible = false;
        } else if (active) {
          // The new page owns its launch query. Do not submit its share token
          // against the previous page while navigation/profile checks finish.
          active.visible = false;
          active = null;
        }
      } else resume(active);
      retryDelayed(); flush();
    },
    appHide() { stop(active, false); if (active) leavePending(active, true); foreground = false; if (!consent && active) discardPending(active); flush(); },
    networkRestored() {
      checkAccount();
      retryAt = 0;
      if (active && !active.entryReady) resume(active);
      retryDelayed(true);
      void flush();
    },
    tick() { checkAccount(); retryDelayed(); if (active && !active.entryReady && active.ready && foreground) resume(active); else sample(active); flush(); },
    block(key, blocked) { const p = pages.get(key); if (!p) return; p.blocked = !!blocked; if (blocked) stop(p, false); else resume(p); },
    emit(key, type, extra) {
      checkAccount();
      const p = pages.get(key);
      if (p && p.view && p.ready) {
        event(p, type, extra);
        if (enabled && consent && !suspended && foreground && active === p && p.visible && !p.blocked) lastActivity = io.mono();
      }
    },
    shareIntent(ctx, route, content, shareId, channel) {
      event({context:ctx,route,content:content||{},visible:false}, 'share_intent', {share_id:shareId,source_channel:channel});
      void flush();
    },
    waitForCollectionEntry(key, id, version, awaitingConfig = () => false) {
      const p = visibleDirectory(key, id, version);
      if (!p || !p.share || p.entryReady || p.entryRejected) return false;
      const originalAccount = account;
      const pending = () => visibleDirectory(key, id, version) === p && account === originalAccount &&
        !!p.share && !p.entryReady && !p.entryRejected && ((enabled && consent && !suspended) || awaitingConfig());
      if (!pending()) return false;
      if (!p.entering) resume(p);
      return new Promise(resolve => {
        // Render and consent configuration can finish in either order. Observe
        // the same inbound visit until entry verification or a bounded read choice.
        function finish() {
          clearTimeout(timer);
          p.observers.delete(changed);
          resolve(pending());
        }
        function changed() {
          // A lifecycle boundary may clear and restore an unused launch token
          // within one call. Examine the settled state after it returns.
          Promise.resolve().then(() => {
            if (!pending() || (p.pendingEntry && !p.entering && !suspended)) finish();
          });
        }
        const timer = setTimeout(finish, 1800);
        p.observers.add(changed);
        changed();
      });
    },
    collectionToken(key, id, version) {
      const p = visibleDirectory(key, id, version);
      return enabled && consent && !suspended && p && p.ready && p.entryReady && p.context ? p.context.collectionShareToken || '' : '';
    },
    observation(key) { checkAccount(); return observation(pages.get(key)); },
    observe(key, listener) {
      const p = pages.get(key); if (!p) return () => {};
      p.observers.add(listener); listener(observation(p));
      return () => p.observers.delete(listener);
    },
    context() { return context; },
    beginReaderConsultation,
    validReaderConsultationToken(token) {
      return !!token && currentConsultation(readerConsultation) && readerConsultation.token === token;
    },
    requestEntry,
    get(key) { return pages.get(key); },
    flush,
    diagnostics() { return { queued: queue.length, dropped: { ...dropped }, receipts: { ...receipts }, enabled: enabled && !!consent && !suspended }; },
    queueForTest() { return queue.slice(); }
  };
}
module.exports = { createTracker, TTL, MAX_QUEUE, HEARTBEAT, SESSION_IDLE };
export {};
