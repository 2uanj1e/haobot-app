#!/bin/sh
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
cd "$(dirname "$0")"
xcodebuild -project Handoff.xcodeproj -scheme Handoff -configuration Debug \
  -destination 'generic/platform=iOS Simulator' -derivedDataPath ../.cache/xcode build $(dev/version.sh) "$@"
# 验证码通知的展开界面只用到 UserNotificationsUI 的协议，不引用它的符号，链接器会把这个框架丢掉。
# 少了它，iOS 一启动这个扩展就崩，长按通知只剩系统自带的样子。
code=../.cache/xcode/Build/Products/Debug-iphonesimulator/Handoff.app/PlugIns/HandoffCode.appex
if ! xcrun otool -L "$code"/HandoffCode* | grep -q UserNotificationsUI.framework; then
	echo '验证码通知的展开界面没有链接 UserNotificationsUI，装到手机上会一启动就崩。' >&2
	exit 1
fi
