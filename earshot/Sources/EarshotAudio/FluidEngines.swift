import struct EarshotCore.WakeName
import FluidAudio
import Foundation

// Each model is downloaded from Hugging Face the first time it is needed, and
// again only if files of it are missing. Otherwise nothing here uses the network.

/// Our own folder, not the one FluidAudio shares between programs: a release
/// pinned to other model files deletes the ones it finds there.
private let modelDirectory = URL.applicationSupportDirectory.appending(path: "ondeck/earshot/Models")

private func folder(_ repository: Repo) -> URL {
    modelDirectory.appending(path: repository.folderName)
}

/// FluidAudio logs the words it hears, so its log must be off before any engine exists.
private func silenceLog() {
    AppLogger.minimumLevel = .fault
    AppLogger.mirrorsToConsole = false
}

/// Silero voice activity detection, on a quarter of a second at a time.
public actor SileroDetector: SpeechDetector {
    public static let chunkSize = VadManager.chunkSize
    public nonisolated let chunkSize = VadManager.chunkSize
    private let detector: VadManager
    private var state = VadStreamState.initial()

    /// `offline` never downloads the model, and fails if it is not there.
    public init(offline: Bool = false) async throws {
        silenceLog()
        detector = try await ModelLoader.shared.load(offline: offline) {
            if offline { try requireModels(ModelNames.VAD.requiredModels, in: folder(.vad)) }
            // It adds "Models" itself.
            return try await VadManager(modelDirectory: modelDirectory.deletingLastPathComponent())
        }
    }

    public func isSpeech(_ chunk: [Float]) async throws -> Bool {
        // The pause is for the segmenter to judge, so quiet counts at once.
        let config = VadSegmentationConfig(minSilenceDuration: 0)
        state = try await detector.processStreamingChunk(chunk, state: state, config: config).state
        return state.triggered
    }

    /// Whether there is speech anywhere in `samples`, whatever was heard before.
    public func hasSpeech(in samples: [Float]) async throws -> Bool {
        var state = VadState.initial()
        for start in stride(from: 0, to: samples.count, by: chunkSize) {
            let chunk = Array(samples[start..<min(start + chunkSize, samples.count)])
            let result = try await detector.processStreamingChunk(
                chunk + [Float](repeating: 0, count: chunkSize - chunk.count),
                state: VadStreamState(modelState: state))
            if result.state.triggered { return true }
            state = result.state.modelState
        }
        return false
    }
}

/// WeSpeaker voice embeddings: 256 numbers.
public actor WeSpeakerEmbedder: Embedder {
    public static let modelName = ModelNames.Diarizer.embedding
    public nonisolated let model = modelName
    /// The most the model takes in at once.
    private static let longest = sampleRate * 10
    private let extractor = DiarizerManager()

    public init() async throws {
        silenceLog()
        extractor.initialize(models: try await ModelLoader.shared.load {
            try await DiarizerModels.download(to: folder(.diarizer))
        })
    }

    /// For more than 10 s, the mean over equal parts.
    public func embed(_ samples: [Float]) async throws -> [Float] {
        let parts = max(1, (samples.count + Self.longest - 1) / Self.longest)
        var sum: [Float] = []
        for part in 0..<parts {
            let range = (samples.count * part / parts)..<(samples.count * (part + 1) / parts)
            let embedding = try extractor.extractSpeakerEmbedding(from: withFaintNoise(samples[range]))
            sum = sum.isEmpty ? embedding : zip(sum, embedding).map(+)
        }
        return sum.map { $0 / Float(parts) }
    }
}

/// Noise removal can leave silence with nothing in it at all, which the model
/// never met in training and which spoils the match of a short sentence. Noise
/// far too faint to hear mends that. It is the same every time, so that the
/// same sound always gives the same numbers.
private func withFaintNoise(_ samples: ArraySlice<Float>) -> [Float] {
    var seed: UInt32 = 1
    return samples.map { sample in
        seed = seed &* 1_664_525 &+ 1_013_904_223
        return sample + (Float(seed) / Float(UInt32.max) - 0.5) * 0.0002
    }
}

/// Parakeet, English, one whole piece at a time. A second, smaller model then
/// checks whether a word it wrote was really one of the terms to listen for.
public actor ParakeetTranscriber: Transcriber {
    private let name: WakeName
    private let recognizer: AsrManager
    private let loadSpotter: @Sendable () async throws -> CtcModels
    private var spotter: CtcModels?
    /// Without a session if one could not be made of these terms.
    private var boost: (terms: [String], session: VocabularyBoostingSession?)?

    /// The agent's name is never listened for in particular: that would turn
    /// words like it, such as "clause", into calls.
    /// `offline` never downloads the main model, and fails if it is not there.
    public init(name: WakeName, offline: Bool = false) async throws {
        try await self.init(name: name, offline: offline) {
            try await CtcModels.downloadAndLoad(to: folder(.parakeetCtc110m), variant: .ctc110m)
        }
    }

    init(name: WakeName, offline: Bool = false,
         loadSpotter: @escaping @Sendable () async throws -> CtcModels) async throws {
        silenceLog()
        self.name = name
        self.loadSpotter = loadSpotter
        recognizer = AsrManager(models: try await ModelLoader.shared.load(offline: offline) {
            if offline {
                try requireModels(ModelNames.ASR.requiredModels.union([ModelNames.ASR.vocabularyFile]),
                                  in: folder(.parakeetV2))
            }
            return try await AsrModels.downloadAndLoad(to: folder(.parakeetV2), version: .v2)
        })
    }

    /// Loads the smaller model, which the first time is a download of 100 MB,
    /// if there are terms to listen for. Until this has succeeded, `transcribe`
    /// writes what it hears and does not look at its words.
    public func prepare(words: [String]) async throws {
        let terms = terms(in: words)
        guard !terms.isEmpty else { return }
        let (spotter, session) = try await ModelLoader.shared.load { [loadSpotter] in
            let spotter = try await loadSpotter()
            return (spotter, try await Self.session(for: terms, spotter))
        }
        self.spotter = spotter
        boost = (terms, session)
    }

    public func transcribe(_ samples: [Float], words: [String]) async throws -> String {
        guard samples.count >= ASRConstants.minimumRequiredSamples(forSampleRate: sampleRate) else { return "" }
        let heard = try await recognize(samples)
        let terms = terms(in: words)
        guard let spotter, !terms.isEmpty else { return heard.text }
        return try await corrected(heard.text, for: name) {
            if boost?.terms != terms {
                // Noted first, so that a failure is not repeated for each piece.
                boost = (terms, nil)
                boost = (terms, try await Self.session(for: terms, spotter))
            }
            return await boost?.session?
                .rescore(text: heard.text, tokenTimings: heard.tokenTimings ?? [], audioSamples: samples)?.text
        }
    }

    /// What it hears before the terms are looked at.
    func recognize(_ samples: [Float]) async throws -> (text: String, tokenTimings: [TokenTiming]?) {
        var state = TdtDecoderState.make(decoderLayers: await recognizer.decoderLayerCount)
        let result = try await recognizer.transcribe(samples, decoderState: &state)
        return (result.text, result.tokenTimings)
    }

    private func terms(in words: [String]) -> [String] { words.filter { !name.isName($0) } }

    private static func session(for terms: [String], _ spotter: CtcModels) async throws -> VocabularyBoostingSession {
        try await VocabularyBoostingSession(
            vocabulary: CustomVocabularyContext(terms: terms.map { CustomVocabularyTerm(text: $0) }),
            ctcModels: spotter)
    }
}

/// `plain` as `correct` would have it, or as it is if that fails or would
/// change what the text asks of the agent.
nonisolated(nonsending) func corrected(
    _ plain: String, for name: WakeName, by correct: () async throws -> String?
) async throws -> String {
    do {
        guard let text = try await correct(), name.isAddressed(alike: text, plain) else { return plain }
        return text
    } catch {
        // Being cancelled is not a failure to correct.
        try Task.checkCancellation()
        if error is CancellationError { throw error }
        return plain
    }
}
