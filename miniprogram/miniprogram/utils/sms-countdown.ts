// 只控制按钮显示。短信发送频率仍由服务端校验。
export function createSmsCountdown(render: (seconds: number) => void) {
  const deadline = Date.now() + 60_000;
  let timer: number | undefined;
  let revision = 0;

  function pause() {
    revision++;
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  }

  function resume() {
    pause();
    const current = revision;
    const tick = () => {
      if (current !== revision) return;
      const remaining = Math.max(0, deadline - Date.now());
      const seconds = Math.ceil(remaining / 1000);
      render(seconds);
      if (seconds > 0) timer = setTimeout(tick, remaining - (seconds - 1) * 1000);
    };
    tick();
  }

  return { pause, resume };
}
