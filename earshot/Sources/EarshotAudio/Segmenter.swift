/// One stretch of speech between two pauses.
public struct Piece: Sendable {
    /// The speech, with a little of the quiet on both sides so that no word is clipped.
    public let samples: [Float]
    /// When the speech itself began and ended, in seconds.
    public let start, end: Double
    /// How much of it was speech, leaving out short pauses.
    public let speechSeconds: Double

    public init(samples: [Float], start: Double, end: Double, speechSeconds: Double) {
        self.samples = samples
        self.start = start
        self.end = end
        self.speechSeconds = speechSeconds
    }
}

/// Cuts marked sound into pieces.
public struct Segmenter: Sendable {
    /// The quiet that ends a piece.
    private static let pause = sampleRate * 6 / 10
    private static let longest = sampleRate * 15
    /// How much quiet to keep before and after the speech.
    private static let margin = sampleRate * 3 / 10

    private struct Open {
        var samples: [Float]
        let start: Double
        var end: Double
        var speech = 0
        /// Samples of quiet since the last speech.
        var quiet = 0
    }

    private var open: Open?
    /// The latest quiet, from which the next piece takes its beginning.
    private var before: [Float] = []

    public init() {}

    /// Whether a piece has begun and not ended.
    public var isMidPiece: Bool { open != nil }

    /// Adds a chunk that began at `time`. Returns the piece it completed, if any.
    /// A chunk must be shorter than the longest piece.
    public mutating func add(_ samples: [Float], isSpeech: Bool, at time: Double) -> Piece? {
        guard var piece = open ?? (isSpeech ? Open(samples: before, start: time, end: time) : nil) else {
            before = (before + samples).suffix(Self.margin)
            return nil
        }
        before = []
        piece.samples += samples
        let end = time + seconds(samples.count)
        if isSpeech {
            piece.speech += samples.count
            piece.quiet = 0
            piece.end = end
        } else {
            piece.quiet += samples.count
        }

        if piece.quiet >= Self.pause {
            open = nil
            before = piece.samples.suffix(Self.margin)
            return finished(piece)
        }
        let extra = piece.samples.count - Self.longest
        guard extra >= 0 else {
            open = piece
            return nil
        }
        let rest = Array(piece.samples.suffix(extra))
        piece.samples.removeLast(extra)
        open = nil
        if isSpeech {
            let cut = end - seconds(extra)
            piece.speech -= extra
            piece.end = cut
            if extra > 0 { open = Open(samples: rest, start: cut, end: end, speech: extra) }
        } else {
            piece.quiet -= extra
            before = rest.suffix(Self.margin)
        }
        return finished(piece)
    }

    private func finished(_ piece: Open) -> Piece {
        let samples = piece.samples.dropLast(max(0, piece.quiet - Self.margin)).prefix(Self.longest)
        return Piece(samples: Array(samples), start: piece.start, end: piece.end,
                     speechSeconds: seconds(piece.speech))
    }

    private func seconds(_ samples: Int) -> Double { Double(samples) / Double(sampleRate) }
}

/// The one way from sound to pieces: enrolling, the room test and listening
/// must all hear the same thing. Times count from the first sample added.
public struct PieceCutter: Sendable {
    private let detector: any SpeechDetector
    private var segmenter = Segmenter()
    /// Sound too short to be a chunk yet.
    private var waiting: [Float] = []
    private var done = 0

    public init(detector: any SpeechDetector) {
        self.detector = detector
    }

    /// The time up to which sound has been cut.
    public var time: Double { Double(done) / Double(sampleRate) }
    public var isMidPiece: Bool { segmenter.isMidPiece }

    /// Adds sound of any length. Returns the pieces it completed.
    public mutating func add(_ samples: [Float]) async throws -> [Piece] {
        waiting += samples
        var pieces: [Piece] = []
        while waiting.count >= detector.chunkSize {
            let chunk = Array(waiting.prefix(detector.chunkSize))
            waiting.removeFirst(chunk.count)
            let isSpeech = try await detector.isSpeech(chunk)
            if let piece = segmenter.add(chunk, isSpeech: isSpeech, at: time) { pieces.append(piece) }
            done += chunk.count
        }
        return pieces
    }
}
