import AVFoundation
import Foundation
import Synchronization

public enum PCM: Sendable {
    public static let rate = 8000.0
    public static let frameBytes = 320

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
        stream = Mutex(Stream(converter: converter))
    }

    public func convert(_ samples: [Float]) -> [Float] {
        guard !samples.isEmpty else { return [] }
        return stream.withLock { $0.convert(samples) }
    }
}
