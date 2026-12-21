package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// launchd doesn't inherit the interactive shell's PATH. Both home locations
// have shipped with the CLI, including ~/.gemini/bin/agy in v1.6.1, but an
// old ~/.gemini/bin/agy can linger beside a newer ~/.local/bin/agy. List
// every existing candidate instead of committing to the first one:
// fetchAntigravity runs each until one answers `usage`, so a stale copy
// (which exits 0 on the unknown `usage` argument) cannot hide the working
// one. PATH wins first: a shell that put a directory first chose it.
func agyCandidates() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(name string) {
		path, err := exec.LookPath(name)
		if err != nil {
			return
		}
		// A PATH entry and a home path can spell the same file identically,
		// and one can be a symlink to the other. Resolve the file, not just
		// its spelling, or the same binary would run twice and the error
		// would list two paths as if they were separate installs.
		key := path
		if abs, err := filepath.Abs(key); err == nil {
			key = abs
			if resolved, err := filepath.EvalSymlinks(abs); err == nil {
				key = resolved
			}
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, path)
	}
	add("agy")
	add(filepath.Join(homeDir(), ".local", "bin", "agy"))
	add(filepath.Join(homeDir(), ".gemini", "bin", "agy"))
	return out
}

type agyUsage struct {
	raw      []byte
	Status   string `json:"status"`
	Response string `json:"response"`
	Command  struct {
		Name string `json:"name"`
		Data struct {
			Groups []json.RawMessage `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// The CLI owns the HTTP connection. Look for rate limits only on failure:
// numbers in successful quota reports are not HTTP status codes.
var agyRateLimited = regexp.MustCompile(`(?i)\b429\b|too many requests`)

func fetchAntigravity(timeout time.Duration) (*agyUsage, error) {
	candidates := agyCandidates()
	if len(candidates) == 0 {
		return nil, errors.New("agy not found: install Antigravity CLI v1.5.28 or later and sign in with `agy`")
	}
	// One deadline for every candidate: a hanging stale copy must not
	// multiply the timeout, and once it expires there is no time for the
	// next candidate either.
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var tried []string
	// Only say the output was invalid JSON when every candidate said so:
	// a working candidate that failed for another reason (say, a lapsed
	// sign-in) must keep its sign-in guidance instead of being masked by
	// a stale copy that prints nothing.
	allInvalidJSON := true
	for _, path := range candidates {
		cmd := exec.CommandContext(ctx, path, "usage", "--json")
		cmd.WaitDelay = time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		body, err := cmd.Output()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("agy usage timed out after %s: check `agy usage` or increase -timeout", timeout)
		}
		// Do not echo CLI diagnostics or failed command payloads, even with -raw.
		result := &agyUsage{raw: body}
		parsed := json.Unmarshal(body, result) == nil
		if err == nil && parsed && result.Status == "SUCCESS" && result.Command.Name == "usage" {
			return result, nil
		}
		// A 429 is the account's limit, not this binary's fault: another
		// copy would hit the same limit, so stop and record the backoff
		// instead of spending a second request on it.
		if agyRateLimited.Match(stderr.Bytes()) || agyRateLimited.MatchString(result.Response) || (!parsed && agyRateLimited.Match(body)) {
			return nil, &rateLimitError{RetryAfter: defaultRetryAfter}
		}
		tried = append(tried, path)
		allInvalidJSON = allInvalidJSON && err == nil && !parsed
	}
	// Name every path actually tried. This error is what `status` shows as
	// `last error`, so an interactive shell and launchd disagreeing about
	// which agy ran is visible instead of having to be guessed.
	if allInvalidJSON {
		return nil, fmt.Errorf("invalid JSON from Antigravity (tried %s): check `agy usage --json`", strings.Join(tried, ", "))
	}
	return nil, fmt.Errorf("agy usage failed (tried %s): sign in with `agy` and check `agy usage --json` (requires v1.5.28 or later)", strings.Join(tried, ", "))
}

type agyBucket struct {
	ID        string          `json:"id"`
	Window    string          `json:"window"`
	Remaining json.RawMessage `json:"remaining_fraction"`
	Reset     resetTime       `json:"reset_time"`
}

// Prefer an explicit window. The ID can still identify the period when
// the CLI omits the window or introduces a different spelling.
func (b agyBucket) windowLabel() string {
	suffix := b.ID[strings.LastIndex(b.ID, "-")+1:]
	for _, name := range []string{b.Window, suffix} {
		switch strings.ToLower(name) {
		case "5h", "five_hour", "five-hour":
			return "5h"
		case "7d", "weekly":
			return "7d"
		}
	}
	return b.Window
}

func (u *agyUsage) rows(bar string) (rows []row, barUnknown bool, err error) {
	var selected, available bool
	for _, data := range u.Command.Data.Groups {
		var group struct {
			Name    string            `json:"name"`
			Buckets []json.RawMessage `json:"buckets"`
		}
		if json.Unmarshal(data, &group) != nil {
			continue
		}
		for _, raw := range group.Buckets {
			var b agyBucket
			if json.Unmarshal(raw, &b) != nil {
				continue
			}
			label := group.Name
			switch {
			case strings.HasPrefix(b.ID, "gemini-"), strings.EqualFold(label, "Gemini Models"):
				label = "Gemini"
			case strings.HasPrefix(b.ID, "3p-"), strings.EqualFold(label, "Claude and GPT models"):
				label = "Claude/GPT"
			}
			window := b.windowLabel()
			if label == "" || window == "" {
				continue
			}
			r := row{label: label + " " + window, resets: b.Reset.Time}
			if label == "Gemini" && (window == "5h" || window == "7d") {
				r.key = window
				selected = selected || window == bar
			}
			// Since agy v1.5.28 an unknown balance omits the fraction.
			// Remember the window even when we cannot render its row.
			var remaining *float64
			if json.Unmarshal(b.Remaining, &remaining) != nil || remaining == nil || *remaining < 0 || *remaining > 1 {
				continue
			}
			available = available || r.key == bar
			r.used = 100 - *remaining*100
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return nil, false, errors.New("no percentage limits in Antigravity usage: check `agy usage --json`")
	}
	// agy reports weekly before 5h. Put the primary windows first so
	// barValue's fallback stays on Gemini even on weekly-only plans.
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.key != "") != (b.key != "") {
			return a.key != ""
		}
		return a.label < b.label
	})
	return rows, selected && !available, nil
}

func encodeAntigravityCard(o options, st state) ([]byte, *refreshSkip, error) {
	u, err := fetchAntigravity(o.timeout)
	var rows []row
	var barUnknown bool
	if err == nil {
		rows, barUnknown, err = u.rows(o.bar)
	}
	if err != nil {
		var rl *rateLimitError
		if errors.As(err, &rl) {
			st.Strikes++
			st.BackoffUntil = time.Now().Add(rl.RetryAfter)
		} else {
			st.clearBackoff()
		}
		// Probes share the rate limit but cannot announce errors in
		// the agent's log. Leave its last reported diagnostic alone.
		if o.stdout {
			if rl != nil {
				saveState(o, st)
			}
			return nil, nil, err
		}
		repeated := st.AntigravityNote == err.Error()
		if !repeated || rl != nil {
			st.AntigravityNote = err.Error()
			saveState(o, st)
		}
		// Only install sets an interval and must report a failed refresh.
		if repeated && o.interval == 0 {
			return nil, &refreshSkip{reason: err.Error()}, nil
		}
		return nil, nil, err
	}
	if st.AntigravityNote != "" || st.Strikes != 0 {
		st.AntigravityNote = ""
		st.clearBackoff()
		saveState(o, st)
	}
	c := buildWindowCard(rows, o, time.Now())
	if barUnknown || (o.bar != "min" && rows[0].key == "") {
		c.MetricsBarValue = "—"
	}
	enc, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(enc, '\n'), nil, nil
}
