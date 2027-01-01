import AVFoundation
import EarshotAudio
import EarshotCore
import Foundation

/// The arguments of `earshot enroll`.
struct EnrollArguments: Equatable {
    var name: String
    var label: String?
    var spellings: [String] = []
    var owner = false

    init(_ arguments: [String]) throws {
        var rest = arguments[...]
        /// The next argument, unless it is an option or has nothing in it.
        func value() -> String? {
            guard let next = rest.first, !next.hasPrefix("--"),
                  next.contains(where: { !$0.isWhitespace }) else { return nil }
            return rest.removeFirst()
        }
        guard let name = value() else { throw CommandError.usage }
        self.name = name
        while let option = rest.popFirst() {
            switch option {
            case "--owner":
                owner = true
            case "--label":
                guard label == nil, let text = value() else { throw CommandError.usage }
                label = text
            case "--spelling":
                guard let first = value() else { throw CommandError.usage }
                spellings.append(first)
                while let next = value() { spellings.append(next) }
            default:
                throw CommandError.usage
            }
        }
    }

    /// The person to store. Someone enrolling again, as after a change of
    /// microphone, keeps whatever is not given anew.
    func voice(among stored: [Voice], embeddings: [[Float]], model: String, microphone: String) throws -> Voice {
        let before = stored.first { $0.name.caseInsensitiveCompare(name) == .orderedSame }
        let free = ["Player One", "Player Two"].first { label in
            !stored.contains { $0.label.caseInsensitiveCompare(label) == .orderedSame }
        }
        guard let label = label ?? before?.label ?? free else { throw CommandError.labelNeeded }
        return Voice(name: name, label: label, spellings: spellings.isEmpty ? before?.spellings ?? [] : spellings,
                     embeddings: embeddings, model: model, microphone: microphone,
                     owner: owner || before?.owner == true)
    }
}

func enroll(_ arguments: [String], directory: URL) async throws {
    let arguments = try EnrollArguments(arguments)
    let store = VoiceStore(directory: directory)
    let config = try Config.load(from: directory)
    // Find out now, not after three passages, whether this person can be stored.
    try store.check(arguments.voice(among: store.all(), embeddings: [], model: "", microphone: ""))

    // Someone must be there to agree.
    guard isatty(STDIN_FILENO) == 1 else { throw CommandError.nobodyThere }
    print("Getting the voice models ready. The first time, they are downloaded.")
    let detector = try await SileroDetector()
    let embedder = try await WeSpeakerEmbedder()

    // A Return typed while the models loaded agrees to nothing.
    try discardInput(from: STDIN_FILENO)
    print("""

        You will read three short passages aloud, so that earshot can tell your voice from others.

        Kept, on this Mac only, until you run "earshot forget":
          - 256 numbers for each passage, which describe your voice
          - your name, your label and any other spellings of your name
          - the name of the microphone and of the voice model
        Not kept: the sound. It stays in memory, is never written to a file, and is never sent anywhere.

        The microphone is off. Press Return to turn it on, or Control-C to stop here.
        """)
    guard readLine() != nil else { throw CommandError.nobodyThere }

    guard await Microphone.requestPermission() else { throw MicrophoneError.notAllowed }
    let microphone = Microphone(engine: AVAudioEngine())
    let sound = try await microphone.start()
    let microphoneName = await microphone.name
    var enroller = Enroller(detector: detector, embedder: embedder, maxDistance: config.match.maxDistance)
    let embeddings = try await enroller.enroll(from: sound) { print(instructions(for: $0)) }
    await microphone.stop()
    print("\nThe microphone is off.")

    let voice = try arguments.voice(among: store.all(), embeddings: embeddings, model: embedder.model,
                                    microphone: microphoneName)
    try store.save(voice)
    print("Enrolled \(voice.name) as \(voice.label)\(voice.owner ? ", the owner" : "").")
}

/// Throws away what was typed so far. What is not a terminal is refused, since
/// it cannot agree to anything.
func discardInput(from descriptor: Int32) throws {
    guard isatty(descriptor) == 1, tcflush(descriptor, TCIFLUSH) == 0 else { throw CommandError.nobodyThere }
}

private func instructions(for request: Enroller.Request) -> String {
    let (passage, why) = switch request {
    case .read(let passage): (passage, "")
    case .readAgainTooShort(let passage): (passage, "That was too short. Once more, please. ")
    case .readAgainUnlike(let passage): (passage, "That did not sound like the other passages. Once more, please. ")
    }
    return """

        \(why)Passage \(passage + 1) of \(Enroller.passages.count). Read it aloud, then wait:

        \(Enroller.passages[passage])
        """
}
