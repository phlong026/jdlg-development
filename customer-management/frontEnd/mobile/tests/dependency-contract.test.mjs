import assert from 'node:assert/strict'
import { readFileSync, mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { spawnSync } from 'node:child_process'
import test from 'node:test'

const manifest = JSON.parse(readFileSync('package.json'))
const lock = JSON.parse(readFileSync('package-lock.json'))

test('the SVG build has its own optimizer and no legacy icon or posthtml chain', () => {
  assert.ok(manifest.devDependencies.svgo)
  assert.equal(manifest.dependencies.svgo, undefined)
  for (const name of ['vite-plugin-svg-icons', 'svg-baker', 'posthtml-svg-mode']) {
    assert.equal(Object.keys(lock.packages).some(path => path.endsWith('node_modules/' + name)), false, name)
  }
})

test('the app and the build config are both type-checked even without an incremental cache', () => {
  const config = JSON.parse(readFileSync('tsconfig.json'))
  assert.deepEqual(config.references.map(item => item.path).sort(), ['./tsconfig.app.json', './tsconfig.node.json'])
  assert.equal(manifest.scripts['type-check'], 'vue-tsc --build --force')
  assert.ok(manifest.scripts.build.includes('type-check') || manifest.scripts.prebuild?.includes('type-check'))
})

test('真实项目严格模式拒绝隐式参数、错误的业务状态及不存在的模板属性', t => {
  const dir = mkdtempSync(join(process.cwd(), 'node_modules', '.negative-types-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const config = join(dir, 'tsconfig.json')
  writeFileSync(config, JSON.stringify({
    extends: resolve('tsconfig.app.json'),
    files: ['negative.ts', 'negative.vue', 'negative.js'],
    compilerOptions: { tsBuildInfoFile: join(dir, 'fixture.tsbuildinfo') },
  }))
  writeFileSync(join(dir, 'negative.ts'), `import request from '@/utils/request'
import { save } from '@/views/customerSea/api'
import { getDetail } from '@/views/H5Marketing/api'
function bad(value) { return value }
request.delt('/should-not-exist')
save({ id: '004', currentState: 3 })
getDetail(['ambiguous'])
`)
  writeFileSync(join(dir, 'negative.js'), 'export function implicitJS(value) { return value }')
  writeFileSync(join(dir, 'negative.vue'), `<script setup lang="ts">
import { ref } from 'vue'
import type { H5Market } from '@/views/H5Marketing/api'
const market = ref<H5Market>({})
</script>
<template>{{ market.nonexistentProperty }}</template>`)
  const result = spawnSync(process.execPath, [
    resolve('node_modules/vue-tsc/bin/vue-tsc.js'), '--project', config, '--pretty', 'false',
  ], { encoding: 'utf8', timeout: 90_000 })
  assert.ifError(result.error)
  assert.notEqual(result.status, 0)
  const diagnostics = result.stdout.split('\n').filter(line => line.includes('error TS'))
  assert.equal(diagnostics.length, 6, result.stdout + result.stderr)
  for (const [file, line, code] of [
    ['negative.ts', 4, 7006], ['negative.ts', 5, 2551], ['negative.ts', 6, 2322],
    ['negative.ts', 7, 2345], ['negative.vue', 6, 2339], ['negative.js', 1, 7006],
  ]) {
    assert.ok(diagnostics.some(d => d.includes(file + '(' + line + ',') && d.includes('TS' + code + ':')), result.stdout)
  }
})
