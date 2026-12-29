import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('..', import.meta.url))

test('vue-tsc 校验客户版本、可空负责人和模板中的字段名', t => {
  const dir = mkdtempSync(join(root, 'tests', '.customer-types-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  writeFileSync(join(dir, 'tsconfig.json'), JSON.stringify({
    extends: '../../tsconfig.json', include: ['Customer.vue'],
  }))

  function check(version, owner, field) {
    writeFileSync(join(dir, 'Customer.vue'), `<script setup lang="ts">
import type { Customer } from '../../src/api'
const props = defineProps<{ customer: Customer }>()
const version: ${version} = props.customer.version
const owner: ${owner} = props.customer.ownerId
</script>
<template>{{ customer.${field} }} {{ version }} {{ owner }}</template>`)
    const result = spawnSync(process.execPath, [
      'node_modules/vue-tsc/bin/vue-tsc.js', '--noEmit', '--pretty', 'false', '-p', dir,
    ], { cwd: root, encoding: 'utf8', timeout: 120_000 })
    assert.ifError(result.error)
    return { status: result.status, log: result.stdout + result.stderr }
  }

  const valid = check('number', 'string | null', 'name')
  assert.equal(valid.status, 0, valid.log)
  const invalid = check('string', 'string', 'unknownCustomerField')
  assert.notEqual(invalid.status, 0)
  const diagnostics = invalid.log.split('\n')
  for (const [line, code] of [[4, 'TS2322'], [5, 'TS2322'], [7, 'TS2339']]) {
    assert.ok(diagnostics.some(message =>
      message.includes(`Customer.vue(${line},`) && message.includes(code),
    ), invalid.log)
  }
  assert.ok(invalid.log.includes('unknownCustomerField'), invalid.log)
})
