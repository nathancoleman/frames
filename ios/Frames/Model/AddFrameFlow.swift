import Foundation
import Observation

/// The server calls the add-frame flow needs. `APIClient` is the real one.
protocol FrameClaiming: Sendable {
    func claimFrame(_ claim: ClaimRequest) async throws -> Frame
    func updateFrame(id: String, _ patch: FramePatch) async throws -> Frame
}

extension APIClient: FrameClaiming {}

/// Time for the flow, so tests can run a 90-second wait instantly.
struct FlowClock: Sendable {
    var now: @Sendable () -> Date
    var sleep: @Sendable (Duration) async throws -> Void

    static let live = FlowClock(now: { Date() }, sleep: { try await Task.sleep(for: $0) })
}

/// The steps of adding a frame: scan its code, join its hotspot, send it the home Wi-Fi, wait for
/// it to come online and claim it, then name it. Views drive it; the clients are injected so tests
/// can run every path with fakes.
@MainActor
@Observable
final class AddFrameFlow {
    enum Step: Equatable {
        case intro
        case scan
        /// Joining the frame's hotspot and reading the networks it can see.
        case joining
        case chooseNetwork
        /// Wi-Fi sent; waiting for the frame to come online and claiming it.
        case connecting
        /// The frame didn't show up; rejoining its hotspot to read why.
        case checking
        case failed
        case name
        case done
    }

    /// Where "Try again" goes after a failure.
    enum RetryPoint: Equatable { case scan, join, network }

    static let defaultName = "Living room"
    static let clockSlack: TimeInterval = 60

    private(set) var step: Step = .intro
    private(set) var code: SetupCode?
    private(set) var networks: [SetupNetwork] = []
    private(set) var failure: String?
    private(set) var retryPoint: RetryPoint = .scan
    private(set) var scanError: String?
    private(set) var frame: Frame?
    private(set) var isSaving = false
    private(set) var saveError: String?
    /// The automatic join failed: offer to join the frame's Wi-Fi in Settings.
    private(set) var canJoinManually = false

    var selectedSSID: String?
    var usesOtherNetwork = false
    var otherSSID = ""
    var password = ""
    var name = AddFrameFlow.defaultName
    var orientation: Orientation = .auto

    @ObservationIgnored private let api: any FrameClaiming
    @ObservationIgnored private let hotspot: any HotspotJoining
    @ObservationIgnored private let makeSetupClient: (SetupCode) -> any FrameSetupClienting
    @ObservationIgnored private let clock: FlowClock
    @ObservationIgnored private let claimTimeout: TimeInterval
    @ObservationIgnored private let directClaimTimeout: TimeInterval
    @ObservationIgnored private let pollInterval: Duration
    @ObservationIgnored private var setup: (any FrameSetupClienting)?
    @ObservationIgnored private var onHotspot = false
    @ObservationIgnored private var cancelled = false

    private var stopped: Bool { cancelled || Task.isCancelled }

    init(api: any FrameClaiming,
         hotspot: any HotspotJoining = HotspotJoiner(),
         makeSetupClient: @escaping (SetupCode) -> any FrameSetupClienting = { FrameSetupClient(claimKey: $0.claimKey) },
         clock: FlowClock = .live,
         claimTimeout: TimeInterval = 90,
         directClaimTimeout: TimeInterval = 30,
         pollInterval: Duration = .seconds(3)) {
        self.api = api
        self.hotspot = hotspot
        self.makeSetupClient = makeSetupClient
        self.clock = clock
        self.claimTimeout = claimTimeout
        self.directClaimTimeout = directClaimTimeout
        self.pollInterval = pollInterval
    }

    /// Progress through the four stages the sheet shows (intro, code, Wi-Fi, name).
    var stage: Int {
        switch step {
        case .intro: 0
        case .scan, .joining: 1
        case .chooseNetwork, .connecting, .checking, .failed: 2
        case .name, .done: 3
        }
    }

    /// True for a frame that's already online (its code has no hotspot): no Wi-Fi steps.
    var claimsDirectly: Bool {
        code != nil && code?.hotspot == nil
    }

    /// The home network the frame should join.
    var targetSSID: String {
        usesOtherNetwork ? otherSSID.trimmingCharacters(in: .whitespaces) : (selectedSSID ?? "")
    }

    var targetIsSecure: Bool {
        usesOtherNetwork || networks.first { $0.ssid == selectedSSID }?.secure != false
    }

    var canConnect: Bool {
        !targetSSID.isEmpty && (!targetIsSecure || password.count >= 8)
    }

    // MARK: Steps

    func begin() {
        step = .scan
        scanError = nil
    }

    /// Handles a scanned or typed code. Returns false (and sets `scanError`) when it isn't one.
    @discardableResult
    func scanned(_ text: String) async -> Bool {
        guard step == .scan else { return false }
        do {
            code = try SetupCode(text)
        } catch {
            scanError = (error as? LocalizedError)?.errorDescription
            return false
        }
        scanError = nil
        if claimsDirectly {
            await claimDirectly()
        } else {
            await joinHotspot()
        }
        return true
    }

    /// A frame that's already online and was removed from its household: claim it straight away.
    func claimDirectly() async {
        guard let code else { step = .scan; return }
        step = .connecting
        failure = nil
        if await pollClaim(code, timeout: directClaimTimeout) == .timedOut, !stopped {
            fail("The frame isn't online. Check that it's plugged in and still shows its code, then scan it again.", retry: .scan)
        }
    }

    func joinHotspot() async {
        guard let code else { step = .scan; return }
        guard let hotspotInfo = code.hotspot else { await claimDirectly(); return }
        step = .joining
        failure = nil
        let setup = makeSetupClient(code)
        self.setup = setup
        do {
            try await hotspot.join(ssid: hotspotInfo.ssid, passphrase: hotspotInfo.passphrase)
            onHotspot = true
            if stopped { await leaveHotspot(); return }
            let setup = try await learnFrame(setup)
            networks = try await loadNetworks(setup)
            if stopped { await leaveHotspot(); return }
            if let selectedSSID, !networks.contains(where: { $0.ssid == selectedSSID }) { self.selectedSSID = nil }
            step = .chooseNetwork
        } catch is CancellationError {
            return
        } catch HotspotError.failed {
            fail("Your iPhone couldn't join the frame's Wi-Fi by itself. Join it in Settings instead, then come back.", retry: .join)
            canJoinManually = true
        } catch let error as HotspotError {
            fail(error.errorDescription ?? "", retry: .join)
        } catch {
            fail("Joined the frame's Wi-Fi, but the frame didn't answer. Check that it still shows “Set up this frame”, then try again.", retry: .join)
        }
    }

    /// Sends the home Wi-Fi to the frame, leaves its hotspot, then claims it once it's online.
    func connect() async {
        guard canConnect, let code, let setup else { return }
        let ssid = targetSSID
        step = .connecting
        failure = nil
        do {
            try await setup.sendWifi(ssid: ssid, password: targetIsSecure ? password : "")
        } catch {
            fail("Couldn't send the Wi-Fi details to the frame. Check that it still shows “Set up this frame”, then try again.", retry: .join)
            return
        }
        await leaveHotspot()

        // A frame the household already has claims at once, online or not, so wait for it to
        // check in after the Wi-Fi was sent. The slack allows for the phone's clock being ahead.
        let sent = clock.now().addingTimeInterval(-Self.clockSlack)
        if await pollClaim(code, timeout: claimTimeout, seenSince: sent) == .timedOut, !stopped {
            await diagnose(ssid: ssid)
        }
    }

    private enum ClaimOutcome { case claimed, failed, timedOut, stopped }

    /// Asks the server to claim the frame until it answers, giving up after `timeout`. 404 means
    /// the frame isn't online yet; network errors mean the iPhone is still switching Wi-Fi.
    private func pollClaim(_ code: SetupCode, timeout: TimeInterval, seenSince: Date? = nil) async -> ClaimOutcome {
        let deadline = clock.now().addingTimeInterval(timeout)
        let claim = ClaimRequest(frameId: code.frameId, claimKey: code.claimKey,
                                 name: cleanName.isEmpty ? Self.defaultName : cleanName, orientation: nil)
        while !stopped {
            do {
                let frame = try await api.claimFrame(claim)
                if let seenSince, (frame.lastSeenAt ?? .distantPast) < seenSince {
                    // Ours already, but it hasn't come online on the new Wi-Fi yet.
                } else {
                    claimed(frame)
                    return .claimed
                }
            } catch APIError.status(401, _) {
                fail("The frame didn't accept its key. Scan the code on its screen again.", retry: .scan)
                return .failed
            } catch APIError.status(409, _) {
                fail("This frame belongs to another household. Remove it from their Frames app first.", retry: .scan)
                return .failed
            } catch APIError.status(429, _) {
                fail("Too many tries with the wrong key. Wait an hour, then scan the code again.", retry: .scan)
                return .failed
            } catch {
                // Not online yet: wait and ask again.
            }
            if clock.now() >= deadline { return .timedOut }
            do { try await clock.sleep(pollInterval) } catch { return .stopped }
        }
        return .stopped
    }

    /// The frame never came online: rejoin its hotspot and read what went wrong.
    private func diagnose(ssid: String) async {
        guard let hotspotInfo = code?.hotspot, let setup else { return }
        step = .checking
        do {
            try await hotspot.join(ssid: hotspotInfo.ssid, passphrase: hotspotInfo.passphrase)
            onHotspot = true
            if stopped { await leaveHotspot(); return }
            let status = try await setup.status()
            if let refreshed = try? await setup.networks(), !refreshed.isEmpty { networks = Self.normalize(refreshed) }
            if let lastError = status.lastError, !lastError.isEmpty {
                fail("The frame couldn't join “\(ssid)”: \(lastError)", retry: .network)
            } else {
                fail("The frame didn't come online on “\(ssid)”. Check the password and that the network is 2.4 GHz.", retry: .network)
            }
        } catch {
            await leaveHotspot()
            fail("The frame didn't come online. If it shows “Set up this frame” again, try again; otherwise unplug it, plug it back in and start over.", retry: .join)
        }
    }

    /// The person joined the frame's Wi-Fi in Settings: carry on from there.
    func joinedManually() async {
        guard let code, code.hotspot != nil else { return }
        step = .joining
        failure = nil
        canJoinManually = false
        do {
            let setup = try await learnFrame(self.setup ?? makeSetupClient(code))
            networks = try await loadNetworks(setup)
            if stopped { return }
            step = .chooseNetwork
        } catch is CancellationError {
            return
        } catch {
            fail("The frame didn't answer. Check that Settings › Wi-Fi shows “\(code.hotspot?.ssid ?? "the frame")” as connected, then try again.", retry: .join)
            canJoinManually = true
        }
    }

    func retry() async {
        failure = nil
        canJoinManually = false
        switch retryPoint {
        case .scan:
            await leaveHotspot()
            code = nil
            setup = nil
            begin()
        case .join:
            await joinHotspot() // claims directly when the code has no hotspot
        case .network:
            step = .chooseNetwork
        }
    }

    /// Saves the name and orientation if they changed since the claim.
    func finish() async -> Frame? {
        guard let frame else { return nil }
        var patch = FramePatch()
        if !cleanName.isEmpty, cleanName != frame.name { patch.name = cleanName }
        if orientation != frame.orientation { patch.orientation = orientation }
        guard patch != FramePatch() else {
            step = .done
            return frame
        }
        isSaving = true
        saveError = nil
        defer { isSaving = false }
        do {
            let saved = try await api.updateFrame(id: frame.id, patch)
            self.frame = saved
            step = .done
            return saved
        } catch {
            saveError = AppModel.message(for: error)
            return nil
        }
    }

    /// Leaves the hotspot if the sheet closes part way through.
    func cancel() async {
        cancelled = true
        await leaveHotspot()
    }

    // MARK: Helpers

    private var cleanName: String {
        name.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func claimed(_ frame: Frame) {
        self.frame = frame
        name = frame.name.isEmpty ? Self.defaultName : frame.name
        orientation = frame.orientation == .auto && !frame.hasMotionSensor ? .landscape : frame.orientation
        step = .name
    }

    private func fail(_ message: String, retry: RetryPoint) {
        failure = message
        retryPoint = retry
        step = .failed
    }

    private func leaveHotspot() async {
        guard onHotspot, let ssid = code?.hotspot?.ssid else { return }
        onHotspot = false
        await hotspot.leave(ssid: ssid)
    }

    /// One row per network name, strongest first.
    static func normalize(_ list: [SetupNetwork]) -> [SetupNetwork] {
        var best: [String: SetupNetwork] = [:]
        for network in list where !network.ssid.isEmpty {
            if (best[network.ssid]?.signal ?? -1) < network.signal { best[network.ssid] = network }
        }
        return best.values.sorted {
            $0.signal != $1.signal ? $0.signal > $1.signal : $0.ssid.localizedStandardCompare($1.ssid) == .orderedAscending
        }
    }

    /// A Wi-Fi code doesn't say which frame it is: ask the frame, then talk to it with its key.
    private func learnFrame(_ setup: any FrameSetupClienting) async throws -> any FrameSetupClienting {
        guard let code, !code.knowsFrame else {
            self.setup = setup
            return setup
        }
        var lastError: Error = APIError.invalidResponse
        for attempt in 0..<8 {
            do {
                let keys = try await setup.frameKeys()
                guard SetupCode.isBase32(keys.frameId, length: SetupCode.frameIdLength),
                      SetupCode.isBase32(keys.claimKey, length: SetupCode.claimKeyLength) else { throw APIError.invalidResponse }
                let known = SetupCode(frameId: keys.frameId, claimKey: keys.claimKey, hotspot: code.hotspot)
                self.code = known
                let keyed = makeSetupClient(known)
                self.setup = keyed
                return keyed
            } catch {
                lastError = error
                if attempt < 7 { try await clock.sleep(.seconds(1)) }
            }
        }
        throw lastError
    }

    /// The frame's web server can take a moment to answer after the iPhone joins its hotspot.
    private func loadNetworks(_ setup: any FrameSetupClienting) async throws -> [SetupNetwork] {
        var lastError: Error = APIError.invalidResponse
        for attempt in 0..<8 {
            do {
                return Self.normalize(try await setup.networks())
            } catch {
                lastError = error
                if attempt < 7 { try await clock.sleep(.seconds(1)) }
            }
        }
        throw lastError
    }
}
