#!/usr/bin/env bash
# Use the same native compiler as the installed WeChat DevTools on Apple Silicon.
set -euo pipefail

cd "${RUNNER_TEMP:?}"
image=wechat-devtools.dmg
mount=$(mktemp -d "$RUNNER_TEMP/wechat.XXXXXXXX")
curl --proto '=https' --proto-redir '=https' --fail --location --silent --show-error \
  --connect-timeout 15 --max-time 180 --retry 2 -o "$image" \
  'https://dldir1.qq.com/WechatWebDev/release/be1ec64cf6184b0fa64091919793f068/wechat_devtools_2.02.2612020_darwin_arm64.dmg'
echo "674d2c6e38d02165482dfcfe6f8c0a9e8037de71e12829f44b8e048321f92fe6  $image" | shasum -a 256 -c -
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$image"
trap 'hdiutil detach -quiet "$mount"' EXIT
cp "$mount/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc" wcc
echo 'fe68693633eb7dae1c01cf20b37d0daa2436bc20ce9e6b575015890f0c3cb15d  wcc' | shasum -a 256 -c -
test -x wcc
