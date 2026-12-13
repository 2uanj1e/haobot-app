import AVFAudio
import Foundation
import HandoffKit
import Testing

@Test func resample() {
    let converter = Resampler(from: 48000, to: 8000)
    let wave = (0..<48000).map { Float(sin(2 * .pi * 440 * Double($0) / 48000)) }
    var output: [Float] = []
    for start in stride(from: 0, to: wave.count, by: 4800) {
        output += converter.convert(Array(wave[start..<(start + 4800)]))
    }
    #expect((7990...8010).contains(output.count))
    let crossings = zip(output, output.dropFirst()).filter { $0 <= 0 && $1 > 0 }.count
    let hz = Double(crossings) * PCM.rate / Double(output.count)
    #expect((430...450).contains(hz))
}

@Test func pcmRoundTrip() {
    #expect(PCM.rate == 8000)
    #expect(PCM.frameBytes == 320)
    let x: [Float] = [-1, -0.80123, -0.25, 0, 0.1234, 0.75, 1]
    let y = PCM.floats(PCM.int16(x))
    #expect(y.count == x.count)
    for (a, b) in zip(y, x) { #expect(abs(a - b) < 1 / Float(32767)) }
    #expect(PCM.int16([1.5]) == Data([0xff, 0x7f]))
    #expect(PCM.int16([-2]) == PCM.int16([-1]))
    #expect(PCM.floats(Data([0x00, 0x80])) == [-1])
}

@Test func resamplerKeepsPartialChunksInBothDirections() {
    for (source, target) in [(48000.0, 8000.0), (44100.0, 8000.0), (8000.0, 48000.0)] {
        let count = Int(source)
        let input = (0..<count).map { Float(sin(2 * .pi * 440 * Double($0) / source)) }
        let whole = Resampler(from: source, to: target).convert(input)
        let stream = Resampler(from: source, to: target)
        var split: [Float] = []
        let sizes = [97, 4801, 1, 13, 511]
        var index = 0, chunk = 0
        while index < count {
            let end = min(index + sizes[chunk % sizes.count], count)
            split += stream.convert(Array(input[index..<end]))
            index = end
            chunk += 1
        }
        #expect(abs(split.count - Int(target)) <= 1)
        #expect(abs(whole.count - split.count) <= 1)
        #expect(zip(whole, split).allSatisfy { abs($0 - $1) < 0.001 })
    }
}

@Test(arguments: [true, false]) func captureChannel(interleaved: Bool) throws {
    let format = try #require(AVAudioFormat(commonFormat: .pcmFormatFloat32, sampleRate: 48000,
                                            channels: 2, interleaved: interleaved))
    let input = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 960))
    input.frameLength = 960
    let channels = try #require(input.floatChannelData)
    for i in 0..<960 {
        channels[0][i * input.stride] = 0.5
        channels[interleaved ? 0 : 1][i * input.stride + (interleaved ? 1 : 0)] = -0.5
    }
    let mono = PCM.microphoneChannel(input)
    #expect(mono.count == 960)
    #expect(mono.allSatisfy { $0 == 0.5 })
    let converter = Resampler(from: 48000, to: PCM.rate)
    let bytes = PCM.int16(converter.convert(mono) + converter.convert(mono))
    #expect(bytes.count >= PCM.frameBytes)
    #expect(PCM.floats(bytes).last ?? 0 > 0.4)
}
