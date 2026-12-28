export type UploadKind = 'image' | 'video' | 'file'

const allowed = {
  image: ['png', 'jpg', 'jpeg'],
  video: ['mp4'],
  file: ['doc', 'docx', 'pdf', 'ppt', 'pptx', 'pps', 'pptsx'],
}
const sizes = { image: 2, video: 100, file: 50 }
const labels = { image: 'png/jpg', video: 'mp4', file: 'word/pdf/ppt' }

export function getFileType(name: string): UploadKind {
  const suffix = name.slice(name.lastIndexOf('.') + 1).toLowerCase()
  if (suffix === 'mp4') return 'video'
  if (['xls', 'xlsx', ...allowed.file].includes(suffix)) return 'file'
  return 'image'
}

interface Options {
  type: UploadKind
  limit?: number | string
  multiple?: boolean
  format?: string[]
  maxSize?: number
}

// Vant 多选一次传回一组文件。必须在第一笔请求发出前验证整组，不能截断后静默丢弃超限文件。
export function validateFiles(files: File[], options: Options, existing: number) {
  const { type, limit, multiple, maxSize, format } = options
  if (!multiple && files.length > 1) throw new Error('最多上传1张')
  if (multiple && limit && existing + files.length > Number(limit)) throw new Error('最多上传' + limit + '张')
  const formats = format?.length ? format : allowed[type]
  if (!formats) throw new Error('文件类型错误')
  for (const file of files) {
    const name = file.name.toLowerCase()
    if (formats[0] !== '*' && !formats.some(ext => name.endsWith('.' + ext.toLowerCase()))) {
      const tip = format?.length ? format.join('，') : labels[type]
      throw new Error('文件格式错误，仅支持 ' + tip + ' 格式!')
    }
    const max = maxSize || sizes[getFileType(name)]
    if (!(file.size / 1024 / 1024 < max)) throw new Error('上传文件大小不能超过 ' + max + 'MB!')
  }
}

export async function checkImageSize(file: File, [width, height]: number[]) {
  if (getFileType(file.name) !== 'image') return
  const url = URL.createObjectURL(file)
  try {
    const image = new Image()
    image.src = url
    await image.decode()
    if (image.naturalWidth > width) throw new Error('图片宽度超过' + width + '像素，请重新选择')
    if (image.naturalHeight > height) throw new Error('图片高度超过' + height + '像素，请重新选择')
  } finally {
    URL.revokeObjectURL(url)
  }
}
