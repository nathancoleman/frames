import Foundation
import Observation
import Photos
import PhotosUI
import SwiftUI

struct FrameRoute: Hashable { var id: String }
struct AlbumRoute: Hashable { var id: String }

struct UploadProgress: Equatable {
    var done = 0
    var total: Int
    var failed = 0
}

/// The signed-in state, frames and albums the app shows. Views read it from the environment and
/// call its methods; each method talks to the server and then updates the local copy.
@MainActor
@Observable
final class AppModel {
    enum Tab: Hashable { case frames, albums, settings }

    private(set) var isSignedIn: Bool
    var me: Me?
    var frames: [Frame] = []
    var albums: [Album] = []
    var photos: [String: [Photo]] = [:]
    var uploads: [String: UploadProgress] = [:]
    var framesLoaded = false
    var albumsLoaded = false

    var selectedTab: Tab = .frames
    var framesPath = NavigationPath()
    var albumsPath = NavigationPath()

    /// The last error a screen didn't show itself; the root view puts it in an alert.
    var alert: String?

    @ObservationIgnored let api: APIClient
    @ObservationIgnored let images: ImageStore
    @ObservationIgnored let sync: SharedAlbumSync
    @ObservationIgnored let push = PushRegistrar()
    @ObservationIgnored let places: any PlaceNaming

    init(api: APIClient? = nil, places: (any PlaceNaming)? = nil) {
        let relay = UnauthorizedRelay()
        var client = api ?? APIClient(onUnauthorized: { relay.fire() })
        #if DEBUG
        if api == nil, SampleMode.isOn { client = SampleMode.makeAPI() }
        #endif
        self.api = client
        self.isSignedIn = client.isSignedIn
        self.images = ImageStore(api: client)
        let places = places ?? PlaceNamer.shared
        self.places = places
        self.sync = SharedAlbumSync(api: client, library: PhotoLibrary(), places: places)
        relay.set { [weak self] in
            Task { @MainActor in self?.sessionEnded() }
        }
    }

    /// True when running on the DEBUG sample server (`-SampleData`).
    var isSampleData: Bool {
        #if DEBUG
        api.baseURL == SampleMode.baseURL
        #else
        false
        #endif
    }

    // MARK: Session

    func signIn(identityToken: String, name: String?) async throws {
        signedIn(try await api.signInWithApple(identityToken: identityToken, name: name))
    }

    #if DEBUG
    /// `POST /api/auth/dev`, only on a server started with FRAMES_DEV=1.
    func devSignIn() async throws {
        signedIn(try await api.devSignIn(sub: "dev-simulator", name: "Nathan"))
    }
    #endif

    private func signedIn(_ auth: AuthResponse) {
        Keychain.sessionToken = auth.token
        me = Me(user: auth.user, household: auth.household)
        isSignedIn = true
        // MainTabs appears now and runs didSignIn().
    }

    /// Everything that follows a sign-in or a launch while signed in.
    func didSignIn() async {
        async let me = refreshMe()
        async let frames = refreshFrames()
        async let albums = refreshAlbums()
        _ = await (me, frames, albums)
        guard !isSampleData else { return }
        let api = self.api, push = self.push
        Task { await push.register(api: api) }
        await syncSharedAlbums()
    }

    func signOut() async {
        await push.unregister(api: api)
        try? await api.signOut()
        sessionEnded()
    }

    private func sessionEnded() {
        guard isSignedIn else { return }
        Keychain.sessionToken = nil
        isSignedIn = false
        me = nil
        frames = []
        albums = []
        photos = [:]
        framesLoaded = false
        albumsLoaded = false
        framesPath = NavigationPath()
        albumsPath = NavigationPath()
        selectedTab = .frames
        images.removeAll()
    }

    func refreshMe() async {
        if let fresh = try? await api.me() { me = fresh }
    }

    func setNotify(_ notify: NotifySettings) async {
        guard var current = me else { return }
        let old = current.notify
        current.notify = notify
        me = current
        do {
            if let fresh = try await api.updateNotify(notify) { me = fresh }
        } catch {
            me?.notify = old
            show(error)
        }
    }

    // MARK: Frames

    func open(frameId: String) {
        selectedTab = .frames
        var path = NavigationPath()
        path.append(FrameRoute(id: frameId))
        framesPath = path
        Task { await refreshFrame(frameId) }
    }

    func frame(_ id: String) -> Frame? {
        frames.first { $0.id == id }
    }

    func refreshFrames() async {
        do {
            frames = try await api.frames()
            framesLoaded = true
        } catch {
            if !framesLoaded { framesLoaded = true }
            showQuietly(error)
        }
    }

    func refreshFrame(_ id: String) async {
        guard let fresh = try? await api.frame(id: id) else { return }
        upsert(fresh)
    }

    func upsert(_ frame: Frame) {
        if let i = frames.firstIndex(where: { $0.id == frame.id }) {
            frames[i] = frame
        } else {
            frames.append(frame)
        }
    }

    /// Applies the change at once and sends it; puts the frame back if the server says no.
    func update(_ id: String, _ patch: FramePatch, local: (inout Frame) -> Void) async {
        guard let i = frames.firstIndex(where: { $0.id == id }) else { return }
        let before = frames[i]
        local(&frames[i])
        do {
            upsert(try await api.updateFrame(id: id, patch))
        } catch {
            upsert(before)
            show(error)
        }
    }

    /// Hides the photo a frame is showing and moves it on, as Hide this photo does on the frame.
    func hideCurrent(_ frameId: String) async {
        guard let photoId = frame(frameId)?.current?.photoId else { return }
        do {
            try await api.hidePhoto(frameId: frameId, photoId: photoId)
            if let i = frames.firstIndex(where: { $0.id == frameId }) { frames[i].hiddenCount += 1 }
            await step(frameId, forward: true)
        } catch {
            show(error)
        }
    }

    /// Holds a frame on its current photo, or lets it move on.
    func setPaused(_ frameId: String, _ paused: Bool) async {
        if let i = frames.firstIndex(where: { $0.id == frameId }) { frames[i].paused = paused }
        await command(frameId, paused ? .pause : .play)
    }

    /// Brings back the photos someone hid from a frame's screen.
    func unhidePhotos(_ frameId: String) async {
        do {
            try await api.unhidePhotos(frameId: frameId)
            if let i = frames.firstIndex(where: { $0.id == frameId }) { frames[i].hiddenCount = 0 }
        } catch {
            show(error)
        }
        await refreshFrame(frameId)
    }

    func command(_ id: String, _ action: FrameAction, photoId: String? = nil) async {
        if action == .sleep || action == .wake, let i = frames.firstIndex(where: { $0.id == id }) {
            frames[i].awake = action == .wake
        }
        do {
            try await api.sendCommand(frameId: id, action: action, photoId: photoId)
            // The frame acts within a second or two; pick up what it's showing now.
            try? await Task.sleep(for: .seconds(1.5))
            await refreshFrame(id)
        } catch {
            show(error)
            await refreshFrame(id)
        }
    }

    /// The frame's rotation as the server builds it: its albums in the household's album order,
    /// each album's photos in album order. Empty until those photos are loaded.
    func playlist(for frame: Frame) -> [CurrentPhoto] {
        albums.filter { frame.albumIds.contains($0.id) }.flatMap { album in
            (photos[album.id] ?? []).map { CurrentPhoto(photoId: $0.id, albumId: album.id) }
        }
    }

    /// The photos the frame shows after the current one.
    func upNext(for frame: Frame, count: Int = 10) -> [CurrentPhoto] {
        let list = playlist(for: frame)
        guard !list.isEmpty else { return [] }
        let start = (list.firstIndex { $0.photoId == frame.current?.photoId } ?? -1) + 1
        return (0..<min(count, list.count)).map { list[(start + $0) % list.count] }
            .filter { $0.photoId != frame.current?.photoId }
    }

    /// Shows a photo on a frame now; the preview changes at once.
    func show(_ photoId: String, albumId: String, on frameId: String) async {
        if let i = frames.firstIndex(where: { $0.id == frameId }) {
            frames[i].current = CurrentPhoto(photoId: photoId, albumId: albumId)
            frames[i].awake = true
        }
        await command(frameId, .show, photoId: photoId)
    }

    /// Moves the frame's preview to the photo before or after the current one in its albums at
    /// once, then tells the frame. The next refresh shows what the frame really picked.
    func step(_ id: String, forward: Bool) async {
        if let i = frames.firstIndex(where: { $0.id == id }) {
            let playlist = playlist(for: frames[i])
            if !playlist.isEmpty {
                let index = playlist.firstIndex { $0.photoId == frames[i].current?.photoId } ?? -1
                let next = forward ? (index + 1) % playlist.count : (index - 1 + playlist.count) % playlist.count
                frames[i].current = playlist[next]
                frames[i].awake = true
            }
        }
        await command(id, forward ? .next : .previous)
    }

    /// Loads the photos of a frame's albums so the preview can step through them.
    func loadPhotos(for frame: Frame) async {
        for albumId in frame.albumIds where photos[albumId] == nil {
            await refreshPhotos(albumId)
        }
    }

    // MARK: Order

    /// Live reflow while dragging a frame card over another.
    func moveFrame(_ id: String, over target: String) {
        let order = Reorder.move(frames.map(\.id), id, to: target)
        frames = Reorder.apply(order, to: frames)
    }

    /// Saves the frame order; puts back `previous` if the server says no.
    @discardableResult
    func saveFrameOrder(previous: [Frame]) async -> Bool {
        let ids = frames.map(\.id)
        guard ids != previous.map(\.id) else { return true }
        do {
            try await api.reorderFrames(ids)
            return true
        } catch {
            frames = previous
            show(error)
            return false
        }
    }

    func moveAlbum(_ id: String, over target: String) {
        let order = Reorder.move(albums.map(\.id), id, to: target)
        albums = Reorder.apply(order, to: albums)
    }

    @discardableResult
    func saveAlbumOrder(previous: [Album]) async -> Bool {
        let ids = albums.map(\.id)
        guard ids != previous.map(\.id) else { return true }
        do {
            try await api.reorderAlbums(ids)
            return true
        } catch {
            albums = previous
            show(error)
            return false
        }
    }

    func movePhoto(_ id: String, over target: String, in albumId: String) {
        guard let list = photos[albumId] else { return }
        photos[albumId] = Reorder.apply(Reorder.move(list.map(\.id), id, to: target), to: list)
    }

    @discardableResult
    func savePhotoOrder(albumId: String, previous: [Photo]) async -> Bool {
        guard let list = photos[albumId] else { return true }
        let ids = list.map(\.id)
        guard ids != previous.map(\.id) else { return true }
        do {
            try await api.reorderPhotos(albumId: albumId, ids)
            updatePreview(albumId)
            return true
        } catch {
            photos[albumId] = previous
            show(error)
            return false
        }
    }

    func movePhotosToFront(_ ids: Set<String>, in albumId: String) async {
        guard let list = photos[albumId] else { return }
        let previous = list
        withAnimation(.snappy) {
            photos[albumId] = Reorder.apply(Reorder.moveToFront(list.map(\.id), selected: ids), to: list)
        }
        await savePhotoOrder(albumId: albumId, previous: previous)
    }

    /// Keeps a collage cover current after photos move, before the server's copy comes back.
    private func updatePreview(_ albumId: String) {
        guard let i = albums.firstIndex(where: { $0.id == albumId }), let list = photos[albumId] else { return }
        let cover = albums[i].coverPhotoId.flatMap { id in list.contains { $0.id == id } ? id : nil }
        albums[i].previewPhotoIds = Array(([cover].compactMap { $0 } + list.map(\.id).filter { $0 != cover }).prefix(4))
        albums[i].photoCount = list.count
    }

    func setCover(_ photoId: String, of albumId: String) async {
        guard let i = albums.firstIndex(where: { $0.id == albumId }) else { return }
        let before = albums[i]
        albums[i].coverPhotoId = photoId
        updatePreview(albumId)
        do {
            let saved = try await api.setAlbumCover(id: albumId, photoId: photoId)
            if let j = albums.firstIndex(where: { $0.id == albumId }) { albums[j] = saved }
        } catch {
            if let j = albums.firstIndex(where: { $0.id == albumId }) { albums[j] = before }
            show(error)
        }
    }

    /// Puts an album on a frame or takes it off.
    func setAlbum(_ albumId: String, on frameId: String, _ on: Bool) async {
        guard let frame = frame(frameId) else { return }
        var ids = frame.albumIds.filter { $0 != albumId }
        if on { ids.append(albumId) }
        await update(frameId, FramePatch(albumIds: ids)) { $0.albumIds = ids }
    }

    func removeFrame(_ id: String) async -> Bool {
        do {
            try await api.deleteFrame(id: id)
            frames.removeAll { $0.id == id }
            return true
        } catch {
            show(error)
            return false
        }
    }

    // MARK: Albums

    func album(_ id: String) -> Album? {
        albums.first { $0.id == id }
    }

    func frames(showing albumId: String) -> [Frame] {
        frames.filter { $0.albumIds.contains(albumId) }
    }

    func refreshAlbums() async {
        do {
            albums = try await api.albums()
            albumsLoaded = true
        } catch {
            if !albumsLoaded { albumsLoaded = true }
            showQuietly(error)
        }
    }

    func refreshPhotos(_ albumId: String) async {
        do {
            photos[albumId] = try await api.photos(albumId: albumId)
        } catch {
            showQuietly(error)
        }
    }

    func createAlbum(name: String) async -> Album? {
        do {
            let album = try await api.createAlbum(name: name, kind: .upload)
            albums.insert(album, at: 0)
            photos[album.id] = []
            return album
        } catch {
            show(error)
            return nil
        }
    }

    /// Links an iCloud shared album on this iPhone and sends its photos.
    func linkSharedAlbum(_ shared: LocalSharedAlbum) async -> Album? {
        do {
            let album = try await api.createAlbum(name: shared.title, kind: .shared, sourceId: shared.id)
            albums.insert(album, at: 0)
            photos[album.id] = []
            Task { await syncSharedAlbums(only: album.id) }
            return album
        } catch {
            show(error)
            return nil
        }
    }

    func renameAlbum(_ id: String, to name: String) async {
        do {
            let album = try await api.renameAlbum(id: id, name: name)
            if let i = albums.firstIndex(where: { $0.id == id }) { albums[i] = album }
        } catch {
            show(error)
        }
    }

    func deleteAlbum(_ id: String) async -> Bool {
        do {
            try await api.deleteAlbum(id: id)
            albums.removeAll { $0.id == id }
            photos[id] = nil
            for i in frames.indices { frames[i].albumIds.removeAll { $0 == id } }
            return true
        } catch {
            show(error)
            return false
        }
    }

    func deletePhoto(_ photo: Photo) async {
        let before = photos[photo.albumId]
        withAnimation(.snappy) { photos[photo.albumId]?.removeAll { $0.id == photo.id } }
        updatePreview(photo.albumId)
        do {
            try await api.deletePhoto(id: photo.id)
            images.remove(photo.id)
            await refreshAlbums()
        } catch {
            photos[photo.albumId] = before
            show(error)
        }
    }

    func removePhotos(_ ids: Set<String>, from albumId: String) async {
        let before = photos[albumId]
        withAnimation(.snappy) { photos[albumId]?.removeAll { ids.contains($0.id) } }
        var failed: Error?
        for id in ids {
            do {
                try await api.deletePhoto(id: id)
                images.remove(id)
            } catch {
                failed = error
            }
        }
        if let failed {
            photos[albumId] = before
            await refreshPhotos(albumId)
            show(failed)
        }
        updatePreview(albumId)
        await refreshAlbums()
    }

    func photo(_ id: String, in albumId: String) -> Photo? {
        photos[albumId]?.first { $0.id == id }
    }

    /// Saves a photo's caption, location and caption position. The change shows at once; the
    /// photo goes back to how it was if the server says no. Blank text clears a field.
    @discardableResult
    func updateCaption(_ photoId: String, in albumId: String, caption: String?, location: String?,
                       position: CaptionPosition, fit: PhotoFit? = nil) async -> Bool {
        guard let before = photo(photoId, in: albumId) else { return false }
        let patch = PhotoPatch(from: before, caption: caption, location: location, position: position, fit: fit)
        guard !patch.isEmpty else { return true }
        replace(patch.applied(to: before))
        do {
            var saved = try await api.updatePhoto(id: photoId, patch)
            if saved.albumId.isEmpty { saved.albumId = albumId }
            replace(saved)
            return true
        } catch {
            replace(before)
            show(error)
            return false
        }
    }

    private func replace(_ photo: Photo) {
        guard let i = photos[photo.albumId]?.firstIndex(where: { $0.id == photo.id }) else { return }
        photos[photo.albumId]?[i] = photo
    }

    func added(_ photo: Photo) {
        var list = photos[photo.albumId] ?? []
        if !list.contains(where: { $0.id == photo.id }) { list.insert(photo, at: 0) }
        withAnimation(.smooth) { photos[photo.albumId] = list }
        updatePreview(photo.albumId)
    }

    /// Sends photos picked in Photos to an upload album, one at a time, so the progress bar moves
    /// steadily and a big batch never holds many full-size originals in memory.
    func upload(_ items: [PhotosPickerItem], to albumId: String) {
        guard !items.isEmpty, uploads[albumId] == nil else { return }
        uploads[albumId] = UploadProgress(total: items.count)
        Task {
            var lastError: Error?
            for item in items {
                do {
                    guard let data = try await item.loadTransferable(type: Data.self) else { throw PhotoLibraryError.unreadable }
                    let sourceId = item.itemIdentifier
                    let details = sourceId.flatMap(PhotoLibrary.details(for:))
                    // Read the position before ImagePrep strips the metadata: Photos' own when the
                    // app can see the asset, else the file's EXIF GPS.
                    let prepared = await Task.detached(priority: .userInitiated) {
                        (ImagePrep.uploadJPEG(from: data), Coordinate(imageData: data))
                    }.value
                    guard let jpeg = prepared.0 else { throw PhotoLibraryError.unreadable }
                    let coordinate = details?.coordinate ?? prepared.1
                    let location: String? = if let coordinate { await places.name(for: coordinate) } else { nil }
                    let photo = try await api.uploadPhoto(albumId: albumId, PhotoUpload(jpeg: jpeg, sourceId: sourceId,
                                                                                        takenAt: details?.takenAt, location: location))
                    added(photo)
                } catch {
                    lastError = error
                    uploads[albumId]?.failed += 1
                }
                uploads[albumId]?.done += 1
            }
            let failed = uploads[albumId]?.failed ?? 0
            uploads[albumId] = nil
            await refreshAlbums()
            if failed > 0, let lastError {
                let count = failed == 1 ? "One photo wasn't sent." : "\(failed) photos weren't sent."
                alert = "\(count) \(Self.message(for: lastError))"
            }
        }
    }

    // MARK: Shared albums

    var isSyncing: Bool { sync.isRunning }

    func syncSharedAlbums(only albumId: String? = nil) async {
        guard isSignedIn, !isSampleData else { return }
        if albums.isEmpty { await refreshAlbums() }
        let targets = albums.filter { albumId == nil || $0.id == albumId }
        let report = await sync.run(albums: targets)
        if report.touchedAlbums > 0 {
            await refreshAlbums()
            for id in report.albumIds where photos[id] != nil { await refreshPhotos(id) }
        }
        if let message = report.errorMessage, albumId != nil { alert = message }
    }

    // MARK: Errors

    func show(_ error: Error) {
        if case APIError.status(401, _) = error { return }
        alert = Self.message(for: error)
    }

    /// For background refreshes: keep quiet about being offline, since the screen still shows
    /// what it had.
    private func showQuietly(_ error: Error) {
        if (error as? URLError) != nil { return }
        show(error)
    }

    static func message(for error: Error) -> String {
        userMessage(for: error)
    }
}

/// Passes the API client's "session ended" signal back to the model that owns the client.
private final class UnauthorizedRelay: @unchecked Sendable {
    private let lock = NSLock()
    private var handler: (@Sendable () -> Void)?

    func set(_ handler: @escaping @Sendable () -> Void) {
        lock.withLock { self.handler = handler }
    }

    func fire() {
        lock.withLock { handler }?()
    }
}
