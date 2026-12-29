"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.prefetchTemplateShareSource = prefetchTemplateShareSource;
exports.prepareShareCardImage = prepareShareCardImage;
exports.prepareTimelineShareImage = prepareTimelineShareImage;
exports.prefetchShareCardImage = prefetchShareCardImage;
exports.contentShareFallbackImage = contentShareFallbackImage;
exports.prepareContentShareImage = prepareContentShareImage;
exports.prepareShareTitleImage = prepareShareTitleImage;
const asset_1 = require("./asset");
const SHARE_SOURCE_TIMEOUT_MS = 8000;
const SHARE_CARD_WIDTH = 1000;
const SHARE_CARD_HEIGHT = 800;
const SHARE_BACKGROUND_SAMPLE_WIDTH = 12;
const SHARE_BACKGROUND_COLOR = '#b8afa2';
const SHARE_BACKGROUND_OPACITY = 0.65;
const shareImagePromiseCache = {};
const shareImageResultCache = {};
function buildShareImageCacheKey(sourceUrl) {
    let hash = 2166136261;
    for (let index = 0; index < sourceUrl.length; index += 1) {
        hash ^= sourceUrl.charCodeAt(index);
        hash = Math.imul(hash, 16777619);
    }
    return (hash >>> 0).toString(16);
}
function normalizeShareSourceUrl(sourceUrl) {
    return (0, asset_1.normalizeCosUrl)(String(sourceUrl || '').trim());
}
function ensureDirectory(dirPath) {
    return new Promise((resolve, reject) => {
        const fs = wx.getFileSystemManager();
        fs.mkdir({
            dirPath,
            recursive: true,
            success: () => resolve(),
            fail: (error) => {
                const errorMessage = String(error?.errMsg || '');
                if (errorMessage.includes('file already exists')) {
                    resolve();
                    return;
                }
                reject(error);
            },
        });
    });
}
function getImageInfo(src, source) {
    if (source?.info)
        return source.info;
    const pending = new Promise((resolve, reject) => {
        let settled = false;
        let timer;
        const finish = () => {
            if (settled)
                return false;
            settled = true;
            if (timer !== undefined)
                clearTimeout(timer);
            return true;
        };
        const fail = (error) => {
            if (finish())
                reject(error);
        };
        wx.getImageInfo({
            src,
            success: info => {
                if (!finish())
                    return;
                // A native tap can follow the callback before the cover promises resume.
                try {
                    source?.onReady?.(info.path);
                    resolve(info);
                }
                catch (error) {
                    reject(error);
                }
            },
            fail,
        });
        // A missing native callback must not pin both cover promises for this URL.
        if (!settled)
            timer = setTimeout(() => fail(new Error('分享原图读取超时')), SHARE_SOURCE_TIMEOUT_MS);
    });
    if (source) {
        source.info = pending;
        void pending.catch(() => {
            if (source.info === pending)
                source.info = undefined;
        });
    }
    return pending;
}
// Read the selected original while the swipe settles. Canvas work remains debounced.
function prefetchTemplateShareSource(source) {
    if (typeof wx.createOffscreenCanvas !== 'function' || source.url !== normalizeShareSourceUrl(source.url))
        return;
    const keys = [`cover:${SHARE_CARD_HEIGHT}:${source.url}`, `contain-soft:${SHARE_CARD_WIDTH}:${source.url}`];
    if (keys.every(key => shareImageResultCache[key] || shareImagePromiseCache[key]))
        return;
    void getImageInfo(source.url, source).catch(error => {
        console.warn('[share-image] 原图预读失败', error instanceof Error ? error.name : typeof error);
    });
}
function loadCanvasImage(canvas, src) {
    return new Promise((resolve, reject) => {
        const image = canvas.createImage();
        image.onload = () => resolve(image);
        image.onerror = reject;
        image.src = src;
    });
}
function canvasToDataURL(canvas) {
    return String(canvas.toDataURL('image/jpeg', 0.92) || '').trim();
}
function writeBase64Image(cacheKey, dataUrl) {
    return new Promise(async (resolve, reject) => {
        try {
            const fs = wx.getFileSystemManager();
            const cleanDataUrl = String(dataUrl || '').trim();
            if (!cleanDataUrl) {
                resolve('');
                return;
            }
            const base64Payload = cleanDataUrl.includes(',') ? cleanDataUrl.split(',')[1] : cleanDataUrl;
            const dirPath = `${wx.env.USER_DATA_PATH}/share-images`;
            const filePath = `${dirPath}/${cacheKey}.jpg`;
            await ensureDirectory(dirPath);
            const base64ToArrayBuffer = wx.base64ToArrayBuffer;
            if (typeof base64ToArrayBuffer !== 'function') {
                resolve('');
                return;
            }
            fs.writeFile({
                filePath,
                data: base64ToArrayBuffer(base64Payload),
                success: () => resolve(filePath),
                fail: reject,
            });
        }
        catch (error) {
            reject(error);
        }
    });
}
function computeContainSize(srcWidth, srcHeight, maxWidth, maxHeight) {
    if (srcWidth <= 0 || srcHeight <= 0 || maxWidth <= 0 || maxHeight <= 0) {
        return {
            width: maxWidth,
            height: maxHeight,
        };
    }
    const scale = Math.min(maxWidth / srcWidth, maxHeight / srcHeight);
    return {
        width: Math.max(1, Math.round(srcWidth * scale)),
        height: Math.max(1, Math.round(srcHeight * scale)),
    };
}
function computeCoverRect(srcWidth, srcHeight, dstWidth, dstHeight) {
    if (srcWidth <= 0 || srcHeight <= 0 || dstWidth <= 0 || dstHeight <= 0) {
        return {
            x: 0,
            y: 0,
            width: dstWidth,
            height: dstHeight,
        };
    }
    const scale = Math.max(dstWidth / srcWidth, dstHeight / srcHeight);
    const width = Math.max(1, Math.round(srcWidth * scale));
    const height = Math.max(1, Math.round(srcHeight * scale));
    return {
        x: Math.round((dstWidth - width) / 2),
        y: Math.round((dstHeight - height) / 2),
        width,
        height,
    };
}
function drawSoftBackground(ctx, image, sourceWidth, sourceHeight, height) {
    const width = SHARE_BACKGROUND_SAMPLE_WIDTH;
    const sampleHeight = Math.round(width * height / SHARE_CARD_WIDTH);
    try {
        const sampleCanvas = wx.createOffscreenCanvas({ type: '2d', width, height: sampleHeight });
        const sample = sampleCanvas.getContext('2d');
        if (!sample)
            return;
        // Upscaling a tiny sample softens the colors without relying on Canvas filters.
        const rect = computeCoverRect(sourceWidth, sourceHeight, width, sampleHeight);
        sample.drawImage(image, rect.x, rect.y, rect.width, rect.height);
        ctx.imageSmoothingEnabled = true;
        ctx.globalAlpha = SHARE_BACKGROUND_OPACITY;
        ctx.drawImage(sampleCanvas, 0, 0, SHARE_CARD_WIDTH, height);
    }
    catch (error) {
        // Keep the complete foreground over the neutral base on restricted runtimes.
        console.warn('[share-image] 分享图背景生成失败', error instanceof Error ? error.name : typeof error);
    }
    finally {
        ctx.globalAlpha = 1;
    }
}
async function createShareCardImage(sourceUrl, height, fit, source) {
    if (typeof wx.createOffscreenCanvas === 'undefined') {
        return '';
    }
    const shared = source?.url === sourceUrl ? source : undefined;
    const input = getImageInfo(sourceUrl, shared);
    const imageInfo = await input;
    const sourcePath = String(imageInfo.path || sourceUrl).trim();
    if (!sourcePath) {
        return '';
    }
    const createOffscreenCanvas = wx.createOffscreenCanvas;
    const canvas = createOffscreenCanvas({
        type: '2d',
        width: SHARE_CARD_WIDTH,
        height: height,
    });
    const ctx = canvas?.getContext('2d');
    if (!canvas || !ctx) {
        return '';
    }
    const image = await loadCanvasImage(canvas, sourcePath).catch(error => {
        // A temporary file can disappear between getImageInfo and canvas decoding.
        if (shared?.info === input) {
            shared.info = undefined;
            shared.onInvalid?.();
        }
        throw error;
    });
    const sourceWidth = Number(imageInfo.width || image.width || 0);
    const sourceHeight = Number(imageInfo.height || image.height || 0);
    // JPEG has no alpha channel; supply an opaque base for transparent images.
    ctx.fillStyle = fit === 'contain-soft' ? SHARE_BACKGROUND_COLOR : '#ffffff';
    ctx.fillRect(0, 0, SHARE_CARD_WIDTH, height);
    if (fit !== 'cover') {
        const size = computeContainSize(sourceWidth, sourceHeight, SHARE_CARD_WIDTH, height);
        if (fit === 'contain-soft' && (size.width !== SHARE_CARD_WIDTH || size.height !== height)) {
            drawSoftBackground(ctx, image, sourceWidth, sourceHeight, height);
        }
        ctx.drawImage(image, Math.round((SHARE_CARD_WIDTH - size.width) / 2), Math.round((height - size.height) / 2), size.width, size.height);
    }
    else {
        // Native share cards have a fixed ratio; crop the edges instead of adding a frame.
        const rect = computeCoverRect(sourceWidth, sourceHeight, SHARE_CARD_WIDTH, height);
        ctx.drawImage(image, rect.x, rect.y, rect.width, rect.height);
    }
    const dataUrl = await canvasToDataURL(canvas);
    const cacheKey = buildShareImageCacheKey(`${fit}:${height}:${sourceUrl}`);
    return writeBase64Image(cacheKey, dataUrl);
}
async function prepareImage(sourceUrl, height, fit = 'cover', source) {
    const cleanUrl = normalizeShareSourceUrl(sourceUrl);
    const key = `${fit}:${height}:${cleanUrl}`;
    if (!cleanUrl) {
        return '';
    }
    if (shareImageResultCache[key]) {
        return shareImageResultCache[key];
    }
    if (!shareImagePromiseCache[key]) {
        shareImagePromiseCache[key] = createShareCardImage(cleanUrl, height, fit, source)
            .then((result) => {
            const cleanResult = String(result || '').trim();
            if (cleanResult) {
                shareImageResultCache[key] = cleanResult;
            }
            return cleanResult;
        })
            .catch((error) => {
            console.warn('[share-image] 生成分享图失败', error instanceof Error ? error.name : typeof error);
            return '';
        })
            .finally(() => {
            delete shareImagePromiseCache[key];
        });
    }
    return shareImagePromiseCache[key];
}
function prepareShareCardImage(sourceUrl, fit = 'cover', source) {
    return prepareImage(sourceUrl, SHARE_CARD_HEIGHT, fit, source);
}
function prepareTimelineShareImage(sourceUrl, fit = 'cover', source) {
    return prepareImage(sourceUrl, SHARE_CARD_WIDTH, fit, source);
}
function prefetchShareCardImage(sourceUrl) {
    void prepareShareCardImage(sourceUrl);
}
function contentShareFallbackImage(timeline = false) {
    return (0, asset_1.resolveAssetPath)(timeline ? '/assets/share/home-timeline-v2.jpg' : '/assets/share/home-chat.jpg');
}
async function prepareContentShareImage(sources, timeline = false) {
    const height = timeline ? SHARE_CARD_WIDTH : SHARE_CARD_HEIGHT;
    const candidates = [...new Set(sources.map(normalizeShareSourceUrl).filter(Boolean))];
    for (const source of candidates) {
        const image = await prepareImage(source, height);
        if (image)
            return image;
    }
    return '';
}
async function prepareShareTitleImage(title, timeline = false) {
    if (typeof wx.createOffscreenCanvas !== 'function')
        return '';
    const text = Array.from(title.trim());
    if (!text.length)
        return '';
    const height = timeline ? SHARE_CARD_WIDTH : SHARE_CARD_HEIGHT;
    const createOffscreenCanvas = wx.createOffscreenCanvas;
    const canvas = createOffscreenCanvas({ type: '2d', width: SHARE_CARD_WIDTH, height });
    const context = canvas?.getContext('2d');
    if (!context)
        return '';
    context.fillStyle = '#f7f3eb';
    context.fillRect(0, 0, SHARE_CARD_WIDTH, height);
    context.fillStyle = '#947047';
    context.fillRect(82, height * 0.28, 76, 8);
    context.fillStyle = '#352a20';
    context.font = 'bold 54px sans-serif';
    context.textBaseline = 'top';
    const maxWidth = SHARE_CARD_WIDTH - 164;
    const lines = [''];
    for (const character of text) {
        const last = lines.length - 1;
        const line = lines[last] + character;
        // Reserve room for the ellipsis on the final line.
        if (context.measureText(last === 2 ? line + '…' : line).width <= maxWidth) {
            lines[last] = line;
        }
        else if (lines.length === 3) {
            lines[last] += '…';
            break;
        }
        else {
            lines.push(character);
        }
    }
    lines.forEach((line, index) => context.fillText(line, 82, height * 0.38 + index * 82));
    return writeBase64Image(buildShareImageCacheKey(`title-v1:${height}:${title}`), canvasToDataURL(canvas));
}
