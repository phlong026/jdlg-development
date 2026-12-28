import { after, beforeEach, test } from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate as flush } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { createServer, normalizePath } from 'vite'
import vue from '@vitejs/plugin-vue'
import AutoImport from 'unplugin-auto-import/vite'
import { createSSRApp, ssrContextKey } from 'vue'
import { routeLocationKey } from 'vue-router'

// Keep the page, both forms, and their local API real. Only the transport is deferred.
const root = normalizePath(fileURLToPath(new URL('../', import.meta.url)))
const server = await createServer({
  cacheDir: 'node_modules/.vite-tests-j28-conversation',
  root,
  configFile: false,
  optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, watch: null, hmr: false, ws: false },
  resolve: { alias: { '@': root + 'src' } },
  plugins: [vue(), AutoImport({ imports: ['vue', 'vue-router'], dts: false }), {
    name: 'deferred-dialog-requests',
    load(id) {
      if (id !== root + 'src/utils/request.js') return
      return `
        export const calls = []
        function send(url, data) {
          return new Promise((resolve, reject) => calls.push({ url, data, resolve, reject }))
        }
        export default { get: send, post: send, delt: send }
      `
    },
  }],
})
after(() => server.close())
const { calls } = await server.ssrLoadModule('/src/utils/request.js')
const { default: page } = await server.ssrLoadModule('/src/views/inquiryCustomer/index.vue')

function mount(component, data) {
  const vm = { data, ...component.methods, $refs: {}, $store: {}, msgSuccess() {} }
  Object.assign(vm, component.data.call(vm))
  component.created?.call(vm)
  return vm
}
const response = id => ({ data: [{ id }], count: String(id), msg: 'ok' })
beforeEach(t => {
  calls.length = 0
  t.mock.method(console, 'log', () => {})
})

test('late history, analysis and rule responses do not replace a newer result or clear its selection', async () => {
  const vm = mount(page)
  vm.getData()
  vm.getAIData()
  vm.getAIRuleData()
  assert.equal(calls.length, 7)
  calls.slice(4).forEach((call, i) => call.resolve(response(4 + i)))
  await flush()
  vm.multipleSelection = [6]
  calls.slice(0, 4).reverse().forEach(call => call.resolve(response(1)))
  await flush()
  assert.deepEqual([vm.list, vm.aiList, vm.aiRuleList], [[{ id: 4 }], [{ id: 5 }], [{ id: 6 }]])
  assert.deepEqual([vm.total, vm.aiTotal, vm.aiRuleTotal, vm.multipleSelection], ['4', 5, 6, [6]])
  assert.equal(vm.$store.loading, false)
})

for (const [child, submit, visible, target] of [
  ['aev', 'submit', 'dialogVisible', '/msg/saveOrUpdateMsgRule'],
  ['synch', 'submitAiVisible', 'dialogAiVisible', '/msg/buildAISessionWarning'],
]) {
  test(child + ' stays open on invalid input or failed writes, closes only after success', async t => {
    const vm = mount(page)
    calls.splice(0).forEach(call => call.resolve(response(1)))
    await flush()
    const dialog = mount(page.components[child], { id: 7, ruleContent: '测试' })
    if (child === 'synch') dialog.form.time = [new Date(2026, 1, 1), new Date(2026, 1, 3)]
    dialog.$refs.form = { validate: async () => false }
    vm.$refs[child] = dialog
    vm[visible] = true
    vm[submit]()
    await flush()
    assert.equal(vm[visible], true)
    assert.equal(calls.length, 0)
    dialog.$refs.form.validate = async () => true
    const error = new Error('save failed')
    const errors = t.mock.method(console, 'error', () => {})
    vm[submit]()
    await flush()
    assert.equal(vm[visible], true)
    assert.equal(vm.loading, true)
    assert.deepEqual(calls.map(c => c.url), [target])
    calls.shift().reject(error)
    await flush()
    assert.equal(vm[visible], true)
    assert.equal(vm.loading, false)
    assert.equal(calls.length, 0)
    assert.deepEqual(errors.mock.calls.map(c => c.arguments), [[error]])
    vm[submit]()
    await flush()
    calls.shift().resolve(response(1))
    await flush()
    assert.equal(vm[visible], false)
    assert.deepEqual(calls.map(c => c.url), child === 'aev' ? ['/msg/findIYqueMsgRules'] : [])
    calls.splice(0).forEach(c => c.resolve(response(1)))
    await flush()
    assert.equal(vm.loading, false)
  })
}

test('batch confirmation keeps the selected rule IDs even when a newer table selection arrives', async () => {
  const vm = mount(page)
  calls.splice(0).forEach(c => c.resolve(response(1)))
  await flush()
  let confirm
  vm.$confirm = () => new Promise(resolve => { confirm = resolve })
  vm.multipleSelection = [8, 10]
  vm.handleStatusChange()
  vm.multipleSelection = [9]
  confirm()
  await flush()
  assert.deepEqual(calls.map(c => c.url), ['/msg/8,10'])
  calls.shift().resolve(response(1))
  await flush()
  calls.splice(0).forEach(c => c.resolve(response(1)))
})

async function setupView(name, query = {}) {
  const component = (await server.ssrLoadModule('/src/views/' + name + '.vue')).default
  const app = createSSRApp(component)
  app.provide(ssrContextKey, {})
  app.provide(routeLocationKey, { query })
  return app.runWithContext(() => component.setup({}, { expose() {} }))
}

test('投诉待处理指标读取待处理数，不能重复总数', async () => {
  const vm = await setupView('complaintManage/statistics', { id: '31' })
  const request = calls.shift()
  assert.equal(request.url, '/iYqueComplaint/countTotalTab')
  assert.equal(request.data.svipGroupId, '31')
  request.resolve({ data: {
    complaintTotalNumber: 32, noComplaintTotalNumber: 7, yesComplaintTotalNumber: 25,
    tdComplaintTotalNumber: 8, tdNoComplaintTotalNumber: 2, tdYesComplaintTotalNumber: 6,
  } })
  await flush()
  assert.deepEqual(vm.cardData.value.map(item => item.value), [32, 7, 25, 8, 2, 6])
})

test('排班客服保存失败后，工作周期和员工可以原样重试', async () => {
  const vm = await setupView('customerServiceManageScheduled/list')
  const form = { users: [{ userId: 'u1', name: '甲' }, { userId: 'u2', name: '乙' }], workCycle: ['1', '4'] }
  const original = structuredClone(form)
  const write = vm.saveFn(form)
  const request = calls.shift()
  assert.equal(request.url, '/shiftKf/saveOrUpdateKf')
  assert.equal(request.data.switchUserIds, 'u1,u2')
  assert.equal(request.data.switchUserNames, '甲,乙')
  assert.equal(request.data.workCycle, '1,4')
  request.reject(new Error('save failed'))
  await assert.rejects(write, /save failed/)
  assert.deepEqual(form, original)
  const retry = vm.saveFn(form)
  assert.deepEqual(calls[0].data, request.data)
  calls.shift().resolve({ code: 200 })
  await retry
})

test('客服选择单个员工活码时接受选择器实际发出的对象，不读取不存在的弹窗字段', async () => {
  const { renderToString } = await import('vue/server-renderer')
  const component = (await server.ssrLoadModule('/src/views/customerServiceManage/list.vue')).default
  const app = createSSRApp(component)
  app.config.globalProperties.$store = { setBusininessDesc() {} }
  app.config.globalProperties.$sdk = {}
  const form = { switchType: 3 }
  let confirm
  const slot = (name, args = {}) => ({
    inheritAttrs: false,
    setup(_, { slots }) { return () => slots[name]?.(args) },
  })
  app.component('RequestChartTable', slot('operation'))
  app.component('BaDialog', slot('form', { form }))
  app.component('ElFormItem', slot('default'))
  app.component('SelectStaffQrCode', {
    inheritAttrs: false,
    setup(_, { attrs }) {
      confirm = attrs.onConfirm
      return () => null
    },
  })
  for (const name of ['ElButton', 'ElInput', 'ElSelect', 'ElOption', 'ElRadio', 'ElRadioGroup', 'Upload',
    'TextareaExtend', 'SelectStaff', 'ElImage', 'ElTableColumn', 'ElPopover', 'TableOperateBtn']) {
    app.component(name, { render: () => null })
  }
  await renderToString(app)
  calls.splice(0).forEach(request => request.resolve({ data: [] }))
  assert.equal(typeof confirm, 'function')
  confirm({ selected: { codeUrl: 'test-image' } })
  assert.equal(form.swichQrUrl, 'test-image')
  confirm({ selected: [] })
  assert.equal(form.swichQrUrl, 'test-image')
})

test('素材跨页最多九项，只回滚本次新增材料，保留之前的选择', async t => {
  const component = (await server.ssrLoadModule('/src/views/contentCenter/commonMaterial/index.vue')).default
  const errors = []
  const sdk = { msgError: message => errors.push(message) }
  const previous = globalThis.$sdk
  globalThis.$sdk = sdk
  t.after(() => { globalThis.$sdk = previous })
  const vm = { ...component.data(), ...component.methods, isSelect: true, $sdk: sdk, $emit: t.mock.fn() }
  const rows = Array.from({ length: 10 }, (_, id) => ({ id }))
  const removed = []
  const undo = item => removed.push(item.id)
  vm.selectionChange(rows.slice(0, 8), undo)
  vm.activeName = '1'
  vm.selectionChange([rows[8]], undo)
  vm.selectionChange(rows.slice(8), undo)
  assert.deepEqual(removed, [9])
  assert.deepEqual(errors, ['最多只能选择9个素材'])
  assert.deepEqual(vm.selected.flat(), rows.slice(0, 9))
  assert.deepEqual(vm.$emit.mock.calls.at(-1).arguments, ['selectionChange', rows.slice(0, 9)])
})

test('组合话术取消编辑时不改列表中的标题、顺序和素材内容', async () => {
  const vm = await setupView('contentCenter/combinedRhetoric/index')
  const source = { id: 13, title: '原题', scriptSubs: [{ msgtype: 'text', text: { content: '原文' } }] }
  const original = structuredClone(source)
  vm.dialogRef.value = { action() {} }
  vm.aevRef.value = { form: {}, talkList: [] }
  await vm.action(source)
  await flush()
  vm.aevRef.value.form.title = '改题'
  vm.aevRef.value.talkList[0].text.content = '改文'
  vm.aevRef.value.talkList.push({ msgtype: 'image' })
  assert.deepEqual(source, original)
  assert.equal(calls.length, 0)
})

test('会话筛选框对接 Element Plus 可用的值，同时接口准确区分全部和否', async () => {
  const vm = mount(page)
  calls.splice(0).forEach(c => c.resolve(response(1)))
  await flush()
  for (const list of [vm.options, vm.aiRuleOptions]) {
    assert.deepEqual(list.map(option => option.val), ['', true, false])
  }
  for (const value of ['', true, false]) {
    vm.changeWarning(value)
    vm.changeRuleStatus(value)
    vm.getAIData()
    vm.getAIRuleData()
    const [analysis, rule] = calls.splice(0)
    const expected = value === '' ? null : value
    assert.equal(analysis.data.warning, expected)
    assert.equal(rule.data.ruleStatus, expected)
    analysis.resolve(response(1))
    rule.resolve(response(1))
  }
})

test('保存期间重复点击只提交一次，保存完成不能关闭用户新开的编辑框', async () => {
  const vm = mount(page)
  calls.splice(0).forEach(c => c.resolve(response(1)))
  await flush()
  const first = mount(page.components.aev, { id: 2, ruleContent: '甲' })
  first.$refs.form = { validate: async () => true }
  vm.$refs.aev = first
  vm.dialogVisible = true
  vm.submit()
  vm.submit()
  await flush()
  assert.equal(calls.length, 1)
  vm.$refs.aev = mount(page.components.aev, { id: 3, ruleContent: '乙' })
  calls.shift().resolve(response(1))
  await flush()
  assert.equal(vm.dialogVisible, true)
  assert.equal(vm.$refs.aev.form.ruleContent, '乙')
  assert.deepEqual(calls.map(c => c.url), ['/msg/findIYqueMsgRules'])
  calls.shift().resolve(response(1))
})
