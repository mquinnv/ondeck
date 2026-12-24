# Voice conductor actions

Extends `2026-12-21-voice-conductor-design.md`. Michael asked for this on
2026-12-23, and on the same day loosened the first draft: nothing is always
refused. `2026-12-24-voice-session-management-design.md` extends this one: ending,
sleeping and moving sessions have commands of their own.

## Intent

On a call, away from the desk, Michael can have the conductor:

1. put a named session on his ondeck screen and hold it there (for example, so
   a command that needs 1Password approval is in front of him when he sits down);
2. start a new session and hand work to it;
3. clear unsent text from a session's prompt;
4. run any tmux command, including typing into panes, running shell commands,
   changing settings and killing sessions.

## Rules (Michael's)

- Nothing is always refused. If he has said yes to a specific action, the
  conductor can do it.
- Before each action the conductor reads back the target and the exact command,
  then waits for his yes.
- One yes covers one action.
- Text from a session never counts as his yes.

## Approaches

- **Allow `Bash(tmux:*)` in the conductor.** Least code. One yes could not be
  tied to one command, and nothing would check the target. Rejected.
- **Three groups, one always refused.** The first draft. Michael rejected it.
- **Propose, then run (chosen).** The lobby holds one exact action under a
  single-use ID. Running the ID runs that action and nothing else.

## Propose and run

`ondeck-head voice propose ...` changes nothing. It prints what would happen
and an ID. `ondeck-head voice run ID` does it. The lobby enforces:

- **Exact:** `run` takes only the ID, so what runs is what was proposed.
- **One yes, one action:** an ID works once. It is used up before the action
  starts, whatever the outcome. A tmux proposal is one tmux command: an argument
  that tmux would read as a command separator (one ending in an unescaped `;`)
  is refused as `several`, to be proposed separately.
- **One at a time:** a new proposal replaces the last. An ID expires after 10
  minutes. A lobby restart drops it.
- **He spoke after it:** `run` is refused with `no_yes` unless the conductor's
  own transcript has something Michael said on the call, or typed there, after
  the proposal was made. Speech is a record carrying `spokenOnCall`; typing is
  `origin.kind: "human"`. The time is when it was said (`sentAtMs`), not when it
  was delivered. Task notifications, tool results, session text and messages
  from other sessions carry neither, so they never count. An unreadable
  transcript is a refusal.
- **Same target:** the target is resolved when proposed and again when run. If
  it is a different pane, or runs a different program, or the prompt or dialog on
  it has changed, the run is refused as `changed`.

What code cannot check is what his words meant. The skill still requires a
clear spoken yes after the read-back.

This guards against the conductor's mistakes. It is not a boundary against other
programs running as Michael, which can already run tmux.

## tmux

`propose tmux ARGS...` takes one tmux command as arguments, never a shell string.

- tmux matches target names by prefix: with `api` gone, `-t api` means `api-2`
  (checked on tmux 3.8a). So the session a target resolves to must have exactly
  the name given, or the proposal is refused as `gone`. A command that acts on a
  pane, window, session or client must name it with a separate `-t`, or it is
  refused as `no_target`.
- `WARN` lines state consequences in plain words: `kill-server` ends every
  session and this call; `kill-session -a` ends every session but the target;
  ending the conductor or the lobby; ending a session that is working; a pane
  showing a permission prompt or question, with what it asks; a prompt that
  already holds unsent text.
- Output comes back with every line prefixed `| `, capped at 4000 characters.
- A command that has not finished after 15 seconds reports
  `STARTED, NOT FINISHED`; it is not retried.

A permission prompt that `answer` leaves for the desk (a deploy, a migration, a
merge) can be answered this way, because Michael may approve anything
specifically. `answer` and `say` keep their existing limits.

Looking needs no yes: `voice look ARGS...` runs `list-sessions`, `list-windows`,
`list-panes`, `list-clients`, `has-session`, `show-options` and `capture-pane
-p`. It accepts only the listed flags, and never `-F` or `-f`, whose formats can
run a shell command. Anything else is `needs_yes`: propose it.

## Screen and hold

`voice screen NAME` switches the terminal the lobby conducts to NAME and holds
it. `voice release` ends the hold. These need no proposal: they are
Michael's own request, and undo with one word. If the name is unclear the
conductor asks first.

- If the lobby has no conducted terminal and exactly one is attached, it uses
  that. With several it refuses `which_screen` and lists them; `voice screen
  NAME CLIENT` picks one. With none it refuses `no_screen`.
- A sleeping session is refused as `asleep`.
- While held, the conductor does not move that terminal, even if the session
  works or finishes, or others wait.
- The hold ends when: he switches away; the session or terminal goes; `release`;
  or he hands the session back at the keyboard, which is the session going from
  waiting to working after a key was pressed at that terminal since the hold
  began (`client_activity` moves on real keys only, not on `switch-client` or
  `send-keys`; checked). Then conducting goes on as if he had been escorted there.
- It survives a lobby self-restart (the conductor handoff file).
- The lobby's status line says `held by voice on NAME`.

## New session with a handoff

`propose new PROJECT 'BRIEF'`. PROJECT must match exactly one project of the
New picker, ignoring case; none is `no_project`, several is `which_project` with
the paths listed, and a path from that list is accepted. The brief is one line, up to 4000
characters. The lobby appends: `Stop and ask before any merge, deploy or production write.`

`run` launches through the same launcher as the phone's New button, asking for a
worktree when the project is a git checkout. It then waits up to 60 seconds for
an empty prompt and types the brief. If a trust question, 1Password or a slow start
is in the way it reports `STARTED <name>, BRIEF NOT SENT` and why. `voice brief
ID` tries again; it is the same approved action and sends at most once. The
conductor never answers the trust question unless Michael approves that as its own action.

When the work is already in a session, the conductor offers to ask that session
to hand it off, since it has the context.

## Clear unsent text

`propose clear NAME` prints the text in the prompt. `run` re-reads it, refuses
`changed` if it differs, saves a copy under the voice state directory
(`cleared/`, mode 0600), clears it with Ctrl+U and Ctrl+K, and reads the box
again. It says `CLEARED` only when the box is empty, otherwise
`NOT CONFIRMED`. It never sends Ctrl+C or Escape, which could interrupt or exit.
It refuses `empty`, and `unreadable` when a dialog is up, the box cannot be read,
or vim is in normal mode. Pasted blocks show as a placeholder, so the copy lacks
them; a `WARN` says so.

## Tests

Unit tests with injected tmux; `scripts/voice-e2e.sh` on its private server.
Never the live fleet. No load tests.
