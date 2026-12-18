import SwiftUI

extension Frame.Status {
    var label: String {
        switch self {
        case .showing: return "Showing photos"
        case .asleep: return "Asleep"
        case .offline(let since):
            guard let since else { return "Offline" }
            return "Offline since \(Format.whenShort(since))"
        }
    }

    var dot: Color {
        switch self {
        case .showing: Theme.online
        case .asleep: Color(white: 0.7)
        case .offline: Theme.offline
        }
    }
}

extension Frame {
    /// Width over height of the picture as the frame stands right now.
    var aspectRatio: CGFloat {
        let screen = self.screen ?? Screen(width: 1280, height: 800)
        let long = CGFloat(max(screen.width, screen.height)), short = CGFloat(max(1, min(screen.width, screen.height)))
        return isPortrait ? short / long : long / short
    }

    /// The photo to draw, or nil when the screen is dark.
    var visiblePhotoId: String? {
        online && awake ? current?.photoId : nil
    }
}

/// A status pill: a colored dot and a word, on a dark glass capsule for use over photos.
struct StatusPill: View {
    let status: Frame.Status

    var body: some View {
        HStack(spacing: 6) {
            Circle().fill(status.dot).frame(width: 8, height: 8)
            Text(status.label)
                .font(.footnote.weight(.semibold))
                .contentTransition(.opacity)
        }
        .foregroundStyle(.white)
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .background(.black.opacity(0.35), in: Capsule())
        .animation(.smooth, value: status)
    }
}

/// The frame's current photo, blurred and darkened, as the backdrop behind its preview.
struct AmbientBackground: View {
    let photoId: String?
    var dim: Double = 0.35

    var body: some View {
        ZStack {
            Color(white: 0.12)
            if let photoId {
                RemoteImage(photoId: photoId, placeholder: Color(white: 0.12))
                    .blur(radius: 40, opaque: true)
                    .scaleEffect(1.3)
                    .transition(.opacity)
            }
            Color.black.opacity(photoId == nil ? 0.1 : dim)
        }
        .animation(.smooth(duration: 0.6), value: photoId)
        .clipped()
        .accessibilityHidden(true)
    }
}

/// A clean black bezel at the frame's real aspect ratio, showing its current photo.
struct FramedPreview: View {
    let frame: Frame
    var size: PhotoSize = .thumb
    /// Shifts the photo inside the bezel, for the swipe gesture.
    var photoOffset: CGFloat = 0
    /// What the frame draws over the photo, from `AppModel.captionShown(on:)`.
    var caption: (caption: String?, location: String?, position: CaptionPosition)? = nil

    var body: some View {
        GeometryReader { geo in
            let bezel = max(4, min(geo.size.width, geo.size.height) * 0.035)
            ZStack {
                RoundedRectangle(cornerRadius: bezel * 0.9, style: .continuous)
                    .fill(Theme.bezel)
                screen
                    .clipShape(RoundedRectangle(cornerRadius: bezel * 0.3, style: .continuous))
                    .padding(bezel)
            }
            .shadow(color: .black.opacity(0.35), radius: 18, y: 10)
            .shadow(color: .black.opacity(0.2), radius: 3, y: 1)
        }
        .aspectRatio(frame.aspectRatio, contentMode: .fit)
        .animation(.smooth, value: frame.aspectRatio)
        .accessibilityElement()
        .accessibilityLabel(accessibilityText)
    }

    @ViewBuilder
    private var screen: some View {
        ZStack {
            Color(white: 0.06)
            if let id = frame.visiblePhotoId {
                RemoteImage(photoId: id, size: size, placeholder: Color(white: 0.1))
                    .overlay {
                        if let caption {
                            FrameCaptionOverlay(caption: caption.caption, location: caption.location, position: caption.position)
                                .transition(.opacity)
                        }
                    }
                    .animation(.smooth, value: caption?.position)
                    .id(id)
                    .offset(x: photoOffset)
                    .transition(.asymmetric(insertion: .opacity, removal: .opacity))
            } else if !frame.online {
                Image(systemName: "wifi.slash").font(.title3).foregroundStyle(.white.opacity(0.35))
            } else {
                Image(systemName: "moon.zzz.fill").font(.title3).foregroundStyle(.white.opacity(0.35))
            }
        }
        .animation(.smooth(duration: 0.45), value: frame.visiblePhotoId)
    }

    private var accessibilityText: String {
        switch frame.status {
        case .showing: "\(frame.name) frame, showing a photo"
        case .asleep: "\(frame.name) frame, asleep"
        case .offline: "\(frame.name) frame, offline"
        }
    }
}

/// A 2×2 mosaic of an album's first photos.
struct AlbumCollage: View {
    let album: Album
    let photos: [Photo]?
    var radius: CGFloat = 20
    var gap: CGFloat = 2

    var body: some View {
        Color.clear
            .aspectRatio(1, contentMode: .fit)
            .overlay { mosaic }
            .clipShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
            .accessibilityHidden(true)
    }

    @ViewBuilder
    private var mosaic: some View {
        let ids = !album.previewPhotoIds.isEmpty ? album.previewPhotoIds
            : photos.map { Array($0.prefix(4).map(\.id)) } ?? album.coverPhotoId.map { [$0] } ?? []
        switch ids.count {
        case 0:
            ZStack {
                Theme.fill
                Image(systemName: album.kind == .shared ? "person.2" : "photo.on.rectangle.angled")
                    .font(.system(size: 28, weight: .light))
                    .foregroundStyle(Theme.secondary)
            }
            .shimmering(album.photoCount > 0)
        case 1, 2, 3:
            RemoteImage(photoId: ids[0])
                .animation(.smooth, value: ids)
        default:
            Grid(horizontalSpacing: gap, verticalSpacing: gap) {
                GridRow { tile(ids[0]); tile(ids[1]) }
                GridRow { tile(ids[2]); tile(ids[3]) }
            }
            .animation(.smooth, value: ids)
        }
    }

    private func tile(_ id: String) -> some View {
        Color.clear.overlay { RemoteImage(photoId: id) }.clipped()
    }
}

/// A segmented control with a sliding selection, for a handful of choices.
struct ChoiceControl<Value: Hashable>: View {
    let options: [Value]
    @Binding var selection: Value
    var label: (Value) -> String
    var glyph: ((Value) -> AnyView)? = nil

    @Namespace private var pill

    var body: some View {
        HStack(spacing: 4) {
            ForEach(options, id: \.self) { option in
                let selected = option == selection
                Button {
                    withAnimation(.snappy) { selection = option }
                } label: {
                    HStack(spacing: 6) {
                        glyph?(option)
                        Text(label(option))
                            .font(.subheadline.weight(selected ? .semibold : .medium))
                            .lineLimit(1)
                            .minimumScaleFactor(0.8)
                    }
                    .foregroundStyle(selected ? Theme.ink : Theme.secondary)
                    .frame(maxWidth: .infinity, minHeight: 44)
                    .background {
                        if selected {
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(Theme.card)
                                .shadow(color: .black.opacity(0.12), radius: 3, y: 1)
                                .matchedGeometryEffect(id: "pill", in: pill)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(selected ? .isSelected : [])
            }
        }
        .padding(3)
        .background(Theme.fill, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
        .sensoryFeedback(.selection, trigger: selection)
    }
}

/// A small outline of a frame standing one way, for the orientation choices.
struct OrientationGlyph: View {
    let orientation: Orientation

    var body: some View {
        Group {
            switch orientation {
            case .landscape: RoundedRectangle(cornerRadius: 2).strokeBorder(lineWidth: 1.6).frame(width: 18, height: 12)
            case .portrait: RoundedRectangle(cornerRadius: 2).strokeBorder(lineWidth: 1.6).frame(width: 12, height: 18)
            case .auto: Image(systemName: "rotate.right").font(.system(size: 14, weight: .semibold))
            }
        }
        .frame(width: 20, height: 20)
        .accessibilityHidden(true)
    }
}

/// An illustration with one clear action, for empty screens.
struct EmptyState: View {
    let symbol: String
    let title: String
    let message: String
    var action: String? = nil
    var perform: (() -> Void)? = nil

    var body: some View {
        VStack(spacing: 14) {
            ZStack {
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .fill(Theme.bezel)
                    .frame(width: 132, height: 92)
                    .shadow(color: .black.opacity(0.2), radius: 12, y: 6)
                RoundedRectangle(cornerRadius: 3, style: .continuous)
                    .fill(LinearGradient(colors: [Theme.accent.opacity(0.55), Theme.accent.opacity(0.25)], startPoint: .top, endPoint: .bottom))
                    .frame(width: 118, height: 78)
                Image(systemName: symbol)
                    .font(.system(size: 30, weight: .regular))
                    .foregroundStyle(.white)
            }
            .padding(.bottom, 8)
            .accessibilityHidden(true)
            Text(title)
                .font(Theme.heading(.title2))
                .foregroundStyle(Theme.ink)
            Text(message)
                .font(.body)
                .foregroundStyle(Theme.secondary)
                .multilineTextAlignment(.center)
            if let action, let perform {
                Button(action: perform) {
                    Text(action).font(.body.weight(.semibold)).padding(.horizontal, 10)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                .padding(.top, 6)
            }
        }
        .padding(32)
        .frame(maxWidth: 420)
    }
}
