#!/bin/sh
# 只检查 App 的代码能不能编译，几秒钟，不用 Xcode 工程和模拟器，Codex 的沙箱里也能跑。真正的编译用 build.sh。
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"; c="$root/.cache/swift-ios"
export CLANG_MODULE_CACHE_PATH="$c/clang" SWIFTPM_MODULECACHE_OVERRIDE="$c/mod"
sdk="$(xcrun --sdk iphonesimulator --show-sdk-path)" target=arm64-apple-ios18.0-simulator
xcrun swift build --disable-sandbox --package-path "$root/handoff-ios/HandoffKit" --scratch-path "$c/build" \
  --cache-path "$c/cache" --config-path "$c/config" --security-path "$c/security" --triple "$target" --sdk "$sdk"
find "$root/handoff-ios/Handoff" -name '*.swift' -print0 | xargs -0 xcrun swiftc -typecheck -disable-sandbox \
  -swift-version 6 -default-isolation MainActor -D DEBUG -parse-as-library -sdk "$sdk" -target "$target" \
  -I "$c/build/out/Products/Debug-iphonesimulator" -module-cache-path "$c/mod"
