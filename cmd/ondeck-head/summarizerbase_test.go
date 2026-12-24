package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
)

// envFIFO is a FIFO named by ONDECK_ENV, with the process environment holding
// neither the API key nor a base URL.
type envFIFO struct {
	path string
	done chan struct{} // one per finished read
}

func testFIFO(t *testing.T) envFIFO {
	t.Helper()
	f := envFIFO{filepath.Join(t.TempDir(), "env-fifo"), make(chan struct{}, 100)}
	if err := syscall.Mkfifo(f.path, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONDECK_ENV", f.path)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	prev := envFileReadAttemptDone
	envFileReadAttemptDone = func() { f.done <- struct{}{} }
	t.Cleanup(func() { envFileReadAttemptDone = prev })
	return f
}

// serve answers one read with each of contents in turn, then goes away. It
// waits for a read to finish before the next, or both would reach one reader.
func (f envFIFO) serve(contents ...string) {
	go func() {
		for _, c := range contents {
			w, err := os.OpenFile(f.path, os.O_WRONLY, 0)
			if err != nil {
				return
			}
			_, _ = w.WriteString(c)
			_ = w.Close()
			<-f.done
		}
	}()
}

// The key and the base URL must come from the same read: read apart, the key
// could arrive, the base URL time out, and a proxy token would go to
// api.anthropic.com.
func TestSummarizerKeyAndBaseURLComeFromOneRead(t *testing.T) {
	defer envFileTimeoutForTest(300 * time.Millisecond)()
	whole := "ANTHROPIC_API_KEY=proxy-token\nANTHROPIC_BASE_URL=https://gateway.internal.example\n"
	testFIFO(t).serve(whole, whole)

	opts := summarizerEnvOptions(defaultConfig().Summary)
	if opts == nil {
		t.Fatal("no options although the file had the key and the base URL")
	}
	d := &fakeDoer{body: toolUseResponse("a", "b")}
	s := newSummarizer(defaultConfig().Summary, append(opts, option.WithHTTPClient(d))...)
	if _, err := s.Summarize(context.Background(), "", "", nil, ""); err != nil {
		t.Fatal(err)
	}
	if d.gotURL.Host != "gateway.internal.example" {
		t.Errorf("request host = %q: the proxy token went to a host nobody chose", d.gotURL.Host)
	}
}

// With the key in the environment and the file unreadable, nobody knows
// whether a base URL is configured, so there is no client yet.
func TestSummarizerUnreadableBaseURLIsAFailedAttempt(t *testing.T) {
	defer envFileTimeoutForTest(50 * time.Millisecond)()
	testFIFO(t)
	t.Setenv("ANTHROPIC_API_KEY", "proxy-token")
	if opts := summarizerEnvOptions(defaultConfig().Summary); opts != nil {
		t.Error("built a client without knowing the base URL")
	}
	// Both in the environment: the file does not matter.
	t.Setenv("ANTHROPIC_BASE_URL", "https://gateway.internal.example")
	if opts := summarizerEnvOptions(defaultConfig().Summary); len(opts) != 2 {
		t.Errorf("options = %d, want the key and the base URL from the environment", len(opts))
	}
}

// Any number of timed-out attempts on a locked FIFO leave one blocked read,
// and the attempt after the agent unlocks is answered through it.
func TestEnvFileRetriesShareOneBlockedRead(t *testing.T) {
	defer envFileTimeoutForTest(10 * time.Millisecond)()
	fifo := testFIFO(t)
	before := runtime.NumGoroutine()
	for i := 0; i < 20; i++ {
		if _, how := lookupSummarizerCreds(""); how != envUnreadable {
			t.Fatalf("attempt %d: %v, want unreadable", i, how)
		}
	}
	if grew := runtime.NumGoroutine() - before; grew > 5 {
		t.Errorf("20 attempts left %d goroutines blocked, want 1", grew)
	}
	envFileTimeout = 2 * time.Second // restored by the defer above
	fifo.serve("ANTHROPIC_API_KEY=k\n", "ANTHROPIC_API_KEY=k\n")
	if c, how := lookupSummarizerCreds(""); how != envFound || c.key != "k" || c.base != "" {
		t.Errorf("after the unlock: %+v %v", c, how)
	}
}

// What a lookup says about each kind of file.
func TestSummarizerCredsLookup(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	for _, c := range []struct {
		name, file, envKey, envBase string
		want                        summarizerCreds
		how                         envLookup
	}{
		{"no key in the file", "OTHER=1\n", "", "", summarizerCreds{}, envAbsent},
		{"base URL alone", "ANTHROPIC_BASE_URL=u\n", "", "", summarizerCreds{}, envAbsent},
		{"empty regular file", "", "", "", summarizerCreds{}, envAbsent},
		{"key alone", "ANTHROPIC_API_KEY=k\n", "", "", summarizerCreds{"k", ""}, envFound},
		{"base URL first", "ANTHROPIC_BASE_URL=u\nANTHROPIC_API_KEY=k\n", "", "", summarizerCreds{"k", "u"}, envFound},
		{"key in the environment", "ANTHROPIC_BASE_URL=u\n", "e", "", summarizerCreds{"e", "u"}, envFound},
		{"base URL in the environment", "ANTHROPIC_API_KEY=k\nANTHROPIC_BASE_URL=u\n", "", "e", summarizerCreds{"k", "e"}, envFound},
		{"key in the environment, no base URL", "OTHER=1\n", "e", "", summarizerCreds{"e", ""}, envFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ONDECK_ENV", writeEnvFile(t, c.file))
			t.Setenv("ANTHROPIC_API_KEY", c.envKey)
			t.Setenv("ANTHROPIC_BASE_URL", c.envBase)
			if got, how := lookupSummarizerCreds(""); got != c.want || how != c.how {
				t.Errorf("got %+v %v, want %+v %v", got, how, c.want, c.how)
			}
		})
	}
	t.Run("contended FIFO that only ever answers empty", func(t *testing.T) {
		prev := envFileRetryDelays
		envFileRetryDelays = nil
		defer func() { envFileRetryDelays = prev }()
		testFIFO(t).serve("")
		if _, how := lookupSummarizerCreds(""); how != envUnreadable {
			t.Errorf("empty answer = %v, want unreadable", how)
		}
	})
}

// Two readers that have a FIFO open during one write share its bytes, so a
// read can reach the end with only part of the file. One that has the key but
// not the base URL, or half of the URL, must not be believed.
func TestSummarizerDoesNotBelieveAPartialFIFORead(t *testing.T) {
	defer envFileTimeoutForTest(300 * time.Millisecond)()
	const key, base = "ANTHROPIC_API_KEY=proxy-token\n", "ANTHROPIC_BASE_URL=https://gateway.internal.example\n"
	want := summarizerCreds{"proxy-token", "https://gateway.internal.example"}
	for _, c := range []struct {
		name, envKey string
		reads        []string
		how          envLookup
	}{
		{"the base URL went to another reader", "", []string{key, key + base, key + base}, envFound},
		{"the base URL was cut short", "", []string{key + base[:30], key + base, key + base}, envFound},
		{"key in the environment", "proxy-token", []string{"OTHER=1\n", base, base}, envFound},
		{"key in the environment, two different fragments", "proxy-token", []string{"OTHER=1\n", "THING=2\n", "OTHER=1\n", "THING=2\n"}, envUnreadable},
		{"key in the environment, base URL seen once", "proxy-token", []string{base, "OTHER=1\n", "OTHER=1\n", "OTHER=1\n"}, envUnreadable},
		{"an empty read between two good ones", "", []string{key + base, "", key + base}, envFound},
		{"no second read to confirm it", "", []string{key}, envUnreadable},
		{"no two reads agree", "", []string{key, key + base, key, key + base}, envUnreadable},
	} {
		t.Run(c.name, func(t *testing.T) {
			testFIFO(t).serve(c.reads...)
			t.Setenv("ANTHROPIC_API_KEY", c.envKey)
			got, how := lookupSummarizerCreds("")
			if how != c.how || (how == envFound && got != want) || (how != envFound && got != summarizerCreds{}) {
				t.Errorf("got %+v %v, want %v", got, how, c.how)
			}
		})
	}
}

// A key file that can't even be looked at may name a base URL.
func TestSummarizerForbiddenKeyFileIsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	dir := filepath.Join(t.TempDir(), "closed")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONDECK_ENV", filepath.Join(dir, "env"))
	t.Setenv("ANTHROPIC_API_KEY", "proxy-token")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	if _, how := lookupSummarizerCreds(""); how != envUnreadable {
		t.Errorf("a file in a closed directory = %v, want unreadable", how)
	}
}
