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
    func load() -> Pairing?
    func save(_ p: Pairing) throws
    func clear()
}

public struct KeychainPairingStore: PairingStore {
    public init() {}

    private var item: [CFString: Any] {
        [kSecClass: kSecClassGenericPassword, kSecAttrService: "app.phonehandoff.pairing"]
    }

    public func load() -> Pairing? {
        var query = item
        query[kSecReturnData] = true
        query[kSecMatchLimit] = kSecMatchLimitOne
        var result: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess,
              let data = result as? Data else { return nil }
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

    public init(_ url: URL, allowLoopback: Bool) throws {
        guard let link = URLComponents(url: url, resolvingAgainstBaseURL: false),
              link.scheme?.lowercased() == "phonehandoff", link.host?.lowercased() == "pair",
              link.path.isEmpty, link.user == nil, link.password == nil, link.port == nil,
              let code = link.queryItems?.first(where: { $0.name == "code" })?.value, !code.isEmpty,
              let value = link.queryItems?.first(where: { $0.name == "server" })?.value,
              let origin = URLComponents(string: value), let server = origin.url else {
            throw PairingLinkError.notOurs
        }
        let host = server.host()?.lowercased() ?? ""
        let loopback = allowLoopback && host == "127.0.0.1"
        let scheme = origin.scheme?.lowercased()
        guard scheme == "https" || (scheme == "http" && loopback) else { throw PairingLinkError.needsHTTPS }
        guard origin.user == nil, origin.password == nil, origin.query == nil, origin.fragment == nil,
              origin.path.isEmpty || origin.path == "/" else { throw PairingLinkError.notOurs }
        guard loopback || Self.isDomain(host) else { throw PairingLinkError.needsDomain }
        self.server = server
        self.code = code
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
