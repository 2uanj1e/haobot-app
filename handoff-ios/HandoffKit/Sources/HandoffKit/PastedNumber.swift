import Foundation

/// The number to dial in copied text: 我的电话 138-0013-8000，到了打给我
/// gives 13800138000. Nil if there is none.
public func pastedNumber(in text: String) -> String? {
    // A long page is not a phone number.
    let text = (String(text.prefix(2000)).applyingTransform(.fullwidthToHalfwidth, reverse: false) ?? "")
        .replacingOccurrences(of: "(0)", with: "") // +44 (0)20: only dialed inside the country
        .replacingOccurrences(of: bankCard, with: "x", options: .regularExpression)
    if let number = first(phoneNumber, in: text) { return number }
    // Nothing but a number, of whatever kind: an extension, a short number of a company.
    let visible = text.unicodeScalars.filter { $0.properties.generalCategory != .format }
    return dialNumber(from: String(String.UnicodeScalarView(visible))).map(withCountry) ?? first(calledNumber, in: text)
}

/// With a + for the country: without it, 86 is not taken for China.
func withCountry(_ number: String) -> String {
    var number = number
    if number.hasPrefix("0086") { number = "+" + number.dropFirst(2) }
    else if number.range(of: "^86(1[3-9][0-9]{9}|0?[1-9][0-9]{8,10})$", options: .regularExpression) != nil { number = "+" + number }
    if number.hasPrefix("+860") { number = "+86" + number.dropFirst(4) }
    return number
}

/// What people put between the digits. Contacts wraps a number in invisible direction marks.
private let gap = #"[\s\p{Pd}\p{Cf}.·()]{0,3}"#

/// Four groups of four or more, in which 1381 2345 678 is not a mobile number.
private let bankCard = #"(?<![0-9])[3-6][0-9]{3}(?:[ -][0-9]{4}){3}(?:[ -][0-9]{1,3})?(?![0-9])"#

/// A mobile number as it is usually grouped.
private let grouped = "1[3-9][0-9]_[0-9]{4}_[0-9]{4}"

/// Mobile, 400 or 800, a landline with its area code, and another country's
/// on one line. A landline's last four digits are together, so that opening
/// hours after it are not taken for one more. The four digits of a room before
/// a whole number are not its beginning: 3栋1502 138 0013 8000.
private let phoneNumber = try! NSRegularExpression(pattern: alone([
    #"(?:(?:(?:\+|00)_)?86_)?(?:\#(grouped)|(?!\#(room))1_[3-9](?:_[0-9]){9}|[48]00(?:_[0-9]){7})"#,
    #"(?:(?:(?:\+|00)_)?86_0?|0)(?:10|2[0-9]|[3-9][0-9]{2})_(?!\#(grouped)(?![0-9]))[1-9][0-9]{2,3}_[0-9]{4}"#,
    #"(?:\+|00)(?!86)[1-9](?:[^\S\r\n]?[\p{Pd}\p{Cf}.·()]{0,2}[^\S\r\n]?[0-9]){6,14}"#
].joined(separator: "|").replacingOccurrences(of: "_", with: gap)))

private let room = "(?:[0-9]_){4}(?:1_[3-9](?:_[0-9]){9}|0(?:10|2[0-9])(?:_[0-9]){8})(?![0-9])"

/// Carriers, banks, emergency and government lines, such as 10086, 95588, 110
/// and 12345, and a local landline. These may as well be an amount, a code or
/// an address, so they follow a word for calling or who is called, or begin the text.
private let calledNumber = try! NSRegularExpression(pattern:
    #"(?:^[\s:是为]{0,3}|(?<=[拨打询系警]|电话|座机|热线|客服|致电|回电|举报|移动|联通|电信|铁路|电网|保险|速运|银行|[工农中建交招]行|(?i:tel|phone|call|sms))(?:号码?)?[\s:是为"“‘]{0,3}(?:\((?=9[56]))?)"#
    + alone("100[0-9]{2}|12[0-9]{3}|9[56][0-9]{3,4}|1010\(gap)[0-9]{4}|11(?:[0249]|18[35])|12[02]|[2-8][0-9]{2,3}\(gap)[0-9]{4}")
    + #"(?!\.[0-9]|\s*[元块万]|(?<!10000)\s*号)"#)

/// Not a part of a longer number.
private func alone(_ pattern: String) -> String { "(?<![0-9+])(?:\(pattern))(?![0-9])" }

private func first(_ pattern: NSRegularExpression, in text: String) -> String? {
    pattern.firstMatch(in: text, range: NSRange(text.startIndex..., in: text))
        .flatMap { Range($0.range, in: text) }
        .flatMap { dialNumber(from: withCountry(text[$0].filter { $0 == "+" || ($0.isASCII && $0.isNumber) })) }
}
