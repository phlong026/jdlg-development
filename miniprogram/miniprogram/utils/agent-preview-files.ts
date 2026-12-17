// @ts-nocheck
'use strict';
// Three private, bounded slots. No directory listing, wildcard delete, persisted
// path index, account ID, preview title or permission ticket. The native viewer
// signals opening rather than closing; its caller must release on return.
const slots = [null, null, null];
const call = (fs, op, args) => new Promise((resolve, reject) =>
  fs[op]({ ...args, success: resolve, fail: reject }));
const absent = error => /\bENOENT\b|no such file(?: or directory)?\b|file not found\b/i.test(String(error && error.errMsg || ''));
function root() {
  if (!wx.env || !wx.env.USER_DATA_PATH || typeof wx.getFileSystemManager !== 'function') throw new Error('preview unavailable');
  return wx.env.USER_DATA_PATH + '/jdlg-agent-material-preview-v1';
}
function slot(index) {
  return { index, path: root() + '/preview-' + index + '.pdf', fs: wx.getFileSystemManager() };
}
// A native unlink with no callback might still run later. Quarantine until
// process restart instead of retrying against a newly written file.
async function boundedCleanup(pending, entry) {
  let timer;
  try {
    return await Promise.race([pending, new Promise((_, reject) => {
      timer = setTimeout(() => {
        if (entry) entry.uncertain = true;
        reject(new Error('preview cleanup timeout'));
      }, 1500);
    })]);
  } finally { clearTimeout(timer); }
}
async function unlink(entry) {
  try { await boundedCleanup(call(entry.fs, 'unlink', { filePath: entry.path }), entry); }
  catch (err) { if (!absent(err)) throw new Error('slot unavailable'); }
}
async function cleanup(entry) {
  if (slots[entry.index] !== entry || entry.pending || entry.cleaning || entry.uncertain) return;
  entry.cleaning = true;
  try {
    await unlink(entry);
    if (slots[entry.index] === entry) slots[entry.index] = null;
  } catch (_) {
    // Failed or ambiguous deletion quarantines this slot until a later sweep.
    entry.retry = true;
  } finally { entry.cleaning = false; }
}
async function sweep() {
  try {
    await boundedCleanup(call(wx.getFileSystemManager(), 'access', { path: root() }));
    await Promise.all(slots.map((current, i) => {
      if (current && !current.retry) return;
      const entry = current || (slots[i] = slot(i));
      return cleanup(entry);
    }));
  } catch (_) {} // first launch or unsupported SDK; do not block app startup
}
function reserve() {
  const index = slots.indexOf(null);
  if (index < 0) throw new Error('slots busy');
  const entry = slots[index] = slot(index);
  return {
    release() {
      entry.cancelled = true;
      return cleanup(entry);
    },
    async open(bytes, current) {
      if (entry.used || entry.cancelled || slots[index] !== entry) throw new Error('invalid lease');
      entry.used = entry.pending = true;
      const guard = () => {
        if (entry.cancelled || !current()) throw new Error('stale preview');
      };
      const fs = entry.fs, filePath = entry.path;
      try {
        guard();
        const size = bytes.byteLength;
        if (!Number.isSafeInteger(size) || size < 8 || size > 12 * 1024 * 1024
            || new Uint8Array(bytes, 0, 5).join(',') !== '37,80,68,70,45') throw new Error('bad PDF');
        try { await call(fs, 'mkdir', { dirPath: root(), recursive: true }); }
        catch (err) { if (!/\bEEXIST\b|already exists?|file exists/i.test(String(err && err.errMsg || ''))) throw err; }
        // Cold restart or skipped sweep: do not overwrite if absence is uncertain.
        await unlink(entry);
        guard();
        await call(fs, 'writeFile', { filePath, data: bytes });
        guard();
        const info = await call(fs, 'stat', { path: filePath });
        if (!info.stats.isFile() || info.stats.size !== size) throw new Error('size mismatch');
        guard();
        const header = await call(fs, 'readFile', { filePath, position: 0, length: 8 });
        if (!header.data || header.data.byteLength !== 8 ||
            new Uint8Array(header.data).join(',') !== new Uint8Array(bytes, 0, 8).join(',')) throw new Error('bad header');
        guard();
        await call(wx, 'openDocument', { filePath, fileType: 'pdf', showMenu: false });
      } catch (_) {
        entry.cancelled = true;
        throw new Error('preview unavailable');
      } finally {
        entry.pending = false;
        if (entry.cancelled) await cleanup(entry);
      }
    },
  };
}
module.exports = { reserve, sweep };
export {};
