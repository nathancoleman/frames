import SwiftUI
import UniformTypeIdentifiers

/// Which photo to open full screen.
struct PhotoSelection: Identifiable, Hashable {
    var id: String
    var albumId: String
}

/// A server photo for the share sheet. The full-size JPEG is fetched only when shared.
struct SharablePhoto: Transferable {
    let id: String
    let api: APIClient

    static var transferRepresentation: some TransferRepresentation {
        DataRepresentation(exportedContentType: .jpeg) { photo in
            try await photo.api.photoData(id: photo.id, size: .large)
        }
        .suggestedFileName("Photo.jpg")
    }
}

extension AppModel {
    /// Frames to offer "Show on…" for: those with the photo's album, or every frame if none.
    func framesToShow(albumId: String) -> [Frame] {
        let showing = frames(showing: albumId)
        return showing.isEmpty ? frames : showing
    }

    func sharable(_ photoId: String) -> SharablePhoto {
        SharablePhoto(id: photoId, api: api)
    }

    func sharePreview(_ photoId: String) -> SharePreview<Image, Never> {
        if let thumb = images.cached(photoId)?.image {
            return SharePreview("Photo", image: Image(uiImage: thumb))
        }
        return SharePreview("Photo", image: Image(systemName: "photo"))
    }
}

/// The long-press menu for a photo anywhere in the app.
struct PhotoMenu: ViewModifier {
    let photo: Photo
    var onView: (() -> Void)? = nil

    @Environment(AppModel.self) private var model
    @State private var confirmingRemove = false
    @State private var editingCaption: CaptionTarget?

    func body(content: Content) -> some View {
        let album = model.album(photo.albumId)
        content
            .contextMenu {
                if let onView {
                    Button(action: onView) { Label("View photo", systemImage: "arrow.up.left.and.arrow.down.right") }
                }
                Button {
                    editingCaption = CaptionTarget(photoId: photo.id, albumId: photo.albumId)
                } label: {
                    Label(photo.hasCaption ? "Edit caption" : "Add caption", systemImage: "captions.bubble")
                }
                ForEach(model.framesToShow(albumId: photo.albumId)) { frame in
                    Button {
                        Task { await model.show(photo.id, albumId: photo.albumId, on: frame.id) }
                    } label: {
                        Label("Show on \(frame.name) now", systemImage: "photo.on.rectangle")
                    }
                    .disabled(!frame.online)
                }
                Button {
                    Task { await model.setCover(photo.id, of: photo.albumId) }
                } label: {
                    Label("Make album cover", systemImage: "square.grid.2x2")
                }
                .disabled(album?.coverPhotoId == photo.id)
                ShareLink(item: model.sharable(photo.id), preview: model.sharePreview(photo.id)) {
                    Label("Share", systemImage: "square.and.arrow.up")
                }
                if album?.kind == .upload {
                    Divider()
                    Button(role: .destructive) { confirmingRemove = true } label: {
                        Label("Remove from album", systemImage: "trash")
                    }
                }
            } preview: {
                RemoteImage(photoId: photo.id, size: .large)
                    .aspectRatio(photo.width > 0 && photo.height > 0 ? CGFloat(photo.width) / CGFloat(photo.height) : 1, contentMode: .fit)
                    .frame(idealWidth: 380)
                    .environment(\.images, model.images)
            }
            .confirmationDialog("Remove this photo from “\(album?.name ?? "the album")”?", isPresented: $confirmingRemove, titleVisibility: .visible) {
                Button("Remove photo", role: .destructive) { Task { await model.deletePhoto(photo) } }
            } message: {
                Text("It comes off every frame showing this album. Your photo library isn't touched.")
            }
            .sheet(item: $editingCaption) { target in
                CaptionEditor(target)
            }
    }
}

extension View {
    func photoMenu(_ photo: Photo, onView: (() -> Void)? = nil) -> some View {
        modifier(PhotoMenu(photo: photo, onView: onView))
    }
}

/// Full-screen photos: swipe between them, pinch or double-tap to zoom, drag down to close.
struct PhotoViewer: View {
    let albumId: String
    @State var currentId: String

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var chrome = true
    @State private var zoomed = false
    @State private var pull: CGFloat = 0
    @State private var confirmingRemove = false
    @State private var shownCount = 0
    @State private var editingCaption: CaptionTarget?

    init(albumId: String, startId: String) {
        self.albumId = albumId
        _currentId = State(initialValue: startId)
    }

    private var photos: [Photo] { model.photos[albumId] ?? [] }
    private var current: Photo? { photos.first { $0.id == currentId } }
    private var pullProgress: CGFloat { min(1, abs(pull) / 400) }

    var body: some View {
        ZStack {
            Color.black
                .opacity(1 - pullProgress)
                .ignoresSafeArea()

            TabView(selection: $currentId) {
                ForEach(photos) { photo in
                    ZoomablePhoto(photo: photo, zoomed: photo.id == currentId ? $zoomed : .constant(false))
                        .tag(photo.id)
                }
            }
            .tabViewStyle(.page(indexDisplayMode: .never))
            .ignoresSafeArea()
            .offset(y: pull)
            .scaleEffect(1 - pullProgress * 0.25)
            .simultaneousGesture(dismissDrag)
            .onTapGesture { withAnimation(.smooth(duration: 0.25)) { chrome.toggle() } }

            if chrome {
                VStack(spacing: 0) {
                    topBar
                    Spacer()
                    bottomBar
                }
                .opacity(1 - pullProgress * 2)
                .transition(.opacity)
            }
        }
        .statusBarHidden(!chrome)
        .persistentSystemOverlays(.hidden)
        .environment(\.colorScheme, .dark)
        .task { if model.photos[albumId] == nil { await model.refreshPhotos(albumId) } }
        .onChange(of: photos.map(\.id)) { _, ids in
            if ids.isEmpty { dismiss() } else if !ids.contains(currentId) { currentId = ids[0] }
        }
        .confirmationDialog("Remove this photo from “\(model.album(albumId)?.name ?? "the album")”?", isPresented: $confirmingRemove, titleVisibility: .visible) {
            Button("Remove photo", role: .destructive) {
                if let current { Task { await model.deletePhoto(current) } }
            }
        } message: {
            Text("It comes off every frame showing this album.")
        }
        .sheet(item: $editingCaption) { target in
            CaptionEditor(target)
                .environment(\.colorScheme, systemScheme)
        }
    }

    @Environment(\.colorScheme) private var systemScheme

    private var dismissDrag: some Gesture {
        DragGesture(minimumDistance: 20)
            .onChanged { value in
                guard !zoomed, abs(value.translation.height) > abs(value.translation.width) else { return }
                pull = value.translation.height
            }
            .onEnded { value in
                guard !zoomed else { return }
                if abs(pull) > 120 || abs(value.predictedEndTranslation.height) > 400 {
                    dismiss()
                } else {
                    withAnimation(.snappy) { pull = 0 }
                }
            }
    }

    private var topBar: some View {
        HStack {
            Button { dismiss() } label: {
                Image(systemName: "xmark")
                    .font(.body.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .glass(in: Circle())
            }
            .accessibilityLabel("Close")
            Spacer()
            if let index = photos.firstIndex(where: { $0.id == currentId }) {
                Text("\(index + 1) of \(photos.count)")
                    .font(.subheadline.weight(.semibold))
                    .monospacedDigit()
                    .contentTransition(.numericText())
                    .padding(.horizontal, 14)
                    .frame(height: 36)
                    .glass(in: Capsule())
                    .animation(.snappy, value: index)
            }
            Spacer()
            Color.clear.frame(width: 44, height: 44)
        }
        .foregroundStyle(.white)
        .padding(.horizontal, 16)
    }

    private var bottomBar: some View {
        VStack(spacing: 10) {
            filmstrip
            if let current {
                VStack(spacing: 12) {
                    VStack(spacing: 4) {
                        if let caption = current.caption {
                            Text(caption)
                                .font(.body.weight(.medium))
                                .multilineTextAlignment(.center)
                                .lineLimit(4)
                        }
                        if let location = current.location {
                            HStack(spacing: 5) {
                                LocationPin.filled().frame(width: 8, height: 13).accessibilityHidden(true)
                                Text(location)
                            }
                            .font(.footnote.weight(.semibold))
                            .accessibilityElement(children: .combine)
                            .accessibilityLabel("Taken in \(location)")
                        }
                        Text(details(current))
                            .font(.footnote)
                            .foregroundStyle(.white.opacity(0.7))
                    }
                    .frame(maxWidth: .infinity)
                    .animation(.smooth, value: current)
                    HStack(spacing: 10) {
                        ScrollView(.horizontal) {
                            HStack(spacing: 8) {
                                Button {
                                    editingCaption = CaptionTarget(photoId: current.id, albumId: albumId)
                                } label: {
                                    Label("Caption", systemImage: "captions.bubble")
                                        .font(.subheadline.weight(.semibold))
                                        .padding(.horizontal, 14)
                                        .frame(minHeight: 44)
                                        .background(.white.opacity(0.14), in: Capsule())
                                }
                                .accessibilityLabel(current.hasCaption ? "Edit caption" : "Add caption")
                                ForEach(model.framesToShow(albumId: albumId)) { frame in
                                    Button {
                                        shownCount += 1
                                        Task { await model.show(current.id, albumId: albumId, on: frame.id) }
                                    } label: {
                                        Label("Show on \(frame.name)", systemImage: "photo.on.rectangle")
                                            .font(.subheadline.weight(.semibold))
                                            .padding(.horizontal, 14)
                                            .frame(minHeight: 44)
                                            .background(.white.opacity(0.14), in: Capsule())
                                    }
                                    .disabled(!frame.online)
                                }
                            }
                        }
                        .scrollIndicators(.hidden)
                        ShareLink(item: model.sharable(current.id), preview: model.sharePreview(current.id)) {
                            Image(systemName: "square.and.arrow.up").frame(width: 44, height: 44)
                        }
                        .accessibilityLabel("Share")
                        if model.album(albumId)?.kind == .upload {
                            Button { confirmingRemove = true } label: {
                                Image(systemName: "trash").frame(width: 44, height: 44)
                            }
                            .accessibilityLabel("Remove from album")
                        }
                    }
                }
                .padding(14)
                .glass(in: RoundedRectangle(cornerRadius: 26, style: .continuous))
                .sensoryFeedback(.success, trigger: shownCount)
            }
        }
        .foregroundStyle(.white)
        .padding(.horizontal, 12)
        .padding(.bottom, 8)
    }

    /// "May 3, 2026 · Beach week", or just the album.
    private func details(_ photo: Photo) -> String {
        let album = model.album(albumId)?.name ?? ""
        guard let taken = photo.takenAt else { return album }
        return [taken.formatted(date: .long, time: .omitted), album].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    private var filmstrip: some View {
        ScrollViewReader { proxy in
            ScrollView(.horizontal) {
                LazyHStack(spacing: 3) {
                    ForEach(photos) { photo in
                        Button {
                            withAnimation(.snappy) { currentId = photo.id }
                        } label: {
                            RemoteImage(photoId: photo.id)
                                .frame(width: photo.id == currentId ? 44 : 30, height: 44)
                                .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
                                .overlay {
                                    if photo.id == currentId {
                                        RoundedRectangle(cornerRadius: 4, style: .continuous).strokeBorder(.white, lineWidth: 2)
                                    }
                                }
                        }
                        .id(photo.id)
                        .accessibilityLabel("Photo")
                    }
                }
                .padding(.horizontal, 12)
            }
            .scrollIndicators(.hidden)
            .frame(height: 48)
            .onChange(of: currentId, initial: true) { _, id in
                withAnimation(.snappy) { proxy.scrollTo(id, anchor: .center) }
            }
        }
    }
}

/// One photo that can be pinched, double-tapped and panned.
private struct ZoomablePhoto: View {
    let photo: Photo
    @Binding var zoomed: Bool

    @State private var scale: CGFloat = 1
    @State private var lastScale: CGFloat = 1
    @State private var offset: CGSize = .zero
    @State private var lastOffset: CGSize = .zero

    var body: some View {
        RemoteImage(photoId: photo.id, size: .large, placeholder: .black, contentMode: .fit)
            .aspectRatio(photo.width > 0 && photo.height > 0 ? CGFloat(photo.width) / CGFloat(photo.height) : nil, contentMode: .fit)
            .scaleEffect(scale)
            .offset(offset)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .contentShape(Rectangle())
            .gesture(
                MagnifyGesture()
                    .onChanged { value in scale = min(5, max(1, lastScale * value.magnification)) }
                    .onEnded { _ in settle() }
            )
            .simultaneousGesture(
                DragGesture()
                    .onChanged { value in
                        guard scale > 1 else { return }
                        offset = CGSize(width: lastOffset.width + value.translation.width, height: lastOffset.height + value.translation.height)
                    }
                    .onEnded { _ in lastOffset = offset },
                including: scale > 1 ? .all : .subviews
            )
            .onTapGesture(count: 2) {
                withAnimation(.snappy) {
                    if scale > 1 { reset() } else { scale = 2.5; lastScale = 2.5; zoomed = true }
                }
            }
            .accessibilityLabel(photo.takenAt.map { "Photo taken \($0.formatted(date: .long, time: .omitted))" } ?? "Photo")
            .accessibilityAddTraits(.isImage)
    }

    private func settle() {
        withAnimation(.snappy) {
            if scale <= 1.02 { reset() } else { lastScale = scale; zoomed = true }
        }
    }

    private func reset() {
        scale = 1
        lastScale = 1
        offset = .zero
        lastOffset = .zero
        zoomed = false
    }
}
