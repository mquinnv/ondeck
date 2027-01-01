import Foundation
import Testing
@testable import EarshotCore

private func voice(_ name: String, label: String, spellings: [String] = [], embeddings: [[Float]] = [[1, 0]],
                   model: String = "model", microphone: String = "mic", owner: Bool = false) -> Voice {
    Voice(name: name, label: label, spellings: spellings, embeddings: embeddings,
          model: model, microphone: microphone, owner: owner)
}

private let alex = voice("alex", label: "Player One", spellings: ["alix", "alecks"],
                         embeddings: [[0.125, 0.375], [0.625, 0.875]], owner: true)
private let sam = voice("sam", label: "Player Two", spellings: ["sammy"], embeddings: [[0.25, 0.75]])

@Suite final class VoiceStoreTests {
    private let root: URL
    private let directory: URL
    private let file: URL
    private let store: VoiceStore

    init() {
        root = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
        directory = root.appending(path: "state")
        file = directory.appending(path: "voices.json")
        store = VoiceStore(directory: directory)
    }

    deinit {
        // Undo what a test did to make something fail, or nothing can be removed.
        chmod(root.path, 0o700)
        chflags(file.path, 0)
        try? FileManager.default.removeItem(at: root)
    }

    private func stored() throws -> [Voice] { try store.load(model: "model", microphone: "mic") }
    private func contents() throws -> String { try String(contentsOf: file, encoding: .utf8) }
    private func listing() throws -> [String] { try FileManager.default.contentsOfDirectory(atPath: directory.path) }
    private func isExcludedFromBackup() throws -> Bool? {
        // A fresh URL, because one already used may answer from its cache.
        try URL(filePath: directory.path, directoryHint: .isDirectory)
            .resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup
    }
    private func mode(_ url: URL) throws -> Int? {
        try FileManager.default.attributesOfItem(atPath: url.path)[.posixPermissions] as? Int
    }

    @Test func loadBeforeAnythingIsSavedIsEmpty() throws {
        #expect(try stored() == [])
    }

    @Test func saveLoadForget() throws {
        try store.save(alex)
        try store.save(sam)
        #expect(try stored() == [alex, sam])
        #expect(try store.forget("alex"))
        #expect(try stored() == [sam])
        #expect(try !store.forget("alex"))
    }

    @Test func forgetBeforeAnythingIsSavedFindsNobody() throws {
        #expect(try !store.forget("alex"))
    }

    @Test func forgetThrowsWhenItCannotLook() throws {
        try store.save(alex)
        chmod(root.path, 0)
        #expect(throws: VoiceStoreError.unreadable) { try store.forget("alex") }
    }

    @Test func forgetProtectsTheDirectoryAgain() throws {
        try store.save(alex)
        chmod(directory.path, 0o755)
        var url = directory
        var values = URLResourceValues()
        values.isExcludedFromBackup = false
        try url.setResourceValues(values)
        #expect(try !store.forget("sam"))
        #expect(try mode(directory) == 0o700)
        #expect(try isExcludedFromBackup() == true)
    }

    @Test func onlyTheOwnerCanReadAndNothingElseIsLeftBehind() throws {
        try store.save(alex)
        try store.save(sam)
        _ = try store.forget("sam")
        #expect(try mode(directory) == 0o700)
        #expect(try mode(file) == 0o600)
        #expect(try listing() == ["voices.json"])
    }

    @Test func savingTightensAnExistingDirectory() throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
                                                attributes: [.posixPermissions: 0o755])
        try store.save(alex)
        #expect(try mode(directory) == 0o700)
    }

    @Test func directoryIsExcludedFromBackup() throws {
        try store.save(alex)
        #expect(try isExcludedFromBackup() == true)
    }

    @Test func sameNameReplaces() throws {
        try store.save(alex)
        try store.save(sam)
        let again = voice("Alex", label: "Player One", embeddings: [[0.5, 0.5]], owner: true)
        try store.save(again)
        #expect(try stored() == [again, sam])
    }

    @Test func secondOwnerIsRefused() throws {
        try store.save(alex)
        #expect(throws: VoiceStoreError.secondOwner) {
            try store.save(voice("sam", label: "Player Two", owner: true))
        }
        #expect(try stored() == [alex])
    }

    @Test(arguments: [
        voice("sam", label: "player one"),  // someone else's label
        voice("sam", label: "ALEX"),        // someone else's name
        voice("sam", label: "Sam"),         // their own name
        voice("sam", label: "Alix"),        // someone else's spelling
        voice("sam", label: "Sammy", spellings: ["sammy"]),  // their own spelling
        voice("sam", label: "Not Alex"),    // holds someone else's name
        voice("sam", label: "alecks-two"),  // holds someone else's spelling
        voice("sam", label: "Uncle Sam"),   // holds their own name
        voice("sam", label: "Alex's dad"),  // whose
        voice("sam", label: "Alex\u{2019}s dad"),
        voice("sam", label: "The 'Alex'"),  // in quotes
        voice("sam", label: "'Alex's' dad"),
        voice("sam", label: "\u{2018}Alex\u{2019}s\u{2019} dad"),
        voice("player one", label: "Player Two"),  // a name that is someone else's label
        voice("one", label: "Player Two"),  // a name inside someone else's label
        voice("sam", label: "Player Two", spellings: ["Player One"]),  // a spelling that is someone else's label
        voice("sam", label: "Player Two", spellings: ["player"]),  // a spelling inside both labels
    ])
    func labelThatCouldBeMistakenIsRefused(refused: Voice) throws {
        try store.save(alex)
        let before = try contents()
        #expect(throws: VoiceStoreError.labelTaken) { try store.save(refused) }
        #expect(try contents() == before)
    }

    @Test func partOfAWordInALabelIsNotAName() throws {
        try store.save(voice("al", label: "Player One"))
        try store.save(voice("sam", label: "Alto Sampler"))
        #expect(try stored().count == 2)
    }

    @Test func checkRefusesWhatSaveWouldAndStoresNothing() throws {
        try store.check(alex)
        #expect(!FileManager.default.fileExists(atPath: directory.path))
        try store.save(alex)
        try store.check(alex)
        #expect(throws: VoiceStoreError.labelTaken) { try store.check(voice("sam", label: "Alex")) }
        #expect(throws: VoiceStoreError.secondOwner) {
            try store.check(voice("sam", label: "Player Two", owner: true))
        }
    }

    @Test func allListsEveryModelAndMicrophone() throws {
        #expect(try store.all() == [])
        let old = voice("sam", label: "Player Two", model: "old", microphone: "other")
        try store.save(alex)
        try store.save(old)
        #expect(try store.all() == [alex, old])
    }

    @Test func forgetLeavesNoTraceAndSamUnchanged() throws {
        try store.save(alex)
        try store.save(sam)
        let traces = ["alex", "alix", "alecks", "Player One", "0.125", "0.375", "0.625", "0.875"]
        let before = try contents()
        for trace in traces { #expect(before.localizedCaseInsensitiveContains(trace)) }
        #expect(try store.forget("ALEX"))
        let after = try contents()
        for trace in traces { #expect(!after.localizedCaseInsensitiveContains(trace)) }
        #expect(try stored() == [sam])
    }

    @Test func forgetReachesVoicesFromAnotherModelOrMicrophone() throws {
        try store.save(voice("alex", label: "Player One", model: "old", microphone: "other"))
        #expect(try store.forget("alex"))
        #expect(try !contents().contains("alex"))
    }

    @Test func loadLeavesOutOtherModelsAndMicrophones() throws {
        try store.save(alex)
        try store.save(voice("sam", label: "Player Two", model: "old"))
        #expect(try stored() == [alex])
        try store.save(voice("sam", label: "Player Two", microphone: "other"))
        #expect(try stored() == [alex])
    }

    @Test func leftoverTemporaryFileIsRemoved() throws {
        try store.save(sam)
        // What a process killed between writing and renaming would leave.
        try Data("alex".utf8).write(to: directory.appending(path: "voices.json.tmp-dead"))
        _ = try store.forget("alex")
        #expect(try listing() == ["voices.json"])
    }

    @Test func corruptFileThrowsAndIsLeftAsItWas() throws {
        try store.save(alex)
        let junk = #"[{"name":"alex""#
        try Data(junk.utf8).write(to: file)
        #expect(throws: VoiceStoreError.corrupt) { try stored() }
        #expect(throws: VoiceStoreError.corrupt) { try store.save(sam) }
        #expect(throws: VoiceStoreError.corrupt) { try store.forget("alex") }
        #expect(try contents() == junk)
    }

    @Test func failedWriteLeavesNoTemporaryFile() throws {
        try store.save(alex)
        // The new file can be written, but not put in the place of this one.
        #expect(chflags(file.path, UInt32(UF_IMMUTABLE)) == 0)
        #expect(throws: VoiceStoreError.unwritable) { try store.save(sam) }
        #expect(try listing() == ["voices.json"])
        #expect(try stored() == [alex])
    }

    @Test func voiceThatCannotBeWrittenLeavesTheFileAlone() throws {
        try store.save(alex)
        let before = try contents()
        #expect(throws: VoiceStoreError.unwritable) {
            try store.save(voice("sam", label: "Player Two", embeddings: [[.nan]]))
        }
        #expect(try contents() == before)
        #expect(try listing() == ["voices.json"])
    }
}
