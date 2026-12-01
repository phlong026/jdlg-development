'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { captureVideoFirstFrame } = require('../miniprogram/utils/video-share-frame');

function wechat(t) {
  const events = [];
  const wx = {
    downloadFile({url, success}) { events.push(['download', url]); success({statusCode:200, tempFilePath:'/tmp/video'}); },
    createVideoDecoder() {
      return {
        start(options) { events.push(['decode', options.source]); },
        getFrameData() { return {width:1, height:1, data:new Uint8Array([32, 64, 96, 255]).buffer}; },
        remove() { events.push(['remove']); },
      };
    },
    createOffscreenCanvas() { return {getContext() { return {
      createImageData() { return {data:new Uint8ClampedArray(4)}; },
      putImageData(image) { events.push(['pixels', ...image.data]); },
    }; }}; },
    canvasToTempFilePath({fileType, success}) { events.push(['export', fileType]); success({tempFilePath:'/tmp/frame.jpg'}); },
    getFileSystemManager() { return {unlink({filePath}) { events.push(['unlink', filePath]); }}; },
  };
  const previous = global.wx;
  global.wx = wx;
  t.after(() => { global.wx = previous; });
  return {wx, events};
}

test('a legacy video share uses pixels from its first frame and cleans up the downloaded video', async t => {
  const {events} = wechat(t);
  assert.equal(await captureVideoFirstFrame({url:'https://media.example/signed'}, () => true), '/tmp/frame.jpg');
  assert.deepEqual(events, [
    ['download','https://media.example/signed'], ['decode','/tmp/video'], ['pixels',32,64,96,255],
    ['export','jpg'], ['remove'], ['unlink','/tmp/video'],
  ]);
});
test('a local playback file remains usable after the cover has been generated', async t => {
  const {events} = wechat(t);
  assert.equal(await captureVideoFirstFrame({local_path:'/tmp/playing'}, () => true), '/tmp/frame.jpg');
  assert.equal(events.some(([name]) => name === 'download' || name === 'unlink'), false);
});
test('a navigation during download discards the result before decoding', async t => {
  const {wx, events} = wechat(t);
  let current = true;
  wx.downloadFile = ({success}) => { current = false; success({statusCode:200,tempFilePath:'/tmp/obsolete'}); };
  assert.equal(await captureVideoFirstFrame({url:'https://media.example/video'}, () => current), '');
  assert.deepEqual(events, [['unlink','/tmp/obsolete']]);
});
test('a decoder error releases resources and allows the ordinary share fallback', async t => {
  const {wx, events} = wechat(t);
  wx.createVideoDecoder = () => ({start: async () => { throw Error('unsupported'); }, remove: () => events.push('removed')});
  assert.equal(await captureVideoFirstFrame({local_path:'/tmp/playing'}, () => true), '');
  assert.deepEqual(events, ['removed']);
});
