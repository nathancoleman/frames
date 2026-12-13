import Foundation
import Observation

/// A frame this phone has paired with. The token lives in the Keychain, not here.
struct PairedFrame: Codable, Identifiable, Hashable, Sendable {
    var id: String
    var name: String
    var lastHost: String?
    var lastPort: Int?
    var screen: FrameInfo.Screen?
}


/// The paired frames, where they are on the network, and a client for each.
@MainActor
@Observable
final class FrameStore {
    private(set) var frames: [PairedFrame] = []
    let discovery = Discovery()
    private let defaults: UserDefaults
    private let key = "pairedFrames.v1"

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        if let data = defaults.data(forKey: key), let saved = try? JSONDecoder().decode([PairedFrame].self, from: data) {
            frames = saved
        }
        discovery.onChange = { [weak self] found in self?.noteAddresses(found) }
    }

    func frame(_ id: String) -> PairedFrame? {
        frames.first { $0.id == id }
    }

    func isOnline(_ id: String) -> Bool {
        discovery.frames[id] != nil
    }

    /// A client at the frame's current Bonjour address, else its last known one.
    func client(for id: String) -> FrameClient? {
        guard let token = Keychain.token(for: id) else { return nil }
        if let d = discovery.frames[id] { return FrameClient(host: d.host, port: d.port, token: token) }
        if let f = frame(id), let host = f.lastHost, let port = f.lastPort { return FrameClient(host: host, port: port, token: token) }
        return nil
    }

    func add(info: FrameInfo, token: String, host: String?, port: Int?) {
        Keychain.setToken(token, for: info.id)
        var f = frame(info.id) ?? PairedFrame(id: info.id, name: info.name)
        f.name = info.name
        f.screen = info.screen
        if let host { f.lastHost = host }
        if let port { f.lastPort = port }
        upsert(f)
    }

    func rename(_ id: String, to name: String) {
        guard var f = frame(id) else { return }
        f.name = name
        upsert(f)
    }

    func remove(_ id: String) {
        Keychain.removeToken(for: id)
        frames.removeAll { $0.id == id }
        save()
    }

    private func upsert(_ f: PairedFrame) {
        if let i = frames.firstIndex(where: { $0.id == f.id }) { frames[i] = f } else { frames.append(f) }
        save()
    }

    private func noteAddresses(_ found: [String: DiscoveredFrame]) {
        var changed = false
        for (i, f) in frames.enumerated() {
            guard let d = found[f.id], d.host != f.lastHost || d.port != f.lastPort else { continue }
            frames[i].lastHost = d.host
            frames[i].lastPort = d.port
            changed = true
        }
        if changed { save() }
    }

    private func save() {
        if let data = try? JSONEncoder().encode(frames) { defaults.set(data, forKey: key) }
    }
}
