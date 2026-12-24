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
| `defer NAME ['REASON']` | defer, with a blocker | no |
| `undefer NAME` | clear a defer; a sleeper is woken with its defer cleared | no |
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

A head from before this change drops both verbs unread. The lobby then says it
got no answer. Nothing happens.

An open PR keeps `/done` from removing the worktree, so such a session never
becomes ready. The conductor says so and offers to leave it or to force it.

### Unsent text

The wrap-up and `/exit` both clear the prompt first. `wrap` is refused while the
prompt holds a draft, or can't be read. `propose end` warns about a draft.

### Forcing

Its read-back warns, as far as can be told: what state the session is in, that
its wrap-up has not finished, uncommitted or unpushed work, its open PR, and
unsent text. What can't be checked is said to be unknown, never left out.

### Progress

`list`, `show` and `next` say when a session is wrapping up, has stopped short of
clean, or is ready to end.

### kill-session

Still possible through `propose tmux`. For a session that has a head its
read-back adds that End session is the ordinary way. The skill allows it only
when Michael asks for it, or End session has failed on a stuck session.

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
