import Foundation
import Synchronization
import Testing
@testable import HandoffKit

private final class TestSocket: AudioSocket {
    private let input = AsyncThrowingStream<Data, any Error>.makeStream()
    let sent = Mutex<[Data]>([])
    let reads = Mutex(0)
    let closed = Mutex(false)

    func send(_ data: Data) async throws { sent.withLock { $0.append(data) } }
    func receive() async throws -> Data {
        reads.withLock { $0 += 1 }
        var reader = input.stream.makeAsyncIterator()
        guard let frame = try await reader.next() else { throw URLError(.networkConnectionLost) }
        return frame
    }
    func frame(_ byte: UInt8) { input.continuation.yield(Data([byte])) }
    func fail() { input.continuation.finish(throwing: URLError(.networkConnectionLost)) }
    func reject(_ code: String) { input.continuation.finish(throwing: audioRejection(code)) }
    func close() {
        closed.withLock { $0 = true }
        input.continuation.finish()
    }
}

// Hold individual connection attempts so observation of .retrying never depends on a timer.
private final class Dialer: Sendable {
    private enum Reply: Sendable { case socket(TestSocket), failure }
    private let replies = AsyncStream<Reply>.makeStream()
    let attempts = Mutex(0)
    let times = Mutex<[ContinuousClock.Instant]>([])

    func connect() async throws -> any AudioSocket {
        times.withLock { $0.append(.now) }
        attempts.withLock { $0 += 1 }
        var iterator = replies.stream.makeAsyncIterator()
        guard case let .socket(socket) = await iterator.next() else { throw URLError(.cannotConnectToHost) }
        return socket
    }
    func succeed(_ socket: TestSocket) { replies.continuation.yield(.socket(socket)) }
    func fail() { replies.continuation.yield(.failure) }
}

@MainActor struct AudioLinkTests {
    @Test func reconnectsThenGivesUp() async throws {
        let dialer = Dialer(), first = TestSocket(), third = TestSocket()
        let frames = Mutex<[Data]>([])
        let link = AudioLink(connect: dialer.connect, retry: Array(repeating: .zero, count: 4))
        defer { link.stop() }
        link.start { frame in frames.withLock { $0.append(frame) } }
        dialer.succeed(first)
        first.frame(1)
        try await waitUntil { first.reads.withLock { $0 } == 2 }
        first.fail()
        try await waitUntil { link.state == .retrying && dialer.attempts.withLock { $0 } == 2 }
        dialer.fail()
        try await waitUntil { dialer.attempts.withLock { $0 } == 3 }
        dialer.succeed(third)
        third.frame(2)
        try await waitUntil { frames.withLock { $0 } == [Data([1]), Data([2])] }
        #expect(link.state == .open)
        #expect(first.closed.withLock { $0 })

        let down = Dialer()
        let backoff: [Duration] = [.milliseconds(4), .milliseconds(8), .milliseconds(12), .milliseconds(16)]
        let unavailable = AudioLink(connect: down.connect, retry: backoff)
        defer { unavailable.stop() }
        for _ in 0..<5 { down.fail() }
        unavailable.start { _ in Issue.record("Unexpected audio") }
        try await waitUntil { unavailable.state == .lost }
        let attempts = down.times.withLock { $0 }
        try #require(attempts.count == 5)
        var earliest = attempts[0]
        for (delay, attempt) in zip(backoff, attempts.dropFirst()) {
            earliest += delay
            #expect(attempt >= earliest)
        }
    }

    /// With a headset iOS hands over up to 400 ms of the microphone at once.
    @Test func sendsALumpWhole() async throws {
        let dialer = Dialer(), socket = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [])
        defer { link.stop() }
        link.start { _ in }
        dialer.succeed(socket)
        try await waitUntil { link.state == .open }
        let lump = (0..<20).map { Data([$0]) }
        for frame in lump { link.send(frame) }
        try await waitUntil { socket.sent.withLock { $0.count } >= lump.count }
        #expect(socket.sent.withLock { $0 } == lump)
    }

    @Test func sendWhileDownIsDropped() async throws {
        let dialer = Dialer(), first = TestSocket(), next = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [.zero])
        defer { link.stop() }
        link.start { _ in }
        dialer.succeed(first)
        try await waitUntil { link.state == .open }
        first.fail()
        try await waitUntil { link.state == .retrying }
        link.send(Data([1]))
        dialer.succeed(next)
        try await waitUntil { link.state == .open }
        link.send(Data([2]))
        link.send(Data([3]))
        try await waitUntil { next.sent.withLock { $0.count >= 2 } }
        #expect(first.sent.withLock { $0.isEmpty })
        #expect(next.sent.withLock { $0 } == [Data([2]), Data([3])])
        link.stop()
        #expect(next.closed.withLock { $0 })
    }

    @Test func stalledReconnectTimesOut() async throws {
        let dialer = Dialer(), socket = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [.zero])
        defer { link.stop() }
        dialer.succeed(socket)
        link.start { _ in }
        try await waitUntil { link.state == .open }
        socket.fail()
        try await waitUntil { dialer.attempts.withLock { $0 } == 2 }
        // A stalled handshake must also exhaust the retry budget.
        try await waitUntil { link.state == .lost }
        #expect(dialer.attempts.withLock { $0 } == 2)
    }

    @Test func liveRequest() throws {
        let server = StubServer()
        defer { server.close() }
        let pairing = Pairing(server: URL(string: "https://example.com:8787")!, token: "test-only")
        let api = API(pairing, session: server.session, onUnpaired: {})
        let task = try api.audioTask(cardID: "866000000001001")
        #expect(task.state == .suspended)
        let request = try #require(task.originalRequest)
        #expect(request.url?.absoluteString == "wss://example.com:8787/api/devices/866000000001001/call/audio?rate=16000&codec=opus")
        #expect(request.value(forHTTPHeaderField: "Authorization") == "Bearer test-only")
        #expect(request.value(forHTTPHeaderField: "Origin") == nil)
        let scope = CallScope(generation: "leg", operation: "one", state: "owned", stream: "session")
        let scoped = try #require(api.audioTask(cardID: "sim", call: scope).originalRequest)
        #expect(scoped.value(forHTTPHeaderField: "X-Call-Generation") == "leg")
        #expect(scoped.value(forHTTPHeaderField: "X-Call-Operation") == "one")
        #expect(scoped.value(forHTTPHeaderField: "X-Call-State") == "owned")
        #expect(scoped.value(forHTTPHeaderField: "X-Call-Stream") == "session")
        #expect(server.requests.isEmpty)
        let local = Pairing(server: URL(string: "http://127.0.0.1:9191")!, token: "test-only")
        let localAPI = API(local, session: server.session, onUnpaired: {})
        #if DEBUG
        #expect(try localAPI.audioTask(cardID: "sim").originalRequest?.url?.scheme == "ws")
        #else
        #expect(throws: APIError.badData) { try localAPI.audioTask(cardID: "sim") }
        #endif
        // The Mac's test gateway for a real iPhone, at a home address pairing allows.
        let lan = Pairing(server: URL(string: "http://192.168.1.5:9191")!, token: "test-only")
        let lanAPI = API(lan, session: server.session, onUnpaired: {})
        #if DEBUG
        #expect(try lanAPI.audioTask(cardID: "sim").originalRequest?.url?.absoluteString
            == "ws://192.168.1.5:9191/api/devices/sim/call/audio?rate=16000&codec=opus")
        #else
        #expect(throws: APIError.badData) { try lanAPI.audioTask(cardID: "sim") }
        #endif
        for address in ["http://example.com", "http://8.8.8.8"] {
            let remote = Pairing(server: URL(string: address)!, token: "test-only")
            let remoteAPI = API(remote, session: server.session, onUnpaired: {})
            #expect(throws: APIError.badData) { try remoteAPI.audioTask(cardID: "sim") }
        }
    }
}

@MainActor extension AudioLinkTests {
    @Test func stalledMediaAndManualReconnect() async throws {
        let dialer = Dialer()
        let first = TestSocket()
        let second = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [], silence: .milliseconds(100))
        defer { link.stop() }
        dialer.succeed(first)
        link.start { _ in }
        first.packet()
        try await waitUntil { link.state == .lost }
        #expect(first.closed.withLock { $0 })
        #expect(first.sent.withLock { $0.isEmpty })
        dialer.succeed(second)
        link.reconnect()
        try await waitUntil { link.state == .open }
        #expect(dialer.attempts.withLock { $0 } == 2)
        #expect(AudioLink.retrySchedule.reduce(.zero, +) == .seconds(30))
    }

    @Test func audioPathSwitch() async throws {
        let dialer = Dialer()
        let first = TestSocket()
        let second = TestSocket()
        let (paths, emitter) = AsyncStream<LivePath>.makeStream()
        let link = AudioLink(connect: dialer.connect, retry: [.seconds(30)], paths: { paths })
        defer { link.stop() }
        dialer.succeed(first)
        emitter.yield(LivePath(isAvailable: true, usedInterfaces: [.wifi], availableInterfaces: [], isExpensive: false))
        link.start { _ in }
        try await waitUntil { link.state == .open }
        dialer.succeed(second)
        emitter.yield(
            LivePath(isAvailable: true, usedInterfaces: [.cellular], availableInterfaces: [], isExpensive: true))
        try await waitUntil { first.closed.withLock { $0 } && link.state == .open }
        #expect(dialer.attempts.withLock { $0 } == 2)
    }
}

@MainActor extension AudioLinkTests {
    // Every rate is sound; anything else is not, and must not keep a dead call up.
    @Test(arguments: [(320, true), (640, true), (1920, true), (100, false)]) func whichFramesAreSound(size: Int, sound: Bool) async throws {
        let dialer = Dialer(), first = TestSocket(), second = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [.zero])
        defer { link.stop() }
        link.start { _ in }
        dialer.succeed(first)
        try await waitUntil { link.state == .open }
        first.fail()
        try await waitUntil { link.recovering }
        dialer.succeed(second)
        second.packet(size)
        try await waitUntil { second.reads.withLock { $0 } == 2 }
        #expect(link.recovering == !sound)
    }
}

@MainActor extension AudioLinkTests {
    // Sound is graded as it arrives, and a new call starts afresh.
    @Test func gradesHowSoundArrives() async throws {
        let socket = TestSocket()
        let link = AudioLink(connect: { socket }, retry: [])
        link.start { _ in }
        let feed = Task {
            while !Task.isCancelled {
                socket.packet()
                try await Task.sleep(for: .milliseconds(10))
            }
        }
        defer { feed.cancel() }
        try await waitUntil { link.level == .good }
        #expect(link.state == .open)
        link.stop()
        #expect(link.level == nil)
    }
}

extension TestSocket {
    fileprivate func packet(_ size: Int) { input.continuation.yield(Data(repeating: 1, count: size)) }
    fileprivate func packet() { input.continuation.yield(Data(repeating: 1, count: PCM.Rate.narrow.frameBytes)) }
}

@MainActor extension AudioLinkTests {
    @Test func noWatchdogBeforeActiveMedia() async throws {
        let dialer = Dialer()
        let first = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [], silence: .milliseconds(30))
        defer { link.stop() }
        link.expectsMedia = false
        dialer.succeed(first)
        link.start { _ in }
        try await waitUntil { link.state == .open }
        first.frame(1)
        try await waitUntil { first.reads.withLock { $0 } == 2 }
        #expect(!first.closed.withLock { $0 })
        link.expectsMedia = true
        try await waitUntil { link.state == .lost }
        #expect(first.closed.withLock { $0 })
    }
}

@MainActor extension AudioLinkTests {
    @Test func rejectedStreamStopsAndExplains() async throws {
        let attempts = Mutex(0)
        let link = AudioLink(connect: {
            attempts.withLock { $0 += 1 }
            throw APIError.rejected("这通电话已在别处接听")
        }, retry: [.zero, .zero])
        defer { link.stop() }
        link.start { _ in Issue.record("Unexpected audio") }
        try await waitUntil { link.state == .lost }
        #expect(attempts.withLock { $0 } == 1)
        #expect(link.notice == "这通电话已在别处接听")
        link.stop()
        #expect(link.notice == nil)
    }

    // A call that ends at home closes its audio a moment before the live
    // status says so, and the retry is refused. The screen must not flash
    // "网络不好" or "这通电话刚刚变了" in between.
    @Test func endedCallDoesNotFlashTrouble() async throws {
        let first = TestSocket()
        let attempts = Mutex(0)
        let link = AudioLink(connect: {
            guard attempts.withLock({ $0 += 1; return $0 }) == 1 else { throw audioRejection("generation")! }
            return first
        }, retry: [.zero], grace: .milliseconds(400))
        defer { link.stop() }
        link.start { _ in }
        try await waitUntil { link.state == .open }
        let lastAudio = ContinuousClock.now
        first.packet()
        try await waitUntil { first.reads.withLock { $0 } == 2 }
        first.fail()
        try await waitUntil { link.state == .lost }
        #expect(link.notice == "这通电话刚刚变了，声音没接上")
        #expect(!link.showsTrouble || ContinuousClock.now - lastAudio >= .milliseconds(400))
        link.stop()
        try await Task.sleep(for: .milliseconds(600))
        #expect(!link.showsTrouble)
    }

    @Test func troubleShowsOnceItLasts() async throws {
        let first = TestSocket(), second = TestSocket()
        let attempts = Mutex(0)
        let link = AudioLink(connect: {
            switch attempts.withLock({ $0 += 1; return $0 }) {
            case 1: return first
            case 2: throw URLError(.cannotConnectToHost)
            default: return second
            }
        }, retry: [.zero], grace: .milliseconds(200))
        defer { link.stop() }
        link.start { _ in }
        try await waitUntil { link.state == .open }
        // Taken before the packet: the link notes its own time a moment later.
        let lastAudio = ContinuousClock.now
        first.packet()
        try await waitUntil { first.reads.withLock { $0 } == 2 }
        first.fail()
        try await waitUntil { link.recovering }
        #expect(!link.showsTrouble || ContinuousClock.now - lastAudio >= .milliseconds(200))
        try await waitUntil { link.showsTrouble }
        #expect(ContinuousClock.now - lastAudio >= .milliseconds(200))
        try await waitUntil { link.state == .lost }
        // Reconnecting by hand keeps the message until audio flows again.
        link.reconnect()
        try await waitUntil { link.state == .open }
        #expect(link.showsTrouble)
        second.packet()
        try await waitUntil { !link.showsTrouble }
        #expect(!link.recovering)
    }

    // Silence already lasted: no second wait before telling the caller.
    @Test func silenceShowsAtOnce() async throws {
        let dialer = Dialer(), socket = TestSocket()
        let link = AudioLink(connect: dialer.connect, retry: [.seconds(30)], silence: .milliseconds(300),
                             grace: .milliseconds(300))
        defer { link.stop() }
        dialer.succeed(socket)
        link.start { _ in }
        try await waitUntil { link.state == .open }
        socket.packet()
        try await waitUntil { link.recovering }
        let noticed = ContinuousClock.now
        try await waitUntil { link.showsTrouble }
        #expect(ContinuousClock.now - noticed < .milliseconds(150))
    }

    @Test func rejectionWireCodes() {
        #expect(audioRejection("generation") == .rejected("这通电话刚刚变了，声音没接上"))
        #expect(audioRejection("stream") == .rejected("声音没接上，电话还没挂"))
        #expect(audioRejection("owner") == .rejected("这通电话已在别处接听"))
        #expect(audioRejection("upgrade") == .rejected("声音没接上，请检查家里的反向代理"))
        #expect(audioRejection(nil, status: 401) == .rejected("声音没接上，这台手机可能要重新扫码配对"))
        #expect(audioRejection("untrusted text", status: 422) == .rejected("声音没接上，电话还没挂"))
        #expect(audioRejection("paused") == .lost)
        #expect(audioRejection("pending") == .lost)
        #expect(audioRejection(nil, status: 502) == nil)
    }
}

// Use the actual CallCenter, system start, WSS request builder and link. Only
// the hardware graph and the remote socket are replaced.
@MainActor private final class DeviceAudio: CallAudio {
    let io = VoiceIO(delays: [.zero])
    let server: StubServer
    let dialer = Dialer()
    var audioNotice: String? { link?.notice ?? io.failure }
    var scope: CallScope?
    var request: URLRequest?
    var link: AudioLink?
    var attempts: [Bool] = []
    init(_ server: StubServer) { self.server = server }
    func bind(_ scope: CallScope) { self.scope = scope }
    func prepareAppCall() throws { Issue.record("unexpected local fallback") }
    func start(cardID: String, mic: Bool) async throws {
        #expect(mic)
        let task = try server.api.audioTask(cardID: cardID, call: scope)
        request = task.originalRequest
        task.cancel()
        let link = AudioLink(connect: dialer.connect)
        self.link = link
        io.start(link: link, onFrame: { _ in }) { [weak self] processing in
            self?.attempts.append(processing)
            // The graph cannot use voice processing on the selected route.
            if processing { throw APIError.badData }
        }
    }
    func setMic(_ on: Bool) {}
    func stop() { io.stop(); link?.stop(); link = nil }
}

@MainActor extension AudioLinkTests {
    @Test(arguments: [true, false], [true, false])
    func acceptedAnswerMedia(statusFirst: Bool, reactivatedAfterSocket: Bool) async throws {
        let server = StubServer()
        defer { server.close() }
        let audio = DeviceAudio(server)
        let center = CallCenter(api: server.api, audio: audio, rules: { nil })
        let start = SystemCallStart()
        func card(_ state: String) throws -> Card {
            try API.decode(Data("""
            {"id":"sim","calls":[{"id":1,"recordId":25,"generation":"ring-leg","state":"\(state)","incoming":true,"number":"101"}]}
            """.utf8))
        }
        center.update([try card("incoming")])
        let reply = server.exchange()
        let answer = try #require(center.beginAnswer {
            try await center.prepareAudio(using: start)
        })
        defer { answer.cancel(); reply.finish(); audio.stop() }
        start.accept()
        start.activate()
        audio.io.activate()
        try await waitUntil { server.requests.count == 1 }
        if reactivatedAfterSocket { audio.io.deactivate() }
        let active = try card("active")
        if statusFirst { center.update([active]) }
        reply.yield(.headers(200))
        reply.yield(.bytes(Data("{}".utf8)))
        reply.yield(.end)
        reply.finish()
        await answer.value
        if !statusFirst { center.update([active]) }
        #expect(center.phase == .active(cardID: "sim", call: active.calls[0]))
        let post = server.requests[0]
        let ws = try #require(audio.request)
        for name in ["Authorization", "X-Call-Stream", "X-Call-Generation"] {
            let value = try #require(post.value(forHTTPHeaderField: name))
            #expect(!value.isEmpty)
            #expect(ws.value(forHTTPHeaderField: name) == value)
        }
        #expect(ws.value(forHTTPHeaderField: "X-Call-Generation") == "ring-leg")
        #expect(post.value(forHTTPHeaderField: "X-Call-State") == "ringing")
        #expect(ws.value(forHTTPHeaderField: "X-Call-State") == "owned")
        #expect(ws.url?.scheme == "wss")
        #expect(ws.value(forHTTPHeaderField: "X-Call-Audio-Errors") == "1")
        let link = try #require(audio.link)
        let socket = TestSocket()
        audio.dialer.succeed(socket)
        try await waitUntil { link.state == .open }
        if reactivatedAfterSocket {
            #expect(audio.attempts.isEmpty)
            audio.io.activate()
        }
        try await waitUntil { audio.attempts.count >= 3 }
        #expect(audio.attempts == [true, true, false])
        let packet = Data(repeating: 8, count: PCM.Rate.narrow.frameBytes)
        link.send(packet)
        try await waitUntil { socket.sent.withLock { $0 } == [packet] }
        #expect(center.notice == nil)
        #expect(server.requests.count == 1)
        #expect(audio.dialer.attempts.withLock { $0 } == 1)
        socket.reject("generation")
        try await waitUntil { link.state == .lost }
        #expect(center.notice == "这通电话刚刚变了，声音没接上")
        #expect(audio.dialer.attempts.withLock { $0 } == 1)
        link.reconnect()
        #expect(center.notice == nil)
        #expect(server.requests.count == 1)
    }

    @Test func localGraphFailureKeepsSocket() async throws {
        let io = VoiceIO(delays: [.zero])
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        var ready = false
        io.activate()
        io.start(link: link, onFrame: { _ in }) { processing in
            attempts.append(processing)
            if !ready { throw APIError.badData }
        }
        try await waitUntil { io.failure != nil && link.state == .open }
        #expect(attempts == [true, true, false])
        ready = true
        io.restart()
        #expect(attempts == [true, true, false, true])
        #expect(io.failure == nil)
        #expect(!socket.closed.withLock { $0 })
        io.deactivate()
        io.restart()
        io.stop()
        io.activate()
        #expect(attempts == [true, true, false, true])
    }
}

@MainActor extension AudioLinkTests {
    @Test func interruptionAndCallKitActivationResumeOnlyOnce() {
        let io = VoiceIO()
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        io.activate()
        io.start(link: link, onFrame: { _ in }) { attempts.append($0) }
        io.setInterrupted(true)
        io.restart()
        #expect(attempts == [true])
        io.activate() // CallKit resumed before the interruption-ended notification.
        #expect(attempts == [true, true])
        io.setInterrupted(false)
        #expect(attempts == [true, true])
        io.setInterrupted(true)
        io.deactivate()
        io.setInterrupted(false)
        #expect(attempts == [true, true])
        io.activate()
        #expect(attempts == [true, true, true])
    }

    @Test func deactivateMidCallReactivatesCleanly() {
        let io = VoiceIO()
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        io.activate()
        io.start(link: link, onFrame: { _ in }) { attempts.append($0) }
        #expect(attempts == [true])
        io.deactivate() // Simulate CallKit didDeactivate mid-call.
        #expect(io.failure == nil)
        io.activate() // Simulate watchdog recovery.
        #expect(attempts == [true, true])
        #expect(io.failure == nil)
    }

    @Test func transientFormatFailureKeepsVoiceProcessing() async throws {
        let io = VoiceIO(delays: [.zero])
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        io.activate()
        io.start(link: link, onFrame: { _ in }) { processing in
            attempts.append(processing)
            if attempts.count == 2 { throw APIError.badData } // Route briefly reports 0 Hz.
        }
        io.configurationChanged()
        #expect(attempts == [true, true])
        try await waitUntil { attempts.count >= 3 }
        #expect(attempts == [true, true, true])
        #expect(io.failure == nil)
        #expect(!socket.closed.withLock { $0 })
    }

    @Test(arguments: [true, false])
    func fallbackRetriesProcessingOnce(recovers: Bool) async throws {
        let io = VoiceIO(delays: [], recoveryDelay: .zero)
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        io.activate()
        io.start(link: link, onFrame: { _ in }) { [weak io] processing in
            attempts.append(processing)
            if processing && (attempts.count == 1 || !recovers) { throw APIError.badData }
            io?.expectInput(processing: processing) {}
            io?.inputArrived()
        }
        // Reconfigure while the recovery timer is pending. Ordinary PCM must
        // keep playing until the one scheduled voice processing attempt.
        io.configurationChanged()
        #expect(attempts == [true, false, false])
        let expected = recovers ? [true, false, false, true] : [true, false, false, true, false]
        try await waitUntil { attempts.count >= expected.count }
        io.configurationChanged()
        try await Task.sleep(for: .milliseconds(10))
        #expect(attempts == expected + [recovers])
        #expect(io.failure == nil)
        #expect(!socket.closed.withLock { $0 })
        io.restart()
        #expect(attempts == expected + [recovers] + (recovers ? [true] : [true, false]))
    }

    @Test func removingFallbackTapCancelsRecovery() async throws {
        let io = VoiceIO(delays: [], recoveryDelay: .zero)
        for remove in [io.cancelInput, io.deactivate, io.stop, { io.setInterrupted(true) }] {
            let socket = TestSocket()
            let link = AudioLink(connect: { socket })
            defer { io.stop(); link.stop() }
            var attempts: [Bool] = []
            io.activate()
            io.start(link: link, onFrame: { _ in }) { [weak io] processing in
                attempts.append(processing)
                if processing { throw APIError.badData }
                io?.expectInput(processing: false) { Issue.record("Reopened a removed tap") }
            }
            remove()
            try await Task.sleep(for: .milliseconds(10))
            #expect(attempts == [true, false])
        }
    }

    @Test func recoveredVoiceProcessingWithoutPCMDoesNotLoop() async throws {
        let io = VoiceIO(delays: [], recoveryDelay: .zero)
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        io.activate()
        io.start(link: link, onFrame: { _ in }) { [weak io] processing in
            attempts.append(processing)
            // VP starts but never produces a packet, even on the timed retry.
            io?.expectInput(processing: processing, timeout: .zero) { io?.cancelInput() }
            if !processing { io?.inputArrived() }
        }
        try await waitUntil { attempts.count >= 4 }
        try await Task.sleep(for: .milliseconds(10))
        #expect(attempts == [true, false, true, false])
        #expect(io.failure == nil)
        #expect(!socket.closed.withLock { $0 })
    }

    @Test func silentInputFallsBackOnceAndHonorsMute() async throws {
        let io = VoiceIO(delays: [])
        let socket = TestSocket()
        let link = AudioLink(connect: { socket })
        defer { io.stop(); link.stop() }
        var attempts: [Bool] = []
        var discarded = 0
        io.activate()
        io.start(link: link, onFrame: { _ in }) { [weak io] processing in
            attempts.append(processing)
            io?.expectInput(processing: processing, timeout: .zero) { discarded += 1 }
        }
        try await waitUntil { io.failure != nil }
        #expect(attempts == [true, false])
        #expect(discarded == 1)
        #expect(io.failure == "没收到麦克风的声音，请检查麦克风和耳机")
        io.inputArrived()
        #expect(io.failure == nil)
        // Removing the tap (mute, interruption or End) must cancel its timer.
        io.expectInput(processing: true, timeout: .zero) { Issue.record("muted input reopened") }
        io.cancelInput()
        io.expectInput(processing: false, timeout: .zero) { Issue.record("unexpected rebuild") }
        try await waitUntil { io.failure != nil }
        #expect(attempts == [true, false])
        #expect(!socket.closed.withLock { $0 })
    }
}
