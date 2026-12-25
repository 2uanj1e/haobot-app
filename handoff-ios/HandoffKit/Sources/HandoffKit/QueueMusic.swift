import AVFAudio
import Foundation
import SoundAnalysis
import Synchronization

/// A local-only classifier. Its sole output is a suggestion, never a call
/// action or a candidate digit. Feed it only while viewing the active leg.
enum QueueMusic {
    private final class Observer: NSObject, SNResultsObserving, Sendable {
        let found: @Sendable () -> Void
        private let evidence = Mutex(HoldMusicEvidence())
        init(found: @escaping @Sendable () -> Void) { self.found = found }
        func request(_ request: any SNRequest, didProduce result: any SNResult) {
            guard let result = result as? SNClassificationResult else { return }
            func certainty(_ label: String) -> Double {
                result.classifications.first { $0.identifier == label }?.confidence ?? 0
            }
            let music = certainty("music")
            let voice = max(certainty("speech"), certainty("whispering"))
            let ring = max(certainty("telephone_bell_ringing"), certainty("ringtone"))
            let end = result.timeRange.end.seconds
            if evidence.withLock({ $0.observe(music: music, speech: voice, ring: ring, end: end) }) {
                found()
            }
        }
    }

    static func analyze(_ packets: AsyncStream<Data>, found: @escaping @Sendable () -> Void) async {
        #if DEBUG && targetEnvironment(simulator)
        if ProcessInfo.processInfo.environment["HANDOFF_CALL_WALK"] == "1" &&
            ProcessInfo.processInfo.environment["HANDOFF_WALK_LIVE_MUSIC"] != "1" {
            guard ProcessInfo.processInfo.environment["HANDOFF_WALK_MUSIC"] == "1" else { return }
            // UI walk injects classification confidences, not a song.
            var evidence = HoldMusicEvidence()
            for index in 0...6 {
                do { try await Task.sleep(for: .seconds(1.5)) } catch { return }
                if evidence.observe(music: 0.95, speech: 0.02, ring: 0, end: 3 + 1.5 * Double(index)) { found() }
            }
            return
        }
        #endif
        guard !Task.isCancelled,
              let format = AVAudioFormat(standardFormatWithSampleRate: 16_000, channels: 1) else { return }
        let analyzer = SNAudioStreamAnalyzer(format: format)
        let observer = Observer(found: found)
        var available = false
        if let request = try? SNClassifySoundRequest(classifierIdentifier: .version1),
           request.knownClassifications.contains("music") {
            do { try analyzer.add(request, withObserver: observer); available = true } catch {}
        }
        var evidence = QueueTonePattern()
        defer {
            analyzer.removeAllRequests()
            withExtendedLifetime(observer) {}
        }
        let decoder = FrameDecoder(output: format.sampleRate)
        var position: AVAudioFramePosition = 0
        // The analyzer reblocks the stream into its native windows.
        for await packet in packets {
            guard !Task.isCancelled else { return }
            let samples = decoder.samples(packet)
            if evidence.add(samples) { found() }
            guard available, !samples.isEmpty,
                  let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(samples.count)),
                  let row = buffer.floatChannelData?[0] else { continue }
            samples.withUnsafeBufferPointer { row.update(from: $0.baseAddress!, count: $0.count) }
            buffer.frameLength = AVAudioFrameCount(samples.count)
            analyzer.analyze(buffer, atAudioFramePosition: position)
            position += AVAudioFramePosition(samples.count)
        }
    }
}
