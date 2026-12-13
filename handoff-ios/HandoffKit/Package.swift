// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "HandoffKit",
    platforms: [.iOS(.v18), .macOS(.v15)],
    products: [.library(name: "HandoffKit", targets: ["HandoffKit"])],
    targets: [
        .target(name: "HandoffKit"),
        .testTarget(name: "HandoffKitTests", dependencies: ["HandoffKit"], resources: [.copy("Fixtures")])
    ]
)
