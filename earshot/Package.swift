// swift-tools-version: 6.2
import PackageDescription

let package = Package(
    name: "earshot",
    platforms: [.macOS(.v15)],
    dependencies: [
        // Without its speech synthesis and the prebuilt library that needs.
        .package(url: "https://github.com/FluidInference/FluidAudio.git", .upToNextMinor(from: "0.18.8"),
                 traits: ["Diarizer"]),
    ],
    targets: [
        .target(name: "EarshotCore"),
        .target(name: "EarshotAudio", dependencies: ["EarshotCore", "FluidAudio"]),
        .testTarget(name: "EarshotCoreTests", dependencies: ["EarshotCore"]),
        .testTarget(name: "EarshotAudioTests", dependencies: ["EarshotAudio"]),
    ]
)
