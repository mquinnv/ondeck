import EarshotAudio
import EarshotCore
import Foundation

/// No case carries a value, so that no name reaches a message.
enum CommandError: Error, Equatable, CustomStringConvertible {
    case usage, labelNeeded, nobodyThere, notEnrolled

    var description: String {
        switch self {
        case .usage: """
            usage:
              earshot enroll NAME [--label LABEL] [--owner] [--spelling TEXT ...]
                List other ways the name may be written, run together too: Alix, Alexs, AJ.
              earshot models
              earshot voices
              earshot forget NAME
              earshot transcribe
              earshot bench record DIR [--hey]
              earshot bench score DIR
              earshot bench delete DIR
            """
        case .labelNeeded: "Player One and Player Two are taken: choose a label with --label"
        case .nobodyThere: "this needs someone at the terminal"
        case .notEnrolled: "nobody of that name is enrolled"
        }
    }
}

@main struct Main {
    static func main() async {
        do {
            try await run(Array(CommandLine.arguments.dropFirst()))
        } catch {
            FileHandle.standardError.write(Data("earshot: \(message(for: error))\n".utf8))
            exit(error as? CommandError == .usage ? 2 : 1)
        }
    }

    private static func run(_ arguments: [String]) async throws {
        let directory = stateDirectory(environment: ProcessInfo.processInfo.environment,
                                       home: FileManager.default.homeDirectoryForCurrentUser)
        let rest = Array(arguments.dropFirst())
        switch arguments.first {
        case "enroll":
            try await enroll(rest, directory: directory)
        case "models" where rest.isEmpty:
            try await models(ModelFiles.all.map { model in
                ModelStep(name: "\(model.purpose), \(model.size)", isPresent: model.isPresent, download: model.download)
            }) { print($0); fflush(stdout) }
        case "voices" where rest.isEmpty:
            for voice in try VoiceStore(directory: directory).all() {
                print("\(voice.name)\t\(voice.label)\(voice.owner ? "\towner" : "")")
            }
        case "forget" where rest.count == 1:
            guard try VoiceStore(directory: directory).forget(rest[0]) else { throw CommandError.notEnrolled }
            print("Forgotten.")
        case "transcribe" where rest.isEmpty:
            try await transcribe(directory: directory)
        case "bench":
            try await bench(rest, directory: directory)
        default:
            throw CommandError.usage
        }
    }
}

struct ModelStep {
    let name: String
    let isPresent: Bool
    let download: () async throws -> Void
}

/// `earshot models`: downloads the models that are not on this Mac. It needs
/// nobody at the terminal and opens no microphone.
func models(_ steps: [ModelStep], show: (String) -> Void) async throws {
    for step in steps {
        if step.isPresent {
            show("\(step.name): already on this Mac")
        } else {
            show("\(step.name): downloading from Hugging Face")
            try await step.download()
        }
    }
    show("All speech models are on this Mac.")
}

/// Only messages known to hold no name, word or number of anybody's voice.
func message(for error: any Error) -> String {
    switch error {
    case let error as CommandError: error.description
    case let error as BenchError: error.description
    case let error as ConfigError: error.description
    case let error as MicrophoneError: error.description
    case let error as EnrollerError: error.description
    case let error as ModelError: error.description
    case let error as TranscribeError: error.description
    case let error as VoiceStoreError:
        switch error {
        case .secondOwner: "someone else is the owner already"
        case .labelTaken: "that label is taken, or it holds someone's name or a spelling of it"
        case .corrupt: "voices.json is damaged and was left as it is"
        case .unreadable: "voices.json could not be read"
        case .unwritable: "voices.json could not be written"
        }
    case let error as URLError: "the models could not be downloaded: \(error.localizedDescription)"
    default: "unexpected error (\((error as NSError).domain) \((error as NSError).code))"
    }
}
