import Foundation

public func codeText(_ code: String) -> String {
    guard (code.count == 6 || code.count == 8), code.allSatisfy({ $0.isASCII && $0.isNumber }) else { return code }
    let half = code.count / 2
    return "\(code.prefix(half)) \(code.suffix(half))"
}

func phoneKey(_ number: String) -> String {
    let compact = number.filter { !$0.isWhitespace && !"-()".contains($0) }
    if compact.hasPrefix("+86") { return String(compact.dropFirst(3)) }
    return compact
}

public func phoneText(_ number: String) -> String {
    let digits = phoneKey(number)
    guard !digits.isEmpty else { return "未知号码" }
    guard digits.allSatisfy({ $0.isASCII && $0.isNumber }) else { return number }
    let prefixLength: Int
    if digits.first == "1" && digits.count == 11 {
        prefixLength = 3
    } else if digits.count == 10 && (digits.hasPrefix("400") || digits.hasPrefix("800")) {
        prefixLength = 3
    } else if digits.first == "0" {
        prefixLength = digits.hasPrefix("010") || digits.hasPrefix("02") ? 3 : 4
        guard (7...8).contains(digits.count - prefixLength) else { return number }
    } else {
        return number
    }
    return "\(digits.prefix(prefixLength)) \(digits.dropFirst(prefixLength).dropLast(4)) \(digits.suffix(4))"
}

public func timeText(_ date: Date, now: Date) -> String {
    messageTime(date, now: now, inThread: false)
}

public func threadTimeText(_ date: Date, now: Date) -> String {
    messageTime(date, now: now, inThread: true)
}

private func messageTime(_ date: Date, now: Date, inThread: Bool) -> String {
    let calendar = Calendar(identifier: .gregorian)
    let today = calendar.startOfDay(for: now)
    let parts = calendar.dateComponents([.year, .month, .day, .hour, .minute], from: date)
    let days = calendar.dateComponents([.day], from: calendar.startOfDay(for: date), to: today).day!
    let clock = String(format: "%02d:%02d", parts.hour!, parts.minute!)
    if !inThread && days <= 0 { return clock }

    let day: String
    switch days {
    case 0: day = "今天"
    case 1: day = "昨天"
    case 2...6:
        let weekdays = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"]
        day = weekdays[calendar.component(.weekday, from: date) - 1]
    default:
        if parts.year == calendar.component(.year, from: now) {
            day = "\(parts.month!)月\(parts.day!)日"
        } else if inThread {
            day = "\(parts.year!)年\(parts.month!)月\(parts.day!)日"
        } else {
            day = "\(parts.year!)/\(parts.month!)/\(parts.day!)"
        }
    }
    return inThread ? "\(day) \(clock)" : day
}
