import AVFAudio
import CallKit
import HandoffKit
import Observation

@MainActor @Observable final class BarkSoundPreview: NSObject, @preconcurrency CXCallObserverDelegate {
    private let calls = CXCallObserver()
    private var systemCallActive = false
    private var player: AVAudioPlayer?
    private var download: Task<Void, Never>?
    private(set) var loading: String?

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

    func play(_ sound: String, store: SettingsStore, model: AppModel) {
        stop()
        guard canPlay(model), let bark = store.bark else { return }
        loading = sound
        download = Task {
            defer {
                if !Task.isCancelled {
                    loading = nil
                    download = nil
                }
            }
            do {
                let data = try await bark.soundData(sound)
                guard !Task.isCancelled, canPlay(model), store.bark?.sounds.contains(sound) == true else { return }
                guard let player = try? AVAudioPlayer(data: data) else {
                    // A truncated CAF can still have a valid header.
                    bark.discardCachedSound(sound)
                    throw URLError(.cannotDecodeContentData)
                }
                player.numberOfLoops = 0
                // Also heard while the phone is set to silent.
                try AVAudioSession.sharedInstance().setCategory(.playback, mode: .default, options: [.mixWithOthers])
                if player.play() { self.player = player }
                else { model.showToast("铃声下载失败") }
            } catch {
                if !Task.isCancelled { model.showToast("铃声下载失败") }
            }
        }
    }

    func stop() {
        download?.cancel()
        download = nil
        loading = nil
        // The ringer or voice engine may already own the shared session.
        player?.stop()
        player = nil
    }
}
