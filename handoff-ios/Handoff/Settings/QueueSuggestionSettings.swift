import FoundationModels
import SwiftUI

enum QueuePreferences {
    static let enabled = "queueSuggestion.onDevice"
    static let voicemail = "queueSuggestion.voicemail"
    static let language = "queueSuggestion.locale"
    static let speakOnHuman = "queueSuggestion.speakOnHuman"
    static let defaultLanguage = "zh-CN"
}

struct QueueSuggestionSettings: View {
    @AppStorage(QueuePreferences.enabled) private var enabled = true
    @AppStorage(QueuePreferences.voicemail) private var voicemail = true
    @AppStorage(QueuePreferences.speakOnHuman) private var speak = false
    @AppStorage(QueuePreferences.language) private var language = QueuePreferences.defaultLanguage

    var body: some View {
        List {
            if #available(iOS 26, *) {
                Section {
                    Toggle("本机识别电话提示", isOn: $enabled)
                        .accessibilityIdentifier("settings.localQueue")
                } footer: {
                    Text("外呼接通且通话页在前台时，iPhone 在本机识别排队话术和持续的等待音乐，仅提示你是否开启。不会为此调用千问或保存转写。")
                }
                if enabled {
                    Section {
                        Toggle("遇到语音信箱继续重拨", isOn: $voicemail)
                            .accessibilityIdentifier("settings.localVoicemail")
                    } footer: {
                        Text("自动重拨接通后，请保持通话页打开。前 20 秒内识别到明确的语音信箱播报会自动挂断再拨。没有本机语音资源时，仍会比对已知的标准信箱播报。红色挂断键始终停止。")
                    }
                    QueueLanguageSettings(language: $language)
                }
            } else {
                Section {
                    Text("本机排队提示需要 iOS 26 或更高版本。")
                }
            }
            Section {
                Toggle("接通后请客服稍等", isOn: $speak)
                    .accessibilityIdentifier("settings.queueGreeting")
                if speak {
                    Text("您好，我是机主的电话助手，正在通知本人接听，请稍等一下。")
                        .foregroundStyle(.secondary)
                }
            } header: {
                Text("AI 帮我等")
            } footer: {
                Text("默认关闭。下次从这台 iPhone 开启排队后，明确识别到人工客服时只播放一次固定问候，接手即停。不会代办业务。")
            }
            Section("手动开启") {
                Text("通话中点「更多」也能找到「AI 帮我等」。只有主动开启后，才将对方的声音交给千问识别，可能产生费用。开启前听到的明确按键要求由你确认。")
                Text("提醒接手时可以查看和回听刚才的开场白。内容只在通话期间临时保留，通知不显示原话。")
                    .foregroundStyle(.secondary)
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("排队提示")
        .navigationBarTitleDisplayMode(.inline)
    }
}

@available(iOS 26, *)
private struct QueueLanguageSettings: View {
    @Binding var language: String
    @State private var status: QueueSpeech.Status?
    @State private var installing = false
    @State private var failed = false
    @Environment(\.scenePhase) private var phase

    var body: some View {
        Section {
            Picker("语音识别语言", selection: $language) {
                Text("普通话").tag("zh-CN")
                Text("英语").tag("en-US")
            }
            .disabled(installing)
            if installing {
                HStack { ProgressView(); Text("正在下载语音资源") }
            } else {
                switch status {
                case .installed:
                    Label("本机语音资源已就绪", systemImage: "checkmark.circle")
                        .foregroundStyle(.secondary)
                case .downloadable:
                    Button("下载本机语音资源") { install() }
                case .downloading:
                    Label("系统正在下载语音资源", systemImage: "arrow.down.circle")
                case .unsupported:
                    Text("此设备暂不支持该语言的转写。排队请从「更多」手动开启。").foregroundStyle(.secondary)
                case nil:
                    ProgressView("正在检查语音资源")
                }
            }
            if failed {
                Text("下载未完成，请稍后重试。").foregroundStyle(.secondary)
            }
        } footer: {
            if status == .installed {
                if SystemLanguageModel.default.availability == .available && SystemLanguageModel.default.supportsLocale(Locale(identifier: language)) {
                    Text("遇到不明确的客服话术，Apple Intelligence 会在本机辅助判断。")
                } else {
                    Text("Apple Intelligence 当前不可用，仅根据明确的排队用语提示。")
                }
            } else {
                Text("语音资源用于本机识别排队和更多信箱话术。缺少资源时仍可检测等待音乐，通话中不会自动下载。")
            }
        }
        .task(id: language + (phase == .active ? ".active" : ".inactive")) {
            guard phase == .active else { return }
            status = nil
            failed = false
            let locale = Locale(identifier: language)
            repeat {
                let result = await QueueSpeech.status(locale: locale)
                guard !Task.isCancelled else { return }
                status = result
                if result != .downloading { return }
                do { try await Task.sleep(for: .seconds(3)) } catch { return }
            } while !Task.isCancelled
        }
    }

    private func install() {
        guard !installing else { return }
        installing = true
        failed = false
        let locale = Locale(identifier: language)
        Task {
            do { try await QueueSpeech.install(locale: locale) }
            catch { failed = true }
            status = await QueueSpeech.status(locale: locale)
            installing = false
        }
    }
}
