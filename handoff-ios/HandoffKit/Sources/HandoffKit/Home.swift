import Foundation

extension Callback {
    public var displayReason: String {
        if handledBy != "assistant", status == "missed" || status == "rejected" { return call.outcome }
        return reason
    }
}

public enum RecentItem: Identifiable, Sendable {
    case code(Message), assistant(CallRecord)

    public var id: String {
        switch self {
        case .code(let message): "message-\(message.id)"
        case .assistant(let call): "call-\(call.id)"
        }
    }

    fileprivate var date: Date {
        switch self {
        case .code(let message): message.sentAt
        case .assistant(let call): call.startedAt
        }
    }
}

public func recent(_ messages: [Message], _ calls: [CallRecord], now: Date) -> [RecentItem] {
    let day = now.addingTimeInterval(-86_400)...now.addingTimeInterval(3600)
    let codes = messages.filter { day.contains($0.sentAt) && $0.code?.isEmpty == false }
    let assistant = calls.filter { day.contains($0.startedAt) && $0.handledBy == "assistant" }
    let items = codes.map(RecentItem.code) + assistant.map(RecentItem.assistant)
    return Array(items.sorted { $0.date > $1.date }.prefix(5))
}
