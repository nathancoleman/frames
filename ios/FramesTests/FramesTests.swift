import ImageIO
import UIKit
import XCTest
@testable import Frames

/// ImagePrep: every upload is an upright, metadata-free JPEG no bigger than the server allows.
final class FramesTests: XCTestCase {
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

    func testUploadJPEGUsesServerLimit() throws {
        let src = try makeJPEG(width: 3000, height: 1000, orientation: 1)
        let out = try XCTUnwrap(ImagePrep.uploadJPEG(from: src))
        let image = try XCTUnwrap(UIImage(data: out)?.cgImage)
        XCTAssertEqual(max(image.width, image.height), 2048)
    }

    func testMaxEdgeForScreen() {
        XCTAssertEqual(ImagePrep.maxEdge(for: .init(width: 1280, height: 800)), 2048)
        XCTAssertEqual(ImagePrep.maxEdge(for: .init(width: 1024, height: 600)), 1638)
        XCTAssertEqual(ImagePrep.maxEdge(for: nil), 2048)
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
