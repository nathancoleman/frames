import UIKit
import UserNotifications

/// Asks for notification permission after sign-in, registers with APNs and hands the token to the
/// server, so "Kitchen was touched" reaches this iPhone.
@MainActor
final class PushRegistrar {
    private static let tokenKey = "apnsToken"
    private var waiting: [CheckedContinuation<String?, Never>] = []

    nonisolated static var environment: String {
        #if DEBUG
        "sandbox"
        #else
        "production"
        #endif
    }

    nonisolated static func hex(_ token: Data) -> String {
        token.map { String(format: "%02x", $0) }.joined()
    }

    func register(api: APIClient) async {
        let center = UNUserNotificationCenter.current()
        let granted = (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) ?? false
        guard granted else { return }
        UIApplication.shared.registerForRemoteNotifications()
        guard let token = await nextToken() else { return }
        do {
            try await api.registerDevice(apnsToken: token, environment: Self.environment)
            UserDefaults.standard.set(token, forKey: Self.tokenKey)
        } catch {
            // Not fatal: the next launch registers again.
        }
    }

    func unregister(api: APIClient) async {
        guard let token = UserDefaults.standard.string(forKey: Self.tokenKey) else { return }
        try? await api.unregisterDevice(apnsToken: token)
        UserDefaults.standard.removeObject(forKey: Self.tokenKey)
    }

    // Called by the app delegate.
    func didRegister(_ token: Data) {
        resume(Self.hex(token))
    }

    func didFail() {
        resume(nil)
    }

    private func nextToken() async -> String? {
        await withCheckedContinuation { waiting.append($0) }
    }

    private func resume(_ token: String?) {
        let pending = waiting
        waiting = []
        pending.forEach { $0.resume(returning: token) }
    }
}
