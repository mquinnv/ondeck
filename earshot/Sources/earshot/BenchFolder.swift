import AVFoundation
import EarshotAudio
import EarshotCore
import Foundation
import Synchronization

/// No case carries a label. A path is only ever the one the user gave.
enum BenchError: Error, Equatable, CustomStringConvertible {
    case notEmpty, noParent, inGit, inCloud, notLocal, unwritable
    case nothingThere, notOurs, unfinished, otherFiles, folderStays, unreadable
    /// The folder in which some or all of a recording still is.
    case undeleted(URL)
    /// Where a recording should be, and is not.
    case missing(URL)
    case twoNeeded, voicesChanged, soundEnded, otherMicrophone, cancelled

    var description: String {
        switch self {
        case .notEmpty: "that folder already holds something: name a new one"
        case .noParent: "the folder it should go in does not exist"
        case .inGit: """
            that folder is inside a git repository, from where a recording could be shared by mistake: \
            name one outside it, such as /Users/Shared/earshot-room-test
            """
        case .inCloud: """
            that folder is copied to a cloud service, and a recording must stay on this Mac: \
            name another one, such as /Users/Shared/earshot-room-test
            """
        case .notLocal: """
            that folder is not on a disk of this Mac, and a recording must stay here: \
            name another one, such as /Users/Shared/earshot-room-test
            """
        case .unwritable: "the recording could not be written"
        case .nothingThere: "there is no recording there"
        case .notOurs: "that is not a folder made by \"earshot bench record\", so it was left alone"
        case .unfinished: "that recording was never finished: delete it with \"earshot bench delete\" and record again"
        case .otherFiles: "the recording is deleted, but its folder stays, since it holds files that are not part of it"
        case .folderStays: "the recording is deleted, but its empty folder could not be"
        case .undeleted(let folder): """
            the recording could not be deleted. Some or all of it is still in \(folder.path): \
            delete that folder yourself
            """
        case .missing(let folder): """
            the recording, or part of it, was not found at \(folder.path), so it was not deleted. If it was \
            moved, it still exists: delete it by hand, also from the Trash
            """
        case .unreadable: "the recording could not be read"
        case .twoNeeded: """
            the room test needs exactly two people enrolled with the microphone in use: enroll whoever is \
            missing with "earshot enroll" first. "earshot voices" shows who is stored
            """
        case .voicesChanged: """
            the two people in the recording are no longer both enrolled, with the same labels, \
            the same microphone and the voice model in use
            """
        case .soundEnded: "the microphone stopped before the end"
        case .otherMicrophone: "the Mac switched to another microphone between two parts"
        case .cancelled: "stopped"
        }
    }
}

/// What a recording says about itself: numbers, kinds and times of lines, and
/// labels. Never a name, or what anybody said.
struct BenchInfo: Codable {
    struct Take: Codable, Equatable {
        let file: String
        /// Who reads the lines; nil for ordinary talk.
        let label: String?
        let lines: [ShownLine]
    }

    static let currentFormat = "earshot room test 1"

    var format = currentFormat
    /// Tells this recording from any other.
    var id = UUID()
    let hey: Bool
    var takes: [Take] = []

    func finished() throws -> (people: [Take], talk: Take) {
        guard takes.map(\.file) == BenchFolder.soundNames, takes[0].label != nil, takes[1].label != nil else {
            throw BenchError.unfinished
        }
        return (Array(takes.prefix(2)), takes[2])
    }
}

/// The folder of one recording.
final class BenchFolder: Sendable {
    static let infoName = "earshot-room-test.json"
    private static let temporaryInfoName = infoName + ".tmp"
    static let soundNames = ["person-1.wav", "person-2.wav", "talk.wav"]

    private struct State {
        /// Nil once cancelled.
        var info: BenchInfo?
        /// The sound files that were made and are not known to be deleted.
        var sounds: Set<String> = []
        var hadSound = false
        /// How the deletion ended, once all the sound is deleted.
        var outcome: Result<Bool, BenchError>?
    }

    let url: URL
    private let id: UUID
    /// Locked while files are made or deleted, so that none can appear after the
    /// deletion.
    private let state: Mutex<State>

    /// Makes the folder private and keeps it out of backups before there is
    /// anything in it, then marks it as ours, so that `delete` knows it even if
    /// this program dies.
    init(creating url: URL, hey: Bool) throws {
        self.url = url
        let info = BenchInfo(hey: hey)
        id = info.id
        state = Mutex(State(info: info))
        do {
            try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true,
                                                    attributes: [.posixPermissions: 0o700])
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            var folder = url
            try folder.setResourceValues(values)
        } catch {
            throw BenchError.unwritable
        }
        try write(info)
    }

    /// The folder meant by `path`, if a recording may be made there.
    static func check(_ path: String, home: URL, isSynced: (URL) -> Bool = isSynced,
                      isLocal: (URL) -> Bool = isLocal) throws -> URL {
        let given = URL(filePath: path)
        let folder: URL
        if let real = realPath(given) {
            guard let content = try? FileManager.default.contentsOfDirectory(atPath: real.path), content.isEmpty else {
                throw BenchError.notEmpty
            }
            folder = real
        } else {
            guard let parent = realPath(given.deletingLastPathComponent()) else { throw BenchError.noParent }
            folder = parent.appending(path: given.lastPathComponent)
        }

        // A sync program may keep its folder elsewhere, and have a link to it in the home folder.
        let links = ((try? FileManager.default.contentsOfDirectory(atPath: home.path)) ?? []).filter(isSyncName)
        let clouds = (["Library/Mobile Documents", "Library/CloudStorage"] + links)
            .compactMap { identity(home.appending(path: $0)) }
        guard isLocal(identity(folder) == nil ? folder.deletingLastPathComponent() : folder) else {
            throw BenchError.notLocal
        }
        var place = folder
        while true {
            // Compared as files, since one folder can have several paths.
            if let identity = identity(place), clouds.contains(identity) || isSynced(place) { throw BenchError.inCloud }
            if identity(place.appending(path: ".git")) != nil { throw BenchError.inGit }
            if place.path == "/" { return folder }
            place.deleteLastPathComponent()
        }
    }

    /// Whether iCloud keeps a copy, as it can of the Desktop and Documents
    /// folders, or this looks like the folder of another program that does.
    static func isSynced(_ folder: URL) -> Bool {
        FileManager.default.isUbiquitousItem(at: folder) || isSyncName(folder.lastPathComponent)
            // Syncthing marks its folders, which can have any name.
            || identity(folder.appending(path: ".stfolder")) != nil
    }

    /// "Dropbox", but also "Dropbox (Personal)" and "OneDrive - Work". Not "Box
    /// of photos", which is an ordinary name.
    private static func isSyncName(_ name: String) -> Bool {
        let name = name.lowercased()
        return ["dropbox", "google drive", "googledrive", "my drive", "onedrive", "box", "box sync"].contains(name)
            || ["dropbox ", "google drive ", "googledrive ", "my drive (", "onedrive ", "box - "].contains {
                name.hasPrefix($0)
            }
    }

    /// Whether it is on a disk of this Mac. If that cannot be told, it is not.
    static func isLocal(_ folder: URL) -> Bool {
        (try? folder.resourceValues(forKeys: [.volumeIsLocalKey]))?.volumeIsLocal == true
    }

    static func info(in folder: URL) throws -> BenchInfo {
        guard let content = try? FileManager.default.contentsOfDirectory(atPath: folder.path) else {
            throw identity(folder) == nil ? BenchError.nothingThere : .notOurs
        }
        if content.isEmpty { throw BenchError.nothingThere }
        guard let data = try? Data(contentsOf: folder.appending(path: infoName)),
              let info = try? JSONDecoder().decode(BenchInfo.self, from: data),
              info.format == BenchInfo.currentFormat else { throw BenchError.notOurs }
        return info
    }

    /// Deletes a recording and its folder, but no file that is not part of it.
    static func delete(_ path: String) throws {
        let folder = realPath(URL(filePath: path)) ?? URL(filePath: path)
        // Nothing but half-written notes is from a recording that died before it began.
        if (try? FileManager.default.contentsOfDirectory(atPath: folder.path)) != [temporaryInfoName] {
            _ = try info(in: folder)
        }
        try deleteFiles(in: folder) { _ in }
    }

    /// Calls `deleted` with each file that was there and is not any more.
    private static func deleteFiles(in folder: URL, deleted: (String) -> Void) throws {
        // What marks the folder as ours goes last, so that a deletion that fails can be repeated.
        for name in soundNames + [".DS_Store", temporaryInfoName, infoName] {
            if unlink(folder.appending(path: name).path) == 0 {
                deleted(name)
            } else if errno != ENOENT {
                throw BenchError.undeleted(folder)
            }
        }
        guard rmdir(folder.path) == 0 else {
            throw errno == ENOTEMPTY ? BenchError.otherFiles : .folderStays
        }
    }

    /// Deletes the recording, and lets nothing more be added to it. Returns
    /// whether there was any sound to delete. An error and Control-C can both ask
    /// for this, and then get the same answer. Only while some of the sound is
    /// not known to be deleted is it tried again.
    @discardableResult func cancel() throws -> Bool {
        try state.withLock { state in
            state.info = nil
            if let outcome = state.outcome { return try outcome.get() }

            let folder = Self.realPath(url) ?? url
            var failure: BenchError?
            do {
                // Another folder may be there by now, even that of another recording.
                if try Self.info(in: folder).id == id {
                    try Self.deleteFiles(in: folder) { state.sounds.remove($0) }
                }
            } catch let error as BenchError {
                failure = error
            }
            if case .undeleted = failure { throw BenchError.undeleted(folder) }
            if !state.sounds.isEmpty {
                let isUnreadable = Self.identity(folder) != nil
                    && (try? FileManager.default.contentsOfDirectory(atPath: folder.path)) == nil
                throw isUnreadable ? BenchError.undeleted(folder) : .missing(url)
            }
            // All the sound there was is deleted. What remains to tell is whether the folder stays.
            let outcome: Result<Bool, BenchError> = switch failure {
            case .otherFiles: .failure(.otherFiles)
            case .folderStays: .failure(.folderStays)
            default: .success(state.hadSound)
            }
            state.outcome = outcome
            return try outcome.get()
        }
    }

    func makeSoundFile(_ name: String) throws -> SoundFile {
        try state.withLock { state in
            guard state.info != nil else { throw BenchError.cancelled }
            let file = try SoundFile(creating: url.appending(path: name))
            state.sounds.insert(name)
            state.hadSound = true
            return file
        }
    }

    /// Notes a take whose sound is complete.
    func add(_ take: BenchInfo.Take) throws {
        try state.withLock { state in
            guard var info = state.info else { throw BenchError.cancelled }
            info.takes.append(take)
            try write(info)
            state.info = info
        }
    }

    /// Replaces the notes in one step, so that they are always whole.
    private func write(_ info: BenchInfo) throws {
        let temporary = url.appending(path: Self.temporaryInfoName).path
        let descriptor = open(temporary, O_WRONLY | O_CREAT | O_TRUNC, 0o600)
        guard descriptor >= 0 else { throw BenchError.unwritable }
        let handle = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        do {
            // The umask may have narrowed the mode given to open.
            guard fchmod(descriptor, 0o600) == 0 else { throw BenchError.unwritable }
            try handle.write(contentsOf: JSONEncoder().encode(info))
            try handle.synchronize()
            try handle.close()
        } catch {
            throw BenchError.unwritable
        }
        guard rename(temporary, url.appending(path: Self.infoName).path) == 0 else { throw BenchError.unwritable }
    }

    private static func realPath(_ url: URL) -> URL? {
        guard let path = realpath(url.path, nil) else { return nil }
        defer { free(path) }
        return URL(filePath: String(cString: path))
    }

    private struct Identity: Equatable {
        let device: dev_t, file: ino_t
    }

    private static func identity(_ url: URL) -> Identity? {
        var info = stat()
        return stat(url.path, &info) == 0 ? Identity(device: info.st_dev, file: info.st_ino) : nil
    }
}

/// A sound being written, as 16 kHz mono Float32, which loses nothing.
final class SoundFile {
    private let file: AVAudioFile

    fileprivate init(creating url: URL) throws {
        do {
            file = try AVAudioFile(forWriting: url, settings: [
                AVFormatIDKey: kAudioFormatLinearPCM, AVSampleRateKey: Double(sampleRate), AVNumberOfChannelsKey: 1,
                AVLinearPCMBitDepthKey: 32, AVLinearPCMIsFloatKey: true, AVLinearPCMIsBigEndianKey: false,
            ])
            try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: url.path)
        } catch {
            throw BenchError.unwritable
        }
    }

    func add(_ samples: [Float]) throws {
        if samples.isEmpty { return }
        guard let buffer = AVAudioPCMBuffer(pcmFormat: file.processingFormat,
                                            frameCapacity: AVAudioFrameCount(samples.count)),
              let target = buffer.floatChannelData else { throw BenchError.unwritable }
        target[0].update(from: samples, count: samples.count)
        buffer.frameLength = AVAudioFrameCount(samples.count)
        do {
            try file.write(from: buffer)
        } catch {
            throw BenchError.unwritable
        }
    }

    func close() { file.close() }
}

/// The sound in a file that `SoundFile` made.
func readSound(_ url: URL) throws -> [Float] {
    guard let file = try? AVAudioFile(forReading: url), file.processingFormat.sampleRate == Double(sampleRate),
          file.processingFormat.channelCount == 1 else { throw BenchError.unreadable }
    guard let buffer = AVAudioPCMBuffer(pcmFormat: file.processingFormat, frameCapacity: 1 << 16),
          let source = buffer.floatChannelData else { throw BenchError.unreadable }
    var samples: [Float] = []
    // One read can give less than was asked for, so it takes several.
    while file.framePosition < file.length {
        guard (try? file.read(into: buffer)) != nil, buffer.frameLength > 0 else { throw BenchError.unreadable }
        samples += UnsafeBufferPointer(start: source[0], count: Int(buffer.frameLength))
    }
    return samples
}
