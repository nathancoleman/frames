import Foundation
import Observation
import UniformTypeIdentifiers

@MainActor
@Observable
final class ShareModel {
    enum State: Equatable {
        case loading
        case signedOut
        case ready
        case sending(done: Int, total: Int)
        case sent(album: String, shownOn: String?, frames: [String])
        case failed(String)
    }

    private static let lastAlbumKey = "shareLastAlbumId"

    private(set) var state: State = .loading
    private(set) var albums: [Album] = []
    private(set) var frames: [Frame] = []
    var selectedAlbumId: String?
    var showNow = true
    /// Applies to every photo sent.
    var caption = ""

    let photoCount: Int
    @ObservationIgnored let api = APIClient()
    @ObservationIgnored let images: ImageStore
    @ObservationIgnored let places: any PlaceNaming = PlaceNamer.shared
    @ObservationIgnored private let providers: [NSItemProvider]
    @ObservationIgnored private let finish: (Bool) -> Void

    init(providers: [NSItemProvider], finish: @escaping (_ cancelled: Bool) -> Void) {
        self.providers = providers
        self.photoCount = providers.count
        self.finish = finish
        self.images = ImageStore(api: api)
    }

    /// The frames an album is on.
    func frameNames(for album: Album) -> [String] {
        frames.filter { $0.albumIds.contains(album.id) }.map(\.name)
    }

    /// The frame "Show on the frames now" shows the first photo on: the first one with the album.
    var showOnFrame: Frame? {
        guard let selectedAlbumId else { return nil }
        return frames.first { $0.albumIds.contains(selectedAlbumId) && $0.online }
            ?? frames.first { $0.albumIds.contains(selectedAlbumId) }
    }

    func load() async {
        guard api.isSignedIn else { state = .signedOut; return }
        do {
            async let albums = api.albums()
            async let frames = api.frames()
            // Shared albums mirror iCloud; anything sent to one would be removed at the next sync.
            self.albums = try await albums.filter { $0.kind == .upload }
            self.frames = (try? await frames) ?? []
            let last = UserDefaults(suiteName: ServerConfig.appGroup)?.string(forKey: Self.lastAlbumKey)
            selectedAlbumId = self.albums.first { $0.id == last }?.id ?? self.albums.first?.id
            state = .ready
        } catch APIError.status(401, _) {
            state = .signedOut
        } catch {
            state = .failed(userMessage(for: error))
        }
    }

    func send() async {
        guard let album = albums.first(where: { $0.id == selectedAlbumId }) else { return }
        UserDefaults(suiteName: ServerConfig.appGroup)?.set(album.id, forKey: Self.lastAlbumKey)
        let showOn = showNow ? showOnFrame : nil
        state = .sending(done: 0, total: providers.count)
        var sent = 0
        var lastError: Error?
        for (i, provider) in providers.enumerated() {
            do {
                let data = try await Self.loadData(provider)
                // The position comes from the file's GPS metadata, before ImagePrep drops it.
                let prepared = await Task.detached(priority: .userInitiated) {
                    (ImagePrep.uploadJPEG(from: data), Coordinate(imageData: data))
                }.value
                guard let jpeg = prepared.0 else { throw APIError.invalidResponse }
                let location: String? = if let coordinate = prepared.1 { await places.name(for: coordinate) } else { nil }
                _ = try await api.uploadPhoto(albumId: album.id, PhotoUpload(jpeg: jpeg, showOn: sent == 0 ? showOn?.id : nil,
                                                                             caption: Caption.clean(caption), location: location))
                sent += 1
            } catch {
                lastError = error
            }
            state = .sending(done: i + 1, total: providers.count)
        }
        if sent == 0, let lastError {
            state = .failed(userMessage(for: lastError))
        } else {
            state = .sent(album: album.name, shownOn: showOn?.name, frames: frameNames(for: album))
        }
    }

    func done() { finish(false) }
    func cancel() { finish(true) }

    private static func loadData(_ provider: NSItemProvider) async throws -> Data {
        try await withCheckedThrowingContinuation { cont in
            _ = provider.loadDataRepresentation(for: .image) { data, error in
                if let data { cont.resume(returning: data) } else { cont.resume(throwing: error ?? APIError.invalidResponse) }
            }
        }
    }
}
