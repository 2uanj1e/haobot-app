import HandoffKit
import Testing

@MainActor @Test func names() {
    let book = NameBook()
    book.set([("张师傅", ["+86 138-1234-5678", "10086"])])
    #expect(book.name("13812345678", server: nil) == "张师傅")
    #expect(book.name("13812345678", server: "网页名字") == "张师傅")
    #expect(book.name("10086", server: nil) == "张师傅")
    #expect(book.name("", server: nil) == "未知号码")
    #expect(DialDirectory(people: book.people).matches("97").first?.name == "张师傅")
    book.set([])
    #expect(book.people.isEmpty)
    #expect(book.name("10086", server: "中国移动") == "中国移动")
    #expect(book.name("10086", server: nil) == "10086")
}
