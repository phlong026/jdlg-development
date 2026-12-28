import { resolveConfig } from '../sys.config'
const config = resolveConfig(import.meta.env.MODE, import.meta.env.DEV ? undefined : window.location.origin)
const BASE_URL = import.meta.env.BASE_URL

// 系统常量
window.sysConfig = {
  ...config,
  ...(window.sysConfig || {}),

  BASE_URL,
  RUN_ENV: config.RUN_ENV,
  TOKEN:
    'REPLACE_WITH_LOCAL_ACCESS_TOKEN',

  services: {
    wecom: '/open',
    weChat: '/wx-api',
    ai: '/ai',
  },

  // 以下仅用于系统信息展示，不作为项目变量使用，请勿在代码中使用
  _packDateTime: __PACK_DATETIME__, // 打包时间
  _mode: import.meta.env.MODE, // 前端打包模式
}
if (import.meta.env.DEV && window.sysConfig.TOKEN) {
  sessionStorage.token = window.sysConfig.TOKEN
}
// 统一为img的src不是绝对地址的拼接接口地址
document.addEventListener(
  'error',
  function (e) {
    const target = e.target
    if (!(target instanceof HTMLImageElement)) return
    const src = target.getAttribute('src')
    if (src && !src.includes('http')) {
      target.src = window.sysConfig.BASE_API + '/file/fileView/' + src
      e.stopPropagation()
    }
  },
  true,
)
