import EarshotAudio
import EarshotCore
import Foundation

/// What comes on screen in a take, and when, in seconds of sound.
struct TakePlan {
    struct Cue {
        let at: Double
        let text: String
        /// Set for the lines that are read aloud.
        var kind: LineKind?
    }

    let cues: [Cue]
    let end: Double

    /// The person with `label` reads a line every five seconds, after a countdown. Nobody presses
    /// a key, since the microphone would hear it.
    static func reading(_ lines: [BenchLine], by label: String) -> TakePlan {
        let countdown = (0..<5).map { Cue(at: Double($0), text: "\(label) reads. The first line comes in \(5 - $0).") }
        let cues = lines.enumerated().map { index, line in
            Cue(at: Double(5 + index * 5),
                text: "\(label), read each line aloud as it appears.   \(index + 1) of \(lines.count)\n\n    \(line.text)",
                kind: line.kind)
        }
        let done = Double(5 + lines.count * 5)
        // Long enough for the last line to end in a pause.
        return TakePlan(cues: countdown + cues + [Cue(at: done, text: "That was the last line. Quiet for a moment.")],
                        end: done + 2)
    }

    /// Five minutes of talk. The sentences in it are read by each in turn.
    static func talk(_ sentences: [String], labels: [String]) -> TakePlan {
        let length = 300, every = 28, first = 15
        let cues = (0..<length).map { second in
            let left = length - second
            var cue = Cue(at: Double(second), text: "Just talk, the two of you.   "
                + "\(left / 60):\(left % 60 < 10 ? "0" : "")\(left % 60) left")
            let (index, since) = (second - first).quotientAndRemainder(dividingBy: every)
            if second >= first, index < sentences.count, since < mentionSeconds {
                cue = Cue(at: cue.at, text: cue.text
                    + "\n\n    \(labels[index % labels.count]), read this aloud: \(sentences[index])",
                          kind: since == 0 ? .mention : nil)
            }
            return cue
        }
        return TakePlan(cues: cues, end: Double(length))
    }
}

/// Records one take. The times it returns are counted in samples, so they fit
/// the sound whatever the clock on the wall does.
func recordTake<Sound: AsyncSequence>(_ plan: TakePlan, from sound: Sound, into file: SoundFile,
                                      show: (String) -> Void) async throws -> [ShownLine]
where Sound.Element == [Float] {
    var cues = plan.cues[...]
    var lines: [ShownLine] = []
    var samples = 0
    for try await part in sound {
        try file.add(part)
        samples += part.count
        let time = Double(samples) / Double(sampleRate)
        while let cue = cues.first, cue.at <= time {
            cues.removeFirst()
            show(cue.text)
            if let kind = cue.kind { lines.append(ShownLine(number: lines.count + 1, kind: kind, shown: time)) }
        }
        if time >= plan.end { return lines }
    }
    throw BenchError.soundEnded
}

/// Records the whole test: each person reading, then the two talking.
struct BenchRecorder {
    let folder: BenchFolder
    /// Turns the microphone on.
    let listen: () async throws -> AsyncThrowingStream<[Float], any Error>
    let stopListening: () async -> Void
    let waitForReturn: () throws -> Void
    let show: (String) -> Void

    /// If anything goes wrong, the recording is deleted.
    func record(_ people: [Voice], hey: Bool) async throws {
        do {
            for (index, person) in people.enumerated() {
                show("Part \(index + 1) of 3: \(person.label) reads. Press Return when you are ready.")
                try await take(.reading(BenchLines.calls(person: index, hey: hey), by: person.label),
                               file: BenchFolder.soundNames[index], label: person.label)
            }
            show("Part 3 of 3: five minutes of talk. Press Return when you are both ready.")
            try await take(.talk(BenchLines.mentions, labels: people.map(\.label)), file: BenchFolder.soundNames[2], label: nil)
        } catch {
            await stopListening()
            show(discard(folder))
            throw error
        }
    }

    private func take(_ plan: TakePlan, file name: String, label: String?) async throws {
        try waitForReturn()
        let file = try folder.makeSoundFile(name)
        let lines = try await recordTake(plan, from: listen(), into: file, show: show)
        await stopListening()
        file.close()
        try folder.add(BenchInfo.Take(file: name, label: label, lines: lines))
    }
}

/// Deletes an unfinished recording. Returns what to tell the user.
func discard(_ folder: BenchFolder) -> String {
    do {
        return try folder.cancel() ? "Stopped. What was recorded is deleted." : "Stopped. Nothing was recorded."
    } catch BenchError.missing(let place) {
        return "Stopped, but \(BenchError.missing(place))."
    } catch let error as BenchError where error == .otherFiles || error == .folderStays {
        return "Stopped. \(error)."
    } catch {
        return "Stopped, but what was recorded could NOT be deleted. Delete this folder yourself: \(folder.url.path)"
    }
}

/// Calls `action` on Control-C, Control-\, when the terminal closes and when the
/// program is told to end, until the function it returns is called. Control-Z
/// does nothing meanwhile: it would leave the program asleep in mid-recording,
/// with a recording on the disk that nobody may think of any more.
func onInterruption(_ action: @escaping @Sendable () -> Void) -> () -> Void {
    let ending = [SIGINT, SIGQUIT, SIGHUP, SIGTERM]
    signal(SIGTSTP, SIG_IGN)
    let sources = ending.map { number in
        signal(number, SIG_IGN)
        let source = DispatchSource.makeSignalSource(signal: number, queue: .global())
        source.setEventHandler(handler: action)
        source.resume()
        return source
    }
    return {
        sources.forEach { $0.cancel() }
        (ending + [SIGTSTP]).forEach { signal($0, SIG_DFL) }
    }
}
