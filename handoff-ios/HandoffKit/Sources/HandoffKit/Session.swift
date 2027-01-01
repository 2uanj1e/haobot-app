import Foundation
import Observation

public struct ExpiredPairingCode: Error {
    let rejection: APIError
}

@MainActor @Observable public final class Session {
    public private(set) var library: Library?
    public private(set) var api: API?
    public private(set) var notice: String?

    public var serverAddress: String? {
        guard let url = pairing?.server, let host = url.host() else { return nil }
        guard let port = url.port, port != (url.scheme == "https" ? 443 : 80) else { return host }
        return "\(host):\(port)"
    }

    private let store: any PairingStore
    private let folder: URL
    private let urlSession: URLSession
    private var pairing: Pairing?

    public init(store: any PairingStore, urlSession: URLSession, folder: URL) {
        self.folder = folder
        self.store = store
        self.urlSession = urlSession
        if let pairing = store.load() {
            install(pairing)
        }
    }

    public func pair(_ url: URL, name: String, allowLoopback: Bool) async throws {
        let link = try PairingLink(url, allowLoopback: allowLoopback)
        do { try await pair(link, name: name) }
        catch let expired as ExpiredPairingCode { throw expired.rejection }
    }

    public func pair(_ link: PairingLink, name: String) async throws {
        let pairing = try await API.exchangeCode(link, name: name, session: urlSession)
        try Task.checkCancellation()
        try clear()
        try store.save(pairing)
        install(pairing)
        notice = nil
    }

    private func install(_ pairing: Pairing) {
        self.pairing = pairing
        let api = API(pairing, session: urlSession) { [weak self] in
            Task { @MainActor in
                guard let self, self.pairing == pairing else { return }
                try? self.clear()
                self.notice = "这台手机在网页上被移除了，要用请重新扫码"
            }
        }
        self.api = api
        library = Library(api: api, folder: folder)
    }

    private func clear() throws {
        library?.discardContents()
        library = nil
        pairing = nil
        api = nil
        store.clear()
        try Library.removeFolder(folder)
    }

    public func unpair() async {
        let previous = api
        try? clear()
        notice = nil
        guard let previous else { return }
        do {
            let _: OK = try await previous.send("POST", "/api/app/unpair", timeout: 5)
        } catch APIError.unpaired {
            return
        } catch {
            if api == nil { notice = "家里可能还留着这台手机，记得在网页上移除" }
        }
    }
}
