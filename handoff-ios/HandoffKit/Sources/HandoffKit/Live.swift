import Foundation
import Observation

@MainActor @Observable public final class Live {
    public enum Link: Equatable, Sendable { case connecting, online, offline(since: Date) }
    public private(set) var link: Link = .connecting
    /// The last attempt found a certificate that iOS doesn't accept.
    public private(set) var certificateRejected = false

    private let api: API
    private let patience: Duration
    @ObservationIgnored private var patienceTask: Task<Void, Never>?
    private let retry: [Duration]
    private let onChange: @MainActor (Topic?) async throws -> Void
    private let debounce: @MainActor () async throws -> Void
    private let paths: () -> AsyncStream<LivePath>
    @ObservationIgnored private var pathTask: Task<Void, Never>?
    @ObservationIgnored private var debounceTask: Task<Void, Never>?
    @ObservationIgnored private var streamTask: Task<Void, Never>?

    @ObservationIgnored private var refreshes: [UUID: Task<Void, Never>] = [:]
    @ObservationIgnored private var retryTask: Task<Void, Never>?
    @ObservationIgnored private var needsAnotherRefresh = false

    public convenience init(api: API, retry: [Duration] = [.seconds(1), .seconds(2), .seconds(5), .seconds(15)],
                            patience: Duration = .seconds(5), onChange: @escaping @MainActor (Topic?) async throws -> Void) {
        self.init(api: api, retry: retry, patience: patience, paths: LivePath.updates, onChange: onChange)
    }

    init(api: API, retry: [Duration] = [.seconds(1), .seconds(2), .seconds(5), .seconds(15)],
         patience: Duration = .seconds(5), paths: @escaping () -> AsyncStream<LivePath>,
         debounce: @escaping @MainActor () async throws -> Void = { try await Task.sleep(for: .milliseconds(500)) },
         onChange: @escaping @MainActor (Topic?) async throws -> Void) {
        self.patience = patience
        self.api = api
        self.retry = retry.isEmpty ? [.seconds(15)] : retry
        self.paths = paths
        self.debounce = debounce
        self.onChange = onChange
    }

    deinit {
        pathTask?.cancel()
        debounceTask?.cancel()
        streamTask?.cancel()
        patienceTask?.cancel()
        retryTask?.cancel()
        for refresh in refreshes.values { refresh.cancel() }
    }

    public func start() {
        guard pathTask == nil else { return }
        beginPatience()
        pathTask = Task { [weak self, paths] in
            guard !Task.isCancelled else { return }
            var previous: LivePath?
            for await path in paths() {
                guard !Task.isCancelled, let self else { return }
                guard path != previous else { continue }
                if previous == nil && path.isAvailable {
                    connect(afterPathChange: false)
                } else {
                    changePath(to: path)
                }
                previous = path
            }
        }
    }

    func waitForPaths() async { await pathTask?.value }

    private func changePath(to path: LivePath) {
        streamTask?.cancel()
        debounceTask?.cancel()
        cancelRefreshes()
        certificateRejected = false
        beginPatience()
        guard path.isAvailable else { return }
        debounceTask = Task { [weak self, debounce] in
            do { try await debounce() } catch { return }
            guard !Task.isCancelled else { return }
            self?.connect(afterPathChange: true)
        }
    }

    private func beginPatience() {
        if case .offline = link { return }
        if link == .online { link = .connecting }
        guard patienceTask == nil else { return }
        let since = Date()
        let deadline = ContinuousClock.now + patience
        patienceTask = Task { [weak self] in
            do { try await Task.sleep(until: deadline, clock: .continuous) } catch { return }
            guard !Task.isCancelled, let self else { return }
            link = .offline(since: since)
            patienceTask = nil
        }
    }

    private func connect(afterPathChange: Bool) {
        streamTask = Task { [weak self, api, retry] in
            var delay = 0
            var allowGrace = afterPathChange
            while !Task.isCancelled {
                do {
                    for try await event in api.events() {
                        guard !Task.isCancelled, let self else { return }
                        switch event {
                        case .connected:
                            patienceTask?.cancel()
                            patienceTask = nil
                            delay = 0
                            // The old transport can fail just before the path monitor reports the switch.
                            allowGrace = true
                            certificateRejected = false
                            link = .online
                            refresh(nil)
                        case .changed(let topic):
                            refresh(topic)
                        }
                    }
                } catch {
                    guard !Task.isCancelled, let self else { return }
                    cancelRefreshes()
                    certificateRejected = error as? APIError == .untrusted
                    if error as? APIError == .unpaired {
                        markOffline()
                        stop()
                        return
                    }
                    if allowGrace { beginPatience() } else { markOffline() }
                }
                do { try await Task.sleep(for: retry[delay]) } catch { return }
                delay = min(delay + 1, retry.count - 1)
            }
        }
    }

    private func markOffline() {
        patienceTask?.cancel()
        patienceTask = nil
        if case .offline = link { return }
        link = .offline(since: Date())
    }

    private func refresh(_ topic: Topic?) {
        let id = UUID()
        refreshes[id] = Task { [weak self, onChange] in
            defer { self?.refreshes[id] = nil }
            guard !Task.isCancelled else { return }
            do { try await onChange(topic) }
            catch is CancellationError { return }
            catch { if !Task.isCancelled { self?.retryRefresh() } }
        }
    }

    private func retryRefresh() {
        if retryTask != nil {
            needsAnotherRefresh = true
            return
        }
        retryTask = Task { [weak self, retry, onChange] in
            var delay = 0
            while !Task.isCancelled {
                do { try await Task.sleep(for: retry[delay]) } catch { return }
                self?.needsAnotherRefresh = false
                do {
                    try await onChange(nil)
                    guard !Task.isCancelled else { return }
                    if self?.needsAnotherRefresh != true { break }
                } catch is CancellationError {
                    break
                } catch {
                    // A failed full refresh takes the next delay in the same series.
                }
                delay = min(delay + 1, retry.count - 1)
            }
            if !Task.isCancelled { self?.retryTask = nil }
        }
    }

    private func cancelRefreshes() {
        for refresh in refreshes.values { refresh.cancel() }
        refreshes.removeAll()
        retryTask?.cancel()
        retryTask = nil
    }

    public func stop() {
        pathTask?.cancel()
        pathTask = nil
        debounceTask?.cancel()
        debounceTask = nil
        streamTask?.cancel()
        streamTask = nil
        cancelRefreshes()
        patienceTask?.cancel()
        patienceTask = nil
    }
}
