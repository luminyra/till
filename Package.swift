// swift-tools-version: 6.2
import PackageDescription

// SwiftPM 支持从仓库根目录或 clients/apple 引用同一份清单。
let apple = Context.packageDirectory.hasSuffix("/clients/apple") ? "" : "clients/apple/"

let package = Package(
    name: "LuminyraTill",
    platforms: [.iOS(.v16), .macCatalyst(.v16), .macOS(.v13)],
    products: [.library(name: "LuminyraTill", targets: ["LuminyraTill"])],
    targets: [
        .target(name: "LuminyraTill", path: apple + "Sources/LuminyraTill"),
        .testTarget(name: "LuminyraTillTests", dependencies: ["LuminyraTill"],
                    path: apple + "Tests/LuminyraTillTests"),
    ],
    swiftLanguageModes: [.v6]
)
