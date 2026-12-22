package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// transferFollow takes whoever is watching a session through its transfer:
// park moves them somewhere safe before the source is killed, and land sends
// them on. Every tmux call is best effort, since one client that has since
// detached must not strand the rest.
type transferFollow struct {
	tmux   tmuxRunner
	source string
	extra  []string // follow without being on the source (the lobby's)
	moved  []string // clients park moved
	// waiting is the session each follower was left in. One found anywhere
	// else has chosen to go there, and is not pulled back.
	waiting map[string]string
	temp    string // the waiting session made when there is no lobby
	failed  bool
	// onPark is told who is about to wait, before any of them has moved, so
	// the conductor can be held off them first. May be nil.
	onPark func(clients []string)
}

func newTransferFollow(tmux tmuxRunner, source string, extra []string) *transferFollow {
	f := &transferFollow{tmux: tmux, source: source, extra: extra, waiting: map[string]string{}}
	_, at := f.clients()
	f.record(extra, at)
	return f
}

// record notes where each of clients is waiting. One the listing does not show
// gets no entry, so it is never taken to still be there.
func (f *transferFollow) record(clients []string, at map[string]string) {
	for _, c := range clients {
		if s, ok := at[c]; ok {
			f.waiting[c] = s
		}
	}
}

// clients is the list-clients output, raw for clientsOnSession and as a
// client -> session map. A failed listing is empty: nobody can be shown to be
// anywhere, so nobody gets moved.
func (f *transferFollow) clients() (listing string, at map[string]string) {
	at = map[string]string{}
	listing, err := f.tmux("list-clients", "-F", "#{client_name}\t#{client_session}")
	if err != nil {
		warnLogf("transfer %s: list-clients: %v", f.source, err)
		return "", at
	}
	for _, line := range strings.Split(listing, "\n") {
		if c, s, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			at[c] = s
		}
	}
	return listing, at
}

// withExtras is clients plus the extras not already among them.
func (f *transferFollow) withExtras(clients []string) []string {
	all := slices.Clone(clients)
	for _, c := range f.extra {
		if !slices.Contains(all, c) {
			all = append(all, c)
		}
	}
	return all
}

func (f *transferFollow) park() {
	listing, _ := f.clients()
	watching := clientsOnSession(listing, f.source)
	if f.onPark != nil {
		f.onPark(f.withExtras(watching))
	}
	if len(watching) == 0 {
		return
	}
	wait := f.waitingSession()
	for _, c := range watching {
		if wait != "" {
			if _, err := f.tmux("switch-client", "-c", c, "-t", "="+wait); err == nil {
				f.moved = append(f.moved, c)
				continue
			}
		}
		if _, err := f.tmux("switch-client", "-c", c, "-l"); err != nil {
			warnLogf("transfer %s: could not move %s off it: %v", f.source, c, err)
			continue
		}
		f.moved = append(f.moved, c)
	}
	// Read back rather than assumed: -l does not say where it went.
	_, at := f.clients()
	f.record(f.moved, at)
}

// waitingSession is the lobby, or with none running a temporary session, so
// that killing the source does not close a terminal that only runs tmux. Its
// sleep bounds how long it outlives a transfer that died. "" when neither is
// to be had.
func (f *transferFollow) waitingSession() string {
	if _, err := f.tmux("has-session", "-t", "="+swLobbySession); err == nil {
		return swLobbySession
	}
	name := fmt.Sprintf("ondeck-moving-%d", os.Getpid())
	if _, err := f.tmux("new-session", "-d", "-s", name,
		`printf 'Moving this session. You will be switched when it is ready.\n'; exec sleep 600`); err != nil {
		warnLogf("transfer %s: new-session %s: %v", f.source, name, err)
		return ""
	}
	f.temp = name
	return name
}

// land sends the followers on to dest ("" to leave them put) and shows them
// err, if any. With failed set, dest is the source again: only the clients
// park moved go back to it, and the lobby's own stay where they are.
func (f *transferFollow) land(dest string, err error) {
	followers := f.withExtras(f.moved)
	listing, at := f.clients()
	tell := followers
	if f.failed {
		followers = f.moved
		// A refusal comes before park, so whoever is on the source now has
		// to hear of it too.
		tell = slices.Clone(f.moved)
		for _, c := range clientsOnSession(listing, f.source) {
			if !slices.Contains(tell, c) {
				tell = append(tell, c)
			}
		}
	}
	if dest != "" {
		for _, c := range followers {
			if s, ok := f.waiting[c]; !ok || s != at[c] {
				continue
			}
			if _, serr := f.tmux("switch-client", "-c", c, "-t", "="+dest); serr != nil {
				warnLogf("transfer %s: could not switch %s to %s: %v", f.source, c, dest, serr)
			}
		}
	}
	// After the switches, so the message lands where the client now is. The
	// "--" keeps one that starts with "-" from being read as a flag.
	if err != nil {
		warnLogf("transfer %s: %v", f.source, err)
		first, _, _ := strings.Cut(err.Error(), "\n")
		for _, c := range tell {
			if _, serr := f.tmux("display-message", "-c", c, "-d", "10000", "--", tmuxMessageLiteral(first)); serr != nil {
				warnLogf("transfer %s: could not show %s the error: %v", f.source, c, serr)
			}
		}
	}
	f.dropTemp()
}

// dropTemp kills the temporary session once nobody is waiting in it. A client
// still there would be detached, closing its terminal, and so it would when
// the session's sleep ran out: it gets a shell instead, which keeps the
// session for as long as they want it.
func (f *transferFollow) dropTemp() {
	if f.temp == "" {
		return
	}
	listing, err := f.tmux("list-clients", "-F", "#{client_name}\t#{client_session}")
	if err != nil {
		return
	}
	if len(clientsOnSession(listing, f.temp)) > 0 {
		if _, err := f.tmux("new-window", "-t", "="+f.temp+":"); err != nil {
			warnLogf("transfer %s: new-window in %s: %v", f.source, f.temp, err)
		}
		return
	}
	if _, err := f.tmux("kill-session", "-t", "="+f.temp); err != nil {
		warnLogf("transfer %s: kill-session %s: %v", f.source, f.temp, err)
	}
}

// tmuxMessageLiteral keeps display-message from expanding s: its text is a
// format, and goes through strftime too.
func tmuxMessageLiteral(s string) string {
	return tmuxLiteral(strings.ReplaceAll(tmuxFormatLiteral(s), "%", "%%"))
}
