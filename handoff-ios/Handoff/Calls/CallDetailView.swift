import AVFAudio
import HandoffKit
import SwiftUI

struct CallDetailView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var editingNumber: String?
    private nonisolated struct SharedFile: Identifiable { let id: URL }
    @State private var shared: SharedFile?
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
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityAddTraits(.isHeader)
                    .contextMenu {
                        if dialNumber(from: call.number) != nil {
                            Button("拷贝号码") { model.copy(call.number.filter { !$0.isWhitespace }) }
                        }
                    }
                    if dialNumber(from: call.number) != nil { contactButtons(call) }
                }
                .multilineTextAlignment(.center)
                .frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)

                Section {
                    let outcome = call.handledBy == "rule" ? call.line : call.outcome
                    if !outcome.isEmpty { Text(verbatim: outcome) }
                    FieldRow(label: "时间", value: threadTimeText(call.startedAt, now: .now))
                    if let card = library.cardTag(for: call.deviceId) {
                        FieldRow(label: "SIM 卡") { CardName(tag: card, dotSize: 18) }
                    }
                    if showsSound, let sound = call.sound { FieldRow(label: "编码", value: sound) }
                }
                if callback != nil {
                    Section {
                        Button("不用回了") {
                            Task { await model.run { try await library.callbackDone(id) } }
                        }
                        .disabled(model.isOffline)
                    }
                }
                if let summary = call.summary {
                    SummarySection(summary: summary, name: name, hasLines: call.transcript?.isEmpty == false)
                }
                if call.hasRecording, let api = model.session.api {
                    Section("录音") {
                        RecordingPlayer(playback: playback, api: api, call: call) { export($0, of: call, name: name) }
                    }
                        .headerProminence(.increased)
                        .disabled(model.voice?.link != nil || model.requestingCall)
                }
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
                ruleSection(call.number)
            }
        }
        .listStyle(.insetGrouped)
        .overlay { if call == nil { ProgressView() } }
        .navigationTitle("通话详情")
        .navigationBarTitleDisplayMode(.inline)
        .toolbarBackground(.visible, for: .navigationBar)
        .navigationDestination(item: $editingNumber) { number in
            if let store = model.callRules { RuleEditor(store: store, number: number) }
        }
        .onChange(of: call == nil) {
            if call == nil { dismiss() }
        }
        .onChange(of: model.callPage) { shared = nil }
        .onChange(of: model.tab) { shared = nil } // a notification was opened
        .sheet(item: shownFile) { file in
            ShareSheet(file: file.id) { shared = nil }
                .ignoresSafeArea()
                .presentationDetents([.medium, .large])
        }
        .task(id: library.persistent ? model.link : nil) { await fetchMissing() }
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

    /// The call's page can only come up once this is gone, so both change in the same step.
    private var shownFile: Binding<SharedFile?> {
        Binding { model.callPage == nil ? shared : nil } set: { shared = $0 }
    }

    private func export(_ recording: Data, of call: CallRecord, name: String) -> Bool {
        guard model.callPage == nil,
              let file = library.recordingFile(recording, of: call, name: name) else { return false }
        shared = SharedFile(id: file)
        return true
    }

    private var isMissing: Bool {
        !library.calls.contains { $0.id == id } && !library.callbacks.contains { $0.id == id }
    }

    /// A notification opens a call that is often not on this phone yet.
    private func fetchMissing() async {
        guard isMissing, library.persistent else { return }
        let text: String
        do {
            try await library.sync(.calls)
            text = "这条通话记录已经删了"
        } catch {
            // The app is only waking up. This runs again when the link is there, or is not.
            if model.link == .connecting { return }
            text = "连上家里才能看这通电话"
        }
        guard !Task.isCancelled, isMissing else { return }
        model.showToast(text)
        dismiss()
    }

    private func contactButtons(_ call: CallRecord) -> some View {
        VStack(spacing: 6) {
            HStack(spacing: 24) {
                if !call.peer.isEmpty {
                    Button { model.openMessages(Conversation.ID(cardID: call.deviceId, peer: call.peer)) } label: {
                        Image(systemName: "message.fill")
                            .font(.body)
                            .foregroundStyle(Color.primary)
                            .frame(width: 44, height: 44)
                            .background(Color(uiColor: .tertiarySystemFill), in: Circle())
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("发短信")
                }
                CallbackButton(call: call, library: library)
            }
            .dynamicTypeSize(...DynamicTypeSize.accessibility1) // the circles do not grow
            if let issue = library.callIssue(cardID: call.deviceId) {
                Text(issue).font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    private func ruleSection(_ number: String) -> some View {
        Section {
            if let store = model.callRules, let rules = store.rules {
                // One link with or without a rule: it must stay while its editor makes or moves one.
                NavigationLink {
                    RuleEditor(store: store, number: number)
                } label: {
                    if let rule = rules.rule(for: number) {
                        FieldRow(label: "来电规则", value: rule.action.title)
                    } else {
                        Text("为这个号码设规则")
                    }
                }
            } else {
                Button("为这个号码设规则") {
                    guard let store = model.callRules else { return }
                    Task {
                        await store.load()
                        guard model.callRules === store else { return }
                        if store.rules != nil { editingNumber = number }
                        else if let notice = store.notice { model.showToast(notice) }
                    }
                }
            }
        }
        .disabled(model.isOffline || model.callRules == nil)
    }
}

private struct SummarySection: View {
    @Environment(AppModel.self) private var model
    let summary: CallSummary
    /// What the page calls the caller already.
    let name: String
    let hasLines: Bool

    var body: some View {
        let brief = summary.brief?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let failed = summary.error?.isEmpty == false && hasLines
        let known: [(String, String?)] = [("回电", summary.callbackText), ("急不急", summary.urgency == "高" ? "急" : nil),
                                          ("对方", summary.caller), ("来意", brief.isEmpty ? summary.purpose : nil)]
        let fields = known.compactMap { label, field -> (String, String)? in
            guard let value = field?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !value.isEmpty, value != "未说明", value != name else { return nil }
            return (label, value)
        }
        if !brief.isEmpty || failed || !fields.isEmpty {
            Section("小结") {
                if !brief.isEmpty {
                    Text(verbatim: brief).contextMenu { Button("拷贝") { model.copy(brief) } }
                }
                if failed {
                    Text("小结没写出来，看下面的对话").foregroundStyle(.secondary)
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
}
