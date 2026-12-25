import AVFoundation
import Foundation
import Synchronization

public enum PCM: Sendable {
    /// A module's call is 8 kHz, one the gateway takes itself 16 kHz, or 48 kHz
    /// when it comes as Opus (`SocketAudio`). Every frame lasts 20 ms, so its
    /// size tells which.
    public enum Rate: CaseIterable, Sendable {
        case narrow, wide, full

        public init?(frame: Data) {
            guard let rate = Self.allCases.first(where: { $0.frameBytes == frame.count }) else { return nil }
            self = rate
        }

        public var hertz: Double {
            switch self {
            case .narrow: 8000
            case .wide: 16000
            case .full: 48000
            }
        }
        public var frameBytes: Int { Int(hertz) / 50 * 2 }
    }

    // AVAudioPCMBuffer.stride is 1 for planar audio and the channel count
    // for interleaved audio. Capture the first channel in either layout.
    public static func microphoneChannel(_ buffer: AVAudioPCMBuffer) -> [Float] {
        guard let samples = buffer.floatChannelData?[0] else { return [] }
        let stride = buffer.stride
        return (0..<Int(buffer.frameLength)).map { samples[$0 * stride] }
    }

    public static func int16(_ samples: [Float]) -> Data {
        var bytes = Data(capacity: samples.count * 2)
        for sample in samples {
            let value = sample.isNaN ? 0 : min(1, max(-1, sample))
            let signed = Int16((value * (value < 0 ? 32768 : 32767)).rounded())
            let bits = UInt16(bitPattern: signed)
            bytes.append(UInt8(truncatingIfNeeded: bits))
            bytes.append(UInt8(bits >> 8))
        }
        return bytes
    }

    public static func floats(_ data: Data) -> [Float] {
        data.withUnsafeBytes { raw in
            var samples: [Float] = []
            samples.reserveCapacity(raw.count / 2)
            for index in 0..<(raw.count / 2) {
                let word = raw.loadUnaligned(fromByteOffset: index * 2, as: Int16.self)
                let value = Int16(littleEndian: word)
                samples.append(Float(value) / (value < 0 ? 32768 : 32767))
            }
            return samples
        }
    }
}

public final class Resampler: Sendable {
    private struct Stream {
        let converter: AVAudioConverter
        var pending = ArraySlice<Float>()
        var inputCount: Int64 = 0
        var outputCount: Int64 = 0

        mutating func convert(_ samples: [Float]) -> [Float] {
            let inputFormat = converter.inputFormat, outputFormat = converter.outputFormat
            if pending.isEmpty { pending = samples[...] } else { pending.append(contentsOf: samples) }
            inputCount += Int64(samples.count)
            let due = Int64(Double(inputCount) * outputFormat.sampleRate / inputFormat.sampleRate) - outputCount
            guard due > 0,
                  let output = AVAudioPCMBuffer(pcmFormat: outputFormat, frameCapacity: AVAudioFrameCount(due)),
                  let input = AVAudioPCMBuffer(pcmFormat: inputFormat, frameCapacity: AVAudioFrameCount(pending.count)),
                  let source = input.floatChannelData?[0], let destination = output.floatChannelData?[0] else { return [] }

            // The converter can request several packets, or use previously buffered input.
            // Keep every unrequested sample for the next callback, including sub-frame chunks.
            let status = converter.convert(to: output, error: nil) { requested, status in
                let count = min(Int(requested), pending.count)
                guard count > 0 else {
                    status.pointee = .noDataNow
                    return nil
                }
                pending.withUnsafeBufferPointer { source.update(from: $0.baseAddress!, count: count) }
                pending = pending.dropFirst(count)
                input.frameLength = AVAudioFrameCount(count)
                status.pointee = .haveData
                return input
            }
            guard status != .error else { return [] }
            outputCount += Int64(output.frameLength)
            return Array(UnsafeBufferPointer(start: destination, count: Int(output.frameLength)))
        }
    }

    private let stream: Mutex<Stream>

    public init(from: Double, to: Double) {
        precondition(from.isFinite && from > 0 && to.isFinite && to > 0)
        let input = AVAudioFormat(standardFormatWithSampleRate: from, channels: 1)!
        let output = AVAudioFormat(standardFormatWithSampleRate: to, channels: 1)!
        let converter = AVAudioConverter(from: input, to: output)!
        converter.primeMethod = .none
        // The usual quality takes a third off a voice's 3 kHz on the way from
        // 48 to 8 kHz, and folds what lies above 4 kHz back into it.
        converter.sampleRateConverterQuality = AVAudioQuality.max.rawValue
        stream = Mutex(Stream(converter: converter))
    }

    public func convert(_ samples: [Float]) -> [Float] {
        guard !samples.isEmpty else { return [] }
        return stream.withLock { $0.convert(samples) }
    }
}

/// Turns the gateway's frames into samples at the output's rate.
public final class FrameDecoder: Sendable {
    private let output: Double
    private let input = Mutex<(rate: PCM.Rate, resampler: Resampler)?>(nil)

    public init(output: Double) { self.output = output }

    public func samples(_ frame: Data) -> [Float] {
        guard let rate = PCM.Rate(frame: frame) else { return [] }
        let resampler = input.withLock {
            if let current = $0, current.rate == rate { return current.resampler }
            let new = Resampler(from: rate.hertz, to: output)
            $0 = (rate, new)
            return new
        }
        return resampler.convert(PCM.floats(frame))
    }
}

/// Cuts microphone samples into frames of the rate the gateway speaks.
public final class FrameEncoder: Sendable {
    private struct Output {
        let rate: PCM.Rate
        let resampler: Resampler
        var rest = Data()
    }

    private let input: Double
    private let output: Mutex<Output>

    public init(input: Double, rate: PCM.Rate) {
        self.input = input
        output = Mutex(Output(rate: rate, resampler: Resampler(from: input, to: rate.hertz)))
    }

    /// What was left of a frame at the old rate is dropped.
    public func use(_ rate: PCM.Rate) {
        output.withLock {
            guard $0.rate != rate else { return }
            $0 = Output(rate: rate, resampler: Resampler(from: input, to: rate.hertz))
        }
    }

    public func frames(_ samples: [Float]) -> [Data] {
        output.withLock {
            $0.rest.append(PCM.int16($0.resampler.convert(samples)))
            var frames: [Data] = []
            while $0.rest.count >= $0.rate.frameBytes {
                frames.append(Data($0.rest.prefix($0.rate.frameBytes)))
                $0.rest = Data($0.rest.dropFirst($0.rate.frameBytes))
            }
            return frames
        }
    }
}
