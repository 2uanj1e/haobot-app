import Foundation
import Testing
@testable import HandoffKit

@MainActor @Test func reconnectRefreshesEverything() async throws {
    let server = StubServer()
    defer { server.close() }
    let first = server.exchange()
    let second = server.exchange()
    defer { first.finish(); second.finish() }
    var changes: [Topic?] = []
    let live = Live(api: server.api, retry: [.milliseconds(2)], patience: .milliseconds(500), paths: stableWiFi) {
        changes.append($0)
    }
    defer { live.stop() }
    #expect(live.link == .connecting)
    live.start()
    live.start()
    try await waitUntil { server.requests.count == 1 }
    #expect(changes.isEmpty)
    #expect(live.link == .connecting)
    first.yield(.headers(200))
    try await waitUntil { changes == [nil] }
    #expect(live.link == .online)
    first.yield(.bytes(Data(": ping\nretry: 3000\ndata: ignore\n\nevent: mystery\nevent: mes".utf8)))
    first.yield(.bytes(Data("sages\r\ndata: {}\r\n\r\n".utf8)))
    try await waitUntil { changes == [nil, .messages] }
    first.yield(.end)
    try await waitUntil { server.requests.count == 2 }
    try await waitUntil {
        if case .offline = live.link { return true }
        return false
    }
    second.yield(.headers(200))
    try await waitUntil { changes.count == 3 }
    #expect(changes == [nil, .messages, nil])
    #expect(live.link == .online)
    for request in server.requests {
        #expect(request.url?.path == "/api/stream")
        #expect(request.timeoutInterval == 40)
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")
    }
}

@MainActor @Test func stopMeansStop() async throws {
    let server = StubServer()
    defer { server.close() }
    let first = server.exchange()
    defer { first.finish() }
    var changes: [Topic?] = []
    let live = Live(api: server.api, retry: [.zero], paths: stableWiFi) { changes.append($0) }
    live.start()
    defer { live.stop() }
    first.yield(.headers(200))
    try await waitUntil { changes == [nil] }
    #expect(live.link == .online)
    live.stop()
    try await waitUntil { server.stops == 1 }
    first.yield(.bytes(Data("event: calls\n".utf8)))
    first.yield(.failure(.networkConnectionLost))
    #expect(server.requests.count == 1)
    #expect(changes == [nil])

    let next = server.exchange()
    defer { next.finish() }
    live.start()
    #expect(live.link == .connecting)
    try await waitUntil { server.requests.count == 2 }
    live.stop()
    try await waitUntil { server.stops == 2 }
    #expect(server.requests.count == 2)
}

@MainActor @Test func offlineSinceAndUnpaired() async throws {
    let server = StubServer()
    defer { server.close() }
    let first = server.exchange()
    let second = server.exchange()
    let third = server.exchange()
    defer { first.finish(); second.finish(); third.finish() }
    var changes: [Topic?] = []
    let live = Live(api: server.api, retry: [.milliseconds(2)], paths: stableWiFi) { changes.append($0) }
    defer { live.stop() }
    live.start()
    first.yield(.failure(.cannotConnectToHost))
    try await waitUntil { server.requests.count == 2 }
    let firstFailure = live.link
    guard case .offline = firstFailure else {
        Issue.record("Expected the time of the first failure")
        return
    }
    second.yield(.failure(.networkConnectionLost))
    try await waitUntil { server.requests.count == 3 }
    #expect(live.link == firstFailure)
    live.stop()
    try await waitUntil { server.stops >= 1 }
    let recovery = server.exchange()
    server.reply(401, removedPhoneBody)
    defer { recovery.finish() }
    live.start()
    #expect(live.link == firstFailure)
    recovery.yield(.headers(200))
    try await waitUntil { changes == [nil] }
    #expect(live.link == .online)
    recovery.yield(.end)
    try await waitUntil { server.requests.count == 5 }
    #expect(changes == [nil])
    #expect(live.link != firstFailure)
}

@MainActor @Test func rejectedCertificateIsTold() async throws {
    let server = StubServer()
    defer { server.close() }
    server.fail(.serverCertificateUntrusted)
    let next = server.exchange()
    defer { next.finish() }
    let live = Live(api: server.api, retry: [.milliseconds(2)], paths: stableWiFi) { _ in }
    defer { live.stop() }
    #expect(!live.certificateRejected)
    live.start()
    try await waitUntil { live.certificateRejected }
    guard case .offline = live.link else {
        Issue.record("A rejected certificate left the link \(live.link)")
        return
    }
    next.yield(.headers(200))
    try await waitUntil { live.link == .online }
    #expect(!live.certificateRejected)
}

@MainActor @Test func unauthorizedStopsAndBackoffResets() async throws {
    let server = StubServer()
    defer { server.close() }
    var changes: [Topic?] = []
    let live = Live(api: server.api, retry: [.zero, .seconds(300)], paths: stableWiFi) { changes.append($0) }
    defer { live.stop() }
    server.fail(.timedOut)
    let recovery = server.exchange()
    let removed = server.exchange()
    defer { recovery.finish(); removed.finish() }
    live.start()
    try await waitUntil { server.requests.count == 2 }
    recovery.yield(.headers(200))
    try await waitUntil { changes == [nil] }
    #expect(live.link == .online)
    recovery.yield(.failure(.networkConnectionLost))
    // A connection resets the delay, so the third request can start immediately.
    try await waitUntil { server.requests.count == 3 }
    removed.yield(.headers(401))
    removed.yield(.bytes(Data(removedPhoneBody.utf8)))
    removed.yield(.end)
    // A terminal 401 releases the running task and allows an explicit restart.
    let restart = server.exchange()
    defer { restart.finish() }
    try await waitUntil {
        live.start()
        return server.requests.count == 4
    }
    restart.yield(.headers(200))
    try await waitUntil { changes == [nil, nil] }
}

@Test func streamErrors() async throws {
    let server = StubServer()
    defer { server.close() }
    server.reply(403, #"{"error":"不行"}"#)
    await #expect(throws: APIError.rejected("不行")) {
        for try await _ in server.api.events() { Issue.record("Unexpected connection") }
    }
    let stream = server.exchange()
    stream.yield(.headers(200))
    stream.yield(.bytes(Data("event: calls\nevent: status\nevent: events\n".utf8)))
    stream.yield(.end)
    stream.finish()
    var events: [LiveEvent] = []
    do {
        for try await event in server.api.events() { events.append(event) }
        Issue.record("Expected a lost connection")
    } catch {
        #expect(error as? APIError == .lost)
    }
    #expect(events == [.connected, .changed(.calls), .changed(.status), .changed(.events)])
}

@MainActor @Test func patienceExpiresWithoutReconnecting() async throws {
    let server = StubServer()
    defer { server.close() }
    let exchange = server.exchange()
    defer { exchange.finish() }
    let live = Live(api: server.api, patience: .milliseconds(10), paths: stableWiFi) { _ in }
    defer { live.stop() }
    let before = Date()
    live.start()
    let after = Date()
    try await waitUntil {
        if case .offline = live.link { return !server.requests.isEmpty }
        return false
    }
    if case .offline(let since) = live.link { #expect((before...after).contains(since)) }
    #expect(server.requests.count == 1)
    exchange.yield(.headers(200))
    try await waitUntil { live.link == .online }
}

@MainActor @Test func stopCancelsPatience() async throws {
    let server = StubServer()
    defer { server.close() }
    let stopped = Live(api: server.api, patience: .zero, paths: stableWiFi) { _ in }
    stopped.start()
    stopped.stop()
    let witness = server.exchange()
    defer { witness.finish() }
    let running = Live(api: server.api, patience: .milliseconds(10), paths: stableWiFi) { _ in }
    defer { running.stop() }
    running.start()
    try await waitUntil {
        if case .offline = running.link { return true }
        return false
    }
    #expect(stopped.link == .connecting)
}

@MainActor @Test func refreshRetriesUntilSuccess() async throws {
    let server = StubServer()
    defer { server.close() }
    let stream = server.exchange()
    defer { stream.finish() }
    var calls: [Topic?] = []
    let live = Live(api: server.api, retry: [.zero], paths: stableWiFi) { topic in
        calls.append(topic)
        if calls.count < 3 { throw APIError.unreachable }
    }
    defer { live.stop() }
    live.start()
    stream.yield(.headers(200))
    try await waitUntil { calls.count >= 3 }
    stream.yield(.bytes(Data("event: status\n".utf8)))
    try await waitUntil { calls.last == .status }
    #expect(calls == [nil, nil, nil, .status])
}

@MainActor @Test func failureDuringRefreshKeepsSeriesRunning() async throws {
    let server = StubServer()
    defer { server.close() }
    let stream = server.exchange()
    defer { stream.finish() }
    let (gate, release) = AsyncStream<Void>.makeStream()
    defer { release.finish() }
    var calls: [Topic?] = []
    let live = Live(api: server.api, retry: [.zero], paths: stableWiFi) { topic in
        calls.append(topic)
        if calls.count == 1 || topic == .messages { throw APIError.unreachable }
        if calls.count == 2 { for await _ in gate {} }
    }
    defer { live.stop() }
    live.start()
    stream.yield(.headers(200))
    try await waitUntil { calls.count == 2 }
    stream.yield(.bytes(Data("event: messages\n".utf8)))
    try await waitUntil { calls.count == 3 }
    release.finish()
    try await waitUntil { calls.count >= 4 }
    #expect(calls == [nil, nil, .messages, nil])
}

@MainActor @Test(arguments: [true, false]) func refreshEndsWithConnection(stop: Bool) async throws {
    let server = StubServer()
    defer { server.close() }
    let stream = server.exchange()
    let next = server.exchange()
    defer { stream.finish(); next.finish() }
    var count = 0
    var cancelled = false
    let live = Live(api: server.api, retry: [.zero], paths: stableWiFi) { _ in
        count += 1
        if count == 1 { throw APIError.lost }
        defer { cancelled = Task.isCancelled }
        try await Task.sleep(for: .seconds(300))
    }
    defer { live.stop() }
    live.start()
    stream.yield(.headers(200))
    try await waitUntil { count == 2 }
    if stop { live.stop() } else { stream.yield(.end) }
    try await waitUntil { cancelled }
    #expect(count == 2)
}

@Test func streamKeepsTransportErrors() async throws {
    let server = StubServer()
    defer { server.close() }
    for (code, expected): (URLError.Code, APIError) in [
        (.notConnectedToInternet, .unreachable), (.timedOut, .lost)
    ] {
        server.fail(code)
        await #expect(throws: expected) {
            for try await _ in server.api.events() { Issue.record("Unexpected connection") }
        }
    }
}
