import Foundation
import Observation
import PhotosUI
import SwiftUI
import UIKit

/// One frame's photos and controls, for FrameDetailView.
@MainActor
@Observable
final class FrameModel {
    let frameID: String
    private let store: FrameStore
    private(set) var photos: [FramePhoto] = []
    private(set) var status: FrameStatus?
    private(set) var loaded = false
    private(set) var upload: (done: Int, total: Int)?
    var error: String?

    init(frameID: String, store: FrameStore) {
        self.frameID = frameID
        self.store = store
    }

    var client: FrameClient? { store.client(for: frameID) }

    func load() async {
        guard let client else {
            error = FrameError.unreachable.message
            return
        }
        do {
            async let p = client.photos()
            async let s = client.status()
            photos = try await p
            status = try? await s
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
        loaded = true
    }

    /// Converts and uploads in order; the last photo goes on screen so you see it land.
    func upload(_ items: [PhotosPickerItem]) async {
        guard let client, !items.isEmpty else { return }
        let maxEdge = ImagePrep.maxEdge(for: store.frame(frameID)?.screen)
        upload = (0, items.count)
        defer { upload = nil }
        var failures = 0
        for (i, item) in items.enumerated() {
            do {
                guard let data = try await item.loadTransferable(type: Data.self) else { failures += 1; continue }
                let jpeg = await Task.detached(priority: .userInitiated) { ImagePrep.jpeg(from: data, maxEdge: maxEdge) }.value
                guard let jpeg else { failures += 1; continue }
                let photo = try await retrying { try await client.upload(jpeg: jpeg, id: UUID().uuidString, show: i == items.count - 1) }
                ThumbnailCache.shared.store(jpeg, frameID: frameID, photoID: photo.id)
                if !photos.contains(photo) { photos.append(photo) }
            } catch {
                failures += 1
                self.error = error.localizedDescription
            }
            upload = (i + 1, items.count)
        }
        if failures > 0 { error = "\(failures) of \(items.count) photos didn't upload." }
        status = try? await client.status()
    }

    func delete(_ photo: FramePhoto) async {
        guard let client else { return }
        do {
            try await client.delete(photoID: photo.id)
            photos.removeAll { $0.id == photo.id }
        } catch {
            self.error = error.localizedDescription
        }
    }

    func reorder(_ ids: [String]) async {
        guard let client else { return }
        let previous = photos
        photos = ids.compactMap { id in previous.first { $0.id == id } }
        do {
            try await client.reorder(ids)
        } catch {
            photos = previous
            self.error = error.localizedDescription
        }
    }

    func display(_ action: DisplayAction, photo: FramePhoto? = nil) async {
        guard let client else { return }
        do {
            try await client.display(action, photoID: photo?.id)
            status = try? await client.status()
        } catch {
            self.error = error.localizedDescription
        }
    }

    /// One retry: frames on weak 2.4 GHz Wi-Fi drop the odd request. Same id, so no duplicates.
    private func retrying<T>(_ op: () async throws -> T) async throws -> T {
        do {
            return try await op()
        } catch let e as FrameError where e.status == 0 {
            try await Task.sleep(for: .seconds(1))
            return try await op()
        }
    }
}

/// Thumbnails in memory, keyed by frame and photo; photo ids never change content.
final class ThumbnailCache: @unchecked Sendable {
    static let shared = ThumbnailCache()
    private let cache = NSCache<NSString, UIImage>()

    init() {
        cache.countLimit = 600
    }

    func image(frameID: String, photoID: String) -> UIImage? {
        cache.object(forKey: "\(frameID)/\(photoID)" as NSString)
    }

    func store(_ data: Data, frameID: String, photoID: String) {
        guard let image = UIImage(data: data)?.preparingThumbnail(of: CGSize(width: 360, height: 360)) else { return }
        cache.setObject(image, forKey: "\(frameID)/\(photoID)" as NSString)
    }
}
