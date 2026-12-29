import Foundation

/// Puts labels in the place of stored names, and names in the place of labels.
/// A name counts only as whole words, so "same" does not hold "sam", but in any
/// case, with or without its accents, and with an ending such as "'s".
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
        self.words = parts(of: words).map { $0.forms.last!.key }
        self.text = text
    }
}

/// So that "Mary Ann" is not taken for "Mary".
private func longestFirst(_ replacements: [Replacement]) -> [Replacement] {
    replacements.filter { !$0.words.isEmpty }.enumerated()
        .sorted { ($1.element.words.count, $0.offset) < ($0.element.words.count, $1.offset) }
        .map(\.element)
}

/// A word of a text, without the quotes around it.
private struct Part {
    let start: String.Index
    /// How it reads and where that ends: as written, then without its ending if it has one.
    var forms: [(key: String, end: String.Index)]
}

private let endings = ["'s", "'ll", "'d", "'ve", "'re", "'m"]

private func parts(of text: String) -> [Part] {
    text.split { !$0.isLetter && !$0.isNumber && !isApostrophe($0) }.compactMap { word in
        let word = withoutQuotes(word)
        guard !word.isEmpty else { return nil }
        var part = Part(start: word.startIndex, forms: [(key(word), word.endIndex)])
        for ending in endings where key(word.suffix(ending.count)) == ending {
            let bare = withoutQuotes(word.dropLast(ending.count))
            if !bare.isEmpty { part.forms.append((key(bare), bare.endIndex)) }
        }
        return part
    }
}

private func isApostrophe(_ character: Character) -> Bool { character == "'" || character == "\u{2019}" }

private func withoutQuotes(_ word: Substring) -> Substring {
    var word = word.drop(while: isApostrophe)
    while word.last.map(isApostrophe) == true { word.removeLast() }
    return word
}

/// The same for every way of writing a word.
private func key(_ word: Substring) -> String {
    word.replacing("\u{2019}", with: "'")
        .folding(options: [.caseInsensitive, .diacriticInsensitive, .widthInsensitive], locale: nil)
}

/// One pass, so that what was put in is not replaced in turn.
private func replacing(_ replacements: [Replacement], in text: String) -> String {
    guard !replacements.isEmpty else { return text }
    var result = "", rest = text.startIndex
    var parts = parts(of: text)[...]
    while let first = parts.first {
        guard let (replacement, end) = replacements.lazy.compactMap({ replacement in
            end(of: replacement.words, in: parts).map { (replacement, $0) }
        }).first else {
            parts.removeFirst()
            continue
        }
        result += text[rest..<first.start] + replacement.text
        rest = end
        parts.removeFirst(replacement.words.count)
    }
    return result + text[rest...]
}

/// Where `words` end if `parts` start with them.
private func end(of words: [String], in parts: ArraySlice<Part>) -> String.Index? {
    guard parts.count >= words.count else { return nil }
    var end: String.Index?
    for (word, part) in zip(words, parts) {
        guard let form = part.forms.first(where: { $0.key == word }) else { return nil }
        end = form.end
    }
    return end
}
