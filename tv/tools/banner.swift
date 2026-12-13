// Generates the Leanback launcher banner (320x180) and launcher icon (96x96) from the iOS app icon.
// Usage: swift tools/banner.swift ../ios/Frames/Assets.xcassets/AppIcon.appiconset/AppIcon.png res
import AppKit

let args = CommandLine.arguments
let icon = NSImage(contentsOfFile: args[1])!
let res = args[2]

func png(_ w: Int, _ h: Int, _ draw: () -> Void) -> Data {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: w, pixelsHigh: h, bitsPerSample: 8,
                               samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                               colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    NSGraphicsContext.current!.imageInterpolation = .high
    draw()
    NSGraphicsContext.restoreGraphicsState()
    return rep.representation(using: .png, properties: [:])!
}

let banner = png(320, 180) {
    NSGradient(starting: NSColor(srgbRed: 0.93, green: 0.95, blue: 0.97, alpha: 1),
               ending: NSColor(srgbRed: 0.85, green: 0.89, blue: 0.93, alpha: 1))!
        .draw(in: NSRect(x: 0, y: 0, width: 320, height: 180), angle: -90)
    // The icon's frame sits in its middle ~66%, so crop to it.
    icon.draw(in: NSRect(x: 14, y: 30, width: 120, height: 120),
              from: NSRect(x: 150, y: 150, width: 724, height: 724), operation: .sourceOver, fraction: 1)
    let attrs: [NSAttributedString.Key: Any] = [
        .font: NSFont.systemFont(ofSize: 46, weight: .semibold),
        .foregroundColor: NSColor(srgbRed: 0.09, green: 0.125, blue: 0.17, alpha: 1),
    ]
    let text = "Frames" as NSString
    let size = text.size(withAttributes: attrs)
    text.draw(at: NSPoint(x: 146, y: (180 - size.height) / 2), withAttributes: attrs)
}
try! banner.write(to: URL(fileURLWithPath: "\(res)/drawable-xhdpi/banner.png"))

let launcher = png(96, 96) { icon.draw(in: NSRect(x: 0, y: 0, width: 96, height: 96)) }
try! launcher.write(to: URL(fileURLWithPath: "\(res)/mipmap-xhdpi/ic_launcher.png"))
