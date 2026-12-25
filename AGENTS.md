# 给 AI 编程助手的说明

这个仓库是 [haobot](https://github.com/f0rmatting/haobot)（MIT）的二次开发版本：Go 后端连接 Quectel EC20 模组收发短信、接打电话，外加一个原生 iOS App。和上游的每一处改动记在 `FORK.md`，改上游文件时同步更新它。

## 目录

- `cmd/haobot-agent/`、`internal/agent/`：后端（Go 1.27+，SQLite）。
- `internal/agent/{qmi,imsnet,sipnet,ims,aka,media,opus,simims}/`：主机直连 IMS 高清语音与短信（QMI 数据连接、用户态网络栈、SIP/IMS 登记、AKA 鉴权、AMR/Opus 编解码、模拟 IMS 核心网）。
- `ui/`：网页管理后台（React）。构建产物已提交在 `internal/agent/web/dist/`，Go 构建不需要 Node；改了 `ui/` 才需要 `make ui`（要 pnpm）。
- `handoff-ios/`：iOS App。`Handoff/` 是 SwiftUI 界面，`HandoffKit/` 是可单测的 Swift 包，`HandoffUITests/` 是 UI 测试，`dev/` 是开发脚本。
- `deploy/`：群晖 NAS 的 Docker 部署。
- `internal/agent/apns/`、`handoff-ios/HandoffNotify/`、`handoff-ios/HandoffCode/`：苹果推送（只在 `callkit` 分支）：后端加密发送，手机上解密通知、展开验证码。

## 常用命令

```sh
brew install libusb pkg-config opencore-amr vo-amrwbenc opus   # macOS 依赖
make build                       # 后端，产出 bin/haobot-agent
go test ./...                    # 后端测试
. scripts/env.sh                 # 把 Go 缓存放进仓库的 .cache/，沙箱里也能编译
handoff-ios/build.sh             # App 模拟器构建
handoff-ios/check.sh             # HandoffKit 测试
handoff-ios/dev/run-sim.sh       # 模拟模组后端 + 样例数据，打印配对链接
handoff-ios/dev/run-sim.sh host  # 同上，电话改走本机模拟 IMS 线路
```

`run-sim.sh` 起的后端在 `127.0.0.1:9191`，模拟模组的控制接口在 `127.0.0.1:9192`，可以往里注入短信，例如：

```sh
curl -d '{"from":"95555","text":"【银行】验证码123456"}' -H 'Content-Type: application/json' http://127.0.0.1:9192/devices/sim0/sms
```

## 约定

- 不要提交 `.cache/`、`bin/`、`handoff-ios/Config/Local.xcconfig`、数据库、录音、证书和备份（`.gitignore` 已经排除）。
- 绝对不要提交任何 3GPP EVS 参考实现源码或编译产物（`libevsshim.*` 与含 EVS 的镜像包已被 `.gitignore` 排除）；需要 EVS 时按 `deploy/README.md` 自行构建。
- 测试和截图只用假号码（如 `138 0000 1001`、`139 0000 0002`）和占位 IMEI（`866000000001001`）。不要把真实号码、短信、域名或内网地址写进代码、测试或文档。
- 只用语音和短信，不要让模组自动打开数据连接（不用 SIM 卡流量）。唯一的例外是用户手动点「下载彩信」，这时短暂打开彩信 APN，用完就关。主机 IMS 走运营商专用的 `ims` 承载，不走普通流量。
- 真机配对只接受 HTTPS 加域名；`http://127.0.0.1` 只在 Debug 版本允许。
- 界面文案是中文，口语化、简短。
