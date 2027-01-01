import Foundation

public enum CallKind: CaseIterable, Sendable { case all, missed, assistant }

// Library.calls is newest first across all SIMs, including unanswered attempts.
public func lastDialedNumber(in calls: [CallRecord], fallback: String) -> String? {
    for call in calls where call.direction == "out" {
        if let number = dialNumber(from: call.number) { return number }
    }
    return dialNumber(from: fallback)
}

public func filtered(_ calls: [CallRecord], _ kind: CallKind) -> [CallRecord] {
    switch kind {
    case .all: calls
    case .missed: calls.filter { $0.status == "missed" }
    case .assistant: calls.filter { $0.handledBy == "assistant" }
    }
}

public func durationText(_ seconds: Int) -> String {
    let seconds = max(0, seconds)
    let minutes = seconds / 60
    if minutes == 0 { return "\(seconds) 秒" }
    if minutes < 60 {
        return seconds % 60 == 0 ? "\(minutes) 分钟" : "\(minutes) 分 \(seconds % 60) 秒"
    }
    let hours = minutes / 60
    return minutes % 60 == 0 ? "\(hours) 小时" : "\(hours) 小时 \(minutes % 60) 分"
}

/// "EVS · 32 kHz"; nil when neither is known.
private func soundText(_ codec: String?, _ rate: Int?) -> String? {
    let parts = [codec ?? "", rate.map { $0 > 0 ? "\($0 / 1000) kHz" : "" } ?? ""].filter { !$0.isEmpty }
    return parts.isEmpty ? nil : parts.joined(separator: " · ")
}

extension LiveCall {
    public var sound: String? { soundText(codec, rate) }
}

extension CallSummary {
    /// Whether and when to call back; nil where the AI wrote that there is no need to.
    /// The same rule as callBackText on the web.
    public var callbackText: String? {
        guard let text = callback?.trimmingCharacters(in: .whitespacesAndNewlines), !text.isEmpty,
              !text.hasPrefix("小结没生成"),
              text.wholeMatch(of: /(?:不需要|不用|无需|不必)[^急，,。；;、\s]{0,6}[。.！!]?|(?:无|否|没有)[。.！!]?/) == nil
        else { return nil }
        return text
    }
}

extension CallRecord {
    public var sound: String? { soundText(codec, rate) }

    public var isUnseenMissedCall: Bool { direction == "in" && status == "missed" && !seen }

    public var line: String {
        if handledBy == "rule" { return "按你的规则挂断了" }
        if handledBy == "assistant", let brief = summary?.brief,
           !brief.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return brief }
        return outcome
    }

    public var outcome: String {
        // Under a second there is no length worth telling.
        func timed(_ text: String, _ joint: String, _ seconds: Int) -> String {
            seconds > 0 ? text + joint + durationText(seconds) : text
        }
        if handledBy == "assistant" {
            if status == "ringing" || status == "active" { return "AI 正在替你接听" }
            return timed("AI 替你接了", "，聊了 ", durationSec)
        }
        switch status {
        case "missed":
            guard let endedAt else { return "未接" }
            return timed("未接", "，响了 ", Int(endedAt.timeIntervalSince(startedAt)))
        case "rejected": return "已拒接"
        case "canceled": return "没打通"
        case "completed": return timed(direction == "out" ? "呼出" : "接听", " ", durationSec)
        case "ringing": return "正在响铃"
        case "dialing": return "正在呼叫"
        case "active": return "通话中"
        default: return ""
        }
    }
}
