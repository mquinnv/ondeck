# Transfer from the head, and following the session — design

Approved 2026-12-22 (approach and design approved together in conversation).
Builds on `2026-12-21-session-transfer-design.md`.

## Intent

Michael asked for transfer to be available in the session head, and for a
transfer to take you to the new session when it is ready. Today `t` only
transfers from the lobby, and whoever was watching the source is dropped in
the lobby and left there.

## Goals

- `t` in a Claude session's head opens the same target picker as the lobby:
  the other accounts, then Codex. Enter starts the transfer.
- `!` in the head opens a shell (the old `t`). `!` was free, and it is Claude
  Code's own shell prefix. Pressing `t` out of habit opens a picker that Esc
  closes.
- Whoever is watching the source waits in the lobby and is switched to the
  new session once it is live; for Codex, once the takeover prompt was sent.
- The conductor leaves a waiting client alone until then.
- Someone who goes elsewhere while waiting is not pulled back.
- A failed transfer returns the clients it moved to the source session (the
  restored one, if it had been closed) and shows them the error.
- With no lobby running, the wait happens in a small temporary session, so
  the terminal does not close.
- All of this applies to every transfer: the head's `t`, the lobby's `t` and
  `ondeck transfer`. The lobby client that pressed `t` is taken along. A
  session that runs `ondeck transfer` on another session stays where it is.

- A session moved off an account that is out of usage does not show LIMIT on
  the new account (added 2026-12-22, reported by Michael).

## Non-goals

- Transferring Codex sessions. `t` in a Codex head shows the existing "Codex
  sessions can't be transferred yet".
- Transfer in the web remote.
- Changing how a transfer moves or restores a session.

## Anti-goals

- Never take a client out of a session it chose while waiting.
- Never leave the conductor held because a transfer crashed.
- Never let the transfer die with the head that started it.

## Approaches

1. **A detached `ondeck-head transfer` that owns the following** (picked). It
   outlives the source's head, works with or without a lobby, and gives all
   three entry points the same behavior.
2. **The head asks the lobby to run it.** Needs a running lobby.
3. **Start the new session before closing the old.** Two live Claude agents
   would share one transcript, which the transfer design forbids.

## Design

- **Detaching.** The head starts the transfer with `tmux run-shell -b`. The
  tmux server owns the process, so killing the source's session does not
  reach it, and it does not inherit the head's account environment.
- **Following.** The transfer process notes who is on the source just before
  closing it, moves them to the lobby (or the temporary session), and after
  the move switches each one that is still where it was put.
- **In-flight record.** While a transfer runs, a small file names the source,
  the target, the clients waiting and the process id. The lobby reads it on
  each poll to hold the conductor for those clients and to show
  `transferring x → acct…`. A record whose process is gone, or that is older
  than 10 minutes, counts for nothing. It also stops a second transfer of the
  same session from starting.
- **Errors.** Shown with tmux `display-message` to the affected clients, and
  written to the warnings log, since a detached process has no terminal.

- **LIMIT.** The badge comes from the usage-limit notice at the end of the
  transcript, which does not say whose limit it was. The transfer already
  rewrites the transcript for the new account, so it also marks those notices
  as belonging to the old one, and heads ignore marked notices. Checking the
  new account's meter instead was rejected: it can be stale or missing.

## Left to the builder

- Wording of the head's chip and the temporary session's text.
