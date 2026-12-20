# Remote Conversation View Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the session's conversation, formatted as page text, the main view of `/remote` on phone and desktop, with the terminal one tap away, a header that folds to one line, and a phone layout built for the iOS keyboard.

**Architecture:** A new Go parser turns transcript lines into conversation records, held per transcript by a tailing store. The store replaces the old excerpt reader and serves a new `GET /api/remote/conversation`. The session payload carries only a stamp, so the page fetches the conversation when the stamp moves. Page logic with no DOM (markdown parsing, merging, view choice, viewport maths) lives in a new `webconvo.js`, spliced in as `webconductor.js` is and tested with node. `webremote.html` draws it.

**Tech Stack:** Go standard library, one embedded HTML file with vanilla JS and CSS, `node --test` for script tests.

**Spec:** `docs/superpowers/specs/2026-12-19-remote-conversation-view-design.md`

## Global Constraints

- No new dependencies: Go standard library and one embedded HTML page.
- Never send raw transcript JSON or tool results to the browser. The one exception is the user's own answer to an AskUserQuestion.
- Page nodes are made with `el()`/`textContent`; no `innerHTML` (`TestRemotePageNeverParsesHTML` must keep passing).
- Only `http` and `https` links are links; they open in a new tab with `rel="noopener noreferrer"`.
- One streaming read of a transcript when it is first opened; after that a poll reads only what was appended, and an older page reads at most 8 MiB.
- `events.go` is not changed: every session head runs that parser.
- `focus.text` keeps its 700-rune cap and its meaning: the answer guards (`dialogQuestion`, `keyOfferMismatch`) compare against it.
- Access checks, tokens, viewer rules, privacy filters and the content security policy are unchanged. The switchboard, status page and glasses remote are unchanged.
- "Wide" is the existing `WIDE` query (`min-width: 1200px`). "Phone" below means everything narrower.
- Light and dark both work. Reuse the page's existing CSS variables.
- No load tests on this Mac, and one test run at a time. Go tests run as `go test ./cmd/ondeck-head -run <pattern>` from the repo root.
- Every commit ends with the session's attribution lines.

## Review Focus

1. A very long reply or a paste of one unbroken 5,000-character line: wraps or scrolls inside its own block, and the page never scrolls sideways. (Task 6)
2. A transcript line only half written when it is polled: not shown and not lost; it appears whole on the next poll. (Task 2)
3. The session changes, or `/clear` runs, while a conversation request is in flight: the late answer is dropped, never drawn under the new session. (Task 5 logic, Task 6 wiring)
4. A dialog's published state and its screen disagree for one poll, as it opens or closes: the page does not flash to the terminal and back. (Task 5)
5. Pinch-zoom on the phone, which also shrinks the visual viewport: not mistaken for the keyboard. (Task 5)

## Files

| File | Responsibility |
| --- | --- |
| Create `cmd/ondeck-head/remoteconvo.go` | Transcript line → records; records → view items |
| Create `cmd/ondeck-head/remoteconvostore.go` | Tailing store, paging, stamp, HTTP handler |
| Create `cmd/ondeck-head/webconvo.js` | Page logic with no DOM |
| Create tests `remoteconvo_test.go`, `remoteconvostore_test.go`, `webconvo_test.go`, `webconvo_test.mjs` | |
| Modify `cmd/ondeck-head/webremote.go` | Route, payload stamp, dialog block; remove the old excerpt readers |
| Modify `cmd/ondeck-head/remotecontext.go` | Keep `remoteToolLabel` and the queue replay; remove the excerpt |
| Modify `cmd/ondeck-head/webremote.html` | Conversation view, header, keyboard layout |
| Modify `webremote_preview_test.go`, `README.md`, `scripts/demo/shoot.mjs`, `docs/screenshots/remote-*.png` | Preview data and docs |

Tasks 1, 3 and 4 are independent. 2 needs 1. 5 needs 4. 6 needs 2, 3 and 5. 7, 8 and 9 follow in order. All of 6 to 8 edit `webremote.html`, so never run them in parallel.

---

### Task 1: Conversation records and items

**Files:** Create `cmd/ondeck-head/remoteconvo.go`; Test `cmd/ondeck-head/remoteconvo_test.go`; Modify `cmd/ondeck-head/remotecontext.go`

**Interfaces:**
- Consumes: `cleanCommandText`, `flattenText`, `remoteToolLabel(ToolUse) string`.
- Produces:

```go
type convoItem struct {
	ID     string       `json:"id"`   // "<line offset>-<n>", n counting the line's items from 0
	Kind   string       `json:"kind"` // prompt | text | tool | question | plan | divider
	Text   string       `json:"text,omitempty"`
	Tool   string       `json:"tool,omitempty"`    // kind tool: the tool's name
	ToolID string       `json:"tool_id,omitempty"` // question and plan: the call's id
	From   string       `json:"from,omitempty"`    // prompt: the session a brief came from
	QA     []convoQA    `json:"qa,omitempty"`      // kind question
	Cut    bool         `json:"cut,omitempty"`     // Text was capped
}
type convoQA struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}
// convoRec is what one transcript line contributes. A line that contributes
// nothing gives no record.
type convoRec struct {
	Off      int64
	Items    []convoItem
	Resolved []string // tool_use ids this line carries a result for (all tools)
	QueueOp, QueueText string
}
func parseConvoLine(line []byte, off int64) (convoRec, bool)
func convoItems(recs []convoRec) []convoItem   // display order, pairs joined
func convoOpen(recs []convoRec) []string       // question/plan tool ids with no result yet
func convoQueued(recs []convoRec) []string     // messages still waiting in the queue
func convoLastText(recs []convoRec) string     // newest kind "text"
const convoTextRunes = 50_000
```

Parsing rules, each with a test row:

| Transcript line | Result |
| --- | --- |
| Any with `isSidechain: true` | none |
| `user`, string content | `prompt`, through `cleanCommandText` (a slash command becomes `/name args`) |
| `user`, block list | `prompt`: text blocks joined with a newline, plus ` [image]` per image block unless the text already holds `[Image #` |
| `user` with `isMeta`, `isCompactSummary`, or text starting `<` or `[Request interrupted by user` | none |
| `user`, `isMeta`, origin kind `peer`, `fromMode` `prompting`, not `handback`, non-blank `body` | `prompt` with the body; `From` is `origin.name`, or `another session` when empty |
| `attachment` of type `queued_command`, `commandMode` `prompt` | As the two `user` rows and the peer row, read from `attachment.prompt` (string or block list) and `attachment.origin` |
| `attachment` of any other type or `commandMode` | none |
| `assistant` | One item per block in order: `text` (blank ones skipped), `tool`, `question` (AskUserQuestion, from `input.questions[].question`), `plan` (ExitPlanMode, from `input.plan`; kept when empty). Thinking is dropped. |
| `user` with `tool_result` blocks | No item; `Resolved` gets each `tool_use_id`. If `toolUseResult.answers` is an object, also a `question` item with that `ToolID` and the answers, in the order of `toolUseResult.questions`. |
| `system`, subtype `compact_boundary` | `divider` with text `Conversation compacted` |
| `system`, subtype `local_command`, content holding `<command-name>` | `prompt` through `cleanCommandText` |
| `queue-operation` | `QueueOp` and `QueueText` only |
| Any other type, including `api-request-blob` and `last-prompt` | none |

`toolUseResult` is often a string or array, so a failed decode is normal. `Text` over `convoTextRunes` keeps its head and sets `Cut`.

- [ ] **Step 1: Write the failing tests.** `TestParseConvoLine`, a table with one row per rule above, comparing the whole `convoRec`. Then:

```go
func TestConvoNeverCarriesToolResults(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"SECRET=hunter2"}]},"toolUseResult":{"stdout":"SECRET=hunter2"}}`
	rec, ok := parseConvoLine([]byte(line), 10)
	b, _ := json.Marshal(rec)
	if !ok || len(rec.Items) != 0 || !slices.Equal(rec.Resolved, []string{"t1"}) || bytes.Contains(b, []byte("hunter2")) {
		t.Fatalf("got %v %s", ok, b)
	}
}
```

  - `TestConvoItemsJoinsAnswer`: a question call, then its answer, gives one `question` item, at the call's place and with the call's ID, holding the answer. An answer whose call is not in the records stands alone.
  - `TestConvoOpen`: a question and a plan are open until their ids are in `Resolved`, including a result with `is_error: true`.
  - `TestConvoQueuedDelivery`: enqueue "run tests", then a `remove` with the same text and a `queued_command` attachment: `convoQueued` is empty and the items end with a `prompt` "run tests". If a `user` turn with identical text directly follows or precedes that attachment, with no item between, only one is kept.
  - Port the existing `remoteQueued` cases in `remotecontext_test.go` to `convoQueued`.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Convo'`. Expected: build failure, undefined names.
- [ ] **Step 3: Implement** the functions above. Change `remoteQueued` to take `[]convoRec`, and make `convoQueued` the only name for it; keep its caps (10 messages, 500 runes) and `remoteQueueRemove`. The old `remoteContext` still needs a queue replay until Task 2, so give it a small adapter from `[]Event`.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'Convo|RemoteContext|RemoteToolLabel|RemoteQueue'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): read a transcript as conversation items`.

### Task 2: Store, endpoint and stamp

**Files:** Create `cmd/ondeck-head/remoteconvostore.go`; Test `cmd/ondeck-head/remoteconvostore_test.go`; Modify `webremote.go` (payload near 862-922, readers 1006-1216, route at 473, `handleSession`), `remotecontext.go`, `webremote_test.go:2935-3022`, `webremotetail_test.go`, `webremote_preview_test.go:111`

**Interfaces:**
- Consumes: Task 1; `newLineScan`, `remoteTranscriptPath`, `remoteError`, `remoteJSON`.
- Produces:

```go
type convoStamp struct {
	ID  string `json:"id"`  // changes when the conversation is a different one
	Rev int64  `json:"rev"` // offset of the newest record
}
type convoPage struct {
	convoStamp
	Reset  bool        `json:"reset,omitempty"` // replaces everything the page holds
	Start  int64       `json:"start"`           // pass as before= for the page above
	More   bool        `json:"more"`            // there may be something above Start
	Items  []convoItem `json:"items"`
	Open   []string    `json:"open,omitempty"`
	Queued []string    `json:"queued,omitempty"`
}
type convoStore struct{ /* per-path tails */ }
func newConvoStore(path func(pane string) (string, bool)) *convoStore
func (c *convoStore) stamp(pane string) (st convoStamp, lastText string, ok bool)
func (c *convoStore) page(pane, id string, after, before int64) (convoPage, bool)
func (r *webRemote) handleConversation(w http.ResponseWriter, req *http.Request)
```

`webRemote.transcript` is replaced by `webRemote.convo *convoStore`. `remoteSessionView.Context` is replaced by ``Conversation *convoStamp `json:"conversation,omitempty"` ``.

Behaviour:
- **Tail.** Carry over the rules and constants of `remoteTranscriptTails`: idle eviction after 10 minutes, at most 16 held, reseed when the file shrinks or is a different file. Keep the newest 800 records. A line's `Off` is `lineScan.consumed` after `next()`, less the line's length and its newline. Reads of one transcript are serialised; an unchanged file costs one `os.Stat`.
- **ID.** `<file base name without .jsonl>-<inode in hex>-<number of shrinks seen>`. It must survive eviction and a lobby restart, so that the page keeps its place.
- **Newest page** (`after` and `before` both absent): starts early enough to hold the last `prompt` item and at least 60 items, limited by what is held.
- **`after=R`**: items of records with `Off > R`. If `id` differs from the current one, or R is older than the oldest held record, return the newest page with `Reset: true`.
- **`before=S`**: read backwards from S, first 1 MiB, doubling to 8 MiB until 40 items are found. A window that does not start at 0 skips to its first newline. `Start` is the offset of the first whole line used, or the window's start when it holds none, so each request makes progress. `More` is `Start > 0`. `Open` and `Queued` are left out. A differing `id` gives a `Reset` page.
- **Handler.** `GET /api/remote/conversation?name=&id=&after=|before=`, registered through the same `api(...)` wrapper as `/api/remote/session`. Unknown session: 404 `gone`. Both `after` and `before`, or a value that is not a non-negative integer: 400 `range`. Sleeping, no pane or no transcript: 200 with an empty `id` and `items: []`.
- **Session payload.** `handleSession` sets `Conversation` and takes `lastText` from `stamp`. A preview request still reads no transcript.

- [ ] **Step 1: Write the failing tests** against real temp files:
  - `TestConvoStoreTail`: append a prompt, then a reply; `after=<rev>` returns only the reply, and the full-read counter stays 1.
  - `TestConvoStorePartialLine`: write half a line, poll (nothing new, same `Rev`), write the rest, poll: the item appears once, whole.
  - `TestConvoStorePaging`: 500 prompt and reply pairs. Follow `before` until `More` is false: the joined items equal `convoItems` over the whole file, with no duplicate ID.
  - `TestConvoStorePagingBounded`: a 20 MiB tool result between two prompts. Each `before` request reads at most 8 MiB (count bytes through an injected opener), `Start` strictly falls, and the older prompt is reached.
  - `TestConvoStoreReset`: a wrong `id`, a truncated file, a replaced file and a too-old `after` each give `Reset: true`.
  - `TestConvoStoreIDSurvivesEviction`: the same `ID` after eviction and from a fresh store.
  - `TestConvoStoreConcurrent`: 8 goroutines calling `stamp` and `page` during appends, run with `-race`.
  - `TestRemoteConversationEndpoint`: 401 without a token, plus each handler rule above.
  - `TestRemoteSessionCarriesStamp`: the body has `"conversation":{"id":` and no `"context"`; with no transcript it has neither. `TestRemoteSessionMessageFocus` still passes, fed from the store.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'ConvoStore|RemoteConversation|RemoteSession'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Delete `remoteContext`, `remoteContextView`, `remoteContextItem`, `remoteTranscriptView`, `remoteTranscriptTails`, `remoteTranscriptCache`, `webRemoteTranscript`, `readRemoteTranscriptN`, `remoteViewOf`, the Task 1 adapter and their tests. Port the tail tests that still apply (append, truncation, replacement, eviction) to the new store. Make `previewTranscripts` write its fixtures as `.jsonl` files in `t.TempDir()` and return a path function for `newConvoStore`.
- [ ] **Step 4: Run** `go test -race ./cmd/ondeck-head -run 'Convo|Remote'` then `go vet ./cmd/ondeck-head`. Expected: PASS, no output from vet.
- [ ] **Step 5: Commit** `feat(remote): serve the conversation, paged and tailed`.

### Task 3: The whole dialog block in the focus

**Files:** Modify `cmd/ondeck-head/webremote.go:904-1003`; Test `cmd/ondeck-head/webremote_test.go` beside `TestBuildRemoteFocus`

**Interfaces:**
- Produces: two fields on `remoteFocus`, and the function behind them:

```go
Block    string `json:"block,omitempty"`     // everything the dialog says, for reading
BlockCut bool   `json:"block_cut,omitempty"` // the dialog's top is not in Block
func dialogBlock(plain string, maxLines int) (text string, cut bool)
```

`dialogBlock` is `dialogBlockText`'s walk with the cap as a parameter; `cut` is true when the walk ended without reaching a rule line. `dialogBlockText(plain)` becomes a call to it with 30. `buildRemoteFocus` sets `Block` by kind: `ask` gets the uncapped `dlg.Prompt`; `permit`, `plan` and `dialog` get `dialogBlock(plain, 200)`; `message` gets none.

- [ ] **Step 1: Write the failing test** `TestRemoteFocusBlock`:
  - `dialog_permit_bash_ansi.txt` and `dialog_permit_edit_ansi.txt`: `Block` contains the title, the whole command or every diff line, and the question; `BlockCut` is false.
  - The Bash fixture with its top rule and title removed: `BlockCut` is true.
  - `dialog_permit_subagent.txt`, or a permit fixture retitled `Fetch`: kind `dialog`, with a `Block`.
  - An ask dialog whose question is 900 characters: `Text` is 700 runes, `Block` is all 900, and `dialogQuestion` still equals `Text`.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'RemoteFocus'`. Expected: FAIL, unknown field `Block`.
- [ ] **Step 3: Implement** as above.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'RemoteFocus|RemoteDialog|KeyOffer|RemoteMultiQuestion'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): send an open dialog's whole text`.

### Task 4: Markdown parser

**Files:** Create `cmd/ondeck-head/webconvo.js`, `webconvo_test.mjs`, `webconvo_test.go`; Modify `webremote.go:46-60` (embed and splice), `webremote.html:912`

**Interfaces:**
- Produces: `const WebConvo = (() => {...})()`, exported for node the way `webconductor.js` is and spliced at `/*@@WEBCONVO@@*/` directly under the `@@WEBCONDUCTOR@@` marker. In this task it holds `WebConvo.markdown(src)`, which returns an array of plain-object blocks:

```js
// Blocks
{ t: 'p',    c: inline[] }
{ t: 'h',    level: 1-6, c: inline[] }
{ t: 'code', lang: 'go', text: '...' }
{ t: 'list', ordered: bool, start: 1, items: [{ task: null|true|false, c: block[] }] }
{ t: 'quote', c: block[] }
{ t: 'hr' }
{ t: 'table', align: [null|'left'|'center'|'right'], head: inline[][], rows: inline[][][] }
// Inline
{ t: 'text', v } | { t: 'code', v } | { t: 'b'|'i'|'s', c: inline[] } | { t: 'a', href, c: inline[] } | { t: 'br' }
```

Rules the tests pin:
- A single newline inside a paragraph is a `br`.
- An unclosed fence runs to the end of the text.
- `_` inside a word (`snake_case_name`) is not emphasis.
- Bare `http(s)://` addresses become links, without trailing `.,;:!?)`.
- A link whose scheme is not `http` or `https` becomes its source text.
- HTML tags are ordinary text.
- Nothing is dropped.
- Nesting stops at 20 levels, after which the rest is text.
- Run time is linear. Write a scanner; no regex with nested quantifiers.

- [ ] **Step 1: Write the failing tests**: one for each block and inline type, one for each rule above, and:

```js
test('hostile input stays text', () => {
  const s = JSON.stringify(markdown('<img src=x onerror=alert(1)> [x](javascript:alert(1)) [y](data:text/html,z)'));
  assert.ok(!s.includes('"href"'));
  assert.ok(s.includes('<img src=x onerror=alert(1)>'));
});
test('no text is lost', () => {
  for (const src of SAMPLES) for (const w of src.match(/[A-Za-z0-9]{3,}/g)) assert.ok(flat(markdown(src)).includes(w), w);
});
test('long input is quick', () => {
  for (const src of ['*'.repeat(50000), '['.repeat(50000), '`'.repeat(50001), 'a'.repeat(50000), '> '.repeat(25000)]) {
    const t = performance.now(); markdown(src); assert.ok(performance.now() - t < 500);
  }
});
```

  `flat` joins every `v`, `text`, `lang` and `href`. `SAMPLES` holds at least six realistic replies: nested lists, a table with inline code, a fence inside a list item, headings with emphasis, a task list, and a malformed table.

  `webconvo_test.go` mirrors `webconductor_test.go`: `TestWebRemoteHTMLHasConvo` (contains `const WebConvo`, no marker left) and `TestWebConvoJS` (runs `node --test webconvo_test.mjs`).
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'WebConvo|HTMLHasConvo'`. Expected: FAIL.
- [ ] **Step 3: Implement** the parser, embed and splice.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'WebConvo|HTMLHasConvo|ScriptParses'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): a small markdown parser for the conversation`.

### Task 5: Conversation logic without a DOM

**Files:** Modify `cmd/ondeck-head/webconvo.js`, `webconvo_test.mjs`

**Interfaces:**
- Consumes: `convoPage` JSON from Task 2, `focus` JSON from Task 3.
- Produces, on `WebConvo`:

```js
create(name)                   // { name, id: '', rev: 0, start: 0, more: false, items: [], open: [], queued: [] }
apply(cv, req, page)           // a new cv; req = { name, id, after?, before? } as it was sent
rows(items, hidden)            // [{ id, kind, item } | { id, kind: 'tools', items, label }]
heldBack(cv, dialogOpen)       // Set of item ids not to draw now
openPlan(cv)                   // the open plan's text, '' when none or empty
pickView(prev, inp)            // { name, view: 'chat'|'term', reason, manual, misses }
setManual(prev, view)
settlePending(pending, cv, now) // pending sends still to draw
workingLine(session, cv, now)  // '' unless mid-turn
viewport(v)                    // { open, kb, top, height }; v = { inner, height, offsetTop, scale }
```

Rules the tests pin:
- **apply** returns `cv` unchanged when `req.name` is not `cv.name`, or when a `before` answer's `id` is not `cv.id`. `reset`, a new `id`, or a first load replaces everything. `after` appends and `before` prepends; both skip IDs already held. An answered `question` replaces an unanswered one with the same `tool_id`. `before` leaves `rev`, `open` and `queued` alone. `after` leaves `start` and `more` alone.
- **rows** folds consecutive `tool` items into one row whose ID is its first item's ID, so an opened run stays open as it grows. Labels: `1 step · Read`, `6 steps · Read, Edit, Bash` (distinct names, first-seen order, at most 4, then `…`).
- **heldBack** holds, while a dialog is open, the `question` and `plan` items whose `tool_id` is in `cv.open`; otherwise nothing.
- **pickView** takes `inp = { name, loaded, blocked, dialog, focus, hasConvo }`. Reasons, in order: `blocked`; `unreadable` (dialog open, and `focus` is missing, is a `message`, or has neither `block` nor `options`); `none` (`hasConvo` false). `unreadable` needs two polls in a row. Before `loaded` there is no reason. A reason that was not there on the last call clears `manual`. The view is `manual`, or `term` when there is a reason, or `chat`. A new `name` starts over.
- **settlePending** takes `[{ name, text, rev, state: 'sending'|'sent', at }]`. An entry goes when a `prompt` item with an offset above `rev`, or any queued message, has the same text (whitespace runs collapsed), or when it is `sent` and 30,000 ms have passed since `at`. Each item settles one entry. Queued text is capped at 500 characters, so compare that much.
- **workingLine** is `Working · 2m · Bash: go test`: elapsed from `since_unix`, then the last item if it is a `tool`, its label left out when empty. It is `''` for a session that is waiting, blocked, asleep or starting.
- **viewport** has `open` true when `inner - height > 80` and `scale` is within 0.01 of 1. `kb` is `max(0, inner - height - offsetTop)`.

- [ ] **Step 1: Write the failing tests**, one per sentence above. Include a late answer for another session, a late `before` after `/clear`, one unreadable poll between two good ones (stays `chat`), two identical messages sent in a row (each settles once), and `viewport({inner: 844, height: 422, offsetTop: 0, scale: 2}).open === false`.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run WebConvoJS`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): conversation merging, view choice and viewport rules`.

### Task 6: The conversation on the page, phone and desktop

**Files:** Modify `cmd/ondeck-head/webremote.html` (`pollDetail` ~1392, `doSend` ~1556, `openSession` 1920, `SCR` 1930, `renderDetail` 2097, `renderComposer` 2440, `SV_FOOTER` 2483, `SESSION_KEYS` 4479, CSS); Test `webremote_test.go`, `webremotehelp_test.go`; Modify `webremote_preview_test.go`

**Interfaces:**
- Consumes: everything on `WebConvo`; `d.conversation`, `d.focus.block`, `d.focus.block_cut`.
- Produces: `CV` (page state: `cv`, `view`, `pending`, `card`, `scroll`, `tail`, `rows`), `pollConvo()`, `loadEarlier()`, `renderConvo(ds, d)`, `mdNodes(blocks)`, `toggleView()`, `renderDecision(ds, d)`; elements `.cv-card` > `.cv-scroll` > `.cv-col`; a button with id `viewBtn`.

Behaviour:
- **Fetching.** After each detail poll, call `pollConvo()` when `d.conversation` differs from `CV.cv`'s `id` or `rev`. One request at a time; a change during a request triggers one more when it returns. A failed fetch keeps what is drawn and shows the existing "Refresh failed" banner; with nothing drawn it shows "Couldn’t load the conversation" and a Retry button.
- **Drawing.** Rows are kept by ID and only new or changed ones are built, so a poll never touches the DOM of an unchanged row. `renderDetail` keeps the live `.cv-card` in the document the way it keeps `SCR.card`, and only one of the two is in the page. Opened tool runs stay open by row ID.
- **Row looks.** As the spec's table. `prompt` is a tinted block; with `from`, it is labelled `from <name>`. `question` shows each question, then its answer. `divider` is a thin rule with its text. Queued messages are tinted, labelled `queued`, after everything else; pending sends follow, labelled `sending`. A cut item ends with "Cut here: the rest is in the terminal".
- **Markdown.** `mdNodes` builds DOM from the blocks. A code block and a table each sit in their own `overflow-x: auto` box. Everything else has `overflow-wrap: anywhere`.
- **Scrolling.** Opens at the bottom. Follows only when within 40 px of it; otherwise a "↓ New messages" button appears when a row is added, and tapping it goes to the bottom. "Load earlier" shows at the top while `more`; after prepending, `scrollTop` grows by the height added. Set `overflow-anchor: none` on the scroller.
- **Decisions.** `renderDecision` draws what is asked, then today's answer buttons, suggestions and quick replies, unchanged. What is asked: `focus.header`; then for `plan` the formatted `openPlan(cv)`, or `focus.block` when that is empty; for `ask`, `focus.block` as text; for `permit` and `dialog`, `focus.block` in monospace, wrapped. With `block_cut`, the line "The top of this prompt is cut off." and a "See it in the terminal" button sit directly above the answer buttons. Rebuild this part only when its inputs change (compare a JSON signature), so a selection in it survives polls.
- **Placement.** Phone: the decision goes at the end of `.cv-col`, scrolling with the conversation. Wide: it goes in `.sv-answers`, pinned above the composer as today. In the terminal view both keep today's layout, without the question text, since the screen shows it.
- **Toggle.** `viewBtn` shows `>_` in the conversation and `Chat` in the terminal. Put it in `.actions` for now; Task 7 moves the phone's. Wide: `v` toggles, with the entry `[['v'], 'Conversation / terminal', () => toggleView()]`, and `v terminal` goes after `tab reply` in `SV_FOOTER`. On an automatic switch, one line above the screen says why:
  - `blocked`: "Showing the terminal: this prompt can only be answered there."
  - `unreadable`: "Showing the terminal: this prompt couldn’t be read."
  - `none`: "Showing the terminal: there is no conversation to show yet."
- **Sends.** `doSend` adds a pending entry when the request starts, marks it `sent` on success and removes it on failure. The composer keeps its text until success, as now.
- **Wide look.** `.cv-col` is centred, `max-width: 80ch` measured at 15px, system font, with monospace code; the card takes the screen card's flexible height. The phone's `.cv-col` uses the full width at 16px.

- [ ] **Step 1: Write the failing page tests.** `TestWebRemoteConversationView` checks the served page contains `function pollConvo(`, `function mdNodes(`, `'/api/remote/conversation?name='`, `[['v'], 'Conversation / terminal'`, `rel = 'noopener noreferrer'` and the three reason lines. Update `TestWebRemoteWideHasSessionView` for the new footer, and replace its "excerpt stays out" comment and check with one that the page never appends `SCR.card` and `CV.card` together.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'WebRemote|RemoteHelp|RemotePage'`. Expected: FAIL on the new test.
- [ ] **Step 3: Extend the preview fixtures**: an idle session with every markdown feature, a 5,000-character unbroken line and 300 older turns; a busy session whose transcript gains a line every 3 seconds; a Bash permission; a two-question ask; a plan; an unrecognised dialog; the blocked account dialog; a session with no transcript.
- [ ] **Step 4: Implement** the behaviour above.
- [ ] **Step 5: Run** the Step 2 command. Expected: PASS.
- [ ] **Step 6: Check in a browser.** Start `CLAUDEMUX_REMOTE_PREVIEW=127.0.0.1:7499 go test ./cmd/ondeck-head -run TestRemotePreviewServer -timeout 0` in the background and open `http://127.0.0.1:7499/remote#token=0123456789abcdef-test` at 390x844 and 1440x900, light and dark. Confirm each, with screenshots in the scratchpad:
  - `document.documentElement.scrollWidth <= innerWidth` in every fixture.
  - Scrolled up in the busy session, `scrollTop` is unchanged over three polls and the "New messages" button appears.
  - Text selected in a reply and an opened tool run both survive three polls.
  - "Load earlier" keeps the first visible row within 2 px.
  - The permission shows the whole command above its buttons; the question and the plan each appear once.
  - The blocked and no-transcript fixtures open in the terminal with their reason; `v` and the button switch both ways.
  - On wide, digits 1-9 still pick an answer.
  - The console has no errors.
- [ ] **Step 7: Commit** `feat(remote): the conversation is the main view, the terminal one tap away`.

### Task 7: One-line header

**Files:** Modify `cmd/ondeck-head/webremote.html` (header markup 827-840, CSS 68-118, `renderDetail`'s card, `renderSleeper`, `svHead` 2515, `renderMeters` 2706, the count at 1685); Test `webremote_test.go`

**Interfaces:**
- Consumes: `viewBtn`, `toggleView()`.
- Produces: `renderHead(s)`, called from `render()`; `sessionInfo(ds)`, returning the topic, activity, description, family, PR and facts nodes shared with `renderSleeper`; elements `headName`, `headState`, `headMore`, `headExtra`; storage keys `ondeck.remote.head.phone` and `ondeck.remote.head.wide`, each `open` or `folded`; `headOpen()` and `setHeadOpen(on)`.

Behaviour:
- **Phone line:** `conn`, `headName` (emoji and name, ellipsis), `headState` (the state pill), spacer, `count`, `listBtn`, `viewBtn`, `headMore` (`⌄`, or `⌃` when open, with `aria-expanded` and `aria-controls="headExtra"`). With a session open, `count` shows only the number. With none, `headName` is `ondeck`, and `headState` and `viewBtn` are hidden.
- **Phone, expanded:** `headExtra` holds `sessionInfo`, the meters, and Conduct, New and colour scheme with their labels. At most `60vh`, scrolling inside itself. The session card is gone from `main`. Default `folded`.
- **Before sign-in:** the colour scheme button stays reachable, and the session controls stay hidden (`body.no-token` rules).
- **Wide:** `headMore` sits at the right end of `svHead`'s first line. Folded, only that line shows. Default `open`.
- Banners and the next-waiting bar sit outside the fold on both.

- [ ] **Step 1: Write the failing test** `TestWebRemoteHeadFolds`: the page contains the four element IDs, both storage keys, `aria-controls="headExtra"`, `function renderHead(` and `function sessionInfo(`, and no longer contains `el('div', 'sess-head')` in `renderDetail`.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'WebRemote|RemotePage|WebControl|WebViewer|NewSession'`. Expected: FAIL on the new test.
- [ ] **Step 3: Implement.** Update existing tests that pin the old markup only where the spec changed it.
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Check in a browser** with the preview server at 360, 390 and 430 px wide and at 1440x900: the folded phone header is one line (under 56 px plus the safe area) with a 34-character session name; the choice survives a reload and is separate for phone and wide; meters for several accounts show when expanded; a sleeping session and the empty state still show everything they did.
- [ ] **Step 6: Commit** `feat(remote): a header that folds to one line`.

### Task 8: Phone layout and the iOS keyboard

**Files:** Modify `cmd/ondeck-head/webremote.html` (`main` and `.composer` CSS 119-125 and 340-370, `renderComposer`, `setComposerHeight`, viewport code 4277-4292); Test `webremote_test.go`

**Interfaces:**
- Consumes: `WebConvo.viewport`, `CV.scroll`, `headOpen()`.
- Produces: body class `chat` (phone, an awake session open), the existing `kb-open`, CSS variables `--vvh` and `--vvt`; button id `escNear` beside Send.

Behaviour:
- **`body.chat`** is `position: fixed; top: var(--vvt); height: var(--vvh); left: 0; right: 0`, a flex column of header, `main` (`flex: 1; min-height: 0`) and composer, which is static here. Only `.cv-scroll` scrolls. In the terminal view the screen card fills `main` and the answers under it take at most 45% of it.
- The switchboard, sleeper, empty, setup and wide views keep their current layout. Sheets, toasts and confirms still sit right, including `.confirm-back.lift`.
- **With `kb-open` and `chat`:** the header is folded without changing the stored choice; `.actions`, suggestions and quick replies are hidden; the question and answer buttons stay; bottom safe-area padding is dropped.
- **`escNear`** mirrors `escBtn`'s label, visibility and handler. It shows only with `kb-open` and cancels `mousedown` so the keyboard stays up.
- **Target line:** on the phone, "to <name>" is dropped and only its warnings show; the element is hidden when there are none. Wide is unchanged.
- **Staying at the bottom:** if `CV.scroll` was within 40 px of the bottom before a viewport change, it is put back there after it. On opening or closing, also in the next animation frame.
- While `chat`, a viewport event resets `window.scrollTo(0, 0)`, since iOS pans the page to the focused field.
- Leaving `chat` clears `--vvh` and `--vvt`.

- [ ] **Step 1: Write the failing test** `TestWebRemoteKeyboardLayout`: the page contains `WebConvo.viewport(`, `body.chat`, `--vvh`, `--vvt` and `id="escNear"`, and the old inline `window.innerHeight - vv.height - vv.offsetTop` is gone.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'WebRemote|RemotePage'`. Expected: FAIL on the new test.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Check in a browser** at 390x844, replacing `visualViewport` before load with a stub that reports a height of 480 on demand:
  - The composer's bottom edge is at 480 and the last line of the latest message is visible above it.
  - The header is one line; actions, suggestions and quick replies are hidden; a permission's buttons are still reachable.
  - Dropping back to 844 restores everything, including an expanded header.
  - Scrolled up first, the place is kept.
  - The New, defer-reason and list sheets open and close correctly in both states.
  - If an iOS Simulator is installed (`xcrun simctl list devices available`), repeat in its Safari with the real keyboard and save a screenshot. If not, say so in the report.
- [ ] **Step 6: Commit** `feat(remote): a phone layout that fits above the iOS keyboard`.

### Task 9: Docs, screenshots and the final check

**Files:** Modify `README.md` (~152-160 and the phone remote section from 1083), `scripts/demo/shoot.mjs`, `docs/screenshots/remote-{phone,desktop}{,-light}.png`

- [ ] **Step 1: Update the README.** Say what the conversation shows and leaves out, that tool output never leaves the Mac except in the terminal view, when the page switches to the terminal by itself, the `>_` button and `v`, the folding header, what hides while the keyboard is up, and `GET /api/remote/conversation` beside the other routes. Correct text that calls the live screen the main display.
- [ ] **Step 2: Retake the four remote screenshots** with `scripts/demo` (see its README), giving the demo sessions transcripts if they have none. They use invented demo data, so say that when showing them.
- [ ] **Step 3: Run the whole suite once:** `go vet ./... && go test ./...`. Expected: PASS.
- [ ] **Step 4: Commit** `docs: the remote's conversation view`.
- [ ] **Step 5: Hand to Michael for the iPhone check.** The work is not done until Michael has tried, on a real iPhone: opening the keyboard, typing several lines, sending, dismissing the keyboard, answering a permission, and rotating. Merging and installing (`go install`, which restarts every head through binwatch) wait for Michael's word.
