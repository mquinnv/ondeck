import Testing
@testable import EarshotCore

private let claude = WakeName(name: "Claude", aliases: ["Claud"])

@Suite struct WakeNameTests {
    @Test(arguments: [
        ("Claude, where next?", "where next?"),
        ("hey Claude where next", "where next"),
        ("okay Claude, where next", "where next"),
        ("ok Claude, where next", "where next"),
        ("Hey, Claude, where next?", "where next?"),
        ("Claude is api two done?", "is api two done?"),
        ("Claude, was that right?", "was that right?"),
        ("Claud, where next?", "where next?"),
        ("CLAUDE, where next?", "where next?"),
        ("Cloud, where next?", "where next?"),
        ("hey cloud where next", "where next"),
        ("I'm going north. Claude, where next?", "where next?"),
        ("Claude. Where next?", "Where next?"),
        ("Claude, go north. Then tell Claude about it.", "go north. Then tell Claude about it."),
        ("Claude said no. Claude, where next?", "where next?"),
    ])
    func called(heard: String, text: String) {
        #expect(claude.parse(heard) == .called(text))
    }

    @Test(arguments: ["Claude.", "claude", "Hey Claude!", "Cloud.", "Claud?", "I'm going north. Claude."])
    func nameOnly(heard: String) {
        #expect(claude.parse(heard) == .nameOnly)
    }

    @Test(arguments: [
        "where next, Claude?",
        "ask Claude about it",
        "I told him Claude said so",
        "Claude's wrong again",
        "Claude\u{2019}s wrong again",
        "Claude Code is slow",
        "Claude Code's being slow today",
        "Claude Code\u{2019}s being slow today",
        "Claude said no",
        "Claude says no",
        "Claude thinks so",
        "Claude was wrong",
        "hey Claude was wrong",
        "where next",
        "Claudette, where next?",
        "Cloud saves are on",
        "Cloud",
        "hey, the Claude thing",
        "",
    ])
    func notCalled(heard: String) {
        #expect(claude.parse(heard) == .none)
    }

    @Test(arguments: [
        ("Claude, where next? Claude, stop.", "stop."),
        ("Claude, where next? Claude, quiet!", "quiet!"),
        ("Claude, quiet. Claude, stop.", "quiet."),
        ("Claude, stop. Claude, quiet.", "quiet."),
        ("Claude, stop. Seriously.", "stop."),
        ("Claude, quiet. I mean it.", "quiet."),
        ("Claude, where next? Claude, stop. Thanks.", "stop."),
        ("Claude, stop. Claude, where next?", "stop."),
    ])
    func stopOrQuietWinsWhereverItIs(heard: String, text: String) {
        #expect(claude.parse(heard) == .called(text))
    }

    @Test(arguments: [
        ("Claude, stop, stop!", "stop, stop!"),
        ("Claude, quiet quiet.", "quiet quiet."),
        ("Claude, stop, quiet.", "stop, quiet."),
        ("Claude! Stop! I'm on the phone.", "Stop!"),
        ("Claude. Quiet, quiet. Please.", "Quiet, quiet."),
        ("Claude, stop. Claude! Quiet!", "Quiet!"),
    ])
    func repeatedOrSeparatedCommands(heard: String, text: String) {
        #expect(claude.parse(heard) == .called(text))
    }

    @Test(arguments: ["Hey.", "okay?"])
    func anEmptyAliasIsDropped(heard: String) {
        let sloppy = WakeName(name: "Claude", aliases: ["", " ", "..."])
        #expect(sloppy.parse(heard) == .none)
    }

    @Test func aListedCloudCountsLikeTheName() {
        let listed = WakeName(name: "Claude", aliases: ["cloud"])
        #expect(listed.parse("Cloud saves are on") == .called("saves are on"))
    }

    @Test func cloudMeansNothingForAnotherName() {
        #expect(WakeName(name: "Jarvis", aliases: []).parse("Cloud, where next?") == .none)
    }

    @Test func heyOnlyNeedsTheGreeting() {
        let strict = WakeName(name: "Claude", aliases: [], heyOnly: true)
        #expect(strict.parse("Claude, where next?") == .none)
        #expect(strict.parse("Hey Claude, where next?") == .called("where next?"))
    }
}

@Suite struct AddedNameTests {
    private let name = WakeName(name: "Claude", aliases: ["Big Claw"])

    @Test(arguments: [("Claude", true), ("claude!", true), ("BIG claw", true), ("", true), ("Hyrule", false),
                      ("Claude Monet", false), ("Claw", false)])
    func termsThatAreTheName(term: String, isName: Bool) {
        #expect(name.isName(term) == isName)
    }

    @Test(arguments: [
        ("Clause four is unclear.", "Claude 4 is unclear.", true),
        ("He met Clause.", "He met Claude.", true),
        ("Clause four.", "Claude's four.", true),
        ("Claude, ask Clause.", "Claude, ask Claude.", true),
        ("The big clue.", "The big claw.", true),
        ("Clown, look at that.", "Cloud, look at that.", true),    // counts as a call
        ("He met a clown.", "He met a cloud.", false),
        ("Claude, where is Hirul?", "Claude, where is Hyrule?", false),
        ("Where is Hirul?", "Where is Hyrule?", false),
    ])
    func aNameThatWasNotHeard(plain: String, corrected: String, isAdded: Bool) {
        #expect(name.isAdded(by: corrected, to: plain) == isAdded)
    }
}
