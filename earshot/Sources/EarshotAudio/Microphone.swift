import AVFoundation
import CoreAudio
import Synchronization

public enum MicrophoneError: Error, Equatable, CustomStringConvertible, Sendable {
    case notAllowed, notFound, changed, lost, silent
    case failed(Cause?)

    /// The error underneath, without its text.
    public struct Cause: Equatable, Sendable {
        let domain: String
        let code: Int

        init(_ error: any Error) {
            domain = (error as NSError).domain
            code = (error as NSError).code
        }
    }

    public var description: String {
        switch self {
        case .notAllowed:
            "this program may not use the microphone: allow it in System Settings, Privacy & Security, Microphone"
        case .notFound: "there is no microphone"
        case .failed(let cause):
            "the microphone could not be started" + (cause.map { " (\($0.domain) \($0.code))" } ?? "")
        case .changed: "the Mac switched to another microphone, and voices are only known on the one they were enrolled with"
        case .lost: "the microphone stopped and could not be started again"
        case .silent: "the microphone is on, but nothing has come from it for 3 seconds"
        }
    }
}

/// What `Microphone` needs from the Mac. Tests put their own in its place.
protocol AudioInput {
    var isAllowed: Bool { get }
    /// The input device chosen in the Mac's sound settings.
    var device: InputDevice? { get }
    var isRunning: Bool { get }
    func connect(to feed: SoundFeed) throws
    func disconnect()
    /// Calls `changed` whenever the device or its format may have changed,
    /// until the function it returns is called.
    func observe(_ changed: @escaping @Sendable () -> Void) throws -> () -> Void
}

/// Where the sound goes, and when some last came.
final class SoundFeed: Sendable {
    private let sound: AsyncThrowingStream<[Float], any Error>.Continuation
    private let now: @Sendable () -> SuspendingClock.Instant
    private let last: Mutex<SuspendingClock.Instant>

    init(_ sound: AsyncThrowingStream<[Float], any Error>.Continuation,
         now: @escaping @Sendable () -> SuspendingClock.Instant = { .now }) {
        self.sound = sound
        self.now = now
        last = Mutex(now())
    }

    /// How long nothing has come.
    var quiet: Duration { last.withLock { $0.duration(to: now()) } }

    /// Counts `quiet` from now.
    func restart() { last.withLock { $0 = now() } }

    func add(_ samples: [Float]) {
        restart()
        sound.yield(samples)
    }

    func finish(throwing error: MicrophoneError?) { sound.finish(throwing: error) }
}

/// The Mac's current microphone, with what the Mac itself plays taken out.
public actor Microphone {
    private let input: any AudioInput
    private let now: @Sendable () -> SuspendingClock.Instant
    /// Waits a second between two looks at whether sound still comes.
    private let wait: @Sendable () async throws -> Void
    /// The device in use since the start.
    private var device: InputDevice?
    private var feed: SoundFeed?
    /// Tells one start from the next.
    private var run = 0
    private var stopObserving: (() -> Void)?
    private var watch: Task<Void, any Error>?

    public init(engine: sending AVAudioEngine) {
        self.init(input: EngineInput(engine: engine))
    }

    /// The clock stands still while the Mac sleeps, so that waking up is not
    /// taken for a microphone gone quiet.
    init(input: sending any AudioInput,
         now: @escaping @Sendable () -> SuspendingClock.Instant = { .now },
         wait: @escaping @Sendable () async throws -> Void = { try await Task.sleep(for: .seconds(1)) }) {
        self.input = input
        self.now = now
        self.wait = wait
    }

    /// The device in use or, before the start, the one that would be.
    public var name: String { (device ?? input.device)?.name ?? "" }

    /// Asks the user the first time, and from then on gives the same answer.
    public static func requestPermission() async -> Bool {
        await AVCaptureDevice.requestAccess(for: .audio)
    }

    /// Opens the microphone. The stream carries 16 kHz mono sound. It ends with
    /// an error if the sound can no longer be had from the same device.
    public func start() throws -> AsyncThrowingStream<[Float], any Error> {
        stop()
        // Without permission macOS gives silence and no error.
        guard input.isAllowed else { throw MicrophoneError.notAllowed }
        guard let current = input.device else { throw MicrophoneError.notFound }
        let (stream, continuation) = AsyncThrowingStream<[Float], any Error>.makeStream()
        let feed = SoundFeed(continuation, now: now)
        run += 1
        device = current
        self.feed = feed
        do {
            // First of all, so that no change goes unseen while it starts.
            stopObserving = try input.observe { [weak self, run] in
                Task { await self?.resume(run: run) }
            }
            try connect(feed)
        } catch {
            stop()
            throw error as? MicrophoneError ?? .failed(.init(error))
        }
        // Nobody listening any more must also close the microphone.
        continuation.onTermination = { [weak self, run] _ in
            Task { await self?.stop(run: run) }
        }
        watch = Task { [weak self, run, wait] in
            repeat { try await wait() } while await self?.isHeard(run: run) == true
        }
        return stream
    }

    public func stop() { end(with: nil) }

    private func stop(run: Int) {
        if run == self.run { stop() }
    }

    private func end(with error: MicrophoneError?) {
        guard let feed else { return }
        self.feed = nil
        device = nil
        watch?.cancel()
        watch = nil
        stopObserving?()
        stopObserving = nil
        input.disconnect()
        feed.finish(throwing: error)
    }

    /// Connects, and makes sure that it runs on the device in use. A change
    /// while it starts can stop it again, so it gets a second try.
    private func connect(_ feed: SoundFeed) throws {
        for _ in 0..<2 {
            do {
                try input.connect(to: feed)
            } catch {
                // If the device is gone, that is why.
                try checkDevice()
                throw error
            }
            try checkDevice()
            feed.restart()
            if input.isRunning { return }
            input.disconnect()
        }
        throw MicrophoneError.failed(nil)
    }

    private func checkDevice() throws(MicrophoneError) {
        guard let current = input.device else { throw .notFound }
        if current != device { throw .changed }
    }

    /// After a change of the device or its format.
    private func resume(run: Int) {
        guard run == self.run, let feed else { return }
        do {
            try checkDevice()
            // The engine stops itself when a change concerns it.
            if input.isRunning { return }
            input.disconnect()
            try connect(feed)
        } catch MicrophoneError.changed {
            end(with: .changed)
        } catch MicrophoneError.notFound {
            end(with: .notFound)
        } catch {
            end(with: .lost)
        }
    }

    /// Whether sound still comes. If not, the stream ends.
    private func isHeard(run: Int) -> Bool {
        guard run == self.run, let feed else { return false }
        if feed.quiet < .seconds(3) { return true }
        end(with: .silent)
        return false
    }
}

/// The microphone as `AVAudioEngine` gives it.
private struct EngineInput: AudioInput {
    let engine: AVAudioEngine

    var isAllowed: Bool { AVCaptureDevice.authorizationStatus(for: .audio) == .authorized }
    var device: InputDevice? { .current() }
    var isRunning: Bool { engine.isRunning }

    func connect(to feed: SoundFeed) throws {
        let input = engine.inputNode
        if !input.isVoiceProcessingEnabled { try input.setVoiceProcessingEnabled(true) }
        input.voiceProcessingOtherAudioDuckingConfiguration =
            AVAudioVoiceProcessingOtherAudioDuckingConfiguration(enableAdvancedDucking: false, duckingLevel: .min)
        // Voice processing needs the output side too, which exists once this is used.
        _ = engine.mainMixerNode
        try tap(input, into: feed)
        engine.prepare()
        try engine.start()
    }

    func disconnect() {
        engine.stop()
        engine.inputNode.removeTap(onBus: 0)
    }

    func observe(_ changed: @escaping @Sendable () -> Void) throws -> () -> Void {
        let block = try InputDevice.observe(changed)
        let observer = NotificationCenter.default.addObserver(
            forName: .AVAudioEngineConfigurationChange, object: engine, queue: nil) { _ in changed() }
        return {
            NotificationCenter.default.removeObserver(observer)
            InputDevice.stopObserving(block)
        }
    }
}

/// Outside the actor, because the audio system calls the tap on its own thread
/// and a closure made inside the actor would trap there.
func tap(_ node: AVAudioNode, into feed: SoundFeed) throws {
    let format = node.outputFormat(forBus: 0)
    let resampler = try Resampler(from: format)
    node.installTap(onBus: 0, bufferSize: 4096, format: format) { buffer, _ in
        do {
            feed.add(try resampler.resample(buffer))
        } catch {
            feed.finish(throwing: .lost)
        }
    }
}

/// Turns the first channel of a sound into 16 kHz mono. With voice processing
/// on, that channel is the processed voice and the others are not wanted.
final class Resampler: @unchecked Sendable {
    // Unchecked, because only the thread that delivers the sound uses it.
    private let converter: AVAudioConverter
    private let mono, output: AVAudioFormat

    init(from format: AVAudioFormat) throws {
        guard format.sampleRate > 0, format.channelCount > 0, format.commonFormat == .pcmFormatFloat32,
              !format.isInterleaved,
              let mono = AVAudioFormat(standardFormatWithSampleRate: format.sampleRate, channels: 1),
              let output = AVAudioFormat(standardFormatWithSampleRate: Double(sampleRate), channels: 1),
              let converter = AVAudioConverter(from: mono, to: output)
        else { throw MicrophoneError.failed(nil) }
        self.mono = mono
        self.output = output
        self.converter = converter
    }

    func resample(_ buffer: AVAudioPCMBuffer) throws -> [Float] {
        let capacity = Double(buffer.frameLength) * output.sampleRate / mono.sampleRate
        guard let input = AVAudioPCMBuffer(pcmFormat: mono, frameCapacity: max(1, buffer.frameLength)),
              let result = AVAudioPCMBuffer(pcmFormat: output, frameCapacity: AVAudioFrameCount(capacity) + 64),
              let source = buffer.floatChannelData, let target = input.floatChannelData
        else { throw MicrophoneError.failed(nil) }
        target[0].update(from: source[0], count: Int(buffer.frameLength))
        input.frameLength = buffer.frameLength

        var given = false
        var failure: NSError?
        let status = converter.convert(to: result, error: &failure) { _, status in
            status.pointee = given ? .noDataNow : .haveData
            defer { given = true }
            return given ? nil : input
        }
        guard status != .error, let samples = result.floatChannelData else { throw MicrophoneError.failed(nil) }
        return Array(UnsafeBufferPointer(start: samples[0], count: Int(result.frameLength)))
    }
}

/// The input device chosen in the Mac's sound settings.
struct InputDevice: Equatable, Sendable {
    let id, name: String

    static func current() -> InputDevice? {
        var device = AudioDeviceID(kAudioObjectUnknown)
        var size = UInt32(MemoryLayout<AudioDeviceID>.size)
        var address = defaultInput
        guard AudioObjectGetPropertyData(AudioObjectID(kAudioObjectSystemObject), &address, 0, nil,
                                         &size, &device) == noErr,
              device != kAudioObjectUnknown,
              let id = text(kAudioDevicePropertyDeviceUID, of: device),
              let name = text(kAudioObjectPropertyName, of: device)
        else { return nil }
        return InputDevice(id: id, name: name)
    }

    /// Calls `changed` whenever another device is chosen, until `stopObserving`.
    static func observe(_ changed: @escaping @Sendable () -> Void) throws -> AudioObjectPropertyListenerBlock {
        let block: AudioObjectPropertyListenerBlock = { _, _ in changed() }
        var address = defaultInput
        let status = AudioObjectAddPropertyListenerBlock(AudioObjectID(kAudioObjectSystemObject), &address, nil, block)
        guard status == noErr else { throw NSError(domain: NSOSStatusErrorDomain, code: Int(status)) }
        return block
    }

    static func stopObserving(_ block: @escaping AudioObjectPropertyListenerBlock) {
        var address = defaultInput
        AudioObjectRemovePropertyListenerBlock(AudioObjectID(kAudioObjectSystemObject), &address, nil, block)
    }

    private static let defaultInput = AudioObjectPropertyAddress(
        mSelector: kAudioHardwarePropertyDefaultInputDevice,
        mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)

    private static func text(_ selector: AudioObjectPropertySelector, of device: AudioDeviceID) -> String? {
        var address = AudioObjectPropertyAddress(
            mSelector: selector, mScope: kAudioObjectPropertyScopeGlobal, mElement: kAudioObjectPropertyElementMain)
        var value: Unmanaged<CFString>?
        var size = UInt32(MemoryLayout<Unmanaged<CFString>?>.size)
        guard AudioObjectGetPropertyData(device, &address, 0, nil, &size, &value) == noErr else { return nil }
        return value?.takeRetainedValue() as String?
    }
}
