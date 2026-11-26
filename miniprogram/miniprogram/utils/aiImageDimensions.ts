export type ImageDimensions = {
  width: number
  height: number
}

export function readImageDimensions(src: string): Promise<ImageDimensions | null> {
  return new Promise<ImageDimensions | null>((resolve, reject) => {
    wx.getImageInfo({
      src,
      success: ({ width, height, orientation }) => {
        if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0) {
          resolve(null)
          return
        }
        // getImageInfo returns the encoded width and height before EXIF rotation.
        const swapAxes = orientation === 'left' || orientation === 'right'
          || orientation === 'left-mirrored' || orientation === 'right-mirrored'
        resolve(swapAxes ? { width: height, height: width } : { width, height })
      },
      fail: reject,
    })
  }).catch(() => null)
}
