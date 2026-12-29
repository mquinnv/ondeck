import Foundation

/// What went wrong with a file the user may edit by hand. The message names the
/// file and nothing in it.
public enum ConfigError: Error, Equatable, CustomStringConvertible, Sendable {
    case unreadable(file: String)
    case invalid(file: String)

    public var description: String {
        switch self {
        case .unreadable(let file): "\(file) could not be read"
        case .invalid(let file): "\(file) is not valid: it must be JSON with the documented fields"
        }
    }
}

/// The user's settings, from `config.json` in the state directory. Every field
/// may be left out.
public struct Config: Codable, Sendable {
    private static let fileName = "config.json"

    /// What the agent answers to.
    public var name = "Claude"
    /// Whether the name counts only after "hey" or "okay".
    public var heyOnly = false
    /// Other ways the transcriber writes the name.
    public var aliases: [String] = []
    /// Terms the transcriber should listen for.
    public var words: [String] = []
    /// The system voice to speak with; nil is the Mac's own choice.
    public var voice: String?
    public var match = MatchConfig()

    public init() {}

    public init(from decoder: any Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        name = try values.decodeIfPresent(String.self, forKey: .name) ?? name
        heyOnly = try values.decodeIfPresent(Bool.self, forKey: .heyOnly) ?? heyOnly
        aliases = try values.decodeIfPresent([String].self, forKey: .aliases) ?? aliases
        words = try values.decodeIfPresent([String].self, forKey: .words) ?? words
        voice = try values.decodeIfPresent(String.self, forKey: .voice)
        match = try values.decodeIfPresent(MatchConfig.self, forKey: .match) ?? match
    }

    /// The settings in `directory`, or the defaults if it has no such file.
    public static func load(from directory: URL) throws -> Config {
        let data: Data
        do {
            data = try Data(contentsOf: directory.appending(path: fileName))
        } catch CocoaError.fileReadNoSuchFile {
            return Config()
        } catch {
            throw ConfigError.unreadable(file: fileName)
        }
        do {
            return try JSONDecoder().decode(Config.self, from: data)
        } catch {
            throw ConfigError.invalid(file: fileName)
        }
    }
}

/// Where earshot keeps its files: `ondeck/earshot` under `$XDG_STATE_HOME`, or
/// under `~/.local/state` if that is not set to an absolute path.
public func stateDirectory(environment: [String: String], home: URL) -> URL {
    let base = environment["XDG_STATE_HOME"].flatMap { $0.hasPrefix("/") ? URL(filePath: $0) : nil }
        ?? home.appending(path: ".local/state")
    return base.appending(path: "ondeck/earshot")
}
