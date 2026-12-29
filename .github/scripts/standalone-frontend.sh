#!/usr/bin/env bash
# Run from the application directory. The PC "test" script starts a dev server.
set -euo pipefail
logs=$(mktemp -d)
trap 'rm -f "$logs/tests" "$logs/build" "$logs/checked-build"; rmdir "$logs"' EXIT

# Older Arborist installs unreachable Sharp WASM dependencies even on ARM64.
# The same issue can leave npm ls with exit code zero and a nonempty problems list.
node --input-type=module - "$(npm --version)" <<'JS'
import assert from 'node:assert/strict'
const [major, minor] = process.argv[2].split('.').map(Number)
assert.ok(major > 11 || (major === 11 && minor >= 13), 'Use npm >= 11.13.0. CI uses 11.15.0.')
JS

npm ci --engine-strict --strict-peer-deps
npm ls --all --json | node --input-type=module -e '
  import assert from "node:assert/strict"
  import { readFileSync } from "node:fs"
  const tree = JSON.parse(readFileSync(0, "utf8"))
  assert.deepEqual(tree.problems ?? [], [])
'
npm audit --include=dev --audit-level=low
npm audit --omit=dev --audit-level=low
npm run type-check
app=${PWD##*/}
case "$app" in
  pc) minimum=180 ;;
  mobile)
    minimum=32
    node node_modules/eslint/bin/eslint.js . --max-warnings=0
    ;;
  ui) minimum=5 ;;
  *) echo 'Run inside pc, mobile or ui' >&2; exit 1 ;;
esac
if [[ "$app" == pc || "$app" == mobile ]]; then
  node node_modules/vue-tsc/bin/vue-tsc.js --noEmit --allowJs --checkJs -p tsconfig.app.json --pretty false
fi

node --test --test-reporter=tap tests/*.test.mjs | tee "$logs/tests"
# Node also succeeds when a test is skipped, marked TODO or not discovered.
node --input-type=module - "$logs/tests" "$minimum" <<'JS'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
const lines = readFileSync(process.argv[2], 'utf8').split('\n')
const count = key => Number(lines.find(line => line.startsWith('# ' + key + ' '))?.split(' ')[2])
assert.ok(count('tests') >= Number(process.argv[3]), 'incomplete regression suite')
assert.equal(count('pass'), count('tests'))
for (const key of ['fail', 'cancelled', 'skipped', 'todo']) assert.equal(count(key), 0, key)
JS

npm run build 2>&1 | tee "$logs/build"
if [[ "$app" == pc ]]; then
  npm run build-check 2>&1 | tee "$logs/checked-build"
fi
if grep -Ei "warning|deprecated|didn't resolve|circular chunk|\\(!\\)" "$logs"/*build; then
  exit 1
fi
