import AVFAudio
import HandoffKit
import SwiftUI

@MainActor @Observable final class RecordingPlayback: NSObject, AVAudioPlayerDelegate {
    private var player: AVAudioPlayer?
    private var download: Task<Void, Never>?
    private var sessionActive = false
    private var position: TimeInterval = 0
    private(set) var isPlaying = false
    private(set) var errorText: String?

    var isLoading: Bool { download != nil }
    var duration: TimeInterval? { player?.duration }
    var elapsed: TimeInterval { isPlaying ? player?.currentTime ?? position : position }

    func toggle(id: Int, api: API, model: AppModel) {
        if isPlaying { pause(); return }
        guard download == nil else { return }
        errorText = nil
        if let player { play(player); return }
        download = Task {
            do {
                let data = try await api.data("/api/calls/\(id)/recording")
                try Task.checkCancellation()
                let player = try AVAudioPlayer(data: data)
                self.player = player
                player.delegate = self
                play(player)
            } catch {
                guard !Task.isCancelled else { return }
                errorText = message(for: error, link: model.live?.link ?? model.link)
            }
            download = nil
        }
    }

    private func message(for error: any Error, link: Live.Link) -> String? {
        guard let error = error as? APIError else { return "录音播放失败，请再试一次" }
        if case .offline = link { return "连上家里才能听" }
        if error == .unreachable { return "连上家里才能听" }
        return operationErrorText(error)
    }

    private func play(_ player: AVAudioPlayer) {
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playback)
            try session.setActive(true)
            sessionActive = true
            player.currentTime = position < player.duration ? position : 0
            isPlaying = player.play()
            if !isPlaying { playbackFailed() }
        } catch {
            playbackFailed()
        }
    }

    func seek(_ time: TimeInterval) {
        guard let player else { return }
        position = min(max(time, 0), player.duration)
        player.currentTime = position
    }

    func pause() {
        download?.cancel()
        download = nil
        position = elapsed
        player?.stop()
        isPlaying = false
        if sessionActive {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            sessionActive = false
        }
    }

    func close() {
        pause()
        player = nil
        position = 0
        errorText = nil
    }

    private func playbackFailed() {
        pause()
        errorText = "录音播放失败，请再试一次"
    }

    nonisolated func audioPlayerDidFinishPlaying(_ player: AVAudioPlayer, successfully flag: Bool) {
        let id = ObjectIdentifier(player)
        Task { @MainActor in
            guard let current = self.player, ObjectIdentifier(current) == id, isPlaying, !current.isPlaying else { return }
            if flag {
                pause()
                position = current.duration
            } else {
                playbackFailed()
            }
        }
    }

    nonisolated func audioPlayerDecodeErrorDidOccur(_ player: AVAudioPlayer, error: (any Error)?) {
        let id = ObjectIdentifier(player)
        Task { @MainActor in
            guard let current = self.player, ObjectIdentifier(current) == id else { return }
            playbackFailed()
            self.player = nil
        }
    }
}

struct RecordingPlayer: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Read ahead of playing; the recording itself is downloaded on the first play.
    @State private var length: TimeInterval?
    let playback: RecordingPlayback
    let api: API
    let call: CallRecord

    var body: some View {
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4))
            : AnyLayout(HStackLayout(spacing: 8))
        let needsConnection = model.isOffline && playback.duration == nil
        let total = playback.duration ?? length
        VStack(alignment: .leading, spacing: 4) {
            layout {
                Button {
                    playback.toggle(id: call.id, api: api, model: model)
                } label: {
                    Group {
                        if playback.isLoading { ProgressView() }
                        else { Image(systemName: playback.isPlaying ? "pause.fill" : "play.fill").font(.title3) }
                    }
                    .frame(minWidth: 44, minHeight: 44)
                }
                .buttonStyle(.borderless)
                .disabled(playback.isLoading || needsConnection)
                .accessibilityLabel(playback.isLoading ? "正在加载录音" : (playback.isPlaying ? "暂停录音" : "播放录音"))
                TimelineView(.animation(minimumInterval: 0.25, paused: !playback.isPlaying)) { _ in
                    let elapsed = playback.elapsed
                    VStack(spacing: 2) {
                        Slider(value: Binding(get: { playback.elapsed }, set: playback.seek), in: 0...max(total ?? 1, 1))
                            .disabled(playback.duration == nil)
                            .accessibilityLabel("播放进度")
                            .accessibilityValue(total.map { "\(durationText(Int(elapsed)))，共 \(durationText(Int($0)))" } ?? "尚未载入录音")
                        layout {
                            Text(verbatim: clockText(elapsed))
                                .frame(maxWidth: .infinity, alignment: .leading)
                            Text(verbatim: total.map(clockText) ?? "–:––")
                        }
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(.secondary)
                        .accessibilityHidden(true)
                    }
                }
            }
            if let error = needsConnection ? "连上家里才能听" : playback.errorText {
                Text(verbatim: error)
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }
        // By link, not isOffline: a drop too short to count as offline can fail this too.
        .task(id: model.link) {
            guard !model.isOffline, length == nil else { return }
            length = try? await api.recordingLength(call: call.id)
        }
    }

    private func clockText(_ time: TimeInterval) -> String {
        let seconds = Int(time)
        return String(format: "%d:%02d", seconds / 60, seconds % 60)
    }
}
