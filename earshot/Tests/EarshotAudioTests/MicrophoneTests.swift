import AVFoundation
import Synchronization
import Testing
@testable import EarshotAudio

/// Everything here runs without a microphone.
@Suite struct MicrophoneTests {
    private func tone(_ format: AVAudioFormat, seconds: Double, from: Int = 0) throws -> AVAudioPCMBuffer {
        let count = Int(format.sampleRate * seconds)
        let buffer = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(count)))
        buffer.frameLength = AVAudioFrameCount(count)
        let channels = try #require(buffer.floatChannelData)
        for channel in 0..<Int(format.channelCount) {
            for frame in 0..<count {
                // The voice is in the first channel; the others hold something else.
                let phase = 2 * Double.pi * 440 * Double(from + frame) / format.sampleRate
                channels[channel][frame] = channel == 0 ? Float(sin(phase)) / 2 : 1
            }
        }
        return buffer
    }

    @Test(arguments: [(48_000.0, UInt32(1)), (44_100, 2), (24_000, 1), (16_000, 1)])
    func soundBecomesSixteenKilohertzMono(rate: Double, channels: UInt32) throws {
        let format = try #require(AVAudioFormat(standardFormatWithSampleRate: rate, channels: channels))
        let resampler = try Resampler(from: format)
        var samples: [Float] = []
        let part = Int(rate / 10)
        for index in 0..<20 {
            samples += try resampler.resample(tone(format, seconds: 0.1, from: index * part))
        }
        // The converter holds back some milliseconds until more sound comes.
        #expect(abs(samples.count - 32_000) < 400)
        // Two seconds of 440 Hz cross zero upwards 880 times, with no gap where the parts join.
        let crossings = zip(samples, samples.dropFirst()).filter { $0 < 0 && $1 >= 0 }.count
        #expect(abs(crossings - 880) < 10)
        #expect((samples.map(abs).max() ?? 0) < 0.55)
    }

    @Test func aFormatWithNoSoundIsRefused() throws {
        #expect(throws: MicrophoneError.failed(nil)) { try Resampler(from: AVAudioFormat()) }
    }

    /// The audio system calls a tap on its own thread, where code that belongs
    /// to an actor would stop the program.
    @Test func aTapDeliversSoundFromTheAudioThread() async throws {
        for try await samples in try playThroughTap() {
            #expect(!samples.isEmpty)
            break
        }
    }

    /// The sound of a tap on an engine that plays to memory, not to a device.
    private func playThroughTap() throws -> AsyncThrowingStream<[Float], any Error> {
        let format = try #require(AVAudioFormat(standardFormatWithSampleRate: 48_000, channels: 1))
        let engine = AVAudioEngine()
        try engine.enableManualRenderingMode(.offline, format: format, maximumFrameCount: 4096)
        let player = AVAudioPlayerNode()
        engine.attach(player)
        engine.connect(player, to: engine.mainMixerNode, format: format)
        let (stream, continuation) = AsyncThrowingStream<[Float], any Error>.makeStream()
        try tap(player, into: SoundFeed(continuation))
        try engine.start()
        player.scheduleBuffer(try tone(format, seconds: 1), completionHandler: nil)
        player.play()
        let output = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 4096))
        for _ in 0..<12 { _ = try engine.renderOffline(4096, to: output) }
        engine.stop()
        return stream
    }
}

private let desk = InputDevice(id: "1", name: "Desk"), headset = InputDevice(id: "2", name: "Headset")

/// A microphone that is not there. `whileConnecting` runs during each
/// connection, with its number.
private final class FakeInput: AudioInput, Sendable {
    struct State {
        var device: InputDevice? = desk
        var isRunning = false
        var connections = 0
        var feed: SoundFeed?
        var changed: (@Sendable () -> Void)?
    }

    let state = Mutex(State())
    private let whileConnecting: @Sendable (Int, inout State) throws -> Void
    private let cannotObserve: Bool

    init(cannotObserve: Bool = false, whileConnecting: @escaping @Sendable (Int, inout State) throws -> Void = { _, _ in }) {
        self.cannotObserve = cannotObserve
        self.whileConnecting = whileConnecting
    }

    var isAllowed: Bool { true }
    var device: InputDevice? { state.withLock { $0.device } }
    var isRunning: Bool { state.withLock { $0.isRunning } }
    var isObserved: Bool { state.withLock { $0.changed != nil } }

    func connect(to feed: SoundFeed) throws {
        try state.withLock {
            $0.connections += 1
            $0.isRunning = true
            $0.feed = feed
            try whileConnecting($0.connections, &$0)
        }
    }

    func disconnect() { state.withLock { $0.isRunning = false } }

    func observe(_ changed: @escaping @Sendable () -> Void) throws -> () -> Void {
        if cannotObserve { throw NSError(domain: "listener", code: 5) }
        state.withLock { $0.changed = changed }
        return { self.state.withLock { $0.changed = nil } }
    }

    func change(_ body: (inout State) -> Void) {
        state.withLock { body(&$0); return $0.changed }?()
    }
}

/// How the microphone starts, changes and ends, on a device that is not there.
@Suite(.timeLimit(.minutes(1))) struct MicrophoneChangeTests {
    /// Never looks whether sound still comes.
    private func microphone(_ input: FakeInput) -> Microphone {
        Microphone(input: input, wait: { try await Task.sleep(for: .seconds(3600)) })
    }

    private func ending(_ stream: AsyncThrowingStream<[Float], any Error>) async -> MicrophoneError? {
        do {
            for try await _ in stream {}
            return nil
        } catch {
            return error as? MicrophoneError
        }
    }

    @Test func aChangeIsAlreadyWatchedForWhileItStarts() async throws {
        let watched = Mutex(false)
        let input = FakeInput { _, state in watched.withLock { $0 = state.changed != nil } }
        let microphone = microphone(input)
        let stream = try await microphone.start()
        #expect(watched.withLock { $0 })
        await microphone.stop()
        #expect(await ending(stream) == nil)
        #expect(!input.isObserved)
    }

    @Test(arguments: [(headset, .changed), (nil, .notFound)] as [(InputDevice?, MicrophoneError)])
    func anotherDeviceWhileItStartsIsAnError(device: InputDevice?, error: MicrophoneError) async {
        let input = FakeInput { _, state in state.device = device }
        await #expect(throws: error) { try await microphone(input).start() }
        #expect(!input.isRunning)
        #expect(!input.isObserved)
    }

    /// The engine fails too then, but the device is what matters.
    @Test(arguments: [(headset, .changed), (nil, .notFound)] as [(InputDevice?, MicrophoneError)])
    func aFailureBecauseOfAnotherDeviceSaysSo(device: InputDevice?, error: MicrophoneError) async {
        let input = FakeInput { _, state in
            state.device = device
            throw NSError(domain: "engine", code: -7)
        }
        await #expect(throws: error) { try await microphone(input).start() }
        #expect(!input.isRunning)
        #expect(!input.isObserved)
    }

    @Test func itStartsAgainIfAChangeStoppedItWhileStarting() async throws {
        let input = FakeInput { connection, state in state.isRunning = connection > 1 }
        let microphone = microphone(input)
        let stream = try await microphone.start()
        #expect(input.isRunning)
        await microphone.stop()
        #expect(await ending(stream) == nil)
    }

    @Test func itGivesUpIfItNeverRuns() async {
        let input = FakeInput { _, state in state.isRunning = false }
        await #expect(throws: MicrophoneError.failed(nil)) { try await microphone(input).start() }
        #expect(input.state.withLock { $0.connections } == 2)
        #expect(!input.isObserved)
    }

    @Test func aFailedStartKeepsItsCauseAndIsUndone() async {
        let cause = NSError(domain: "engine", code: -7, userInfo: [NSLocalizedDescriptionKey: "Desk"])
        let input = FakeInput { _, _ in throw cause }
        let error = await #expect(throws: MicrophoneError.self) { try await microphone(input).start() }
        #expect(error == .failed(.init(cause)))
        #expect(error?.description == "the microphone could not be started (engine -7)")
        #expect(!input.isRunning)
        #expect(!input.isObserved)
    }

    @Test func itDoesNotStartIfChangesCannotBeWatchedFor() async {
        let input = FakeInput(cannotObserve: true)
        await #expect(throws: MicrophoneError.failed(.init(NSError(domain: "listener", code: 5)))) {
            try await microphone(input).start()
        }
        #expect(!input.isRunning)
    }

    @Test(arguments: [(headset, .changed), (nil, .notFound)] as [(InputDevice?, MicrophoneError)])
    func anotherDeviceLaterEndsTheSound(device: InputDevice?, error: MicrophoneError) async throws {
        let input = FakeInput()
        let microphone = microphone(input)
        let stream = try await microphone.start()
        input.change { $0.device = device }
        #expect(await ending(stream) == error)
        #expect(!input.isRunning)
    }

    /// The time moves only when the microphone waits, by a second each time.
    @Test func threeSecondsWithoutSoundEndIt() async throws {
        let input = FakeInput()
        let start = SuspendingClock.now
        let seconds = Mutex(0)
        let microphone = Microphone(input: input, now: { start + .seconds(seconds.withLock { $0 }) }, wait: {
            try Task.checkCancellation()
            let second = seconds.withLock { $0 += 1; return $0 }
            // Sound comes up to the tenth second.
            if second <= 10 { input.state.withLock { $0.feed }?.add([0]) }
            if second > 100 { throw CancellationError() }
        })
        let stream = try await microphone.start()
        // In case it never ends by itself.
        let stop = Task { try await Task.sleep(for: .seconds(2)); await microphone.stop() }
        #expect(await ending(stream) == .silent)
        stop.cancel()
        #expect(seconds.withLock { $0 } == 13)
        #expect(!input.isRunning)
    }
}
