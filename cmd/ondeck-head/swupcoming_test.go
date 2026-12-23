package main

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

var upBase = time.Unix(1_800_000_000, 0)

func upDeferred(name string, at time.Time) swSession {
	s := withDefer(fam(name, 0, "", 0))
	s.DeferEvent = untilEvent(at, upBase).Name
	return s
}

func upLimited(at time.Time) string {
	return limitedPublishPrefix + strconv.FormatInt(at.Unix(), 10)
}

func upGroups(ss []swSession) []swGroup {
	var out []swGroup
	for _, s := range ss {
		out = append(out, s.FamilyGroup)
	}
	return out
}

func upLabels(ss []swSession) []string {
	var out []string
	for i := range ss {
		out = append(out, swDividerAt(ss, i))
	}
	return out
}

func TestReturnAt(t *testing.T) {
	at := upBase.Add(2 * time.Hour)
	timed := upDeferred("timed", at)
	notDeferred := timed
	notDeferred.Deferred = false
	closing := timed
	closing.Closing = "asked"
	named := withDefer(swSession{DeferEvent: "pr-merged"})
	textOnly := withDefer(swSession{DeferReason: "until 3:30 PM"})

	for _, c := range []struct {
		name string
		sess swSession
		ok   bool
	}{
		{"deferred with a time event", timed, true},
		{"deferred with a named event", named, false},
		{"time only in the blocker text", textOnly, false},
		{"not deferred", notDeferred, false},
		{"closing", closing, false},
		{"limited with a reset", swSession{State: upLimited(at)}, true},
		{"limited without a reset", swSession{State: "Limited:0"}, false},
		{"deferred and limited, no event", withDefer(swSession{State: upLimited(at)}), true},
	} {
		got, ok := swReturnAt(c.sess)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}
		if c.ok && !got.Equal(at) {
			t.Errorf("%s: at = %v, want %v", c.name, got, at)
		}
		if !c.ok && !got.IsZero() {
			t.Errorf("%s: at = %v, want zero", c.name, got)
		}
	}
}

func TestArrangeUpcomingSoonestFirst(t *testing.T) {
	closing := fam("closing", 0, "", 0)
	closing.Closing = "asked"
	got := swArrangeFamilies([]swSession{
		upDeferred("later", upBase.Add(5*time.Hour)),
		withDefer(fam("free", 0, "", 0)),
		fam("live", 0, "", 0),
		upDeferred("soon", upBase.Add(time.Hour)),
		closing,
	})
	want := []string{"live", "closing", "soon", "later", "free"}
	if !slices.Equal(famNames(got), want) {
		t.Errorf("order = %v, want %v", famNames(got), want)
	}
}

func TestArrangeUpcomingFamily(t *testing.T) {
	child := upDeferred("child", upBase.Add(2*time.Hour))
	child.Parent, child.ParentCreated = "parent", 10
	in := []swSession{
		upDeferred("lone", upBase.Add(3*time.Hour)),
		withDefer(fam("parent", 10, "", 0)),
		child,
	}

	got := swArrangeFamilies(in)
	if want := []string{"parent", "child", "lone"}; !slices.Equal(famNames(got), want) {
		t.Errorf("order = %v, want %v", famNames(got), want)
	}
	if want := []swGroup{swGroupUpcoming, swGroupUpcoming, swGroupUpcoming}; !slices.Equal(upGroups(got), want) {
		t.Errorf("groups = %v, want %v", upGroups(got), want)
	}

	in[1].Deferred = false
	got = swArrangeFamilies(in)
	if want := []string{"parent", "child", "lone"}; !slices.Equal(famNames(got), want) {
		t.Errorf("active parent: order = %v, want %v", famNames(got), want)
	}
	if want := []swGroup{swGroupActive, swGroupActive, swGroupUpcoming}; !slices.Equal(upGroups(got), want) {
		t.Errorf("active parent: groups = %v, want %v", upGroups(got), want)
	}
}

func TestUpcomingSleeperSortsWithLive(t *testing.T) {
	snap := swSnapshot{Sessions: []swSession{withDefer(fam("live", 0, "", 0))}}
	snap = swAttachDeferEvents(snap, []liveDefer{
		{name: "live", mark: deferOnValue, event: untilEvent(upBase.Add(3*time.Hour), upBase).Name},
	})
	rec := sleepRecord{}
	rec.SessionName = "nap"
	rec.DeferEvent = untilEvent(upBase.Add(time.Hour), upBase).Name
	out, _, _ := mergeSleepersAt(snap, []sleepRecord{rec}, nil, upBase)

	if want := []string{"nap", "live"}; !slices.Equal(famNames(out.Sessions), want) {
		t.Errorf("order = %v, want %v", famNames(out.Sessions), want)
	}
	if want := []swGroup{swGroupUpcoming, swGroupUpcoming}; !slices.Equal(upGroups(out.Sessions), want) {
		t.Errorf("groups = %v, want %v", upGroups(out.Sessions), want)
	}
}

func TestUpcomingDivider(t *testing.T) {
	active := fam("live", 0, "", 0)
	soon := upDeferred("soon", upBase.Add(time.Hour))
	free := withDefer(fam("free", 0, "", 0))

	got := upLabels(swArrangeFamilies([]swSession{active, soon, free}))
	if want := []string{"", "─ upcoming ", "─ deferred "}; !slices.Equal(got, want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
	got = upLabels(swArrangeFamilies([]swSession{soon, free}))
	if want := []string{"─ upcoming ", "─ deferred "}; !slices.Equal(got, want) {
		t.Errorf("no active rows: labels = %q, want %q", got, want)
	}
}
