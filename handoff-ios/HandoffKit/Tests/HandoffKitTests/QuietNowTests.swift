import Foundation
import HandoffKit
import Testing

private let focused = #"{"rules":[],"quiet":{"enabled":true,"from":"23:00","to":"07:00","override":"on","source":"focus","until":"2026-12-13T15:30:00.123456789Z"},"decline":"assistant"}"#
private let scheduled = #"{"rules":[],"quiet":{"enabled":true,"from":"23:00","to":"07:00","override":"","source":"","until":""},"decline":"assistant"}"#

@Test func quietNowAndBeijingSchedule() throws {
    var rules: CallRules = try API.decode(Data(focused.utf8))
    let noon = try #require(goTime("2026-12-13T12:00:00+08:00"))
    let expiry = try #require(goTime("2026-12-13T15:30:00.123456789Z"))
    let morning = try #require(goTime("2026-12-14T07:00:00+08:00"))
    #expect(rules.isQuiet(noon))
    #expect(rules.quietState(noon)?.source == .focus)
    #expect(rules.quietState(noon)?.until == expiry)
    #expect(rules.quietState(expiry)?.source == .schedule)
    #expect(rules.quietState(expiry)?.until == morning)
    #expect(rules.quietState(morning.addingTimeInterval(-1))?.until == morning)
    #expect(rules.quietState(morning) == nil)

    rules.quiet.enabled = false
    #expect(!rules.isQuiet(expiry))
    rules.quiet.source = "manual"
    rules.quiet.until = "2026-12-13T13:00:00+08:00"
    #expect(rules.quietState(noon)?.source == .manual)
    #expect(!rules.isQuiet(noon.addingTimeInterval(3600)))
    rules.quiet.until = "not a date"
    #expect(!rules.isQuiet(noon))
    rules.quiet.until = ""
    #expect(rules.isQuiet(morning))
    #expect(rules.quietState(morning)?.until == nil)
    rules.quiet.override = ""
    #expect(!rules.isQuiet(noon))
}

private struct SavedPairing: PairingStore {
    let saved: Pairing?
    func load() -> Pairing? { saved }
    func save(_ p: Pairing) throws { Issue.record("Quiet mode must not replace pairing") }
    func clear() { Issue.record("Quiet mode must not remove pairing") }
}

@Test func focusIntentRequests() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = SavedPairing(saved: server.pairing)
    await #expect(throws: APIError.unpaired) {
        try await API.setFocusQuiet(true, store: SavedPairing(saved: nil), session: server.session)
    }
    #expect(server.requests.isEmpty)
    for on in [true, false] {
        server.reply(200, on ? focused : scheduled)
        try await API.setFocusQuiet(on, store: store, session: server.session)
        let request = try #require(server.requests.last)
        #expect(request.url == server.url.appending(path: "api/call-rules/quiet-now"))
        #expect(request.httpMethod == "PUT")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer " + server.pairing.token)
        #expect(request.value(forHTTPHeaderField: "Content-Type") == "application/json")
        #expect(try callRequestBody(request) == ["on": on, "until": "", "source": "focus"] as NSDictionary)
    }
    #expect(server.requests.count == 2)
    server.reply(401, removedPhoneBody)
    await #expect(throws: APIError.unpaired) {
        try await API.setFocusQuiet(true, store: store, session: server.session)
    }
}

@MainActor @Test func quietNowManualAndUnrelatedEdits() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = CallRulesStore(api: server.api)
    server.reply(200, focused)
    await store.load()
    var next = try #require(store.rules)
    next.decline = "hangup"
    server.reply(200, scheduled.replacingOccurrences(of: "assistant", with: "hangup"))
    await store.save(next)
    // A Focus automation may have switched off since this page was loaded.
    let edit = try callRequestBody(server.requests[1])
    #expect(edit["quiet"] as? NSDictionary == ["enabled": true, "from": "23:00", "to": "07:00"] as NSDictionary)
    #expect(store.rules?.quiet.override == "")

    server.reply(200, #"{"rules":[],"quiet":{"enabled":true,"from":"23:00","to":"07:00","override":"on","source":"manual","until":""},"decline":"hangup"}"#)
    await store.setQuietNow(true)
    #expect(store.rules?.quiet.source == "manual")
    #expect(try callRequestBody(server.requests[2]) == ["on": true, "until": "", "source": "manual"] as NSDictionary)
    server.reply(422, #"{"error":"未保存"}"#)
    await store.setQuietNow(false)
    #expect(store.notice == "未保存")
    #expect(store.rules?.quiet.override == "on")
    server.reply(200, scheduled)
    await store.setQuietNow(false)
    #expect(store.notice == nil)
    #expect(store.rules?.quiet.override == "")
    #expect(try callRequestBody(server.requests[4]) == ["on": false, "until": "", "source": "manual"] as NSDictionary)
    #expect(server.requests.dropFirst(2).allSatisfy { $0.httpMethod == "PUT" && $0.url?.path == "/api/call-rules/quiet-now" })
}
