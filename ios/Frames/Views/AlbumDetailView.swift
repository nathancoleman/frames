import Photos
import PhotosUI
import SwiftUI

struct AlbumDetailView: View {
    let albumId: String

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Namespace private var photoZoom
    @State private var picked: [PhotosPickerItem] = []
    @State private var renaming = false
    @State private var newName = ""
    @State private var confirmingDelete = false
    @State private var confirmingRemoveSelected = false
    @State private var selecting = false
    @State private var selection: Set<String> = []
    @State private var viewing: PhotoSelection?
    @State private var reorder = ReorderSession()
    @State private var pickerShown = false

    private let columns = Array(repeating: GridItem(.flexible(), spacing: 2), count: 3)

    var body: some View {
        if let album = model.album(albumId) {
            content(album)
        } else {
            EmptyState(symbol: "photo.stack", title: "This album was deleted", message: "Its photos are gone from your frames.")
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .paperBackground()
        }
    }

    private func content(_ album: Album) -> some View {
        let photos = model.photos[album.id]
        let onFrames = model.frames(showing: album.id)
        return ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                header(album, onFrames: onFrames)
                    .padding(.horizontal, 16)
                grid(album, photos: photos)
            }
            .padding(.bottom, 24)
        }
        .paperBackground()
        .reorderContainer(reorder)
        .navigationTitle(album.name)
        .toolbar { toolbar(album) }
        .safeAreaInset(edge: .top, spacing: 0) { progressBar(album) }
        .safeAreaInset(edge: .bottom, spacing: 0) { if selecting { selectionBar(album) } }
        .refreshable {
            await model.refreshPhotos(album.id)
            await model.refreshAlbums()
        }
        .task(id: album.id) { await model.refreshPhotos(album.id) }
        .photosPicker(isPresented: $pickerShown, selection: $picked, maxSelectionCount: 50, matching: .images, photoLibrary: .shared())
        .onChange(of: picked) { _, items in
            guard !items.isEmpty else { return }
            model.upload(items, to: album.id)
            picked = []
        }
        .sensoryFeedback(trigger: model.uploads[album.id] == nil) { _, finished in finished ? .success : nil }
        .alert("Rename album", isPresented: $renaming) {
            TextField("Album name", text: $newName)
            Button("Cancel", role: .cancel) {}
            Button("Save") {
                let name = newName.trimmingCharacters(in: .whitespacesAndNewlines)
                guard !name.isEmpty, name != album.name else { return }
                Task { await model.renameAlbum(album.id, to: name) }
            }
        }
        .confirmationDialog("Delete “\(album.name)”?", isPresented: $confirmingDelete, titleVisibility: .visible) {
            Button("Delete album", role: .destructive) {
                Task { if await model.deleteAlbum(album.id) { dismiss() } }
            }
        } message: {
            Text("Its photos come off every frame. Photos in your library stay as they are.")
        }
        .confirmationDialog("Remove \(Format.photos(selection.count))?", isPresented: $confirmingRemoveSelected, titleVisibility: .visible) {
            Button("Remove \(Format.photos(selection.count))", role: .destructive) {
                let ids = selection
                selection = []
                selecting = false
                Task { await model.removePhotos(ids, from: album.id) }
            }
        } message: {
            Text("They come off every frame showing this album. Your photo library isn't touched.")
        }
        .fullScreenCover(item: $viewing) { selection in
            PhotoViewer(albumId: selection.albumId, startId: selection.id)
                .navigationTransition(.zoom(sourceID: selection.id, in: photoZoom))
        }
    }

    // MARK: Pieces

    private func header(_ album: Album, onFrames: [Frame]) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text(meta(album))
                    .contentTransition(.numericText())
                Text(onFrames.isEmpty ? "Not on a frame yet" : "On \(Format.list(onFrames.map(\.name)))")
            }
            .font(.subheadline)
            .foregroundStyle(Theme.secondary)

            if album.kind == .shared {
                if model.sync.canSync(album) {
                    Button {
                        Task { await model.syncSharedAlbums(only: album.id) }
                    } label: {
                        HStack {
                            if model.sync.isRunning { ProgressView() }
                            Text(model.sync.isRunning ? "Checking for new photos" : "Send new photos now")
                        }
                        .frame(maxWidth: .infinity)
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.large)
                    .font(.body.weight(.semibold))
                    .disabled(model.sync.isRunning)
                } else {
                    Text("New photos come from the iPhone that added this shared album.")
                        .font(.footnote)
                        .foregroundStyle(Theme.secondary)
                }
            }
        }
    }

    @ViewBuilder
    private func grid(_ album: Album, photos: [Photo]?) -> some View {
        if let photos {
            if photos.isEmpty {
                EmptyState(symbol: "photo.badge.plus", title: "No photos yet",
                           message: album.kind == .upload ? "Add some and they start showing on this album's frames." : "Photos appear once the iPhone that added this album sends them.",
                           action: album.kind == .upload ? "Add photos" : nil,
                           perform: album.kind == .upload ? { pickerShown = true } : nil)
                    .frame(maxWidth: .infinity)
            } else {
                LazyVGrid(columns: columns, spacing: 2) {
                    ForEach(photos) { photo in
                        cell(photo)
                    }
                }
                .animation(.snappy, value: photos.map(\.id))
                Text("Tap a photo to see it full screen. Press and hold for options, or drag to reorder. Frames show photos in this order.")
                    .font(.footnote)
                    .foregroundStyle(Theme.secondary)
                    .padding(.horizontal, 16)
                    .padding(.top, 6)
            }
        } else {
            LazyVGrid(columns: columns, spacing: 2) {
                ForEach(0..<min(max(album.photoCount, 6), 18), id: \.self) { _ in
                    Theme.fill.aspectRatio(1, contentMode: .fit).shimmering()
                }
            }
        }
    }

    private func cell(_ photo: Photo) -> some View {
        let selected = selection.contains(photo.id)
        return Button {
            if selecting {
                if selected { selection.remove(photo.id) } else { selection.insert(photo.id) }
            } else {
                viewing = PhotoSelection(id: photo.id, albumId: photo.albumId)
            }
        } label: {
            Color.clear
                .aspectRatio(1, contentMode: .fit)
                .overlay { RemoteImage(photoId: photo.id) }
                .clipped()
                .overlay(alignment: .bottomLeading) {
                    if photo.hasCaption && !selecting {
                        Image(systemName: "captions.bubble.fill")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(.white)
                            .shadow(color: .black.opacity(0.55), radius: 2, y: 0.5)
                            .padding(5)
                            .transition(.opacity)
                            .accessibilityHidden(true)
                    }
                }
                .overlay(alignment: .bottomTrailing) {
                    if selecting {
                        Image(systemName: selected ? "checkmark.circle.fill" : "circle")
                            .font(.title2)
                            .symbolRenderingMode(.palette)
                            .foregroundStyle(.white, selected ? Theme.accent : .black.opacity(0.2))
                            .padding(6)
                            .transition(.scale.combined(with: .opacity))
                    }
                }
                .overlay { if selected { Color.white.opacity(0.2) } }
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .matchedTransitionSource(id: photo.id, in: photoZoom)
        .photoMenu(photo) { viewing = PhotoSelection(id: photo.id, albumId: photo.albumId) }
        .reorderable(id: photo.id, session: reorder, enabled: !selecting) {
            let previous = model.photos[photo.albumId] ?? []
            return { await model.savePhotoOrder(albumId: photo.albumId, previous: previous) }
        } move: { id, target in
            model.movePhoto(id, over: target, in: photo.albumId)
        }
        .sensoryFeedback(.selection, trigger: selected)
        .accessibilityLabel(accessibilityLabel(photo))
        .accessibilityAddTraits(selected ? [.isSelected, .isImage] : .isImage)
    }

    @ToolbarContentBuilder
    private func toolbar(_ album: Album) -> some ToolbarContent {
        if selecting {
            ToolbarItem(placement: .confirmationAction) {
                Button("Done") { withAnimation(.snappy) { selecting = false; selection = [] } }
            }
        } else {
            if album.kind == .upload {
                ToolbarItem(placement: .primaryAction) {
                    PhotosPicker(selection: $picked, maxSelectionCount: 50, matching: .images, photoLibrary: .shared()) {
                        Label("Add photos", systemImage: "plus")
                    }
                    .disabled(model.uploads[album.id] != nil)
                }
            }
            ToolbarItem(placement: .secondaryAction) {
                Button { withAnimation(.snappy) { selecting = true } } label: { Label("Select", systemImage: "checkmark.circle") }
                    .disabled((model.photos[album.id] ?? []).isEmpty)
            }
            ToolbarItem(placement: .secondaryAction) {
                Button { newName = album.name; renaming = true } label: { Label("Rename", systemImage: "pencil") }
            }
            ToolbarItem(placement: .secondaryAction) {
                Button(role: .destructive) { confirmingDelete = true } label: { Label("Delete album", systemImage: "trash") }
            }
        }
    }

    @ViewBuilder
    private func progressBar(_ album: Album) -> some View {
        if let progress = model.uploads[album.id] {
            VStack(alignment: .leading, spacing: 4) {
                ProgressView(value: Double(progress.done), total: Double(max(progress.total, 1)))
                    .tint(Theme.accent)
                Text("Sending \(min(progress.done + 1, progress.total)) of \(progress.total)")
                    .font(.caption)
                    .foregroundStyle(Theme.secondary)
                    .monospacedDigit()
                    .contentTransition(.numericText())
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 6)
            .background(.bar)
            .animation(.smooth, value: progress.done)
            .transition(.move(edge: .top).combined(with: .opacity))
        } else if let progress = model.sync.progress, progress.albumId == album.id, progress.total > 0 {
            VStack(alignment: .leading, spacing: 4) {
                ProgressView(value: Double(progress.done), total: Double(progress.total)).tint(Theme.accent)
                Text("Sending \(min(progress.done + 1, progress.total)) of \(progress.total) new photos")
                    .font(.caption)
                    .foregroundStyle(Theme.secondary)
                    .monospacedDigit()
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 6)
            .background(.bar)
        }
    }

    private func selectionBar(_ album: Album) -> some View {
        HStack {
            Button {
                let ids = selection
                withAnimation(.snappy) { selecting = false; selection = [] }
                Task { await model.movePhotosToFront(ids, in: album.id) }
            } label: {
                Label("Move to front", systemImage: "arrow.up.to.line")
            }
            Spacer()
            Text(selection.isEmpty ? "Select photos" : "\(selection.count) selected")
                .font(.subheadline.weight(.semibold))
                .monospacedDigit()
                .contentTransition(.numericText())
            Spacer()
            if album.kind == .upload {
                Button(role: .destructive) { confirmingRemoveSelected = true } label: {
                    Label("Remove", systemImage: "trash")
                }
                .tint(Theme.offline)
            }
        }
        .labelStyle(.iconOnly)
        .font(.title3)
        .disabled(selection.isEmpty)
        .padding(.horizontal, 24)
        .frame(minHeight: 56)
        .background(.bar)
        .animation(.snappy, value: selection.count)
    }

    private func accessibilityLabel(_ photo: Photo) -> String {
        var parts = [photo.takenAt.map { "Photo taken \($0.formatted(date: .abbreviated, time: .omitted))" } ?? "Photo"]
        if let location = photo.location { parts.append("in \(location)") }
        if let caption = photo.caption { parts.append("captioned \(caption)") }
        return parts.joined(separator: ", ")
    }

    private func meta(_ album: Album) -> String {
        var parts = [Format.photos(album.photoCount)]
        if album.kind == .shared {
            parts.append("Shared album")
            if let at = album.lastSyncedAt {
                let when = at.formatted(.relative(presentation: .named))
                parts.append(album.lastSyncedBy.map { "Last sent by \($0) \(when)" } ?? "Last sent \(when)")
            }
        }
        return parts.joined(separator: " · ")
    }
}

#if DEBUG
#Preview("Album") {
    let model = AppModel.sample()
    return NavigationStack { AlbumDetailView(albumId: "family") }
        .environment(model)
        .environment(\.images, model.images)
        .tint(Theme.accent)
}
#endif
