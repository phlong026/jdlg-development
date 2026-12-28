import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { runnerImport } from 'vite'
import { createApp, camelize, capitalize } from 'vue'
import { parse } from 'vue/compiler-sfc'

test('管理端所有模板控件、加载指令和消息服务都已注册', async () => {
  const entry = fileURLToPath(new URL('../src/element.ts', import.meta.url))
  const { module } = await runnerImport(entry)
  const app = createApp({}).use(module.default)
  const { descriptor, errors } = parse(readFileSync(new URL('../src/App.vue', import.meta.url), 'utf8'))
  assert.deepEqual(errors, [])
  const tags = new Set()
  function collect(node) {
    if (node.tag?.startsWith('el-')) tags.add(node.tag)
    for (const child of node.children || []) collect(child)
  }
  collect(descriptor.template.ast)
  assert.ok(tags.size > 0)
  for (const tag of tags) assert.ok(app.component(capitalize(camelize(tag))), tag)
  assert.ok(app.directive('loading'))
  assert.equal(typeof app.config.globalProperties.$message?.error, 'function')
})
