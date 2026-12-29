import EarshotCore
import Testing
@testable import earshot

@Suite struct BenchLinesTests {
    @Test(arguments: [0, 1], [false, true])
    func eachPersonReadsSixtyCallsThenTenCommands(person: Int, hey: Bool) {
        let lines = BenchLines.calls(person: person, hey: hey)
        #expect(lines.map(\.kind) == Array(repeating: .call, count: 60)
            + [.stop, .quiet, .stop, .quiet, .stop, .quiet, .stop, .quiet, .stop, .quiet])
        // Both the ordinary name and, with --hey, the strict one must take them all for calls.
        let name = WakeName(name: "Claude", aliases: [], heyOnly: hey)
        for line in lines {
            guard case .called(let text) = name.parse(line.text) else {
                Issue.record("not a call: \(line.text)")
                continue
            }
            #expect((text == "stop.") == (line.kind == .stop))
            #expect((text == "quiet.") == (line.kind == .quiet))
            #expect(line.text.hasPrefix("Hey Claude, ") == hey)
            // Five seconds are enough to see it and say it.
            #expect(line.text.split(separator: " ").count <= 13)
        }
    }

    @Test func noCallIsReadTwice() {
        let calls = (BenchLines.calls(person: 0, hey: false) + BenchLines.calls(person: 1, hey: false))
            .filter { $0.kind == .call }.map(\.text)
        #expect(Set(calls).count == 120)
    }

    @Test func tenMentionsThatAreNotCalls() {
        #expect(BenchLines.mentions.count == 10)
        for text in BenchLines.mentions {
            #expect(text.contains("Claude"))
            #expect(WakeName(name: "Claude", aliases: []).parse(text) == .none)
        }
    }
}
