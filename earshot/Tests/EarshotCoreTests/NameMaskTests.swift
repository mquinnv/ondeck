import Testing
@testable import EarshotCore

private func voice(_ name: String, _ label: String, spellings: [String] = []) -> Voice {
    Voice(name: name, label: label, spellings: spellings, embeddings: [], model: "", microphone: "", owner: false)
}

@Suite struct NameMaskTests {
    private let mask = NameMask(voices: [
        voice("alex", "Player One", spellings: ["alix", "al ex"]), voice("sam", "Player Two"),
    ])

    @Test func namesGoOutAsLabels() {
        #expect(mask.outgoing("is Alex ahead of sam's team?") == "is Player One ahead of Player Two's team?")
        #expect(mask.outgoing("ALEX, Alex. (alex) \"Alex\" alex/sam alex_sam")
            == "Player One, Player One. (Player One) \"Player One\" Player One/Player Two Player One_Player Two")
    }

    @Test func aNameInsideAnotherWordIsNoName() {
        for text in ["same", "Samsung", "balsam", "alexandria", "alex2", "sample's", ""] {
            #expect(mask.outgoing(text) == text)
        }
    }

    @Test(arguments: [
        ("Alex's turn", "Player One's turn"), ("Alex\u{2019}s turn", "Player One\u{2019}s turn"),
        ("the 'Alex' file", "the 'Player One' file"), ("\u{2018}Alex\u{2019}s\u{2019}", "\u{2018}Player One\u{2019}s\u{2019}"),
        ("Alex'll go and Sam'd stay", "Player One'll go and Player Two'd stay"),
        ("ALEX'S TURN", "Player One'S TURN"), ("the Alex' one", "the Player One' one"),
    ])
    func possessivesAndQuotesHideNoName(said: String, sent: String) {
        #expect(mask.outgoing(said) == sent)
    }

    @Test func listedSpellingsAreNamesToo() {
        #expect(mask.outgoing("Alix and Al Ex's and al-ex, al  ex") ==
            "Player One and Player One's and Player One, Player One")
        #expect(mask.outgoing("al went, ex stayed") == "al went, ex stayed")
    }

    @Test func accentsAndApostrophesMayBeWrittenEitherWay() {
        let mask = NameMask(voices: [voice("Zo\u{eb}", "Guide"), voice("O\u{2019}Dell", "Scout")])
        #expect(mask.outgoing("Zoe, ZO\u{cb} and zoe\u{308} met O'Dell's crew") == "Guide, Guide and Guide met Scout's crew")
        #expect(mask.outgoing("O no") == "O no")
    }

    @Test func theLongestNameWins() {
        let mask = NameMask(voices: [voice("mary", "Player One"), voice("mary ann", "Player Two")])
        #expect(mask.outgoing("Mary Ann saw Mary") == "Player Two saw Player One")
    }

    /// What was put in is not looked at again.
    @Test func aLabelIsNotMaskedInTurn() {
        let mask = NameMask(voices: [voice("alex", "Red Fox"), voice("kit", "Blue", spellings: ["fox red"])])
        #expect(mask.outgoing("alex red") == "Red Fox red")
    }

    @Test func repliesAreSpokenWithTheStoredName() {
        #expect(mask.spoken("Well done, Player One") == "Well done, alex")
        #expect(mask.spoken("player two's turn, Player Ones") == "sam's turn, Player Ones")
    }

    @Test func withNobodyStoredNothingChanges() {
        #expect(NameMask(voices: []).outgoing("Alex's  turn\n") == "Alex's  turn\n")
        #expect(NameMask(voices: [voice("!", "Guide")]).outgoing("Stop!") == "Stop!")
    }
}
