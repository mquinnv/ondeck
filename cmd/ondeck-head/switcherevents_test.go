package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSwitcherEventQuery(t *testing.T) {
	for _, c := range []struct {
		q, rest string
		ok      bool
	}{
		{"@", "", true},
		{"@bee", "bee", true},
		{"emit", "", true},
		{"em", "", true},
		{"e", "", false},
		{"event", "", true},
		{"events ci", "ci", true},
		{"emit @ci", "ci", true},
		{"Emit Bee", "bee", true},
		{"emitter", "", false},
		{"new", "", false},
	} {
		rest, ok := switcherEventQuery(c.q)
		if rest != c.rest || ok != c.ok {
			t.Errorf("%q: (%q, %v), want (%q, %v)", c.q, rest, ok, c.rest, c.ok)
		}
	}
}

// emitEvent is the command's own path: it appends and names the waiters.
func TestEmitEventShared(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "events.log")
	tm := func(args ...string) (string, error) { return "web\t1\tci-green\napi\t\tci-green\n", nil }
	now := time.UnixMilli(1_800_000_000_000)
	released, listErr, err := emitEvent(log, "ci-green", "", now, tm, t.TempDir())
	if err != nil || listErr != nil || !reflect.DeepEqual(released, []string{"web"}) {
		t.Fatalf("released %v listErr %v err %v", released, listErr, err)
	}
	if got, _ := readEventLog(log); got["ci-green"].At != now.UnixMilli() {
		t.Errorf("log %+v", got)
	}
	// A failed append is the error; nothing is listed.
	if _, _, err := emitEvent(filepath.Join(dir, "nope", "\x00"), "x", "", now, tm, ""); err == nil {
		t.Error("want an append error")
	}
	_ = os.Remove(log)
}
