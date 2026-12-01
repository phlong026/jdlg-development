'use strict';

const extensions = {
  image: ['jpg', 'jpeg', 'png', 'webp', 'gif'],
  video: ['mp4', 'mov'],
  audio: ['mp3', 'wav', 'm4a', 'ogg', 'flac'],
};

function pickStudioUpload(native, type, current, onFile, onFinish) {
  function fail(error, source) {
    const reason = String(error?.errMsg || error?.message || '');
    if (/cancel/i.test(reason)) { onFinish(); return; }
    onFinish(source === 'chat'
      ? '无法读取微信聊天文件，请检查权限后重试'
      : '无法打开相册，请检查相册权限，或从微信聊天文件选择');
  }

  function choose(source) {
    if (!current()) return;
    const options = {
      count: 1,
      success(result) {
        if (!current()) return;
        const file = result.tempFiles?.[0];
        if (!(file?.tempFilePath || file?.path)) { onFinish('未读取到素材文件，请重新选择'); return; }
        const limit = type === 'image' ? 10 : 50;
        if (Number(file.size) > limit * (1 << 20)) { onFinish('素材不能超过 ' + limit + ' MB'); return; }
        onFinish();
        onFile(file);
      },
      fail: error => fail(error, source),
    };
    try {
      if (source === 'chat') {
        native.chooseMessageFile({ ...options, type: 'file', extension: extensions[type] });
      } else {
        native.chooseMedia({ ...options, mediaType: [type], sourceType: ['album', 'camera'],
          ...(type === 'image' ? { sizeType: ['compressed'] } : { maxDuration: 15 }) });
      }
    } catch (error) { fail(error, source); }
  }

  if (type === 'audio' || typeof native.chooseMedia !== 'function') { choose('chat'); return; }
  if (typeof native.showActionSheet !== 'function' || typeof native.chooseMessageFile !== 'function') { choose('album'); return; }
  try {
    native.showActionSheet({
      itemList: ['从相册或相机选择', '从微信聊天文件选择'],
      success: result => choose(result.tapIndex === 1 ? 'chat' : 'album'),
      fail: error => fail(error, 'album'),
    });
  } catch (error) { fail(error, 'album'); }
}

module.exports = { pickStudioUpload, extensions };
