import EarshotCore

/// Sound inside the program is 16 kHz mono Float32.
public let sampleRate = 16_000

/// Says whether there is speech in a sound, chunk after chunk.
public protocol SpeechDetector: Sendable {
    /// How many samples each chunk must hold.
    var chunkSize: Int { get }
    /// Chunks must be given in order, since the answer may lean on earlier ones.
    func isSpeech(_ chunk: [Float]) async throws -> Bool
}

/// Turns a sound into the numbers that describe the voice in it.
public protocol Embedder: Sendable {
    /// Embeddings are comparable only when they come from the same model.
    var model: String { get }
    func embed(_ samples: [Float]) async throws -> [Float]
}

public protocol Transcriber: Sendable {
    /// `words` are terms to listen for in particular.
    func transcribe(_ samples: [Float], words: [String]) async throws -> String
}

/// Who said `piece`.
public func identify(_ piece: Piece, embedder: any Embedder, voices: [Voice],
                     config: MatchConfig) async throws -> Speaker {
    let (whole, windows) = try await embeddings(of: piece, embedder: embedder)
    return matchSpeaker(whole: whole, windows: windows, seconds: piece.speechSeconds,
                        voices: voices, config: config)
}

/// What `matchSpeaker` needs to know of `piece`. From 3 s up that includes
/// windows of 1.5 s, to notice two people in one piece.
public func embeddings(of piece: Piece,
                       embedder: any Embedder) async throws -> (whole: [Float], windows: [[Float]]) {
    let whole = try await embedder.embed(piece.samples)
    var windows: [[Float]] = []
    if piece.end - piece.start >= 3 {
        let size = sampleRate * 3 / 2
        for start in stride(from: 0, to: piece.samples.count, by: size) {
            // The last window reaches back, so that it is full too.
            let start = max(0, min(start, piece.samples.count - size))
            let end = min(start + size, piece.samples.count)
            windows.append(try await embedder.embed(Array(piece.samples[start..<end])))
        }
    }
    return (whole, windows)
}
