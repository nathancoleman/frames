// Generates the Leanback launcher banner: 320x180, "Frames" in white on near-black.
// Usage: swift tools/banner.swift res/drawable-xhdpi/banner.png
import AppKit

let out = CommandLine.arguments.count > 1 ? CommandLine.arguments[1] : "banner.png"
let w = 320, h = 180
guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: w, pixelsHigh: h, bitsPerSample: 8,
                                 samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                 colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0) else { exit(1) }
NSGraphicsContext.saveGraphicsState()
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
NSColor(calibratedRed: 0.043, green: 0.043, blue: 0.047, alpha: 1).setFill()
NSRect(x: 0, y: 0, width: w, height: h).fill()
let text = "Frames" as NSString
let attrs: [NSAttributedString.Key: Any] = [
    .font: NSFont.systemFont(ofSize: 56, weight: .semibold),
    .foregroundColor: NSColor.white,
]
let size = text.size(withAttributes: attrs)
text.draw(at: NSPoint(x: (CGFloat(w) - size.width) / 2, y: (CGFloat(h) - size.height) / 2), withAttributes: attrs)
NSGraphicsContext.restoreGraphicsState()
guard let png = rep.representation(using: .png, properties: [:]) else { exit(1) }
try! png.write(to: URL(fileURLWithPath: out))
