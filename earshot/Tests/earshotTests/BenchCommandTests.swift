import Darwin
import EarshotAudio
@testable import EarshotCore
import Foundation
import Synchronization
import Testing
@testable import earshot

private func voice(_ name: String, _ label: String, model: String = "m", microphone: String = "mic",
                   owner: Bool = false) -> Voice {
    Voice(name: name, label: label, spellings: [], embeddings: [[1]], model: model, microphone: microphone,
          owner: owner)
}

/// Whether a stored name is in `text`, as a word: "same" does not hold "sam".
private func holdsAName(_ text: String) -> Bool {
    !Set(text.lowercased().split { !$0.isLetter }).isDisjoint(with: ["alex", "sam"])
}

/// Quiet sound in parts of half a second, as a microphone would give it.
private func sound(seconds: Int, failing: MicrophoneError? = nil) -> AsyncThrowingStream<[Float], any Error> {
    let (stream, continuation) = AsyncThrowingStream<[Float], any Error>.makeStream()
    for _ in 0..<(seconds * 2) { continuation.yield([Float](repeating: 0.1, count: 8000)) }
    continuation.finish(throwing: failing)
    return stream
}

/// A place for a recording that is gone again after `body`.
private func withPlace(_ body: (URL) async throws -> Void) async throws {
    let place = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
    defer { try? FileManager.default.removeItem(at: place) }
    try await body(place)
}

private func exists(_ url: URL) -> Bool { FileManager.default.fileExists(atPath: url.path) }

@Suite struct BenchArgumentsTests {
    @Test func commands() throws {
        #expect(try BenchArguments(["record", "a"]) == .record(folder: "a", hey: false))
        #expect(try BenchArguments(["record", "a", "--hey"]) == .record(folder: "a", hey: true))
        #expect(try BenchArguments(["record", "--hey", "a"]) == .record(folder: "a", hey: true))
        #expect(try BenchArguments(["score", "a"]) == .score(folder: "a"))
        #expect(try BenchArguments(["delete", "a"]) == .delete(folder: "a"))
    }

    @Test(arguments: [[], ["record"], ["record", "--hey"], ["record", ""], ["record", "a", "b"], ["record", "a", "--what"],
                      ["score"], ["score", "a", "--hey"], ["delete", "a", "--hey"], ["play", "a"], ["a"]])
    func anythingElseIsRefused(arguments: [String]) {
        #expect(throws: CommandError.usage) { try BenchArguments(arguments) }
    }
}

@Suite struct TakePlanTests {
    @Test func aLineComesEveryFiveSeconds() {
        let lines = BenchLines.calls(person: 0, hey: false)
        let plan = TakePlan.reading(lines, by: "Player One")
        let shown = plan.cues.filter { $0.kind != nil }
        #expect(shown.map(\.at) == (1...70).map { Double($0) * 5 })
        #expect(shown.map(\.kind) == lines.map(\.kind))
        #expect(zip(shown, lines).allSatisfy { $0.text.hasPrefix("Player One, ") && $0.text.hasSuffix($1.text) })
        #expect(plan.end == 357)
    }

    @Test func tenSentencesAreSpreadOverFiveMinutesOfTalk() {
        let plan = TakePlan.talk(BenchLines.mentions, labels: ["Player One", "Player Two"])
        let shown = plan.cues.filter { $0.kind == .mention }
        #expect(shown.map(\.at) == (0..<10).map { Double(15 + $0 * 28) })
        #expect(zip(shown, BenchLines.mentions).allSatisfy { $0.text.hasSuffix($1) })
        #expect(shown[0].text.contains("Player One, read") && shown[1].text.contains("Player Two, read"))
        #expect(plan.cues[0].text.hasSuffix("5:00 left"))
        #expect(plan.cues[299].text.hasSuffix("0:01 left"))
        #expect(plan.end == 300)
    }
}

@Suite struct BenchRecorderTests {
    private func recorder(_ folder: BenchFolder, sounds: [AsyncThrowingStream<[Float], any Error>],
                          log: @escaping (String) -> Void = { _ in }) -> BenchRecorder {
        var sounds = sounds[...]
        return BenchRecorder(folder: folder) {
            log("on")
            return sounds.removeFirst()
        } stopListening: {
            log("off")
        } waitForReturn: {
            log("return")
        } show: { log($0) }
    }

    private let people = [voice("alex", "Player One"), voice("sam", "Player Two")]

    @Test func threeTakesWithTimesOnTheClockOfTheSound() async throws {
        try await withPlace { place in
            var log: [String] = []
            let folder = try BenchFolder(creating: place, hey: true)
            try await recorder(folder, sounds: [sound(seconds: 400), sound(seconds: 400), sound(seconds: 400)]) {
                log.append($0)
            }.record(people, hey: true)

            #expect(log.filter { ["on", "off", "return"].contains($0) }
                == ["return", "on", "off", "return", "on", "off", "return", "on", "off"])
            #expect(log.contains { $0.hasPrefix("Player One, ") && $0.contains("Hey Claude, ") })
            #expect(!log.contains(where: holdsAName))
            let info = try BenchFolder.info(in: place)
            let (readings, talk) = try info.finished()
            #expect(info.hey)
            #expect(readings.map(\.label) == ["Player One", "Player Two"])
            for reading in readings {
                #expect(reading.lines.map(\.number) == Array(1...70))
                #expect(reading.lines.map(\.shown) == (1...70).map { Double($0) * 5 })
                let count = try readSound(place.appending(path: reading.file)).count
                #expect(count == 357 * 16_000)
            }
            #expect(talk.lines.map(\.kind) == Array(repeating: .mention, count: 10))

            // Nothing that was read, and nobody's name.
            let text = try String(contentsOf: place.appending(path: BenchFolder.infoName), encoding: .utf8)
            for word in ["alex", "sam", "Claude", "where"] { #expect(!text.contains(word)) }
        }
    }

    @Test func aLineIsTimedByWhenItWasReallyShown() async throws {
        try await withPlace { place in
            let folder = try BenchFolder(creating: place, hey: false)
            let (stream, continuation) = AsyncStream<[Float]>.makeStream()
            for _ in 0..<4 { continuation.yield([Float](repeating: 0, count: 11_200)) }
            let plan = TakePlan(cues: [.init(at: 0, text: "ready"), .init(at: 1, text: "one", kind: .call),
                                       .init(at: 2, text: "two", kind: .stop)], end: 2.5)
            var shown: [String] = []
            let lines = try await recordTake(plan, from: stream, into: folder.makeSoundFile("person-1.wav")) {
                shown.append($0)
            }
            #expect(shown == ["ready", "one", "two"])
            #expect(lines == [ShownLine(number: 1, kind: .call, shown: 1.4), ShownLine(number: 2, kind: .stop, shown: 2.1)])
        }
    }

    @Test func aMicrophoneThatStopsLeavesNothingBehind() async throws {
        try await withPlace { place in
            var log: [String] = []
            let folder = try BenchFolder(creating: place, hey: false)
            let recorder = recorder(folder, sounds: [sound(seconds: 400), sound(seconds: 20, failing: .lost)]) {
                log.append($0)
            }
            await #expect(throws: MicrophoneError.lost) { try await recorder.record(people, hey: false) }
            #expect(!exists(place))
            #expect(log.suffix(2) == ["off", "Stopped. What was recorded is deleted."])
        }
    }

    @Test func soundThatEndsEarlyIsAnErrorToo() async throws {
        try await withPlace { place in
            let recorder = recorder(try BenchFolder(creating: place, hey: false), sounds: [sound(seconds: 20)])
            await #expect(throws: BenchError.soundEnded) { try await recorder.record(people, hey: false) }
            #expect(!exists(place))
        }
    }

    @Test func withoutAnOwnerTheOrderOfEnrollingSaysWhoIsWho() {
        let text = notice(for: people, folder: URL(filePath: "/x/test"))
        #expect(text.contains("Player One was enrolled first, and Player Two second"))
        #expect(!holdsAName(text))
    }

    /// Control-Z would leave the microphone's sound waiting, and is ignored.
    @Test func aSignalDeletesWhatWasWritten() async throws {
        try await withPlace { place in
            let folder = try BenchFolder(creating: place, hey: false)
            try folder.makeSoundFile("person-1.wav").add([1, 2, 3])
            let (said, continuation) = AsyncStream<String>.makeStream()
            let restore = onInterruption { continuation.yield(discard(folder)) }
            defer { restore() }
            kill(getpid(), SIGTSTP)
            kill(getpid(), SIGQUIT)
            #expect(await said.first { _ in true } == "Stopped. What was recorded is deleted.")
            #expect(!exists(place))
        }
    }

    @Test func onlyATypedYesAgrees() {
        #expect(isYes("yes") && isYes(" YES "))
        for answer in [nil, "", "y", "no", "yes please"] { #expect(!isYes(answer)) }
    }

    @Test func theNoticeSaysWhatWhereAndHowToDelete() {
        let text = notice(for: [voice("sam", "Guide"), voice("alex", "Player One", owner: true)],
                          folder: URL(filePath: "/x/test"))
        #expect(!holdsAName(text))
        for part in ["Player One is the one enrolled with --owner", "Guide is the other person",
                     "Guide reads 70", "Player One reads 70", "cannot detect", "17 minutes", "Kept in: /x/test", "earshot bench delete \"/x/test\"", "Control-C"] {
            #expect(text.contains(part))
        }
    }
}

@Suite struct BenchScoringTests {
    private struct LoudIsSpeech: SpeechDetector {
        let chunkSize = 4000
        func isSpeech(_ chunk: [Float]) async throws -> Bool { chunk[0] != 0 }
    }

    /// Counts how often it is asked.
    private final class Engine: Embedder, Transcriber {
        let model = "m"
        let embedded = Mutex(0), transcribed = Mutex(0)
        func embed(_ samples: [Float]) async throws -> [Float] {
            embedded.withLock { $0 += 1 }
            return [samples.max() ?? 0]
        }
        func transcribe(_ samples: [Float], words: [String]) async throws -> String {
            transcribed.withLock { $0 += 1 }
            try await Task.sleep(for: .milliseconds(50))
            return "heard \(words)"
        }
    }

    @Test func eachPieceIsHeardOnceWithItsTime() async throws {
        func part(_ value: Float, _ seconds: Double) -> [Float] {
            [Float](repeating: value, count: Int(seconds * 16_000))
        }
        let engine = Engine()
        // The second piece is still going when the sound ends.
        let pieces = try await hear(part(0, 1) + part(1, 2) + part(0, 1) + part(2, 3.5), detector: LoudIsSpeech(),
                                    embedder: engine, transcriber: engine, words: ["x"])
        #expect(pieces.map(\.start) == [1, 4])
        #expect(pieces.map(\.end) == [3, 7.5])
        #expect(pieces.map(\.speechSeconds) == [2, 3.5])
        #expect(pieces.map(\.whole) == [[1], [2]])
        #expect(pieces.map(\.windows.count) == [0, 3])
        #expect(pieces[0].text == "heard [\"x\"]")
        #expect(engine.transcribed.withLock { $0 } == 2)
        #expect(engine.embedded.withLock { $0 } == 5)
        // Three chunks of a quarter of a second, one more that the end may have come sooner, and the work.
        #expect(pieces.allSatisfy { $0.toGate >= 1.05 })
    }

    @Test func voicesAreFoundByLabelAndLoseTheirNames() throws {
        let stored = [voice("sam", "Two"), voice("alex", "One"), voice("kit", "Three", microphone: "other"),
                      voice("ash", "Four", model: "old")]
        let found = try voices(labelled: ["One", "Two"], among: stored, model: "m")
        #expect(found.map(\.name) == ["One", "Two"])
        for labels in [["One", "Five"], ["One", "Three"], ["One", "Four"]] {
            #expect(throws: BenchError.voicesChanged) { try voices(labelled: labels, among: stored, model: "m") }
        }
    }

    private func result(right: Int = 97, falseWakes: Int? = 0) -> BenchResult {
        let person = PersonResult(speaker: "Player One", lines: 50, right: 48, wrongPerson: 0, noticed: 49,
                                  stops: Tally(heard: 4, of: 5), quiets: Tally(heard: 3, of: 5),
                                  linesByPieces: [2: 1, 1: 69], overTwoLines: 2)
        var match = MatchConfig()
        match.maxDistance = 0.42
        return BenchResult(score: BenchScore(lines: 100, right: right, wrongPerson: 0, noticed: 98, falseWakes: falseWakes,
                                             medianToGate: 1.234),
                           match: match, people: [person], mentions: Tally(heard: falseWakes == nil ? 7 : 9, of: 10),
                           piecesInTalk: 80, tonesInTalk: 6)
    }

    @Test func theReportHoldsEachMeasureWithItsMark() {
        let text = report(result(), chunk: 0.256, load: 3, processors: 8)
        for line in [
            "Settings: distance 0.42, margin 0.10",
            "Right person                97 of 100     at least 95     pass",
            "Median seconds to answer    1.23          at most 1.50    pass",
            "The room test PASSED.",
            "\"Stop\" obeyed 4 of 5, \"quiet\" 3 of 5",
            "Lines by number of pieces: 69 with 1, 1 with 2",
            "Pieces that ran over two lines: 2",
            "Mentions heard: 9 of 10",
            "0.26 s is added",
            "Pieces: 80. \"Didn't catch that\" tones: 6",
            "takes 0.77 s",
        ] {
            #expect(text.contains(line), "\(line)")
        }
        #expect(!text.contains("WARNING"))
    }

    @Test func talkThatWasNotHeardIsNotAPass() {
        let text = report(result(falseWakes: nil), chunk: 0.256, load: 3, processors: 8)
        #expect(text.contains("Woke during ordinary talk   not measured  0               FAIL"))
        #expect(text.contains("Mentions heard: 7 of 10"))
        #expect(text.contains("at least 8"))
        #expect(text.contains("The room test FAILED."))
    }

    @Test func aFailureAndABusyMacAreSaid() {
        let text = report(result(right: 94), chunk: 0.256, load: 9, processors: 8)
        #expect(text.contains("Right person                94 of 100     at least 95     FAIL"))
        #expect(text.contains("The room test FAILED."))
        #expect(text.contains("WARNING"))
    }
}
