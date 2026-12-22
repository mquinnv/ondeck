# Voice conductor: run the whole fleet from one voice call

Date: 2026-12-21. Status: design, awaiting approval. Questions answered 2026-12-22.

## Intent

Michael wants to operate ondeck by voice, at the desk or away from it (he has
already taken a Claude Code voice call from his laptop in the car). Today a
voice call (`/voice call` in Claude Code) is tied to the one session it runs
in: to hear about any other session he has to ask that session, by voice, to
go and look, and it improvises with tmux and the switchboard.

The voice conductor is a dedicated Claude Code session whose whole job is the
fleet. On a call it watches ondeck's waiting queue, decides which session he
should hear about next, tells him what that session needs in a sentence or two,
takes his spoken answer, and relays it to that session — then moves on. It is
the lobby's conductor, with a voice and judgment instead of a terminal.

## Goals

- One call covers every session ondeck knows about, not just its own.
- The conductor leads: it brings up the next session that needs him, in the
  lobby's own order, without being asked. When nothing is waiting it says so
  and how many sessions are working, rather than "nothing else from me".
- Every relayed answer reaches the session it was meant for, or nothing is sent.
- Works the same at the desk and away from it, as long as the laptop is on the
  call.
- Spoken output survives speech: short, numbers and names said the way speech
  recognition hears them back.

## Non-goals

- Building our own voice channel (browser speech in the phone remote, a phone
  line). Considered and set aside (see Approaches).
- Starting the call for him. Claude Code has no documented flag, hook, setting
  or skill hook that starts `/voice call`; he starts it himself in the
  conductor session.
- Steering the voice assistant itself. Its prompt is not ours; we steer only
  what the conductor session writes, which the voice side reads out.
- Replacing the terminal lobby, the phone remote or the glasses. This is a
  fourth client of the same queue.

## Anti-goals (failure even if it "works")

- A voice-relayed "yes" approves something privileged: a migration, deploy,
  merge, prod write, or anything granting standing permission.
- An answer lands in the wrong session, or in the right session after it moved
  on to a different question.
- The conductor session stalls on a permission prompt of its own while he is
  driving.
- It goes quiet while sessions are still waiting.

## Constraints

- Call mechanics (from the Claude Code docs and the installed 2.1.353 binary;
  the internals are undocumented and may change): call speech reaches the
  session marked `[TALK FROM A VOICE CALL - NOT USER INPUT]`, may be misheard,
  and the call transcript (`VoiceCallRecord`) is background, never approval.
  The voice assistant is a separate agent that reads out the session's replies.
  Permission prompts are answered on screen.
- The phone remote's API (`/api/remote/*`, `webremote.go`) already does every
  write the conductor needs, with the safety checks we want: `queue`, `session`,
  `conversation`, `send` (text into a provably empty prompt, control
  characters refused, `episode` must still match), `key` (a dialog digit; the
  lobby re-reads the dialog and refuses if row N no longer says the label),
  `defer`, `sleep`, `wake`, `priority`. It is up only while the lobby runs with
  `web.listen`, `remote.enabled` and `ONDECK_REMOTE_TOKEN` set, and takes the
  token as a bearer header.
- The glasses (`remoteroutes.go`) already define which permission rows are
  safe to answer remotely: plain Yes/No on `Bash command`, `Edit file`,
  `Create file`; anything broader is "answer at the desk".
- Skills ship embedded in `ondeck-head` (`cmd/ondeck-head/skills/`) and are
  installed by `hook ensure`, like `ondeck-handoff`.
- Building and testing must not type into real sessions: use a separate tmux
  server (as the palette work does), never the live fleet.

## Approaches

1. **Conductor session + skill + a `voice` command (chosen).** A dedicated
   Claude Code session runs the `ondeck-voice` skill. A new `ondeck-head voice`
   subcommand is its only tool: it reads the queue and relays through the
   existing remote API, and enforces the voice policy in code. Michael starts
   `/voice call` there. Reuses the queue, ordering, episode checks and dialog
   parsing; little new server code; works wherever the laptop is.
2. **Voice in the phone remote.** Browser speech synthesis and recognition on
   the remote page. No Claude in the loop, so no summarising or judgment about
   what matters; speech recognition errors go straight into sessions. Only
   worth it if (1) fails on the road — and the car call shows it doesn't.
3. **A phone line into the lobby** (Twilio or similar). Mostly new code and a
   new inbound path from outside the tailnet. Ruled out.

Michael picked (1) on 2026-12-21.

## Design

### Pieces

- **Voice routes on the glasses' server** (Go, small addition). The glasses'
  hub (`remoteroutes.go`) already builds the brief we need
  (`buildRemoteDetail`: kind ask/permit/plan/idle/desk, options, `broad`,
  `episode`) and only accepts option IDs that a freshly rebuilt detail offers.
  The voice conductor gets its own routes on that hub, `/remote/voice/*`, with
  **its own cursor** (pinned session, skips, desk-only set), so it never moves
  the glasses' place in the queue or theirs its. The approval policy below is
  checked **server-side** on these routes. Needs `remote.enabled`, `web.listen`
  and the token, as the glasses do.
- **`ondeck-head voice` subcommand** (Go, new). A thin client of those routes
  on the local lobby. Reads the token the way the lobby does
  (`summary.api_key_file` env file, else the process environment) and the
  listen address from config. Output is short, line-oriented text written for
  a model to read aloud from, not JSON for a page.
- **`ondeck-voice` skill** (embedded, installed by `hook ensure`). Tells the
  conductor session how to run the call: the loop, how to speak, the
  confirmation rule, what never to do. Its frontmatter pre-allows
  `Bash(ondeck-head voice:*)` so the conductor never stops on its own prompts.
- **Launch.** `ondeck` gains a way to open the conductor session (e.g.
  `ondeck --voice`, or a lobby key) rooted in a scratch directory, named
  `voice`, excluded from the waiting queue itself. Michael then types
  `/voice call` (or clicks Talk to Claude).

### The `voice` verbs

| Verb | Does |
|---|---|
| `voice next` | The head of the lobby's waiting queue (same order as the conductor: marked, about to close, oldest; deferred never), as a short brief: spoken name, project, what it is asking (question + numbered options / permission title + command / last message for idle), queue position and total, number working. Includes an opaque handle (name + episode) for the answer. |
| `voice list` | Every session: spoken name, state, one-line topic, waiting/deferred. |
| `voice show <name>` | One session's brief, as `next`, for "what's ops doing?". |
| `voice answer <handle> <option>` | Press a dialog option. Refused unless the policy below allows it. |
| `voice say <handle> <text>` | Send a reply to an idle session (remote `send`). |
| `voice defer <handle> [reason]` / `skip` / `sleep` / `wake` | As the remote. |
| `voice watch` | Blocks, printing one line each time the queue's head changes or a session starts waiting. The skill runs it in the background (Monitor) so the conductor is woken to announce new waits. |

`next` skips sessions the voice cursor has skipped or found desk-only, until
their episode changes; a desk-only session is also marked with `priority` so it
leads the queue at the desk, without trapping the voice queue on it. Voice
records that it set the mark (`@claudemux_voice_desk`, the episode's start) and
takes it back once that episode is over; a mark the user set is never touched.
Every `next` and `show` lists all sessions still waiting at the desk
(`desk_waiting`), so a background `watch` cannot swallow the report. A pane
that cannot be read right now is shown, not sent to the desk, and a session
already answered in this episode is passed over.

Every write takes the handle from the brief it answered, so a session that
moved on since is refused by the existing episode check, and the conductor
says so and re-reads.

### Approval policy (enforced server-side on the voice routes)

- **Allowed:** single-choice `AskUserQuestion` options; plan approval rows
  that do not switch mode; plain `Yes`/`No` on `Bash command`, `Edit file`,
  `Create file` — the glasses' rules.
- **Desk only:** any row granting standing permission ("always allow", mode
  switches); multi-select or multi-question dialogs; any other dialog kind; and
  any permission whose command or file matches the privileged list:
  migrations (`prisma migrate`, `alembic`, `rails db:migrate`), deploys and
  infra (`helm`, `kubectl` mutating verbs, `terraform`/`tofu apply`,
  `fly deploy`, `gh workflow run`), merges and pushes to the default branch
  (`gh pr merge`, `git push` to main/master, and a push with no refspec or only
  `HEAD`, which fails closed); flags between the tool and its verb do not hide
  a match. A permit where only `No` is left to voice (its `Yes` is broad
  because the command is too long to show) is desk only too. Database clients are **not**
  on it (Michael, 2026-12-22): reads, dev and prod writes are all fine by voice. The
  list lives in code with tests and is meant to grow.
- Desk-only answers return a fixed refusal; the conductor says it's waiting for
  the screen, marks the session (`priority`) so it leads the queue at the desk,
  and moves on.
- **Keeping the conductor on its routes.** The policy holds only if the
  conductor cannot reach the phone API (`/api/remote/key` presses any row)
  another way. `voice start` launches the conductor in Claude Code's `default`
  permission mode (the launcher's `ONDECK_PERMISSION_MODE`; every other session
  runs in `auto`), with an allow-list of only `ondeck-head voice` and the
  `ondeck-voice` skill. That is the guarantee: because the mode is `default`,
  anything else it tries stops on screen, which is the safe failure. The mode
  is in the session's recorded claude command, so the head's restart keeps it;
  reboot restore does not relaunch the conductor. Deny rules for `curl`,
  `wget`, `env`, `printenv`, `tmux`, `python`/`python3`, `node`, `nc`, `cat`
  and reading the summary API key file are defence in depth.
- **Read-back:** before any `answer` or `say`, the skill has the conductor
  read back the target and exactly what will be sent, and wait for a spoken
  confirmation. This one is skill-level only (the model calls the command, so
  code cannot tell a confirmation from none); the hard limits above are what
  code guarantees.
- **Plain-text approvals.** When an idle session asks in prose ("want me to
  merge thirteen oh six?") and the reply would approve it, `voice say` sends
  it like any reply: the spoken read-back is the whole control, by Michael's
  choice (2026-12-22). The privileged list applies to dialog rows only.

### How it speaks (skill rules)

- Lead with the session's spoken name and what it needs, in one or two
  sentences; then the options. Say "that's it for now, N working" when the
  queue empties.
- Numbers as speech recognition hears them back: PR 1306 as "thirteen oh six",
  options as "option one/two".
- Each session has a spoken name: its ondeck name with digits spoken
  ("ondeck three"), plus its project. When what he says matches more than one,
  or nothing, the conductor asks rather than guesses.
- Short turns; anything long ("read me the plan") is summarised, offering more.
- Never claim it relayed something until `voice` says `sent`.

## Testing

- `voice` command: unit tests on the policy table (allowed, desk-only, each
  privileged pattern), brief rendering, spoken-number formatting, handle
  round-trip; HTTP tests against the remote API's existing test fixtures.
- End to end on a separate tmux server with throwaway sessions (a question, a
  Bash prompt, a `prisma migrate` prompt, an idle session), never the live
  fleet.
- A manual call test at the desk, then one away, before marking the PR ready.

## Settled by the designer (correct any of these)

- Command name `ondeck-head voice`, skill name `ondeck-voice`.
- The conductor session is marked by a tmux session option set at launch
  (not by its name), and is skipped only by the voice cursor. The lobby, phone
  and glasses still show it, so a prompt in the conductor itself is visible at
  the desk.
- Desk-only sessions are marked with the existing `priority` rather than a new
  badge.
- Voice gets its own routes and cursor on the glasses' hub rather than reusing
  the phone API, which has no "next", no "skip" and no option allow-list.
- Truncated commands in a permission prompt fail closed (desk only).

## Left to the builder

- How `voice` finds the lobby's listen address and token (reuse the lobby's
  config and secret loading).
- Exact brief wording and line format.
- Polling interval for `watch`, and how it collapses bursts.
- Exact launch flag or lobby key.

## Open risks

- Whether the voice assistant speaks a turn the session starts on its own (a
  `watch` wake-up) without Michael speaking first. Spike this first; if not,
  the conductor announces on his next utterance and the design still works,
  just less proactively.
- The call internals are undocumented and could change under us; the design
  depends only on the session receiving speech as text and its replies being
  read aloud.
