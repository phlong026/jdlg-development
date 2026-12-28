import { test, after } from 'node:test'
import assert from 'node:assert/strict'
import { mkdtempSync, mkdirSync, rmSync, writeFileSync, unlinkSync, readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { build, createServer } from 'vite'
import { runInNewContext } from 'node:vm'
import { optimize } from 'svgo'

const temp = mkdtempSync(join(tmpdir(), 'pc-icons-'))
const root = resolve('src/assets/icons/svg')
const opts = {
  configFile: false, cacheDir: join(temp, 'cache'), optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false, ws: false },
}
const tools = await createServer(opts)
after(async () => { await tools.close(); rmSync(temp, { recursive: true, force: true }) })
const factory = async dir => (await tools.ssrLoadModule('/vite.config.svg.ts')).svgIcons(dir)
const register = 'virtual:svg-icons-register'
const names = 'virtual:svg-icons-names'

async function bundle(dir) {
  const entry = join(temp, 'entry.js')
  writeFileSync(entry, "import '" + register + "';import ids from '" + names + "';window.ids = ids")
  const { output } = await build({
    ...opts, plugins: [await factory(dir)], logLevel: 'silent',
    build: { write: false, rollupOptions: { input: entry, output: { format: 'iife' } } },
  })
  return output[0].code
}

function mount(code) {
  const nodes = []
  let ready
  const document = {
    readyState: 'loading',
    getElementById: id => nodes.find(n => n.id === id),
    createElementNS: (ns, tag) => ({ ns, tag, style: {}, setAttribute(k, v) { this[k] = v } }),
    addEventListener(type, cb) { assert.equal(type, 'DOMContentLoaded'); ready = cb },
    body: { appendChild(node) { nodes.push(node) } },
  }
  const window = {}
  runInNewContext(code, { window, document })
  assert.equal(nodes.length, 0)
  ready()
  document.readyState = 'complete'
  runInNewContext(code, { window, document })
  assert.equal(nodes.length, 1)
  const [node] = nodes
  assert.equal(node.id, '__svg__icons__dom__')
  assert.equal(node.ns, 'http://www.w3.org/2000/svg')
  assert.equal(node['xmlns:xlink'], 'http://www.w3.org/1999/xlink')
  assert.equal(node.style.width, '0')
  return { html: node.innerHTML, ids: [...window.ids] }
}

test('生产包保留旧版所有图标、名称、视口、内嵌图和内部引用', async () => {
  const { html, ids } = mount(await bundle(root))
  const old = 'code config content conversation customer customerService excel eye-open eye gitee imgText marketing password pdf ppt system toker user word'.split(' ')
  for (const name of old) assert.ok(ids.includes('icon-' + name), name)
  assert.deepEqual(ids, readdirSync(root, {recursive: true}).filter(n => n.endsWith('.svg')).map(
    n => 'icon-' + n.slice(0,-4).split('/').join('-')).sort())
  assert.equal((html.match(/<symbol\b/g) || []).length, ids.length)
  assert.match(html, /viewBox="0 0 128 64"/)
  assert.match(html, /viewBox="0 0 130 130"/)
  assert.ok((html.match(/data:image\//g) || []).length >= 3)
  const used = Array.from(html.matchAll(/\bid="([^"]+)"/g), m => m[1])
  assert.equal(new Set(used).size, used.length)
  for (const id of ids) assert.ok(used.includes(id))
  for (const [, id] of html.matchAll(/(?:href="#|url\(#)([^")]+)/g)) assert.ok(used.includes(id), id)
})

test('开发枚举与生产包一致，嵌套目录的渐变隔离，首笔描边随文字色变化', async t => {
  const dir = join(temp, 'nested')
  mkdirSync(join(dir,'a','b'), { recursive: true })
  const svg = '<svg width="15.5px" height="10"><defs><linearGradient id="g"><stop stop-color="red"/></linearGradient></defs><path stroke="#abc" fill="url(#g)" d="M1 1h4v5z"/></svg>'
  writeFileSync(join(dir,'one.svg'), svg)
  writeFileSync(join(dir,'a/b/one.svg'), svg)
  const { html, ids } = mount(await bundle(dir))
  assert.deepEqual(ids, ['icon-a-b-one', 'icon-one'])
  assert.equal(html.match(/stroke="currentColor"/g)?.length, 2)
  assert.equal(html.match(/viewBox="0 0 15.5 10"/g)?.length, 2)
  for (const id of ids) assert.ok(html.includes('url(#' + id + '_'))
  const plugin = await factory(dir)
  const server = await createServer({ ...opts, cacheDir: join(temp, 'dev'), plugins: [plugin] })
  t.after(() => server.close())
  const list = async () => [...(await server.ssrLoadModule(names)).default]
  assert.deepEqual(await list(), ids)
  await server.ssrLoadModule(register)
  const send = t.mock.method(server.ws, 'send', () => {})
  const file = join(dir, 'two.svg')
  writeFileSync(file, svg)
  await server.pluginContainer.watchChange(file, { event: 'create' })
  assert.deepEqual(await list(), [...ids, 'icon-two'])
  writeFileSync(file, svg.replace('15.5','12.5'))
  await server.pluginContainer.watchChange(file, { event: 'update' })
  assert.ok((await server.transformRequest(register)).code.includes('12.5'))
  unlinkSync(file)
  await server.pluginContainer.watchChange(file, { event: 'delete' })
  assert.deepEqual(await list(), ids)
  assert.ok(send.mock.calls.filter(c => c.arguments[0]?.type === 'full-reload').length >= 3)
  writeFileSync(join(dir,'a-b-one.svg'), svg)
  await assert.rejects(bundle(dir), /icon-a-b-one/)
  unlinkSync(join(dir,'a-b-one.svg'))
  writeFileSync(file, '<svg><path></svg>')
  await assert.rejects(bundle(dir), /two.svg/)
})

test('SVGO 能解析按层级、同级、属性和类选择的样式，迁移后颜色保留', () => {
  const result = optimize('<svg><style>g > path.paint[data-x="a"] + path{fill:red}</style><g><path class="paint" data-x="a" d="M0 0h2v2Z"/><path d="M1 1h3v3Z"/></g></svg>')
  assert.match(result.data, /fill[:=]"?(red|#f00)/)
  assert.doesNotMatch(result.data, /<style/)
})
