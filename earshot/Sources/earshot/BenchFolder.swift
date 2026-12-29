import AVFoundation
import EarshotAudio
import EarshotCore
import Foundation
import Synchronization

/// No case carries a value, so that no path or label reaches a message.
enum BenchError: Error, Equatable, CustomStringConvertible {
    case notEmpty, noParent, inGit, inCloud, unwritable
    case nothingThere, notOurs, unfinished, otherFiles, unreadable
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
        case .unwritable: "the recording could not be written"
        case .nothingThere: "there is no recording there"
        case .notOurs: "that is not a folder made by \"earshot bench record\", so it was left alone"
        case .unfinished: "that recording was never finished: delete it with \"earshot bench delete\" and record again"
        case .otherFiles: "the recording is deleted, but its folder stays, since it holds files that are not part of it"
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
    static let soundNames = ["person-1.wav", "person-2.wav", "talk.wav"]

    let url: URL
    /// Nil once cancelled. It is locked while files are made or deleted, so that
    /// none can appear after the deletion.
    private let info: Mutex<BenchInfo?>

    /// Makes the folder private and keeps it out of backups before there is
    /// anything in it, then marks it as ours, so that `delete` knows it even if
    /// this program dies.
    init(creating url: URL, hey: Bool) throws {
        self.url = url
        info = Mutex(BenchInfo(hey: hey))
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
        try info.withLock { try write($0!) }
    }

    /// The folder meant by `path`, if a recording may be made there.
    static func check(_ path: String, home: URL, isSynced: (URL) -> Bool = isSynced) throws -> URL {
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

        let clouds = ["Library/Mobile Documents", "Library/CloudStorage"].compactMap { identity(home.appending(path: $0)) }
        var place = folder
        while true {
            // Compared as files, since one folder can have several paths.
            if let identity = identity(place), clouds.contains(identity) || isSynced(place) { throw BenchError.inCloud }
            if identity(place.appending(path: ".git")) != nil { throw BenchError.inGit }
            if place.path == "/" { return folder }
            place.deleteLastPathComponent()
        }
    }

    /// Whether iCloud keeps a copy, as it can of the Desktop and Documents folders.
    static func isSynced(_ folder: URL) -> Bool { FileManager.default.isUbiquitousItem(at: folder) }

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
        _ = try info(in: folder)
        // What marks the folder as ours goes last, so that a deletion that fails can be repeated.
        for name in soundNames + [".DS_Store", infoName] {
            guard unlink(folder.appending(path: name).path) == 0 || errno == ENOENT else { throw BenchError.unwritable }
        }
        guard rmdir(folder.path) == 0 else {
            throw errno == ENOTEMPTY ? BenchError.otherFiles : .unwritable
        }
    }

    /// Deletes the recording, and lets nothing more be added to it.
    func cancel() throws {
        try info.withLock {
            if $0 == nil { return }
            $0 = nil
            try Self.delete(url.path)
        }
    }

    func makeSoundFile(_ name: String) throws -> SoundFile {
        try info.withLock {
            guard $0 != nil else { throw BenchError.cancelled }
            return try SoundFile(creating: url.appending(path: name))
        }
    }

    /// Notes a take whose sound is complete.
    func add(_ take: BenchInfo.Take) throws {
        try info.withLock {
            guard var info = $0 else { throw BenchError.cancelled }
            info.takes.append(take)
            try write(info)
            $0 = info
        }
    }

    private func write(_ info: BenchInfo) throws {
        let file = url.appending(path: Self.infoName)
        do {
            try JSONEncoder().encode(info).write(to: file)
            try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: file.path)
        } catch {
            throw BenchError.unwritable
        }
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
