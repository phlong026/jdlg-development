import { getToken } from '@/utils/auth'
import { env, common } from '../sys.config'

let config = {
  get headers() {
    return { Authorization: 'Bearer ' + getToken() }
  },
  _packDateTime: __PACK_DATETIME__, // 打包时间
}

window.sysConfig = Object.assign(config, env, common)

// 主题回显
const [h, s, l] = localStorage.getItem('hsl')?.split(',')?.map((e) => e.trim()) || []
if (h && s && l) {
  const style = document.documentElement.style
  style.setProperty('--h', h)
  style.setProperty('--s', s)
  style.setProperty('--l', l)
}

// 阻止表单默认提交行为
document.addEventListener('submit', (event) => {
  event.preventDefault()
})

// 统一为img的src不是绝对地址的拼接接口地址
document.addEventListener(
  'error',
  function (e) {
    const target = e.target
    if (!(target instanceof HTMLImageElement)) return
    const src = target.getAttribute('src')?.trim()
    const api = window.sysConfig.BASE_API
    if (!api || !src || src.startsWith('//') || URL.canParse(src)) return
    const prefix = api + '/file/fileView/'
    if (src.startsWith(prefix)) return
    target.src = prefix + src
    e.stopPropagation()
  },
  true,
)
