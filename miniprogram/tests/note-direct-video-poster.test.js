'use strict';

const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const mini = path.resolve(__dirname, '../miniprogram');
const source = fs.readFileSync(path.join(mini, 'pages/contentreader/contentreader.js'), 'utf8');
const presentation = require('../miniprogram/utils/content-presentation');
const ORIGIN = 'https://reader.example.invalid';
const ID = 'content-video';
const VIDEO = 'playable-video';
const MANUAL = 'authored-cover';
const WAIT = async () => { for (let i = 0; i < 24; i++) await Promise.resolve(); };

function reader({ poster = true, prebuilt = true, manual = false, protect = true, allowed = true, posterStatus = 200, holdPoster = false } = {}) {
  let def, token = 'same-user', proof = allowed, rawCount = 0, serial = 0, pending;
  const signed = [], downloads = [], shareInputs = [], removed = [], playerProgress = [], raw = [];
  const content = {
    content_id: ID, title: '发给客户的视频笔记', version: 3, body_format: 'plain', presentation: 'video', requires_login: protect,
    ...(poster && { reader_poster_video_id: VIDEO, ...(prebuilt && {reader_poster_prebuilt:true}) }),
    media: [{ media_id: VIDEO, kind: 'video', url: ORIGIN + '/api/v1/media/' + VIDEO, width: 1600, height: 900 }],
    ...(manual && { cover: { media_id: MANUAL, kind: 'image', url: ORIGIN + '/api/v1/media/' + MANUAL } }),
  };
  const files = {
    '../../utils/content-presentation': presentation,
    '../../utils/tracking/index': { refreshConfig: async () => ({ enabled: false }), resolvePageOptions() {}, emit() {} },
    '../../utils/tracking/api': {
      ORIGIN, ROOT: '/api/v1', request: async () => ({ ...content }), mediaURL: url => url || '',
      resolveReaderOptions: async options => ({ ...options }),
      signedMediaURL: async media => {
        signed.push(media);
        if (media === MANUAL) return ORIGIN + '/api/v1/shared-image/manual-ticket';
        return ORIGIN + '/api/v1/shared-video/ticket-' + (++serial);
      },
    },
    '../../utils/tracking/video': { createVideoTracker: () => ({ state() {}, progress(...args) { playerProgress.push(args); } }) },
    '../../utils/protected-media': { resolveProtectedMediaURL: async url => url },
    '../../utils/note-reader-actions': {},
    '../../utils/note-interactions': {},
    '../../utils/phase3-api': {},
    '../../utils/shareImage': {
      prepareContentShareImage: async imgs => { shareInputs.push(...imgs); return imgs[0]; },
      contentShareFallbackImage: timeline => timeline ? '/assets/neutral-timeline.jpg' : '/assets/neutral-chat.jpg',
    },
  };
  const wx = {
    getStorageSync: key => key === 'token' ? token : undefined,
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 667 }),
    nextTick: callback => void Promise.resolve().then(callback),
    downloadFile(options) {
      downloads.push(options.url);
      const tap = () => options.success({ statusCode: posterStatus, tempFilePath: posterStatus === 200 ? 'wxfile://tmp-video-poster.jpg' : '' });
      if (holdPoster && options.url.includes('/reader-poster')) pending = tap;
      else tap();
    },
    getFileSystemManager: () => ({ unlink: ({ filePath }) => removed.push(filePath) }),
    createOffscreenCanvas() { throw Error('unwanted visitor canvas'); },
    createVideoDecoder() { rawCount++; throw Error('unwanted visitor MP4 decode'); },
  };
  vm.runInNewContext(source, { Page: value => { def = value; }, wx, require: name => {
    if (!(name in files)) throw Error('unexpected require ' + name);
    return files[name];
  }, console, setTimeout, clearTimeout });
  const page = {
    ...def, data: JSON.parse(JSON.stringify(def.data)), pageVisible: true, entryGeneration: 1,
    options: { content_id: ID, content_version: '3' }, observers: [],
    setData(patch, callback) { Object.assign(this.data, patch); callback?.(); },
    hasConfirmedContentReaderAccess: () => proof,
    refreshPosterAvailability() {},
    prepareNoteShareImages() {},
    selectComponent() { return { play: () => raw.push(this.renderedMedia()[0].url), pause() {} }; },
  };
  return {
    page, signed, downloads, shareInputs, removed, raw, playerProgress,
    info: () => ({ rawCount, source: page.renderedMedia()[0]?.url, poster: page.data.presentationView?.poster }),
    changeActor: () => { token = 'another-user'; },
    revokeReadProof: () => { proof = false; },
    finishDownload: () => { if (pending) pending(); },
    play() {
      const media = page.renderedMedia()[0];
      return page.playContentVideo({ currentTarget: { dataset: { domId: media.domId, playerKey: media.playerKey } } });
    },
  };
}

test('direct protected video displays only its private derivative before tap and issues a fresh playback ticket', async () => {
  const w = reader();
  await w.page.loadContent();
  await WAIT();
  assert.equal(w.page.data.contentReady, true);
  assert.deepEqual(w.downloads, [ORIGIN + '/api/v1/shared-video/ticket-1/reader-poster?prebuilt=1']);
  assert.equal(w.info().poster, 'wxfile://tmp-video-poster.jpg');
  assert.equal(w.info().source, '');
  assert.deepEqual(w.raw, []);
  assert.deepEqual(w.shareInputs, []);
  assert.equal(w.page.getFriendSharePayload().imageUrl, w.info().poster);
  assert.equal(w.info().rawCount, 0);
  await w.play();
  const played = ORIGIN + '/api/v1/shared-video/ticket-2';
  assert.deepEqual(w.raw, [played]);
  assert.deepEqual(w.signed, [VIDEO, VIDEO]);
  const media = w.page.renderedMedia()[0], data = { source: played, mediaId: VIDEO, playerKey: media.playerKey };
  w.page.onContentVideoMetadata({ type: 'loadedmetadata', detail: { width: 1600, height: 900 }, currentTarget: { dataset: data } });
  assert.deepEqual(w.playerProgress, []);
  w.page.videoProgress({ detail: { currentTime: .1, duration: 30 }, currentTarget: { dataset: data } });
  assert.deepEqual(w.playerProgress, [[.1, 30]]);
  w.page.videoState({ type: 'error', detail: {}, currentTarget: { dataset: {...data, errorKey: media.errorKey} } });
  assert.equal(w.info().source, '');
  assert.equal(w.raw.length, 1);
  await w.play();
  assert.deepEqual(w.raw, [played, ORIGIN + '/api/v1/shared-video/ticket-3']);
  assert.deepEqual(w.downloads, [ORIGIN + '/api/v1/shared-video/ticket-1/reader-poster?prebuilt=1']);
});

test('manual poster wins without signing a video on page entry', async () => {
  const w = reader({ manual: true });
  await w.page.loadContent(); await WAIT();
  assert.match(w.info().poster, /shared-image\/manual-ticket/);
  assert.deepEqual(w.signed, [MANUAL]);
  assert.deepEqual(w.raw, []);
  assert.equal(w.info().source, '');
});

test('missing or failed poster neither reports ready nor decodes MP4, preserves explicit retry/play', async () => {
  for (const options of [{poster:false}, {posterStatus:204}, {prebuilt:false}]) {
    const w = reader(options);
    await w.page.loadContent(); await WAIT();
    assert.equal(w.info().poster, '');
    assert.equal(w.info().source, '');
    assert.equal(w.page.data.videoSharePreparing, false);
    assert.equal(w.page.data.videoShareUnavailable, false);
    const chat = w.page.getFriendSharePayload(), moments = w.page.getTimelineSharePayload();
    assert.equal(chat.imageUrl, '/assets/neutral-chat.jpg');
    assert.equal(chat.path, '/pages/contentreader/contentreader?content_id=content-video&content_version=3');
    assert.equal(moments.imageUrl, '/assets/neutral-timeline.jpg');
    assert.equal(moments.query, 'content_id=content-video&content_version=3');
    assert.equal(w.info().rawCount, 0);
    assert.ok(w.downloads.every(url => url.endsWith('/reader-poster?prebuilt=1')));
    assert.deepEqual(w.raw, []);
    await w.play();
    assert.equal(w.raw.length, 1);
  }
});

test('late private download is discarded on account change, and unauthenticated cards do not fetch it', async () => {
  const w = reader({holdPoster:true});
  await w.page.loadContent(); await WAIT();
  assert.equal(w.info().poster, '');
  w.changeActor(); w.finishDownload(); await WAIT();
  assert.equal(w.page.data.contentReady, false);
  assert.deepEqual(w.removed, ['wxfile://tmp-video-poster.jpg']);
  assert.deepEqual(w.raw, []);
  const denied = reader({allowed:false});
  await denied.page.loadContent(); await WAIT();
  assert.equal(denied.page.data.contentReady, false);
  assert.deepEqual(denied.downloads, []);
  assert.deepEqual(denied.signed, []);
});

test('direct video forwarding requires the exact current account, published target and active access proof', async () => {
  for (const change of [w => w.changeActor(), w => w.revokeReadProof(), w => { w.page.options.content_version = '4'; }]) {
    const w = reader({poster: false});
    await w.page.loadContent(); await WAIT();
    assert.equal(w.page.getFriendSharePayload().imageUrl, '/assets/neutral-chat.jpg');
    change(w);
    assert.equal(Object.keys(w.page.getFriendSharePayload()).length, 0);
    assert.equal(Object.keys(w.page.getTimelineSharePayload()).length, 0);
    assert.deepEqual(w.downloads, []);
    assert.deepEqual(w.raw, []);
  }
});

for (const status of [401,403,404]) test('private poster denial '+status+' clears the displayed note and prevents forwarding', async () => {
  const w = reader({posterStatus:status});
  await w.page.loadContent(); await WAIT();
  assert.equal(w.page.data.contentReady, false);
  assert.equal(w.page.data.content, null);
  assert.equal(Object.keys(w.page.getFriendSharePayload()).length, 0);
  assert.equal(Object.keys(w.page.getTimelineSharePayload()).length, 0);
  assert.deepEqual(w.raw, []);
});

test('a network/unavailable poster never implies forwarding approval; retry waits for an answer', async () => {
  const w = reader({posterStatus:503});
  await w.page.loadContent(); await WAIT();
  assert.equal(w.page.data.contentReady,true);
  assert.equal(w.page.data.videoShareUnavailable,true);
  assert.equal(Object.keys(w.page.getFriendSharePayload()).length,0);
  await w.page.retryVideoShareCover(); await WAIT();
  assert.equal(w.downloads.length,2);
  assert.ok(w.downloads.every(url=>url.endsWith('/reader-poster?prebuilt=1')));
  assert.deepEqual(w.raw,[]);
});
