import { test } from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../', import.meta.url))

test('强制构建检查 JS、TS、Vue 模板和 Vite 配置，保留会话可空字段约束', t => {
  // 复用实际项目引用和 include，避免为反例单独开启 checkJs 而掩盖配置退化。
  const dir = mkdtempSync(join(root, 'tests', '.pc-type-check-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  for (const name of ['tsconfig.json', 'tsconfig.app.json', 'tsconfig.node.json']) {
    copyFileSync(join(root, name), join(dir, name))
  }
  mkdirSync(join(dir, 'src'))
  copyFileSync(join(root, 'src/api/aiTypes.ts'), join(dir, 'src/aiTypes.ts'))

  function check(invalid) {
    writeFileSync(join(dir, 'src/list.js'), `/** @type {number} */
export const count = ${invalid ? '"3"' : '3'}`)
    writeFileSync(join(dir, 'src/detail.ts'), `import type { Conversation } from './aiTypes'
export const message = (x: Conversation): string => x.lastMessage${invalid ? '' : " ?? ''"}`)
    writeFileSync(join(dir, 'src/Chat.vue'), `<script setup lang="ts">
import type { Conversation } from './aiTypes'
defineProps<{ chat: Conversation }>()
</script>
<template>{{ chat.${invalid ? 'missingChatTitle' : 'title'} }}</template>`)
    writeFileSync(join(dir, 'vite.config.ts'), `export const port: number = ${invalid ? '"2024"' : '2024'}`)
    const result = spawnSync(process.execPath, [
      join(root, 'node_modules/vue-tsc/bin/vue-tsc.js'), '--build', '--force', '--pretty', 'false',
    ], { cwd: dir, encoding: 'utf8', timeout: 120_000 })
    assert.ifError(result.error)
    return { status: result.status, log: result.stdout + result.stderr }
  }

  const valid = check(false)
  assert.equal(valid.status, 0, valid.log)
  const invalid = check(true)
  assert.notEqual(invalid.status, 0)
  const errors = invalid.log.split('\n')
  for (const [file, code] of [
    ['list.js', 'TS2322'], ['detail.ts', 'TS2322'], ['Chat.vue', 'TS2339'], ['vite.config.ts', 'TS2322'],
  ]) {
    assert.ok(errors.some(line => line.includes(file + '(') && line.includes(code)), invalid.log)
  }
  assert.ok(invalid.log.includes('missingChatTitle'), invalid.log)
})
