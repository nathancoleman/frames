import Foundation
import Observation

/// What one shared album needs to match the iCloud shared album on this iPhone.
struct SyncPlan: Equatable, Sendable {
    /// Local asset ids to upload, in the order given.
    var uploads: [String]
    /// Server photo ids the server will delete on `/sync`, because their asset left the album.
    var removals: [String]
}

/// Mirrors iCloud shared albums on this iPhone into their `shared` albums on the server: uploads
/// the assets the server doesn't have, then posts `/sync` with every asset id so the server drops
/// the ones that were removed. Runs on launch and foreground, from "Send new photos now", and in
/// background app refresh.
@MainActor
@Observable
final class SharedAlbumSync {
    struct Progress: Equatable {
        var albumId: String
        var done: Int
        var total: Int
    }

    struct Report: Equatable {
        var albumIds: [String] = []
        var uploaded = 0
        var removed = 0
        var errorMessage: String?
        var touchedAlbums: Int { albumIds.count }
    }

    private(set) var isRunning = false
    private(set) var progress: Progress?

    @ObservationIgnored let api: APIClient
    @ObservationIgnored let library: any PhotoAssetSource
    @ObservationIgnored let places: any PlaceNaming

    init(api: APIClient, library: any PhotoAssetSource, places: any PlaceNaming = PlaceNamer.shared) {
        self.api = api
        self.library = library
        self.places = places
    }

    /// The pure diff: which local assets to upload and which server photos the sync will drop.
    nonisolated static func plan(serverPhotos: [Photo], localAssetIds: [String]) -> SyncPlan {
        let onServer = Set(serverPhotos.compactMap(\.sourceId))
        let local = Set(localAssetIds)
        var seen = Set<String>()
        let uploads = localAssetIds.filter { !onServer.contains($0) && seen.insert($0).inserted }
        let removals = serverPhotos.filter { photo in
            guard let source = photo.sourceId else { return true }
            return !local.contains(source)
        }.map(\.id)
        return SyncPlan(uploads: uploads, removals: removals)
    }

    /// Shared albums from `albums` that this iPhone can send.
    func syncable(_ albums: [Album]) -> [Album] {
        guard library.hasFullAccess else { return [] }
        return albums.filter { album in
            album.kind == .shared && album.sourceId.map(library.collectionExists) == true
        }
    }

    func canSync(_ album: Album) -> Bool {
        !syncable([album]).isEmpty
    }

    @discardableResult
    func run(albums: [Album]) async -> Report {
        var report = Report()
        guard !isRunning else { return report }
        let targets = syncable(albums)
        guard !targets.isEmpty else { return report }
        isRunning = true
        defer { isRunning = false; progress = nil }

        for album in targets {
            guard !Task.isCancelled, let sourceId = album.sourceId else { break }
            do {
                let local = library.assets(in: sourceId)
                let server = try await api.photos(albumId: album.id)
                let plan = Self.plan(serverPhotos: server, localAssetIds: local.map(\.id))
                let byId = Dictionary(local.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })

                progress = Progress(albumId: album.id, done: 0, total: plan.uploads.count)
                for (i, assetId) in plan.uploads.enumerated() {
                    if Task.isCancelled { break }
                    do {
                        let asset = byId[assetId]
                        // The place name comes from Photos' position for the asset; the JPEG
                        // itself carries no metadata.
                        let location: String? = if let coordinate = asset?.coordinate { await places.name(for: coordinate) } else { nil }
                        let jpeg = try await library.uploadJPEG(for: assetId)
                        _ = try await api.uploadPhoto(albumId: album.id, PhotoUpload(jpeg: jpeg, sourceId: assetId, takenAt: asset?.createdAt, location: location))
                        report.uploaded += 1
                    } catch let error as APIError {
                        throw error
                    } catch {
                        // One unreadable photo (say, an iCloud download that failed) shouldn't stop
                        // the rest; the next run tries it again.
                        report.errorMessage = AppModel.message(for: error)
                    }
                    progress = Progress(albumId: album.id, done: i + 1, total: plan.uploads.count)
                }
                if Task.isCancelled { break }
                report.removed += try await api.syncAlbum(id: album.id, sourceIds: local.map(\.id))
                report.albumIds.append(album.id)
            } catch {
                report.errorMessage = AppModel.message(for: error)
            }
        }
        return report
    }
}
