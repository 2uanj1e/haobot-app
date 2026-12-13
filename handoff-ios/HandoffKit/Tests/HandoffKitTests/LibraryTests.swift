import Darwin
import Foundation
import Testing
import HandoffKit

// The parent is unique even for tests that need the cache itself to be missing.
struct TestFolder {
    private let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    var url: URL { root.appendingPathComponent("library", isDirectory: true) }

    init() throws {
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
    }

    func remove() {
        do { try FileManager.default.removeItem(at: root) }
        catch { Issue.record(error) }
    }
    var exists: Bool { FileManager.default.fileExists(atPath: url.path) }
    func file(_ name: String) -> URL { url.appendingPathComponent(name) }
    func excludedFromBackup() throws -> Bool {
        if try url.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup == true { return true }
        #if os(macOS)
        // Temporary directories can read false even with the Time Machine marker set.
        return getxattr(url.path, "com.apple.metadata:com_apple_backup_excludeItem", nil, 0, 0, 0) > 0
        #else
        return false
        #endif
    }

    func names() throws -> Set<String> {
        Set(try FileManager.default.contentsOfDirectory(atPath: url.path))
    }
}

private let messagesPath = "/api/app/messages"
private let callsPath = "/api/app/calls"
private let callbacksPath = "/api/calls/callbacks"
private let statusPath = "/api/status"

private func hash(_ version: Int) -> String { String(format: "%016llx", Int64(version)) }

func manifest(_ blocks: [(Int, Int)]) -> String {
    let rows = blocks.map { #"{"id":\#($0.0),"hash":"\#(hash($0.1))"}"# }
    return #"{"blocks":[\#(rows.joined(separator: ","))]}"#
}

func messagePage(_ ids: [Int]) -> String {
    // ID 1 arrived later than the higher IDs. Other rows share a timestamp.
    let rows = ids.map { id in
        #"{"id":\#(id),"deviceId":"sim","peer":"p","direction":"in","sentAt":"2026-01-0\#(id == 1 ? 2 : 1)T00:00:00Z"}"#
    }
    return "{ \"items\": [\(rows.joined(separator: ","))] }\n"
}

private func callPage(_ ids: [Int]) -> String {
    let rows = ids.map { id in
        #"{"id":\#(id),"deviceId":"sim","number":"1","direction":"in","startedAt":"2026-01-0\#(id == 2 ? 2 : 1)T00:00:00Z"}"#
    }
    return "{ \"items\": [\(rows.joined(separator: ","))] }\n"
}

func finishReply(_ writer: AsyncStream<StubServer.Step>.Continuation, _ body: String) {
    writer.yield(.headers(200))
    writer.yield(.bytes(Data(body.utf8)))
    writer.yield(.end)
    writer.finish()
}

// Hold the entire batch until each endpoint has a request in flight. Route the
// replies by URL because the concurrent requests can arrive in any order.
@MainActor private func withReplies(_ server: StubServer, _ batches: [String: String]...,
                                    perform: @escaping @MainActor () async throws -> Void) async throws {
    var offset = server.requests.count
    let writers = batches.map { batch in batch.map { _ in server.exchange() } }
    let work = Task { try await perform() }
    do {
        for (replies, batch) in zip(batches, writers) {
            try await waitUntil { server.requests.count >= offset + batch.count }
            let paths = server.requests.dropFirst(offset).prefix(batch.count).compactMap { $0.url?.path }
            #expect(Set(paths) == Set(replies.keys))
            for (path, writer) in zip(paths, batch) {
                finishReply(writer, replies[path] ?? "{}")
            }
            offset += batch.count
        }
    } catch {
        for writer in writers.joined() {
            writer.yield(.failure(.notConnectedToInternet))
            writer.finish()
        }
        _ = await work.result
        throw error
    }
    try await work.value
}

@MainActor @Test func offlineKeepsEverything() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    try await library.sync(.events)
    #expect(server.requests.isEmpty)
    let messages = messagePage([1, 4, 5])
    let calls = callPage([2, 3, 7])
    let callbacks = callPage([3, 2])
    let status = #"{ "devices": [{"id":"z"},{"id":"a"}] }"#
    try await withReplies(server, [messagesPath: manifest([(0, 1)]), callsPath: manifest([(0, 2)]),
                                   callbacksPath: callbacks, statusPath: status],
                          [messagesPath + "/0": messages, callsPath + "/0": calls]) {
        try await library.sync(nil)
    }
    #expect(library.messages.map(\.id) == [1, 5, 4])
    #expect(library.calls.map(\.id) == [2, 7, 3])
    #expect(library.cards.map(\.id) == ["z", "a"])
    #expect(library.callbacks.map(\.id) == [3, 2])
    for (name, raw) in [("messages-0-\(hash(1)).json", messages), ("calls-0-\(hash(2)).json", calls),
                        ("status.json", status), ("callbacks.json", callbacks)] {
        #expect(try Data(contentsOf: folder.file(name)) == Data(raw.utf8))
    }
    #expect(try folder.excludedFromBackup())

    let offline = Library(api: server.api, folder: folder.url)
    #expect(server.requests.count == 6)
    #expect(offline.messages == library.messages)
    #expect(offline.calls == library.calls)
    #expect(offline.cards == library.cards)
    #expect(offline.callbacks == library.callbacks)
    for _ in 0..<4 { server.fail(.notConnectedToInternet) }
    await #expect(throws: APIError.unreachable) { try await offline.sync(nil) }
    #expect(Set(server.requests.dropFirst(6).compactMap { $0.url?.path }) ==
            Set([messagesPath, callsPath, statusPath, callbacksPath]))
    #expect(offline.messages == library.messages)
    #expect(offline.calls == library.calls)
    #expect(offline.cards == library.cards)
    #expect(offline.callbacks == library.callbacks)
}

@MainActor @Test func onlyWhatChanged() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1), (1, 2), (2, 3)]))
    for id in [201, 101, 1] { server.reply(200, messagePage([id])) }
    try await library.sync(.messages)
    let updated = manifest([(0, 1), (1, 4), (2, 3)])
    server.reply(200, updated)
    server.reply(200, messagePage([102]))
    try await library.sync(.messages)
    #expect(server.requests.dropFirst(4).compactMap { $0.url?.path } == [messagesPath, messagesPath + "/1"])
    #expect(library.messages.map(\.id) == [1, 201, 102])
    server.reply(200, updated)
    try await library.sync(.messages)
    #expect(server.requests.dropFirst(6).compactMap { $0.url?.path } == [messagesPath])
}

@MainActor @Test func newestFirst() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(1, 2), (0, 1), (2, 3)]))
    server.reply(200, messagePage([201]))
    let middle = server.exchange()
    server.reply(200, messagePage([1]))
    let work = Task { try await library.sync(.messages) }
    try await waitUntil { server.requests.count == 3 }
    #expect(library.messages.map(\.id) == [201])
    finishReply(middle, messagePage([101]))
    try await work.value
    #expect(server.requests.compactMap { $0.url?.path } ==
            [messagesPath, messagesPath + "/2", messagesPath + "/1", messagesPath + "/0"])
    #expect(library.messages.map(\.id) == [1, 201, 101])
}

@MainActor @Test func sameAsHome() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1), (1, 2)]))
    server.reply(200, messagePage([101]))
    server.reply(200, messagePage([1, 2]))
    try await library.sync(.messages)
    let unknown = "messages-not-a-block.json"
    try Data("keep".utf8).write(to: folder.file(unknown))
    server.reply(200, manifest([(0, 3)]))
    server.reply(200, messagePage([2]))
    try await library.sync(.messages)
    #expect(library.messages.map(\.id) == [2])
    #expect(try folder.names() == Set(["messages-0-\(hash(3)).json", unknown]))
    #expect(try Data(contentsOf: folder.file(unknown)) == Data("keep".utf8))
    #expect(Library(api: server.api, folder: folder.url).messages == library.messages)
}

@MainActor @Test func failedHalfway() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(2, 1), (3, 2)]))
    server.reply(200, messagePage([301]))
    server.reply(200, messagePage([201, 202]))
    try await library.sync(.messages)
    server.reply(200, manifest([(0, 3), (1, 4), (2, 5)]))
    server.reply(200, messagePage([202, 203]))
    let middle = server.exchange()
    let work = Task { try await library.sync(.messages) }
    try await waitUntil { server.requests.count == 6 }
    let retainedFiles = Set(["messages-2-\(hash(5)).json", "messages-3-\(hash(2)).json"])
    #expect(library.messages.map(\.id) == [301, 203, 202])
    #expect(try folder.names() == retainedFiles)
    middle.yield(.failure(.notConnectedToInternet))
    middle.finish()
    await #expect(throws: APIError.unreachable) { try await work.value }
    #expect(server.requests.suffix(3).compactMap { $0.url?.path } ==
            [messagesPath, messagesPath + "/2", messagesPath + "/1"])
    #expect(library.messages.map(\.id) == [301, 203, 202])
    #expect(try folder.names() == retainedFiles)
    let restored = Library(api: server.api, folder: folder.url)
    #expect(restored.messages == library.messages)
    server.reply(200, manifest([(0, 3), (1, 4), (2, 5)]))
    server.reply(200, messagePage([101]))
    server.reply(200, messagePage([1]))
    try await restored.sync(.messages)
    #expect(restored.messages.map(\.id) == [1, 203, 202, 101])
    #expect(try folder.names() == Set(["messages-0-\(hash(3)).json", "messages-1-\(hash(4)).json",
                                      "messages-2-\(hash(5)).json"]))
}

@MainActor @Test func burst() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1)]))
    let block = server.exchange()
    server.fail(.notConnectedToInternet)
    let first = Task { try await library.sync(.messages) }
    try await waitUntil { server.requests.count == 2 }
    first.cancel()
    var entered = 0
    let followers = (0..<5).map { _ in
        Task {
            entered += 1
            try await library.sync(.messages)
        }
    }
    try await waitUntil { entered == 5 }
    #expect(server.requests.count == 2)
    finishReply(block, messagePage([1]))
    try await first.value
    for follower in followers {
        await #expect(throws: APIError.unreachable) { try await follower.value }
    }
    #expect(server.requests.compactMap { $0.url?.path } == [messagesPath, messagesPath + "/0", messagesPath])
    #expect(library.messages.map(\.id) == [1])
}

@MainActor @Test func brokenFile() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    try FileManager.default.createDirectory(at: folder.url, withIntermediateDirectories: true)
    let block = folder.file("messages-0-\(hash(1)).json")
    try Data([0xff, 0x00]).write(to: block)
    let library = Library(api: server.api, folder: folder.url)
    #expect(try folder.excludedFromBackup())
    #expect(library.messages.isEmpty)
    #expect(server.requests.isEmpty)
    server.reply(200, manifest([(0, 1)]))
    let raw = messagePage([1])
    server.reply(200, raw)
    try await library.sync(.messages)
    #expect(server.requests.compactMap { $0.url?.path } == [messagesPath, messagesPath + "/0"])
    #expect(library.messages.map(\.id) == [1])
    #expect(try Data(contentsOf: block) == Data(raw.utf8))
}

@MainActor @Test func newestBlockFileWinsOnStartup() throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let manager = FileManager.default
    try manager.createDirectory(at: folder.url, withIntermediateDirectories: true)
    let older = folder.file("messages-0-\(hash(2)).json")
    let newer = folder.file("messages-0-\(hash(1)).json")
    try Data(messagePage([2, 3]).utf8).write(to: newer)
    try Data(messagePage([1, 2]).utf8).write(to: older)
    try manager.setAttributes([.modificationDate: Date(timeIntervalSince1970: 100)], ofItemAtPath: older.path)
    try manager.setAttributes([.modificationDate: Date(timeIntervalSince1970: 200)], ofItemAtPath: newer.path)

    let library = Library(api: server.api, folder: folder.url)
    #expect(library.messages.map(\.id) == [3, 2])
    #expect(server.requests.isEmpty)
}

@MainActor @Test func siblingsSurviveFailure() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let writers = (0..<4).map { _ in server.exchange() }
    var finished = false
    let full = Task {
        defer { finished = true }
        try await library.sync(nil)
    }
    try await waitUntil { server.requests.count == 4 }
    let paths = server.requests.compactMap { $0.url?.path }
    func writer(_ path: String) throws -> AsyncStream<StubServer.Step>.Continuation {
        writers[try #require(paths.firstIndex(of: path))]
    }
    finishReply(try writer(messagesPath), "?")
    // Completing another message pass proves the first has already failed.
    server.reply(200, manifest([]))
    try await library.sync(.messages)
    #expect(!finished)
    let calls = try writer(callsPath)
    calls.yield(.failure(.notConnectedToInternet))
    calls.finish()
    finishReply(try writer(callbacksPath), callPage([3]))
    finishReply(try writer(statusPath), #"{"devices":[{"id":"sim"}]}"#)
    await #expect(throws: APIError.badData) { try await full.value }
    #expect(library.callbacks.map(\.id) == [3])
    #expect(library.cards.map(\.id) == ["sim"])
    try await withReplies(server, [callsPath: manifest([]), callbacksPath: callPage([4])]) {
        try await library.sync(.calls)
    }
    #expect(library.callbacks.map(\.id) == [4])
}

@MainActor @Test func failedWriteKeepsPreviousFile() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    server.reply(200, manifest([(0, 1)]))
    server.reply(200, messagePage([1]))
    try await library.sync(.messages)
    // A directory at the new filename makes atomic replacement fail on macOS and iOS.
    try FileManager.default.createDirectory(at: folder.file("messages-0-\(hash(2)).json"),
                                            withIntermediateDirectories: false)
    server.reply(200, manifest([(0, 2)]))
    server.reply(200, messagePage([2]))
    try await library.sync(.messages)
    #expect(library.messages.map(\.id) == [2])
    #expect(try Data(contentsOf: folder.file("messages-0-\(hash(1)).json")) == Data(messagePage([1]).utf8))
    #expect(Library(api: server.api, folder: folder.url).messages.map(\.id) == [1])
    try FileManager.default.removeItem(at: folder.file("messages-0-\(hash(2)).json"))
    server.reply(200, manifest([(0, 2)]))
    server.reply(200, messagePage([2]))
    try await library.sync(.messages)
    #expect(server.requests.dropFirst(4).compactMap { $0.url?.path } == [messagesPath, messagesPath + "/0"])
    #expect(try folder.names() == Set(["messages-0-\(hash(2)).json"]))
    #expect(Library(api: server.api, folder: folder.url).messages == library.messages)
}

@MainActor @Test func callNotificationWaitsForWholePass() async throws {
    let folder = try TestFolder()
    let server = StubServer()
    defer { server.close(); folder.remove() }
    let library = Library(api: server.api, folder: folder.url)
    let initial = [server.exchange(), server.exchange()]
    let first = Task { try await library.sync(.calls) }
    try await waitUntil { server.requests.count == 2 }
    let paths = server.requests.compactMap { $0.url?.path }
    let block = try #require(paths.firstIndex(of: callsPath))
    let callbacks = try #require(paths.firstIndex(of: callbacksPath))
    finishReply(initial[callbacks], callPage([3]))
    try await waitUntil { library.callbacks.map(\.id) == [3] }

    // Another topic can complete while the call manifest is held. The second
    // callback request belongs after that manifest, in the next call pass.
    let status = server.exchange()
    let second = Task { try await library.sync(.calls) }
    let independent = Task { try await library.sync(.status) }
    try await waitUntil { server.requests.count >= 3 }
    #expect(server.requests[2].url?.path == statusPath)
    finishReply(status, #"{"devices":[{"id":"sim"}]}"#)
    try await independent.value
    #expect(library.cards.map(\.id) == ["sim"])
    try await withReplies(server, [callsPath: manifest([]), callbacksPath: callPage([4])]) {
        finishReply(initial[block], manifest([]))
        try await first.value
        try await second.value
    }
    #expect(library.callbacks.map(\.id) == [4])
}
