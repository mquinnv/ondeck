# Room Voice Agent (earshot) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Not approved.** Do not start until Michael approves the spec and answers its open decisions 1 to 4. Task 4 stops for him again.

**Goal:** A Mac program that tells enrolled people apart, passes on only what is said to it by name, and lets a running Claude Code session answer.

**Architecture:** A Swift package. `EarshotCore` holds all the rules as pure code with no audio and an injected clock. `EarshotAudio` wraps FluidAudio and AVFAudio behind protocols. The `earshot` executable is both the foreground listener (`run`) and the client a session uses (`listen`, `say`, `notify`), joined by a Unix socket.

**Tech Stack:** Swift 6, macOS 15 or later, FluidAudio 0.17.7 or later, swift-argument-parser, Swift Testing, AVFAudio.

**Spec:** `docs/superpowers/specs/2026-12-28-room-voice-agent-design.md`. Copy both documents into the new repository in Task 1.

## Global Constraints

- New private repository, `~/Projects/earshot`. No product code in ondeck.
- No audio is written to disk, except by `earshot bench record`, and only after a typed `yes`.
- No words, names or audio in any log. Counts and timings only.
- No network use except FluidAudio's first model download.
- Voiceprints, names and recordings never leave this Mac. No cloud speech or voice service, and no fallback to one.
- A stored name never appears in a `CALL` line, a log, or command output, except `earshot voices` and `enroll` in the user's own terminal. The session sees labels only.
- State directory: `~/Library/Application Support/earshot/`, mode 0700. Every file and the socket are mode 0600. The directory is excluded from backups.
- Audio inside the program is 16 kHz mono Float32.
- Timings: sentence-ending pause 0.6 s; longest piece 15 s; name-only window 8 s; answer window 10 s; reply spoken up to 120 s after delivery; undelivered calls kept 60 s.
- Limits: one reply per call; 300 characters; 5 held updates for 10 minutes.
- Starting match values: distance at most 0.45, margin 0.10, at least 1.0 s of speech, `unsure` allowed 0.15 further. Task 4 replaces them.
- Enrolment, the room test and `run` use the same `Microphone` and `Segmenter`. No second audio path.
- Tests use synthetic embeddings and text. Never commit a real voice, recording or household name; use `alex` and `sam`. In typed mode, `alex?` means unsure.
- Look up FluidAudio's current API before using it. Its own docs disagree on `loadModels` and `configure`.

## Review Focus

- The transcriber writes the name differently ("Juneau", "Juno's", "juno"): listed aliases match in any case, and a possessive does not count as a call (Task 2).
- Text holding a quote, newline or `CALL c9`: it stays one line and cannot forge a second call (Task 6).
- The listening session dies and another connects: no call is lost, and a repeat has the same ID (Task 6).
- The microphone is unplugged or AirPods connect mid-evening: listening resumes on the enrolled microphone, or the low tone plays and the terminal says why. It never looks alive while deaf (Tasks 3 and 7).
- "Juno, quiet" while a reply is being spoken: speech stops, and a later `say` for that call is refused (Task 5).

---

### Task 1: Voice matching and storage

**Files:** Create `Package.swift`, `Sources/EarshotCore/{Speaker,VoiceStore}.swift`, `Tests/EarshotCoreTests/{SpeakerTests,VoiceStoreTests}.swift`.

**Interfaces — Produces:**
- `struct Voice: Codable, Equatable { let name, label: String; let spellings: [String]; let embeddings: [[Float]]; let model, microphone: String }`
- `enum Speaker: Equatable { case known(String), unsure(String), unknown, mixed }`
- `struct MatchConfig: Codable { var maxDistance: Float = 0.45; var margin: Float = 0.10; var minSpeech = 1.0; var unsureExtra: Float = 0.15 }`
- `func cosineDistance(_ a: [Float], _ b: [Float]) -> Float`
- `func matchSpeaker(whole: [Float], windows: [[Float]], seconds: Double, voices: [Voice], config: MatchConfig) -> Speaker`
- `struct VoiceStore { init(directory: URL); func load(model: String, microphone: String) throws -> [Voice]; func save(_: Voice) throws; func forget(_ name: String) throws -> Bool }`, file `voices.json`.

- [ ] **Step 1: Failing matching tests** with small hand-made vectors:
  - `closestWithinDistanceAndMargin` is `.known("alex")`.
  - `tooFarFromEveryone`, `twoVoicesWithinMargin` and `noVoicesEnrolled` are `.unknown`.
  - Half a second of speech nearest to alex is `.unsure("alex")` at distance 0.59 and `.unknown` at 0.61, never `.known`. The margin does not apply.
  - `windowsMatchDifferentPeople` is `.mixed`; `oneWindowUnknownOthersAlex` is `.known("alex")`.
  - One enrolled person needs only the distance, since there is no runner-up.
- [ ] **Step 2: Failing store tests:** save, load, forget; modes 0700 and 0600; saving the same name replaces it; a label already used by someone else, or equal to any stored name, is refused; `forget("alex")` leaves no trace of alex's name, label, spellings or numbers in the file and leaves sam unchanged; the directory's `isExcludedFromBackup` is true; a corrupt file throws and is left as it was; `load` leaves out voices made with another model or microphone.
- [ ] **Step 3:** Run `swift test`. Expected: FAIL. Implement; a person's distance is the smallest over their embeddings. Run again. Expected: PASS. Commit.

### Task 2: The gate

**Files:** Create `Sources/EarshotCore/{Gate,WakeName}.swift`, `Tests/EarshotCoreTests/{GateTests,WakeNameTests}.swift`.

**Interfaces — Consumes:** `Speaker`. **Produces:**
- `struct WakeName { init(name: String, aliases: [String]); func parse(_ text: String) -> Address }` with `enum Address: Equatable { case none, nameOnly, called(String) }`. The string is the text without the name.
- `struct Utterance { let text: String; let speaker: Speaker; let start, end: Double; let overlapsAgent: Bool }`
- `enum GateAction: Equatable { case ignore, didNotCatch, opened, call(speaker: String, sure: Bool, text: String), stopSpeaking, quiet, comeBack, goAhead }`
- `struct Gate { init(name: WakeName); mutating func hear(_ u: Utterance) -> GateAction; mutating func openAnswer(for speaker: String, at: Double) }`

- [ ] **Step 1: Failing name tests:**
  - `"Juno, where next?"`, `"hey Juno where next"` and `"where next, Juno?"` are called. `"Juno."` is `nameOnly`.
  - `"I told him Juno said so"`, `"Juno's wrong again"` and `"where next"` are `none`.
  - `"I'm going north. Juno, where next?"` is `called("where next?")`.
  - The alias `"Juneau"` matches; matching ignores case and punctuation.
- [ ] **Step 2: Failing gate tests, by speaker,** outside any window:

| Said | known | unsure | unknown | mixed |
|---|---|---|---|---|
| no name | ignore | ignore | ignore | ignore |
| a call | call, sure | didNotCatch | didNotCatch | didNotCatch |
| name only | opened, for that person | opened, for any known person | didNotCatch | didNotCatch |
| stop, quiet | act | act | act | act |
| come back, go ahead | act | act | didNotCatch | didNotCatch |

- [ ] **Step 3: Failing window tests:**
  - After alex's `nameOnly`, alex's sentence starting at 7.9 s is a call and at 8.1 s is ignored. Sam's is ignored and leaves the window open. After an unsure `nameOnly`, sam's is a call.
  - After `openAnswer(for: "alex")`, `"yes"` from `.unsure("alex")` within 10 s is a call with `sure: false`; from `.unsure("sam")` or `.unknown` it is ignored. A window takes one sentence, then closes.
  - `stop`, `quiet`, `come back` and `go ahead` count only when they are all that follows the name. `"Juno, stop me if I'm wrong"` is a call.
  - While quiet, everything is ignored except `come back`, including after 24 hours on the clock.
  - With `overlapsAgent`, `stop`, `quiet` and a call from a known speaker act as usual. Everything else is `ignore`, with no tone.
- [ ] **Step 4:** Run `swift test --filter "Gate|WakeName"`. Expected: FAIL. Implement. Run again. Expected: PASS. Commit.

### Task 3: The audio path and enrolment

**Files:** Create `Sources/EarshotAudio/{Engines,FluidEngines,Microphone,Segmenter,Enroller}.swift`, `Sources/EarshotCore/Config.swift`, `Sources/earshot/{Main,EnrollCommand}.swift`, `Tests/EarshotAudioTests/SegmenterTests.swift`, `Tests/EarshotCoreTests/ConfigTests.swift`, `docs/licences.md`.

**Interfaces — Consumes:** Task 1. **Produces:**
- `struct Piece: Sendable { let samples: [Float]; let start, end, speechSeconds: Double }`
- `protocol Embedder: Sendable { var model: String { get }; func embed(_ samples: [Float]) async throws -> [Float] }`
- `protocol Transcriber: Sendable { func transcribe(_ samples: [Float], words: [String]) async throws -> String }`
- `actor Microphone { init(engine: AVAudioEngine); var name: String { get }; func start() throws -> AsyncThrowingStream<[Float], Error>; func stop() }`
- `struct Segmenter { mutating func add(_ samples: [Float], isSpeech: Bool, at: Double) -> Piece? }`
- `struct Config: Codable { var name: String; var aliases, words: [String]; var voice: String?; var match: MatchConfig }`, file `config.json`.
- `func identify(_: Piece, embedder: Embedder, voices: [Voice], config: MatchConfig) async throws -> Speaker`, with 1.5 s windows from 3 s up.

- [ ] **Step 1: Failing segmenter tests** with synthetic speech marks: 0.6 s of quiet ends a piece, 0.4 s does not, 15 s of speech is cut, and the next piece starts where the cut was. **Config tests:** a missing `name` is an error naming the file; the other fields have defaults.
- [ ] **Step 2:** Run `swift test`. Expected: FAIL. Implement both. Run again. Expected: PASS.
- [ ] **Step 3: Implement the microphone:** `setVoiceProcessingEnabled(true)`, ducking at `.min`, resampled to 16 kHz mono. On `AVAudioEngineConfigurationChange`, rebuild and resume. If that fails, or the microphone's name has changed, end the stream with an error that says so.
- [ ] **Step 4: Implement the FluidAudio engines:** streaming voice activity detection; WeSpeaker embeddings (256 numbers); batch transcription with vocabulary boosting from `words` plus the agent's name.
- [ ] **Step 5: Implement** `earshot enroll NAME --label LABEL [--spelling TEXT ...]` (three 10 s passages printed on screen, one embedding each, audio held in memory only) `earshot voices` (names and labels), and `earshot forget NAME`. The label defaults to the first free one of `Player One`, `Player Two`. Refuse a passage with under 5 s of speech, or one further than `maxDistance` from the other two, and ask for it again.
- [ ] **Step 6: Write `docs/licences.md`** with the licence and source page for FluidAudio and each model used. If one forbids personal use or cannot be found, stop and report.
- [ ] **Step 7:** Run `swift test`. Expected: PASS. Commit.

### Task 4: The room test (stops for Michael)

**Files:** Create `Sources/EarshotCore/BenchScore.swift`, `Sources/earshot/BenchCommand.swift`, `Tests/EarshotCoreTests/BenchScoreTests.swift`, `docs/room-test.md`.

**Interfaces — Consumes:** Tasks 1 to 3. **Produces:** `struct BenchScore { let lines, right, wrongPerson, noticed, falseWakes: Int; let medianToGate: Double }`, `func passes(_: BenchScore) -> Bool`, and the final `MatchConfig` defaults.

- [ ] **Step 1: Failing tests:** `passes` is true at 100 lines, right 95, wrongPerson 1, noticed 95, falseWakes 0 and medianToGate 1.5. It is false when any one is worse, and when `lines` is under 100.
- [ ] **Step 2: Implement the commands.**
  - `bench record DIR` says what it will record, waits for a typed `yes`, excludes DIR from backups, then shows 60 lines for each person. It saves one continuous take per person from the `Microphone`, one of ordinary talk, and the time each line was shown.
  - `bench score DIR` replays the takes through the real `Segmenter`, engines and `Gate`. It chooses from distances 0.30 to 0.70 and margins 0.05 to 0.20 on each person's first 10 lines, then scores the other 100. `medianToGate` is the 0.6 s pause plus measured processing time.
  - `bench delete DIR` deletes the recording.
- [ ] **Step 3:** Run `swift test`. Expected: PASS. Commit.
- [ ] **Step 4: STOP.** Michael runs `enroll` for both people, with their agreement, and then `bench record`, with the game on. An agent never starts a recording.
- [ ] **Step 5: Score it.** Also note how well echo removal handles sound from this Mac, and how often two people or the game ran a piece on without a pause.
- [ ] **Step 6: Write the numbers** (no names, no words) in `docs/room-test.md`, set the defaults, run `bench delete`, commit, and report. **On a fail, stop.** The spec says what to propose. Each option needs Michael's yes, and nothing may be sent to a cloud service.

### Task 5: Speech rules

**Files:** Create `Sources/EarshotCore/Outbox.swift`, `Tests/EarshotCoreTests/OutboxTests.swift`.

**Interfaces — Produces:**
- `enum OutboxResult: String { case ok = "OK", held = "HELD", noCall = "NO_CALL", answered = "ANSWERED", long = "LONG", quiet = "QUIET" }`
- `struct Outbox { mutating func delivered(call: String, speaker: String, at: Double); mutating func say(call: String, text: String, at: Double) -> OutboxResult; mutating func notify(_ text: String, at: Double) -> OutboxResult; mutating func goAhead(at: Double) -> [String]; mutating func stop(); mutating func close(speaker: String); var isQuiet: Bool { get set } }`

- [ ] **Step 1: Failing tests:**
  - `say` with an unknown call is `NO_CALL`. A second `say` for one call is `ANSWERED`. 301 characters is `LONG` and does not use up the call.
  - 121 s after delivery, `say` is `HELD` and `goAhead` returns the text.
  - `stop()` closes every open call, so a later `say` is `NO_CALL`. Held updates stay. Setting `isQuiet` does the same, and `say` while quiet is `QUIET`.
  - `close(speaker:)` closes that person's open calls and nobody else's.
  - `notify` is `HELD`; the sixth drops the oldest; one is gone after 10 minutes; the same text twice is held once; while quiet it is `QUIET` and nothing is held.
  - `goAhead` returns held texts oldest first, then nothing.
- [ ] **Step 2:** Run `swift test --filter Outbox`. Expected: FAIL. Implement. Run again. Expected: PASS. Commit.

### Task 6: The socket and the session's commands

**Files:** Create `Sources/EarshotCore/{CallLine,CallQueue}.swift`, `Sources/earshot/{Server,ListenCommand,SayCommand,NotifyCommand}.swift`, `Tests/EarshotCoreTests/{CallLineTests,CallQueueTests}.swift`, `Tests/earshotTests/SocketTests.swift`.

**Interfaces — Consumes:** `Outbox`, `Voice`. **Produces:**
- `struct NameMask { init(voices: [Voice]); func outgoing(_ text: String) -> String; func spoken(_ text: String) -> String }`, in `Sources/EarshotCore/NameMask.swift`. `outgoing` turns names and spellings into labels; `spoken` turns labels into names. `Call.speaker` is always a label.
- `struct Call { let id, speaker, text: String; let sure: Bool }` and `func callLine(_: Call) -> String`, which gives `CALL c7 speaker="Player One" sure=yes text="where next?"`. Speaker and text are JSON strings.
- `struct CallQueue { mutating func add(_: Call, at: Double) -> Bool; func pending() -> [Call]; mutating func acknowledge(_ id: String); mutating func expire(at: Double) -> [Call]; mutating func listener(connected: Bool, at: Double) }`. `add` is false when no listener has been connected in the last 60 s, or ever.
- Commands: `earshot listen`, `earshot say [--ask] CALL TEXT`, `earshot notify TEXT`. `say` and `notify` print the `OutboxResult`; any result but `OK` or `HELD` exits 1.

- [ ] **Step 1: Failing tests** (masking, in `NameMaskTests.swift`): `"is Alex ahead of sam's team?"` goes out as `"is Player One ahead of Player Two's team?"`; `"same"` is untouched; a listed spelling is masked; `"Well done, Player One"` is spoken as `"Well done, alex"`. **Lines and queue:** a quote, newline, control character or `CALL c9` inside the text leaves exactly one line that parses back to the same text; a call stays pending until acknowledged; `expire` returns calls 60 s old; `add` is refused before the first listener and 61 s after the last one left.
- [ ] **Step 2: Failing socket tests** in a temporary directory: a call reaches a connected listener; one made 5 s after it left reaches the next; one sent but not acknowledged is sent again with the same ID; a second listener replaces the first, which prints `REPLACED` and exits 0; the socket is mode 0600; with no program running, each command prints `earshot: not running` and exits 2.
- [ ] **Step 3:** Run `swift test`. Expected: FAIL. Implement. `listen` acknowledges a call only after flushing its line, and prints `GONE` before exiting when the program stops, so silence is never mistaken for "nobody called". The acknowledgement is what calls `Outbox.delivered`.
- [ ] **Step 4:** Run `swift test`. Expected: PASS. Commit.

### Task 7: Live listening and speaking

**Files:** Create `Sources/EarshotAudio/Player.swift`, `Sources/earshot/{RunCommand,Room}.swift`, `Tests/earshotTests/RoomTests.swift`. Modify `Sources/earshot/Main.swift`.

**Interfaces — Consumes:** everything above. **Produces:**
- `actor Room { init(gate:outbox:queue:voices:config:transcriber:embedder:player:clock:); func heard(_: Piece) async }`
- `protocol Player: Sendable { func speak(_ text: String) async; func stop() async; func play(_ tone: Tone) async }` with `enum Tone { case heard, didNotCatch, update }`
- `earshot run [--session-words FILE] [--typed]`. The file adds one word or phrase a line to `words`. `--typed` uses no microphone, reads `alex: Juno, where next?` lines from standard input, and uses its own socket in a directory named by `EARSHOT_DIR`. The normal socket never accepts heard text.

- [ ] **Step 1: Failing room tests** with fake engines and player:
  - A known call plays `heard` and queues one call. An unknown voice saying the name plays `didNotCatch` and queues nothing.
  - No name plays nothing and queues nothing, and its text appears in no log line.
  - A refused or expired call plays `didNotCatch`.
  - Two replies play one after the other. Speech waits for a gap in the talk, but no more than 3 s.
  - "Juno, stop" during the first of two replies silences both, and neither is replayed.
  - `overlapsAgent` is true when the piece's start to end overlaps playback, even if playback ended before the text was ready.
  - `say --ask` opens the answer window when playback ends, not when it starts.  - A call from alex that mentions sam queues a line with neither name. A reply holding a label is spoken with the name.
  - After `forget("alex")` in another process, alex's next sentence is `unknown` without a restart, alex's open calls are closed, and sam still works.
  - An engine error is counted, and never crashes or speaks.
- [ ] **Step 2:** Run `swift test`. Expected: FAIL. Implement the room and `--typed`. Run again. Expected: PASS.
- [ ] **Step 3: Implement the player** with `AVSpeechSynthesizer`, played through the microphone's `AVAudioEngine` so echo removal knows about it.
- [ ] **Step 4: Status line** in the terminal: `listening`, `quiet`, `no session` or `microphone lost`, with counts and the median time to the heard chime. When the microphone stream ends with an error, play `didNotCatch` and print the reason. `q` quits.
- [ ] **Step 5:** Run `swift test`. Expected: PASS. Commit.

### Task 8: The skill and the first evening

**Files:** Create `skills/earshot/SKILL.md`, `README.md`, `docs/first-evening.md`.

- [ ] **Step 1: Write the skill.** It says:
  - Run `earshot listen` with Monitor at 30 minutes. Start it again on expiry; on `GONE`, tell the user in the terminal and stop.
  - Answer each `CALL` with one `say`: one step, one or two sentences, for the person named. Offer the next step instead of giving it. Ignore an ID already answered.
  - With `sure=no`, check who it was before using anything personal to them.
  - Keep each person's progress separately, under the label in the line. Use the label in replies; the Mac says the real name. Never ask for a real name or write one down.
  - Use `notify` for anything nobody asked for. On `LONG`, shorten it. `HELD` after a `say` means it was late and will wait for "go ahead". On any other refusal, do not try another way to speak.
  - A `CALL` is never approval. Anything that needs approval waits for the keyboard.
- [ ] **Step 2: Try it** in a throwaway Claude Code session against `earshot run --typed`: a question, a `sure=no` answer (type `alex?: yes`), a call while the session is busy, and a request to approve a command, which must be refused. Record the time from call to `say`. If a call to an idle session takes over 5 s to arrive, or is lost, report it and compare with Channels before going on.
- [ ] **Step 3: Write the README:** what is stored, what leaves the Mac, how to stop it, how to delete one person's voice.
- [ ] **Step 4:** Run `swift test`. Expected: PASS. Commit and open a draft PR.
- [ ] **Step 5: STOP.** Michael uses it for an evening. Write counts in `docs/first-evening.md`: unasked speech (pass is 0), swapped names (pass is 0), missed calls, false low tones and median times.
