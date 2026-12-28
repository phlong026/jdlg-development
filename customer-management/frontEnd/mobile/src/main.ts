import './config.js'
import 'normalize.css/normalize.css'

if (window.VConsole) {
  new window.VConsole()
} else {
  console.error('vConsole 未加载，请检查同源静态资源')
}
setTimeout(() => {
  const panel = document.getElementById('__vconsole')
  if (panel) panel.style.display = 'none'
}, 50)
function toggleConsole() {
  const panel = document.getElementById('__vconsole')
  if (panel) panel.style.display = panel.style.display === 'none' ? 'block' : 'none'
}
document.addEventListener('touchstart', (event) => {
  if (event.touches.length === 5) toggleConsole()
})
document.addEventListener('keydown', (event) => {
  if (event.key === 'F12') toggleConsole()
})

import { createApp, defineAsyncComponent, type Component } from 'vue'
import { createPinia } from 'pinia'
import router from './router'
import App from './App.vue'
const app = createApp(App)
app.use(createPinia())
app.use(router)

import Vant, { setToastDefaultOptions, setDialogDefaultOptions } from 'vant'
import 'vant/lib/index.css'
app.use(Vant)
setDialogDefaultOptions({
  title: '系统提示',
  width: '68vw',
  //  confirmButtonColor: color
})
setToastDefaultOptions('loading', {
  message: '加载中...',
  forbidClick: true,
  loadingType: 'spinner',
  duration: 0,
})

import './styles/index.scss'
import 'tailwindcss/index.css'

// 全局方法挂载
import { type SDK, $sdk } from './utils/sdk'
declare module 'vue' {
  interface ComponentCustomProperties {
    $sdk: SDK
  }
}
Object.assign(app.config.globalProperties, { $sdk }, { sysConfig: window.sysConfig })

// SvgIcon 随入口注册，其余组件保留按需加载。
const components = import.meta.glob<{ default: Component }>([
  './components/**/*.vue',
  '!./components/SvgIcon.vue',
])
for (const [path, load] of Object.entries(components)) {
  app.component(path.slice(path.lastIndexOf('/') + 1, -4), defineAsyncComponent(load))
}

import { useDark } from '@vueuse/core'
useDark()

import 'virtual:svg-icons-register'
import SvgIcon from '@/components/SvgIcon.vue'
app.component('SvgIcon', SvgIcon)

app.mount('#app')
