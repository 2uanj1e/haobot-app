import CoreGraphics
import CoreText
import Foundation
import ImageIO
import UniformTypeIdentifiers

// swift walk-sheets.swift OUTPUT_DIRECTORY screen1.png screen2.png ...
let args = Array(CommandLine.arguments.dropFirst())
guard args.count > 1 else { fatalError("Expected a destination and at least one screenshot.") }
let folder = URL(fileURLWithPath: args[0], isDirectory: true)
let files = args.dropFirst().map { URL(fileURLWithPath: $0) }
let width = 360, caption = 36
let font = CTFontCreateWithName("Menlo" as CFString, 13, nil)

for start in stride(from: 0, to: files.count, by: 8) {
    let page = files[start..<min(start + 8, files.count)].map { url in
        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
              let img = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
            fatalError("Unreadable PNG: \(url.lastPathComponent)")
        }
        return (url.deletingPathExtension().lastPathComponent, img, Int((Double(img.height * width) / Double(img.width)).rounded()))
    }
    let row = page.map { $0.2 }.max()! + caption
    let height = row * ((page.count + 3) / 4)
    guard let ctx = CGContext(data: nil, width: width * 4, height: height, bitsPerComponent: 8,
                              bytesPerRow: 0, space: CGColorSpaceCreateDeviceRGB(),
                              bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue) else { fatalError("Cannot create sheet.") }
    ctx.setFillColor(gray: 0.95, alpha: 1)
    ctx.fill(CGRect(x: 0, y: 0, width: width * 4, height: height))
    ctx.interpolationQuality = .high
    for (i, (name, img, h)) in page.enumerated() {
        let x = i % 4 * width, y = height - i / 4 * row - h
        ctx.draw(img, in: CGRect(x: x, y: y, width: width, height: h))
        let label = NSAttributedString(string: name, attributes: [NSAttributedString.Key(kCTFontAttributeName as String): font])
        ctx.textPosition = CGPoint(x: x + 6, y: y - 23)
        CTLineDraw(CTLineCreateWithAttributedString(label), ctx)
    }
    let url = folder.appendingPathComponent("sheet-\(start / 8 + 1).png")
    guard let sheet = ctx.makeImage(), let dest = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil)
    else { fatalError("Cannot create sheet file.") }
    CGImageDestinationAddImage(dest, sheet, nil)
    guard CGImageDestinationFinalize(dest) else { fatalError("Cannot save sheet.") }
}
