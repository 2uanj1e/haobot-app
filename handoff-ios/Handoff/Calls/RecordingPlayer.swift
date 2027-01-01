import AVFAudio
import HandoffKit
import SwiftUI

@MainActor @Observable final class RecordingPlayback: NSObject, AVAudioPlayerDelegate {
    enum Purpose { case play, export }

    private var player: AVAudioPlayer?
    private var download: Task<Void, Never>?
    private var sessionActive = false
    private var position: TimeInterval = 0
    private(set) var isPlaying = false
    /// What the recording is being downloaded for.
    private(set) var loading: Purpose?
    private(set) var errorText: String?

    var duration: TimeInterval? { player?.duration }
    var elapsed: TimeInterval { isPlaying ? player?.currentTime ?? position : position }

    func toggle(id: Int, api: API, model: AppModel) {
        if isPlaying { pause(); return }
        load(for: .play, id: id, api: api, model: model) { self.play($0) }
    }

    /// Stops playing and hands over the recording's file, downloaded first if it was not played yet.
    /// `receive` says whether it took the file.
    func export(id: Int, api: API, model: AppModel, to receive: @escaping @MainActor (Data) -> Bool) {
        guard download == nil else { return }
        pause()
        load(for: .export, id: id, api: api, model: model) { player in
            if player.data.map(receive) != true { self.errorText = Self.failure(.export) }
        }
    }

    private func load(for purpose: Purpose, id: Int, api: API, model: AppModel,
                      then: @escaping @MainActor (AVAudioPlayer) -> Void) {
        guard download == nil else { return }
        errorText = nil
        if let player { then(player); return }
        loading = purpose
        // An export goes on if the user leaves the app for a moment.
        let awake = purpose == .export ? BackgroundTime(name: "export") : nil
        download = Task {
            defer { awake?.end() }
            do {
                let data = try await api.data("/api/calls/\(id)/recording")
                try Task.checkCancellation()
                let player = try AVAudioPlayer(data: data)
                self.player = player
                player.delegate = self
                then(player)
            } catch {
                guard !Task.isCancelled else { return }
                errorText = message(for: error, purpose: purpose, link: model.live?.link ?? model.link)
            }
            download = nil
            loading = nil
        }
    }

    private func message(for error: any Error, purpose: Purpose, link: Live.Link) -> String? {
        guard let error = error as? APIError else { return Self.failure(purpose) }
        if case .offline = link { return purpose == .play ? "连上家里才能听" : "连上家里才能导出" }
        // A download that broke off says unreachable as well, while the link is up.
        return error == .unreachable ? Self.failure(purpose) : operationErrorText(error)
    }

    private static func failure(_ purpose: Purpose) -> String {
        purpose == .play ? "录音播放失败，请再试一次" : "录音没导出来，请再试一次"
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

    /// An export makes no sound, so its download goes on.
    func pause() {
        if loading == .play { cancelDownload() }
        position = elapsed
        player?.stop()
        isPlaying = false
        if sessionActive {
            try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
            sessionActive = false
        }
    }

    private func cancelDownload() {
        download?.cancel()
        download = nil
        loading = nil
    }

    func close() {
        cancelDownload()
        pause()
        player = nil
        position = 0
        errorText = nil
    }

    private func playbackFailed() {
        pause()
        errorText = Self.failure(.play)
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

private extension VerticalAlignment {
    private enum Track: AlignmentID {
        static func defaultValue(in context: ViewDimensions) -> CGFloat { context[VerticalAlignment.center] }
    }
    /// The line of the slider. The times hang below it, so it is not the middle of the row.
    static let track = VerticalAlignment(Track.self)
}

struct RecordingPlayer: View {
    @Environment(AppModel.self) private var model
    @Environment(\.dynamicTypeSize) private var typeSize
    /// Read ahead of playing; the recording itself is downloaded on the first play.
    @State private var length: TimeInterval?
    let playback: RecordingPlayback
    let api: API
    let call: CallRecord
    let export: @MainActor (Data) -> Bool

    private var needsConnection: Bool { model.isOffline && playback.duration == nil }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if typeSize.isAccessibilitySize {
                HStack {
                    playButton
                    Spacer()
                    exportButton
                }
                timeline
            } else {
                HStack(alignment: .track, spacing: 0) {
                    playButton
                    timeline
                    exportButton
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

    private var playButton: some View {
        let loading = playback.loading == .play
        return Button {
            playback.toggle(id: call.id, api: api, model: model)
        } label: {
            icon(playback.isPlaying ? "pause.fill" : "play.fill", loading: loading, edge: .leading)
        }
        .buttonStyle(.borderless)
        .disabled(playback.loading != nil || needsConnection)
        .accessibilityLabel(loading ? "正在加载录音" : (playback.isPlaying ? "暂停录音" : "播放录音"))
    }

    private var exportButton: some View {
        let loading = playback.loading == .export
        return Button {
            playback.export(id: call.id, api: api, model: model, to: export)
        } label: {
            icon("square.and.arrow.up", loading: loading, edge: .trailing)
        }
        .buttonStyle(.borderless)
        .disabled(playback.loading != nil || needsConnection)
        .accessibilityLabel(loading ? "正在导出录音" : "导出录音")
    }

    /// At the edge of the row, in line with the text above and below. The rest of the frame is for the finger.
    private func icon(_ name: String, loading: Bool, edge: Alignment) -> some View {
        Group {
            if loading { ProgressView() } else { Image(systemName: name).font(.title3) }
        }
        .frame(minWidth: 44, minHeight: 44, alignment: edge)
        .contentShape(Rectangle())
    }

    private var timeline: some View {
        let total = playback.duration ?? length
        let layout = typeSize.isAccessibilitySize
            ? AnyLayout(VStackLayout(alignment: .leading, spacing: 4))
            : AnyLayout(HStackLayout(spacing: 8))
        return TimelineView(.animation(minimumInterval: 0.25, paused: !playback.isPlaying)) { _ in
            let elapsed = playback.elapsed
            VStack(spacing: 2) {
                Slider(value: Binding(get: { playback.elapsed }, set: playback.seek), in: 0...max(total ?? 1, 1))
                    .disabled(playback.duration == nil)
                    .alignmentGuide(.track) { $0[VerticalAlignment.center] }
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

    private func clockText(_ time: TimeInterval) -> String {
        let seconds = Int(time)
        return String(format: "%d:%02d", seconds / 60, seconds % 60)
    }
}
