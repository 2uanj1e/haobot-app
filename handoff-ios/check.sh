#!/bin/sh
# 跑 HandoffKit 的测试。--disable-sandbox 和仓库里的缓存是给 Codex 的沙箱用的。
# 用 Xcode 自带的编译器：命令行工具里的那一套会随机漏掉测试用的宏（TestingMacros not found）。
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"; c="$root/.cache/swift"
export CLANG_MODULE_CACHE_PATH="$c/clang" SWIFTPM_MODULECACHE_OVERRIDE="$c/mod"
exec swift test --disable-sandbox --package-path "$root/handoff-ios/HandoffKit" --scratch-path "$c/build" \
  --cache-path "$c/cache" --config-path "$c/config" --security-path "$c/security" "$@"
