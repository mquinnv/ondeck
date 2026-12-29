/// Who said a piece of speech. The string is the stored `Voice.name`, not the
/// label: replace it with the label before it leaves the program or is logged.
public enum Speaker: Equatable, Sendable {
    case known(String)
    /// Too little speech to be sure. The nearest person is only a guess.
    case unsure(String)
    case unknown
    /// Parts of the piece match different people.
    case mixed
}

public struct MatchConfig: Codable, Equatable, Sendable {
    /// The furthest, in cosine distance, a sample may be from a person's voice.
    public var maxDistance: Float = 0.45
    /// How much closer the nearest person must be than the runner-up.
    public var margin: Float = 0.10
    /// Seconds of speech below which nobody is `known`.
    public var minSpeech = 1.0
    /// How far past `maxDistance` a short sample may be and still be `unsure`.
    public var unsureExtra: Float = 0.15

    public init() {}

    /// Any value may be left out, and then keeps its default.
    public init(from decoder: any Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        maxDistance = try values.decodeIfPresent(Float.self, forKey: .maxDistance) ?? maxDistance
        margin = try values.decodeIfPresent(Float.self, forKey: .margin) ?? margin
        minSpeech = try values.decodeIfPresent(Double.self, forKey: .minSpeech) ?? minSpeech
        unsureExtra = try values.decodeIfPresent(Float.self, forKey: .unsureExtra) ?? unsureExtra
    }
}

/// Infinity, which matches nothing, for vectors that cannot be compared:
/// unequal lengths, zero length or non-finite values.
public func cosineDistance(_ a: [Float], _ b: [Float]) -> Float {
    guard a.count == b.count else { return .infinity }
    var dot: Float = 0, aa: Float = 0, bb: Float = 0
    for (x, y) in zip(a, b) {
        dot += x * y
        aa += x * x
        bb += y * y
    }
    let distance = 1 - dot / (aa.squareRoot() * bb.squareRoot())
    return distance.isFinite ? distance : .infinity
}

/// `whole` is the embedding of the entire piece, `windows` those of its parts,
/// and `seconds` how much speech it holds.
public func matchSpeaker(whole: [Float], windows: [[Float]], seconds: Double,
                         voices: [Voice], config: MatchConfig) -> Speaker {
    /// The person `embedding` clearly belongs to, if any.
    func owner(of embedding: [Float]) -> String? {
        let ranked = rank(embedding, among: voices)
        guard let nearest = ranked.first, nearest.distance <= config.maxDistance else { return nil }
        if ranked.count > 1, ranked[1].distance - nearest.distance < config.margin { return nil }
        return nearest.name
    }

    if Set(windows.compactMap(owner)).count > 1 { return .mixed }
    if seconds < config.minSpeech {
        guard let nearest = rank(whole, among: voices).first,
              nearest.distance <= config.maxDistance + config.unsureExtra else { return .unknown }
        return .unsure(nearest.name)
    }
    return owner(of: whole).map(Speaker.known) ?? .unknown
}

/// Every person with their smallest distance over their embeddings, nearest first.
private func rank(_ embedding: [Float], among voices: [Voice]) -> [(name: String, distance: Float)] {
    voices
        .map { voice in
            (voice.name, voice.embeddings.map { cosineDistance(embedding, $0) }.min() ?? .infinity)
        }
        .sorted { $0.1 < $1.1 }
}
