import Foundation
import Network
import Observation

/// A frame seen on the local network over Bonjour (_frame._tcp, TXT id=<frame id>).
struct DiscoveredFrame: Identifiable, Equatable, Sendable {
    var id: String
    var name: String
    var host: String
    var port: Int
}

/// Browses for frames and resolves each to an IPv4 address and port.
@MainActor
@Observable
final class Discovery {
    private(set) var frames: [String: DiscoveredFrame] = [:] {
        didSet { onChange?(frames) }
    }
    @ObservationIgnored var onChange: (([String: DiscoveredFrame]) -> Void)?
    private(set) var isBrowsing = false
    private var browser: NWBrowser?
    private var resolving: [String: NWConnection] = [:]

    func start() {
        guard browser == nil else { return }
        let params = NWParameters()
        params.includePeerToPeer = false
        let b = NWBrowser(for: .bonjourWithTXTRecord(type: "_frame._tcp", domain: nil), using: params)
        b.browseResultsChangedHandler = { [weak self] results, _ in
            Task { @MainActor in self?.update(results) }
        }
        b.stateUpdateHandler = { [weak self] state in
            Task { @MainActor in
                if case .failed = state { self?.restart() }
            }
        }
        b.start(queue: .main)
        browser = b
        isBrowsing = true
    }

    func stop() {
        browser?.cancel()
        browser = nil
        resolving.values.forEach { $0.cancel() }
        resolving = [:]
        isBrowsing = false
    }

    /// Network changes (e.g. leaving a frame's hotspot) can leave the browser stale; start fresh.
    func restart() {
        stop()
        frames = [:]
        start()
    }

    private func update(_ results: Set<NWBrowser.Result>) {
        var seen = Set<String>()
        for r in results {
            guard case let .service(name, _, _, _) = r.endpoint else { continue }
            var id: String?
            if case let .bonjour(txt) = r.metadata { id = txt["id"] }
            guard let id else { continue }
            seen.insert(id)
            if frames[id]?.name != name || frames[id] == nil { resolve(r.endpoint, id: id, name: name) }
        }
        for id in frames.keys where !seen.contains(id) { frames[id] = nil }
    }

    private func resolve(_ endpoint: NWEndpoint, id: String, name: String) {
        resolving[id]?.cancel()
        let params = NWParameters.tcp
        if let ip = params.defaultProtocolStack.internetProtocol as? NWProtocolIP.Options {
            ip.version = .v4
        }
        let c = NWConnection(to: endpoint, using: params)
        c.stateUpdateHandler = { [weak self] state in
            Task { @MainActor in
                guard let self else { return }
                switch state {
                case .ready:
                    if case let .hostPort(host, port) = c.currentPath?.remoteEndpoint {
                        var h = "\(host)"
                        if let pct = h.firstIndex(of: "%") { h = String(h[..<pct]) }
                        self.frames[id] = DiscoveredFrame(id: id, name: name, host: h, port: Int(port.rawValue))
                    }
                    c.cancel()
                    self.resolving[id] = nil
                case .failed, .cancelled:
                    self.resolving[id] = nil
                default:
                    break
                }
            }
        }
        resolving[id] = c
        c.start(queue: .main)
    }

    /// Waits until a frame with this id shows up, or the timeout passes.
    func waitFor(id: String, timeout: Duration) async -> DiscoveredFrame? {
        let deadline = ContinuousClock.now + timeout
        var lastRestart = ContinuousClock.now
        while ContinuousClock.now < deadline {
            if let f = frames[id] { return f }
            if ContinuousClock.now - lastRestart > .seconds(15) {
                restart()
                lastRestart = .now
            }
            try? await Task.sleep(for: .milliseconds(500))
            if Task.isCancelled { return nil }
        }
        return frames[id]
    }
}
