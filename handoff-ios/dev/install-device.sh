#!/bin/sh
# 用法：handoff-ios/dev/install-device.sh [设备 ID]，也可用 DEVICE 指定。
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
cd "$(dirname "$0")/.."

if [ "$#" -gt 1 ]; then
	echo '用法：handoff-ios/dev/install-device.sh [设备 ID]' >&2
	exit 2
fi
if [ ! -f Config/Local.xcconfig ]; then
	echo '请在 Xcode → Settings → Apple Accounts 登录 Apple 账号，在临时 iOS 工程的 Signing & Capabilities 选择 Personal Team，从该工程的 project.pbxproj 复制 DEVELOPMENT_TEAM 的 10 位团队编号，把 DEVELOPMENT_TEAM = 你的团队编号 写入 handoff-ios/Config/Local.xcconfig 后重试。' >&2
	exit 1
fi

# 同一 Wi-Fi 上已配对的手机可能尚未建立调试连接，State 会显示 available (paired)。
filter="Model BEGINSWITH[c] 'iPhone' AND (State BEGINSWITH[c] 'connected' OR State = 'available (paired)')"
requested=${1:-${DEVICE:-}}
if [ -n "$requested" ]; then
	case "$requested" in
		*[!0-9a-fA-F-]*) echo '请使用 xcrun devicectl list devices 显示的设备 ID。' >&2; exit 2 ;;
	esac
	filter="$filter AND (coreDeviceID =[c] '$requested' OR Identifier =[c] '$requested')"
fi

derived_data=../.cache/xcode-device
xcodebuild -project Handoff.xcodeproj -scheme Handoff -configuration Release \
	-destination 'generic/platform=iOS' -allowProvisioningUpdates \
	-derivedDataPath "$derived_data" build $(dev/version.sh)

devices=$(xcrun devicectl list devices --filter "$filter" \
	--hide-default-columns --columns 'CoreDevice ID' --hide-headers)
# 只接收 CoreDevice ID 单列中的 UUID，跳过空列表时 devicectl 打印的说明。
ids=$(printf '%s\n' "$devices" | sed -nE 's/^[[:space:]]*([[:xdigit:]]{8}(-[[:xdigit:]]{4}){3}-[[:xdigit:]]{12})[[:space:]]*$/\1/p')
if [ -z "$ids" ]; then
	echo '没有找到匹配的已配对 iPhone。请核对设备 ID、解锁手机，在 Xcode 中配对，并通过数据线或同一 Wi-Fi 连接。' >&2
	exit 1
fi
if [ "$(printf '%s\n' "$ids" | wc -l)" -gt 1 ]; then
	printf '找到多台已配对的 iPhone。请用 DEVICE=设备ID 或脚本参数指定其中一台。可选的 CoreDevice ID 如下\n%s\n' "$ids" >&2
	exit 1
fi

exec xcrun devicectl device install app --device "$ids" \
	"$derived_data/Build/Products/Release-iphoneos/Handoff.app"
