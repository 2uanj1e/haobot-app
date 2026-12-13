import Foundation
import Observation

// The gateway socket and the hardware graph have separate lifetimes.
// CallKit can activate before the link exists and deactivate it mid-call.
@MainActor @Observable public final class VoiceIO {
    public private(set) var failure: String?
    @ObservationIgnored private var active = false
    @ObservationIgnored private var open: ((Bool) throws -> Void)?
    @ObservationIgnored private var retry: Task<Void, Never>?
    @ObservationIgnored private var firstInput: Task<Void, Never>?
    private let delays: [Duration]

    public init(delays: [Duration] = [.milliseconds(200), .milliseconds(600), .seconds(1)]) {
        self.delays = delays
    }

    deinit {
        retry?.cancel()
        firstInput?.cancel()
    }

    // Each failed attempt must dispose of its partial graph before returning.
    public func start(link: AudioLink, onFrame: @escaping @Sendable (Data) -> Void,
                      open: @escaping (Bool) throws -> Void) {
        self.open = open
        link.start(onFrame: onFrame)
        if active { restart() }
    }

    public func activate() {
        guard !active else { return }
        active = true
        restart()
    }

    public func restart() { restart(processing: true) }

    private func restart(processing: Bool) {
        retry?.cancel()
        failure = nil
        guard active, open != nil, !attempt(processing: processing) else { return }
        retry = Task { [weak self, delays] in
            for delay in delays {
                do { try await Task.sleep(for: delay) } catch { return }
                guard !Task.isCancelled, let self, active, !attempt(processing: processing) else { return }
            }
            self?.failure = "手机声音没能打开，请检查麦克风和耳机"
        }
    }

    private func attempt(processing: Bool) -> Bool {
        guard let open else { return false }
        // Some routes cannot build a voice-processing I/O graph. Try a
        // fresh graph with ordinary I/O before waiting for the route to settle.
        do { try open(processing) }
        catch {
            guard processing else { return false }
            do { try open(false) }
            catch { return false }
        }
        return true
    }

    // Check for a packet, not speech. Silence still produces PCM. A tap
    // that never fires gets one fresh graph without voice processing.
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
    }

    public func cancelInput() {
        firstInput?.cancel()
        firstInput = nil
    }

    public func inputArrived() {
        cancelInput()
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
        open = nil
    }
}
