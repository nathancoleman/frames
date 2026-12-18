import SwiftUI
import UIKit

/// The app's few colors. Photos bring the color; the chrome stays quiet.
enum Theme {
    static let paper = dynamic(light: 0xF6F3EE, dark: 0x12110F)
    static let card = dynamic(light: 0xFFFFFF, dark: 0x1E1C19)
    static let ink = dynamic(light: 0x1C1A17, dark: 0xF2EEE8)
    static let secondary = dynamic(light: 0x6B655C, dark: 0xA69F94)
    /// Terracotta. Slightly lighter in dark mode so it keeps 4.5:1 on the dark card.
    static let accent = dynamic(light: 0xC2502E, dark: 0xE47A57)
    static let hairline = dynamic(light: 0xE7E2DA, dark: 0x2C2925)
    static let fill = dynamic(light: 0xEDE8E0, dark: 0x2A2723)
    static let bezel = Color(red: 0.04, green: 0.04, blue: 0.04)
    static let online = Color(red: 0.20, green: 0.70, blue: 0.38)
    static let offline = Color(red: 0.90, green: 0.33, blue: 0.29)

    static func uiColor(_ hex: UInt32) -> UIColor {
        UIColor(red: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255,
                blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
    }

    private static func dynamic(light: UInt32, dark: UInt32) -> Color {
        Color(uiColor: UIColor { $0.userInterfaceStyle == .dark ? uiColor(dark) : uiColor(light) })
    }

    // MARK: Heading type

    /// The heading typeface. Every heading in the app and the share extension goes through
    /// `heading(_:)`, `heading(size:)` or `headingUIFont(_:)`, so changing the face is this one
    /// line: a bundled font's family, in the targets and listed under UIAppFonts. Nunito
    /// (Shared/Fonts, SIL OFL) matches the frame's splash and the rounded look of the Ion app's
    /// header. nil would use New York, the system serif.
    static let headingFamily: String? = "Nunito"

    /// A heading font that follows Dynamic Type.
    static func heading(_ style: Font.TextStyle, weight: Font.Weight = .semibold) -> Font {
        if let headingFamily {
            return .custom(headingFamily, size: UIFont.preferredFont(forTextStyle: style.uiStyle).pointSize, relativeTo: style).weight(weight)
        }
        return .system(style, design: .serif, weight: weight)
    }

    /// A heading font at a fixed size, for display type such as the sign-in title.
    static func heading(size: CGFloat, weight: Font.Weight = .semibold) -> Font {
        if let headingFamily { return .custom(headingFamily, fixedSize: size).weight(weight) }
        return .system(size: size, weight: weight, design: .serif)
    }

    /// The heading font for UIKit (navigation bar titles).
    static func headingUIFont(_ style: UIFont.TextStyle, weight: UIFont.Weight = .semibold) -> UIFont {
        let base = UIFont.preferredFont(forTextStyle: style)
        if let headingFamily {
            let descriptor = UIFontDescriptor(fontAttributes: [.family: headingFamily, .traits: [UIFontDescriptor.TraitKey.weight: weight]])
            return UIFont(descriptor: descriptor, size: base.pointSize)
        }
        let descriptor = base.fontDescriptor.withDesign(.serif)?
            .addingAttributes([.traits: [UIFontDescriptor.TraitKey.weight: weight]]) ?? base.fontDescriptor
        return UIFont(descriptor: descriptor, size: base.pointSize)
    }

    /// Heading type for large and inline titles in navigation bars.
    @MainActor
    static func applyNavigationBarFonts() {
        let appearance = UINavigationBar.appearance()
        appearance.largeTitleTextAttributes = [.font: headingUIFont(.largeTitle)]
        appearance.titleTextAttributes = [.font: headingUIFont(.headline)]
    }
}

extension View {
    /// The paper background behind a whole screen.
    func paperBackground() -> some View {
        background(Theme.paper.ignoresSafeArea())
    }

    /// A white (or dark) rounded card.
    func card(padding: CGFloat = 16, radius: CGFloat = 20) -> some View {
        self.padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.card, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
    }

    /// Liquid glass where the SDK and OS have it, frosted material otherwise.
    @ViewBuilder
    func glass<S: Shape>(in shape: S) -> some View {
        if #available(iOS 26.0, *) {
            self.glassEffect(.regular.interactive(), in: shape)
        } else {
            self.background(.ultraThinMaterial, in: shape)
        }
    }

    /// A soft moving highlight for placeholders while content loads.
    func shimmering(_ active: Bool = true) -> some View {
        modifier(Shimmer(active: active))
    }
}

/// The section heading style: small, uppercase, quiet.
struct SectionHeading: View {
    let text: String
    var detail: String? = nil
    init(_ text: String, detail: String? = nil) {
        self.text = text
        self.detail = detail
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline) {
            Text(text)
                .font(Theme.heading(.title3))
                .foregroundStyle(Theme.ink)
                .accessibilityAddTraits(.isHeader)
            Spacer()
            if let detail {
                Text(detail).font(.footnote).foregroundStyle(Theme.secondary)
            }
        }
        .padding(.horizontal, 2)
    }
}

private struct Shimmer: ViewModifier {
    let active: Bool
    @State private var phase: CGFloat = -1
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func body(content: Content) -> some View {
        content
            .overlay {
                if active && !reduceMotion {
                    GeometryReader { geo in
                        LinearGradient(colors: [.clear, .white.opacity(0.35), .clear], startPoint: .leading, endPoint: .trailing)
                            .frame(width: geo.size.width * 0.6)
                            .offset(x: phase * geo.size.width * 1.6)
                            .blendMode(.plusLighter)
                    }
                    .mask(content)
                    .allowsHitTesting(false)
                    .onAppear {
                        withAnimation(.linear(duration: 1.4).repeatForever(autoreverses: false)) { phase = 1 }
                    }
                }
            }
    }
}

private extension Font.TextStyle {
    var uiStyle: UIFont.TextStyle {
        switch self {
        case .largeTitle: .largeTitle
        case .title: .title1
        case .title2: .title2
        case .title3: .title3
        case .headline: .headline
        case .subheadline: .subheadline
        case .callout: .callout
        case .footnote: .footnote
        case .caption: .caption1
        case .caption2: .caption2
        default: .body
        }
    }
}
