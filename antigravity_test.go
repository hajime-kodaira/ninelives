package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Trimmed from agy v1.6.1 on 2026-12-19. This plan returned only a
// weekly bucket, so a missing 5h window must not hide the remaining quota.
const agyWeekly = `{
  "status":"SUCCESS",
  "command":{"name":"usage","data":{"groups":[
    {"name":"Gemini Models","buckets":[
      {"id":"gemini-weekly","window":"weekly","remaining_fraction":0.26937440037727356,"reset_time":"2026-12-26T07:40:38Z"}
    ]}
  ]}}
}`

// The CLI can return weekly first, and the third-party group can have less
// remaining than Gemini. Neither should change the default menu bar selection.
func TestAntigravityWindows(t *testing.T) {
	const sample = `{"command":{"name":"usage","data":{"groups":[
	  {"name":"Claude and GPT models","buckets":[
	    {"id":"3p-weekly","window":"weekly","remaining_fraction":0.1},
	    {"id":"3p-5h","window":"5h","remaining_fraction":0}
	  ]},
	  {"name":"Gemini Models","buckets":[
	    {"id":"gemini-weekly","window":"weekly","remaining_fraction":0.42},
	    {"id":"gemini-5h","window":"5h","remaining_fraction":0.92,"reset_time":18000},
	    {"window":"daily","remaining_count":3},
	    {"window":"5h","remaining_fraction":"bad"},
	    {"window":"weekly","remaining_fraction":1.2}
	  ]}
	]}}}`
	var u agyUsage
	if err := json.Unmarshal([]byte(sample), &u); err != nil {
		t.Fatal(err)
	}
	rows, unknown, err := u.rows("5h")
	if err != nil || unknown || len(rows) != 4 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	for i, want := range []string{"Gemini 5h", "Gemini 7d", "Claude/GPT 5h", "Claude/GPT 7d"} {
		if rows[i].label != want {
			t.Errorf("row %d = %q, want %q", i, rows[i].label, want)
		}
	}
	for bar, want := range map[string]string{"5h": "92%", "7d": "42%", "min": "0%"} {
		c := buildWindowCard(rows, options{bar: bar}, time.Unix(0, 0))
		if c.MetricsBarValue != want || c.Metrics[0].FormattedValue != "92% left · 5h00m" || c.Metrics[2].FormattedValue != "0% left" {
			t.Errorf("bar %s: %+v", bar, c)
		}
	}
}

// Re-exec this test binary as agy to exercise real argument passing, timeouts
// and exit codes without a shell, a live account or the user's installed CLI.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "agy" && (os.Getenv("NINELIVES_TEST_AGY") != "" || os.Getenv("NINELIVES_TEST_AGY_BY_PATH") != "") {
		if !slices.Equal(os.Args[1:], []string{"usage", "--json"}) {
			os.Exit(2)
		}
		if logPath := os.Getenv("NINELIVES_TEST_AGY_LOG"); logPath != "" {
			if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				_, _ = f.WriteString(os.Args[0] + "\n")
				_ = f.Close()
			}
		}
		// Distinct copies of this binary standing in for distinct agy
		// versions, told apart by the path they were invoked through: the
		// ~/.gemini copy is the stale v1.5.5 from #9, which rejects
		// `usage` and still exits 0.
		switch os.Getenv("NINELIVES_TEST_AGY_BY_PATH") {
		case "stale-gemini", "all-fail", "limited-gemini", "all-invalid-json":
			if strings.Contains(os.Args[0], "/.gemini/") {
				if os.Getenv("NINELIVES_TEST_AGY_BY_PATH") == "limited-gemini" {
					fmt.Fprintln(os.Stderr, "HTTP 429 private-diagnostic")
					os.Exit(1)
				}
				fmt.Fprintln(os.Stderr, `Error: unexpected argument "usage".`)
				return
			}
			if os.Getenv("NINELIVES_TEST_AGY_BY_PATH") == "all-fail" {
				fmt.Print(`{"status":"ERROR","response":"private-diagnostic"}`)
				return
			}
			if os.Getenv("NINELIVES_TEST_AGY_BY_PATH") == "all-invalid-json" {
				// Exit 0 with no output, like the stale copy above.
				return
			}
			fmt.Print(agyWeekly)
			return
		}
		switch mode := os.Getenv("NINELIVES_TEST_AGY"); mode {
		case "timeout":
			time.Sleep(5 * time.Second)
		case "limited":
			fmt.Fprintln(os.Stderr, "HTTP 429 private-diagnostic")
			os.Exit(1)
		case "failed":
			fmt.Print(`{"status":"ERROR","response":"private-diagnostic"}`)
		default:
			fmt.Print(mode)
		}
		return
	}
	os.Exit(m.Run())
}

func fakeAgy(t *testing.T) options {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	t.Setenv("NINELIVES_TEST_AGY", agyWeekly)
	bin := filepath.Join(home, ".gemini", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "agy")); err != nil {
		t.Fatal(err)
	}
	var o options
	o.bind(flag.NewFlagSet("test", flag.ContinueOnError), "run", "antigravity")
	return o
}

// Copy the test binary so each home location is a distinct file: symlinks
// to one binary would be deduplicated by EvalSymlinks, as they should be.
func copyAgy(t *testing.T, self, path string) {
	t.Helper()
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
}

// Both home locations, the ~/.gemini copy stale as in #9.
func fakeAgyBoth(t *testing.T) (o options, gemini, local string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	t.Setenv("NINELIVES_TEST_AGY_BY_PATH", "stale-gemini")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".gemini", ".local"} {
		bin := filepath.Join(home, dir, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(bin, "agy")
		copyAgy(t, self, path)
		if dir == ".gemini" {
			gemini = path
		} else {
			local = path
		}
	}
	o.bind(flag.NewFlagSet("test", flag.ContinueOnError), "run", "antigravity")
	return o, gemini, local
}

// A stale ~/.gemini/bin/agy that exits 0 on `usage` must not hide the
// working ~/.local/bin/agy, even when PATH finds the stale copy first.
func TestAntigravityFallsBackPastStaleAgy(t *testing.T) {
	o, gemini, _ := fakeAgyBoth(t)
	t.Setenv("PATH", filepath.Dir(gemini))
	got, skip, err := encodeCard(o)
	if err != nil || skip != nil {
		t.Fatalf("skip=%v err=%v", skip, err)
	}
	var c card
	if err := json.Unmarshal(got, &c); err != nil || c.MetricsBarValue != "27%" {
		t.Fatalf("card = %s, %v", got, err)
	}
}

// When every candidate fails, the error names each path actually tried (so
// `status` last error shows which agy ran) without leaking CLI output.
// The failures are mixed here — one empty exit 0, one parsed ERROR — so
// the sign-in guidance must win over "invalid JSON", which would hide it.
func TestAntigravityAllCandidatesFailNamesTriedPaths(t *testing.T) {
	_, gemini, local := fakeAgyBoth(t)
	t.Setenv("NINELIVES_TEST_AGY_BY_PATH", "all-fail")
	if _, err := fetchAntigravity(5 * time.Second); err == nil ||
		!strings.Contains(err.Error(), gemini) || !strings.Contains(err.Error(), local) ||
		!strings.HasPrefix(err.Error(), "agy usage failed") ||
		strings.Contains(err.Error(), "invalid JSON") ||
		strings.Contains(err.Error(), "private-diagnostic") {
		t.Fatalf("all-fail error = %v", err)
	}
}

// Only when every candidate exits 0 with no output is the failure
// "invalid JSON"; a single such candidate must not decide the wording.
func TestAntigravityAllInvalidJSON(t *testing.T) {
	_, gemini, local := fakeAgyBoth(t)
	t.Setenv("NINELIVES_TEST_AGY_BY_PATH", "all-invalid-json")
	if _, err := fetchAntigravity(5 * time.Second); err == nil ||
		!strings.HasPrefix(err.Error(), "invalid JSON from Antigravity") ||
		!strings.Contains(err.Error(), gemini) || !strings.Contains(err.Error(), local) {
		t.Fatalf("all-invalid-json error = %v", err)
	}
}

// ~/.local/bin/agy linking to ~/.gemini/bin/agy is one binary, not two
// candidates: running it twice and listing both paths would mislead.
func TestAntigravityCandidatesDedupSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gemini := filepath.Join(home, ".gemini", "bin", "agy")
	local := filepath.Join(home, ".local", "bin", "agy")
	for _, dir := range []string{".gemini", ".local"} {
		if err := os.MkdirAll(filepath.Join(home, dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(self, gemini); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gemini, local); err != nil {
		t.Fatal(err)
	}
	if got := agyCandidates(); len(got) != 1 {
		t.Fatalf("candidates = %v, want one", got)
	}
}

// A 429 is the account's limit, not a stale binary: the next candidate
// must not be invoked for a second request against the same limit.
func TestAntigravityRateLimitDoesNotTryNextCandidate(t *testing.T) {
	_, gemini, _ := fakeAgyBoth(t)
	t.Setenv("NINELIVES_TEST_AGY_BY_PATH", "limited-gemini")
	t.Setenv("PATH", filepath.Dir(gemini))
	logPath := filepath.Join(t.TempDir(), "calls")
	t.Setenv("NINELIVES_TEST_AGY_LOG", logPath)
	_, err := fetchAntigravity(5 * time.Second)
	var rl *rateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("rate limit = %v", err)
	}
	calls, readErr := os.ReadFile(logPath)
	if readErr != nil || !strings.Contains(string(calls), gemini) || strings.Count(string(calls), "\n") != 1 {
		t.Fatalf("calls = %q, %v", calls, readErr)
	}
}

// Exercise the launchd PATH fallback and verify a single weekly window
// drives both the default bar and -lives.
func TestAntigravityWeeklyOnly(t *testing.T) {
	o := fakeAgy(t)
	for _, lives := range []bool{false, true} {
		o.lives = lives
		got, skip, err := encodeCard(o)
		if err != nil || skip != nil {
			t.Fatalf("skip=%v err=%v", skip, err)
		}
		var c card
		if err := json.Unmarshal(got, &c); err != nil {
			t.Fatal(err)
		}
		want := "27%"
		if lives {
			want = "3/9"
		}
		if c.Title != "Antigravity" || c.Symbol != "sparkles" || c.MetricsBarValue != want || len(c.Metrics) != 1 || c.Metrics[0].Title != "Gemini 7d" || !strings.HasPrefix(c.Metrics[0].FormattedValue, want+" left · ") {
			t.Errorf("weekly card = %s", got)
		}
	}
}

// If only third-party limits survive, a Gemini selection must not silently
// show their quota. The explicit minimum still includes them.
func TestAntigravityThirdPartyOnly(t *testing.T) {
	o := fakeAgy(t)
	sample := strings.NewReplacer("Gemini Models", "Claude and GPT models", "gemini-weekly", "3p-weekly").Replace(agyWeekly)
	t.Setenv("NINELIVES_TEST_AGY", sample)
	for bar, want := range map[string]string{"5h": "—", "7d": "—", "min": "27%"} {
		o.bar = bar
		got, skip, err := encodeCard(o)
		if err != nil || skip != nil {
			t.Fatalf("skip=%v err=%v", skip, err)
		}
		var c card
		if err := json.Unmarshal(got, &c); err != nil || c.MetricsBarValue != want {
			t.Errorf("bar %s: %s, %v", bar, got, err)
		}
	}
}

// An absent bucket can mean a weekly-only plan. A bucket with an unknown
// balance must never borrow a different window's percentage.
func TestAntigravityWindowSelection(t *testing.T) {
	o := fakeAgy(t)
	const weekly = `{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.65}`
	const five = `{"id":"gemini-5h","window":"5h","remaining_fraction":0.12}`
	for _, tc := range []struct {
		name, buckets, bar, want string
	}{
		{"five hour alias", weekly + `,{"window":"five_hour","remaining_fraction":0}`, "5h", "0%"},
		{"id suffix", weekly + `,{"id":"gemini-5h","window":"other","remaining_fraction":0.12}`, "5h", "12%"},
		{"long id", weekly + `,{"id":"gemini-pro-5h","remaining_fraction":0.12}`, "5h", "12%"},
		{"explicit window wins", weekly + `,{"id":"gemini-weekly","window":"5h","remaining_fraction":0.12}`, "5h", "12%"},
		{"weekly id", five + `,{"id":"gemini-weekly","remaining_fraction":0.65}`, "7d", "65%"},
		{"missing five hour value", weekly + `,{"window":"5h"}`, "5h", "—"},
		{"missing weekly value", five + `,{"window":"weekly","remaining_fraction":null}`, "7d", "—"},
		{"invalid value", weekly + `,{"window":"5h","remaining_fraction":"bad"}`, "5h", "—"},
		{"minimum ignores unknown", weekly + `,{"id":"gemini-5h"}`, "min", "65%"},
		{"weekly only", weekly, "5h", "65%"},
		{"five hour only", five, "7d", "12%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o.bar = tc.bar
			t.Setenv("NINELIVES_TEST_AGY", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[`+tc.buckets+`]}]}}}`)
			got, skip, err := encodeCard(o)
			if err != nil || skip != nil {
				t.Fatalf("skip=%v err=%v", skip, err)
			}
			var c card
			if err := json.Unmarshal(got, &c); err != nil || c.MetricsBarValue != tc.want {
				t.Errorf("want %s, got %s, %v", tc.want, got, err)
			}
		})
	}
}

// A probe must not consume the agent's first diagnostic, even though both
// callers share the same rate limit.
func TestAntigravityProbeBeforeAgent(t *testing.T) {
	o := fakeAgy(t)
	t.Setenv("NINELIVES_TEST_AGY", "failed")
	o.stdout = true
	if err := runOnce(o); err == nil {
		t.Fatal("probe hid the CLI error")
	}
	o.stdout = false
	if err := runOnce(o); err == nil {
		t.Fatal("probe suppressed the agent's first error")
	}
	if err := runOnce(o); err != nil {
		t.Fatalf("agent repeated its error: %v", err)
	}
	note := loadState(o).AntigravityNote
	t.Setenv("NINELIVES_TEST_AGY", "limited")
	o.stdout = true
	if err := runOnce(o); err == nil {
		t.Fatal("probe hid the rate limit")
	}
	st := loadState(o)
	if _, waiting := st.waiting(time.Now()); !waiting || st.Strikes != 1 || st.AntigravityNote != note {
		t.Fatalf("probe must only record backoff: %+v", st)
	}
}

// A bad response must not replace the previous card or leak a CLI diagnostic.
// Backoff skips the executable entirely and expires independently of Claude.
func TestAntigravityFailureAndRecovery(t *testing.T) {
	o := fakeAgy(t)
	if err := writeAtomic(o.out, []byte("previous")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"failed", "broken JSON", `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`, "limited"} {
		t.Setenv("NINELIVES_TEST_AGY", mode)
		if err := runOnce(o); err == nil || strings.Contains(err.Error(), "private-diagnostic") {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if mode == "failed" {
			if skip, err := writeMetrics(o); skip == nil || err != nil {
				t.Fatalf("repeated error: skip=%v err=%v", skip, err)
			}
			probe := o
			probe.stdout = true
			if _, _, err := encodeCard(probe); err == nil {
				t.Error("interactive probe hid the repeated failure")
			}
		}
	}
	st := loadState(o)
	if _, waiting := st.waiting(time.Now()); !waiting || st.Strikes != 1 || strings.Contains(st.AntigravityNote, "private-diagnostic") {
		t.Fatalf("429 state = %+v", st)
	}
	t.Setenv("NINELIVES_TEST_AGY", agyWeekly)
	if skip, err := writeMetrics(o); skip == nil || err != nil {
		t.Fatalf("backoff: skip=%v err=%v", skip, err)
	}
	if b, err := os.ReadFile(o.out); err != nil || string(b) != "previous" {
		t.Fatalf("last good card lost: %s %v", b, err)
	}
	st.BackoffUntil = time.Now().Add(-time.Second)
	saveState(o, st)
	if skip, err := writeMetrics(o); skip != nil || err != nil {
		t.Fatalf("recovery: skip=%v err=%v", skip, err)
	}
	if st := loadState(o); st.Strikes != 0 || !st.BackoffUntil.IsZero() || st.AntigravityNote != "" {
		t.Fatalf("stale state after recovery: %+v", st)
	}
}

// A missing CLI should give setup instructions even without a shell PATH.
func TestAntigravityMissingCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "")
	if got := agyCandidates(); len(got) != 0 {
		t.Fatalf("candidates = %v", got)
	}
	if _, err := fetchAntigravity(time.Second); err == nil || !strings.Contains(err.Error(), "install Antigravity CLI") {
		t.Fatalf("missing CLI = %v", err)
	}
}

func TestAntigravityTimeout(t *testing.T) {
	fakeAgy(t)
	t.Setenv("NINELIVES_TEST_AGY", "timeout")
	if _, err := fetchAntigravity(50 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout = %v", err)
	}
}

// A scheduled refresh must replay the prefix even with a custom output path.
func TestAntigravityProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, sub := range []string{"run", "install", "status", "uninstall"} {
		args := []string{"antigravity"}
		if sub != "run" {
			args = append(args, sub)
		}
		prov, got, _ := splitCommand(args)
		if prov != "antigravity" || got != sub {
			t.Errorf("splitCommand(%v) = %s %s", args, prov, got)
		}
	}
	var o options
	o.bind(flag.NewFlagSet("test", flag.ContinueOnError), "install", "antigravity")
	if o.out != filepath.Join(homeDir(), ".config", "runcat-neo-metrics", "antigravity.json") || filepath.Base(plistPath(o)) != "io.local.ninelives.antigravity.plist" || filepath.Base(logPath(o)) != "ninelives-antigravity.log" {
		t.Fatalf("paths: %s %s %s", o.out, plistPath(o), logPath(o))
	}
	o.out = filepath.Join(homeDir(), "custom.json")
	if statePath(o) != filepath.Join(homeDir(), ".ninelives-antigravity-state.json") {
		t.Errorf("state = %s", statePath(o))
	}
	if args := agentCommand(o, "/bin/ninelives", []string{"-lives=true"}); !slices.Equal(args, []string{"/bin/ninelives", "antigravity", "-out", o.out, "-lives=true"}) {
		t.Errorf("agent command = %v", args)
	}
}
