import Foundation
import Testing
@testable import HandoffKit

private let wifi = LivePath(isAvailable: true, usedInterfaces: [.wifi], availableInterfaces: ["en0"], isExpensive: false)
private let cellular = LivePath(isAvailable: true, usedInterfaces: [.cellular], availableInterfaces: ["pdp_ip0"], isExpensive: true)
private let unavailable = LivePath(isAvailable: false, usedInterfaces: [], availableInterfaces: [], isExpensive: false)

func stableWiFi() -> AsyncStream<LivePath> {
    AsyncStream { $0.yield(wifi) }
}

@MainActor @Test(arguments: [
    LivePath(isAvailable: true, usedInterfaces: [.cellular], availableInterfaces: ["en0"], isExpensive: false),
    LivePath(isAvailable: true, usedInterfaces: [.wifi], availableInterfaces: ["en0", "pdp_ip0"], isExpensive: false),
    LivePath(isAvailable: true, usedInterfaces: [.wifi], availableInterfaces: ["en0"], isExpensive: true)
])
func changedPathReplacesStream(path: LivePath) async throws {
    let server = StubServer()
    defer { server.close() }
    let old = server.exchange()
    let new = server.exchange()
    defer { old.finish(); new.finish() }
    let (paths, network) = AsyncStream<LivePath>.makeStream()
    network.yield(wifi)
    var refreshes: [Topic?] = []
    let live = Live(api: server.api, paths: { paths }) { refreshes.append($0) }
    live.start()
    defer { live.stop() }
    old.yield(.headers(200))
    try await waitUntil { refreshes == [nil] }

    network.yield(path)
    try await waitUntil { server.requests.count == 2 && server.stops == 1 }
    new.yield(.headers(200))
    try await waitUntil { refreshes == [nil, nil] }
}

@MainActor @Test func pathChangeBurstReconnectsOnce() async throws {
    let server = StubServer()
    defer { server.close() }
    let old = server.exchange()
    let new = server.exchange()
    defer { old.finish(); new.finish() }
    let (paths, network) = AsyncStream<LivePath>.makeStream()
    network.yield(wifi)
    var ticks: [CheckedContinuation<Void, Never>] = []
    let live = Live(api: server.api, paths: { paths }, debounce: {
        await withCheckedContinuation { ticks.append($0) }
    }) { _ in }
    live.start()
    defer {
        live.stop()
        for tick in ticks { tick.resume() }
    }
    old.yield(.headers(200))
    try await waitUntil { live.link == .online }
    for (i, path) in [cellular, wifi, cellular].enumerated() {
        network.yield(path)
        try await waitUntil { ticks.count == i + 1 }
        #expect(server.requests.count == 1)
    }
    // Release the cancelled timers as well as the last outstanding one.
    for tick in ticks { tick.resume() }
    ticks = []
    try await waitUntil { server.requests.count >= 2 && server.stops == 1 }
    network.yield(cellular)
    network.finish()
    await live.waitForPaths()
    #expect(ticks.isEmpty)
    #expect(server.requests.count == 2)
    #expect(server.stops == 1)
}

@MainActor @Test(arguments: [false, true])
func retrySeriesRestartsAfterPathChangeOrForeground(foreground: Bool) async throws {
    let server = StubServer()
    defer { server.close() }
    let (paths, network) = AsyncStream<LivePath>.makeStream()
    network.yield(wifi)
    let live = Live(api: server.api, retry: [.zero, .seconds(300)],
                    paths: { foreground ? stableWiFi() : paths }) { _ in }
    server.fail(.cannotConnectToHost)
    server.fail(.cannotConnectToHost)
    live.start()
    defer { live.stop() }
    try await waitUntil { server.requests.count == 2 }
    try await Task.sleep(for: .milliseconds(100))
    #expect(server.requests.count == 2)

    // Fail the first request after the restart, before headers can reset its backoff.
    server.fail(.cannotConnectToHost)
    let recovery = server.exchange()
    defer { recovery.finish() }
    if foreground {
        live.stop()
        live.start()
    } else {
        network.yield(cellular)
    }
    try await waitUntil { server.requests.count == 4 }
    recovery.yield(.headers(200))
    try await waitUntil { live.link == .online }
}

@MainActor @Test(arguments: [false, true]) func unavailablePathWaitsForRecovery(startOnline: Bool) async throws {
    let server = StubServer()
    defer { server.close() }
    let (paths, network) = AsyncStream<LivePath>.makeStream()
    network.yield(startOnline ? wifi : unavailable)
    let live = Live(api: server.api, retry: [.milliseconds(10)], patience: .milliseconds(200),
                    paths: { paths }) { _ in }
    let old = startOnline ? server.exchange() : nil
    let recovery = server.exchange()
    defer { old?.finish(); recovery.finish() }
    live.start()
    defer { live.stop() }
    if let old {
        old.yield(.headers(200))
        try await waitUntil { live.link == .online }
        network.yield(unavailable)
        try await waitUntil { server.stops == 1 }
    }
    network.yield(unavailable)
    try await Task.sleep(for: .milliseconds(650))
    let initialCount = startOnline ? 1 : 0
    #expect(server.requests.count == initialCount)
    guard case .offline = live.link else {
        Issue.record("Expected offline once patience elapsed")
        return
    }

    network.yield(cellular)
    try await waitUntil { server.requests.count == initialCount + 1 }
    recovery.yield(.headers(200))
    try await waitUntil { live.link == .online }
}

@MainActor @Test(arguments: [false, true]) func quickHandoffKeepsOfflineHidden(oldStreamFailsFirst: Bool) async throws {
    let server = StubServer()
    defer { server.close() }
    let (paths, network) = AsyncStream<LivePath>.makeStream()
    network.yield(wifi)
    let old = server.exchange()
    defer { old.finish() }
    let live = Live(api: server.api, retry: [.milliseconds(20)], paths: { paths }) { _ in }
    live.start()
    defer { live.stop() }
    old.yield(.headers(200))
    try await waitUntil { live.link == .online }

    let started = ContinuousClock.now
    let pending = oldStreamFailsFirst ? server.exchange() : nil
    defer { pending?.finish() }
    if oldStreamFailsFirst {
        old.yield(.failure(.networkConnectionLost))
        try await waitUntil { server.requests.count == 2 }
        #expect(live.link == .online || live.link == .connecting)
    }
    server.fail(.cannotConnectToHost)
    let recovery = server.exchange()
    defer { recovery.finish() }
    network.yield(cellular)
    try await waitUntil { server.requests.count == (oldStreamFailsFirst ? 4 : 3) }

    // Leave the replacement waiting for headers through most of the default five-second grace.
    while ContinuousClock.now < started + .seconds(4) {
        try #require(live.link == .online || live.link == .connecting)
        try await Task.sleep(for: .milliseconds(50))
    }
    recovery.yield(.headers(200))
    try await waitUntil { live.link == .online }
    try await Task.sleep(until: started + .milliseconds(5600), clock: .continuous)
    #expect(live.link == .online)
}
