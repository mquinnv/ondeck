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
    public nonisolated let chunkSize = VadManager.chunkSize
    private let detector: VadManager
    private var state = VadStreamState.initial()

    public init() async throws {
        silenceLog()
        detector = try await ModelLoader.shared.load {
            // It adds "Models" itself.
            try await VadManager(modelDirectory: modelDirectory.deletingLastPathComponent())
        }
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
    private var spotter: CtcModels?
    private var boost: (terms: [String], session: VocabularyBoostingSession)?

    /// The agent's name is never listened for in particular: that would turn
    /// words like it, such as "clause", into calls.
    public init(name: WakeName) async throws {
        silenceLog()
        self.name = name
        recognizer = AsrManager(models: try await ModelLoader.shared.load {
            try await AsrModels.downloadAndLoad(to: folder(.parakeetV2), version: .v2)
        })
    }

    /// The smaller model is loaded, and the first time downloaded, by the first
    /// call that has terms to listen for.
    public func transcribe(_ samples: [Float], words: [String]) async throws -> String {
        guard samples.count >= ASRConstants.minimumRequiredSamples(forSampleRate: sampleRate) else { return "" }
        let heard = try await recognize(samples)
        let terms = words.filter { !name.isName($0) }
        guard !terms.isEmpty else { return heard.text }
        let boosted = try await session(for: terms)
            .rescore(text: heard.text, tokenTimings: heard.tokenTimings ?? [], audioSamples: samples)
        guard let boosted, !name.isAdded(by: boosted.text, to: heard.text) else { return heard.text }
        return boosted.text
    }

    /// What it hears before the terms are looked at.
    func recognize(_ samples: [Float]) async throws -> (text: String, tokenTimings: [TokenTiming]?) {
        var state = TdtDecoderState.make(decoderLayers: await recognizer.decoderLayerCount)
        let result = try await recognizer.transcribe(samples, decoderState: &state)
        return (result.text, result.tokenTimings)
    }

    private func session(for terms: [String]) async throws -> VocabularyBoostingSession {
        if let boost, boost.terms == terms { return boost.session }
        let spotter = if let spotter { spotter } else {
            try await ModelLoader.shared.load {
                try await CtcModels.downloadAndLoad(to: folder(.parakeetCtc110m), variant: .ctc110m)
            }
        }
        self.spotter = spotter
        let session = try await VocabularyBoostingSession(
            vocabulary: CustomVocabularyContext(terms: terms.map { CustomVocabularyTerm(text: $0) }),
            ctcModels: spotter)
        boost = (terms, session)
        return session
    }
}
