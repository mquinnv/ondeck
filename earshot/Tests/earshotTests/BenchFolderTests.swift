import EarshotCore
import Foundation
import Testing
@testable import earshot

/// A new empty folder, gone again after `body`.
@discardableResult private func withTemporaryFolder<T>(_ body: (URL) throws -> T) throws -> T {
    let folder = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: false)
    defer { try? FileManager.default.removeItem(at: folder) }
    return try body(folder)
}

private func makeFolder(_ url: URL) throws {
    try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
}

private func mode(_ url: URL) throws -> Int {
    try #require(FileManager.default.attributesOfItem(atPath: url.path)[.posixPermissions] as? Int)
}

private func exists(_ url: URL) -> Bool { FileManager.default.fileExists(atPath: url.path) }

private let line = ShownLine(number: 1, kind: .call, shown: 5.25)

@Suite struct BenchFolderCheckTests {
    private func check(_ folder: URL, home: URL, isSynced: (URL) -> Bool = BenchFolder.isSynced,
                       isLocal: (URL) -> Bool = BenchFolder.isLocal) throws -> URL {
        try BenchFolder.check(folder.path, home: home, isSynced: isSynced, isLocal: isLocal)
    }

    @Test func aNewOrEmptyFolderWillDo() throws {
        try withTemporaryFolder { home in
            let folder = home.appending(path: "test")
            #expect(try check(folder, home: home).lastPathComponent == "test")
            #expect(!exists(folder))
            try makeFolder(folder)
            #expect(try check(folder, home: home).lastPathComponent == "test")
        }
    }

    @Test func aFolderThatHoldsAnythingIsRefused() throws {
        try withTemporaryFolder { home in
            let folder = home.appending(path: "test")
            try makeFolder(folder)
            try Data().write(to: folder.appending(path: ".hidden"))
            #expect(throws: BenchError.notEmpty) { try check(folder, home: home) }
            #expect(throws: BenchError.notEmpty) { try check(folder.appending(path: ".hidden"), home: home) }
        }
    }

    @Test func theFolderAboveMustExist() throws {
        try withTemporaryFolder { home in
            #expect(throws: BenchError.noParent) { try check(home.appending(path: "a/b"), home: home) }
        }
    }

    @Test func gitWorkTreesAreRefused() throws {
        try withTemporaryFolder { home in
            let inner = home.appending(path: "code/inner")
            try makeFolder(inner)
            try makeFolder(home.appending(path: "code/.git"))
            #expect(throws: BenchError.inGit) { try check(inner.appending(path: "test"), home: home) }
            #expect(throws: BenchError.inGit) { try check(inner, home: home) }
            // A linked work tree has a file of that name.
            let linked = home.appending(path: "linked")
            try makeFolder(linked)
            try Data("gitdir: x".utf8).write(to: linked.appending(path: ".git"))
            #expect(throws: BenchError.inGit) { try check(linked.appending(path: "test"), home: home) }
        }
    }

    @Test(arguments: ["Library/Mobile Documents", "Library/CloudStorage"])
    func cloudFoldersAreRefused(path: String) throws {
        try withTemporaryFolder { home in
            let cloud = home.appending(path: path)
            try makeFolder(cloud.appending(path: "Some Drive"))
            #expect(throws: BenchError.inCloud) { try check(cloud.appending(path: "Some Drive/test"), home: home) }
            // By another way in, or in another case where that makes no difference.
            let link = home.appending(path: "link")
            try FileManager.default.createSymbolicLink(at: link, withDestinationURL: cloud.appending(path: "Some Drive"))
            #expect(throws: BenchError.inCloud) { try check(link.appending(path: "test"), home: home) }
            #expect(throws: BenchError.inCloud) { try check(link, home: home) }
            let shouted = home.appending(path: path.uppercased())
            if exists(shouted) {
                #expect(throws: BenchError.inCloud) { try check(shouted.appending(path: "test"), home: home) }
            }
        }
    }

    @Test(arguments: ["Dropbox", "Dropbox (Personal)", "Google Drive", "GoogleDrive", "OneDrive", "OneDrive - Work",
                      "Box", "box sync", "Box - Work", "My Drive", "My Drive (work)"])
    func foldersOfOtherSyncProgramsAreRefused(name: String) throws {
        try withTemporaryFolder { home in
            let root = home.appending(path: name)
            try makeFolder(root.appending(path: "inner"))
            #expect(throws: BenchError.inCloud) { try check(root.appending(path: "inner/test"), home: home) }
        }
    }

    /// The program can keep its folder elsewhere, with a link to it at home.
    @Test func aSyncFolderKeptElsewhereIsRefused() throws {
        try withTemporaryFolder { home in
            let real = home.appending(path: "disk/files")
            try makeFolder(real)
            try FileManager.default.createSymbolicLink(at: home.appending(path: "Dropbox"), withDestinationURL: real)
            #expect(throws: BenchError.inCloud) { try check(real.appending(path: "test"), home: home) }
        }
    }

    @Test func aSyncthingFolderIsRefused() throws {
        try withTemporaryFolder { home in
            let inner = home.appending(path: "Sync/inner")
            try makeFolder(inner)
            try makeFolder(home.appending(path: "Sync/.stfolder"))
            #expect(throws: BenchError.inCloud) { try check(inner.appending(path: "test"), home: home) }
        }
    }

    @Test func aDiskThatIsNotLocalIsRefused() throws {
        try withTemporaryFolder { home in
            var asked: [String] = []
            #expect(throws: BenchError.notLocal) {
                try check(home.appending(path: "test"), home: home, isLocal: {
                    asked.append($0.lastPathComponent)
                    return false
                })
            }
            // The new folder does not exist yet, so the one above it answers.
            #expect(asked == [home.lastPathComponent])
        }
    }

    @Test func whatIsSyncedAndLocal() throws {
        try withTemporaryFolder { home in
            for name in ["plain", "Boxes", "Box of photos", "Dropbox", "marked/.stfolder"] { try makeFolder(home.appending(path: name)) }
            #expect(!BenchFolder.isSynced(home.appending(path: "plain")))
            #expect(!BenchFolder.isSynced(home.appending(path: "Boxes")))
            #expect(!BenchFolder.isSynced(home.appending(path: "Box of photos")))
            #expect(!BenchFolder.isSynced(home.appending(path: "missing")))
            #expect(BenchFolder.isSynced(home.appending(path: "Dropbox")))
            #expect(BenchFolder.isSynced(home.appending(path: "marked")))
            #expect(BenchFolder.isLocal(home))
            // Cannot be told, so it is taken not to be.
            #expect(!BenchFolder.isLocal(home.appending(path: "missing")))
        }
    }

    /// The folder the instructions name, with the real home folder. Nothing is made there.
    @Test func theFolderInTheInstructionsIsAccepted() throws {
        let folder = URL(filePath: "/Users/Shared/earshot-\(UUID().uuidString)")
        #expect(try check(folder, home: FileManager.default.homeDirectoryForCurrentUser).path == folder.path)
        #expect(!exists(folder))
    }

    @Test func aSyncedDesktopIsRefusedAndAnotherIsNot() throws {
        try withTemporaryFolder { home in
            let desktop = home.appending(path: "Desktop")
            try makeFolder(desktop.appending(path: "inner"))
            let folder = desktop.appending(path: "inner/test")
            #expect(throws: BenchError.inCloud) {
                try check(folder, home: home) { $0.lastPathComponent == "Desktop" }
            }
            #expect(try check(folder, home: home).lastPathComponent == "test")
        }
    }
}

@Suite struct BenchFolderTests {
    @Test func everythingIsPrivateAndOutOfBackupsBeforeAnySound() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: true)
            #expect(try mode(url) == 0o700)
            #expect(try url.resourceValues(forKeys: [.isExcludedFromBackupKey]).isExcludedFromBackup == true)
            #expect(try FileManager.default.contentsOfDirectory(atPath: url.path) == [BenchFolder.infoName])
            let file = try folder.makeSoundFile("person-1.wav")
            try file.add([0.5, -0.25, 1e-7])
            file.close()
            try folder.add(BenchInfo.Take(file: "person-1.wav", label: "Player One", lines: [line]))
            for name in ["person-1.wav", BenchFolder.infoName] {
                #expect(try mode(url.appending(path: name)) == 0o600)
            }
            #expect(try readSound(url.appending(path: "person-1.wav")) == [0.5, -0.25, 1e-7])
            let info = try BenchFolder.info(in: url)
            #expect(info.hey)
            #expect(info.takes == [BenchInfo.Take(file: "person-1.wav", label: "Player One", lines: [line])])
        }
    }

    /// A crash while noting a take must not cost what was noted before.
    @Test func theNotesAreReplacedInOneStep() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: true)
            let notes = url.appending(path: BenchFolder.infoName), before = home.appending(path: "before")
            try FileManager.default.linkItem(at: notes, to: before)
            try folder.add(BenchInfo.Take(file: "talk.wav", label: nil, lines: [line]))
            #expect(try BenchFolder.info(in: url).takes.count == 1)
            #expect(try JSONDecoder().decode(BenchInfo.self, from: Data(contentsOf: before)).takes.isEmpty)
            #expect(try mode(notes) == 0o600)
            #expect(try FileManager.default.contentsOfDirectory(atPath: url.path) == [BenchFolder.infoName])
        }
    }

    @Test(arguments: [true, false]) func deletingRemovesNotesLeftHalfWritten(isFirst: Bool) throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            if isFirst { try makeFolder(url) } else { _ = try BenchFolder(creating: url, hey: false) }
            try Data("{".utf8).write(to: url.appending(path: "earshot-room-test.json.tmp"))
            try BenchFolder.delete(url.path)
            #expect(!exists(url))
        }
    }

    @Test func aRecordingThatCannotBeDeletedIsSaidToBeThere() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: false)
            try folder.makeSoundFile("talk.wav").close()
            try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: url.path)
            defer { try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path) }
            let error = #expect(throws: BenchError.self) { try BenchFolder.delete(url.path) }
            let text = message(for: try #require(error))
            #expect(text.contains("could not be deleted") && text.contains("still") && text.contains("/test"))
            #expect(discard(folder).contains("could NOT be deleted"))
        }
    }

    @Test func aSecondAttemptToDeleteSaysTheSameAsTheFirst() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "kept")
            let folder = try BenchFolder(creating: url, hey: false)
            try Data("mine".utf8).write(to: url.appending(path: "notes.txt"))
            for _ in 0..<2 { #expect(throws: BenchError.otherFiles) { try folder.cancel() } }
        }
        try withTemporaryFolder { home in
            let folder = try BenchFolder(creating: home.appending(path: "test"), hey: false)
            try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: home.path)
            defer { try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: home.path) }
            for _ in 0..<2 { #expect(throws: BenchError.folderStays) { try folder.cancel() } }
        }
        // While it is still there, trying again can help.
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: false)
            try FileManager.default.setAttributes([.posixPermissions: 0o500], ofItemAtPath: url.path)
            #expect(throws: BenchError.self) { try folder.cancel() }
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
            for _ in 0..<2 { try folder.cancel() }
            #expect(!exists(url))
        }
    }

    @Test func anEmptyFolderThatWasOpenToOthersIsClosed() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            try makeFolder(url)
            try FileManager.default.setAttributes([.posixPermissions: 0o777], ofItemAtPath: url.path)
            _ = try BenchFolder(creating: url, hey: false)
            #expect(try mode(url) == 0o700)
        }
    }

    @Test func onlyAFinishedRecordingIsRead() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            #expect(throws: BenchError.nothingThere) { try BenchFolder.info(in: url) }
            let folder = try BenchFolder(creating: url, hey: false)
            #expect(throws: BenchError.unfinished) { try BenchFolder.info(in: url).finished() }
            for file in BenchFolder.soundNames {
                try folder.add(BenchInfo.Take(file: file, label: file == "talk.wav" ? nil : file, lines: [line]))
            }
            #expect(try BenchFolder.info(in: url).finished().people.map(\.label) == ["person-1.wav", "person-2.wav"])
        }
    }

    @Test func deletingRemovesTheRecordingAndItsFolder() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: false)
            try folder.makeSoundFile("talk.wav").close()
            // Finder leaves these behind.
            try Data().write(to: url.appending(path: ".DS_Store"))
            try BenchFolder.delete(url.path)
            #expect(!exists(url))
            #expect(throws: BenchError.nothingThere) { try BenchFolder.delete(url.path) }
        }
    }

    @Test func whatBenchDidNotMakeIsLeftAlone() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            try makeFolder(url)
            #expect(throws: BenchError.nothingThere) { try BenchFolder.delete(url.path) }
            let sound = url.appending(path: "talk.wav")
            try Data("mine".utf8).write(to: sound)
            #expect(throws: BenchError.notOurs) { try BenchFolder.delete(url.path) }
            for text in ["{}", "not JSON", #"{"format":"other","hey":false,"takes":[]}"#] {
                try Data(text.utf8).write(to: url.appending(path: BenchFolder.infoName))
                #expect(throws: BenchError.notOurs) { try BenchFolder.delete(url.path) }
            }
            #expect(exists(sound))
            #expect(throws: BenchError.notOurs) { try BenchFolder.delete(sound.path) }
        }
    }

    @Test func aFileSomeoneElsePutThereStaysAndSoDoesTheFolder() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: false)
            try folder.makeSoundFile("talk.wav").close()
            try Data("mine".utf8).write(to: url.appending(path: "notes.txt"))
            #expect(throws: BenchError.otherFiles) { try BenchFolder.delete(url.path) }
            #expect(try FileManager.default.contentsOfDirectory(atPath: url.path) == ["notes.txt"])
        }
    }

    /// Stopping comes at any moment, also while a take is being written.
    @Test func afterCancellingNothingMoreIsWritten() throws {
        try withTemporaryFolder { home in
            let url = home.appending(path: "test")
            let folder = try BenchFolder(creating: url, hey: false)
            let file = try folder.makeSoundFile("person-1.wav")
            try folder.cancel()
            #expect(!exists(url))
            // An error and Control-C can come together.
            try folder.cancel()
            try file.add([1])
            file.close()
            #expect(throws: BenchError.cancelled) { try folder.makeSoundFile("person-2.wav") }
            #expect(throws: BenchError.cancelled) {
                try folder.add(BenchInfo.Take(file: "person-1.wav", label: "Player One", lines: []))
            }
            #expect(!exists(url))
        }
    }
}

/// What the user is told when a recording is stopped, and whether it is true.
@Suite struct DiscardTests {
    private let deleted = "Stopped. What was recorded is deleted."

    /// A recording with some sound in it, and another place to move it to.
    private func withRecording(_ body: (BenchFolder, _ place: URL, _ elsewhere: URL) throws -> Void) throws {
        try withTemporaryFolder { home in
            let place = home.appending(path: "test")
            let folder = try BenchFolder(creating: place, hey: false)
            try folder.makeSoundFile("person-1.wav").add([1, 2, 3])
            try body(folder, place, home.appending(path: "elsewhere"))
        }
    }

    private func saysItIsMissing(_ text: String, at place: URL) -> Bool {
        text.contains("not found") && text.contains(place.path) && text.contains("moved") && text.contains("Trash")
            && text.contains("by hand") && !text.contains("is deleted")
    }

    @Test func aRecordingThatWasDeletedIsSaidToBeEachTime() throws {
        try withRecording { folder, place, _ in
            for _ in 0..<2 { #expect(discard(folder) == deleted) }
            #expect(!exists(place))
        }
    }

    @Test func aFolderMovedDuringATakeIsNotSaidToBeDeleted() throws {
        try withRecording { folder, place, elsewhere in
            try FileManager.default.moveItem(at: place, to: elsewhere)
            for _ in 0..<2 { #expect(saysItIsMissing(discard(folder), at: place)) }
            #expect(exists(elsewhere.appending(path: "person-1.wav")))
        }
    }

    @Test func aFolderThatIsBackIsDeletedAfterAll() throws {
        try withRecording { folder, place, elsewhere in
            try FileManager.default.moveItem(at: place, to: elsewhere)
            #expect(saysItIsMissing(discard(folder), at: place))
            try FileManager.default.moveItem(at: elsewhere, to: place)
            for _ in 0..<2 { #expect(discard(folder) == deleted) }
            #expect(!exists(place))
        }
    }

    @Test func anEmptiedFolderOrAMissingSoundIsNotSaidToBeDeleted() throws {
        for isEmptied in [true, false] {
            try withRecording { folder, place, elsewhere in
                try makeFolder(elsewhere)
                for name in isEmptied ? ["person-1.wav", BenchFolder.infoName] : ["person-1.wav"] {
                    try FileManager.default.moveItem(at: place.appending(path: name), to: elsewhere.appending(path: name))
                }
                for _ in 0..<2 { #expect(saysItIsMissing(discard(folder), at: place)) }
            }
        }
    }

    @Test func anotherFolderInItsPlaceIsLeftAlone() throws {
        for isRecording in [true, false] {
            try withRecording { folder, place, elsewhere in
                try FileManager.default.moveItem(at: place, to: elsewhere)
                if isRecording { _ = try BenchFolder(creating: place, hey: false) } else { try makeFolder(place) }
                let sound = place.appending(path: "person-1.wav")
                try Data("mine".utf8).write(to: sound)
                for _ in 0..<2 { #expect(saysItIsMissing(discard(folder), at: place)) }
                #expect(exists(sound))
            }
        }
    }

    @Test func aFolderThatCannotBeReadIsStillThere() throws {
        try withRecording { folder, place, _ in
            try FileManager.default.setAttributes([.posixPermissions: 0], ofItemAtPath: place.path)
            defer { try? FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: place.path) }
            #expect(discard(folder).contains("could NOT be deleted"))
        }
    }

    @Test func beforeAnySoundThereIsNothingToWarnOf() throws {
        try withTemporaryFolder { home in
            for isMoved in [true, false] {
                let place = home.appending(path: "test-\(isMoved)")
                let folder = try BenchFolder(creating: place, hey: false)
                if isMoved { try FileManager.default.moveItem(at: place, to: home.appending(path: "elsewhere")) }
                for _ in 0..<2 { #expect(discard(folder) == "Stopped. Nothing was recorded.") }
                #expect(!exists(place))
            }
        }
    }
}
