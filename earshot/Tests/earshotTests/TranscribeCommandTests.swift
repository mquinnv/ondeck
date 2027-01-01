import Darwin
import EarshotAudio
import EarshotCore
import Foundation
import Synchronization
import Testing
@testable import earshot

/// Every sample of a press has one value here, which says what the fakes make of it.
private func press(_ value: Int16, samples: Int = 8000) -> Data {
    var data = Data()
    for _ in 0..<samples { withUnsafeBytes(of: value.littleEndian) { data.append(contentsOf: $0) } }
    return data
}

private func request(_ sound: Data) -> Data {
    withUnsafeBytes(of: UInt32(sound.count).bigEndian) { Data($0) } + sound
}

private func voice(_ name: String, _ label: String, spellings: [String] = []) -> Voice {
    Voice(name: name, label: label, spellings: spellings, embeddings: [], model: "", microphone: "", owner: false)
}

private struct Leak: Error, CustomStringConvertible { let description = "secret" }

/// How likely the fake detector finds speech in a sample. In any other it is sure.
private let likelihoods: [Int16: Float] = [0: 0, 5: 0.05, 6: 0.2]

/// Hears `says[value]` for the first sample that is not quiet.
private final class Fakes: Sendable {
    let heard = Mutex<[[Float]]>([])
    let says: [Int16: String]

    let onlyAfterMoreQuiet: Bool

    init(_ says: [Int16: String] = [:], onlyAfterMoreQuiet: Bool = false) {
        self.says = says
        self.onlyAfterMoreQuiet = onlyAfterMoreQuiet
    }

    var engines: PressEngines {
        PressEngines(chunkSize: 1000) { samples in
            stride(from: 0, to: samples.count, by: 1000).map { start in
                samples[start..<min(start + 1000, samples.count)].map { likelihoods[Int16($0 * 32768)] ?? 1 }.max()!
            }
        } transcribe: { [self] samples in
            heard.withLock { $0.append(samples) }
            guard let text = says[Int16((samples.first { $0 != 0 } ?? 0) * 32768)] else { throw Leak() }
            return onlyAfterMoreQuiet && samples.prefix(32000).contains { $0 != 0 } ? "" : text
        }
    }
}

/// What the command writes for `parts`, each written by itself, and how it ended.
private func run(_ parts: [Data], _ fakes: Fakes,
                 voices: @escaping @Sendable () throws -> [Voice] = { [] }) async -> (lines: [String], error: (any Error)?) {
    let input = Pipe(), output = Pipe()
    _ = fcntl(input.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
    Thread.detachNewThread {
        for part in parts {
            try? input.fileHandleForWriting.write(contentsOf: part)
            if parts.count > 2 { usleep(2000) }
        }
        try? input.fileHandleForWriting.close()
    }
    var failure: (any Error)?
    do {
        try await answerPresses(from: input.fileHandleForReading.fileDescriptor,
                                to: output.fileHandleForWriting.fileDescriptor, engines: fakes.engines, voices: voices)
    } catch {
        failure = error
    }
    try? input.fileHandleForReading.close()
    try? output.fileHandleForWriting.close()
    let text = String(decoding: output.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
    #expect(text.isEmpty || text.hasSuffix("\n"))
    return (text.split(separator: "\n").map(String.init), failure)
}

private let ready = #"{"ready":true}"#

@Suite struct TranscribeCommandTests {
    @Test func itSaysReadyAndEndsWithTheInput() async {
        let (lines, error) = await run([], Fakes())
        #expect(lines == [ready])
        #expect(error == nil)
    }

    @Test func requestsAreAnsweredInOrder() async {
        let fakes = Fakes([1: "First.", 2: "Second \"one\"\n{\"ready\":true}"])
        let (lines, error) = await run([request(press(1)) + request(press(2)) + request(press(1))], fakes)
        #expect(lines == [ready, #"{"text":"First."}"#, #"{"text":"Second \"one\"\n{\"ready\":true}"}"#,
                          #"{"text":"First."}"#])
        #expect(error == nil)
    }

    @Test func aRequestMayComeInAnyParts() async {
        let whole = request(press(1, samples: 4800)) + request(press(2, samples: 4800))
        let cuts = [0, 1, 3, 4, 5, 9000, 9604, 9606, 15001, whole.count]
        let (lines, error) = await run(zip(cuts, cuts.dropFirst()).map { whole[$0..<$1] }, Fakes([1: "a", 2: "b"]))
        #expect(lines == [ready, #"{"text":"a"}"#, #"{"text":"b"}"#])
        #expect(error == nil)
    }

    @Test func samplesAreLittleEndianAndComplete() async {
        let fakes = Fakes([1: "a"])
        var sound = press(1, samples: 4800)
        sound.replaceSubrange((sound.count - 4)..., with: [0x00, 0x80, 0xff, 0x7f])
        _ = await run([request(sound)], fakes)
        let heard = fakes.heard.withLock { $0 }
        // With a second of quiet on each side.
        #expect(heard.count == 1 && heard[0].count == 4800 + 32000)
        #expect(heard[0][16000] == 1 / 32768 && heard[0][20798..<20800] == [-1, 32767 / 32768])
    }

    @Test(arguments: [1, 9601, 1_920_002, 1_920_001, 0xffff_ffff])
    func aCountThatIsOddOrTooLongEndsIt(count: UInt32) async {
        let head = withUnsafeBytes(of: count.bigEndian) { Data($0) }
        let fakes = Fakes([1: "a"])
        let (lines, error) = await run([request(press(1)), head + press(1)], fakes)
        #expect(lines == [ready, #"{"text":"a"}"#])
        #expect(error as? TranscribeError == .badCount)
    }

    @Test func aFullMinuteIsTaken() async {
        let fakes = Fakes([1: "a"])
        let (lines, error) = await run([request(press(1, samples: 960_000))], fakes)
        #expect(lines == [ready, #"{"text":"a"}"#])
        #expect(error == nil)
        #expect(fakes.heard.withLock { $0.map(\.count) } == [960_000 + 32000])
    }

    @Test(arguments: [2, 4, 5, 16003])
    func inputThatEndsMidRequestIsNotAnswered(bytes: Int) async {
        let fakes = Fakes([1: "a", 2: "b"])
        let (lines, error) = await run([request(press(1)), request(press(2)).prefix(bytes)], fakes)
        #expect(lines == [ready, #"{"text":"a"}"#])
        #expect(error == nil)
        #expect(fakes.heard.withLock { $0.count } == 1)
    }

    @Test func silenceAndVeryShortPressesAreNotTranscribed() async {
        let fakes = Fakes([1: "Invented."])
        let sounds = [press(0), Data(), press(1, samples: 4799)]
        let (lines, error) = await run([sounds.map(request).reduce(Data(), +)], fakes)
        #expect(lines == [ready] + Array(repeating: #"{"text":""}"#, count: 3))
        #expect(error == nil)
        #expect(fakes.heard.withLock { $0.isEmpty })
    }

    /// The transcriber sometimes writes nothing for one short word with a pause
    /// on each side. A second of quiet in front, with nothing cut, mends that.
    @Test func aWordThatIsMissedIsListenedToAgain() async {
        let fakes = Fakes([1: "Yes."], onlyAfterMoreQuiet: true)
        let (lines, _) = await run([request(press(1))], fakes)
        #expect(lines == [ready, #"{"text":"Yes."}"#])
        #expect(fakes.heard.withLock { $0.map(\.count) } == [40000, 56000])
        #expect(fakes.heard.withLock { $0[1].suffix(40000) == $0[0][...] })
        #expect(await run([request(press(1))], Fakes([1: ""])).lines == [ready, #"{"text":""}"#])
    }

    /// A stop alone says nothing.
    @Test func textWithoutAWordIsEmpty() async {
        let (lines, _) = await run([request(press(1)) + request(press(2))], Fakes([1: " .", 2: " 7. "]))
        #expect(lines == [ready, #"{"text":""}"#, #"{"text":"7."}"#])
    }

    @Test func storedNamesBecomeLabels() async {
        let (lines, _) = await run([request(press(1))], Fakes([1: "Ask Alex's team, or Alix."])) {
            [voice("alex", "Player One", spellings: ["alix"])]
        }
        #expect(lines == [ready, #"{"text":"Ask Player One's team, or Player One."}"#])
    }

    /// Somebody may enrol, or mend the file, while it runs.
    @Test func voicesAreReadForEachRequest() async {
        let reads = Mutex(0)
        let (lines, error) = await run([request(press(1)) + request(press(1)) + request(press(1))], Fakes([1: "alex"])) {
            switch reads.withLock({ $0 += 1; return $0 }) {
            case 1: []
            case 2: throw VoiceStoreError.corrupt
            default: [voice("alex", "Player One")]
            }
        }
        #expect(lines == [ready, #"{"text":"alex"}"#, #"{"error":"voices.json is damaged and was left as it is"}"#,
                          #"{"text":"Player One"}"#])
        #expect(error == nil)
    }

    @Test func aDamagedFileGivesNoWords() async throws {
        let directory = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: directory) }
        let store = VoiceStore(directory: directory)
        #expect(await run([request(press(1))], Fakes([1: "alex"]), voices: store.all).lines
            == [ready, #"{"text":"alex"}"#])
        #expect(!FileManager.default.fileExists(atPath: directory.path))
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try Data("[{\"name\":\"alex\"".utf8).write(to: directory.appending(path: "voices.json"))
        let fakes = Fakes([1: "alex"])
        #expect(await run([request(press(1))], fakes, voices: store.all).lines
            == [ready, #"{"error":"voices.json is damaged and was left as it is"}"#])
        #expect(fakes.heard.withLock { $0.isEmpty })
    }

    @Test func aFailureSaysNothingOfWhatWasHeardAndTheNextRequestWorks() async {
        let (lines, error) = await run([request(press(9)) + request(press(1))], Fakes([1: "a"]))
        #expect(lines == [ready, #"{"error":"the sound could not be turned into words"}"#, #"{"text":"a"}"#])
        #expect(error == nil)
    }

    @Test func itEndsQuietlyWhenNobodyReads() async throws {
        let input = Pipe(), output = Pipe()
        try output.fileHandleForReading.close()
        try await answerPresses(from: input.fileHandleForReading.fileDescriptor,
                                to: output.fileHandleForWriting.fileDescriptor, engines: Fakes().engines) { [] }
    }

}

/// Sound in seconds of one value each, in chunks of a quarter of a second.
@Suite struct LongPauseTests {
    private func sound(_ parts: [(value: Float, seconds: Double)]) -> [Float] {
        parts.flatMap { [Float](repeating: $0.value, count: Int($0.seconds * 16000)) }
    }

    /// The value of a sample is how likely it is speech.
    private func shortened(_ parts: [(value: Float, seconds: Double)]) -> [Float] {
        let samples = sound(parts)
        return withoutLongPauses(samples, likelihoods: stride(from: 0, to: samples.count, by: 4000).map { samples[$0] },
                                 chunkSize: 4000)
    }

    @Test func aLongPauseKeepsASecondOnEachSide() {
        #expect(shortened([(1, 9), (0, 10), (0.9, 1), (0.05, 7), (1, 2)])
            == sound([(1, 9), (0, 2), (0.9, 1), (0.05, 2), (1, 2)]))
    }

    @Test func quietAtTheEndsIsShortenedToo() {
        #expect(shortened([(0, 12), (1, 1), (0, 5)]) == sound([(0, 1), (1, 1), (0, 1)]))
    }

    @Test func aPauseOfThreeSecondsIsLeft() {
        let parts: [(value: Float, seconds: Double)] = [(0, 3), (1, 12), (0, 3), (1, 2), (0, 3)]
        #expect(shortened(parts) == sound(parts))
    }

    /// The transcriber takes 15 s at once, but a lone word in that much quiet is
    /// often lost, or heard as another.
    @Test func aShortPressIsShortenedToo() {
        #expect(shortened([(0, 8), (1, 1), (0, 0.5)]) == sound([(0, 1), (1, 1), (0, 0.5)]))
        #expect(shortened([(1, 1), (0, 10)]) == sound([(1, 1), (0, 1)]))
        #expect(shortened([(1, 2), (0, 5), (1, 2)]) == sound([(1, 2), (0, 2), (1, 2)]))
    }

    @Test func aShortPressWithoutALongPauseIsLeft() {
        let parts: [(value: Float, seconds: Double)] = [(0, 3), (1, 1), (0, 3)]
        #expect(shortened(parts) == sound(parts))
    }

    /// It may be a word said quietly.
    @Test func whatMayBeSpeechIsKeptWithTheSecondsAroundIt() {
        #expect(shortened([(1, 5), (0, 5), (0.15, 0.25), (0, 5), (1, 5)])
            == sound([(1, 5), (0, 2), (0.15, 0.25), (0, 2), (1, 5)]))
    }

    /// A word at the very edge of a press is misheard more often.
    @Test func speechAtTheEdgeGetsASecondOfQuiet() {
        func added(_ likelihoods: [Float], samples: Int) -> [Int] {
            let quiet = missingQuiet(samples: samples, likelihoods: likelihoods, chunkSize: 4000)
            return [quiet.before, quiet.after]
        }
        #expect(added([1, 1], samples: 8000) == [16000, 16000])
        #expect(added([0, 1, 0, 0, 0], samples: 20000) == [12000, 4000])
        #expect(added([0, 0, 0, 0, 0, 0.2, 0, 0, 0, 0], samples: 40000) == [0, 0])
        // The last chunk may be a part of one.
        #expect(added([1, 0], samples: 5000) == [16000, 15000])
        #expect(added([1, 1], samples: 5000) == [16000, 16000])
    }

    @Test func aPressIsShortenedBeforeItIsTranscribed() async {
        let fakes = Fakes([1: "a", 2: "b"])
        let long = press(1, samples: 160_000) + press(5, samples: 160_000) + press(2, samples: 16000)
        #expect(await run([request(long)], fakes).lines == [ready, #"{"text":"a"}"#])
        let heard = fakes.heard.withLock { $0 }
        #expect(heard.count == 1 && heard[0].count == 16000 + 160_000 + 32000 + 16000 + 16000)
        #expect(heard[0].last { $0 != 0 } == Float(2) / 32768)
    }
}

/// While the models load nothing is read, so something else must notice that the parent went away.
@Suite struct ParentWatchTests {
    private func watched(_ body: (_ input: Pipe, _ output: Pipe, _ watch: ParentWatch) throws -> Void) async throws -> Bool {
        let input = Pipe(), output = Pipe(), gone = Mutex(false)
        let shared = SharedFlag(gone)
        let watch = ParentWatch(input: input.fileHandleForReading.fileDescriptor,
                                output: output.fileHandleForWriting.fileDescriptor) { shared.set() }
        try body(input, output, watch)
        for _ in 0..<50 where !shared.isSet { try await Task.sleep(for: .milliseconds(10)) }
        withExtendedLifetime((input, output)) {}
        return shared.isSet
    }

    private final class SharedFlag: Sendable {
        private let flag: Mutex<Bool>
        init(_ flag: consuming sending Mutex<Bool>) { self.flag = flag }
        func set() { flag.withLock { $0 = true } }
        var isSet: Bool { flag.withLock { $0 } }
    }

    @Test func aParentThatIsThereIsLeftAlone() async throws {
        #expect(try await !watched { _, _, _ in })
    }

    @Test func aClosedInputEndsTheLoading() async throws {
        #expect(try await watched { input, _, _ in try input.fileHandleForWriting.close() })
    }

    @Test func aRequestSentBeforeItIsReadyIsStillAnswered() async throws {
        #expect(try await !watched { input, _, _ in
            try input.fileHandleForWriting.write(contentsOf: Data([0]))
            try input.fileHandleForWriting.close()
        })
    }

    @Test func onceReadyAClosedInputIsForTheReader() async throws {
        #expect(try await !watched { input, _, watch in
            watch.loaded()
            try input.fileHandleForWriting.close()
        })
    }

    @Test func outputThatNobodyReadsEndsItAtAnyTime() async throws {
        #expect(try await watched { _, output, watch in
            watch.loaded()
            try output.fileHandleForReading.close()
        })
    }
}

/// The program itself, with a folder of its own for what it keeps.
private final class Program {
    let process = Process(), input = Pipe(), output = Pipe(), errors = Pipe()
    private var unread = Data()

    /// Any use of the network or a microphone kills it.
    init(_ arguments: [String] = ["transcribe"], state: URL, home: URL? = nil) throws {
        process.executableURL = URL(filePath: "/usr/bin/sandbox-exec")
        process.arguments = ["-p", """
            (version 1)(allow default)
            (deny network* (with send-signal SIGKILL))(deny device-microphone (with send-signal SIGKILL))
            """, Bundle(for: Program.self).bundleURL.deletingLastPathComponent().appending(path: "earshot").path] + arguments
        process.environment = ["HOME": NSHomeDirectory(), "XDG_STATE_HOME": state.path]
        if let home { process.environment?["HOME"] = home.path; process.environment?["CFFIXED_USER_HOME"] = home.path }
        process.standardInput = input
        process.standardOutput = output
        process.standardError = errors
        try process.run()
    }

    func line() -> String? {
        while true {
            if let end = unread.firstIndex(of: 10) {
                defer { unread = Data(unread[(end + 1)...]) }
                return String(decoding: unread[..<end], as: UTF8.self)
            }
            let more = output.fileHandleForReading.availableData
            if more.isEmpty { return nil }
            unread += more
        }
    }

    func ask(_ sound: Data) throws -> String? {
        try input.fileHandleForWriting.write(contentsOf: request(sound))
        return line()
    }

    /// What it wrote to standard error, once it has ended.
    func ended() -> String {
        process.waitUntilExit()
        return String(decoding: errors.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
    }

    var megabytes: UInt64 {
        var info = rusage_info_v4()
        _ = withUnsafeMutablePointer(to: &info) {
            $0.withMemoryRebound(to: rusage_info_t?.self, capacity: 1) {
                proc_pid_rusage(process.processIdentifier, RUSAGE_INFO_V4, $0)
            }
        }
        return info.ri_phys_footprint >> 20
    }
}

private func withFolder(_ body: (URL) throws -> Void) throws {
    let folder = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: folder) }
    try body(folder)
}

@Suite struct TranscribeProcessTests {
    @Test func itTakesNoArguments() throws {
        try withFolder { home in
            let program = try Program(["transcribe", "x"], state: home, home: home)
            #expect(program.line() == nil)
            #expect(program.ended().contains("earshot transcribe\n"))
            #expect(program.process.terminationStatus == 2)
        }
    }

    @Test func withoutTheModelsItFailsAndLeavesNothingBehind() throws {
        try withFolder { home in
            let program = try Program(state: home, home: home)
            #expect(program.line() == nil)
            #expect(program.ended() == "earshot: the speech models are not on this Mac yet: run `earshot models` once\n")
            #expect(program.process.terminationStatus == 1)
            #expect(try FileManager.default.contentsOfDirectory(atPath: home.path).isEmpty)
        }
    }
}

/// The real models on synthetic speech, played to nobody. Left out unless
/// `EARSHOT_SPEECH` is set, since the models must be on this Mac already:
///
///     EARSHOT_SPEECH=/tmp/speech swift test --package-path earshot --filter TranscribeEngineTests
@Suite(.enabled(if: ProcessInfo.processInfo.environment["EARSHOT_SPEECH"] != nil))
struct TranscribeEngineTests {
    /// With every model here, `earshot models` needs no network, which would kill it.
    @Test func modelsThatAreHereAreNotDownloaded() throws {
        try withFolder { folder in
            let program = try Program(["models"], state: folder)
            let lines = Array(sequence(state: ()) { _ in program.line() })
            #expect(lines.count == 5 && lines.dropLast().allSatisfy { $0.hasSuffix(": already on this Mac") })
            #expect(lines.last == "All speech models are on this Mac.")
            #expect(program.ended() == "")
            #expect(program.process.terminationStatus == 0)
        }
    }

    /// What the Mac's own voice makes of `text`, without the quiet around it.
    private func speech(_ text: String, in folder: URL) throws -> Data {
        let file = folder.appending(path: "\(UUID().uuidString).raw")
        let say = Process()
        say.executableURL = URL(filePath: "/usr/bin/say")
        say.arguments = ["-v", "Daniel", "-o", file.path, "--file-format=WAVE", "--data-format=LEI16@16000", text]
        try say.run()
        say.waitUntilExit()
        let sound = try Data(contentsOf: file)
        let start = try #require(sound.range(of: Data("data".utf8))).upperBound + 4
        let samples = stride(from: start, to: sound.count - 1, by: 2).map {
            Int16(bitPattern: UInt16(sound[$0]) | UInt16(sound[$0 + 1]) << 8)
        }
        let isLoud = { (sample: Int16) in sample.magnitude > 200 }
        let first = try #require(samples.firstIndex(where: isLoud)), last = try #require(samples.lastIndex(where: isLoud))
        return samples[first...last].reduce(into: Data()) { data, sample in
            withUnsafeBytes(of: sample.littleEndian) { data.append(contentsOf: $0) }
        }
    }

    @Test func pressesBecomeWords() throws {
        try withFolder { folder in
            let clock = ContinuousClock(), state = folder.appending(path: "state")
            try VoiceStore(directory: state.appending(path: "ondeck/earshot")).save(voice("bertie", "Player One"))
            let line = try speech("Ask Bertie's session to run the tests, then tell me what failed.", in: folder)
            let yes = try speech("Yes.", in: folder), quiet = press(0, samples: 11200)
            let heard = #"{"text":"Ask Player One's session to run the tests, then tell me what failed."}"#

            let begun = clock.now, program = try Program(state: state)
            #expect(program.line() == ready)
            let loaded = clock.now
            // Neither the first nor the last word has any quiet beside it.
            #expect(try program.ask(line) == heard)
            print("ready after", loaded - begun, "| first answer", clock.now - loaded, "|", program.megabytes, "MB")
            #expect(try program.ask(press(0, samples: 960_000)) == #"{"text":""}"#)
            #expect(try program.ask(quiet + yes + quiet)?.lowercased().contains("ye") == true)
            // Ten seconds of a very quiet room. In samples that are all exactly zero the
            // transcriber may still repeat a lone word that has no quiet before it.
            var seed: UInt32 = 1
            let wait = (0..<160_000).reduce(into: Data()) { data, _ in
                seed = seed &* 1_664_525 &+ 1_013_904_223
                withUnsafeBytes(of: (Int16(seed >> 24) % 5 - 2).littleEndian) { data.append(contentsOf: $0) }
            }
            // A short word far from the rest is where the transcriber fails by itself.
            for word in ["No", "Stop"] {
                let short = try speech(word + ".", in: folder)
                // Someone who holds the button and thinks first, or forgets to let go.
                #expect(try program.ask(wait + short) == "{\"text\":\"\(word).\"}")
                #expect(try program.ask(short + wait) == "{\"text\":\"\(word).\"}")
                for seconds in [12, 20] {
                    let pause = press(0, samples: seconds * 16000)
                    let after = try #require(try program.ask(line + pause + short))
                    let before = try #require(try program.ask(short + pause + line))
                    #expect(after.hasPrefix(heard.dropLast(3)) && after.hasSuffix(" \(word).\"}"), "\(after)")
                    let start = "{\"text\":\"\(word)", rest = heard.dropFirst(#"{"text":"A"#.count)
                    #expect(before.hasPrefix(start) && before.hasSuffix(rest) && before.count <= start.count + rest.count + 3,
                            "\(before)")
                }
            }

            for _ in 0..<20 { #expect(try program.ask(line) == heard) }
            let before = program.megabytes, start = clock.now
            for _ in 0..<150 { #expect(try program.ask(line) == heard) }
            print("one answer", (clock.now - start) / 150, "|", before, "MB, then", program.megabytes, "MB")
            #expect(program.megabytes < before + 20)

            try program.input.fileHandleForWriting.close()
            #expect(program.ended() == "")
            #expect(program.process.terminationStatus == 0)
            #expect(program.line() == nil)
        }
    }
}
