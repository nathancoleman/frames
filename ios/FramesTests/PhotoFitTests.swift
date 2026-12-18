import XCTest
@testable import Frames

final class PhotoFitTests: XCTestCase {
    func testAutoMatchesTheFrame() {
        // 4:3 on a 16:10 screen covers; a landscape photo on a portrait screen shows whole.
        XCTAssertEqual(PhotoFit.auto.resolved(photoAspect: 4 / 3, screenAspect: 16 / 10), .cover)
        XCTAssertEqual(PhotoFit.auto.resolved(photoAspect: 4 / 3, screenAspect: 10 / 16), .whole)
        XCTAssertEqual(PhotoFit.auto.resolved(photoAspect: 3 / 4, screenAspect: 16 / 10), .whole)
        XCTAssertEqual(PhotoFit.whole.resolved(photoAspect: 16 / 10, screenAspect: 16 / 10), .whole)
        XCTAssertEqual(PhotoFit.cover.resolved(photoAspect: 3 / 4, screenAspect: 16 / 10), .cover)
    }

    func testPatchSendsFitOnlyWhenChanged() throws {
        let photo = Photo(id: "p", albumId: "a", fit: .auto)
        XCTAssertTrue(PhotoPatch(from: photo, caption: nil, location: nil, position: .default, fit: .auto).isEmpty)
        let patch = PhotoPatch(from: photo, caption: nil, location: nil, position: .default, fit: .whole)
        XCTAssertEqual(patch.applied(to: photo).fit, .whole)
        let json = try XCTUnwrap(String(data: JSONEncoder().encode(patch), encoding: .utf8))
        XCTAssertEqual(json, #"{"fit":"whole"}"#)
    }

    func testFrameDecodesGuestAndHidden() throws {
        let json = #"{"id":"f","name":"Den","guestUploads":false,"hiddenCount":3,"standing":"portrait","orientation":"auto"}"#
        let frame = try JSONDecoder().decode(Frame.self, from: Data(json.utf8))
        XCTAssertFalse(frame.guestUploads)
        XCTAssertEqual(frame.hiddenCount, 3)
        XCTAssertTrue(frame.isPortrait)
        let older = try JSONDecoder().decode(Frame.self, from: Data(#"{"id":"f"}"#.utf8))
        XCTAssertTrue(older.guestUploads, "on unless the server says otherwise")
    }
}
