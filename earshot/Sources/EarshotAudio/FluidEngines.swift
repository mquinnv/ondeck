import FluidAudio
import Foundation

// FluidAudio downloads each model from Hugging Face the first time it is
// loaded. After that nothing here uses the network.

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
    public nonisolated let chunkSize = VadManager.chunkSize
    private let detector: VadManager
    private var state = VadStreamState.initial()

    public init() async throws {
        silenceLog()
        // It adds "Models" itself.
        detector = try await VadManager(modelDirectory: modelDirectory.deletingLastPathComponent())
    }

    public func isSpeech(_ chunk: [Float]) async throws -> Bool {
        // The pause is for the segmenter to judge, so quiet counts at once.
        let config = VadSegmentationConfig(minSilenceDuration: 0)
        state = try await detector.processStreamingChunk(chunk, state: state, config: config).state
        return state.triggered
    }
}

/// WeSpeaker voice embeddings: 256 numbers.
public actor WeSpeakerEmbedder: Embedder {
    public nonisolated let model = ModelNames.Diarizer.embedding
    /// The most the model takes in at once.
    private static let longest = sampleRate * 10
    private let extractor = DiarizerManager()

    public init() async throws {
        silenceLog()
        extractor.initialize(models: try await DiarizerModels.download(to: folder(.diarizer)))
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
    private let agentName: String
    private let recognizer: AsrManager
    private let spotter: CtcModels
    private var boost: (words: [String], session: VocabularyBoostingSession)?

    /// `agentName` is listened for besides the words of each call.
    public init(agentName: String) async throws {
        silenceLog()
        self.agentName = agentName
        recognizer = AsrManager(
            models: try await AsrModels.downloadAndLoad(to: folder(.parakeetV2), version: .v2))
        spotter = try await CtcModels.downloadAndLoad(to: folder(.parakeetCtc110m), variant: .ctc110m)
    }

    public func transcribe(_ samples: [Float], words: [String]) async throws -> String {
        guard samples.count >= ASRConstants.minimumRequiredSamples(forSampleRate: sampleRate) else { return "" }
        let heard = try await recognize(samples)
        let boosted = try await session(for: words)
            .rescore(text: heard.text, tokenTimings: heard.tokenTimings ?? [], audioSamples: samples)
        return boosted?.text ?? heard.text
    }

    /// What it hears before the terms are looked at.
    func recognize(_ samples: [Float]) async throws -> (text: String, tokenTimings: [TokenTiming]?) {
        var state = TdtDecoderState.make(decoderLayers: await recognizer.decoderLayerCount)
        let result = try await recognizer.transcribe(samples, decoderState: &state)
        return (result.text, result.tokenTimings)
    }

    private func session(for words: [String]) async throws -> VocabularyBoostingSession {
        if let boost, boost.words == words { return boost.session }
        // Of the agent's name only a near miss may be corrected. By default
        // "Cloud saves are on" becomes "Claude saves are on", which is a call.
        let name = CustomVocabularyTerm(text: agentName, minSimilarity: 0.8)
        let others = words.filter { $0.caseInsensitiveCompare(agentName) != .orderedSame }
        let terms = [name] + others.map { CustomVocabularyTerm(text: $0) }
        let session = try await VocabularyBoostingSession(
            vocabulary: CustomVocabularyContext(terms: terms), ctcModels: spotter)
        boost = (words, session)
        return session
    }
}
