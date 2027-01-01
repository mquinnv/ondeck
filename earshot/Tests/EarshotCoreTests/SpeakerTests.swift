import Foundation
import Testing
@testable import EarshotCore

/// A unit vector at the given cosine distance from [1, 0].
private func at(_ distance: Float) -> [Float] {
    let x = 1 - distance
    return [x, (1 - x * x).squareRoot()]
}

private func voice(_ name: String, _ embeddings: [[Float]]) -> Voice {
    Voice(name: name, label: "label of \(name)", spellings: [], embeddings: embeddings,
          model: "model", microphone: "mic", owner: false)
}

private let alex = voice("alex", [[1, 0, 0]])
private let sam = voice("sam", [[0, 1, 0]])
/// Two dimensions, for the tests that place a sample at an exact distance from alex.
private let flatAlex = voice("alex", [[1, 0]])

private func match(_ whole: [Float], windows: [[Float]] = [], seconds: Double = 2,
                   voices: [Voice] = [alex, sam]) -> Speaker {
    matchSpeaker(whole: whole, windows: windows, seconds: seconds, voices: voices, config: MatchConfig())
}

@Suite struct CosineDistanceTests {
    @Test func sameOrthogonalAndOppositeDirections() {
        #expect(cosineDistance([2, 0], [5, 0]) == 0)
        #expect(cosineDistance([1, 0], [0, 1]) == 1)
        #expect(cosineDistance([1, 0], [-1, 0]) == 2)
    }

    @Test(arguments: [
        ([Float](), [Float]()),
        ([0, 0], [1, 0]),
        ([1, 0], [0, 0]),
        ([1, 0], [1, 0, 0]),
        ([Float.nan, 0], [1, 0]),
    ])
    func unusableVectorsNeverMatch(a: [Float], b: [Float]) {
        #expect(cosineDistance(a, b) == .infinity)
    }
}

@Suite struct MatchConfigTests {
    private func decode(_ json: String) throws -> MatchConfig {
        try JSONDecoder().decode(MatchConfig.self, from: Data(json.utf8))
    }

    @Test func missingKeysKeepTheirDefaults() throws {
        #expect(try decode("{}") == MatchConfig())
        var expected = MatchConfig()
        expected.maxDistance = 0.5
        #expect(try decode(#"{"maxDistance": 0.5}"#) == expected)
    }

    @Test func everyKeyIsRead() throws {
        var expected = MatchConfig()
        expected.maxDistance = 0.5
        expected.margin = 0.25
        expected.minSpeech = 2
        expected.unsureExtra = 0.125
        let json = #"{"maxDistance": 0.5, "margin": 0.25, "minSpeech": 2, "unsureExtra": 0.125}"#
        #expect(try decode(json) == expected)
    }

    @Test func wrongTypeIsAnError() {
        #expect(throws: DecodingError.self) { try decode(#"{"margin": "wide"}"#) }
    }
}

@Suite struct SpeakerTests {
    @Test func startingValues() {
        let config = MatchConfig()
        #expect(config.maxDistance == 0.45)
        #expect(config.margin == 0.10)
        #expect(config.minSpeech == 1.0)
        #expect(config.unsureExtra == 0.15)
    }

    @Test func closestWithinDistanceAndMargin() {
        #expect(match([0.9, 0.3, 0]) == .known("alex"))
    }

    @Test func tooFarFromEveryone() {
        #expect(match([0, 0, 1]) == .unknown)
    }

    @Test func twoVoicesWithinMargin() {
        #expect(match([0.72, 0.69, 0]) == .unknown)
    }

    @Test func noVoicesEnrolled() {
        #expect(match([1, 0, 0], voices: []) == .unknown)
        #expect(match([1, 0, 0], seconds: 0.5, voices: []) == .unknown)
    }

    @Test func shortSpeechIsAtBestUnsure() {
        #expect(match(at(0.59), seconds: 0.5, voices: [flatAlex]) == .unsure("alex"))
        #expect(match(at(0.61), seconds: 0.5, voices: [flatAlex]) == .unknown)
        #expect(match(at(0), seconds: 0.5, voices: [flatAlex]) == .unsure("alex"))
    }

    @Test func marginDoesNotApplyToShortSpeech() {
        #expect(match([0.72, 0.69, 0], seconds: 0.5) == .unsure("alex"))
    }

    @Test func minSpeechItselfIsEnough() {
        #expect(match(at(0), seconds: 1.0, voices: [flatAlex]) == .known("alex"))
    }

    @Test func windowsMatchDifferentPeople() {
        #expect(match([1, 0, 0], windows: [[1, 0, 0], [0, 1, 0]], seconds: 4) == .mixed)
    }

    @Test func mixedWinsOverUnsure() {
        #expect(match([1, 0, 0], seconds: 0.5) == .unsure("alex"))
        #expect(match([1, 0, 0], windows: [[1, 0, 0], [0, 1, 0]], seconds: 0.5) == .mixed)
    }

    @Test func oneWindowUnknownOthersAlex() {
        #expect(match([1, 0, 0], windows: [[1, 0, 0], [0, 0, 1], [0.9, 0.3, 0]], seconds: 4) == .known("alex"))
    }

    @Test func oneEnrolledPersonNeedsOnlyTheDistance() {
        #expect(match(at(0.44), voices: [flatAlex]) == .known("alex"))
        #expect(match(at(0.46), voices: [flatAlex]) == .unknown)
    }

    @Test func aPersonsDistanceIsTheSmallestOverTheirEmbeddings() {
        let alexTwice = voice("alex", [[0, 0, 1], [1, 0, 0]])
        #expect(match([1, 0, 0], voices: [alexTwice, sam]) == .known("alex"))
    }
}
