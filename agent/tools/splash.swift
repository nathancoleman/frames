// Draws the boot splash in the style of the app icon: the framed photo of a sun over hills on
// paper, with "Made with love by Nathan" under it in Nunito (tools/fonts, SIL OFL), Light with
// the name in Heavy, like the Ion app's header.
//
//   swift tools/splash.swift <out-dir> [width height]   (default 1280 800, the landscape screen)
//
// Writes, for a panel mounted as the screen turned 90° clockwise (the PF1007L):
//   splash.png       width×height, for bootanimation.zip
//   bootlogo.bmp     height×width 24-bit BMP, U-Boot's logo (bootloader partition)
//   initlogo.rle     height×width raw BGRA, /system/media/initlogo.rle

import AppKit
import CoreText

let args = CommandLine.arguments
guard args.count >= 2 else { print("usage: splash.swift <out-dir> [width height]"); exit(2) }
let out = URL(fileURLWithPath: args[1], isDirectory: true)
let W = args.count >= 4 ? Int(args[2])! : 1280
let H = args.count >= 4 ? Int(args[3])! : 800

func c(_ h: UInt32, _ a: CGFloat = 1) -> CGColor { CGColor(srgbRed: CGFloat((h>>16)&255)/255, green: CGFloat((h>>8)&255)/255, blue: CGFloat(h&255)/255, alpha: a) }
let cs = CGColorSpace(name: CGColorSpace.sRGB)!

func canvas(_ w: Int, _ h: Int) -> CGContext {
  CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: cs, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
}

// Landscape splash.
let ctx = canvas(W, H)
ctx.drawLinearGradient(CGGradient(colorsSpace: cs, colors: [c(0xEEF3F7), c(0xD9E3EC)] as CFArray, locations: [0,1])!, start: CGPoint(x: 0, y: CGFloat(H)), end: CGPoint(x: 0, y: 0), options: [])
// The credit line, in Nunito: Light, with the name in Heavy.
let fontURL = URL(fileURLWithPath: CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent("fonts/Nunito.ttf")
CTFontManagerRegisterFontsForURL(fontURL as CFURL, .process, nil)
let fontSize = CGFloat(min(W, H)) * 0.055
let wght = 0x77676874 // 'wght'
func nunito(_ weight: Int) -> CTFont {
  let base = CTFontDescriptorCreateWithAttributes([kCTFontFamilyNameAttribute: "Nunito"] as CFDictionary)
  return CTFontCreateWithFontDescriptor(CTFontDescriptorCreateCopyWithAttributes(base, [kCTFontVariationAttribute: [wght: weight]] as CFDictionary), fontSize, nil)
}
let credit = NSMutableAttributedString()
for (text, weight) in [("Made with love by ", 300), ("Nathan", 900)] {
  credit.append(NSAttributedString(string: text, attributes: [
    .init(kCTFontAttributeName as String): nunito(weight),
    .init(kCTForegroundColorAttributeName as String): c(0x17202B),
  ]))
}
let creditLine = CTLineCreateWithAttributedString(credit)
let lineW = CTLineGetTypographicBounds(creditLine, nil, nil, nil)
let textH = fontSize * 1.1, gap = CGFloat(min(W, H)) * 0.07

// The icon's motif lives in a 1024 square; scale it so the frame is ~45% of the short side, and
// lift it so the picture and the credit sit together in the middle.
let s = CGFloat(min(W, H)) * 0.45 / 580
let lift = (gap + textH) / 2
ctx.saveGState()
ctx.translateBy(x: CGFloat(W) / 2, y: CGFloat(H) / 2 + lift); ctx.scaleBy(x: s, y: s); ctx.translateBy(x: -512, y: -512)
let outer = CGRect(x: 172, y: 222, width: 680, height: 580)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -26 * s), blur: 60 * s, color: c(0x1E3247, 0.30))
ctx.addPath(CGPath(roundedRect: outer, cornerWidth: 34, cornerHeight: 34, transform: nil)); ctx.setFillColor(c(0x17202B)); ctx.fillPath()
ctx.restoreGState()
let photo = outer.insetBy(dx: 44, dy: 44)
ctx.saveGState(); ctx.addPath(CGPath(roundedRect: photo, cornerWidth: 10, cornerHeight: 10, transform: nil)); ctx.clip()
ctx.drawLinearGradient(CGGradient(colorsSpace: cs, colors: [c(0xBFD9EC), c(0xE6F0F7)] as CFArray, locations: [0,1])!, start: CGPoint(x: 0, y: photo.maxY), end: CGPoint(x: 0, y: photo.minY), options: [])
ctx.setFillColor(c(0xF2C14E)); ctx.fillEllipse(in: CGRect(x: photo.midX + 30, y: photo.midY + 20, width: 170, height: 170))
func hill(_ y0: CGFloat, _ c1: CGPoint, _ c2: CGPoint, _ y1: CGFloat, _ col: CGColor) {
  let p = CGMutablePath(); p.move(to: CGPoint(x: photo.minX, y: photo.minY))
  p.addLine(to: CGPoint(x: photo.minX, y: y0))
  p.addCurve(to: CGPoint(x: photo.maxX, y: y1), control1: c1, control2: c2)
  p.addLine(to: CGPoint(x: photo.maxX, y: photo.minY)); p.closeSubpath(); ctx.addPath(p); ctx.setFillColor(col); ctx.fillPath()
}
hill(500, CGPoint(x: photo.minX + 120, y: 600), CGPoint(x: photo.midX + 40, y: 590), 430, c(0x6FA3C7))
hill(330, CGPoint(x: photo.midX - 40, y: 400), CGPoint(x: photo.maxX - 120, y: 520), 470, c(0x2F5D7E))
ctx.restoreGState()
ctx.restoreGState()
// Under the frame: its bottom edge is 290 motif units below the centre.
let frameBottom = CGFloat(H) / 2 + lift - 290 * s
ctx.textPosition = CGPoint(x: (CGFloat(W) - CGFloat(lineW)) / 2, y: frameBottom - gap - fontSize * 0.78)
CTLineDraw(creditLine, ctx)
let land = ctx.makeImage()!
try! NSBitmapImageRep(cgImage: land).representation(using: .png, properties: [:])!.write(to: out.appendingPathComponent("splash.png"))

// Panel image: the landscape picture turned 90° clockwise, H wide and W tall.
let pc = canvas(H, W)
pc.translateBy(x: 0, y: CGFloat(W)); pc.rotate(by: -.pi / 2)
pc.draw(land, in: CGRect(x: 0, y: 0, width: W, height: H))
let pw = H, ph = W
let px = pc.data!.bindMemory(to: UInt8.self, capacity: pw * ph * 4) // RGBX, top row first

// initlogo.rle: raw BGRA, top row first.
var bgra = [UInt8](repeating: 255, count: pw * ph * 4)
for i in 0..<(pw * ph) { bgra[i*4] = px[i*4+2]; bgra[i*4+1] = px[i*4+1]; bgra[i*4+2] = px[i*4] }
try! Data(bgra).write(to: out.appendingPathComponent("initlogo.rle"))

// bootlogo.bmp: 24-bit, bottom row first, rows padded to 4 bytes.
let row = (pw * 3 + 3) & ~3
var bmp = Data()
func le32(_ v: Int) { var x = UInt32(v).littleEndian; bmp.append(Data(bytes: &x, count: 4)) }
func le16(_ v: Int) { var x = UInt16(v).littleEndian; bmp.append(Data(bytes: &x, count: 2)) }
bmp.append(contentsOf: [0x42, 0x4D]); le32(54 + row * ph); le32(0); le32(54)
le32(40); le32(pw); le32(ph); le16(1); le16(24); le32(0); le32(row * ph); le32(2835); le32(2835); le32(0); le32(0)
var line = [UInt8](repeating: 0, count: row)
for y in stride(from: ph - 1, through: 0, by: -1) {
  for x in 0..<pw { let i = (y * pw + x) * 4; line[x*3] = px[i+2]; line[x*3+1] = px[i+1]; line[x*3+2] = px[i] }
  bmp.append(contentsOf: line)
}
try! bmp.write(to: out.appendingPathComponent("bootlogo.bmp"))
print("wrote splash.png (\(W)x\(H)), bootlogo.bmp and initlogo.rle (\(pw)x\(ph)) to \(out.path)")
