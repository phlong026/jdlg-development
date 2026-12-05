'use strict';

const chatExtensions = {
  image: ['jpg', 'jpeg', 'png', 'webp', 'gif'],
  video: ['mp4', 'mov'],
  file: ['pdf', 'docx', 'pptx'],
};

const chatTypes = { 2: 'image', 3: 'video', 4: 'file' };

function safeChatName(value) {
  const name = String(value || '').replace(/\\/g, '/');
  return name.slice(name.lastIndexOf('/') + 1).replace(/[\u0000-\u001f\u007f]/g, '').replace(/^[.\s]+/, '').trim().slice(0, 200);
}

function projectFiles(result) {
  const source = arguments.length > 1 ? arguments[1] : 0;
  const entry = source === 0 ? 'album' : chatTypes[source] || '';
  return ((result && result.tempFiles) || []).map(file => ({
    tempFilePath: String(file && (file.tempFilePath || file.path) || ''),
    fileType: String(file && (file.fileType || file.type) || ''),
    name: safeChatName(file && (file.name || file.tempFilePath || file.path)),
    entry,
    size: Number(file && file.size || 0),
    thumbTempFilePath: String(file && file.thumbTempFilePath || ''),
  }));
}

function fail(error, source, onFinish) {
  const message = String(error && (error.errMsg || error.message) || '');
  if (/cancel/i.test(message)) return onFinish('', false, true);
  if (source === 'chat') {
    const denied = /auth(?:orize|orization)?[\s:_-]*(?:deny|denied)|permission[\s:_-]*(?:is[\s:_-]*)?denied|(?:权限|授权).*(?:拒绝|未开启|未授权)/i.test(message);
    return onFinish(denied ? '未获得聊天记录读取权限，请到设置中开启后重试。' : '无法读取微信聊天文件，请稍后重试。', denied, false);
  }
  if (/privacy|隐私/i.test(message)) return onFinish('素材选择受隐私授权限制，请检查隐私授权后重试。', false, false);
  if (/(?:system|系统).*(?:permission|auth|权限)/i.test(message)) return onFinish('微信的系统相册/相机权限未开启，请在手机设置中允许后重试。', false, false);
  if (/auth(?:orize|orization)?[\s:_-]*(?:deny|denied)|permission[\s:_-]*(?:is[\s:_-]*)?denied|(?:权限|授权).*(?:拒绝|未开启|未授权)/i.test(message)) {
    return onFinish('未获得相册/相机权限，请到设置中开启后重试。', true, false);
  }
  onFinish('素材选择失败，请稍后重新选择。', false, false);
}

function pickProjectNoteUpload(native, source, current, onFiles, onFinish) {
  if (!current()) return;
  if (source === 0) {
    try {
      native.chooseMedia({
        count: 9, mediaType: ['image', 'video'], sourceType: ['album', 'camera'], sizeType: ['original'],
        success: result => { if (current()) { onFiles(projectFiles(result, source)); onFinish('', false, false); } },
        fail: error => fail(error, 'album', (...finishArguments) => { if (current()) onFinish(...finishArguments); }),
      });
    } catch (error) { fail(error, 'album', (...finishArguments) => { if (current()) onFinish(...finishArguments); }); }
    return;
  }
  try {
    native.chooseMessageFile({
      count: 9,
      type: chatTypes[source],
      extension: chatExtensions[chatTypes[source]],
      success: result => { if (current()) { onFiles(projectFiles(result, source)); onFinish(); } },
    fail: error => fail(error, 'chat', (...finishArguments) => { if (current()) onFinish(...finishArguments); }),
  });
} catch (error) { fail(error, 'chat', (...finishArguments) => { if (current()) onFinish(...finishArguments); }); }
}

module.exports = { pickProjectNoteUpload, chatExtensions, safeChatName };
