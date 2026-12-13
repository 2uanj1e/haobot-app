import CoreGraphics

// Accessibility can report a title that is covered by a material. Inspect the saved pixels too.
struct WalkPixels {
    let image: CGImage
    let screen: CGRect

    func grays(in rect: CGRect) -> [UInt8]? {
        let area = rect.intersection(screen)
        guard !area.isNull, !area.isEmpty else { return nil }
        let sx = CGFloat(image.width) / screen.width
        let sy = CGFloat(image.height) / screen.height
        let crop = CGRect(x: (area.minX - screen.minX) * sx, y: (area.minY - screen.minY) * sy,
                          width: area.width * sx, height: area.height * sy).integral
        guard let region = image.cropping(to: crop) else { return nil }
        let w = min(region.width, 120), h = min(region.height, 120)
        var pixels = [UInt8](repeating: 0, count: w * h)
        let drawn = pixels.withUnsafeMutableBytes { memory in
            guard let context = CGContext(data: memory.baseAddress, width: w, height: h, bitsPerComponent: 8,
                                          bytesPerRow: w, space: CGColorSpaceCreateDeviceGray(),
                                          bitmapInfo: CGImageAlphaInfo.none.rawValue) else { return false }
            context.interpolationQuality = .medium
            context.draw(region, in: CGRect(x: 0, y: 0, width: w, height: h))
            return true
        }
        return drawn ? pixels.sorted() : nil
    }

    func isDark() -> Bool? {
        guard let grays = grays(in: screen) else { return nil }
        return grays[grays.count / 2] < 110
    }

    func hasTitleInk(in frame: CGRect) -> Bool {
        guard let grays = grays(in: frame) else { return false }
        return Int(grays[grays.count * 98 / 100]) - Int(grays[grays.count * 2 / 100]) >= 85
    }
}
