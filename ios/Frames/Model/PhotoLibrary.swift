import Foundation
import Photos

/// An iCloud shared album in this iPhone's Photos library.
struct LocalSharedAlbum: Identifiable, Hashable, Sendable {
    /// The PhotoKit collection's `localIdentifier`; the server keeps it as the album's `sourceId`.
    var id: String
    var title: String
    var count: Int
}

struct LocalAsset: Hashable, Sendable {
    var id: String
    var createdAt: Date?
    /// Where it was taken, from Photos. Only its place name is uploaded.
    var coordinate: Coordinate? = nil
}

/// What shared-album sync needs from Photos. `PhotoLibrary` is the real one; tests use a fake.
protocol PhotoAssetSource: Sendable {
    var hasFullAccess: Bool { get }
    func requestFullAccess() async -> Bool
    func sharedAlbums() -> [LocalSharedAlbum]
    func collectionExists(_ id: String) -> Bool
    /// Every image in the collection, oldest first.
    func assets(in collectionId: String) -> [LocalAsset]
    /// The asset as an upload-ready JPEG, downloading the original from iCloud if needed.
    func uploadJPEG(for assetId: String) async throws -> Data
}

enum PhotoLibraryError: LocalizedError {
    case missing, unreadable

    var errorDescription: String? {
        switch self {
        case .missing: "That photo is no longer in your library."
        case .unreadable: "Couldn't read a photo from your library."
        }
    }
}

struct PhotoLibrary: PhotoAssetSource {
    var hasFullAccess: Bool {
        PHPhotoLibrary.authorizationStatus(for: .readWrite) == .authorized
    }

    func requestFullAccess() async -> Bool {
        await PHPhotoLibrary.requestAuthorization(for: .readWrite) == .authorized
    }

    func sharedAlbums() -> [LocalSharedAlbum] {
        guard hasFullAccess else { return [] }
        let result = PHAssetCollection.fetchAssetCollections(with: .album, subtype: .albumCloudShared, options: nil)
        var out: [LocalSharedAlbum] = []
        result.enumerateObjects { collection, _, _ in
            let count = PHAsset.fetchAssets(in: collection, options: Self.imagesOnly(sorted: false)).count
            out.append(LocalSharedAlbum(id: collection.localIdentifier, title: collection.localizedTitle ?? "Shared album", count: count))
        }
        return out.sorted { $0.title.localizedStandardCompare($1.title) == .orderedAscending }
    }

    func collectionExists(_ id: String) -> Bool {
        guard hasFullAccess else { return false }
        return PHAssetCollection.fetchAssetCollections(withLocalIdentifiers: [id], options: nil).firstObject != nil
    }

    func assets(in collectionId: String) -> [LocalAsset] {
        guard let collection = PHAssetCollection.fetchAssetCollections(withLocalIdentifiers: [collectionId], options: nil).firstObject else {
            return []
        }
        let result = PHAsset.fetchAssets(in: collection, options: Self.imagesOnly(sorted: true))
        var out: [LocalAsset] = []
        out.reserveCapacity(result.count)
        result.enumerateObjects { asset, _, _ in
            out.append(LocalAsset(id: asset.localIdentifier, createdAt: asset.creationDate, coordinate: Coordinate(asset.location)))
        }
        return out
    }

    func uploadJPEG(for assetId: String) async throws -> Data {
        guard let asset = PHAsset.fetchAssets(withLocalIdentifiers: [assetId], options: nil).firstObject else {
            throw PhotoLibraryError.missing
        }
        let options = PHImageRequestOptions()
        options.isNetworkAccessAllowed = true
        options.deliveryMode = .highQualityFormat
        options.version = .current
        let data: Data = try await withCheckedThrowingContinuation { cont in
            PHImageManager.default().requestImageDataAndOrientation(for: asset, options: options) { data, _, _, info in
                if let data {
                    cont.resume(returning: data)
                } else {
                    cont.resume(throwing: (info?[PHImageErrorKey] as? Error) ?? PhotoLibraryError.unreadable)
                }
            }
        }
        guard let jpeg = ImagePrep.uploadJPEG(from: data) else { throw PhotoLibraryError.unreadable }
        return jpeg
    }

    /// Date and position of a library asset, when the app can read it (a picked photo's
    /// identifier with library access granted).
    static func details(for assetId: String) -> (takenAt: Date?, coordinate: Coordinate?)? {
        let status = PHPhotoLibrary.authorizationStatus(for: .readWrite)
        guard status == .authorized || status == .limited,
              let asset = PHAsset.fetchAssets(withLocalIdentifiers: [assetId], options: nil).firstObject else { return nil }
        return (asset.creationDate, Coordinate(asset.location))
    }

    private static func imagesOnly(sorted: Bool) -> PHFetchOptions {
        let options = PHFetchOptions()
        options.predicate = NSPredicate(format: "mediaType == %d", PHAssetMediaType.image.rawValue)
        if sorted { options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: true)] }
        return options
    }
}
