import 'element-plus'
import assert from 'node:assert/strict'
import { after, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createSSRApp, h } from 'vue'
import { routerKey } from 'vue-router'
import { renderToString } from 'vue/server-renderer'
import { createServer, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'

const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const cacheDir = await mkdtemp(join(tmpdir(), 'pc-components-'))
const server = await createServer({
  root, cacheDir, configFile: false, optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  resolve: { alias: { '@': root + 'src' }, extensions: ['.mjs', '.js', '.ts', '.vue'] },
  plugins: [vue(), AutoImport({ imports: ['vue', 'vue-router'], dts: false }), {
    name: 'local-components', enforce: 'pre',
    // 与 legacy-charts 的真实 SVG 校验分开，只记录生命周期。
    transform(source, id) {
      if (id.endsWith('/ChartLine.vue') || id.endsWith('/ChartBar.vue')) {
        return source.replace("from 'echarts'", "from 'virtual:chart-fixture'").replace("import 'echarts/theme/v5.js'", '')
      }
    },
    resolveId(id) {
      if (id === 'virtual:chart-fixture') return '\0chart-fixture'
    },
    load(id) {
      if (id === '\0chart-fixture') return `
        export function init(target) {
          return {
            target, updates: 0, disposed: false, resizes: 0,
            setOption() { this.updates++ },
            resize() { this.resizes++ },
            dispose() { this.disposed = true },
          }
        }
      `
      if (id === root + 'src/utils/request.js') return `
        export const calls = []
        async function send({ url }) {
          if (url === '/iYqueAi/models') return { code: 200, data: ['模型甲', '模型乙'] }
          throw new Error('unexpected request')
        }
        const post = async (url, payload) => {
          calls.push([url, payload])
          return { code: 200, data: [] }
        }
        export default Object.assign(send, { post, put: post, get: post })
      `
      if (id === root + 'src/router/routes.js') return 'export const navRoutes = []'
    },
  }],
})
after(async () => {
  await server.close()
  await rm(cacheDir, { recursive: true, force: true })
})
globalThis.window = globalThis
const component = async name => (await server.ssrLoadModule('/src/components/' + name + '.vue')).default

test('聊天设置展示后端返回的可用模型，不替用户自动选择', async () => {
  const page = await component('AiChat')
  let state
  const app = createSSRApp({
    setup() {
      state = page.setup({}, { emit() {}, expose() {} })
      return () => null
    },
  })
  app.provide(routerKey, {})
  await renderToString(app)
  await state.loadAvailableModels()
  assert.deepEqual(state.availableModels.value, ['模型甲', '模型乙'])
  assert.equal(state.settings.modelName, '')
})

test('未加载兼容编辑器时给出明确错误，已注入时保留初值和事件', async t => {
  const editor = await component('Editor/index')
  const state = {
    currentValue: '<p>初始值</p>', options: { theme: 'snow' },
    $refs: { editor: { children: [{ innerHTML: '<p>新内容</p>' }] } },
    $emit: t.mock.fn(),
  }
  assert.throws(() => editor.methods.init.call(state), /未加载.*Quill/)
  const listeners = {}
  t.after(() => { delete globalThis.Quill })
  globalThis.Quill = class {
    constructor(root, options) {
      assert.equal(root, state.$refs.editor)
      assert.equal(options, state.options)
    }
    pasteHTML(html) { this.html = html }
    getText() { return '新内容' }
    on(event, fn) { (listeners[event] ??= []).push(fn) }
  }
  editor.methods.init.call(state)
  assert.equal(state.Quill.html, '<p>初始值</p>')
  for (const listener of listeners['text-change']) listener('新', '旧', 'user')
  assert.deepEqual(state.$emit.mock.calls.map(call => call.arguments), [
    ['input', '<p>新内容</p>'],
    ['on-change', { html: '<p>新内容</p>', text: '新内容', quill: state.Quill }],
    ['on-text-change', '新', '旧', 'user'],
  ])
})

for (const timed of [false, true]) {
  test((timed ? '分时' : '普通') + '欢迎语附件校验失败时中止保存，成功后仅提交本次内容', async () => {
    const page = await component('WelcomeForm')
    const attachments = [{ msgtype: 'image', image: {} }, { msgtype: 'image', image: {} }]
    const period = { workCycle: ['1', '3'], periodMsgAnnexList: attachments }
    const state = {
      ...page.data(), ...page.methods,
      form: { startPeriodAnnex: timed, annexLists: attachments, periodAnnexLists: [period] },
      $refs: { form: { validate: async () => true }, contentForm: [
        { submit: async () => ({ picUrl: 'a.jpg' }) }, { submit: async () => false },
      ] },
    }
    // 按逆序挂载同类附件，覆盖 Vue 不保证模板引用数组顺序的情况。
    state.bindEditor(attachments, 1, state.$refs.contentForm[1])
    state.bindEditor(attachments, 0, state.$refs.contentForm[0])
    await assert.rejects(state.submit(), /附件/)
    state.$refs.contentForm[1].submit = async () => ({ picUrl: 'b.jpg' })
    const payload = await state.submit()
    const results = timed ? payload.periodAnnexLists[0].periodMsgAnnexList : payload.annexLists
    assert.deepEqual(results.map(x => x.image.picUrl), ['a.jpg', 'b.jpg'])
    assert.deepEqual(timed ? payload.annexLists : payload.periodAnnexLists, [])
    if (timed) assert.equal(payload.periodAnnexLists[0].workCycle, '1,3')
    assert.deepEqual(attachments.map(x => x.image), [{}, {}])
  })
}

test('限制图片尺寸时读取失败必须拒绝，不能跳过像素校验', async t => {
  const page = await component('Upload')
  const state = { ...page.data(), ...page.methods, type: 'image', maxImgPx: [20, 20], $message: { error: t.mock.fn() } }
  globalThis.Image = class {}
  t.after(() => { delete globalThis.Image })
  t.mock.method(URL, 'createObjectURL', () => { throw new Error('读取失败') })
  await assert.rejects(state.handleBeforeUpload(new File(['file'], 'file.png')))
  assert.equal(state.file, undefined)
  assert.equal(state.loading, false)
  assert.equal(state.$message.error.mock.callCount(), 1)
})

test('分页滚动回调晚于组件卸载时不再访问已移除的容器', async t => {
  const page = await component('Pagination')
  let finish
  t.mock.method(globalThis, 'setTimeout', fn => { finish = fn })
  globalThis.document = { querySelector() { return null } }
  t.after(() => { delete globalThis.document })
  page.methods.scrollTo.call({ $refs: { pagination: null } })
  assert.doesNotThrow(() => finish())
})

test('自定义日期选择使用同一套快捷设置并保留未来日期限制', async () => {
  const page = await component('TimeButtonGroup')
  const { pickerOptions } = page.data()
  assert.equal(pickerOptions.disabledDate(new Date(Date.now() + 86400000)), true)
  assert.equal(pickerOptions.disabledDate(new Date(Date.now() - 86400000)), false)
  assert.equal(pickerOptions.shortcuts.length, 3)
})

test('操作按钮只给自定义内容、不设置标准类型也能渲染', async () => {
  const page = await component('TableOperateBtn')
  const app = createSSRApp(page, { content: '自定义操作', isText: true })
  const passthrough = { setup(_, { slots }) { return () => h('div', slots.default?.()) } }
  app.component('ElButton', passthrough)
  app.component('ElTooltip', passthrough)
  assert.match(await renderToString(app), /自定义操作/)
})

test('取消导入选取保留当前文件且不触发重新校验', async t => {
  const page = await component('ImportDialog')
  const form = { file: new File(['x'], '保留.xlsx') }
  const validateField = t.mock.fn()
  page.methods.changeFile.call({ ...page.methods }, { target: { files: [] } }, form, { validateField })
  assert.equal(form.file.name, '保留.xlsx')
  assert.equal(validateField.mock.callCount(), 0)
})

test('添加标签失败校验不能写入或清空，合法提交保留群标签种类', async t => {
  const page = await component('AddTag')
  const { calls } = await server.ssrLoadModule('/src/utils/request.js')
  calls.length = 0
  let valid = false
  const state = {
    ...page.data(), ...page.methods, module: 'groupTag', newInput: '未确认标签',
    form: { groupName: '', weTags: [{ name: '已有标签' }] },
    $refs: { form: { validate: done => done(valid) } },
    $emit: t.mock.fn(), msgSuccess: t.mock.fn(),
  }
  state.submit()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls, [])
  assert.equal(state.newInput, '未确认标签')
  assert.equal(state.msgSuccess.mock.callCount(), 0)
  state.form.groupName = '群分组'
  valid = true
  state.submit()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(calls, [['/iYqueTag', { ...state.form, groupTagType: 2 }]])
  assert.equal(state.msgSuccess.mock.callCount(), 1)
})

test('表单校验返回 false 时不进入保存，也不锁定整个工作台', async t => {
  const page = await component('base/BaForm')
  const state = { formRef: { validate: async () => false }, $store: { loading: false }, $emit: t.mock.fn() }
  await page.methods.submit.call(state)
  assert.equal(state.$store.loading, false)
  assert.equal(state.$emit.mock.callCount(), 0)
})

test('素材分组为空时清除旧分组，不发送不存在的选中记录', async t => {
  const page = await component('LeftRightGroupListPage')
  const state = { type: '9', activeId: 5, $emit: t.mock.fn() }
  await page.methods.getTree.call(state, true)
  assert.deepEqual(state.groupList, [])
  assert.equal(state.activeId, undefined)
  assert.equal(state.$emit.mock.callCount(), 0)
})

test('没有菜单段的根路径安全返回并清空上一页菜单', async t => {
  const page = (await server.ssrLoadModule('/src/layout/components/TopBar/TopMenu.vue')).default
  const activeRoutes = t.mock.fn()
  assert.equal(page.computed.activeMenu.call({ $route: { path: '/' }, activeRoutes }), '/')
  assert.equal(activeRoutes.mock.calls[0].arguments[0], '/')
})

test('侧栏保留隐藏子项、嵌套、外链和查询参数的跳转规则', async t => {
  const page = (await server.ssrLoadModule('/src/layout/components/Sidebar/SidebarItem.vue')).default
  const state = { ...page.methods, basePath: '/customer', $emit: t.mock.fn() }
  const parent = { path: 'profile', alwaysShow: true }
  assert.ok(!state.isLeafMeu(parent))
  assert.equal(state.isLeafMeu({ ...parent, children: [{ meta: { hidden: true } }] }), true)
  assert.equal(state.isLeafMeu({ path: 'entry', children: [{}] }), false)
  assert.equal(state.isLeafMeu({ path: 'entry' }), true)
  assert.equal(state.resolvePath('https://example.org'), 'https://example.org')
  assert.equal(state.resolvePath('/reports'), '/reports')
  assert.deepEqual(state.resolvePath('list', '{"id":"10"}'), { path: '/customer/list', query: { id: '10' } })
  assert.deepEqual(state.$emit.mock.calls.map(x => x.arguments), [['openeds', '/customer/profile'], ['openeds', '/customer/entry']])
})

test('带附件的普通欢迎语需要校验正文，不向父级交付无效表单', async () => {
  const page = await component('WelcomeForm')
  const state = {
    ...page.data(), ...page.methods,
    form: { weclomeMsg: '', annexLists: [{ msgtype: 'image' }] },
    $refs: { form: { validate: async () => false }, contentForm: [{ submit: async () => ({ picUrl: 'a' }) }] },
  }
  await assert.rejects(state.submit(), /欢迎语/)
})

test('编辑已有分时欢迎语时，周期数组和同类型附件均保持原顺序，不改原始资料', async () => {
  const page = await component('WelcomeForm')
  const state = { ...page.data(), ...page.methods }
  const incoming = { periodAnnexLists: [{ workCycle: ['3', '1'] }, { workCycle: '2,5' }] }
  page.watch.data.handler.call(state, incoming)
  assert.deepEqual(state.form.periodAnnexLists.map(x => x.workCycle), [['3', '1'], ['2', '5']])
  assert.equal(incoming.periodAnnexLists[1].workCycle, '2,5')
})

test('图片解码错误必须结束上传等待，不允许提交该文件', async t => {
  const page = await component('Upload')
  const state = { ...page.data(), ...page.methods, type: 'image', maxImgPx: [100, 100], $message: { error: t.mock.fn() } }
  globalThis.Image = class {
    set src(url) { this.onerror?.(new Error('无法解码')) }
  }
  t.after(() => { delete globalThis.Image })
  t.mock.method(URL, 'createObjectURL', () => 'blob:temporary')
  const revoke = t.mock.method(URL, 'revokeObjectURL', () => {})
  const upload = state.handleBeforeUpload(new File(['bad'], 'broken.png'))
  const result = await Promise.race([
    upload.then(() => 'accepted', () => 'rejected'),
    new Promise(resolve => setImmediate(() => resolve('blocked'))),
  ])
  assert.equal(result, 'rejected')
  assert.equal(state.file, undefined)
  assert.equal(state.loading, false)
  assert.deepEqual(revoke.mock.calls.map(call => call.arguments), [['blob:temporary']])
})

test('拖拽未返回行号或行号失效时不移动素材，完整回执保留顺序', async t => {
  const { default: Sortable } = await import('sortablejs')
  const page = await component('DragTable')
  let onEnd
  t.mock.method(Sortable, 'create', (_, options) => { onEnd = options.onEnd })
  const state = {
    $refs: { singleTable: { $el: { querySelectorAll: () => [{}] } } },
    tableData: [{ id: 12 }, { id: 21 }], $emit: t.mock.fn(),
  }
  page.methods.dragSort.call(state)
  for (const event of [{}, { oldIndex: 0 }, { oldIndex: 1, newIndex: 3 }, { oldIndex: -1, newIndex: 0 }]) {
    onEnd(event)
    assert.deepEqual(state.tableData.map(row => row.id), [12, 21])
    assert.equal(state.$emit.mock.callCount(), 0)
  }
  onEnd({ oldIndex: 0, newIndex: 1 })
  assert.deepEqual(state.tableData.map(row => row.id), [21, 12])
  assert.equal(state.$emit.mock.callCount(), 1)
})

test('没有 count 的空分页保留总数 0，转换日期和翻页参数不污染原查询', async () => {
  const page = await component('RequestChartTable')
  let sent
  const state = {
    ...page.data(), ...page.methods, type: 'table',
    request: async query => { sent = query; return { rows: [], total: 0 } },
  }
  state.query.dateRange = ['2025-01-01', '2025-02-01']
  await state.getList(3)
  assert.equal(state.total, 0)
  assert.deepEqual(state.query.dateRange, ['2025-01-01', '2025-02-01'])
  assert.deepEqual(sent, { pageNum: 3, pageSize: 10, page: 3, size: 10,
    startTime: '2025-01-01', beginTime: '2025-01-01', endTime: '2025-02-01' })
  assert.equal(state.loading, false)
})

test('查询异常后不得遗留加载锁，缺少请求时给出错误', async () => {
  const page = await component('RequestChartTable')
  const state = { ...page.data(), ...page.methods, type: 'table' }
  assert.throws(() => state.getList(), /未配置查询接口/)
  assert.equal(state.loading, false)
})

test('取消超限选择必须转发到当前表格并使用原始行对象', async t => {
  const page = await component('RequestChartTable')
  const row = { id: 90, msgtype: 'image' }
  const toggleRowSelection = t.mock.fn()
  const state = { $refs: { table: { toggleRowSelection } } }
  page.methods.toggleRowSelection.call(state, row, false)
  assert.equal(toggleRowSelection.mock.callCount(), 1)
  const [actual, selected] = toggleRowSelection.mock.calls[0].arguments
  assert.equal(actual, row)
  assert.equal(selected, false)
})

for (const name of ['ChartLine', 'ChartBar']) {
  test(name + ' 重绘只保留一个尺寸监听，清空和卸载释放画布', async t => {
    const page = await component(name)
    const observers = new Set()
    globalThis.ResizeObserver = class {
      constructor(handler) { this.handler = handler }
      observe() { observers.add(this) }
      disconnect() { observers.delete(this) }
    }
    t.after(() => { delete globalThis.ResizeObserver })
    const state = {
      $refs: { chart: {} }, legend: ['新增'], xData: ['周一'], series: [[1]], ...page.methods,
    }
    state.drawChart()
    const first = state.myChart
    state.series = [[2]]
    state.drawChart()
    assert.equal(observers.size, 1)
    assert.equal(first.updates, 2)
    for (const observer of observers) observer.handler()
    assert.equal(first.resizes, 1)
    state.series = []
    state.drawChart()
    assert.equal(first.disposed, true)
    assert.equal(observers.size, 0)
    state.$refs.chart = {}
    state.series = [[3]]
    state.drawChart()
    const last = state.myChart
    assert.equal(last.target, state.$refs.chart)
    page.beforeUnmount.call(state)
    assert.equal(last.disposed, true)
    assert.equal(observers.size, 0)
  })
}

test('图片尺寸恰好达到上限可用，超宽或超高阻断，始终回收本地预览', async t => {
  const page = await component('Upload')
  const state = { ...page.data(), ...page.methods, type: 'image', maxImgPx: [40, 20], $message: { error: t.mock.fn() } }
  const sizes = [[41, 20], [40, 21], [40, 20]]
  globalThis.Image = class {
    set src(url) { [this.width, this.height] = sizes.shift(); this.onload() }
  }
  t.after(() => { delete globalThis.Image })
  t.mock.method(URL, 'createObjectURL', () => 'blob:temporary')
  const revoke = t.mock.method(URL, 'revokeObjectURL', () => {})
  const file = new File(['image'], 'image.png')
  await assert.rejects(state.handleBeforeUpload(file))
  await assert.rejects(state.handleBeforeUpload(file))
  assert.equal(state.file, undefined)
  assert.equal(state.$message.error.mock.callCount(), 2)
  assert.equal(await state.handleBeforeUpload(file), true)
  assert.equal(state.file, file)
  assert.equal(revoke.mock.callCount(), 3)
})

test('附件表单校验返回 false 时不能返回可保存副本', async t => {
  const page = await component('MessageContentForm')
  const state = {
    type: 'image', form: { picUrl: '' }, $refs: { form: { validate: async () => false } }, msgError: t.mock.fn(),
  }
  await assert.rejects(page.methods.submit.call(state))
  assert.equal(state.msgError.mock.callCount(), 1)
  state.$refs.form.validate = async () => true
  state.form.picUrl = 'ok.png'
  assert.deepEqual(await page.methods.submit.call(state), { picUrl: 'ok.png' })
})

test('自定义操作按钮不能传入无效的空预设，文本操作在实际插槽中可见', async () => {
  const { readFile } = await import('node:fs/promises')
  const { parse } = await import('vue/compiler-sfc')
  for (const path of ['KBM/index', 'massMarketing/list', 'customerServiceManage/list', 'customerServiceManageScheduled/list', 'complaintManage/list']) {
    const source = await readFile(root + 'src/views/' + path + '.vue', 'utf8')
    const template = parse(source).descriptor.template.content.replace(/<!--[\s\S]*?-->/g, '')
    assert.doesNotMatch(template, /<TableOperateBtn[^>]*\btype=""/, path)
    assert.match(template, /<TableOperateBtn\s+is-text/, path)
  }
  const button = await component('TableOperateBtn')
  assert.equal(button.props.type.validator(''), false)
  const app = createSSRApp({ render: () => h(button, { isText: true }, () => '分发通知') })
  for (const name of ['ElTooltip','ElButton']) app.component(name,{render(){return h('div',this.$slots.default?.())}})
  assert.match(await renderToString(app), />分发通知</)
})

const body = async () => (await server.ssrLoadModule('/src/components/ChatMessageBody.ts')).default

test('AI 消息中的链接和推荐只展示有效路由，不生成内联事件', async () => {
  const Message = await body()
  const paths = []
  const content = [
    '[引用](javascript:unauthorized) [说明](https://example.test/" title="untrusted)',
    '[用户](#/manage/user) [外部](https://example.test/?x=1&y=2)',
    '1. [内部](/manage/customer) - 查看客户',
    '2. [无效](//example.test) - 禁止跳转',
    '```json',
    JSON.stringify({ recommendations: [
      { title: '<测试>', reason: '"文本" & 说明', path: '/customerSea' },
      { title: '无效地址', reason: '不能跳转', path: '/example" title="untrusted' },
      { title: '无效协议', reason: '不能跳转', path: 'javascript:invalid' },
    ] }),
    '```',
  ].join('\n')
  const props = { content, navigate: path => paths.push(path) }
  const html = await renderToString(createSSRApp({ render: () => h(Message, props) }))
  assert.doesNotMatch(html, /href="javascript:| onclick=| title="untrusted"|<测试>|href="\/\//i)
  assert.match(html, /&lt;测试&gt;/)
  assert.match(html, /&quot;文本&quot; &amp; 说明/)
  assert.match(html, /href="https:\/\/example.test\/\?x=1&amp;y=2"/)
  assert.match(html, /rel="noopener noreferrer"/)
  function follow(nodes) {
    for (const node of nodes) {
      node?.props?.onClick?.()
      if (Array.isArray(node?.children)) follow(node.children)
    }
  }
  follow(Message(props))
  assert.deepEqual(paths, ['/manage/customer', '/manage/user', '/customerSea'])
})

test('聊天标题、列表、引用、强调和代码保留，流式 JSON 未完成时显示原文', async () => {
  const Message = await body()
  const content = [
    'data: # 一级', '## 二级', '### 三级', '> 引用', '---', '- 甲', '- 乙', '1. 一', '2. 二',
    '`代码` *斜体* **加粗** ***两者***', '```js', '<code>**原文**</code>', '```',
    '```json', '{"recommendations": [', '```',
  ].join('\n')
  const html = await renderToString(createSSRApp({ render: () => h(Message, { content, navigate() {} }) }))
  for (const tag of ['h1', 'h2', 'h3', 'blockquote', 'hr', 'ul', 'ol', 'em', 'strong', 'code', 'pre']) {
    assert.ok(html.includes('<' + tag), html)
  }
  assert.equal(html.split('<li ').length - 1, 4)
  assert.ok(html.includes('&lt;code&gt;**原文**&lt;/code&gt;'))
  assert.ok(html.includes('&quot;recommendations&quot;: ['))
  assert.ok(!html.includes('route-recommendations'))
})

test('素材文字和图文描述的真实提示框按纯文本显示，保留换行', async () => {
  const { readFile } = await import('node:fs/promises')
  const { compile } = await import('vue')
  const message = '<素材> "原文" & 示例\n第二行'
  const data = { text: { content: message }, link: { desc: message } }
  for (const file of ['components/DragTable.vue', 'views/contentCenter/commonMaterial/text.vue',
    'views/contentCenter/components/PicTitContent.vue']) {
    const source = await readFile(root + 'src/' + file, 'utf8')
    const template = source.match(/<template #content>(<p [^]*?<\/p>)<\/template>/)?.[1]
    assert.ok(template, file)
    const html = await renderToString(createSSRApp({ render: compile(template), data: () => ({ data, row: data }) }))
    assert.ok(html.includes('&lt;素材&gt; &quot;原文&quot; &amp; 示例\n第二行'), html)
    assert.ok(html.includes('pre-line'))
  }
})
