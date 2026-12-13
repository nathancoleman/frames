import SwiftUI

/// Sizes for drawing a caption the way the frame does (agent/internal/render/caption.go), scaled
/// to a preview of `size` points instead of the screen's pixels.
struct CaptionMetrics {
    let size: CGSize
    /// The frame's sizes are for an 800 px short edge.
    var scale: CGFloat { min(size.width, size.height) / 800 }
    var captionSize: CGFloat { 34 * scale }
    var locationSize: CGFloat { 22 * scale }
    /// The frame adds 12% of the caption size between lines.
    var lineSpacing: CGFloat { captionSize * 0.12 }
    var maxWidth: CGFloat { size.width * 0.6 }
    var marginX: CGFloat { (size.width * 0.04).rounded() }
    var marginY: CGFloat { (size.height * 0.04).rounded() }
    var gap: CGFloat { (8 * scale).rounded() }
    var pinWidth: CGFloat { (locationSize * 0.62).rounded() }
    var pinGap: CGFloat { (6 * scale).rounded() }
    var scrimHeight: CGFloat { (size.height * 0.30).rounded() }

    static let maxLines = 3
}

extension CaptionPosition {
    var alignment: Alignment {
        switch self {
        case .topLeft: .topLeading
        case .topCenter: .top
        case .topRight: .topTrailing
        case .bottomLeft: .bottomLeading
        case .bottomCenter: .bottom
        case .bottomRight: .bottomTrailing
        }
    }

    var textAlignment: TextAlignment {
        switch column {
        case 0: .leading
        case 1: .center
        default: .trailing
        }
    }

    var horizontal: HorizontalAlignment {
        switch column {
        case 0: .leading
        case 1: .center
        default: .trailing
        }
    }
}

/// The darkening behind a caption: full width, 30% of the height on the caption's side, from
/// clear at the inner edge to 55% black at the screen edge along a smoothstep curve.
struct CaptionScrim: View {
    let top: Bool
    let metrics: CaptionMetrics

    var body: some View {
        LinearGradient(stops: Self.stops, startPoint: top ? .bottom : .top, endPoint: top ? .top : .bottom)
            .frame(height: metrics.scrimHeight)
            .frame(maxHeight: .infinity, alignment: top ? .top : .bottom)
            .allowsHitTesting(false)
            .accessibilityHidden(true)
    }

    private static let stops: [Gradient.Stop] = (0...8).map { i in
        let t = Double(i) / 8
        return .init(color: .black.opacity(0.55 * t * t * (3 - 2 * t)), location: t)
    }
}

/// The caption lines and the pinned location, in white, as one block.
struct CaptionBlock: View {
    let caption: String?
    let location: String?
    let position: CaptionPosition
    let metrics: CaptionMetrics

    var body: some View {
        VStack(alignment: position.horizontal, spacing: metrics.gap) {
            if let caption {
                Text(caption)
                    .font(.custom("GoMedium", fixedSize: metrics.captionSize))
                    .lineSpacing(metrics.lineSpacing)
                    .lineLimit(CaptionMetrics.maxLines)
                    .truncationMode(.tail)
                    .multilineTextAlignment(position.textAlignment)
            }
            if let location {
                HStack(spacing: metrics.pinGap) {
                    LocationPin.filled()
                        .frame(width: metrics.pinWidth, height: metrics.locationSize * 1.2)
                    Text(location)
                        .font(.custom("GoRegular", fixedSize: metrics.locationSize))
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }
        }
        .foregroundStyle(.white)
        .frame(maxWidth: metrics.maxWidth, alignment: Alignment(horizontal: position.horizontal, vertical: .center))
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// The frame's map pin: a teardrop with a round hole, drawn to fit its box.
struct LocationPin: Shape {
    func path(in rect: CGRect) -> Path {
        let r = rect.width / 2
        let height = r * 2.6
        let cx = rect.midX
        let top = rect.minY + (rect.height - height) / 2
        let cy = top + r
        let tip = top + height
        let k: CGFloat = 0.5523
        var p = Path()
        p.move(to: CGPoint(x: cx, y: tip))
        p.addCurve(to: CGPoint(x: cx - r, y: cy), control1: CGPoint(x: cx - 0.55 * r, y: tip - 0.55 * r), control2: CGPoint(x: cx - r, y: cy + 0.75 * r))
        p.addCurve(to: CGPoint(x: cx, y: cy - r), control1: CGPoint(x: cx - r, y: cy - k * r), control2: CGPoint(x: cx - k * r, y: cy - r))
        p.addCurve(to: CGPoint(x: cx + r, y: cy), control1: CGPoint(x: cx + k * r, y: cy - r), control2: CGPoint(x: cx + r, y: cy - k * r))
        p.addCurve(to: CGPoint(x: cx, y: tip), control1: CGPoint(x: cx + r, y: cy + 0.75 * r), control2: CGPoint(x: cx + 0.55 * r, y: tip - 0.55 * r))
        p.closeSubpath()
        let hr = r * 0.42
        p.addEllipse(in: CGRect(x: cx - hr, y: cy - hr, width: hr * 2, height: hr * 2))
        return p
    }
}

extension LocationPin {
    /// The pin filled with its hole cut out (even-odd).
    static func filled() -> some View {
        LocationPin().fill(style: FillStyle(eoFill: true))
    }
}

/// A caption over a photo, laid out as the frame lays it out. Draws nothing when there's no text.
struct FrameCaptionOverlay: View {
    let caption: String?
    let location: String?
    let position: CaptionPosition

    var body: some View {
        let caption = Caption.clean(caption)
        let location = Caption.clean(location)
        GeometryReader { geo in
            let metrics = CaptionMetrics(size: geo.size)
            if caption != nil || location != nil {
                ZStack {
                    CaptionScrim(top: position.isTop, metrics: metrics)
                    CaptionBlock(caption: caption, location: location, position: position, metrics: metrics)
                        .padding(.horizontal, metrics.marginX)
                        .padding(.vertical, metrics.marginY)
                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: position.alignment)
                }
            }
        }
        .allowsHitTesting(false)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel([caption, location].compactMap { $0 }.joined(separator: ", "))
        .accessibilityHidden(caption == nil && location == nil)
    }
}

extension AppModel {
    /// What a frame draws over its current photo, given its caption settings. Nil when it draws
    /// nothing or the photo isn't loaded.
    func captionShown(on frame: Frame) -> (caption: String?, location: String?, position: CaptionPosition)? {
        guard let current = frame.current, frame.visiblePhotoId != nil else { return nil }
        let photo = current.albumId.flatMap { photo(current.photoId, in: $0) }
            ?? photos.values.lazy.compactMap { $0.first { $0.id == current.photoId } }.first
        guard let photo else { return nil }
        let caption = frame.showCaptions ? photo.caption : nil
        let location = frame.showLocation ? photo.location : nil
        guard caption != nil || location != nil else { return nil }
        return (caption, location, photo.captionPosition)
    }
}
