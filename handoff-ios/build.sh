#!/bin/sh
set -eu
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
cd "$(dirname "$0")"
exec xcodebuild -project Handoff.xcodeproj -scheme Handoff -configuration Debug \
  -destination 'generic/platform=iOS Simulator' -derivedDataPath ../.cache/xcode build $(dev/version.sh) "$@"
