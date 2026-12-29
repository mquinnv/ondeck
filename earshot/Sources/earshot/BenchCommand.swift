import AVFoundation
import EarshotAudio
import EarshotCore
import Foundation

/// The arguments of `earshot bench`.
enum BenchArguments: Equatable {
    case record(folder: String, hey: Bool)
    case score(folder: String)
    case delete(folder: String)

    init(_ arguments: [String]) throws {
        var rest = Array(arguments.dropFirst())
        let hey = rest.firstIndex(of: "--hey").map { rest.remove(at: $0) } != nil
        guard rest.count == 1, let folder = rest.first, !folder.isEmpty, !folder.hasPrefix("--") else {
            throw CommandError.usage
        }
        switch arguments.first {
        case "record": self = .record(folder: folder, hey: hey)
        case "score" where !hey: self = .score(folder: folder)
        case "delete" where !hey: self = .delete(folder: folder)
        default: throw CommandError.usage
        }
    }
}

func bench(_ arguments: [String], directory: URL) async throws {
    switch try BenchArguments(arguments) {
    case .record(let folder, let hey): try await record(in: folder, hey: hey, directory: directory)
    case .score(let folder): try await score(URL(filePath: folder), directory: directory)
    case .delete(let folder):
        try BenchFolder.delete(folder)
        print("Deleted.")
    }
}

// MARK: - Recording

private func record(in path: String, hey: Bool, directory: URL) async throws {
    // Someone must be there to agree.
    guard isatty(STDIN_FILENO) == 1 else { throw CommandError.nobodyThere }
    let place = try BenchFolder.check(path, home: FileManager.default.homeDirectoryForCurrentUser)
    let microphone = Microphone(engine: AVAudioEngine())
    let microphoneName = await microphone.name
    let people = try VoiceStore(directory: directory).load(model: WeSpeakerEmbedder.modelName,
                                                           microphone: microphoneName)
    guard people.count == 2 else { throw BenchError.twoNeeded }

    try discardInput(from: STDIN_FILENO)
    print(notice(for: people, folder: place))
    guard isYes(readLine()) else {
        print("Nothing was recorded.")
        return
    }
    guard await Microphone.requestPermission() else { throw MicrophoneError.notAllowed }

    let folder = try BenchFolder(creating: place, hey: hey)
    let restoreSignals = onInterruption {
        print("\n" + discard(folder))
        fflush(stdout)
        _exit(130)
    }
    let recorder = BenchRecorder(folder: folder) {
        let sound = try await microphone.start()
        guard await microphone.name == microphoneName else { throw BenchError.otherMicrophone }
        return sound
    } stopListening: {
        await microphone.stop()
    } waitForReturn: {
        try discardInput(from: STDIN_FILENO)
        guard readLine() != nil else { throw CommandError.nobodyThere }
    } show: { text in
        // One thing at a time, on a clear screen.
        print("\u{1B}[2J\u{1B}[H\(text)")
        fflush(stdout)
    }
    try await recorder.record(people, hey: hey)
    restoreSignals()
    print("""

        Done. The microphone is off, and the recording is in \(place.path).
        Score it:   earshot bench score "\(place.path)"
        Delete it:  earshot bench delete "\(place.path)"
        """)
}

func isYes(_ answer: String?) -> Bool {
    answer?.trimmingCharacters(in: .whitespaces).lowercased() == "yes"
}

/// What is agreed to. People appear by label only, on screen too.
func notice(for people: [Voice], folder: URL) -> String {
    let labels = people.map(\.label)
    let whoIsWho = if let owner = people.firstIndex(where: \.owner) {
        "\(labels[owner]) is the one enrolled with --owner, and \(labels[1 - owner]) is the other person."
    } else {
        "\(labels[0]) was enrolled first, and \(labels[1]) second."
    }
    return """

    This records a test of about 17 minutes with \(labels[0]) and \(labels[1]). Both of you must agree to it.
    \(whoIsWho)

    Recorded: everything the microphone hears, from anyone in the room, in three parts:
      1. \(labels[0]) reads 70 short lines aloud, one every 5 seconds. About 6 minutes.
      2. \(labels[1]) reads 70 others. About 6 minutes.
      3. The two of you just talk, and read ten sentences aloud when they appear. 5 minutes.
    The microphone is on only during a part, and each part starts when you press Return.

    Kept in: \(folder.path)
    Only your account can read it, it is left out of Time Machine backups, and earshot never sends it
    anywhere. But earshot cannot detect every sync or backup program. If one may copy this folder, stop here
    and name a folder that none copies.
    Beside the sound there is a file with your labels, and the numbers and times of the lines. Your names
    are in neither, unless someone says them aloud.

    To delete it:  earshot bench delete "\(folder.path)"
    To stop:       Control-C, at any time. What was recorded until then is deleted.

    Have the game on, as loud as usual. The microphone is off.
    If you both agree, type yes and press Return:
    """
}

// MARK: - Scoring

private func score(_ folder: URL, directory: URL) async throws {
    let info = try BenchFolder.info(in: folder)
    let (people, talkInfo) = try info.finished()
    let config = try Config.load(from: directory)
    let voices = try voices(labelled: people.compactMap(\.label), among: VoiceStore(directory: directory).all(),
                            model: WeSpeakerEmbedder.modelName)

    print("Getting the speech models ready. The first time, they are downloaded.")
    // The recording says which form of the name was read.
    let name = WakeName(name: config.name, aliases: config.aliases, heyOnly: info.hey)
    let embedder = try await WeSpeakerEmbedder()
    let transcriber = try await ParakeetTranscriber(name: name)
    try await transcriber.prepare(words: config.words)
    var load = oneMinuteLoad()
    func pieces(_ take: BenchInfo.Take, number: Int) async throws -> [HeardPiece] {
        print("Listening to part \(number) of 3.")
        let sound = try readSound(folder.appending(path: take.file))
        // A new detector each time, since it remembers what it heard.
        let pieces = try await hear(sound, detector: SileroDetector(), embedder: embedder, transcriber: transcriber,
                                    words: config.words)
        load = max(load, oneMinuteLoad())
        return pieces
    }
    var takes: [BenchTake] = []
    for (index, take) in people.enumerated() {
        takes.append(BenchTake(speaker: voices[index].name, lines: take.lines,
                               pieces: try await pieces(take, number: index + 1)))
    }
    let talk = BenchTalk(lines: talkInfo.lines, sentences: BenchLines.mentions,
                         pieces: try await pieces(talkInfo, number: 3))
    let result = scoreBench(takes, talk: talk, voices: voices, name: name,
                            match: config.match)
    print("\n" + report(result, chunk: Double(SileroDetector.chunkSize) / Double(sampleRate), load: load,
                        processors: ProcessInfo.processInfo.activeProcessorCount))
}

/// The voices with these labels, in this order. Each gets its label for a name,
/// so that no stored name is near the results.
func voices(labelled labels: [String], among stored: [Voice], model: String) throws -> [Voice] {
    let found = labels.compactMap { label in stored.first { $0.label == label && $0.model == model } }
    guard found.count == labels.count, Set(found.map(\.microphone)).count == 1 else { throw BenchError.voicesChanged }
    return found.map {
        Voice(name: $0.label, label: $0.label, spellings: [], embeddings: $0.embeddings, model: $0.model,
              microphone: $0.microphone, owner: $0.owner)
    }
}

/// Every piece of a sound, with all that the engines make of it. The sound is
/// given in the parts the detector takes, as if it were coming in now.
func hear(_ sound: [Float], detector: any SpeechDetector, embedder: any Embedder, transcriber: any Transcriber,
          words: [String]) async throws -> [HeardPiece] {
    // Quiet at the end, so that the last piece ends too.
    let sound = sound + [Float](repeating: 0, count: sampleRate * 2)
    var cutter = PieceCutter(detector: detector)
    var heard: [HeardPiece] = []
    for start in stride(from: 0, to: sound.count, by: detector.chunkSize) {
        let arrived = ContinuousClock.now
        for piece in try await cutter.add(Array(sound[start..<min(start + detector.chunkSize, sound.count)])) {
            let (whole, windows) = try await embeddings(of: piece, embedder: embedder)
            let text = try await transcriber.transcribe(piece.samples, words: words)
            // The speech may have ended as soon as its last chunk began. Matching and the gate's rules,
            // which come after this, take no time worth counting.
            let sinceEnd = cutter.time - piece.end + Double(detector.chunkSize) / Double(sampleRate)
            let processing = (ContinuousClock.now - arrived) / .seconds(1)
            heard.append(HeardPiece(text: text, whole: whole, windows: windows, start: piece.start, end: piece.end,
                                    speechSeconds: piece.speechSeconds, toGate: sinceEnd + processing))
        }
    }
    return heard
}

private func oneMinuteLoad() -> Double {
    var load = 0.0
    return getloadavg(&load, 1) == 1 ? load : 0
}

/// Numbers and labels only: no names, and nothing anybody said. `chunk` is how
/// many seconds of sound the detector judges at once.
func report(_ result: BenchResult, chunk: Double, load: Double, processors: Int) -> String {
    let score = result.score
    func decimals(_ value: Double) -> String { value.isFinite ? String(format: "%.2f", value) : "none" }
    func row(_ measure: String, _ found: String, _ mark: String, _ isPassed: Bool) -> String {
        columns([(measure, 28), (found, 14), (mark, 16)]) + (isPassed ? "pass" : "FAIL")
    }
    let of = " of \(score.lines)"
    var lines = [
        "Settings: distance \(decimals(Double(result.match.maxDistance))), margin \(decimals(Double(result.match.margin)))",
        "Chosen on the first \(callsForSettings) calls of each person, which are not scored. They are not saved.",
        "",
        columns([("Measure", 28), ("Result", 14)]) + "To pass",
        row("Lines scored", "\(score.lines)", "at least \(PassMark.lines)", score.lines >= PassMark.lines),
        row("Right person", "\(score.right)\(of)", "at least \(PassMark.right)", score.right >= PassMark.right),
        row("Wrong enrolled person", "\(score.wrongPerson)\(of)", "at most \(PassMark.wrongPerson)",
            score.wrongPerson <= PassMark.wrongPerson),
        row("Called and noticed", "\(score.noticed)\(of)", "at least \(PassMark.noticed)",
            score.noticed >= PassMark.noticed),
        row("Woke during ordinary talk", score.falseWakes.map(String.init) ?? "not measured", "\(PassMark.falseWakes)",
            score.falseWakes.map { $0 <= PassMark.falseWakes } ?? false),
        row("Median seconds to answer", decimals(score.medianToGate), "at most \(decimals(PassMark.medianToGate))",
            score.medianToGate <= PassMark.medianToGate),
        "",
        passes(score) ? "The room test PASSED." : "The room test FAILED.",
        "",
        "Without a pass mark:",
    ]
    for person in result.people {
        lines += [
            "  \(person.speaker)",
            "    Of \(person.lines) calls: right \(person.right), wrong person \(person.wrongPerson), "
                + "noticed \(person.noticed)",
            "    \"Stop\" obeyed \(person.stops.heard) of \(person.stops.of), "
                + "\"quiet\" \(person.quiets.heard) of \(person.quiets.of)",
            "    Lines by number of pieces: " + person.linesByPieces.sorted { $0.key < $1.key }
                .map { "\($0.value) with \($0.key)" }.joined(separator: ", "),
            "    Pieces that ran over two lines: \(person.overTwoLines)",
        ]
    }
    let pause = (0.6 / chunk).rounded(.up) * chunk
    lines += [
        "  Ordinary talk",
        "    Mentions heard: \(result.mentions.heard) of \(result.mentions.of)",
        "    Pieces: \(result.piecesInTalk). \"Didn't catch that\" tones: \(result.tonesInTalk)",
        "",
        "The time to answer runs from the end of the speech to the gate's answer, and is the most it can have been.",
        "Sound is judged \(decimals(chunk)) s at a time, so the pause of 0.6 s takes \(decimals(pause)) s, and the speech may have ended",
        "up to \(decimals(chunk)) s sooner than noted: \(decimals(chunk)) s is added for that. The microphone's own delay is not in it.",
        "Load average: \(decimals(load)) on \(processors) processors.",
    ]
    if score.falseWakes == nil {
        lines.append("Whether it woke was not measured, since at least \(PassMark.mentions) mentions must be heard for that.")
    }
    if load > Double(processors) {
        lines.append("WARNING: this Mac was busy with other work, so the time to answer is not reliable.")
    }
    return lines.joined(separator: "\n")
}

private func columns(_ cells: [(text: String, width: Int)]) -> String {
    cells.map { $0.text.padding(toLength: max($0.width, $0.text.count + 1), withPad: " ", startingAt: 0) }.joined()
}
