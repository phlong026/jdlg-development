import 'vant'
import '@vueuse/core'
import { createRequire } from 'node:module'
import { createPinia, setActivePinia } from 'pinia'
import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { resolve } from 'node:path'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

// 用正式构建的环境开关加载真实路由、Pinia、Vue SFC、HTTP 拦截器，网络与外部 SDK 使用本地替身。
process.env.NODE_ENV = 'production'
const server = await createServer({
  configFile: false,
  plugins: [vue()],
  resolve: { alias: { '@': resolve('src') } },
  optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, hmr: false, ws: false, watch: null },
})
after(() => server.close())
// 先把 Vite 使用的 Sass Node 入口初始化，再安装最小化的浏览器夹具。
createRequire(import.meta.url)('sass')
setActivePinia(createPinia())
globalThis.location = { href: 'https://example.invalid/openmobile/chat#x', pathname: '/openmobile/chat' }
globalThis.window = { location, sysConfig: { BASE_API: '/test', services: { wecom: '/open', weChat: '/wx-api', ai: '/ai' } } }
globalThis.document = { title: '' }
globalThis.alert = () => {}
globalThis.sessionStorage = {
  token: 'session-value', corpId: 'corp-id', agentId: 'agent-id',
  getItem(key) { return this[key] ?? null },
  setItem(key, value) { this[key] = value },
}
const load = path => server.ssrLoadModule('/src/' + path)
const client = (await load('utils/request')).default
let calls = []
function fixture(handle) {
  calls = []
  client.defaults.adapter = async config => {
    calls.push(config)
    assert.equal(config.headers.Authorization, 'Bearer session-value')
    return { data: await handle(config), status: 200, headers: {}, config }
  }
}

test('生产只有投诉表单与 H5 营销免登录，详情和企微工具保持鉴权及按需加载', async () => {
  const routes = (await load('router/routes')).default
  assert.deepEqual(routes.filter(r => r.meta?.noAuth).map(r => r.path), ['/customerComplaintForm', '/H5Marketing'])
  assert.equal(routes[0].redirect, '/chat')
  assert.equal(routes.at(-1).redirect, '/')
  const lazy = routes.filter(item => typeof item.component === 'function')
  assert.equal(lazy.length, 7)
  for (const route of lazy) assert.ok((await route.component()).default, route.path)
})

test('路由守卫等待企微注册成功，SDK 缺失、签名请求失败及配置失败均拒绝进入', { timeout: 5000 }, async () => {
  let guard
  const use = (await load('router/permission')).default
  use({ beforeEach(fn) { guard = fn } })
  async function enter(meta) {
    const results = []
    await guard({ meta }, {}, result => results.push(result))
    assert.equal(results.length, 1)
    return results[0]
  }
  const signature = { timestamp: 123, nonceStr: 'nonce', signature: 'test-signature' }
  fixture(() => ({ code: 200, data: signature }))
  assert.equal(await enter({ noAuth: true }), undefined)
  assert.equal(await enter({ wxSDKConfigType: 'no' }), undefined)
  assert.equal(calls.length, 0)
  assert.equal(await enter({ title: '聊天素材' }), false)
  assert.equal(document.title, '聊天素材')
  assert.equal(calls[0].url, '/iYqueSys/getAgentTicket')
  assert.equal(calls[0].params.url, 'https://example.invalid/openmobile/chat')
  let options
  window.ww = { register(o) { options = o; o.onAgentConfigSuccess() } }
  assert.equal(await enter({}), undefined)
  assert.equal(options.corpId, 'corp-id')
  assert.equal(options.agentId, 'agent-id')
  assert.deepEqual(options.getAgentConfigSignature('https://example.invalid'), signature)
  for (const api of ['sendChatMessage', 'getContext', 'navigateToAddCustomer']) {
    assert.ok(options.jsApiList.includes(api))
  }
  window.ww.register = o => o.onAgentConfigFail({ errMsg: 'config:fail' })
  assert.equal(await enter({}), false)
  fixture(() => ({ code: 400, msg: 'invalid' }))
  assert.equal(await enter({}), false)
  delete window.ww
})

test('企微素材入口校验在取临时图片和发送之前完成', async () => {
  const { sendMaterial } = await load('views/chat/material')
  const delivered = []
  fixture(() => ({ code: 200, data: { mediaId: 'remote-id' } }))
  window.ww = {
    getContext: async () => ({ errMsg: 'getContext:ok', entry: 'not-allowed' }),
    sendChatMessage: async msg => { delivered.push(msg); return { errMsg: 'sendChatMessage:ok' } },
  }
  const picture = { msgtype: 'image', image: { picUrl: 'example.png' } }
  await sendMaterial(picture)
  assert.equal(calls.length, 0)
  assert.equal(delivered.length, 0)
  for (const entry of ['single_chat_tools', 'group_chat_tools', 'normal']) {
    window.ww.getContext = async () => ({ errMsg: 'getContext:ok', entry })
    await sendMaterial(picture)
  }
  assert.equal(calls.length, 3)
  assert.equal(delivered.length, 3)
  assert.deepEqual(delivered[0], { msgtype: 'image', image: { mediaid: 'remote-id' } })
  delete window.ww
})

test('分页兼容 rows/total 和 data/count，保留刷新、禁用及空页语义', async () => {
  const { data, methods } = (await load('components/PullRefreshScrollLoadList.vue')).default
  const pages = [{ rows: [1, 2], total: 3 }, { data: [3], count: 3 }, { rows: [], total: 0 }]
  const recorded = []
  const ctx = {
    ...data(), ...methods, params: { currentState: 0 }, dealQueryFun: q => { q.pageSize = 2 },
    dealDataFun: ({ total }) => recorded.push(total),
    request: async query => { assert.equal(query.currentState, 0); return pages.shift() },
  }
  await ctx.getList(1)
  assert.deepEqual(ctx.list, [1, 2])
  assert.equal(ctx.query.pageNum, 2)
  assert.equal(ctx.finished, false)
  ctx.disabled = true
  await ctx.getList()
  assert.equal(pages.length, 2)
  ctx.disabled = false
  await ctx.getList()
  assert.deepEqual(ctx.list, [1, 2, 3])
  assert.equal(ctx.finished, true)
  await ctx.getList(1)
  assert.deepEqual(ctx.list, [])
  assert.equal(ctx.query.pageNum, 1)
  assert.equal(ctx.finished, true)
  assert.deepEqual(recorded, [3, 3, 0])
})

test('真实上传组件多选逐项出站，删除同步，失败时表单不含本地预览或无效地址', async () => {
  const { methods } = (await load('components/Upload.vue')).default
  const props = { multiple: true, limit: '9', type: 'image', fileList: [{ url: '/existing' }] }
  const events = []
  const ctx = { ...methods, ...props, $props: props, $emit: (...args) => events.push(args) }
  const files = ['a.png', 'b.jpg'].map(name => new File(['file-bytes'], name))
  assert.equal(await ctx.handleBeforeUpload(files), files)
  fixture(({ data }) => ({ code: 200, msg: '/' + data.get('file').name }))
  await ctx.upload(files.map(file => ({ file })))
  assert.deepEqual(calls.map(c => [c.method, c.url]), [['post', '/file/openUpload'], ['post', '/file/openUpload']])
  assert.deepEqual(ctx.fileListWatch.map(item => item.url), ['/existing', '/a.png', '/b.jpg'])
  assert.equal(ctx.loading, false)
  ctx.fileList = [...ctx.fileListWatch]
  ctx.onDelete(ctx.fileList[1], { index: 1 })
  assert.deepEqual(ctx.fileListWatch.map(item => item.url), ['/existing', '/b.jpg'])
  assert.deepEqual(events.at(-1), ['getFileListMove', 1])
  ctx.fileList = [...ctx.fileListWatch]
  fixture(() => ({ code: 400, msg: 'fixture failure' }))
  await ctx.upload({ file: files[0] })
  assert.deepEqual(ctx.fileListWatch.map(item => item.url), ['/existing', '/b.jpg'])
  assert.equal(ctx.loading, false)
})

test('请求保留数组序列化、业务失败拒绝和 501 特例，禁止调用方覆盖登录头', async () => {
  fixture(() => ({ code: 501, data: 'special' }))
  const result = await client.get('/list', { ids: [0, 1] }, { headers: { Authorization: 'other' } })
  assert.equal(result.data, 'special')
  assert.equal(calls[0].paramsSerializer.serialize(calls[0].params), 'ids%5B%5D=0&ids%5B%5D=1')
  fixture(() => ({ code: 403, msg: 'denied' }))
  await assert.rejects(client.get('/private'), error => error.code === 403)
})

test('日期、地域和带转义的路由参数保持原有解释', async () => {
  const { getQueryValue, compareTime, dateFormat, splitName, param2Obj } = await load('utils/index')
  assert.equal(getQueryValue('code', 'https://example.invalid/?code=a%2Fb#q'), 'a/b')
  assert.deepEqual(param2Obj('https://example.invalid/?x=1&y=2'), { x: '1', y: '2' })
  assert.equal(dateFormat(new Date(2025, 0, 2, 3, 4, 5)), '2025-01-02 03:04:05')
  assert.equal(dateFormat('2025-01-02 03:04:05'), '2025-01-02 03:04:05')
  assert.deepEqual(splitName('福建省泉州市丰泽区'), ['福建省', '泉州市', '丰泽区'])
  const start = '2025-01-02 03:04'
  const end = '2025-01-02 03:05'
  for (const [minute, expected] of [[3, 'before'], [4, 'middle'], [5, 'middle'], [6, 'after']]) {
    assert.equal(compareTime(start, end, new Date(2025, 0, 2, 3, minute)), expected)
  }
})

test('Java 的上传地址和企微授权地址优先取 data，同时兼容旧响应', async () => {
  const { weComAuthorizationUrl, uploadLocation } = await load('api/common')
  const redirect = 'https://open.weixin.qq.com/connect/oauth2/authorize?appid=demo#wechat_redirect'
  for (const response of [{ data: redirect, msg: '成功' }, { msg: redirect }]) {
    fixture(() => ({ code: 200, ...response }))
    assert.equal(await weComAuthorizationUrl(), redirect)
    assert.equal(calls[0].url, '/iYqueSys/weComRedirect')
    assert.equal(calls[0].params.redirectUrl, location.href)
  }
  for (const data of ['', 'https://example.invalid/connect/oauth2/authorize', 'invalid']) {
    fixture(() => ({ code: 200, data }))
    await assert.rejects(weComAuthorizationUrl(), /授权地址/)
  }
  assert.equal(uploadLocation({ code: 200, data: 'x.png', msg: 'ok' }), 'x.png')
  assert.equal(uploadLocation({ code: 200, msg: '/old.png' }), '/old.png')
  assert.throws(() => uploadLocation({ code: 501, data: 'x.png' }), /上传/)
  assert.throws(() => uploadLocation({ code: 200, msg: ' ' }), /上传/)
})

test('组件接收服务端返回的实际 data 地址，保留每项上传原图', async () => {
  const { methods } = (await load('components/Upload.vue')).default
  const props = { multiple: true, limit: '9', type: 'image', fileList: [] }
  const ctx = { ...methods, ...props, $props: props, $emit() {} }
  fixture(() => ({ code: 200, data: 'https://example.invalid/file/demo.png', msg: '' }))
  await ctx.upload({ file: new File(['fixture'], 'demo.png') })
  assert.deepEqual(ctx.fileListWatch.map(f => f.url), ['https://example.invalid/file/demo.png'])
  assert.equal(calls[0].url, '/file/openUpload')
})

test('素材编号精确匹配，不显示别人的记录，用户校验不接受陈旧缓存', async () => {
  const { findMaterial, verifyReader } = await load('views/chat/api')
  fixture(() => ({ code: 200, data: [{ id: '105', title: '本次素材', msgtype: 'text', text: { content: '内容' } }] }))
  const item = await findMaterial('105')
  assert.equal(item.content, '内容')
  assert.equal(item.materialName, '本次素材')
  assert.equal(calls[0].url, '/material/findAll')
  assert.equal(calls[0].params.id, '105')
  await assert.rejects(findMaterial('106'), /素材/)
  await assert.rejects(findMaterial(''), /编号/)
  fixture(() => ({ code: 200, data: { openId: 'current' } }))
  await verifyReader('current')
  assert.equal(calls[0].url, '/system/user/getWxInfo')
  await assert.rejects(verifyReader('old'), /身份/)
  await assert.rejects(verifyReader(''), /身份/)
})

test('旧素材详情组件通过已鉴权的精确查询加载，不要求页面全局函数', async () => {
  const { createSSRApp } = await import('vue')
  const { renderToString } = await import('vue/server-renderer')
  const { routeLocationKey } = await import('vue-router')
  const { default: detail } = await load('views/chat/detail.vue')
  fixture(() => ({ code: 200, data: [{ id: '310', msgtype: 'image', title: '测试图片', image: { picUrl: '/310.png' } }], count: 1 }))
  let state
  const app = createSSRApp({
    setup() {
      state = detail.setup({}, { expose() {} })
      return () => null
    },
  })
  app.provide(routeLocationKey, { query: { materiaId: '310', otherModle: '1' } })
  await renderToString(app)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(calls.length, 1)
  assert.equal(calls[0].params.id, '310')
  assert.equal(state.contentObj.value.materialUrl, '/310.png')
  assert.equal(document.title, '测试图片')
  assert.equal(window.getMaterialId, undefined)
  assert.equal(window.getOpenId, undefined)
})
