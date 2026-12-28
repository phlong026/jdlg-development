/**
 * 通用js方法封装处理，挂载到 vueApp.config.globalProperties
 */

/**
 * @typedef {import('vue').ComponentCustomProperties & { $router: import('vue-router').Router }} Client
 * @typedef {{ dictValue: string | number, dictLabel: string }} DictionaryEntry
 * @typedef {'excel' | 'zip' | 'image'} FileKind
 * @typedef {Record<string, unknown>} TreeNode
 */

/** @param {Date | string | number} dateString */
export function dateFormat(dateString, fmt = 'YYYY-MM-DD HH:mm:ss') {
  if (!dateString) {
    return
  }
  const date = typeof dateString === 'string' ? new Date(dateString.replace(/-/g, '/')) : new Date(dateString)
  /** @type {Record<string, string | number>} */
  const o = {
    'M+': date.getMonth() + 1, //月份
    'D+': date.getDate(), //日
    'H+': date.getHours(), //小时
    'm+': date.getMinutes(), //分
    's+': date.getSeconds(), //秒
    'q+': Math.floor((date.getMonth() + 3) / 3), //季度
    'S+': date.getMilliseconds(), //毫秒
    'w+': '星期' + '日一二三四五六'.charAt(date.getDay()), //星期
  }

  if (/(y+)/i.test(fmt)) {
    fmt = fmt.replace(RegExp.$1, (date.getFullYear() + '').substr(4 - RegExp.$1.length))
  }

  for (var k in o) {
    if (new RegExp('(' + k + ')').test(fmt)) {
      fmt = fmt.replace(RegExp.$1, RegExp.$1.length == 1 || String(o[k]).length > 1 ? String(o[k]) : '0' + o[k])
    }
  }

  return fmt
}
/**
 * 生成指定长度的随机字符串
 * @param {number} length 字符串长度
 * @param {string} before 前缀
 * @param {string} after 后缀
 * @returns {string}
 */
export function uuid(length, before = '', after = '') {
  const chars = '0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz'
  const charsLen = chars.length
  let uuid = []
  for (let i = 0; i < length; i++) {
    uuid[i] = chars.charAt(0 | (Math.random() * charsLen))
  }
  return before + uuid.join('') + after
}

// 表单重置
/**
 * @this {{ $refs: Record<string, { resetFields(): void } | undefined> }}
 * @param {string} refName
 */
export function resetForm(refName) {
  this.$refs[refName]?.resetFields()
}

/**
 * @template {object} T
 * @param {T} params
 * @param {readonly (string | number | Date)[] | '' | null} [dateRange]
 */
export function addDateRange(params, dateRange) {
  const range = dateRange && dateRange.length === 2 ? dateRange : ['', '']
  return Object.assign(params, { beginTime: range[0], endTime: range[1] })
}

/** @param {DictionaryEntry[] | Record<string, DictionaryEntry>} datas @param {string | number} value */
export function selectDictLabel(datas, value) {
  return Object.values(datas).find(item => String(item.dictValue) === String(value))?.dictLabel ?? ''
}

/** @param {DictionaryEntry[] | Record<string, DictionaryEntry>} datas @param {string} value */
export function selectDictLabels(datas, value, separator = ',') {
  const labels = []
  const entries = Object.values(datas)
  for (const part of value.split(separator)) {
    for (const item of entries) if (String(item.dictValue) === part) labels.push(item.dictLabel)
  }
  return labels.join(separator)
}

/**
 * 下载bolb文件
 * @this {Client | void}
 * @param {Blob | string} blob
 * @param {string} downloadName
 * @param {FileKind} [type]
 * @param {() => void} [callback]
 */
export function downloadBlob(blob, downloadName, type, callback) {
  if (!blob || !downloadName) {
    this?.msgError?.('文件或文件名不存在，请联系系统管理员')
    throw '文件或文件名不存在，请联系系统管理员'
  }
  if (blob instanceof Blob) {
    const typeDict = {
      excel: { app: 'application/vnd.ms-excel', ext: '.xlsx' },
      zip: { app: 'application/zip', ext: '.zip' },
      image: { app: 'application/image', ext: '.png' },
    }
    type && (blob = new Blob([blob], { type: typeDict[type].app || type }))
    let url = window.URL.createObjectURL(blob)
    const a = document.createElement('a') // 创建a标签
    a.href = url
    const ext = type ? typeDict[type].ext : ''
    a.download = dateFormat(new Date(), 'YYMMDD-HHmmss-') + downloadName + (downloadName.toLowerCase().endsWith(ext) ? '' : ext) // 下载文件名，不能包含英文 : 冒号
    a.click()
    a.remove()
    URL.revokeObjectURL(url) // 释放内存
    callback && callback()
    this?.msgSuccess?.('正在下载，请稍后至浏览器下载栏查看')
  } else if (/^(http|data:image)/.test(blob)) {
    let image = new Image()
    image.setAttribute('crossOrigin', 'anonymous')
    image.src = blob
    image.onload = () => {
      let canvas = document.createElement('canvas')
      canvas.width = image.width
      canvas.height = image.height
      let ctx = canvas.getContext('2d')
      if (!ctx) {
        this?.msgError?.('无法创建下载图片')
        return
      }
      ctx.drawImage(image, 0, 0, image.width, image.height)
      canvas.toBlob((blob) => {
        if (!blob) {
          this?.msgError?.('图片转换失败')
          return
        }
        downloadBlob.call(this, blob, downloadName, type, callback)
      })
    }
  } else {
    this?.msgError?.('blob：文件类型错误')
    throw 'blob：文件类型错误'
  }
}

// 字符串格式化(%s )
/**
 * @param {string} str
 * @param {...unknown} args
 */
export function sprintf(str, ...args) {
  let flag = true, i = 0
  str = str.replace(/%s/g, function () {
    var arg = args[i++]
    if (typeof arg === 'undefined') {
      flag = false
      return ''
    }
    return String(arg)
  })
  return flag ? str : ''
}

// 转换字符串，undefined,null等转化为""
/** @template T @param {T} str */
export function praseStrEmpty(str) {
  if (!str || str == 'undefined' || str == 'null') {
    return ''
  }
  return str
}

/**
 * @param {TreeNode[]} data
 * @param {string} [id]
 * @param {string} [parentId]
 * @param {string} [children]
 */
export function handleTree(data, id = 'id', parentId = 'parentId', children = 'children') {
  if (!Array.isArray(data)) return []
  id ||= 'id'
  parentId ||= 'parentId'
  children ||= 'children'
  /** @type {TreeNode[]} */
  const rows = JSON.parse(JSON.stringify(data))
  /** @type {Map<string, TreeNode>} */
  const byId = new Map()
  for (const row of rows) {
    delete row[children]
    byId.set(String(row[id]), row)
  }
  const roots = []
  for (const row of rows) {
    const parent = byId.get(String(row[parentId]))
    if (!parent) roots.push(row)
    else {
      const items = parent[children]
      if (Array.isArray(items)) items.push(row)
      else Object.defineProperty(parent, children, { value: [row], enumerable: true, configurable: true, writable: true })
    }
  }
  return roots
}

/**
 * @param {TreeNode[] | TreeNode} tree
 * @param {string} [children]
 * @param {(item: TreeNode, result: TreeNode[], level: number) => void} [callback]
 */
export function treeToArray(tree = [], children = 'children', callback) {
  const roots = Array.isArray(tree) ? tree : [tree]
  const result = roots.slice()
  /** @param {TreeNode} node @param {number} level */
  function visit(node, level) {
    callback?.(node, result, level)
    const next = node[children]
    if (Array.isArray(next)) {
      result.push(...next)
      next.forEach(item => visit(item, level + 1))
    }
  }
  roots.forEach(item => visit(item, 0))
  return result
}

/**
 * dataURL转化为File对象
 * @param {string} dataURL 本地数据 base64
 */
export function dataURLtoFile(dataURL) {
  const arr = dataURL.split(',')
  const mime = arr[0].match(/:(.*?);/)?.[1]
  if (mime === undefined || arr.length < 2) throw new TypeError('无效的文件数据')
  const bstr = atob(arr[1])
  let n = bstr.length
  const u8arr = new Uint8Array(n)
  while (n) {
    u8arr[n - 1] = bstr.charCodeAt(n - 1)
    n -= 1 // to make eslint happy
  }
  return new File([u8arr], '', { type: mime })
}

// FormData 格式转化
/**
 * @param {Record<string, unknown>} val
 */
export function toFormData(val) {
  const form = new FormData()
  /** @param {unknown} value @param {string} key */
  function append(value, key) {
    if (value == null || typeof value === 'function') return
    if (value instanceof Blob) form.append(key, value)
    else if (typeof value !== 'object' || 'uid' in value) form.append(key, String(value))
    else if (Array.isArray(value)) {
      value.forEach((item, i) => append(item, key + '[' + i + ']'))
    } else {
      for (const [name, child] of Object.entries(value)) append(child, key + '.' + name)
    }
  }
  for (const [name, value] of Object.entries(val)) append(value, name)
  return form
}

/** @param {string} file */
export function filType(file) {
  const type = file.split('.').pop() || ''
  if (type === 'pdf') {
    return 'pdf'
  } else if (['doc', 'docx'].includes(type)) {
    return 'word'
  } else if (['ppt', 'pptx', 'pps', 'pptsx'].includes(type)) {
    return 'ppt'
  } else {
    return ''
  }
}

/**
 * 通用删除
 * @this {Client}
 * @param {() => Promise<unknown>} remove
 * @param {() => void} [callback]
 */
export function $delConfirm(remove, callback) {
  this.$confirm('是否确认删除?', '警告', {
    confirmButtonText: '确定',
    cancelButtonText: '取消',
    type: 'warning',
  })
    .then(() => {
      return remove()
    })
    .then(() => {
      callback && callback()
      // this.getList && this.getList()
      this.msgSuccess()
    })
    .catch((error) => {
      console.error(error)
    })
}

// 复制文字
// import ClipboardJS from 'clipboard'
/** @this {Client} @param {string} txt */
export function $copyText(txt) {
  if (!txt) {
    this?.msgError?.('内容为空，请联系系统管理员')
    return
  }
  if (navigator.clipboard) {
    navigator.clipboard
      .writeText(txt)
      .then(() => this.msgSuccess('复制成功'))
      .catch(() => this.msgError('复制失败'))
  } else {
    try {
      const input = document.createElement('input')
      input.style.cssText = 'opacity: 0;'
      input.type = 'text'
      input.value = txt // 修改文本框的内容
      document.body.appendChild(input)
      input.select() // 选中文本
      document.execCommand('copy') // 执行浏览器复制命令
      this?.msgSuccess?.('复制成功')
      input.remove()
    } catch (error) {
      this?.msgError?.('复制失败')
    }
  }

  // 复杂情况下发现了莫名的bug，弃用 -- 2023.12.07 xinla
  // let clipboard = new ClipboardJS(event.currentTarget.localName, {
  //   target: function (trigger) {
  //     return trigger
  //   },
  //   text: function (trigger) {
  //     return txt
  //   },
  // })
  // setTimeout(() => {
  //   clipboard.destroy()
  // }, 0)
}

let exportNumber = 0

/**
 * 通用导出
 * @this {Client}
 * @param {() => Promise<Blob>} requestExport
 * @param {string} [exportFileName]
 * @param {FileKind} [type]
 * @param {() => void} [callback]
 */
export function $exportData(requestExport, exportFileName = '导出.xlsx', type, callback) {
  let button = ''
  return this.$confirm('是否确认导出吗?', '提示', {
    confirmButtonText: '确定',
    cancelButtonText: '取消',
    type: 'warning',
  })
    .then(() => {
      button = 'exportData-' + ++exportNumber
      const cancel = this.$alert('正在导出，请稍等...', '提示', {
        confirmButtonText: '取消导出',
        confirmButtonClass: button,
        showClose: false,
      }).then(() => { button = ''; return null })
      return Promise.race([requestExport(), cancel])
    })
    .then((file) => {
      if (!file) return
      downloadBlob(file, exportFileName, type, () => {
        this.msgSuccess('导出成功，请至浏览器下载栏中查看')
        callback?.()
      })
    })
    .catch((error) => {
      if (error !== 'cancel' && error !== 'close') this.msgError('导出失败，请稍后重试')
    })
    .finally(() => {
      if (button) document.querySelector('.el-message-box__btns .' + button)?.closest('button')?.click()
    })
}

/** @param {string} url */
export function $previewFile(url) {
  if (!url) return

  return window.sysConfig.PRIVIEW_URL ? window.sysConfig.PRIVIEW_URL + encodeURIComponent(base64Encode(url)) : url

  /** @param {string} url */
  function base64Encode(url) {
    return btoa(
      encodeURIComponent(url).replace(/%([0-9A-F]{2})/g, function toSolidBytes(match, p1) {
        return String.fromCharCode(parseInt(p1, 16))
      }),
    )
  }
}

/** @this {Client} @param {string} path */
export function $goLink(path) {
  if (path?.includes?.('/redirect')) {
    // /redirect 路径内部打开
    this.$router.push({ path: path.replace('/redirect', '') })
  } else {
    this.$router.push(path)
  }
}

/**
 * 通用js方法封装处理，挂载到 vueApp.config.globalProperties
 */
