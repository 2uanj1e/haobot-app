import Foundation

extension BarkSettings {
    private static let soundSession = API.makeSession()
    private static let soundDirectory = URL.cachesDirectory.appending(path: "BarkSounds")

    public func soundData(_ name: String) async throws -> Data {
        try await soundData(name, directory: Self.soundDirectory) { url in
            try await Self.soundSession.data(from: url)
        }
    }

    public func discardCachedSound(_ name: String) {
        discardCachedSound(name, directory: Self.soundDirectory)
    }

    func discardCachedSound(_ name: String, directory: URL) {
        guard let file = try? soundFile(name, in: directory) else { return }
        try? FileManager.default.removeItem(at: file)
    }

    private func soundFile(_ name: String, in directory: URL) throws -> URL {
        guard sounds.contains(name), name.wholeMatch(of: /[a-zA-Z0-9_-]+/) != nil else {
            throw URLError(.badURL)
        }
        return directory.appendingPathComponent(name + ".caf")
    }

    func soundData(_ name: String, directory: URL,
                   download: @Sendable (URL) async throws -> (Data, URLResponse)) async throws -> Data {
        try Task.checkCancellation()
        let file = try soundFile(name, in: directory)
        // Reject empty files and error pages, even if the CDN returned 200.
        func isCAF(_ data: Data) -> Bool { data.count > 8 && data.starts(with: "caff".utf8) }
        if let cached = try? Data(contentsOf: file), isCAF(cached) { return cached }

        func fetch(_ base: String) async throws -> Data {
            guard let url = URL(string: base + file.lastPathComponent) else { throw URLError(.badURL) }
            let (data, response) = try await download(url)
            guard (response as? HTTPURLResponse)?.statusCode == 200, isCAF(data) else {
                throw URLError(.badServerResponse)
            }
            return data
        }

        let data: Data
        do {
            data = try await fetch("https://cdn.jsdelivr.net/gh/Finb/Bark@master/Sounds/")
        } catch {
            try Task.checkCancellation()
            if error is CancellationError || (error as? URLError)?.code == .cancelled { throw error }
            data = try await fetch("https://raw.githubusercontent.com/Finb/Bark/master/Sounds/")
        }
        try Task.checkCancellation()
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try data.write(to: file, options: .atomic)
        return data
    }
}
