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
    private func check(_ folder: URL, home: URL, isSynced: (URL) -> Bool = { _ in false }) throws -> URL {
        try BenchFolder.check(folder.path, home: home, isSynced: isSynced)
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
