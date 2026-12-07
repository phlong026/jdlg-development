'use strict';

const chatExtensions = {
  image: ['jpg', 'jpeg', 'png', 'webp', 'gif'],
  video: ['mp4'],
  file: ['pdf', 'docx', 'pptx'],
};

const chatTypes = { 2: 'image', 3: 'video', 4: 'file' };

function utf8Length(value) {
  let bytes = 0;
  for (let index = 0; index < value.length;) {
    const code = value.codePointAt(index);
    bytes += code < 128 ? 1 : code < 2048 ? 2 : code < 65536 ? 3 : 4;
    index += code > 65535 ? 2 : 1;
  }
  return bytes;
}

function utf8Prefix(value, maxBytes) {
  let output = '';
  let bytes = 0;
  for (let index = 0; index < value.length;) {
    const code = value.codePointAt(index);
    const width = code > 65535 ? 2 : 1;
    const nextBytes = code < 128 ? 1 : code < 2048 ? 2 : code < 65536 ? 3 : 4;
    if (bytes + nextBytes > maxBytes) break;
    output += value.slice(index, index + width);
    bytes += nextBytes;
    index += width;
  }
  return output;
}

function safeChatName(value) {
  const name = String(value || '').replace(/\\/g, '/');
  const basename = name.slice(name.lastIndexOf('/') + 1).replace(/[\u0000-\u001f\u007f]/g, '').replace(/^[.\s]+/, '').trim();
  const extension = basename.match(/\.([A-Za-z0-9]+)$/);
  if (!extension || utf8Length(extension[0]) >= 200) return utf8Prefix(basename, 200);
  return utf8Prefix(basename.slice(0, -extension[0].length), 200 - utf8Length(extension[0])) + extension[0];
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

// mediaTypes 限定相册选择器可选的类型（例如图文笔记只给选图片）；不传时图片和视频都可选。
// count 限定一次能选几个（例如视频封面只能选一张）；不传时最多 9 个。
function pickProjectNoteUpload(native, source, current, onFiles, onFinish, mediaTypes, count) {
  if (!current()) return;
  if (source === 0) {
    try {
      native.chooseMedia({
        count: count || 9, mediaType: mediaTypes || ['image', 'video'], sourceType: ['album', 'camera'], sizeType: ['original'],
        success: result => { if (current()) { onFiles(projectFiles(result, source)); onFinish('', false, false); } },
        fail: error => fail(error, 'album', (...finishArguments) => { if (current()) onFinish(...finishArguments); }),
      });
    } catch (error) { fail(error, 'album', (...finishArguments) => { if (current()) onFinish(...finishArguments); }); }
    return;
  }
  try {
    native.chooseMessageFile({
      count: count || 9,
      type: chatTypes[source],
      extension: chatExtensions[chatTypes[source]],
      success: result => { if (current()) { onFiles(projectFiles(result, source)); onFinish(); } },
    fail: error => fail(error, 'chat', (...finishArguments) => { if (current()) onFinish(...finishArguments); }),
  });
} catch (error) { fail(error, 'chat', (...finishArguments) => { if (current()) onFinish(...finishArguments); }); }
}

module.exports = { pickProjectNoteUpload, chatExtensions, safeChatName };
