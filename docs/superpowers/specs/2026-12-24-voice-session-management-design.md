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
- `wrapclean` on an open gate types nothing: it goes back to watching under the
  stricter bar, for a fresh look.
- `wrapclean` in the middle of a turn is refused. The command would wait behind
  the turn, and could run long after the head had given up on it.

A gate that a plain `x` opened outside a worktree is published as `ready
unchecked`, as is one whose session works where the head can't tell. Voice does
not call that ready to end, and `propose end` refuses it as `not_ready`. The desk
and the phone treat it as any open gate.

#### Which places are checked

The gate's target is the checkout the session was in when the wrap-up began: its
root, whichever directory inside it the session sits in, and also when that
directory was deleted. Git lists worktrees by their roots, so any other path in
one would read as a worktree that is gone. Only the root of a known worktree can
be gone, by its own repository's list. Anything else has to be clean and pushed,
and what git can't answer for keeps the gate shut.

That is not all of the session's work, so the gate also checks, each to be gone
or clean and pushed:

- a worktree that the session drives from the main checkout by its path (the one
  that most of its last commands name). Once seen during a wrap-up it stays on
  the list. If its path isn't known, the gate stays shut;
- a worktree of the launch repository that the session was in and left, at any
  time that its head has seen. `/clear` does not drop it: the work is still
  there, and nobody else is told of it. The head keeps the last 16 that still
  exist. After more than that, the gate counts as unchecked;
- a worktree that the session enters during the wrap-up;
- after the gate had opened and the session went on: where the session is then,
  as the target, and the earlier places too. If its worktree is gone, the main
  checkout has to be clean and pushed.

The main checkout is not checked while a first wrap-up removes the worktree.
`/done` leaves the session there, and a stray file in it is no work of this
session's. A turn that starts after the worktree went is new work, though, and
the main checkout then has to be clean: also one that a task's notification
starts right behind the wrap-up's.

What the gate can't see, and so does not mention:

- a worktree that the session left before its head started, unless the last 500
  events of its transcript, which a new head reads, still show it there;
- one it only drove by path, and not in its last 30 commands when the wrap-up
  began, or by a path that goes through a symlink;
- the worktrees of its subagents;
- another repository that it went to and came back from. A session that only had
  a look there would be held to work that is not its own;
- the main checkout, when the session worked there and then entered the worktree
  that the wrap-up removes;
- what a notification sets off inside the wrap-up's own turn.

These other places hold a gate shut under the strict bar (a `/done` typed by
hand, `wrapclean`). A plain `x` opens as it always did, and is then published as
unchecked if one of them is not clean.

#### How long the evidence holds

- An open gate closes on a new prompt, and on any turn: a task notification
  starts one with no prompt, and a prompt can have the same words as the last.
- While open, a gate that proves something is checked again every five seconds. A
  strict one closes on what it finds, a plain `x` one is published as unchecked.
- `endclean` takes one more reading, made for the request, and only then commits.
  It is refused with the reason if that fails, or if the session went on
  meanwhile.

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

The lobby reads the prompt some seconds before the head clears it. So an end
request carries what was read out: that the prompt was empty or unreadable, or a
hash of its text, and whether a question was showing. The head refuses if there
is other text by then, or a question that was not there. A head from before this
drops such a request, forced or not.

### Questions in plain text

`/done` usually asks in plain text, and such a session is as idle as one that has
finished. So the lobby looks at the last message: a `?` that ends a word in its
last ten lines counts as an open question. That is a guess on the safe side. A
question answered there counts too, and only a request without a question mark
("say yes to go on") is missed, so the conductor also looks with `show`.

- `propose end`, with or without `--force`, warns that one may be open, or that it couldn't be
  checked. The run is refused as `changed` if that warning is new.
- Questions set aside in the phone remote, and messages waiting there, go with
  the session when it ends or moves to Codex. `propose end` and `transfer` to
  Codex count them, and one that was not there is `changed`; fewer are not. On
  another account the same Claude session goes on, and the phone keeps them for
  it.
- A standing permission does not cover what is typed while the head publishes a
  closing phase, so the answer to `/done` needs his yes. The lobby's list is a
  poll old, so it asks for the phase again at the head, at the proposal, the run
  and right before Enter. With no head to ask, nothing is covered.
  Once the head has stopped watching the wrap-up, the lobby can't tell its
  question from any other: after Esc or R at the status pane, or when the session
  has moved to a new transcript. The conductor still asks him then, as a rule in
  the skill.
- A wrap-up at rest on one says that it may be asking something, and also when
  its work was not checked. `list` reads the last message only of sessions that
  are closing.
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
heartbeat records (`work_dir`), and in the other places above (`work_also`), each
warned of by name. If the path of one isn't known, the record leaves out both, and
the work is unknown. The lobby uses `work_dir` only when the session's
transcript is filed under that directory or one above it. The transcript's folder
alone can't tell: a session that enters a worktree can leave its transcript with
the main checkout, which may be clean while the worktree is not.

Otherwise the work is unknown: with a record from an older head, with one older
than three heartbeats, and when the head's gate has fallen back to its launch
directory, which the head leaves out of the record. A head goes on writing while a
wrap-up is at work, which can move to a worktree, and stops once it is ready.

### Sleep and transfer

Sleep takes only an idle session. A time in its reason is settled at the proposal
and read out with its day, so that a yes a minute later means the same time. If
the lobby is late with it, the session stays held until it has answered, or for
two minutes. Transfer takes one in any state and warns of it.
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
- A restart does not lift a usage limit: with the notice after a limit's message,
  the session stays Limited until the limit resets.
- The harness's `queueTranscriptOnly` flag is not used: it is also on some 5,000
  ordinary completions, where the next record does start a turn.
