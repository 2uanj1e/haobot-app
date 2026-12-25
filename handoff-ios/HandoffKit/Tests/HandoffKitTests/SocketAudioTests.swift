import Foundation
import Synchronization
import Testing
@testable import HandoffKit

private typealias Message = URLSessionWebSocketTask.Message

private func text(_ message: Message?) -> String? {
    guard case let .string(text) = message else { return nil }
    return text
}

private func data(_ message: Message?) -> Data? {
    guard case let .data(data) = message else { return nil }
    return data
}

private func silent(_ frame: Data) -> Bool { frame == Data(count: 1920) }

struct SocketAudioTests {
    @Test func pcmUntilTheGatewaySaysOtherwise() {
        let audio = SocketAudio()
        audio.told("something else")
        for size in [320, 640] {
            let frame = Data(repeating: 1, count: size)
            #expect(audio.frame(from: frame) == frame)
            #expect(audio.messages(for: frame).compactMap(data) == [frame])
        }
        // Left over from the connection before.
        #expect(audio.messages(for: Data(count: 1920)).isEmpty)
    }

    @Test func opusBothWays() throws {
        #expect(SocketAudio.canPack)
        // The far end is a second one, told by what this one sends.
        let phone = SocketAudio(), gateway = SocketAudio()
        phone.told(SocketAudio.opus)
        phone.told(SocketAudio.opus)
        let rate = PCM.Rate.full.hertz
        let voice = (0..<Int(rate)).map { i -> Float in
            let at = 2 * Double.pi * Double(i) / rate
            return Float(0.3 * sin(440 * at) + 0.2 * sin(13000 * at))
        }
        var heard: [Float] = [], bytes = 0
        for (index, piece) in pieces(voice, 960).enumerated() {
            var messages = phone.messages(for: PCM.int16(piece))
            if index == 0 { #expect(text(messages.removeFirst()) == "audio-format:opus") }
            try #require(messages.count == 1)
            let packet = try #require(data(messages[0]))
            #expect(packet.count <= 1275)
            bytes += packet.count
            if index == 0 { gateway.told(SocketAudio.opus) }
            let frame = gateway.frame(from: packet)
            #expect(frame.count == 1920)
            heard += PCM.floats(frame)
        }
        #expect((7000...9000).contains(bytes)) // 64 kbit/s for a second
        let body = heard.dropFirst(4800)
        #expect((0.27...0.33).contains(level(body, 440, rate: rate)))
        #expect((0.17...0.23).contains(level(body, 13000, rate: rate)))
        // PCM after the text would be taken for a packet.
        #expect(phone.messages(for: Data(count: 640)).isEmpty)
    }

    @Test func theTextWaitsForTheFirstPacket() {
        let made = Mutex(0)
        let audio = SocketAudio { { _ in made.withLock { $0 += 1; return $0 == 1 ? nil : Data([UInt8($0)]) } } }
        audio.told(SocketAudio.opus)
        let frame = Data(count: 1920)
        #expect(audio.messages(for: frame).isEmpty)
        let first = audio.messages(for: frame)
        #expect(first.count == 2 && text(first.first) == SocketAudio.opus && data(first.last) == Data([2]))
        #expect(audio.messages(for: frame).compactMap(data) == [Data([3])])
    }

    @Test func longOpusStreamKeepsOneEncoderAndOneFormatMarker() throws {
        let phone = SocketAudio()
        phone.told(SocketAudio.opus)
        let frame = PCM.int16(Array(twoTones(48000, seconds: 0.02)))
        // Three minutes on the same socket, past the device crash at 5,258 frames.
        for index in 0..<9000 {
            let messages = phone.messages(for: frame)
            if index == 0 {
                try #require(messages.count == 2 && text(messages.first) == SocketAudio.opus)
            } else if messages.count != 1 {
                Issue.record("Unexpected format switch at frame \(index)")
                return
            }
            guard let packet = data(messages.last), (1...1275).contains(packet.count) else {
                Issue.record("Missing Opus data at frame \(index)")
                return
            }
        }
    }

    @Test func whatIsNoPacketIsSilence() throws {
        let phone = SocketAudio(), gateway = SocketAudio()
        phone.told(SocketAudio.opus)
        gateway.told(SocketAudio.opus)
        let frame = PCM.int16(Array(twoTones(48000, seconds: 0.02)))
        func next() throws -> Data { try #require(data(phone.messages(for: frame).last)) }
        for _ in 0..<5 { _ = gateway.frame(from: try next()) }
        for broken in [Data(), Data([0xff]), Data([3]), Data(repeating: 0xf8, count: 1276), Data(repeating: 7, count: 640),
                       Data([0xf8]) + Data((0..<200).map { UInt8(truncatingIfNeeded: $0 * 73) })] {
            #expect(gateway.frame(from: broken).count == 1920)
        }
        #expect(silent(gateway.frame(from: Data([0xff]))))
        for _ in 0..<5 { _ = gateway.frame(from: try next()) }
        #expect(!silent(gateway.frame(from: try next())))
    }
}
