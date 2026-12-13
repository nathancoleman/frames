import XCTest
@testable import Frames

final class APIClientTests: XCTestCase {
    private let base = URL(string: "https://frames.test")!

    private func client(token: String? = "tok123", onUnauthorized: @escaping @Sendable () -> Void = {}) -> APIClient {
        APIClient(baseURL: base, session: StubURLProtocol.session(), token: { token }, onUnauthorized: onUnauthorized)
    }

    private static let frameJSON = """
    {"id":"f1","name":"Kitchen","orientation":"portrait","intervalSeconds":300,
     "nightOff":{"start":"22:00","end":"07:00"},"awake":true,"online":true,
     "lastSeenAt":"2026-12-13T18:04:05.123456Z","albumIds":["a1","a2"],
     "current":{"photoId":"p9","albumId":"a1"},"model":"FR-10","screen":{"width":1280,"height":800},
     "hasMotionSensor":true}
    """

    // MARK: Auth

    func testSignInPostsIdentityTokenWithoutBearer() async throws {
        StubURLProtocol.reset { _ in
            .json(#"{"token":"s1","user":{"id":"u1","name":"Nathan","email":"n@example.com"},"household":{"id":"h1","name":"Home"}}"#)
        }
        let auth = try await client(token: nil).signInWithApple(identityToken: "jwt", name: "Nathan Coleman")
        XCTAssertEqual(auth.token, "s1")
        XCTAssertEqual(auth.user.name, "Nathan")
        XCTAssertEqual(auth.household.id, "h1")

        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "POST")
        XCTAssertEqual(sent.request.url?.absoluteString, "https://frames.test/api/auth/apple")
        XCTAssertNil(sent.request.value(forHTTPHeaderField: "Authorization"))
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "Content-Type"), "application/json")
        XCTAssertEqual(sent.json?["identityToken"] as? String, "jwt")
        XCTAssertEqual(sent.json?["name"] as? String, "Nathan Coleman")
    }

    func testSignInForbiddenIs403() async {
        StubURLProtocol.reset { _ in .json(#"{"error":"account not allowed"}"#, status: 403) }
        do {
            _ = try await client(token: nil).signInWithApple(identityToken: "jwt", name: nil)
            XCTFail("expected 403")
        } catch {
            XCTAssertEqual(error as? APIError, .status(403, "account not allowed"))
            XCTAssertEqual((error as? APIError)?.errorDescription, "Account not allowed")
        }
        XCTAssertNil(StubURLProtocol.requests.first?.json?["name"] as? String)
    }

    func testMeDecodesNotifyAndDefaultsWhenMissing() async throws {
        StubURLProtocol.reset { _ in
            .json(#"{"user":{"id":"u1","name":"Katherine"},"household":{"id":"h1","name":"Home"},"notify":{"touched":false,"moved":true,"offline":false}}"#)
        }
        let me = try await client().me()
        XCTAssertEqual(me.notify, NotifySettings(touched: false, moved: true, offline: false))
        XCTAssertEqual(StubURLProtocol.requests.first?.request.value(forHTTPHeaderField: "Authorization"), "Bearer tok123")

        StubURLProtocol.reset { _ in .json(#"{"user":{"id":"u1","name":"Katherine"},"household":{"id":"h1","name":"Home"}}"#) }
        let bare = try await client().me()
        XCTAssertEqual(bare.notify, .allOn)
    }

    func testUpdateNotifyPatchesMe() async throws {
        StubURLProtocol.reset { _ in .json("{}") }
        try await client().updateNotify(NotifySettings(touched: true, moved: false, offline: true))
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "PATCH")
        XCTAssertEqual(sent.request.url?.path, "/api/me")
        let notify = try XCTUnwrap(sent.json?["notify"] as? [String: Bool])
        XCTAssertEqual(notify, ["touched": true, "moved": false, "offline": true])
    }

    func testDevicesAndSignOut() async throws {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 204) }
        let api = client()
        try await api.registerDevice(apnsToken: "abcd01", environment: "sandbox")
        try await api.unregisterDevice(apnsToken: "abcd01")
        try await api.signOut()
        let sent = StubURLProtocol.requests
        XCTAssertEqual(sent.map { $0.request.httpMethod ?? "" }, ["POST", "DELETE", "POST"])
        XCTAssertEqual(sent.map { $0.request.url?.path ?? "" }, ["/api/devices", "/api/devices/abcd01", "/api/auth/signout"])
        XCTAssertEqual(sent[0].json?["apnsToken"] as? String, "abcd01")
        XCTAssertEqual(sent[0].json?["environment"] as? String, "sandbox")
    }

    func testUnauthorizedEndsSessionButWrongClaimKeyDoesNot() async {
        let calls = Counter()
        let api = client(onUnauthorized: { calls.increment() })
        StubURLProtocol.reset { _ in .json(#"{"error":"bad session"}"#, status: 401) }
        _ = try? await api.frames()
        XCTAssertEqual(calls.value, 1)
        _ = try? await api.claimFrame(ClaimRequest(frameId: "f1", claimKey: "K", name: "Den", orientation: .landscape))
        XCTAssertEqual(calls.value, 1, "a 401 from claim means a wrong claim key")
    }

    func testNotSignedInThrowsWithoutSending() async {
        StubURLProtocol.reset { _ in .json("{}") }
        do {
            _ = try await client(token: nil).frames()
            XCTFail("expected notSignedIn")
        } catch {
            XCTAssertEqual(error as? APIError, .notSignedIn)
        }
        XCTAssertTrue(StubURLProtocol.requests.isEmpty)
    }

    // MARK: Frames

    func testFramesDecodeEveryField() async throws {
        StubURLProtocol.reset { _ in .json(#"{"frames":[\#(Self.frameJSON),{"id":"f2","name":"Hall","online":false,"lastSeenAt":"2026-12-13T08:00:00Z"}]}"#) }
        let frames = try await client().frames()
        XCTAssertEqual(frames.count, 2)
        let f = frames[0]
        XCTAssertEqual(f.orientation, .portrait)
        XCTAssertEqual(f.intervalSeconds, 300)
        XCTAssertEqual(f.nightOff, .standard)
        XCTAssertEqual(f.albumIds, ["a1", "a2"])
        XCTAssertEqual(f.current, CurrentPhoto(photoId: "p9", albumId: "a1"))
        XCTAssertEqual(f.screen, Screen(width: 1280, height: 800))
        XCTAssertTrue(f.hasMotionSensor)
        XCTAssertEqual(f.status, .showing)
        XCTAssertTrue(f.isPortrait)
        XCTAssertNotNil(f.lastSeenAt, "fractional seconds parse")

        let hall = frames[1]
        XCTAssertEqual(hall.status, .offline(since: RFC3339.date(from: "2026-12-13T08:00:00Z")))
        XCTAssertNil(hall.nightOff)
        XCTAssertEqual(hall.albumIds, [])
        XCTAssertFalse(hall.hasMotionSensor)
    }

    func testClaimBodyAndStatus() async throws {
        StubURLProtocol.reset { _ in .json(Self.frameJSON, status: 201) }
        let frame = try await client().claimFrame(ClaimRequest(frameId: "f1", claimKey: "ABCD", name: "Living room", orientation: .landscape))
        XCTAssertEqual(frame.id, "f1")
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.url?.path, "/api/frames/claim")
        XCTAssertEqual(sent.json?["frameId"] as? String, "f1")
        XCTAssertEqual(sent.json?["claimKey"] as? String, "ABCD")
        XCTAssertEqual(sent.json?["name"] as? String, "Living room")
        XCTAssertEqual(sent.json?["orientation"] as? String, "landscape")

        StubURLProtocol.reset { _ in .json(#"{"error":"not checked in"}"#, status: 404) }
        do {
            _ = try await client().claimFrame(ClaimRequest(frameId: "f1", claimKey: "ABCD", name: "x", orientation: .landscape))
            XCTFail("expected 404")
        } catch {
            XCTAssertEqual((error as? APIError)?.statusCode, 404)
        }
    }

    func testPatchSendsOnlySetFieldsAndNullClearsNightOff() async throws {
        StubURLProtocol.reset { _ in .json(Self.frameJSON) }
        _ = try await client().updateFrame(id: "f1", FramePatch(nightOff: .some(nil)))
        var sent = try XCTUnwrap(StubURLProtocol.requests.last)
        XCTAssertEqual(sent.request.httpMethod, "PATCH")
        XCTAssertEqual(sent.request.url?.path, "/api/frames/f1")
        XCTAssertEqual(String(data: sent.body, encoding: .utf8), #"{"nightOff":null}"#)

        _ = try await client().updateFrame(id: "f1", FramePatch(name: "Den", orientation: .auto, intervalSeconds: 60, nightOff: .standard, albumIds: ["a1"]))
        sent = try XCTUnwrap(StubURLProtocol.requests.last)
        XCTAssertEqual(sent.json?["name"] as? String, "Den")
        XCTAssertEqual(sent.json?["orientation"] as? String, "auto")
        XCTAssertEqual(sent.json?["intervalSeconds"] as? Int, 60)
        XCTAssertEqual(sent.json?["nightOff"] as? [String: String], ["start": "22:00", "end": "07:00"])
        XCTAssertEqual(sent.json?["albumIds"] as? [String], ["a1"])

        _ = try await client().updateFrame(id: "f1", FramePatch(albumIds: []))
        sent = try XCTUnwrap(StubURLProtocol.requests.last)
        XCTAssertEqual(String(data: sent.body, encoding: .utf8), #"{"albumIds":[]}"#)
    }

    func testCommandsEventsAndDelete() async throws {
        StubURLProtocol.reset { request in
            if request.url?.path.hasSuffix("/events") == true {
                return .json(#"{"events":[{"kind":"touched","at":"2026-12-13T20:14:00Z","detail":"next"},{"kind":"moved","at":"2026-12-12T09:00:00Z"}]}"#)
            }
            return StubURLProtocol.Response(status: request.httpMethod == "DELETE" ? 204 : 202)
        }
        let api = client()
        try await api.sendCommand(frameId: "f1", action: .show, photoId: "p2")
        try await api.sendCommand(frameId: "f1", action: .sleep)
        let events = try await api.events(frameId: "f1", limit: 20)
        try await api.deleteFrame(id: "f1")

        let sent = StubURLProtocol.requests
        XCTAssertEqual(sent[0].request.url?.path, "/api/frames/f1/commands")
        XCTAssertEqual(sent[0].json?["action"] as? String, "show")
        XCTAssertEqual(sent[0].json?["photoId"] as? String, "p2")
        XCTAssertEqual(sent[1].json?["action"] as? String, "sleep")
        XCTAssertNil(sent[1].json?["photoId"])
        XCTAssertEqual(sent[2].request.url?.query, "limit=20")
        XCTAssertEqual(sent[3].request.httpMethod, "DELETE")
        XCTAssertEqual(events.map(\.kind), ["touched", "moved"])
        XCTAssertEqual(events[0].detail, "next")
        XCTAssertNil(events[1].detail)
    }

    // MARK: Albums and photos

    func testAlbumsAndPhotosDecode() async throws {
        StubURLProtocol.reset { request in
            if request.url?.path == "/api/albums" {
                return .json(#"{"albums":[{"id":"a1","name":"Beach week","kind":"shared","sourceId":"ABC/L0/040","photoCount":5,"coverPhotoId":"p1","lastSyncedAt":"2026-12-13T10:00:00Z","lastSyncedBy":"Nathan"},{"id":"a2","name":"Family 2026","kind":"upload","sourceId":"","photoCount":0,"coverPhotoId":null,"lastSyncedAt":null,"lastSyncedBy":null}]}"#)
            }
            return .json(#"{"photos":[{"id":"p1","albumId":"a1","width":2048,"height":1536,"takenAt":"2025-07-04T12:00:00Z","addedAt":"2026-12-13T10:00:00Z","sourceId":"X/L0/001"}]}"#)
        }
        let albums = try await client().albums()
        XCTAssertEqual(albums[0].kind, .shared)
        XCTAssertEqual(albums[0].sourceId, "ABC/L0/040")
        XCTAssertEqual(albums[0].lastSyncedBy, "Nathan")
        XCTAssertEqual(albums[1].kind, .upload)
        XCTAssertNil(albums[1].sourceId, "empty sourceId means none")
        XCTAssertNil(albums[1].coverPhotoId)

        let photos = try await client().photos(albumId: "a1")
        XCTAssertEqual(photos.first?.sourceId, "X/L0/001")
        XCTAssertEqual(photos.first?.width, 2048)
        XCTAssertEqual(StubURLProtocol.requests.last?.request.url?.path, "/api/albums/a1/photos")
    }

    func testCreateRenameDeleteAlbum() async throws {
        StubURLProtocol.reset { request in
            switch request.httpMethod {
            case "POST": .json(#"{"id":"a3","name":"Cousins","kind":"shared","sourceId":"S/L0/001","photoCount":0}"#, status: 201)
            case "PATCH": .json(#"{"id":"a3","name":"Cousins 2026","kind":"shared","photoCount":0}"#)
            default: StubURLProtocol.Response(status: 204)
            }
        }
        let api = client()
        let created = try await api.createAlbum(name: "Cousins", kind: .shared, sourceId: "S/L0/001")
        XCTAssertEqual(created.id, "a3")
        let renamed = try await api.renameAlbum(id: "a3", name: "Cousins 2026")
        XCTAssertEqual(renamed.name, "Cousins 2026")
        try await api.deleteAlbum(id: "a3")

        let sent = StubURLProtocol.requests
        XCTAssertEqual(sent[0].json?["kind"] as? String, "shared")
        XCTAssertEqual(sent[0].json?["sourceId"] as? String, "S/L0/001")
        XCTAssertEqual(sent[1].json?["name"] as? String, "Cousins 2026")
        XCTAssertEqual(sent[2].request.url?.path, "/api/albums/a3")
    }

    func testUploadSendsJPEGAndHeaders() async throws {
        StubURLProtocol.reset { _ in .json(#"{"id":"p5","albumId":"a1","width":10,"height":10,"sourceId":"ASSET/L0/001"}"#, status: 201) }
        let jpeg = Data([0xFF, 0xD8, 0xFF, 0xD9])
        let taken = try XCTUnwrap(RFC3339.date(from: "2025-07-04T12:00:00Z"))
        let photo = try await client().uploadPhoto(albumId: "a1", PhotoUpload(jpeg: jpeg, photoId: "UUID-1", sourceId: "ASSET/L0/001", takenAt: taken, showOn: "f1"))
        XCTAssertEqual(photo.id, "p5")

        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "POST")
        XCTAssertEqual(sent.request.url?.path, "/api/albums/a1/photos")
        XCTAssertEqual(sent.request.url?.query, "showOn=f1")
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "Content-Type"), "image/jpeg")
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "X-Photo-Id"), "UUID-1")
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "X-Source-Id"), "ASSET/L0/001")
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "X-Taken-At"), "2025-07-04T12:00:00Z")
        XCTAssertEqual(sent.request.value(forHTTPHeaderField: "Authorization"), "Bearer tok123")
        XCTAssertEqual(sent.body, jpeg)
    }

    func testUploadWithoutOptionalsOmitsThem() async throws {
        StubURLProtocol.reset { _ in .json(#"{"id":"p5","albumId":"a1"}"#) }
        _ = try await client().uploadPhoto(albumId: "a1", PhotoUpload(jpeg: Data([1])))
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertNil(sent.request.url?.query)
        XCTAssertNil(sent.request.value(forHTTPHeaderField: "X-Source-Id"))
        XCTAssertNil(sent.request.value(forHTTPHeaderField: "X-Taken-At"))
        XCTAssertNotNil(UUID(uuidString: sent.request.value(forHTTPHeaderField: "X-Photo-Id") ?? ""), "X-Photo-Id is a UUID")
    }

    func testSyncDeletePhotoAndPhotoData() async throws {
        StubURLProtocol.reset { request in
            switch request.url?.path {
            case "/api/albums/a1/sync": return .json(#"{"removed":2}"#)
            case "/api/photos/p1" where request.httpMethod == "GET":
                return StubURLProtocol.Response(status: 200, body: Data([9, 9]), headers: ["Content-Type": "image/jpeg"])
            default: return StubURLProtocol.Response(status: 204)
            }
        }
        let api = client()
        let removed = try await api.syncAlbum(id: "a1", sourceIds: ["A", "B"])
        XCTAssertEqual(removed, 2)
        try await api.deletePhoto(id: "p1")
        let data = try await api.photoData(id: "p1", size: .large)
        XCTAssertEqual(data, Data([9, 9]))

        let sent = StubURLProtocol.requests
        XCTAssertEqual(sent[0].json?["sourceIds"] as? [String], ["A", "B"])
        XCTAssertEqual(sent[1].request.httpMethod, "DELETE")
        XCTAssertEqual(sent[2].request.url?.query, "size=large")
    }

    func testPathSegmentsAreEscaped() throws {
        let req = try client().request("GET", "/api/frames/a%2Fb")
        XCTAssertEqual(req.url?.absoluteString, "https://frames.test/api/frames/a%2Fb")
        let api = APIClient(baseURL: URL(string: "http://localhost:8090/")!, token: { "t" })
        XCTAssertEqual(try api.request("GET", "/api/me").url?.absoluteString, "http://localhost:8090/api/me")
    }

    func testServerErrorsReadPlainly() {
        XCTAssertEqual(APIError.status(500, nil).errorDescription, "The Frames server had a problem. Try again in a minute.")
        XCTAssertEqual(APIError.status(400, "intervalSeconds must be 10–86400").errorDescription, "IntervalSeconds must be 10–86400")
        XCTAssertEqual(PushRegistrar.hex(Data([0x00, 0xAB, 0x10])), "00ab10")
    }
}

final class Counter: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    var value: Int { lock.withLock { count } }
    func increment() { lock.withLock { count += 1 } }
}
