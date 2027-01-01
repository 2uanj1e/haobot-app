import HandoffKit
import SwiftUI

struct HomeView: View {
    @Environment(AppModel.self) private var model
    let library: Library

    private var noRecords: Bool {
        library.messages.isEmpty && library.calls.isEmpty && library.callbacks.isEmpty
    }

    private var waiting: Bool { model.waitingForFirstSync && !library.hasStatus && noRecords }

    /// Offline before anything was ever stored here.
    private var nothingStored: Bool { model.isOffline && library.cards.isEmpty && noRecords }

    var body: some View {
        TimelineView(.everyMinute) { clock in
            List {
                if waiting {
                    ProgressView()
                        .frame(maxWidth: .infinity)
                        .listRowBackground(Color.clear)
                } else if nothingStored {
                    ContentUnavailableView("手机上还没有内容", systemImage: "wifi.slash", description: Text("连上家里后会自动出现"))
                        .listRowBackground(Color.clear)
                } else {
                    if library.cards.isEmpty {
                        if library.hasStatus && !model.isOffline {
                            Text(noCardsAdvice).foregroundStyle(.secondary)
                        }
                    } else {
                        Section {
                            ForEach(Array(library.cards.enumerated()), id: \.element.id) { index, card in
                                Button { model.openCards(card.id) } label: {
                                    CardRow(card: card, index: index, link: model.link)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    ActivitySections(library: library, minute: clock.date)
                }
            }
            .listStyle(.insetGrouped)
            .refreshable { await model.refresh { try await library.sync(nil) } }
        }
        .navigationTitle(title)
        .toolbarTitleDisplayMode(.inlineLarge)
        .modifier(nothingStored ? PageFeedback(offline: nil) : PageFeedback())
    }

    private var title: String {
        if nothingStored { return "连不上家里" }
        return waiting ? "首页" : homeTitle(library.cards, link: model.link)
    }
}

/// For when the gateway sees no module at all.
let noCardsAdvice = "检查家里模组的 USB 线和供电，插好会自动连上"

private struct CardRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    /// The symbol's own empty side, which shows where the bars stand below the number.
    @ScaledMetric(relativeTo: .body) private var barsMargin = 1.5
    let card: Card
    let index: Int
    let link: Live.Link

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 6))
            : AnyLayout(HStackLayout(spacing: 12))
        HStack(alignment: typeSize.isAccessibilitySize ? .firstLine : .center, spacing: 12) {
            Image(systemName: "simcard.fill")
                .font(.title3)
                .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .foregroundStyle(.white)
                .frame(width: 38, height: 38)
                .background(Color.card(index), in: RoundedRectangle(cornerRadius: 11))
                .accessibilityHidden(true)
            layout {
                VStack(alignment: .leading, spacing: 2) {
                    Text(card.name.isEmpty ? "SIM 卡" : card.name)
                        .font(.body.weight(.semibold))
                        .marksFirstLine()
                    if !card.identity.number.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        Text(phoneText(card.identity.number))
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if card.state.tone == .good {
                    SignalBars(bars: card.bars, link: link)
                        .padding(.leading, typeSize.isAccessibilitySize ? -barsMargin : 0)
                } else {
                    Text(card.state.label)
                        .font(.subheadline)
                        .foregroundStyle(card.state.tone.color)
                }
            }
        }
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
        .transaction { $0.animation = nil }
    }
}

private struct ActivitySections: View {
    @Environment(AppModel.self) private var model
    let library: Library
    let minute: Date

    var body: some View {
        // Messages can arrive between timeline ticks.
        let now = max(minute, Date.now)
        let waiting = Set(library.callbacks.map(\.id))
        let items = recent(library.messages, library.calls.filter { !waiting.contains($0.id) }, now: now)
        if !library.callbacks.isEmpty {
            Section("待回电") {
                ForEach(library.callbacks) { call in
                    HStack(spacing: 12) {
                        Button { model.homePath.append(.call(call.id)) } label: {
                            CallRow(name: model.names.name(call.number, server: call.name),
                                    time: timeText(call.startedAt, now: now), card: library.cardTag(for: call.deviceId),
                                    detail: call.displayReason, lineLimit: 2)
                        }
                        .buttonStyle(.plain)
                        CallbackButton(call: call.call, library: library)
                    }
                    .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                        Button("不用回了") {
                            Task { await model.run { try await library.callbackDone(call.id) } }
                        }
                        .disabled(model.isOffline)
                        .tint(.accentColor)
                    }
                }
            }
            .headerProminence(.increased)
        }
        if !items.isEmpty {
            Section("最近") {
                ForEach(items) { item in
                    switch item {
                    case .code(let message):
                        CodeRow(title: model.names.name(message.peer, server: message.name) + "的验证码",
                                time: timeText(message.sentAt, now: now), code: message.code ?? "",
                                open: { model.homePath.append(.thread(MessageRoute(conversation: message.conversationID))) }) {
                            Task { await model.copy(message) }
                        }
                    case .assistant(let call):
                        Button { model.homePath.append(.call(call.id)) } label: {
                            CallRow(name: model.names.name(call.number, server: call.name),
                                    time: timeText(call.startedAt, now: now), card: library.cardTag(for: call.deviceId),
                                    detail: call.line)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            .headerProminence(.increased)
        }
        if items.isEmpty && library.callbacks.isEmpty && !library.cards.isEmpty {
            Text("没有要回的电话，也没有新验证码")
                .font(.body)
                .foregroundStyle(.secondary)
        }
    }
}

private struct CallRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let name: String
    let time: String
    let card: CardTag?
    let detail: String
    var lineLimit: Int?

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline, spacing: 6))
        VStack(alignment: .leading, spacing: 2) {
            layout {
                Text(name)
                    .font(.body.weight(.semibold))
                    .lineLimit(typeSize.isAccessibilitySize ? nil : 1)
                    .frame(maxWidth: .infinity, alignment: .leading)
                Text(time)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: true, vertical: false)
            }
            layout {
                if let card { CardName(tag: card) }
                Text(detail).lineLimit(typeSize.isAccessibilitySize ? nil : lineLimit)
            }
            .font(.subheadline)
            .foregroundStyle(.secondary)
        }
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: [name, card?.spoken ?? "", detail, time].filter { !$0.isEmpty }.joined(separator: "，")))
    }
}
