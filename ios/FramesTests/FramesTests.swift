import ImageIO
import UIKit
import XCTest
@testable import Frames

@MainActor
final class FramesTests: XCTestCase {
    func testCodeNormalization() {
        XCTAssertEqual(SetupFlow.normalize(code: "1234 5678"), "12345678")
        XCTAssertEqual(SetupFlow.normalize(code: "12-34-56-78-99"), "12345678")
        XCTAssertEqual(SetupFlow.normalize(code: "abc"), "")
    }

    func testSettingsEncodeClearsSleepWithNull() throws {
        let s = FrameSettings(name: "Kitchen", intervalSeconds: 30, shuffle: false, fit: "fill", sleepStart: nil, sleepEnd: nil)
        let json = try XCTUnwrap(String(data: JSONEncoder().encode(s), encoding: .utf8))
        XCTAssertTrue(json.contains("\"sleepStart\":null"), json)
    }

    func testImagePrepScalesAndBakesOrientation() throws {
        // 4000x3000 landscape pixels tagged EXIF 6 (rotate 90): upright it is portrait.
        let src = try makeJPEG(width: 4000, height: 3000, orientation: 6)
        let out = try XCTUnwrap(ImagePrep.jpeg(from: src, maxEdge: 2048))
        let image = try XCTUnwrap(UIImage(data: out)?.cgImage)
        XCTAssertEqual(image.height, 2048)
        XCTAssertEqual(image.width, 1536)
        let props = CGImageSourceCopyPropertiesAtIndex(CGImageSourceCreateWithData(out as CFData, nil)!, 0, nil) as? [CFString: Any]
        XCTAssertNil(props?[kCGImagePropertyGPSDictionary], "location must be stripped")
        XCTAssertEqual((props?[kCGImagePropertyOrientation] as? Int) ?? 1, 1)
    }

    func testMaxEdgeForScreen() {
        XCTAssertEqual(ImagePrep.maxEdge(for: .init(width: 1280, height: 800)), 2048)
        XCTAssertEqual(ImagePrep.maxEdge(for: .init(width: 1024, height: 600)), 1638)
        XCTAssertEqual(ImagePrep.maxEdge(for: nil), 2048)
    }

    func testTimeRoundTrip() {
        XCTAssertEqual(FrameSettingsView.hhmm(from: FrameSettingsView.date(from: "07:05")), "07:05")
        XCTAssertEqual(FrameSettingsView.hhmm(from: FrameSettingsView.date(from: "22:30")), "22:30")
    }

    private func makeJPEG(width: Int, height: Int, orientation: Int) throws -> Data {
        let ctx = CGContext(data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: 0,
                            space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
        ctx.setFillColor(UIColor.systemTeal.cgColor)
        ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
        let out = NSMutableData()
        let dest = CGImageDestinationCreateWithData(out, "public.jpeg" as CFString, 1, nil)!
        CGImageDestinationAddImage(dest, ctx.makeImage()!, [
            kCGImagePropertyOrientation: orientation,
            kCGImagePropertyGPSDictionary: [kCGImagePropertyGPSLatitude: 51.5, kCGImagePropertyGPSLatitudeRef: "N"],
        ] as CFDictionary)
        XCTAssertTrue(CGImageDestinationFinalize(dest))
        return out as Data
    }
}

/// Runs the iOS client against the real frame core (the Mac dev frame). frame/ios-e2e.sh starts
/// one on port 8099 with its data in frame/devdata-e2e; these tests skip when it isn't running.
final class DevFrameEndToEndTests: XCTestCase {
    private var dataDir: URL {
        URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().appendingPathComponent("frame/devdata-e2e")
    }

    private func devFrame() async throws -> (FrameClient, String) {
        let client = FrameClient(host: "127.0.0.1", port: 8099)
        guard (try? await client.info()) != nil else { throw XCTSkip("dev frame not running on 8099 (frame/ios-e2e.sh)") }
        let config = try JSONSerialization.jsonObject(with: Data(contentsOf: dataDir.appendingPathComponent("config.json"))) as? [String: Any]
        return (client, try XCTUnwrap(config?["code"] as? String))
    }

    func testPairUploadControlAndWifi() async throws {
        var (client, code) = try await devFrame()

        do {
            _ = try await client.pair(code: "00000000", deviceName: "test")
            XCTFail("wrong code paired")
        } catch let e as FrameError {
            XCTAssertEqual(e.status, 401)
        }

        let pair = try await client.pair(code: code, deviceName: "XCTest")
        client.token = pair.token
        XCTAssertEqual(pair.frame.screen, .init(width: 1280, height: 800))

        let jpeg = try XCTUnwrap(ImagePrep.jpeg(from: try XCTUnwrap(UIImage(systemName: "star")?.withTintColor(.red).pngData()), maxEdge: 512))
        let id = UUID().uuidString
        let photo = try await client.upload(jpeg: jpeg, id: id, show: true)
        XCTAssertEqual(photo.id, id)
        let again = try await client.upload(jpeg: jpeg, id: id, show: false)
        XCTAssertEqual(again.id, id, "retry with the same id must not duplicate")
        let photos = try await client.photos()
        XCTAssertEqual(photos.filter { $0.id == id }.count, 1)
        let thumb = try await client.thumbnail(id: id)
        XCTAssertNotNil(UIImage(data: thumb))

        try await client.display(.show, photoID: id)
        let status = try await client.status()
        XCTAssertEqual(status.currentPhotoId, id)

        var settings = try await client.settings()
        settings.intervalSeconds = 60
        settings.sleepStart = "22:00"
        settings.sleepEnd = "07:00"
        let saved = try await client.update(settings)
        XCTAssertEqual(saved.sleepStart, "22:00")
        settings.sleepStart = nil
        settings.sleepEnd = nil
        let cleared = try await client.update(settings)
        XCTAssertNil(cleared.sleepStart)

        let order = try await client.photos().map(\.id).reversed()
        try await client.reorder(Array(order))
        let reordered = try await client.photos().map(\.id)
        XCTAssertEqual(reordered, Array(order))

        try await client.delete(photoID: id)
        let remaining = try await client.photos()
        XCTAssertFalse(remaining.contains { $0.id == id })

        let nets = try await client.networks()
        XCTAssertTrue(nets.contains { $0.ssid == "Home" })
    }
}
