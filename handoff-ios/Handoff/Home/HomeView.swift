import HandoffKit
import SwiftUI

struct HomeView: View {
    @Environment(AppModel.self) private var model
    @ScaledMetric(relativeTo: .largeTitle) private var titleSize: CGFloat = 34
    @State private var availableWidth: CGFloat = 0
    let library: Library

    private var waiting: Bool {
        !model.firstSyncFinished && !library.hasStatus && library.messages.isEmpty &&
            library.calls.isEmpty && library.callbacks.isEmpty
    }

    var body: some View {
        let status = title
        // This root has no leading/back or trailing actions. Keep the full status inline
        // whenever it fits the native title margins; give longer statuses an unbounded row.
        let font = UIFont.systemFont(ofSize: titleSize, weight: .bold)
        let wraps = availableWidth > 0 && (status as NSString).size(withAttributes: [.font: font]).width > availableWidth
        return TimelineView(.everyMinute) { clock in
            List {
                if wraps {
                    HomeStatusHeading(title: status)
                        .listRowBackground(Color.clear)
                        .listRowSeparator(.hidden)
                }
                if waiting {
                    ProgressView()
                        .frame(maxWidth: .infinity)
                        .listRowBackground(Color.clear)
                } else {
                    if !library.cards.isEmpty {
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
            .refreshable { await model.run { try await library.sync(nil) } }
        }
        .onGeometryChange(for: CGFloat.self) { geometry in
            max(0, geometry.size.width - geometry.safeAreaInsets.leading - geometry.safeAreaInsets.trailing - 32)
        } action: { availableWidth = $0 }
        .navigationTitle(wraps ? "首页" : status)
        .toolbarTitleDisplayMode(.inlineLarge)
    }

    private var title: String {
        if case .offline = model.link { return homeTitle(library.cards, link: model.link) }
        return waiting ? "首页" : homeTitle(library.cards, link: model.link)
    }
}

private struct CardRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let card: Card
    let index: Int
    let link: Live.Link

    private static let colors: [Color] = [.blue, .orange, .green, .purple]

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 6))
            : AnyLayout(HStackLayout(spacing: 12))
        HStack(alignment: typeSize.isAccessibilitySize ? .top : .center, spacing: 12) {
            Image(systemName: "simcard.fill")
                .font(.title3)
                .dynamicTypeSize(...DynamicTypeSize.xxxLarge)
                .foregroundStyle(.white)
                .frame(width: 38, height: 38)
                .background(Self.colors[index % Self.colors.count], in: RoundedRectangle(cornerRadius: 11))
                .accessibilityHidden(true)
            layout {
                VStack(alignment: .leading, spacing: 2) {
                    Text(card.name.isEmpty ? "SIM 卡" : card.name)
                        .font(.body.weight(.semibold))
                    if !card.identity.number.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        Text(phoneText(card.identity.number))
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                if card.state.tone == .good {
                    SignalBars(bars: card.bars, link: link)
                } else {
                    Text(card.state.label)
                        .font(.subheadline)
                        .foregroundStyle(stateColor)
                }
            }
        }
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
        .transaction { $0.animation = nil }
    }

    private var stateColor: Color {
        switch card.state.tone {
        case .warning: .warningOrange
        case .bad: .red
        case .off: .secondary
        case .good: .green
        }
    }
}

private struct ActivitySections: View {
    @Environment(AppModel.self) private var model
    let library: Library
    let minute: Date

    var body: some View {
        // Messages can arrive between timeline ticks.
        let now = max(minute, Date.now)
        let items = recent(library.messages, library.calls, now: now)
        if !library.callbacks.isEmpty {
            Section("待回电") {
                ForEach(library.callbacks) { call in
                    HStack(spacing: 12) {
                        Button { model.openCalls(call.id) } label: {
                            CallRow(name: model.names.name(call.number, server: call.name),
                                    time: timeText(call.startedAt, now: now), detail: call.displayReason, lineLimit: 2)
                        }
                        .buttonStyle(.plain)
                        CallbackButton(call: call.call, library: library)
                    }
                    .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                        Button("已处理") {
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
                                code: message.code ?? "", open: { model.openMessages(message.conversationID) }) {
                            Task { await model.copy(message) }
                        }
                    case .assistant(let call):
                        Button { model.openCalls(call.id) } label: {
                            CallRow(name: model.names.name(call.number, server: call.name),
                                    time: timeText(call.startedAt, now: now),
                                    detail: call.line)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            .headerProminence(.increased)
        }
        if items.isEmpty && library.callbacks.isEmpty {
            Text("没有新消息")
                .font(.body)
                .foregroundStyle(.secondary)
        }
    }
}

private struct CallRow: View {
    @Environment(\.dynamicTypeSize) private var typeSize
    let name: String
    let time: String
    let detail: String
    var lineLimit: Int?

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 2))
            : AnyLayout(HStackLayout(alignment: .firstTextBaseline))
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
            Text(detail)
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .lineLimit(typeSize.isAccessibilitySize ? nil : lineLimit)
        }
        .contentShape(Rectangle())
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: [name, detail, time].filter { !$0.isEmpty }.joined(separator: "，")))
    }
}
