#!/bin/sh
# 给 App 开发用的模拟后台：两张卡，加上照 A 版效果图的样例短信和通话。
#   handoff-ios/dev/run-sim.sh          只在本机开，数据每次重来；打印一条配对链接；Ctrl-C 停
#   handoff-ios/dev/run-sim.sh single   只启动主号，所有样例短信和通话都归主号
#   handoff-ios/dev/run-sim.sh link     已经启动时，再要一条配对链接（一条只能用一次，10 分钟内有效）
#   handoff-ios/dev/run-sim.sh lan      测试版真机用的「测试号小助」：网页开在 Mac 的局域网地址（en0），
#                                       数据放 .cache/sim-lan，重启不清空（苹果推送密钥放一次就行）；
#                                       打印配对链接和网页登录密码。控制口仍只在本机。
#   handoff-ios/dev/run-sim.sh lan link 同上，再要一条配对链接
#   handoff-ios/dev/run-sim.sh host     模拟模组的电话改由本机登记 IMS 来打（-host-voice），可以再跟 single，
#                                       也可以放在 lan 后面；启动后几秒内日志里有「sim0：主机已登记 IMS」
#   handoff-ios/dev/run-sim.sh host evs 同上，再带上 EVS（32 kHz）。EVS 的库自己编，不在仓库里，
#                                       位置用 CGO_LDFLAGS=-L<目录> 给
set -eu
cd "$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
usage='用法：run-sim.sh [lan] [host [evs]] [single|link]'

lan=
data=.cache/sim-app host=127.0.0.1
if [ "${1:-}" = lan ]; then
	lan=1
	shift
	umask 077 # 这份数据留着，里面有网页登录密码和登录凭据
	data=.cache/sim-lan
	host=$(ipconfig getifaddr en0) || { echo 'en0 没有 IPv4 地址：Mac 连上家里的网络后再试' >&2; exit 1; }
fi
web=http://$host:9191 jar=$data/cookies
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
	echo "phonehandoff://pair?server=http%3A%2F%2F$host%3A9191&code=$code"
}

case "${1:-}" in
	"") modules=2; last_card=866000000001002 ;;
	single) [ -z "$lan" ] || { echo "$usage" >&2; exit 2; }; modules=1; last_card=866000000001001 ;;
	link) [ -z "$host_voice" ] || { echo "$usage" >&2; exit 2; }; link; exit ;;
	*) echo "$usage" >&2; exit 2 ;;
esac
voices=
if [ -n "$host_voice" ]; then
	voices=sim0
	[ "$modules" -eq 1 ] || voices=sim0,sim1
fi
for address in "$web" http://127.0.0.1:9191 http://127.0.0.1:9192; do
	curl -s -o /dev/null "$address" && { echo "${address##*:} 端口已经有程序在用" >&2; exit 1; }
done

. scripts/env.sh
fresh=1
if [ -n "$lan" ] && [ -f "$data/haobot.db" ]; then
	fresh=
else
	rm -rf "$data"
fi
mkdir -p "$data/recordings"
go build ${evs:+-tags evs} -o .cache/haobot-sim ./cmd/haobot-agent
.cache/haobot-sim serve -transport sim -sim-assistant -sim-devices "$modules" -sim-control 127.0.0.1:9192 \
	${voices:+-host-voice "$voices"} \
	-tls=false -listen "$host" -port 9191 -data "$data" >"$data/log" 2>&1 &
server=$!
trap 'kill $server 2>/dev/null' EXIT INT TERM
until curl -fs -o /dev/null "$web/api/session"; do kill -0 $server; sleep 0.2; done

if [ -n "$fresh" ]; then
	password=$(sed -n 's/.*Web 登录密码：//p' "$data/log")
	(umask 077; printf '%s\n' "$password" >"$data/password")
else
	password=$(cat "$data/password")
fi
if [ -n "$evs" ]; then # the phones at the other end have EVS too
	until curl -fsS -o /dev/null -X POST http://127.0.0.1:9192/devices/sim0/ims-evs 2>/dev/null; do kill -0 $server; sleep 0.2; done
fi
call POST /api/login "{\"password\":\"$password\"}" >/dev/null
until call GET /api/status | grep -q "$last_card"; do sleep 0.5; done
if [ -n "$fresh" ]; then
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
fi
echo "模拟后台：$web"
[ -z "$lan" ] || echo "网页登录密码：$password"
echo "来一条短信：curl -d '{\"from\":\"95555\",\"text\":\"【招商银行】验证码384921，5分钟内有效\"}' -H 'Content-Type: application/json' http://127.0.0.1:9192/devices/sim0/sms"
echo "配对链接："
link
wait $server
