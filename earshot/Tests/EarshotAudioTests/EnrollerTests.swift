import Testing
@testable import EarshotAudio

/// Speech is any chunk whose first sample is not zero.
private struct LoudIsSpeech: SpeechDetector {
    let chunkSize = 1600
    func isSpeech(_ chunk: [Float]) async throws -> Bool { chunk[0] != 0 }
}

/// Embeds a sound as its loudest sample: whole numbers are different voices.
private struct ByLoudest: Embedder {
    let model = "test"
    func embed(_ samples: [Float]) async throws -> [Float] {
        (1...4).map { $0 == Int(samples.max() ?? 0) ? 1 : 0 }
    }
}

private func sound(_ voice: Float, _ seconds: Double) -> [Float] {
    [Float](repeating: voice, count: Int(seconds * 16_000))
}
private let silence = sound(0, 2.5)

/// Reads `sounds` to an enroller, in the small parts a microphone gives.
private func enroll(_ sounds: [[Float]]) async throws -> (requests: [Enroller.Request], embeddings: [[Float]]) {
    let all = Array(sounds.joined())
    let (stream, continuation) = AsyncStream<[Float]>.makeStream()
    for start in stride(from: 0, to: all.count, by: 700) {
        continuation.yield(Array(all[start..<min(start + 700, all.count)]))
    }
    continuation.finish()
    var requests: [Enroller.Request] = []
    var enroller = Enroller(detector: LoudIsSpeech(), embedder: ByLoudest(), maxDistance: 0.45)
    let embeddings = try await enroller.enroll(from: stream) { requests.append($0) }
    return (requests, embeddings)
}

private let one: [Float] = [1, 0, 0, 0]
private let two: [Float] = [0, 1, 0, 0]

@Suite struct EnrollerTests {
    @Test func eachPassageGivesOneEmbedding() async throws {
        let result = try await enroll([silence, sound(1, 8), silence, sound(1, 8), silence, sound(1, 8), silence])
        #expect(result.requests == [.read(0), .read(1), .read(2)])
        #expect(result.embeddings == [one, one, one])
    }

    @Test func aPauseForBreathDoesNotEndAPassage() async throws {
        let passage = [sound(1, 3), sound(0, 1.5), sound(1, 3), silence]
        let result = try await enroll(passage + passage + passage)
        #expect(result.requests == [.read(0), .read(1), .read(2)])
    }

    @Test func underFiveSecondsOfSpeechIsAskedForAgain() async throws {
        let result = try await enroll([sound(1, 4.9), silence, sound(1, 5), silence,
                                       sound(1, 8), silence, sound(1, 8), silence])
        #expect(result.requests == [.read(0), .readAgainTooShort(0), .read(1), .read(2)])
    }

    @Test func theOneUnlikeTheOthersIsAskedForAgain() async throws {
        let result = try await enroll([sound(1, 8), silence, sound(2, 8), silence, sound(1, 8), silence,
                                       sound(1, 8), silence])
        #expect(result.requests == [.read(0), .read(1), .read(2), .readAgainUnlike(1)])
        #expect(result.embeddings == [one, one, one])
    }

    @Test func aPassageReadAgainMustAlsoBeLongEnough() async throws {
        let result = try await enroll([sound(2, 8), silence, sound(1, 8), silence, sound(1, 8), silence,
                                       sound(1, 2), silence, sound(1, 8), silence])
        #expect(result.requests == [.read(0), .read(1), .read(2), .readAgainUnlike(0), .readAgainTooShort(0)])
        #expect(result.embeddings == [one, one, one])
    }

    @Test func twoOfAKindBeatTheFirst() async throws {
        let result = try await enroll([sound(1, 8), silence, sound(2, 8), silence, sound(2, 8), silence,
                                       sound(2, 8), silence])
        #expect(result.requests.last == .readAgainUnlike(0))
        #expect(result.embeddings == [two, two, two])
    }

    @Test func aRoomThatIsNeverQuietStillEndsThePassage() async throws {
        let result = try await enroll([sound(1, 95), silence])
        #expect(result.requests == [.read(0), .read(1), .read(2)])
    }

    @Test func soundThatEndsEarlyIsAnError() async throws {
        await #expect(throws: EnrollerError.soundEnded) { try await enroll([sound(1, 8), silence]) }
    }
}
