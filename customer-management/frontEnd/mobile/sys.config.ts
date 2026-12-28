/**
 * 环境变量
 */
const envs = {
  development: {
    DOMAIN: 'http://127.0.0.1:8085', // 站点域名，会根据此处域名判断应用环境
    BASE_URL: '/openmobile/', // 路由基础路径
    BASE_API: 'http://127.0.0.1:8085', // 接口基础路径
  },
  production: {
    DOMAIN: 'https://iyque.cn',
    BASE_URL: '/openmobile/',
    BASE_API: 'https://iyque.cn/iyque',
  },
}

// 构建和开发服务器按打包环境选配置。浏览器访问自定义域名时由站点注入 BASE_API。
export function resolveConfig(packMode: string, origin?: string) {
  const pack = packMode === 'development' ? 'development' : 'production'
  const mode = !origin ? pack
    : origin === envs.development.DOMAIN ? 'development'
    : origin === envs.production.DOMAIN ? 'production'
    : 'diy'
  return {
    ...(mode === 'diy' ? {} : envs[mode]),
    SYSTEM_NAME: '源雀',
    BASE_URL: envs[pack].BASE_URL,
    RUN_ENV: mode,
  }
}
