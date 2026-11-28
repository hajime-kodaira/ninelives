package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetryAfter(t *testing.T) {
	for _, c := range []struct {
		header string
		want   time.Duration
	}{
		{"300", 300 * time.Second},
		{"3600", time.Hour},
		{" 42 ", 42 * time.Second},
		{"", defaultRetryAfter},
		{"tomorrow", defaultRetryAfter},
		{"0", defaultRetryAfter},
	} {
		h := http.Header{}
		if c.header != "" {
			h.Set("Retry-After", c.header)
		}
		if got := retryAfter(h); got != c.want {
			t.Errorf("Retry-After %q => %v, want %v", c.header, got, c.want)
		}
	}
	if got := retryAfter(nil); got != defaultRetryAfter {
		t.Errorf("nil header => %v", got)
	}
}

func TestStateRoundTrip(t *testing.T) {
	o := options{provider: "claude", out: filepath.Join(t.TempDir(), "claude.json")}
	now := time.Now()

	if _, ok := loadState(o).waiting(now); ok {
		t.Error("a missing state file should not report a backoff")
	}

	saveState(o, state{BackoffUntil: now.Add(90 * time.Second), Strikes: 2})
	d, ok := loadState(o).waiting(now)
	if !ok || d < 89*time.Second || d > 90*time.Second {
		t.Errorf("waiting = %v, %v; want ~90s, true", d, ok)
	}

	// An elapsed backoff is over, not merely shorter.
	if _, ok := loadState(o).waiting(now.Add(2 * time.Minute)); ok {
		t.Error("an elapsed backoff should not still be waiting")
	}

	clearState(o)
	if _, err := os.Stat(statePath(o)); !os.IsNotExist(err) {
		t.Errorf("clearState left %s behind", statePath(o))
	}
}

// A corrupt state file must not wedge the tool into a permanent backoff.
func TestCorruptStateIsIgnored(t *testing.T) {
	o := options{provider: "claude", out: filepath.Join(t.TempDir(), "claude.json")}
	if err := os.WriteFile(statePath(o), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadState(o).waiting(time.Now()); ok {
		t.Error("a corrupt state file should not report a backoff")
	}
}

// A scheduled run must stay quiet during backoff, while an explicit stdout
// probe should explain why it has no card. Both must keep the last good file.
func TestRunOnceSkipsWhileBackedOff(t *testing.T) {
	o := options{provider: "claude", out: filepath.Join(t.TempDir(), "claude.json"), timeout: time.Nanosecond}
	saveState(o, state{BackoffUntil: time.Now().Add(time.Hour), Strikes: 1})
	if err := os.WriteFile(o.out, []byte("last good card"), 0o644); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	oldLog := diagnostics.Writer()
	diagnostics.SetOutput(&logs)
	t.Cleanup(func() { diagnostics.SetOutput(oldLog) })
	if err := runOnce(o); err != nil || logs.Len() > 0 {
		t.Fatalf("scheduled run returned %v and logged %q", err, logs.String())
	}
	o.stdout = true
	if err := runOnce(o); err != nil || strings.Count(logs.String(), "rate limited, skipping") != 1 {
		t.Fatalf("stdout probe returned %v and logged %q", err, logs.String())
	}
	if got, err := os.ReadFile(o.out); err != nil || string(got) != "last good card" {
		t.Fatalf("metrics after backoff = %q, %v", got, err)
	}
}

type usageTransport func(*http.Request) (*http.Response, error)

func (f usageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// Expired and rejected Claude credentials must stay paused across runs. A
// refresh is signaled by the expiry timestamp even if the token text is identical.
func TestClaudeAuthPause(t *testing.T) {
	o := options{provider: "claude", out: filepath.Join(t.TempDir(), "claude.json")}
	now := time.Now()
	saveState(o, state{BackoffUntil: now.Add(-time.Minute), Strikes: 5})

	var requests int
	status := http.StatusUnauthorized
	oldTransport := http.DefaultTransport
	http.DefaultTransport = usageTransport(func(*http.Request) (*http.Response, error) {
		requests++
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(`{"five_hour":{"utilization":35}}`)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	encode := func(expiry time.Time) ([]byte, *refreshSkip, error) {
		auth, err := tokenFromBlob(fmt.Appendf(nil, `{"claudeAiOauth":{"accessToken":"test-token","expiresAt":%d}}`, expiry.UnixMilli()))
		if err != nil {
			t.Fatal(err)
		}
		return encodeClaudeCard(o, loadState(o), auth, "test credentials")
	}
	expired := now.Add(-time.Minute)
	for i := range 2 {
		got, skipped, err := encode(expired)
		if got != nil || skipped == nil || err != nil {
			t.Fatalf("expired credentials returned card %s, skip %+v and error %v", got, skipped, err)
		}
		if skipped.announce != (i == 0) || !strings.Contains(skipped.reason, "start `claude` once") || strings.Contains(skipped.reason, "test-token") {
			t.Fatalf("expired credentials run %d skip = %+v", i+1, skipped)
		}
	}
	if requests != 0 {
		t.Fatalf("expired credentials made %d requests", requests)
	}

	rejected := now.Add(time.Hour)
	if got, skipped, err := encode(rejected); got != nil || skipped != nil || !errors.Is(err, errClaudeUnauthorized) {
		t.Fatalf("401 returned card %s, skip %+v and error %v", got, skipped, err)
	}
	st := loadState(o)
	if st.Strikes != 0 || !st.BackoffUntil.IsZero() || !st.notedClaudeAuth(rejected.UnixMilli()) {
		t.Fatalf("state after 401 = %+v", st)
	}
	if got, skipped, err := encode(rejected); got != nil || skipped == nil || skipped.announce || err != nil || requests != 1 {
		t.Fatalf("cached 401 returned card %s, skip %+v and error %v after %d requests", got, skipped, err, requests)
	}

	status = http.StatusOK
	if got, skipped, err := encode(now.Add(2 * time.Hour)); len(got) == 0 || skipped != nil || err != nil || requests != 2 {
		t.Fatalf("refreshed credentials returned card %s, skip %+v and error %v after %d requests", got, skipped, err, requests)
	}
	if loadState(o).ClaudeAuthExpiresAt != nil {
		t.Error("successful refresh should clear the auth pause")
	}
}

// An environment token has no expiry to compare. A replacement must recover
// on the very next run, while repeated 401s should leave the last good card.
func TestClaudeAuthWithoutExpiryCanRecover(t *testing.T) {
	o := options{provider: "claude", out: filepath.Join(t.TempDir(), "claude.json")}
	if err := os.WriteFile(o.out, []byte("last good card"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "rejected-token")
	oldTransport := http.DefaultTransport
	http.DefaultTransport = usageTransport(func(req *http.Request) (*http.Response, error) {
		status := http.StatusUnauthorized
		if req.Header.Get("Authorization") == "Bearer renewed-token" {
			status = http.StatusOK
		}
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(`{"five_hour":{"utilization":35}}`)),
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	if err := runOnce(o); !errors.Is(err, errClaudeUnauthorized) {
		t.Fatalf("first 401 = %v", err)
	}
	if err := runOnce(o); err != nil {
		t.Fatalf("repeated 401 = %v", err)
	}
	if got, err := os.ReadFile(o.out); err != nil || string(got) != "last good card" {
		t.Fatalf("metrics after 401 = %q, %v", got, err)
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "renewed-token")
	if err := runOnce(o); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(o.out); err != nil || !bytes.Contains(got, []byte(`"metricsBarValue": "65%"`)) {
		t.Fatalf("metrics after refresh = %q, %v", got, err)
	}
}

func TestRateLimitErrorMessage(t *testing.T) {
	err := &rateLimitError{RetryAfter: 300 * time.Second}
	if got := err.Error(); got != "429 from the usage endpoint: the window resets in 5m0s" {
		t.Errorf("Error() = %q", got)
	}
}
