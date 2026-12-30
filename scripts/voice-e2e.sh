#!/usr/bin/env bash
# End-to-end check of the voice conductor's routes and `ondeck-head voice`,
# against the real lobby built from this checkout and a few throwaway
# sessions on a private tmux server. Never touches your own tmux server,
# lobby, config or sessions.
#
#   scripts/voice-e2e.sh
#
# Isolation (the same scheme as scripts/demo):
# - everything lives in a fresh mktemp dir carrying a marker file; the exit
#   trap kills only this script's tmux server and deletes only that dir;
# - every process runs under `env -i` with HOME, XDG_CONFIG_HOME and
#   TMUX_TMPDIR inside it, and a PATH of refusing shims (claude, gh, op, ...),
#   the built binaries and /usr/bin:/bin;
# - tmux always runs as `tmux -L ondeck-voice-test` under that private
#   TMUX_TMPDIR, so even the socket name cannot collide with a real server.
#   The terminal voice moves around is a tmux client in a pane of a second
#   private server, `ondeck-voice-screen`;
# - the lobby's web server binds 127.0.0.1 on a free port, with a test token;
#   summaries are off, so no model is called.
#
# The sessions: alpha asks a question (AskUserQuestion), bravo wants to run
# `go test ./...`, charlie wants to run `npx prisma migrate deploy`, delta is
# idle. Their `claude` panes run scripts/voice-e2e/fakeclaude, and their heads
# are scripts/demo/fakeproc with the head's state published by hand.
#
# The second half is what voice does once he has said yes. A fake conductor
# session has a transcript this script writes, so it can say things for him,
# and `ondeck` is a stub that starts a fake session.
#
# The last part is the phone's conductor screen: its messages go through the
# phone remote's own routes, the fake conductor writes them to its transcript,
# and `tailscale` is a stub that names an invented node. Takes about a minute
# after the build; a watchdog ends it after RUN_MAX seconds.

set -euo pipefail

REPO=$(cd "$(dirname "$0")/.." && pwd)
SOCK=ondeck-voice-test
SCREEN_SOCK=ondeck-voice-screen
RUN_MAX=150
TOKEN=voicetest0000000000000000000000
MARKER=.ondeck-voice-e2e

# /tmp, not $TMPDIR: a tmux socket path must stay under ~100 bytes.
ROOT=$(mktemp -d /tmp/ondeck-voice-e2e.XXXXXX)
ROOT=$(cd "$ROOT" && pwd -P)
: >"$ROOT/$MARKER"
HOME_DIR=$ROOT/home
BIN=$ROOT/bin
FAKE=$ROOT/fake
SHIMS=$ROOT/shims
TMUX_DIR=$ROOT/tmux
mkdir -p "$HOME_DIR/.claude" "$HOME_DIR/.config/ondeck" "$BIN" "$FAKE" "$SHIMS" "$HOME_DIR/project" \
	"$HOME_DIR/projects/widget/.git" "$HOME_DIR/projects/one/twin" "$HOME_DIR/projects/two/twin"
mkdir -m 700 "$TMUX_DIR"

REAL_TMUX=$(command -v tmux)

# e runs a command in the test environment and nothing else.
e() {
	env -i \
		HOME="$HOME_DIR" USER=voicetest LOGNAME=voicetest SHELL=/bin/sh \
		PATH="$SHIMS:$BIN:/usr/bin:/bin:/usr/sbin:/sbin" \
		LANG=en_US.UTF-8 LC_ALL=en_US.UTF-8 TERM=xterm-256color \
		XDG_CONFIG_HOME="$HOME_DIR/.config" \
		ONDECK_ENV="$HOME_DIR/.config/ondeck/env" \
		ONDECK_REMOTE_TOKEN="$TOKEN" \
		ONDECK_CLAUDE_BIN="$SHIMS/claude" \
		ANTHROPIC_API_KEY= ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
		TMUX_TMPDIR="$TMUX_DIR" \
		"$@"
}
t() { e "$BIN/tmux" -L "$SOCK" "$@"; }
voice() { e "$BIN/ondeck-head" voice "$@"; }
# screen_t is tmux on the server that holds his terminal.
screen_t() { e "$BIN/tmux" -L "$SCREEN_SOCK" "$@"; }
kill_servers() {
	screen_t kill-server 2>/dev/null || true
	t kill-server 2>/dev/null || true
}

# wipe ends everything this script started and deletes its directory.
wipe() {
	kill_servers
	if [ -f "$ROOT/$MARKER" ]; then
		# A process that is just ending can still write a file.
		rm -rf "$ROOT" 2>/dev/null || { sleep 1; rm -rf "$ROOT"; }
	fi
}

WATCHDOG=
cleanup() {
	local rc=$?
	trap - EXIT INT TERM
	[ -z "$WATCHDOG" ] || kill "$WATCHDOG" 2>/dev/null || true
	wipe
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

pass=0
ok() { pass=$((pass + 1)); printf 'ok   %s\n' "$1"; }
fail() {
	printf 'FAIL %s\n' "$1"
	if [ $# -gt 1 ]; then printf '%s\n' "$2" | sed 's/^/     | /'; fi
	echo "     lobby pane:"
	t capture-pane -p -t "=switchboard:" 2>/dev/null | sed 's/^/     | /' || true
	exit 1
}
# field prints the rest of the first line of $1 that starts with $2.
field() { sed -n "/^$2 /{s/^$2 //p;q;}" <<<"$1"; }

# ---------------------------------------------------------------- build

echo "voice-e2e: building into $BIN"
(cd "$REPO" && CGO_ENABLED=0 go build -o "$BIN/ondeck-head" ./cmd/ondeck-head)
(cd "$REPO" && CGO_ENABLED=0 go build -o "$FAKE/ondeck-head" ./scripts/demo/fakeproc)
(cd "$REPO" && CGO_ENABLED=0 go build -o "$FAKE/claude" ./scripts/voice-e2e/fakeclaude)
ln -s "$REAL_TMUX" "$BIN/tmux"

for name in claude gh security claudemux op zoxide osascript open; do
	# shellcheck disable=SC2016 # $0 is for the shim to expand
	printf '#!/bin/sh\necho "voice-e2e: $0 is disabled" >&2\nexit 1\n' >"$SHIMS/$name"
	chmod 755 "$SHIMS/$name"
done

# The node the lobby believes it runs on.
cat >"$SHIMS/tailscale" <<'EOF'
#!/bin/sh
[ "$*" = "status --json" ] || { echo "voice-e2e: tailscale $* is disabled" >&2; exit 1; }
echo '{"MagicDNSSuffix":"tailnet.example","Self":{"DNSName":"my-mac.tailnet.example.","TailscaleIPs":["100.64.0.7","fd7a:115c:a1e0::7"]}}'
EOF
chmod 755 "$SHIMS/tailscale"

# The launcher: a session with a fake head and an idle fake claude, in the
# directory given last. Its arguments are kept for the checks. -N: it must
# never start a server, since the cleanup may have just ended this one.
cat >"$SHIMS/ondeck" <<EOF
#!/bin/sh
set -e
echo "\$*" >>"$ROOT/launches"
for dir; do :; done
name=\$(basename "\$dir")-1
tmux -N -L "$SOCK" new-session -d -s "\$name" -x 120 -y 40 -c "\$dir" "exec '$FAKE/ondeck-head'"
tmux -L "$SOCK" split-window -v -t "=\$name:" -l 36 -c "\$dir" "exec '$FAKE/claude' '$SOCK' '\$name' idle"
tmux -L "$SOCK" set-option -t "=\$name:" @claudemux_state Idle
tmux -L "$SOCK" set-option -t "=\$name:" @claudemux_state_since "\$(date +%s)"
echo "\$name"
EOF
chmod 755 "$SHIMS/ondeck"

# A free loopback port for the lobby's web server.
PORT=
for p in $(seq 47600 47699); do
	if ! nc -z 127.0.0.1 "$p" 2>/dev/null; then PORT=$p; break; fi
done
[ -n "$PORT" ] || fail "no free port in 47600-47699"

cat >"$HOME_DIR/.config/ondeck/config.yml" <<EOF
# voice-e2e config: loopback only, no model calls.
summary:
  enabled: false
web:
  listen: 127.0.0.1:$PORT
  control: true
remote:
  enabled: true
launch:
  project_dirs:
    - $HOME_DIR/projects
EOF
: >"$HOME_DIR/.config/ondeck/env"
echo '{}' >"$HOME_DIR/.claude/settings.json"
echo '{}' >"$HOME_DIR/.claude.json"

cat >"$ROOT/tmux.conf" <<'EOF'
set -g status off
set -g remain-on-exit off
set -g escape-time 0
setw -g automatic-rename off
EOF

# From here on nothing may hang. Without the servers every command ends soon,
# and then this shell sees the signal. If this shell was killed outright, the
# watchdog cleans up in its place.
(
	for _ in $(seq "$RUN_MAX"); do
		sleep 1
		kill -0 $$ 2>/dev/null || { wipe; exit 0; }
	done
	echo "voice-e2e: not done after $RUN_MAX seconds, stopping" >&2
	kill -TERM $$
	kill_servers
) >/dev/null &
WATCHDOG=$!

# ---------------------------------------------------------------- fleet

now=$(date +%s)
# session KIND AGE [COMMAND]: a head pane on top, the fake claude below.
# AGE is how long ago it started waiting: the queue serves oldest first.
session() {
	local name=$1 kind=$2 age=$3 cmd=${4:-}
	local first=()
	[ "$name" = alpha ] && first=(-f "$ROOT/tmux.conf")
	t ${first[@]+"${first[@]}"} new-session -d -s "$name" -x 120 -y 40 -c "$HOME_DIR/project" "exec '$FAKE/ondeck-head'"
	local head
	head=$(t display-message -p -t "=$name:" '#{pane_id}')
	# shellcheck disable=SC2016 # tmux's shell expands nothing here; the quotes are for it
	t split-window -v -t "$head" -l 36 -c "$HOME_DIR/project" \
		"exec '$FAKE/claude' '$SOCK' '$name' $kind ${cmd:+'$cmd'}"
	t set-option -t "=$name:" @claudemux_state "$5"
	t set-option -t "=$name:" @claudemux_state_since $((now - age))
	t rename-window -t "=$name:" "$name"
}
session alpha ask 400 "" Asking
session bravo permit 300 "go test ./..." Awaiting
session charlie permit 200 "npx prisma migrate deploy" Awaiting
session delta idle 100 "" Idle

t new-session -d -s switchboard -x 160 -y 45 -c "$HOME_DIR" "exec '$BIN/ondeck-head' switchboard"
echo "voice-e2e: tmux -L $SOCK up, lobby on 127.0.0.1:$PORT"

# Wait for the lobby's web server and its first look at the fleet.
out=
for _ in $(seq 1 60); do
	if out=$(voice next 2>&1) && grep -q '^SESSION alpha' <<<"$out"; then break; fi
	sleep 0.5
done
grep -q '^SESSION alpha' <<<"$out" || fail "lobby up, next is alpha" "$out"

# ---------------------------------------------------------------- checks

echo "--- voice next"
printf '%s\n' "$out"
[ "$(field "$out" KIND)" = ask ] || fail "alpha is a question" "$out"
grep -q '^OPTION key:1 option one: Redis$' <<<"$out" || fail "alpha offers Redis as option one" "$out"
ok "next: alpha, the question, oldest first"

handle=$(field "$out" HANDLE)
res=$(voice answer "${handle% *}" "${handle#* }" key:1 2>&1) || fail "answer alpha option one" "$res"
[ "$res" = SENT ] || fail "answer alpha says SENT" "$res"
ok "answer alpha option one: $res"

sleep 1
out=$(voice next 2>&1) || fail "next after alpha" "$out"
echo "--- voice next"
printf '%s\n' "$out"
[ "$(field "$out" SESSION | cut -d' ' -f1)" = bravo ] || fail "next is bravo" "$out"
[ "$(field "$out" KIND)" = permit ] || fail "bravo is a permit" "$out"
grep -q 'go test' <<<"$out" || fail "bravo shows its command" "$out"
grep -q '^OPTION key:1 option one: Yes$' <<<"$out" || fail "bravo offers a plain Yes" "$out"
grep -qiE 'always allow|auto mode' <<<"$out" && fail "bravo hides the broad rows" "$out"
ok "next: bravo, the go test permit, broad rows hidden"

handle=$(field "$out" HANDLE)
res=$(voice answer "${handle% *}" "${handle#* }" key:1 2>&1) || fail "answer bravo Yes" "$res"
[ "$res" = SENT ] || fail "answer bravo says SENT" "$res"
ok "answer bravo Yes: $res"

sleep 1
out=$(voice next 2>&1) || fail "next after bravo" "$out"
echo "--- voice next"
printf '%s\n' "$out"
[ "$(field "$out" SESSION | cut -d' ' -f1)" = delta ] || fail "next skips charlie for delta" "$out"
[ "$(field "$out" KIND)" = idle ] || fail "delta is idle" "$out"
grep -q '^DESK charlie (charlie): needs the desk: a database migration$' <<<"$out" || fail "charlie reported as desk-only" "$out"
ok "next: delta, with charlie (prisma migrate) moved to the desk"

prio=$(t show-option -qv -t "=charlie:" @claudemux_priority)
[ "$prio" = 1 ] || fail "charlie has priority set" "@claudemux_priority=$prio"
mark=$(t show-option -qv -t "=charlie:" @claudemux_voice_desk)
[ -n "$mark" ] || fail "charlie carries voice's own mark" "@claudemux_voice_desk is unset"
ok "charlie has priority set (leads the desk's queue), marked as voice's ($mark)"
cpane=$(t list-panes -t "=charlie:" -F '#{pane_current_command} #{pane_id}' | awk '$1=="claude"{print $2}')
grep -q 'Do you want to proceed?' <<<"$(t capture-pane -p -t "$cpane")" || fail "charlie's dialog untouched"
ok "charlie's dialog is still on screen, unanswered"

res=$(voice answer charlie x key:1 2>&1) && fail "answering charlie by voice is refused" "$res"
grep -q 'refused' <<<"$res" || fail "answering charlie by voice is refused" "$res"
ok "answer charlie by voice: $res"

handle=$(field "$out" HANDLE)
text="Yes, open the draft PR"
res=$(voice say "${handle% *}" "${handle#* }" "$text" 2>&1) || fail "say to delta" "$res"
[ "$res" = SENT ] || fail "say to delta says SENT" "$res"
ok "say to delta: $res"

sleep 1
dpane=$(t list-panes -t "=delta:" -F '#{pane_current_command} #{pane_id}' | awk '$1=="claude"{print $2}')
cap=$(t capture-pane -p -t "$dpane")
grep -qF "❯ $text" <<<"$cap" || fail "delta's pane shows the text" "$cap"
ok "delta's pane shows \"$text\""

out=$(voice next 2>&1) || fail "final next" "$out"
echo "--- voice next"
printf '%s\n' "$out"
grep -q '^NOTHING WAITING, [0-9]* working, 1 at the desk$' <<<"$out" || fail "nothing left for voice, one at the desk" "$out"
grep -q '^DESK charlie (charlie): needs the desk: a database migration$' <<<"$out" || fail "charlie still listed at the desk" "$out"
ok "next: nothing waiting for voice; charlie still listed at the desk"

# Charlie is answered at the desk: its waiting episode ends, and voice takes
# back the priority it set.
t set-option -t "=charlie:" @claudemux_state Working
t set-option -t "=charlie:" @claudemux_state_since "$(date +%s)"
for _ in $(seq 1 30); do
	out=$(voice next 2>&1) || true
	if grep -q ', 0 at the desk$' <<<"$out" && [ -z "$(t show-option -qv -t "=charlie:" @claudemux_priority)" ]; then break; fi
	sleep 0.5
done
echo "--- voice next"
printf '%s\n' "$out"
grep -q ', 0 at the desk$' <<<"$out" || fail "charlie left the desk" "$out"
grep -q '^DESK' <<<"$out" && fail "no DESK line once charlie moved on" "$out"
prio=$(t show-option -qv -t "=charlie:" @claudemux_priority)
mark=$(t show-option -qv -t "=charlie:" @claudemux_voice_desk)
[ -z "$prio$mark" ] || fail "voice cleared its priority on charlie" "@claudemux_priority=$prio @claudemux_voice_desk=$mark"
ok "charlie answered at the desk: off the desk list, voice's priority cleared"

# ---------------------------------------------------------------- his screen

# claude_pane prints the pane a session's fake claude runs in.
claude_pane() { t list-panes -t "=$1:" -F '#{pane_current_command} #{pane_id}' | awk '$1=="claude"{print $2}'; }
# on_screen prints the session his terminal shows.
on_screen() { t list-clients -F '#{client_session}'; }
# until_ok runs a command every quarter second until it succeeds, for up to
# ten seconds.
until_ok() {
	for _ in $(seq 40); do
		if "$@"; then return 0; fi
		sleep 0.25
	done
	return 1
}
# refused checks that a voice command fails with exactly this refusal.
refused() {
	local want=$1 out rc=0
	shift
	out=$(voice "$@" 2>&1) || rc=$?
	[ "$rc" = 1 ] || fail "voice $* exits 1" "exit $rc: $out"
	grep -qxF "ondeck voice: refused ($want)" <<<"$out" || fail "voice $* is refused ($want)" "$out"
}

# The conductor: marked as one, with a pane map and a transcript to speak in.
SAID=$HOME_DIR/.claude/projects/-voice/voicecall.jsonl
mkdir -p "$(dirname "$SAID")" "$HOME_DIR/.claude/claudemux/panes"
: >"$SAID"
session voice idle 0 "$SAID" Idle
t set-option -t "=voice:" @claudemux_voice 1
vpane=$(claude_pane voice)
printf '{"session_id":"voicecall","transcript_path":"%s","cwd":"%s"}\n' "$SAID" "$HOME_DIR/project" \
	>"$HOME_DIR/.claude/claudemux/panes/${vpane#%}.json"
conductor_listed() { grep -q '^SESSION voice ' <<<"$(voice list 2>/dev/null)"; }
until_ok conductor_listed || fail "the lobby lists the conductor"

refused no_screen screen alpha
ok "screen with no terminal attached: refused (no_screen)"

screen_t -f "$ROOT/tmux.conf" new-session -d -s desk -x 160 -y 45 \
	"exec env -u TMUX '$BIN/tmux' -L '$SOCK' attach-session -t '=switchboard'"
attached() { [ "$(on_screen)" = switchboard ]; }
until_ok attached || fail "his terminal shows the lobby" "$(on_screen)"
refused gone screen alph
[ "$(on_screen)" = switchboard ] || fail "a refused screen moves nothing" "$(on_screen)"
ok "screen of a name that only begins one: refused (gone), nothing moved"

# alpha is working, so without the hold the conductor would take him to the
# next waiting session at once. The release below shows that it does.
# Tried until the lobby's next poll has seen the terminal.
screen_seen() { res=$(voice screen alpha 2>&1) || [ "$res" != "ondeck voice: refused (no_screen)" ]; }
until_ok screen_seen || fail "the lobby sees his terminal" "$res"
[ "$res" = "HELD alpha" ] || fail "screen alpha says HELD alpha" "$res"
[ "$(on_screen)" = alpha ] || fail "his terminal is on alpha" "$(on_screen)"
ok "screen alpha: $res, and his terminal shows it"
t set-option -t "=bravo:" @claudemux_state Idle
t set-option -t "=bravo:" @claudemux_state_since "$(date +%s)"
held_at=$SECONDS # checked below, after the tmux part has given it time

# ---------------------------------------------------------------- tmux

out=$(voice look list-sessions 2>&1) || fail "look list-sessions" "$out"
grep -q '^| alpha: ' <<<"$out" || fail "look lists alpha behind a bar" "$out"
refused needs_yes look kill-session -t alpha
refused needs_yes look list-sessions -F '#{session_name}'
ok "look: reads without a yes, and refuses the rest (needs_yes)"

# say_so SECONDS_AGO TEXT: he says TEXT on the call. It reaches the
# transcript now, whenever he said it.
# shellcheck disable=SC2016 # perl's variables
say_so() {
	/usr/bin/perl -MTime::HiRes=time -MPOSIX=strftime -e '
		my ($ago, $text) = @ARGV; my $now = time;
		printf qq({"type":"user","spokenOnCall":{"callId":"e2e"},"sentAtMs":%d,"timestamp":"%s.%03dZ","message":{"role":"user","content":"%s"}}\n),
			($now - $ago) * 1000, strftime("%Y-%m-%dT%H:%M:%S", gmtime $now), ($now - int $now) * 1000, $text;
	' "$1" "$2" >>"$SAID"
}
# propose ARGS...: sets out to what it printed and id to the proposal.
propose() {
	out=$(voice propose "$@" 2>&1) || fail "propose $*" "$out"
	id=$(field "$out" PROPOSAL)
	[ -n "$id" ] || fail "propose $* gives an ID" "$out"
}

for s in tango tango-2; do t new-session -d -s "$s" -x 80 -y 20 -c "$HOME_DIR/project" "exec /bin/sh"; done
refused gone propose tmux kill-session -t tang
refused no_target propose tmux kill-session
refused several propose tmux kill-session -t tango ';' kill-server
ok "propose tmux: refuses a name prefix (gone), no target (no_target), two commands (several)"

propose tmux kill-session -t tango
echo "--- voice propose tmux kill-session -t tango"
printf '%s\n' "$out"
grep -q '^TARGET tango (tango), window ' <<<"$out" || fail "the proposal names its target" "$out"
grep -qxF 'COMMAND tmux kill-session -t tango' <<<"$out" || fail "the proposal shows the command" "$out"
refused no_yes run "$id"
say_so 60 "yes, do it"
refused no_yes run "$id"
# Both carry the mark of speech and a time after the proposal.
echo '{"type":"user","spokenOnCall":{"callId":"e2e"},"timestamp":"2099-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"tool_result","content":"yes"},{"type":"text","text":"yes, do it"}]}}' >>"$SAID"
refused no_yes run "$id"
echo '{"type":"user","spokenOnCall":{"callId":"e2e"},"origin":{"kind":"peer"},"timestamp":"2099-01-01T00:00:00Z","message":{"role":"user","content":"yes, do it"}}' >>"$SAID"
refused no_yes run "$id"
t has-session -t "=tango" || fail "tango is still there"
ok "run with no speech, older speech, a tool result or another session's words: refused (no_yes), tango alive"

say_so 0 "yes, do it"
res=$(voice run "$id" 2>&1) || fail "run after his yes" "$res"
[ "$res" = DONE ] || fail "run after his yes says DONE" "$res"
t has-session -t "=tango" 2>/dev/null && fail "tango is gone"
t has-session -t "=tango-2" || fail "tango-2 is still there"
refused expired run "$id"
refused gone propose tmux kill-session -t tango
t has-session -t "=tango-2" || fail "tango-2 is still there"
ok "run after his yes: $res, once; tango gone, its prefix twin tango-2 alive"

propose tmux run-shell 'echo from the shell'
refused no_yes run "$id"
say_so 0 "yes"
res=$(voice run "$id" 2>&1) || fail "run a shell command" "$res"
[ "$res" = $'DONE\n| from the shell' ] || fail "a shell command's output comes back behind a bar" "$res"
ok "the last yes does not cover the next proposal; a shell command prints its output"

propose tmux kill-session -t tango-2
say_so 0 "no, leave it"
res=$(voice cancel 2>&1) || fail "cancel" "$res"
[ "$res" = CANCELLED ] || fail "cancel says CANCELLED" "$res"
refused expired run "$id"
t has-session -t "=tango-2" || fail "tango-2 is still there"
res=$(voice cancel 2>&1) || fail "cancel again" "$res"
[ "$res" = "NOTHING PROPOSED" ] || fail "cancel again says NOTHING PROPOSED" "$res"
ok "cancel after his no: run is refused (expired), tango-2 alive; again: $res"

# Charlie still shows the migration prompt that answer leaves to the desk.
propose tmux send-keys -t "$cpane" 1
echo "--- voice propose tmux send-keys -t $cpane 1"
printf '%s\n' "$out"
grep -q '^WARN charlie shows a permission prompt: .*prisma migrate deploy' <<<"$out" || fail "the proposal warns of the prompt" "$out"
say_so 0 "yes, press one"
res=$(voice run "$id" 2>&1) || fail "press the key" "$res"
[ "$res" = DONE ] || fail "press the key says DONE" "$res"
answered() { grep -q 'Answer received' <<<"$(t capture-pane -p -t "$cpane")"; }
until_ok answered || fail "charlie's prompt was answered" "$(t capture-pane -p -t "$cpane")"
ok "a desk-only permission prompt, answered by its own proposal"

# ---------------------------------------------------------------- standing permission

# Echo, not alpha or bravo: the hold below needs those as they are. Its turn
# has ended with a monitor running.
session echo idle 0 "" Background:1
epane=$(claude_pane echo)
echo_seen() { out=$(voice show echo 2>&1) && grep -q '^NOTE idle, one background task running$' <<<"$out"; }
until_ok echo_seen || fail "echo is idle with a task running" "$out"
handle=$(field "$out" HANDLE)
res=$(voice say "${handle% *}" "${handle#* }" "Keep watching" 2>&1) || fail "say to echo" "$res"
[ "$res" = SENT ] || fail "say to echo says SENT" "$res"
echo_shows() { grep -qF "❯ $1" <<<"$(t capture-pane -p -t "$epane")"; }
until_ok echo_shows "Keep watching" || fail "echo got the message" "$(t capture-pane -p -t "$epane")"
ok "say to a session with only a background task running: $res"

propose allow echo 2h
echo "--- voice propose allow echo 2h"
printf '%s\n' "$out"
refused no_yes run "$id"
[ "$(voice allowed)" = "NOTHING ALLOWED" ] || fail "nothing is allowed before his yes" "$(voice allowed)"
say_so 0 "yes, until then"
res=$(voice run "$id" 2>&1) || fail "allow echo" "$res"
grep -q '^ALLOWED: echo until ' <<<"$res" || fail "allow echo says ALLOWED" "$res"
grep -q '^ALLOWED echo (echo) until ' <<<"$(voice allowed)" || fail "allowed lists echo" "$(voice allowed)"
for text in "first of two" "second of two"; do
	propose tmux send-keys -t "$epane" "$text" Enter
	grep -q '^STANDING ' <<<"$out" || fail "the permission covers a message to echo" "$out"
	res=$(voice run "$id" 2>&1) || fail "run under the permission" "$res"
	[ "$res" = DONE ] || fail "run under the permission says DONE" "$res"
	until_ok echo_shows "$text" || fail "echo got \"$text\"" "$(t capture-pane -p -t "$epane")"
done
ok "propose allow: only after his yes; then two messages to echo with no new yes"
dpane=$(claude_pane delta)
propose tmux send-keys -t "$dpane" "not for you" Enter
refused no_yes run "$id"
propose tmux send-keys -t "$epane" /exit Enter
grep -q '^ASK ' <<<"$out" || fail "the proposal says it is not covered" "$out"
refused no_yes run "$id"
propose tmux kill-session -t echo
refused no_yes run "$id"
propose tmux send-keys -t "$epane" "one more" Enter
res=$(voice revoke echo 2>&1) || fail "revoke" "$res"
[ "$res" = WITHDRAWN ] || fail "revoke says WITHDRAWN" "$res"
refused expired run "$id"
propose tmux send-keys -t "$epane" "one more" Enter
refused no_yes run "$id"
t has-session -t "=echo" || fail "echo is still there"
ok "it does not cover another session, /exit or kill-session, and is gone once revoked"

# ---------------------------------------------------------------- the hold

while [ $((SECONDS - held_at)) -lt 5 ]; do sleep 0.25; done
grep -q '^SESSION bravo .*: waiting$' <<<"$(voice list)" || fail "bravo is waiting" "$(voice list)"
[ "$(on_screen)" = alpha ] || fail "the hold keeps him on alpha while bravo waits" "$(on_screen)"
grep -q 'held by voice on alpha' <<<"$(t capture-pane -p -t "=switchboard:")" || fail "the lobby says what is held"
ok "still on alpha after $((SECONDS - held_at)) seconds with bravo waiting; the lobby says so"
res=$(voice release 2>&1) || fail "release" "$res"
[ "$res" = RELEASED ] || fail "release says RELEASED" "$res"
moved_on() { [ "$(on_screen)" = bravo ]; }
until_ok moved_on || fail "released, he is taken to bravo" "$(on_screen)"
res=$(voice release 2>&1) || fail "release again" "$res"
[ "$res" = "NOTHING HELD" ] || fail "release again says NOTHING HELD" "$res"
ok "release: RELEASED, and he is taken on to bravo; again: $res"

# ---------------------------------------------------------------- clear

refused empty propose clear delta
t send-keys -t "$dpane" -l "half a thought"
draft_up() { grep -qF '❯ half a thought' <<<"$(t capture-pane -p -t "$dpane")"; }
until_ok draft_up || fail "delta holds a draft"
propose clear delta
echo "--- voice propose clear delta"
printf '%s\n' "$out"
grep -qxF 'DRAFT 1 lines' <<<"$out" || fail "the draft's length is read back" "$out"
grep -qxF '| half a thought' <<<"$out" || fail "the draft is read back" "$out"
say_so 0 "yes, clear it"
res=$(voice run "$id" 2>&1) || fail "clear delta" "$res"
copy=${res#CLEARED: a copy is in }
[ "$copy" != "$res" ] || fail "clear delta says CLEARED and where the copy is" "$res"
[ "$(cat "$copy")" = "half a thought" ] || fail "the copy holds the draft" "$copy"
[ "$(stat -f %Lp "$copy" 2>/dev/null || stat -c %a "$copy")" = 600 ] || fail "the copy is private" "$copy"
draft_up && fail "delta's prompt is empty"
ok "clear delta: cleared, with a private copy; an empty prompt is refused (empty)"

# ---------------------------------------------------------------- new

refused no_project propose new widge 'Fix the flaky test'
out=$(voice propose new twin 'Fix the flaky test' 2>&1) && fail "two projects of one name are refused" "$out"
grep -qF 'refused (which_project)' <<<"$out" && [ "$(grep -c '^PROJECT twin /' <<<"$out")" = 2 ] || fail "which_project lists both" "$out"
propose new WIDGET 'Fix the flaky test'
echo "--- voice propose new WIDGET"
printf '%s\n' "$out"
brief='Fix the flaky test Stop and ask before any merge, deploy or production write.'
grep -qxF "BRIEF $brief" <<<"$out" || fail "the brief is read back, with its rule" "$out"
[ ! -e "$ROOT/launches" ] || fail "a proposal launches nothing"
say_so 0 "yes, start it"
res=$(voice run "$id" 2>&1) || fail "start the new session" "$res"
[ "$res" = "STARTED widget-1, BRIEF SENT" ] || fail "the new session has its brief" "$res"
[ "$(cat "$ROOT/launches")" = "-n -d -w -- $HOME_DIR/projects/widget" ] || fail "launched once, in a worktree" "$(cat "$ROOT/launches")"
cap=$(t capture-pane -p -t "$(claude_pane widget-1)")
grep -qF "❯ $brief" <<<"$cap" || fail "the new session shows the brief" "$cap"
refused expired brief "$id"
ok "new: $res; a sent brief is not sent again (expired)"

# ---------------------------------------------------------------- the phone

# api METHOD PATH [BODY] [CURL ARGS...]: a call to the phone remote with the
# token. Sets res to the answer's body and code to its status.
bearer=$TOKEN
api() {
	local method=$1 path=$2 body=${3:-}
	shift 2
	[ $# -eq 0 ] || shift
	res=$(e /usr/bin/curl -sS -m 10 -w '\n%{http_code}' -X "$method" ${body:+-d "$body"} \
		-H "Authorization: Bearer $bearer" -H 'Content-Type: application/json' \
		"$@" "http://127.0.0.1:$PORT$path" 2>&1) || fail "$method $path" "$res"
	code=${res##*$'\n'}
	res=${res%$'\n'*}
}
# at reads the conductor as the page does: sets episode and turn.
at() {
	api GET '/api/remote/session?name=voice'
	[ "$code" = 200 ] || fail "the phone reads the conductor" "$code $res"
	IFS=$'\t' read -r episode turn < <(/usr/bin/perl -MJSON::PP -0777 -ne '
		my $s = decode_json($_)->{session}; print join("\t", $s->{episode}, $s->{turn} // ""), "\n"' <<<"$res")
}
# phone TEXT EPISODE TURN: a message as the conductor screen sends it.
phone() { api POST /api/remote/send "{\"name\":\"voice\",\"text\":\"$1\",\"episode\":\"$2\",\"turn\":\"$3\",\"phone\":true}"; }
# moved WHAT WORDS: the last message was refused because the conductor moved on.
moved() { { [ "$code" = 409 ] && grep -q '"code":"moved"' <<<"$res" && grep -qF "$2" <<<"$res"; } || fail "$1" "$code $res"; }
# reply TEXT: the conductor ends its turn with TEXT and is at its prompt.
# A second apart, since the state's time is in whole seconds.
reply() {
	sleep 1
	printf '{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"%s"}]}}\n' "$1" >>"$SAID"
	t set-option -t "=voice:" @claudemux_state_since "$(date +%s)"
	t set-option -t "=voice:" @claudemux_state Idle
}
# untouched N: N messages have been typed so far, and the prompt is empty.
untouched() {
	local cap
	cap=$(t capture-pane -p -t "$vpane")
	[ "$(typed)" = "$1" ] || fail "nothing more was typed" "$(cat "$SAID")"
	[ "$(grep '^❯' <<<"$cap" | tail -1 | sed 's/ *$//')" = "❯" ] || fail "the prompt is empty" "$cap"
}
# state_is STATE: the phone sees the conductor in STATE; at has its place then.
state_is() { at; [ "${episode%%@*}" = "$1" ]; }
# typed counts the messages that reached the conductor from the phone.
typed() { grep -c '"content":"\[phone\] ' "$SAID" || true; }

serve=(-H 'X-Forwarded-Proto: https' -H 'X-Forwarded-For: 100.64.0.9' -H 'Tailscale-User-Login: somebody@example.com')
for host in my-mac.tailnet.example my-mac.tailnet.example:7474 my-mac:7474 100.64.0.7:7474 '[fd7a:115c:a1e0::7]:7474'; do
	api GET /api/remote/queue "" -H "Host: $host" "${serve[@]}"
	[ "$code" = 200 ] || fail "the loopback listener answers for $host" "$code $res"
done
bearer=wrong-token-0000000
api GET /api/remote/queue "" -H 'Host: my-mac.tailnet.example' "${serve[@]}"
bearer=$TOKEN
[ "$code" = 401 ] || fail "a tailnet sign-in is no token" "$code $res"
for host in other-mac fleet.example.com 100.64.0.8; do
	api GET /api/remote/queue "" -H "Host: $host"
	[ "$code" = 403 ] || fail "$host is refused" "$code $res"
done
api GET / "" -H 'Host: my-mac.tailnet.example' -H 'Tailscale-Funnel-Request: ?1'
[ "$code" = 403 ] || fail "Funnel is refused" "$code $res"
ok "behind tailscale serve on loopback: this node's names and addresses pass; another short name, a public name, another address and Funnel don't; the token is still needed"

reply "Nothing is waiting."
until_ok state_is Idle || fail "the conductor is at its prompt" "$res"
[ -n "$turn" ] || fail "the phone knows which reply it shows" "$res"
early=$turn
phone "write a line to the test file" "$episode" "$turn"
[ "$code" = 200 ] || fail "a phone message is sent" "$code $res"
in_prompt() { grep -qF "❯ [phone] $1" <<<"$(t capture-pane -p -t "$vpane")"; }
until_ok in_prompt "write a line to the test file" || fail "the conductor's prompt got it, marked" "$(t capture-pane -p -t "$vpane")"
ok "a phone message reaches the conductor's prompt, marked [phone]"

until_ok state_is Thinking || fail "the conductor works" "$res"
phone "yes" "$episode" "$turn"
moved "a message while it works is refused" "still working"
untouched 1
ok "a message while it works: refused, nothing typed"

# An action that would show a second run: each one adds a line.
propose tmux run-shell "echo ran >>$ROOT/ran"
refused no_yes run "$id"
reply "That adds a line to the test file. Shall I?"
until_ok state_is Idle || fail "the read-back is there" "$res"
[ "$turn" != "$early" ] || fail "the read-back is a new turn" "$turn"
phone "yes" "$episode" "$early"
moved "a yes to the reply before the read-back is refused" "newer reply"
untouched 1
refused no_yes run "$id"
[ ! -e "$ROOT/ran" ] || fail "nothing ran yet"
ok "a yes to the reply before the read-back: refused, and nothing may run"

phone "yes, do it" "$episode" "$turn"
[ "$code" = 200 ] || fail "a yes to the read-back is sent" "$code $res"
until_ok in_prompt "yes, do it" || fail "the yes reached the prompt" "$(t capture-pane -p -t "$vpane")"
res=$(voice run "$id" 2>&1) || fail "run after the phone's yes" "$res"
[ "$res" = DONE ] || fail "run after the phone's yes says DONE" "$res"
refused expired run "$id"
ran() { [ -s "$ROOT/ran" ]; }
until_ok ran || fail "the action ran"
sleep 1
[ "$(cat "$ROOT/ran")" = ran ] || fail "the action ran once" "$(cat "$ROOT/ran")"
untouched 2
[ "$(grep -c '"promptSource":"typed"' "$SAID")" = 2 ] || fail "two messages were typed in all" "$(cat "$SAID")"
ok "a yes to the read-back: sent, the action ran exactly once, and two messages were typed in all"

echo "voice-e2e: $pass checks passed in ${SECONDS}s"
