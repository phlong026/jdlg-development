import assert from 'node:assert/strict'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { build, createLogger, createServer } from 'vite'

const base = '/openmobile/'
const vConsole = readFileSync('node_modules/vconsole/dist/vconsole.min.js')

test('开发模式保留同源控制台和自定义站点配置', async t => {
  const server = await createServer({
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, watch: null, open: false, ws: false },
  })
  t.after(() => server.close())
  const html = await server.transformIndexHtml('/', readFileSync('index.html', 'utf8'))
  const src = html.match(/<script src="([^"]*vconsole\.min\.js)"/)?.[1]
  assert.ok(src?.startsWith(base), html)
  assert.deepEqual(readFileSync(src.slice(base.length)), vConsole)
  const { resolveConfig } = await server.ssrLoadModule('/sys.config.ts')
  assert.equal(resolveConfig('development').BASE_API, 'http://127.0.0.1:8085')
  assert.equal(resolveConfig('production', 'https://iyque.cn').BASE_API, 'https://iyque.cn/iyque')
  assert.equal(resolveConfig('production', 'http://127.0.0.1:8085').RUN_ENV, 'development')
  const custom = resolveConfig('production', 'https://example.invalid')
  assert.equal(custom.RUN_ENV, 'diy')
  assert.equal(custom.BASE_API, undefined)
  assert.equal(custom.BASE_URL, base)
})

test('生产构建零警告，控制台原样加载，所有页面和异步组件按需分包', async t => {
  const outDir = mkdtempSync(join(process.cwd(), 'node_modules', '.test-build-'))
  t.after(() => rmSync(outDir, { recursive: true, force: true }))
  const mode = process.env.NODE_ENV
  process.env.NODE_ENV = 'production'
  t.after(() => { if (mode === undefined) delete process.env.NODE_ENV; else process.env.NODE_ENV = mode })
  const logger = createLogger()
  const { output } = await build({ customLogger: logger, build: { outDir, manifest: true } })
  assert.equal(logger.hasWarned, false)
  const manifest = JSON.parse(readFileSync(join(outDir, '.vite/manifest.json')))
  const html = readFileSync(join(outDir, 'index.html'), 'utf8')
  const src = html.match(/<script src="([^"]*vconsole\.min-[^"]+\.js)"/)?.[1]
  assert.ok(src?.startsWith(base), html)
  assert.deepEqual(readFileSync(join(outDir, src.slice(base.length))), vConsole)
  assert.ok(html.includes('<title>源雀</title>'))
  assert.equal(manifest['index.html'].isEntry, true)
  const pages = ['customerComplaint/index', 'customerComplaint/detail', 'customerComplaint/form',
    'customerSea/index', 'chat/index', 'combinedRhetoric/index', 'H5Marketing/index']
  for (const name of pages) {
    assert.equal(manifest['src/views/' + name + '.vue']?.isDynamicEntry, true, name)
  }
  for (const name of ['BaImage', 'Empty', 'PullRefreshScrollLoadList', 'TagEllipsis', 'Upload']) {
    assert.equal(manifest['src/components/' + name + '.vue']?.isDynamicEntry, true, name)
  }
  const chunks = output.filter(item => item.type === 'chunk')
  const entry = chunks.find(item => item.isEntry)
  assert.ok(Object.keys(entry.modules).some(path => path.endsWith('/src/components/SvgIcon.vue')))
  for (const name of ['custom-ai', 'imgText', 'menu', 'no-data', 'pdf', 'pic']) {
    assert.ok(entry.code.includes('icon-' + name), name)
  }
  for (const chunk of chunks) assert.ok(Buffer.byteLength(chunk.code) < 500_000, chunk.fileName)
  for (const name of ['chat', 'combinedRhetoric']) {
    const css = manifest['src/views/' + name + '/index.vue'].css.map(file => readFileSync(join(outDir, file), 'utf8')).join('')
    assert.ok(css.includes('.list') && css.includes('.info') && css.includes('.action'))
    assert.ok(!css.includes(':deep('), name)
  }
})
