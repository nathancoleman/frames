import XCTest
@testable import Frames

final class ReorderTests: XCTestCase {
    func testMoveDownLandsAfterTargetAndUpLandsBefore() {
        let ids = ["a", "b", "c", "d"]
        XCTAssertEqual(Reorder.move(ids, "a", to: "c"), ["b", "c", "a", "d"])
        XCTAssertEqual(Reorder.move(ids, "d", to: "b"), ["a", "d", "b", "c"])
        XCTAssertEqual(Reorder.move(ids, "b", to: "b"), ids)
        XCTAssertEqual(Reorder.move(ids, "x", to: "b"), ids, "unknown ids change nothing")
    }

    func testLiveReflowAcrossSeveralTargets() {
        // Dragging "a" over b, then c, then back over b.
        var ids = ["a", "b", "c"]
        ids = Reorder.move(ids, "a", to: "b")
        XCTAssertEqual(ids, ["b", "a", "c"])
        ids = Reorder.move(ids, "a", to: "c")
        XCTAssertEqual(ids, ["b", "c", "a"])
        ids = Reorder.move(ids, "a", to: "c")
        XCTAssertEqual(ids, ["b", "a", "c"])
    }

    func testMoveToFrontKeepsRelativeOrder() {
        XCTAssertEqual(Reorder.moveToFront(["a", "b", "c", "d", "e"], selected: ["d", "b"]), ["b", "d", "a", "c", "e"])
        XCTAssertEqual(Reorder.moveToFront(["a", "b"], selected: []), ["a", "b"])
    }

    func testApplySortsItemsAndKeepsUnknownsAtTheEnd() {
        let photos = ["p1", "p2", "p3", "p4"].map { Photo(id: $0, albumId: "a") }
        XCTAssertEqual(Reorder.apply(["p3", "p1", "p4", "p2"], to: photos).map(\.id), ["p3", "p1", "p4", "p2"])
        XCTAssertEqual(Reorder.apply(["p4", "p1"], to: photos).map(\.id), ["p4", "p1", "p2", "p3"])
    }
}

@MainActor
final class ModelReorderTests: XCTestCase {
    private func model() -> AppModel {
        AppModel(api: APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" }))
    }

    func testFrameOrderSendsEveryIdInNewOrder() async throws {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 204) }
        let model = model()
        model.frames = ["a", "b", "c"].map { Frame(id: $0, name: $0) }
        let previous = model.frames
        model.moveFrame("c", over: "a")
        XCTAssertEqual(model.frames.map(\.id), ["c", "a", "b"])

        let saved = await model.saveFrameOrder(previous: previous)
        XCTAssertTrue(saved)
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "PUT")
        XCTAssertEqual(sent.request.url?.path, "/api/frames/order")
        XCTAssertEqual(sent.json?["ids"] as? [String], ["c", "a", "b"])
    }

    func testFrameOrderRollsBackOnFailure() async {
        StubURLProtocol.reset { _ in .json(#"{"error":"ids don't match"}"#, status: 400) }
        let model = model()
        model.frames = ["a", "b", "c"].map { Frame(id: $0, name: $0) }
        let previous = model.frames
        model.moveFrame("a", over: "c")
        XCTAssertEqual(model.frames.map(\.id), ["b", "c", "a"])

        let saved = await model.saveFrameOrder(previous: previous)
        XCTAssertFalse(saved)
        XCTAssertEqual(model.frames.map(\.id), ["a", "b", "c"])
        XCTAssertEqual(model.alert, "Ids don't match")
    }

    func testUnchangedOrderSendsNothing() async {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 204) }
        let model = model()
        model.albums = ["a", "b"].map { Album(id: $0, name: $0) }
        let saved = await model.saveAlbumOrder(previous: model.albums)
        XCTAssertTrue(saved)
        XCTAssertTrue(StubURLProtocol.requests.isEmpty)
    }

    func testAlbumOrderRollsBack() async {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 500) }
        let model = model()
        model.albums = ["a", "b", "c"].map { Album(id: $0, name: $0) }
        let previous = model.albums
        model.moveAlbum("b", over: "a")
        await model.saveAlbumOrder(previous: previous)
        XCTAssertEqual(StubURLProtocol.requests.first?.request.url?.path, "/api/albums/order")
        XCTAssertEqual(StubURLProtocol.requests.first?.json?["ids"] as? [String], ["b", "a", "c"])
        XCTAssertEqual(model.albums.map(\.id), ["a", "b", "c"])
    }

    func testMovePhotosToFrontSavesAndUpdatesCollage() async throws {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 204) }
        let model = model()
        model.albums = [Album(id: "al", name: "Family", photoCount: 5, previewPhotoIds: ["p1", "p2", "p3", "p4"])]
        model.photos["al"] = ["p1", "p2", "p3", "p4", "p5"].map { Photo(id: $0, albumId: "al") }

        await model.movePhotosToFront(["p5", "p3"], in: "al")

        XCTAssertEqual(model.photos["al"]?.map(\.id), ["p3", "p5", "p1", "p2", "p4"])
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.url?.path, "/api/albums/al/photos/order")
        XCTAssertEqual(sent.json?["ids"] as? [String], ["p3", "p5", "p1", "p2", "p4"])
        XCTAssertEqual(model.albums[0].previewPhotoIds, ["p3", "p5", "p1", "p2"])
    }

    func testPhotoOrderRollsBack() async {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 400) }
        let model = model()
        model.albums = [Album(id: "al", name: "Family")]
        model.photos["al"] = ["p1", "p2", "p3"].map { Photo(id: $0, albumId: "al") }
        let previous = model.photos["al"]!
        model.movePhoto("p1", over: "p3", in: "al")
        XCTAssertEqual(model.photos["al"]?.map(\.id), ["p2", "p3", "p1"])
        await model.savePhotoOrder(albumId: "al", previous: previous)
        XCTAssertEqual(model.photos["al"]?.map(\.id), ["p1", "p2", "p3"])
    }

    func testSetCoverPatchesAndRollsBack() async throws {
        StubURLProtocol.reset { _ in .json(#"{"id":"al","name":"Family","coverPhotoId":"p2","previewPhotoIds":["p2","p1"]}"#) }
        let model = model()
        model.albums = [Album(id: "al", name: "Family", coverPhotoId: "p1", previewPhotoIds: ["p1", "p2"])]
        model.photos["al"] = ["p1", "p2"].map { Photo(id: $0, albumId: "al") }
        await model.setCover("p2", of: "al")
        XCTAssertEqual(model.albums[0].previewPhotoIds, ["p2", "p1"])
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "PATCH")
        XCTAssertEqual(sent.json?["coverPhotoId"] as? String, "p2")

        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 500) }
        await model.setCover("p1", of: "al")
        XCTAssertEqual(model.albums[0].coverPhotoId, "p2", "rolled back")
    }

    func testStepPredictsNextPhotoInRotationOrder() async {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 202) }
        let model = model()
        // Household album order is b then a; the frame lists them a, b.
        model.albums = [Album(id: "b", name: "B"), Album(id: "a", name: "A")]
        model.photos["a"] = [Photo(id: "a1", albumId: "a")]
        model.photos["b"] = [Photo(id: "b1", albumId: "b"), Photo(id: "b2", albumId: "b")]
        model.frames = [Frame(id: "f", name: "Kitchen", albumIds: ["a", "b"], current: CurrentPhoto(photoId: "b2", albumId: "b"))]

        XCTAssertEqual(model.playlist(for: model.frames[0]).map(\.photoId), ["b1", "b2", "a1"])
        XCTAssertEqual(model.upNext(for: model.frames[0]).map(\.photoId), ["a1", "b1"])

        let task = Task { await model.step("f", forward: true) }
        await Task.yield()
        XCTAssertEqual(model.frames[0].current?.photoId, "a1", "the preview moves before the server answers")
        _ = await task.value
        XCTAssertEqual(StubURLProtocol.requests.first?.json?["action"] as? String, "next")
    }
}

@MainActor
final class ReorderSessionTests: XCTestCase {
    func testLiftAloneNeverDims() {
        // A long press that opens the context menu lifts the item, but no drag follows.
        let session = ReorderSession()
        var saves = 0
        session.lift("a") { saves += 1 }
        XCTAssertNil(session.dragging)
        session.lift("b") { saves += 1 }
        XCTAssertNil(session.dragging)
        XCTAssertEqual(session.pickups, 0)
        XCTAssertEqual(saves, 0)
    }

    func testDragStartsWhenSeenAndDropSaves() async {
        let session = ReorderSession()
        let saved = expectation(description: "saved")
        session.lift("a") { saved.fulfill() }
        session.sawDrag()
        XCTAssertEqual(session.dragging, "a")
        XCTAssertEqual(session.pickups, 1)
        session.finish()
        XCTAssertNil(session.dragging)
        XCTAssertEqual(session.drops, 1)
        await fulfillment(of: [saved], timeout: 1)
    }

    func testNewLiftEndsAStuckDrag() {
        let session = ReorderSession()
        session.lift("a") {}
        session.sawDrag()
        session.lift("b") {}
        XCTAssertNil(session.dragging, "a drag that was never dropped doesn't stay dimmed")
    }

    func testLeavingTheListEndsTheDragUnlessItComesBack() async throws {
        let session = ReorderSession()
        session.lift("a") {}
        session.sawDrag()
        session.left()
        session.sawDrag() // entered an item inside the list
        try await Task.sleep(for: .milliseconds(600))
        XCTAssertEqual(session.dragging, "a")

        session.left()
        try await Task.sleep(for: .milliseconds(600))
        XCTAssertNil(session.dragging)
    }
}
