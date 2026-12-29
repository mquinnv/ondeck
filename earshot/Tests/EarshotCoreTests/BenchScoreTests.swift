import Foundation
import Testing
@testable import EarshotCore

private let claude = WakeName(name: "Claude", aliases: [])

private func person(_ name: String, _ embedding: [Float]) -> Voice {
    Voice(name: name, label: name, spellings: [], embeddings: [embedding], model: "test", microphone: "test",
          owner: false)
}
private let voices = [person("alex", [1, 0, 0]), person("sam", [0, 1, 0])]

/// A sound at these cosine distances from the two voices.
private func at(alex: Float, sam: Float) -> [Float] {
    let x = 1 - alex, y = 1 - sam
    return [x, y, max(0, 1 - x * x - y * y).squareRoot()]
}
private let alex = at(alex: 0.1, sam: 0.9), sam = at(alex: 0.9, sam: 0.1), stranger = at(alex: 1, sam: 1)

private func piece(_ text: String, by voice: [Float], from start: Double, to end: Double,
                   speech: Double? = nil, toGate: Double = 1) -> HeardPiece {
    HeardPiece(text: text, whole: voice, windows: [], start: start, end: end,
               speechSeconds: speech ?? end - start, toGate: toGate)
}

/// Lines of one kind, five seconds apart.
private func lines(_ kinds: [LineKind]) -> [ShownLine] {
    kinds.indices.map { ShownLine(number: $0 + 1, kind: kinds[$0], shown: Double($0) * 5) }
}

/// One piece for each of `count` calls, each two seconds long.
private func calls(_ count: Int, by voice: [Float], toGate: Double = 1) -> [HeardPiece] {
    (0..<count).map { piece("Claude, where next?", by: voice, from: Double($0) * 5 + 1, to: Double($0) * 5 + 3,
                            toGate: toGate) }
}

private func take(_ speaker: String, _ kinds: [LineKind], _ pieces: [HeardPiece]) -> BenchTake {
    BenchTake(speaker: speaker, lines: lines(kinds), pieces: pieces)
}

/// Ten sentences that mention the agent, as they come up in five minutes of talk.
private let mentions = (0..<10).map { ShownLine(number: $0 + 1, kind: .mention, shown: Double(15 + $0 * 28)) }

private let sentences = [
    "I asked Claude about the red kettle.", "We told Claude to paint seven boats.", "Did Claude find your lost gloves?",
    "Maybe Claude likes cold soup.", "He sent Claude a photo of the garden.", "Why would Claude count sheep all night?",
    "They showed Claude an empty box.", "She thinks Claude's hat looks silly.", "Nobody gave Claude the train ticket.",
    "I left Claude on the kitchen table.",
]

/// The first `count` of them read out.
private func readOut(_ count: Int) -> [HeardPiece] {
    zip(mentions, sentences).prefix(count).map { line, sentence in
        piece(sentence, by: alex, from: line.shown + 1, to: line.shown + 3)
    }
}

private func result(_ takes: [BenchTake], talk: [HeardPiece] = readOut(10)) -> BenchResult {
    scoreBench(takes, talk: BenchTalk(lines: mentions, sentences: sentences, pieces: talk), voices: voices, name: claude,
               match: MatchConfig())
}

@Suite struct PassMarkTests {
    private func score(lines: Int = 100, right: Int = 95, wrongPerson: Int = 1, noticed: Int = 95,
                       falseWakes: Int? = 0, medianToGate: Double = 1.5) -> BenchScore {
        BenchScore(lines: lines, right: right, wrongPerson: wrongPerson, noticed: noticed, falseWakes: falseWakes,
                   medianToGate: medianToGate)
    }

    @Test func thePassMarksThemselvesPass() {
        #expect(passes(score()))
    }

    @Test func anyOneWorseFails() {
        #expect(!passes(score(lines: 99)))
        #expect(!passes(score(right: 94)))
        #expect(!passes(score(wrongPerson: 2)))
        #expect(!passes(score(noticed: 94)))
        #expect(!passes(score(falseWakes: 1)))
        #expect(!passes(score(falseWakes: nil)))
        #expect(!passes(score(medianToGate: 1.51)))
        #expect(!passes(score(medianToGate: .infinity)))
    }
}

@Suite struct LineAttributionTests {
    private let shown = lines([.call, .call, .call])

    @Test(arguments: [
        (0.0, 0), (4.9, 0),
        // Nobody reads a line out the moment it appears: this is still the one before.
        (5.0, 0), (5.2, 0),
        (5.3, 1), (9, 1), (10.3, 2), (100, 2),
    ])
    func aTimeBelongsToTheLineOnScreen(time: Double, index: Int) {
        #expect(lineIndex(at: time, in: shown) == index)
    }

    @Test func beforeTheFirstLineThereIsNone() {
        let late = [ShownLine(number: 1, kind: .call, shown: 5)]
        #expect(lineIndex(at: 4.9, in: late) == nil)
        #expect(lineIndex(at: 5, in: late) == 0)
        #expect(lineIndex(at: 5, in: []) == nil)
    }

    @Test func aPieceThatFinishesLateBelongsToTheLineItBeganIn() {
        let found = result([take("alex", [.stop, .quiet], [piece("Claude, stop.", by: alex, from: 4, to: 6)])])
        #expect(found.people[0].stops == Tally(heard: 1, of: 1))
        #expect(found.people[0].quiets == Tally(heard: 0, of: 1))
        #expect(found.people[0].overTwoLines == 1)
        #expect(found.people[0].linesByPieces == [0: 1, 1: 1])
    }

    @Test func piecesDuringTheCountdownBelongToNoLine() {
        let take = BenchTake(speaker: "alex", lines: [ShownLine(number: 1, kind: .stop, shown: 5)],
                             pieces: [piece("Claude, stop.", by: alex, from: 1, to: 2)])
        #expect(result([take]).people[0].stops == Tally(heard: 0, of: 1))
        #expect(result([take]).people[0].linesByPieces == [0: 1])
    }
}

@Suite struct BenchResultTests {
    /// Sixty calls each. The first ten of each only choose the settings.
    private func both(talk: [HeardPiece] = readOut(10), _ change: (inout [HeardPiece]) -> Void) -> BenchResult {
        var pieces = calls(60, by: alex)
        change(&pieces)
        return result([take("alex", Array(repeating: .call, count: 60), pieces),
                       take("sam", Array(repeating: .call, count: 60), calls(60, by: sam))], talk: talk)
    }

    @Test func aPerfectRecordingScoresFull() {
        let found = both { _ in }
        #expect(found.score == BenchScore(lines: 100, right: 100, wrongPerson: 0, noticed: 100, falseWakes: 0,
                                          medianToGate: 1))
        #expect(passes(found.score))
    }

    /// Without speech there was nothing to wake it by mistake.
    @Test(arguments: [(0, false), (7, false), (8, true), (10, true)])
    func falseWakesNeedEightMentionsHeard(count: Int, isMeasured: Bool) {
        let found = both(talk: readOut(count)) { _ in }
        #expect(found.mentions == Tally(heard: count, of: 10))
        #expect(found.score.falseWakes == (isMeasured ? 0 : nil))
        #expect(passes(found.score) == isMeasured)
    }

    @Test func otherTalkInEveryWindowIsNoMention() {
        let chat = mentions.map {
            piece("I think it was the one on the left, or is that a door?", by: alex, from: $0.shown + 1, to: $0.shown + 8)
        }
        let found = both(talk: chat) { _ in }
        #expect(found.mentions == Tally(heard: 0, of: 10))
        #expect(found.score.falseWakes == nil)
        #expect(!passes(found.score))
    }

    /// Whether the first sentence counts as heard. It is on screen from 15 to 25.
    private func isHeard(_ pieces: (text: String, from: Double, to: Double)...) -> Bool {
        both(talk: pieces.map { piece($0.text, by: alex, from: $0.from, to: $0.to) }) { _ in }.mentions.heard == 1
    }

    @Test func aMentionCountsByHalfOfItsOwnWords() {
        #expect(isHeard(("I asked cloud about the red kettle.", 16, 18)))
        #expect(isHeard(("i ASKED clawed, about the... red cattle", 16, 18)))
        // "asked", "red" and "kettle" count, so one is too few, and the common words add nothing.
        #expect(!isHeard(("I asked Claude about the.", 16, 18)))
        #expect(!isHeard(("Red, red, red.", 16, 18)))
        #expect(!isHeard(("", 16, 18)))
    }

    @Test func aMentionCanBeInSeveralPiecesOrBeReadLate() {
        #expect(isHeard(("I asked Claude", 16, 17), ("about the red one.", 18, 20)))
        #expect(isHeard(("Look at that. I asked Claude about the red kettle.", 10, 18)))
        #expect(isHeard(("I asked Claude about the red kettle.", 24, 28)))
        #expect(!isHeard(("I asked Claude about the red kettle.", 26, 28)))
        #expect(!isHeard(("I asked Claude about the red kettle.", 11, 14)))
    }

    @Test func aMentionInTheWindowOfAnotherCountsForNeither() {
        #expect(!isHeard(("I asked Claude about the red kettle.", 44, 46)))
    }

    @Test func wordsThatCount() {
        #expect(countedWords(in: "I'll ask Claude's sister, the tall sister.", name: claude) == ["ask", "sister", "tall"])
        // Unless nothing else is left.
        #expect(countedWords(in: "It is Claude\u{2019}s.", name: claude) == ["it", "is"])
    }

    @Test func theFirstTenLinesAreNotScored() {
        let found = both { $0.removeFirst(10) }
        #expect(found.score.lines == 100)
        #expect(found.score.noticed == 100)
    }

    @Test func aLineNobodyHeardIsNeitherNoticedNorRight() {
        let found = both { $0.removeLast(3) }
        #expect(found.score.noticed == 97)
        #expect(found.score.right == 97)
        #expect(found.score.wrongPerson == 0)
        #expect(found.people[0].noticed == 47)
        #expect(found.people[1].noticed == 50)
    }

    @Test func theOtherPersonIsWrongAndAStrangerIsNeither() {
        let found = both {
            $0[20] = piece("Claude, where next?", by: sam, from: 101, to: 103)
            $0[21] = piece("Claude, where next?", by: stranger, from: 106, to: 108)
        }
        #expect(found.score.right == 98)
        #expect(found.score.wrongPerson == 1)
        // A stranger's call gets the low tone, so it was not noticed as a call.
        #expect(found.score.noticed == 99)
        #expect(found.people[0].right == 48)
        #expect(found.people[0].wrongPerson == 1)
    }

    @Test func anUnsureVoiceIsNeitherRightNorWrong() {
        let found = both { $0[20] = piece("Claude.", by: sam, from: 101, to: 101.5) }
        #expect(found.score.noticed == 100)
        #expect(found.score.right == 99)
        #expect(found.score.wrongPerson == 0)
    }

    @Test func theCallDecidesWhoItWasNotTheNameBeforeIt() {
        let found = both {
            $0[20] = piece("Claude.", by: alex, from: 101, to: 101.5)
            $0.insert(piece("Where next?", by: alex, from: 102.2, to: 104, toGate: 2), at: 21)
        }
        #expect(found.score.noticed == 100)
        #expect(found.score.right == 100)
        #expect(found.people[0].linesByPieces == [1: 59, 2: 1])
    }

    @Test func withoutACallTheLongestPieceDecidesWhoItWas() {
        let found = both {
            $0[20] = piece("Where next?", by: sam, from: 101, to: 102.5)
            $0.insert(piece("Or not?", by: alex, from: 103, to: 104.2), at: 21)
        }
        #expect(found.score.noticed == 99)
        #expect(found.score.wrongPerson == 1)
        #expect(found.score.right == 99)
    }

    /// The gate has a memory. "Claude." in one line must not make a call of the
    /// next, nor "quiet" silence it.
    @Test func linesDoNotAffectEachOther() {
        let found = both {
            $0[20] = piece("Claude.", by: alex, from: 103, to: 104.5)
            $0[21] = piece("where next?", by: alex, from: 106, to: 108)
            $0[22] = piece("Claude, quiet.", by: alex, from: 111, to: 113)
        }
        // 21 has no name in it, and 22 is a command and not a call.
        #expect(found.score.noticed == 98)
        #expect(found.score.right == 100)
    }

    @Test func theMedianIsOverNoticedLines() {
        let found = result([
            take("alex", Array(repeating: .call, count: 14), calls(10, by: alex, toGate: 50) + [
                piece("Claude, one?", by: alex, from: 51, to: 53, toGate: 1),
                piece("Claude, two?", by: alex, from: 56, to: 58, toGate: 3),
                piece("Claude, three?", by: alex, from: 61, to: 63, toGate: 2),
                piece("four?", by: alex, from: 66, to: 68, toGate: 90),
            ]),
        ])
        #expect(found.score.medianToGate == 2)
        let even = result([take("alex", Array(repeating: .call, count: 12), calls(10, by: alex) + [
            piece("Claude, one?", by: alex, from: 51, to: 53, toGate: 1),
            piece("Claude, two?", by: alex, from: 56, to: 58, toGate: 2),
        ])])
        #expect(even.score.medianToGate == 1.5)
    }

    @Test func nothingNoticedHasNoMedianAndFails() {
        let found = result([take("alex", Array(repeating: .call, count: 110), [])])
        #expect(found.score.lines == 100)
        #expect(found.score.medianToGate == .infinity)
        #expect(!passes(found.score))
    }

    @Test func commandsAreCountedApart() {
        let kinds: [LineKind] = Array(repeating: .call, count: 11) + [.stop, .quiet, .stop, .quiet]
        let found = result([take("alex", kinds, calls(11, by: alex) + [
            // Anyone may stop it, so the voice does not matter.
            piece("Claude, stop.", by: stranger, from: 56, to: 57),
            piece("Claude, quiet.", by: alex, from: 61, to: 62),
            piece("Claude, top.", by: alex, from: 66, to: 67),
            piece("Claude, stop.", by: alex, from: 71, to: 72),
        ])])
        #expect(found.score.lines == 1)
        #expect(found.people[0].stops == Tally(heard: 1, of: 2))
        #expect(found.people[0].quiets == Tally(heard: 1, of: 2))
    }

    @Test func anythingButTheToneInOrdinaryTalkIsAFalseWake() {
        let kinds = Array(repeating: LineKind.call, count: 11)
        let found = result([take("alex", kinds, calls(11, by: alex))], talk: readOut(10) + [
            piece("I told Claude about it.", by: alex, from: 1, to: 3),
            piece("Claude, quiet.", by: stranger, from: 5, to: 6),
            // Not hidden by the "quiet" before it.
            piece("Claude, look at that.", by: sam, from: 8, to: 10),
            piece("Claude.", by: alex, from: 12, to: 13.5),
            piece("Look at that.", by: alex, from: 14, to: 16),
            piece("Claude, look at that.", by: stranger, from: 18, to: 20),
        ])
        #expect(found.score.falseWakes == 3)
        #expect(found.tonesInTalk == 1)
        #expect(found.piecesInTalk == 16)
        #expect(!passes(found.score))
    }
}

@Suite struct SettingChoiceTests {
    /// Ten calls by alex, each at these distances from the two voices.
    private func chosen(_ distances: [(alex: Float, sam: Float)]) -> MatchConfig {
        let pieces = distances.enumerated().map { index, distance in
            piece("Claude, where next?", by: at(alex: distance.alex, sam: distance.sam),
                  from: Double(index) * 5 + 1, to: Double(index) * 5 + 3)
        }
        return result([take("alex", Array(repeating: .call, count: pieces.count), pieces)]).match
    }

    private func close(_ a: Float, _ b: Float) -> Bool { abs(a - b) < 0.001 }

    @Test func whenAllDoAsWellTheMiddleIsTaken() {
        let match = chosen([(0.1, 0.9)])
        #expect(close(match.maxDistance, 0.50))
        #expect(match.margin > 0.115 && match.margin < 0.135)
    }

    @Test func theMiddleIsThatOfTheRangeThatTies() {
        // Right from 0.40 up, so 0.40 to 0.70 tie.
        #expect(close(chosen([(0.1, 0.9), (0.395, 0.9)]).maxDistance, 0.55))
    }

    @Test func rightPersonNeedsASmallEnoughMargin() {
        // Right only with a margin of 0.08 or less.
        let margin = chosen([(0.3, 0.385)]).margin
        #expect(margin >= 0.06 && margin <= 0.07)
    }

    @Test func aWrongPersonCountsForMoreThanManyRight() {
        // Three lines need a distance of 0.60, but from 0.45 one goes to sam.
        let match = chosen([(0.595, 0.9), (0.595, 0.9), (0.595, 0.9), (0.9, 0.445)])
        #expect(match.maxDistance < 0.445)
    }

    @Test func everythingElseIsLeftAsConfigured() {
        var base = MatchConfig()
        base.minSpeech = 0.7
        base.unsureExtra = 0.2
        let take = take("alex", [.call], calls(1, by: alex))
        let match = scoreBench([take], talk: BenchTalk(lines: [], sentences: [], pieces: []), voices: voices, name: claude, match: base).match
        #expect(match.minSpeech == 0.7)
        #expect(match.unsureExtra == 0.2)
    }

    @Test func linesAfterTheTenthDoNotCount() {
        let first = Array(repeating: (alex: Float(0.1), sam: Float(0.9)), count: 10)
        #expect(chosen(first + [(0.9, 0.35)]) == chosen(first))
    }
}
