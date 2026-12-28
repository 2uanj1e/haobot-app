import AVFAudio
import Foundation
import HandoffKit
import Speech
import Synchronization

/// Local suggestions only. The only audio source is the current call's
/// downlink. There is no microphone tap, recording, or network fallback.
@available(iOS 26.0, *)
nonisolated enum QueueSpeech {
    enum Status: Sendable, Equatable {
        case unsupported, downloadable, downloading, installed
    }

    /// One-way progress. Never expose the transcript or raw system errors.
    enum RunStatus: Sendable, Equatable {
        case unavailable, needsDownload, downloading, listening, heardSpeech, failed
    }

    private enum Failure: Error { case unsupported, notInstalled, incompatibleAudio }

    private static func module(for locale: Locale) async -> SpeechTranscriber? {
        guard SpeechTranscriber.isAvailable,
              let supported = await SpeechTranscriber.supportedLocale(equivalentTo: locale) else { return nil }
        return SpeechTranscriber(locale: supported, preset: .progressiveTranscription)
    }

    static func status(locale: Locale) async -> Status {
        guard let module = await module(for: locale) else { return .unsupported }
        switch await AssetInventory.status(forModules: [module]) {
        case .installed: return .installed
        case .supported: return .downloadable
        case .downloading: return .downloading
        default: return .unsupported
        }
    }

    /// Only called from the explicit language download action in Settings.
    static func install(locale: Locale) async throws {
        guard let module = await module(for: locale) else { throw Failure.unsupported }
        try Task.checkCancellation()
        if let request = try await AssetInventory.assetInstallationRequest(supporting: [module]) {
            try Task.checkCancellation()
            try await request.downloadAndInstall()
        }
        guard await AssetInventory.status(forModules: [module]) == .installed else { throw Failure.notInstalled }
    }

    static func run(locale: Locale, packets: AsyncStream<Data>, finalOnly: Bool = false,
                    onStatus: @escaping @Sendable (RunStatus) async -> Void = { _ in },
                    onFinal: @escaping @Sendable (String?) async -> Void = { _ in },
                    onText: @escaping @Sendable (String) async -> Void) async throws {
        try Task.checkCancellation()
        guard let module = await module(for: locale) else {
            try Task.checkCancellation()
            await onStatus(.unavailable)
            throw Failure.unsupported
        }
        let assets = await AssetInventory.status(forModules: [module])
        try Task.checkCancellation()
        switch assets {
        case .installed: break
        case .supported:
            await onStatus(.needsDownload)
            throw Failure.notInstalled
        case .downloading:
            await onStatus(.downloading)
            throw Failure.notInstalled
        default:
            await onStatus(.unavailable)
            throw Failure.unsupported
        }
        do {
            try await analyze(module, packets: packets, finalOnly: finalOnly, onStatus: onStatus, onFinal: onFinal, onText: onText)
        } catch {
            if !Task.isCancelled { await onStatus(.failed) }
            throw error
        }
    }

    private static func analyze(_ module: SpeechTranscriber, packets: AsyncStream<Data>, finalOnly: Bool,
                                onStatus: @escaping @Sendable (RunStatus) async -> Void,
                                onFinal: @escaping @Sendable (String?) async -> Void,
                                onText: @escaping @Sendable (String) async -> Void) async throws {
        let priority: TaskPriority = finalOnly ? .userInitiated : .utility
        let analyzer = SpeechAnalyzer(modules: [module], options: .init(priority: priority, modelRetention: .whileInUse))
        try await withThrowingTaskGroup(of: Void.self) { group in
            // Request final results independently of the input and result loops.
            // Never wait on the analyzer from its own audio input iterator.
            let pauses = AsyncStream<Void>.makeStream(bufferingPolicy: .bufferingNewest(1))
            defer { pauses.continuation.finish() }
            if finalOnly {
                group.addTask {
                    for await _ in pauses.stream {
                        try Task.checkCancellation()
                        // A hint is optional. If ignored, normal final results
                        // are still valid. Never substitute an interim result.
                        try? await analyzer.finalize(through: nil)
                    }
                }
            }
            group.addTask {
                let results = module.results
                var phrase = StablePhrase()
                var heardSpeech = false
                let started = ContinuousClock.now
                for try await result in results {
                    try Task.checkCancellation()
                    if !heardSpeech && !result.text.characters.isEmpty {
                        heardSpeech = true
                        await onStatus(.heardSpeech)
                    }
                    // Partial results can be revised or followed by menu options.
                    // Never use a prefix for an action that could hang up.
                    if !result.text.characters.isEmpty {
                        await onFinal(result.isFinal ? String(result.text.characters) : nil)
                    }
                    if finalOnly && !result.isFinal && started.duration(to: .now) < VoicemailCheck.window { continue }
                    if let text = phrase.update(result) { await onText(text) }
                }
            }
            group.addTask {
                // AnalyzerInput can trap on Float32. Negotiate a supported
                // mono Int16 format and prefer the gateway's wideband rate.
                let formats = await module.availableCompatibleAudioFormats.filter {
                    $0.channelCount == 1 && $0.commonFormat == .pcmFormatInt16 &&
                    $0.sampleRate.isFinite && $0.sampleRate > 0
                }
                guard let format = formats.first(where: { $0.sampleRate == PCM.Rate.wide.hertz }) ?? formats.first
                else { throw Failure.incompatibleAudio }
                try Task.checkCancellation()
                let decoder = FrameDecoder(output: format.sampleRate)
                // Pull directly from the caller's bounded stream. No queue of
                // historical audio accumulates when the analyzer falls behind.
                let progress = Mutex(OpeningPause())
                let inputs = packets.compactMap { packet -> AnalyzerInput? in
                    guard !Task.isCancelled else { return nil }
                    let samples = decoder.samples(packet)
                    guard !samples.isEmpty else { return nil }
                    let input = try Self.input(samples, format: format)
                    let (first, flush) = progress.withLock { state in
                        let first = !state.listening
                        state.listening = true
                        return (first, finalOnly && state.detect(in: samples))
                    }
                    if first { await onStatus(.listening) }
                    if flush { pauses.continuation.yield(()) }
                    return input
                }
                _ = try await analyzer.analyzeSequence(inputs)
            }
            // A closed stream, cancellation, or failure of either side ends
            // both tasks. Discard unfinished phrases instead of flushing them
            // after the user has switched calls or taken control.
            let first = await group.nextResult()
            group.cancelAll()
            await analyzer.cancelAndFinishNow()
            try first?.get()
        }
    }

    /// Only a latency cue, never evidence of voicemail. Every downlink
    /// frame still goes to the recognizer, including silence and music.
    /// Restrict to the opening window and at most one flush per pause.
    private struct OpeningPause {
        var listening = false
        private var remaining = Int(VoicemailCheck.window / .milliseconds(20)) // a frame each
        private var voiced = 0
        private var quiet = 0

        mutating func detect(in samples: [Float]) -> Bool {
            guard remaining > 0 else { return false }
            remaining -= 1
            let power = samples.reduce(Float.zero) { $0 + $1 * $1 } / Float(samples.count)
            if power >= 0.000064 { // RMS >= 0.008
                voiced += 1
                quiet = 0
            } else if power <= 0.000009 { // RMS <= 0.003
                quiet += 1
                if quiet == 26 { // 520 ms without speech-level audio
                    defer { voiced = 0 }
                    return voiced >= 12
                }
            } else {
                quiet = 0
            }
            return false
        }
    }

    private static func input(_ samples: [Float], format: AVAudioFormat) throws -> AnalyzerInput {
        let count = AVAudioFrameCount(samples.count)
        guard let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: count) else {
            throw Failure.incompatibleAudio
        }
        buffer.frameLength = count
        guard let dest = buffer.int16ChannelData?[0] else { throw Failure.incompatibleAudio }
        PCM.int16(samples).copyBytes(to: UnsafeMutableRawBufferPointer(start: dest, count: samples.count * 2))
        return AnalyzerInput(buffer: buffer)
    }

    /// Each result revises a phrase. Forward a stable prefix at most once
    /// before the final version, so long IVR announcements can trigger early.
    private struct StablePhrase {
        var start: CMTime?
        var previous = ""
        var sent = ""

        mutating func update(_ result: SpeechTranscriber.Result) -> String? {
            if start != result.range.start {
                self = StablePhrase(start: result.range.start)
            }
            let text = String(result.text.characters).trimmingCharacters(in: .whitespacesAndNewlines)
            if result.isFinal {
                defer { self = StablePhrase() }
                return text.isEmpty || text == sent ? nil : text
            }
            defer { previous = text }
            guard sent.isEmpty, previous.count >= 8, text.hasPrefix(previous) else { return nil }
            sent = previous
            return sent
        }
    }
}
