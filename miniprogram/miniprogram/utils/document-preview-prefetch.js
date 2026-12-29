'use strict';
const MAX_AGE_MS = 8000;
const MAX_ENTRIES = 4;
const entries = new Map();
function retire(key) {
    const entry = entries.get(key);
    if (entry)
        entry.retired = true;
    entries.delete(key);
}
function token() {
    return String(wx.getStorageSync('token') || '');
}
function prune(session) {
    const now = Date.now();
    for (const [key, entry] of entries) {
        if (entry.session !== session || now - entry.startedAt >= MAX_AGE_MS)
            retire(key);
    }
}
function entryKey(id, session) {
    return session + '\x00' + String(id || '').trim();
}
function start(id, loader) {
    const contentID = String(id || '').trim();
    const session = token();
    prune(session);
    if (!contentID || !session || typeof loader !== 'function')
        return null;
    const key = entryKey(contentID, session);
    const existing = entries.get(key);
    if (existing)
        return existing.promise;
    let promise;
    try {
        promise = Promise.resolve(loader(contentID)).then(value => !entry.retired && token() === session ? value : null);
    }
    catch (error) {
        promise = Promise.reject(error);
    }
    const entry = { startedAt: Date.now(), session, retired: false, promise };
    if (entries.size >= MAX_ENTRIES) {
        const oldest = entries.keys().next();
        if (!oldest.done)
            retire(oldest.value);
    }
    entries.set(key, entry);
    promise.catch(() => {
        if (entries.get(key) === entry)
            entries.delete(key);
    });
    return promise;
}
function take(id) {
    if (!entries.size)
        return null;
    const contentID = String(id || '').trim();
    const session = token();
    prune(session);
    if (!contentID || !session)
        return null;
    const key = entryKey(contentID, session);
    const entry = entries.get(key);
    entries.delete(key);
    return entry ? entry.promise : null;
}
function clear() {
    for (const key of entries.keys())
        retire(key);
}
module.exports = { start, take, clear };
