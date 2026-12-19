import Foundation
import Synchronization
import Testing
@testable import HandoffKit

// An incoming-call push can launch the app while the phone is locked, when
// the files of the local copy can't be opened. The copy waits for the unlock.

private let freshStatus = #"{ "devices": [{"id":"fresh"}] }"#

/// An old copy on disk: one block of messages, the status and the callbacks.
private func seed(_ folder: TestFolder) throws -> [String: Data] {
    try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
    let files = [
        "messages-0-0000000000000001.json": messagePage([1, 4]),
        "status.json": #"{ "devices": [{"id":"old"}] }"#,
        "callbacks.json": #"{ "items": [{"id":3,"deviceId":"sim","number":"1","direction":"in","startedAt":"2026-01-01T00:00:00Z"}] }"#
    ]
    for (name, body) in files { try Data(body.utf8).write(to: folder.file(name)) }
    return try contents(folder)
}

private func contents(_ folder: TestFolder) throws -> [String: Data] {
    var result: [String: Data] = [:]
    for name in try folder.names() { result[name] = try Data(contentsOf: folder.file(name)) }
    return result
}

@MainActor @Test func lockedLibraryNeverTouchesDisk() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let before = try seed(folder)
    let library = Library(api: server.api, folder: folder.url, persistent: false)
    #expect(!library.persistent)
    #expect(library.messages.isEmpty && library.callbacks.isEmpty && library.cards.isEmpty)
    #expect(!library.hasStatus)

    server.reply(200, freshStatus)
    try await library.sync(nil)
    #expect(server.requests.compactMap { $0.url?.path } == ["/api/status"])
    #expect(library.cards.map(\.id) == ["fresh"])
    #expect(library.hasStatus)
    try await library.sync(.messages)
    try await library.sync(.calls)
    #expect(server.requests.count == 1)
    #expect(library.messages.isEmpty)
    #expect(try contents(folder) == before)
    #expect(try !folder.excludedFromBackup())

    // Without a copy on disk, nothing is created either.
    let empty = try TestFolder()
    defer { empty.remove() }
    let fresh = Library(api: server.api, folder: empty.url, persistent: false)
    server.reply(200, freshStatus)
    try await fresh.sync(.status)
    #expect(fresh.cards.map(\.id) == ["fresh"])
    #expect(!empty.exists)
}

@MainActor @Test func becomesPersistent() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    _ = try seed(folder)
    let library = Library(api: server.api, folder: folder.url, persistent: false)
    server.reply(200, freshStatus)
    try await library.sync(.status)

    library.becomePersistent()
    #expect(library.persistent)
    #expect(library.messages.map(\.id) == [1, 4])
    #expect(library.callbacks.map(\.id) == [3])
    // The status that arrived while locked is newer than the one on disk.
    #expect(library.cards.map(\.id) == ["fresh"])
    #expect(try folder.excludedFromBackup())

    let newer = #"{ "devices": [{"id":"newer"}] }"#
    server.reply(200, newer)
    try await library.sync(.status)
    #expect(try Data(contentsOf: folder.file("status.json")) == Data(newer.utf8))
    #expect(library.cards.map(\.id) == ["newer"])

    // Again does nothing.
    library.becomePersistent()
    #expect(library.messages.map(\.id) == [1, 4])
}

@MainActor @Test func sessionLocked() throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let unlocked = Unlocked()
    let session = Session(store: LockableStore(server.pairing), urlSession: server.session, folder: folder.url,
                          protectedDataAvailable: { unlocked.value })
    let library = try #require(session.library)
    #expect(!library.persistent)
    unlocked.value = true
    session.protectedDataBecameAvailable()
    #expect(session.library === library)
    #expect(library.persistent)
}

/// A pairing in the keychain can't be read before the first unlock after a
/// restart. That is not the same as no pairing: it is read again after the unlock.
@MainActor @Test func pairingReadAfterUnlock() throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let store = LockableStore(server.pairing, locked: true)
    let unlocked = Unlocked()
    let session = Session(store: store, urlSession: server.session, folder: folder.url,
                          protectedDataAvailable: { unlocked.value })
    #expect(session.api == nil && session.library == nil)

    // A notice that came before the keychain opened changes nothing.
    session.protectedDataBecameAvailable()
    #expect(session.api == nil)

    store.locked.withLock { $0 = false }
    unlocked.value = true
    session.protectedDataBecameAvailable()
    #expect(session.api != nil)
    #expect(session.library?.persistent == true)
    #expect(try store.load() == server.pairing)
}

@Test func localHTTPPairing() throws {
    func link(_ server: String, local: Bool) throws -> PairingLink {
        try PairingLink(pairingURL(server), allowLocalHTTP: local)
    }
    for server in ["http://192.168.1.5:9191", "http://10.0.0.2:9191", "http://172.16.4.1:9191",
                   "http://172.31.255.254", "http://127.0.0.1:9191"] {
        #expect(try link(server, local: true).server.absoluteString == server)
        #expect(throws: PairingLinkError.needsHTTPS) { try link(server, local: false) }
    }
    for server in ["http://8.8.8.8", "http://172.32.0.1", "http://192.169.1.5", "http://11.0.0.1",
                   "http://example.com", "http://localhost:9191", "http://192.168.1"] {
        #expect(throws: PairingLinkError.needsHTTPS) { try link(server, local: true) }
    }
    #expect(try link("https://example.com", local: false).server.absoluteString == "https://example.com")
}

@MainActor private final class Unlocked {
    var value = false
}

private final class LockableStore: PairingStore {
    struct Locked: Error {}
    let locked: Mutex<Bool>
    private let entry: Pairing?
    init(_ entry: Pairing?, locked: Bool = false) {
        self.entry = entry
        self.locked = Mutex(locked)
    }
    func load() throws -> Pairing? {
        if locked.withLock({ $0 }) { throw Locked() }
        return entry
    }
    func save(_ p: Pairing) throws { Issue.record("Unexpected save") }
    func clear() { Issue.record("A pairing that can't be read yet must not be removed") }
}

/// The Copy button on a code notification marks its conversation read, even
/// from a launch on the lock screen where no messages are loaded.
@MainActor @Test func markReadFromNotification() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let locked = Library(api: server.api, folder: folder.url, persistent: false)
    server.reply()
    try await locked.markRead(Conversation.ID(cardID: "sim", peer: "95555"))
    let request = try #require(server.requests.last)
    #expect(server.requests.count == 1)
    #expect(request.httpMethod == "POST")
    #expect(request.url?.path() == "/api/conversations/read")
    #expect(!folder.exists)

    server.fail(.notConnectedToInternet)
    await #expect(throws: APIError.unreachable) {
        try await locked.markRead(Conversation.ID(cardID: "sim", peer: "95555"))
    }
}
