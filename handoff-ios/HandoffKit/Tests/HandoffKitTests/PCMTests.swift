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
    let hz = Double(crossings) * 8000 / Double(output.count)
    #expect((430...450).contains(hz))
}

@Test func pcmRoundTrip() {
    let x: [Float] = [-1, -0.80123, -0.25, 0, 0.1234, 0.75, 1]
    let y = PCM.floats(PCM.int16(x))
    #expect(y.count == x.count)
    for (a, b) in zip(y, x) { #expect(abs(a - b) < 1 / Float(32767)) }
    #expect(PCM.int16([1.5]) == Data([0xff, 0x7f]))
    #expect(PCM.int16([-2]) == PCM.int16([-1]))
    #expect(PCM.floats(Data([0x00, 0x80])) == [-1])
}

@Test func resamplerKeepsPartialChunksInBothDirections() {
    for (source, target) in [(48000.0, 8000.0), (44100.0, 8000.0), (8000.0, 48000.0), (48000.0, 16000.0), (44100.0, 16000.0), (16000.0, 48000.0)] {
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
    let converter = Resampler(from: 48000, to: 8000)
    let bytes = PCM.int16(converter.convert(mono) + converter.convert(mono))
    #expect(bytes.count >= 320)
    #expect(PCM.floats(bytes).last ?? 0 > 0.4)
}

/// The amplitude of one frequency.
func level(_ samples: some Collection<Float>, _ hertz: Double, rate: Double) -> Double {
    var re = 0.0, im = 0.0
    for (i, value) in samples.enumerated() {
        let angle = 2 * Double.pi * hertz * Double(i) / rate
        re += Double(value) * cos(angle)
        im += Double(value) * sin(angle)
    }
    return 2 * (re * re + im * im).squareRoot() / Double(samples.count)
}

/// 440 Hz, which every call carries, and 6 kHz, which one at 8 kHz cannot.
func twoTones(_ rate: Double, seconds: Double = 1) -> [Float] {
    (0..<Int(rate * seconds)).map { i in
        let at = 2 * Double.pi * Double(i) / rate
        return Float(0.4 * sin(440 * at) + (rate > 12000 ? 0.3 * sin(6000 * at) : 0))
    }
}

func pieces(_ samples: [Float], _ size: Int) -> [[Float]] {
    stride(from: 0, to: samples.count, by: size).map { Array(samples[$0..<min($0 + size, samples.count)]) }
}

@Test func frameSizeTellsTheRate() {
    #expect(PCM.Rate(frame: Data(count: 320)) == .narrow)
    #expect(PCM.Rate(frame: Data(count: 640)) == .wide)
    #expect(PCM.Rate(frame: Data(count: 1920)) == .full)
    for size in [0, 1, 160, 480, 1280] { #expect(PCM.Rate(frame: Data(count: size)) == nil) }
    for rate in PCM.Rate.allCases { #expect(Double(rate.frameBytes) == rate.hertz / 50 * 2) }
}

@Test(arguments: PCM.Rate.allCases, [48000.0, 24000, 16000]) func playsWhatTheFrameHolds(rate: PCM.Rate, output: Double) {
    let decoder = FrameDecoder(output: output)
    let heard = pieces(twoTones(rate.hertz), Int(rate.hertz) / 50).flatMap { decoder.samples(PCM.int16($0)) }
    #expect(abs(heard.count - Int(output)) <= Int(output) / 50)
    let body = heard.dropFirst(heard.count / 10)
    #expect((0.36...0.44).contains(level(body, 440, rate: output)))
    #expect(rate != .narrow ? level(body, 6000, rate: output) > 0.25 : level(body, 6000, rate: output) < 0.01)
    // At the wrong rate the tone would be an octave off.
    for off in [220.0, 880] { #expect(level(body, off, rate: output) < 0.01) }
    #expect(decoder.samples(Data(count: 100)).isEmpty)
}

@Test func playsOnWhenTheRateChanges() {
    let decoder = FrameDecoder(output: 48000)
    for rate in [PCM.Rate.narrow, .wide, .full, .narrow] {
        let heard = pieces(twoTones(rate.hertz, seconds: 0.5), Int(rate.hertz) / 50).flatMap { decoder.samples(PCM.int16($0)) }
        let body = heard.dropFirst(heard.count / 5)
        #expect((0.36...0.44).contains(level(body, 440, rate: 48000)))
    }
}

@Test(arguments: PCM.Rate.allCases, [48000.0, 24000, 44100]) func speaksAtTheCallsRate(rate: PCM.Rate, input: Double) {
    let encoder = FrameEncoder(input: input, rate: rate)
    // The hardware's buffers are no whole number of frames.
    let frames = pieces(twoTones(input), 1024).flatMap { encoder.frames($0) }
    #expect((48...50).contains(frames.count))
    #expect(frames.allSatisfy { $0.count == rate.frameBytes })
    let said = frames.dropFirst(5).flatMap { PCM.floats($0) }
    #expect((0.36...0.44).contains(level(said, 440, rate: rate.hertz)))
    // 6 kHz goes along above 8 kHz; there it is gone, not turned into 2 kHz.
    if rate != .narrow { #expect(level(said, 6000, rate: rate.hertz) > 0.25) }
    else { #expect(level(said, 2000, rate: 8000) < 0.01) }
}

@Test func speaksOnAtANewRate() {
    let encoder = FrameEncoder(input: 48000, rate: .narrow)
    #expect(encoder.frames(twoTones(48000, seconds: 0.03)).allSatisfy { $0.count == 320 })
    encoder.use(.wide)
    let frames = pieces(twoTones(48000, seconds: 0.5), 960).flatMap { encoder.frames($0) }
    #expect((24...25).contains(frames.count))
    #expect(frames.allSatisfy { $0.count == 640 })
    // Saying the same rate again must not cut the stream.
    encoder.use(.wide)
    let said = frames.dropFirst(5).flatMap { PCM.floats($0) }
    #expect((0.36...0.44).contains(level(said, 440, rate: 16000)))
    encoder.use(.full)
    #expect(pieces(twoTones(48000, seconds: 0.1), 960).flatMap { encoder.frames($0) }.allSatisfy { $0.count == 1920 })
}
