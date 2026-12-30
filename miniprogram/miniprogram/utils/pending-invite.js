'use strict';

// 启动页与登录页共享一个会话。写满时优先保留本次邀请，不能回退到旧邀请人。
const key = 'pending_invite_code';
let sessionCode;
let consumedCode;

function remember(code) {
  consumedCode = undefined;
  try {
    wx.setStorageSync(key, code);
    sessionCode = undefined;
  } catch (_) {
    sessionCode = code;
    console.warn('邀请码暂存于当前会话');
    try {
      const previous = wx.getStorageSync(key);
      if (previous && previous !== code) wx.removeStorageSync(key);
    } catch (_) {
      console.warn('旧邀请记录暂不可清理');
    }
  }
}

function read() {
  if (sessionCode !== undefined) return sessionCode;
  const stored = wx.getStorageSync(key) || '';
  return stored === consumedCode ? '' : stored;
}

function consume(code) {
  if (!code || (sessionCode !== undefined && sessionCode !== code)) return;
  if (sessionCode !== undefined) sessionCode = '';
  try {
    if (wx.getStorageSync(key) === code) wx.removeStorageSync(key);
  } catch (_) {
    // 暂时读不到时只屏蔽刚用过的码，不能误删此后收到的邀请。
    consumedCode = code;
    console.warn('已使用的邀请记录暂不可清理');
  }
}

module.exports = { remember, read, consume };
