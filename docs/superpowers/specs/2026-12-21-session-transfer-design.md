# Session transfer — design

Approved 2026-12-21.

## Intent

Move a live agent session to a new agent and close the old one. The
trigger: a Claude session wedges because its account is out of usage, and
the work should continue on an account that still has headroom without
Michael re-explaining anything. The general case is "transfer an existing
session to a new agent", which also covers moving work from Claude to
Codex.

A wedged session cannot run anything itself (it has no usage), so a
transfer is always driven from outside it: the CLI, the switchboard, or
another Claude session through a skill.

## Goals

- `ondeck transfer <session> [-a account | --codex]` transfers a running
  ondeck Claude session (by tmux session name) and closes the source.
- No target given → another Claude account chosen by least_used, excluding
  the source's account.
- Claude → Claude keeps the conversation verbatim (resume, not summary):
  same tmux name, session id, working directory (incl. worktree), defer
  mark and parent link.
- Claude → Codex works by having Codex read the old transcript itself and
  continue.
- The source is archived to the closed pile, so `u` (undo close) can bring
  it back.
- A switchboard lobby key and a `/transfer` skill expose the same command.

## Non-goals

- Codex → Claude (deferred to a follow-up, see "Follow-ups").
- Codex → Codex (single ChatGPT login; nothing to move to).
- Automatic detection of wedged sessions / auto-transfer.
- Transferring sessions ondeck did not launch (no tmux session / record).
- Moving running background processes, Monitors or subagents of the old
  session; they die with it. Their transcripts are still copied.

## Anti-goals

- Never leave the work with no live agent: a failed transfer always ends
  with the source back up.
- Never type into the source pane. It may be behind a blocking dialog
  (`blocked.go`: the account dialog refuses text and its Esc exits Claude
  Code). Transfer kills the source; it does not drive it. In particular it
  never sends the wrap-up command (`teardown.command`, which can remove the
  worktree the work lives in) or `/exit`.
- Never leave two live agents on the same transcript.
- Never move a session onto an account that is itself out of usage unless
  the user named that account.

## Approaches

1. **Transcript copy + resume only.** Faithful and free of re-reading, but
   Claude-only.
2. **Fresh agent reads the old transcript everywhere.** One mechanism for
   every direction, no transcript surgery, clean context. But lossy by
   design: the new agent skims a multi-MB transcript and rebuilds a
   summary; it re-pays to read and re-check; mid-task work (a half-done
   multi-step job) is easy to redo or get wrong; the session gets a new id.
3. **Both behind one command** (picked). Copy + resume for Claude → Claude;
   fresh agent pointed at the raw transcript for Claude → Codex.

Michael raised (2) after the draft; he chose (3) because the main use is a
session cut off mid-task, where fidelity matters most. Ondeck, not the new
agent, shuts the source down, so archive and rollback don't depend on an
agent doing them right.

Placement: ondeck, because it depends on ondeck's account and session
machinery. The skill ships with ondeck, not team-core (teammates don't have
the multi-account setup).

## Design

### Resolving the source

From the tmux session name: read its heartbeat `sessionRecord`
(`sessionrecord.go`): session id, account, claude cwd, launch dir, defer
mark, parent. Refuse if there is no record (not ondeck-launched, or a Codex
session: Codex heads write no record).

### Closing the source (both directions)

Transfer does its own teardown, not the head's wrap-up/`/exit` path
(`endreq.go` refuses a `StateBlocked` session and types into the pane):

1. `rescueSwitches` for any client attached to the source, then tmux
   `kill-session`.
2. Then `closeSessionRecord` (heartbeat → closed pile), after the kill so
   the dying head cannot rewrite the heartbeat.

### Claude → Claude (different account)

1. Resolve the target: `-a` (name or label), else least_used over the other
   accounts. Refuse if target == source. Without `-a`, refuse when the best
   other account is not free (`acctFree`), naming the limited accounts; an
   explicit `-a` always goes through.
2. Close the source (above).
3. Copy `<src config_dir>/projects/<key>/<id>.jsonl` and its sibling
   `<id>/` directory to the same relative path under the target account's
   config dir. Copy, not move: the source copy is the rollback.
4. **Rewrite the account identity in the copy**: replace the source
   account's `accountUuid` / `organizationUuid` values with the target's,
   so the resumed copy does not stop at Claude Code's "This session belongs
   to another account" dialog. (Michael chose this over having ondeck pick
   "Copy to … and continue" in the dialog.) If Claude Code's format changes
   and the dialog appears anyway, the existing detection reports it as
   `Blocked:account`; transfer treats that as a failed launch (step 7).
5. Relaunch with the restore path:
   `ondeck -d -W -N <name> -r <id> [-C cwd] -a <target> -- <launch_dir>`.
   The account resolve rule "with -r the recorded account wins; a
   different -a is an error" needs a transfer-only override; the normal
   guard stays for everything else.
6. Re-apply defer mark and parent link as restore does.
7. Success = the target head publishes a live state (not dead/Starting, not
   `Blocked:account`) within ~30s. Otherwise kill the target, reopen the
   source from its untouched transcript on its original account (the
   undo-close reopen) and report.

Same session id on both accounts: the closed entry (keyed by id) is not
offered by undo-close while that id is live; tests cover it.

### Claude → Codex

1. Launch Codex fresh (`ondeck --codex -d -n` in the source's claude cwd).
   The launcher names it `<name>-codex`.
2. Close the source (above).
3. Wait for the Codex head to publish Idle, then type the takeover prompt
   with the existing prompt sender (`sendPromptKeys`):
   "You are taking over an agent session that was moved to you. Its
   transcript is at <absolute path> (Claude Code JSONL). Read it from the
   end backwards until you understand the task, what was done, and what was
   in progress. Check git status, the worktree and any open PR. Then
   continue the work. Tell the user in one line what you're picking up."
4. Repoint other sessions' links (`DeferOn`, `Parent`, in records and live
   tmux options) from the old name to the new one.
5. On launch failure (no live state within ~30s): kill the target, reopen
   the source, report.

### Surfaces

- CLI: `ondeck transfer` (bash front end delegating to `ondeck-head
  transfer`, where record/account logic lives).
- Switchboard: lobby key on the selected session (`t` if free), with a
  target picker reusing the account cycling for new sessions (Claude
  accounts + ChatGPT).
- Skill `/transfer <session> [target]`: runs the CLI and reports what moved
  where. Usable from any session that has usage.

## Calls made while settling the draft (builder's, flagged for review)

- Own kill-then-archive teardown instead of the head's close path.
- Success criterion: live head state within ~30s; otherwise rollback.
- Takeover prompt typed after the target is Idle (no launcher option for an
  initial prompt; the launch slot carries `/color`).
- Cross-harness rename repoints links rather than reusing the old name.
- No-headroom refusal when no `-a` is given.

## First plan task

Spike, in a throwaway tmux session: copy a tiny transcript to a second
account, rewrite its account ids, resume it, and confirm no account dialog.
If the rewrite does not avoid the dialog, stop and bring it back to
Michael before building the rest.

## Follow-ups

- Codex → Claude: Codex heads write heartbeat records (add `Harness` and
  thread id to `sessionRecord`), find the rollout by `lsof` on the running
  codex process (it holds `~/.codex/sessions/.../rollout-*.jsonl` open),
  and get a closed-pile entry so undo-close can reopen them.

## Left to the builder

- Exact override mechanism for cross-account `-r`.
- Plain copy vs APFS clone (`cp -c`).
- Picker rendering in the switchboard; help/footer text.
- Test shape, following the swrestore/undo-close tests.
- Where the skill file lives and how install.sh / the head binary ships it.
