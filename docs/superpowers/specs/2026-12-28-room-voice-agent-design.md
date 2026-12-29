# ondeck's voice agent: knows who is talking, silent unless called

Date: 2026-12-28, revised 2026-12-29 with Michael's answers. Status: design, awaiting his
approval of this version. Nothing is built.

## Recommendation

Give ondeck's voice conductor its own ears and voice. Today Claude Code's `/voice call` does the
listening and speaking, and ondeck cannot change how that behaves: it does not say who spoke, and
it answers whatever it hears. A small Mac program in this repository, `earshot`, takes over that
part. For each finished sentence it works out which enrolled person spoke, and throws the words
away unless they start with "Claude". The conductor session, its skill and the lobby's rules stay
as they are, apart from the changes below. Before building the rest, a short test shows whether
voice matching holds up in the real room.

## Why

On 2026-12-28 Michael used Claude Code's voice call for an evening with a session
that coaches a game, while a second person played in the same room. What went
wrong, from that session:

| Problem | Answer here |
|---|---|
| No speaker labels, so it mixed the two people up | Each sentence is matched to an enrolled voice, or marked unknown |
| It answered nearly everything said in the room, and was asked to stop at least five times | Code, not a prompt, drops what is not addressed to it, and refuses speech nobody asked for |
| Its mute ended by itself after 9 minutes | "Claude, quiet" lasts until someone says "Claude, come back" |
| The voice could not see what the main session saw | The conductor reads and writes to the other sessions through the lobby, as it does now |
| It repeated itself when interrupted, and ran ahead of "one step at a time" | One reply per call, 300 characters at most, never replayed |
| It could not play a chime | A chime is the default for anything nobody asked for. Only urgent news is spoken |
| Game terms and names were misheard | A word list for each session |

## Goals

- The right name on what each enrolled person says to it.
- Silence unless called. This matters more than catching every call.
- The voice conductor ondeck already has, not a second agent. It still reaches every session.
- Only Michael can approve anything or steer the fleet.
- No audio leaves the Mac, and none is written to disk in normal use.
- **Voiceprints, enrolled people's names and recordings stay on this Mac.** Michael set this as
  the condition for enrolling a second family member (2026-12-28).

## Not in the first version

- Natural back-and-forth conversation. This is call and answer.
- Labelling people who are not enrolled, or a transcript of the room.
- Wider approval powers. What voice may approve today stays the limit.
- Phones, glasses, Windows, Linux, or listening when nobody started it.

## It has failed, even if it runs, when

- It speaks when nobody called it, except for urgent news as defined below.
- Someone else's words approve something, or reach a session Michael did not open to them.
- It gives one person's words the other's name. Saying "I'm not sure who that was"
  is always better.
- The room's conversation ends up in a file, a transcript or a cloud service.

## What the research found

Checked 2026-12-28. Prices are list prices. "Vendor-run" means the seller did the test.

| Option | Knows an enrolled voice, live? | Per hour | 4-hour evening | Notes |
|---|---|---|---|---|
| **Local: FluidAudio on the Mac** | Yes, from a stored voice embedding | $0 | $0 | Apache-2.0 code. Its docs say its low-latency live diarization is weak, which is why this design matches whole sentences instead |
| Speechmatics Enhanced | Yes, up to 50 identifiers in a session, from clips of 5 to 30 s | $0.80 | $3.20 | Best cloud fit. Identifiers must be made again when the model changes. Real-time audio "never stored" unless you opt in to training |
| ElevenLabs Scribe v3 Live | No. It can guess names from what is said | $0.22, plus $0.05 for key terms | $1.08 | Labels can be null and can merge later |
| AssemblyAI 3.7 Realtime | No. Letters A, B, C, new each session | $0.42 with labels | $1.68 | Turns under about 1 s are "PENDING", and the first one or two turns may be wrong. Billed for the time the socket is open |

- **ElevenLabs Agents is out.** This settles the open question in the brief. Its docs
  say "Speaker diarization isn't supported in ElevenAgents yet."
- **Vendor-run benchmark** (AssemblyAI, meetings with up to seven people and one distant
  microphone), error rate: AssemblyAI 6.30%, ElevenLabs 9.63%, Speechmatics 25.74%.
  Another AssemblyAI page gives different numbers (16.7% for itself). None of this measures
  our case: two known voices.
- **Not confirmed:** the licences of the speech and voice models FluidAudio downloads;
  how ElevenLabs keeps live audio; AssemblyAI's default training setting; Speechmatics'
  latency range.

Sources: [ElevenLabs diarization](https://elevenlabs.io/docs/eleven-api/guides/how-to/speech-to-text/realtime/diarization),
[ElevenLabs agents](https://elevenlabs.io/docs/eleven-agents/customization/asr-models),
[ElevenLabs prices](https://elevenlabs.io/pricing/api),
[Speechmatics speaker identification](https://docs.speechmatics.com/speech-to-text/realtime/speaker-identification),
[Speechmatics prices](https://www.speechmatics.com/pricing),
[AssemblyAI streaming speakers](https://www.assemblyai.com/docs/streaming/label-speakers-and-separate-channels),
[AssemblyAI prices](https://www.assemblyai.com/pricing),
[AssemblyAI benchmark](https://assemblyai.com/blog/streaming-speaker-diarization),
[FluidAudio](https://github.com/FluidInference/FluidAudio),
[Claude Code channels](https://code.claude.com/docs/en/channels.md).

## Approaches

1. **Local, sentence by sentence (recommended).** Cut the sound at pauses. For each piece,
   transcribe it and compare the voice with the enrolled ones. Live diarization has to split
   unknown voices as they talk. We only need to ask "is this finished sentence one of these
   two people?", which is an easier question. Free, private, and nothing to sign up for. The
   risk is accuracy with short sentences, two people at once, and game noise.
2. **Cloud: Speechmatics with enrolled speakers.** Less to build and strong word lists, for
   about $3.20 an evening. Everything said in the room is streamed out, and enrolling sends
   voices to the vendor. That breaks the condition above, so it is **not** an automatic
   fallback. Using it at all, even with only Michael enrolled, would be a new decision for him,
   because the other person's voice would still be streamed.
3. **One microphone per person.** Who is talking comes from the hardware, so there is no
   voice matching. The most reliable, but everyone wears or holds something, and the two
   microphones hear each other. This is the fallback if the room test fails on voices, and it can stay local.

The brief's starting idea (cloud diarization, then a gate) loses to all three. It gives
"speaker 0", which still has to be matched to a person.

**Where it lives: in ondeck** (Michael, 2026-12-29: "the way our voice agent works, the same one
we already built"). The Swift program goes in `earshot/`, beside the Go code, and `ondeck-head
voice` starts it and talks to it. The repository is public, so only code goes in it: voiceprints,
names and recordings live in a private folder outside it.

`/voice call` keeps working and stays the default until the room test and the first evening pass.
The two never listen at once: the conductor uses one or the other.

## Design

```
microphone -> echo removal -> cut at pauses -> words + who -> gate -> CALL line -> conductor <-> lobby <-> sessions
                                                              |                        |
                                                         not for us:            reply / notify
                                                         forgotten                     |
speaker  <------------------ voice or chime <------------- speech rules <--------------+
```

`earshot` does the listening and speaking. The conductor reaches it only through `ondeck-head
voice listen`, `reply` and `notify`, so its permissions do not grow.

### Who may do what

- **Michael is the owner.** Exactly one enrolled voice is. His calls can do what the conductor does
  for him today, under the same limits, read-backs and desk-only list.
- **The second person may talk to one session,** the one Michael opens with `ondeck-head voice room
  NAME`, such as the game coach. The conductor passes the question on and speaks the answer. That
  person cannot approve, start, stop, or hear about any other session. With no room open, they are
  told so.
- **The lobby enforces this, not the skill.** While `earshot` runs, every command that changes
  something names the call it came from. The lobby asks `earshot` who made that call. If it was not
  a sure match for the owner, only `say` to the open room session is allowed.
- **A yes to a proposal** must be a sure match for Michael, made after the proposal. "Yes" alone is too
  short to match, so the read-back ends by asking for "Claude, yes, go ahead".
- Typing to the conductor still counts as Michael, as it does now.
- **A voice match is not a password.** A recording of him could pass. It adds a check, and the
  desk-only list still holds.

### Who is speaking

- **Two people in the first version:** Michael and a second family member.
- **Enrolling:** `earshot enroll NAME --label LABEL` (with `--owner` for Michael) asks the person to read three passages of about ten
  seconds, in the room, on the microphone that will be used. It keeps only the voice
  embedding (256 numbers), in a file only Michael's account can read. The recording is
  never written down.
- **One audio path:** enrolling, the room test and normal use all go through the same
  microphone, echo removal and pause cutting. Otherwise the test would prove nothing about
  the real thing. Changing the microphone means enrolling again.
- **Matching:** a sentence belongs to someone when it is close enough to their voice *and*
  clearly closer to theirs than to anyone else's. Starting values: cosine distance at most
  0.45, and 0.10 closer than the runner-up. The room test sets the real ones.
- **Two people in one piece:** pieces of 3 seconds or more are also checked in 1.5 second
  windows. If the windows match different people, the piece is `mixed`.
- **Too short to be sure:** under about a second of speech, the nearest person is only a
  guess, `unsure`, and only if the distance is within 0.15 of the normal limit. Beyond that
  it is unknown.
- **Unknown or mixed voice says the name:** a low "didn't catch that" tone. The words are
  dropped. This covers visitors, the game, the television and the agent itself.

### The gate

**It answers to "Claude".** That is the natural name, and nothing else is needed unless the room
test says so. It is also a risky one: a single syllable, close to "cloud", and a word that gets said
*about* Claude all the time. So the rule is strict: it counts only as the **first word of a sentence**,
or after "hey" or "okay". "Ask Claude" and "I'll tell Claude" do not count, nor do "Claude Code",
"Claude's", and "Claude said", "says", "thinks" or "was". When a piece holds several sentences
because nobody paused, the call starts at the sentence with the name, and what came before it is
dropped. Each spelling the transcriber produces for the name goes on a list; "cloud" counts only with
a pause or comma after it. If it still wakes by mistake, "Hey Claude" becomes the only form.

| Heard | What happens |
|---|---|
| "Claude, where do I go next?" | Heard chime, then sent to the conductor |
| "Claude." and a pause | Heard chime. That person's next sentence within 8 s is sent. If the name was too short to match, the next sentence from any enrolled person is |
| A reply to a question it asked | Sent, if the person it asked speaks within 10 s of the question ending |
| "Claude, stop", from anyone | Speech stops. Waiting replies are dropped and open calls are closed, so nothing starts up seconds later |
| "Claude, quiet", from anyone | The same, then silent until told to come back. No timer |
| "Claude, come back" | Listens again. Needs an enrolled voice, or a likely one |
| "Claude, go ahead" | Plays the updates it is holding |
| Anything else | Forgotten. Not logged, not sent, not counted by content |

Anyone may stop it, enrolled or not, because that can only make it quieter. "Yes" is too
short for a sure match, so inside an answer window only, a short sentence is sent as `sure=no`, and the conductor has to check
before it relies on it.

There is no language model in the gate. Rules can be tested, cost nothing, and cannot decide
to be helpful.

### To the conductor and back

`ondeck-head voice listen` prints one line for each call. The conductor runs it with Claude Code's
Monitor tool, so each line wakes it, just as `ondeck-head voice watch` does today:

```
CALL c7 speaker="Player One" owner=yes sure=yes text="where do I go next?"
```

- **No Claude session gets the stored name,** only the label. If a stored name is heard in the
  words of a call, it is replaced by the label before the line is sent. When a reply contains a
  label, the Mac speaks the real name. A misheard name can slip past this, so likely misspellings
  can be listed for each person.
- Monitor stops after at most 30 minutes, so the skill starts it again. Calls made in the
  gap are kept for 60 seconds; one that expires gets the low tone. If no session has listened
  for 60 seconds, or none has yet, a call gets the low tone at once and is not kept.
- A call may be delivered twice if the listener dies at the wrong moment. It has the same ID,
  so the conductor ignores the second.
- Claude Code treats these lines as events, not as the user typing. That is what we want:
  the words alone approve nothing. The lobby checks the call behind them.
- **Channels, the other route,** carry a speaker name properly. They are a research preview,
  need a special start flag and may need an organisation setting, so they cannot join a
  session that is already running. Move to them if Monitor proves slow or unreliable.

Three commands go the other way:

| Command | Does |
|---|---|
| `ondeck-head voice reply CALL TEXT` | Speaks the reply. One per call, at most 300 characters. More than 120 seconds after the conductor got the call, it becomes a held update instead, with a chime |
| `ondeck-head voice reply --ask CALL TEXT` | The same, then opens the answer window for that caller. For the owner, up to 1,000 characters, so a read-back can be complete. Anything longer waits for the desk |
| `ondeck-head voice notify [--urgent] TEXT` | For anything nobody asked for |

**Updates nobody asked for:** chime and hold. It keeps the newest five for ten minutes and speaks
them only on "Claude, go ahead". A session that starts waiting for Michael is one of these.

**Urgent ones are spoken** (Michael, 2026-12-29). Urgent means he asked to be told the moment it
happens, or waiting ten minutes would lose or break something. A session merely waiting is not
urgent. An urgent update is a chime and then one sentence of at most 150 characters, in a gap in the
talk, at most one every five minutes; a second one inside that time is held. While quiet, nothing is
spoken and nothing chimes, urgent or not. What counts as urgent is the conductor's judgment; the
length, the spacing and the silence are enforced in code.

Replies play one at a time, in order. Before speaking, it waits up to 3 seconds for a gap in
the talk.

These limits are in the program, not in the skill, so a conductor that forgets the rules still
cannot talk over the room.

### Its own voice and the game

- **Its own voice and anything this Mac plays:** Apple's voice processing removes sound
  played by the device from the microphone. How well it does this for other programs' sound
  on this Mac has to be tested. As a second defence, a sentence that overlaps
  its own speech counts only if an enrolled voice is calling, or if it is "stop" or "quiet".
- **A game on a console or another computer:** echo removal cannot help. Voice matching is
  the defence, since game voices are not enrolled.
- **Which microphone:** the Mac's own, or a USB one between the two people. One person's
  AirPods favour that person's voice. Playing the replies through AirPods is fine.
- Echo removal can turn other sound down. It is set to the lowest level.

### How fast

The person needs to know at once that it heard them. The answer can take longer.

| Moment | Target |
|---|---|
| End of sentence to heard chime | 1.5 s, of which 0.6 s is the pause that ends a sentence |
| "Claude, stop" to silence | 1.5 s |
| Heard chime to the start of the answer | From the conductor itself: typically within 8 s. Passed on to another session: longer, since two sessions take a turn each. Measured, not promised |

A busy session may not see a call until its current step ends. The chime covers that wait.

### Privacy

- In normal use no audio is written to disk or sent anywhere. The models download once from
  Hugging Face; after that the program works offline.
- What passes the gate goes into the conductor, and into the room session if it is passed on, and so
  to Anthropic and into those transcripts, like typed text. That is true for both
  people: what the second family member asks it leaves the Mac as text. Their voice, voiceprint
  and stored name do not.
- Only the two enrolled people can call it. Anyone else's words are dropped even if they say the
  name, except "stop" and "quiet". One gap: a very short word
  from someone else, inside an answer window, could be taken for the person asked. It is
  marked `sure=no`.
- It runs in a visible terminal. Closing it turns the microphone off. Nothing starts at login.
- A log holds counts and timings only, never words.
- **Deleting one person:** `earshot forget NAME` removes that person's voiceprint, name, label
  and spellings, and nobody else's. It works at once, even while listening, and drops their open
  calls. `earshot voices` lists who is stored. Text already in a Claude session is not removed.
- The voice file sits outside the conductor's own folder, which that session may read without
  asking, and its settings also deny reading it.
- The voice file is left out of Time Machine backups, so no copy of it leaves with a backup disk
  and a deleted voice does not live on in one.
- The room test needs one recording. It happens only if Michael says yes and both people agree, stays on
  this Mac and out of its backups, and is deleted when the numbers are written down.

### What it costs

About **$0 an evening** for listening and speaking, using the Mac's built-in voice. Claude
usage comes from the existing plan and should fall, since only calls reach the session. That
has not been measured. An ElevenLabs voice instead would be about $0.60 for a hundred replies
of 150 characters, and would send the reply text to them.

## The room test decides

Each person reads 60 short lines that call the agent, in one continuous take, with the game
playing at its usual volume. Then come five minutes of ordinary talk, with ten
sentences in it that mention Claude without calling it. The first 10 lines from
each person set the matching values, and the other 100 are scored. The recording goes through
the real pause cutting and the real gate.

| Measure | To pass |
|---|---|
| Right person | At least 95 of 100 |
| Wrong enrolled person | At most 1 of 100 |
| Called and noticed | At least 95 of 100 |
| Woke during ordinary talk | 0 |
| Heard chime, median | 1.5 s or less after the line ends |

- **Wrong person fails:** propose one microphone per person, still local.
- **It wakes during ordinary talk:** record a short second take with "Hey Claude" as the only form.
- **Words fail but voices pass:** try another local transcriber.
- **Nothing local passes:** stop. A cloud service is a new decision for Michael, not the next
  step. The second family member's voiceprint, name and recordings must not go to one.
- **A model's licence does not allow personal use:** swap that model before going on.

One hundred lines is a small sample, so the first real evening counts as a second test. The
pass mark there is no speech that nobody asked for, and no swapped names.

## Smallest first version

One Mac, one microphone, two enrolled people, the existing conductor, one room session, the built-in
voice, two chimes, and the rules above. It fixes who is talking and staying silent.

It is built on this Mac with `swift build`. Homebrew packaging comes later, as do a better voice, a
phone as a microphone, and retiring `/voice call`.

## Decisions

**Decided by Michael:**

- A second family member may be enrolled, with their name, as long as it all stays on this Mac
  (2026-12-28).
- Run the room test (2026-12-29). Both people still have to agree to the recording when it is made.
- It is ondeck's existing voice agent, in this repository, not a separate program or repository
  (2026-12-29).
- It answers to "Claude" (2026-12-29), unless the room test shows it cannot.
- Urgent updates are spoken; the rest chime and wait (2026-12-29). The meaning of "urgent" above is
  a proposal.

**Follows from the first decision:** listening happens on the Mac, with no cloud service. If nothing
local passes the room test, work stops and he decides again.

**Still open:** approval of this version of the design. The new parts are "Who may do what" and what
counts as urgent.
