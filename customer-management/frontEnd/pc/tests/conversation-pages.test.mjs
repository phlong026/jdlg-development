import { after, beforeEach, test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { setImmediate as flush } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { createServer, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import ElementPlus, { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from 'element-plus'

// Compile the actual SFC and its page-local API. Replace only the HTTP transport.
const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const server = await createServer({
  cacheDir: 'node_modules/.vite-tests-conversation-pages',
  root,
  configFile: false,
  optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false },
  resolve: { alias: { '@': root + 'src' } },
  plugins: [
    vue(),
    {
      name: 'local-request-recorder',
      load(id) {
        if (id !== root + 'src/utils/request.js') return
        return `
          import { toRaw } from 'vue'
          export const calls = []
          const send = method => async (url, data) => {
            calls.push([method, url, structuredClone(toRaw(data))])
            return { data: [url], count: '7', msg: 'ok' }
          }
          export default { get: send('GET'), post: send('POST'), delt: send('DELETE') }
        `
      },
    },
  ],
})
after(() => server.close())
// The legacy forms print their input; keep the test stream limited to assertions.
beforeEach(t => { t.mock.method(console, 'log', () => {}) })
const { calls } = await server.ssrLoadModule('/src/utils/request.js')

function instance(component, props = {}) {
  const vm = { ...props, ...component.methods, $store: {}, $refs: {}, msgSuccess() {}, $confirm: async () => true }
  Object.assign(vm, component.data.call(vm))
  component.created?.call(vm)
  return vm
}

const pages = [
  ['chat', 1, 1, '违规', '不违规'],
  ['inquiryCustomer', 1, 1, '违规', '不违规'],
  ['kqchat', 2, 2, '违规', '不违规'],
  ['inquiryKqChat', 2, 2, '违规', '不违规'],
  ['intentionCustomer', 1, 3, '意向客户', '非意向客户'],
  ['intentionGroupFriend', 2, 4, '意向群友', '非意向群友'],
]
const dates = [new Date(2026, 0, 8), new Date(2026, 10, 27)]
const range = { startTime: '2026-01-08', endTime: '2026-11-27' }

for (const [view, acceptType, msgAuditType, yes, no] of pages) {
  test(view + ' keeps the correct scope when opening, searching and resetting', async () => {
    calls.length = 0
    const { default: page } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    const vm = instance(page)
    await flush()
    const paging = { page: 1, size: 10 }
    const contact = { fromName: null, acceptName: null, acceptType, ...paging }
    const analysis = { warning: null, employeeName: null, customerName: null, msgAuditType, ...paging }
    const rule = { ruleStatus: null, ruleType: msgAuditType, ...paging }
    assert.deepEqual(calls.splice(0), [
      ['GET', '/msg/findMsgAuditByPage', { ...contact, time: null }],
      ['GET', '/msg/findMsgAuditByPage', { ...contact, startTime: null, endTime: null }],
      ['GET', '/msg/findAiAnalysisMsgAudits', { ...analysis, time: null }],
      ['GET', '/msg/findIYqueMsgRules', rule],
    ])
    assert.deepEqual([vm.total, vm.aiTotal, vm.aiRuleTotal, vm.$store.loading], ['7', 7, 7, false])
    assert.deepEqual(vm.options.map(x => x.key), ['全部', yes, no])
    assert.deepEqual([true, false].map(v => vm.formatWarning(null, null, v)), [yes, no])
    Object.assign(vm.queryParm, { fromName: '甲', acceptName: '乙', time: dates, page: 4 })
    Object.assign(vm.aiQueryParm, { employeeName: '丙', customerName: '丁', warning: false, time: dates })
    vm.aiRuleParm.ruleStatus = true
    vm.getData()
    vm.getAIData()
    vm.getAIRuleData()
    vm.restting()
    vm.resttingAi()
    vm.resttingRuleAi()
    await flush()
    assert.deepEqual(calls.splice(0), [
      ['GET', '/msg/findMsgAuditByPage', { ...contact, fromName: '甲', acceptName: '乙', ...range, page: 4 }],
      ['GET', '/msg/findAiAnalysisMsgAudits', { ...analysis, employeeName: '丙', customerName: '丁', warning: false, ...range }],
      ['GET', '/msg/findIYqueMsgRules', { ...rule, ruleStatus: true }],
      ['GET', '/msg/findMsgAuditByPage', { ...contact, startTime: null, endTime: null, page: 4 }],
      ['GET', '/msg/findAiAnalysisMsgAudits', { ...analysis, startTime: null, endTime: null }],
      ['GET', '/msg/findIYqueMsgRules', rule],
    ])
  })

  test(view + ' validates both dialogs and keeps rule and analysis endpoints separate', async () => {
    const { default: page } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    const vm = instance(page)
    await flush()
    calls.length = 0
    const { aev, synch } = page.components
    const edit = instance(aev, { data: { id: 8, ruleContent: '测试' } })
    const run = instance(synch)
    run.form.time = dates
    for (const dialog of [edit, run]) {
      dialog.$refs.form = { validate: async () => false }
      await dialog.submit()
      dialog.$refs.form.validate = async () => true
    }
    assert.deepEqual(calls, [])
    vm.$refs = { aev: edit, synch: run }
    vm.dialogVisible = vm.dialogAiVisible = true
    vm.submit()
    vm.submitAiVisible()
    await flush()
    assert.deepEqual(calls.splice(0), [
      ['POST', '/msg/saveOrUpdateMsgRule', { id: 8, ruleContent: '测试', ruleType: msgAuditType }],
      ['GET', msgAuditType < 3 ? '/msg/buildAISessionWarning' : '/msg/aiIntentionAssay', { msgAuditType, ...range }],
      ['GET', '/msg/findIYqueMsgRules', vm.aiRuleParm],
    ])
    assert.deepEqual([vm.dialogVisible, vm.dialogAiVisible, vm.loading], [false, false, false])
    vm.multipleSelection = [10, 21]
    vm.handleStatusChange()
    await flush()
    assert.deepEqual(calls.splice(0), [
      ['POST', '/msg/10,21', undefined],
      ['GET', '/msg/findIYqueMsgRules', vm.aiRuleParm],
    ])
  })
}

test('customer and group views isolate selections and fail closed on cancelled actions', async t => {
  const load = async name => (await server.ssrLoadModule('/src/views/' + name + '/index.vue')).default
  const customerPage = await load('inquiryCustomer')
  const customer = instance(customerPage)
  const group = instance(await load('intentionGroupFriend'))
  const nextCustomer = instance(customerPage)
  await flush()
  calls.length = 0
  customer.multipleSelection.push(12)
  customer.aiQueryParm.employeeName = '甲'
  assert.deepEqual(group.multipleSelection, [])
  assert.equal(nextCustomer.aiQueryParm.employeeName, null)
  const cancelled = new Error('cancel')
  const errors = t.mock.method(console, 'error', () => {})
  customer.$confirm = async () => { throw cancelled }
  customer.handleStatusChange()
  customer.del(12)
  await flush()
  assert.deepEqual(calls, [])
  assert.deepEqual(errors.mock.calls.map(call => call.arguments), [[cancelled], [cancelled]])
  customer.getAIData()
  group.getAIData()
  await flush()
  assert.deepEqual(calls.map(([, , params]) => [params.msgAuditType, params.employeeName]), [[1, '甲'], [4, null]])
})

test('Vue renders all six views and sends all four initial queries per view', async t => {
  const html = createHash('sha256')
  const requests = createHash('sha256')
  const warnings = new Map()
  const pagination = await server.ssrLoadModule('/src/components/Pagination.vue')
  for (const [view, acceptType, msgAuditType, yes] of pages) {
    const { default: page } = await server.ssrLoadModule('/src/views/' + view + '/index.vue')
    calls.length = 0
    const app = createSSRApp(page)
    app.config.globalProperties.$store = {}
    app.config.warnHandler = msg => warnings.set(msg, 1 + (warnings.get(msg) ?? 0))
    app.use(ElementPlus)
    app.component('pagination', pagination.default)
    app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 })
    app.provide(ZINDEX_INJECTION_KEY, { current: 0 })
    const markup = await renderToString(app)
    assert.ok(markup.includes(msgAuditType > 2 ? yes : view.startsWith('inquiry') ? 'AI会话预审' : '同步会话'), view)
    assert.deepEqual(calls.map(([, , data]) => data.acceptType ?? data.msgAuditType ?? data.ruleType),
      [acceptType, acceptType, msgAuditType, msgAuditType])
    html.update(markup)
    requests.update(JSON.stringify(calls))
  }
  // Report byte-level evidence without freezing translated copy or dependency-specific HTML.
  t.diagnostic('HTML SHA-256 ' + html.digest('hex'))
  t.diagnostic('Request SHA-256 ' + requests.digest('hex'))
  for (const [msg, count] of warnings) t.diagnostic(count + ' × ' + msg)
})
