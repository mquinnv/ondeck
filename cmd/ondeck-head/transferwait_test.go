package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeWaitTmux struct {
	states  []string // successive @claudemux_state reads; the last repeats
	capture string
	calls   []string
	created string
	list    string
}

func (f *fakeWaitTmux) run(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "show-options":
		s := f.states[0]
		if len(f.states) > 1 {
			f.states = f.states[1:]
		}
		return s, nil
	case "list-panes":
		return "%1\n%2", nil
	case "capture-pane":
		return f.capture, nil
	case "list-sessions":
		return f.list, nil
	case "display-message":
		return f.created, nil
	}
	return "", nil
}

type waitClock struct {
	t      time.Time
	sleeps int
}

func (c *waitClock) now() time.Time        { return c.t }
func (c *waitClock) sleep(d time.Duration) { c.sleeps++; c.t = c.t.Add(d) }

func TestWaitTransferLiveIdle(t *testing.T) {
	f := &fakeWaitTmux{states: []string{"Starting", "Starting", "Idle"}}
	c := &waitClock{t: time.Unix(1000, 0)}
	if err := waitTransferLive(f.run, "tgt", 30*time.Second, c.now, c.sleep); err != nil {
		t.Fatal(err)
	}
	if c.sleeps != 2 {
		t.Errorf("sleeps = %d, want 2", c.sleeps)
	}
}

func TestWaitTransferLiveAccountDialog(t *testing.T) {
	f := &fakeWaitTmux{states: []string{"Starting"}, capture: readFixture(t, "dialog_account.txt")}
	c := &waitClock{t: time.Unix(1000, 0)}
	err := waitTransferLive(f.run, "tgt", 30*time.Second, c.now, c.sleep)
	if !errors.Is(err, errTransferAccountDialog) {
		t.Fatalf("err = %v, want errTransferAccountDialog", err)
	}
	if c.sleeps != 0 {
		t.Errorf("sleeps = %d, want immediate", c.sleeps)
	}
}

func TestWaitTransferLiveTimeout(t *testing.T) {
	f := &fakeWaitTmux{states: []string{"Starting"}}
	c := &waitClock{t: time.Unix(1000, 0)}
	err := waitTransferLive(f.run, "tgt", 30*time.Second, c.now, c.sleep)
	if !errors.Is(err, errTransferNotLive) {
		t.Fatalf("err = %v, want errTransferNotLive", err)
	}
	if !strings.Contains(err.Error(), "Starting") {
		t.Errorf("err %q lacks last state", err)
	}
}

func TestWaitTransferLiveBlocked(t *testing.T) {
	f := &fakeWaitTmux{states: []string{"Blocked:account"}}
	c := &waitClock{t: time.Unix(1000, 0)}
	err := waitTransferLive(f.run, "tgt", 30*time.Second, c.now, c.sleep)
	if !errors.Is(err, errTransferNotLive) {
		t.Fatalf("err = %v, want errTransferNotLive", err)
	}
}

func TestWaitTransferStateCustomAccept(t *testing.T) {
	f := &fakeWaitTmux{states: []string{"Thinking", "Idle"}}
	c := &waitClock{t: time.Unix(1000, 0)}
	err := waitTransferState(f.run, "tgt", 30*time.Second, c.now, c.sleep,
		func(s string) bool { return s == "Idle" })
	if err != nil || c.sleeps != 1 {
		t.Fatalf("err = %v sleeps = %d, want nil, 1", err, c.sleeps)
	}
}

func TestRelinkDependentsUpdatesCreated(t *testing.T) {
	f := &fakeWaitTmux{
		created: "1234",
		list: "old\t\t\n" +
			"s1\t\told\n" +
			"s2\told\t\n" +
			"s3\tother\tother\n" +
			"s4\told\told\n",
	}
	if err := relinkDependents(f.run, "old", "new", "1234"); err != nil {
		t.Fatal(err)
	}
	var sets []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "set-option") {
			sets = append(sets, c)
		}
	}
	def := func(s string) string {
		return "set-option -t =" + s + ": @claudemux_defer_on new ; set-option -t =" + s +
			": @claudemux_defer_on_created 1234 ; set-option -u -t =" + s + ": @claudemux_defer_on_seen"
	}
	par := func(s string) string {
		return "set-option -t =" + s + ": @claudemux_parent new ; set-option -t =" + s +
			": @claudemux_parent_created 1234"
	}
	want := []string{def("s1"), par("s2"), def("s4"), par("s4")}
	if strings.Join(sets, "|") != strings.Join(want, "|") {
		t.Errorf("sets = %q\nwant   %q", sets, want)
	}
}
