import AVFoundation
import CoreAudio

public enum MicrophoneError: Error, Equatable, CustomStringConvertible, Sendable {
    case notAllowed, notFound, failed, changed, lost

    public var description: String {
        switch self {
        case .notAllowed:
            "this program may not use the microphone: allow it in System Settings, Privacy & Security, Microphone"
        case .notFound: "there is no microphone"
        case .failed: "the microphone could not be started"
        case .changed: "the Mac switched to another microphone, and voices are only known on the one they were enrolled with"
        case .lost: "the microphone stopped and could not be started again"
        }
    }
}

/// The Mac's current microphone, with what the Mac itself plays taken out.
public actor Microphone {
    private let engine: AVAudioEngine
    /// The device in use since the start.
    private var device: InputDevice?
    private var sound: AsyncThrowingStream<[Float], any Error>.Continuation?
    /// Tells one start from the next.
    private var run = 0
    private var engineObserver: (any NSObjectProtocol)?
    private var deviceObserver: AudioObjectPropertyListenerBlock?

    public init(engine: sending AVAudioEngine) {
        self.engine = engine
    }

    /// The device in use or, before the start, the one that would be.
    public var name: String { (device ?? InputDevice.current())?.name ?? "" }

    /// Asks the user the first time, and from then on gives the same answer.
    public static func requestPermission() async -> Bool {
        await AVCaptureDevice.requestAccess(for: .audio)
    }

    /// Opens the microphone. The stream carries 16 kHz mono sound. It ends with
    /// an error if the sound can no longer be had from the same device.
    public func start() throws -> AsyncThrowingStream<[Float], any Error> {
        stop()
        // Without permission macOS gives silence and no error.
        guard AVCaptureDevice.authorizationStatus(for: .audio) == .authorized else {
            throw MicrophoneError.notAllowed
        }
        guard let current = InputDevice.current() else { throw MicrophoneError.notFound }
        let (stream, continuation) = AsyncThrowingStream<[Float], any Error>.makeStream()
        do {
            try connect(to: continuation)
        } catch {
            disconnect()
            throw MicrophoneError.failed
        }
        device = current
        sound = continuation
        run += 1
        // Nobody listening any more must also close the microphone.
        continuation.onTermination = { [weak self, run] _ in
            Task { await self?.stop(run: run) }
        }
        observe()
        return stream
    }

    public func stop() { end(with: nil) }

    private func stop(run: Int) {
        if run == self.run { stop() }
    }

    private func end(with error: MicrophoneError?) {
        guard let sound else { return }
        self.sound = nil
        device = nil
        if let engineObserver { NotificationCenter.default.removeObserver(engineObserver) }
        engineObserver = nil
        if let deviceObserver { InputDevice.stopObserving(deviceObserver) }
        deviceObserver = nil
        disconnect()
        sound.finish(throwing: error)
    }

    private func connect(to sound: AsyncThrowingStream<[Float], any Error>.Continuation) throws {
        let input = engine.inputNode
        if !input.isVoiceProcessingEnabled { try input.setVoiceProcessingEnabled(true) }
        input.voiceProcessingOtherAudioDuckingConfiguration =
            AVAudioVoiceProcessingOtherAudioDuckingConfiguration(enableAdvancedDucking: false, duckingLevel: .min)
        // Voice processing needs the output side too, which exists once this is used.
        _ = engine.mainMixerNode
        try Self.tap(input, into: sound)
        engine.prepare()
        try engine.start()
    }

    private func disconnect() {
        engine.stop()
        engine.inputNode.removeTap(onBus: 0)
    }

    /// Not isolated, because the audio system calls the tap on its own thread
    /// and a closure made inside the actor would trap there.
    nonisolated static func tap(_ node: AVAudioNode,
                                into sound: AsyncThrowingStream<[Float], any Error>.Continuation) throws {
        let format = node.outputFormat(forBus: 0)
        let resampler = try Resampler(from: format)
        node.installTap(onBus: 0, bufferSize: 4096, format: format) { buffer, _ in
            do {
                sound.yield(try resampler.resample(buffer))
            } catch {
                sound.finish(throwing: MicrophoneError.lost)
            }
        }
    }

    // MARK: Changes of device

    private func observe() {
        let changed: @Sendable () -> Void = { [weak self, run] in
            Task { await self?.resume(run: run) }
        }
        engineObserver = NotificationCenter.default.addObserver(
            forName: .AVAudioEngineConfigurationChange, object: engine, queue: nil) { _ in changed() }
        deviceObserver = InputDevice.observe(changed)
    }

    private func resume(run: Int) {
        guard run == self.run, let sound else { return }
        guard InputDevice.current() == device else { return end(with: .changed) }
        // The engine stops itself when a change concerns it.
        if engine.isRunning { return }
        do {
            disconnect()
            try connect(to: sound)
        } catch {
            end(with: .lost)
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
        else { throw MicrophoneError.failed }
        self.mono = mono
        self.output = output
        self.converter = converter
    }

    func resample(_ buffer: AVAudioPCMBuffer) throws -> [Float] {
        let capacity = Double(buffer.frameLength) * output.sampleRate / mono.sampleRate
        guard let input = AVAudioPCMBuffer(pcmFormat: mono, frameCapacity: max(1, buffer.frameLength)),
              let result = AVAudioPCMBuffer(pcmFormat: output, frameCapacity: AVAudioFrameCount(capacity) + 64),
              let source = buffer.floatChannelData, let target = input.floatChannelData
        else { throw MicrophoneError.failed }
        target[0].update(from: source[0], count: Int(buffer.frameLength))
        input.frameLength = buffer.frameLength

        var given = false
        var failure: NSError?
        let status = converter.convert(to: result, error: &failure) { _, status in
            status.pointee = given ? .noDataNow : .haveData
            defer { given = true }
            return given ? nil : input
        }
        guard status != .error, let samples = result.floatChannelData else { throw MicrophoneError.failed }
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
    static func observe(_ changed: @escaping @Sendable () -> Void) -> AudioObjectPropertyListenerBlock {
        let block: AudioObjectPropertyListenerBlock = { _, _ in changed() }
        var address = defaultInput
        AudioObjectAddPropertyListenerBlock(AudioObjectID(kAudioObjectSystemObject), &address, nil, block)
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
