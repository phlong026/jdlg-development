import { fileURLToPath, URL } from 'node:url'
import path from 'path'

import { defineConfig, type Plugin, type UserConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import vueJsx from '@vitejs/plugin-vue-jsx'
import vueDevTools from 'vite-plugin-vue-devtools'

import tailwindcss from '@tailwindcss/vite'
import { svgIcons } from './vite.config.svg'
import { resolveConfig } from './sys.config'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'

import AutoImport from 'unplugin-auto-import/vite' // 自动导入ref等api
import vitePluginCompression from 'vite-plugin-compression'
import rollupPluginVisualizer from 'rollup-plugin-visualizer'
import { ViteImageOptimizer } from 'vite-plugin-image-optimizer'

// 使用官方独立版的原始字节。调试控制台依赖命令求值，不能被 Rollup 改写作用域。
// 入口脚本执行前加载，本地开发和构建产物均从本项目同源提供。
function vConsoleScript(base: string, building: boolean): Plugin {
  let src = 'node_modules/vconsole/dist/vconsole.min.js'
  let asset: string
  return {
    name: 'vconsole-standalone',
    buildStart() {
      if (!building) return
      asset = this.emitFile({
        type: 'asset',
        name: 'vconsole.min.js',
        source: readFileSync(createRequire(import.meta.url).resolve('vconsole')),
      })
    },
    generateBundle() {
      src = this.getFileName(asset)
    },
    transformIndexHtml() {
      return [{ tag: 'script', attrs: { src: base + src }, injectTo: 'head' }]
    },
  }
}

export default defineConfig(({ mode, command }): UserConfig => {
  const config = resolveConfig(mode)
  process.env.VITE_APP_TITLE = config.SYSTEM_NAME

  return {
    define: {
      __PACK_DATETIME__: JSON.stringify(new Date().toLocaleString()),
    },

    base: config.BASE_URL || '/',

    plugins: [
      vue(),
      vueJsx(),
      vueDevTools(),
      tailwindcss(),
      svgIcons(path.resolve(process.cwd(), 'src/assets/icons/svg')),
      vConsoleScript(config.BASE_URL, command === 'build'),
      ViteImageOptimizer({
        png: {
          // https://sharp.pixelplumbing.com/api-output#png
          quality: 100,
        },
        jpeg: {
          quality: 100,
        },
        jpg: {
          quality: 100,
        },
      }),
      AutoImport({
        imports: [
          'vue',
          'vue-router',
          // {
          //   vuex: ['useStore'],
          // },
        ],
        // // 可以选择auto-import.d.ts生成的位置
        // dts: 'src/auto-import.d.ts',
        // resolvers: [ElementPlusResolver()],
      }),
      vitePluginCompression({
        // disable: false, // 是否禁用压缩，默认为 false
        threshold: 10000, // 启用压缩的文件大小限制，单位是字节，默认为 0, 对大于 10kb 的文件进行压缩
        // filter：过滤器，对哪些类型的文件进行压缩，默认为 ‘/.(js|mjs|json|css|html)$/i’
        // verbose: true：是否在控制台输出压缩结果，默认为 true
        // deleteOriginFile：压缩后是否删除原文件，默认为 false
        // algorithm：采用的压缩算法，默认是 gzip
        // ext：生成的压缩包后缀
      }),
      Boolean(process.env.npm_config_report) &&
        rollupPluginVisualizer({
          emitFile: false, //使用 emitFile 生成文件。 属性为 true，打包后的分析文件会出现在打包好的文件包下；设置为 false ，则会出现在项目根目录下
          filename: 'report.html', //生成分析网页文件名
          open: false, //在默认用户代理中打开生成的文件
          gzipSize: true, //从源代码中收集 gzip 大小并将其显示在图表中
          // brotliSize: true, //从源代码中收集 brotli 大小并将其显示在图表中
        }),
    ],
    resolve: {
      alias: {
        '@': fileURLToPath(new URL('./src', import.meta.url)),
      },
      extensions: ['.mjs', '.js', '.ts', '.jsx', '.tsx', '.json'],
    },

    server: {
      port: { development: 1026, test: 1028 }[mode],
      host: true,
      open: true,
      proxy: {
        // https://cn.vitejs.dev/config/#server-proxy
        '/api': {
          target: config.BASE_API,
          changeOrigin: true,
          rewrite: (p) => p.replace(/^\/api/, ''),
        },
      },
    },

    build: {
      // outDir: 'dist',
      // minify: 'terser',
      reportCompressedSize: false, // 启用/禁用 gzip 压缩大小报告
      // modulePreload: false, // { polyfill: false }
      // modulePreload: { polyfill: false },
      terserOptions: {
        compress: {
          //生产环境时移除console
          // drop_console: true,
          drop_debugger: true,
        },
      },
      rollupOptions: {
        output: {
          assetFileNames: 'assets/[ext]/[name]-[hash][extname]',
          chunkFileNames: 'assets/js/[name]-[hash].js',
          manualChunks: (id) => {
            if (id.includes('/node_modules/vant/')) return 'vant'
            if (id.includes('/node_modules/')) return 'vendor'
          },
        },
      },
    },
  }
})
