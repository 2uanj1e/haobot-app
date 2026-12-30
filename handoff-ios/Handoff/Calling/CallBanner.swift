import HandoffKit
import SwiftUI

extension AppModel {
    func callCardName(_ cardID: String) -> String? {
        guard let cards = session.library?.cards, cards.count > 1 else { return nil }
        return cards.first { $0.id == cardID }?.smsLabel
    }
}

struct CallBanner: View {
    @Environment(AppModel.self) private var model
    @State private var declining = false
    let center: CallCenter
    var insideCall = false

    var body: some View {
        VStack(spacing: 0) {
            if let other = center.otherRinging, let cards = model.session.library?.cards, cards.count > 1,
               let card = cards.first(where: { $0.calls.contains(other) }) {
                strip { Text("\(card.smsLabel)来电，交给 AI 接") }
            }
            if !insideCall {
                if let waiting = center.waitingCall {
                    waitingIncoming(waiting)
                }
                switch center.phase {
                case let .ringing(cardID, call, _, _):
                    incoming(cardID, call)
                case let .elsewhere(id, call):
                    otherCall(id, call)
                case .connecting:
                    reopen {
                        if let progress = center.connectingRedial { RedialStatus(progress: progress, attempt: center.displayedRedialAttempt(progress.attempt)) }
                        else { Text("正在接通…") }
                    }
                case let .active(_, call):
                    if call.state == "held" {
                        reopen { Text("已保持") }
                    } else if call.quality?.gone == true, model.freshStatus, !model.isOffline {
                        reopen { Text("听不到对方了，电话可能已断") }
                    } else if let queue = call.queue {
                        reopen { Text(queue.title) }
                    } else {
                        reopen {
                            HStack(spacing: 6) {
                                CallDuration(call: call, prefix: "通话中 ")
                                if let held = center.heldCall {
                                    Text("· 保持：\(model.names.name(held.call.number, server: held.call.name))")
                                        .lineLimit(1)
                                        .foregroundStyle(.secondary)
                                }
                            }
                        }
                    }
                case let .assistant(_, call, _):
                    let name = model.names.name(call.number, server: call.name)
                    reopen(.assistant) { Text("AI 正在替你接 \(name)") }
                case let .ended(message) where !model.endedWhileHidden:
                    strip { Text(model.endMessage(message)) }
                default: EmptyView()
                }
            }
        }
    }

    private func waitingIncoming(_ waiting: CallCenter.WaitingCall) -> some View {
        let name = model.names.name(waiting.call.number, server: waiting.call.name)
        let unavailable = !model.freshStatus || model.isOffline || model.requestingCall || center.switching
        // Somebody else's call has no page of its own to open.
        let page: AppModel.CallPage? = switch center.phase {
        case .elsewhere, .idle, .ended: nil
        case .assistant: .assistant
        case .ringing, .connecting, .active: .phone
        }
        return strip {
            HStack(spacing: 12) {
                Button {
                    if let page { model.callPage = page }
                } label: {
                    Text("新来电：\(name)")
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)
                        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                        .contentShape(Rectangle())
                }
                .disabled(page == nil)
                .accessibilityHint(page == nil ? "" : "打开通话界面")
                .accessibilityIdentifier("waiting.banner")
                Button {
                    guard !declining else { return }
                    declining = true
                    Task {
                        defer { declining = false }
                        await model.declineWaiting(center)
                    }
                } label: {
                    bannerIcon("phone.down.fill", color: .red)
                }
                .accessibilityLabel("拒接新来电")
                .accessibilityIdentifier("waiting.banner.decline")
                .disabled(unavailable)
                Button {
                    // The page opens with the call, see AppModel.observeCall.
                    model.answerWaiting(center, holdCurrent: true)
                } label: {
                    bannerIcon("phone.fill", color: .green)
                }
                .accessibilityLabel("保持并接听")
                .accessibilityIdentifier("waiting.banner.holdAccept")
                .disabled(unavailable || !center.canHoldCurrent)
            }
            .buttonStyle(.plain)
            .disabled(declining)
        }
    }

    private func incoming(_ cardID: String, _ call: LiveCall) -> some View {
        let name = model.names.name(call.number, server: call.name)
        let unavailable = !model.freshStatus || model.isOffline || model.requestingCall
        return strip {
            HStack(spacing: 12) {
                Button {
                    if center.isRinging(cardID, call) { model.callPage = .phone }
                } label: {
                    Text("来电：\(name)")
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)
                        .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                        .contentShape(Rectangle())
                }
                .accessibilityHint("打开来电界面")
                .accessibilityIdentifier("incoming.banner")
                Button {
                    guard !declining else { return }
                    declining = true
                    Task {
                        defer { declining = false }
                        guard model.freshStatus, !model.isOffline, center.isRinging(cardID, call) else { return }
                        await center.decline()
                    }
                } label: {
                    bannerIcon("phone.down.fill", color: .red)
                }
                .accessibilityLabel("拒接")
                .accessibilityHint(model.callRules?.rules?.decline == "assistant" ? "交给 AI" : "")
                .accessibilityIdentifier("incoming.banner.decline")
                .disabled(unavailable)
                Button {
                    if center.isRinging(cardID, call) { model.answer(center) }
                } label: {
                    bannerIcon("phone.fill", color: .green)
                }
                .accessibilityLabel("接听")
                .accessibilityIdentifier("incoming.banner.answer")
                .disabled(unavailable)
            }
            .buttonStyle(.plain)
            .disabled(declining)
        }
    }

    private func bannerIcon(_ name: String, color: Color) -> some View {
        Image(systemName: name)
            .resizable().scaledToFit()
            .frame(width: 20, height: 20)
            .foregroundStyle(.white)
            .frame(width: 44, height: 44)
            .background(color, in: Circle())
    }

    private func otherCall(_ id: String, _ call: LiveCall) -> some View {
        let recoverable = center.canEndPrevious(cardID: id, call: call)
        let prefix = model.callCardName(id).map { $0 + " · " } ?? ""
        let connected = call.answeredAt != nil || call.state == "active" || call.state == "held"
        let status = call.state == "held" ? "已保持" : connected ? "已接通" :
            call.redial?.nextAt != nil ? "等待重拨" : "仍在呼叫"
        return strip {
            HStack(spacing: 12) {
                Text(prefix + (recoverable ? "本机上次外呼" : "此线路通话") + status)
                    .frame(maxWidth: .infinity, alignment: recoverable ? .leading : .center)
                if recoverable && model.freshStatus && model.link == .online {
                    Button(role: .destructive) {
                        Task { @MainActor in
                            guard center === model.callCenter, model.freshStatus, model.link == .online,
                                  center.canEndPrevious(cardID: id, call: call) else { return }
                            if !(await center.endPrevious(cardID: id, call: call)),
                               center.canEndPrevious(cardID: id, call: call) {
                                model.showToast(center.notice ?? "结束失败，请重试")
                            }
                        }
                    } label: {
                        Label(call.redial != nil && !connected ? "停止重拨" : "挂断", systemImage: "phone.down.fill")
                            .frame(minHeight: 44)
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.red)
                    .disabled(center.endingPrevious)
                    .accessibilityIdentifier("call.recover.end")
                }
            }
        }
    }

    private func reopen<Label: View>(_ page: AppModel.CallPage = .phone, @ViewBuilder _ label: () -> Label) -> some View {
        Button { model.callPage = page } label: {
            strip {
                HStack {
                    Image(systemName: "phone.fill").foregroundStyle(.green).accessibilityHidden(true)
                    label()
                }
            }
        }
        .buttonStyle(.plain)
    }

    private func strip<Content: View>(@ViewBuilder _ content: () -> Content) -> some View {
        content()
            .font(.subheadline.weight(.semibold))
            .multilineTextAlignment(.center)
            .fixedSize(horizontal: false, vertical: true)
            .padding(.horizontal)
            .padding(.vertical, 4)
            .frame(maxWidth: .infinity, minHeight: 44)
            .background(.bar, ignoresSafeAreaEdges: [])
            .contentShape(Rectangle())
    }
}
