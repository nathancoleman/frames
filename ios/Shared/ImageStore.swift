import SwiftUI
import UIKit

/// Server photos, fetched with the session token and kept in memory and on disk. Photo ids never
/// change what they point at, so a cached copy never goes stale. Also works out each photo's
/// average color for ambient backgrounds and placeholders.
@MainActor
final class ImageStore {
    struct Loaded {
        var image: UIImage
        var average: Color
    }

    private let memory = NSCache<NSString, UIImage>()
    private var colors: [String: Color] = [:]
    private var inFlight: [String: Task<Loaded?, Never>] = [:]
    private let directory: URL?
    let api: APIClient

    init(api: APIClient) {
        self.api = api
        memory.countLimit = 400
        let base = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: ServerConfig.appGroup)?
            .appendingPathComponent("Library/Caches", isDirectory: true)
            ?? FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first
        let host = api.baseURL.host() ?? "server"
        directory = base?.appendingPathComponent("Photos/\(host)", isDirectory: true)
        if let directory { try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true) }
    }

    /// What's already in memory, so views can draw it on their first frame.
    func cached(_ photoId: String, size: PhotoSize = .thumb) -> Loaded? {
        let k = key(photoId, size)
        guard let image = memory.object(forKey: k as NSString) else { return nil }
        return Loaded(image: image, average: colors[k] ?? .gray)
    }

    /// The average color of a photo, if any size of it has loaded.
    func averageColor(_ photoId: String) -> Color? {
        colors[key(photoId, .thumb)] ?? colors[key(photoId, .large)]
    }

    func load(_ photoId: String, size: PhotoSize = .thumb) async -> Loaded? {
        let k = key(photoId, size)
        if let hit = cached(photoId, size: size) { return hit }
        if let task = inFlight[k] { return await task.value }
        let api = self.api
        let file = directory?.appendingPathComponent(k.replacingOccurrences(of: "/", with: "_") + ".jpg")
        let task = Task<Loaded?, Never> {
            let decoded: (UIImage, UIColor)? = await Task.detached(priority: .userInitiated) {
                var data = file.flatMap { try? Data(contentsOf: $0) }
                if data == nil {
                    data = try? await api.photoData(id: photoId, size: size)
                    if let data, let file { try? data.write(to: file, options: .atomic) }
                }
                guard let data, let image = UIImage(data: data)?.preparingForDisplay() else { return nil }
                return (image, Self.average(of: image))
            }.value
            guard let decoded else { return nil }
            return Loaded(image: decoded.0, average: Color(uiColor: decoded.1))
        }
        inFlight[k] = task
        let loaded = await task.value
        inFlight[k] = nil
        if let loaded {
            memory.setObject(loaded.image, forKey: k as NSString)
            colors[k] = loaded.average
        }
        return loaded
    }

    func remove(_ photoId: String) {
        for size in [PhotoSize.thumb, .large] {
            let k = key(photoId, size)
            memory.removeObject(forKey: k as NSString)
            colors[k] = nil
            if let file = directory?.appendingPathComponent(k.replacingOccurrences(of: "/", with: "_") + ".jpg") {
                try? FileManager.default.removeItem(at: file)
            }
        }
    }

    func removeAll() {
        memory.removeAllObjects()
        colors = [:]
        if let directory {
            try? FileManager.default.removeItem(at: directory)
            try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        }
    }

    private func key(_ id: String, _ size: PhotoSize) -> String {
        "\(id)/\(size.rawValue)"
    }

    /// Draws the image into one pixel to get its average color.
    nonisolated static func average(of image: UIImage) -> UIColor {
        guard let cg = image.cgImage else { return .gray }
        var pixel = [UInt8](repeating: 0, count: 4)
        let drawn: Bool = pixel.withUnsafeMutableBytes { buffer in
            guard let ctx = CGContext(data: buffer.baseAddress, width: 1, height: 1, bitsPerComponent: 8, bytesPerRow: 4,
                                      space: CGColorSpaceCreateDeviceRGB(),
                                      bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return false }
            ctx.interpolationQuality = .medium
            ctx.draw(cg, in: CGRect(x: 0, y: 0, width: 1, height: 1))
            return true
        }
        guard drawn else { return .gray }
        return UIColor(red: CGFloat(pixel[0]) / 255, green: CGFloat(pixel[1]) / 255, blue: CGFloat(pixel[2]) / 255, alpha: 1)
    }
}

private struct ImageStoreKey: EnvironmentKey {
    static let defaultValue: ImageStore? = nil
}

extension EnvironmentValues {
    var images: ImageStore? {
        get { self[ImageStoreKey.self] }
        set { self[ImageStoreKey.self] = newValue }
    }
}

/// A server photo that fills its space. Shows the photo's average color (or a shimmer) while it
/// loads, then fades the photo in.
struct RemoteImage: View {
    let photoId: String?
    var size: PhotoSize = .thumb
    var placeholder: Color = Theme.fill
    var contentMode: ContentMode = .fill
    var onColor: ((Color) -> Void)? = nil

    @Environment(\.images) private var images
    @State private var loaded: UIImage?
    @State private var shownId: String?
    @State private var average: Color?

    var body: some View {
        (contentMode == .fit && loaded != nil ? Color.clear : (average ?? placeholder))
            .overlay {
                if let loaded {
                    Image(uiImage: loaded)
                        .resizable()
                        .aspectRatio(contentMode: contentMode)
                        .transition(.opacity)
                }
            }
            .shimmering(photoId != nil && loaded == nil && average == nil)
            .clipped()
            .task(id: "\(photoId ?? "")/\(size.rawValue)") { await load() }
            .accessibilityHidden(true)
    }

    private func load() async {
        guard let photoId, let images else {
            loaded = nil
            average = nil
            return
        }
        if let hit = images.cached(photoId, size: size) {
            loaded = hit.image
            average = hit.average
            onColor?(hit.average)
            return
        }
        if shownId != photoId, let color = images.averageColor(photoId) { average = color }
        // While a large photo loads, show the thumbnail if it's here already.
        if size == .large, let thumb = images.cached(photoId, size: .thumb) {
            loaded = thumb.image
            average = thumb.average
        }
        guard let result = await images.load(photoId, size: size) else { return }
        withAnimation(.easeOut(duration: 0.35)) {
            loaded = result.image
            average = result.average
        }
        shownId = photoId
        onColor?(result.average)
    }
}
