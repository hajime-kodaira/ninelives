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

// launchd doesn't inherit the interactive shell's PATH. Both locations have
// shipped with the CLI, including ~/.gemini/bin/agy in v1.6.1.
func findAgy() (string, error) {
	for _, name := range []string{
		"agy",
		filepath.Join(homeDir(), ".gemini", "bin", "agy"),
		filepath.Join(homeDir(), ".local", "bin", "agy"),
	} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("agy not found: install Antigravity CLI v1.5.28 or later and sign in with `agy`")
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
	path, err := findAgy()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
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
	if err != nil || !parsed || result.Status != "SUCCESS" || result.Command.Name != "usage" {
		if agyRateLimited.Match(stderr.Bytes()) || agyRateLimited.MatchString(result.Response) || (!parsed && agyRateLimited.Match(body)) {
			return nil, &rateLimitError{RetryAfter: defaultRetryAfter}
		}
		if err == nil && !parsed {
			return nil, errors.New("invalid JSON from Antigravity: check `agy usage --json`")
		}
		return nil, errors.New("agy usage failed: sign in with `agy` and check `agy usage --json` (requires v1.5.28 or later)")
	}
	return result, nil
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
