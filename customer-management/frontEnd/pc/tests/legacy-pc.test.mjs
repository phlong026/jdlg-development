import assert from 'node:assert/strict'
import { after, beforeEach, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { createSSRApp, ref } from 'vue'
import { routeLocationKey, routerKey } from 'vue-router'
import { renderToString } from 'vue/server-renderer'
import { createServer, normalizePath } from 'vite'
import { ElMessage, ElMessageBox, ElNotification } from 'element-plus'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'

const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const server = await createServer({
  cacheDir: 'node_modules/.vite-tests-legacy-pc',
  root,
  configFile: false,
  optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  resolve: {
    alias: { '@': root + 'src' },
    extensions: ['.mjs', '.js', '.ts', '.jsx', '.tsx', '.json', '.vue'],
  },
  plugins: [
    vue(),
    AutoImport({ imports: ['vue', 'vue-router'], dts: false }),
    {
      name: 'pc-offline',
      load(id) {
        if (id === root + 'src/stores/index.js') return 'export const logouts = []; export default () => ({ loading: false, LogOut() { logouts.push(true) } })'
        if (id === root + 'src/utils/request.js') return `
          export const calls = []
          export const responses = []
          async function send(url, payload) {
            calls.push([url, payload])
            return responses.shift() ?? { code: 200, data: [], count: 0 }
          }
          export default Object.assign(send, { get: send, post: send, del: send, delt: send })
        `
      },
    },
  ],
})
after(() => server.close())
const { logouts } = await server.ssrLoadModule('/src/stores/index.js')
const { calls, responses } = await server.ssrLoadModule('/src/utils/request.js')
globalThis.location = { href: '/marketing/customer' }
globalThis.window = globalThis
const { $sdk } = await server.ssrLoadModule('/src/utils/sdk.ts')
beforeEach(t => {
  calls.length = responses.length = logouts.length = 0
  t.mock.method($sdk, 'msgSuccess', () => {})
  t.mock.method($sdk, 'msgError', () => {})
})

// Execute the real compiled setup under Vue's SSR context, without mounting a DOM.
async function setup(view) {
  const { default: page } = await server.ssrLoadModule('/src/views/' + view + '.vue')
  let state
  const app = createSSRApp({
    setup() {
      state = page.setup({}, { emit() {}, expose() {} })
      return () => null
    },
  })
  app.provide(routeLocationKey, { query: { id: '1' } })
  app.provide(routerKey, { back() {} })
  await renderToString(app)
  return state
}

test('投诉通知人未返回时可以打开设置并展示未设置', async () => {
  const page = await setup('complaintManage/list')
  assert.equal(page.selectedEmployeeName.value, '未设置')
})

test('未选客户标签时给出警告且不发请求', async t => {
  const page = await setup('customer/index')
  const warning = t.mock.method($sdk, 'msgWarning', () => {})
  await page.submitTags()
  assert.equal(warning.mock.calls[0].arguments[0], '请选择标签')
  assert.deepEqual(calls, [])
})

test('群发附件校验失败不保存，保留表单并解除提交锁', async () => {
  const page = await setup('massMarketing/list')
  const dialog = {
    form: ref({ annexLists: [{ msgtype: 'image', image: {} }] }),
    visible: ref(true), loading: ref(true),
  }
  page.rctRef.value = { getList() {} }
  page.addAttachmentRef.value = { contentFormRef: [{ submit: async () => false }] }
  await page.submit(dialog)
  assert.deepEqual(calls, [])
  assert.equal(dialog.visible.value, true)
  assert.equal(dialog.loading.value, false)
})

test('朋友圈附件校验失败不能进入保存回调', async () => {
  const page = await setup('friendCircle/aev')
  const save = []
  Object.assign(page.info.value, {
    name: '朋友圈', content: '正文', annexLists: [{ msgtype: 'image', image: {} }],
  })
  page.contentForm.value = [{ submit: async () => false }]
  await page.submit(() => save.push(true), { validate: async () => true })
  assert.deepEqual(save, [])
})

test('客户同步接口失败不提前报成功，也不刷新列表', async t => {
  const page = await setup('customer/index')
  const refresh = t.mock.fn()
  page.rctRef.value = { getList: refresh }
  responses.push({ code: 301, msg: '请检查授权' })
  await page.syncCustomers()
  assert.equal($sdk.msgSuccess.mock.callCount(), 0)
  assert.equal(refresh.mock.callCount(), 0)
  const success = page.syncCustomers()
  assert.equal($sdk.msgSuccess.mock.callCount(), 0)
  await success
  assert.equal($sdk.msgSuccess.mock.callCount(), 1)
  assert.equal(refresh.mock.callCount(), 1)
})

test('组合话术编辑第一个素材不重复追加，校验失败保留编辑框', async () => {
  const page = await setup('contentCenter/combinedRhetoric/aev')
  page.talkList.value = [{ msgtype: 'text', title: '原稿' }]
  const dialog = {
    form: ref({ msgtype: 'text', title: '修改后', _index: 0 }),
    visible: ref(true), loading: ref(true),
  }
  page.dialogRef.value = { $refs: { form: { validate: async () => false } } }
  await page.confirmMaterial(dialog)
  assert.equal(page.talkList.value[0].title, '原稿')
  assert.equal(dialog.visible.value, true)
  assert.equal(dialog.loading.value, false)
  page.dialogRef.value.$refs.form.validate = async () => true
  await page.confirmMaterial(dialog)
  assert.equal(page.talkList.value.length, 1)
  assert.equal(page.talkList.value[0].title, '修改后')
  assert.equal(dialog.visible.value, false)
})

test('组合话术批量选择不能越过九个素材上限，也不截断选择', async () => {
  const page = await setup('contentCenter/combinedRhetoric/aev')
  page.talkList.value = Array.from({ length: 8 }, () => ({ msgtype: 'image' }))
  const selection = {
    selected: [{ msgtype: 'text' }, { msgtype: 'link' }],
    visible: ref(true), loading: ref(true),
  }
  page.selectMaterials(selection)
  assert.equal(page.talkList.value.length, 8)
  assert.equal(selection.visible.value, true)
  assert.equal(selection.loading.value, false)
  selection.selected.pop()
  page.selectMaterials(selection)
  assert.equal(page.talkList.value.length, 9)
  assert.equal(selection.visible.value, false)
})

test('群发保留附件顺序和原字段，校验成功只提交一次', async t => {
  const page = await setup('massMarketing/list')
  const dialog = {
    form: ref({ groupMsgName: '活动', annexLists: [
      { msgtype: 'image', image: { title: '保留字段' } }, { msgtype: 'image', image: {} },
    ] }),
    visible: ref(true), loading: ref(true),
  }
  const refresh = t.mock.fn()
  page.rctRef.value = { getList: refresh }
  page.addAttachmentRef.value = { contentFormRef: [
    { submit: async () => ({ picUrl: 'A' }) }, { submit: async () => ({ picUrl: 'B' }) },
  ] }
  await page.submit(dialog)
  assert.deepEqual(calls, [['/groupMsg/buildGroupMsg', {
    groupMsgName: '活动', chatType: 'single', periodAnnexLists: [],
    annexLists: [
      { msgtype: 'image', image: { title: '保留字段', picUrl: 'A' } },
      { msgtype: 'image', image: { picUrl: 'B' } },
    ],
  }]])
  assert.equal(dialog.visible.value, false)
  assert.equal(dialog.loading.value, false)
  assert.equal(refresh.mock.callCount(), 1)
  assert.equal(dialog.form.value.annexLists[0].image.picUrl, undefined)
})

test('群发附件尚未挂载或真实校验抛错不能发送，表单仍可修正', async () => {
  const page = await setup('massMarketing/list')
  const dialog = {
    form: ref({ annexLists: [{ msgtype: 'link', link: {} }] }),
    visible: ref(true), loading: ref(true),
  }
  await page.submit(dialog)
  assert.equal(dialog.loading.value, false)
  dialog.loading.value = true
  page.addAttachmentRef.value = { contentFormRef: [{ submit: async () => { throw new Error('链接不合法') } }] }
  await assert.rejects(page.submit(dialog), /链接不合法/)
  assert.equal(dialog.loading.value, false)
  assert.equal(dialog.visible.value, true)
  assert.deepEqual(calls, [])
})

test('已添加的 H5 控件切回底图页，仍须校验链接、标题和引导文案', async t => {
  const page = await setup('H5Marketing/aev')
  const submit = t.mock.fn()
  const control = { formRef: { validate: async () => true } }
  page.info.value = { type: 1, controlType: 1, backgroundUrl: '底图' }
  for (const field of ['controlUrl', 'title', 'titleSub', 'guideTip']) {
    await page.submit(submit, control)
    assert.equal(submit.mock.callCount(), 0)
    page.info.value[field] = field
  }
  await page.submit(submit, control)
  assert.equal(submit.mock.callCount(), 1)
})

test('投诉处理人使用对话框正在编辑的选择，未填必选项不得发送', async () => {
  const page = await setup('complaintManage/list')
  const dialog = { form: ref({ users: [] }), visible: ref(true), loading: ref(true) }
  await page.saveNotification(dialog)
  assert.deepEqual(calls, [])
  assert.equal(dialog.visible.value, true)
  assert.equal(dialog.loading.value, false)
  dialog.form.value.users.push({ userId: 'A', name: '甲' })
  await page.saveNotification(dialog)
  assert.deepEqual(calls, [['/iYqueComplaint/setIYQueComplaintTip', [{ userId: 'A' }]]])
  assert.equal(page.selectedEmployeeName.value, '甲')
  assert.equal(dialog.visible.value, false)
})

test('有效客户标签仅传本客户的授权人，接口成功后关闭弹窗', async () => {
  const page = await setup('customer/index')
  page.customerTags.value = [{ id: 'a', name: '甲' }, { id: 'b', name: '乙' }]
  await page.handleTagCustomer({ externalUserid: '客户甲', userId: '员工甲', tagIds: ' a,missing, b ' })
  assert.deepEqual(page.selectedTags.value, ['a', 'b'])
  await page.submitTags()
  assert.deepEqual(calls, [['/customerInfo/tagCustomers', {
    externalUserid: '客户甲', userId: '员工甲', tagIds: ['a', 'b'],
  }]])
  assert.equal(page.tagDialogVisible.value, false)
})

test('真实请求封装保留 GET 和两种删除查询参数，并区分已解包结果与二进制', async () => {
  globalThis.sysConfig = { BASE_API: '/offline' }
  const { default: client } = await server.ssrLoadModule('/src/utils/request.js?real')
  const requests = []
  const binary = new Blob(['sample'])
  client.defaults.adapter = async config => {
    requests.push([config.method, config.url, config.params, config.timeout])
    const data = config.responseType === 'blob' ? binary : { code: 200, data: ['甲'], count: '1' }
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
  assert.deepEqual(await client.get('/page', { page: 2 }), { code: 200, data: ['甲'], count: '1' })
  await client.del('/row', { id: 3 })
  await client.delt('/batch', { ids: '4,5' })
  assert.equal(await client.get('/export', {}, { responseType: 'blob' }), binary)
  assert.deepEqual(requests, [
    ['get', '/page', { page: 2 }, 100000],
    ['delete', '/row', { id: 3 }, 100000],
    ['delete', '/batch', { ids: '4,5' }, 100000],
    ['get', '/export', {}, 100000],
  ])
})

async function savingDialog(adapter) {
  globalThis.sysConfig = { BASE_API: '/offline' }
  const { default: client } = await server.ssrLoadModule('/src/utils/request.js?save')
  client.defaults.adapter = adapter
  const dialog = await setup('../components/base/BaDialog')
  dialog.action({ title: '尚未保存' })
  return { dialog, client }
}

for (const code of [401, 301, 500, 0]) {
  test('业务码 ' + code + ' 保留原始响应，拒绝保存并保留编辑内容', async t => {
    const confirm = t.mock.method(ElMessageBox, 'confirm', async () => 'confirm')
    const notification = t.mock.method(ElNotification, 'error', () => {})
    const saved = t.mock.fn()
    const data = { code, msg: '操作失败', data: null }
    const { dialog, client } = await savingDialog(async config => ({ data, status: 200, config, headers: {} }))
    await assert.rejects(dialog.confirm(form => client.post('/save', form), saved), error => {
      assert.equal(error.message, data.msg)
      assert.equal(error.response.data, data)
      assert.equal(error.response.status, 200)
      return true
    })
    assert.equal(saved.mock.callCount(), 0)
    assert.equal($sdk.msgSuccess.mock.callCount(), 0)
    assert.equal(dialog.visible.value, true)
    assert.equal(dialog.loading.value, false)
    assert.equal(dialog.form.value.title, '尚未保存')
    assert.equal(confirm.mock.callCount(), code === 401 ? 1 : 0)
    assert.equal(logouts.length, code === 401 ? 1 : 0)
    assert.equal($sdk.msgError.mock.callCount(), code === 301 ? 1 : 0)
    assert.equal(notification.mock.callCount(), code === 401 || code === 301 ? 0 : 1)
  })
}

test('取消重新登录不会退出，也不能把未保存的数据当成成功', async t => {
  t.mock.method(ElMessageBox, 'confirm', async () => { throw 'cancel' })
  const { dialog, client } = await savingDialog(async config => ({ data: { code: 401 }, status: 200, config }))
  await assert.rejects(dialog.confirm(() => client.post('/save')), error => error.response.data.code === 401)
  assert.equal(logouts.length, 0)
  assert.equal(dialog.visible.value, true)
  assert.equal(dialog.loading.value, false)
})

for (const kind of ['网络断开', 'HTTP 503']) {
  test(kind + ' 返回原错误并保留弹窗，不调用成功回调', async t => {
    t.mock.method(ElMessage, 'error', () => {})
    const saved = t.mock.fn()
    const original = new Error(kind)
    if (kind === 'HTTP 503') original.response = { status: 503 }
    const { dialog, client } = await savingDialog(async () => { throw original })
    await assert.rejects(dialog.confirm(() => client.post('/save'), saved), error => error === original)
    assert.equal(saved.mock.callCount(), 0)
    assert.equal($sdk.msgSuccess.mock.callCount(), 0)
    assert.equal(dialog.visible.value, true)
    assert.equal(dialog.loading.value, false)
  })
}

test('业务码 200 才触发保存成功，刷新一次并关闭弹窗', async t => {
  const saved = t.mock.fn()
  const { dialog, client } = await savingDialog(async config => ({ data: { code: 200 }, status: 200, config }))
  await dialog.confirm(form => client.post('/save', form), saved)
  assert.equal(saved.mock.callCount(), 1)
  assert.equal($sdk.msgSuccess.mock.callCount(), 1)
  assert.equal(dialog.visible.value, false)
  assert.equal(dialog.loading.value, false)
})

test('表单直接回调缺少业务成功确认或同步抛错时也能解锁并保留编辑', async t => {
  const dialog = await setup('../components/base/BaDialog')
  dialog.action({ title: '保留' })
  const saved = t.mock.fn()
  for (const result of [undefined, { code: 301 }, { code: 401 }]) {
    await assert.rejects(dialog.confirm(async () => result, saved))
    assert.equal(dialog.visible.value, true)
    assert.equal(dialog.loading.value, false)
  }
  await assert.rejects(dialog.confirm(() => { throw new Error('参数错误') }, saved), /参数错误/)
  assert.equal(dialog.loading.value, false)
  assert.equal(saved.mock.callCount(), 0)
})

for (const [page, method, tip] of [
  ['liveCode', 'getUserList', 'userErrorTip'],
  ['liveCode', 'getTagList', 'tagErrorTip'],
  ['groupCode', 'getGroupList', 'groupErrorTip'],
]) {
  test(page + ' 的 ' + method + ' 仍显示 301 对应字段提示，其他错误原样返回', async () => {
    const { default: component } = await server.ssrLoadModule('/src/views/' + page + '/aev.vue')
    const vm = {}
    const original = new Error('网络断开')
    const restricted = { response: { data: { code: 301, msg: '缺少授权' } } }
    responses.push(Promise.reject(restricted))
    await component.methods[method].call(vm)
    assert.equal(vm[tip], '缺少授权')
    responses.push(Promise.reject(original))
    await assert.rejects(component.methods[method].call(vm), error => error === original)
  })
}

test('请求准备失败时不发送请求并返回最初错误', async t => {
  t.mock.method(ElMessage, 'error', () => {})
  const transport = t.mock.fn()
  const { client } = await savingDialog(transport)
  const original = new Error('请求准备失败')
  const index = client.interceptors.request.use(() => Promise.reject(original))
  try {
    await assert.rejects(client.post('/save'), error => error === original)
    assert.equal(transport.mock.callCount(), 0)
  } finally {
    client.interceptors.request.eject(index)
  }
})

test('真实 Axios 上传二进制表单并保留无状态码专用上传结果', async () => {
  const form = new FormData()
  form.append('kid', '资料库')
  form.append('file', new Blob(['sample']), '文档.txt')
  const uploaded = { url: '/files/example.txt' }
  const { client } = await savingDialog(async config => {
    assert.equal(config.method, 'post')
    assert.equal(config.url, '/file/upload')
    assert.equal(config.data.get('kid'), '资料库')
    assert.equal(await config.data.get('file').text(), 'sample')
    return { data: uploaded, status: 200, headers: {}, config }
  })
  assert.equal(await client.post('/file/upload', form), uploaded)
})

test('真实路由表首屏和登录页仍能解析并载入登录组件', async () => {
  const { createMemoryHistory, createRouter } = await import('vue-router')
  const { constantRoutes } = await server.ssrLoadModule('/src/router/routes.js')
  const router = createRouter({ history: createMemoryHistory(), routes: constantRoutes })
  assert.equal(router.resolve('/').matched[0].redirect, '/customerLink')
  assert.equal(router.resolve('/customerLink').matched[0].redirect, '/customerLink/index')
  assert.equal(router.resolve('/customerLink').matched.at(-1).meta.title, '获客外链')
  await router.push('/login')
  assert.equal(router.currentRoute.value.path, '/login')
  assert.equal(router.currentRoute.value.matched.length, 2)
  assert.equal(typeof router.currentRoute.value.matched[1].components.default.ssrRender, 'function')
})

test('操作日志详情沿用原路径，服务端不支持时将错误原样传给调用方', async () => {
  const api = await server.ssrLoadModule('/src/views/operateLog/api.js')
  const response = { code: 200, data: { id: 57 } }
  responses.push(response)
  assert.equal(await api.getDetail(57), response)
  const missing = new Error('HTTP 404')
  responses.push(Promise.reject(missing))
  await assert.rejects(api.getDetail(58), error => error === missing)
  assert.deepEqual(calls, [['/log/get/57', undefined], ['/log/get/58', undefined]])
})

for (const view of ['customerSea/index', 'operateLog/list']) {
  test(view + ' 默认展示操作栏，选择模式不展示操作栏，客户海不加载操作日志字典', async () => {
    const { default: page } = await server.ssrLoadModule('/src/views/' + view + '.vue')
    for (const select of [false, true]) {
      const app = createSSRApp(page, select ? { isSelect: true } : {})
      for (const name of [
        'ElFormItem', 'ElInput', 'ElSelect', 'ElOption', 'ElButton', 'ElTable', 'ElTableColumn', 'ElDatePicker',
        'ImportDialog', 'SelectStaff', 'TableOperateBtn',
      ]) app.component(name, { render: () => null })
      app.component('RequestChartTable', {
        inheritAttrs: false,
        setup(_, { slots }) {
          return () => slots.operation ? '管理操作' : '仅选择'
        },
      })
      const html = await renderToString(app)
      assert.ok(html.includes(select ? '仅选择' : '管理操作'), html)
    }
    const lookup = ['/log/findOperateLogTypes', { operateType: '1' }]
    assert.deepEqual(calls, view === 'customerSea/index' ? [] : [lookup, lookup])
  })
}

for (const view of ['groupCode', 'liveCode']) {
  test(view + ' 下载相对文件名使用当前配置，完整地址和文件名原样保留', async t => {
    const { default: page } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    const previous = { document: globalThis.document, sysConfig: globalThis.sysConfig }
    t.after(() => {
      if (previous.document === undefined) delete globalThis.document
      else globalThis.document = previous.document
      globalThis.sysConfig = previous.sysConfig
    })
    const downloads = []
    globalThis.document = { createElement(name) {
      assert.equal(name, 'a')
      return { click() { downloads.push([this.href, this.download]) } }
    } }
    globalThis.sysConfig = { BASE_API: '/tenant/iyque' }
    page.methods.downloadBlob('code.png', '客户群')
    page.methods.downloadBlob('https://example.invalid/file.png?name=A', '员工 A')
    assert.deepEqual(downloads, [
      ['/tenant/iyque/file/fileView/code.png', '客户群'],
      ['https://example.invalid/file.png?name=A', '员工 A'],
    ])
  })
}

for (const firstIsLink of [false, true]) {
  test((firstIsLink ? '获客外链' : '员工活码') + ' 与另一页面共存时仍向自身的列表、删除和同步接口发请求', async t => {
    const { default: component } = await server.ssrLoadModule('/src/views/liveCode/index.vue')
    const previous = location.href
    t.after(() => { location.href = previous })
    const open = isLink => {
      location.href = isLink ? '/customerLink/index' : '/liveCode/index'
      return {
        ...component.data(), ...component.methods,
        $store: {}, $confirm: async () => true,
        msgSuccess: t.mock.fn(), msgError: t.mock.fn(),
      }
    }
    const first = open(firstIsLink)
    open(!firstIsLink)
    const query = firstIsLink ? first.searchQuery : first.userCodeSearchQuery
    query.dateRange = [new Date(2026, 0, 2), new Date(2026, 10, 23)]
    first.getList(2)
    const prefix = firstIsLink ? '/iyQue/shortLink' : '/iyQue'
    const list = prefix + (firstIsLink ? '/findIYqueShortLink' : '/findIYqueUserCode')
    assert.deepEqual(calls[0], [list, { page: 2, size: 10, beginTime: '2026-01-02', endTime: '2026-11-23' }])
    first.del(41)
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(calls.slice(1).map(call => call[0]), [prefix + '/41', list])
    first.loadConfigIds()
    first.performSync()
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(calls.slice(3).map(call => call[0]), [
      prefix + (firstIsLink ? '/getShortLinkConfigIds' : '/getUserCodeConfigIds'),
      prefix + (firstIsLink ? '/synchShortLink' : '/synchUserCode'), list,
    ])
    assert.equal(first.syncLoading, false)
    assert.equal(first.msgError.mock.callCount(), 0)
    assert.equal(first.formatDate(null), '')
  })
}

for (const view of ['fileSecurity', 'screenShot']) {
  test(view + ' 查询时间不串到清空、重置或下一次请求，保留现有分页', async () => {
    const { default: component } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    const state = { ...component.data(), ...component.methods, $store: {} }
    state.queryParm.page = 3
    state.queryParmTime = [new Date(2026, 0, 2), new Date(2026, 10, 23)]
    state.getList()
    state.queryParmTime = null
    state.getList()
    state.queryParmTime = [new Date(2026, 0, 1), new Date(2026, 0, 31)]
    state.getList()
    state.restting()
    assert.deepEqual(calls.map(([url, params]) => [url, params.page, params.startTime, params.endTime]), [
      ['/' + view + '/findAll', 3, '2026-01-02', '2026-11-23'],
      ['/' + view + '/findAll', 3, undefined, undefined],
      ['/' + view + '/findAll', 3, '2026-01-01', '2026-01-31'],
      ['/' + view + '/findAll', 3, undefined, undefined],
    ])
    assert.equal('startTime' in state.queryParm, false)
    assert.equal('endTime' in state.queryParm, false)
  })
}

test('手机预览的链接素材保持标题、地址、编号和文本顺序', async () => {
  const { default: page } = await server.ssrLoadModule('/src/components/PreviewInPhone.vue')
  assert.deepEqual(page.methods.setEditList([
    { realType: 8, materialId: 25, title: '样例', linkUrl: '/example' },
    { realType: 4, materialId: 26, content: '正文' },
  ]), [
    { id: 25, mediaType: '8', materialName: '样例', materialUrl: '/example' },
    { id: 26, mediaType: '4', content: '正文' },
  ])
})

for (const [view, path] of [
  ['liveCode', '/customerLink/index'], ['liveCode', '/liveCode/index'],
  ['screenShot', '/screenShot'], ['fileSecurity', '/fileSecurity'],
]) {
  test(path + ' 筛选表单绑定当前页面实际使用的查询对象', async t => {
    const { default: component } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    const previous = location.href
    t.after(() => { location.href = previous })
    location.href = path
    const app = createSSRApp(component)
    const forms = []
    let query
    app.config.globalProperties.$store = {}
    app.mixin({ created() { if (this.$root === this) query = this.queryParm } })
    for (const name of ['ElTabs', 'ElTabPane']) {
      app.component(name, { inheritAttrs: false, setup: (_, { slots }) => () => slots.default?.() })
    }
    app.component('ElForm', {
      inheritAttrs: false,
      props: ['model'],
      setup(props) {
        forms.push(props.model)
        return () => null
      },
    })
    for (const name of [
      'ElInput', 'ElSelect', 'ElOption', 'ElButton', 'ElFormItem', 'ElDatePicker', 'ElTable', 'ElTableColumn',
      'ElRow', 'ElCol', 'ElStatistic', 'ElDialog', 'ElDivider', 'ElImage', 'ElRadio', 'ElRadioGroup', 'ElTag',
      'TagEllipsis', 'ChartLine', 'Pagination', 'ElPopover',
    ]) app.component(name, { inheritAttrs: false, render: () => null })
    app.directive('loading', {})
    await renderToString(app)
    assert.ok(query)
    assert.equal(forms.length, view === 'liveCode' ? 2 : 1)
    assert.equal(forms.at(-1), query)
  })
}

test('机器人历史消息只读，误触提交不得发送、改写记录或提示成功', async t => {
  const { default: component } = await server.ssrLoadModule('/src/views/groupRobot/index.vue')
  const state = { ...component.data(), ...component.methods, msgSuccess: t.mock.fn() }
  const row = { robotId: 41, msgType: 'text', text: { content: '历史消息' } }
  state.dialogVisibleSendMsg = true
  state.disabledMsg = true
  state.submitSendMsg(row)
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls, [])
  assert.deepEqual(row, { robotId: 41, msgType: 'text', text: { content: '历史消息' } })
  assert.equal(state.msgSuccess.mock.callCount(), 0)
})

test('机器人新消息只发送一次，消息类型、目标、标题和正文完整保留，取消不发送', async t => {
  const { default: component } = await server.ssrLoadModule('/src/views/groupRobot/index.vue')
  const state = { ...component.data(), ...component.methods, msgSuccess: t.mock.fn() }
  assert.equal(state.disabledMsg, false)
  state.dialogVisibleSendMsg = true
  state.submitSendMsg({ robotId: 19, msgTitle: '通知', msgType: 'text', text: { content: '会议' } })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls, [[{
    url: '/robot/sendRobotMsg', method: 'post',
    data: { robotId: 19, msgTitle: '通知', robotSubList: [{ msgType: 'text', text: { content: '会议' } }] },
  }, undefined]])
  assert.equal(state.msgSuccess.mock.callCount(), 1)
  assert.equal(state.dialogVisibleSendMsg, false)
  state.dialogVisibleSendMsg = true
  state.submitSendMsg()
  assert.equal(state.dialogVisibleSendMsg, false)
  assert.equal(calls.length, 1)
})

async function uploadState(t, files, multiple = true) {
  const { default: component } = await server.ssrLoadModule('/src/components/Upload.vue')
  t.mock.method(URL, 'createObjectURL', file => 'blob:local-' + file.name)
  const events = []
  const state = {
    ...component.data(), ...component.methods, multiple, type: 'image', fileList: files, events,
    $confirm: async () => true, $emit: (...args) => events.push(args), $message: { error: t.mock.fn() },
    syncFiles(list) {
      this.fileList = list
      component.watch.fileList.handler.call(this, list)
    },
  }
  state.syncFiles(files)
  return state
}

test('多文件删除不改父级列表，父级替换后按最新记录更新，过期确认不会误删', async t => {
  const files = [{ name: 'a.png', url: '/a' }, { name: 'b.png', url: '/b' }]
  const state = await uploadState(t, files)
  state.remove(0)
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(files.map(file => file.name), ['a.png', 'b.png'])
  assert.deepEqual(state.events, [['update:fileList', [{ name: 'b.png', url: '/b' }]]])
  const replacement = [{ name: 'c.png', url: '/c' }]
  state.remove(0)
  state.syncFiles(replacement)
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(state.fileListShow, replacement)
  assert.equal(state.events.length, 1)
})

test('多文件先后完成且页面尚未回写时，更新包含全部服务端地址，预览使用本地地址', async t => {
  const state = await uploadState(t, [])
  const files = ['a.png', 'b.png'].map(name => new File(['image'], name))
  for (const file of files) await state.handleBeforeUpload(file)
  responses.push({ code: 200, data: '/stored/a' }, { code: 200, data: '/stored/b' })
  state.upload()
  state.upload()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls.map(([url, data]) => [url, data.get('file').name]), [
    ['/file/upload', 'a.png'], ['/file/upload', 'b.png'],
  ])
  assert.deepEqual(state.events.at(-1), ['update:fileList', [
    { name: 'a.png', url: '/stored/a' }, { name: 'b.png', url: '/stored/b' },
  ]])
  assert.deepEqual(state.fileListShow.map(file => file.url), ['blob:local-a.png', 'blob:local-b.png'])
  assert.equal(state.loading, false)
})

test('单文件保留本地预览、远端地址和文件名，非法扩展名及达到上限的文件不上传', async t => {
  const state = await uploadState(t, [], false)
  await assert.rejects(state.handleBeforeUpload(new File(['bad'], 'a.exe')))
  state.maxSize = 1
  await assert.rejects(state.handleBeforeUpload(new File([new Uint8Array(1024 * 1024)], 'big.png')))
  assert.equal(calls.length, 0)
  assert.equal(state.$message.error.mock.callCount(), 2)
  await state.handleBeforeUpload(new File(['image'], 'ok.png'))
  responses.push({ code: 200, data: '/stored/ok' })
  state.upload()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(state.events, [['update:fileUrl', '/stored/ok'], ['update:fileName', 'ok.png']])
  assert.equal(state.fileUrlShow, 'blob:local-ok.png')
  assert.equal(state.loading, false)
})

test('多文件限制为一份时保留原地址回退，服务端返回非文本地址时不污染文件列表', async t => {
  const state = await uploadState(t, [])
  state.limit = 1
  await state.handleBeforeUpload(new File(['sample'], 'bad.png'))
  responses.push({ code: 200, data: { url: '无效返回' } })
  state.upload()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(state.events, [])
  assert.equal(state.$message.error.mock.callCount(), 1)
  assert.equal(state.loading, false)
  await state.handleBeforeUpload(new File(['sample'], 'good.png'))
  responses.push({ code: 200, msg: 'file.png' })
  state.upload()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(state.events, [['update:fileList', [{ name: 'good.png', url: 'file.png' }]]])
})

test('上传网络失败保留原错误供上传控件处理，解除等待且不发布更新', async t => {
  const state = await uploadState(t, [], false)
  await state.handleBeforeUpload(new File(['sample'], 'retry.png'))
  let fail
  responses.push(new Promise((_, reject) => { fail = reject }))
  const request = state.upload()
  assert.ok(request instanceof Promise)
  const error = new Error('网络中断')
  fail(error)
  await assert.rejects(request, value => value === error)
  assert.equal(state.loading, false)
  assert.deepEqual(state.events, [])
})
