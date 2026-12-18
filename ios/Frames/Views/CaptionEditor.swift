import SwiftUI

/// Which photo's caption to edit.
struct CaptionTarget: Identifiable, Hashable {
    var photoId: String
    var albumId: String
    var id: String { photoId }
}

/// Edits a photo's caption, location and where they sit, over a live preview drawn the way the
/// frame draws it. Tap one of the six spots or drag the caption; it snaps to the nearest spot.
struct CaptionEditor: View {
    let photoId: String
    let albumId: String

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var caption = ""
    @State private var location = ""
    @State private var position = CaptionPosition.default
    @State private var fit = PhotoFit.auto
    @State private var drag: CGSize = .zero
    @State private var loaded = false
    @FocusState private var focus: Field?

    private enum Field { case caption, location }

    init(photoId: String, albumId: String) {
        self.photoId = photoId
        self.albumId = albumId
    }

    init(_ target: CaptionTarget) {
        self.init(photoId: target.photoId, albumId: target.albumId)
    }

    private var photo: Photo? { model.photo(photoId, in: albumId) }

    /// The first frame showing this album sets the preview's shape; 16:10 otherwise.
    private var previewFrame: Frame? { model.frames(showing: albumId).first }
    private var aspect: CGFloat { previewFrame?.aspectRatio ?? 16 / 10 }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    preview
                    VStack(alignment: .leading, spacing: 6) {
                        Text(previewNote).font(.footnote).foregroundStyle(Theme.secondary)
                        if let off = captionsOffNote {
                            Text(off).font(.footnote).foregroundStyle(Theme.secondary)
                        }
                    }
                    .padding(.horizontal, 2)
                    fields
                }
                .padding(16)
            }
            .scrollDismissesKeyboard(.interactively)
            .paperBackground()
            .navigationTitle("Photo")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") { save() }
                        .fontWeight(.semibold)
                        .disabled(photo == nil)
                }
            }
            .sensoryFeedback(.selection, trigger: position)
            .task {
                if photo == nil { await model.refreshPhotos(albumId) }
                load()
            }
        }
        .tint(Theme.accent)
    }

    // MARK: Preview

    private var preview: some View {
        Color.clear
            .aspectRatio(aspect, contentMode: .fit)
            .overlay {
                // Show it the way the frame will: covering the screen, or whole over a blurred copy.
                if shownFit == .whole {
                    ZStack {
                        RemoteImage(photoId: photoId, size: .large, placeholder: Color(white: 0.1))
                            .blur(radius: 18).brightness(-0.25).clipped()
                        RemoteImage(photoId: photoId, size: .large, placeholder: .clear, contentMode: .fit)
                    }
                } else {
                    RemoteImage(photoId: photoId, size: .large, placeholder: Color(white: 0.1))
                }
            }
            .overlay {
                GeometryReader { geo in
                    let metrics = CaptionMetrics(size: geo.size)
                    let shownCaption = Caption.clean(caption)
                    let shownLocation = Caption.clean(location)
                    let empty = shownCaption == nil && shownLocation == nil
                    ZStack {
                        if !empty {
                            CaptionScrim(top: position.isTop, metrics: metrics)
                                .transition(.opacity)
                        }
                        ForEach(CaptionPosition.allCases, id: \.self) { spot in
                            target(spot, in: geo.size, metrics: metrics)
                        }
                        CaptionBlock(caption: empty ? "Add a caption" : shownCaption, location: shownLocation,
                                     position: position, metrics: metrics)
                            .opacity(empty ? 0.6 : 1)
                            .padding(.horizontal, metrics.marginX)
                            .padding(.vertical, metrics.marginY)
                            .contentShape(Rectangle())
                            .offset(drag)
                            .scaleEffect(drag == .zero ? 1 : 1.03)
                            .gesture(dragGesture(in: geo.size))
                            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: position.alignment)
                            .accessibilityElement(children: .combine)
                            .accessibilityLabel(empty ? "No caption" : [shownCaption, shownLocation].compactMap { $0 }.joined(separator: ", "))
                            .accessibilityValue(position.label)
                            .accessibilityHint("Swipe up or down to move it.")
                            .accessibilityAdjustableAction { direction in
                                let all = CaptionPosition.allCases
                                let i = all.firstIndex(of: position) ?? 0
                                switch direction {
                                case .increment: position = all[(i + 1) % all.count]
                                case .decrement: position = all[(i - 1 + all.count) % all.count]
                                @unknown default: break
                                }
                            }
                    }
                    .animation(reduceMotion ? nil : .spring(response: 0.35, dampingFraction: 0.75), value: position)
                }
            }
            .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
            .padding(10)
            .background(Theme.bezel, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .shadow(color: .black.opacity(0.25), radius: 14, y: 8)
            .frame(maxWidth: .infinity)
    }

    /// A tappable spot where the caption can sit.
    private func target(_ spot: CaptionPosition, in size: CGSize, metrics: CaptionMetrics) -> some View {
        let selected = spot == position
        return Button {
            position = spot
        } label: {
            Circle()
                .strokeBorder(.white.opacity(selected ? 1 : 0.85), lineWidth: 1.5)
                .background(Circle().fill(selected ? Theme.accent : .black.opacity(0.25)))
                .frame(width: 18, height: 18)
                .shadow(color: .black.opacity(0.3), radius: 2)
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .position(Self.spotPoint(spot, in: size, metrics: metrics))
        .opacity(drag == .zero && !selected ? 0.9 : 1)
        .accessibilityLabel("Put the caption \(spot.label.lowercased())")
        .accessibilityAddTraits(selected ? .isSelected : [])
    }

    private func dragGesture(in size: CGSize) -> some Gesture {
        DragGesture(minimumDistance: 4)
            .onChanged { value in drag = value.translation }
            .onEnded { value in
                let start = Self.zoneCenter(position, in: size)
                let end = CGPoint(x: start.x + value.translation.width, y: start.y + value.translation.height)
                let next = Self.nearest(to: end, in: size)
                withAnimation(reduceMotion ? nil : .spring(response: 0.38, dampingFraction: 0.72)) {
                    position = next
                    drag = .zero
                }
            }
    }

    /// Where a spot's marker sits: just inside the frame's caption margins.
    static func spotPoint(_ spot: CaptionPosition, in size: CGSize, metrics: CaptionMetrics) -> CGPoint {
        let inset: CGFloat = 16
        let xs = [metrics.marginX + inset, size.width / 2, size.width - metrics.marginX - inset]
        let y = spot.isTop ? metrics.marginY + inset : size.height - metrics.marginY - inset
        return CGPoint(x: xs[spot.column], y: y)
    }

    /// The middle of the screen third a position owns, for snapping a drag.
    static func zoneCenter(_ spot: CaptionPosition, in size: CGSize) -> CGPoint {
        CGPoint(x: size.width * (CGFloat(spot.column) * 2 + 1) / 6, y: size.height * (spot.isTop ? 0.25 : 0.75))
    }

    /// The position whose third and half of the screen holds `point`.
    static func nearest(to point: CGPoint, in size: CGSize) -> CaptionPosition {
        let column = min(2, max(0, Int(point.x / max(size.width / 3, 1))))
        return CaptionPosition(top: point.y < size.height / 2, column: column)
    }

    private var previewNote: String {
        if let frame = previewFrame { return "As it looks on \(frame.name). Drag the caption or tap a spot to move it." }
        return "Drag the caption or tap a spot to move it."
    }

    private var captionsOffNote: String? {
        let frames = model.frames(showing: albumId)
        guard !frames.isEmpty else { return nil }
        let off = frames.filter { !$0.showCaptions && !$0.showLocation }
        if off.count == frames.count {
            return "Captions are off on \(Format.list(off.map(\.name))). Turn them on in the frame's Display settings."
        }
        return nil
    }

    // MARK: Fields

    /// The fit the preview shows: auto worked out for this photo on the preview frame.
    private var shownFit: PhotoFit {
        guard let photo, photo.height > 0 else { return fit == .whole ? .whole : .cover }
        return fit.resolved(photoAspect: CGFloat(photo.width) / CGFloat(photo.height), screenAspect: aspect)
    }

    private var fitPicker: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("On the frame").font(.subheadline.weight(.semibold)).foregroundStyle(Theme.ink)
            ChoiceControl(options: PhotoFit.allCases, selection: $fit.animation(.smooth), label: \.label)
                .padding(4)
                .background(Theme.fill, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            Text(fit == .auto ? "Covers the screen when the photo's shape is close to the frame's, otherwise shows the whole photo."
                 : fit == .cover ? "Fills the screen, trimming the edges that don't fit."
                 : "Shows all of the photo, with a soft blurred copy behind it.")
                .font(.footnote)
                .foregroundStyle(Theme.secondary)
        }
    }

    private var fields: some View {
        VStack(alignment: .leading, spacing: 16) {
            fitPicker
            VStack(alignment: .leading, spacing: 6) {
                TextField("Add a caption", text: $caption, axis: .vertical)
                    .lineLimit(2...5)
                    .focused($focus, equals: .caption)
                    .submitLabel(.done)
                    .onChange(of: caption) { _, text in
                        // The frame draws one paragraph; a return key ends editing.
                        if text.contains("\n") {
                            caption = text.replacingOccurrences(of: "\n", with: " ")
                            focus = nil
                        } else if text.count > Caption.maxLength {
                            caption = String(text.prefix(Caption.maxLength))
                        }
                    }
                    .card(padding: 14, radius: 14)
                HStack {
                    Spacer()
                    Text("\(caption.count)/\(Caption.maxLength)")
                        .font(.caption.monospacedDigit())
                        .foregroundStyle(caption.count >= Caption.maxLength ? Theme.accent : Theme.secondary)
                        .contentTransition(.numericText())
                        .accessibilityLabel("\(Caption.maxLength - caption.count) characters left")
                }
            }

            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 10) {
                    LocationPin.filled()
                        .frame(width: 11, height: 18)
                        .foregroundStyle(Theme.secondary)
                        .accessibilityHidden(true)
                    TextField("Add a place", text: $location)
                        .focused($focus, equals: .location)
                        .textInputAutocapitalization(.words)
                        .submitLabel(.done)
                        .onChange(of: location) { _, text in
                            if text.count > Caption.maxLength { location = String(text.prefix(Caption.maxLength)) }
                        }
                    if !location.isEmpty {
                        Button {
                            location = ""
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .foregroundStyle(Theme.secondary)
                                .frame(width: 32, height: 32)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("Clear place")
                        .transition(.opacity.combined(with: .scale))
                    }
                }
                .animation(.snappy, value: location.isEmpty)
                .card(padding: 14, radius: 14)
                Text("Worked out on your iPhone from where the photo was taken. Only the place name is sent.")
                    .font(.footnote)
                    .foregroundStyle(Theme.secondary)
                    .padding(.horizontal, 2)
            }
        }
    }

    // MARK: Actions

    private func load() {
        guard !loaded, let photo else { return }
        loaded = true
        caption = photo.caption ?? ""
        location = photo.location ?? ""
        position = photo.captionPosition
        fit = photo.fit
    }

    private func save() {
        let (photoId, albumId, caption, location, position, fit) = (photoId, albumId, caption, location, position, fit)
        Task { await model.updateCaption(photoId, in: albumId, caption: caption, location: location, position: position, fit: fit) }
        dismiss()
    }
}

#if DEBUG
#Preview("Caption editor") {
    let model = AppModel.sample()
    return Color.clear
        .sheet(isPresented: .constant(true)) {
            CaptionEditor(photoId: "beach-1", albumId: "beach")
                .environment(model)
                .environment(\.images, model.images)
        }
        .task { await model.didSignIn(); await model.refreshPhotos("beach") }
}
#endif
