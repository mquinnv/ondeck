import AVFoundation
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
        #expect(throws: MicrophoneError.failed) { try Resampler(from: AVAudioFormat()) }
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
        try Microphone.tap(player, into: continuation)
        try engine.start()
        player.scheduleBuffer(try tone(format, seconds: 1), completionHandler: nil)
        player.play()
        let output = try #require(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 4096))
        for _ in 0..<12 { _ = try engine.renderOffline(4096, to: output) }
        engine.stop()
        return stream
    }
}
