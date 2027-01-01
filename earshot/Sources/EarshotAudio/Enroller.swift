import EarshotCore

public enum EnrollerError: Error, Equatable, CustomStringConvertible, Sendable {
    case soundEnded

    public var description: String { "the sound ended before every passage was read" }
}

/// Learns a voice from three passages read aloud. The sound is never written
/// anywhere, and is let go as soon as its passage has been turned into numbers.
public struct Enroller {
    /// What the person has to do next, with the number of the passage.
    public enum Request: Equatable, Sendable {
        case read(Int)
        /// There was too little speech.
        case readAgainTooShort(Int)
        /// It does not sound like the same person as the other two.
        case readAgainUnlike(Int)
    }

    /// Each takes about ten seconds to read.
    public static let passages = [
        """
        The morning bus was late again, so I walked along the river instead. Two ducks were arguing over \
        a piece of bread, and a small brown dog watched them from under the bridge.
        """,
        """
        To make good soup, start with onions and a little butter. Keep the heat low, stir now and then, \
        and give it time. Most people hurry, and you can always taste the difference.
        """,
        """
        Which way should we go next? The left path climbs up to the old tower, and the right one follows \
        the shore. I think we have enough light for about three more hours.
        """,
    ]

    private static let leastSpeech = 5.0
    /// The quiet that ends a passage. Longer than the pause that ends a piece,
    /// since people stop for breath between sentences.
    private static let quiet = 2.0
    /// Speech after which a passage ends anyway, in case the room never goes quiet.
    private static let mostSpeech = 30.0

    private var cutter: PieceCutter
    private let embedder: any Embedder
    private let maxDistance: Float

    public init(detector: any SpeechDetector, embedder: any Embedder, maxDistance: Float) {
        cutter = PieceCutter(detector: detector)
        self.embedder = embedder
        self.maxDistance = maxDistance
    }

    /// One embedding for each passage. `ask` shows the person what to read.
    public mutating func enroll<Sound: AsyncSequence>(
        from sound: Sound, ask: (Request) -> Void
    ) async throws -> [[Float]] where Sound.Element == [Float] {
        var sound = sound.makeAsyncIterator()
        var embeddings: [[Float]] = []
        for passage in Self.passages.indices {
            embeddings.append(try await read(passage, asking: .read(passage), from: &sound, ask: ask))
        }
        while let passage = oddOneOut(embeddings) {
            embeddings[passage] = try await read(passage, asking: .readAgainUnlike(passage), from: &sound, ask: ask)
        }
        return embeddings
    }

    private mutating func read<Sound: AsyncIteratorProtocol>(
        _ passage: Int, asking request: Request, from sound: inout Sound, ask: (Request) -> Void
    ) async throws -> [Float] where Sound.Element == [Float] {
        ask(request)
        while true {
            let (samples, speech) = try await listen(to: &sound)
            if speech >= Self.leastSpeech { return try await embedder.embed(samples) }
            ask(.readAgainTooShort(passage))
        }
    }

    /// The speech up to the next long quiet, and how many seconds it holds.
    private mutating func listen<Sound: AsyncIteratorProtocol>(
        to sound: inout Sound
    ) async throws -> (samples: [Float], speech: Double) where Sound.Element == [Float] {
        var samples: [Float] = []
        var speech = 0.0
        var lastEnd: Double?
        while let next = try await sound.next() {
            for piece in try await cutter.add(next) {
                samples += piece.samples
                speech += piece.speechSeconds
                lastEnd = piece.end
            }
            guard let lastEnd else { continue }
            if speech >= Self.mostSpeech || (!cutter.isMidPiece && cutter.time - lastEnd >= Self.quiet) {
                return (samples, speech)
            }
        }
        throw EnrollerError.soundEnded
    }

    /// The passage that is too far from both others, or the furthest such one.
    private func oddOneOut(_ embeddings: [[Float]]) -> Int? {
        let nearest = embeddings.indices.map { one in
            embeddings.indices.filter { $0 != one }.map { cosineDistance(embeddings[one], embeddings[$0]) }.min()!
        }
        return nearest.indices.filter { nearest[$0] > maxDistance }.max { nearest[$0] < nearest[$1] }
    }
}
