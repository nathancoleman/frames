import Photos
import SwiftUI

/// Lists the iCloud shared albums on this iPhone and links the one picked.
struct SharedAlbumPicker: View {
    var onLinked: (Album) -> Void

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var access: PHAuthorizationStatus = PHPhotoLibrary.authorizationStatus(for: .readWrite)
    @State private var shared: [LocalSharedAlbum] = []
    @State private var loaded = false
    @State private var linking: String?

    private let library = PhotoLibrary()

    var body: some View {
        NavigationStack {
            List {
                switch access {
                case .authorized:
                    albumsSection
                case .notDetermined:
                    explainer(button: "Allow access to Photos") {
                        Task {
                            _ = await library.requestFullAccess()
                            access = PHPhotoLibrary.authorizationStatus(for: .readWrite)
                            await load()
                        }
                    }
                default:
                    explainer(button: "Open Settings") {
                        if let url = URL(string: UIApplication.openSettingsURLString) { openURL(url) }
                    }
                }
            }
            .scrollContentBackground(.hidden)
            .paperBackground()
            .navigationTitle("Shared albums on this iPhone")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
            }
            .task { await load() }
        }
    }

    private var albumsSection: some View {
        Section {
            if loaded && available.isEmpty {
                ContentUnavailableView("No shared albums to add",
                                       systemImage: "person.2.crop.square.stack",
                                       description: Text("Shared albums you make or join in Photos show up here."))
            }
            ForEach(available) { album in
                Button {
                    link(album)
                } label: {
                    HStack(spacing: 12) {
                        LocalAlbumCover(collectionId: album.id)
                            .frame(width: 52, height: 52)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        VStack(alignment: .leading, spacing: 1) {
                            Text(album.title).font(Theme.heading(.headline)).foregroundStyle(Theme.ink)
                            Text("\(Format.photos(album.count)) · Shared album")
                                .font(.caption)
                                .foregroundStyle(Theme.secondary)
                        }
                        Spacer()
                        if linking == album.id { ProgressView() }
                    }
                }
                .disabled(linking != nil)
            }
        } footer: {
            Text("Your iPhone sends new photos from the album whenever iOS lets Frames run, usually a few times a day. The album stays private.")
        }
    }

    private func explainer(button: String, action: @escaping () -> Void) -> some View {
        Section {
            VStack(alignment: .leading, spacing: 12) {
                Text("Frames needs full access to Photos to see your shared albums and send their new photos to your frames.")
                if access == .limited || access == .denied || access == .restricted {
                    Text("Choose Full Access for Photos in Settings, then come back.")
                        .foregroundStyle(.secondary)
                }
                Button(button, action: action)
                    .buttonStyle(.borderedProminent)
            }
            .padding(.vertical, 8)
        }
    }

    /// Shared albums not already linked to an album on the server.
    private var available: [LocalSharedAlbum] {
        let linked = Set(model.albums.compactMap(\.sourceId))
        return shared.filter { !linked.contains($0.id) }
    }

    private func load() async {
        guard access == .authorized else { return }
        let library = self.library
        shared = await Task.detached(priority: .userInitiated) { library.sharedAlbums() }.value
        loaded = true
    }

    private func link(_ album: LocalSharedAlbum) {
        linking = album.id
        Task {
            defer { linking = nil }
            if let created = await model.linkSharedAlbum(album) {
                onLinked(created)
            }
        }
    }
}

/// The newest photo of a shared album on this iPhone, from Photos.
private struct LocalAlbumCover: View {
    let collectionId: String
    @State private var image: UIImage?

    var body: some View {
        Theme.fill
            .overlay {
                if let image {
                    Image(uiImage: image).resizable().scaledToFill().transition(.opacity)
                } else {
                    Image(systemName: "person.2").foregroundStyle(Theme.secondary)
                }
            }
            .clipped()
            .task(id: collectionId) {
                guard let collection = PHAssetCollection.fetchAssetCollections(withLocalIdentifiers: [collectionId], options: nil).firstObject else { return }
                let options = PHFetchOptions()
                options.sortDescriptors = [NSSortDescriptor(key: "creationDate", ascending: false)]
                options.fetchLimit = 1
                guard let asset = PHAsset.fetchAssets(in: collection, options: options).firstObject else { return }
                let request = PHImageRequestOptions()
                request.isNetworkAccessAllowed = true
                request.deliveryMode = .opportunistic
                PHImageManager.default().requestImage(for: asset, targetSize: CGSize(width: 156, height: 156), contentMode: .aspectFill, options: request) { result, _ in
                    guard let result else { return }
                    Task { @MainActor in withAnimation(.smooth) { image = result } }
                }
            }
            .accessibilityHidden(true)
    }
}
