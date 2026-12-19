// @ts-nocheck
'use strict';

// WechatSI accepts up to 1000 UTF-8 bytes. Limit by Unicode code points,
// keeping punctuation with the preceding sentence where possible.
function speechSegments(text) {
  const segments = [];
  let part = '', length = 0;
  for (const character of text) {
    part += character;
    length++;
    if (length === 240 || (length >= 140 && '。！？；.!?\n'.includes(character))) {
      segments.push(part);
      part = '';
      length = 0;
    }
  }
  if (part) segments.push(part);
  return segments;
}

function createReplyReader({ speak, createAudio, onChange }) {
  let current = null;
  function stop(error = false) {
    const job = current;
    if (!job) return;
    current = null;
    clearTimeout(job.timer);
    if (job.audio) job.audio.destroy();
    onChange('', error);
  }
  function play(job) {
    if (job !== current) return;
    if (job.index === job.parts.length) { stop(); return; }
    const index = job.index++;
    const active = () => current === job && job.index === index + 1;
    const fail = () => { if (active()) stop(true); };
    job.timer = setTimeout(fail, 15000);
    try {
      speak({ lang: 'zh_CN', tts: true, content: job.parts[index], fail, success(result) {
        if (!active() || job.audio) return;
        clearTimeout(job.timer);
        if (!result || !result.filename) { fail(); return; }
        try {
          const audio = job.audio = createAudio();
          audio.onError(fail);
          audio.onEnded(() => {
            if (!active()) return;
            job.audio = null;
            audio.destroy();
            play(job);
          });
          audio.src = result.filename;
          audio.play();
        } catch (_) { fail(); }
      } });
    } catch (_) { fail(); }
  }
  function toggle(task, text) {
    const same = current && current.task === task;
    stop();
    if (same || !text) return;
    current = { task, parts: speechSegments(text), index: 0 };
    onChange(task, false);
    play(current);
  }
  return { stop, toggle };
}

module.exports = { createReplyReader };
export {};
