import { test } from 'node:test'
import assert from 'node:assert/strict'
import { addDateRange, downloadBlob, handleTree, treeToArray, selectDictLabels, toFormData, dateFormat, $exportData } from '../src/utils/common.js'

test('清除时间条件不再携带上次筛选，使用传入范围', () => {
  const query = { page: 2 }
  const page = { dateRange: ['old', 'stale'] }
  assert.equal(addDateRange.call(page, query, ['start', 'end']), query)
  assert.deepEqual(query, { page: 2, beginTime: 'start', endTime: 'end' })
  addDateRange.call(page, query, [])
  assert.deepEqual(query, { page: 2, beginTime: '', endTime: '' })
})

test('日期、字典次序与多字符间隔', () => {
  assert.equal(dateFormat(new Date(2025, 0, 3, 8, 2, 7)), '2025-01-03 08:02:07')
  const records = [{ dictValue: '1', dictLabel: '客户' }, { dictValue: 3, dictLabel: '员工' }]
  assert.equal(selectDictLabels(records, '3,1'), '员工,客户')
  assert.equal(selectDictLabels(records, '3 / 1', ' / '), '员工 / 客户')
})

test('树形转换保留输入，父编号可以与对象属性同名', () => {
  const source = [{ key: 1, parent: 'toString' }, { key: 2, parent: '1' }, { key: 'constructor' }]
  const tree = handleTree(source, 'key', 'parent', 'items')
  assert.deepEqual(tree.map(x => x.key), [1, 'constructor'])
  assert.deepEqual(tree[0].items, [source[1]])
  assert.equal(source[0].items, undefined)
  const levels = []
  assert.deepEqual(treeToArray(tree, 'items', (x, result, level) => levels.push([x.key, level])).map(x => x.key),
    [1, 'constructor', 2])
  assert.deepEqual(levels, [[1, 0], [2, 1], ['constructor', 0]])
})

test('嵌套表单保留员工列表、布尔值与实际文件', async () => {
  const upload = new File(['data'], 'report.pdf')
  const f = toFormData({ staff: [{ user: { id: 4 } }, { user: { id: 5 } }], sent: false, upload })
  assert.equal(f.get('staff[0].user.id'), '4')
  assert.equal(f.get('staff[1].user.id'), '5')
  assert.equal(f.get('sent'), 'false')
  assert.equal(await f.get('upload').text(), 'data')
})

function fileFixture(t) {
  const items = []
  globalThis.window = { URL }
  globalThis.document = {
    createElement() { return { click() { items.push(this.download) }, remove() {} } },
    querySelector() { return null },
  }
  t.after(() => { delete globalThis.window; delete globalThis.document })
  return items
}

test('下载模板未指定文件类型仍保留文件名和原始内容', t => {
  const items = fileFixture(t)
  const done = t.mock.fn()
  downloadBlob(new Blob(['abc']), '模板.xlsx', undefined, done)
  downloadBlob(new Blob(['abc']), '资料', 'zip', done)
  assert.match(items[0], /模板\.xlsx$/)
  assert.match(items[1], /资料\.zip$/)
  assert.equal(done.mock.callCount(), 2)
})

test('导出确认后保留一次成功回调，弹窗已卸载也可完成', async t => {
  const items = fileFixture(t)
  const state = { $confirm: async () => {}, $alert: () => new Promise(() => {}), msgSuccess: t.mock.fn() }
  const done = t.mock.fn()
  await $exportData.call(state, async () => new Blob(['abc']), '客户', 'excel', done)
  await new Promise(resolve => setImmediate(resolve))
  assert.match(items[0], /客户\.xlsx$/)
  assert.equal(done.mock.callCount(), 1)
  assert.equal(state.msgSuccess.mock.callCount(), 1)
})

test('取消导出确认不会代点另一个导出的取消按钮', async t => {
  const items = fileFixture(t)
  const click = t.mock.fn()
  document.querySelector = () => ({ closest: () => ({ click }) })
  const request = t.mock.fn()
  await $exportData.call({ $confirm: () => Promise.reject('cancel') }, request)
  assert.equal(items.length, 0)
  assert.equal(request.mock.callCount(), 0)
  assert.equal(click.mock.callCount(), 0)
})

test('请求失败只结束自己的导出，取消后返回的成功结果不触发下载', async t => {
  const items = fileFixture(t)
  const click = t.mock.fn()
  const classes = []
  let release
  const state = {
    $confirm: async () => {}, msgError: t.mock.fn(), msgSuccess: t.mock.fn(),
    $alert: (_, __, opts) => {
      classes.push(opts.confirmButtonClass)
      return new Promise(resolve => { release = resolve })
    },
  }
  document.querySelector = selector => {
    assert.ok(selector.includes('.' + classes.at(-1)))
    return { click, closest: () => ({ click }) }
  }
  await $exportData.call(state, async () => { throw new Error('network') })
  assert.equal(state.msgError.mock.callCount(), 1)
  assert.equal(click.mock.callCount(), 1)
  let deliver
  const cancelled = $exportData.call(state, () => new Promise(resolve => { deliver = resolve }))
  await new Promise(resolve => setImmediate(resolve))
  release()
  await cancelled
  deliver(new Blob(['late']))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(items.length, 0)
  assert.equal(state.msgSuccess.mock.callCount(), 0)
  assert.notEqual(classes[0], classes[1])
})
