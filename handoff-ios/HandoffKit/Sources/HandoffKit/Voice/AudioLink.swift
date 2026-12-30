import Foundation
import Observation

// Never present a raw upgrade error, URL or server-supplied text.
func audioRejection(_ code: String?, status: Int? = nil) -> APIError? {
    switch code {
    case "generation", "operation": return .rejected("通话已变化，请确认当前通话")
    case "owner": return .rejected("这通电话已在别处接听")
    case "stream": return .rejected("当前声音连接与接听时不一致")
    case "assistant": return .rejected("这通电话还在由 AI 接听")
    case "scope": return .rejected("声音连接缺少通话信息")
    case "revoked", "auth": return .rejected("声音连接未通过验证，请检查配对")
    case "upgrade": return .rejected("家里没能建立声音通道，请检查反向代理")
    case "pending", "paused": return .lost
    default: break
    }
    switch status {
    case 401, 403: return .rejected("声音连接未通过验证，请检查配对")
    case 400, 426: return .rejected("家里没能建立声音通道，请检查反向代理")
    case 404: return .rejected("没有找到这张卡的声音通道")
    case 422: return .rejected("家里拒绝了声音连接")
    default: return nil
    }
}

public protocol AudioSocket: AnyObject, Sendable {
    func send(_ data: Data) async throws
    func receive() async throws -> Data
    func close()
}

private final class Opening: NSObject, URLSessionWebSocketDelegate {
    let result = AsyncThrowingStream<Void, any Error>.makeStream()

    func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask, didOpenWithProtocol protocol: String?) {
        result.continuation.yield(())
        result.continuation.finish()
    }

    func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask,
                    didCloseWith closeCode: URLSessionWebSocketTask.CloseCode, reason: Data?) {
        result.continuation.finish(throwing: APIError.lost)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
        result.continuation.finish(throwing: error ?? APIError.lost)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping @Sendable (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}

private final class LiveAudioSocket: AudioSocket {
    private let task: URLSessionWebSocketTask
    private let audio = SocketAudio()

    init(_ task: URLSessionWebSocketTask) { self.task = task }
    deinit { task.cancel() }

    func open() async throws {
        let opening = Opening()
        task.delegate = opening
        task.resume()
        do {
            try await withTaskCancellationHandler {
                var iterator = opening.result.stream.makeAsyncIterator()
                guard try await iterator.next() != nil else { throw APIError.lost }
                try Task.checkCancellation()
            } onCancel: { self.close() }
        } catch {
            let http = task.response as? HTTPURLResponse
            close()
            if let http, let reason = audioRejection(http.value(forHTTPHeaderField: "X-Call-Audio-Error"),
                                                     status: http.statusCode) { throw reason }
            throw error
        }
    }

    func send(_ data: Data) async throws {
        for message in audio.messages(for: data) { try await task.send(message) }
    }

    func receive() async throws -> Data {
        while true {
            try Task.checkCancellation()
            switch try await task.receive() {
            case let .data(data): return audio.frame(from: data)
            case let .string(text) where text.hasPrefix("audio-error:"):
                throw audioRejection(String(text.dropFirst("audio-error:".count))) ?? APIError.lost
            case let .string(text): audio.told(text)
            default: continue
            }
        }
    }

    func close() { task.cancel() }
}

@MainActor @Observable public final class AudioLink {
    public enum State: Equatable, Sendable { case connecting, open, retrying, lost }
    public private(set) var state: State = .connecting {
        didSet { if oldValue != state { troubleChanged() } }
    }
    public private(set) var notice: String?
    public private(set) var recovering = false {
        didSet { if oldValue != recovering { troubleChanged() } }
    }
    /// Whether the call screen should say the audio is in trouble
    /// (`recovering` or `.lost`). A call that ends at home closes its audio a
    /// moment before the live status says so, and a retry is then refused;
    /// that must not flash on screen. So trouble shows only once there has
    /// been no audio for `grace`.
    public private(set) var showsTrouble = false
    /// How the call's voice gets here; nil until that is known.
    public private(set) var level: CallQuality.Level?
    // An outgoing leg may be alerting without ringback PCM.
    public var expectsMedia = true {
        didSet {
            guard oldValue != expectsMedia else { return }
            lastPacket = .now
            meter.pause()
        }
    }

    private let connect: @Sendable () async throws -> any AudioSocket
    public nonisolated static let retrySchedule: [Duration] = [1, 2, 3, 4, 5, 5, 5, 5].map { .seconds($0) }
    private let retry: [Duration]
    private let silence: Duration
    private let grace: Duration
    private let paths: (() -> AsyncStream<LivePath>)?
    @ObservationIgnored private var reveal: Task<Void, Never>?
    @ObservationIgnored private var pathTask: Task<Void, Never>?
    @ObservationIgnored private var watchdog: Task<Void, Never>?
    @ObservationIgnored private var lastPacket = ContinuousClock.now
    @ObservationIgnored private var meter = ArrivalMeter()
    @ObservationIgnored private var handler: (@Sendable (Data) -> Void)?
    @ObservationIgnored private var reader: Task<Void, Never>?
    @ObservationIgnored private var writer: Task<Void, Never>?
    @ObservationIgnored private var outbound: AsyncStream<Data>.Continuation?
    @ObservationIgnored private var socket: (any AudioSocket)?

    public convenience init(connect: @escaping @Sendable () async throws -> any AudioSocket,
                            retry: [Duration] = AudioLink.retrySchedule, silence: Duration = .seconds(3),
                            grace: Duration = .seconds(3), watchNetwork: Bool = false) {
        if watchNetwork {
            self.init(connect: connect, retry: retry, silence: silence, grace: grace, paths: LivePath.updates)
        } else {
            self.init(connect: connect, retry: retry, silence: silence, grace: grace, paths: nil)
        }
    }

    init(connect: @escaping @Sendable () async throws -> any AudioSocket,
         retry: [Duration], silence: Duration = .seconds(3), grace: Duration = .seconds(3),
         paths: (() -> AsyncStream<LivePath>)?) {
        self.connect = connect
        self.retry = retry
        self.silence = silence
        self.grace = grace
        self.paths = paths
    }

    deinit {
        reveal?.cancel()
        watchdog?.cancel()
        pathTask?.cancel()
        reader?.cancel()
        outbound?.finish()
        writer?.cancel()
        socket?.close()
    }

    public static func live(api: API, cardID: String, call: CallScope? = nil) -> @Sendable () async throws -> any AudioSocket {
        {
            let socket = try LiveAudioSocket(api.audioTask(cardID: cardID, call: call))
            try await socket.open()
            return socket
        }
    }

    // Opening and established-media liveness have separate deadlines.
    private nonisolated static func open(using connect: @escaping @Sendable () async throws -> any AudioSocket) async throws -> any AudioSocket {
        try await withThrowingTaskGroup(of: (any AudioSocket).self) { group in
            group.addTask {
                try Task.checkCancellation()
                let socket = try await connect()
                guard !Task.isCancelled else { socket.close(); throw CancellationError() }
                return socket
            }
            group.addTask {
                try await Task.sleep(for: .seconds(2))
                throw URLError(.timedOut)
            }
            defer { group.cancelAll() }
            return try await group.next()!
        }
    }

    public func start(onFrame: @escaping @Sendable (Data) -> Void) {
        guard handler == nil else { return }
        handler = onFrame
        if let paths {
            pathTask = Task { [weak self] in
                var previous: LivePath?
                for await path in paths() {
                    guard !Task.isCancelled else { return }
                    if previous != nil, path != previous, path.isAvailable, self?.notice == nil { self?.reconnect() }
                    previous = path
                }
            }
        }
        run(onFrame)
    }

    public func reconnect() {
        guard let handler else { return }
        notice = nil
        reader?.cancel()
        detach()
        state = .retrying
        recovering = true
        run(handler)
    }

    private func run(_ onFrame: @escaping @Sendable (Data) -> Void) {
        reader = Task { [weak self, connect, retry] in
            var failures = 0
            var nextAttempt: ContinuousClock.Instant?
            while !Task.isCancelled {
                do {
                    let socket = try await Self.open(using: connect)
                    guard !Task.isCancelled, self != nil else { socket.close(); return }
                    self?.attach(socket)
                    while !Task.isCancelled {
                        let frame = try await socket.receive()
                        guard !Task.isCancelled else { return }
                        // A completed handshake followed by an immediate failure still spends one attempt.
                        if PCM.Rate(frame: frame) != nil {
                            if self?.recovering == true { self?.recovering = false }
                            self?.arrived()
                            failures = 0
                            nextAttempt = nil
                        }
                        onFrame(frame)
                    }
                } catch {
                    guard !Task.isCancelled else { return }
                    self?.detach()
                    if case let APIError.rejected(message) = error {
                        self?.notice = message
                        self?.recovering = false
                        self?.state = .lost
                        self?.reader = nil
                        return
                    }
                    guard failures < retry.count else {
                        self?.state = .lost
                        self?.reader = nil
                        return
                    }
                    self?.recovering = true
                    self?.state = .retrying
                    let deadline = (nextAttempt ?? .now) + retry[failures]
                    nextAttempt = deadline
                    failures += 1
                    do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
                }
            }
        }
    }

    private func arrived() {
        lastPacket = .now
        guard expectsMedia else { return }
        meter.frame(at: lastPacket)
        if level != meter.level { level = meter.level }
    }

    /// The app itself did not get to the frames for a moment, as while the audio
    /// engine starts. That says nothing about the way here.
    public func heldUp() { meter.pause() }

    private func attach(_ socket: any AudioSocket) {
        self.socket = socket
        lastPacket = .now
        meter.pause() // the break itself counts for nothing: it was shown
        watchdog = Task { [weak self, silence] in
            while let last = self?.lastPacket, !Task.isCancelled {
                do { try await Task.sleep(until: last + silence, clock: .continuous) } catch { return }
                guard !Task.isCancelled, self?.socket === socket else { return }
                if self?.expectsMedia == false { self?.lastPacket = .now; continue }
                if self?.lastPacket == last {
                    socket.close()
                    return
                }
            }
        }
        // One bounded writer preserves frame order. Each connection gets a fresh queue.
        let (frames, outbound) = AsyncStream<Data>.makeStream(bufferingPolicy: .bufferingNewest(10))
        self.outbound = outbound
        writer = Task {
            do {
                for await frame in frames {
                    try Task.checkCancellation()
                    try await socket.send(frame)
                }
            } catch {
                if !Task.isCancelled { socket.close() } // Wakes the reader, which owns retries.
            }
        }
        state = .open
    }

    public func send(_ frame: Data) { outbound?.yield(frame) }

    private func troubleChanged() {
        guard recovering || state == .lost else {
            reveal?.cancel()
            reveal = nil
            showsTrouble = false
            return
        }
        guard !showsTrouble, reveal == nil else { return }
        let deadline = lastPacket + grace
        guard deadline > .now else {
            showsTrouble = true
            return
        }
        reveal = Task { [weak self] in
            do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
            guard let self, !Task.isCancelled else { return }
            reveal = nil
            if recovering || state == .lost { showsTrouble = true }
        }
    }

    private func detach() {
        watchdog?.cancel()
        watchdog = nil
        outbound?.finish()
        outbound = nil
        writer?.cancel()
        writer = nil
        socket?.close()
        socket = nil
    }

    public func stop() {
        notice = nil
        recovering = false
        handler = nil
        pathTask?.cancel()
        pathTask = nil
        reader?.cancel()
        reader = nil
        detach()
        meter = ArrivalMeter()
        level = nil
        state = .connecting
    }
}
