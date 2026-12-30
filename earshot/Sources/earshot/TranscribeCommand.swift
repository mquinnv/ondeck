import Darwin
import EarshotAudio
import EarshotCore
import Foundation
import Synchronization

enum TranscribeError: Error, Equatable, CustomStringConvertible {
    case badCount, input, output

    var description: String {
        switch self {
        case .badCount: "a request must hold at most 60 seconds, in whole 16-bit samples"
        case .input: "the input could not be read"
        case .output: "the output could not be written"
        }
    }
}

/// What a press goes through, one after the other.
struct PressEngines: Sendable {
    /// How many samples each likelihood is for.
    var chunkSize: Int
    /// How likely there is speech in each chunk, from 0 to 1.
    var likelihoods: @Sendable ([Float]) async throws -> [Float]
    var transcribe: @Sendable ([Float]) async throws -> String
}

/// `earshot transcribe`: turns the sound that another program sends into words,
/// for hold to talk on the phone. It uses no microphone and no network, and the
/// sound is only ever in memory.
func transcribe(directory: URL) async throws {
    let output = try takeOutput()
    // The models take a while, and the program that wants them may be gone by then.
    let parent = ParentWatch(input: STDIN_FILENO, output: output) { _exit(0) }
    let detector = try await SileroDetector(offline: true)
    // There are no terms to listen for, so the name plays no part.
    let transcriber = try await ParakeetTranscriber(name: WakeName(name: "Claude", aliases: []), offline: true)
    let engines = PressEngines(chunkSize: detector.chunkSize) {
        try await detector.speechLikelihoods(in: $0)
    } transcribe: {
        try await transcriber.transcribe($0, words: [])
    }
    parent.loaded()
    try await answerPresses(from: STDIN_FILENO, to: output, engines: engines,
                            voices: VoiceStore(directory: directory).all)
}

/// The way to standard output for this command alone. Whatever else the program
/// prints from here on goes nowhere, since it would spoil the protocol and might
/// hold words.
private func takeOutput() throws -> Int32 {
    let output = fcntl(STDOUT_FILENO, F_DUPFD_CLOEXEC, 3)
    let nowhere = open("/dev/null", O_WRONLY | O_CLOEXEC)
    guard output >= 0, nowhere >= 0, dup2(nowhere, STDOUT_FILENO) >= 0 else { throw TranscribeError.output }
    close(nowhere)
    return output
}

/// Sixty seconds of 16-bit samples.
private let longestPress = sampleRate * 2 * 60
/// Less than 0.3 s holds no word, and the transcriber takes no less.
private let shortestPress = sampleRate * 3 / 10

private struct Reply: Encodable {
    var ready: Bool?
    var text: String?
    var error: String?
}

/// Answers each request with one line, in order, until the input ends or nobody
/// reads the output. A request is a count of bytes, as four bytes with the
/// highest first, and that many bytes of 16 kHz mono 16-bit little-endian sound.
func answerPresses(from input: Int32, to output: Int32, engines: PressEngines,
                   voices: @Sendable () throws -> [Voice]) async throws {
    // Otherwise writing to a parent that is gone would kill the program.
    _ = fcntl(output, F_SETNOSIGPIPE, 1)
    guard try write(Reply(ready: true), to: output) else { return }
    while let head = try read(4, from: input) {
        let count = head.reduce(0) { $0 << 8 | Int($1) }
        guard count <= longestPress, count.isMultiple(of: 2) else { throw TranscribeError.badCount }
        guard let sound = try read(count, from: input) else { return }
        guard try write(await reply(to: sound, engines: engines, voices: voices), to: output) else { return }
    }
}

private func reply(to sound: [UInt8], engines: PressEngines, voices: @Sendable () throws -> [Voice]) async -> Reply {
    let mask: NameMask
    do {
        // Each time, since someone may be enrolled or forgotten meanwhile.
        mask = NameMask(voices: try voices())
    } catch {
        return Reply(error: message(for: error))
    }
    let samples = stride(from: 0, to: sound.count, by: 2).map {
        Float(Int16(bitPattern: UInt16(sound[$0]) | UInt16(sound[$0 + 1]) << 8)) / 32768
    }
    do {
        // A transcriber can make up words for silence.
        guard samples.count >= shortestPress else { return Reply(text: "") }
        let likelihoods = try await engines.likelihoods(samples)
        guard likelihoods.contains(where: { $0 >= surelySpeech }) else { return Reply(text: "") }
        let missing = missingQuiet(samples: samples.count, likelihoods: likelihoods, chunkSize: engines.chunkSize)
        let press = [Float](repeating: 0, count: missing.before)
            + withoutLongPauses(samples, likelihoods: likelihoods, chunkSize: engines.chunkSize)
            + [Float](repeating: 0, count: missing.after)
        // Parakeet sometimes writes nothing at all for a "yes" or "no" with a
        // pause on each side. A second of quiet in front mends nearly all of them.
        for quiet in [0, sampleRate] {
            let text = try await engines.transcribe([Float](repeating: 0, count: quiet) + press)
            guard text.contains(where: { $0.isLetter || $0.isNumber }) else { continue }
            return Reply(text: mask.outgoing(text.trimmingCharacters(in: .whitespacesAndNewlines)))
        }
        return Reply(text: "")
    } catch {
        // Not what the error says, which could quote what was heard.
        return Reply(error: "the sound could not be turned into words")
    }
}

/// What a press must reach somewhere to hold speech, as FluidAudio has it.
private let surelySpeech: Float = 0.85
/// Under this there is none. Room noise alone stays below it nearly always. What
/// is between the two may be a word said quietly, and is kept.
private let surelyQuiet: Float = 0.1
private let longestPause = sampleRate * 3
/// What stays of a long pause beside the speech, so that no word is cut, and what
/// is added at the ends of a press that has less.
private let pauseMargin = sampleRate

/// `samples` with every long pause cut down to a second on each side of the
/// speech. In a sound that is mostly quiet, or a part of a long one that is, the
/// transcriber often loses a short word or hears another.
func withoutLongPauses(_ samples: [Float], likelihoods: [Float], chunkSize: Int) -> [Float] {
    var kept: [Float] = []
    /// Where the pause began, if this is one, and what is not yet in `kept`.
    var pause: Int? = 0, rest = 0
    for (index, likelihood) in likelihoods.enumerated() {
        let start = index * chunkSize
        if likelihood < surelyQuiet {
            pause = pause ?? start
            continue
        }
        if let begun = pause, start - begun > longestPause {
            // Before the first word there is nothing to stay beside.
            if begun > 0 { kept += samples[rest..<(begun + pauseMargin)] }
            rest = start - pauseMargin
        }
        pause = nil
    }
    let end = pause.map { samples.count - $0 > longestPause ? $0 + pauseMargin : samples.count } ?? samples.count
    return kept + samples[rest..<end]
}

/// How many samples of quiet a press lacks to have a second of it on each side of
/// the speech. A word at the very edge of a press is misheard more often.
func missingQuiet(samples: Int, likelihoods: [Float], chunkSize: Int) -> (before: Int, after: Int) {
    let first = likelihoods.firstIndex { $0 >= surelyQuiet } ?? 0
    let last = likelihoods.lastIndex { $0 >= surelyQuiet } ?? 0
    return (max(0, pauseMargin - first * chunkSize), max(0, pauseMargin - max(0, samples - (last + 1) * chunkSize)))
}

/// `count` bytes, or nil if the input ends before that.
private func read(_ count: Int, from descriptor: Int32) throws -> [UInt8]? {
    var bytes = [UInt8](repeating: 0, count: count)
    var done = 0
    while done < count {
        let size = bytes.withUnsafeMutableBytes { Darwin.read(descriptor, $0.baseAddress! + done, count - done) }
        if size == 0 { return nil }
        if size > 0 { done += size } else if errno != EINTR { throw TranscribeError.input }
    }
    return bytes
}

/// False if nobody reads any more.
private func write(_ reply: Reply, to descriptor: Int32) throws -> Bool {
    let encoder = JSONEncoder()
    encoder.outputFormatting = .withoutEscapingSlashes
    let line = try encoder.encode(reply) + Data("\n".utf8)
    var done = 0
    while done < line.count {
        let size = line.withUnsafeBytes { Darwin.write(descriptor, $0.baseAddress! + done, line.count - done) }
        if size >= 0 { done += size } else if errno == EPIPE { return false } else if errno != EINTR {
            throw TranscribeError.output
        }
    }
    return true
}

/// Notices that the program which started this one has gone: nobody reads the
/// output any more, or the input ended while the models were still loading and
/// held no request. Without it, a program busy loading would stay behind.
final class ParentWatch: Sendable {
    private let isLoading = Atomic(true)

    init(input: Int32, output: Int32, gone: @escaping @Sendable () -> Void) {
        let queue = kqueue()
        guard queue >= 0 else { return }
        // What cannot be watched, such as a file, is not a parent.
        for (descriptor, filter) in [(input, EVFILT_READ), (output, EVFILT_WRITE)] {
            var change = kevent(ident: UInt(descriptor), filter: Int16(filter), flags: UInt16(EV_ADD | EV_CLEAR),
                                fflags: 0, data: 0, udata: nil)
            _ = kevent(queue, &change, 1, nil, 0, nil)
        }
        Thread.detachNewThread { [self] in
            defer { close(queue) }
            var event = kevent()
            while true {
                let count = kevent(queue, nil, 0, &event, 1, nil)
                if count < 0, errno == EINTR { continue }
                guard count == 1 else { return }
                guard event.flags & UInt16(EV_EOF) != 0 else { continue }
                if event.filter == Int16(EVFILT_WRITE) || event.data == 0 && isLoading.load(ordering: .relaxed) {
                    return gone()
                }
            }
        }
    }

    /// From now on, the end of the input is for whoever reads it to notice.
    func loaded() { isLoading.store(false, ordering: .relaxed) }
}
