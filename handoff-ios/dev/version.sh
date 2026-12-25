#!/bin/sh
# 打印这次编译用的版本号，给 xcodebuild 当参数：0.2.193 的前两段在 Config/Base.xcconfig 里，
# 有大改动时手工加；第三段是提交数，每次更新自动变大。
set -eu
cd "$(dirname "$0")/.."
base=$(sed -n 's/^MARKETING_VERSION = //p' Config/Base.xcconfig)
commits=$(git rev-list --count HEAD)
echo "MARKETING_VERSION=$base.$commits CURRENT_PROJECT_VERSION=$commits"
