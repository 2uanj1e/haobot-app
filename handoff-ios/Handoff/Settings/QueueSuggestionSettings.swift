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
                    Toggle("排队时问我要不要 AI 帮我等", isOn: $enabled)
                        .accessibilityIdentifier("settings.localQueue")
                } footer: {
                    Text("通话页开着时才听。只在这台 iPhone 上识别，不上传也不保存")
                }
                if enabled {
                    Section {
                        Toggle("遇到语音信箱继续重拨", isOn: $voicemail)
                            .accessibilityIdentifier("settings.localVoicemail")
                    } footer: {
                        Text("自动重拨接通后，20 秒内听到信箱播报就挂断再拨")
                    }
                    QueueLanguageSettings(language: $language)
                }
            } else {
                Section {
                    Text("iOS 26 起才能听出在排队").foregroundStyle(.secondary)
                }
            }
            Section {
                Toggle("接通后请客服稍等", isOn: $speak)
                    .accessibilityIdentifier("settings.queueGreeting")
                // A row of its own: with the largest text it would push the switch off the screen.
                Text("听到真人就放一次：「您好，我是机主的电话助手，正在通知本人接听，请稍等一下。」")
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .listRowSeparator(.hidden, edges: .top)
            } header: {
                Text("AI 帮我等")
            } footer: {
                Text("通话中点「更多」开启。对方的声音会传给阿里云百炼识别，可能收费；听到的内容只在通话期间保留")
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("排队和重拨")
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
            Picker("对方说", selection: $language) {
                Text("普通话").tag("zh-CN")
                Text("英语").tag("en-US")
            }
            .pickerStyle(.segmented)
            .disabled(installing)
            if installing {
                HStack { ProgressView(); Text("正在下载语音资源") }
            } else {
                switch status {
                case .installed, nil:
                    EmptyView()
                case .downloadable:
                    Button("下载语音资源") { install() }
                case .downloading:
                    HStack { ProgressView(); Text("正在下载语音资源") }
                case .unsupported:
                    Text("这台 iPhone 听不懂这种语言。排队时点「更多」，选「AI 帮我等」").foregroundStyle(.secondary)
                }
            }
            if failed {
                Text("没下载完，等一会儿再试").foregroundStyle(.secondary)
            }
        } header: {
            Text("对方说的语言")
        } footer: {
            if status == .downloadable { Text("不下载的话，排队时只能听出等待音乐") }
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
