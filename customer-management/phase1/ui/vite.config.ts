import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  server: { port: 5178, proxy: { '/api': 'http://localhost:8087', '/iycallback': 'http://localhost:8087' } },
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          // 组件与业务一起打包，Vue 运行时及通用依赖独立缓存。
          if (id.endsWith('.css') || id.includes('/node_modules/element-plus/')) return
          if (id.includes('/node_modules/')) return 'vendor'
        },
      },
    },
  },
})
