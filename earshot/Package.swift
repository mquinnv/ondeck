// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "earshot",
    platforms: [.macOS(.v15)],
    targets: [
        .target(name: "EarshotCore"),
        .target(name: "EarshotAudio", dependencies: ["EarshotCore"]),
        .testTarget(name: "EarshotCoreTests", dependencies: ["EarshotCore"]),
        .testTarget(name: "EarshotAudioTests", dependencies: ["EarshotAudio"]),
    ]
)
