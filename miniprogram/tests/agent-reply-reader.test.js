'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createReplyReader } = require('../miniprogram/pages/agentdetail/reply-reader');

function player() {
  const calls = [], audio = [], states = [];
  const reader = createReplyReader({
    speak(request) { calls.push(request); },
    createAudio() {
      const unit = { play() { this.started = true; }, destroy() { this.destroyed = true; },
        onEnded(callback) { this.end = callback; }, onError(callback) { this.error = callback; } };
      audio.push(unit);
      return unit;
    },
    onChange(task, error) { states.push([task, !!error]); },
  });
  return { reader, calls, audio, states };
}

test('spoken reply handles long Unicode messages in order, can be stopped and ignores stale audio callbacks', () => {
  const { reader, calls, audio, states } = player();
  const text = '你好𠮷。'.repeat(300);
  reader.toggle('one', text);
  assert.equal(calls.length, 1);
  for (let i = 0; i < calls.length; i++) {
    assert.ok(Buffer.byteLength(calls[i].content) <= 1000);
    calls[i].success({ filename: 'voice' + i });
    assert.equal(audio[i].src, 'voice' + i);
    assert.ok(audio[i].started);
    audio[i].end();
    assert.ok(audio[i].destroyed);
  }
  assert.equal(calls.map(a => a.content).join(''), text);
  assert.deepEqual(states.at(-1), ['', false]);
  reader.toggle('two', '回答二');
  const late = calls.at(-1);
  reader.toggle('two', '回答二');
  const size = audio.length;
  late.success({ filename: 'old' });
  assert.equal(audio.length, size);
  assert.deepEqual(states.at(-1), ['', false]);
});
test('switching turns discards the first synthesis and failures clear busy state', () => {
  const { reader, calls, audio, states } = player();
  reader.toggle('first', '单句');
  reader.toggle('second', '换一句');
  calls[0].fail({});
  assert.deepEqual(states.at(-1), ['second', false]);
  calls[1].success({ filename: '2' }); audio[0].error();
  assert.deepEqual(states.at(-1), ['', true]);
  assert.ok(audio[0].destroyed);
  reader.toggle('third', '下一句');
  calls[2].fail({});
  assert.deepEqual(states.at(-1), ['', true]);
});
