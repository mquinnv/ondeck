import FluidAudio
import Foundation

/// The files of one model, and what `earshot models` says about them.
public struct ModelFiles: Sendable {
    public let purpose, size: String
    let repository: Repo
    let names: Set<String>

    static let detector = ModelFiles(purpose: "Is there speech", size: "1 MB", repository: .vad,
                                     names: ModelNames.VAD.requiredModels)
    static let embedder = ModelFiles(purpose: "Whose voice", size: "13 MB", repository: .diarizer,
                                     names: ModelNames.Diarizer.requiredModels)
    static let transcriber = ModelFiles(purpose: "What was said", size: "451 MB", repository: .parakeetV2,
                                        names: ModelNames.ASR.requiredModels.union([ModelNames.ASR.vocabularyFile]))
    static let spotter = ModelFiles(purpose: "Game terms", size: "99 MB", repository: .parakeetCtc110m,
                                    names: ModelNames.CTC.requiredFiles.union(["tokenizer.json"]))

    /// Everything that any command loads.
    public static let all = [detector, embedder, transcriber, spotter]

    /// Whether nothing of it has to be downloaded.
    public var isPresent: Bool { isPresent(in: modelDirectory) }

    func isPresent(in directory: URL) -> Bool {
        let folder = directory.appending(path: repository.folderName)
        // FluidAudio marks what it downloaded of a repository that it takes one version of.
        let marker = try? String(contentsOf: folder.appending(path: ".fluidaudio-revision"), encoding: .utf8)
        let revision = marker?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "main"
        return revision == repository.revision && (try? requireModels(names, in: folder)) != nil
    }

    /// Downloads whatever files of it are missing, and checks that they came.
    public func download() async throws {
        silenceLog()
        try await download(to: modelDirectory, by: ModelLoader.shared) {
            try await ModelHub.download(repository, to: modelDirectory)
        }
    }

    func download(to directory: URL, by loader: ModelLoader,
                  fetch: @escaping @Sendable () async throws -> Void) async throws {
        try await loader.load {
            if isPresent(in: directory) { return }
            if !ModelHub.offlineMode { try await fetch() }
            guard isPresent(in: directory) else {
                throw DownloadError.modelMissing(repo: repository.folderName, missing: [])
            }
        }
    }
}

/// Throws unless each of `names` is whole in `folder`. FluidAudio looks too, but
/// makes the folder first, and does not notice a weight file that is not there.
func requireModels(_ names: some Sequence<String>, in folder: URL) throws {
    let files = names.flatMap { name in
        name.hasSuffix(".mlmodelc")
            ? ["coremldata.bin", "model.mil", "weights/weight.bin"].map { "\(name)/\($0)" } : [name]
    }
    for file in files.map({ folder.appending(path: $0).path }) {
        var info = stat()
        // A download that broke off leaves its part beside the place of the file.
        guard stat(file, &info) == 0, info.st_size > 0, stat(file + ".partial", &info) != 0 else {
            throw ModelError.notOnThisMac
        }
    }
}
