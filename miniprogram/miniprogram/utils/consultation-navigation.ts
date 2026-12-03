function activeAccount() {
  const token = String(wx.getStorageSync('token') || '');
  const profile = wx.getStorageSync('userInfo');
  const id = Number(profile?.id);
  return { token, id: token && profile?.token === token && Number.isSafeInteger(id) && id > 0 ? id : 0 };
}

export function captureConsultationAccount() {
  const owner = activeAccount();
  let closed = false;
  return {
    current() {
      if (closed) return false;
      const account = activeAccount();
      return owner.id && account.id ? owner.id === account.id : owner.token === account.token;
    },
    leave() {
      if (closed) return;
      closed = true;
      wx.redirectTo({ url: '/pages/customerservice/customerservice' });
    },
  };
}

// A reopened Mini Program route can have an event channel without a live
// opener. Let the destination recover even when no one answers its request.
export function requestConsultationData<T>(
  channel: WechatMiniprogram.EventChannel | undefined,
  request: string,
  reply: string,
  receive: (value: T | null) => void,
): () => void {
  if (!channel?.once || !channel.emit) {
    receive(null);
    return () => {};
  }
  let waiting = true;
  const timeout = setTimeout(() => finish(null), 3000);
  function cancel() {
    waiting = false;
    clearTimeout(timeout);
    channel?.off?.(reply, finish);
  }
  function finish(value: T | null) {
    if (!waiting) return;
    cancel();
    receive(value);
  }
  channel.once(reply, finish);
  if (waiting) channel.emit(request);
  return cancel;
}
