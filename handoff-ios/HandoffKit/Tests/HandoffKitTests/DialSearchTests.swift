import Foundation
import HandoffKit
import Testing

private typealias Reason = DialDirectory.Match.Reason

private func directory(_ people: [(String, [String])], calls: [CallRecord] = []) -> DialDirectory {
    DialDirectory(people: people.map { .init(name: $0.0, numbers: $0.1) }, calls: calls)
}

private func call(_ id: Int, _ number: String, name: String? = nil, avatar: String? = nil) throws -> CallRecord {
    var fields: [String: Any] = ["id": id, "deviceId": "sim", "number": number, "direction": "in",
                                 "status": "completed", "startedAt": "2026-12-11T06:00:00Z"]
    fields["name"] = name
    fields["avatar"] = avatar
    return try API.decode(JSONSerialization.data(withJSONObject: fields))
}

@Test(arguments: [
    ("妈妈", "62", Reason.pinyin("ma")),
    ("妈妈", "6262", .pinyin("ma ma")),
    ("张三", "94264726", .pinyin("zhang san")),
    ("张三", "9426", .pinyin("zhan")),
    ("张三", "97", .initials("zs")),
    ("张三", "947", .initials("zhs")),
    ("张三", "9726", .pinyin("z san")),
    ("张三", "942647", .pinyin("zhang s")),
    ("张三", "726", .pinyin("san")),
    // All initials, where the keys also begin zhi, li and hua.
    ("王志刚", "994", .initials("wzg")),
    ("王丽华", "954", .initials("wlh")),
    ("李华", "54", .pinyin("li")),
    ("张小明", "96", .initials("xm")),
    // Surnames with a reading of their own, and the usual one, which people type too.
    ("单晓乐", "7426", .pinyin("shan")),
    ("单晓乐", "326", .pinyin("dan")),
    ("曾先生", "9364", .pinyin("zeng")),
    // Read otherwise in a name than alone.
    ("工行", "44", .initials("gh")),
    ("中国银行", "9494", .initials("zgyh")),
    ("中国银行", "946644869464264", .pinyin("zhong guo yin hang")),
    ("李行长", "549", .initials("lhz")),
    ("厦门航空", "942636", .pinyin("xia men")),
    ("万科地产", "342426", .pinyin("di chan")),
    ("旅行社", "58946474", .pinyin("lu xing sh")),
    ("曾校长", "999", .initials("zxz")),
    ("王会长", "926448494264", .pinyin("wang hui zhang")),
    ("厦门旅行社", "96597", .initials("xmlxs")),
    ("空调师傅", "5873", .initials("ktsf")),
    ("音乐老师", "946983", .pinyin("yin yue")),
    ("乐乐", "5353", .pinyin("le le")),
    (String(repeating: "行长", count: 30), "9464", .pinyin("xing")),
    // lü is typed lu or lv, both 58.
    ("吕布", "58", .pinyin("lu")),
    ("張師傅", "977", nil),
    ("張師傅", "973", .initials("zsf")),
    ("🐱小明", "96", .initials("xm")),
    ("王Tom", "9866", .pinyin("w tom")),
    ("Tom Lee", "866", .letters("tom")),
    ("Tom Lee", "85", .letters("t l")),
    ("José", "5673", .letters("jose")),
    ("李4", "544", .pinyin("li4"))
])
private func spelledNames(name: String, typed: String, reason: Reason?) {
    #expect(directory([(name, ["13800138000"])]).matches(typed).first?.reason == reason)
}

@Test(arguments: [
    ("13", true), ("1380013", true), ("+8613800138000", true), ("+86138", true),
    // The middle or end takes four digits: fewer are in too many numbers.
    ("8000", true), ("000", false), ("0013", true),
    ("1", false), ("", false), ("+", false), ("+861", false), ("139", false), ("138*", false), ("13800138000#", false)
])
func numbersFound(typed: String, found: Bool) {
    let matches = directory([("赵", ["+86 138-0013-8000"])]).matches(typed)
    #expect(matches.map(\.number) == (found ? ["+8613800138000"] : []))
    #expect(matches.allSatisfy { $0.reason == .number })
}

@Test func bestMatchFirst() throws {
    let people = [("马云", ["13900000001"]), ("妈妈", ["13900000002", "02062345678"]), ("张马力", ["13900000003"]),
                  ("赵六", ["62000001"]), ("钱七", ["13900062620"]), ("孙八", ["6262"])]
    #expect(directory(people).matches("62").map(\.name) == ["妈妈", "妈妈", "马云", "孙八", "赵六", "张马力"])
    // Whoever was on the phone last leads those that match as well.
    let calls = try [call(2, "+8613900000003"), call(1, "13900000001")]
    #expect(directory(people, calls: calls).matches("62").map(\.name)
            == ["马云", "妈妈", "妈妈", "孙八", "赵六", "张马力"])
    // The whole number, the whole name, then the inside of a number.
    #expect(directory(people).matches("6262").map(\.name) == ["孙八", "妈妈", "妈妈", "钱七"])
    #expect(directory(people).matches("62", limit: 2).count == 2)
    // A name typed to its end, or by all its initials, before more of another.
    let family = directory([("李杰", ["13900000001"]), ("李莉", ["13900000002"]), ("李安", ["13900000003"]), ("李华", ["13900000004"])])
    #expect(family.matches("5454").map(\.name) == ["李莉", "李杰"])
    #expect(family.matches("54").first?.name == "李华")
}

@Test func namesFromHome() throws {
    let calls = try [call(4, "10086", name: "中国移动", avatar: "/api/yellowpages/logos/cmcc.svg"),
                     call(3, "13900000003", name: "张师傅", avatar: "/api/contacts/1/avatar?v=1"),
                     call(2, "13900000009"), call(1, "", name: "某人")]
    let book = directory([("张三", ["139 0000 0003"])], calls: calls)
    #expect(book.matches("10").map(\.name) == ["中国移动"])
    // The contact's name, as everywhere in the app, with the picture from home.
    let match = try #require(book.matches("97").first)
    #expect(match.name == "张三" && match.number == "13900000003" && match.avatar == "/api/contacts/1/avatar?v=1")
    #expect(book.matches("139").count == 1)
}

@Test func contactsWithTheSameNumber() throws {
    let calls = try [call(1, "02062345678", name: "某公司")]
    let book = directory([("爸爸", ["020-6234-5678"]), ("妈妈", ["02062345678", "020 62345678"]), ("家", ["+86 20 6234 5678"])], calls: calls)
    #expect(book.matches("66").map(\.name) == ["妈妈"] && book.matches("542").map(\.name) == ["家"])
    #expect(book.matches("68").isEmpty)
    // The name that the call history shows comes first.
    #expect(book.matches("020").first?.name == "爸爸" && book.matches("+862062345678").first?.name == "爸爸")
    #expect(book.matches("020").count == 3 && Set(book.matches("020").map(\.id)).count == 3)
}

@Test func sameNumberWrittenOtherwise() throws {
    let calls = try [call(2, "01062345678", name: "绿城物业"), call(1, "13900139000")]
    let book = directory([("物业", ["+86 10 6234 5678"]), ("张三", ["8613900139000"]), ("李四", ["0086 138 0013 8000"]),
                          ("客服", ["+86 400 820 8820"])], calls: calls)
    #expect(book.matches("0106234").map(\.name) == ["物业"] && book.matches("62345678").map(\.name) == ["物业"])
    #expect(book.matches("139").map(\.number) == ["+8613900139000"])
    #expect(book.matches("138").map(\.number) == ["+8613800138000"])
    #expect(book.matches("400").map(\.name) == ["客服"])
}

@Test func contactNumbersToDial() {
    let book = directory([("分机", ["010-62345678 转 801"]), ("空号", ["", "无"]), (" ", ["13800138000"])])
    #expect(book.matches("010").map(\.number) == ["01062345678"])
    #expect(book.matches("546").isEmpty && book.matches("138").isEmpty)
}
