import './config.js'
import 'normalize.css/normalize.css'

import { createApp, defineAsyncComponent, type Component } from 'vue'
// configureCompat({
//   WATCH_ARRAY: false,
// })
import App from './App.vue'
import router from './router'

const app = createApp(App)
window.$app = app

import ElementPlus, { ElInput, ElSelect, ElMessage, ElMessageBox, type ElMessageBoxOptions } from 'element-plus'
import 'element-plus/theme-chalk/dark/css-vars.css'
import 'element-plus/dist/index.css'
app.use(ElementPlus, {})
Object.assign(ElInput.props.clearable, { default: true })
Object.assign(ElSelect.props, { clearable: { type: Boolean, default: true } })

import '@/styles/index.scss'
import 'tailwindcss/index.css'

// svg图标
import 'virtual:svg-icons-register'
import SvgIcon from '@/components/SvgIcon/index.vue'
app.component('SvgIcon', SvgIcon)

import * as ElementPlusIconsVue from '@element-plus/icons-vue'
for (const [key, component] of Object.entries(ElementPlusIconsVue)) {
  app.component('ElIcon' + key, component)
}

// 旧版同名 index.vue 由最后注册的 SvgIcon 覆盖，保留该别名。
// 其余目录组件按目录名注册，避免 Editor、IconSelect 相互覆盖。
app.component('index', SvgIcon)

const components = import.meta.glob<{ default: Component }>([
  './components/**/*.vue',
  '!./components/SvgIcon/index.vue',
])
for (const path in components) {
  const parts = path.slice(0, -'.vue'.length).split('/')
  const name = parts.at(-1) === 'index' ? parts.at(-2) : parts.at(-1)
  if (name) app.component(name, defineAsyncComponent(components[path]))
}

// 全局方法挂载
import { type SDK, $sdk } from './utils/sdk'
declare global {
  interface Window {
    $app: typeof app
    sysConfig: typeof import('../sys.config').env & typeof import('../sys.config').common & {
      headers: { Authorization: string }
      _packDateTime: string
      PRIVIEW_URL?: string
    }
  }
}
declare module 'vue' {
  interface ComponentCustomProperties {
    $sdk: SDK
    $store: ReturnType<typeof stores>
    msgSuccess(message?: string): void
    msgError(message?: string): void
    msgInfo(message: string): void
    sysConfig: Window['sysConfig']
    $message: typeof ElMessage
    $alert: typeof ElMessageBox.alert
    $prompt: typeof ElMessageBox.prompt
    $confirm(message?: string, title?: string | ElMessageBoxOptions, options?: ElMessageBoxOptions): ReturnType<typeof ElMessageBox.confirm>
    downloadBlob: typeof methods.downloadBlob
    $exportData: typeof methods.$exportData
    $copyText: typeof methods.$copyText
    $delConfirm: typeof methods.$delConfirm
    $goLink: typeof methods.$goLink
    $previewFile: typeof methods.$previewFile
    dateFormat: typeof methods.dateFormat
    uuid: typeof methods.uuid
  }
}
import * as methods from '@/utils/common'
Object.assign(
  app.config.globalProperties,
  methods,
  { $sdk },
  {
    // 动态配置
    sysConfig: window.sysConfig,
    // 日期时间控件快捷配置
    msgSuccess(msg = '操作成功') {
      ElMessage({
        showClose: true,
        message: msg,
        type: 'success',
      })
    },
    msgError(msg = '操作失败') {
      ElMessage({ showClose: true, message: msg, type: 'error' })
    },
    msgInfo(msg: string) {
      ElMessage.info(msg)
    },
    $confirm(message = '确认删除吗？', title?: string | ElMessageBoxOptions, options: ElMessageBoxOptions = {}) {
      const defaultConfig: ElMessageBoxOptions = {
        confirmButtonText: '确定',
        cancelButtonText: '取消',
        type: 'warning',
        title: '警告',
      }
      if (typeof title === 'string') {
        defaultConfig.title = title
        Object.assign(options, defaultConfig)
      } else {
        Object.assign(options, defaultConfig, title || {})
      }
      return ElMessageBox.confirm(message, title, options)
    },
    // $confirmDel(message = '确认删除吗？', title, options = {}) {
    //   this.$confirm(message, title, options)
    // },
  },
)

import stores, { store } from '@/stores'

app.use(store)
app.use(router)
app.config.globalProperties.$store = stores()

app.mount('#app')
