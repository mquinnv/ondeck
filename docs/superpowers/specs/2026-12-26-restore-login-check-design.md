# Restore checks logins and confirms each session started

Date: 2026-12-26
Status: approved in chat

## Why

After a crash, restore relaunched every session under its recorded account name.
Two things went wrong:

- One account's folder had been signed in to the other account's Claude login.
  Restore looks only at the account's name, so most of the fleet came back on the
  wrong login, and nothing said so.
- One launch failed on `respawn pane failed: fork failed: Device not configured`,
  a passing macOS refusal to hand tmux a terminal (83 in use, limit 511). The
  launcher gave up at once, left a half-built session with an empty shell, and the
  lobby had already archived the record, so there was nothing to retry.

## Goals

1. Never resume a conversation on a login other than the one it belongs to.
2. Say which account needs signing in, and let the user retry in place.
3. Count a session as restored only once its Claude is running.
4. A passing tmux fork failure does not lose a session.

Non-goals: moving a conversation to another account (that is transfer), signing in
for the user, changing which account new sessions get, the reopen and wake paths.

## Approaches

- **Read the owner from the transcript at restore (chosen).** Claude Code writes
  `{"type":"session-owner","accountUuid":…}` into every transcript, repeatedly. The
  last one says whose conversation it is. It works for records written by older heads.
- Save the login in the heartbeat record. The head could only save what the folder
  says now, so a folder that changes login under a running session would overwrite
  the right answer with the wrong one within 30 seconds.
- Pin an expected login per account in config.yml. Needs setup, and says nothing
  about a conversation that was transferred.

## Behaviour

**Login check.** Before launching, for each selected session:

- `claude auth status` says its account is signed out or past `loginExpiresAt`:
  held. A folder that names no login (an API key, Bedrock) counts as unknown.
- the transcript's last owner differs from the folder's `oauthAccount.accountUuid`:
  held.
- anything unknown (no owner line, no transcript, `auth status` failing, timing out
  or not parsing): not held; it launches as it does today.

`auth status` runs once per distinct account. Single-account setups get the same check.

**Held and failed sessions stay on offer.** Their records are not archived, so a
restarted lobby offers them again; a held record is also copied to the archive, in
case a new session takes the name. A session that can never be restored (its launch
directory is gone, say) is archived, and its reason shown once. The strip then reads,
for example (keys first, because the row is clipped):

    ⏻ restored 6/32 · r ↵ retry · x ↵ dismiss · 26 held: work is signed in to a different Claude login, run: ondeck-head account login work

`r` runs the whole check again over what is left. `x` archives it, as today.
No email address or UUID is ever shown.

**Confirming.** When the last launch is done, restore waits 3 seconds and lists the
panes once. A session counts as started when one of its live panes was started with
its conversation id (Claude itself, or the 1Password holder about to become Claude).
Otherwise it is failed, "claude did not start". Retrying a session whose pane is dead
runs that pane again, unless its conversation is already open elsewhere; retry never ends
a session. A session the user closed meanwhile is not a failure.

**Launcher.** A tmux call that fails with `fork failed` is retried up to 5 times,
0.3s apart. If creating a session still fails, the launcher ends the session it had
half created, and only that one, and exits non-zero.
