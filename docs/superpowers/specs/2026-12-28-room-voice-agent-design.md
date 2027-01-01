# ondeck's voice agent: knows who is talking, silent unless called

Date: 2026-12-28, revised 2026-12-29 with Michael's answers. Status: the room test tool is built
and waits for him to run it; the rest of the room part waits for its result. He approved the
[phone part](#the-phone) on 2026-12-29, and it does not wait for the room test.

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
- No audio from the room leaves the Mac, and none is written to disk in normal use. Sound from the
  phone goes to the Mac and nowhere else.
- **Voiceprints, enrolled people's names and recordings stay on this Mac.** Michael set this as
  the condition for enrolling a second family member (2026-12-28).

## Not in the first version

- Natural back-and-forth conversation. This is call and answer.
- Labelling people who are not enrolled, or a transcript of the room.
- Wider approval powers. What voice may approve today stays the limit.
- Hands-free listening on the phone, glasses, Windows, Linux, or listening when nobody started it.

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

- In normal use no audio from the room is written to disk or sent anywhere. The models download once from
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

## The phone

Michael wants to use the conductor from his iPhone (2026-12-29). The phone remote at `/remote`
gets a **conductor screen**. He types or holds a button to talk, and the phone reads the answer
aloud. It is the same conductor session, reached the way the phone remote already reaches every
session. The room listener has no part in it, so it does not wait for the room test.

```
iPhone page  -- text ------------------------------> lobby -> conductor's prompt
             -- held sound -> lobby -> earshot (words) -> back to the page, then sent as text
iPhone voice <------------- the conductor's reply, as text ---------------------------------
```

### Two steps

1. **Conductor screen:** the conversation, a message box, and replies read aloud. Speaking to it
   works through the iPhone keyboard's own dictation. If no conductor is running, a button starts one.
2. **Hold to talk:** hold the button, speak, let go. The Mac turns the sound into words. They show on
   the page for about two seconds with Undo, then go to the conductor. Sliding off the button before letting go discards it.
   Words that could be a yes, or that answer a request to go ahead, wait in the box for a tap on Send instead.

Hands-free is left out. So are notifications, and anything while the page is closed or the phone is locked.

### Who may do what

| Who | From the phone |
|---|---|
| Someone the phone remote lets in: the token, or a listed sign-in | Counts as Michael typing to the conductor, as it does today |
| Anyone else, on the tailnet or not | Nothing |
| The second person | Nothing. They get no token and no sign-in. Their one room session is reached by voice in the room |

- **What changes:** in the room, a matched voice shows who is asking. On the phone there is **no voice
  matching**. The token on the phone shows it, plus a finger on the button. So whoever holds the
  unlocked phone is treated as Michael. That is already true: the phone remote can type into every
  session. The conductor screen adds no power the token does not have.
- **Someone near the phone** can be heard while the button is held. The words are shown before they
  are sent, for that reason.
- **Approvals do not change.** The conductor proposes, reads back the exact action, and waits. The
  lobby runs it only after a message typed or spoken after the proposal. The desk-only list holds.
- **A yes cannot come too early.** While the conductor is working, the page sends nothing. The lobby
  refuses a message if the conductor has moved on, or has a newer reply than the page was showing, and the
  words go back in the box. There is no yes button: he says or types it. In the conductor's ordinary view,
  nothing waits to be typed later: a message during a permission prompt, a note with a choice and "Try again"
  are refused.
- **A spoken yes waits for a tap.** The transcriber wrote "Yeah." for "No." in 2 of 216 test presses, and more
  often in long ones. The lobby takes anything he says after a proposal for his answer, and the conductor judges
  the meaning, so spoken words go out by the Undo timer only when all of these are true:
  - he let go himself. When the 60 seconds ran out he may have lifted his finger long before without the page
    being told, so the words wait, with a line that says so;
  - they are over four words, or a question, or start with a refusal ("no", "stop", "don't", "cancel", "wait");
  - they hold no word that agrees or chooses, from a wide list: "yes", "okay", "go", "please", "send", "merge",
    any number, "first", "last", "both", "all" and their like;
  - no text of the conductor's since his last message asks to go ahead ("Shall I?", "Want me to?", "Is that right?", "yes?"),
    says how to agree ("Say go", "Reply 'yes' to merge", "y/n"), says it is waiting for his answer or go
    (any "waiting for your ...", except of another session, as in "Alpha is waiting for your answer"), or asks any question but a plain open one ("Which session?", "What should I tell it?";
    not "What next: merge it?" or "Why not merge it?"). While one is asked, everything waits, refusals too, since
    "No." and "Go." sound alike.

  Everything else goes in the box with "Check the words, then tap Send". When the page can't tell, it waits.
- **A standing permission works the same from the phone** (`2026-12-29-voice-standing-permission-design.md`).
  Granting one takes a read-back and his yes, which waits for a tap on Send when he speaks it. What it covers
  then runs with no new yes. "Stop" withdraws it. Spoken, it may need a tap on Send too, by the rule above, and
  nothing is sent while the conductor works.
- **The conductor knows it came from the phone.** The lobby puts `[phone]` before the text. The skill
  then treats it like speech, which may be misheard. It also means that nothing sent from this
  screen can start a slash, `!` or `#` command.
- **When the room part is built,** a phone message is its own source, typed by the lobby and counted as
  the owner's. It never opens a window for a voice in the room, and a voice in the room never
  answers a read-back made to the phone.

### Privacy

What changes from the rules above:

| Rule for the room | On the phone |
|---|---|
| No audio leaves the Mac | Sound travels from the iPhone to the Mac, encrypted by Tailscale and HTTPS. It goes nowhere else |
| The microphone is on while `earshot` runs | Only while the button is held. The page turns it off at release, and shows when it is on. Longest hold: 60 seconds; what was said in one that long waits for a tap on Send |
| Only enrolled voices get through | Whatever is said while the button is held is turned into words, whoever says it |

- **No sound is stored,** on the phone or the Mac, not even for a moment on disk. It is held in memory, turned into
  words by the same local model as the room, and dropped.
- **No cloud speech service.** If the Mac cannot do it (`earshot` missing, models not downloaded, not
  over HTTPS), the button says why, and the keyboard still works. There is no fallback to a service.
- **Not through Cloudflare.** The phone remote can also be opened through Cloudflare Access, which
  decrypts what passes. Hold to talk is refused there. Typed text is not, as today.
- **The words** go to the conductor, and so to Anthropic and into its transcript, like typed text.
  A stored name or listed spelling heard in them becomes the label first. Text from the
  keyboard is not changed.
- **Keyboard dictation is Apple's, not ours.** Depending on the iPhone's settings and language, Apple may
  process it on its servers. ondeck cannot see or control that. It is the stopgap until hold to talk works.
- **Replies are read aloud by a voice on the phone.** The page uses only voices the browser says are local, and stays
  silent without one. Others near the phone can hear it, so reading aloud is off until he turns it on, stops
  when he presses talk, and stops when the page is hidden.
- **Logs** hold counts and timings, never words.
- The page shows the conductor's conversation, which the phone remote already does.

### What is read aloud

Only the answer to a message sent from this screen: what the conductor writes from then until it is back at its
prompt. Anything it says unprompted, such as a session that starts waiting, is shown and not
spoken. Each reply has a button to hear it. Commands in a read-back are spoken as written, and the
screen always shows the exact text. If the conductor itself stops on a prompt of
Claude Code's, the screen says so and links to the session's own view.

### Setting it up

An iPhone gives a page the microphone only over HTTPS. `tailscale serve` provides that, with the
listener on loopback, as the README describes. Step 1 works without it.

### Checks on a real iPhone

These need Michael, his phone and his voice. Until they are done, the phone part is built but not proven:

1. The first reply is read aloud after he turns speech on, and again after the phone was locked and unlocked.
2. Hold to talk asks for the microphone once, and iOS's microphone mark goes out when he lets go.
3. Speech comes from the loudspeaker at normal volume after he has talked.
4. A read-back is complete, and his yes runs it, once.
5. All of it again with the page opened from the home screen.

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

It is built on this Mac with `swift build`. Homebrew packaging comes later, as do a better voice,
hands-free on the phone, and retiring `/voice call`.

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
- The phone (2026-12-29): hold to talk in the existing phone remote over Tailscale HTTPS, words made on
  the Mac with no cloud speech service, replies spoken on the phone, hands-free later. The conductor
  screen comes first. It is built without waiting for the room test, and approvals keep their
  read-back and his yes.

**Follows from the first decision:** listening happens on the Mac, with no cloud service. If nothing
local passes the room test, work stops and he decides again.

**Still open:** approval of the room part's "Who may do what" and of what counts as urgent. In the
phone part, the details he did not name are proposals: the `[phone]` mark, reading aloud only what he asked
for, two seconds to undo, a tap on Send for whatever spoken could be a yes, and no hold to talk through Cloudflare.
