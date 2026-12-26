import Foundation
import NetworkExtension

enum HotspotError: LocalizedError, Equatable {
    case cancelled, failed

    var errorDescription: String? {
        switch self {
        case .cancelled: "Joining the frame's Wi-Fi was cancelled."
        case .failed: "Couldn't join the frame's Wi-Fi. Check that the frame still shows “Set up this frame”, then try again."
        }
    }
}

/// Joins and leaves a frame's setup hotspot.
protocol HotspotJoining: Sendable {
    func join(ssid: String, passphrase: String) async throws
    func leave(ssid: String) async
}

struct HotspotJoiner: HotspotJoining {
    func join(ssid: String, passphrase: String) async throws {
        #if targetEnvironment(simulator)
        // The Simulator can't join Wi-Fi. Point FRAMES_SETUP at a dev frame instead.
        return
        #else
        // A configuration left from an earlier try (the frame makes a new password each time it
        // starts) can stop this one from joining.
        NEHotspotConfigurationManager.shared.removeConfiguration(forSSID: ssid)
        let config = NEHotspotConfiguration(ssid: ssid, passphrase: passphrase, isWEP: false)
        config.joinOnce = true
        do {
            try await NEHotspotConfigurationManager.shared.apply(config)
        } catch let e as NSError where e.domain == NEHotspotConfigurationErrorDomain {
            switch NEHotspotConfigurationError(rawValue: e.code) {
            case .alreadyAssociated: return
            case .userDenied: throw HotspotError.cancelled
            default: throw HotspotError.failed
            }
        } catch {
            throw HotspotError.failed
        }
        #endif
    }

    /// Forgets the hotspot so the iPhone goes back to its usual Wi-Fi.
    func leave(ssid: String) async {
        #if !targetEnvironment(simulator)
        NEHotspotConfigurationManager.shared.removeConfiguration(forSSID: ssid)
        #endif
    }
}
