import AVFAudio
import HandoffKit
import SwiftUI

struct CallDetailView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var editingNumber: String?
    @AppStorage(CallSound.preference) private var showsSound = false
    private var playback: RecordingPlayback { model.recording }
    let library: Library
    let id: Int

    var body: some View {
        let callback = library.callbacks.first { $0.id == id }
        let history = library.calls.first { $0.id == id }
        // Callbacks can finish syncing before the history block for this call.
        let call = history ?? callback?.call
        List {
            if let call {
                let name = model.names.name(call.number, server: call.name)
                let number = phoneText(call.number)
                VStack(spacing: 12) {
                    VStack(spacing: 6) {
                        AvatarView(name: name, path: call.avatar, size: 88)
                        Text(verbatim: name).font(.title2.weight(.semibold))
                        if phoneText(name) != number {
                            Text(verbatim: number).font(.body).foregroundStyle(.secondary)
                        }
                        if let rule = model.callRules?.rules?.rule(for: call.number) {
                            Text("来电规则：\(rule.action.title)").font(.subheadline).foregroundStyle(.secondary)
                        }
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityAddTraits(.isHeader)
                    .contextMenu {
                        Button("拷贝号码") { model.copy(call.number.filter { !$0.isWhitespace }) }
                        Button("为这个号码设规则") {
                            guard let store = model.callRules else { return }
                            Task {
                                if store.rules == nil { await store.load() }
                                guard model.callRules === store else { return }
                                if store.rules != nil { editingNumber = call.number }
                                else if let notice = store.notice { model.showToast(notice) }
                            }
                        }
                        .disabled(model.isOffline || model.callRules == nil)
                    }
                    CallbackButton(call: call, library: library)
                }
                .multilineTextAlignment(.center)
                .frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)

                Section {
                    FieldRow(label: "时间", value: call.startedAt.formatted(date: .abbreviated, time: .shortened))
                    if let card = library.cardTag(for: call.deviceId) {
                        FieldRow(label: "SIM 卡") { CardName(tag: card, dotSize: 18) }
                    }
                    let outcome = call.handledBy == "rule" ? call.line : call.outcome
                    if !outcome.isEmpty { Text(verbatim: outcome) }
                    if showsSound, let sound = call.sound { FieldRow(label: "编码", value: sound) }
                }
                if let summary = call.summary { SummarySection(summary: summary, hasLines: call.transcript?.isEmpty == false) }
                if let transcript = call.transcript, !transcript.isEmpty {
                    Section("对话") {
                        ForEach(Array(transcript.enumerated()), id: \.offset) { _, line in
                            TranscriptBubble(line: line)
                                .listRowInsets(EdgeInsets(top: 4, leading: 0, bottom: 4, trailing: 0))
                                .listRowBackground(Color.clear)
                                .listRowSeparator(.hidden)
                        }
                    }
                    .headerProminence(.increased)
                }
                if call.hasRecording, let api = model.session.api {
                    Section("录音") { RecordingPlayer(playback: playback, api: api, call: call) }
                        .headerProminence(.increased)
                        .disabled(model.voice?.link != nil || model.requestingCall)
                }
                if callback != nil {
                    Section {
                        Button("已处理") {
                            Task { await model.run { try await library.callbackDone(id) } }
                        }
                        .disabled(model.isOffline)
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle("通话详情")
        .navigationBarTitleDisplayMode(.inline)
        .toolbarBackground(.visible, for: .navigationBar)
        .navigationDestination(item: $editingNumber) { number in
            if let store = model.callRules { RuleEditor(store: store, number: number) }
        }
        .onChange(of: call == nil, initial: true) {
            if call == nil { dismiss() }
        }
        .onChange(of: history != nil) { wasInHistory, stillInHistory in
            if wasInHistory && !stillInHistory && callback != nil { dismiss() }
        }
        .onChange(of: scenePhase) {
            if scenePhase == .background { playback.pause() }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.interruptionNotification)
            .receive(on: DispatchQueue.main)) { note in
            if note.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt == AVAudioSession.InterruptionType.began.rawValue {
                playback.pause()
            }
        }
        .onReceive(NotificationCenter.default.publisher(for: AVAudioSession.routeChangeNotification)
            .receive(on: DispatchQueue.main)) { note in
            if note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt == AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue {
                playback.pause()
            }
        }
        .onDisappear { playback.close() }
        .modifier(PageFeedback())
    }
}

private struct SummarySection: View {
    @Environment(AppModel.self) private var model
    let summary: CallSummary
    let hasLines: Bool

    var body: some View {
        let brief = summary.brief?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let failed = summary.error?.isEmpty == false && hasLines
        let caller = summary.caller?.trimmingCharacters(in: .whitespacesAndNewlines)
        let fields = [("谁", caller == "未说明" ? nil : caller), ("什么事", summary.purpose),
                      ("急不急", urgency), ("回电", summary.callback)].compactMap { label, field -> (String, String)? in
            guard let value = field?.trimmingCharacters(in: .whitespacesAndNewlines), !value.isEmpty else { return nil }
            return (label, value)
        }
        if !brief.isEmpty || failed || !fields.isEmpty {
            Section("AI 问到的") {
                if !brief.isEmpty {
                    Text(verbatim: brief).contextMenu { Button("拷贝") { model.copy(brief) } }
                }
                if failed {
                    let text = "摘要没写出来，可以看下面的对话"
                    Text(text)
                        .foregroundStyle(.secondary)
                        .contextMenu { Button("拷贝") { model.copy(text) } }
                } else {
                    ForEach(fields, id: \.0) { label, value in
                        FieldRow(label: label, value: value)
                            .contextMenu { Button("拷贝") { model.copy(value) } }
                    }
                }
            }
            .headerProminence(.increased)
        }
    }

    private var urgency: String? {
        switch summary.urgency {
        case "高": "急"
        case "中": "一般"
        case "低": "不急"
        default: summary.urgency
        }
    }
}
