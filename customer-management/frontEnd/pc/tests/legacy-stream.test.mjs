import 'element-plus'
import assert from 'node:assert/strict'
import { after, beforeEach, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { routerKey } from 'vue-router'
import { createServer, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'

const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const server = await createServer({
  cacheDir: 'node_modules/.vite-tests-legacy-stream',
  root, configFile: false, optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  resolve: { alias: { '@': root + 'src' } },
  plugins: [vue(), {
    name: 'offline-chat',
    load(id) {
      if (id === root + 'src/utils/request.js') return `
        export const calls = []
        export default async function request(input) { calls.push(input); return { code: 200 } }
      `
    },
  }],
})
after(() => server.close())
globalThis.window = { sysConfig: { headers: { Authorization: 'local-test' } } }
globalThis.localStorage = { getItem: () => 'unused' }
const api = await server.ssrLoadModule('/src/api/ai.js')
const { calls } = await server.ssrLoadModule('/src/utils/request.js')
const encoder = new TextEncoder()
const tick = () => new Promise(resolve => setImmediate(resolve))
beforeEach(() => { calls.length = 0 })

function stream(t, name, text) {
  const bytes = encoder.encode(text)
  const events = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url, '/api/iYqueAi/' + name)
    assert.equal(options.method, 'POST')
    assert.equal(options.headers.Authorization, 'local-test')
    assert.equal(options.headers['Content-Type'], 'application/json')
    assert.equal(JSON.parse(options.body).question, '测试')
    return new Response(new ReadableStream({
      start(c) { for (const b of bytes) c.enqueue(Uint8Array.of(b)); c.close() },
    }))
  })
  const send = () => api[name]({ question: '测试' }, s => events.push(['chunk', s]),
    e => events.push(['error', e.message]), s => events.push(['end', s]))
  return { events, send }
}

for (const name of ['chatWithMemoryStream', 'navigationChatStream']) {
  test(name + ' 尾部结束标记无空行时只能完成一次', async t => {
    const { send, events } = stream(t, name, 'data: 你好\n\ndata: [DONE]')
    assert.equal(await send(), '你好')
    assert.deepEqual(events, [['chunk', '你好'], ['end', '你好']])
  })
  test(name + ' 尾部业务异常不能触发保存', async t => {
    const { send, events } = stream(t, name, 'data: 第一段\n\ndata: {"error":"未通过"}')
    await assert.rejects(send(), /未通过/)
    assert.deepEqual(events, [['chunk', '第一段'], ['error', '未通过']])
  })
  test(name + ' 跨字节换行、多行消息和最后一帧均保留', async t => {
    const { send, events } = stream(t, name, ': keepalive\r\n\r\ndata: 甲🌲\r\ndata:  乙\r\n\r\ndata: 丙')
    assert.equal(await send(), '甲🌲\n 乙丙')
    assert.deepEqual(events, [['chunk', '甲🌲\n 乙'], ['chunk', '丙'], ['end', '甲🌲\n 乙丙']])
  })
  test(name + ' 保留普通文本、空行和非错误的对象内容', async t => {
    const { send, events } = stream(t, name, '纯文本\n\ndata: {"hint":"error"}\n\ndata: [DONE]\n\ndata: 不应处理\n\n')
    assert.equal(await send(), '纯文本{"hint":"error"}')
    assert.deepEqual(events, [['chunk', '纯文本'], ['chunk', '{"hint":"error"}'], ['end', '纯文本{"hint":"error"}']])
  })
  test(name + ' 超时必须取消请求，迟到的数据不能写入会话', async t => {
    let wake, signal, timeout
    const events = []
    const realTimer = globalThis.setTimeout
    t.mock.method(globalThis, 'setTimeout', (fn, ms, ...args) => {
      if (ms !== 120000) return realTimer(fn, ms, ...args)
      timeout = fn
      return 42
    })
    t.mock.method(globalThis, 'fetch', (url, options) => {
      signal = options.signal
      return new Promise(resolve => { wake = resolve })
    })
    const pending = api[name]({}, s => events.push(s), e => events.push(e.message), () => events.push('end'))
    await tick()
    timeout()
    await assert.rejects(pending, /响应超时/)
    wake(new Response('data: 迟到\n\n'))
    await tick()
    assert.deepEqual(events, ['响应超时，请稍后重试'])
    assert.equal(signal?.aborted, true)
  })
  for (const status of [204, 401]) {
    test(name + ' 无正文或被拒绝仅失败一次 ' + status, async t => {
      const events = []
      t.mock.method(globalThis, 'fetch', async () => new Response(null, { status }))
      const pending = api[name]({}, s => events.push(s), () => events.push('fail'), () => events.push('end'))
      await assert.rejects(pending, status === 401 ? /401/ : /响应为空/)
      assert.deepEqual(events, ['fail'])
    })
  }
}

test('收流期间切换会话时，提问和答复只写入原会话一次', async t => {
  const { default: page } = await server.ssrLoadModule('/src/components/AiChat.vue')
  let state, finish
  const app = createSSRApp({
    setup() {
      state = page.setup({}, { emit() {}, expose() {} })
      return () => null
    },
  })
  app.provide(routerKey, {})
  await renderToString(app)
  state.chats.value = ['A', 'B'].map(id => ({ id, messages: [], settings: { modelName: 'test' } }))
  state.currentChatId.value = 'A'
  state.inputMessage.value = '原问题'
  t.mock.method(globalThis, 'fetch', () => new Promise(resolve => { finish = resolve }))
  const waiting = state.sendMessage()
  await tick()
  state.currentChatId.value = 'B'
  finish(new Response('data: 回复\n\ndata: [DONE]'))
  await waiting
  await tick()
  assert.deepEqual(calls.map(c => [c.url, c.data.conversationId, c.data.type, c.data.content, c.data.deviceType]), [
    ['/ai/conversation/message/save', 'A', 'user', '原问题', 1],
    ['/ai/conversation/message/save', 'A', 'ai', '回复', 1],
  ])
  assert.deepEqual(state.chats.value[1].messages, [])
})

test('手机预览逐条使用自己的文字、图像、链接、视频和文件，不把消息对象写入 DOM', async () => {
  const { default: page } = await server.ssrLoadModule('/src/components/PhoneChatList.vue')
  const list = [
    { text: { content: '欢迎词' } }, { text: '第二条' },
    { msgtype: 'link', link: { title: '图文卡片', desc: '说明', picUrl: '/link.png' } },
    { msgtype: 'miniprogram', miniprogram: { title: '示范小程序卡片', picUrl: '/app.png' } },
    { msgtype: 'image', image: { picUrl: '/image.jpg' } },
    { msgtype: 'video', video: { videoUrl: '/video.mp4' } },
    { msgtype: 'file', file: { fileUrl: '/file.pdf' } },
    { msgtype: 'link' },
  ]
  const snapshot = JSON.stringify(list)
  const app = createSSRApp(page, { list })
  let preview
  app.mixin({ created() { if (!this.$parent) preview = this } })
  app.component('PhoneInterface', { inheritAttrs: false, setup(_, { slots }) { return () => slots.default() } })
  app.component('SvgIcon', { props: ['icon'], setup(props) { return () => '格式-' + props.icon } })
  const html = await renderToString(app)
  for (const s of ['欢迎词', '第二条', '图文卡片', '说明', '/link.png', '示范小程序卡片', '/app.png',
    '/image.jpg', '/video.mp4', '/file.pdf', '格式-pdf']) assert.equal(html.split(s).length, 2, s)
  assert.doesNotMatch(html, / let=|\[object Object\]/)
  assert.equal(Object.hasOwn(preview.$.ctx, 'data'), false)
  assert.equal(JSON.stringify(list), snapshot)
})
