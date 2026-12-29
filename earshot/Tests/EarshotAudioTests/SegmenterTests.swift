import EarshotCore
import Testing
@testable import EarshotAudio

/// Feeds a segmenter 0.1 s chunks. Every sample holds the number of its chunk,
/// so a test can tell which sound a piece kept.
private struct Feed {
    var segmenter = Segmenter()
    var chunks = 0
    var pieces: [Piece] = []

    mutating func add(_ seconds: Double, speech: Bool) {
        for _ in 0..<Int((seconds * 10).rounded()) {
            let samples = [Float](repeating: Float(chunks), count: 1600)
            if let piece = segmenter.add(samples, isSpeech: speech, at: Double(chunks) / 10) {
                pieces.append(piece)
            }
            chunks += 1
        }
    }
}

private func close(_ a: Double, _ b: Double) -> Bool { abs(a - b) < 0.0001 }

@Suite struct SegmenterTests {
    @Test func quietOfSixTenthsEndsAPiece() throws {
        var feed = Feed()
        feed.add(1, speech: false)
        feed.add(2, speech: true)
        feed.add(0.5, speech: false)
        #expect(feed.pieces.isEmpty)
        feed.add(0.1, speech: false)
        let piece = try #require(feed.pieces.first)
        #expect(close(piece.start, 1))
        #expect(close(piece.end, 3))
        #expect(close(piece.speechSeconds, 2))
    }

    @Test func quietOfFourTenthsDoesNot() throws {
        var feed = Feed()
        feed.add(1, speech: true)
        feed.add(0.4, speech: false)
        feed.add(1, speech: true)
        #expect(feed.pieces.isEmpty)
        feed.add(0.6, speech: false)
        #expect(feed.pieces.count == 1)
        let piece = try #require(feed.pieces.first)
        #expect(close(piece.start, 0))
        #expect(close(piece.end, 2.4))
        #expect(close(piece.speechSeconds, 2))
    }

    @Test func aLittleQuietIsKeptOnBothSides() throws {
        var feed = Feed()
        feed.add(1, speech: false)
        feed.add(1, speech: true)
        feed.add(0.6, speech: false)
        let piece = try #require(feed.pieces.first)
        #expect(piece.samples.first == 7)
        #expect(piece.samples.last == 22)
        #expect(piece.samples.count == 16 * 1600)
    }

    @Test func fifteenSecondsOfSpeechIsCutAndTheNextPieceStartsThere() throws {
        var feed = Feed()
        feed.add(16, speech: true)
        feed.add(0.6, speech: false)
        #expect(feed.pieces.count == 2)
        let (first, second) = (try #require(feed.pieces.first), try #require(feed.pieces.last))
        #expect(close(first.end, 15))
        #expect(first.samples.count == 15 * 16_000)
        #expect(close(second.start, 15))
        #expect(close(second.end, 16))
        #expect(second.samples.first == 150)
        #expect(close(first.speechSeconds + second.speechSeconds, 16))
    }

    @Test func theCutFallsInsideAChunkWithoutLosingSound() throws {
        var segmenter = Segmenter()
        var pieces: [Piece] = []
        let chunk = 4096
        for index in 0..<62 {
            let samples = (0..<chunk).map { Float(index * chunk + $0) }
            if let piece = segmenter.add(samples, isSpeech: index < 59, at: Double(index * chunk) / 16_000) {
                pieces.append(piece)
            }
        }
        #expect(pieces.count == 2)
        let (first, second) = (try #require(pieces.first), try #require(pieces.last))
        #expect(first.samples == (0..<240_000).map(Float.init))
        #expect(second.samples.first == 240_000)
        #expect(close(second.start, 15))
        #expect(close(second.end, Double(59 * chunk) / 16_000))
        #expect(close(second.speechSeconds, second.end - second.start))
    }

    @Test func noPieceIsLongerThanFifteenSeconds() {
        var feed = Feed()
        for _ in 0..<20 {
            feed.add(1, speech: false)
            feed.add(14.5, speech: true)
            feed.add(0.4, speech: false)
        }
        feed.add(1, speech: false)
        #expect(!feed.pieces.isEmpty)
        #expect(feed.pieces.allSatisfy { $0.samples.count <= 15 * 16_000 })
    }

    @Test func quietAloneIsNoPiece() {
        var feed = Feed()
        feed.add(60, speech: false)
        #expect(feed.pieces.isEmpty)
    }
}

/// Speech is any chunk whose first sample is not zero.
private struct LoudIsSpeech: SpeechDetector {
    let chunkSize = 1600
    func isSpeech(_ chunk: [Float]) async throws -> Bool {
        #expect(chunk.count == chunkSize)
        return chunk[0] != 0
    }
}

@Suite struct PieceCutterTests {
    @Test func soundArrivingInAnySizeGivesTheSamePieces() async throws {
        let sound = [Float](repeating: 0, count: 16_000) + [Float](repeating: 1, count: 32_000)
            + [Float](repeating: 0, count: 16_000)
        for size in [100, 1600, 5000, 64_000] {
            var cutter = PieceCutter(detector: LoudIsSpeech())
            var pieces: [Piece] = []
            for start in stride(from: 0, to: sound.count, by: size) {
                pieces += try await cutter.add(Array(sound[start..<min(start + size, sound.count)]))
            }
            #expect(pieces.count == 1)
            #expect(pieces.first.map { close($0.start, 1) && close($0.end, 3) } == true)
        }
    }
}

/// Embeds a sound as its first sample says: 1 is alex, 2 is sam.
private actor ByFirstSample: Embedder {
    nonisolated let model = "test"
    private(set) var lengths: [Int] = []

    func embed(_ samples: [Float]) async throws -> [Float] {
        lengths.append(samples.count)
        return samples[0] == 1 ? [1, 0] : [0, 1]
    }
}

@Suite struct IdentifyTests {
    private let voices = [("alex", [Float(1), 0]), ("sam", [0, 1])].map {
        Voice(name: $0.0, label: "label", spellings: [], embeddings: [$0.1], model: "test",
              microphone: "mic", owner: false)
    }

    private func identify(_ samples: [Float]) async throws -> (Speaker, [Int]) {
        let embedder = ByFirstSample()
        let seconds = Double(samples.count) / 16_000
        let piece = Piece(samples: samples, start: 5, end: 5 + seconds, speechSeconds: seconds)
        let speaker = try await EarshotAudio.identify(piece, embedder: embedder, voices: voices, config: MatchConfig())
        return (speaker, await embedder.lengths)
    }

    @Test func underThreeSecondsIsMatchedWhole() async throws {
        let (speaker, lengths) = try await identify([Float](repeating: 1, count: 47_000))
        #expect(speaker == .known("alex"))
        #expect(lengths == [47_000])
    }

    @Test func fromThreeSecondsWindowsAreMatchedToo() async throws {
        let (speaker, lengths) = try await identify([Float](repeating: 1, count: 48_000))
        #expect(speaker == .known("alex"))
        #expect(lengths == [48_000, 24_000, 24_000])
    }

    @Test func theLastWindowReachesBackToCoverTheEnd() async throws {
        let (speaker, lengths) = try await identify([Float](repeating: 1, count: 71_990))
        #expect(speaker == .known("alex"))
        #expect(lengths == [71_990, 24_000, 24_000, 24_000])
    }

    @Test func twoVoicesInOnePieceAreMixed() async throws {
        let sound = [Float](repeating: 1, count: 48_000) + [Float](repeating: 2, count: 24_000)
        #expect(try await identify(sound).0 == .mixed)
    }
}
