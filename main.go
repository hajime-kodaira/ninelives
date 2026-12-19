// ninelives reports remaining usage allowances as RunCat Neo custom metrics.
// Claude, Codex and Antigravity each have their own card and launchd agent.
//
// Claude data source: GET https://api.anthropic.com/api/oauth/usage — the
// endpoint Claude Code's /usage command calls. It is undocumented and may
// change without notice. Authentication reuses the OAuth token Claude Code
// already stores (macOS Keychain "Claude Code-credentials", or
// ~/.claude/.credentials.json).
//
// Codex data source: GET https://chatgpt.com/backend-api/wham/usage and
// GET .../wham/rate-limit-reset-credits — the endpoints the Codex CLI polls
// for its rate-limit display. Also undocumented. Authentication reuses the
// ChatGPT tokens Codex CLI already stores in ~/.codex/auth.json.
//
// Antigravity data source: agy usage --json. The CLI handles authentication.
//
//	ninelives              write the Claude metrics file once
//	ninelives codex        write the Codex metrics file once
//	ninelives antigravity  write the Antigravity metrics file once
//	ninelives install      register a launchd agent that keeps it fresh
//	ninelives uninstall    undo that
//	ninelives status       show what is registered and what it last wrote
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

var diagnostics = log.New(os.Stderr, "ninelives: ", log.LstdFlags)

// version is stamped by the release build with -ldflags "-X main.version=...".
// A plain `go install module@vX` leaves it alone, so fall back to the module
// version the toolchain records instead of reporting "dev".
var version = "dev"

func versionString() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	return resolveVersion(version, info.Main.Version)
}

// resolveVersion prefers the stamped value, then the module version. "(devel)"
// is what the toolchain records for a local build, which tells us nothing.
func resolveVersion(stamped, module string) string {
	if stamped != "dev" && stamped != "" {
		return stamped
	}
	if module != "" && module != "(devel)" {
		return module
	}
	return "dev"
}

type options struct {
	provider string
	out      string
	title    string
	symbol   string
	bar      string
	lives    bool
	extra    bool
	credits  bool
	raw      bool
	stdout   bool
	timeout  time.Duration
	bin      string
	interval int
	dryRun   bool
	keep     bool
}

func defaultOut(provider string) string {
	return filepath.Join(homeDir(), ".config", "runcat-neo-metrics", metricsFile(provider))
}

// Claude predates the provider prefix and keeps its original agent and file
// names so an upgrade still finds existing registrations and backoffs.
func providerSuffix(provider, sep string) string {
	switch provider {
	case "codex", "antigravity":
		return sep + provider
	}
	return ""
}

func metricsFile(provider string) string {
	if provider == "" {
		return "claude.json"
	}
	return provider + ".json"
}

func cardDefaults(provider string) (title, symbol string) {
	switch provider {
	case "codex":
		return "Codex", "bolt"
	case "antigravity":
		return "Antigravity", "sparkles"
	}
	return "Claude", "staroflife"
}

// bind registers the flags a subcommand accepts. Every subcommand shares the
// card-shaping flags so `install -lives` and `run -lives` mean the same thing.
func (o *options) bind(fs *flag.FlagSet, sub, provider string) {
	o.provider = provider
	title, symbol := cardDefaults(provider)
	fs.StringVar(&o.out, "out", defaultOut(provider), "path to the metrics JSON RunCat Neo reads")
	fs.StringVar(&o.title, "title", title, "card title")
	fs.StringVar(&o.symbol, "symbol", symbol, "SF Symbol name for the card")
	fs.StringVar(&o.bar, "bar", "5h", "which window drives the menu bar value: 5h, 7d or min")
	fs.BoolVar(&o.lives, "lives", false, `show "6/9" instead of "65%"`)
	fs.BoolVar(&o.extra, "extra", false, "also show allowance windows the tool does not recognise")
	fs.BoolVar(&o.credits, "credits", false, "also show extra-usage credits spent")
	fs.DurationVar(&o.timeout, "timeout", 15*time.Second, "HTTP or CLI timeout")

	switch sub {
	case "run":
		fs.BoolVar(&o.raw, "raw", false, "print the raw usage response to stdout and exit")
		fs.BoolVar(&o.stdout, "stdout", false, "print the card to stdout instead of writing -out")
	case "install":
		fs.StringVar(&o.bin, "bin", "", "install the binary here first (default: launch it where it already is)")
		fs.IntVar(&o.interval, "interval", defaultInterval, "seconds between refreshes; 60 is the floor")
		fs.BoolVar(&o.dryRun, "dry-run", false, "print the launchd plist that would be installed and stop")
	case "uninstall":
		fs.BoolVar(&o.keep, "keep-metrics", false, "leave the metrics file in place")
	}
}

func main() {
	prov, sub, args := splitCommand(os.Args[1:])

	switch sub {
	case "help", "-h", "--help":
		usageText(os.Stdout)
		return
	case "version":
		fmt.Println("ninelives " + versionString())
		return
	case "run", "install", "uninstall", "status":
	default:
		fmt.Fprintf(os.Stderr, "ninelives: unknown command %q\n\n", sub)
		usageText(os.Stderr)
		os.Exit(2)
	}

	fs := flag.NewFlagSet("ninelives "+sub, flag.ExitOnError)
	fs.Usage = func() { usageText(os.Stderr) }
	var o options
	o.bind(fs, sub, prov)
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if err := dispatch(sub, o, fs); err != nil {
		diagnostics.Print(err)
		os.Exit(1)
	}
}

// splitCommand reads an optional provider prefix and then the
// subcommand off the front of argv. The prefix defaults to claude, so every
// existing invocation keeps meaning exactly what it meant before. It is a
// function of its own so the parsing can be tested without running main.
func splitCommand(argv []string) (provider, sub string, args []string) {
	provider, sub, args = "claude", "run", argv
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return provider, sub, args
	}
	switch args[0] {
	case "claude", "codex", "antigravity":
		provider, args = args[0], args[1:]
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			sub, args = args[0], args[1:]
		}
	default:
		sub, args = args[0], args[1:]
	}
	return provider, sub, args
}

func dispatch(sub string, o options, fs *flag.FlagSet) error {
	if err := validateBar(o.bar); err != nil {
		return err
	}
	switch sub {
	case "run":
		return runOnce(o)
	case "install":
		return installAgent(o, agentArgs(fs))
	case "uninstall":
		return uninstallAgent(o, o.keep)
	case "status":
		return showStatus(o)
	}
	return fmt.Errorf("unreachable subcommand %q", sub)
}

func validateBar(bar string) error {
	switch bar {
	case "5h", "7d", "min":
		return nil
	}
	return fmt.Errorf("-bar %q: want 5h, 7d or min", bar)
}

// agentArgs turns the flags the user actually typed into the argument list the
// launchd agent should replay. Flags left at their default are omitted so the
// generated plist stays readable.
func agentArgs(fs *flag.FlagSet) []string {
	skip := map[string]bool{"out": true, "interval": true, "bin": true, "dry-run": true, "keep-metrics": true}
	var out []string
	fs.Visit(func(f *flag.Flag) {
		if skip[f.Name] {
			return
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			out = append(out, "-"+f.Name+"="+f.Value.String())
			return
		}
		out = append(out, "-"+f.Name, f.Value.String())
	})
	return out
}

func runOnce(o options) error {
	if o.raw {
		return printRaw(o)
	}
	skipped, err := writeMetrics(o)
	if skipped != nil && (o.stdout || skipped.announce) {
		diagnostics.Print(skipped.reason)
	}
	return err
}

// printRaw dumps the provider's usage endpoints to stdout, headers to stderr,
// so an undocumented endpoint changing shape can be inspected without curl.
// Codex prints both endpoints it reads: the reset-credit count is the very
// thing whose disagreement with wham/usage made a second endpoint necessary,
// so -raw has to be able to see it too.
func printRaw(o options) error {
	if o.provider == "antigravity" {
		u, err := fetchAntigravity(o.timeout)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(pretty(u.raw))
		return err
	}
	if o.provider == "codex" {
		token, accountID, src, err := findCodexToken()
		if err != nil {
			return err
		}
		for _, url := range []string{codexUsageURL, codexResetCreditsURL} {
			fmt.Fprintln(os.Stderr, "GET "+url)
			body, hdr, err := codexGet(url, token, accountID, o.timeout)
			for _, h := range responseHeaders(hdr) {
				fmt.Fprintln(os.Stderr, h)
			}
			if err != nil {
				return fmt.Errorf("%w (token from %s)", err, src)
			}
			if _, err := os.Stdout.Write(pretty(body)); err != nil {
				return err
			}
		}
		return nil
	}
	auth, src, err := findToken()
	if err != nil {
		return err
	}
	body, hdr, err := fetchUsage(auth.AccessToken, o.timeout)
	for _, h := range responseHeaders(hdr) {
		fmt.Fprintln(os.Stderr, h)
	}
	if err != nil {
		return fmt.Errorf("%w (token from %s)", err, src)
	}
	_, err = os.Stdout.Write(pretty(body))
	return err
}

// refreshSkip lets interactive commands explain a skip while the scheduled
// runs log only newly detected auth problems.
type refreshSkip struct {
	reason   string
	announce bool
}

// writeMetrics preserves the last good card when the refresh fails or skips.
func writeMetrics(o options) (*refreshSkip, error) {
	enc, skipped, err := encodeCard(o)
	if err != nil || skipped != nil {
		return skipped, err
	}
	if o.stdout {
		_, err := os.Stdout.Write(enc)
		return nil, err
	}
	return nil, writeAtomic(o.out, enc)
}

func encodeCard(o options) ([]byte, *refreshSkip, error) {
	st := loadState(o)
	// Keep Codex's explicit -stdout probe available during a backoff.
	if d, waiting := st.waiting(time.Now()); waiting && (!o.stdout || o.provider != "codex") {
		return nil, &refreshSkip{reason: fmt.Sprintf("rate limited, skipping for another %s", d)}, nil
	}
	if o.provider == "antigravity" {
		return encodeAntigravityCard(o, st)
	}
	if o.provider == "codex" {
		enc, err := encodeCodexCard(o)
		return enc, nil, err
	}
	auth, src, err := findToken()
	if err != nil {
		return nil, nil, err
	}
	return encodeClaudeCard(o, st, auth, src)
}

const claudeAuthWait = "waiting for the OAuth token to refresh; start `claude` once"

func encodeClaudeCard(o options, st state, auth claudeOAuth, src string) ([]byte, *refreshSkip, error) {
	if auth.ExpiresAt > 0 {
		if st.notedClaudeAuth(auth.ExpiresAt) {
			return nil, &refreshSkip{reason: claudeAuthWait}, nil
		}
		if auth.ExpiresAt <= time.Now().UnixMilli() {
			st.ClaudeAuthExpiresAt = &auth.ExpiresAt
			saveState(o, st)
			return nil, &refreshSkip{
				reason:   fmt.Sprintf("the OAuth token expired; start `claude` once to let it refresh (token from %s)", src),
				announce: true,
			}, nil
		}
	}

	body, _, err := fetchUsage(auth.AccessToken, o.timeout)
	st = loadState(o)
	var rl *rateLimitError
	if errors.As(err, &rl) {
		st.Strikes++
		st.BackoffUntil = time.Now().Add(rl.RetryAfter)
	} else {
		st.clearBackoff()
	}
	unauthorized := errors.Is(err, errClaudeUnauthorized)
	alreadyNoted := st.notedClaudeAuth(auth.ExpiresAt)
	switch {
	case unauthorized:
		st.ClaudeAuthExpiresAt = &auth.ExpiresAt
	case err == nil || !alreadyNoted:
		st.ClaudeAuthExpiresAt = nil
	}
	saveState(o, st)
	if err != nil {
		err = fmt.Errorf("%w (token from %s)", err, src)
		// With no expiry metadata we still probe, so a replacement token
		// can work on the next run without logging the same rejection again.
		if unauthorized && alreadyNoted {
			return nil, &refreshSkip{reason: err.Error()}, nil
		}
		return nil, nil, err
	}
	var u usage
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, nil, fmt.Errorf("parsing usage response: %w", err)
	}
	if len(u.rows()) == 0 {
		return nil, nil, errors.New("usage response carried no limit windows (run with -raw to inspect)")
	}
	noteNewWindows(o, u)
	enc, err := json.MarshalIndent(buildCard(u, o, time.Now()), "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(enc, '\n'), nil, nil
}

// encodeCodexCard fetches both codex endpoints and encodes the card. The
// windows decide whether the card is written; the reset count is a sidecar —
// if only it fails, the card still goes out without the Resets row.
func encodeCodexCard(o options) ([]byte, error) {
	token, accountID, src, err := findCodexToken()
	if err != nil {
		return nil, err
	}
	body, _, err := codexGet(codexUsageURL, token, accountID, o.timeout)
	if err != nil {
		var rl *rateLimitError
		if errors.As(err, &rl) {
			st := loadState(o)
			st.Strikes++
			st.BackoffUntil = time.Now().Add(rl.RetryAfter)
			saveState(o, st)
		}
		return nil, fmt.Errorf("%w (token from %s)", err, src)
	}
	st := loadState(o)
	st.clearBackoff()
	saveState(o, st)
	var u codexUsage
	if err := json.Unmarshal(body, &u); err != nil {
		return nil, fmt.Errorf("parsing codex usage response: %w", err)
	}
	if len(u.rows()) == 0 {
		return nil, errors.New("codex usage response carried no limit windows (run with -raw to inspect)")
	}
	// Reset credits are a sidecar: their absence costs the Resets row, not the
	// card. But a 429 here means the usage endpoint would say the same next
	// round, so record the backoff now instead of paying for the lesson twice.
	resets, rerr := fetchCodexResets(token, accountID, o.timeout)
	st = loadState(o)
	if rerr != nil {
		var rl *rateLimitError
		if errors.As(rerr, &rl) {
			st.Strikes++
			st.BackoffUntil = time.Now().Add(rl.RetryAfter)
		}
		// Announce only when the reason changes: a plan without reset
		// credits answers the same 404 forever, and one line per run would
		// bury the log.
		if note := rerr.Error(); st.ResetCreditsNote != note {
			diagnostics.Printf("dropping the Resets row: %v", rerr)
			st.ResetCreditsNote = note
		}
	} else {
		st.ResetCreditsNote = ""
	}
	saveState(o, st)
	enc, err := json.MarshalIndent(buildCodexCard(u, resets, o, time.Now()), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(enc, '\n'), nil
}

// noteNewWindows announces an allowance the card does not know about, once,
// the first time the API mentions it. A temporary capacity grant would arrive
// this way, and going unnoticed is the failure worth avoiding.
func noteNewWindows(o options, u usage) {
	unknown := u.unknownWindows()
	names := make([]string, 0, len(unknown))
	for _, r := range unknown {
		names = append(names, r.label)
	}
	st := loadState(o)
	if added := st.noteWindows(names); len(added) > 0 && !o.extra {
		diagnostics.Printf("the API reported an allowance this card does not show: %s (add -extra)",
			strings.Join(added, ", "))
	}
	saveState(o, st)
}

func usageText(w *os.File) {
	fmt.Fprint(w, `ninelives — remaining Claude, Codex and Antigravity allowances in RunCat Neo

usage:
  ninelives [flags]              fetch Claude usage once and write the metrics file
  ninelives codex [flags]        same, for OpenAI Codex (a separate card)
  ninelives antigravity [flags]  same, via agy usage --json (CLI v1.5.28+)
  ninelives install [flags]      install a launchd agent that refreshes it
  ninelives codex install [flags]
  ninelives antigravity install [flags]
  ninelives uninstall            unload the agent and remove what it wrote
  ninelives codex uninstall
  ninelives antigravity uninstall
  ninelives status               show the agent and the last written card
  ninelives codex status
  ninelives antigravity status
  ninelives version

The optional prefix selects the card (claude, codex or antigravity).
The default is claude. Antigravity uses Gemini for 5h and 7d, all groups for min.

flags (all subcommands):
  -out PATH        metrics file RunCat Neo reads
                    claude: ~/.config/runcat-neo-metrics/claude.json
                    codex:  ~/.config/runcat-neo-metrics/codex.json
                    antigravity: ~/.config/runcat-neo-metrics/antigravity.json
  -lives           show "6/9" instead of "65%"
  -extra           also show allowance windows the tool does not recognise (claude)
  -credits         also show extra-usage credits spent (claude)
  -bar 5h|7d|min   which window drives the menu bar value (default 5h)
  -title NAME      card title (claude: Claude, codex: Codex, antigravity: Antigravity)
  -symbol NAME     SF Symbol for the card (claude: staroflife, codex: bolt, antigravity: sparkles)
  -timeout D       HTTP or CLI timeout (default 15s)

run only:
  -raw             print the raw usage response and exit
  -stdout          print the card instead of writing -out

install only:
  -bin PATH        copy the binary here and launch that copy
  -interval N      seconds between refreshes (default 120, floor 60)
  -dry-run         print the plist that would be installed and stop

uninstall only:
  -keep-metrics    leave the metrics file in place

examples:
  ninelives -stdout
  ninelives install -lives -bar min
  ninelives codex install
  ninelives status
`)
}
