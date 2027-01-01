import Foundation
import HandoffKit
import Testing

@Test func texts() {
    #expect(codeText("384921") == "384 921")
    #expect(codeText("12345678") == "1234 5678")
    #expect(codeText("1234") == "1234" && codeText("A1B2C3") == "A1B2C3")
    #expect(phoneText("13812345678") == "138 1234 5678" && phoneText("+8613812345678") == "138 1234 5678")
    #expect(phoneText("075512345678") == "0755 1234 5678" && phoneText("02012345678") == "020 1234 5678")
    #expect(phoneText("07551234567") == "0755 123 4567")
    #expect(phoneText("4008001234") == "400 800 1234" && phoneText("4008") == "4008")
    #expect(phoneText("10086") == "10086" && phoneText("") == "未知号码")
}

@Test func shortTimes() throws {
    let calendar = Calendar(identifier: .gregorian)
    func date(_ year: Int, _ month: Int, _ day: Int) throws -> Date {
        try #require(calendar.date(from: DateComponents(year: year, month: month, day: day, hour: 9, minute: 5)))
    }
    let now = try date(2026, 11, 1)
    #expect(timeText(now, now: now) == "09:05")
    #expect(try timeText(date(2026, 10, 31), now: now) == "昨天")
    #expect(try timeText(date(2026, 10, 3), now: now) == "10月3日")
    #expect(try timeText(date(2025, 10, 3), now: now) == "2025/10/3")
}

@Test func recentWeekdays() throws {
    let calendar = Calendar(identifier: .gregorian)
    func date(_ month: Int, _ day: Int, _ hour: Int, _ minute: Int = 0) throws -> Date {
        try #require(calendar.date(from: DateComponents(year: 2026, month: month, day: day, hour: hour, minute: minute)))
    }

    let friday = try date(12, 11, 23)
    #expect(try timeText(date(12, 11, 14, 5), now: friday) == "14:05")
    #expect(try timeText(date(12, 10, 0), now: friday) == "昨天")
    for (day, weekday) in [(9, "周三"), (8, "周二"), (7, "周一"), (6, "周日"), (5, "周六")] {
        #expect(try timeText(date(12, day, 0), now: friday) == weekday)
    }
    #expect(try timeText(date(12, 4, 23, 59), now: friday) == "12月4日")
    let sunday = try date(12, 13, 0)
    #expect(try timeText(date(12, 11, 23), now: sunday) == "周五")
    #expect(try timeText(date(12, 10, 23), now: sunday) == "周四")

    // In Los Angeles, March 8 has 23 hours and November 1 has 25.
    #expect(try timeText(date(3, 7, 23, 55), now: date(3, 9, 0, 5)) == "周六")
    #expect(try timeText(date(11, 1, 0, 5), now: date(11, 2, 0, 5)) == "昨天")
}

@Test func threadTimestamps() throws {
    let calendar = Calendar(identifier: .gregorian)
    func date(_ year: Int, _ month: Int, _ day: Int, _ hour: Int, _ minute: Int) throws -> Date {
        try #require(calendar.date(from: DateComponents(year: year, month: month, day: day, hour: hour, minute: minute)))
    }
    let now = try date(2026, 12, 12, 22, 30)
    #expect(try threadTimeText(date(2026, 12, 12, 22, 20), now: now) == "今天 22:20")
    #expect(try threadTimeText(date(2026, 12, 11, 21, 35), now: now) == "昨天 21:35")
    #expect(try threadTimeText(date(2026, 12, 9, 9, 12), now: now) == "周三 09:12")
    #expect(try threadTimeText(date(2026, 12, 6, 0, 4), now: now) == "周日 00:04")
    #expect(try threadTimeText(date(2026, 12, 5, 22, 25), now: now) == "12月5日 22:25")
    #expect(try threadTimeText(date(2025, 12, 5, 22, 25), now: now) == "2025年12月5日 22:25")
    #expect(try threadTimeText(date(2026, 12, 31, 23, 59), now: date(2027, 1, 1, 0, 1)) == "昨天 23:59")
}
