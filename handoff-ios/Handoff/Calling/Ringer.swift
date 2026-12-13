import AudioToolbox
import AVFAudio

@MainActor final class Ringer {
    private var player: AVAudioPlayer?
    private var vibration: Task<Void, Never>?

    func start(vibrateOnly: Bool) {
        guard vibration == nil, !VoiceEngine.simulatedIO else { return }
        if !vibrateOnly, let url = Bundle.main.url(forResource: "ring", withExtension: "caf") {
            let session = AVAudioSession.sharedInstance()
            do {
                let sound = try AVAudioPlayer(contentsOf: url)
                try session.setCategory(.soloAmbient)
                try session.setActive(true)
                sound.numberOfLoops = -1
                sound.play()
                player = sound
            } catch {
                // Vibration still works if another app has the audio session.
            }
        }
        vibration = Task {
            while !Task.isCancelled {
                AudioServicesPlaySystemSound(kSystemSoundID_Vibrate)
                do { try await Task.sleep(for: .seconds(5)) } catch { return }
            }
        }
    }

    func stop() {
        vibration?.cancel()
        vibration = nil
        guard let player else { return }
        player.stop()
        self.player = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }
}
