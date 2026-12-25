import Foundation

/// Fetched over the owner-scoped call endpoint and never included in Library.
public struct QueueReplay: Decodable, Sendable {
    public let text: String
    public let audio: Data?
    public let rate: Double

    enum CodingKeys: CodingKey { case text, audio }

    public init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        text = String((try fields.decodeIfPresent(String.self, forKey: .text) ?? "").prefix(240))
        var pcm: Data?
        var sampleRate = 0
        if let encoded = try fields.decodeIfPresent(String.self, forKey: .audio),
           encoded.utf8.count <= 350_000, let wav = Data(base64Encoded: encoded), wav.count >= 46 {
            func u16(_ i: Int) -> Int { Int(wav[i]) + Int(wav[i+1]) * 256 }
            func u32(_ i: Int) -> Int { u16(i) + u16(i+2) * 65536 }
            sampleRate = u32(24)
            // The gateway emits a canonical PCM16 mono WAV, never a file path.
            if wav.prefix(4) == Data("RIFF".utf8), wav[8..<16] == Data("WAVEfmt ".utf8),
               wav[36..<40] == Data("data".utf8), u32(4) == wav.count - 8, u32(16) == 16,
               u16(20) == 1, u16(22) == 1, u16(34) == 16, [8000, 16000].contains(sampleRate),
               u32(40) == wav.count - 44, u32(40) % 2 == 0, u32(40) <= sampleRate * 2 * 8 {
                pcm = Data(wav.dropFirst(44))
            }
        }
        guard pcm != nil || !text.isEmpty else { throw APIError.badData }
        audio = pcm
        rate = Double(sampleRate)
    }
}
