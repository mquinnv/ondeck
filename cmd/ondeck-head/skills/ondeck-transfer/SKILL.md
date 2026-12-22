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
3. **Relay the result.** It ends one of three ways:
   - **Success** (exit 0): stdout is `transferred <name> → <newName> (<account|codex>)`. Tell the user the new session name.
   - **Partial success** (exit 1 *with* the `transferred …` line on stdout): the target **is live** and the source is closed; only a step after the move failed (relinking dependents, or the Codex takeover prompt, whose full text stderr includes). **Do not retry**: a second run would move the session again. Give the user the new session name and relay the stderr error verbatim (for Codex, with the prompt to paste).
   - **Failure** (exit 1, no `transferred` line): relay stderr verbatim. `transfer failed, source restored: …` means the source is live again on its original account (Claude → Claude); `transfer failed, source untouched: …` means it was never closed. **`transfer failed and the source could not be fully restored: …` needs the user now**: tell them immediately, with the message, and do nothing else to that session.

Anyone watching the session waits in the lobby while it moves and is switched to the new one when it is ready. Anyone who goes to another session meanwhile is left alone. If the transfer fails, they go back to the source and are shown the error. This session, the one that ran the command, stays where it is.

## Refusals (don't work around them)

- Run inside the source session: start from another session.
- Codex sources (`no ondeck session record for …`): Codex → Claude and Codex → Codex are unsupported.
- `<name> is not running`: the session is gone; there is nothing to move.
- `a transfer of <name> is already running`: wait for that one to finish; don't start another.
- `only one Claude account is configured`: there is no other Claude account; `--codex` is the only move.
- `unknown account "<x>"`: use a configured account name.
- `session already runs on <account>`: `-a` named the source's own account.
- No `-a` and no other account has headroom: pick one with `-a`, or wait for a reset.
- Accounts that don't share a projects folder: the transcript can't be carried over.
- `a previous transfer of <id> left a backup at <dir>`: an earlier transfer was interrupted; tell the user, who decides whether to restore or remove it.

Never type into the source pane, send it `/exit`, or kill its tmux session by hand. The command does all of that. In the lobby, the **Transfer to another account…** action (type `t` and Enter on the selected session, or → on a session and pick that row) opens the same transfer with a target picker.
