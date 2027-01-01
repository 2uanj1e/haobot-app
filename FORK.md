# 分支说明

`handoff` 的上游基线为 `7196193f32abb9b3b52861f269c4e7fc91532a69`，提交日期为 2026-10-29。沿用上游 MIT 许可证，`LICENSE` 保持原样。

## 接缝清单

| 上游文件 | 改了什么 | 哪个任务 |
| --- | --- | --- |
| `internal/agent/transport/transport.go` | 打开和描述模拟模组的 AT 口，在未知连接方式的提示中列出 `sim`。 | 4 |
| `internal/agent/transport/discover.go` | 发现模拟模组，并按设备名生成 `sim:` 开头的端口标识。 | 4 |
| `internal/agent/transport/reset.go` | 模拟模组收到复位请求时直接返回成功。 | 4 |
| `internal/agent/transport/audio.go` | `OpenAudio` 按设备名打开模拟模组的通话语音口。 | 5 |
| `cmd/haobot-agent/main.go` | 在连接方式说明中列出 `sim`，由 `serve` 注册模拟参数，并在启动设备管理器前启动本机控制接口。 | 6 |
| `internal/agent/notify/config.go` | 登记 Bark 推送渠道、名称、配置及就绪条件。Bark 追加在 `Kinds` 末尾以保留上游渠道的位置。管理页的显示顺序由 `ui/src/components/NotifySettings.tsx` 定义，号码托管 App 排第一，Bark 第二。 | 7 |
| `internal/agent/notify/message.go` | 为通知标记事件类型、通话记录标识和 AI 小结的紧急程度。 | 7 |
| `internal/agent/notify/notifier.go` | 将 Bark 渠道的通知交给 Bark 发送端。 | 7 |
| `internal/agent/settings/settings.go` | 只为三个群机器人读取 Webhook 配置。 | 7 |
| `internal/agent/web/api_notify.go` | 群机器人设置与测试接口只接受三个 Webhook 渠道。 | 7 |
| `internal/agent/settings/settings.go` | 加载通知配置时读取 Bark 设置及本机加密保存的凭据。 | 8 |
| `internal/agent/web/api_notify.go` | 在通知设置应答中加入 Bark 的公开字段，注册保存和测试路由。 | 8 |
| `ui/src/lib/api.ts` | 声明 Bark 设置类型及保存、测试请求。 | 8 |
| `ui/src/components/NotifySettings.tsx` | 将 Bark 放在上游渠道前面，显示配置状态和表单，共用开关、密文输入和结果组件。 | 8 |
| `internal/agent/web/dist/index.html` | 更新内嵌管理页的脚本和样式引用。 | 8、12、16 |
| `internal/agent/web/dist/assets/index-*.js` | 重新构建前端脚本，包含 Bark 设置表单、呼出时自动接入声音及回车拨号检查。 | 8、12、16 |
| `internal/agent/web/dist/assets/index-*.css` | 重新构建包含 Bark 渠道颜色和表单布局的样式。 | 8 |
| `internal/agent/service/calls.go` | 拨号成功后立即打开通话声音通道；已打开的通道在接通时认领通话记录；通话结束后不再关闭声音通道；有声音的通话结束后等模组恢复再拨、再接；上行声音跟着下行走。 | 11、13、14、15、16 |
| `internal/agent/service/assistant.go` | 有声音的通话刚结束时，AI 等模组恢复再接听。 | 14 |
| `internal/agent/service/service.go` | 连接模组后立即打开通话声音通道，之后每次轮询检查它还开着；`Options` 增加测试用的等待时长。 | 13 |
| `internal/agent/service/health_test.go` | 假模组能报告声音通道和 SIM 卡的状态；通话结束后不应关闭声音通道；通话测试里的假模组持续送下行。 | 13、15 |
| `internal/agent/service/assistant_test.go` | 通话测试里的假模组持续送下行。 | 15 |
| `ui/src/components/CallCenter.tsx` | 呼出时保持网页声音连接，等设备的通话出现在状态里，通话结束后断开；麦克风没接上时红字提醒对方听不到。 | 12、16 |
| `ui/src/pages/Calls.tsx` | 正在拨号或通话时，在号码框按回车不会再次拨号。 | 12 |
| `internal/agent/store/store.go` | 迁移数据库时创建已配对手机的表。 | 第 2 阶段任务 1 |
| `internal/agent/web/server.go` | 保存内存配对码，登记手机接口，按 Bearer 请求头进入手机鉴权。 | 第 2 阶段任务 1 |
| `ui/src/pages/Settings.tsx` | 在「通用」中显示手机 App 卡片。 | 第 2 阶段任务 1 |
| `ui/package.json` | 添加配对二维码生成库 `qrcode-generator` 2.0.4。 | 第 2 阶段任务 1 |
| `ui/pnpm-lock.yaml` | 锁定二维码生成库版本。 | 第 2 阶段任务 1 |
| `internal/agent/web/dist/index.html` | 引用重新构建的管理页脚本和样式。 | 第 2 阶段任务 1 |
| `internal/agent/web/dist/assets/index-*.js` | 构建包含手机列表与配对二维码的管理页脚本。 | 第 2 阶段任务 1 |
| `internal/agent/web/dist/assets/index-*.css` | 构建包含手机卡片布局的管理页样式。 | 第 2 阶段任务 1 |
| `cmd/haobot-agent/main.go` | 在服务的自动接听入口按卡读取 AI 代接开关。 | 第 2 阶段任务 2 |
| `ui/src/lib/api.ts` | Bark 设置及保存请求增加 `openApp`。 | 第 2 阶段任务 2 |
| `internal/agent/web/dist/index.html` | 更新内嵌管理页的脚本引用。 | 第 2 阶段任务 2 |
| `internal/agent/web/dist/assets/index-*.js` | 重新构建包含 Bark 手机 App 开关的管理页脚本。 | 第 2 阶段任务 2 |
| `cmd/haobot-agent/main.go` | `serveWeb` 在同时指定 `-tls-cert` 和 `-tls-key` 时通过 `GetCertificate` 读取当前证书。 | TLS 证书热加载 |
| `cmd/haobot-agent/main.go` | 注册并校验 `-trusted-proxy`，将可信代理列表传给 Web 服务。 | 真实来源地址限流 |
| `internal/agent/web/server.go` | 在 Web 服务配置中接收可信代理列表。 | 真实来源地址限流 |
| `internal/agent/web/auth.go` | 登录和改密码使用服务端统一解析的来源 IP，登录失败日志复用该地址。 | 真实来源地址限流 |
| `internal/agent/service/service.go` | Options 新增按规则拒接来电的 Screen 回调。 | 第 3 阶段任务 3 |
| `internal/agent/service/calls.go` | 新来电排定 AI 接听前先检查挂断规则。 | 第 3 阶段任务 3 |
| `internal/agent/service/assistant.go` | AI 接起后发布一次通话事件。 | 第 3 阶段任务 3 |
| `internal/agent/notify/notifier.go` | 把 AI 刚接起的通话事件交给 Bark 提醒。 | 第 3 阶段任务 3 |
| `internal/agent/web/server.go` | Deps 新增 Calls 和 AssistantUsable，供手机拒接时读取规则并检查本卡 AI。 | 第 3 阶段任务 3 |
| `cmd/haobot-agent/main.go` | 组装按卡和按号码筛选、忙线与通知策略，将拒接依赖传给 Web 服务。 | 第 3 阶段任务 3 |
| `cmd/haobot-agent/main.go` | 启动时校验模拟助手参数，并在模拟模式下替换通话助手和就绪判断。 | 第 3 阶段任务 4 |
| `internal/agent/assistant/config.go` | 录音保留天数接受永久保留（-1），0 仍取默认 90 天。 | 第 3 阶段录音保留 |
| `cmd/haobot-agent/main.go` | 启动和每小时清理录音时，复用保存设置时的清理逻辑。 | 第 3 阶段录音保留 |
| `internal/agent/web/api_assistant.go` | 网页保存接听设置时校验录音清理确认信息，与手机共用保存入口。 | 第 3 阶段录音保留 |
| `ui/src/components/AssistantSettings.tsx` | 通话录音增加永久保留和用量，缩短期限前先预览并确认删除。 | 第 3 阶段录音保留 |
| `internal/agent/web/dist/index.html` | 更新录音设置页面的构建资源引用。 | 第 3 阶段录音保留 |
| `internal/agent/web/dist/assets/index-*.js` | 重新构建录音保留设置及删除确认。 | 第 3 阶段录音保留 |
| `internal/agent/web/dist/assets/index-*.css` | 重新构建录音设置布局样式。 | 第 3 阶段录音保留 |
| `internal/agent/settings/settings.go` | 永久保留在数据库中使用单独标记和旧版可读的正天数，读取时迁移旧负值。 | 第 3 阶段独立审查修复 |
| `cmd/haobot-agent/main.go` | 仅在模拟控制口接入语音断开和恢复回调。 | 第 3 阶段独立审查修复 |
| `internal/agent/service/service.go` | 保存本次服务的拨号操作、语音归属及撤销状态，断开时关闭绑定的语音流。 | 第 3 阶段独立审查修复 |
| `internal/agent/service/calls.go` | 跟踪通话代次、迟到的主叫号码、接听进度和拨号操作，限定通话控制与音频归属。 | 第 3 阶段独立审查修复 |
| `internal/agent/service/assistant.go` | 在同一队列裁决接管与助手挂断，接通并交给助手后才通知。 | 第 3 阶段独立审查修复 |
| `internal/agent/service/health_test.go` | 模拟接听后通话列表滞后和对方立即断开。 | 第 3 阶段独立审查修复 |
| `internal/agent/store/calls.go` | 待回电排除按规则自动挂断的来电，保留手动拒接。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/server.go` | 对通话路由绑定已鉴权的操作对象。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/api_calls.go` | 返回代次、拨号操作和接听进度，按通话与手机绑定语音流并及时关闭。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/api_device.go` | 实时状态带上服务端静音决定，限制拨号操作标识的可见范围。 | 第 3 阶段独立审查修复 |
| `ui/src/lib/api.ts` | 通话类型加入代次、静音和接听中状态。 | 第 3 阶段独立审查修复 |
| `ui/src/lib/callAudio.ts` | 按页面和通话连接声音，旁听时不打开麦克风。 | 第 3 阶段独立审查修复 |
| `ui/src/components/CallCenter.tsx` | 页面控制核对通话和状态，接管成功后启用麦克风，来电尊重静音决定。 | 第 3 阶段独立审查修复 |
| `ui/src/pages/Calls.tsx` | 每次手动拨号生成操作标识，与网页语音连接共用。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/dist/index.html` | 更新内嵌网页脚本引用。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/dist/assets/index-*.js` | 重建通话控制与语音连接脚本。 | 第 3 阶段独立审查修复 |
| `internal/agent/web/server.go` | 仅为通话声音路由记录鉴权、通话标识和升级失败的原因。 | 第 3 阶段真机声音修复 1 |
| `internal/agent/web/api_calls.go` | 声音连接沿用原归属校验，记录连接和首个上行包，向支持的手机返回拒绝原因。 | 第 3 阶段真机声音修复 1 |
| `internal/agent/notify/config.go` | 登记「苹果推送」渠道：`KindApple` 追加在 `Kinds` 末尾，`Config.Apple`、名称和就绪条件。 | 第 4 阶段任务 4 |
| `internal/agent/notify/notifier.go` | 新增 `Apple`；苹果推送渠道交给它发送，重试判断认得它的错误；短信验证码像 Bark 一样不等分类就推给苹果推送；响铃先直接发锁屏来电推送，不受「响铃提醒」规则管，也不进苹果推送的队列，免打扰的响铃另发一条安静提醒。 | 第 4 阶段任务 4 |
| `internal/agent/notify/message.go` | `Note` 新增卡、对方号码、对方称呼和通话记录编号，短信和通话通知填上。 | 第 4 阶段任务 4 |
| `internal/agent/notify/message.go` | AI 小结带上「是不是免打扰时写的」（`Note.Quiet`），苹果推送据此不出声。 | 第 4 阶段任务 12 真机修复 |
| `internal/agent/service/service.go` | `Options` 加 `HostVoice`，`Snapshot` 加 `HostVoice`，`Service` 加 `host`；会话初始化后向工厂要主机线路，结束时先关线路再关声音口；主循环收到线路的变化就刷新通话。 | 主机 IMS A 阶段任务 13 |
| `internal/agent/service/calls.go` | 查通话、拨号、接听、按键和来电到达即挂改走 `s.line(m)`；有主机线路时不开模组的 USB 声音，声音从线路打开，接通前打不开不算错。 | 主机 IMS A 阶段任务 13 |
| `internal/agent/service/assistant.go` | AI 接听改走 `s.line(m)`。 | 主机 IMS A 阶段任务 13 |
| `internal/agent/service/call_control.go` | 挂断改走 `s.line(m)`。 | 主机 IMS A 阶段任务 13 |
| `internal/agent/service/screen.go` | 按规则拒接的两处挂断改走 `s.line(m)`。 | 主机 IMS A 阶段任务 13 |
| `internal/agent/service/voice_ready.go` | 有主机线路时不开、不查模组的声音通道，通话之间也不用等模组恢复。 | 主机 IMS A 阶段任务 13 |
| `cmd/haobot-agent/main.go` | `serve` 注册 `-host-voice`，把主机线路工厂交给设备管理器（没写就不交）。 | 主机 IMS A 阶段任务 13 |
| `cmd/haobot-agent/main.go` | 开了主机通话时，退出前最多等 15 秒让各设备会话停下，好让线路把模组自己的 VoLTE 设回去。 | 主机 IMS A 阶段独立审查修复 |
| `cmd/haobot-agent/main.go` | 子命令表加 `ims-probe`，用法说明加一行。 | 主机 IMS B 阶段任务 4 |
| `cmd/haobot-agent/main.go` | 子命令表加 `ims-mode`，用法说明加一行。 | 主机 IMS C 阶段任务 2 |
| `internal/agent/service/service.go` | 主机线路工厂为切换重启了模组时，会话像健康检查的重启一样安静结束，不再报「与模组的连接中断」。 | 主机 IMS C 阶段独立复核修复 |
| `internal/agent/service/service.go` | `sync` 里整理短信的一段改成 `assemble`，`syncStorage` 里存一条短信的一段改成 `keepPDU`，做的事不变；主机从 IMS 收到的短信（`host_voice.go` 的 `hostSMS`）也走这两个函数。 | 主机 IMS C 阶段收短信 |
| `internal/agent/pdu/pdu.go` | 启动时把短信库的 GSM 7 位字表都建好：库在第一次用到时才建，不加锁，几块模组和主机线路同时收短信会读写同一张表。`Segment` 加 `PID`，主机线路据此认出静默短信和给 SIM 卡的数据。 | 主机 IMS C 阶段收短信 |
| `internal/agent/transport/usb_libusb.go` | `usbPort.Close` 先关借它句柄的主机通话 QMI 口，免得线路停得慢时还在已关的句柄上收发。 | 主机 IMS B 阶段独立复核修复 |
| `internal/agent/notify/message.go` | 未接来电也带上 `Note.Quiet`，免打扰时苹果推送不出声。 | 第 4 阶段任务 12 审查修复 |
| `internal/agent/service/calls.go` | 响铃事件带上 AI 预计接起的时间（`CallEvent.AnswerAt`）。 | 第 4 阶段任务 4 |
| `internal/agent/settings/settings.go` | 读通知配置时带上是否已上传苹果推送密钥。 | 第 4 阶段任务 4 |
| `cmd/haobot-agent/main.go` | 给通知组装苹果推送（`applePush`）。 | 第 4 阶段任务 4 |
| `internal/agent/web/api_notify.go` | 通知设置应答带上苹果推送是否已设置。 | 第 4 阶段任务 5 |
| `ui/src/lib/api.ts` | 声明苹果推送设置、测试结果类型和四个请求，通知设置加 `apple`。 | 第 4 阶段任务 5 |
| `ui/src/components/NotifySettings.tsx` | 「苹果推送」排在渠道首位，显示配置状态和卡片。 | 第 4 阶段任务 5 |
| `internal/agent/web/dist/index.html` | 更新苹果推送卡片的构建资源引用。 | 第 4 阶段任务 5 |
| `internal/agent/web/dist/assets/index-*.js` | 重新构建包含苹果推送卡片和「跟随 iPhone」铃声的管理页脚本。 | 第 4 阶段任务 5 |
| `internal/agent/web/dist/assets/index-*.css` | 重新构建苹果推送卡片用到的样式。 | 第 4 阶段任务 5 |
| `internal/agent/assistant/resample.go` | 删掉，改用 `internal/agent/pcm`。 | 主机线路 16 kHz |
| `internal/agent/assistant/session.go`、`agent.go`、`stretch.go` | 会话格式、变速和时长按电话的采样率来；接口为格式断开连接时，换连接用下一种格式。 | 主机线路 16 kHz |
| `internal/agent/assistant/realtime.go` | 接口断开连接时带上它写的原因（如 `Model not found`）。 | 主机线路 16 kHz |
| `internal/agent/service/calls.go` | 声音桥的采样率和帧长在开桥时定，不再写死 8 kHz。 | 主机线路 16 kHz |
| `internal/agent/service/assistant.go` | `AnswerAfter` 多一个采样率；预缓冲、上限和排队时长按采样率算。 | 主机线路 16 kHz |
| `internal/agent/web/api_calls.go` | 声音连接认 `rate=16000`。 | 主机线路 16 kHz |
| `internal/agent/web/api_assistant.go` | 有主机线路时「测试连接」按 16 kHz 测；能用 EVS 时按 AI 说话 24 kHz 测。 | 主机线路 16 kHz |
| `ui/src/lib/api.ts`、`ui/package.json` | 通话声音加 `rate`；加 `pnpm test`。 | 主机线路 16 kHz |
| `internal/agent/service/record.go` | 两个方向边到边混，按 10 秒一块存；文件头写电话的采样率。 | 主机线路 16 kHz |
| `ui/public/pcm-worklet.js` | 按帧长认 8 或 16 kHz，收发都用带低通的重采样。 | 主机线路 16 kHz |
| `ui/src/lib/callAudio.ts`、`ui/src/components/CallCenter.tsx` | 声音连接带 `rate=16000`，麦克风跟着收到的采样率走；下行字节数的提示按采样率算。 | 主机线路 16 kHz |
| `ui/src/pages/Calls.tsx` | 录音在播放前显示总时长。 | 主机线路 16 kHz |
| `README.md` | 音质、录音大小、模型格式和音频统计加上走主机的卡。 | 主机线路 16 kHz |
| `internal/agent/service/service.go` | `Options` 加 `VoiceChoice`，`Snapshot` 加 `Voice`；切换线路后会话安静结束、从头再来（`again`）；每次更新快照时记住这次选择有没有通过（`Worked`）。 | 掉线提醒和线路切换 |
| `internal/agent/service/manager.go` | `Manager` 加 `outages`。 | 掉线提醒和线路切换 |
| `internal/agent/web/api_device.go`、`server.go` | 设备状态带上 `voice`，加 `PUT /api/devices/{id}/voice-line`。 | 掉线提醒和线路切换 |
| `internal/agent/notify/config.go` | 推送规则加 `skipOutages`。 | 掉线提醒和线路切换 |
| `cmd/haobot-agent/main.go` | 把每张卡的选择交给设备管理器，启动掉线检查。 | 掉线提醒和线路切换 |
| `ui/src/lib/api.ts`、`devices.ts` | 线路的状态和说法；接不到电话的卡不再显示「正常」。 | 掉线提醒和线路切换 |
| `ui/src/pages/Device.tsx`、`Dashboard.tsx` | 「SIM 卡 → 通话」加线路卡片；首页提示接不到电话的卡。 | 掉线提醒和线路切换 |
| `ui/src/components/NotifySettings.tsx` | 加掉线提醒的开关「某张卡接不到电话」。 | 掉线提醒和线路切换 |
| `README.md` | 加掉线提醒的说明。 | 掉线提醒和线路切换 |
| `internal/agent/store/calls.go`、`store.go` | `calls` 表加 `codec`、`rate` 两列。 | 32 kHz 和编码标注 |
| `internal/agent/modem/call.go`、`internal/agent/service/calls.go`、`internal/agent/web/api_calls.go` | 通话带上编码和采样率，接通后存进记录；声音连接认 `codec=opus`。 | 32 kHz 和编码标注 |
| `internal/agent/service/assistant.go`、`record.go` | 录音和 AI 听到的声音不超过 16 kHz，线路更高时先转换；对方能听到 8 kHz 以上时（EVS），AI 说话用 24 kHz（`audio_rate.go` 的 `assistantRates`）。 | 32 kHz 和编码标注 |
| `ui/src/lib/callAudio.ts`、`api.ts`、`format.ts`、`ui/public/pcm-worklet.js` | 用浏览器自带的 Opus 收发，认 48 kHz；编码和采样率的说法。 | 32 kHz 和编码标注 |
| `ui/src/pages/Calls.tsx`、`ui/src/components/CallCenter.tsx` | 显示编码和采样率。 | 32 kHz 和编码标注 |
| `README.md` | 音质和音频统计加上带 EVS 的主机线路。 | 32 kHz 和编码标注 |
| `scripts/dist.sh`、`.github/workflows/ci.yml`、`release.yml` | 装上 AMR 和 Opus 的库；macOS 的发布包把它们静态链接进去。 | 32 kHz 和编码标注 |
| `internal/agent/media/sdp.go`、`stream.go` | `SDP.Hold` 生成保持/恢复 SDP；`Stream` 增加 `ReadFrame`、`Drain` 和 `SetMuted`（取消静音时重置 RTP marker）。 | 通话等待与保持 |
| `internal/agent/ims/ua.go`、`call.go`、`calltrace.go` | 从单路 `call` 改为最多 2 路 `calls`（保持、恢复和接第二路用 `serially` 排队，调用方不再等待时也走完）；新增 `Held`/`Waiting` 状态、出站 `re-INVITE` 保持/恢复、`AnswerCall`/`HoldCall`/`HangupCall`/`AudioFor`；第二通来电回 `180 Ringing`（带 `Alert-Info: <urn:alert:service:call-waiting>`），第三通回 `486`；活动通话结束时自动恢复本地保持的通话；追踪日志记录 `Alert-Info`。 | 通话等待与保持 |
| `internal/agent/simims/call.go` | 跟踪每路通话的保持状态，新增 `SetHoldQoS`、`HangupIndex`、`HangupFrom`、`CallCount`、`CallHeld`、`CallStates`；`CallState` 优先返回活动通话。 | 通话等待与保持 |
| `internal/agent/hostvoice/line.go`、`hostvoice_test.go` | 映射 `Held`/`Waiting` 状态并实现 `AnswerCall`/`HangupCall`/`HoldCall`/`OpenCallAudio`；`callAudio` 改用 `frameStream` 接口，关闭时仅退出桥接而不关闭底层 RTP 流。 | 通话等待与保持 |
| `internal/agent/modem/call.go` | `EnableCallReports` 打开 `AT+CCWA=1`；新增多路控制 `AnswerCall`/`HangupCall`/`HoldCall`（`AT+CHLD`），切换只发一次 `AT+CHLD=2`，有来电等待时不发；保持单路 `Answer`/`Hangup` 不变。 | 通话等待与保持 |
| `internal/agent/simmodem/control.go` | 主机线路允许最多 2 路并发通话；`POST /devices/{name}/hangup` 支持可选 `from` 参数按主叫挂断。 | 通话等待与保持 |
| `internal/agent/service/host_voice.go`、`calls.go`、`record.go`、`dial_audio.go`、`call_control.go`、`call_media.go`、`screen.go`、`caller_id.go`、`voice_ready.go`、`assistant.go` | 支持多路通话跟踪、按代次绑定声音桥与录音、按通话调用 `CallHoldLine`；结束声音桥时先记录 `wasAudio` 再分离；允许同卡和跨卡等待/保持并处理 `+CCWA:` URC。 | 通话等待与保持 |
| `cmd/haobot-agent/main.go`、`percard.go` | 不再把另一张卡正在通话视为本卡 `busy`，让第二张卡的来电正常响铃而不是立即交给 AI；`percard.go` 对 `s.busy` 加空值保护。 | 通话等待与保持 |
| `internal/agent/web/api_calls.go`、`app_auth.go`、`api_app_test.go` | `POST /api/devices/{id}/call/answer` 支持可选 `hold` 字段；新增 `POST /api/devices/{id}/call/hold` 并加入手机白名单与测试。 | 通话等待与保持 |
| `ui/src/lib/callAudio.ts`、`ui/src/components/CallCenter.tsx`、`internal/agent/web/dist/*` | 音频连接按 `deviceId` 与 `generation` 切换；通话栏增加保持/继续和已保持通话条（切换、挂断）；等待来电支持拒接、保持并接听、挂断并接听（支持跨卡）；显示哪一通、声音跟哪一通由 `ui/src/lib/callFocus.ts` 判断。 | 通话等待与保持 |
| `internal/agent/web/api_calls.go`、`ui/src/lib/api.ts` | 给网页的通话状态里，iPhone 正在控制的通话带 `onPhone`；手机收不到这个字段。 | 通话等待与保持 |
| `ui/src/lib/callAudio.ts` | 记住这个页面接过、拨过、接手过的通话；刷新页面后身份和这些通话不变，复制出来的标签页不带走。 | 通话等待与保持 |
| `internal/agent/service/calls.go`、`call_waiting.go`、`assistant.go` | AI 接听后 15 秒声音还打不开就放开通话，网页可以接过或挂断，并写进小结；AI 自己离开的通话不归任何手机，因保持离开的归要接第二路的那部；没人在听的通话在状态里带 `unowned`（只给网页）。 | 通话等待与保持 |
| `internal/agent/ims/call.go` | 会话刷新按应答里的间隔和刷新方安排，被拒时到期前再试；`491` 后重试的 `re-INVITE` 按当时状态重写 SDP。 | 通话等待与保持 |
| `ui/src/lib/hooks.ts` | 状态请求还没回来时，新事件不取消它，等它回来再补查一次（`ui/src/lib/refreshStatus.ts`）。 | 通话等待与保持 |
| `handoff-ios/HandoffKit/Sources/HandoffKit/SystemCalls.swift`、`CallCenter.swift` | 支持最多 2 路通话与 `HeldCall`/`WaitingCall`、`.setHeld` 指令、跨卡和同卡保持/切换/拒接/挂断并接听/自动恢复。 | 通话等待与保持 |
| `handoff-ios/Handoff/Calling/VoiceEngine.swift`、`CallKitBridge.swift`、`AppModel.swift`、`InCallView.swift`、`CallBanner.swift` | 开启 `maximumCallGroups = 2` 与 `supportsHolding = true`，支持 `CXSetHeldCallAction` 与多路交易辅助方法；切换通话时保持系统音频会话；增加保持按钮、已保持栏和等待来电卡片/横幅。 | 通话等待与保持 |
| `handoff-ios/HandoffKit/Tests/HandoffKitTests/SystemCallsTests.swift`、`CallCenterTests.swift` | 更新 `pushWhileBusy`，新增同卡/跨卡通话等待、保持并接听、挂断并接听、拒接、切换、远端挂断自动恢复和单路保持/恢复测试。 | 通话等待与保持 |
| `cmd/haobot-agent/main.go`、`internal/agent/assistant/realtime.go` | 接上排队识别，实时接口的连接供它复用。 | 外呼重拨和排队 |
| `internal/agent/service/calls.go`、`record.go`、`service.go` | 通话快照加 `redial`、`queue`；按通话开关排队识别和回铃音；模组断开时把还没结束的通话都记完。 | 外呼重拨和排队 |
| `internal/agent/web/api_calls.go` | 登记自动重拨、排队和回听的接口。 | 外呼重拨和排队 |
| `ui/src/components/CallCenter.tsx`、`Layout.tsx`、`ui/src/lib/api.ts`、`callAudio.ts`、`prefs.tsx`、`ringtone.ts`、`ui/src/pages/Calls.tsx` | 重拨进度、「AI 帮我等」、接手提醒和回听。 | 外呼重拨和排队 |
| `internal/agent/pdu/pdu.go`、`internal/agent/service/service.go`、`calls.go`、`caller_id.go` | 认出 0 级短信（闪信）；新存下的交给 `flash.go` 归到它要说的那通来电，通话快照和响铃事件带上文字。 | 0 级短信 |
| `internal/agent/web/api_calls.go`、`ui/src/lib/api.ts`、`ui/src/components/CallCenter.tsx`、`internal/agent/web/dist/*` | 通话状态加 `flash`，网页的来电框和通话栏显示这段文字。 | 0 级短信 |
| `internal/agent/service/calls.go`、`call_media.go`、`call_waiting.go`、`service.go`、`internal/agent/modem/call.go`、`device.go` | 通话快照加 `Quality`：线路好坏、是谁的信号差、对方是不是没声音了；统计手机传来的声音有没有卡；断线时给正在听的人混入两声提示音。`modem.Call` 加 `Quality`、`Gone`，`Modem` 加 `ReadCell`。 | 通话信号和断线提醒 |
| `internal/agent/web/api_calls.go`、`ui/src/lib/api.ts`、`callAudio.ts`、`ui/src/components/CallCenter.tsx`、`Visuals.tsx`、`ui/tsconfig.json`、`internal/agent/web/dist/*` | 通话状态加 `quality`，网页通话栏显示信号格和是谁的信号差。 | 通话信号和断线提醒 |
| `ui/src/index.css`、`ui/src/components/*`、`ui/src/pages/*`、`ui/src/lib/categories.ts`、`devices.ts`、`format.ts`、`ui/public/favicon.svg`、`internal/agent/web/dist/*` | 网页界面整体重做：纯色、少说明、正常状态不贴标签，选择做成直接点的格子和分段，SIM 卡画成卡的样子。这些文件和上游差别很大，合并时以本分支的界面为准，再把上游新加的功能补进来。 | 界面重做 |
| `internal/agent/assistant/agent.go`、`internal/agent/web/api_assistant.go` | 缺 API Key 的提示改指「短信分类」，跟设置页的新名字一致。 | 界面重做 |

合并上游时，在 `handoff` 分支运行 `git fetch upstream && git merge upstream/main`。预计上表所列的接缝文件会发生冲突。

## 本分支独有的文件

- 第 3 阶段的专注模式快捷指令在 `handoff-ios/Handoff/SetQuietIntent.swift`，请求和时段测试在 `handoff-ios/HandoffKit/Tests/HandoffKitTests/QuietNowTests.swift`。临时免打扰沿用来电规则存储及手机鉴权，隐藏来电复用 App 的通话横幅。
- 第 3 阶段真机声音修复 1 新增 `internal/agent/web/call_audio_diagnostics.go`、`internal/agent/web/call_audio_device_test.go` 和 `handoff-ios/HandoffKit/Sources/HandoffKit/Voice/VoiceIO.swift`。
- 第 3 阶段独立审查修复新增 `internal/agent/settings/legacy_retention.go` 及同名测试、`internal/agent/service/call_control.go`、`internal/agent/service/call_media.go`、`internal/agent/service/caller_id.go`、`internal/agent/store/caller_id.go`、`internal/agent/web/call_target.go`。
- 相应测试在 `internal/agent/service/call_review_test.go`、`internal/agent/web/call_review_test.go`、`internal/agent/simmodem/cut_test.go`、`internal/agent/store/callback_rule_test.go`。手机通话请求标识和音频路由状态在 `handoff-ios/HandoffKit/Sources/HandoffKit/CallScope.swift`。

- 录音保留与用量统计在 `internal/agent/store/recording_retention.go`、`internal/agent/web/api_recordings.go`，测试在 `internal/agent/assistant/retention_test.go`、`internal/agent/web/api_recordings_test.go`。网页控件在 `ui/src/components/RecordingRetention.tsx`。手机沿用 `api_app.go` 和 `app_auth.go` 注册和授权接口。
- `handoff-ios/` 下的录音保留新增 `HandoffKit/Sources/HandoffKit/RecordingRetention.swift`、`HandoffKit/Tests/HandoffKitTests/RecordingRetentionTests.swift`、`Handoff/Settings/RecordingRetentionView.swift`、`HandoffUITests/RecordingWalk.swift`（第 3 阶段录音保留）。

- iPhone App 和 HandoffKit 包在 `handoff-ios/`，真机重新编译安装脚本为 `handoff-ios/dev/install-device.sh`。
- 短信气泡里选一部分文字拷贝：`handoff-ios/Handoff/Messages/SelectableText.swift`。长按气泡点「选择文字」后，气泡里的文字原地换成系统的可选文字框，断行设置和 SwiftUI 的 `Text` 对齐，换过去时文字不动。
- 部署与开发工具包括 `deploy/`（Dockerfile、Compose 配置、烟测脚本和部署说明）、`.dockerignore`、`scripts/env.sh`、`scripts/check.sh` 和 `FORK.md`。
- 模拟模组在 `internal/agent/simmodem/`，含说明和测试。接入文件为 `internal/agent/transport/sim.go`、`cmd/haobot-agent/sim.go` 和 `cmd/haobot-agent/sim_test.go`。
- 呼出电话的录音归属在 `internal/agent/service/dial_audio.go`，拨号音频和录音测试在 `internal/agent/service/dial_audio_test.go`。通话声音通道常开及拨号和接听前的等待在 `internal/agent/service/voice_ready.go`，测试在 `internal/agent/service/voice_ready_test.go`。
- 上行声音跟着下行走的实现在 `internal/agent/service/uplink_pace.go`，测试在 `internal/agent/service/uplink_pace_test.go`。
- 网页等待拨号及在通话结束时断开声音的逻辑在 `ui/src/lib/useAudioFollowsCall.ts`，麦克风 2 秒没接上才提醒的计时在 `ui/src/lib/useLasting.ts`。
- 界面重做在网页里新增的文件：没保存的改动和保存条 `ui/src/components/SaveBar.tsx`、页面出错时的提示 `ui/src/components/ErrorBoundary.tsx`，以及 `ui/src/lib/` 的 `saveSettings.ts`（先取最新的设置再改）、`queries.ts`、`copyText.ts`、`logLines.ts`、`pageTitle.ts`、`sounds.ts`、`useSearchText.ts`；测试在 `ui/test/save-settings.test.mjs`、`sms.test.mjs`、`devices.test.mjs`。
- Bark 发送、存储和 Web 接口在 `internal/agent/notify/bark.go`、`internal/agent/settings/bark.go` 和 `internal/agent/web/api_bark.go`，各有同目录的 `_test.go` 测试。管理页表单为 `ui/src/components/BarkForm.tsx`。
- 苹果推送的发送（HTTP/2、.p8 签名令牌）和推送内容加密在 `internal/agent/apns/client.go`、`internal/agent/apns/seal.go`，测试在同目录的 `_test.go`；加密测试向量 `internal/agent/apns/testdata/seal-vector.json` 由 CryptoKit 生成，App 的测试用同一组值（第 4 阶段任务 2）。
- 手机的苹果推送登记在 `internal/agent/store/app_push.go`（表并入 `app_devices.go` 的 `appSchema`，移除手机时一起删除；同一手机重新配对时旧登记让位），推送密钥和每台手机的内容密钥在 `internal/agent/settings/apns.go` 封存，手机登记和网页接口在 `internal/agent/web/api_push.go`（由 `api_app.go` 的 `routeApp` 接入，手机白名单在 `app_auth.go`），`notify.ApplePhone` 在 `internal/agent/notify/apple_phone.go`；测试为同目录的 `app_push_test.go`、`apns_test.go`、`api_push_test.go`（第 4 阶段任务 3）。
- 「苹果推送」渠道、锁屏来电推送和推送内容格式在 `internal/agent/notify/apple.go`，测试在 `internal/agent/notify/apple_test.go`；组装在 `cmd/haobot-agent/apple.go`（测试 `apple_test.go`），网页的测试按钮在 `internal/agent/web/api_push.go`，响铃事件的接起时间测试在 `internal/agent/service/ring_event_test.go`。来电铃声可选「跟随 iPhone」（`notify.CallSoundSystem`），存在 Bark 设置里，Bark 遇到它用默认铃声（第 4 阶段任务 4）。
- 主机自己登记 IMS（主机 IMS A 阶段，设计见 docs 仓库 `docs/superpowers/specs/2026-12-20-host-ims-design.md`）：AKA（Milenage、软 SIM、USIM 指令、摘要）在 `internal/agent/aka/`，测试数据取自 3GPP TS 35.208 测试集 1、3（任务 1）；模块的 SIM 鉴权、VoLTE 开关、P-CSCF 地址是上游 `modem` 包里的新文件 `internal/agent/modem/ims.go`（不改上游已有文件），模拟模块的对应指令在 `internal/agent/simmodem/usim.go`，模拟 SIM 用测试集 1 的密钥（任务 2）；`ims` 数据连接在 `internal/agent/qmi/`（QMI 收发交给 wwan-go，见下一节），模拟模块的 QMI 口在 `internal/agent/qmi/qmitest/`（任务 3）；程序内的 IPv6 网络栈和 IPsec ESP 在 `internal/agent/imsnet/`（任务 4）；SIP 的消息、收发和事务交给 sipgo（见下一节），它跑在 IMS 网络上的适配、读过滤和 sipgo 没有的头部解析在 `internal/agent/sipnet/`（任务 5、6）；IMS 登记（sec-agree 的四条 IPsec SA、IMS-AKA 鉴权和重同步、到期前重登记、reg 事件订阅）在 `internal/agent/ims/`，模拟核心网（P-CSCF 和 S-CSCF）在 `internal/agent/simims/`（任务 9）；IMS 通话（呼出、来电、100rel 和 PRACK、前置条件和 UPDATE、CANCEL、会话定时器、按键）在 `internal/agent/ims/call.go`，两边共用的对话和可靠临时响应在 `internal/agent/sipnet/dialog.go`，模拟核心网的通话（自动接听、1 秒 440 Hz 再回声、记按键）在 `internal/agent/simims/call.go`，SDP 在 `internal/agent/media/sdp.go`（`simims` 也要读写 SDP，放 `ims` 会和 `ims` 的测试互相引用）（任务 10）；模拟模块的 QMI 数据口、到模拟核心网的路由和控制接口的主机通话分流在 `internal/agent/simmodem/qmi.go`、`network.go`，按连接方式打开 QMI 口在新文件 `internal/agent/transport/qmi.go`（USB 和串口到 B 阶段才有）（任务 11）；把 QMI、网络栈和 IMS 串成一条通话线路（断了重连；C 阶段起切换要重启模组、关闭时不还原，见本段末尾）在 `internal/agent/hostvoice/`，服务层看到的接口在新文件 `internal/agent/service/host_voice.go`（任务 12）；服务层接缝见上表，`-host-voice` 参数在 `cmd/haobot-agent/hostvoice.go`，测试为 `internal/agent/service/host_voice_test.go`、`cmd/haobot-agent/hostvoice_test.go` 和端到端的 `internal/agent/hostvoice/e2e_test.go`（任务 13）；独立审查后加的 SIP 库日志脱敏在 `internal/agent/hostvoice/siplog.go`，模拟核心网的 `DropACKs`、`IgnoreACKs`、`HoldQoS` 开关供 200 重发和资源未到时拒接的测试用；AMR 编解码、RFC 4867 打包、RTP 语音流、抖动缓冲和 RFC 4733 按键在 `internal/agent/media/`（任务 7、8）。B 阶段（真模组的数据口）：QMI 口的 CDC 封装（DTR、封装命令、中断通知）在新文件 `internal/agent/transport/cdc.go`，libusb 认领 EC20 的 4 号口在 `usb_qmi_libusb.go`（不带 cgo 的替身 `usb_qmi_stub.go`），`transport/qmi.go` 的 usb 方式改为打开它；数据连接补取 P-CSCF 在 `internal/agent/qmi/data.go`，探测口是否有回应在 `qmi/ping.go`；列出模组的连接在 `modem/ims.go`；`haobot-agent ims-probe` 在 `cmd/haobot-agent/imsprobe.go`，用模拟模块的 `SetIMSNeedsRestart`、`RefuseIMS`、`OnIMSSet`、`HangIMSStop` 测试；借 AT 口句柄的口登记在 `transport/qmi.go` 的 `borrowers`。 C 阶段（真模组试用）：模拟模组的重启和「设置按重启生效」在 `internal/agent/simmodem/reboot.go`，模拟核心网的 `RejectRegister`、`LastRegister`；`haobot-agent ims-mode show|host|module` 在 `cmd/haobot-agent/imsmode.go`；工厂切换一次并重启、线路登记前确认模组自带 IMS 关着、关闭时不改设置在 `internal/agent/hostvoice/hostvoice.go`、`line.go`；ims 连接指定配置 5（`qmi.IMSProfile`）；登记信令摘要 `summarize` 和 `Config.Trace` 在 `internal/agent/ims/summary.go`，接入网信息在 `internal/agent/hostvoice/access.go`；每小时统计在 `line.go`；`HAOBOT_HOST_VOICE` 在 `cmd/haobot-agent/hostvoice.go`，compose 的 `HOST_VOICE` 和 `stop_grace_period` 在 `deploy/compose.yaml`；`ims-probe -step register` 在 `cmd/haobot-agent/imsprobe.go`。 真网第一轮之后：只读 ISIM 在 `internal/agent/qmi/isim.go`（测试用的卡在 `qmitest/card.go`），挑身份、说明 ISIM 里是哪类身份在 `internal/agent/hostvoice/isim.go`，`ims.Identity.WithISIM` 在 `internal/agent/ims/identity.go`；鉴权应答跟着挑战的 `qop`、`opaque` 走，在 `internal/agent/ims/register.go`；守 `Retry-After`、记住哪个 P-CSCF 刚失败在 `internal/agent/ims/waits.go`，由 `hostvoice/line.go` 按 IMSI 留着，换连接、换线路也接着守；`ims-probe` 加 `-identity`；模拟核心网的 `SetIdentities`、`NoQOP`、`RefuseResubscribe`、`SubscribeExpires`、`FirstNotify`、`Reauth`、`ReportExpires`、`RejectSaying`、`AnswerSlowly`、`Shorten`，模拟模组的 `SetISIM`、`FailISIM`。 真网第二次之后：鉴权前 USIM 可能不是卡的当前目录（读应用列表就会这样），`modem/ims.go` 的 `authenticate` 被拒绝执行时先选回 `7FFF` 再算；`TryUSIM` 用假挑战试算，`ims-probe` 每次都做；模拟模组记着卡的当前目录，不在 USIM 时回 6985，加 `FailUSIM`。 复核「模拟比真网宽松的地方」之后：经 UDP 进来的请求，应答改从客户端口发到 P-CSCF 的服务端口（`sipnet` 的 `Divert`，去向由 `ims/secagree.go` 的 `answers` 定，TS 33.203 7.1）；ESP 按整包加解密，长包先拼后验、先加密后分片，在新文件 `internal/agent/imsnet/frag.go`；`Stack.Drops` 数丢掉的包和原因，`ims-probe` 登记结束时打印；刷新和注销都换新的 SPI 和客户端口，服务端口从登记到注销不变（TS 33.203 7.4）；答复挑战的 REGISTER 先单独走新的一组，网络认了它，别的请求才换过去（`ims/register.go` 的 `next`、`path`、`advance`）；旧的那组留到网络换用新的以后 4 分钟，或 SA 自己到期：比登记多 30 秒，只延长不缩短，新旧两组一样（TS 24.229 5.1.1.5.1；`supersede`、`heard`、`saEnd`）；注销被挑战时也应答，线路关闭时直接用会话交来的模组算（`HostVoice.Close` 多一个参数）；对话外的请求在 Service-Route 前加 P-CSCF 自己的地址；200 里有几条绑定时认自己的那条。模拟核心网照着收紧：请求的 Via 写 port-s、不带 rport，应答从 port-c 发到 Via 里的端口，查 Route 和注销时的 Security-Client，NOTIFY 没人应答就结束订阅；加 `Rport`、`LongUDP`、`TCP`、`Bindings`、`ChallengeEnd`；每组新 SA 自己也换 port-c，UE 用了新的、或旧的剩不到 64*T1 才跟着换（7.4.2a，TS 24.229 5.2.2.2），200 走 REGISTER 来的那组，Contact 变了就结束通话；加 `NoOpaque`、`NullEnc`、`SAGrace`、`HangUp`。IPsec 层只收 TCP、UDP、ICMPv6，SA 删掉以后 30 分钟内那个端口不发明文，数据口写不出去也计数。 真网挂 24 小时那次收不到短信之后：主机收 IMS 短信（TS 24.341）在新文件 `internal/agent/ims/sms.go`，登记时带 `+g.3gpp.smsip`，收 `MESSAGE` 里的 RP-DATA，交给服务层存好再回 RP-ACK，没存下回 RP-ERROR 111；RP 层很小，照 TS 24.011 手写，TPDU 仍由 warthog618/sms 解；`ims-probe` 不收短信，登记时也不说自己收；模拟核心网投短信、收回执在新文件 `internal/agent/simims/sms.go`（`DeliverSMS`、`SendMessage`、`TakesSMS`，加 `NoAsserted`），注销时先发一条登记已结束的 NOTIFY；不支持的请求和没加密的请求记进日志。
- 走主机的卡全程 16 kHz（设计见 docs 仓库 `docs/superpowers/specs/2026-12-23-wideband-16k-design.md`）：重采样在 `internal/agent/pcm/`，每通电话的采样率和给各个客户端的转换在 `internal/agent/service/audio_rate.go`，两种卡、新旧客户端的端到端测试在 `internal/agent/web/call_audio_rate_test.go`；网页取录音时长在 `ui/src/lib/recording.ts`，网页测试在 `ui/test/`（`pnpm test`）。
- 带 EVS 时走主机的卡是 48 kHz，走主机的通话到 App 和网页改用 Opus（设计见 docs 仓库 `docs/superpowers/specs/2026-12-24-swb-opus-design.md`）：线路用哪个采样率由 `internal/agent/hostvoice/hostvoice.go` 的 `voiceRate` 在启动时试出来；Opus 的编解码在新包 `internal/agent/opus/`，和客户端商定格式在新文件 `internal/agent/web/call_audio_format.go`；网页用浏览器自带的 WebCodecs（`ui/src/lib/callAudio.ts`，测试 `ui/test/call-audio.test.mjs`），不支持时照旧收发 PCM；App 用系统自带的 Opus，在 `handoff-ios/HandoffKit/Sources/HandoffKit/Voice/SocketAudio.swift`（测试 `SocketAudioTests.swift`）。录音和 AI 听到的声音不超过 16 kHz；EVS 电话里 AI 说话先向模型要 24 kHz，不认就用 16 kHz（`internal/agent/assistant/session.go` 的 `formatsFor`）。
- 每通电话的编码和采样率：通话接通后由 `internal/agent/service/audio_rate.go` 的 `keepSound` 存进通话记录的 `codec`、`rate` 两列（没接通的和以前的通话是空的，走模组的只有 8 kHz），接口字段同名；网页在专业模式下显示，App 由设置里的「显示通话编码」控制，默认不显示（`CallSound`，在 `handoff-ios/Handoff/Calling/InCallView.swift`）。模拟核心网让对方手机支持 EVS 用控制口的 `ims-evs`，`handoff-ios/dev/run-sim.sh host evs` 会打开它。
- App 的设置页按管什么分三组，在 `handoff-ios/Handoff/Settings/SettingsView.swift`：电话（来电处理、AI 代接、通话录音）、通知和显示、通用（连接、高级、关于）。通话录音在 `RecordingSettingsView.swift`，服务器地址和断开手机在 `ConnectionView.swift`，显示通话编码和日志在 `AdvancedView.swift`。只跟一张卡有关的设置在「SIM 卡」页，不放这里。
- App 的版本号形如 `0.2.193`：前两段在 `handoff-ios/Config/Base.xcconfig` 里手工改，第三段是提交数，由 `handoff-ios/dev/version.sh` 在编译时算出来，`build.sh`、`dev/install-device.sh` 和界面走查都用它。直接用 Xcode 编译的只有前两段。
- 每张卡选走主机还是走模组：选择存在 `internal/agent/settings/voice_line.go`，状态判断和切换在 `internal/agent/service/voice_line.go`，来回切换时改模组设置并重启在 `internal/agent/hostvoice/hostvoice.go`，接口在 `internal/agent/web/api_voice_line.go`，`HAOBOT_HOST_VOICE` 只作默认值（`cmd/haobot-agent/hostvoice.go`）；网页卡片在 `ui/src/components/VoiceLineCard.tsx`，App 在 `handoff-ios/HandoffKit/Sources/HandoffKit/VoiceLine.swift` 和 `handoff-ios/Handoff/Cards/VoiceLineSection.swift`。
- 掉线提醒：判断掉线和恢复在 `internal/agent/service/outage.go`，已经提醒过的存在设置项 `outages`；推送文字在 `internal/agent/notify/outage_note.go`，接线在 `cmd/haobot-agent/outage.go`；模拟核心网拒绝登记用控制口的 `ims-down`、`ims-up`（`internal/agent/simmodem/control.go`）。测试都在同目录的 `_test.go`。
- 网页的苹果推送设置（「设置 → 通知」里的「号码托管 App」）在 `ui/src/components/ApplePushForm.tsx`（第 4 阶段任务 5）；Bark 表单的来电铃声加了「跟随 iPhone」。
- App 这边解开推送内容、来电推送和通知的格式、铃声文件名在 `handoff-ios/HandoffKit/Sources/HandoffKit/Push.swift`，推送密钥（钥匙串）在 `PushKey.swift`，推送登记、推送环境和登记状态请求在 `PushRegistration.swift`，测试在 `handoff-ios/HandoffKit/Tests/HandoffKitTests/PushTests.swift`（第 4 阶段任务 6）。
- App 启动时由 `handoff-ios/Handoff/AppDelegate.swift` 建唯一的 `AppModel`；来电推送在 `handoff-ios/Handoff/Calling/PushCalls.swift` 收，交给常驻的 `CallKitBridge` 按来电报给系统，系统那边的接听、拒接等实时状态到了再发回家里（第 4 阶段任务 8）。模拟器没有系统通话界面，在那里来电和拨号都退回由 App 自己响铃、出声。
- 锁屏时被推送叫醒：`Library` 不碰本机副本（`persistent`），`Session` 分清「没有配对」和「解锁前读不了」，解锁后原地接上；测试在 `handoff-ios/HandoffKit/Tests/HandoffKitTests/LockedTests.swift`。推送登记在 `handoff-ios/HandoffKit/Sources/HandoffKit/PushRegistrar.swift`（测试 `PushRegistrarTests.swift`），签名权限在 `handoff-ios/Config/Handoff.entitlements`，测试版用 `dev/install-device.sh --dev` 装，配 `dev/run-sim.sh lan` 起的测试号小助（第 4 阶段任务 9）。
- 通知在手机上解开：解开、改写的逻辑在 `handoff-ios/HandoffKit/Sources/HandoffKit/NoteContent.swift`（测试 `NoteContentTests.swift`），扩展 `handoff-ios/HandoffNotify/NotificationService.swift` 只调用它（Info.plist 和权限在 `handoff-ios/Config/Notify-Info.plist`、`HandoffNotify.entitlements`，和 App 共用钥匙串组读推送密钥）；权限、验证码的「复制」按钮和点通知打开哪一页在 `handoff-ios/Handoff/Notifications.swift` 和 `AppModel.open`。模拟器的 `simctl push` 不经过扩展，扩展本身只能在真机上看；巡检带 `-HandoffWalk YES` 启动，不弹通知权限（第 4 阶段任务 10）。
- 通知设置页（推送状态、铃声）在 `handoff-ios/Handoff/Settings/NotifySettingsView.swift`，推送状态怎么显示在 `handoff-ios/HandoffKit/Sources/HandoffKit/PushRegistration.swift` 的 `PushState`（测试在 `PushTests.swift`），试听在 `Settings/SoundPreview.swift`。铃声文件放在 `handoff-ios/Handoff/Resources/Sounds/`，来自 Bark 仓库的 `Sounds` 文件夹（MIT，许可原文 `LICENSE-Bark.txt`，「关于」里注明），App 里不再联网下载铃声（第 4 阶段任务 11）。
- 手机配对数据及迁移测试在 `internal/agent/store/app_devices.go`、`internal/agent/store/app_devices_test.go`。配对码、手机鉴权和接口在 `internal/agent/web/app_auth.go`、`internal/agent/web/api_app.go`，接口测试在 `internal/agent/web/api_app_test.go`。管理页卡片在 `ui/src/components/AppDevices.tsx`。
- 每张卡的 AI 代接开关保存在 `internal/agent/settings/app.go`，接听入口和测试在 `cmd/haobot-agent/percard.go`、`cmd/haobot-agent/percard_test.go`。
- 来电规则与北京时间免打扰在 `internal/agent/callrules/rules.go`，设置存取在 `internal/agent/settings/calls.go`，手机接口在 `internal/agent/web/api_callrules.go`，各有同名的 `_test.go`（第 3 阶段任务 2）。
- 来电筛选和安全拒接在 `internal/agent/service/screen.go`，手机拒接接口在 `internal/agent/web/api_decline.go`，AI 接听提醒在 `internal/agent/notify/assistant_note.go`，分别配有同名的 `_test.go`。Bark 复用现有推送字段和队列（第 3 阶段任务 3）。
- 模拟助手台本、提示音及来电和接管测试在 `cmd/haobot-agent/simassistant.go`、`cmd/haobot-agent/simassistant_test.go`（第 3 阶段任务 4）。
- 手机分段读取短信和通话的接口及测试在 `internal/agent/web/app_copy.go`、`internal/agent/web/app_copy_test.go`。
- 文件证书的变更检查、热加载和握手测试在 `internal/agent/web/certreload.go`、`internal/agent/web/certreload_test.go`。
- 可信代理配置和请求来源地址解析在 `internal/agent/web/clientip.go`，测试在 `internal/agent/web/clientip_test.go`。
- 通话等待与保持新增 `internal/agent/media/hold_test.go`、`internal/agent/ims/hold_test.go`、`internal/agent/ims/mime.go`（从 3GPP TS 24.615 的 `multipart/mixed` 来电等待正文中提取 `application/sdp`）、`internal/agent/service/call_waiting.go` 和 `internal/agent/web/api_hold_test.go`（端到端测试加入 `internal/agent/hostvoice/e2e_test.go`）。保持期间的对话规则（路由集、重发 ACK、491、超时补 BYE）测试在 `internal/agent/ims/hold_dialog_test.go`，模组的多路指令在 `internal/agent/modem/call_test.go`，AI 代接和保持交错的情况在 `internal/agent/service/call_waiting_test.go`，网页选哪一通的测试在 `ui/test/call-focus.test.mjs`。
- 外呼重拨和排队：自动重拨在 `internal/agent/service/redial.go`，排队状态、按键和回听在 `internal/agent/service/queue.go`、`queue_audio.go`，回铃音在 `ringback.go`，请客服稍等的录音是 `please_wait.s16le`；话术判断和断句在 `internal/agent/assistant/queue_prompt.go`、`queue_turns.go`，云端识别在 `queue.go`，短文本复核在 `queue_review.go`；测试在同目录的 `_test.go` 和 `internal/agent/service/outbound_test.go`、`internal/agent/web/outbound_test.go`。网页在 `ui/src/components/QueueHandoff.tsx`、`ui/src/lib/outbound.ts`、`queueReplay.ts`。App 的端侧提示在 `handoff-ios/HandoffKit/Sources/HandoffKit/QueueIntent.swift`、`QueueCues.swift`、`QueueSuggestion.swift` 和 `handoff-ios/Handoff/Calling/QueueSpeech.swift`。
- 0 级短信（闪信）跟着来电显示：归到哪一通在 `internal/agent/service/flash.go`，给手机和网页的格式在 `internal/agent/web/call_flash.go`，来电推送里是 `text`（`internal/agent/notify/apple.go`），都配有测试。App 的文字在 `handoff-ios/Handoff/Calling/CallTexts.swift`；系统来电界面只能把它接在名字后面，写法在 `handoff-ios/HandoffKit/Sources/HandoffKit/FlashText.swift`，接听、拒接或结束时 `CallKitBridge` 换回原名。它照旧存进短信列表、照旧通知。走模组的卡要看模组存不存 0 级短信，而且通话中不读短信。模拟用控制接口 `flash`，界面走查是 `CallWalk/test20TextWithCall`。
- 拨号盘边拨边找联系人：按号码、九宫格拼音（62 是 ma）或首字母匹配，在 `handoff-ios/HandoffKit/Sources/HandoffKit/DialSearch.swift`，拼音用系统自带的转换，公司和称呼里读法不同的字（行、厦、会……）在同一文件的 `usualReadings` 里补。找的是手机通讯录（要打开「显示通讯录里的名字」）和通话记录里家里给的名字，只在手机上比对。粘贴时从文字里认出号码在 `PastedNumber.swift`，宁可认不出也不认错：短号和不带区号的座机要跟在「拨打」「客服」这类词后面，或者在开头。界面在 `handoff-ios/Handoff/Calling/DialPadView.swift`，测试是同名的 `DialSearchTests.swift`、`PastedNumberTests.swift` 和界面走查的 `test22DialSearchAndPaste`。
- 通话信号和断线提醒（只有主机通话量得到线路，走模组的卡只看得到手机到网关这一段）：丢包分级在 `internal/agent/quality/`（最近 5 秒里最差的一秒不算，最多抵掉 1 秒的语音，偶尔卡一下不提示）；每通电话的收包、静音包、RTCP 收包报告（`github.com/pion/rtcp`）和「对方没声音了」的判断在 `internal/agent/media/line.go`，网关现在每 5 秒也给对方发收包报告，对方在 SDP 里写明不要（`b=RS:0`、`b=RR:0`）就不发；是家里网关还是对方信号差，在 `internal/agent/service/call_quality.go` 里按出问题时模组的 LTE 信号判断，线路好的时候不问模组，责任在这次问题结束前不来回换；给手机和网页的格式在 `internal/agent/web/call_quality.go`。网关到手机、网页这一段由它们自己量：`handoff-ios/HandoffKit/Sources/HandoffKit/CallQuality.swift` 和 `ui/src/lib/callQuality.ts`，分级规则三处要一致。每通电话结束时，网关日志「通话结束」的 `line` 里有丢包、抖动、最长没声音的时间和来回时间，用来校准门限。模拟用控制接口 `line-*`、`signal-*` 和 `choke-audio`，界面走查是 `CallWalk/test21WhoseSignal`。
- 导出通话录音：录音栏右边的按钮打开系统分享页。下载、播放和导出共用 `handoff-ios/Handoff/Calls/RecordingPlayer.swift`，分享页在 `handoff-ios/Handoff/Shared/ShareSheet.swift`，文件由 `handoff-ios/HandoffKit/Sources/HandoffKit/Library.swift` 的 `recordingFile` 写出，留到下次导出、下次启动或移除手机时删除；测试是 `CallsTests.swift` 的 `recordingFiles` 和 `BehaviourWalk` 的 `test10ExportRecording`。

## 第三方依赖

本分支在上游之外加的依赖，都和主机 IMS 有关：

- `gvisor.dev/gvisor`（Apache-2.0）：用它的 TCP/IP 网络栈（`pkg/tcpip`）在程序里跑 ims 连接上的 IPv6、TCP、UDP。用 `go` 分支的 `v0.0.0-20261220043716-3658bf72ea64`，它要求 Go 1.27.4，所以 `go.mod` 的 `go` 行从上游的 `1.25.0` 改成了 `1.27.4`，`deploy/Dockerfile` 的构建阶段从 `golang:1.25-bookworm` 改成了 `golang:1.27-bookworm`（机主 2026-12-21 定的）。不用支持 Go 1.25 的旧版本，原因：2026-08 以前的 `pkg/sync/race_arm64.s` 把比较交换的操作数写错，arm64 上开 `-race` 时 TCP 处理协程会空转吃满 CPU，Mac 上的测试因此不可靠；更早的版本还有 `pkg/sync` 版本条件写错、`pkg/tcpip/stack/bridge_test.go` 包名不对的问题。`go` 分支的运行时常量（`pkg/sync/runtime_constants_go_impl.go`）是按它 `go.mod` 里的 Go 版本生成的，升级 Go 时 gVisor 要一起升，反过来也一样；构建镜像的 Go 版本要和它一致。
- AMR 编解码用系统库，经 cgo 动态链接：`opencore-amr`（AMR-NB 编解码、AMR-WB 解码，Apache-2.0）和 `vo-amrwbenc`（AMR-WB 编码，Apache-2.0）。Mac 上用 `brew install opencore-amr vo-amrwbenc` 装；镜像的构建阶段装 `libopencore-amrnb-dev libopencore-amrwb-dev libvo-amrwbenc-dev`，运行阶段装 `libopencore-amrnb0 libopencore-amrwb0 libvo-amrwbenc0`。`CGO_ENABLED=0` 编出的程序没有 AMR，`media.NewAMR` 返回 `media.ErrNoCodec`，主机线路的通话不能用，其他功能不受影响。
- Opus 用系统的 `libopus`（BSD-3-Clause），也经 cgo 动态链接。Mac 上用 `brew install opus` 装；镜像的构建阶段装 `libopus-dev`，运行阶段装 `libopus0`。`CGO_ENABLED=0` 编出的程序没有 Opus，App 和网页的通话声音都走 PCM。
- `github.com/emiago/sipgo`（BSD-2-Clause；依赖的 `gobwas/ws`、`gobwas/pool`、`gobwas/httphead`、`icholy/digest` 是 MIT，`golang.org/x/sync` 是 BSD-3-Clause）：SIP 消息、事务和收发。`internal/agent/sipnet` 让它跑在 `imsnet` 的网络栈上：UDP 和收 TCP 直接交给它我们的套接字；它自己拨 TCP 只会用系统网络，所以 TCP 由 `sipnet` 在 IMS 网络上拨好，经一个自造的 listener 交给它，它用系统网络拨号会直接失败。它对一个远端地址只记一条 TCP 连接，我们重新鉴权时会有从不同端口出去的两条，所以带 TCP 的请求都从 `sipnet` 的 `Send` 交给它，先让它记住对的那条；请求一点回音都没有时关掉它走的那条连接（`Send` 交回的 `reset`），下次从同一端口重新拨。自己拨的连接空闲 1 分钟就探一次对方还在不在，再过半分钟没有回答就关掉（`imsnet` 的 `KeepAlive`）。请求超过 min(1300, MTU−200) 字节就走 TCP（RFC 3261 18.1.1）。sipgo 不肯发超过 1300 字节的 UDP（`sip.UDPMTUSize`），应答也不例外，`sipnet` 把它放宽，长的由 `imsnet` 分片。`icholy/digest` 也直接用来读 401 里的鉴权要求。
- `github.com/damonto/wwan-go`（MIT）：QMI 的收发、客户端编号、WDA 数据格式和 WDS 数据连接，`internal/agent/qmi` 只把 libusb 的控制口包成它要的字节流。它对已经发出的客户端编号申请会自己等满 10 秒，模块不回话时 `StartData` 也要等这么久。`internal/agent/qmi/qmitest` 是模拟模块的 QMI 口，回包格式照 wwan-go 的线上格式写。
- `github.com/wmnsk/milenage`（MIT）：Milenage（TS 35.206）和 AUTS，`internal/agent/aka` 只包一层固定长度的接口，测试用 TS 35.208 测试集 1、3 核对。
- `github.com/pion/sdp/v3`（MIT，只依赖 `pion/randutil`）：SDP 的读写，`internal/agent/media/sdp.go` 只管挑 AMR 格式和 RFC 3312 前置条件的几行。
- `github.com/pion/rtp`（MIT，间接依赖 `github.com/pion/randutil`，MIT）：RTP 包的编解码和序号。抖动缓冲没用 `pion/interceptor` 的 `jitterbuffer`：它遇到丢包不会跳过、迟到的包也不丢，这些策略还得自己写，所以留着 `internal/agent/media/jitter.go`。
- `github.com/pion/rtcp`（MIT，没有别的依赖）：RTCP 收发报告的编解码，`internal/agent/media/line.go` 决定何时发、怎么解读。丢包和断线怎么算是照 RFC 3550 自己写的，没有参考 Linphone 的通话质量代码（AGPL）。
- 间接依赖 `github.com/google/btree`（Apache-2.0）、`golang.org/x/time`（BSD-3-Clause），都由 gVisor 带进来；`golang.org/x/term`、`golang.org/x/text` 也随它升了小版本。

## 合并时留意

`go.mod` 的 `go` 行（本分支 1.27.4）和 gVisor 依赖会冲突，`deploy/Dockerfile` 的构建镜像要跟着 `go` 行走，见上一节。

上游 `TODO.md` 的「更多推送渠道」已列出 Bark。如果上游实现自己的 Bark 渠道，两边的 Bark 文件及 `KindBark` 定义也会冲突。上游「服务端 + iOS App」计划中的远程短信推送、来电上报和 CallKit 接听，与本分支的后续阶段重叠。

每次合并时，`internal/agent/web/dist` 的冲突直接取任一方的完整目录，切勿手工合并生成文件。界面源码合并好后运行 `make ui`，提交重新生成的整个 `internal/agent/web/dist` 目录，再运行 `scripts/check.sh`。

## 开发环境备注

- 手机麦克风的声音不是匀着来的：iOS 一次给 App 100 毫秒，戴耳机时更多、也不准时。网关在 `internal/agent/service/mic_queue.go` 里排队，最多 640 毫秒：来晚一次就补一次静音，之后自然多等这么久；网络断过以后多等的部分，几秒内从最安静的地方剪掉。App 里的两个队列（`AudioLink.backlog`）要比它长，否则丢了网关看不见。每通电话结束时，「通话音频统计」里有每批平均几帧（5 帧是 100 毫秒）、丢了和剪掉多少。测试在 `mic_queue_test.go`。
- 每次新克隆仓库后，运行一次 `echo .cache/ >> .git/info/exclude` 以忽略本地 Go 缓存，这条规则未纳入版本控制。
- 上游远程仓库 `upstream` 指向 `https://github.com/f0rmatting/haobot.git`。从该地址新克隆后，运行 `git remote rename origin upstream`。
- 修改 `ui/` 下的任何文件后，将整个 `internal/agent/web/dist` 目录与界面源码一并提交。
- 在沙箱外运行 `make ui`，产物与仓库中提交的 `internal/agent/web/dist` 逐字节一致（2026-12-09 验证，pnpm 10.8.0）。
- Codex 沙箱中解析出的 pnpm 仓库位置与安装依赖时不同，`make ui` 调用的 `pnpm install` 会要求删除并重装 `ui/node_modules`。沙箱内使用 `cd ui && pnpm build` 复用已有依赖。该命令已在沙箱内构建成功，产物与已提交的 5 个文件逐字节一致。
- Go 检查统一运行 `scripts/check.sh`。单独运行 Go 命令前，先执行 `. scripts/env.sh`，Go 的构建缓存和模块缓存都位于仓库内的 `.cache/`。
