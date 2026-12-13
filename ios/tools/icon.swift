// Draws the 1024px app icon: a framed photo of a sun over hills, in cool blues.
// Usage: swift tools/icon.swift Frames/Assets.xcassets/AppIcon.appiconset/AppIcon.png

import AppKit
let S: CGFloat = 1024
func c(_ h: UInt32, _ a: CGFloat = 1) -> CGColor { CGColor(srgbRed: CGFloat((h>>16)&255)/255, green: CGFloat((h>>8)&255)/255, blue: CGFloat(h&255)/255, alpha: a) }
let cs = CGColorSpace(name: CGColorSpace.sRGB)!
let ctx = CGContext(data: nil, width: Int(S), height: Int(S), bitsPerComponent: 8, bytesPerRow: 0, space: cs, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
// paper background
ctx.drawLinearGradient(CGGradient(colorsSpace: cs, colors: [c(0xEEF3F7), c(0xD9E3EC)] as CFArray, locations: [0,1])!, start: CGPoint(x: 0, y: S), end: CGPoint(x: 0, y: 0), options: [])
// frame: soft shadow, then ink border
let outer = CGRect(x: 172, y: 222, width: 680, height: 580)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -26), blur: 60, color: c(0x1E3247, 0.30))
ctx.addPath(CGPath(roundedRect: outer, cornerWidth: 34, cornerHeight: 34, transform: nil)); ctx.setFillColor(c(0x17202B)); ctx.fillPath()
ctx.restoreGState()
// photo
let photo = outer.insetBy(dx: 44, dy: 44)
let pp = CGPath(roundedRect: photo, cornerWidth: 10, cornerHeight: 10, transform: nil)
ctx.saveGState(); ctx.addPath(pp); ctx.clip()
ctx.drawLinearGradient(CGGradient(colorsSpace: cs, colors: [c(0xBFD9EC), c(0xE6F0F7)] as CFArray, locations: [0,1])!, start: CGPoint(x: 0, y: photo.maxY), end: CGPoint(x: 0, y: photo.minY), options: [])
// sun
ctx.setFillColor(c(0xF2C14E)); ctx.fillEllipse(in: CGRect(x: photo.midX + 30, y: photo.midY + 20, width: 170, height: 170))
// hills
func hill(_ y0: CGFloat, _ c1: CGPoint, _ c2: CGPoint, _ y1: CGFloat, _ col: CGColor) {
  let p = CGMutablePath(); p.move(to: CGPoint(x: photo.minX, y: photo.minY))
  p.addLine(to: CGPoint(x: photo.minX, y: y0))
  p.addCurve(to: CGPoint(x: photo.maxX, y: y1), control1: c1, control2: c2)
  p.addLine(to: CGPoint(x: photo.maxX, y: photo.minY)); p.closeSubpath(); ctx.addPath(p); ctx.setFillColor(col); ctx.fillPath()
}
hill(500, CGPoint(x: photo.minX + 120, y: 600), CGPoint(x: photo.midX + 40, y: 590), 430, c(0x6FA3C7))
hill(330, CGPoint(x: photo.midX - 40, y: 400), CGPoint(x: photo.maxX - 120, y: 520), 470, c(0x2F5D7E))
ctx.restoreGState()
let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: CommandLine.arguments[1]))
