import FluidAudio
import Foundation

public enum ModelError: Error, Equatable, CustomStringConvertible, Sendable {
    case notDownloaded, unusable

    public var description: String {
        switch self {
        case .notDownloaded: "the speech models could not be downloaded: check the network and try again"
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
    func load<Model: Sendable>(_ body: @escaping @Sendable () async throws -> Model) async throws -> Model {
        let task = Task { [last] in
            await last?.value
            return try await Self.load(body)
        }
        last = Task { _ = await task.result }
        return try await withTaskCancellationHandler { try await task.value } onCancel: { task.cancel() }
    }

    private static func load<Model: Sendable>(_ body: @Sendable () async throws -> Model) async throws -> Model {
        ModelHub.offlineMode = true
        do {
            do {
                return try await body()
            } catch DownloadError.modelMissing, DownloadError.networkDisabled {
                ModelHub.offlineMode = false
                defer { ModelHub.offlineMode = true }
                return try await body()
            }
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
