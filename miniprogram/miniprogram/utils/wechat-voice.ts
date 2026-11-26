// @ts-nocheck
'use strict';

// The WechatSI plugin exposes one recorder with writable callbacks. Pages must
// hold it through the terminal event to avoid receiving another page's audio.
const recorderUsers = new WeakMap();

function getSpeechRecorder() {
  try {
    const recorder = requirePlugin('WechatSI').getRecordRecognitionManager();
    return recorder && typeof recorder.start === 'function' && typeof recorder.stop === 'function' ? recorder : null;
  } catch (_) { return null; }
}
function speechRecorderInUse(recorder) { return recorderUsers.has(recorder); }
function holdSpeechRecorder(recorder, owner) {
  if (speechRecorderInUse(recorder)) return false;
  recorderUsers.set(recorder, owner);
  return true;
}
function releaseSpeechRecorder(recorder, owner) {
  if (recorderUsers.get(recorder) !== owner) return false;
  return recorderUsers.delete(recorder);
}

module.exports = { getSpeechRecorder, speechRecorderInUse, holdSpeechRecorder, releaseSpeechRecorder };
export {};
