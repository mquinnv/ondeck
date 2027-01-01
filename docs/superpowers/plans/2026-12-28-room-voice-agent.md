# Room Voice Agent (earshot) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Not approved yet.** Michael has agreed to the room test (Tasks 1 to 4), but not yet to the revised spec. Do not start until he has. Task 4 stops for him again, and Tasks 5 to 9 wait for its result.

**Goal:** ondeck's voice conductor tells enrolled people apart, hears only what is said to "Claude", and lets only its owner steer the fleet.

**Architecture:** A Swift package. `EarshotCore` holds all the rules as pure code with no audio and an injected clock. `EarshotAudio` wraps FluidAudio and AVFAudio behind protocols. The `earshot` executable is both the foreground listener (`run`) and the client a session uses (`listen`, `say`, `notify`), joined by a Unix socket. `ondeck-head voice` wraps the client commands for the conductor, and the lobby asks `earshot who` before it changes anything.

**Tech Stack:** Swift 6, macOS 15 or later, FluidAudio 0.17.7 or later, swift-argument-parser, Swift Testing, AVFAudio; Go for the ondeck side.

**Spec:** `docs/superpowers/specs/2026-12-28-room-voice-agent-design.md`.

## Global Constraints

- The Swift package lives in `earshot/` in this repository; every Swift path below is relative to it. The Go side is in `cmd/ondeck-head/`. This repository is public: no names, voiceprints or recordings in it.
- `/voice call` and all its current behaviour keep working when `earshot` is not running. Existing Go tests stay green.
- No audio is written to disk, except by `earshot bench record`, and only after a typed `yes`.
- No words, names or audio in any log. Counts and timings only.
- No network use except FluidAudio's first model download.
- Voiceprints, names and recordings never leave this Mac. No cloud speech or voice service, and no fallback to one.
- A stored name never appears in a `CALL` line, a log, or command output, except `earshot voices` and `enroll` in the user's own terminal. The session sees labels only.
- State directory: `~/.local/state/ondeck/earshot/` (under `$XDG_STATE_HOME` if set), mode 0700, never inside the conductor's folder. Every file and the socket are mode 0600. The directory is excluded from backups.
- Audio inside the program is 16 kHz mono Float32.
- Timings: sentence-ending pause 0.6 s; longest piece 15 s; name-only window 8 s; answer window 10 s; reply spoken up to 120 s after delivery; undelivered calls kept 60 s.
- Limits: one reply per call; 300 characters, or 1,000 for `--ask` to the owner; 5 held updates for 10 minutes; urgent updates 150 characters, one every 5 minutes.
- Starting match values: distance at most 0.45, margin 0.10, at least 1.0 s of speech, `unsure` allowed 0.15 further. Task 4 replaces them.
- Enrolment, the room test and `run` use the same `Microphone` and `Segmenter`. No second audio path.
- Tests use synthetic embeddings and text. Never commit a real voice, recording or household name; use `alex` and `sam`. In typed mode, `alex?` means unsure.
- Look up FluidAudio's current API before using it. Its own docs disagree on `loadModels` and `configure`.

## Review Focus

- The transcriber writes the name differently ("Claud", "Claude's", "cloud"): listed aliases match in any case, and a possessive does not count as a call (Task 2).
- Text holding a quote, newline or `CALL c9`: it stays one line and cannot forge a second call (Task 6).
- The conductor dies and another connects: no call is lost, and a repeat has the same ID (Task 6).
- The microphone is unplugged or AirPods connect mid-evening: listening resumes on the enrolled microphone, or the low tone plays and the terminal says why. It never looks alive while deaf (Tasks 3 and 7).
- "Claude, quiet" while a reply is being spoken: speech stops, and a later `say` for that call is refused (Task 5).

---

### Task 1: Voice matching and storage

**Files:** Create `Package.swift`, `Sources/EarshotCore/{Speaker,VoiceStore}.swift`, `Tests/EarshotCoreTests/{SpeakerTests,VoiceStoreTests}.swift`.

**Interfaces — Produces:**
- `struct Voice: Codable, Equatable { let name, label: String; let spellings: [String]; let embeddings: [[Float]]; let model, microphone: String; let owner: Bool }`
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
- [ ] **Step 2: Failing store tests:** save, load, forget; modes 0700 and 0600; saving the same name replaces it; a second owner is refused; a label already used by someone else, or equal to any stored name, is refused; `forget("alex")` leaves no trace of alex's name, label, spellings or numbers in the file and leaves sam unchanged; the directory's `isExcludedFromBackup` is true; a corrupt file throws and is left as it was; `load` leaves out voices made with another model or microphone.
- [ ] **Step 3:** Run `swift test`. Expected: FAIL. Implement; a person's distance is the smallest over their embeddings. Run again. Expected: PASS. Commit.

### Task 2: The gate

**Files:** Create `Sources/EarshotCore/{Gate,WakeName}.swift`, `Tests/EarshotCoreTests/{GateTests,WakeNameTests}.swift`.

**Interfaces — Consumes:** `Speaker`. **Produces:**
- `struct WakeName { init(name: String, aliases: [String], heyOnly: Bool = false); func parse(_ text: String) -> Address }` with `enum Address: Equatable { case none, nameOnly, called(String) }`. The string is the text without the name.
- `struct Utterance { let text: String; let speaker: Speaker; let start, end: Double; let overlapsAgent: Bool }`
- `enum GateAction: Equatable { case ignore, didNotCatch, opened, call(speaker: String, sure: Bool, text: String), stopSpeaking, quiet, comeBack, goAhead }`
- `struct Gate { init(name: WakeName); mutating func hear(_ u: Utterance) -> GateAction; mutating func openAnswer(for speaker: String, at: Double) }`

- [ ] **Step 1: Failing name tests:**
  - `"Claude, where next?"`, `"hey Claude where next"`, `"okay Claude, where next"` and `"Claude is api two done?"` are called. `"Claude."` is `nameOnly`.
  - `"where next, Claude?"`, `"ask Claude about it"`, `"I told him Claude said so"`, `"Claude's wrong again"`, `"Claude Code is slow"`, `"Claude said no"`, `"Claude was wrong"` and `"where next"` are `none`.
  - `"I'm going north. Claude, where next?"` is `called("where next?")`.
  - The alias `"Claud"` matches; matching ignores case. `"Cloud, where next?"` is called; `"Cloud saves are on"` is `none`.
  - With `heyOnly` set, `"Claude, where next?"` is `none` and `"Hey Claude, where next?"` is called.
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
  - `stop`, `quiet`, `come back` and `go ahead` count only when they are all that follows the name. `"Claude, stop me if I'm wrong"` is a call.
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
- `struct Config: Codable { var name: String; var heyOnly: Bool; var aliases, words: [String]; var voice: String?; var match: MatchConfig }`, file `config.json`.
- `func identify(_: Piece, embedder: Embedder, voices: [Voice], config: MatchConfig) async throws -> Speaker`, with 1.5 s windows from 3 s up.

- [ ] **Step 1: Failing segmenter tests** with synthetic speech marks: 0.6 s of quiet ends a piece, 0.4 s does not, 15 s of speech is cut, and the next piece starts where the cut was. **Config tests:** `name` defaults to `Claude` and `heyOnly` to false; the other fields have defaults; a file that does not parse is an error naming it.
- [ ] **Step 2:** Run `swift test`. Expected: FAIL. Implement both. Run again. Expected: PASS.
- [ ] **Step 3: Implement the microphone:** `setVoiceProcessingEnabled(true)`, ducking at `.min`, resampled to 16 kHz mono. On `AVAudioEngineConfigurationChange`, rebuild and resume. If that fails, or the microphone's name has changed, end the stream with an error that says so.
- [ ] **Step 4: Implement the FluidAudio engines:** streaming voice activity detection; WeSpeaker embeddings (256 numbers); batch transcription with vocabulary boosting from `words` plus the agent's name.
- [ ] **Step 5: Implement** `earshot enroll NAME --label LABEL [--owner] [--spelling TEXT ...]` (three 10 s passages printed on screen, one embedding each, audio held in memory only) `earshot voices` (names and labels), and `earshot forget NAME`. The label defaults to the first free one of `Player One`, `Player Two`. Refuse a passage with under 5 s of speech, or one further than `maxDistance` from the other two, and ask for it again.
- [ ] **Step 6: Write `docs/licences.md`** with the licence and source page for FluidAudio and each model used. If one forbids personal use or cannot be found, stop and report.
- [ ] **Step 7:** Run `swift test`. Expected: PASS. Commit.

### Task 4: The room test (stops for Michael)

**Files:** Create `Sources/EarshotCore/BenchScore.swift`, `Sources/earshot/BenchCommand.swift`, `Tests/EarshotCoreTests/BenchScoreTests.swift`, `docs/room-test.md`.

**Interfaces — Consumes:** Tasks 1 to 3. **Produces:** `struct BenchScore { let lines, right, wrongPerson, noticed, falseWakes: Int; let medianToGate: Double }`, `func passes(_: BenchScore) -> Bool`, and the final `MatchConfig` defaults.

- [ ] **Step 1: Failing tests:** `passes` is true at 100 lines, right 95, wrongPerson 1, noticed 95, falseWakes 0 and medianToGate 1.5. It is false when any one is worse, and when `lines` is under 100.
- [ ] **Step 2: Implement the commands.**
  - `bench record DIR` says what it will record, waits for a typed `yes`, excludes DIR from backups, then shows 60 lines for each person. It saves one continuous take per person from the `Microphone`, one of ordinary talk (it shows ten sentences to read out that mention Claude without calling it), and the time each line was shown.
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
- `struct Outbox { mutating func delivered(call: String, speaker: String, owner: Bool, at: Double); mutating func say(call: String, text: String, ask: Bool, at: Double) -> OutboxResult; mutating func notify(_ text: String, urgent: Bool, at: Double) -> OutboxResult; mutating func goAhead(at: Double) -> [String]; mutating func stop(); mutating func close(speaker: String); var isQuiet: Bool { get set } }`

- [ ] **Step 1: Failing tests:**
  - `say` with an unknown call is `NO_CALL`. A second `say` for one call is `ANSWERED`. 301 characters is `LONG` and does not use up the call. With `ask`, the owner gets 1,000 and anyone else 300.
  - 121 s after delivery, `say` is `HELD` and `goAhead` returns the text.
  - `stop()` closes every open call, so a later `say` is `NO_CALL`. Held updates stay. Setting `isQuiet` does the same, and `say` while quiet is `QUIET`.
  - `close(speaker:)` closes that person's open calls and nobody else's.
  - `notify` is `HELD`; the sixth drops the oldest; one is gone after 10 minutes; the same text twice is held once; while quiet it is `QUIET` and nothing is held, urgent or not.
  - Urgent `notify` is `OK` (speak now) at 150 characters and `LONG` at 151. A second one 299 s later is `HELD`; at 300 s it is `OK`.
  - `goAhead` returns held texts oldest first, then nothing.
- [ ] **Step 2:** Run `swift test --filter Outbox`. Expected: FAIL. Implement. Run again. Expected: PASS. Commit.

### Task 6: The socket and the conductor's commands

**Files:** Create `Sources/EarshotCore/{CallLine,CallQueue}.swift`, `Sources/earshot/{Server,ListenCommand,SayCommand,NotifyCommand}.swift`, `Tests/EarshotCoreTests/{CallLineTests,CallQueueTests}.swift`, `Tests/earshotTests/SocketTests.swift`.

**Interfaces — Consumes:** `Outbox`, `Voice`. **Produces:**
- `struct NameMask { init(voices: [Voice]); func outgoing(_ text: String) -> String; func spoken(_ text: String) -> String }`, in `Sources/EarshotCore/NameMask.swift`. `outgoing` turns names and spellings into labels; `spoken` turns labels into names. `Call.speaker` is always a label.
- `struct Call { let id, speaker, text: String; let owner, sure: Bool; let at: Date }` and `func callLine(_: Call) -> String`, which gives `CALL c7 speaker="Player One" owner=yes sure=yes text="where next?"`. Speaker and text are JSON strings.
- `struct CallQueue { mutating func add(_: Call, at: Double) -> Bool; func pending() -> [Call]; mutating func acknowledge(_ id: String); mutating func expire(at: Double) -> [Call]; mutating func listener(connected: Bool, at: Double) }`. `add` is false when no listener has been connected in the last 60 s, or ever.
- Commands: `earshot listen`, `earshot say [--ask] CALL TEXT`, `earshot notify [--urgent] TEXT`, and `earshot who CALL`, which prints `{"owner":true,"sure":true,"at":"<RFC 3339 with milliseconds>"}` for a delivered call from the last 10 minutes and exits 1 for any other. `owner` says whether the matched or likely speaker is the owner; `sure` is separate. `earshot who --last` prints only the time of the last delivered call, or nothing. `say` and `notify` print the `OutboxResult`; any result but `OK` or `HELD` exits 1.

- [ ] **Step 1: Failing tests** (masking, in `NameMaskTests.swift`): `"is Alex ahead of sam's team?"` goes out as `"is Player One ahead of Player Two's team?"`; `"same"` is untouched; a listed spelling is masked; `"Well done, Player One"` is spoken as `"Well done, alex"`. **Lines and queue:** a quote, newline, control character or `CALL c9` inside the text leaves exactly one line that parses back to the same text; a call stays pending until acknowledged; `expire` returns calls 60 s old; `add` is refused before the first listener and 61 s after the last one left.
- [ ] **Step 2: Failing socket tests** in a temporary directory: a call reaches a connected listener; one made 5 s after it left reaches the next; one sent but not acknowledged is sent again with the same ID; a second listener replaces the first, which prints `REPLACED` and exits 0; the socket is mode 0600; `who` answers for a delivered call and exits 1 for an unknown one; with no program running, each command prints `earshot: not running` and exits 2.
- [ ] **Step 3:** Run `swift test`. Expected: FAIL. Implement. `listen` acknowledges a call only after flushing its line, and prints `GONE` before exiting when the program stops, so silence is never mistaken for "nobody called". The acknowledgement is what calls `Outbox.delivered`.
- [ ] **Step 4:** Run `swift test`. Expected: PASS. Commit.

### Task 7: Live listening and speaking

**Files:** Create `Sources/EarshotAudio/Player.swift`, `Sources/earshot/{RunCommand,Room}.swift`, `Tests/earshotTests/RoomTests.swift`. Modify `Sources/earshot/Main.swift`.

**Interfaces — Consumes:** everything above. **Produces:**
- `actor Room { init(gate:outbox:queue:voices:config:transcriber:embedder:player:clock:); func heard(_: Piece) async }`
- `protocol Player: Sendable { func speak(_ text: String) async; func stop() async; func play(_ tone: Tone) async }` with `enum Tone { case heard, didNotCatch, update }`
- `earshot run [--session-words FILE] [--typed]`. The file adds one word or phrase a line to `words`. `--typed` uses no microphone, reads `alex: Claude, where next?` lines from standard input, and uses its own socket in a directory named by `EARSHOT_DIR`. The normal socket never accepts heard text.

- [ ] **Step 1: Failing room tests** with fake engines and player:
  - A known call plays `heard` and queues one call. An unknown voice saying the name plays `didNotCatch` and queues nothing.
  - No name plays nothing and queues nothing, and its text appears in no log line.
  - An urgent update waits for a gap, then plays `update` and speaks once.
  - A refused or expired call plays `didNotCatch`.
  - Two replies play one after the other. Speech waits for a gap in the talk, but no more than 3 s.
  - "Claude, stop" during the first of two replies silences both, and neither is replayed.
  - `overlapsAgent` is true when the piece's start to end overlaps playback, even if playback ended before the text was ready.
  - `say --ask` opens the answer window when playback ends, not when it starts.  - A call from alex that mentions sam queues a line with neither name. A reply holding a label is spoken with the name.
  - After `forget("alex")` in another process, alex's next sentence is `unknown` without a restart, alex's open calls are closed, and sam still works.
  - An engine error is counted, and never crashes or speaks.
- [ ] **Step 2:** Run `swift test`. Expected: FAIL. Implement the room and `--typed`. Run again. Expected: PASS.
- [ ] **Step 3: Implement the player** with `AVSpeechSynthesizer`, played through the microphone's `AVAudioEngine` so echo removal knows about it.
- [ ] **Step 4: Status line** in the terminal: `listening`, `quiet`, `no session` or `microphone lost`, with counts and the median time to the heard chime. When the microphone stream ends with an error, play `didNotCatch` and print the reason. `q` quits.
- [ ] **Step 5:** Run `swift test`. Expected: PASS. Commit.

### Task 8: The lobby checks who called

**Files:** Create `cmd/ondeck-head/voiceears.go`, `voiceroom.go`, and their `_test.go` files. Modify `voicecmd.go`, `voiceroutes.go`, `voicepropose.go`, `voicememoryroutes.go`, `voicescreen.go`, `voicestart.go`, `voicehome.go`, `remoteroutes.go`, `README.md`.

**Interfaces — Consumes:** `earshot listen|say|notify|who`. **Produces:**
- `type voiceCaller struct { Owner, Sure bool; At time.Time }` and `type voiceEars interface { Running() bool; Who(ctx context.Context, call string) (voiceCaller, bool); LastCall() time.Time }`. The live one runs `earshot`; `LastCall` needs `earshot who --last`, which prints only a time.
- `func (h *remoteHub) voiceMay(ctx context.Context, call, verb, session string) string`, returning `""` or a refusal: `no_call`, `not_owner`, `no_room`. Every changing voice route calls it first.
- `ondeck-head voice listen`, `voice reply [--ask] CALL TEXT` and `voice notify [--urgent] TEXT`, which run the matching `earshot` command and keep its output and exit code.
- `ondeck-head voice room NAME` and `voice room --close`: the one session others may talk to, held in the lobby's memory. A lobby restart closes it.
- A `--call ID` flag, first after the verb, on `answer`, `say`, `skip`, `defer`, `screen`, `release`, `propose`, `run`, `cancel`, `brief`, `remember`, `done`, `drop`, `forget` and `room`.

- [ ] **Step 1: Failing tests** with a fake `voiceEars`:
  - Not running: every route behaves as today, and `--call` is ignored.
  - Running, a sure owner call: allowed. Owner but unsure: `not_owner`. An unknown call: `no_call`.
  - Running, another person's sure call: `say` to the room session is allowed. `say` elsewhere, and every other verb, is `not_owner`. With no room open, `say` is `no_room`.
  - Running, no `--call`: allowed only if `conductorSpokeAfter(LastCall())` is true, meaning Michael typed since the last call. Otherwise `no_call`.
  - `run` with a sure owner call made after the proposal passes the yes check; one made before it is `no_yes`. The same for memory changes. Without `--call`, the transcript check applies as today.
  - `earshot` failing or timing out after 2 s while running is a refusal, never a pass.
  - A room session that ends closes the room.
  - `voiceSettings` denies `Read` of the earshot state directory and `Bash(earshot:*)`, and `checkVoiceProject` requires both.
- [ ] **Step 2:** Run `go test ./cmd/ondeck-head -run Voice`. Expected: FAIL. Implement. Run `go test ./...`. Expected: PASS.
- [ ] **Step 3:** Add to the README's voice section: what is stored and where, what leaves the Mac, who may do what, how to stop it, how to delete one person's voice. Extend `scripts/voice-e2e.sh` with a typed `earshot` run. Commit.

### Task 9: The skill and the first evening

**Files:** Modify `cmd/ondeck-head/skills/ondeck-voice/SKILL.md`. Create `docs/first-evening.md`.

- [ ] **Step 1: Extend the skill.** Everything about `/voice call` stays. A new section, for when `voice listen` works, says:
  - Run `voice listen` with Monitor beside `voice watch`. Start it again on expiry; on `GONE`, tell Michael in the terminal. Never run it during a `/voice call`.
  - Only `voice reply` and `voice notify` are heard. Text written in the session is not.
  - Answer each `CALL` with one `reply`, in one or two sentences. Ignore an ID already answered. Pass `--call ID` on every command that changes something.
  - `NEW` and `DESK` lines go through `notify`. `--urgent` is only for something Michael asked to be told at once, or that ten minutes' wait would lose or break. A waiting session is not urgent.
  - End a read-back with "say: Claude, yes, go ahead", using `reply --ask`.
  - `owner=no`: pass the question to the room session with `say`, tell them you asked, and `reply` or `notify` when the answer comes. Never mention other sessions, and never read them a proposal.
  - `sure=no`: check who it was before doing anything.
  - Use the label from the line; the Mac says the real name. Never ask for a real name or write one down.
  - On `LONG`, shorten it. `HELD` after a `reply` means it was late and will wait for "go ahead". On any other refusal, do not look for another way to speak.
- [ ] **Step 2: Try it** in a test conductor on a separate tmux server, against `earshot run --typed`: a question; a proposal and "yes, go ahead" from the owner; the same yes from the other person, which must be refused; a question passed to the room session; an unsure answer (type `alex?: yes`); a call while it is busy. Record the time from call to `reply`, direct and passed on. If a call to an idle conductor takes over 5 s to arrive, or is lost, report it and compare with Channels before going on.
- [ ] **Step 3:** Run `swift test` and `go test ./...`. Expected: PASS. Commit and open a draft PR.
- [ ] **Step 4: STOP.** Michael uses it for an evening. Write counts in `docs/first-evening.md`: unasked speech that was not urgent (pass is 0), swapped names (pass is 0), missed calls, false low tones and median times.
