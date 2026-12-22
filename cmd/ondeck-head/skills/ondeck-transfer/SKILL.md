---
name: ondeck-transfer
description: Use when a Claude session is out of usage or wedged and its work should continue elsewhere, or the user asks to move a session to another Claude account or to Codex, and ondeck is installed.
---

# Moving a session to another account or to Codex

`ondeck transfer` ends a session and carries its conversation into a new one on another Claude account (or Codex). Run it from a **different** session than the one being moved: it kills the source's tmux session, so run from inside the source, it would kill itself mid-transfer.

## Steps

1. **Name the source.** Use the tmux session name the user gave. If it is unclear, list them with `tmux list-sessions`, and ask rather than guess. Never transfer a session you did not start or the user did not name.
2. **Run it** with Bash, from this session:
   ```bash
   ondeck transfer <session>                # the other Claude account with the most headroom
   ondeck transfer <session> -a <account>   # a specific Claude account
   ondeck transfer <session> --codex        # continue in Codex
   ```
3. **Relay the result.** Success prints `transferred <name> → <newName> (<account|codex>)`; tell the user the new session name. On failure the reason is on stderr, exit 1; relay it verbatim. After `transfer failed, source restored: …` the source is live again on its original account.

## Refusals (don't work around them)

- Run inside the source session: start from another session.
- Codex sources: Codex → Claude and Codex → Codex are unsupported.
- No `-a` and no other account has headroom: pick one with `-a`, or wait for a reset.
- Accounts that don't share a projects folder: the transcript can't be carried over.

Never type into the source pane, send it `/exit`, or kill its tmux session by hand. The command does all of that. In the lobby, the key `t` opens the same transfer with a target picker.
