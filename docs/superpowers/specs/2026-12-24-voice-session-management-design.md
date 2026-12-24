# Voice session management

Extends `2026-12-23-voice-conductor-actions-design.md`. Michael approved the
proposal on 2026-12-24, together with the status fix at the end.

## Intent

The conductor manages sessions through ondeck's own procedures instead of
`tmux send-keys` and `kill-session`. It used tmux because `voice say` refuses
text that starts with `/`, and no voice command ends a session. The lobby and
the phone already do both by asking the session's head, which decides.

## Approaches

- **More `ondeck-head voice` commands (chosen).** Same client, same lobby
  routes, same proposals and yes check.
- **An MCP server.** The checks live in the lobby, so it would call the same
  routes and add no safety: a second interface to keep in step. It can wrap the
  same routes later, for a program with no shell.
- **Allow `/done` in `voice say`.** Least code, but typed text gets no verdict
  from the head, and it still would not end a session.

## Rules

- Anything that ends a session, or can lose work, is a proposal: read back, his
  yes, one run. `wrap` is not one: `/done` asks its own question before it
  deletes anything.
- The head decides. The lobby sends a request and reports the head's verdict.
- The voice conductor's own session is never a target.
- Never report something as done until the lobby has seen it.

## Commands

| Command | Effect | Proposal |
|---|---|---|
| `wrap NAME` | the head types the wrap-up command and watches it | no |
| `propose end NAME` | End session, only from a wrap-up proved clean | yes |
| `propose end NAME --force` | the phone's force end, after warnings | yes |
| `propose sleep NAME ['REASON']` | the lobby's `s` | yes |
| `propose transfer NAME ACCOUNT` | the lobby's `t`; ACCOUNT may be `codex` | yes |
| `wake NAME` | wake a sleeper | no |
| `defer NAME ['REASON']` | defer, with a blocker; without one, a deferred session keeps its own | no |
| `undefer NAME` | clear a defer; a sleeper is woken, and its defer cleared once it is up | no |
| `priority NAME [--off]` | first in line, or not | no |

`wrap`, not `done`: `voice done ID` marks a memory entry.

### What "clean" means

The gate a manual `x` opens outside a worktree asks only that the turn has
ended. A wrap-up typed by hand is held to more: a clean, pushed tree
(`teardownAutoGateOpen`). In a worktree both ask that the worktree is gone,
which `/done` only does to a clean one. So:

- `wrap` sends a new verb, `wrapclean`: the first `x`, held to the stricter bar.
- `propose end` sends a new verb, `endclean`: `end`, refused unless the gate was
  opened by that bar or by a worktree being gone.
- `wrapclean` on a session whose gate a plain `x` had opened outside a worktree
  types nothing: it goes back to watching under the stricter bar.

The published phase does not say which bar opened a gate, so a gate that a plain
`x` opened also shows as ready to end. The head then refuses `endclean` at the
run, and says to wrap up first.

A head from before this change drops both verbs unread. The lobby then says that
it got no answer, or that the session is still there. Nothing happens.

An open PR keeps `/done` from removing the worktree, so such a session does
not become ready while the PR is open. The conductor says so and offers to leave
it or to force it.

### Unsent text

The wrap-up and `/exit` both clear the prompt first. `wrap` is refused while the
prompt holds a draft, or can't be read; the head looks again before it types.
`propose end`, `sleep` and `transfer` warn about a draft. Their run reads the
prompt again, and is refused as `changed` if it holds other text by then.

### Questions in plain text

`/done` usually asks in plain text, and such a session is as idle as one that has
finished. So the lobby looks at the last message: a `?` that ends a word in its
last ten lines counts as an open question. That is a guess on the safe side. A
question answered there counts too, and only a request without a question mark
("say yes to go on") is missed, so the conductor also looks with `show`.

- `propose end`, with or without `--force`, warns that one may be open, or that it couldn't be
  checked. The run is refused as `changed` if that warning is new.
- A wrap-up at rest on one says that it may be asking something. `list` reads the
  last message only of sessions that are closing.
- `show` and `next` give the last 400 characters of a message. When there was
  more they add a `CUT` line. The conductor reads the whole message with `look`
  before it relays a wrap-up's question, so that he hears all that will be
  deleted. The glasses' views stay as they were.

### Forcing

Its read-back warns, as far as can be told: what state the session is in, that
its wrap-up has not finished, uncommitted or unpushed work, its open PR, and
unsent text. What can't be checked is said to be unknown, never left out.
The run checks all of it again, and is refused as `changed` if there is something
to warn of that was not read out.

The work is looked at in the directory that the head's own gate judges, which its
heartbeat records (`work_dir`). The lobby uses it only when the session's
transcript is filed under that directory or one above it. The transcript's folder
alone can't tell: a session that enters a worktree can leave its transcript with
the main checkout, which may be clean while the worktree is not.

Otherwise the work is unknown: with a record from an older head, with one older
than three heartbeats, and when the head's gate has fallen back to its launch
directory, which the head leaves out of the record. A head goes on writing while a
wrap-up is at work, which can move to a worktree, and stops once it is ready.

### Sleep and transfer

Sleep takes only an idle session. Transfer takes one in any state and warns of it.
Thinking, running a tool and compacting count as one state, a turn in progress;
any other new state but idle is `changed`. A transfer still going after 80
seconds carries on by itself, and the run says `STARTED, NOT FINISHED`.

### Progress

`list`, `show` and `next` say when a session is wrapping up, is asking something
in a dialog, may be asking in plain text, has stopped short of clean, or is ready
to end. If the last message can't be read, one that asks in plain text reads as
stopped, or as ready where the tree is already clean.

### kill-session

Still possible through `propose tmux`. For a session with a head,
other than a Codex one or the conductor, its read-back adds that End session is
the ordinary way. The skill allows it only when Michael asks for it, or End
session has failed on a stuck session.

## Sessions left "thinking" after a restart

On 2026-12-24 five sessions showed Thinking for five hours after a reboot. When
Claude Code resumes a session whose background tasks were cut off, it writes a
`<task-notification>` user record: status `stopped`, summary "… didn't finish
before the previous session ended". It starts no turn. All 14 such records on
this Mac were followed by a person or another session, never by an assistant
turn. ondeck reads a trailing user record as a turn about to start.

- Such a record means the session is at rest: Idle since its timestamp.
- One record can name several tasks. All of them are retired, not only the
  first, or the rest would count as running and then as doubtful.
- The harness's `queueTranscriptOnly` flag is not used: it is also on some 5,000
  ordinary completions, where the next record does start a turn.
