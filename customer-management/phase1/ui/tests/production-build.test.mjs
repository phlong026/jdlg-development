import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('..', import.meta.url))

test('独立管理端生产包', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'phase1-build-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const result = spawnSync(process.execPath, [
    'node_modules/vite/bin/vite.js', 'build', '--outDir', dir, '--manifest', '--emptyOutDir',
  ], { cwd: root, encoding: 'utf8', timeout: 120_000 })
  const log = result.stdout + result.stderr
  assert.equal(result.status, 0, result.error?.message || log)
  const assets = JSON.parse(readFileSync(join(dir, '.vite/manifest.json'), 'utf8'))

  await t.test('没有编译、重复导入、循环依赖或体积告警', () => {
    assert.doesNotMatch(log, /warning|deprecated|didn't resolve|circular chunk|\(!\)/i)
  })
  await t.test('所有脚本均在默认 500 kB 内，入口和依赖均可读取', () => {
    assert.ok(assets['index.html']?.isEntry)
    const scripts = Object.values(assets).filter(asset => asset.file.endsWith('.js'))
    assert.ok(scripts.length)
    for (const asset of scripts) {
      const bytes = statSync(join(dir, asset.file)).size
      assert.ok(bytes > 0 && bytes <= 500_000, asset.file + ' ' + bytes + ' bytes')
      for (const key of [...(asset.imports ?? []), ...(asset.dynamicImports ?? [])]) {
        assert.ok(assets[key], '缺少依赖 ' + key)
      }
    }
  })
})
