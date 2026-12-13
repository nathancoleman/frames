import Foundation
import Security

/// Keeps the server session token in the Keychain, in an access group the app and the share
/// extension both hold, so "Send to a frame" works without signing in again.
enum Keychain {
    static let accessGroup = "J3GLV5WWSZ.com.nathancoleman.frames.shared"
    private static let service = "com.nathancoleman.frames.session"
    private static let account = "session"

    static var sessionToken: String? {
        get { read() }
        set {
            if let newValue { write(newValue) } else { delete() }
        }
    }

    private static func baseQuery(group: String?) -> [String: Any] {
        var q: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
        ]
        if let group { q[kSecAttrAccessGroup as String] = group }
        return q
    }

    /// Unsigned builds (unit tests, some Simulator runs) lack the access-group entitlement; they
    /// fall back to the app's own Keychain.
    private static func perform<T>(_ body: (String?) -> (OSStatus, T)) -> T {
        let (status, value) = body(accessGroup)
        if status == errSecMissingEntitlement { return body(nil).1 }
        return value
    }

    private static func read() -> String? {
        perform { group in
            var q = baseQuery(group: group)
            q[kSecReturnData as String] = true
            q[kSecMatchLimit as String] = kSecMatchLimitOne
            var out: CFTypeRef?
            let status = SecItemCopyMatching(q as CFDictionary, &out)
            guard status == errSecSuccess, let data = out as? Data else { return (status, nil) }
            return (status, String(data: data, encoding: .utf8))
        }
    }

    private static func write(_ token: String) {
        delete()
        perform { group in
            var q = baseQuery(group: group)
            q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlock
            q[kSecValueData as String] = Data(token.utf8)
            return (SecItemAdd(q as CFDictionary, nil), ())
        }
    }

    private static func delete() {
        perform { group in (SecItemDelete(baseQuery(group: group) as CFDictionary), ()) }
    }
}
