import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import progress from 'nprogress'

test('图片缺少 src、非图片错误或回退失败时不抛错、不重复请求', async t => {
  const root = fileURLToPath(new URL('../', import.meta.url))
  const listeners = {}
  const style = {}
  class Image {
    constructor(src) { this.src = src }
    getAttribute(name) { return this[name] }
  }
  const server = await createServer({
    root, cacheDir: 'node_modules/.vite-tests-config', configFile: false, server: { middlewareMode: true, watch: null, hmr: false, ws: false },
    resolve: { alias: { '@': root + 'src' } }, optimizeDeps: { noDiscovery: true },
    define: { __PACK_DATETIME__: JSON.stringify('test') },
  })
  t.after(() => server.close())
  Object.assign(globalThis, {
    window: {}, HTMLImageElement: Image, localStorage: { getItem: () => '24, 40%, 50%' },
    document: {
      addEventListener(type, listener) { listeners[type] = listener },
      documentElement: { style: { setProperty(k, v) { style[k] = v } } },
      getElementById: () => null, cookie: '',
    },
  })
  t.after(() => { for (const key of ['window','document','localStorage','HTMLImageElement']) delete globalThis[key] })
  await server.ssrLoadModule('/src/config.js')
  window.sysConfig.BASE_API = '/api'
  const stopPropagation = t.mock.fn()
  for (const target of [null, {}, new Image(), new Image(''), new Image('https://example.org/a'), new Image('//example.org/x'), new Image('data:image/gif,foo'), new Image('blob:x')]) {
    listeners.error({ target, stopPropagation })
  }
  assert.equal(stopPropagation.mock.callCount(), 0)
  const target = new Image('note/http-name.png')
  listeners.error({ target, stopPropagation })
  listeners.error({ target, stopPropagation })
  assert.equal(target.src, '/api/file/fileView/note/http-name.png')
  assert.equal(stopPropagation.mock.callCount(), 1)
  assert.deepEqual(style, { '--h': '24', '--s': '40%', '--l': '50%' })
  const preventDefault = t.mock.fn()
  listeners.submit({ preventDefault })
  assert.equal(preventDefault.mock.callCount(), 1)
  const { default: install } = await server.ssrLoadModule('/src/router/permission.js')
  t.mock.method(progress, 'start', () => {})
  t.mock.method(progress, 'done', () => {})
  let enter, leave
  install({ beforeEach(cb) { enter = cb }, afterEach(cb) { leave = cb } })
  const next = t.mock.fn()
  const to = { path: '/orders', fullPath: '/orders?id=42&x=a', meta: {} }
  enter(to, {}, next)
  assert.equal(next.mock.calls[0].arguments[0], '/login?redirect=%2Forders%3Fid%3D42%26x%3Da')
  document.cookie = 'Admin-Token=test'
  enter(to, {}, next)
  assert.deepEqual(next.mock.calls[1].arguments, [])
  enter({ path: '/login', meta: {} }, {}, next)
  assert.deepEqual(next.mock.calls[2].arguments, [{ path: '/' }])
  leave()
  assert.equal(progress.done.mock.callCount(), 1)
})
