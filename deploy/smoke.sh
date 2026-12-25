#!/bin/sh
set -eu

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
    echo "用法: sh deploy/smoke.sh <镜像名>" >&2
    exit 2
fi
IMG=$1
check=1

fail() {
    if [ "$check" -eq 5 ] && docker container inspect "$name" >/dev/null 2>&1; then
        docker logs "$name" 2>&1 | sed 's/\(首次启动，已生成 Web 登录密码：\).*/\1[已隐藏]/' >&2 || :
    fi
    echo "smoke: 第 ${check} 项失败：$*" >&2
    exit 1
}

# 提前确定容器名，即使 docker run 被中断也能清理本次容器。
work=$(mktemp -d "${TMPDIR:-/tmp}/phone-handoff-smoke.XXXXXXXXXX") || fail "无法创建临时目录"
name=${work##*/}
cleanup() {
    docker rm -fv "$name" >/dev/null 2>&1 || :
    rmdir "$work"
}
trap cleanup 0
trap 'fail "收到中断信号"' HUP INT TERM

run() {
    docker run --platform linux/amd64 --pull=never --name "$name" "$@"
}

run --rm "$IMG" version || fail "镜像 version 命令未成功"

check=2
zone=$(run --rm --entrypoint sh "$IMG" -c 'date "+%Z %z"') || fail "无法读取时区"
[ "$zone" = 'CST +0800' ] || fail "期望时区 CST +0800，实际为 $zone"

check=3
libs=$(run --rm --entrypoint sh "$IMG" -c 'ldd /usr/local/bin/haobot-agent') || fail "ldd 执行失败"
case "$libs" in
    *libusb-1.0.so*) ;;
    *) fail "ldd 输出中缺少 libusb-1.0.so" ;;
esac
if printf '%s\n' "$libs" | grep -q 'libusb-1\.0\.so.*not found'; then
    fail "ldd 报告 libusb-1.0.so 未找到"
fi

check=4
script_dir=$(CDPATH= cd -P "$(dirname "$0")" && pwd -P) || fail "无法定位脚本目录"
config=$(TAG=x DATA_DIR=/tmp/x HOST_VOICE= docker compose -f "$script_dir/compose.yaml" config) || fail "compose 配置无效"
printf '%s\n' "$config" | grep -q 'HAOBOT_HOST_VOICE: ""' || fail "HOST_VOICE 为空时 compose 没有把主机通话关掉"

check=5
if ! result=$(run -d --cap-drop ALL --security-opt no-new-privileges:true \
    --memory 512m --pids-limit 256 -p 127.0.0.1:19081:9081 "$IMG" 2>&1); then
    case "$result" in
        *"already allocated"*|*"address already in use"*|*"Only one usage"*)
            fail "宿主机端口 127.0.0.1:19081 已被占用" ;;
        *) fail "容器启动失败：$result" ;;
    esac
fi

deadline=$(( $(date +%s) + 30 ))
code=000
while [ "$code" != 200 ]; do
    remaining=$(( deadline - $(date +%s) ))
    [ "$remaining" -gt 0 ] || fail "/api/session 在 30 秒内未返回 200（最后状态码 $code）"
    code=$(curl -sk --noproxy '*' --max-time "$remaining" -o /dev/null -w '%{http_code}' \
        https://127.0.0.1:19081/api/session) || code=000
    [ "$code" = 200 ] || sleep 1
done
docker logs "$name" 2>&1 | grep -Fq 'haobot-agent started' || fail "日志中缺少 haobot-agent started"
docker rm -fv "$name" >/dev/null || fail "无法删除烟测容器"

echo 'smoke: all checks passed'
