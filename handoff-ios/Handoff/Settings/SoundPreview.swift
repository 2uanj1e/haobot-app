import AVFAudio
import CallKit
import HandoffKit
import Observation

/// Plays a ringtone bundled with the app, never during a call.
@MainActor @Observable final class SoundPreview: NSObject, @preconcurrency CXCallObserverDelegate {
    private let calls = CXCallObserver()
    private var systemCallActive = false
    private var player: AVAudioPlayer?

    override init() {
        super.init()
        calls.setDelegate(self, queue: .main)
        systemCallActive = calls.calls.contains { !$0.hasEnded }
    }

    func callObserver(_ callObserver: CXCallObserver, callChanged call: CXCall) {
        systemCallActive = callObserver.calls.contains { !$0.hasEnded }
        if systemCallActive { stop() }
    }

    func canPlay(_ model: AppModel) -> Bool {
        guard !systemCallActive, !model.requestingCall, model.voice?.link == nil else { return false }
        switch model.callCenter?.phase {
        case .idle, .ended: return true
        default: return false
        }
    }

    /// nil when the app has no such sound.
    static func file(_ sound: String) -> URL? {
        guard sound.wholeMatch(of: /[A-Za-z0-9_-]+/) != nil else { return nil }
        return Bundle.main.url(forResource: sound, withExtension: "caf")
    }

    func play(_ sound: String, model: AppModel) {
        stop()
        guard canPlay(model), let file = Self.file(sound),
              let player = try? AVAudioPlayer(contentsOf: file) else { return }
        player.numberOfLoops = 0
        // Also heard while the phone is set to silent.
        try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .default, options: [.mixWithOthers])
        if player.play() { self.player = player }
    }

    func stop() {
        // The ringer or voice engine may already own the shared session.
        player?.stop()
        player = nil
    }
}
