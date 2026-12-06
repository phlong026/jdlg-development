'use strict';

// VideoDecoder accepts a local source. Reuse the reader's authorized file
// when available, and remove only temporary videos downloaded by this task.
async function captureVideoFirstFrame(video, current) {
  if (!video || !current() || typeof wx.createVideoDecoder !== 'function' ||
      typeof wx.createOffscreenCanvas !== 'function') return '';
  let source = video.local_path || video.url;
  let downloaded = '';
  let decoder;
  let timeout;
  let closed = false;
  try {
    if (/^https:\/\//i.test(source)) {
      downloaded = await new Promise((resolve, reject) => wx.downloadFile({
        url: source, timeout: 20000,
        success: result => result.statusCode === 200 && result.tempFilePath
          ? resolve(result.tempFilePath) : reject(new Error('视频下载失败')),
        fail: reject,
      }));
      source = downloaded;
    }
    if (!source || !current()) return '';
    decoder = wx.createVideoDecoder();
    const decode = async () => {
      await decoder.start({ source, mode: 1 });
      while (!closed && current()) {
        const frame = decoder.getFrameData();
        if (frame && frame.data) {
          const { width, height } = frame;
          if (!width || !height || frame.data.byteLength !== width * height * 4) return '';
          const canvas = wx.createOffscreenCanvas({ type: '2d', width, height });
          const ctx = canvas.getContext('2d');
          const pixels = ctx.createImageData(width, height);
          pixels.data.set(new Uint8ClampedArray(frame.data));
          ctx.putImageData(pixels, 0, 0);
          const scale = Math.min(1, 800 / Math.max(width, height));
          const destWidth = Math.max(1, Math.round(width * scale));
          const destHeight = Math.max(1, Math.round(height * scale));
          try {
            return await new Promise((resolve, reject) => wx.canvasToTempFilePath({
              canvas, fileType: 'jpg', quality: 0.85, destWidth, destHeight,
              success: result => resolve(result.tempFilePath || ''), fail: reject,
            }));
          } catch (_) {
            // Some clients can export an offscreen canvas only through toDataURL.
            if (closed || !current() || !/^[A-Za-z0-9_-]{1,128}$/.test(video.media_id || '')) return '';
            const small = wx.createOffscreenCanvas({type:'2d', width:destWidth, height:destHeight});
            small.getContext('2d').drawImage(canvas, 0, 0, destWidth, destHeight);
            const data = small.toDataURL('image/jpeg', 0.85).split(',')[1];
            if (!data) return '';
            const filePath = wx.env.USER_DATA_PATH + '/jdlg-share-frame-' + video.media_id + '.jpg';
            await new Promise((resolve, reject) => wx.getFileSystemManager().writeFile({
              filePath, data, encoding:'base64', success:resolve, fail:reject,
            }));
            return filePath;
          }
        }
        await new Promise(resolve => setTimeout(resolve, 40));
      }
      return '';
    };
    return await Promise.race([decode(), new Promise(resolve => {
      timeout = setTimeout(() => resolve(''), 6000);
    })]);
  } catch (_) {
    return '';
  } finally {
    closed = true;
    clearTimeout(timeout);
    if (decoder) {
      try { await decoder.remove(); } catch (_) { /* decoder may already be closed */ }
    }
    if (downloaded) {
      wx.getFileSystemManager().unlink({ filePath: downloaded, fail() {} });
    }
  }
}

module.exports = { captureVideoFirstFrame };
