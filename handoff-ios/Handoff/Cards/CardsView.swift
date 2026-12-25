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
        model.cardsPath = []
    }

    var body: some View {
        @Bindable var model = model
        NavigationStack(path: $model.cardsPath) {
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
                                else { ContentUnavailableView("没找到 SIM 卡", systemImage: "simcard") }
                            }
                            .allowsHitTesting(false)
                        }
                        .refreshable { await model.run { try await library.sync(.status) } }
                }
            }
            .navigationTitle("SIM 卡")
            .toolbarTitleDisplayMode(.inlineLarge)
            .modifier(PageFeedback())
            .navigationDestination(for: String.self) { id in
                if let store = stores[id], let settings = store.assistant {
                    NumberSettingPicker.ringDelay(settings.ringDelaySec, hasMultipleCards: library.cards.count >= 2) {
                        await store.setRingDelay($0)
                    }
                    .disabled(store.savingDelay)
                }
            }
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
        .onChange(of: model.isOffline) {
            if model.isOffline { model.cardsPath = [] }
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
                    cardPicker.pickerStyle(.inline)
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
                ForwardingSection(store: store)
            }
        }
        .listStyle(.insetGrouped)
        .task(id: LoadID(cardID: card.id, link: model.link)) {
            guard !model.isOffline else { return }
            await store.load()
        }
        .refreshable {
            await model.run { try await library.sync(.status) }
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
                    if let on = store.assistantOn {
                        Toggle("AI 替我接听", isOn: Binding(get: { on }, set: { value in
                            Task { await store.setAssistant(on: value) }
                        }))
                        .disabled(store.savingSwitch)
                    } else {
                        missingSetting
                    }
                    NavigationLink(value: card.id) {
                        FieldRow(label: "响多久后接", value: "\(assistant.ringDelaySec) 秒")
                    }
                    .disabled(store.savingDelay)
                } else {
                    Button("AI 代接没有打开，去设置里打开") {
                        model.settingsPath = [.assistant]
                        model.tab = .settings
                    }
                }
            } else {
                missingSetting
            }
        } header: {
            Text("没人接的时候")
        }
        .headerProminence(.increased)
    }

    @ViewBuilder private var missingSetting: some View {
        if store.hasLoaded {
            Button("再试一次") { Task { await store.load() } }
        } else {
            ProgressView()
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
        Section {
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
            }
            if number.isEmpty {
                FieldRow(label: "号码", value: "卡里没写号码")
            } else {
                FieldRow(label: "号码", value: phoneText(number))
                    .contentShape(Rectangle())
                    .onLongPressGesture { model.copy(number) }
                    .accessibilityAction(named: "拷贝") { model.copy(number) }
            }
            FieldRow(label: "运营商") {
                HStack {
                    Text(verbatim: operatorName)
                    SignalBars(bars: card.bars, link: model.link)
                }
            }
            if card.state.tone != .good { FieldRow(label: "状态", value: card.state.label) }
        } footer: {
            OfflineEditFooter()
        }
        .onChange(of: card.id) { editingName = false }
        .onChange(of: model.isOffline) {
            if model.isOffline { editingName = false }
        }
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
