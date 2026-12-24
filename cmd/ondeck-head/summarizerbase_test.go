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

// testFIFO is a FIFO named by ONDECK_ENV, with the process environment
// holding neither the API key nor a base URL.
func testFIFO(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "env-fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONDECK_ENV", path)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	return path
}

// serveFIFO answers one reader of path with contents, then goes away.
func serveFIFO(path, contents string) {
	go func() {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = f.WriteString(contents)
		_ = f.Close()
	}()
}

// The secret agent answers one read and then locks. The key and the base URL
// must come from that one read: read apart, the key would arrive, the base
// URL would time out, and a proxy token would go to api.anthropic.com.
func TestSummarizerKeyAndBaseURLComeFromOneRead(t *testing.T) {
	defer envFileTimeoutForTest(300 * time.Millisecond)()
	serveFIFO(testFIFO(t), "ANTHROPIC_API_KEY=proxy-token\nANTHROPIC_BASE_URL=https://gateway.internal.example\n")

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
	path := testFIFO(t)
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
	serveFIFO(path, "ANTHROPIC_API_KEY=k\n")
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
		serveFIFO(testFIFO(t), "")
		if _, how := lookupSummarizerCreds(""); how != envUnreadable {
			t.Errorf("empty answer = %v, want unreadable", how)
		}
	})
}
