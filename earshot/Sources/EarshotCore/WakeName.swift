/// What a piece of text says to the agent.
public enum Address: Equatable, Sendable {
    case none
    case nameOnly
    /// The words after the name, to the end of the piece.
    case called(String)
}

/// The name the agent answers to. It counts only as the first word of a
/// sentence, or right after a greeting that starts one.
public struct WakeName: Sendable {
    private let spellings: [String]
    /// The name and its aliases.
    private let listed: [String]
    /// Words that are heard for "Claude", unless they are listed aliases.
    private let soundalikes: [String]
    private let heyOnly: Bool

    private static let greetings = ["hey", "okay", "ok"]
    /// After the name, with nothing between, these make it talk about Claude.
    private static let aboutIt: Set = ["code", "said", "says", "thinks", "was"]

    public init(name: String, aliases: [String], heyOnly: Bool = false) {
        // An alias with nothing to say would match a sentence with no words.
        let spoken = aliases.filter { $0.contains { $0.isLetter || $0.isNumber } }
        let listed = ([name] + spoken).map { $0.lowercased() }
        self.listed = listed
        soundalikes = listed[0] == "claude" ? ["cloud", "clawed"].filter { !listed.contains($0) } : []
        spellings = listed + soundalikes
        self.heyOnly = heyOnly
    }

    /// Whether `term` is nothing but the name or an alias, or says nothing at all.
    public func isName(_ term: String) -> Bool {
        let term = words(term)
        return term.isEmpty || listed.contains { words($0) == term }
    }

    /// Whether two versions of a text name the agent equally often and ask the
    /// same kind of thing of it: nothing, attention, a call, "stop" or "quiet".
    public func isAddressed(alike a: String, _ b: String) -> Bool {
        mentions(in: a) == mentions(in: b) && Kind(parse(a)) == Kind(parse(b))
    }

    private enum Kind: Equatable {
        case none, nameOnly, call, command(Hush)

        init(_ address: Address) {
            self = switch address {
            case .none: .none
            case .nameOnly: .nameOnly
            case .called(let rest): Hush(words(rest)).map(Kind.command) ?? .call
            }
        }
    }

    /// How often the name or an alias is in `text`, "Claude's" included.
    private func mentions(in text: String) -> Int {
        let heard = words(text).map(withoutPossessive)
        return listed.map(words).reduce(0) { count, name in
            count + heard.indices.filter { heard[$0...].starts(with: name) }.count
        }
    }

    public func parse(_ text: String) -> Address {
        let sentences = sentences(of: text)
        // A "stop" or "quiet" wins wherever it is: it can only make the agent
        // quieter. "quiet" includes "stop", so it wins over that.
        let commands = commands(in: sentences)
        if let winner = commands.first(where: { Hush(words($0)) == .quiet }) ?? commands.first {
            return .called(winner)
        }
        for sentence in sentences {
            guard let start = endOfName(in: sentence) else { continue }
            let rest = afterPunctuation(text[start...])
            return words(rest).isEmpty ? .nameOnly : .called(rest)
        }
        return .none
    }

    /// The calls to stop or be quiet. The command is in the sentence with the
    /// name, or in the next one if the name is all that sentence holds.
    private func commands(in sentences: [Substring]) -> [String] {
        sentences.indices.compactMap { index in
            guard let start = endOfName(in: sentences[index]) else { return nil }
            var rest = afterPunctuation(sentences[index][start...])
            if words(rest).isEmpty, index + 1 < sentences.endIndex {
                rest = afterPunctuation(sentences[index + 1])
            }
            return Hush(words(rest)) == nil ? nil : rest
        }
    }

    /// Where the name ends, if the sentence calls it.
    private func endOfName(in sentence: Substring) -> String.Index? {
        var head = sentence.drop { !$0.isLetter && !$0.isNumber }
        var greeted = false
        if let after = Self.greetings.lazy.compactMap({ dropWord($0, from: head) }).first {
            head = after.drop { $0 == "," || $0.isWhitespace }
            greeted = true
        }
        if heyOnly && !greeted { return nil }

        for spelling in spellings {
            guard let after = dropWord(spelling, from: head) else { continue }
            if after.first?.isWhitespace == true,
               let next = words(after).first, Self.aboutIt.contains(withoutPossessive(next)),
               after.drop(while: \.isWhitespace).first?.isLetter == true {
                continue
            }
            // These are ordinary words: they need a greeting before or a pause after.
            if soundalikes.contains(spelling), !greeted,
               after.first.map({ ",.!?…".contains($0) }) != true {
                continue
            }
            return after.startIndex
        }
        return nil
    }

    /// What follows `word`, if `text` starts with it as a whole word. A
    /// possessive is a different word, so "Claude's" is not the name.
    private func dropWord(_ word: String, from text: Substring) -> Substring? {
        guard text.prefix(word.count).lowercased() == word else { return nil }
        let after = text.dropFirst(word.count)
        if let next = after.first, next.isLetter || next.isNumber || "'\u{2019}".contains(next) {
            return nil
        }
        return after
    }

    private func afterPunctuation(_ text: Substring) -> String {
        var rest = text.drop { $0.isWhitespace || ",;:.!?…-–—".contains($0) }
        while rest.last?.isWhitespace == true { rest.removeLast() }
        return String(rest)
    }

    /// Split after ".", "!", "?" or "…" followed by a space or nothing.
    private func sentences(of text: String) -> [Substring] {
        var sentences: [Substring] = []
        var start = text.startIndex
        for index in text.indices where ".!?…".contains(text[index]) {
            let next = text.index(after: index)
            if next == text.endIndex || text[next].isWhitespace {
                sentences.append(text[start..<next])
                start = next
            }
        }
        if start < text.endIndex { sentences.append(text[start...]) }
        return sentences
    }
}

/// Words that are nothing but "stop" and "quiet", said any number of times.
/// Any "quiet" makes it quiet, which includes stopping.
enum Hush: Equatable {
    case stop, quiet

    init?(_ words: [String]) {
        guard !words.isEmpty, words.allSatisfy({ $0 == "stop" || $0 == "quiet" }) else { return nil }
        self = words.contains("quiet") ? .quiet : .stop
    }
}

/// "alex" for "alex's".
func withoutPossessive(_ word: String) -> String {
    word.hasSuffix("'s") || word.hasSuffix("\u{2019}s") ? String(word.dropLast(2)) : word
}

/// The words of `text` in lower case, without punctuation.
func words(_ text: some StringProtocol) -> [String] {
    text.lowercased()
        .split { !$0.isLetter && !$0.isNumber && $0 != "'" && $0 != "\u{2019}" }
        .map(String.init)
}
