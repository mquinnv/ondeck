import FluidAudio
import Foundation
import Synchronization
import Testing
@testable import EarshotAudio

/// No model is loaded here, only the order of things around it.
@Suite(.serialized) struct ModelLoaderTests {
    private struct Damaged: Error {}

    /// Whether the network was allowed at each try.
    private func tries(offline: Bool = false, _ body: @escaping @Sendable (Int) throws -> Void) async
        -> (network: [Bool], error: (any Error)?) {
        let network = Mutex<[Bool]>([])
        do {
            try await ModelLoader().load(offline: offline) {
                let count = network.withLock { $0.append(!ModelHub.offlineMode); return $0.count }
                try body(count)
            }
            return (network.withLock { $0 }, nil)
        } catch {
            return (network.withLock { $0 }, error)
        }
    }

    @Test func aModelThatIsThereNeedsNoNetwork() async {
        let (network, error) = await tries { _ in }
        #expect(network == [false])
        #expect(error == nil)
    }

    @Test(arguments: [DownloadError.modelMissing(repo: "x", missing: ["y"]), .networkDisabled(operation: "x")])
    func aMissingModelIsDownloaded(missing: DownloadError) async {
        let (network, error) = await tries { if $0 == 1 { throw missing } }
        #expect(network == [false, true])
        #expect(error == nil)
        #expect(ModelHub.offlineMode)
    }

    @Test func aDamagedModelIsNotDownloadedAgain() async {
        let (network, error) = await tries { _ in throw Damaged() }
        #expect(network == [false])
        #expect(error as? ModelError == .unusable)
    }

    @Test func aFailedDownloadIsNotRepeatedInTheMessage() async {
        let (network, error) = await tries { count in
            throw count == 1 ? DownloadError.modelMissing(repo: "x", missing: [])
                : .htmlErrorResponse(path: "secret", snippet: "secret")
        }
        #expect(network == [false, true])
        #expect(error as? ModelError == .notDownloaded)
        #expect(ModelHub.offlineMode)
    }

    /// The files that are there are not to blame, so nobody must delete them.
    @Test(arguments: [CocoaError(.fileWriteOutOfSpace), POSIXError(.ENOSPC), Damaged()] as [any Error])
    func anythingElseWhileDownloadingIsNotADamagedModel(failure: any Error) async {
        let (network, error) = await tries { count in
            throw count == 1 ? DownloadError.modelMissing(repo: "x", missing: []) : failure
        }
        #expect(network == [false, true])
        #expect(error as? ModelError == .notDownloaded)
        #expect(ModelError.notDownloaded.description.contains("disk"))
    }

    @Test(arguments: [DownloadError.modelMissing(repo: "x", missing: ["y"]), .networkDisabled(operation: "x")])
    func offlineAMissingModelIsNotDownloaded(missing: DownloadError) async {
        let (network, error) = await tries(offline: true) { _ in throw missing }
        #expect(network == [false])
        #expect(error as? ModelError == .notOnThisMac)
        #expect(ModelHub.offlineMode)
        #expect(ModelError.notOnThisMac.description
            == "the speech models are not on this Mac yet: run `earshot enroll` once")
    }

    @Test func offlineADamagedModelIsNotDownloadedEither() async {
        let (network, error) = await tries(offline: true) { _ in throw Damaged() }
        #expect(network == [false])
        #expect(error as? ModelError == .unusable)
    }

    /// Looked for before FluidAudio is asked, which would make the folder.
    @Test func everyFileOfAModelMustBeThere() throws {
        let folder = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: folder) }
        func check() throws { try requireModels(["a.mlmodelc", "words.json"], in: folder) }
        #expect(throws: ModelError.notOnThisMac) { try check() }
        #expect(!FileManager.default.fileExists(atPath: folder.path))
        let files = ["a.mlmodelc/coremldata.bin", "a.mlmodelc/model.mil", "a.mlmodelc/weights/weight.bin", "words.json"]
        for file in files {
            #expect(throws: ModelError.notOnThisMac) { try check() }
            let place = folder.appending(path: file)
            try FileManager.default.createDirectory(at: place.deletingLastPathComponent(),
                                                    withIntermediateDirectories: true)
            try Data().write(to: place)
            // An empty one is a download that broke off.
            #expect(throws: ModelError.notOnThisMac) { try check() }
            try Data("x".utf8).write(to: place)
        }
        try check()
        try Data("x".utf8).write(to: folder.appending(path: "a.mlmodelc/weights/weight.bin.partial"))
        #expect(throws: ModelError.notOnThisMac) { try check() }
    }

    /// The setting is one for the whole program, so loads must not overlap.
    @Test func loadsWaitForEachOther() async throws {
        let loader = ModelLoader(), running = Mutex(0), most = Mutex(0)
        try await withThrowingTaskGroup { group in
            for _ in 0..<5 {
                group.addTask {
                    try await loader.load {
                        let count = running.withLock { $0 += 1; return $0 }
                        most.withLock { $0 = max($0, count) }
                        try await Task.sleep(for: .milliseconds(5))
                        running.withLock { $0 -= 1 }
                    }
                }
            }
            try await group.waitForAll()
        }
        #expect(most.withLock { $0 } == 1)
    }
}
