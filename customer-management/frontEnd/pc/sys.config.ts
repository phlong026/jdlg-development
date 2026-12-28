// 环境变量
const envs = {
  development: {
    DOMAIN: 'http://127.0.0.1:8085',
    BASE_URL: '/tools/',
    BASE_API: 'http://127.0.0.1:8085',
  },
  test: {
    DOMAIN: 'https://show.iyque.cn',
    BASE_URL: '/tools/',
    BASE_API: 'https://show.iyque.cn/iyque',
  },
  production: {
    DOMAIN: 'https://iyque.cn',
    BASE_URL: '/tools/',
    BASE_API: 'https://iyque.cn/iyque',
  },
}

// Vite 在 Node 中读取模式，浏览器生产包以实际域名选择配置。
const runtime: object = globalThis
const isBrowser = 'document' in runtime && runtime.document
const origin = 'location' in runtime && runtime.location &&
  typeof runtime.location === 'object' && 'origin' in runtime.location
  ? runtime.location.origin
  : undefined
const entries = Object.entries(envs)
const mode = process.env.NODE_ENV === 'development' || !isBrowser
  ? process.env.VUE_APP_ENV
  : entries.find(([, config]) => config.DOMAIN === origin)?.[0]

const config: Partial<typeof envs.development> = entries.find(([name]) => name === mode)?.[1] ?? {}
export const env = { ...config, ENV: mode }

// 系统常量配置
export const common = {
  SYSTEM_NAME: '源雀', // 系统简称
  SYSTEM_SLOGAN:
    '<a href="https://www.iyque.cn?utm_source=iyquecode" target="_blank">源雀Scrm-是基于Java源码交付的企微SCRM,帮助企业构建高度自由安全的私域平台.</a> ', // 系统标语
  COPYRIGHT: 'Copyright © 2022-2025 源雀 All Rights Reserved.', // 版权信息
  LOGO: env.BASE_URL + 'static/logo.png', // 深色logo
}
