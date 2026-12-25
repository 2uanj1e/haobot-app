import Foundation

/// Detects one known, fixed system recording. No words, phone numbers, voice
/// samples, or absolute sound levels are stored. Each byte describes only the
/// direction of the energy changes across eight broad telephone bands.
struct MailboxAnnouncement {
    // 60 ms per point, from the standard Mandarin "call forwarded to
    // voicemail" announcement. Match 64 points from either end so missing
    // the beginning while the call screen appears need not lose the prompt.
    private static let contours: [UInt8] = [
        0x6b, 0xbf, 0xff, 0xff, 0x03, 0x00, 0x00, 0xfc, 0xff, 0x7f,
        0x87, 0x44, 0xc0, 0x00, 0xbf, 0x0f, 0xe4, 0xff, 0x10, 0x00,
        0xff, 0xff, 0xff, 0x0f, 0x00, 0x00, 0x11, 0x00, 0x00, 0x3f,
        0xff, 0x83, 0xe0, 0xff, 0x3f, 0x03, 0xe0, 0xf7, 0x37, 0xdb,
        0xff, 0x04, 0x10, 0xf5, 0x7f, 0xeb, 0xc1, 0x1d, 0x0e, 0x70,
        0xf7, 0xdf, 0x4f, 0x01, 0x00, 0x00, 0x00, 0x1f, 0xff, 0xf7,
        0xc0, 0xff, 0xff, 0x00, 0xc3, 0xff, 0x67, 0xa0, 0x8f, 0xff,
        0x3f, 0x00, 0x00, 0x01, 0x00, 0xfc, 0xff, 0xcb, 0x00, 0x7f,
    ]

    private static let edges = [6, 10, 15, 21, 28, 36, 45, 55, 67] // 50 Hz bins
    private static let window = (0..<160).map { 0.5 - 0.5 * cos(2 * Double.pi * Double($0) / 159) }
    private static let coefficients = (0..<67).map { 2 * cos(2 * Double.pi * Double($0) / 160) }
    private let decoder = FrameDecoder(output: 8_000)
    private var energies = [SIMD8<Double>]()
    private var series = [SIMD8<Double>]()
    private var recent = [UInt8]()
    private var samples = [Float]()

    mutating func consume(_ data: Data) -> Bool {
        samples.append(contentsOf: decoder.samples(data))
        while samples.count >= 160 {
            let frame = Array(samples.prefix(160))
            samples.removeFirst(160)
            if analyze(frame) { return true }
        }
        return false
    }

    private mutating func analyze(_ frame: [Float]) -> Bool {
        let input = zip(frame, Self.window).map { Double($0) * $1 }
        var power = SIMD8<Double>.zero
        // Goertzel on 20 ms frames. Evaluate contiguous groups of bins
        // between 300 and 3350 Hz so the reference also works on 8 kHz.
        for band in 0..<8 {
            for bin in Self.edges[band]..<Self.edges[band + 1] {
                let coefficient = Self.coefficients[bin]
                var a = 0.0, b = 0.0
                for x in input {
                    let next = x + coefficient * a - b
                    b = a
                    a = next
                }
                power[band] += max(0, a * a + b * b - coefficient * a * b)
            }
        }
        energies.append(power)
        guard energies.count == 3 else { return false }
        var combined = energies[0] + energies[1] + energies[2]
        energies.removeFirst()
        for i in 0..<8 { combined[i] = log(0.000001 + combined[i]) }
        series.append(combined)
        guard series.count == 13 else { return false }
        let neighbors = (series[0] + series[3] + series[9] + series[12]) * 0.25
        var point: UInt8 = 0
        for i in 0..<8 where series[6][i] > neighbors[i] { point |= 1 << i }
        series.removeFirst()
        recent.append(point)
        guard recent.count == 190 else { return false }
        defer { recent.removeFirst() }
        return matches(offset: 0) || matches(offset: 16)
    }

    // A match must agree in all four consecutive sections as well as
    // globally. A beep, a shared carrier greeting or silence is insufficient.
    private func matches(offset: Int) -> Bool {
        var total = 0
        for part in 0..<4 {
            var errors = 0
            for i in (part * 16)..<(part * 16 + 16) {
                errors += (recent[i * 3] ^ Self.contours[offset + i]).nonzeroBitCount
            }
            guard errors <= 41 else { return false }
            total += errors
        }
        return total <= 112
    }
}
