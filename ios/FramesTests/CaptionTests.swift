import CoreLocation
import ImageIO
import UIKit
import XCTest
@testable import Frames

// MARK: Place names

final class PlaceNameTests: XCTestCase {
    func testPointOfInterestThenState() {
        let f = PlaceFields(pointOfInterest: "Golden Gate Park", locality: "San Francisco", administrativeArea: "CA",
                            country: "United States", isoCountryCode: "US")
        XCTAssertEqual(PlaceName.format(f, homeCountry: "US"), "Golden Gate Park, California")
    }

    func testLocalityThenStateExpandsAbbreviation() {
        let f = PlaceFields(locality: "Pismo Beach", administrativeArea: "CA", country: "United States", isoCountryCode: "US")
        XCTAssertEqual(PlaceName.format(f, homeCountry: "US"), "Pismo Beach, California")
    }

    func testFullStateNameIsKept() {
        let f = PlaceFields(locality: "Portland", administrativeArea: "Oregon", isoCountryCode: "US")
        XCTAssertEqual(PlaceName.format(f, homeCountry: "us"), "Portland, Oregon")
    }

    func testAbroadNamesTheCountry() {
        let f = PlaceFields(locality: "Kyoto", administrativeArea: "Kyoto", country: "Japan", isoCountryCode: "JP")
        XCTAssertEqual(PlaceName.format(f, homeCountry: "US"), "Kyoto, Japan")
    }

    func testHomeCountryElsewhereUsesItsProvinces() {
        let vancouver = PlaceFields(locality: "Vancouver", administrativeArea: "BC", country: "Canada", isoCountryCode: "CA")
        XCTAssertEqual(PlaceName.format(vancouver, homeCountry: "CA"), "Vancouver, British Columbia")
        let tahoe = PlaceFields(locality: "Stateline", administrativeArea: "NV", country: "United States", isoCountryCode: "US")
        XCTAssertEqual(PlaceName.format(tahoe, homeCountry: "CA"), "Stateline, United States")
    }

    func testSaysARepeatedNameOnce() {
        let f = PlaceFields(locality: "Singapore", country: "Singapore", isoCountryCode: "SG")
        XCTAssertEqual(PlaceName.format(f, homeCountry: "US"), "Singapore")
    }

    func testFallsBackToWhatIsThere() {
        XCTAssertEqual(PlaceName.format(PlaceFields(subLocality: "Mission District", isoCountryCode: "US"), homeCountry: "US"), "Mission District")
        XCTAssertEqual(PlaceName.format(PlaceFields(administrativeArea: "WY", country: "United States", isoCountryCode: "US"), homeCountry: "US"), "Wyoming")
        XCTAssertEqual(PlaceName.format(PlaceFields(country: "Iceland", isoCountryCode: "IS"), homeCountry: "US"), "Iceland")
        XCTAssertEqual(PlaceName.format(PlaceFields(locality: "Somewhere"), homeCountry: nil), "Somewhere")
        XCTAssertNil(PlaceName.format(PlaceFields(pointOfInterest: "  "), homeCountry: "US"))
        XCTAssertNil(PlaceName.format(PlaceFields(), homeCountry: "US"))
    }

    func testCoordinateFromGPSMetadata() throws {
        let gps: [CFString: Any] = [
            kCGImagePropertyGPSLatitude: 35.1428, kCGImagePropertyGPSLatitudeRef: "N",
            kCGImagePropertyGPSLongitude: 120.6413, kCGImagePropertyGPSLongitudeRef: "W",
        ]
        let c = try XCTUnwrap(Coordinate(gps: gps))
        XCTAssertEqual(c.latitude, 35.1428, accuracy: 1e-9)
        XCTAssertEqual(c.longitude, -120.6413, accuracy: 1e-9)
        XCTAssertEqual(Coordinate(gps: [kCGImagePropertyGPSLatitude: 33.86, kCGImagePropertyGPSLatitudeRef: "S",
                                        kCGImagePropertyGPSLongitude: 151.21, kCGImagePropertyGPSLongitudeRef: "E"])?.latitude, -33.86)
        XCTAssertNil(Coordinate(gps: [kCGImagePropertyGPSLatitude: 0, kCGImagePropertyGPSLongitude: 0]), "0,0 is a missing fix")
        XCTAssertNil(Coordinate(gps: [:]))
    }

    func testCoordinateReadFromAPhotoFileAndNotKeptInUploadJPEG() throws {
        let image = UIGraphicsImageRenderer(size: CGSize(width: 40, height: 30)).image { ctx in
            UIColor.orange.setFill(); ctx.fill(CGRect(x: 0, y: 0, width: 40, height: 30))
        }
        let out = NSMutableData()
        let dest = try XCTUnwrap(CGImageDestinationCreateWithData(out, "public.jpeg" as CFString, 1, nil))
        let gps: [CFString: Any] = [kCGImagePropertyGPSLatitude: 35.14, kCGImagePropertyGPSLatitudeRef: "N",
                                    kCGImagePropertyGPSLongitude: 120.64, kCGImagePropertyGPSLongitudeRef: "W"]
        CGImageDestinationAddImage(dest, try XCTUnwrap(image.cgImage), [kCGImagePropertyGPSDictionary: gps] as CFDictionary)
        XCTAssertTrue(CGImageDestinationFinalize(dest))
        let original = out as Data

        let c = try XCTUnwrap(Coordinate(imageData: original))
        XCTAssertEqual(c.longitude, -120.64, accuracy: 1e-6)
        let upload = try XCTUnwrap(ImagePrep.uploadJPEG(from: original))
        XCTAssertNil(Coordinate(imageData: upload), "the uploaded JPEG has no GPS")
    }

    func testPlaceNamerCachesNearbyLookups() async {
        let geocoder = FakeGeocoder(fields: PlaceFields(locality: "Pismo Beach", administrativeArea: "CA", isoCountryCode: "US"))
        let namer = PlaceNamer(geocoder: geocoder, defaults: nil, homeCountry: "US", minimumGap: .zero)
        let first = await namer.name(for: Coordinate(latitude: 35.14281, longitude: -120.64132))
        let nearby = await namer.name(for: Coordinate(latitude: 35.14289, longitude: -120.64129))
        XCTAssertEqual(first, "Pismo Beach, California")
        XCTAssertEqual(nearby, "Pismo Beach, California")
        XCTAssertEqual(geocoder.calls, 1, "within about 100 m: one geocode")
    }

    func testPlaceNamerGivesNilOnFailure() async {
        let geocoder = FakeGeocoder(fields: nil, error: CLError(.geocodeFoundNoResult))
        let namer = PlaceNamer(geocoder: geocoder, defaults: nil, homeCountry: "US", minimumGap: .zero)
        let name = await namer.name(for: Coordinate(latitude: 10, longitude: 10))
        XCTAssertNil(name)
    }
}

final class FakeGeocoder: ReverseGeocoding, @unchecked Sendable {
    private let lock = NSLock()
    private var _calls = 0
    let fields: PlaceFields?
    let error: Error?

    init(fields: PlaceFields?, error: Error? = nil) {
        self.fields = fields
        self.error = error
    }

    var calls: Int { lock.withLock { _calls } }

    func placeFields(for coordinate: Coordinate) async throws -> PlaceFields? {
        lock.withLock { _calls += 1 }
        if let error { throw error }
        return fields
    }
}

// MARK: Upload headers and PATCH

final class CaptionAPITests: XCTestCase {
    private func client() -> APIClient {
        APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" })
    }

    func testHeaderValueIsStrictPercentEncoding() {
        let text = "Pismo Beach, CA + friends"
        let encoded = APIClient.headerValue(text)
        XCTAssertEqual(encoded, "Pismo%20Beach%2C%20CA%20%2B%20friends", "space is %20 and + is %2B, never form encoding")
        XCTAssertEqual(encoded.removingPercentEncoding, text, "round-trips the way Go's url.PathUnescape reads it")

        let unicode = "Café de Flore, Paris ☕️"
        let encodedUnicode = APIClient.headerValue(unicode)
        XCTAssertTrue(encodedUnicode.allSatisfy(\.isASCII), "headers carry ASCII only")
        XCTAssertTrue(encodedUnicode.hasPrefix("Caf%C3%A9%20de%20Flore"))
        XCTAssertEqual(encodedUnicode.removingPercentEncoding, unicode)
    }

    func testUploadSendsCaptionLocationAndPosition() async throws {
        StubURLProtocol.reset { _ in .json(#"{"id":"p1","albumId":"al","caption":"Day one + two","location":"Pismo Beach, California","captionPosition":"topRight"}"#, status: 201) }
        let photo = try await client().uploadPhoto(albumId: "al", PhotoUpload(jpeg: Data([0xFF, 0xD8]), caption: "  Day one\n+ two ",
                                                                               location: "Pismo Beach, California", captionPosition: .topRight))
        let sent = try XCTUnwrap(StubURLProtocol.requests.first).request
        XCTAssertEqual(sent.value(forHTTPHeaderField: "X-Caption"), "Day%20one%20%2B%20two")
        XCTAssertEqual(sent.value(forHTTPHeaderField: "X-Location"), "Pismo%20Beach%2C%20California")
        XCTAssertEqual(sent.value(forHTTPHeaderField: "X-Caption-Position"), "topRight")
        XCTAssertEqual(photo.caption, "Day one + two")
        XCTAssertEqual(photo.location, "Pismo Beach, California")
        XCTAssertEqual(photo.captionPosition, .topRight)
    }

    func testUploadLeavesOutEmptyCaptionHeaders() async throws {
        StubURLProtocol.reset { _ in .json(#"{"id":"p1","albumId":"al"}"#, status: 201) }
        let photo = try await client().uploadPhoto(albumId: "al", PhotoUpload(jpeg: Data([0xFF, 0xD8]), caption: "   ", location: nil))
        let sent = try XCTUnwrap(StubURLProtocol.requests.first).request
        XCTAssertNil(sent.value(forHTTPHeaderField: "X-Caption"))
        XCTAssertNil(sent.value(forHTTPHeaderField: "X-Location"))
        XCTAssertNil(sent.value(forHTTPHeaderField: "X-Caption-Position"))
        XCTAssertNil(photo.caption)
        XCTAssertEqual(photo.captionPosition, .bottomLeft, "the default when the server leaves it out")
    }

    func testPatchSendsNullToClearAndNeverANullPosition() throws {
        let old = Photo(id: "p1", albumId: "al", caption: "Old", location: "Oakland, California", captionPosition: .topLeft)

        let clear = PhotoPatch(from: old, caption: "  ", location: "", position: .topLeft)
        let clearJSON = try XCTUnwrap(JSONSerialization.jsonObject(with: JSON.encoder.encode(clear)) as? [String: Any])
        XCTAssertTrue(clearJSON["caption"] is NSNull)
        XCTAssertTrue(clearJSON["location"] is NSNull)
        XCTAssertNil(clearJSON["captionPosition"], "unchanged position isn't sent, and never as null")

        let move = PhotoPatch(from: old, caption: "Old", location: "Oakland, California", position: .bottomCenter)
        let moveJSON = try XCTUnwrap(JSONSerialization.jsonObject(with: JSON.encoder.encode(move)) as? [String: Any])
        XCTAssertEqual(moveJSON as NSDictionary, ["captionPosition": "bottomCenter"] as NSDictionary)

        XCTAssertTrue(PhotoPatch(from: old, caption: "Old ", location: "Oakland,  California", position: .topLeft).isEmpty,
                      "whitespace-only edits send nothing")
    }

    func testFramePatchSendsCaptionToggles() throws {
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: JSON.encoder.encode(FramePatch(showCaptions: false, showLocation: true))) as? [String: Any])
        XCTAssertEqual(json as NSDictionary, ["showCaptions": false, "showLocation": true] as NSDictionary)
    }

    func testFrameDecodesCaptionTogglesWithDefaults() throws {
        let off = try JSON.decoder.decode(Frame.self, from: Data(#"{"id":"f","showCaptions":false,"showLocation":false}"#.utf8))
        XCTAssertFalse(off.showCaptions)
        XCTAssertFalse(off.showLocation)
        let missing = try JSON.decoder.decode(Frame.self, from: Data(#"{"id":"f"}"#.utf8))
        XCTAssertTrue(missing.showCaptions)
        XCTAssertTrue(missing.showLocation)
    }

    func testPhotoDecodesUnknownPositionAsDefault() throws {
        let photo = try JSON.decoder.decode(Photo.self, from: Data(#"{"id":"p","albumId":"a","caption":"","captionPosition":"middle"}"#.utf8))
        XCTAssertNil(photo.caption)
        XCTAssertEqual(photo.captionPosition, .bottomLeft)
    }
}

// MARK: Model

@MainActor
final class CaptionModelTests: XCTestCase {
    private func model() -> AppModel {
        AppModel(api: APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" }))
    }

    func testCaptionSavesOptimisticallyAndTakesServerCopy() async throws {
        StubURLProtocol.reset { _ in
            .json(#"{"id":"p1","albumId":"al","caption":"First swim","location":"Pismo Beach, California","captionPosition":"topRight"}"#)
        }
        let model = model()
        model.photos["al"] = [Photo(id: "p1", albumId: "al", location: "Pismo Beach, California"), Photo(id: "p2", albumId: "al")]

        let task = Task { await model.updateCaption("p1", in: "al", caption: "First swim", location: "Pismo Beach, California", position: .topRight) }
        await Task.yield()
        XCTAssertEqual(model.photo("p1", in: "al")?.caption, "First swim", "shows before the server answers")
        XCTAssertEqual(model.photo("p1", in: "al")?.captionPosition, .topRight)
        let saved = await task.value

        XCTAssertTrue(saved)
        let sent = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(sent.request.httpMethod, "PATCH")
        XCTAssertEqual(sent.request.url?.path, "/api/photos/p1")
        XCTAssertEqual(sent.json as NSDictionary?, ["caption": "First swim", "captionPosition": "topRight"] as NSDictionary,
                       "only what changed")
        XCTAssertEqual(model.photos["al"]?.map(\.id), ["p1", "p2"], "order kept")
        XCTAssertEqual(model.photo("p1", in: "al")?.caption, "First swim")
    }

    func testCaptionRollsBackWhenTheServerSaysNo() async {
        StubURLProtocol.reset { _ in .json(#"{"error":"caption is too long"}"#, status: 400) }
        let model = model()
        let before = Photo(id: "p1", albumId: "al", caption: "Old", location: "Oakland, California", captionPosition: .bottomCenter)
        model.photos["al"] = [before]

        let saved = await model.updateCaption("p1", in: "al", caption: "New", location: "", position: .topLeft)

        XCTAssertFalse(saved)
        XCTAssertEqual(model.photo("p1", in: "al"), before, "put back exactly")
        XCTAssertEqual(model.alert, "Caption is too long")
        XCTAssertTrue(StubURLProtocol.requests.first?.json?["location"] is NSNull, "a cleared place is sent as null")
    }

    func testNoChangeSendsNothing() async {
        StubURLProtocol.reset { _ in StubURLProtocol.Response(status: 500) }
        let model = model()
        model.photos["al"] = [Photo(id: "p1", albumId: "al", caption: "Same")]
        let saved = await model.updateCaption("p1", in: "al", caption: "Same", location: nil, position: .bottomLeft)
        XCTAssertTrue(saved)
        XCTAssertTrue(StubURLProtocol.requests.isEmpty)
    }

    func testFrameShowsCaptionPerItsToggles() {
        let model = model()
        model.photos["al"] = [Photo(id: "p1", albumId: "al", caption: "Hi", location: "Kyoto, Japan", captionPosition: .topCenter)]
        var frame = Frame(id: "f", name: "Kitchen", albumIds: ["al"], current: CurrentPhoto(photoId: "p1", albumId: "al"))
        XCTAssertEqual(model.captionShown(on: frame)?.caption, "Hi")
        XCTAssertEqual(model.captionShown(on: frame)?.location, "Kyoto, Japan")
        frame.showLocation = false
        XCTAssertNil(model.captionShown(on: frame)?.location)
        frame.showCaptions = false
        XCTAssertNil(model.captionShown(on: frame), "nothing drawn")
    }

    func testDragSnapsToTheNearestSpot() {
        let size = CGSize(width: 300, height: 200)
        XCTAssertEqual(CaptionEditor.nearest(to: CGPoint(x: 10, y: 190), in: size), .bottomLeft)
        XCTAssertEqual(CaptionEditor.nearest(to: CGPoint(x: 160, y: 40), in: size), .topCenter)
        XCTAssertEqual(CaptionEditor.nearest(to: CGPoint(x: 290, y: 101), in: size), .bottomRight)
        XCTAssertEqual(CaptionEditor.nearest(to: CGPoint(x: -50, y: -50), in: size), .topLeft, "clamped")
        XCTAssertEqual(CaptionEditor.nearest(to: CGPoint(x: 900, y: 10), in: size), .topRight, "clamped")
        for spot in CaptionPosition.allCases {
            XCTAssertEqual(CaptionEditor.nearest(to: CaptionEditor.zoneCenter(spot, in: size), in: size), spot)
        }
    }
}

// MARK: Shared-album sync

@MainActor
final class SyncLocationTests: XCTestCase {
    func testSyncSendsPlaceNameButNoCoordinates() async throws {
        let library = FakeLibrary()
        library.collections["SHARED-1"] = [LocalAsset(id: "A", createdAt: nil, coordinate: Coordinate(latitude: 35.14, longitude: -120.64)),
                                          LocalAsset(id: "B", createdAt: nil)]
        StubURLProtocol.reset { request in
            switch (request.httpMethod, request.url?.path) {
            case ("GET", "/api/albums/a1/photos"): return .json(#"{"photos":[]}"#)
            case ("POST", "/api/albums/a1/photos"): return .json(#"{"id":"p","albumId":"a1"}"#, status: 201)
            case ("POST", "/api/albums/a1/sync"): return .json(#"{"removed":0}"#)
            default: return StubURLProtocol.Response(status: 500)
            }
        }
        let api = APIClient(baseURL: URL(string: "https://frames.test")!, session: StubURLProtocol.session(), token: { "t" })
        let places = PlaceNamer(geocoder: FakeGeocoder(fields: PlaceFields(locality: "Pismo Beach", administrativeArea: "CA", isoCountryCode: "US")),
                                defaults: nil, homeCountry: "US", minimumGap: .zero)
        let sync = SharedAlbumSync(api: api, library: library, places: places)
        _ = await sync.run(albums: [Album(id: "a1", name: "Beach", kind: .shared, sourceId: "SHARED-1")])

        let uploads = StubURLProtocol.requests.filter { $0.request.httpMethod == "POST" && $0.request.url?.path == "/api/albums/a1/photos" }
        XCTAssertEqual(uploads.count, 2)
        XCTAssertEqual(uploads[0].request.value(forHTTPHeaderField: "X-Location"), "Pismo%20Beach%2C%20California")
        XCTAssertNil(uploads[1].request.value(forHTTPHeaderField: "X-Location"), "no position, no place")
        for upload in uploads {
            let headers = upload.request.allHTTPHeaderFields ?? [:]
            XCTAssertFalse(headers.values.contains { $0.contains("35.14") || $0.contains("120.64") }, "coordinates never leave the phone")
            XCTAssertFalse(upload.request.url?.absoluteString.contains("35.14") ?? true)
        }
    }
}
