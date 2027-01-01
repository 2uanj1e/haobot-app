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
    @Environment(\.dynamicTypeSize) private var typeSize
    @State private var declining = false
    let center: CallCenter
    var insideCall = false

    /// With the largest text a line holds only a few characters beside the buttons.
    private var callerLines: Int { typeSize.isAccessibilitySize ? 4 : 2 }

    var body: some View {
        VStack(spacing: 0) {
            if !insideCall, let waiting = center.waitingCall {
                waitingBanner(waiting)
                Divider()
            }
            if !insideCall {
                switch center.phase {
                case let .ringing(cardID, call, _, _):
                    incoming(cardID, call)
                case let .elsewhere(id, call):
                    otherCall(id, call)
                case .connecting:
                    reopen {
                        if let progress = center.connectingRedial { RedialStatus(progress: progress, attempt: center.displayedRedialAttempt(progress.attempt)) }
                        else { Text(center.dialing ? "正在呼叫…" : "正在接通…") }
                    }
                case let .active(_, call):
                    if call.state == "held" {
                        reopen { Text("通话已保持") }
                    } else if let reception = CallReception(call.quality, link: nil), reception.isGone, let note = reception.note,
                              model.freshStatus, !model.isOffline {
                        reopen { Text(verbatim: note) }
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
                    reopen(.assistant) { Text("AI 正在替你接 \(name) 的电话") }
                case let .ended(message) where !model.endedWhileHidden:
                    strip { Text(model.endMessage(message)) }
                default: EmptyView()
                }
            }
        }
    }

    private func waitingBanner(_ waiting: CallCenter.WaitingCall) -> some View {
        let name = model.names.name(waiting.call.number, server: waiting.call.name)
        let unavailable = !model.freshStatus || model.isOffline || model.requestingCall || center.switching
        // Somebody else's call has no page of its own to open.
        let page: AppModel.CallPage? = switch center.phase {
        case .elsewhere, .idle, .ended: nil
        case .assistant: .assistant
        case .ringing, .connecting, .active: .phone
        }
        let holds = switch center.phase {
        case .connecting: true
        case let .active(_, call): call.state != "held"
        case let .assistant(id, _, _): id == waiting.cardID
        case let .elsewhere(id, call): id == waiting.cardID && call.state == "active"
        case .ringing, .idle, .ended: false
        }
        return strip {
            HStack(spacing: 12) {
                Button {
                    if let page { model.callPage = page }
                } label: {
                    Text("\(model.callCardName(waiting.cardID) ?? "")新来电：\(name)")
                        .lineLimit(callerLines)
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
                .accessibilityHint(model.declineGoesToAssistant(waiting) ? "交给 AI" : "")
                .accessibilityIdentifier("waiting.banner.decline")
                .disabled(unavailable)
                Button {
                    // The page opens with the call, see AppModel.observeCall.
                    model.answerWaiting(center, holdCurrent: true)
                } label: {
                    bannerIcon("phone.fill", color: .green)
                }
                .accessibilityLabel(holds ? "保持并接听" : "接听")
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
                    Text("\(model.callCardName(cardID) ?? "")来电：\(name)")
                        .lineLimit(callerLines)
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
                .accessibilityHint(model.declineGoesToAssistant ? "交给 AI" : "")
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
        let who = model.callCardName(id)
        let held = call.state == "held"
        let connected = call.answeredAt != nil || call.state == "active" || held
        let redialing = call.redial != nil && !connected
        // Our own call from before the app was closed, or one of another device.
        let status: (ours: String, others: String) = if held {
            ("上次拨的电话还保持着", "在别处的通话已保持")
        } else if connected {
            ("上次拨的电话还没挂断", "正在别处通话")
        } else if redialing {
            ("上次的自动重拨还没停", "正在别处自动重拨")
        } else {
            ("上次拨的电话还在呼叫", call.incoming ? "的来电正在别处接听" : "正在别处拨号")
        }
        return strip {
            HStack(spacing: 12) {
                Text(verbatim: recoverable ? (who ?? "") + status.ours : (who ?? "这张卡") + status.others)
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
                        Label(redialing ? "停止重拨" : "挂断", systemImage: "phone.down.fill")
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
            .background(.bar, ignoresSafeAreaEdges: .top)
            .contentShape(Rectangle())
    }
}
