import CryptoKit
import Foundation
import Security

/// The key the server seals this phone's pushes with. It lives in the
/// keychain of this phone only, readable once the phone has been unlocked
/// after a restart, so a push that wakes the app on the lock screen can
/// still open it. The notification extension reads it through `accessGroup`.
public struct PushKeyStore: Sendable {
    private let accessGroup: String?

    public init(accessGroup: String?) {
        self.accessGroup = accessGroup
    }

    private var item: [CFString: Any] {
        var item: [CFString: Any] = [kSecClass: kSecClassGenericPassword, kSecAttrService: "app.phonehandoff.pushkey"]
        if let accessGroup { item[kSecAttrAccessGroup] = accessGroup }
        return item
    }

    private static func failure(_ status: OSStatus) -> NSError {
        NSError(domain: NSOSStatusErrorDomain, code: Int(status))
    }

    /// nil only when there is no key; a key that exists but cannot be read now throws.
    private func read() throws -> SymmetricKey? {
        var query = item
        query[kSecReturnData] = true
        query[kSecMatchLimit] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = result as? Data, data.count == 32 else { throw Self.failure(status) }
        return SymmetricKey(data: data)
    }

    private func add(_ key: SymmetricKey) -> OSStatus {
        let values: [CFString: Any] = [
            kSecValueData: key.withUnsafeBytes { Data($0) },
            kSecAttrAccessible: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        return SecItemAdd(item.merging(values) { _, new in new } as CFDictionary, nil)
    }

    public func load() -> SymmetricKey? {
        (try? read()) ?? nil
    }

    /// Never replaces a key it could not read: the server would no longer match.
    public func loadOrCreate() throws -> SymmetricKey {
        if let key = try read() { return key }
        let key = SymmetricKey(size: .bits256)
        let status = add(key)
        if status == errSecDuplicateItem, let existing = try read() { return existing }
        guard status == errSecSuccess else { throw Self.failure(status) }
        return key
    }

    /// A new key, for a new pairing.
    public func reset() throws -> SymmetricKey {
        clear()
        let key = SymmetricKey(size: .bits256)
        let status = add(key)
        guard status == errSecSuccess else { throw Self.failure(status) }
        return key
    }

    public func clear() {
        SecItemDelete(item as CFDictionary)
    }
}
