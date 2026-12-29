import AVFoundation
import EarshotCore
import Foundation
import Synchronization
import Testing
@testable import EarshotAudio

/// The real models on synthetic speech. Left out unless `EARSHOT_SPEECH` names a
/// folder for the sound files, since the first run downloads the models:
///
///     EARSHOT_SPEECH=/tmp/speech swift test --package-path earshot --filter EngineTests
///
/// Synthetic voices are clean and very unlike each other. That these pass says
/// the engines are wired up, and nothing about how well people are told apart.
private let folder = ProcessInfo.processInfo.environment["EARSHOT_SPEECH"].map { URL(filePath: $0) }

@Suite(.enabled(if: folder != nil), .serialized) struct EngineTests {
    private static let alex = "Daniel", sam = "Samantha"
    private static let lines = [
        "Claude, where should we go next?",
        "I think the old tower is on the other side of the river, but we have to find the key first.",
        "Claude, stop.",
    ]

    /// What the Mac's own voice makes of `text`, as 16 kHz mono with quiet around it.
    private func speech(_ text: String, by voice: String) throws -> [Float] {
        let folder = try #require(folder)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let file = folder.appending(path: "\(UUID().uuidString).wav")
        let say = Process()
        say.executableURL = URL(filePath: "/usr/bin/say")
        say.arguments = ["-v", voice, "-o", file.path, "--data-format=LEF32@16000", text]
        try say.run()
        say.waitUntilExit()
        #expect(say.terminationStatus == 0)
        let sound = try AVAudioFile(forReading: file)
        let buffer = try #require(AVAudioPCMBuffer(pcmFormat: sound.processingFormat,
                                                   frameCapacity: AVAudioFrameCount(sound.length)))
        try sound.read(into: buffer)
        let samples = try Resampler(from: sound.processingFormat).resample(buffer)
        let quiet = [Float](repeating: 0, count: sampleRate)
        return quiet + samples + quiet + quiet + quiet
    }

    private func pieces(_ sound: [Float], _ detector: SileroDetector) async throws -> [Piece] {
        var cutter = PieceCutter(detector: detector)
        return try await cutter.add(sound)
    }

    private func milliseconds<T>(_ body: () async throws -> T) async rethrows -> (T, Double) {
        let start = ContinuousClock.now
        let result = try await body()
        return (result, (ContinuousClock.now - start) / .milliseconds(1))
    }

    @Test func enrolledSyntheticVoicesAreToldApart() async throws {
        let detector = try await SileroDetector()
        let embedder = try await WeSpeakerEmbedder()
        var voices: [Voice] = []
        for (name, voice) in [("alex", Self.alex), ("sam", Self.sam)] {
            var enroller = Enroller(detector: detector, embedder: embedder, maxDistance: MatchConfig().maxDistance)
            let sound = try Enroller.passages.map { try speech($0, by: voice) }
            let stream = AsyncStream { continuation in
                sound.forEach { continuation.yield($0) }
                continuation.finish()
            }
            let embeddings = try await enroller.enroll(from: stream) { _ in }
            #expect(embeddings.allSatisfy { $0.count == 256 })
            voices.append(Voice(name: name, label: name, spellings: [], embeddings: embeddings,
                                model: embedder.model, microphone: "none", owner: false))
            print(name, "between passages:", distances(embeddings[0], Array(embeddings[1...])))
        }
        for (name, voice) in [("alex", Self.alex), ("sam", Self.sam)] {
            for line in Self.lines {
                for piece in try await pieces(speech(line, by: voice), detector) {
                    let (speaker, time) = try await milliseconds {
                        try await identify(piece, embedder: embedder, voices: voices, config: MatchConfig())
                    }
                    let embedding = try await embedder.embed(piece.samples)
                    print(name, "piece of", piece.speechSeconds, "s:", speaker, "in", Int(time), "ms;",
                          voices.map { "\($0.name) \(distances(embedding, $0.embeddings))" })
                    #expect(speaker == (piece.speechSeconds < 1 ? .unsure(name) : .known(name)))
                }
            }
        }
    }

    private func distances(_ embedding: [Float], _ others: [[Float]]) -> [Float] {
        others.map { (cosineDistance(embedding, $0) * 100).rounded() / 100 }
    }

    @Test func syntheticSpeechIsTranscribed() async throws {
        let detector = try await SileroDetector()
        let name = WakeName(name: "Claude", aliases: [])
        // The last three are close to the name, and must not take its place.
        let words = ["Hyrule", "Claude", "Clyde", "Claudia", "Claus"]
        let transcriber = try await ParakeetTranscriber(name: name)
        try await transcriber.prepare(words: words)
        for voice in [Self.alex, Self.sam, "Karen", "Moira"] {
            let tests: [(line: String, isCall: Bool)] = [
                (Self.lines[0], true), (Self.lines[1], false), (Self.lines[2], true), ("Claude.", true),
                ("Claude, what is the next quest?", true), ("Claude, quiet.", true),
                ("Hey Claude, where is Hyrule castle?", true),
                ("Cloud saves are on.", false), ("The clouds look dark today.", false),
                ("Close the door, please.", false), ("Clearly that was called off.", false),
                ("Could you pass the salt?", false), ("Clyde told me to wait here.", false),
                ("Clause four is unclear.", false), ("Claus is coming tonight.", false),
                ("Loud music is playing next door.", false), ("I called him earlier today.", false),
            ]
            for test in tests {
                for piece in try await pieces(speech(test.line, by: voice), detector) {
                    let (plain, first) = try await milliseconds { try await transcriber.recognize(piece.samples).text }
                    let (text, time) = try await milliseconds {
                        try await transcriber.transcribe(piece.samples, words: words)
                    }
                    print("said", test.line, "| plain", plain, Int(first), "ms | boosted", text, Int(time), "ms |",
                          name.parse(text))
                    #expect(name.isAddressed(alike: text, plain))
                    // Moira's "Claude, quiet." is heard as "Clawed, quiet."
                    withKnownIssue(isIntermittent: true) {
                        #expect((name.parse(text) != .none) == test.isCall)
                    } when: {
                        voice == "Moira" && test.line == "Claude, quiet."
                    }
                }
            }
        }
    }

    /// Losing the second model must not lose what was said.
    @Test func withoutTheSecondModelTheTextIsWhatWasHeard() async throws {
        struct Failure: Error {}
        let loads = Mutex(0)
        let transcriber = try await ParakeetTranscriber(name: WakeName(name: "Claude", aliases: [])) {
            loads.withLock { $0 += 1 }
            throw Failure()
        }
        let sound = try speech("Hey Claude, where is Hyrule castle?", by: Self.alex)
        let plain = try await transcriber.recognize(sound).text
        #expect(!plain.isEmpty)
        #expect(try await transcriber.transcribe(sound, words: ["Hyrule"]) == plain)
        #expect(loads.withLock { $0 } == 0)
        await #expect(throws: ModelError.unusable) { try await transcriber.prepare(words: ["Hyrule"]) }
        for _ in 0..<2 { #expect(try await transcriber.transcribe(sound, words: ["Hyrule"]) == plain) }
        #expect(loads.withLock { $0 } == 1)
        // With nothing to listen for there is nothing to load.
        try await transcriber.prepare(words: ["claude"])
        #expect(loads.withLock { $0 } == 1)
    }
}
