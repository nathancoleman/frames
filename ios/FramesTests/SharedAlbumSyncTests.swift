import XCTest
@testable import Frames

final class FakeLibrary: PhotoAssetSource, @unchecked Sendable {
    var hasFullAccess = true
    var collections: [String: [LocalAsset]] = [:]
    var unreadable: Set<String> = []

    func requestFullAccess() async -> Bool { hasFullAccess }
    func sharedAlbums() -> [LocalSharedAlbum] {
        collections.map { LocalSharedAlbum(id: $0.key, title: $0.key, count: $0.value.count) }
    }
    func collectionExists(_ id: String) -> Bool { collections[id] != nil }
    func assets(in collectionId: String) -> [LocalAsset] { collections[collectionId] ?? [] }
    func uploadJPEG(for assetId: String) async throws -> Data {
        if unreadable.contains(assetId) { throw PhotoLibraryError.unreadable }
        return Data(assetId.utf8)
    }
}

final class SharedAlbumSyncTests: XCTestCase {
    private func photo(_ id: String, source: String?) -> Photo {
        Photo(id: id, albumId: "a1", sourceId: source)
    }

    func testPlanUploadsNewAssetsAndDropsRemovedOnes() {
        let server = [photo("p1", source: "A"), photo("p2", source: "B"), photo("p3", source: "GONE")]
        let plan = SharedAlbumSync.plan(serverPhotos: server, localAssetIds: ["A", "C", "B", "D"])
        XCTAssertEqual(plan.uploads, ["C", "D"], "keeps local order")
        XCTAssertEqual(plan.removals, ["p3"])
    }

    func testPlanWhenInSync() {
        let server = [photo("p1", source: "A"), photo("p2", source: "B")]
        XCTAssertEqual(SharedAlbumSync.plan(serverPhotos: server, localAssetIds: ["B", "A"]), SyncPlan(uploads: [], removals: []))
    }

    func testPlanForEmptySides() {
        XCTAssertEqual(SharedAlbumSync.plan(serverPhotos: [], localAssetIds: ["A", "B"]), SyncPlan(uploads: ["A", "B"], removals: []))
        XCTAssertEqual(SharedAlbumSync.plan(serverPhotos: [photo("p1", source: "A")], localAssetIds: []),
                       SyncPlan(uploads: [], removals: ["p1"]))
    }

    func testPlanDropsPhotosWithoutSourceAndDedupesLocalIds() {
        let server = [photo("p1", source: nil), photo("p2", source: "A")]
        let plan = SharedAlbumSync.plan(serverPhotos: server, localAssetIds: ["A", "B", "B"])
        XCTAssertEqual(plan.uploads, ["B"])
        XCTAssertEqual(plan.removals, ["p1"], "a photo with no source isn't in the shared album")
    }

    @MainActor
    func testRunUploadsMissingThenSyncsEveryAsset() async throws {
        let library = FakeLibrary()
        let taken = Date(timeIntervalSince1970: 1_700_000_000)
        library.collections["SHARED-1"] = [
            LocalAsset(id: "A", createdAt: nil),
            LocalAsset(id: "B", createdAt: taken),
            LocalAsset(id: "C", createdAt: nil),
        ]
        library.unreadable = ["C"]
        StubURLProtocol.reset { request in
            switch (request.httpMethod, request.url?.path) {
            case ("GET", "/api/albums/a1/photos"):
                return .json(#"{"photos":[{"id":"p1","albumId":"a1","sourceId":"A"},{"id":"p0","albumId":"a1","sourceId":"OLD"}]}"#)
            case ("POST", "/api/albums/a1/photos"):
                return .json(#"{"id":"p2","albumId":"a1","sourceId":"B"}"#, status: 201)
            case ("POST", "/api/albums/a1/sync"):
                return .json(#"{"removed":1}"#)
            default:
                return StubURLProtocol.Response(status: 500)
            }
        }
        let api = APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" })
        let sync = SharedAlbumSync(api: api, library: library)
        let albums = [
            Album(id: "a1", name: "Beach week", kind: .shared, sourceId: "SHARED-1"),
            Album(id: "a2", name: "Other phone's", kind: .shared, sourceId: "NOT-HERE"),
            Album(id: "a3", name: "Family", kind: .upload),
        ]
        XCTAssertEqual(sync.syncable(albums).map(\.id), ["a1"])

        let report = await sync.run(albums: albums)

        XCTAssertEqual(report.uploaded, 1)
        XCTAssertEqual(report.removed, 1)
        XCTAssertEqual(report.albumIds, ["a1"])
        XCTAssertNotNil(report.errorMessage, "the unreadable photo is reported")
        XCTAssertFalse(sync.isRunning)

        let sent = StubURLProtocol.requests
        let uploads = sent.filter { $0.request.url?.path == "/api/albums/a1/photos" && $0.request.httpMethod == "POST" }
        XCTAssertEqual(uploads.count, 1)
        XCTAssertEqual(uploads[0].request.value(forHTTPHeaderField: "X-Source-Id"), "B")
        XCTAssertEqual(uploads[0].request.value(forHTTPHeaderField: "X-Taken-At"), RFC3339.string(from: taken))
        XCTAssertEqual(uploads[0].body, Data("B".utf8))
        let syncBody = try XCTUnwrap(sent.last?.json)
        XCTAssertEqual(syncBody["sourceIds"] as? [String], ["A", "B", "C"], "every asset, uploaded or not")
    }

    @MainActor
    func testRunDoesNothingWithoutPhotoAccess() async {
        let library = FakeLibrary()
        library.hasFullAccess = false
        library.collections["SHARED-1"] = [LocalAsset(id: "A", createdAt: nil)]
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 500) }
        let sync = SharedAlbumSync(api: APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" }),
                                   library: library)
        let report = await sync.run(albums: [Album(id: "a1", name: "x", kind: .shared, sourceId: "SHARED-1")])
        XCTAssertEqual(report, SharedAlbumSync.Report())
        XCTAssertTrue(StubURLProtocol.requests.isEmpty)
    }
}
