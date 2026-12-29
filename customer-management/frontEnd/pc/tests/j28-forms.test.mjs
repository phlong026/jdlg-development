import 'element-plus'
import assert from 'node:assert/strict'
import { after, beforeEach, test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { createServer, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
import { compile, createSSRApp } from 'vue'
import { routeLocationKey } from 'vue-router'
import { readFile } from 'node:fs/promises'
import { parse } from 'vue/compiler-sfc'
import { renderToString } from 'vue/server-renderer'

const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const server = await createServer({
  cacheDir: 'node_modules/.vite-tests-j28-forms',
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
      name: 'forms-offline',
      load(id) {
        if (id !== root + 'src/utils/request.js') return
        return `
          export const requests = []
          export const replies = []
          function request({ method = 'get', url, data, params }) {
            requests.push({ method, url, data, params })
            return Promise.resolve(replies.shift() ?? { code: 200, data: [], count: 0 })
          }
          for (const method of ['get', 'put', 'post', 'delt']) {
            request[method] = (url, value, options = {}) => request({
              method, url, [method === 'get' ? 'params' : 'data']: value, ...options,
            })
          }
          export default request
        `
      },
    },
  ],
})
after(() => server.close())
globalThis.window = globalThis
globalThis.location = { href: '/liveCode/index' }
const { requests, replies } = await server.ssrLoadModule('/src/utils/request.js')
const { $sdk } = await server.ssrLoadModule('/src/utils/sdk.ts')
const tick = () => new Promise(resolve => setImmediate(resolve))
const view = async name => (await server.ssrLoadModule('/src/views/' + name + '.vue')).default
beforeEach(t => {
  requests.length = replies.length = 0
  location.href = '/liveCode/index'
  t.mock.method($sdk, 'msgSuccess', () => {})
  t.mock.method($sdk, 'msgError', () => {})
})

function instance(t, component, props = {}) {
  const valid = { validate: async () => true }
  return {
    ...component.data.call(props), ...component.methods,
    $refs: { form: valid }, formRef: valid, $store: {}, $sdk,
    msgSuccess: t.mock.fn(), msgError: t.mock.fn(), $emit: t.mock.fn(),
  }
}

for (const [name, endpoint] of [
  ['fileSecurity', '/fileSecurity/synchInfo'],
  ['screenShot', '/screenShot/synchInfo'],
  ['hotWordManage', '/analysisHotWord/aiHotWordAnalysis'],
]) {
  test(name + ' 日期校验失败不请求', async t => {
    const component = await view(name + '/synch')
    const state = instance(t, component)
    state.form.time = [new Date(2026, 0, 2), new Date(2026, 0, 12)]
    state.formRef.validate = async () => false
    await assert.rejects(state.submit())
    assert.deepEqual(requests, [])
  })

  test(name + ' 同步完成前不能提前返回，失败保留原错误', async t => {
    const state = instance(t, await view(name + '/synch'))
    state.form.time = [new Date(2026, 0, 2), new Date(2026, 0, 12)]
    let resolve
    replies.push(new Promise(done => { resolve = done }))
    let finished = false
    const task = state.submit().then(() => { finished = true })
    await tick()
    assert.equal(finished, false)
    assert.equal(state.msgSuccess.mock.callCount(), 0)
    assert.equal(requests[0].url, endpoint)
    assert.deepEqual(requests[0].data ?? requests[0].params, { startTime: '2026-01-02', endTime: '2026-01-12' })
    resolve({ code: 200, msg: '已受理' })
    await task
    assert.equal(state.msgSuccess.mock.callCount(), 1)
    const error = new Error('网络断开')
    replies.push(Promise.reject(error))
    await assert.rejects(state.submit(), reason => reason === error)
    assert.equal(state.msgSuccess.mock.callCount(), 1)
  })
}

for (const firstIsLink of [false, true]) {
  test((firstIsLink ? '获客外链' : '员工活码') + ' 编辑弹窗在其他实例打开后仍提交到自己的接口', async t => {
    const page = await view('liveCode/aev')
    location.href = firstIsLink ? '/customerLink/index' : '/liveCode/index'
    const state = instance(t, page)
    location.href = firstIsLink ? '/liveCode/index' : '/customerLink/index'
    instance(t, page)
    const welcome = { submit: async () => ({ weclomeMsg: '欢迎' }) }
    state.welcomeRef = state.$refs.WelcomeForm = welcome
    state.form.users = [{ id: 'user-1', name: '员工甲' }]
    state.form.tags = [{ id: 'tag-1', name: '标签甲' }]
    await state.submit()
    assert.equal(requests.length, 1)
    assert.equal(requests[0].url, firstIsLink ? '/iyQue/shortLink/save' : '/iyQue/save')
    assert.equal(requests[0].data.userId, 'user-1')
    assert.equal(requests[0].data.tagId, 'tag-1')
    assert.equal(requests[0].data.weclomeMsg, '欢迎')
  })
}

test('应用历史详情只读，不向发送接口提交', async t => {
  const state = instance(t, await view('groupRobot/enterpriseNotice/index'))
  state.disabledMsg = true
  state.submitSendMsg({ agentId: 8, msgType: 'text', text: { content: '历史' } })
  await tick()
  assert.deepEqual(requests, [])
})

test('机器人消息基础信息未通过时，正文通过也不能交给发送接口', async t => {
  const state = instance(t, await view('groupRobot/MsgForm'), { data: { robotId: 8 } })
  state.formRef.validate = async () => false
  state.contentRef = state.$refs.formCon = { validate: async () => true }
  await state.submit(1)
  assert.equal(state.$emit.mock.callCount(), 0)
})

for (const [name, type] of [['customerTag', 1], ['groupTag', 2]]) {
  test(name + ' 批量创建中不能跳过缺少标签的分组并误报成功', async t => {
    const state = instance(t, await view(name + '/index'))
    state.aiDialogVisible = true
    state.aiResult = [{ groupName: '甲', tags: [{ name: '有效' }] }, { groupName: '乙' }]
    state.tableRef = state.$refs.rct = { getList: t.mock.fn() }
    await state.confirmAiResult()
    assert.deepEqual(requests, [])
    assert.equal(state.msgSuccess.mock.callCount(), 0)
    assert.equal(state.aiDialogVisible, true)
    state.aiResult.pop()
    await state.confirmAiResult()
    assert.equal(requests.length, 1)
    assert.deepEqual(requests[0].data, { groupName: '甲', groupTagType: type, weTags: [{ name: '有效' }] })
    assert.equal(state.tableRef.getList.mock.callCount(), 1)
  })
}

test('删除热词分类后重新加载可用分类，避免调用脚本顶层不存在的 this', async t => {
  t.mock.method($sdk, 'confirm', async () => true)
  const page = await view('hotWordManage/index')
  let state
  const app = createSSRApp({
    setup() {
      const { setup } = page
      state = setup({}, { emit() {}, expose() {} })
      state.rctRef.value = { getList: t.mock.fn() }
      return () => null
    },
  })
  await renderToString(app)
  const { delCategory } = state
  await delCategory({ id: 'category-2' })
  await tick()
  assert.deepEqual(requests.map(r => r.url), ['/category/findIYqueCategory', '/category/category-2', '/category/findIYqueCategory'])
})

for (const name of ['liveCode','groupCode']) {
  test(name + ' 编辑页基础表单不通过时必须阻止提交，不得让上层弹窗以为成功', async t => {
    const state = instance(t, await view(name + '/aev'))
    state.formRef.validate = async () => false
    await assert.rejects(state.submit())
    assert.deepEqual(requests, [])
    assert.equal(state.msgSuccess.mock.callCount(), 0)
  })
}

for (const [name, prefix] of [['groupRobot', '/robot'], ['groupRobot/enterpriseNotice', '/agent']]) {
  test(name + ' 保存失败后保留输入和抽屉，错误原样返回', async t => {
    const state = instance(t, await view(name + '/index'))
    state.dialogVisible = true
    state.form = prefix === '/robot' ? { title: '值班' } : { agentId: 3 }
    state.formRef.validate = async callback => { callback?.(true); return true }
    const error = new Error('未保存')
    replies.push(Promise.reject(error))
    const failure = await Promise.resolve(state.submit()).catch(reason => reason)
    await tick()
    assert.equal(requests[0].url, prefix + '/saveOrUpdate')
    assert.equal(state.dialogVisible, true)
    assert.equal(state.msgSuccess.mock.callCount(), 0)
    assert.equal(failure, error)
  })

  test(name + ' 历史翻页按服务端 page 和 size 提交，使用 count 数量', async t => {
    const state = instance(t, await view(name + '/HistoryMsg'), { id: 17 })
    state.query.pageSize = 20
    const rows = [{ msgType: 'text', text: { content: '第二页' } }]
    replies.push({ code: 200, data: rows, count: 43 })
    await state.getList(2)
    await tick()
    assert.equal(requests[0].url, prefix + (prefix === '/robot' ? '/findRobotSubAll/17' : '/findAgentSubAll/17'))
    assert.equal(requests[0].params.page, 2)
    assert.equal(requests[0].params.size, 20)
    assert.equal(state.total, 43)
    assert.deepEqual(state.list, rows)
    if (prefix === '/robot') {
      replies.push({ code: 200, rows, total: 32 })
      await state.getList(1)
      await tick()
      assert.equal(state.total, 32)
      assert.deepEqual(state.list, rows)
    }
  })
}

test('机器人消息发送失败保留弹窗、消息标题和正文，避免修改原消息使重试丢失正文', async t => {
  const state = instance(t, await view('groupRobot/index'))
  state.dialogVisibleSendMsg = true
  const item = { robotId: 7, msgType: 'text', msgTitle: '通知', text: { content: '会议' } }
  const snapshot = structuredClone(item)
  const error = new Error('未发送')
  replies.push(Promise.reject(error))
  const failure = await Promise.resolve(state.submitSendMsg(item)).catch(reason => reason)
  await tick()
  assert.equal(state.dialogVisibleSendMsg, true)
  assert.deepEqual(item, snapshot)
  assert.equal(failure, error)
  assert.equal(state.msgSuccess.mock.callCount(), 0)
})

test('消息内容类型与图文标题绑定实际必填规则', async () => {
  const page = await view('groupRobot/MsgForm')
  const props = { data: { robotId: 7, msgType: 'link', link: {} } }
  const app = createSSRApp(page, props)
  const fields = {}
  app.config.globalProperties.$route = { query: {} }
  app.component('ElForm', { inheritAttrs: false, setup: (_, { slots }) => () => slots.default?.() })
  app.component('ElFormItem', {
    props: ['label', 'prop'], inheritAttrs: false,
    setup(props) { fields[props.label] = props.prop; return () => null },
  })
  for (const name of ['ElInput', 'ElButton', 'ElRadioGroup', 'ElRadio', 'Upload', 'SelectStaff']) {
    app.component(name, { render: () => null })
  }
  await renderToString(app)
  const { rules } = page.data.call(props)
  assert.equal(fields.图文标题, 'link.title')
  assert.equal(fields.内容类型, 'msgType')
  for (const name of ['图文标题', '内容类型']) assert.ok(rules[fields[name]].some(rule => rule.required))
})

test('热词明细重置同时清除提交给服务端的单选与多选 ID', async () => {
  const page = await view('hotWordManage/statistics')
  let state
  const app = createSSRApp({
    setup() {
      state = page.setup({}, { emit() {}, expose() {} })
      return () => null
    },
  })
  app.provide(routeLocationKey, { query: {} })
  await renderToString(app)
  const template = parse(await readFile(root + 'src/views/hotWordManage/statistics.vue', 'utf8')).descriptor.template
  const table = template.ast.children[0].children.find(node => node.tag === 'RequestChartTable' &&
    node.props.some(prop => prop.name === 'ref' && prop.value?.content === 'rctRef2'))
  const reset = table.props.find(prop => prop.arg?.content === 'reset').exp.content
  const query = state.query.value
  Object.assign(query, { _name: '甲,乙', hotWordIds: '1,2', hotWordId: '1' })
  const render = compile('<div @reset="' + reset + '"></div>')
  render({ ...state, query }, []).props.onReset()
  assert.equal(query._name, '')
  assert.equal(query.hotWordId, '')
  assert.equal(query.hotWordIds, '')
})

test('从历史进入编辑不能用本地记录主键替换正在操作的企业应用 ID', async t => {
  const name = 'groupRobot/enterpriseNotice/index'
  const state = instance(t, await view(name))
  state.dialogVisibleHistoryMsg = true
  state.formMsg = { agentId: 1000301, agentName: '工作提醒' }
  const { template } = parse(await readFile(root + 'src/views/' + name + '.vue', 'utf8')).descriptor
  const history = template.ast.children[0].children
    .flatMap(node => node.children ?? []).find(node => node.tag === 'HistoryMsg')
  const edit = history.props.find(prop => prop.arg?.content === 'edit').exp.content
  const render = compile('<div @edit="' + edit + '"></div>')
  const row = { agentId: 77, id: 12, msgTitle: '预约', msgType: 'text', text: { content: '明天' } }
  render(state, []).props.onEdit.call(state, row, 'edit')
  assert.equal(state.formMsg.agentId, 1000301)
  assert.equal(state.disabledMsg, false)
  assert.equal(state.formMsg.msgTitle, '预约')
  state.historyRef = state.$refs.historyMsg = { getList: t.mock.fn() }
  await state.submitSendMsg(state.formMsg)
  assert.equal(requests[0].url, '/agent/sendAgentMsg')
  assert.equal(requests[0].data.agentId, 1000301)
  assert.equal(requests[0].data.agentSub[0].text.content, '明天')
  assert.equal(state.historyRef.getList.mock.callCount(), 1)
  assert.equal(row.agentId, 77)
})

for (const page of ['fileSecurity', 'screenShot']) {
  test(page + ' 没有消息规则保存能力时不调用其他模块，也不显示保存成功', async t => {
    const state = instance(t, await view(page + '/aev'), { data: { id: 5, ruleContent: '规则' } })
    await assert.rejects(state.submit(), /消息规则/)
    assert.deepEqual(requests, [])
    assert.equal(state.msgSuccess.mock.callCount(), 0)
  })
}

test('群活码不借用员工活码接口下发通知或读取统计', async t => {
  const state = instance(t, await view('groupCode/index'))
  state.$confirm = async () => true
  state.initSelect()
  state.distributeUserCode(12)
  state.selectCount({})
  await tick()
  assert.deepEqual(requests, [])
  assert.equal(state.msgError.mock.callCount(), 3)
  assert.equal(state.msgSuccess.mock.callCount(), 0)
})

test('自定义接收人不能为空，选择员工后保留标题、正文和接收人', async t => {
  const page = await view('groupRobot/MsgForm')
  const state = instance(t, page, {
    data: { agentId: 3, msgTitle: '通知', msgType: 'text', text: { content: '日报' }, scopeType: 2 },
  })
  state.contentRef = state.$refs.formCon = { validate: async () => true }
  state.$route = { query: {} }
  page.created.call(state)
  await state.submit(1)
  assert.equal(state.$emit.mock.callCount(), 0)
  assert.equal(state.msgError.mock.callCount(), 1)
  state.form.users = [{ userId: 'user-23', name: '员工' }]
  await state.submit(1)
  const [event, message] = state.$emit.mock.calls[0].arguments
  assert.equal(event, 'submit')
  assert.equal(message.status, 1)
  assert.equal(message.msgTitle, '通知')
  assert.equal(message.text.content, '日报')
  assert.deepEqual(message.toUser, ['user-23'])
  assert.deepEqual(message.toUserName, ['员工'])
})

test('风险拦截规则编辑保留员工、语义和原始数组，保存仍按服务端格式提交', async t => {
  const state = instance(t, await view('riskControl/violationIntercept/index'))
  const row = {
    id: 31, ruleName: '客服', sensitiveWords: ['甲', '乙'], interceptType: 2,
    staffIds: 'a,b', semantics: '1,3', delFlag: 0,
  }
  const before = structuredClone(row)
  state.edit(row)
  assert.deepEqual(state.form.staffIds, ['a', 'b'])
  assert.deepEqual(state.form.semantics, [1, 3])
  assert.equal(state.form.interceptType, '2')
  state.formRef.validate = async cb => { cb?.(true); return true }
  state.tableRef = state.$refs.rct = { getList: t.mock.fn() }
  await state.submit()
  await tick()
  assert.deepEqual(requests[0].data, { ...before, sensitiveWords: '甲,乙' })
  assert.deepEqual(row, before)
  assert.equal(state.tableRef.getList.mock.callCount(), 1)
})

test('群标签过滤已失效 ID，保留客群标识和标签选择顺序', async t => {
  const state = instance(t, await view('groupChat/index'))
  state.groupTags = [{ id: 'a', name: '甲' }, { id: 'b', name: '乙' }]
  state.handleTagGroup({ msgId: 'msg-2', chatId: 'chat-2', tagIds: 'b, missing, a' })
  await state.submitTags()
  await tick()
  assert.deepEqual(requests[0].data, { externalUserid: 'msg-2', chatId: 'chat-2', tagIds: ['b', 'a'] })
  assert.equal(state.tagDialogVisible, false)
})

test('定时消息不得超出推广结束时间，允许等于截止时间，失效缓存不能提交', async t => {
  const page = await view('groupRobot/MsgForm')
  const state = instance(t, page, { data: { sendType: 2, scopeType: 1, agentId: 6 } })
  state.contentRef = state.$refs.formCon = { validate: async () => true }
  state.$route = { query: { isPromotion: 'true' } }
  const end = new Date(Date.now() + 3600000)
  globalThis.sessionStorage = { promotion: JSON.stringify({ marketTimeType: 0, marketEndTime: end.toISOString(), materialType: 'text', linkUrl: '活动' }) }
  t.after(() => { delete globalThis.sessionStorage })
  page.created.call(state)
  for (const sendTime of [new Date(end.getTime()+1).toISOString(), new Date(0).toISOString(), '无效日期', '']) {
    state.form.sendTime = sendTime
    await state.submit(1)
    assert.equal(state.$emit.mock.callCount(), 0)
  }
  state.form.sendTime = end.toISOString()
  await state.submit(1)
  assert.equal(state.$emit.mock.callCount(), 1)
  sessionStorage.promotion = '{'
  page.created.call(state)
  await state.submit(1)
  assert.equal(state.$emit.mock.callCount(), 1)
})
