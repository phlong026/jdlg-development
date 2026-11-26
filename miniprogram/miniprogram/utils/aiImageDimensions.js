"use strict";
Object.defineProperty(exports, "__esModule", { value: true });
exports.readImageDimensions = readImageDimensions;
function readImageDimensions(src) {
    return new Promise((resolve, reject) => {
        wx.getImageInfo({
            src,
            success: ({ width, height, orientation }) => {
                if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0) {
                    resolve(null);
                    return;
                }
                // getImageInfo returns the encoded width and height before EXIF rotation.
                const swapAxes = orientation === 'left' || orientation === 'right'
                    || orientation === 'left-mirrored' || orientation === 'right-mirrored';
                resolve(swapAxes ? { width: height, height: width } : { width, height });
            },
            fail: reject,
        });
    }).catch(() => null);
}
