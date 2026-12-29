import Foundation

/// One enrolled person. Names and labels compare case-insensitively.
public struct Voice: Codable, Equatable, Sendable {
    public let name, label: String
    public let spellings: [String]
    public let embeddings: [[Float]]
    public let model, microphone: String
    public let owner: Bool

    public init(name: String, label: String, spellings: [String], embeddings: [[Float]],
                model: String, microphone: String, owner: Bool) {
        self.name = name
        self.label = label
        self.spellings = spellings
        self.embeddings = embeddings
        self.model = model
        self.microphone = microphone
        self.owner = owner
    }
}

/// No case carries a value, so that no name, label or number reaches a message.
public enum VoiceStoreError: Error, Equatable, Sendable {
    case secondOwner
    case labelTaken
    case corrupt
    case unreadable
    case unwritable
}

/// The enrolled voices, in `voices.json` inside a directory only this account
/// can read, kept out of backups.
public struct VoiceStore: Sendable {
    private static let fileName = "voices.json"
    private static let temporaryPrefix = "voices.json.tmp-"

    private let directory: URL

    public init(directory: URL) {
        self.directory = directory
    }

    private var file: URL { directory.appending(path: Self.fileName) }

    /// The voices usable with this model and microphone.
    public func load(model: String, microphone: String) throws -> [Voice] {
        try readAll().filter { $0.model == model && $0.microphone == microphone }
    }

    /// Everybody, whatever model or microphone they were enrolled with.
    public func all() throws -> [Voice] { try readAll() }

    /// Throws what `save` would if `voice` cannot join the stored ones.
    public func check(_ voice: Voice) throws { try check(voice, against: readAll()) }

    /// Adds `voice`, replacing any voice of the same name.
    public func save(_ voice: Voice) throws {
        try prepareDirectory()
        try locked {
            var voices = try readAll()
            try check(voice, against: voices)
            if let index = voices.firstIndex(where: { same($0.name, voice.name) }) {
                voices[index] = voice
            } else {
                voices.append(voice)
            }
            try write(voices)
        }
    }

    /// Removes a person, whatever model or microphone they were enrolled with.
    /// Returns false if there was nobody of that name.
    public func forget(_ name: String) throws -> Bool {
        var info = stat()
        if stat(directory.path, &info) != 0 {
            if errno == ENOENT { return false }
            throw VoiceStoreError.unreadable
        }
        try protectDirectory()
        return try locked {
            let voices = try readAll()
            let kept = voices.filter { !same($0.name, name) }
            guard kept.count < voices.count else { return false }
            try write(kept)
            return true
        }
    }

    private func check(_ voice: Voice, against voices: [Voice]) throws {
        let others = voices.filter { !same($0.name, voice.name) }
        if voice.owner, others.contains(where: \.owner) { throw VoiceStoreError.secondOwner }
        // A label is what stands in for a name, so it must never give one away.
        let taken = others.contains { same(voice.label, $0.label) }
            || (others + [voice]).contains { gives(voice.label, away: $0) || gives($0.label, away: voice) }
        if taken { throw VoiceStoreError.labelTaken }
    }

    /// Whether `label` is, or holds as whole words, the person's name or a
    /// spelling of it. "Alex's", "'Alex'" and "'Alex's'" hold "Alex".
    private func gives(_ label: String, away voice: Voice) -> Bool {
        let labelWords = bareWords(label)
        return ([voice.name] + voice.spellings).contains { name in
            let nameWords = bareWords(name)
            return same(label, name)
                || !nameWords.isEmpty && labelWords.indices.contains { labelWords[$0...].starts(with: nameWords) }
        }
    }

    private func bareWords(_ text: String) -> [String] {
        let quotes = CharacterSet(charactersIn: "'\u{2019}")
        return words(text)
            .map { withoutPossessive($0.trimmingCharacters(in: quotes)).trimmingCharacters(in: quotes) }
            .filter { !$0.isEmpty }
    }

    private func same(_ a: String, _ b: String) -> Bool {
        a.caseInsensitiveCompare(b) == .orderedSame
    }

    private func readAll() throws -> [Voice] {
        let data: Data
        do {
            data = try Data(contentsOf: file)
        } catch CocoaError.fileReadNoSuchFile {
            return []
        } catch {
            throw VoiceStoreError.unreadable
        }
        do {
            return try JSONDecoder().decode([Voice].self, from: data)
        } catch {
            throw VoiceStoreError.corrupt
        }
    }

    private func prepareDirectory() throws {
        do {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
                                                    attributes: [.posixPermissions: 0o700])
        } catch {
            throw VoiceStoreError.unwritable
        }
        try protectDirectory()
    }

    private func protectDirectory() throws {
        do {
            try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: directory.path)
            var url = directory
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            try url.setResourceValues(values)
        } catch {
            throw VoiceStoreError.unwritable
        }
    }

    /// Runs `body` while no other process is changing the file, after removing
    /// any temporary file left by one that died while writing.
    private func locked<T>(_ body: () throws -> T) throws -> T {
        let descriptor = open(directory.path, O_RDONLY)
        guard descriptor >= 0 else { throw VoiceStoreError.unwritable }
        defer { close(descriptor) }
        guard flock(descriptor, LOCK_EX) == 0 else { throw VoiceStoreError.unwritable }
        do {
            for name in try FileManager.default.contentsOfDirectory(atPath: directory.path)
            where name.hasPrefix(Self.temporaryPrefix) {
                try FileManager.default.removeItem(at: directory.appending(path: name))
            }
        } catch {
            throw VoiceStoreError.unwritable
        }
        return try body()
    }

    /// Replaces the file in one step. The new one is mode 0600 from the moment
    /// it exists.
    private func write(_ voices: [Voice]) throws {
        guard let data = try? JSONEncoder().encode(voices) else { throw VoiceStoreError.unwritable }
        let temporary = directory.appending(path: Self.temporaryPrefix + UUID().uuidString)
        let descriptor = open(temporary.path, O_WRONLY | O_CREAT | O_EXCL, 0o600)
        guard descriptor >= 0 else { throw VoiceStoreError.unwritable }
        // Does nothing once the rename has succeeded.
        defer { unlink(temporary.path) }
        let handle = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
        do {
            // The umask may have narrowed the mode given to open.
            guard fchmod(descriptor, 0o600) == 0 else { throw VoiceStoreError.unwritable }
            try handle.write(contentsOf: data)
            try handle.synchronize()
            try handle.close()
        } catch {
            throw VoiceStoreError.unwritable
        }
        guard rename(temporary.path, file.path) == 0 else { throw VoiceStoreError.unwritable }
    }
}
