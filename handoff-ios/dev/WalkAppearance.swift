import Foundation
import ImageIO

// Built once into the walk's temporary directory. Use the same pixel test as XCTest.
@main enum WalkAppearance {
    static func main() throws {
        let args = CommandLine.arguments
        guard args.count == 2,
              let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: args[1]) as CFURL, nil),
              let image = CGImageSourceCreateImageAtIndex(source, 0, nil),
              let dark = WalkPixels(image: image, screen: CGRect(x: 0, y: 0, width: image.width, height: image.height)).isDark()
        else { throw CocoaError(.fileReadCorruptFile) }
        print(dark ? "dark" : "light")
    }
}
