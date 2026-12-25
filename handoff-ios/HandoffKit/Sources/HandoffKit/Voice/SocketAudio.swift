import AVFoundation
import Foundation
import Synchronization

/// What goes over a call's audio socket. The rest of the app knows only PCM
/// frames; on a call with more than 8 kHz the gateway sends Opus, one packet of
/// 20 ms a message, and gets the same back. It says so with a text message
/// before its first packet, and hears the same before ours. A gateway from
/// before Opus never says it, and then PCM goes both ways.
final class SocketAudio: Sendable {
    static let opus = "audio-format:opus"
    static let canPack = OpusPacker() != nil && OpusUnpacker() != nil

    typealias Pack = (Data) -> Data?

    private struct State {
        var unpacker: OpusUnpacker? // the gateway sends packets
        var pack: Pack? // and has heard that we do
    }

    private let state = Mutex(State())
    private let makePack: @Sendable () -> sending Pack?

    init(makePack: @escaping @Sendable () -> sending Pack? = { OpusPacker()?.packet }) { self.makePack = makePack }

    func told(_ text: String) {
        guard text == Self.opus else { return }
        state.withLock { if $0.unpacker == nil { $0.unpacker = OpusUnpacker() } }
    }

    func frame(from data: Data) -> Data {
        state.withLock { state in
            guard let unpacker = state.unpacker else { return data }
            return unpacker.frame(data)
        }
    }

    func messages(for frame: Data) -> [URLSessionWebSocketTask.Message] {
        state.withLock { state in
            // A frame of 48 kHz can be left from before the socket was opened
            // again, when it is not known yet what this one takes.
            guard PCM.Rate(frame: frame) == .full else { return state.pack == nil ? [.data(frame)] : [] }
            guard state.unpacker != nil else { return [] }
            // Invoke the saved encoder in place. Assigning it back on every
            // frame can wrap the previous closure in Swift reabstraction
            // thunks, growing the call stack for the life of the socket.
            if let pack = state.pack {
                guard let packet = pack(frame) else { return [] }
                return [.data(packet)]
            }
            // Commit only after a successful packet. The format marker must
            // immediately precede the first packet on each new connection.
            guard let pack = makePack(), let packet = pack(frame) else { return [] }
            state.pack = pack
            return [.string(Self.opus), .data(packet)]
        }
    }
}

private enum Opus {
    static let samples: AVAudioFrameCount = 960 // 20 ms
    static let pcm = AVAudioFormat(standardFormatWithSampleRate: PCM.Rate.full.hertz, channels: 1)!
    static let packets: AVAudioFormat? = {
        var format = AudioStreamBasicDescription()
        format.mSampleRate = PCM.Rate.full.hertz
        format.mFormatID = kAudioFormatOpus
        format.mFramesPerPacket = samples
        format.mChannelsPerFrame = 1
        return AVAudioFormat(streamDescription: &format)
    }()

    /// Converts one buffer. `.noDataNow` keeps the stream open; after
    /// `.endOfStream` the converter gives nothing more.
    static func convert(_ converter: AVAudioConverter, _ input: AVAudioBuffer, to output: AVAudioBuffer) -> Bool {
        var fresh = true
        return converter.convert(to: output, error: nil) { _, status in
            status.pointee = fresh ? .haveData : .noDataNow
            defer { fresh = false }
            return fresh ? input : nil
        } != .error
    }
}

private final class OpusPacker {
    private let converter: AVAudioConverter
    private let input: AVAudioPCMBuffer
    private let output: AVAudioCompressedBuffer

    init?() {
        guard let packets = Opus.packets, let converter = AVAudioConverter(from: Opus.pcm, to: packets),
              let input = AVAudioPCMBuffer(pcmFormat: Opus.pcm, frameCapacity: Opus.samples) else { return nil }
        converter.bitRateStrategy = AVAudioBitRateStrategy_VariableConstrained
        converter.bitRate = 64000
        self.converter = converter
        self.input = input
        output = AVAudioCompressedBuffer(format: packets, packetCapacity: 1,
                                         maximumPacketSize: converter.maximumOutputPacketSize)
    }

    func packet(_ frame: Data) -> Data? {
        let samples = PCM.floats(frame)
        guard samples.count == Int(Opus.samples), let channel = input.floatChannelData?[0] else { return nil }
        samples.withUnsafeBufferPointer { channel.update(from: $0.baseAddress!, count: $0.count) }
        input.frameLength = Opus.samples
        output.packetCount = 0
        output.byteLength = 0
        guard Opus.convert(converter, input, to: output), output.packetCount == 1 else { return nil }
        return Data(bytes: output.data, count: Int(output.byteLength))
    }
}

private final class OpusUnpacker {
    private static let maximum = 1275
    private let converter: AVAudioConverter
    private let input: AVAudioCompressedBuffer
    private let output: AVAudioPCMBuffer

    init?() {
        guard let packets = Opus.packets, let converter = AVAudioConverter(from: packets, to: Opus.pcm),
              let output = AVAudioPCMBuffer(pcmFormat: Opus.pcm, frameCapacity: Opus.samples) else { return nil }
        self.converter = converter
        self.output = output
        input = AVAudioCompressedBuffer(format: packets, packetCapacity: 1, maximumPacketSize: Self.maximum)
    }

    /// Always 20 ms: silence in the place of a packet that is none, and before
    /// the first one's sound, which comes out 2.5 ms short.
    func frame(_ packet: Data) -> Data {
        let sound = Self.isSound(packet) ? PCM.int16(samples(packet)) : Data()
        return Data(count: max(0, PCM.Rate.full.frameBytes - sound.count)) + sound
    }

    private func samples(_ packet: Data) -> [Float] {
        packet.withUnsafeBytes { input.data.copyMemory(from: $0.baseAddress!, byteCount: $0.count) }
        input.byteLength = UInt32(packet.count)
        input.packetCount = 1
        input.packetDescriptions?[0] = .init(mStartOffset: 0, mVariableFramesInPacket: 0,
                                             mDataByteSize: UInt32(packet.count))
        output.frameLength = 0
        guard Opus.convert(converter, input, to: output), let channel = output.floatChannelData?[0] else {
            converter.reset()
            return []
        }
        return Array(UnsafeBufferPointer(start: channel, count: Int(output.frameLength)))
    }

    /// One mono frame of 20 ms (RFC 6716, 3.1), the only kind the converter takes.
    private static func isSound(_ packet: Data) -> Bool {
        guard let head = packet.first, packet.count <= maximum, head & 0b111 == 0 else { return false }
        let config = head >> 3
        return config < 12 ? config % 4 == 1 : config < 16 ? config % 2 == 1 : config % 4 == 3
    }
}
