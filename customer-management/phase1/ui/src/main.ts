import {createApp} from 'vue'
import workspaceComponents from './element'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import App from './App.vue'
import './style.css'
createApp(App).use(workspaceComponents,{locale:zhCn}).mount('#app')
