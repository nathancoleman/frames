import SwiftUI

struct AlbumsView: View {
    @Environment(AppModel.self) private var model
    @State private var naming = false
    @State private var newName = ""
    @State private var pickingShared = false
    @State private var reorder = ReorderSession()
    @State private var renaming: Album?
    @State private var deleting: Album?

    private let columns = [GridItem(.flexible(), spacing: 16), GridItem(.flexible(), spacing: 16)]

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 24) {
                if model.albumsLoaded && model.albums.isEmpty {
                    EmptyState(symbol: "photo.stack", title: "No albums yet",
                               message: "Albums hold the photos your frames show. Make one, or bring in a shared album from Photos.",
                               action: "New album") { startNew() }
                        .frame(maxWidth: .infinity)
                }
                LazyVGrid(columns: columns, spacing: 22) {
                    if !model.albumsLoaded {
                        ForEach(0..<4, id: \.self) { _ in
                            RoundedRectangle(cornerRadius: 20, style: .continuous).fill(Theme.fill)
                                .aspectRatio(1, contentMode: .fit).shimmering()
                        }
                    }
                    ForEach(model.albums) { album in
                        NavigationLink(value: AlbumRoute(id: album.id)) {
                            AlbumCard(album: album, photos: model.photos[album.id])
                        }
                        .buttonStyle(CardButtonStyle())
                        .contextMenu { menu(album) } preview: {
                            AlbumCollage(album: album, photos: model.photos[album.id])
                                .frame(width: 300, height: 300)
                                .environment(\.images, model.images)
                        }
                        .reorderable(id: album.id, session: reorder) {
                            let previous = model.albums
                            return { await model.saveAlbumOrder(previous: previous) }
                        } move: { id, target in
                            model.moveAlbum(id, over: target)
                        }
                    }
                }
                .animation(.snappy, value: model.albums.map(\.id))
                if !model.albums.isEmpty {
                    VStack(spacing: 10) {
                        Button(action: startNew) {
                            Label("New album", systemImage: "plus").frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.borderedProminent)
                        Button { pickingShared = true } label: {
                            Label("Add a shared album from Photos", systemImage: "person.2").frame(maxWidth: .infinity)
                        }
                        .buttonStyle(.bordered)
                    }
                    .controlSize(.large)
                    .font(.body.weight(.semibold))
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 24)
        }
        .reorderContainer(reorder)
        .paperBackground()
        .navigationTitle("Albums")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Menu {
                    Button(action: startNew) { Label("New album", systemImage: "plus") }
                    Button { pickingShared = true } label: { Label("Add a shared album from Photos", systemImage: "person.2") }
                } label: {
                    Label("Add", systemImage: "plus")
                }
            }
        }
        .refreshable { await model.refreshAlbums() }
        .alert("New album", isPresented: $naming) {
            TextField("Album name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Create") { create() }
        } message: {
            Text("Add photos to it, then pick it on a frame.")
        }
        .alert("Rename album", isPresented: Binding(get: { renaming != nil }, set: { if !$0 { renaming = nil } })) {
            TextField("Album name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Save") {
                let name = newName.trimmingCharacters(in: .whitespacesAndNewlines)
                if let album = renaming, !name.isEmpty, name != album.name { Task { await model.renameAlbum(album.id, to: name) } }
            }
        }
        .confirmationDialog("Delete “\(deleting?.name ?? "")”?", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }), titleVisibility: .visible) {
            Button("Delete album", role: .destructive) {
                if let album = deleting { Task { _ = await model.deleteAlbum(album.id) } }
            }
        } message: {
            Text("Its photos come off every frame. Photos in your library stay as they are.")
        }
        .sheet(isPresented: $pickingShared) {
            SharedAlbumPicker { album in
                pickingShared = false
                model.albumsPath.append(AlbumRoute(id: album.id))
            }
        }
    }

    @ViewBuilder
    private func menu(_ album: Album) -> some View {
        Button { newName = album.name; renaming = album } label: { Label("Rename", systemImage: "pencil") }
        if !model.frames.isEmpty {
            Menu {
                ForEach(model.frames) { frame in
                    Toggle(frame.name, isOn: Binding(
                        get: { frame.albumIds.contains(album.id) },
                        set: { on in Task { await model.setAlbum(album.id, on: frame.id, on) } }
                    ))
                }
            } label: {
                Label("Show on…", systemImage: "photo.on.rectangle")
            }
        }
        Divider()
        Button(role: .destructive) { deleting = album } label: { Label("Delete album", systemImage: "trash") }
    }

    private func startNew() {
        newName = ""
        naming = true
    }

    private func create() {
        let name = newName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty else { return }
        Task {
            if let album = await model.createAlbum(name: name) {
                model.albumsPath.append(AlbumRoute(id: album.id))
            }
        }
    }
}

private struct AlbumCard: View {
    let album: Album
    let photos: [Photo]?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            AlbumCollage(album: album, photos: photos)
                .overlay(alignment: .bottomLeading) {
                    if album.kind == .shared {
                        Label("Shared", systemImage: "icloud.fill")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .glass(in: Capsule())
                            .environment(\.colorScheme, .dark)
                            .padding(8)
                    }
                }
                .shadow(color: .black.opacity(0.08), radius: 8, y: 4)
            VStack(alignment: .leading, spacing: 1) {
                Text(album.name)
                    .font(Theme.heading(.headline))
                    .foregroundStyle(Theme.ink)
                    .lineLimit(1)
                Text(Format.photos(album.photoCount))
                    .font(.footnote)
                    .foregroundStyle(Theme.secondary)
                    .contentTransition(.numericText())
            }
            .padding(.horizontal, 2)
        }
        .contentShape(.contextMenuPreview, RoundedRectangle(cornerRadius: 20, style: .continuous))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(album.name), \(Format.photos(album.photoCount))\(album.kind == .shared ? ", shared album from iCloud" : "")")
        .accessibilityAddTraits(.isButton)
    }
}

#if DEBUG
#Preview("Albums") {
    let model = AppModel.sample()
    return NavigationStack { AlbumsView() }
        .environment(model)
        .environment(\.images, model.images)
        .tint(Theme.accent)
}
#endif
