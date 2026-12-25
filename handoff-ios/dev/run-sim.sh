#!/bin/sh
# 给 App 开发用的模拟后台：两张卡，加上照 A 版效果图的样例短信和通话。只在本机开，数据每次重来。
#   handoff-ios/dev/run-sim.sh           启动，打印一条配对链接；Ctrl-C 停
#   handoff-ios/dev/run-sim.sh single    只启动主号，所有样例短信和通话都归主号
#   handoff-ios/dev/run-sim.sh link      已经启动时，再要一条配对链接（一条只能用一次，10 分钟内有效）
#   handoff-ios/dev/run-sim.sh host      模拟模组的电话改由本机登记 IMS 来打（-host-voice），可再跟 single
#   handoff-ios/dev/run-sim.sh host evs  同上，再带上 EVS（32 kHz）。EVS 的库自己编，不在仓库里，
#                                        位置用 CGO_LDFLAGS=-L<目录> 给
set -eu
cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
usage='用法：run-sim.sh [host [evs]] [single|link]'
data=.cache/sim-app web=http://127.0.0.1:9191 jar=.cache/sim-app/cookies

host_voice= evs=
if [ "${1:-}" = host ]; then
	host_voice=1
	shift
	if [ "${1:-}" = evs ]; then
		evs=1
		export HAOBOT_HOST_VOICE_QUALITY=evs
		shift
	fi
fi

call() { # 方法 路径 [内容]
	curl -fsS -b "$jar" -c "$jar" -X "$1" ${3:+-H "Content-Type: application/json" -d "$3"} "$web$2"
}

link() {
	code=$(call POST /api/app/pairing | sed 's/.*"code":"\([0-9a-f]*\)".*/\1/')
	echo "phonehandoff://pair?server=http%3A%2F%2F127.0.0.1%3A9191&code=$code"
}

case "${1:-}" in
	"") modules=2; last_card=866000000001002 ;;
	single) modules=1; last_card=866000000001001 ;;
	link) [ -z "$host_voice" ] || { echo "$usage" >&2; exit 2; }; link; exit ;;
	*) echo "$usage" >&2; exit 2 ;;
esac
voices=
if [ -n "$host_voice" ]; then
	voices=sim0
	[ "$modules" -eq 1 ] || voices=sim0,sim1
fi
curl -s -o /dev/null "$web" && { echo "9191 端口已经有程序在用" >&2; exit 1; }

. scripts/env.sh
rm -rf "$data"
mkdir -p "$data/recordings"
go build ${evs:+-tags evs} -o .cache/haobot-sim ./cmd/haobot-agent
.cache/haobot-sim serve -transport sim -sim-assistant -sim-devices "$modules" -sim-control 127.0.0.1:9192 \
	${voices:+-host-voice "$voices"} \
	-tls=false -listen 127.0.0.1 -port 9191 -data "$data" >"$data/log" 2>&1 &
server=$!
trap 'kill $server 2>/dev/null' EXIT INT TERM
until curl -fs -o /dev/null "$web/api/session"; do kill -0 $server; sleep 0.2; done

password=$(sed -n 's/.*Web 登录密码：//p' "$data/log")
if [ -n "$evs" ]; then # the phones at the other end have EVS too
	until curl -fsS -o /dev/null -X POST http://127.0.0.1:9192/devices/sim0/ims-evs 2>/dev/null; do kill -0 $server; sleep 0.2; done
fi
call POST /api/login "{\"password\":\"$password\"}" >/dev/null
until call GET /api/status | grep -q "$last_card"; do sleep 0.5; done
call PATCH /api/devices/866000000001001 '{"name":"主号"}' >/dev/null
if [ "$modules" -eq 2 ]; then
	call PATCH /api/devices/866000000001002 '{"name":"副号"}' >/dev/null
fi
call POST /api/contacts '{"name":"张师傅","number":"13900000003"}' >/dev/null
call POST /api/contacts '{"name":"老王","number":"13900000004"}' >/dev/null
call POST /api/contacts '{"name":"物业服务中心","number":"02012345678"}' >/dev/null
python3 -I - "$data/recordings/sample.wav" <<'PY'
import math, struct, sys, wave
with wave.open(sys.argv[1], "wb") as w:
    w.setnchannels(1); w.setsampwidth(2); w.setframerate(8000)
    for i in range(8000 * 6):
        w.writeframes(struct.pack("<h", int(6000 * math.sin(i * (2 + i // 8000) / 25))))
PY
sqlite3 -bail -cmd ".parameter set @other_card '$last_card'" "$data/haobot.db" <handoff-ios/dev/seed.sql
echo "模拟后台：$web"
echo "来一条短信：curl -d '{\"from\":\"95555\",\"text\":\"【招商银行】验证码384921，5分钟内有效\"}' -H 'Content-Type: application/json' http://127.0.0.1:9192/devices/sim0/sms"
echo "配对链接："
link
wait $server