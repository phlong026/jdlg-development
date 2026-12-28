import 'vant' // Initialize the real Vant runtime in SSR mode before adding browser fixtures.
import { after, test } from 'node:test'
import { strict as assert } from 'node:assert'
import { resolve } from 'node:path'
import { createServer } from 'vite'

// The actual Axios instance, HTTP interceptors and app API modules are used.
// Only the network adapter is replaced. An unexpected request is a test failure.
const server = await createServer({
  configFile: false,
  resolve: { alias: { '@': resolve('src') } },
  optimizeDeps: { noDiscovery: true },
  server: { middlewareMode: true, hmr: false, ws: false, watch: null },
})
after(() => server.close())
globalThis.window = { sysConfig: { BASE_API: '/test', services: { wecom: '/open', weChat: '/wx-api', ai: '/ai' } } }
globalThis.sessionStorage = { token: 'local-test' }
globalThis.location = { href: 'https://example.invalid/' }
const load = path => server.ssrLoadModule('/src/' + path)
const client = (await load('utils/request')).default
let response, calls
client.defaults.adapter = async config => {
  calls.push(config)
  assert.equal(config.headers.Authorization, 'Bearer local-test')
  return { data: response, status: 200, headers: {}, config }
}
function fixture(data, code = 200) {
  response = { code, data, msg: 'fixture' }
  calls = []
}

for (const [path, prefix] of [
  ['api/category', '/category'],
  ['views/chat/api', '/material'],
  ['views/combinedRhetoric/api', '/script'],
  ['views/customerSea/api', '/seas/batchDelete'],
  ['views/H5Marketing/api', '/h5Market'],
]) {
  test(path + ' deletes multiple IDs with one DELETE request', async () => {
    const api = await load(path)
    fixture(null)
    assert.deepEqual(await api.del([7, 11]), response)
    assert.deepEqual(calls.map(r => [r.method, r.url]), [['delete', prefix + '/7,11']])
  })
}

test('customer sea file and allocation use one awaited multipart request', async () => {
  const { importData } = await load('views/customerSea/api')
  fixture(null)
  const allocateUsers = [{ userId: '001' }, { userId: '002' }]
  const file = new File(['test-rows'], 'customers.xlsx')
  const result = await importData({ file, allocateUsers })
  assert.equal(result?.code, 200)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/seas/importData')
  assert.equal(calls[0].method, 'post')
  assert.equal(calls[0].data.get('allocateUsers'), JSON.stringify(allocateUsers))
  assert.equal(await calls[0].data.get('file').text(), 'test-rows')
})

test('the SDK can dismiss its own toast', async () => {
  const { $sdk } = await load('utils/sdk')
  assert.doesNotThrow(() => $sdk.closeMsg())
})

test('runtime COS decoder is required, and every returned field passes through it', async () => {
  const { getCosConfig } = await load('api/common')
  fixture({ storage: 'opaque-A', dir: 'opaque-B' })
  await assert.rejects(getCosConfig({}), /解密/)
  assert.equal(calls.length, 0)
  assert.deepEqual(await getCosConfig({}, value => 'host:' + value), { storage: 'host:opaque-A', dir: 'host:opaque-B' })
  await assert.rejects(getCosConfig({}, () => undefined), /解密/)
  window.decryptAES = value => 'test:' + value
  try {
    assert.deepEqual(await getCosConfig({}), { storage: 'test:opaque-A', dir: 'test:opaque-B' })
    assert.equal(calls.at(-1).url, '/file/get/config')
  } finally {
    delete window.decryptAES
  }
})

test('complaint submission preserves type zero, optional fields and all attachments', async () => {
  const { addComplaint, findComplaint, complaintPayload } = await load('views/customerComplaint/api')
  fixture([{ code: 1, value: '类型', subTypes: [{ subCode: 0, value: '分类' }] }])
  const { data } = await findComplaint()
  assert.deepEqual(data, response.data)
  const draft = { complainUserPhone: '001', complainAnnexList: [{ url: '/a' }, { url: '/b' }] }
  const built = complaintPayload(draft, data[0], data[0].subTypes[0])
  assert.equal(complaintPayload(draft, data[0]).complainType, 1)
  assert.equal(complaintPayload({ complainUserPhone: '001' }, data[0]).complainAnnexList, undefined)
  assert.deepEqual(draft.complainAnnexList, [{ url: '/a' }, { url: '/b' }])
  fixture(null)
  const payload = { complainUserPhone: '001', complainType: 0, complainAnnexList: [{ annexUrl: '/a' }, { annexUrl: '/b' }] }
  assert.deepEqual(built, payload)
  await addComplaint(built)
  assert.equal(calls[0].method, 'post')
  assert.equal(calls[0].url, '/iYqueComplaint/addComplaint')
  assert.deepEqual(JSON.parse(calls[0].data), payload)
})

test('H5 detail, group media filter and WeChat links retain the exact request targets', async () => {
  const { getDetail } = await load('views/H5Marketing/api')
  const { getList } = await load('api/category')
  const { getWxTicket, wxLogin } = await load('api/common')
  fixture({ controlType: 2, controlUrl: '/qr' })
  assert.deepEqual((await getDetail('009')).data, response.data)
  await getList(0)
  await getWxTicket('https://example.invalid/entry?x=1&y=2')
  await wxLogin('a', 'user-test')
  assert.deepEqual(calls.map(r => [r.url, r.params]), [
    ['/h5Market/findWeH5MarketById/009', undefined],
    ['/category/findIYqueCategory', { mediaType: 0 }],
    ['/wx-api/ticket/getWxTicket', { url: 'https://example.invalid/entry?x=1&y=2' }],
    ['/auth/wxLogin', { code: 'a', openId: 'user-test' }],
  ])
})

test('投诉处理必须关联原单，附件按处理证据提交且重试不会丢失地址', async () => {
  const { handleComplaint, handlingPayload } = await load('views/customerComplaint/api')
  const draft = { handleContent: '已联系', complainAnnexList: [{ url: '/one' }, { url: '/two' }] }
  const payload = handlingPayload('0002', draft)
  assert.deepEqual(handlingPayload('0002', draft), payload)
  assert.deepEqual(payload, { id: '0002', handleContent: '已联系', complainAnnexList: [
    { annexType: 2, annexUrl: '/one' }, { annexType: 2, annexUrl: '/two' },
  ] })
  fixture(null)
  await handleComplaint(payload)
  assert.equal(calls[0].url, '/iYqueComplaint/handleComplaint')
  assert.deepEqual(JSON.parse(calls[0].data), payload)
})

test('单条与组合发送保留文本、图片、图文和其他素材类型及原顺序', async () => {
  const { messageFor } = await load('views/chat/material')
  const text = { msgtype: 'text', text: { content: '内容' } }
  const link = { msgtype: 'link', title: '标题', link: { desc: '简介', url: 'https://example.invalid', picUrl: '/thumb' } }
  const pic = { msgtype: 'image', image: { picUrl: 'pic-file' }, title: '图片' }
  fixture({ mediaId: 'img-001' })
  const messages = [text, link, pic]
  const group = await Promise.all(messages.map(item => messageFor(item)))
  const single = await Promise.all(messages.map((item, index) => messageFor(item, ['4', '9', '0'][index])))
  assert.deepEqual(group, single)
  assert.deepEqual(group[0], text)
  assert.deepEqual(group[1], { msgtype: 'news', news: {
    title: '标题', desc: '简介', link: 'https://example.invalid', imgUrl: '/test/file/fileView//thumb',
  } })
  assert.deepEqual(group[2], { msgtype: 'image', image: { mediaid: 'img-001' } })
  assert.equal(calls.length, 2)
  assert.equal(calls[0].url, '/iYqueSys/uploadMediaId')
  assert.deepEqual(calls[0].params, { url: '/test/file/fileView/pic-file', type: 'image', name: '图片' })
  const file = { msgtype: 'file', file: { mediaid: 'abc' } }
  assert.deepEqual(await messageFor(file), file)
  fixture(null)
  await assert.rejects(messageFor(pic), /获取素材id失败/)
})

test('上传仍严格校验每个文件的格式、数量和大小，边界不放宽', async () => {
  const { validateFiles } = await load('utils/upload')
  const file = (name, mb = 1) => ({ name, size: mb * 1024 * 1024 })
  const opts = { type: 'image', multiple: true, limit: '9' }
  assert.doesNotThrow(() => validateFiles([file('one.jpg'), file('two.PNG')], opts, 7))
  assert.throws(() => validateFiles([file('one.jpg'), file('two.png')], opts, 8), /最多/)
  assert.throws(() => validateFiles([file('one.jpg'), file('two.png.exe')], opts, 0), /格式/)
  assert.throws(() => validateFiles([file('one.jpg', 2)], opts, 0), /2MB/)
  assert.throws(() => validateFiles([file('one.png', 1)], { ...opts, maxSize: 1 }, 0), /1MB/)
  assert.throws(() => validateFiles([file('one.jpeg')], { ...opts, format: ['png'] }, 0), /格式/)
  assert.throws(() => validateFiles([file('one.mp4', 100)], { type: 'video' }, 0), /100MB/)
  assert.throws(() => validateFiles([file('one.pdf', 50)], { type: 'file' }, 0), /50MB/)
  assert.doesNotThrow(() => validateFiles([file('one.docx')], { type: 'file' }, 0))
  assert.doesNotThrow(() => validateFiles([file('one.xyz')], { format: ['*'] }, 0))
})
