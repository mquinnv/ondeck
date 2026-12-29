import Testing
@testable import EarshotCore

private let alex = Speaker.known("alex")
private let sam = Speaker.known("sam")
private let maybeAlex = Speaker.unsure("alex")
private let maybeSam = Speaker.unsure("sam")

private func gate() -> Gate { Gate(name: WakeName(name: "Claude", aliases: [])) }

private func said(_ text: String, _ speaker: Speaker, at start: Double = 0,
                  overlapping: Bool = false) -> Utterance {
    Utterance(text: text, speaker: speaker, start: start, end: start + 1, overlapsAgent: overlapping)
}

private func call(_ speaker: String, _ text: String, sure: Bool = true) -> GateAction {
    .call(speaker: speaker, sure: sure, text: text)
}

/// A gate where alex has just said only the name, the window starting at 1.
private func named(by speaker: Speaker = alex) -> Gate {
    var g = gate()
    _ = g.hear(said("Claude.", speaker))
    return g
}

/// A gate where alex has just been asked something, the window starting at 0.
private func asked() -> Gate {
    var g = gate()
    g.openAnswer(for: "alex", at: 0)
    return g
}

@Suite struct GateBySpeakerTests {
    private static let everyone = [alex, maybeAlex, Speaker.unknown, .mixed]

    @Test(arguments: everyone)
    func withoutTheNameNothingHappens(speaker: Speaker) {
        var g = gate()
        #expect(g.hear(said("where next?", speaker)) == .ignore)
        #expect(g.hear(said("stop", speaker)) == .ignore)
    }

    @Test(arguments: zip(everyone, [call("alex", "where next?"), .didNotCatch, .didNotCatch, .didNotCatch]))
    func aCall(speaker: Speaker, action: GateAction) {
        var g = gate()
        #expect(g.hear(said("Claude, where next?", speaker)) == action)
    }

    @Test(arguments: zip(everyone, [GateAction.opened, .opened, .didNotCatch, .didNotCatch]))
    func nameOnly(speaker: Speaker, action: GateAction) {
        var g = gate()
        #expect(g.hear(said("Claude.", speaker)) == action)
    }

    @Test(arguments: everyone)
    func anyoneMayStopOrQuietIt(speaker: Speaker) {
        var g = gate()
        #expect(g.hear(said("Claude, stop.", speaker)) == .stopSpeaking)
        #expect(g.hear(said("Claude, Quiet!", speaker)) == .quiet)
    }

    @Test(arguments: zip(everyone, [true, true, false, false]))
    func comeBackAndGoAheadNeedAnEnrolledVoice(speaker: Speaker, acts: Bool) {
        var g = gate()
        #expect(g.hear(said("Claude, come back.", speaker)) == (acts ? .comeBack : .didNotCatch))
        #expect(g.hear(said("Claude, go ahead.", speaker)) == (acts ? .goAhead : .didNotCatch))
    }

    @Test func stopFollowedByMoreTalkStillStops() {
        var g = gate()
        #expect(g.hear(said("Claude, stop. Seriously.", alex)) == .stopSpeaking)
    }

    @Test(arguments: [
        ("Claude, stop, stop!", GateAction.stopSpeaking),
        ("Claude! Stop! I'm on the phone.", .stopSpeaking),
        ("Claude, quiet, quiet.", .quiet),
        ("Claude, stop, quiet!", .quiet),
    ])
    func insistingStillWorks(text: String, action: GateAction) {
        var g = gate()
        #expect(g.hear(said(text, .unknown, overlapping: true)) == action)
    }

    @Test func commandsAreOnlyCommandsWhenNothingElseFollows() {
        var g = gate()
        #expect(g.hear(said("Claude, stop me if I'm wrong", alex)) == call("alex", "stop me if I'm wrong"))
        #expect(g.hear(said("Claude, go ahead and push", alex)) == call("alex", "go ahead and push"))
    }
}

@Suite struct GateNameWindowTests {
    @Test func theNextSentenceWithinEightSecondsIsACall() {
        var g = named()
        #expect(g.hear(said("where next?", alex, at: 8.9)) == call("alex", "where next?"))
    }

    @Test func afterEightSecondsItIsIgnored() {
        var g = named()
        #expect(g.hear(said("where next?", alex, at: 9.1)) == .ignore)
    }

    @Test(arguments: [sam, maybeAlex, .unknown, .mixed])
    func anotherVoiceIsIgnoredAndLeavesItOpen(speaker: Speaker) {
        var g = named()
        #expect(g.hear(said("over here", speaker, at: 2)) == .ignore)
        #expect(g.hear(said("where next?", alex, at: 4)) == call("alex", "where next?"))
    }

    @Test func itTakesOneSentence() {
        var g = named()
        _ = g.hear(said("where next?", alex, at: 2))
        #expect(g.hear(said("and then?", alex, at: 4)) == .ignore)
    }

    @Test func anUnsureNameLetsAnyKnownPersonSpeak() {
        var g = named(by: maybeAlex)
        #expect(g.hear(said("where next?", maybeAlex, at: 2)) == .ignore)
        #expect(g.hear(said("where next?", sam, at: 4)) == call("sam", "where next?"))
        #expect(g.hear(said("and then?", alex, at: 6)) == .ignore)
    }

    @Test func aFreshCallByNameClosesIt() {
        var g = named()
        #expect(g.hear(said("Claude, where next?", alex, at: 2)) == call("alex", "where next?"))
        #expect(g.hear(said("and then?", alex, at: 4)) == .ignore)
    }

    @Test func someoneElsesCallLeavesItOpen() {
        var g = named()
        #expect(g.hear(said("Claude, who is that?", sam, at: 2)) == call("sam", "who is that?"))
        #expect(g.hear(said("where next?", alex, at: 4)) == call("alex", "where next?"))
    }

    @Test(arguments: [("Stop.", GateAction.stopSpeaking), ("stop, stop!", .stopSpeaking), ("quiet", .quiet)])
    func aBareCommandFromItsPersonActs(text: String, action: GateAction) {
        var g = named()
        #expect(g.hear(said(text, alex, at: 2)) == action)
        #expect(g.hear(said("where next?", alex, at: 4)) == .ignore)
    }

    @Test(arguments: ["Claude, stop.", "Claude, quiet."])
    func stopAndQuietFromAnyoneCloseEveryWindow(command: String) {
        var g = named()
        g.openAnswer(for: "sam", at: 1)
        if g.hear(said(command, .unknown, at: 2)) == .quiet {
            // An unsure voice brings it back without using up anyone's window.
            #expect(g.hear(said("Claude, come back.", maybeAlex, at: 3)) == .comeBack)
        }
        #expect(g.hear(said("where next?", alex, at: 4)) == .ignore)
        #expect(g.hear(said("yes", sam, at: 5)) == .ignore)
    }
}

@Suite struct GateAnswerWindowTests {
    @Test func anUnsureAnswerFromThePersonAskedIsNotSure() {
        var g = asked()
        #expect(g.hear(said("yes", maybeAlex, at: 10)) == call("alex", "yes", sure: false))
        #expect(g.hear(said("yes", alex, at: 10)) == .ignore)
    }

    @Test func aSureAnswerIsSure() {
        var g = asked()
        #expect(g.hear(said("yes", alex, at: 2)) == call("alex", "yes"))
    }

    @Test(arguments: [maybeSam, sam, .unknown, .mixed])
    func nobodyElseAnswersOrUsesItUp(speaker: Speaker) {
        var g = asked()
        #expect(g.hear(said("yes", speaker, at: 2)) == .ignore)
        #expect(g.hear(said("yes", alex, at: 4)) == call("alex", "yes"))
    }

    @Test func itClosesAfterTenSeconds() {
        var g = asked()
        #expect(g.hear(said("yes", alex, at: 10.1)) == .ignore)
    }
}

@Suite struct GateWindowStartTests {
    private static func askedAtFive() -> Gate {
        var g = gate()
        g.openAnswer(for: "alex", at: 5)
        return g
    }

    @Test(arguments: ["yes", "stop"])
    func aSentenceBegunBeforeTheWindowIsIgnoredAndLeavesIt(text: String) {
        var g = Self.askedAtFive()
        #expect(g.hear(said(text, alex, at: 4.9)) == .ignore)
        #expect(g.hear(said("yes", alex, at: 5)) == call("alex", "yes"))
    }

    @Test func theSameHoldsAfterTheNameAlone() {
        var g = named()
        #expect(g.hear(said("over here", alex, at: 0.9)) == .ignore)
        #expect(g.hear(said("where next?", alex, at: 1)) == call("alex", "where next?"))
    }

    @Test func aCallBegunBeforeTheWindowDoesNotCloseIt() {
        var g = Self.askedAtFive()
        #expect(g.hear(said("Claude, where next?", alex, at: 3)) == call("alex", "where next?"))
        #expect(g.hear(said("yes", alex, at: 6)) == call("alex", "yes"))
    }

    @Test func theNameAloneBegunBeforeTheWindowDoesNotReplaceIt() {
        var g = Self.askedAtFive()
        #expect(g.hear(said("Claude.", alex, at: 3)) == .opened)
        #expect(g.hear(said("yes", maybeAlex, at: 6)) == call("alex", "yes", sure: false))
    }

    @Test func aLateNameAloneDoesNotGiveASecondTurn() {
        var g = Self.askedAtFive()
        _ = g.hear(said("Claude.", alex, at: 3))
        #expect(g.hear(said("yes", alex, at: 6)) == call("alex", "yes"))
        #expect(g.hear(said("and then?", alex, at: 7)) == .ignore)
    }

    @Test func oneSentenceUsesUpEveryWindowItsSpeakerHolds() {
        var g = Self.askedAtFive()
        _ = g.hear(said("Claude.", maybeSam, at: 6))
        #expect(g.hear(said("yes", alex, at: 8)) == call("alex", "yes"))
        #expect(g.hear(said("and then?", alex, at: 9)) == .ignore)
    }

    @Test func aQuestionReplacesANameWindowOpenedAfterItEnded() {
        var g = gate()
        _ = g.hear(said("Claude.", alex, at: 5))
        g.openAnswer(for: "alex", at: 4)
        #expect(g.hear(said("yes", alex, at: 5)) == call("alex", "yes"))
        #expect(g.hear(said("and then?", alex, at: 7)) == .ignore)
    }
}

@Suite struct GateQuietTests {
    private static func quietened() -> Gate {
        var g = gate()
        _ = g.hear(said("Claude, quiet.", .unknown))
        return g
    }

    @Test(arguments: [
        "Claude, where next?", "Claude.", "Claude, stop.", "Claude, quiet.", "Claude, go ahead.", "yes",
    ])
    func everythingElseIsIgnored(text: String) {
        var g = Self.quietened()
        g.openAnswer(for: "alex", at: 1)
        #expect(g.hear(said(text, alex, at: 2)) == .ignore)
    }

    @Test(arguments: [Speaker.unknown, .mixed])
    func aStrangerCannotBringItBackAndGetsNoTone(speaker: Speaker) {
        var g = Self.quietened()
        #expect(g.hear(said("Claude, come back.", speaker, at: 2)) == .ignore)
    }

    @Test func comeBackOverItsOwnVoiceIsIgnored() {
        var g = Self.quietened()
        #expect(g.hear(said("Claude, come back.", alex, at: 2, overlapping: true)) == .ignore)
        #expect(g.hear(said("Claude, where next?", alex, at: 4)) == .ignore)
    }

    @Test(arguments: [alex, maybeSam])
    func onlyComeBackEndsItHoweverLongAfter(speaker: Speaker) {
        var g = Self.quietened()
        #expect(g.hear(said("Claude, where next?", alex, at: 86_400)) == .ignore)
        #expect(g.hear(said("Claude, come back.", speaker, at: 86_410)) == .comeBack)
        #expect(g.hear(said("Claude, where next?", alex, at: 86_420)) == call("alex", "where next?"))
    }
}

@Suite struct GateOverlapTests {
    @Test func stopQuietAndAKnownCallStillAct() {
        var g = gate()
        #expect(g.hear(said("Claude, where next?", alex, overlapping: true)) == call("alex", "where next?"))
        #expect(g.hear(said("Claude, stop.", .unknown, overlapping: true)) == .stopSpeaking)
        #expect(g.hear(said("Claude, quiet.", .mixed, overlapping: true)) == .quiet)
    }

    @Test(arguments: [
        ("Claude, where next?", maybeAlex), ("Claude, where next?", .unknown), ("Claude.", alex),
        ("Claude.", .unknown), ("Claude, go ahead.", alex), ("Claude, come back.", .unknown),
    ])
    func everythingElseIsIgnoredWithoutATone(text: String, speaker: Speaker) {
        var g = gate()
        #expect(g.hear(said(text, speaker, overlapping: true)) == .ignore)
        #expect(g.hear(said("where next?", alex, at: 2)) == .ignore)
    }

    @Test func aWindowSentenceOverItsOwnVoiceIsIgnoredAndLeavesTheWindow() {
        var g = asked()
        #expect(g.hear(said("yes", alex, at: 2, overlapping: true)) == .ignore)
        #expect(g.hear(said("yes", alex, at: 4)) == call("alex", "yes"))
    }

    @Test func aBareStopFromTheWindowsPersonStillActs() {
        var g = asked()
        #expect(g.hear(said("stop", maybeAlex, at: 2, overlapping: true)) == .stopSpeaking)
    }
}
