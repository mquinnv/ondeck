// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "earshot",
    platforms: [.macOS(.v15)],
    targets: [
        .target(name: "EarshotCore"),
        .testTarget(name: "EarshotCoreTests", dependencies: ["EarshotCore"]),
    ]
)
