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
| `internal/agent/notify/config.go` | 登记 Bark 推送渠道、名称、配置及就绪条件。Bark 追加在 `Kinds` 末尾以保留上游渠道的位置。管理页的显示顺序由 `ui/src/components/NotifySettings.tsx` 定义，Bark 排第一。 | 7 |
| `internal/agent/notify/message.go` | 为通知标记事件类型、通话记录标识和 AI 小结的紧急程度。 | 7 |
| `internal/agent/notify/notifier.go` | 将 Bark 渠道的通知交给 Bark 发送端。 | 7 |
| `internal/agent/settings/settings.go` | 只为三个群机器人读取 Webhook 配置。 | 7 |
| `internal/agent/web/api_notify.go` | 群机器人设置与测试接口只接受三个 Webhook 渠道。 | 7 |
| `internal/agent/settings/settings.go` | 加载通知配置时读取 Bark 设置及本机加密保存的凭据。 | 8 |
| `internal/agent/web/api_notify.go` | 在通知设置应答中加入 Bark 的公开字段，注册保存和测试路由。 | 8 |
| `ui/src/lib/api.ts` | 声明 Bark 设置类型及保存、测试请求。 | 8 |
| `ui/src/components/NotifySettings.tsx` | 将 Bark 放在渠道首位，显示配置状态和表单，共用开关、密文输入和结果组件。 | 8 |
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
- 手机配对数据及迁移测试在 `internal/agent/store/app_devices.go`、`internal/agent/store/app_devices_test.go`。配对码、手机鉴权和接口在 `internal/agent/web/app_auth.go`、`internal/agent/web/api_app.go`，接口测试在 `internal/agent/web/api_app_test.go`。管理页卡片在 `ui/src/components/AppDevices.tsx`。
- 每张卡的 AI 代接开关保存在 `internal/agent/settings/app.go`，接听入口和测试在 `cmd/haobot-agent/percard.go`、`cmd/haobot-agent/percard_test.go`。
- 来电规则与北京时间免打扰在 `internal/agent/callrules/rules.go`，设置存取在 `internal/agent/settings/calls.go`，手机接口在 `internal/agent/web/api_callrules.go`，各有同名的 `_test.go`（第 3 阶段任务 2）。
- 来电筛选和安全拒接在 `internal/agent/service/screen.go`，手机拒接接口在 `internal/agent/web/api_decline.go`，AI 接听提醒在 `internal/agent/notify/assistant_note.go`，分别配有同名的 `_test.go`。Bark 复用现有推送字段和队列（第 3 阶段任务 3）。
- 模拟助手台本、提示音及来电和接管测试在 `cmd/haobot-agent/simassistant.go`、`cmd/haobot-agent/simassistant_test.go`（第 3 阶段任务 4）。
- 手机分段读取短信和通话的接口及测试在 `internal/agent/web/app_copy.go`、`internal/agent/web/app_copy_test.go`。
- 文件证书的变更检查、热加载和握手测试在 `internal/agent/web/certreload.go`、`internal/agent/web/certreload_test.go`。
- 可信代理配置和请求来源地址解析在 `internal/agent/web/clientip.go`，测试在 `internal/agent/web/clientip_test.go`。
- 导出通话录音：录音栏右边的按钮打开系统分享页。下载、播放和导出共用 `handoff-ios/Handoff/Calls/RecordingPlayer.swift`，分享页在 `handoff-ios/Handoff/Shared/ShareSheet.swift`，文件由 `handoff-ios/HandoffKit/Sources/HandoffKit/Library.swift` 的 `recordingFile` 写出，留到下次导出、下次启动或移除手机时删除；测试是 `CallsTests.swift` 的 `recordingFiles` 和 `BehaviourWalk` 的 `test10ExportRecording`。

## 合并时留意

`go.mod` 的 `go` 行（本分支 1.27.4）和 gVisor 依赖会冲突，`deploy/Dockerfile` 的构建镜像要跟着 `go` 行走。

### 主机 IMS、语音线路、掉线提醒与呼叫等待/保持（同期与 `callkit` 分支共享）

- Go 版本升至 1.27.4（配合 `gvisor.dev/gvisor` 用户态网络栈）；新增 `internal/agent/{qmi,imsnet,sipnet,ims,aka,media,opus,pcm,hostvoice,simims}/`，AMR 编解码经 cgo 链接 `opencore-amr` / `vo-amrwbenc`，Opus 经 cgo 链接 `libopus`，`CGO_ENABLED=0` 时可正常回退。仓库不含任何 3GPP EVS 源码或二进制，仅保留可选的 `evsshim` 构建接口（`libevsshim.*` 已在 `.gitignore` 中忽略）。
- 命令行新增 `ims-probe`、`ims-mode` 子命令和 `-host-voice` / `-host-voice-quality` 参数（`cmd/haobot-agent/{imsprobe,imsmode,hostvoice}.go`）。
- 按卡切换主机/模组语音线路与通话编码/采样率显示（`internal/agent/service/{voice_line,audio_rate,host_voice}.go`、`internal/agent/settings/voice_line.go`、`internal/agent/web/{api_voice_line,call_audio_format}.go`、`ui/src/components/VoiceLineCard.tsx`、`handoff-ios/Handoff/Cards/VoiceLineSection.swift`）。
- 掉线与恢复提醒（`internal/agent/service/outage.go`、`internal/agent/notify/outage_note.go`、`cmd/haobot-agent/outage.go`、`NotifyRules.skipOutages`）。
- 通话中来电呼叫等待 / 保持 / 切换通话（`internal/agent/service/call_waiting.go`、`POST /api/devices/{id}/call/hold`、`CallCenter.swift`、`SystemCalls.swift`、`CallKitBridge.swift`、`InCallView.swift`、`AssistantCallView.swift`、`CallBanner.swift`）；`main` 分支保留免费 Apple 账号架构，来电和等待提醒在 App 内显示与接听，不包含 PushKit/APNs。
- iOS 设置页重整为「电话 / 通用」（新增 `RecordingSettingsView`、`ConnectionView`、`AdvancedView`、`LogView`），`dev/version.sh` 自动附加提交数版本号。
- 外呼自动重拨与「AI 帮我等」（`internal/agent/service/{redial,queue,queue_audio}.go`、`internal/agent/assistant/queue*.go`、`ui/src/components/QueueHandoff.tsx`、`ui/src/lib/{outbound,queueReplay}.ts`、`handoff-ios/Handoff/Calling/{CallAppearance,QueueSpeech}.swift`、`handoff-ios/Handoff/Settings/QueueSuggestionSettings.swift`、`handoff-ios/HandoffKit/Sources/HandoffKit/{MailboxAnnouncement,Queue*,VoicemailIntent}.swift`）：支持忙线自动重拨、本机语音信箱检测、排队自动按键、端侧排队话术/音乐提示、人工接通提醒与开场白回听、可选固定普通话「请客服稍等」短句（`please_wait.s16le`），以及 `POST /api/devices/{id}/call/{redial,queue,queue/replay}` 接口。
- 多路通话的修复（`internal/agent/ims/call.go`、`internal/agent/modem/call.go`、`internal/agent/service/{calls,call_waiting,assistant}.go`、`ui/src/lib/{callAudio,callFocus,refreshStatus}.ts`、`CallCenter.swift`、`CallKitBridge.swift`）：保持和接第二路失败时回到原来那通；会话刷新按网络应答的间隔来；模组切换只发一次 `AT+CHLD=2`；AI 接听后 15 秒没有声音就放开通话，网页可以接过或挂断；网页分清自己的和 iPhone 的通话。
- 「AI 帮我等」的话术规则和断句在 `internal/agent/assistant/queue_prompt.go`、`queue_turns.go`、`queue_review.go`，App 端对应 `QueueCues.swift`，两边共用 `HandoffKitTests/Fixtures/queue.json` 里的例子，改一边要同时改另一边。按键时限按网关时钟算（应答头 `X-Gateway-Time`）。
- 0 级短信（闪信）跟着来电显示：归到哪一通在 `internal/agent/service/flash.go`，给手机和网页的格式在 `internal/agent/web/call_flash.go`；App 的文字在 `handoff-ios/Handoff/Calling/CallTexts.swift` 和 `HandoffKit` 的 `FlashText.swift`，网页在 `CallCenter.tsx`。它照旧存进短信列表、照旧通知。走模组的卡要看模组存不存 0 级短信，而且通话中不读短信。模拟用控制接口 `flash`，界面走查是 `CallWalk/test20TextWithCall`。`callkit` 分支还会把它放进来电推送，显示在系统来电界面的名字后面。
- 通话信号和断线提醒（只有主机通话量得到线路，走模组的卡只看得到手机到网关这一段）：丢包分级在 `internal/agent/quality/`；每通电话的收包、静音包、RTCP 收包报告（`github.com/pion/rtcp`，MIT）和「对方没声音了」的判断在 `internal/agent/media/line.go`，网关每 5 秒也给对方发收包报告，对方在 SDP 里写明不要就不发；是家里网关还是对方信号差，在 `internal/agent/service/call_quality.go` 里按出问题时模组的 LTE 信号判断；给手机和网页的格式在 `internal/agent/web/call_quality.go`。网关到手机、网页这一段由它们自己量：`handoff-ios/HandoffKit/Sources/HandoffKit/CallQuality.swift` 和 `ui/src/lib/callQuality.ts`，分级规则三处要一致。日志「通话结束」的 `line` 里有丢包、抖动、最长没声音的时间和来回时间，用来校准门限。模拟用控制接口 `line-*`、`signal-*` 和 `choke-audio`，界面走查是 `CallWalk/test21WhoseSignal`。
- 删除不再使用的 `internal/agent/assistant/resample.go`（改用 `internal/agent/pcm`）。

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
- 拨号盘边拨边找联系人：按号码、九宫格拼音（62 是 ma）或首字母匹配，在 `handoff-ios/HandoffKit/Sources/HandoffKit/DialSearch.swift`，拼音用系统自带的转换，公司和称呼里读法不同的字（行、厦、会……）在同一文件的 `usualReadings` 里补。找的是手机通讯录（要打开「显示通讯录里的名字」）和通话记录里家里给的名字，只在手机上比对。粘贴时从文字里认出号码在 `PastedNumber.swift`，宁可认不出也不认错：短号和不带区号的座机要跟在「拨打」「客服」这类词后面，或者在开头。界面在 `handoff-ios/Handoff/Calling/DialPadView.swift`，测试是同名的 `DialSearchTests.swift`、`PastedNumberTests.swift` 和界面走查的 `test22DialSearchAndPaste`。
