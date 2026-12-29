/// What the room test measured, over the lines that did not choose the settings.
public struct BenchScore: Equatable, Sendable {
    public let lines, right, wrongPerson, noticed: Int
    /// Nil if too little of the ordinary talk was heard to say.
    public let falseWakes: Int?
    /// Seconds from the end of the speech to the gate's answer, at the most.
    /// Infinity if nothing was noticed.
    public let medianToGate: Double

    public init(lines: Int, right: Int, wrongPerson: Int, noticed: Int, falseWakes: Int?, medianToGate: Double) {
        self.lines = lines
        self.right = right
        self.wrongPerson = wrongPerson
        self.noticed = noticed
        self.falseWakes = falseWakes
        self.medianToGate = medianToGate
    }
}

/// What passes: at least so many lines, right and noticed, and at most so many
/// of the others.
public enum PassMark {
    public static let lines = 100, right = 95, wrongPerson = 1, noticed = 95, falseWakes = 0
    public static let medianToGate = 1.5
    /// Of the ten sentences in ordinary talk. With fewer, false wakes were not measured.
    public static let mentions = 8
}

public func passes(_ score: BenchScore) -> Bool {
    score.lines >= PassMark.lines && score.right >= PassMark.right && score.wrongPerson <= PassMark.wrongPerson
        && score.noticed >= PassMark.noticed && score.falseWakes.map { $0 <= PassMark.falseWakes } ?? false
        && score.medianToGate <= PassMark.medianToGate
}

public enum LineKind: String, Codable, Sendable {
    case call, stop, quiet
    /// Speaks of the agent without calling it.
    case mention
}

/// When a line came on screen, in seconds of sound since its take began.
public struct ShownLine: Codable, Equatable, Sendable {
    public let number: Int
    public let kind: LineKind
    public let shown: Double

    public init(number: Int, kind: LineKind, shown: Double) {
        self.number = number
        self.kind = kind
        self.shown = shown
    }
}

/// What the engines made of one piece. The settings can be changed without
/// asking them again.
public struct HeardPiece: Sendable {
    public let text: String
    public let whole: [Float]
    public let windows: [[Float]]
    public let start, end, speechSeconds: Double
    /// Seconds from the end of the speech until the gate could answer, at the most.
    public let toGate: Double

    public init(text: String, whole: [Float], windows: [[Float]], start: Double, end: Double,
                speechSeconds: Double, toGate: Double) {
        self.text = text
        self.whole = whole
        self.windows = windows
        self.start = start
        self.end = end
        self.speechSeconds = speechSeconds
        self.toGate = toGate
    }
}

/// One person reading lines. `speaker` is the name of their `Voice`.
public struct BenchTake: Sendable {
    public let speaker: String
    public let lines: [ShownLine]
    public let pieces: [HeardPiece]

    public init(speaker: String, lines: [ShownLine], pieces: [HeardPiece]) {
        self.speaker = speaker
        self.lines = lines
        self.pieces = pieces
    }
}

/// How many seconds a sentence to read in ordinary talk stays on screen.
public let mentionSeconds = 10

/// Ordinary talk, with the lines in it that mention the agent. Line 1 is the
/// first of `sentences`.
public struct BenchTalk: Sendable {
    public let lines: [ShownLine]
    public let sentences: [String]
    public let pieces: [HeardPiece]

    public init(lines: [ShownLine], sentences: [String], pieces: [HeardPiece]) {
        self.lines = lines
        self.sentences = sentences
        self.pieces = pieces
    }
}

public struct Tally: Equatable, Sendable {
    public var heard, of: Int
}

public struct PersonResult: Sendable {
    public let speaker: String
    /// Of the scored calls.
    public let lines, right, wrongPerson, noticed: Int
    public let stops, quiets: Tally
    /// How many lines gave no piece, one piece, and so on.
    public let linesByPieces: [Int: Int]
    /// Pieces that went on into the next line.
    public let overTwoLines: Int
}

public struct BenchResult: Sendable {
    public let score: BenchScore
    /// The settings chosen, which the score is for.
    public let match: MatchConfig
    public let people: [PersonResult]
    /// The sentences in ordinary talk that were read out while on screen.
    public let mentions: Tally
    public let piecesInTalk, tonesInTalk: Int
}

private struct Judged {
    let actions: [GateAction]
    /// Who the line seemed to come from, if anything was heard.
    let speaker: Speaker?
    /// For a line that was noticed, how long the gate's answer took.
    let toGate: Double?
}

/// What the gate makes of one line's pieces. It starts afresh, so that no other
/// line's window or "quiet" plays a part.
private func judge(_ pieces: [HeardPiece], voices: [Voice], name: WakeName, match: MatchConfig) -> Judged {
    var gate = Gate(name: name)
    let answers = pieces.map { piece in
        let speaker = matchSpeaker(whole: piece.whole, windows: piece.windows, seconds: piece.speechSeconds,
                                   voices: voices, config: match)
        let action = gate.hear(Utterance(text: piece.text, speaker: speaker, start: piece.start, end: piece.end,
                                         overlapsAgent: false))
        return (piece: piece, speaker: speaker, action: action)
    }
    let call = answers.first { if case .call = $0.action { true } else { false } }
        ?? answers.first { $0.action == .opened }
    let decisive = call ?? answers.max { $0.piece.speechSeconds < $1.piece.speechSeconds }
    return Judged(actions: answers.map(\.action), speaker: decisive?.speaker, toGate: call?.piece.toGate)
}

/// How long after a line appears speech still belongs to the one before, since
/// nobody reads a line out the moment they see it.
private let reaction = 0.25

/// The line that speech at `time` belongs to, if one had been shown.
func lineIndex(at time: Double, in lines: [ShownLine]) -> Int? {
    lines.indices.last { time >= lines[$0].shown + ($0 == lines.startIndex ? 0 : reaction) }
}

/// The pieces of each line, by when their speech began.
private func piecesByLine(_ take: BenchTake) -> [[HeardPiece]] {
    var found = Array(repeating: [HeardPiece](), count: take.lines.count)
    for piece in take.pieces {
        if let index = lineIndex(at: piece.start, in: take.lines) { found[index].append(piece) }
    }
    return found
}

/// Words that turn up in any talk, so that hearing them says nothing.
private let commonWords: Set = [
    "a", "about", "all", "am", "an", "and", "are", "as", "at", "be", "been", "but", "by", "can", "could", "did", "do",
    "does", "don", "for", "from", "get", "go", "got", "had", "has", "have", "he", "her", "here", "him", "his", "how",
    "i", "if", "in", "is", "it", "just", "know", "let", "like", "me", "my", "no", "not", "now", "of", "oh", "ok",
    "okay", "on", "one", "or", "our", "out", "she", "should", "so", "some", "that", "the", "them", "then", "there",
    "they", "this", "to", "up", "us", "was", "we", "well", "were", "what", "when", "where", "which", "who", "why",
    "will", "with", "would", "yeah", "yes", "you", "your",
]

/// The words of `text` in lower case, each up to its apostrophe: "let" for "let's".
private func plainWords(_ text: String) -> Set<String> {
    Set(words(text).compactMap { $0.split { $0 == "'" || $0 == "\u{2019}" }.first.map(String.init) })
}

/// The words by which `sentence` is known. The name is not one, as it may be
/// misheard. Common ones are used only if there are no others.
func countedWords(in sentence: String, name: WakeName) -> Set<String> {
    let all = plainWords(sentence).filter { !name.isName($0) }
    let telling = all.subtracting(commonWords)
    return telling.isEmpty ? all : telling
}

/// The lines that were read out: at least half of the counted words of the
/// sentence are in what was heard while it was on screen.
private func mentionsHeard(in talk: BenchTalk, name: WakeName) -> Tally {
    let heard = talk.lines.count { line in
        guard talk.sentences.indices.contains(line.number - 1) else { return false }
        let counted = countedWords(in: talk.sentences[line.number - 1], name: name)
        let begin = line.shown + reaction, end = line.shown + Double(mentionSeconds)
        // Also what began before or ended later, as people read slowly or run on.
        let said = talk.pieces.filter { $0.start < end && $0.end > begin }.map { plainWords($0.text) }
        let found = counted.intersection(said.reduce([]) { $0.union($1) })
        return !counted.isEmpty && found.count * 2 >= counted.count
    }
    return Tally(heard: heard, of: talk.lines.count)
}

/// How many of each person's calls choose the settings. The others are scored.
public let callsForSettings = 10

/// Chooses the settings and scores the rest with them.
public func scoreBench(_ takes: [BenchTake], talk: BenchTalk, voices: [Voice], name: WakeName,
                       match base: MatchConfig) -> BenchResult {
    typealias Line = (speaker: String, kind: LineKind, pieces: [HeardPiece])
    let lines = takes.map { take in
        zip(take.lines, piecesByLine(take)).map { Line(take.speaker, $0.kind, $1) }
    }
    let calls = lines.map { $0.filter { $0.kind == .call } }

    func count(_ lines: some Sequence<Line>, with match: MatchConfig) -> (right: Int, wrong: Int, toGate: [Double]) {
        var right = 0, wrong = 0
        var toGate: [Double] = []
        for line in lines {
            let judged = judge(line.pieces, voices: voices, name: name, match: match)
            if case .known(let person) = judged.speaker {
                if person == line.speaker { right += 1 } else { wrong += 1 }
            }
            if let time = judged.toGate { toGate.append(time) }
        }
        return (right, wrong, toGate)
    }

    let forSettings = calls.flatMap { $0.prefix(callsForSettings) }
    let match = chooseSettings(from: base) { match in
        let found = count(forSettings, with: match)
        return (found.right, found.wrong)
    }

    var people: [PersonResult] = []
    var toGate: [Double] = []
    for (index, take) in takes.enumerated() {
        let scored = calls[index].dropFirst(callsForSettings)
        let found = count(scored, with: match)
        toGate += found.toGate

        func tally(_ kind: LineKind, _ action: GateAction) -> Tally {
            let asked = lines[index].filter { $0.kind == kind }
            let heard = asked.filter {
                judge($0.pieces, voices: voices, name: name, match: match).actions.contains(action)
            }
            return Tally(heard: heard.count, of: asked.count)
        }
        people.append(PersonResult(
            speaker: take.speaker, lines: scored.count, right: found.right, wrongPerson: found.wrong,
            noticed: found.toGate.count, stops: tally(.stop, .stopSpeaking), quiets: tally(.quiet, .quiet),
            linesByPieces: Dictionary(grouping: lines[index], by: \.pieces.count).mapValues(\.count),
            overTwoLines: take.pieces.count {
                lineIndex(at: $0.start, in: take.lines) != lineIndex(at: $0.end, in: take.lines)
            }))
    }

    // Each piece by itself, or a "quiet" heard by mistake would hide what follows.
    let answers = talk.pieces.flatMap { judge([$0], voices: voices, name: name, match: match).actions }
    let mentions = mentionsHeard(in: talk, name: name)
    let score = BenchScore(
        lines: people.map(\.lines).reduce(0, +), right: people.map(\.right).reduce(0, +),
        wrongPerson: people.map(\.wrongPerson).reduce(0, +), noticed: people.map(\.noticed).reduce(0, +),
        falseWakes: mentions.heard < PassMark.mentions
            ? nil : answers.count { $0 != .ignore && $0 != .didNotCatch },
        medianToGate: median(toGate))
    return BenchResult(score: score, match: match, people: people, mentions: mentions,
                       piecesInTalk: talk.pieces.count,
                       tonesInTalk: answers.count { $0 == .didNotCatch })
}

/// Tries every distance and margin the room test allows. The best has the
/// fewest wrong persons, then the most right ones. Of those that do as well, it
/// takes the one nearest the middle, which is the furthest from doing worse.
private func chooseSettings(from base: MatchConfig,
                            by count: (MatchConfig) -> (right: Int, wrong: Int)) -> MatchConfig {
    var best: [MatchConfig] = []
    var bestCount = (right: 0, wrong: Int.max)
    for distance in 30...70 {
        for margin in 5...20 {
            var match = base
            match.maxDistance = Float(distance) / 100
            match.margin = Float(margin) / 100
            let found = count(match)
            if (found.wrong, -found.right) < (bestCount.wrong, -bestCount.right) {
                bestCount = found
                best = []
            }
            if found == bestCount { best.append(match) }
        }
    }
    func middle(_ values: [Float]) -> Float { (values.min()! + values.max()!) / 2 }
    let distance = middle(best.map(\.maxDistance)), margin = middle(best.map(\.margin))
    /// In parts of the ranges tried, since one is wider than the other.
    func fromMiddle(_ match: MatchConfig) -> Float {
        let x = (match.maxDistance - distance) / 0.40, y = (match.margin - margin) / 0.15
        return x * x + y * y
    }
    return best.min { fromMiddle($0) < fromMiddle($1) }!
}

private func median(_ values: [Double]) -> Double {
    if values.isEmpty { return .infinity }
    let sorted = values.sorted()
    return (sorted[(sorted.count - 1) / 2] + sorted[sorted.count / 2]) / 2
}
