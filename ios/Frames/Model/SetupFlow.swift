import Foundation
import Observation
import UIKit

/// Adding a frame: pair with the code on its screen, then give it the home Wi-Fi.
///
/// A new frame runs a setup hotspot ("Frame-XXXX", passphrase = code). The phone joins it,
/// pairs, sends the Wi-Fi details, leaves, and then looks for the frame on the home network.
/// If it doesn't turn up, the frame is back on its hotspot with an error, so the phone rejoins
/// and shows it. A frame already on the network (or the Mac dev frame) is paired over the LAN.
@MainActor
@Observable
final class SetupFlow {
    enum Route: Equatable {
        case hotspot
        case lan(DiscoveredFrame)
    }

    enum Step: Equatable {
        case code
        case joining
        case network
        case sending(String)
        case waiting(String)
        case done(FrameInfo)
    }

    let route: Route
    private(set) var step: Step = .code
    private(set) var networks: [WifiNetwork] = []
    var error: String?

    private let store: FrameStore
    private var client: FrameClient
    private var code = ""
    private var frameID: String?

    init(route: Route, store: FrameStore) {
        self.route = route
        self.store = store
        switch route {
        case .hotspot: client = FrameClient(baseURL: FrameClient.hotspotBaseURL)
        case .lan(let d): client = FrameClient(host: d.host, port: d.port)
        }
    }

    nonisolated static func normalize(code: String) -> String {
        String(code.filter(\.isNumber).prefix(8))
    }

    func submit(code raw: String) async {
        let code = Self.normalize(code: raw)
        guard code.count == 8 else {
            error = "The code is the 8 digits on the frame's screen."
            return
        }
        self.code = code
        error = nil
        step = .joining
        do {
            if route == .hotspot {
                try await HotspotJoiner.join(code: code)
                _ = try await HotspotJoiner.waitForFrame()
            }
            let pair = try await client.pair(code: code, deviceName: UIDevice.current.name)
            client.token = pair.token
            frameID = pair.frame.id
            if case .lan(let d) = route {
                store.add(info: pair.frame, token: pair.token, host: d.host, port: d.port)
            } else {
                store.add(info: pair.frame, token: pair.token, host: nil, port: nil)
            }
            if pair.frame.mode == "online" {
                step = .done(pair.frame)
            } else {
                await loadNetworks()
                step = .network
            }
        } catch {
            if route == .hotspot { await HotspotJoiner.leave() }
            self.error = message(for: error)
            step = .code
        }
    }

    func loadNetworks() async {
        networks = (try? await client.networks()) ?? []
    }

    func join(ssid: String, password: String) async {
        let ssid = ssid.trimmingCharacters(in: .whitespaces)
        guard !ssid.isEmpty else {
            error = "Choose a network."
            return
        }
        error = nil
        step = .sending(ssid)
        do {
            _ = try await client.joinWifi(ssid: ssid, password: password)
        } catch {
            self.error = message(for: error)
            step = .network
            return
        }
        step = .waiting(ssid)
        switch route {
        case .hotspot: await waitAfterHotspot(ssid: ssid)
        case .lan: await waitOnLan(ssid: ssid)
        }
    }

    /// The frame dropped its hotspot to try the network; find it there, or go back and ask why.
    private func waitAfterHotspot(ssid: String) async {
        guard let id = frameID else { return }
        await HotspotJoiner.leave()
        store.discovery.restart()
        if let found = await store.discovery.waitFor(id: id, timeout: .seconds(90)),
           let token = Keychain.token(for: id) {
            let c = FrameClient(host: found.host, port: found.port, token: token)
            if let info = try? await c.info() {
                step = .done(info)
                return
            }
        }
        // Not on the home network: it should be back on its hotspot with an error.
        do {
            try await HotspotJoiner.join(code: code)
            _ = try await HotspotJoiner.waitForFrame()
            let status = try await client.status()
            error = status.lastError ?? "The frame couldn't join \(ssid)."
            await loadNetworks()
        } catch {
            self.error = "The frame didn't show up on \(ssid). Check its screen: if it says “Set up this frame”, try again."
        }
        step = .network
    }

    private func waitOnLan(ssid: String) async {
        let deadline = ContinuousClock.now + .seconds(60)
        while ContinuousClock.now < deadline {
            try? await Task.sleep(for: .seconds(1))
            guard let status = try? await client.status() else { continue }
            if status.mode == "online", let info = try? await client.info() {
                step = .done(info)
                return
            }
            if status.mode == "setup" {
                error = status.lastError ?? "The frame couldn't join \(ssid)."
                await loadNetworks()
                step = .network
                return
            }
        }
        error = "The frame stopped answering. Check its screen."
        step = .network
    }

    func rename(to name: String) async {
        guard case .done(let info) = step else { return }
        let id = info.id
        let trimmed = name.trimmingCharacters(in: .whitespaces)
        guard !trimmed.isEmpty, trimmed != info.name, let c = store.client(for: id) else { return }
        if var s = try? await c.settings() {
            s.name = trimmed
            if (try? await c.update(s)) != nil { store.rename(id, to: trimmed) }
        }
    }

    private func message(for error: Error) -> String {
        if let e = error as? FrameError {
            if e.status == 401 { return "That code didn't match. Check the frame's screen." }
            return e.message
        }
        return error.localizedDescription
    }
}
