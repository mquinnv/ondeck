import Darwin
import EarshotAudio
import EarshotCore
import Testing
@testable import earshot

private func stored(_ name: String, _ label: String, spellings: [String] = [], owner: Bool = false) -> Voice {
    Voice(name: name, label: label, spellings: spellings, embeddings: [[1]], model: "old", microphone: "old",
          owner: owner)
}

@Suite struct EnrollArgumentsTests {
    private func voice(_ arguments: [String], among stored: [Voice] = []) throws -> Voice {
        try EnrollArguments(arguments).voice(among: stored, embeddings: [[2]], model: "new", microphone: "new")
    }

    @Test func everyOption() throws {
        let voice = try voice(["alex", "--label", "Guide", "--owner", "--spelling", "alix", "alecks",
                               "--spelling", "al ex"])
        #expect(voice == Voice(name: "alex", label: "Guide", spellings: ["alix", "alecks", "al ex"],
                               embeddings: [[2]], model: "new", microphone: "new", owner: true))
    }

    @Test(arguments: [[], ["--owner"], [""], [" "], ["alex", "sam"], ["alex", "--label"], ["alex", "--label", "--owner"],
                      ["alex", "--label", ""], ["alex", "--label", "A", "--label", "B"], ["alex", "--spelling"],
                      ["alex", "--what"]])
    func anythingElseIsRefused(arguments: [String]) {
        #expect(throws: CommandError.usage) { try EnrollArguments(arguments) }
    }

    @Test func labelDefaultsToTheFirstFreeOne() throws {
        let alex = stored("alex", "player one"), sam = stored("sam", "Player Two")
        #expect(try voice(["alex"]).label == "Player One")
        #expect(try voice(["sam"], among: [alex]).label == "Player Two")
        #expect(try voice(["alex"], among: [sam]).label == "Player One")
        #expect(throws: CommandError.labelNeeded) { try voice(["kit"], among: [alex, sam]) }
    }

    @Test func enrollingAgainKeepsWhatIsNotGiven() throws {
        let alex = stored("Alex", "Player Two", spellings: ["alix"], owner: true)
        let again = try voice(["alex"], among: [alex])
        #expect(again.label == "Player Two")
        #expect(again.spellings == ["alix"])
        #expect(again.owner)
        #expect(again.embeddings == [[2]])
        #expect(again.microphone == "new")
        #expect(try voice(["alex", "--label", "Guide", "--spelling", "al"], among: [alex]).spellings == ["al"])
    }
}

@Suite struct MessageTests {
    @Test func anUnknownErrorIsNotRepeated() {
        struct Leak: Error, CustomStringConvertible { let description = "alex" }
        #expect(!message(for: Leak()).contains("alex"))
    }

    @Test func modelErrorsSayWhatToDo() {
        #expect(message(for: ModelError.notDownloaded).contains("could not be downloaded"))
        #expect(message(for: ModelError.unusable).contains("Models"))
    }
}

@Suite struct ModelsCommandTests {
    @Test func onlyWhatIsMissingIsDownloaded() async throws {
        var downloads: [String] = [], shown: [String] = []
        let steps = [("One, 1 MB", true), ("Two, 2 MB", false)].map { name, isPresent in
            ModelStep(name: name, isPresent: isPresent) { downloads.append(name) }
        }
        try await models(steps) { shown.append($0) }
        #expect(downloads == ["Two, 2 MB"])
        #expect(shown == ["One, 1 MB: already on this Mac", "Two, 2 MB: downloading from Hugging Face",
                          "All speech models are on this Mac."])
    }

    @Test func aFailureIsNotCalledSuccess() async {
        var shown: [String] = []
        await #expect(throws: ModelError.notDownloaded) {
            try await models([ModelStep(name: "One", isPresent: false) { throw ModelError.notDownloaded }]) { shown.append($0) }
        }
        #expect(shown == ["One: downloading from Hugging Face"])
    }

    @Test func theHelpNamesItAndSaysWhichSpellingsToList() {
        #expect(CommandError.usage.description.contains("earshot models\n"))
        #expect(CommandError.usage.description.contains("run together"))
    }
}

@Suite struct AgreementTests {
    /// A Return from before the notice must not count as an answer to it.
    @Test func whatWasTypedBeforeIsDiscarded() throws {
        var keyboard: Int32 = -1, terminal: Int32 = -1
        try #require(openpty(&keyboard, &terminal, nil, nil, nil) == 0)
        defer { close(keyboard); close(terminal) }
        func isTyped(within milliseconds: Int32) -> Bool {
            var request = pollfd(fd: terminal, events: Int16(POLLIN), revents: 0)
            return poll(&request, 1, milliseconds) == 1
        }
        try #require(write(keyboard, "\n", 1) == 1)
        try #require(isTyped(within: 1000))
        try discardInput(from: terminal)
        #expect(!isTyped(within: 50))
        try #require(write(keyboard, "\n", 1) == 1)
        #expect(isTyped(within: 1000))
    }

    @Test func somethingElseThanATerminalIsRefused() throws {
        let file = open("/dev/null", O_RDONLY)
        defer { close(file) }
        #expect(throws: CommandError.nobodyThere) { try discardInput(from: file) }
    }
}
