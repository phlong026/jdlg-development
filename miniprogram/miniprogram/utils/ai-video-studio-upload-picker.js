'use strict';

const extensions = {
  image: ['jpg', 'jpeg', 'png', 'webp', 'gif', 'heic', 'heif', 'HEIC', 'HEIF'],
  video: ['mp4', 'mov'],
  audio: ['mp3', 'wav', 'm4a', 'ogg', 'flac'],
};
const imageByteLimit = 10 * (1 << 20);
const imagePixelLimit = 40000000;
const compressedPixelTarget = 39000000;

function nativeResult(call, options) {
  return new Promise(resolve => {
    try { call({ ...options, success: resolve, fail: () => resolve(null) }); }
    catch (_) { resolve(null); }
  });
}

async function imageFacts(native, path, fallbackSize) {
  const info = typeof native.getImageInfo === 'function'
    ? await nativeResult(native.getImageInfo.bind(native), { src: path }) : null;
  let size = Number(fallbackSize || 0);
  if (!size && typeof native.getFileInfo === 'function') {
    const file = await nativeResult(native.getFileInfo.bind(native), { filePath: path });
    size = Number(file?.size || 0);
  }
  return { width: Number(info?.width || 0), height: Number(info?.height || 0), size };
}

async function prepareImage(native, file, current) {
  const path = file.tempFilePath || file.path;
  const facts = await imageFacts(native, path, file.size);
  if (!current()) return null;
  const pixels = facts.width * facts.height;
  const tooManyPixels = pixels > imagePixelLimit;
  const tooManyBytes = facts.size > imageByteLimit;
  if (!tooManyPixels && !tooManyBytes) return file;
  if (typeof native.compressImage !== 'function') throw new Error('图片最大支持 4000 万像素且 10 MB，请选择较小图片或更新微信后重试');
  const bounds = {};
  if (tooManyPixels) {
    const scale = Math.sqrt(compressedPixelTarget / pixels);
    if (facts.width >= facts.height) bounds.compressedWidth = Math.max(1, Math.floor(facts.width * scale));
    else bounds.compressedHeight = Math.max(1, Math.floor(facts.height * scale));
  }
  const compressed = await nativeResult(native.compressImage.bind(native), { src: path, quality: 82, ...bounds });
  if (!current()) return null;
  const compressedPath = String(compressed?.tempFilePath || '');
  if (!compressedPath) throw new Error('图片压缩失败，请选择不超过 4000 万像素且 10 MB 的图片');
  const checked = await imageFacts(native, compressedPath, compressed?.size);
  if (!current()) return null;
  const checkedPixels = checked.width * checked.height;
  const unverifiableBytes = tooManyBytes && !checked.size;
  const unverifiablePixels = tooManyPixels && !(checked.width > 0 && checked.height > 0);
  if (checkedPixels > imagePixelLimit || checked.size > imageByteLimit || unverifiableBytes || unverifiablePixels) {
    throw new Error('压缩后图片仍超过 4000 万像素或 10 MB，请选择较小图片');
  }
  return { ...file, tempFilePath: compressedPath, path: compressedPath, size: checked.size || file.size };
}

function pickStudioUpload(native, type, current, onFile, onFinish) {
  function fail(error, source) {
    const reason = String(error?.errMsg || error?.message || '');
    if (/cancel/i.test(reason)) { onFinish(); return; }
    onFinish(type === 'image'
      ? '无法打开相册，请检查相册权限后重试'
      : String(source).startsWith('chat')
      ? '无法读取微信聊天素材，请检查权限后重试'
      : '无法打开相册或相机，请检查相册、相机权限，或从微信文件选择');
  }

  function choose(source) {
    if (!current()) return;
    const options = {
      count: 1,
      async success(result) {
        if (!current()) return;
        const file = result.tempFiles?.[0] || (result.tempFilePaths?.[0] ? { tempFilePath: result.tempFilePaths[0] } : null);
        if (!(file?.tempFilePath || file?.path)) { onFinish('未读取到素材文件，请重新选择'); return; }
        if (type !== 'image' && Number(file.size) > 50 * (1 << 20)) { onFinish('素材不能超过 50 MB'); return; }
        try {
          const prepared = type === 'image' ? await prepareImage(native, file, current) : file;
          if (!prepared || !current()) return;
          onFile(prepared);
          onFinish();
        } catch (error) {
          if (current()) onFinish(error?.message || '图片处理失败，请重新选择');
        }
      },
      fail: error => fail(error, source),
    };
    try {
      if (source === 'chat-file') {
        native.chooseMessageFile({ ...options, type: 'file', extension: extensions[type] });
      } else if (type === 'image' && typeof native.chooseMedia !== 'function' && typeof native.chooseImage === 'function') {
        native.chooseImage({ ...options, sourceType: ['album'], sizeType: ['compressed'] });
      } else {
        native.chooseMedia({ ...options, mediaType: [type], sourceType: type === 'image' ? ['album'] : ['album', 'camera'],
          ...(type === 'image' ? { sizeType: ['compressed'] } : { maxDuration: 15 }) });
      }
    } catch (error) { fail(error, source); }
  }

  if (type === 'image') {
    if (typeof native.chooseMedia === 'function' || typeof native.chooseImage === 'function') choose('album');
    else onFinish('当前微信版本无法打开相册，请更新微信后重试');
    return;
  }
  if (type === 'audio' || typeof native.chooseMedia !== 'function') { choose('chat-file'); return; }
  if (typeof native.showActionSheet !== 'function' || typeof native.chooseMessageFile !== 'function') { choose('album'); return; }
  try {
    native.showActionSheet({
      itemList: ['从相册或相机选择', '从微信文件选择'],
      success: result => choose(result.tapIndex > 0 ? 'chat-file' : 'album'),
      fail: error => fail(error, 'album'),
    });
  } catch (error) { fail(error, 'album'); }
}

module.exports = { pickStudioUpload, extensions };
