import Foundation

/// Puts labels in the place of stored names, and names in the place of labels.
/// A name counts only as whole words, so "same" does not hold "sam", but in any
/// case, with or without its accents, and with anything joined to it by an
/// apostrophe, such as "'s".
public struct NameMask: Sendable {
    private let labels, names: [Replacement]

    public init(voices: [Voice]) {
        labels = longestFirst(voices.flatMap { voice in
            ([voice.name] + voice.spellings).map { Replacement($0, by: voice.label) }
        })
        names = longestFirst(voices.map { Replacement($0.label, by: $0.name) })
    }

    /// `text` as others may see it: names and listed spellings become labels.
    public func outgoing(_ text: String) -> String { replacing(labels, in: text) }

    /// `text` as it is spoken here: labels become names.
    public func spoken(_ text: String) -> String { replacing(names, in: text) }
}

private struct Replacement: Sendable {
    let words: [String]
    let text: String

    init(_ words: String, by text: String) {
        var parts = parts(of: words)
        // Whoever listed "alex's" meant "alex".
        if parts.count > 1, parts.last!.key == "s", parts.last!.isJoined { parts.removeLast() }
        self.words = parts.map(\.key)
        self.text = text
    }
}

/// So that "Mary Ann" is not taken for "Mary".
private func longestFirst(_ replacements: [Replacement]) -> [Replacement] {
    replacements.filter { !$0.words.isEmpty }.enumerated()
        .sorted { ($1.element.words.count, $0.offset) < ($0.element.words.count, $1.offset) }
        .map(\.element)
}

/// Letters and numbers with nothing between them. "Alex's" is two parts.
private struct Part {
    let range: Range<String.Index>
    /// The same for every way of writing it: "soren" for "Søren".
    let key: String
    /// Whether only an apostrophe is between it and the part before.
    let isJoined: Bool

    /// Whether it is the end of a word like "I'd", and no name.
    var isEnding: Bool { isJoined && ["s", "ll", "d", "ve", "re", "m", "t"].contains(key) }
    /// Whether it makes "don't" of "don", which is another word.
    var isNegation: Bool { isJoined && (key == "t" || key == "ts") }
}

private func parts(of text: String) -> [Part] {
    var parts: [Part] = []
    for word in text.split(whereSeparator: { isApostrophe($0) || !$0.isLetter && !$0.isNumber }) {
        let between = parts.last.map { text[$0.range.upperBound..<word.startIndex] }
        let latin = word.applyingTransform(StringTransform("Latin-ASCII"), reverse: false) ?? String(word)
        parts.append(Part(
            range: word.startIndex..<word.endIndex,
            key: latin.folding(options: [.caseInsensitive, .diacriticInsensitive, .widthInsensitive], locale: nil),
            isJoined: between.map { $0.count == 1 && $0.allSatisfy(isApostrophe) } ?? false))
    }
    return parts
}

/// The last two count as letters in Unicode.
private func isApostrophe(_ character: Character) -> Bool { "'\u{2019}\u{2018}\u{2bc}\u{2bb}".contains(character) }

/// One pass, so that what was put in is not replaced in turn.
private func replacing(_ replacements: [Replacement], in text: String) -> String {
    guard !replacements.isEmpty else { return text }
    var result = "", rest = text.startIndex
    var parts = parts(of: text)[...]
    while let first = parts.first {
        guard !first.isEnding, let found = replacements.first(where: { starts(parts, with: $0.words) }) else {
            parts.removeFirst()
            continue
        }
        let name = parts.prefix(found.words.count)
        result += text[rest..<first.range.lowerBound] + found.text
        rest = name.last!.range.upperBound
        parts.removeFirst(name.count)
    }
    return result + text[rest...]
}

private func starts(_ parts: ArraySlice<Part>, with words: [String]) -> Bool {
    parts.lazy.map(\.key).starts(with: words) && parts.dropFirst(words.count).first?.isNegation != true
}
