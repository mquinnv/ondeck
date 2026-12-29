import EarshotCore
import Testing
@testable import EarshotAudio

@Suite struct CorrectedTextTests {
    private struct Failure: Error {}
    private let name = WakeName(name: "Claude", aliases: [])

    @Test func aCorrectionIsUsedUnlessItChangesTheCall() async throws {
        #expect(try await corrected("Where is Hirul?", for: name) { "Where is Hyrule?" } == "Where is Hyrule?")
        #expect(try await corrected("Claude, go.", for: name) { "Clyde, go." } == "Claude, go.")
        #expect(try await corrected("Claude, go.", for: name) { nil } == "Claude, go.")
    }

    @Test func aFailedCorrectionKeepsWhatWasHeard() async throws {
        #expect(try await corrected("Claude, go.", for: name) { throw Failure() } == "Claude, go.")
    }

    @Test func cancellingIsNotAFailedCorrection() async {
        await #expect(throws: CancellationError.self) {
            try await corrected("Claude, go.", for: name) { throw CancellationError() }
        }
        let task = Task {
            // Whatever a model throws when its task is cancelled.
            try await corrected("Claude, go.", for: name) {
                try? await Task.sleep(for: .seconds(60))
                throw Failure()
            }
        }
        task.cancel()
        await #expect(throws: CancellationError.self) { try await task.value }
    }
}
