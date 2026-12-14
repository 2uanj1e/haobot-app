import Foundation
import Observation

// The gateway socket and the hardware graph have separate lifetimes.
// CallKit can activate before the link exists and deactivate it mid-call.
@MainActor @Observable public final class VoiceIO {
    public private(set) var failure: String?
    @ObservationIgnored private var active = false
    @ObservationIgnored public private(set) var interrupted = false
    @ObservationIgnored private var open: ((Bool) throws -> Void)?
    @ObservationIgnored private var retry: Task<Void, Never>?
    @ObservationIgnored private var firstInput: Task<Void, Never>?
    @ObservationIgnored private var recovery: Task<Void, Never>?
    @ObservationIgnored private var triedRecovery = false
    @ObservationIgnored private var processing = true
    private let delays: [Duration]
    private let recoveryDelay: Duration

    public init(delays: [Duration] = [.milliseconds(200), .milliseconds(600), .seconds(1)],
                recoveryDelay: Duration = .seconds(3)) {
        self.delays = delays
        self.recoveryDelay = recoveryDelay
    }

    deinit {
        retry?.cancel()
        firstInput?.cancel()
        recovery?.cancel()
    }

    // Each failed attempt must remove its partial graph, retaining the engine.
    public func start(link: AudioLink, onFrame: @escaping @Sendable (Data) -> Void,
                      open: @escaping (Bool) throws -> Void) {
        self.open = open
        triedRecovery = false
        link.start(onFrame: onFrame)
        if active { restart() }
    }

    public func activate() {
        // CallKit may reactivate before the interruption-ended notification.
        guard !active || interrupted else { return }
        active = true
        interrupted = false
        restart()
    }

    public func setInterrupted(_ value: Bool) {
        guard interrupted != value else { return }
        interrupted = value
        if value {
            retry?.cancel()
            cancelInput()
        } else {
            restart()
        }
    }

    public func restart() { restart(processing: true) }

    // Switching to ordinary I/O can itself cause another configuration change.
    // Preserve that mode until the timed recovery or an explicit restart.
    public func configurationChanged() { restart(processing: processing) }

    private func restart(processing: Bool) {
        retry?.cancel()
        cancelInput()
        failure = nil
        guard active, !interrupted, open != nil else { return }
        if attempt(processing: processing) { return }
        // Let a transient zero-rate route settle before giving up voice processing.
        if delays.isEmpty && processing && attempt(processing: false) { return }
        retry = Task { [weak self, delays] in
            for delay in delays {
                do { try await Task.sleep(for: delay) } catch { return }
                guard !Task.isCancelled, let self, active else { return }
                if attempt(processing: processing) || (processing && attempt(processing: false)) { return }
            }
            guard !Task.isCancelled, let self, active else { return }
            failure = "手机声音没能打开，请检查麦克风和耳机"
        }
    }

    private func attempt(processing: Bool) -> Bool {
        guard let open else { return false }
        do { try open(processing) }
        catch { return false }
        self.processing = processing
        return true
    }

    // Check for a packet, not speech. Silence still produces PCM. A tap
    // that never fires gets one attempt without voice processing.
    public func expectInput(processing: Bool, timeout: Duration = .seconds(2),
                            discardGraph: @escaping @MainActor () -> Void) {
        cancelInput()
        firstInput = Task { [weak self] in
            do { try await Task.sleep(for: timeout) } catch { return }
            guard let self, active, !Task.isCancelled else { return }
            if processing {
                discardGraph()
                restart(processing: false)
            } else {
                failure = "没收到麦克风的声音，请检查麦克风和耳机"
            }
        }

        // Only a live, unmuted fallback tap can schedule a recovery. Spend the
        // budget before opening VP: even a VP tap that never fires can't loop.
        guard !processing, !triedRecovery else { return }
        recovery = Task { [weak self, recoveryDelay] in
            do { try await Task.sleep(for: recoveryDelay) } catch { return }
            guard let self, active, !Task.isCancelled else { return }
            recovery = nil
            triedRecovery = true
            discardGraph()
            failure = nil
            if !attempt(processing: true) { restart(processing: false) }
        }
    }

    public func cancelInput() {
        firstInput?.cancel()
        firstInput = nil
        recovery?.cancel()
        recovery = nil
    }

    public func inputArrived() {
        firstInput?.cancel()
        firstInput = nil
        failure = nil
    }

    public func deactivate() {
        active = false
        cancelInput()
        retry?.cancel()
        failure = nil
    }

    public func stop() {
        deactivate()
        interrupted = false
        open = nil
    }
}
