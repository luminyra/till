// swift-tools-version: 6.2
import PackageDescription

// SwiftPM 支持从仓库根目录或 sdk/swift 引用同一份清单。
let swift = Context.packageDirectory.hasSuffix("/sdk/swift") ? "" : "sdk/swift/"

let package = Package(
    name: "LuminyraTill",
    platforms: [.iOS(.v16), .macCatalyst(.v16), .macOS(.v13)],
    products: [.library(name: "LuminyraTill", targets: ["LuminyraTill"])],
    targets: [
        .target(name: "LuminyraTill", path: swift + "Sources/LuminyraTill"),
        .testTarget(name: "LuminyraTillTests", dependencies: ["LuminyraTill"],
                    path: swift + "Tests/LuminyraTillTests"),
    ],
    swiftLanguageModes: [.v6]
)
