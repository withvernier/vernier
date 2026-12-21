import AudioToolbox
import CoreAudio
import Foundation

@available(macOS 14.2, *)
final class MeetingLineCapture {
    private var tap = AudioObjectID(kAudioObjectUnknown)
    private var device = AudioObjectID(kAudioObjectUnknown)
    private var callback: AudioDeviceIOProcID?
    private var file: ExtAudioFileRef?
    private var writingError: OSStatus = noErr
    private var receivedSignal = false
    private var bytesPerFrame: UInt32 = 0
    private var running = false

    init(fileURL: URL) throws {
        let description = CATapDescription(monoGlobalTapButExcludeProcesses: [])
        description.name = "Vernier Line"
        description.isPrivate = true
        description.muteBehavior = .unmuted

        do {
            try Self.check(AudioHardwareCreateProcessTap(description, &tap))
            var address = AudioObjectPropertyAddress(
                mSelector: kAudioTapPropertyFormat,
                mScope: kAudioObjectPropertyScopeGlobal,
                mElement: kAudioObjectPropertyElementMain
            )
            var stream = AudioStreamBasicDescription()
            var size = UInt32(MemoryLayout.size(ofValue: stream))
            try Self.check(AudioObjectGetPropertyData(tap, &address, 0, nil, &size, &stream))
            guard stream.mSampleRate > 0, stream.mChannelsPerFrame == 1, stream.mBytesPerFrame > 0 else {
                throw MeetingRecorderError.lineFormat
            }
            bytesPerFrame = stream.mBytesPerFrame
            try openFile(fileURL, stream: stream)

            let subTap: [String: Any] = [
                kAudioSubTapUIDKey: description.uuid.uuidString,
                kAudioSubTapDriftCompensationKey: true,
            ]
            let properties: [String: Any] = [
                kAudioAggregateDeviceNameKey: "Vernier Line",
                kAudioAggregateDeviceUIDKey: UUID().uuidString,
                kAudioAggregateDeviceIsPrivateKey: true,
                kAudioAggregateDeviceTapListKey: [subTap],
            ]
            try Self.check(AudioHardwareCreateAggregateDevice(properties as CFDictionary, &device))
            try Self.check(AudioDeviceCreateIOProcID(device, { _, _, input, _, _, _, data in
                guard let data else { return noErr }
                return Unmanaged<MeetingLineCapture>.fromOpaque(data).takeUnretainedValue().write(input)
            }, Unmanaged.passUnretained(self).toOpaque(), &callback))
            try Self.check(AudioDeviceStart(device, callback))
            running = true
        } catch {
            _ = close()
            throw error
        }
    }

    deinit { _ = close() }

    private func openFile(_ url: URL, stream: AudioStreamBasicDescription) throws {
        var pcm = AudioStreamBasicDescription(
            mSampleRate: stream.mSampleRate,
            mFormatID: kAudioFormatLinearPCM,
            mFormatFlags: kAudioFormatFlagIsFloat | kAudioFormatFlagIsPacked,
            mBytesPerPacket: 4,
            mFramesPerPacket: 1,
            mBytesPerFrame: 4,
            mChannelsPerFrame: 1,
            mBitsPerChannel: 32,
            mReserved: 0
        )
        try Self.check(ExtAudioFileCreateWithURL(url as CFURL, kAudioFileCAFType, &pcm, nil, 0, &file))
        guard let file else { throw MeetingRecorderError.lineFormat }
        var input = stream
        try Self.check(ExtAudioFileSetProperty(
            file,
            kExtAudioFileProperty_ClientDataFormat,
            UInt32(MemoryLayout.size(ofValue: input)),
            &input
        ))
        try Self.check(ExtAudioFileWriteAsync(file, 0, nil))
    }

    // Only the Core Audio callback touches these counters until AudioDeviceStop returns.
    private func write(_ input: UnsafePointer<AudioBufferList>) -> OSStatus {
        guard writingError == noErr, let file, input.pointee.mNumberBuffers == 1,
              let data = input.pointee.mBuffers.mData else { return noErr }
        let frames = input.pointee.mBuffers.mDataByteSize / bytesPerFrame
        guard frames > 0 else { return noErr }
        writingError = ExtAudioFileWriteAsync(file, frames, input)
        if !receivedSignal {
            receivedSignal = UnsafeRawBufferPointer(start: data, count: Int(input.pointee.mBuffers.mDataByteSize))
                .contains { $0 != 0 }
        }
        return noErr
    }

    func stop() throws {
        try Self.check(close())
        guard receivedSignal else { throw MeetingRecorderError.emptyLine }
    }

    private func close() -> OSStatus {
        if let callback {
            if running { AudioDeviceStop(device, callback) }
            AudioDeviceDestroyIOProcID(device, callback)
            self.callback = nil
        }
        running = false
        if device != kAudioObjectUnknown {
            AudioHardwareDestroyAggregateDevice(device)
            device = AudioObjectID(kAudioObjectUnknown)
        }
        if tap != kAudioObjectUnknown {
            AudioHardwareDestroyProcessTap(tap)
            tap = AudioObjectID(kAudioObjectUnknown)
        }
        if let file {
            let result = ExtAudioFileDispose(file)
            if writingError == noErr { writingError = result }
            self.file = nil
        }
        return writingError
    }

    private static func check(_ code: OSStatus) throws {
        if code != noErr { throw NSError(domain: NSOSStatusErrorDomain, code: Int(code)) }
    }
}
