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
    /// "cloud", when it is heard for "Claude" without being a listed alias.
    private let soundalike: String?
    private let heyOnly: Bool

    private static let greetings = ["hey", "okay", "ok"]
    /// After the name, with nothing between, these make it talk about Claude.
    private static let aboutIt: Set = ["code", "said", "says", "thinks", "was"]

    public init(name: String, aliases: [String], heyOnly: Bool = false) {
        let listed = ([name] + aliases).map { $0.lowercased() }
        soundalike = listed[0] == "claude" && !listed.contains("cloud") ? "cloud" : nil
        spellings = listed + (soundalike.map { [$0] } ?? [])
        self.heyOnly = heyOnly
    }

    public func parse(_ text: String) -> Address {
        let sentences = sentences(of: text)
        for (index, sentence) in sentences.enumerated() {
            guard let start = endOfName(in: sentence) else { continue }
            // A later "stop" or "quiet" wins: it can only make the agent quieter.
            let later = sentences[(index + 1)...].compactMap(command)
            if !later.isEmpty {
                let all = [command(sentence)].compactMap { $0 } + later
                return .called(all.first { words($0) == ["quiet"] } ?? later[0])
            }
            let rest = afterPunctuation(text[start...])
            return words(rest).isEmpty ? .nameOnly : .called(rest)
        }
        return .none
    }

    /// What follows the name, if the sentence is a call to stop or be quiet.
    private func command(_ sentence: Substring) -> String? {
        guard let start = endOfName(in: sentence) else { return nil }
        let rest = afterPunctuation(sentence[start...])
        return [["stop"], ["quiet"]].contains(words(rest)) ? rest : nil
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
               let next = words(after).first, Self.aboutIt.contains(next),
               after.drop(while: \.isWhitespace).first?.isLetter == true {
                continue
            }
            // "cloud" is an ordinary word: it needs a greeting before or a pause after.
            if spelling == soundalike, !greeted,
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

/// The words of `text` in lower case, without punctuation.
func words(_ text: some StringProtocol) -> [String] {
    text.lowercased()
        .split { !$0.isLetter && !$0.isNumber && $0 != "'" && $0 != "\u{2019}" }
        .map(String.init)
}
