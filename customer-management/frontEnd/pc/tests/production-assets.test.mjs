import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { cpSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { test } from 'node:test'
import vue from '@vitejs/plugin-vue'
import { createServer } from 'vite'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'

test('手机文件预览只传格式，图标不会收到空样式属性', async t => {
  const server = await createServer({
    configFile: false, cacheDir: 'node_modules/.vite-tests-phone-file',
    server: { middlewareMode: true, watch: null, hmr: false, ws: false },
    resolve: { alias: { '@': resolve('src') } },
    optimizeDeps: { noDiscovery: true }, plugins: [vue()],
  })
  t.after(() => server.close())
  const { default: page } = await server.ssrLoadModule('/src/components/PhoneChatList.vue')
  const app = createSSRApp(page, { list: [{ msgtype: 'file', file: { fileUrl: '/download.docx' } }] })
  const icons = []
  app.component('PhoneInterface', { inheritAttrs: false, setup(_, { slots }) { return () => slots.default() } })
  app.component('SvgIcon', {
    props: ['icon'],
    setup({ icon }, { attrs }) {
      icons.push([icon, Object.keys(attrs)])
      return () => icon
    },
  })
  assert.match(await renderToString(app), /download\.docx/)
  assert.deepEqual(icons, [['user', []], ['word', []]])
})

test('真实生产包的样式、按需入口和脚本体积', async t => {
  // 在独立副本构建，避免生成的声明和资源污染开发目录或其它测试。
  const project = mkdtempSync(join(tmpdir(), 'pc-production-'))
  t.after(() => rmSync(project, { recursive: true, force: true }))
  for (const file of ['src', 'public', 'index.html', 'package.json', 'tsconfig.json',
    'tsconfig.app.json', 'tsconfig.node.json', 'sys.config.ts', 'vite.config.ts', 'vite.config.svg.ts']) {
    cpSync(file, join(project, file), { recursive: true })
  }
  symlinkSync(resolve('node_modules'), join(project, 'node_modules'), 'junction')
  const result = spawnSync(process.execPath, [resolve('node_modules/vite/bin/vite.js'), 'build', '--manifest'], {
    cwd: project, encoding: 'utf8', timeout: 120000, maxBuffer: 4 * 1024 * 1024,
  })
  const log = result.stdout + result.stderr
  assert.equal(result.status, 0, result.error?.message || log)
  const dist = join(project, 'dist')
  const manifest = JSON.parse(readFileSync(join(dist, '.vite/manifest.json'), 'utf8'))
  await t.test('编译不遗留弃用语法、无效资源、循环分包或重复加载', () => {
    const notices = log.split('\n').filter(line => /warning|deprecated|didn't resolve|circular chunk|\(!\)/i.test(line))
    assert.deepEqual(notices, [])
  })
  await t.test('每个脚本实际体积均在默认 500 kB 内', () => {
    const oversized = Object.values(manifest).filter(({ file }) =>
      file.endsWith('.js') && statSync(join(dist, file)).size > 500000).map(x => x.file)
    assert.deepEqual(oversized, [])
  })
  await t.test('深层样式保留原来的同节点、直接子元素和后代关系', () => {
    const dir = join(dist, 'assets/css')
    const css = readdirSync(dir).filter(name => name.endsWith('.css'))
      .map(name => readFileSync(join(dir, name), 'utf8')).join('\n')
      .replace(/\[data-v-[a-f0-9]+\]/g, '[scope]')
      .replace(/\[scope\](\.[\w.-]+)/g, '$1[scope]')
    for (const expected of [
      '.sidebar-container[scope] .el-menu-item.is-active{',
      '.page-wrap[scope]>.el-loading-mask{',
      '.CacheElTabs.el-tabs--top[scope]>.el-tabs__header{',
      '.detail-form[scope] .el-input.is-disabled .el-input__inner',
      '.PhoneInterface[scope] .el-scrollbar__view{',
      '.query-wrap[scope] .el-input,',
      '.uploader[scope] .el-upload{',
      '[scope] .el-button.is-text.is-disabled{',
      '.el-button:not(.el-button--small,.el-button--large){padding:9px 19px',
    ]) assert.ok(css.includes(expected), expected)
  })
  await t.test('登录页不预载工作台、助手、活码、文件预览和报表', () => {
    const initial = new Set()
    function visit(key) {
      if (initial.has(key)) return
      initial.add(key)
      for (const child of manifest[key].imports || []) visit(child)
    }
    visit('index.html')
    // Vue 插件可能给被工作台直接引用的对话框生成带哈希的共享入口。
    const dialog = manifest['src/components/AiChat.vue']?.imports.find(key => manifest[key].name === 'AiChatDialog')
    assert.ok(dialog, 'AiChat 必须能使用原对话框')
    assert.equal(manifest[dialog].isDynamicEntry, true)
    assert.ok(!initial.has(dialog))
    assert.ok(statSync(join(dist, manifest[dialog].file)).size > 0)
    for (const name of ['views/system/login/index', 'layout/index', 'components/AiChat',
      'views/liveCode/index', 'views/groupCode/index',
      'components/PhoneChatList', 'components/ChartBar', 'components/ChartLine']) {
      const key = 'src/' + name + '.vue'
      assert.equal(manifest[key]?.isDynamicEntry, true, key)
      assert.ok(!initial.has(key), key)
      assert.ok(statSync(join(dist, manifest[key].file)).size > 0, key)
    }
  })
})
