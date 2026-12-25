import Foundation

extension API {
    /// How long a call's recording is, in seconds. It reads only the header of the WAV
    /// file, so the length can show before the recording is downloaded to be played.
    public func recordingLength(call id: Int) async throws -> TimeInterval {
        // The gateway writes a fixed 44-byte header: bytes per second at 28, the "data" chunk at 36.
        let head = [UInt8](try await data("/api/calls/\(id)/recording", first: 44).prefix(44))
        guard head.count == 44, head[0..<4].elementsEqual("RIFF".utf8), head[8..<12].elementsEqual("WAVE".utf8),
              head[36..<40].elementsEqual("data".utf8) else { throw APIError.badData }
        func little(at offset: Int) -> Int { (0..<4).reduce(0) { $0 | Int(head[offset + $1]) << ($1 * 8) } }
        let perSecond = little(at: 28)
        guard perSecond > 0 else { throw APIError.badData }
        return TimeInterval(little(at: 40)) / TimeInterval(perSecond)
    }
}
