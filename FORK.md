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
| `internal/agent/notify/config.go` | 登记「苹果推送」渠道：`KindApple` 追加在 `Kinds` 末尾，`Config.Apple`、名称和就绪条件。 | 第 4 阶段任务 4 |
| `internal/agent/notify/notifier.go` | 新增 `Apple`；苹果推送渠道交给它发送，重试判断认得它的错误；短信验证码像 Bark 一样不等分类就推给苹果推送；响铃先直接发锁屏来电推送，不受「响铃提醒」规则管，也不进苹果推送的队列，免打扰的响铃另发一条安静提醒。 | 第 4 阶段任务 4 |
| `internal/agent/notify/message.go` | `Note` 新增卡、对方号码、对方称呼和通话记录编号，短信和通话通知填上。 | 第 4 阶段任务 4 |
| `internal/agent/notify/message.go` | AI 小结带上「是不是免打扰时写的」（`Note.Quiet`），苹果推送据此不出声。 | 第 4 阶段任务 12 真机修复 |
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

合并上游时，在 `handoff` 分支运行 `git fetch upstream && git merge upstream/main`。预计上表所列的接缝文件会发生冲突。

## 本分支独有的文件

- 第 3 阶段的专注模式快捷指令在 `handoff-ios/Handoff/SetQuietIntent.swift`，请求和时段测试在 `handoff-ios/HandoffKit/Tests/HandoffKitTests/QuietNowTests.swift`。临时免打扰沿用来电规则存储及手机鉴权，隐藏来电复用 App 的通话横幅。
- 第 3 阶段真机声音修复 1 新增 `internal/agent/web/call_audio_diagnostics.go`、`internal/agent/web/call_audio_device_test.go` 和 `handoff-ios/HandoffKit/Sources/HandoffKit/Voice/VoiceIO.swift`。
- 第 3 阶段独立审查修复新增 `internal/agent/settings/legacy_retention.go` 及同名测试、`internal/agent/service/call_control.go`、`internal/agent/service/call_media.go`、`internal/agent/service/caller_id.go`、`internal/agent/store/caller_id.go`、`internal/agent/web/call_target.go`。
- 相应测试在 `internal/agent/service/call_review_test.go`、`internal/agent/web/call_review_test.go`、`internal/agent/simmodem/cut_test.go`、`internal/agent/store/callback_rule_test.go`。手机通话请求标识和音频路由状态在 `handoff-ios/HandoffKit/Sources/HandoffKit/CallScope.swift`。

- 录音保留与用量统计在 `internal/agent/store/recording_retention.go`、`internal/agent/web/api_recordings.go`，测试在 `internal/agent/assistant/retention_test.go`、`internal/agent/web/api_recordings_test.go`。网页控件在 `ui/src/components/RecordingRetention.tsx`。手机沿用 `api_app.go` 和 `app_auth.go` 注册和授权接口。
- `handoff-ios/` 下的录音保留新增 `HandoffKit/Sources/HandoffKit/RecordingRetention.swift`、`HandoffKit/Tests/HandoffKitTests/RecordingRetentionTests.swift`、`Handoff/Settings/RecordingRetentionView.swift`、`HandoffUITests/RecordingWalk.swift`（第 3 阶段录音保留）。

- iPhone App 和 HandoffKit 包在 `handoff-ios/`，真机重新编译安装脚本为 `handoff-ios/dev/install-device.sh`。
- 部署与开发工具包括 `deploy/`（Dockerfile、Compose 配置、烟测脚本和部署说明）、`.dockerignore`、`scripts/env.sh`、`scripts/check.sh` 和 `FORK.md`。
- 模拟模组在 `internal/agent/simmodem/`，含说明和测试。接入文件为 `internal/agent/transport/sim.go`、`cmd/haobot-agent/sim.go` 和 `cmd/haobot-agent/sim_test.go`。
- 呼出电话的录音归属在 `internal/agent/service/dial_audio.go`，拨号音频和录音测试在 `internal/agent/service/dial_audio_test.go`。通话声音通道常开及拨号和接听前的等待在 `internal/agent/service/voice_ready.go`，测试在 `internal/agent/service/voice_ready_test.go`。
- 上行声音跟着下行走的实现在 `internal/agent/service/uplink_pace.go`，测试在 `internal/agent/service/uplink_pace_test.go`。
- 网页等待拨号及在通话结束时断开声音的逻辑在 `ui/src/lib/useAudioFollowsCall.ts`，麦克风 2 秒没接上才提醒的计时在 `ui/src/lib/useLasting.ts`。
- Bark 发送、存储和 Web 接口在 `internal/agent/notify/bark.go`、`internal/agent/settings/bark.go` 和 `internal/agent/web/api_bark.go`，各有同目录的 `_test.go` 测试。管理页表单为 `ui/src/components/BarkForm.tsx`。
- 苹果推送的发送（HTTP/2、.p8 签名令牌）和推送内容加密在 `internal/agent/apns/client.go`、`internal/agent/apns/seal.go`，测试在同目录的 `_test.go`；加密测试向量 `internal/agent/apns/testdata/seal-vector.json` 由 CryptoKit 生成，App 的测试用同一组值（第 4 阶段任务 2）。
- 手机的苹果推送登记在 `internal/agent/store/app_push.go`（表并入 `app_devices.go` 的 `appSchema`，移除手机时一起删除；同一手机重新配对时旧登记让位），推送密钥和每台手机的内容密钥在 `internal/agent/settings/apns.go` 封存，手机登记和网页接口在 `internal/agent/web/api_push.go`（由 `api_app.go` 的 `routeApp` 接入，手机白名单在 `app_auth.go`），`notify.ApplePhone` 在 `internal/agent/notify/apple_phone.go`；测试为同目录的 `app_push_test.go`、`apns_test.go`、`api_push_test.go`（第 4 阶段任务 3）。
- 「苹果推送」渠道、锁屏来电推送和推送内容格式在 `internal/agent/notify/apple.go`，测试在 `internal/agent/notify/apple_test.go`；组装在 `cmd/haobot-agent/apple.go`（测试 `apple_test.go`），网页的测试按钮在 `internal/agent/web/api_push.go`，响铃事件的接起时间测试在 `internal/agent/service/ring_event_test.go`。来电铃声可选「跟随 iPhone」（`notify.CallSoundSystem`），存在 Bark 设置里，Bark 遇到它用默认铃声（第 4 阶段任务 4）。
- 网页的「苹果推送」卡片在 `ui/src/components/ApplePushForm.tsx`（第 4 阶段任务 5）；Bark 表单的来电铃声加了「跟随 iPhone」。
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

## 合并时留意

上游 `TODO.md` 的「更多推送渠道」已列出 Bark。如果上游实现自己的 Bark 渠道，两边的 Bark 文件及 `KindBark` 定义也会冲突。上游「服务端 + iOS App」计划中的远程短信推送、来电上报和 CallKit 接听，与本分支的后续阶段重叠。

每次合并时，`internal/agent/web/dist` 的冲突直接取任一方的完整目录，切勿手工合并生成文件。界面源码合并好后运行 `make ui`，提交重新生成的整个 `internal/agent/web/dist` 目录，再运行 `scripts/check.sh`。

## 开发环境备注

- 每次新克隆仓库后，运行一次 `echo .cache/ >> .git/info/exclude` 以忽略本地 Go 缓存，这条规则未纳入版本控制。
- 上游远程仓库 `upstream` 指向 `https://github.com/f0rmatting/haobot.git`。从该地址新克隆后，运行 `git remote rename origin upstream`。
- 修改 `ui/` 下的任何文件后，将整个 `internal/agent/web/dist` 目录与界面源码一并提交。
- 在沙箱外运行 `make ui`，产物与仓库中提交的 `internal/agent/web/dist` 逐字节一致（2026-12-09 验证，pnpm 10.8.0）。
- Codex 沙箱中解析出的 pnpm 仓库位置与安装依赖时不同，`make ui` 调用的 `pnpm install` 会要求删除并重装 `ui/node_modules`。沙箱内使用 `cd ui && pnpm build` 复用已有依赖。该命令已在沙箱内构建成功，产物与已提交的 5 个文件逐字节一致。
- Go 检查统一运行 `scripts/check.sh`。单独运行 Go 命令前，先执行 `. scripts/env.sh`，Go 的构建缓存和模块缓存都位于仓库内的 `.cache/`。
