# Voice: standing permission, background sessions, start mode

Extends `2026-12-23-voice-conductor-actions-design.md`, where one yes covers one
action. Michael asked for this on 2026-12-29.

## Intent

On a call, most of what needs a yes is the same thing again: text or Enter typed
at one session's Claude prompt. Michael wants to say yes once, for one session,
for a while.

His rules: he names the session; it has an end time; he can withdraw it; only
his words grant it; it never covers other sessions, permission prompts or ending
a session.

## 1. Standing permission

`voice propose allow NAME UNTIL` is a proposal like any other, so `run` refuses
it with `no_yes` until he has spoken after it. No standing permission covers it.
UNTIL is a length (`90m`, `2h`) or a clock time (`6:30pm`, `tomorrow 7am`), at
most 12 hours off. `voice revoke NAME` or `--all` withdraws it, needs no yes, and
drops the waiting proposal too. `voice allowed` lists what stands.

The lobby keeps it in memory only, so a restart of the lobby drops it. It is
bound to the tmux session, pane and pane process, not only the name. It is not
the memory's `approval`, which still authorises nothing.

**An allow-list decides what is covered.** Anything not listed needs a yes, so a
new kind of proposal is uncovered until someone decides otherwise. Covered is
one `send-keys -t` (with or without `-l`) to that session's Claude pane, giving:

- one text, up to 1000 characters, with or without a final `Enter`, into an
  empty prompt; or
- a lone `Enter`, when the prompt holds exactly the text last typed under this
  permission.

Text is refused cover when it starts with `/`, `!` or `#`, is one of the words
that end Claude Code (`exit`, `quit`, `:q`), names a migration, deploy, merge or
push to main (`privilegedCommand`), or could be read by tmux as a key. The prompt
must be readable and in insert mode, with no dialog, copy mode or unsent text of
his. A working session is covered: Claude Code queues the text.

This is checked when proposed, so that the conductor knows whether to ask
(`STANDING` or `ASK`), and again at `run`. The run then re-reads the pane as
always and refuses with `changed` if anything moved. It types the text literally
(tmux reads "User 42 ..." as a key), and presses Enter only once the prompt holds
exactly that text, so a dialog that comes up meanwhile gets no Enter. A window with
`synchronize-panes` on is not covered, nor text that names `tmux` or `ondeck-head`,
nor anything when no conductor runs. What stays is the moment between the last read
and a key, as for every typed answer.

Clearing a prompt is not covered: the text may be his.

### Approaches

- **An allow-list of commands on that pane (chosen).** Narrow and testable.
- **Everything on that session except a list of refusals.** More convenient, but
  a missed case is allowed: shell commands, `/exit`, mode changes, new kinds.
- **Permission in the skill only.** No code, but `run` needs new speech, and the
  conductor's judgement would be the only guard.

## 2. `say` to a session with background work

A session whose turn has ended but which has a monitor or background task
publishes `Background:N` or `Unsure:N`, and `say` refused it as `not_idle`. For
voice, it now counts as idle when no dialog is up, Claude shows no running turn
and the prompt is empty. `show` adds a note that the work is running. The queue,
the phone and the glasses still treat it as working.

`Since` in that state is when the oldest task began, and stays the same over
many turns. So the double-send guard goes by the shown episode, for 15 seconds,
and not by `Since`.

## 3. Start mode

`voice.permission_mode`: `default` (the default), `auto`, `acceptEdits` or
`plan`, as the launcher takes. Any other value stops the config from loading.
Under `default`, whatever is off the conductor's allow-list stops on screen;
under `auto`, Claude Code's own check decides instead. It applies at the next
`voice start`.
