/// One sentence-sized piece of speech, with times in seconds on the caller's clock.
public struct Utterance: Sendable {
    public let text: String
    public let speaker: Speaker
    public let start, end: Double
    /// Whether the agent was speaking during any of it.
    public let overlapsAgent: Bool

    public init(text: String, speaker: Speaker, start: Double, end: Double, overlapsAgent: Bool) {
        self.text = text
        self.speaker = speaker
        self.start = start
        self.end = end
        self.overlapsAgent = overlapsAgent
    }
}

/// What to do about an utterance. As in `Speaker`, `speaker` is the stored
/// name, not the label.
public enum GateAction: Equatable, Sendable {
    case ignore, didNotCatch, opened
    case call(speaker: String, sure: Bool, text: String)
    case stopSpeaking, quiet, comeBack, goAhead
}

/// Decides, by rules alone, which speech is meant for the agent.
public struct Gate: Sendable {
    /// A wait for one sentence that need not hold the name.
    private struct Window {
        /// Who may use it; nil is any known person.
        let person: String?
        let opened: Double
        /// An answer to a question, which may also come from an unsure voice.
        let isAnswer: Bool

        var length: Double { isAnswer ? 10 : 8 }

        /// Speech begun before the window opened is not meant for it.
        func accepts(_ speaker: Speaker, from start: Double) -> Bool {
            if start < opened { return false }
            return switch speaker {
            case .known(let name): person == nil || person == name
            case .unsure(let name): isAnswer && person == name
            case .unknown, .mixed: false
            }
        }
    }

    private let name: WakeName
    private var isQuiet = false
    private var windows: [Window] = []

    public init(name: WakeName) {
        self.name = name
    }

    /// Lets `speaker` answer without the name. `time` is when the question ended.
    public mutating func openAnswer(for speaker: String, at time: Double) {
        if isQuiet { return }
        // The question is newer than anything they were already waiting to say.
        windows.removeAll { $0.person == speaker }
        windows.append(Window(person: speaker, opened: time, isAnswer: true))
    }

    public mutating func hear(_ utterance: Utterance) -> GateAction {
        windows.removeAll { utterance.start - $0.opened > $0.length }
        let address = name.parse(utterance.text)

        if isQuiet {
            guard !utterance.overlapsAgent,
                  case .called(let text) = address, words(text) == ["come", "back"],
                  utterance.speaker.enrolledName != nil else { return .ignore }
            isQuiet = false
            return .comeBack
        }

        switch address {
        case .none: return followUp(utterance)
        case .nameOnly: return nameOnly(utterance)
        case .called(let text): return called(text, utterance)
        }
    }

    private mutating func called(_ text: String, _ utterance: Utterance) -> GateAction {
        let command = words(text)
        if let hush = Hush(command) { return obey(hush) }
        switch command {
        case ["come", "back"], ["go", "ahead"]:
            if utterance.overlapsAgent { return .ignore }
            guard utterance.speaker.enrolledName != nil else { return .didNotCatch }
            if case .known(let person) = utterance.speaker { closeWindows(of: person, asOf: utterance.start) }
            return command == ["come", "back"] ? .comeBack : .goAhead
        default:
            guard case .known(let person) = utterance.speaker else {
                return utterance.overlapsAgent ? .ignore : .didNotCatch
            }
            closeWindows(of: person, asOf: utterance.start)
            return .call(speaker: person, sure: true, text: text)
        }
    }

    private mutating func nameOnly(_ utterance: Utterance) -> GateAction {
        if utterance.overlapsAgent { return .ignore }
        let person: String?
        switch utterance.speaker {
        case .known(let name): person = name
        case .unsure: person = nil
        case .unknown, .mixed: return .didNotCatch
        }
        // Heard late, it must not add a turn beside a window opened since.
        if !windows.contains(where: { $0.person == person && $0.opened > utterance.start }) {
            windows.removeAll { $0.person == person }
            windows.append(Window(person: person, opened: utterance.end, isAnswer: false))
        }
        return .opened
    }

    /// A sentence without the name, which counts only inside a window.
    private mutating func followUp(_ utterance: Utterance) -> GateAction {
        let start = utterance.start
        guard windows.contains(where: { $0.accepts(utterance.speaker, from: start) }) else {
            return .ignore
        }
        guard let person = utterance.speaker.enrolledName else { return .ignore }

        let said = words(utterance.text)
        if let hush = Hush(said) { return obey(hush) }
        if utterance.overlapsAgent || said.isEmpty { return .ignore }
        // One sentence uses up every window its speaker could have used.
        windows.removeAll {
            ($0.accepts(utterance.speaker, from: start) || $0.person == person) && $0.opened <= start
        }
        let sure = utterance.speaker == .known(person)
        return .call(speaker: person, sure: sure, text: utterance.text)
    }

    private mutating func obey(_ hush: Hush) -> GateAction {
        windows = []
        if hush == .stop { return .stopSpeaking }
        isQuiet = true
        return .quiet
    }

    /// Speech that began at `start` leaves alone any window opened after that.
    private mutating func closeWindows(of person: String, asOf start: Double) {
        windows.removeAll { ($0.person == person || $0.person == nil) && $0.opened <= start }
    }
}

private extension Speaker {
    /// The enrolled person this is, or is likely to be.
    var enrolledName: String? {
        switch self {
        case .known(let name), .unsure(let name): name
        case .unknown, .mixed: nil
        }
    }
}
