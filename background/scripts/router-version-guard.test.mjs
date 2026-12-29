// Retain the patch level recorded by 240e275e across release-branch merges.
// This checks the manifest, lockfile and installed graph, not external advisories.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const json = name => JSON.parse(readFileSync(new URL('../' + name, import.meta.url), 'utf8'));

test('后台路由保持已验证的补丁版本，依赖声明、锁文件与安装结果一致', () => {
  const locked = json('package-lock.json').packages;
  const pinned = json('package.json').dependencies['react-router-dom'];
  assert.equal(locked[''].dependencies['react-router-dom'], pinned);
  for (const name of ['react-router', 'react-router-dom']) {
    const version = locked['node_modules/' + name].version;
    assert.match(version, /^\d+\.\d+\.\d+$/);
    const [major, minor, patch] = version.split('.').map(Number);
    assert.ok(major > 7 || major === 7 && (minor > 18 || minor === 18 && patch >= 7), name + ' regressed to ' + version);
    assert.equal(version, pinned);
    assert.equal(json('node_modules/' + name + '/package.json').version, version);
  }
});
