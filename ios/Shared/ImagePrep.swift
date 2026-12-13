import Foundation
import ImageIO
import UniformTypeIdentifiers

/// Turns any photo (HEIC, JPEG, PNG…) into an upright JPEG with no metadata, sized so the frame's
/// small CPU and 1 GB of RAM never decode a 48 MP original.
enum ImagePrep {
    /// The server takes uploads with a long edge of at most 2048 px.
    static let uploadMaxEdge = 2048

    /// An upload-ready JPEG (docs/api.md: upright, long edge ≤ 2048, no metadata).
    static func uploadJPEG(from data: Data) -> Data? {
        jpeg(from: data, maxEdge: uploadMaxEdge)
    }

    static func jpeg(from data: Data, maxEdge: Int, quality: Double = 0.85) -> Data? {
        guard let src = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary) else { return nil }
        let opts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true, // bakes in EXIF orientation
            kCGImageSourceThumbnailMaxPixelSize: maxEdge,
            kCGImageSourceShouldCacheImmediately: true,
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
        let out = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil) else { return nil }
        // No metadata: location and other EXIF stay on the phone.
        CGImageDestinationAddImage(dest, image, [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary)
        guard CGImageDestinationFinalize(dest) else { return nil }
        return out as Data
    }

    /// Long edge to send. A portrait photo cropped to fill a 1280x800 screen needs 1280 px across,
    /// so its long edge needs about 1.6x the screen's long edge.
    static func maxEdge(for screen: Screen?) -> Int {
        let long = screen.map { max($0.width, $0.height) } ?? 1280
        return min(uploadMaxEdge, Int(Double(long) * 1.6))
    }
}
