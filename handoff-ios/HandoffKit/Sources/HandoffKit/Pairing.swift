import Darwin
import Foundation
import Security

public struct Pairing: Codable, Equatable, Sendable {
    public let server: URL
    public let token: String

    public init(server: URL, token: String) {
        self.server = server
        self.token = token
    }
}

public protocol PairingStore: Sendable {
    /// nil when there is no pairing. Throws when there is one that can't be
    /// read yet: before the first unlock after a restart.
    func load() throws -> Pairing?
    func save(_ p: Pairing) throws
    func clear()
}

public struct KeychainPairingStore: PairingStore {
    public init() {}

    private var item: [CFString: Any] {
        [kSecClass: kSecClassGenericPassword, kSecAttrService: "app.phonehandoff.pairing"]
    }

    public func load() throws -> Pairing? {
        var query = item
        query[kSecReturnData] = true
        query[kSecMatchLimit] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecInteractionNotAllowed { throw NSError(domain: NSOSStatusErrorDomain, code: Int(status)) }
        guard status == errSecSuccess, let data = result as? Data else { return nil }
        return try? JSONDecoder().decode(Pairing.self, from: data)
    }

    public func save(_ p: Pairing) throws {
        let values: [CFString: Any] = [
            kSecValueData: try JSONEncoder().encode(p),
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        let newItem = item.merging(values) { _, new in new }
        var status = SecItemAdd(newItem as CFDictionary, nil)
        if status == errSecDuplicateItem {
            status = SecItemUpdate(item as CFDictionary, values as CFDictionary)
        }
        guard status == errSecSuccess else { throw NSError(domain: NSOSStatusErrorDomain, code: Int(status)) }
    }

    public func clear() {
        SecItemDelete(item as CFDictionary)
    }
}

public enum PairingLinkError: Error, Equatable {
    case notOurs, needsHTTPS, needsDomain
}

public struct PairingLink: Equatable, Sendable {
    public let server: URL
    public let code: String

    /// `allowLocalHTTP` lets debug builds pair over plain http with a
    /// gateway at home: 127.0.0.1 and the private IPv4 ranges.
    public init(_ url: URL, allowLocalHTTP: Bool) throws {
        guard let link = URLComponents(url: url, resolvingAgainstBaseURL: false),
              link.scheme?.lowercased() == "phonehandoff", link.host?.lowercased() == "pair",
              link.path.isEmpty, link.user == nil, link.password == nil, link.port == nil,
              let code = link.queryItems?.first(where: { $0.name == "code" })?.value, !code.isEmpty,
              let value = link.queryItems?.first(where: { $0.name == "server" })?.value,
              let origin = URLComponents(string: value), let server = origin.url else {
            throw PairingLinkError.notOurs
        }
        let host = server.host()?.lowercased() ?? ""
        let local = allowLocalHTTP && Self.isLocal(host)
        let scheme = origin.scheme?.lowercased()
        guard scheme == "https" || (scheme == "http" && local) else { throw PairingLinkError.needsHTTPS }
        guard origin.user == nil, origin.password == nil, origin.query == nil, origin.fragment == nil,
              origin.path.isEmpty || origin.path == "/" else { throw PairingLinkError.notOurs }
        guard local || Self.isDomain(host) else { throw PairingLinkError.needsDomain }
        self.server = server
        self.code = code
    }

    /// 127.0.0.1, 10/8, 172.16/12 or 192.168/16, written out in full.
    static func isLocal(_ host: String) -> Bool {
        let parts = host.split(separator: ".", omittingEmptySubsequences: false)
        let bytes = parts.compactMap { part -> Int? in
            guard (1...3).contains(part.count), part.allSatisfy(\.isASCII), part.allSatisfy(\.isNumber),
                  part == "0" || part.first != "0", let value = Int(part), value <= 255 else { return nil }
            return value
        }
        guard parts.count == 4, bytes.count == 4 else { return false }
        return host == "127.0.0.1" || bytes[0] == 10 || (bytes[0] == 172 && (16...31).contains(bytes[1]))
            || (bytes[0] == 192 && bytes[1] == 168)
    }

    private static func isDomain(_ host: String) -> Bool {
        let name = host.hasSuffix(".") ? String(host.dropLast()) : host
        guard !name.isEmpty, name != "localhost", inet_aton(name, nil) == 0 else { return false }
        let labels = name.split(separator: ".", omittingEmptySubsequences: false)
        return labels.count >= 2 && labels.allSatisfy { label in
            (1...63).contains(label.count) && label.first != "-" && label.last != "-" &&
                label.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") }
        }
    }
}
