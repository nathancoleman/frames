import Foundation
import NetworkExtension

/// Joins a frame's setup hotspot ("Frame-XXXX", WPA2, passphrase = the code on its screen).
enum HotspotJoiner {
    static let ssidPrefix = "Frame-"

    static func join(code: String) async throws {
        #if targetEnvironment(simulator)
        throw FrameError(status: 0, message: "The Simulator can't join Wi-Fi hotspots. Use a frame on this network (the dev frame).")
        #else
        let config = NEHotspotConfiguration(ssidPrefix: ssidPrefix, passphrase: code, isWEP: false)
        config.joinOnce = true
        do {
            try await NEHotspotConfigurationManager.shared.apply(config)
        } catch let e as NSError where e.domain == NEHotspotConfigurationErrorDomain
            && e.code == NEHotspotConfigurationError.alreadyAssociated.rawValue {
            // already on it
        } catch let e as NSError where e.domain == NEHotspotConfigurationErrorDomain
            && e.code == NEHotspotConfigurationError.userDenied.rawValue {
            throw FrameError(status: 0, message: "Joining the frame's hotspot was cancelled.")
        } catch {
            throw FrameError(status: 0, message: "Couldn't join the frame's hotspot. Check the code on its screen and that it says “Set up this frame”.")
        }
        #endif
    }

    /// Waits for the frame to answer on its hotspot address.
    static func waitForFrame(timeout: Duration = .seconds(25)) async throws -> FrameInfo {
        var client = FrameClient(baseURL: FrameClient.hotspotBaseURL)
        client.timeout = 3
        let deadline = ContinuousClock.now + timeout
        while ContinuousClock.now < deadline {
            if let info = try? await client.info() { return info }
            try await Task.sleep(for: .seconds(1))
        }
        throw FrameError(status: 0, message: "Joined the hotspot, but the frame didn't answer.")
    }

    /// Leaves the hotspot so the phone goes back to its usual Wi-Fi.
    static func leave() async {
        let ssids = await NEHotspotConfigurationManager.shared.configuredSSIDs()
        for s in ssids where s.hasPrefix(ssidPrefix) {
            NEHotspotConfigurationManager.shared.removeConfiguration(forSSID: s)
        }
    }
}
