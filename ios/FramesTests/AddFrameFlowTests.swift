import XCTest
@testable import Frames

// MARK: Fakes

final class FakeHotspot: HotspotJoining, @unchecked Sendable {
    private let lock = NSLock()
    private var _joins: [String] = []
    private var _leaves: [String] = []
    var joinError: Error?
    /// Fails joins after the first one (the frame dropped its hotspot for good).
    var failRejoin = false

    var joins: [String] { lock.withLock { _joins } }
    var leaves: [String] { lock.withLock { _leaves } }

    func join(ssid: String, passphrase: String) async throws {
        let count = lock.withLock { _joins.append(ssid); return _joins.count }
        if let joinError { throw joinError }
        if failRejoin, count > 1 { throw HotspotError.failed }
    }

    func leave(ssid: String) async {
        lock.withLock { _leaves.append(ssid) }
    }
}

final class FakeSetup: FrameSetupClienting, @unchecked Sendable {
    var networkList: [SetupNetwork] = [
        SetupNetwork(ssid: "Coleman Home", signal: 2, secure: true),
        SetupNetwork(ssid: "Coleman IoT", signal: 4, secure: true),
        SetupNetwork(ssid: "Coleman IoT", signal: 1, secure: true),
        SetupNetwork(ssid: "Cafe", signal: 3, secure: false),
    ]
    var networkFailures = 0
    var statusResult: Result<SetupStatus, Error> = .success(SetupStatus(mode: "setup", lastError: nil))
    private(set) var wifi: [(ssid: String, password: String)] = []

    var keys = FrameKeys(frameId: "FRAMEAAAABBBB234", claimKey: "CLAIMKEYAAAABBBBCCCCDDDD23")
    private(set) var keyRequests = 0

    func frameKeys() async throws -> FrameKeys {
        keyRequests += 1
        return keys
    }

    func info() async throws -> SetupInfo { SetupInfo(frameId: "FRAMEAAAABBBB234") }

    func networks() async throws -> [SetupNetwork] {
        if networkFailures > 0 {
            networkFailures -= 1
            throw URLError(.cannotConnectToHost)
        }
        return networkList
    }

    func sendWifi(ssid: String, password: String) async throws {
        wifi.append((ssid, password))
    }

    func status() async throws -> SetupStatus { try statusResult.get() }
}

final class FakeClaimer: FrameClaiming, @unchecked Sendable {
    /// Answers for successive claim calls; the last one repeats.
    var claimAnswers: [Result<Frame, Error>] = [.failure(APIError.status(404, "not checked in"))]
    private(set) var claims: [ClaimRequest] = []
    private(set) var patches: [FramePatch] = []

    func claimFrame(_ claim: ClaimRequest) async throws -> Frame {
        claims.append(claim)
        let answer = claimAnswers.count > 1 ? claimAnswers.removeFirst() : claimAnswers[0]
        return try answer.get()
    }

    func updateFrame(id: String, _ patch: FramePatch) async throws -> Frame {
        patches.append(patch)
        var frame = Frame(id: id, name: patch.name ?? "Living room", orientation: patch.orientation ?? .landscape)
        frame.hasMotionSensor = true
        return frame
    }
}

/// A clock whose sleeps move time forward instantly.
final class TestClock: @unchecked Sendable {
    private let lock = NSLock()
    private var current = Date(timeIntervalSince1970: 1_000_000)

    var now: Date { lock.withLock { current } }

    var flowClock: FlowClock {
        FlowClock(now: { self.now }, sleep: { duration in
            let seconds = Double(duration.components.seconds) + Double(duration.components.attoseconds) / 1e18
            self.lock.withLock { self.current.addTimeInterval(seconds) }
            await Task.yield()
        })
    }
}

// MARK: Tests

@MainActor
final class AddFrameFlowTests: XCTestCase {
    private let qr = "frames://setup?id=FRAMEAAAABBBB234&ssid=Frame-7Q2C&pass=hotspot-pass&key=CLAIMKEYAAAABBBBCCCCDDDD23"

    private var hotspot: FakeHotspot!
    private var setup: FakeSetup!
    private var claimer: FakeClaimer!
    private var clock: TestClock!

    override func setUp() async throws {
        hotspot = FakeHotspot()
        setup = FakeSetup()
        claimer = FakeClaimer()
        clock = TestClock()
    }

    private func makeFlow() -> AddFrameFlow {
        let setup = self.setup!
        return AddFrameFlow(api: claimer, hotspot: hotspot, makeSetupClient: { _ in setup },
                            clock: clock.flowClock, claimTimeout: 90, pollInterval: .seconds(3))
    }

    func testSuccessPathClaimsAndNames() async {
        let flow = makeFlow()
        XCTAssertEqual(flow.step, .intro)
        XCTAssertEqual(flow.stage, 0)
        flow.begin()
        XCTAssertEqual(flow.step, .scan)

        setup.networkFailures = 2 // the frame's server takes a moment after the join
        let ok = await flow.scanned(qr)
        XCTAssertTrue(ok)
        XCTAssertEqual(flow.code?.frameId, "FRAMEAAAABBBB234")
        XCTAssertEqual(hotspot.joins, ["Frame-7Q2C"])
        XCTAssertEqual(flow.step, .chooseNetwork)
        XCTAssertEqual(flow.stage, 2)
        XCTAssertEqual(flow.networks.map(\.ssid), ["Coleman IoT", "Cafe", "Coleman Home"], "deduped, strongest first")

        XCTAssertFalse(flow.canConnect)
        flow.selectedSSID = "Coleman IoT"
        flow.password = "short"
        XCTAssertFalse(flow.canConnect, "WPA2 passwords are at least 8 characters")
        flow.password = "hunter2hunter2"
        XCTAssertTrue(flow.canConnect)

        var frame = Frame(id: "FRAMEAAAABBBB234", name: "Living room")
        frame.hasMotionSensor = true
        frame.lastSeenAt = clock.now
        claimer.claimAnswers = [
            .failure(APIError.status(404, nil)),
            .failure(URLError(.notConnectedToInternet)), // phone still switching networks
            .success(frame),
        ]
        await flow.connect()

        XCTAssertEqual(setup.wifi.first?.ssid, "Coleman IoT")
        XCTAssertEqual(setup.wifi.first?.password, "hunter2hunter2")
        XCTAssertEqual(hotspot.leaves, ["Frame-7Q2C"], "leaves the hotspot after sending Wi-Fi")
        XCTAssertEqual(claimer.claims.count, 3)
        XCTAssertEqual(claimer.claims.first, ClaimRequest(frameId: "FRAMEAAAABBBB234", claimKey: "CLAIMKEYAAAABBBBCCCCDDDD23", name: "Living room", orientation: nil))
        XCTAssertEqual(flow.step, .name)
        XCTAssertEqual(flow.stage, 3)
        XCTAssertEqual(flow.name, "Living room")

        flow.name = "  Kitchen "
        flow.orientation = .auto
        let saved = await flow.finish()
        XCTAssertEqual(claimer.patches, [FramePatch(name: "Kitchen", orientation: .auto)])
        XCTAssertEqual(saved?.name, "Kitchen")
        XCTAssertEqual(flow.step, .done)
    }

    func testNewFrameWithMotionSensorStartsOnAuto() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Cafe"
        var frame = Frame(id: "FRAMEAAAABBBB234", name: "Living room")
        frame.hasMotionSensor = true
        frame.orientation = .auto // what the server picks when the claim names no orientation
        frame.lastSeenAt = clock.now
        claimer.claimAnswers = [.success(frame)]
        await flow.connect()
        XCTAssertNil(claimer.claims.first?.orientation, "the claim leaves orientation to the server")
        XCTAssertEqual(flow.orientation, .auto)
        _ = await flow.finish()
        XCTAssertEqual(claimer.patches, [], "keeping Auto needs no patch")
    }

    func testFinishWithoutChangesSkipsPatch() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Cafe" // open network: no password needed
        XCTAssertTrue(flow.canConnect)
        claimer.claimAnswers = [.success(Frame(id: "FRAMEAAAABBBB234", name: "Living room", lastSeenAt: clock.now))]
        await flow.connect()
        XCTAssertEqual(setup.wifi.first?.password, "")
        let frame = await flow.finish()
        XCTAssertEqual(frame?.id, "FRAMEAAAABBBB234")
        XCTAssertTrue(claimer.patches.isEmpty)
        XCTAssertEqual(flow.step, .done)
    }

    func testWrongNetworkShowsFramesLastError() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.usesOtherNetwork = true
        flow.otherSSID = " Coleman 5G "
        flow.password = "hunter2hunter2"
        setup.statusResult = .success(SetupStatus(mode: "setup", lastError: "wrong password"))
        claimer.claimAnswers = [.failure(APIError.status(404, nil))]

        await flow.connect()

        XCTAssertEqual(setup.wifi.first?.ssid, "Coleman 5G")
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .network)
        XCTAssertEqual(flow.failure, "The frame couldn't join “Coleman 5G”: wrong password")
        XCTAssertEqual(hotspot.joins, ["Frame-7Q2C", "Frame-7Q2C"], "rejoins the hotspot to read the error")
        XCTAssertGreaterThanOrEqual(clock.now.timeIntervalSince1970 - 1_000_000, 90, "waited the full 90 s")

        await flow.retry()
        XCTAssertEqual(flow.step, .chooseNetwork)
        XCTAssertEqual(flow.otherSSID, " Coleman 5G ", "keeps what was typed")
    }

    func testClaimTimeoutWhenFrameIsGone() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Coleman IoT"
        flow.password = "hunter2hunter2"
        hotspot.failRejoin = true
        claimer.claimAnswers = [.failure(APIError.status(404, nil))]

        await flow.connect()

        // 90 s at one claim every 3 s: the first try plus 30 more.
        XCTAssertEqual(claimer.claims.count, 31)
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .join)
        XCTAssertTrue(flow.failure?.hasPrefix("The frame didn't come online.") == true, flow.failure ?? "")

        hotspot.failRejoin = false
        await flow.retry()
        XCTAssertEqual(flow.step, .chooseNetwork)
    }

    func testTimeoutWithoutLastErrorSuggestsChecks() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Coleman Home"
        flow.password = "hunter2hunter2"
        await flow.connect()
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .network)
        XCTAssertEqual(flow.failure, "The frame didn't come online on “Coleman Home”. Check the password and that the network is 2.4 GHz.")
    }

    func testWrongClaimKeyAndOtherHousehold() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Cafe"
        claimer.claimAnswers = [.failure(APIError.status(401, "wrong key"))]
        await flow.connect()
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .scan)
        await flow.retry()
        XCTAssertEqual(flow.step, .scan)
        XCTAssertNil(flow.code)

        await flow.scanned(qr)
        flow.selectedSSID = "Cafe"
        claimer.claimAnswers = [.failure(APIError.status(409, nil))]
        await flow.connect()
        XCTAssertEqual(flow.failure, "This frame belongs to another household. Remove it from their Frames app first.")
    }

    func testBadCodeStaysOnScan() async {
        let flow = makeFlow()
        flow.begin()
        let ok = await flow.scanned("https://example.com")
        XCTAssertFalse(ok)
        XCTAssertEqual(flow.step, .scan)
        XCTAssertNotNil(flow.scanError)
        XCTAssertTrue(hotspot.joins.isEmpty)
    }

    /// A frame already in the household claims at once, even while it's still offline: wait for it
    /// to check in on the new Wi-Fi before saying it's online.
    func testSetUpAgainWaitsForTheFrameToCheckIn() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Cafe"
        let stale = Frame(id: "FRAMEAAAABBBB234", name: "Kitchen", lastSeenAt: clock.now.addingTimeInterval(-3_600))
        let fresh = Frame(id: "FRAMEAAAABBBB234", name: "Kitchen", lastSeenAt: clock.now.addingTimeInterval(20))
        claimer.claimAnswers = [.success(stale), .success(stale), .success(fresh)]
        await flow.connect()
        XCTAssertEqual(claimer.claims.count, 3)
        XCTAssertEqual(flow.step, .name)
        XCTAssertEqual(flow.name, "Kitchen")
    }

    func testSetUpAgainTimesOutWhenTheFrameNeverChecksIn() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        flow.selectedSSID = "Cafe"
        claimer.claimAnswers = [.success(Frame(id: "FRAMEAAAABBBB234", name: "Kitchen", lastSeenAt: clock.now.addingTimeInterval(-3_600)))]
        setup.statusResult = .success(SetupStatus(mode: "setup", lastError: "Joined Cafe, but couldn't reach the internet."))
        await flow.connect()
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .network)
        XCTAssertTrue(flow.failure?.contains("couldn't reach the internet") == true)
    }

    func testAutomaticJoinFailsSoJoinInSettings() async {
        hotspot.joinError = HotspotError.failed
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        XCTAssertEqual(flow.step, .failed)
        XCTAssertTrue(flow.canJoinManually)

        // Joined Frame-7Q2C in Settings.
        await flow.joinedManually()
        XCTAssertEqual(flow.step, .chooseNetwork)
        XCTAssertFalse(flow.canJoinManually)
        flow.selectedSSID = "Cafe"
        claimer.claimAnswers = [.success(Frame(id: "FRAMEAAAABBBB234", name: "Living room", lastSeenAt: clock.now))]
        await flow.connect()
        XCTAssertEqual(setup.wifi.first?.ssid, "Cafe")
        XCTAssertEqual(flow.step, .name)
    }

    func testJoinedInSettingsButFrameDoesNotAnswer() async {
        hotspot.joinError = HotspotError.failed
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        setup.networkFailures = 100
        await flow.joinedManually()
        XCTAssertEqual(flow.step, .failed)
        XCTAssertTrue(flow.canJoinManually, "still offers Settings")
    }

    /// Today's frames show a plain Wi-Fi code: the app joins, then asks the frame who it is.
    func testWiFiCodeLearnsTheFrameAfterJoining() async {
        let flow = makeFlow()
        flow.begin()
        let ok = await flow.scanned("WIFI:T:WPA;S:Frame-7Q2C;P:abcd2345;;")
        XCTAssertTrue(ok)
        XCTAssertEqual(hotspot.joins, ["Frame-7Q2C"])
        XCTAssertEqual(setup.keyRequests, 1)
        XCTAssertEqual(flow.code?.frameId, "FRAMEAAAABBBB234")
        XCTAssertEqual(flow.code?.claimKey, "CLAIMKEYAAAABBBBCCCCDDDD23")
        XCTAssertEqual(flow.step, .chooseNetwork)

        flow.selectedSSID = "Cafe"
        claimer.claimAnswers = [.success(Frame(id: "FRAMEAAAABBBB234", name: "Living room", lastSeenAt: clock.now))]
        await flow.connect()
        XCTAssertEqual(claimer.claims.first?.frameId, "FRAMEAAAABBBB234")
        XCTAssertEqual(claimer.claims.first?.claimKey, "CLAIMKEYAAAABBBBCCCCDDDD23")
        XCTAssertEqual(flow.step, .name)
    }

    func testWiFiCodeFromSomethingThatIsNotAFrame() async {
        setup.keys = FrameKeys(frameId: "nope", claimKey: "nope")
        let flow = makeFlow()
        flow.begin()
        await flow.scanned("WIFI:T:WPA;S:Frame-7Q2C;P:abcd2345;;")
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .join)
    }

    func testHotspotDeclinedOffersRetry() async {
        hotspot.joinError = HotspotError.cancelled
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .join)
        XCTAssertEqual(flow.failure, HotspotError.cancelled.errorDescription)

        hotspot.joinError = nil
        await flow.retry()
        XCTAssertEqual(flow.step, .chooseNetwork)
    }

    func testCancelLeavesHotspot() async {
        let flow = makeFlow()
        flow.begin()
        await flow.scanned(qr)
        await flow.cancel()
        XCTAssertEqual(hotspot.leaves, ["Frame-7Q2C"])
        await flow.cancel()
        XCTAssertEqual(hotspot.leaves.count, 1, "leaves once")
    }
}

@MainActor
final class DirectClaimTests: XCTestCase {
    /// A frame that's online but was removed from its household shows a code with no hotspot.
    func testCodeWithoutHotspotSkipsWifiAndClaims() async {
        let hotspot = FakeHotspot()
        let setup = FakeSetup()
        let claimer = FakeClaimer()
        let clock = TestClock()
        claimer.claimAnswers = [.failure(APIError.status(404, "not yet")), .success(Frame(id: "ABCDEFGH234567QR", name: "Living room"))]
        var setupClientsMade = 0
        let flow = AddFrameFlow(api: claimer, hotspot: hotspot, makeSetupClient: { _ in setupClientsMade += 1; return setup },
                                clock: clock.flowClock, claimTimeout: 90, directClaimTimeout: 30, pollInterval: .seconds(3))
        flow.begin()
        let ok = await flow.scanned("frames://setup?id=abcdefgh234567qr&key=mfrggzdfmztwq2lknnwg23tpob")

        XCTAssertTrue(ok)
        XCTAssertTrue(flow.claimsDirectly)
        XCTAssertEqual(flow.step, .name, "straight to naming")
        XCTAssertTrue(hotspot.joins.isEmpty, "no hotspot to join")
        XCTAssertEqual(setupClientsMade, 0, "never talks to the frame's setup server")
        XCTAssertTrue(setup.wifi.isEmpty)
        XCTAssertEqual(claimer.claims.count, 2)
        XCTAssertEqual(claimer.claims.last?.frameId, "abcdefgh234567qr", "sent as scanned")
        XCTAssertEqual(claimer.claims.last?.claimKey, "mfrggzdfmztwq2lknnwg23tpob")

        let frame = await flow.finish()
        XCTAssertEqual(frame?.id, "ABCDEFGH234567QR")
        XCTAssertEqual(flow.step, .done)
    }

    func testDirectClaimGivesUpWhenTheFrameIsOffline() async {
        let hotspot = FakeHotspot()
        let claimer = FakeClaimer() // 404 forever
        let clock = TestClock()
        let flow = AddFrameFlow(api: claimer, hotspot: hotspot, makeSetupClient: { _ in FakeSetup() },
                                clock: clock.flowClock, claimTimeout: 90, directClaimTimeout: 30, pollInterval: .seconds(3))
        flow.begin()
        await flow.scanned("frames://setup?id=ABCDEFGH234567QR&key=MFRGGZDFMZTWQ2LKNNWG23TPOB")

        XCTAssertEqual(flow.step, .failed)
        XCTAssertEqual(flow.retryPoint, .scan)
        XCTAssertNotNil(flow.failure)
        XCTAssertTrue(hotspot.joins.isEmpty)
        XCTAssertEqual(claimer.claims.count, 11, "every 3 s for 30 s")
    }
}

// MARK: QR codes

final class SetupCodeTests: XCTestCase {
    private let id = "ABCDEFGH234567QR"
    private let key = "MFRGGZDFMZTWQ2LKNNWG23TPOB"

    func testParsesSetupCode() throws {
        let code = try SetupCode("frames://setup?id=\(id)&ssid=Frame-7Q2C&pass=abc%20def%26g&key=\(key)")
        XCTAssertEqual(code, SetupCode(frameId: id, ssid: "Frame-7Q2C", passphrase: "abc def&g", claimKey: key))
        XCTAssertEqual(code.hotspot, SetupCode.Hotspot(ssid: "Frame-7Q2C", passphrase: "abc def&g"))
    }

    func testParsesWiFiCode() throws {
        let code = try SetupCode("WIFI:T:WPA;S:Frame-7Q2C;P:ab\\;c\\:d\\\\e;;")
        XCTAssertFalse(code.knowsFrame)
        XCTAssertEqual(code.hotspot, SetupCode.Hotspot(ssid: "Frame-7Q2C", passphrase: "ab;c:d\\e"))
        XCTAssertEqual(try SetupCode("wifi:S:Frame-ABCD;T:WPA;P:abcd2345;;").hotspot?.ssid, "Frame-ABCD", "any order and case")
    }

    func testRejectsOtherNetworksWiFiCodes() {
        for text in ["WIFI:T:WPA;S:Coleman Home;P:hunter2hunter2;;", "WIFI:T:nopass;S:Frame-7Q2C;;", "WIFI:;;"] {
            XCTAssertThrowsError(try SetupCode(text), text)
        }
    }

    func testParsesCodeWithoutHotspot() throws {
        let code = try SetupCode("frames://setup?id=\(id)&key=\(key)")
        XCTAssertEqual(code, SetupCode(frameId: id, claimKey: key))
        XCTAssertNil(code.hotspot)
    }

    func testAcceptsAnyCaseButKeepsItAsScanned() throws {
        let code = try SetupCode("frames://setup?id=abcdefgh234567qr&key=MfRgGzDfMzTwQ2lKnNwG23TpOb")
        XCTAssertEqual(code.frameId, "abcdefgh234567qr")
        XCTAssertEqual(code.claimKey, "MfRgGzDfMzTwQ2lKnNwG23TpOb")
    }

    func testIgnoresOrderCaseAndWhitespace() throws {
        let code = try SetupCode("  FRAMES://Setup?key=\(key)&pass=p4ssw0rd&ssid=Frame-AB12&id=\(id)\n")
        XCTAssertEqual(code.frameId, id)
        XCTAssertEqual(code.hotspot?.ssid, "Frame-AB12")
        XCTAssertEqual(code.hotspot?.passphrase, "p4ssw0rd")
        XCTAssertEqual(code.claimKey, key)
    }

    func testRejectsOtherCodes() {
        for text in [
            "https://frames.nathancoleman.dev/setup?id=\(id)&ssid=s&pass=p&key=\(key)",
            "frames://pair?id=\(id)&ssid=s&pass=p&key=\(key)",
            "frames://setup?id=\(id)&ssid=s&pass=p",
            "frames://setup?id=\(id)&ssid=&pass=p&key=\(key)", // half a hotspot
            "frames://setup?id=\(id)&ssid=s&key=\(key)",
            "frames://setup?id=f1&key=\(key)", // id too short
            "frames://setup?id=ABCDEFGH23456781&key=\(key)", // 8 and 1 aren't base32
            "frames://setup?id=\(id)&key=\(key)====", // padding
            "frames://setup?id=\(id)&key=MFRGGZDF",
            "hello",
            "",
        ] {
            XCTAssertThrowsError(try SetupCode(text), text) { error in
                XCTAssertEqual(error as? SetupCode.ParseError, .notASetupCode)
            }
        }
    }

    func testSetupClientSendsClaimKey() async throws {
        StubURLProtocol.reset { request in
            switch request.url?.path {
            case "/setup/v1/networks": .json(#"{"networks":[{"ssid":"Home","signal":3,"secure":true}]}"#)
            case "/setup/v1/status": .json(#"{"mode":"setup","lastError":"wrong password"}"#)
            default: StubURLProtocol.Response(status: 202)
            }
        }
        let client = FrameSetupClient(baseURL: URL(string: "http://192.168.43.1:8080")!, claimKey: "KEY", session: StubURLProtocol.session())
        let networks = try await client.networks()
        try await client.sendWifi(ssid: "Home", password: "hunter2hunter2")
        let status = try await client.status()

        XCTAssertEqual(networks, [SetupNetwork(ssid: "Home", signal: 3, secure: true)])
        XCTAssertEqual(status.lastError, "wrong password")
        let sent = StubURLProtocol.requests
        XCTAssertEqual(sent.map { $0.request.value(forHTTPHeaderField: "X-Claim-Key") }, ["KEY", "KEY", "KEY"])
        XCTAssertEqual(sent[1].request.url?.absoluteString, "http://192.168.43.1:8080/setup/v1/wifi")
        XCTAssertEqual(sent[1].request.httpMethod, "POST")
        XCTAssertEqual(sent[1].json?["ssid"] as? String, "Home")
        XCTAssertEqual(sent[1].json?["password"] as? String, "hunter2hunter2")
    }
}
