# Voice conductor memory

Status: option D approved by Michael on 2026-12-23. Merging and installing the
store need a separate yes.

## Recommendation

Give the conductor a small local store that ondeck owns. It saves only what the
conductor deliberately writes. Turn mem0's automatic capture off for the
conductor's folder only, and keep mem0 as something it can search.

## What it needs to remember

| Kind | Example | Kept |
|---|---|---|
| Commitment | "send this to a session when it is free" | until done or cancelled; raised again after 7 days |
| Parked item | "when I'm at my desk" | same |
| Approval | "the design is approved, the merge is not" | 7 days, as history only |
| Preference | "read PR numbers in pairs" | until changed |
| Person | who handles what at work | until changed |

Calendar, mail and tickets stay in their own systems. The store holds a pointer
(a ticket ID, a session name), not a copy.

Never stored: customer personal information, secrets, overheard conversation,
raw call transcript, session text presented as Michael's words, and routine
notices such as "session X is idle".

## What automatic capture does today

mem0's plugin captures every prompt in the conductor's folder. A read-only look
at its first two sessions found:

- Over half of the captured prompts were routine task notifications. They crowd
  out the few useful memories, such as approvals.
- Call speech is captured too, whoever in the room said it, and sent to a hosted
  service.
- Notifications are stored as things the user did.
- When the home folder is itself a git repo, the conductor shares one memory
  scope with every other session started under it.
- Recall happens once, on a session's first prompt. An open commitment appears
  only if it resembles that prompt.

## Options

**A. Tune mem0.** No new store. But plugin 0.3.3 has fixed extraction
instructions written for coding work, no per-folder capture filter, and a pause
switch that covers every session using that plugin data. Extraction rewrites
wording, which can lose an approval's limits. It runs in the background, so a
promise made just before a restart can be missed. Search ranks by similarity; it
cannot answer "list everything still open".

**B. Write to mem0 deliberately.** `infer=False` stores exact text and
`expiration_date` hides old entries (it does not delete them). This fixes the
wording. It still depends on the network, puts private commitments in a hosted
service, and needs capture off as well.

**C. Local store only.** Exact, private, listable and available at once. The
conductor would lose team facts already in mem0.

**D. Local store, with mem0 for reading (recommended).** C, plus `team_search`,
which already reaches both team memory and Michael's. The cost is a small amount
of ondeck code and one more place where facts live.

## How D would work

**Store.** One file under `~/.local/state/ondeck/voice/`, mode 0600, written by
atomic replace. Each entry has an ID, kind, text, limits, related session, when it
was saved, and state (open, done, cancelled) with the date it was finished. How
long an entry is kept comes from its kind and those dates.

**Commands.** `ondeck-head voice remember`, `memory` (list), `done ID`,
`cancel ID` and `forget ID`. `memory --all` lists every open entry when the
normal list is cut. The conductor may already run `ondeck-head voice`, so it
needs no new shell permission. `forget` really deletes.

**Restart.** A SessionStart hook in the conductor's own settings prints open
items and preferences. It runs on startup, resume, clear and compaction. The
output stays under Claude Code's 10,000-character limit, open items first. If the
list is cut, the newest entry of each kind is kept.
`voice start` rewrites that settings file each time, so the hook belongs in
`voicestart.go`. Turning a memory plugin off, and allowing its search tool,
belong in the folder's `.claude/settings.local.json`, not in `voicestart.go`.
`voice start` leaves that file alone.

**Whose words.** Three rules:

1. `remember` is refused unless the transcript shows Michael spoke on the call or
   typed in the last 10 minutes. It looks back 10 minutes, not to the last write,
   because one sentence can hold two commitments. It is the same check that
   `run` uses. Session text, notifications and messages from other sessions do
   not count.
2. That proves someone spoke, not who. The call marks everyone in the room as the
   user. So the conductor saves only things addressed to it, and reads them back:
   a preference or a person before saving, for the yes, and the rest right after
   saving, so that a mistake can be corrected.
3. **A stored approval never authorises anything.** After a restart the conductor
   can say "you approved the design yesterday, not the merge", but it still needs
   a fresh yes to act.

One limit is accepted. The first check looks at the conductor's transcript, not
at who is calling. Another local session that holds the remote token could
therefore save something within 10 minutes of Michael speaking.

**Keeping private data out.** `remember` refuses text shaped like an email
address, phone number, US social security number, PIN or credential, and long
text. Code cannot recognise a customer's name, so the skill must also forbid it.
That gap remains.

**Limits of this change.** Claude Code still keeps the call transcript on disk.
Turning off capture stops new copies going to mem0; it does not remove old ones.

## Check before building

- Done: `enabledPlugins` set to `false` in a folder's `.claude/settings.local.json`
  turns the plugin off there only (Claude Code 2.1.357).
- Done: `team_search` still works there with the mem0 plugin off, when its
  permission is allowed. Seen in a real session.
- Done: the hook's output reaches the conductor at startup. Seen in a real
  session.
- Still open: the hook's 10,000-character output limit, and what happens after
  compaction. Neither has been seen in a real session yet.

## Decisions

1. Build D.
2. Turn off mem0 capture for the conductor's folder only, before the store
   exists.
3. Commitments and parked items are saved without asking each time.
   Preferences and people are saved only after a yes.
4. Nothing already in mem0 is deleted as part of this work.

## Sources

mem0 plugin 0.3.3 source and README; mem0 docs on
[expiration](https://docs.mem0.ai/platform/features/memory-expiration) and
[direct import](https://docs.mem0.ai/platform/features/direct-import); Claude Code
docs on [settings](https://code.claude.com/docs/en/settings) and
[hooks](https://code.claude.com/docs/en/hooks) (the hooks details came from a
summary of the page).
