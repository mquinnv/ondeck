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
        // macOS gives the microphone only to a program that says why it wants it,
        // and one without an app bundle has to carry that inside itself.
        .executableTarget(name: "earshot", dependencies: ["EarshotCore", "EarshotAudio"], exclude: ["Info.plist"],
                          linkerSettings: [.unsafeFlags([
                              "-Xlinker", "-sectcreate", "-Xlinker", "__TEXT", "-Xlinker", "__info_plist",
                              "-Xlinker", "\(Context.packageDirectory)/Sources/earshot/Info.plist",
                          ])]),
        .testTarget(name: "EarshotCoreTests", dependencies: ["EarshotCore"]),
        .testTarget(name: "EarshotAudioTests", dependencies: ["EarshotAudio", "FluidAudio"]),
        .testTarget(name: "earshotTests", dependencies: ["earshot"]),
    ]
)
