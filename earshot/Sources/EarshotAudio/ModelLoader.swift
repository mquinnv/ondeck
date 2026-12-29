import FluidAudio
import Foundation

public enum ModelError: Error, Equatable, CustomStringConvertible, Sendable {
    case notDownloaded, notOnThisMac, unusable

    public var description: String {
        switch self {
        case .notDownloaded: """
            the speech models could not be downloaded: check the network and the free space on the disk, \
            and try again
            """
        case .notOnThisMac: "the speech models are not on this Mac yet: run `earshot enroll` once"
        case .unusable: """
            a speech model could not be loaded: if this happens again, delete \
            ~/Library/Application Support/ondeck/earshot/Models and it will be downloaded anew
            """
        }
    }
}

/// Loads models from the disk, and lets FluidAudio use the network only while
/// it fetches one that is missing. Left to itself, it would also download a
/// model again whenever loading it fails.
actor ModelLoader {
    static let shared = ModelLoader()

    private var last: Task<Void, Never>?

    /// One at a time, since FluidAudio has one offline setting for the whole program.
    /// `offline` never lets it use the network: a model that is missing is an error.
    func load<Model: Sendable>(offline: Bool = false,
                               _ body: @escaping @Sendable () async throws -> Model) async throws -> Model {
        let task = Task { [last] in
            await last?.value
            return try await Self.load(offline: offline, body)
        }
        last = Task { _ = await task.result }
        return try await withTaskCancellationHandler { try await task.value } onCancel: { task.cancel() }
    }

    private static func load<Model: Sendable>(offline: Bool,
                                              _ body: @Sendable () async throws -> Model) async throws -> Model {
        ModelHub.offlineMode = true
        do {
            do {
                return try await body()
            } catch DownloadError.modelMissing, DownloadError.networkDisabled {
                if offline { throw ModelError.notOnThisMac }
                ModelHub.offlineMode = false
                defer { ModelHub.offlineMode = true }
                do {
                    return try await body()
                } catch let error where !(error is URLError || error is CancellationError) {
                    // A full disk, for one. The files already there are not to blame.
                    throw ModelError.notDownloaded
                }
            }
        } catch let error as ModelError {
            throw error
        } catch is DownloadError {
            // Its text can quote what the server sent.
            throw ModelError.notDownloaded
        } catch let error where error is URLError || error is CancellationError {
            throw error
        } catch {
            throw ModelError.unusable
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
