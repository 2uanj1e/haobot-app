import Foundation
import ImageIO
import Observation

private struct Block: Decodable {
    let id: Int
    let hash: String

    // appCopy uses a nonnegative range number and the first eight SHA-256 bytes.
    var isValid: Bool {
        id >= 0 && hash.utf8.count == 16 && hash.allSatisfy { $0.isASCII && $0.isHexDigit && !$0.isUppercase }
    }

    func filename(_ name: String) -> String { "\(name)-\(id)-\(hash).json" }

    static func parse(_ filename: String, name: String) -> Self? {
        guard filename.hasSuffix(".json") else { return nil }
        let parts = filename.dropLast(5).split(separator: "-", omittingEmptySubsequences: false)
        guard parts.count == 3, parts[0] == name, let id = Int(parts[1]), String(id) == parts[1] else { return nil }
        let block = Self(id: id, hash: String(parts[2]))
        return block.isValid ? block : nil
    }
}

private struct Manifest: Decodable {
    let blocks: [Block]
}

// Only enough to stop a confirmed outgoing operation after a relaunch.
// Kept with this pairing's protected, non-backed-up cache. No phone number.
struct OutgoingHandle: Codable, Equatable {
    let cardID: String
    let operation: String
    let generation: String
    let stream: String

    func matches(_ card: String, _ call: LiveCall) -> Bool {
        !call.incoming && cardID == card && !generation.isEmpty && generation == call.generation &&
            !operation.isEmpty && operation == call.operation && !stream.isEmpty
    }
}

private struct CacheFolder {
    let url: URL

    /// Marks a folder from an earlier version as excluded from backups.
    func prepare() {
        if (try? url.resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true {
            try? excludeFromBackup()
        }
    }

    private func excludeFromBackup() throws {
        var directory = url
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try directory.setResourceValues(values)
    }

    func write(_ data: Data, named name: String) -> Bool {
        do {
            try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
            try excludeFromBackup()
            try data.write(to: url.appendingPathComponent(name), options: [.atomic, .completeFileProtection])
            return true
        } catch { return false }
    }

    func read<T: Decodable>(_ name: String) -> T? {
        guard let data = try? Data(contentsOf: url.appendingPathComponent(name)) else { return nil }
        return try? API.decode(data)
    }
}

private final class BlockCache<Row: Identifiable & Decodable & Sendable> where Row.ID == Int {
    let name: String
    private let folder: CacheFolder
    private let date: KeyPath<Row, Date>
    // A nil hash keeps the rows visible and requests the block again after a failed write.
    private var blocks: [Int: (hash: String?, rows: [Row])] = [:]

    init(_ name: String, folder: CacheFolder, date: KeyPath<Row, Date>) {
        self.name = name
        self.folder = folder
        self.date = date
    }

    /// Reads the saved blocks, newest file first.
    func load(_ files: [URL]) {
        for file in files {
            guard let block = Block.parse(file.lastPathComponent, name: name), blocks[block.id] == nil,
                  let page: Items<Row> = folder.read(file.lastPathComponent) else { continue }
            blocks[block.id] = (block.hash, page.items)
        }
    }

    var rows: [Row] {
        blocks.values.flatMap(\.rows).sorted { ($0[keyPath: date], $0.id) > ($1[keyPath: date], $1.id) }
    }

    func contains(_ block: Block) -> Bool {
        blocks[block.id]?.hash == block.hash
    }

    func add(_ block: Block, data: Data) throws {
        let page: Items<Row> = try API.decode(data)
        let saved = folder.write(data, named: block.filename(name))
        if saved { removeFiles { $0.id == block.id && $0.hash != block.hash } }
        blocks[block.id] = (saved ? block.hash : nil, page.items)
    }

    func reconcile(_ wanted: Set<Int>) -> Bool {
        let count = blocks.count
        for id in blocks.keys where !wanted.contains(id) { blocks.removeValue(forKey: id) }
        removeFiles { file in
            guard wanted.contains(file.id) else { return true }
            guard let savedHash = blocks[file.id]?.hash else { return false }
            return file.hash != savedHash
        }
        return count != blocks.count
    }

    private func removeFiles(where shouldRemove: (Block) -> Bool) {
        let manager = FileManager.default
        let files = try? manager.contentsOfDirectory(at: folder.url, includingPropertiesForKeys: [.isRegularFileKey])
        for file in files ?? [] {
            guard let block = Block.parse(file.lastPathComponent, name: name), shouldRemove(block),
                  (try? file.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile) == true else { continue }
            try? manager.removeItem(at: file)
        }
    }

    func clear() {
        blocks.removeAll()
    }
}

@MainActor @Observable public final class Library {
    public private(set) var messages: [Message] = []
    public private(set) var calls: [CallRecord] = []
    public private(set) var cards: [Card] = []
    public private(set) var hasStatus = false
    public private(set) var callbacks: [Callback] = []

    public private(set) var resending: Set<Int> = []
    public private(set) var downloadingMMS: Set<Int> = []
    /// Whether the copy on disk is used. While the phone is locked its files
    /// can't be opened: the library then reads, writes and deletes nothing,
    /// and syncs only the status, which calls need.
    public private(set) var persistent: Bool
    private(set) var lastOutgoing: OutgoingHandle?
    private static let outgoingFile = "outgoing-control.json"

    func rememberOutgoing(_ handle: OutgoingHandle?) {
        guard !erased, persistent, lastOutgoing != handle else { return }
        if let handle {
            guard let data = try? JSONEncoder().encode(handle),
                  folder.write(data, named: Self.outgoingFile) else { return }
        } else {
            try? FileManager.default.removeItem(at: folder.url.appendingPathComponent(Self.outgoingFile))
        }
        lastOutgoing = handle
    }

    private let api: API
    private let folder: CacheFolder
    private let mmsFolder: CacheFolder
    private let messageBlocks: BlockCache<Message>
    private let callBlocks: BlockCache<CallRecord>
    @ObservationIgnored private var erased = false
    private enum Part { case messages, calls, callbacks, status }
    private typealias Pass = [Task<Void, any Error>]
    @ObservationIgnored private var running: [Topic: Pass] = [:]
    @ObservationIgnored private var queued: [Topic: Pass] = [:]

    public init(api: API, folder: URL, persistent: Bool = true) {
        self.api = api
        self.persistent = persistent
        self.folder = CacheFolder(url: folder)
        mmsFolder = CacheFolder(url: folder.appending(path: "MMS"))
        messageBlocks = BlockCache("messages", folder: self.folder, date: \.sentAt)
        callBlocks = BlockCache("calls", folder: self.folder, date: \.startedAt)
        if persistent { loadCopy() }
    }

    /// The phone was unlocked: read the copy on disk and keep it from now on.
    /// A status that arrived while locked is newer than the saved one.
    public func becomePersistent() {
        guard !persistent, !erased else { return }
        persistent = true
        loadCopy()
    }

    private func loadCopy() {
        folder.prepare()
        lastOutgoing = folder.read(Self.outgoingFile)
        mmsFolder.prepare()
        removeMMSFiles() // left by an app that ended with one open
        removeSharedRecording()
        // Try the most recently written file of each block first.
        let keys: Set<URLResourceKey> = [.isRegularFileKey, .contentModificationDateKey]
        let contents = try? FileManager.default.contentsOfDirectory(at: folder.url, includingPropertiesForKeys: Array(keys))
        let files = (contents ?? []).compactMap { url -> (URL, Date)? in
            guard let values = try? url.resourceValues(forKeys: keys), values.isRegularFile == true else { return nil }
            return (url, values.contentModificationDate ?? .distantPast)
        }.sorted { ($0.1, $0.0.lastPathComponent) > ($1.1, $1.0.lastPathComponent) }.map(\.0)
        messageBlocks.load(files)
        callBlocks.load(files)
        messages = messageBlocks.rows
        calls = callBlocks.rows
        if !hasStatus, let status: Status = folder.read("status.json") {
            cards = status.devices
            hasStatus = true
        }
        let storedCallbacks: Items<Callback>? = folder.read("callbacks.json")
        callbacks = storedCallbacks?.items.filter { $0.handledBy != "rule" } ?? []
    }

    public func sync(_ topic: Topic?) async throws {
        guard !erased else { return }
        let topics = (topic.map { [$0] } ?? [.messages, .calls, .status]).filter { persistent || $0 == .status }
        let passes = topics.flatMap(schedule)
        if passes.count == 1 { return try await passes[0].value }
        try await withThrowingTaskGroup(of: Void.self) { group in
            for pass in passes { group.addTask { try await pass.value } }
            try await group.waitForAll()
        }
    }

    // One running pass and one shared successor per topic. Both requests for
    // calls belong to that pass. Each waiter can observe their errors separately.
    private func schedule(_ topic: Topic) -> Pass {
        if let next = queued[topic] { return next }
        let parts: [Part]
        switch topic {
        case .messages: parts = [.messages]
        case .calls: parts = [.calls, .callbacks]
        case .status: parts = [.status]
        case .events: return []
        }

        let previous = running[topic] ?? []
        let start = Task {
            for task in previous { _ = await task.result }
            running[topic] = queued.removeValue(forKey: topic)
        }
        var remaining = parts.count
        let next = parts.map { part in
            Task {
                await start.value
                defer {
                    remaining -= 1
                    if remaining == 0 { running[topic] = nil }
                }
                if !erased { try await fetch(part) }
            }
        }
        queued[topic] = next
        return next
    }

    private func fetch(_ part: Part) async throws {
        switch part {
        case .messages: try await refresh(messageBlocks) { messages = $0 }
        case .calls: try await refresh(callBlocks) { calls = $0 }
        case .callbacks:
            let data = try await api.data("/api/calls/callbacks")
            guard !erased else { return }
            let page: Items<Callback> = try API.decode(data)
            _ = folder.write(data, named: "callbacks.json")
            callbacks = page.items.filter { $0.handledBy != "rule" }
        case .status:
            let data = try await api.data("/api/status")
            guard !erased else { return }
            let status: Status = try API.decode(data)
            if persistent { _ = folder.write(data, named: "status.json") }
            cards = status.devices
            if !hasStatus { hasStatus = true }
        }
    }

    private func refresh<Row>(_ cache: BlockCache<Row>, publish: ([Row]) -> Void) async throws {
        let path = "/api/app/" + cache.name
        let manifest: Manifest = try await api.get(path)
        guard !erased else { return }
        let ids = Set(manifest.blocks.map(\.id))
        guard manifest.blocks.allSatisfy(\.isValid), ids.count == manifest.blocks.count else {
            throw APIError.badData
        }
        for block in manifest.blocks.sorted(by: { $0.id > $1.id }) where !cache.contains(block) {
            let data = try await api.data(path + "/\(block.id)")
            guard !erased else { return }
            try cache.add(block, data: data)
            publish(cache.rows)
        }
        if cache.reconcile(ids) { publish(cache.rows) }
    }

    public func erase() {
        guard !erased else { return }
        discardContents()
        try? Self.removeFolder(folder.url)
    }

    func discardContents() {
        erased = true
        lastOutgoing = nil
        messageBlocks.clear()
        callBlocks.clear()
        messages = []
        calls = []
        cards = []
        hasStatus = false
        callbacks = []
    }

    static func removeFolder(_ url: URL) throws {
        do { try FileManager.default.removeItem(at: url) }
        catch CocoaError.fileNoSuchFile { }
    }
}

extension Library {
    public func downloadMMS(_ message: Message) async throws {
        guard !erased else { throw APIError.unpaired }
        // The web client may have started a download while the alert was open.
        guard message.canDownloadMMS, let current = messages.first(where: { $0.id == message.id }),
              current.conversationID == message.conversationID, current.sentAt == message.sentAt, current.canDownloadMMS,
              downloadingMMS.insert(message.id).inserted else { return }
        defer { downloadingMMS.remove(message.id) }
        let _: OK = try await api.send("POST", "/api/messages/\(message.id)/mms/download")
        try await sync(.messages)
    }

    /// What a part is called in the cache, nil if it can't be had.
    private func cacheName(_ part: MMSPart, in message: Message) -> String? {
        guard !erased, message.isDownloadedMMS, part.url == "/api/messages/\(message.id)/mms/\(part.id)" else { return nil }
        // Both SQLite row IDs can be reused after a deletion.
        return "\(message.id)-\(message.sentAt.timeIntervalSince1970)-\(part.id)-\(part.size)"
    }

    /// Files that a viewer has open. In the cache, so they go with it.
    private var openedMMS: CacheFolder { CacheFolder(url: mmsFolder.url.appending(path: "Opened")) }

    /// A part as it was sent, for a viewer. Call `removeMMSFiles` once that has closed.
    public func mmsFile(_ part: MMSPart, in message: Message) async -> URL? {
        guard persistent, let name = cacheName(part, in: message) else { return nil }
        var data = try? Data(contentsOf: mmsFolder.url.appending(path: name))
        if data == nil {
            data = try? await api.data(part.url)
            guard !erased, !Task.isCancelled else { return nil }
            if let data { _ = mmsFolder.write(data, named: name) }
        }
        guard let data, openedMMS.write(data, named: part.fileName) else { return nil }
        return openedMMS.url.appendingPathComponent(part.fileName)
    }

    public func removeMMSFiles() { try? Self.removeFolder(openedMMS.url) }

    private var sharedRecording: CacheFolder { CacheFolder(url: folder.url.appending(path: "Shared")) }

    /// A call's recording as a file for the share sheet. It stays until the next one
    /// or the next launch: whoever gets it may still read it after the sheet has closed.
    public func recordingFile(_ data: Data, of call: CallRecord, name: String) -> URL? {
        guard persistent, !erased else { return nil }
        removeSharedRecording()
        let unsafe = CharacterSet(charactersIn: "/\\:").union(.controlCharacters)
        let title = name.components(separatedBy: unsafe).joined().prefix(40)
        let time = DateFormatter()
        time.locale = Locale(identifier: "en_US_POSIX")
        time.dateFormat = "yyyyMMdd-HHmmss"
        let file = "通话录音-\(title)-\(time.string(from: call.startedAt)).wav"
        guard sharedRecording.write(data, named: file) else { return nil }
        return sharedRecording.url.appendingPathComponent(file)
    }

    private func removeSharedRecording() { try? Self.removeFolder(sharedRecording.url) }

    public func mmsImage(_ part: MMSPart, in message: Message) async -> CGImage? {
        guard part.isImage, let name = cacheName(part, in: message) else { return nil }
        let file = mmsFolder.url.appending(path: name)
        if persistent, let cached = try? Data(contentsOf: file), let image = await Self.thumbnail(cached) {
            return erased || Task.isCancelled ? nil : image
        }
        guard !erased, !Task.isCancelled, let data = try? await api.data(part.url),
              let image = await Self.thumbnail(data), !erased, !Task.isCancelled else { return nil }
        if persistent { _ = mmsFolder.write(data, named: name) }
        return image
    }

    private nonisolated static func thumbnail(_ data: Data) async -> CGImage? {
        guard let source = CGImageSourceCreateWithData(data as CFData, nil) else { return nil }
        return CGImageSourceCreateThumbnailAtIndex(source, 0, [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: 1024
        ] as CFDictionary)
    }

    func sendMessage(to number: String, cardID: String, text: String) async throws -> Message {
        guard !erased else { throw APIError.unpaired }
        return try await api.send("POST", "/api/messages/send", ["deviceId": cardID, "to": number, "text": text])
    }

    public func resend(_ m: Message) async throws {
        guard !erased, resending.insert(m.id).inserted else { return }
        defer { resending.remove(m.id) }
        do {
            let _: Message = try await api.send("POST", "/api/messages/\(m.id)/resend")
        } catch {
            try? await sync(.messages)
            throw error
        }
        try await sync(.messages)
    }

    public func deleteConversation(cardID: String, peer: String, upTo: Int) async throws {
        try await sync(.messages)
        guard !erased else { return }
        if messages.contains(where: { $0.deviceId == cardID && $0.peer == peer && $0.direction == "in" && $0.id > upTo }) {
            throw APIError.rejected("刚来了新短信，没有删")
        }
        let _: OK = try await api.send("POST", "/api/conversations/delete", ["deviceId": cardID, "peer": peer])
        try await sync(.messages)
    }

    public func markRead(cardID: String, peer: String) async throws {
        guard !erased, messages.contains(where: {
            $0.deviceId == cardID && $0.peer == peer && $0.direction == "in" && !$0.read
        }) else { return }
        try await postRead(.init(cardID: cardID, peer: peer))
        try await sync(.messages)
    }

    /// From a notification's Copy button: the conversation's messages may not
    /// be loaded, and the copy may still be the locked one, so it is marked read as is.
    public func markRead(_ id: Conversation.ID) async throws {
        try await postRead(id)
        try? await sync(.messages)
    }

    private func postRead(_ id: Conversation.ID) async throws {
        guard !erased else { throw APIError.unpaired }
        let _: OK = try await api.send("POST", "/api/conversations/read", ["deviceId": id.cardID, "peer": id.peer])
    }

    /// Returns the number of conversations whose read request failed.
    public func markAllRead(_ conversations: [Conversation]) async throws -> Int {
        let targets = Set(conversations.lazy.filter { $0.unread > 0 }.map(\.id))
        guard !erased, !targets.isEmpty else { return 0 }

        let failures = await withTaskGroup(of: Int.self) { group in
            var count = 0
            for (index, id) in targets.enumerated() {
                if index >= 4 { count += await group.next() ?? 0 }
                group.addTask {
                    do {
                        try await self.postRead(id)
                        return 0
                    } catch {
                        return 1
                    }
                }
            }
            for await failed in group { count += failed }
            return count
        }
        guard !erased else { throw APIError.unpaired }
        // Preserve the known failure count even if the refresh also fails.
        do { try await sync(.messages) }
        catch where failures > 0 { return failures }
        return failures
    }

    public func callbackDone(_ id: Int) async throws {
        guard !erased else { return }
        let _: OK = try await api.send("POST", "/api/calls/\(id)/callback-done")
        try await sync(.calls)
    }

    public func callsSeen() async throws {
        guard !erased, calls.contains(where: { !$0.seen }) else { return }
        let _: OK = try await api.send("POST", "/api/calls/seen")
        try await sync(.calls)
    }

    public func deleteCall(_ id: Int) async throws {
        guard !erased else { return }
        let _: OK = try await api.send("POST", "/api/calls/delete", ["ids": [id]])
        try await sync(.calls)
    }
}
