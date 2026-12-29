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
}
