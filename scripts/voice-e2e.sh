#!/usr/bin/env bash
# End-to-end check of the voice conductor's routes and `ondeck-head voice`,
# against the real lobby built from this checkout and four throwaway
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
#   TMUX_TMPDIR, so even the socket name cannot collide with a real server;
# - the lobby's web server binds 127.0.0.1 on a free port, with a test token;
#   summaries are off, so no model is called.
#
# The sessions: alpha asks a question (AskUserQuestion), bravo wants to run
# `go test ./...`, charlie wants to run `npx prisma migrate deploy`, delta is
# idle. Their `claude` panes run scripts/voice-e2e/fakeclaude, and their heads
# are scripts/demo/fakeproc with the head's state published by hand.

set -euo pipefail

REPO=$(cd "$(dirname "$0")/.." && pwd)
SOCK=ondeck-voice-test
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
mkdir -p "$HOME_DIR/.claude" "$HOME_DIR/.config/ondeck" "$BIN" "$FAKE" "$SHIMS" "$HOME_DIR/project"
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

cleanup() {
	local rc=$?
	t kill-server 2>/dev/null || true
	if [ -f "$ROOT/$MARKER" ]; then
		rm -rf "$ROOT"
	fi
	exit "$rc"
}
trap cleanup EXIT INT TERM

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

for name in claude gh security tailscale ondeck claudemux op zoxide osascript open; do
	# shellcheck disable=SC2016 # $0 is for the shim to expand
	printf '#!/bin/sh\necho "voice-e2e: $0 is disabled" >&2\nexit 1\n' >"$SHIMS/$name"
	chmod 755 "$SHIMS/$name"
done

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
remote:
  enabled: true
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

echo "voice-e2e: $pass checks passed"
