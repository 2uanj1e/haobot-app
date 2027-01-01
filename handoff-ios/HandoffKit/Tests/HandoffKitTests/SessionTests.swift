import Foundation
import Synchronization
import Testing
@testable import HandoffKit

private final class MemoryStore: PairingStore {
    let rejectSave = Mutex(false)
    private let entry: Mutex<Pairing?>
    init(_ original: Pairing?) { entry = Mutex(original) }
    func load() -> Pairing? { entry.withLock { $0 } }
    func save(_ p: Pairing) throws {
        if rejectSave.withLock({ $0 }) { throw CocoaError(.fileWriteNoPermission) }
        entry.withLock { $0 = p }
    }
    func clear() { entry.withLock { $0 = nil } }
}

@MainActor @Test func onlyUnauthorizedUnpairs() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = MemoryStore(server.pairing)
    let folder = try TestFolder()
    defer { folder.remove() }
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let oldAPI = try #require(session.api)
    for status in [403, 500, 503] {
        server.reply(status)
        await #expect(throws: APIError.rejected("家里的号码托管出错了（\(status)）")) {
            try await oldAPI.data("/api/status")
        }
        #expect(session.api != nil)
        #expect(store.load() == server.pairing)
    }
    for (code, expected): (URLError.Code, APIError) in [
        (.timedOut, .unreachable), (.notConnectedToInternet, .unreachable), (.serverCertificateUntrusted, .untrusted)
    ] {
        server.fail(code)
        await #expect(throws: expected) { try await oldAPI.data("/api/status") }
        #expect(session.api != nil)
        #expect(store.load() == server.pairing)
    }
    #expect(session.notice == nil)

    let late = server.exchange()
    let pending = Task { try await oldAPI.data("/api/status") }
    try await waitUntil { server.requests.count == 7 }
    let url = pairingURL(server.url.absoluteString)
    server.reply(200, #"{"token":"replacement"}"#)
    try await session.pair(url, name: "Phone", allowLocalHTTP: false)
    late.yield(.headers(401))
    late.yield(.bytes(Data(removedPhoneBody.utf8)))
    late.yield(.end)
    late.finish()
    await #expect(throws: APIError.unpaired) { try await pending.value }
    let current = try #require(session.api)
    #expect(store.load()?.token == "replacement")
    #expect(session.notice == nil)

    server.reply(401, removedPhoneBody)
    await #expect(throws: APIError.unpaired) { try await current.data("/api/status") }
    try await waitUntil { session.api == nil }
    #expect(store.load() == nil)
    #expect(session.notice == "这台手机在网页上被移除了，要用请重新扫码")

    server.reply(403, #"{"error":"配对码无效，请重新扫码"}"#)
    await #expect(throws: APIError.rejected("配对码无效，请重新扫码")) {
        try await session.pair(url, name: "Phone", allowLocalHTTP: false)
    }
    #expect(store.load() == nil)
    server.reply(200, #"{"token":"new"}"#)
    try await session.pair(url, name: "Phone", allowLocalHTTP: false)
    #expect(session.notice == nil)
    #expect(session.api != nil)
    #expect(store.load()?.token == "new")
}

@MainActor @Test func unpairOffline() async throws {
    let server = StubServer()
    defer { server.close() }
    let store = MemoryStore(server.pairing)
    let folder = try TestFolder()
    defer { folder.remove() }
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let library = try #require(session.library)
    server.reply(200, #"{"devices":[{"id":"home"}]}"#)
    try await library.sync(.status)
    #expect(folder.exists)
    #expect(session.serverAddress == server.url.host()!)
    server.fail(.notConnectedToInternet)
    await session.unpair()
    #expect(session.serverAddress == nil)
    #expect(session.library == nil)
    #expect(library.cards.isEmpty)
    #expect(!folder.exists)
    #expect(session.api == nil)
    #expect(store.load() == nil)
    #expect(session.notice == "家里可能还留着这台手机，记得在网页上移除")
    let request = try #require(server.requests.last)
    #expect(request.httpMethod == "POST")
    #expect(request.url?.path == "/api/app/unpair")
    #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")
    #expect(request.timeoutInterval == 5)
}

@MainActor @Test(arguments: [401, 503]) func unpairResponseCannotEraseReplacement(status: Int) async throws {
    let server = StubServer()
    defer { server.close() }
    let store = MemoryStore(server.pairing)
    let folder = try TestFolder()
    defer { folder.remove() }
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let exit = server.exchange()
    let pending = Task { await session.unpair() }
    try await waitUntil { server.requests.count == 1 }
    server.reply(200, #"{"token":"new"}"#)
    try await session.pair(pairingURL(server.url.absoluteString), name: "Phone", allowLocalHTTP: false)
    exit.yield(.headers(status))
    if status == 401 { exit.yield(.bytes(Data(removedPhoneBody.utf8))) }
    exit.yield(.end)
    exit.finish()
    await pending.value
    #expect(session.api != nil)
    #expect(store.load()?.token == "new")
    #expect(session.notice == nil)
}

@MainActor @Test func alreadyRemovedNeedsNoReminder() async throws {
    let server = StubServer(loopback: true)
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let session = Session(store: MemoryStore(server.pairing), urlSession: server.session, folder: folder.url)
    #expect(session.serverAddress == "127.0.0.1:\(server.url.port!)")
    server.reply(401, removedPhoneBody)
    await session.unpair()
    #expect(session.library == nil)
    #expect(session.notice == nil)
}

@MainActor @Test func removedPhoneErases() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let session = Session(store: MemoryStore(server.pairing), urlSession: server.session, folder: folder.url)
    let library = try #require(session.library)
    server.reply(200, manifest([(0, 1), (1, 2)]))
    server.reply(200, messagePage([101]))
    let last = server.exchange()
    let pending = Task { try await library.sync(.messages) }
    try await waitUntil { server.requests.count == 3 }
    #expect(folder.exists)
    #expect(library.messages.map(\.id) == [101])
    server.reply(401, removedPhoneBody)
    await #expect(throws: APIError.unpaired) { try await library.sync(.status) }
    try await waitUntil { session.library == nil }
    #expect(!folder.exists)
    #expect(library.messages.isEmpty)
    finishReply(last, messagePage([1]))
    _ = await pending.result
    #expect(session.library == nil)
    #expect(!folder.exists)
    #expect(library.messages.isEmpty)
}

@MainActor @Test func newPairingStartsClean() async throws {
    let oldServer = StubServer()
    let newServer = StubServer()
    let folder = try TestFolder()
    defer { oldServer.close(); newServer.close(); folder.remove() }
    let old = Session(store: MemoryStore(oldServer.pairing), urlSession: oldServer.session, folder: folder.url)
    let oldLibrary = try #require(old.library)
    oldServer.reply(200, manifest([(0, 1)]))
    oldServer.reply(200, messagePage([1]))
    try await oldLibrary.sync(.messages)
    #expect(oldLibrary.messages.map(\.id) == [1])

    oldServer.reply(200, manifest([(1, 2)]))
    let delayed = oldServer.exchange()
    let pending = Task { try await oldLibrary.sync(.messages) }
    try await waitUntil { oldServer.requests.count == 4 }
    newServer.reply(200, #"{"token":"replacement"}"#)
    try await old.pair(pairingURL(newServer.url.absoluteString), name: "Phone", allowLocalHTTP: false)
    let replacement = try #require(old.library)
    #expect(oldLibrary.messages.isEmpty)
    #expect(replacement.messages.isEmpty)
    newServer.reply(200, manifest([(0, 3)]))
    newServer.reply(200, messagePage([2]))
    try await replacement.sync(.messages)
    finishReply(delayed, messagePage([101]))
    _ = await pending.result
    oldLibrary.erase()
    #expect(oldLibrary.messages.isEmpty)
    #expect(replacement.messages.map(\.id) == [2])
    #expect(Library(api: newServer.api, folder: folder.url).messages == replacement.messages)
}

@MainActor @Test func unpairedStartupKeepsFilesUntilPairing() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
    let block = folder.file("messages-0-0000000000000001.json")
    let raw = Data(messagePage([1]).utf8)
    try raw.write(to: block)
    let session = Session(store: MemoryStore(nil), urlSession: server.session, folder: folder.url)
    #expect(session.library == nil)
    #expect((try? Data(contentsOf: block)) == raw)
    #expect(server.requests.isEmpty)

    server.reply(200, #"{"token":"new"}"#)
    try await session.pair(pairingURL(server.url.absoluteString), name: "Phone", allowLocalHTTP: false)
    let library = try #require(session.library)
    #expect(library.messages.isEmpty)
    #expect(!FileManager.default.fileExists(atPath: block.path))
}

@MainActor @Test func refusedPairingLeavesPhoneUnpaired() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let store = MemoryStore(server.pairing)
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let original = try #require(session.library)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, messagePage([1]))
    try await original.sync(.messages)

    store.rejectSave.withLock { $0 = true }
    server.reply(200, #"{"token":"replacement"}"#)
    await #expect(throws: CocoaError.self) {
        try await session.pair(pairingURL(server.url.absoluteString), name: "Phone", allowLocalHTTP: false)
    }
    #expect(store.load() == nil)
    #expect(session.library == nil)
    #expect(session.api == nil)
    #expect(original.messages.isEmpty)
    #expect(!folder.exists)
    #expect(server.requests.count == 3)
}

@MainActor @Test func pairingRequiresOldFolderToBeRemoved() async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let store = MemoryStore(server.pairing)
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let original = try #require(session.library)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, messagePage([1]))
    try await original.sync(.messages)
    // The parent allows reads but prevents removing or renaming the library directory.
    let parent = folder.url.deletingLastPathComponent().path
    try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: parent)
    defer { try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: parent) }

    server.reply(200, #"{"token":"new"}"#)
    await #expect(throws: CocoaError.self) {
        try await session.pair(pairingURL(server.url.absoluteString), name: "Phone", allowLocalHTTP: false)
    }
    #expect(store.load() == nil)
    #expect(session.library == nil)
}

@MainActor @Test(arguments: [true, false]) func removalRequiresCode(stream: Bool) async throws {
    let server = StubServer()
    let folder = try TestFolder()
    defer { server.close(); folder.remove() }
    let store = MemoryStore(server.pairing)
    let session = Session(store: store, urlSession: server.session, folder: folder.url)
    let library = try #require(session.library)
    let api = try #require(session.api)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, messagePage([1]))
    try await library.sync(.messages)
    server.reply(401, #"{"error":"请先登录"}"#)
    let live = Live(api: api, retry: [.zero], paths: stableWiFi) { _ in }
    defer { live.stop() }
    if stream {
        let retry = server.exchange()
        defer { retry.finish() }
        live.start()
        try await waitUntil { server.requests.count == 4 }
        #expect(library.messages.map(\.id) == [1])
        #expect(store.load() == server.pairing && folder.exists)
        retry.yield(.headers(401))
        retry.yield(.bytes(Data(removedPhoneBody.utf8)))
        retry.yield(.end)
    } else {
        await #expect(throws: APIError.rejected("请先登录")) { try await api.data("/api/status") }
        #expect(library.messages.map(\.id) == [1])
        #expect(store.load() == server.pairing && folder.exists)
        server.reply(401, removedPhoneBody)
        await #expect(throws: APIError.unpaired) { try await api.data("/api/status") }
    }
    try await waitUntil { session.library == nil }
    #expect(store.load() == nil && library.messages.isEmpty && !folder.exists)
}
