# Wide Remote Rail and Palette Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The web remote uses the whole desktop window, takes the lobby's palette, and always says on a phone what the open session is about.

**Architecture:** The page stays one embedded HTML file. Palette matching is a new pure module, `webpalette.js`, spliced in like `webconvo.js` and checked against the Go scorer. The rail is a fixed element beside `main`; `renderDecision` hands back the question and the answers as two nodes.

**Tech Stack:** Go (embed, tests), plain browser JS and CSS, node for JS tests. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-23-wide-remote-rail-and-palette-design.md`

## Global Constraints

- Paths are in `cmd/ondeck-head/` unless they say otherwise.
- Wide is `(min-width: 1200px)` (`WIDE`). Phone behaviour changes only in Task 1.
- Text reaches the DOM through `textContent`/`el()`, never `innerHTML`.
- Rail width `clamp(340px, 28vw, 440px)`; prose `110ch`; at most 5 actions in view on the switchboard.
- No new API endpoints. No ranking of its own: scores match `switcherpalette.go`.
- Tests of replaced behaviour are rewritten to the spec, not just deleted; delete only tests of deleted functions.
- Page tests run the page's own functions in node through `jsWhole`, `jsLine`, `jsBlock`, `fakeDOM`, `runPageHarness` and `wantHarness`; copy the style of `webremotehead_page_test.go`.
- While working run focused tests (`go test ./cmd/ondeck-head -run '<regex>'`, from the repo root). Before each commit: `go vet ./cmd/ondeck-head`, `gofmt -l cmd/ondeck-head` (prints nothing), then `go test ./cmd/ondeck-head` once. One test run at a time on this machine; no load tests.
- Do not run `go install`: it restarts Michael's live lobby.
- Visual checks use the preview server (`webremote_preview_test.go`, invented data), never the live page.
- Commit messages end with the session's attribution lines.

## Review Focus

- A poll lands while the reader types in the search line: text, focus, caret and highlight stay (Task 4).
- The highlighted or target session disappears mid-search: highlight falls to the best match, and the action refuses instead of hitting another session (Task 4).
- An IME composition or a held key in the search line: nothing runs, Enter that ends a composition is not Enter (Task 4).
- A long plan or a dialog with nine options at 1200x700: the question scrolls in its column, the answers in the rail, and the message box stays in view (Task 2).
- Resizing across 1200px with a draft, an open palette or an open question: nothing is lost or drawn twice (Task 2, Task 5).

---

### Task 1: The phone header always says what the session is about

**Files:**
- Modify: `webremote.html` (header markup and CSS, `renderHead`)
- Test: `webremotehead_page_test.go`

**Interfaces:**
- Produces: `aboutLine(s) -> string`: first non-blank, trimmed, of `s.topic`, `s.summary`, `s.prompt`, `s.description`, with whitespace runs folded to one space; `''` otherwise.
- Produces: `<div class="head-about" id="headSub" hidden>` inside `<header>`, between `#headLine` and `#headExtra`.

- [ ] **Step 1: Write the failing test** `TestWebRemoteHeadAbout`, using `headSource` with `aboutLine` added to its function list. Assert:
  - `row` gives `'the topic'` in `#headSub`, shown, with `title` the same text;
  - without topic `'the work'`; without summary too `'the prompt'`; then `'the project'`; with none, hidden;
  - topic `'  \n'` counts as none; prompt `'a\n\nb'` gives `'a b'`;
  - `FIT.chat = FIT.kb = true; renderHead(row)`: still shown, while `#headExtra` is hidden;
  - `renderHead(null)` and `WIDE.matches = true`: hidden;
  - a sleeping row shows it.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run TestWebRemoteHeadAbout`. Expected: FAIL, `aboutLine` not in the page.
- [ ] **Step 3: Implement.** Style: 13px, `var(--dim)`, one line with ellipsis, padding `0 14px 8px`. In `renderHead`, write `textContent` only when it changed.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'TestWebRemote(Head|Keyboard)'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): the phone header always shows what the session is about`.

### Task 2: The right rail

**Files:**
- Modify: `webremote.html` (wide CSS; `renderDecision`, `renderDetail`, `renderSleeper`, `svHead`, `svTop`, `makeSvTop`, `foldHead`, `renderHead`, `render`)
- Test: create `webremoterail_page_test.go`; modify `webremotehead_page_test.go`, `webremoteconvo_page_test.go`, `webremote_suggest_page_test.go`, `webremote_test.go` where they assert the fold or the old place of the answers

**Interfaces:**
- Consumes: `aboutLine(s)`.
- Produces: `<aside id="svRail" class="hidden">` after `<main>`, with children `#railAnswers` and `#railFacts`.
- Produces: `renderRail(ds, answers)`: puts the node `answers` (or nothing, when null) in `#railAnswers` and fills `#railFacts` from `svHead(ds).rest` with `fillKept`; shows the rail. `render()` hides it whenever `body.sv` is off.
- Produces: `renderDecision` returns `{ node, ask, holds, asks }`. On a wide screen `ask` holds the question's part (`DEC.box`), or is null with none, and `node` only the answers. On a phone `ask` is null and `node` holds both, as today.
- `svHead(ds)` keeps returning `{ line, rest }`: `line` gains the topic (`sv-topic`, bold, from `aboutLine`) after the state; `rest` is, in order, the now, last, close and defer rows, then the meters line, with no topic row.

- [ ] **Step 1: Write the failing tests.**
  - `TestWebRemoteRailPlacement`: wide with an open ask, `ask` contains the question text and no `[data-key]`; `node` contains every option button and no question text; phone, `ask === null` and `node` has both. Switching `WIDE.matches` back and forth leaves exactly one copy of the question and of each `data-key`.
  - `TestWebRemoteRailFacts`: a busy session (no answers) gives an empty `#railAnswers`, and facts containing `'the work'` and `'the prompt'`; the head line contains `'the topic'` once; the same data rendered twice leaves the same nodes (`===`) in `#railFacts`; a deferred session's reason and a sleeping session's facts show.
  - `TestWebRemoteRailLeaves`: going to the switchboard, to a phone's width and to signed-out each hide the rail.
  - Rewrite the wide halves of the head tests: `#headMore` is not shown on a wide screen, a stored `folded` changes nothing there, and the phone's fold is untouched.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'TestWebRemote(Rail|Head)'`. Expected: FAIL, `renderRail` not in the page.
- [ ] **Step 3: Implement the nodes and the scripts** to the interfaces above. `[data-key]` lookups (`SESSION_KEYS` `1-9`) must search `#main` and `#svRail`. Drop `HEAD_KEYS.wide`. The rail's scroll position is not reset by a poll; it returns to the top when `S.current` or `DEC.key` changes.
- [ ] **Step 4: Implement the layout.**
  - `--rail-w: clamp(340px, 28vw, 440px)` on `body.sv`; `main` keeps right padding for it and the composer's `right` is it, so both end where the rail begins. `.sv-top` spans the window.
  - The rail is fixed, right 0, bottom 0, top `var(--sv-top-h)`, `overflow-y: auto`, a 1px `--sw-border` on its left. A `ResizeObserver` on `HEAD.top` sets `--sv-top-h`, so a banner coming or going moves it.
  - In the rail, `.opts` and `.suggestions` are one column.
  - `.cv-col` takes the column's width with no centring; `p`, headings, lists, quotes and the reader's own messages stop at `110ch`; `pre` and tables do not. `.ask` likewise loses its 756px cap for `110ch`.
- [ ] **Step 5: Run** `go test ./cmd/ondeck-head -run TestWebRemote`. Expected: PASS.
- [ ] **Step 6: Look at it.** Start the preview server as `webremote_preview_test.go` says and screenshot, in light and dark, `api-refactor` (permission), `trip-plan` (two questions), `readme-plan` (plan), `phenix-build` (busy) and `docs-pass` (suggestions) at 1200x700, 1440x900 and 2560x1300, plus one at 390x844. Check: no overlap, no sideways page scroll, message box in view, first answer visible without scrolling. Fix what fails, then stop the server you started.
- [ ] **Step 7: Commit** `feat(remote): answers, facts and meters in a rail on the right`.

### Task 3: The palette's matching, shared with the lobby's rules

**Files:**
- Create: `webpalette.js`, `webpalette_test.mjs`, `webpalette_test.go`
- Modify: `webremote.go` (embed and splice at `/*@@WEBPALETTE@@*/`, as webconvo), `webremote.html` (the marker)

**Interfaces:**
- Produces the global `WebPalette`, also `module.exports`:
  - `fuzzy(pattern, text) -> number`, -1 for no match (`swFuzzyScore`)
  - `sessionScore(s, query) -> number`, -1 for no match, reading `s.name`, `s.pr` (`'#123'`), `s.topic`, `s.prompt` (`switcherSessionScore`)
  - `actionScore(a, query) -> number`, -1 for no match (`switcherActionScore`)
  - `list(sessions, actions, query) -> { rows, acts }`: with no query all of both in the order given; else `rows` the matching sessions in the order given, `acts` the matches best first, stable
  - `best({ rows, acts }, query, current) -> key`: the highest score, a session before an action on a tie, never the session named `current`; `''` when nothing qualifies
  - `keyOf(item) -> 's:' + name` or `'a:' + id`
- An action is `{ id, label, match: string[], keys: string, run() }`. `keys` is a string of single letters, case significant.

- [ ] **Step 1: Write the failing tests.**
  - `webpalette_test.mjs`: `n`, `ne`, `new` pick New session over a session named `next-gen` for `n` (the exact key) and over an action labelled `Next waiting session` for `new`; `d` and `D` pick different actions; `311` picks the session with PR `#311` over one named `a3-1-1`; `best` skips `current`; an empty query keeps both orders; `rows` keep list order while `best` is a later row.
  - `webpalette_test.go`, `TestWebPaletteMatchesLobby`: for names `remix-3`, `api-refactor`, `s-w swap`, `newWave`, `Ünïcode-session`, one session with a PR, topic and prompt, and three actions, and queries `n`, `new`, `sw`, `rf`, `311`, `#`, `#31`, `api r`, `ü`, `zzz`, the JS and Go scores are equal.
  - `TestWebRemoteHTMLHasPalette`: the served page has `const WebPalette` and no marker.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'TestWebPalette|TestWebRemoteHTMLHasPalette'`. Expected: FAIL.
- [ ] **Step 3: Implement** by porting `switcherpalette.go` and `swFindPRRank` with their constants. Iterate code points, not UTF-16 units.
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): palette matching on the lobby's scores`.

### Task 4: The switchboard types to search

**Files:**
- Modify: `webremote.html` (`swBuild`, `renderSwitchboard`, `onShortcut`, `conductTick`, `showHelp`, `SW_FOOTER`, `CHORD_HELP`), `webconductor.js` (`shouldTick`)
- Test: create `webremotepalette_page_test.go`; modify `webremote_keys_test.go`, `webremotehelp_test.go`, `webconductor_test.mjs`

**Interfaces:**
- Consumes: `WebPalette`.
- Produces: `paletteActions(s, where) -> action[]`: `s` a session row or null, `where` `'board'` or `'session'`. The spec's table in its order, this session's actions first. Labels name the session (`Defer remix-3…`).
- Produces: `PAL = { q: '', key: '', target: '' }` for the switchboard: `key` the highlighted `keyOf`, `target` the session name selected when `q` stopped being empty.
- Produces: `palQuery(q)`, `palMove(step)`, `palRun()`.
- `WebConductor.shouldTick` takes one more field, `hold: boolean`; true means no tick.
- Removed: `FIND`, `openFind`, `closeFind`, `swFindKey`, `swFindSelect`, `swFindMatches`, `swFindRank`, `swNameRank`, `swPRRank`, `.miss`, `swStep`, `SWITCHBOARD_KEYS`, and `forgetKey`'s press-twice (now `confirmSheet`).

- [ ] **Step 1: Write the failing tests** in `webremotepalette_page_test.go`:
  - `TestWebPaletteActions`: for an awake, a deferred, a sleeping and a null target, the ids listed on the board and in a session equal the spec's table; every `keys` letter is unique within each list, except that a restart pair may share `c`.
  - `TestWebSwitchboardTyping`: typing `d`, Enter on a selected `remix-3` runs Defer on `remix-3` even though the highlight moved; `Space` with no query toggles conducting and with one is text; `Esc` clears, then goes back; a repeat `⌫` that empties the query does not go back, a fresh one does; `Alt` with `code: 'Digit2'` opens the second visible row; Enter with `isComposing` does nothing; a held Enter runs once.
  - `TestWebSwitchboardPollKeepsSearch`: `renderSwitchboard()` with new rows leaves the input node, its value, focus and selection, and `PAL.key`; with the highlighted row gone it falls to `best`; with the target gone, running its action toasts `<name> is gone` and calls nothing.
  - `TestWebPaletteHoldsConductor` (and a case in `webconductor_test.mjs`): with `q` non-empty `conductTick` moves nothing; once cleared it does.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'TestWebPalette|TestWebSwitchboard'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The input is a permanent child of the search line built in `swBuild`, placeholder `type to search sessions and actions`. `onShortcut` on the switchboard focuses it on a printable key and lets the browser insert the character; it does nothing while a sheet or dialog is open. The actions block sits under the list, outside its scroller, five rows tall, scrolling to the highlight. A click on an action runs it; a session row keeps click to select, double click to open. Preview follows the highlighted session.
- [ ] **Step 4: Rewrite help and footer.** `SW_FOOTER` becomes `type to search · ↑↓ select · enter open/run · space conduct/standby · esc back · n new · ? keys`, with `space`, `n` and `?` clickable. Help on the switchboard lists the spec's movement keys, then each action with its letter as `letter + enter`, generated from `paletteActions`.
- [ ] **Step 5: Run** `go test ./cmd/ondeck-head -run 'TestWeb|TestRemoteHelp'`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(remote): the web switchboard is the palette`.

### Task 5: ⌘K over an open session

**Files:**
- Modify: `webremote.html` (palette dialog markup, CSS, handlers; `onShortcut`; `SV_FOOTER`; `render`)
- Test: `webremotepalette_page_test.go`, `webremote_keys_test.go`

**Interfaces:**
- Consumes: `WebPalette`, `paletteActions(s, 'session')`, `shouldTick`'s `hold`.
- Produces: `openPalette()`, `closePalette()`, `paletteOpen() -> boolean`; `<div id="palette" role="dialog" aria-modal="true" aria-label="Command palette" class="hidden">` holding an input (`role="combobox"`, `aria-activedescendant`) and a `role="listbox"`.

- [ ] **Step 1: Write the failing tests** `TestWebSessionPalette`:
  - `⌘K`, `Ctrl+K` and `⌘F` open it with the view, `S.current` and the draft unchanged, from the message box too; the same chord or `Esc` closes it and puts focus back where it was;
  - with no query: this session's actions, then the other sessions, never the current one;
  - Enter on an action closes it first, then runs once; an action that opens a dialog leaves that dialog open;
  - Enter on a session with a draft toasts `Send or clear your draft first; it holds this session` and stays; with none it opens the session;
  - single keys and `1-9` do nothing while it is open; `conductTick` moves nothing;
  - it does not open over a sheet, a confirm dialog or before sign-in;
  - narrowing the window below 1200px closes it; the session leaving the list closes it;
  - on the switchboard the chords focus the search line instead.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run TestWebSessionPalette`. Expected: FAIL.
- [ ] **Step 3: Implement.** Centred near the top, `min(640px, 92vw)` wide, at most `60vh`, over a dimmed page, in the `--sw-*` colours. Each action row shows its key at the right as `<kbd>`. `SV_FOOTER` starts `⌘K palette · ? keys · …`, and `⌘K palette` is clickable; update `webFooterKeys` to accept the chord.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'TestWeb|TestRemoteHelp'`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(remote): a command palette over the open session`.

### Task 6: README and screenshots

**Files:**
- Modify: `README.md` (the phone remote's "The header", "With the keyboard up", "On a wide screen", and the `/` and one-key mentions near them), `docs/screenshots/remote-desktop.png`, `remote-desktop-light.png`, `remote-phone.png`, `remote-phone-light.png`

- [ ] **Step 1: Rewrite those sections** to the spec: the rail, the 110-character prose, the search line and its keys, `⌘K`, the second header line. Remove the sentence saying the web switchboard keeps the one-key shortcuts.
- [ ] **Step 2: Retake the four screenshots** from the preview server at the sizes the current files have, showing suggestions in the rail and a phone session with its topic line.
- [ ] **Step 3: Check** `grep -n 'about 80' README.md` and `grep -n 'to find' README.md` show no stale claim about the web remote.
- [ ] **Step 4: Run** `go vet ./cmd/ondeck-head && go test ./cmd/ondeck-head`. Expected: PASS.
- [ ] **Step 5: Commit** `docs: the remote's rail, palette and phone header`.
