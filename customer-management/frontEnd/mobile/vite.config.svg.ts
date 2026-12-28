import { readFileSync, readdirSync } from 'node:fs'
import { join, relative, sep } from 'node:path'
import { optimize } from 'svgo'
import type { Plugin, ViteDevServer } from 'vite'

// 保持旧版曲线精度，避免三次曲线变形或弧半径再次取整。
export const pathOptions = { convertToQ: false, smartArcRounding: false, removeUseless: false }

const register = 'virtual:svg-icons-register'
const names = 'virtual:svg-icons-names'

function symbol(file: string, id: string) {
  let colored = false
  return optimize(readFileSync(file, 'utf8'), {
    path: file,
    plugins: [
      { name: 'preset-default', params: { overrides: { convertPathData: pathOptions } } },
      { name: 'prefixIds', params: { prefix: id, delim: '_', prefixClassNames: false } },
      {
        name: 'to-symbol',
        fn(root) {
          const svg = root.children.find(node => node.type === 'element')
          if (svg?.type !== 'element' || svg.name !== 'svg') throw new Error('无效 SVG 根节点 ' + file)
          const attrs = svg.attributes
          if (!attrs.viewBox && attrs.width && attrs.height) {
            const size = [attrs.width, attrs.height].map(s => Number(s.replace(/px$/, '')))
            if (size.every(n => Number.isFinite(n) && n > 0)) attrs.viewBox = '0 0 ' + size.join(' ')
          }
          svg.name = 'symbol'
          attrs.id = id
          for (const key of ['width', 'height', 'xmlns', 'xmlns:xlink']) delete attrs[key]
          return {
            element: {
              enter({ attributes }) {
                // 沿用旧图标首个纯色描边跟随文字颜色的约定，保留其余多色描边和渐变。
                if (!colored && attributes.stroke && /^[a-zA-Z#0-9]+$/.test(attributes.stroke)) {
                  attributes.stroke = 'currentColor'
                  colored = true
                }
              },
            },
          }
        },
      },
    ],
  }).data
}

export function svgIcons(dir: string): Plugin {
  let dev: ViteDevServer | undefined
  return {
    name: 'mobile-svg-icons',
    resolveId(id) {
      if (id === register || id === names) return '\0' + id
    },
    configureServer(server) {
      dev = server
      server.watcher.add(dir)
    },
    watchChange(file) {
      if (!dev || !file.startsWith(dir + sep) || !file.endsWith('.svg')) return
      for (const key of [register, names]) {
        const mod = dev.moduleGraph.getModuleById('\0' + key)
        if (mod) dev.moduleGraph.invalidateModule(mod)
      }
      dev.ws.send({ type: 'full-reload' })
    },
    load(id) {
      if (id !== '\0' + register && id !== '\0' + names) return
      this.addWatchFile(dir)
      const files = new Map<string, string>()
      for (const name of readdirSync(dir, { recursive: true, encoding: 'utf8' }).filter(n => n.endsWith('.svg')).sort()) {
        const file = join(dir, name)
        const key = 'icon-' + relative(dir, file).slice(0, -4).split(sep).join('-')
        if (files.has(key)) throw new Error('重复的图标 ID ' + key)
        this.addWatchFile(file)
        files.set(key, file)
      }
      if (id === '\0' + names) return 'export default ' + JSON.stringify([...files.keys()].sort())
      const sprite = [...files].map(([key, file]) => symbol(file, key)).join('')
      return `
        function mount() {
          const id = '__svg__icons__dom__'
          const ns = 'http://www.w3.org/2000/svg'
          const svg = document.getElementById(id) || document.createElementNS(ns, 'svg')
          svg.innerHTML = ${JSON.stringify(sprite)}
          if (!svg.id) {
            svg.id = id
            svg.style.position = 'absolute'
            svg.style.width = svg.style.height = '0'
            svg.setAttribute('xmlns', ns)
            svg.setAttribute('xmlns:xlink', 'http://www.w3.org/1999/xlink')
            document.body.appendChild(svg)
          }
        }
        if (typeof document !== 'undefined') {
          if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mount, { once: true })
          else mount()
        }
        export default {}
      `
    },
  }
}
