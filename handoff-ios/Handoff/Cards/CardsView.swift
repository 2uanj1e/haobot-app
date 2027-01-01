import HandoffKit
import SwiftUI

struct CardsView: View {
    @Environment(AppModel.self) private var model
    @State private var stores: [String: CardStore] = [:]
    let library: Library
    let api: API

    private var selected: Card? {
        library.cards.first { $0.id == model.selectedCardID } ?? library.cards.first
    }

    /// A notification may be about a card that comes with the first sync.
    private var awaitsCard: Bool {
        guard !model.firstSyncFinished, let id = model.selectedCardID else { return false }
        return !library.cards.contains { $0.id == id }
    }

    private func settleSelection() {
        guard model.selectedCardID != selected?.id else { return }
        model.selectedCardID = selected?.id
    }

    var body: some View {
        NavigationStack {
            Group {
                if let card = selected {
                    if let store = stores[card.id] {
                        CardPage(library: library, card: card, store: store)
                    } else {
                        ProgressView()
                    }
                } else {
                    List {}
                        .overlay {
                            Group {
                                if model.waitingForFirstSync { ProgressView() }
                                else if model.isOffline { ContentUnavailableView("连上家里后才能看", systemImage: "simcard") }
                                else {
                                    ContentUnavailableView("没找到 SIM 卡", systemImage: "simcard", description: Text(noCardsAdvice))
                                }
                            }
                            .allowsHitTesting(false)
                        }
                        .refreshable { await model.refresh { try await library.sync(.status) } }
                }
            }
            .navigationTitle("SIM 卡")
            .toolbarTitleDisplayMode(.inlineLarge)
            .modifier(PageFeedback.settings)
        }
        .onChange(of: library.cards, initial: true) { previous, cards in
            stores = stores.filter { id, _ in cards.contains { $0.id == id } }
            for card in cards {
                if let store = stores[card.id] {
                    if previous.first(where: { $0.id == card.id })?.name != card.name {
                        store.receivedName(card.name)
                    }
                } else {
                    stores[card.id] = CardStore(api: api, cardID: card.id)
                }
            }
            if !awaitsCard { settleSelection() }
        }
        .onChange(of: model.firstSyncFinished) {
            guard model.firstSyncFinished else { return }
            if let id = model.selectedCardID, !library.cards.isEmpty, id != selected?.id { model.showToast("没找到这张卡") }
            settleSelection()
        }
        .onChange(of: library.cards.map { stores[$0.id]?.notice }) {
            for card in library.cards {
                if let store = stores[card.id], let text = store.notice {
                    model.showToast(text)
                    store.clearNotice()
                }
            }
        }
    }
}

private struct CardPage: View {
    private struct LoadID: Equatable {
        let cardID: String
        let link: Live.Link
    }

    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    let library: Library
    let card: Card
    let store: CardStore

    var body: some View {
        List {
            if library.cards.count >= 2 {
                if typeSize.isAccessibilitySize {
                    cardPicker.pickerStyle(.inline).labelsHidden()
                } else {
                    cardPicker.pickerStyle(.segmented)
                        .listRowInsets(EdgeInsets())
                        .listRowBackground(Color.clear)
                }
            }
            CardInformation(card: card, store: store)
            if let voice = card.voice, voice.state != .off {
                VoiceLineSection(library: library, card: card, voice: voice, store: store)
            }
            if !model.isOffline {
                assistantSection
                if store.canAskForwarding { ForwardingSection(store: store) }
            }
        }
        .listStyle(.insetGrouped)
        .task(id: LoadID(cardID: card.id, link: model.link)) {
            guard !model.isOffline else { return }
            await store.load()
        }
        .refreshable {
            await model.refresh { try await library.sync(.status) }
            if !model.isOffline { await store.load() }
        }
    }

    private var cardPicker: some View {
        Picker("SIM 卡", selection: Binding(get: { card.id }, set: { model.selectedCardID = $0 })) {
            ForEach(library.cards) { item in
                Text(item.id == card.id ? store.pendingName ?? item.smsLabel : item.smsLabel).tag(item.id)
            }
        }
    }

    private var assistantSection: some View {
        Section {
            if let assistant = store.assistant {
                if assistant.enabled {
                    if !assistant.problem.isEmpty {
                        Button(action: openAssistant) {
                            Text(verbatim: assistant.setupProblem).foregroundStyle(Color.warningOrange)
                        }
                    }
                    if let on = store.assistantOn {
                        Toggle("AI 代接", isOn: Binding(get: { on }, set: { value in
                            Task { await store.setAssistant(on: value) }
                        }))
                        .disabled(store.savingSwitch)
                    } else {
                        missingSetting
                    }
                } else {
                    Button("去设置里打开 AI 代接", action: openAssistant)
                }
            } else {
                missingSetting
            }
        } header: {
            Text("没人接的时候")
        }
    }

    private func openAssistant() {
        model.settingsPath = [.assistant]
        model.tab = .settings
    }

    private var missingSetting: some View {
        FieldRow(label: "AI 代接") {
            if store.hasLoaded {
                Button("再试一次") { Task { await store.load() } }
            } else {
                ProgressView()
            }
        }
    }
}

private struct CardInformation: View {
    @Environment(AppModel.self) private var model
    @State private var editingName = false
    @State private var draftName = ""
    let card: Card
    let store: CardStore

    var body: some View {
        let number = card.identity.number.trimmingCharacters(in: .whitespacesAndNewlines)
        let state = card.state
        Section {
            if state.tone != .good, !lineSaysIt {
                VStack(alignment: .leading, spacing: 4) {
                    FieldRow(label: "状态") { Text(verbatim: state.label).foregroundStyle(state.tone.color) }
                    if let detail = state.detail, !detail.isEmpty { note(detail) }
                    if !model.isOffline, let remedy = state.remedy { note(remedy) }
                }
                .accessibilityElement(children: .combine)
            }
            Button {
                draftName = store.pendingName ?? card.name
                editingName = true
            } label: {
                FieldRow(label: "名称") {
                    HStack(spacing: 4) {
                        Text(verbatim: store.pendingName ?? card.smsLabel)
                        Image(systemName: "pencil").font(.body).foregroundStyle(Color.accentColor).accessibilityHidden(true)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(model.isOffline || store.renaming)
            .alert("改名", isPresented: $editingName) {
                TextField("名称", text: $draftName)
                Button("改名") {
                    let name = draftName
                    Task { await store.rename(name) }
                }
                .disabled(model.isOffline || trimmedCardName(draftName) == nil)
                Button("取消", role: .cancel) {}
            } message: {
                if draftName.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars.count > 24 {
                    Text("最多 24 个字")
                }
            }
            if number.isEmpty {
                FieldRow(label: "号码", value: "卡里没写号码")
            } else {
                FieldRow(label: "号码", value: phoneText(number))
                    .contextMenu { Button("拷贝号码") { model.copy(number) } }
            }
            if !operatorName.isEmpty {
                FieldRow(label: "运营商") {
                    HStack {
                        Text(verbatim: operatorName)
                        if card.online, card.connected, card.modem.registered {
                            SignalBars(bars: card.bars, link: model.link)
                        }
                    }
                }
            }
            if state.tone == .good, card.health.level == "warn", !card.health.summary.isEmpty {
                // It works all the same, so nothing but this line speaks of it.
                FieldRow(label: "状态", value: card.health.summary)
            }
        }
        .onChange(of: card.id) { editingName = false }
        .onChange(of: model.isOffline) {
            if model.isOffline { editingName = false }
        }
    }

    /// The chosen line, further down, already carries the same word.
    private var lineSaysIt: Bool {
        guard let voice = card.voice, voice.line != nil, voice.state != .off else { return false }
        return voice.label == card.state.label
    }

    private func note(_ text: String) -> some View {
        Text(verbatim: text).font(.footnote).foregroundStyle(.secondary)
    }

    private var operatorName: String {
        switch card.modem.operator.uppercased() {
        case "CHINA MOBILE": "中国移动"
        case "CHN-UNICOM", "CHINA UNICOM": "中国联通"
        case "CHN-CT", "CHINA TELECOM": "中国电信"
        case "CBN", "CHINA BROADNET": "中国广电"
        default: card.modem.operator
        }
    }
}
