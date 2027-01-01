import Foundation
import Testing
@testable import EarshotCore

@Suite final class ConfigTests {
    private let directory = FileManager.default.temporaryDirectory.appending(path: "earshot-\(UUID().uuidString)")

    init() throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    }

    deinit { try? FileManager.default.removeItem(at: directory) }

    private func load(_ json: String) throws -> Config {
        try Data(json.utf8).write(to: directory.appending(path: "config.json"))
        return try Config.load(from: directory)
    }

    @Test func defaults() throws {
        for config in [try Config.load(from: directory), try load("{}")] {
            #expect(config.name == "Claude")
            #expect(!config.heyOnly)
            #expect(config.aliases.isEmpty)
            #expect(config.words.isEmpty)
            #expect(config.voice == nil)
            #expect(config.match == MatchConfig())
        }
    }

    @Test func everyFieldIsRead() throws {
        let config = try load("""
            {"name": "Computer", "heyOnly": true, "aliases": ["Compute"], "words": ["Hyrule"],
             "voice": "Samantha", "match": {"margin": 0.25}}
            """)
        #expect(config.name == "Computer")
        #expect(config.heyOnly)
        #expect(config.aliases == ["Compute"])
        #expect(config.words == ["Hyrule"])
        #expect(config.voice == "Samantha")
        #expect(config.match.margin == 0.25)
        #expect(config.match.maxDistance == 0.45)
    }

    @Test(arguments: ["{", "[]", #"{"heyOnly": "yes"}"#, #"{"match": {"margin": "wide"}}"#])
    func fileThatDoesNotParseIsAnErrorNamingIt(json: String) throws {
        let error = #expect(throws: ConfigError.self) { try load(json) }
        #expect(error == .invalid(file: "config.json"))
        #expect(error?.description.contains("config.json") == true)
    }

    @Test func fileThatCannotBeReadIsNotTakenForAMissingOne() throws {
        try FileManager.default.createDirectory(at: directory.appending(path: "config.json"),
                                                withIntermediateDirectories: true)
        #expect(throws: ConfigError.unreadable(file: "config.json")) { try Config.load(from: directory) }
    }

    @Test func stateDirectoryFollowsXDG() {
        let home = URL(filePath: "/home/alex")
        func path(_ environment: [String: String]) -> String {
            stateDirectory(environment: environment, home: home).path
        }
        #expect(path([:]) == "/home/alex/.local/state/ondeck/earshot")
        #expect(path(["XDG_STATE_HOME": "/state"]) == "/state/ondeck/earshot")
        // The XDG rules say to ignore a path that is empty or relative.
        #expect(path(["XDG_STATE_HOME": ""]) == "/home/alex/.local/state/ondeck/earshot")
        #expect(path(["XDG_STATE_HOME": "state"]) == "/home/alex/.local/state/ondeck/earshot")
    }
}
