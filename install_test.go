package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlistXMLEscapesPaths(t *testing.T) {
	// A path with & and < is legal on macOS and would otherwise break the XML.
	got := string(plistXML("io.local.ninelives", []string{"/Users/a&b/bin/ninelives", "-out", "/tmp/<x>.json"}, "/tmp/log", 300))

	for _, want := range []string{
		"<string>io.local.ninelives</string>",
		"<string>/Users/a&amp;b/bin/ninelives</string>",
		"<string>/tmp/&lt;x&gt;.json</string>",
		"<integer>300</integer>",
		"<key>RunAtLoad</key>\n\t<true/>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plist missing %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "<string>") != strings.Count(got, "</string>") {
		t.Error("unbalanced <string> tags")
	}
}

// The claude plist has a shape users already have installed; compare the whole
// document to the exact bytes the tool has been producing, so a change to the
// generator cannot slip in unnoticed.
func TestClaudePlistGolden(t *testing.T) {
	got := string(plistXML("io.local.ninelives",
		[]string{"/Users/you/bin/ninelives", "-out", "/Users/you/.config/runcat-neo-metrics/claude.json"},
		"/Users/you/Library/Logs/ninelives.log", 120))
	want := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>io.local.ninelives</string>
	<key>ProgramArguments</key>
	<array>
		<string>/Users/you/bin/ninelives</string>
		<string>-out</string>
		<string>/Users/you/.config/runcat-neo-metrics/claude.json</string>
	</array>
	<key>StartInterval</key>
	<integer>120</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>/Users/you/Library/Logs/ninelives.log</string>
</dict>
</plist>
`
	if got != want {
		t.Errorf("claude plist changed:\n got:\n%s\nwant:\n%s", got, want)
	}
}

// agentArgs must replay what the user typed and nothing else, or `install`
// would bake defaults into the plist and drift from the flag definitions.
func TestAgentArgsOnlyCarriesExplicitFlags(t *testing.T) {
	parse := func(args ...string) []string {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		var o options
		o.bind(fs, "install", "claude")
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return agentArgs(fs)
	}

	if got := parse(); len(got) != 0 {
		t.Errorf("no flags given, got %v", got)
	}
	if got := strings.Join(parse("-lives"), " "); got != "-lives=true" {
		t.Errorf("-lives => %q", got)
	}
	if got := strings.Join(parse("-bar", "min", "-lives"), " "); got != "-bar min -lives=true" {
		t.Errorf("-bar min -lives => %q", got)
	}
	// -out, -bin, -interval and -dry-run configure the install itself and must
	// not leak into the agent's argument list.
	if got := parse("-out", "/tmp/x.json", "-bin", "/tmp/b", "-interval", "600", "-dry-run"); len(got) != 0 {
		t.Errorf("install-only flags leaked into the agent args: %v", got)
	}
}

// Keep the 60s floor derived from Claude's measured budget, for all providers.
func TestValidateInterval(t *testing.T) {
	for _, n := range []int{59, 30, 1, 0, -5} {
		for _, prov := range []string{"claude", "codex", "antigravity"} {
			if err := validateInterval(n, prov); err == nil {
				t.Errorf("-interval %d (%s) was accepted", n, prov)
			}
		}
	}
	for _, n := range []int{60, 120, 300, 3600} {
		if err := validateInterval(n, "claude"); err != nil {
			t.Errorf("-interval %d rejected: %v", n, err)
		}
	}
	// The measured-budget rationale is a Claude fact; codex just gets the floor.
	if err := validateInterval(59, "codex"); err == nil || strings.Contains(err.Error(), "5 requests") {
		t.Errorf("codex floor error = %v", err)
	}
	if intervalNote(300, "claude") != "" || intervalNote(defaultInterval, "claude") != "" {
		t.Error("no note expected at or above the default interval")
	}
	if intervalNote(60, "codex") != "" || intervalNote(60, "antigravity") != "" {
		t.Error("the budget note is a Claude fact and must not appear for other providers")
	}
	if !strings.Contains(intervalNote(60, "claude"), "5 of the 5 requests") {
		t.Errorf("note at the floor = %q", intervalNote(60, "claude"))
	}
}

// Registering a binary that is not on PATH installs a working agent but leaves
// the command untypable, which reads as a broken install.
func TestOnPath(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/opt/homebrew/bin/:/Users/someone/go/bin")

	for _, dir := range []string{"/usr/bin", "/opt/homebrew/bin", "/Users/someone/go/bin"} {
		if !onPath(dir) {
			t.Errorf("%s should be found on PATH", dir)
		}
	}
	for _, dir := range []string{"/Users/someone/bin", "/usr", "/usr/bin/extra"} {
		if onPath(dir) {
			t.Errorf("%s should not be found on PATH", dir)
		}
	}

	t.Setenv("PATH", "")
	if onPath("/usr/bin") {
		t.Error("an empty PATH should match nothing")
	}
}

func TestPathNote(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/Users/someone/go/bin")

	if note := pathNote("/Users/someone/go/bin/ninelives"); note != "" {
		t.Errorf("a binary already on PATH should not be flagged: %q", note)
	}
	note := pathNote("/Users/someone/bin/ninelives")
	for _, want := range []string{
		"/Users/someone/bin is not on your PATH",
		"The agent is unaffected",
		`export PATH="$PATH:/Users/someone/bin"`,
	} {
		if !strings.Contains(note, want) {
			t.Errorf("note missing %q:\n%s", want, note)
		}
	}
}

func TestEphemeral(t *testing.T) {
	if !ephemeral(filepath.Join(os.TempDir(), "go-build123", "b001", "exe", "ninelives")) {
		t.Error("a go run build directory should count as ephemeral")
	}
	// os.Executable resolves symlinks, so the /private forms are what actually
	// reach ephemeral() on macOS — the literal ones alone are not enough.
	tmp := filepath.Join(os.TempDir(), "ninelives")
	if r, err := filepath.EvalSymlinks(os.TempDir()); err == nil {
		tmp = filepath.Join(r, "ninelives")
	}
	for _, p := range []string{"/tmp/ninelives", "/private/tmp/ninelives", "/var/tmp/ninelives", "/private/var/tmp/ninelives", tmp} {
		if !ephemeral(p) {
			t.Errorf("a release downloaded to %s should count as ephemeral", p)
		}
	}
	for _, p := range []string{"/Users/someone/bin/ninelives", "/usr/local/bin/ninelives", "/Users/tmp-fan/bin/ninelives"} {
		if ephemeral(p) {
			t.Errorf("%s should not count as ephemeral", p)
		}
	}
}

func TestValidateBar(t *testing.T) {
	for _, bar := range []string{"5h", "7d", "min"} {
		if err := validateBar(bar); err != nil {
			t.Errorf("-bar %s rejected: %v", bar, err)
		}
	}
	if err := validateBar("nope"); err == nil || !strings.Contains(err.Error(), "want 5h, 7d or min") {
		t.Errorf("bad -bar gave %v", err)
	}
}

// -dry-run must print the path install would really use, which is not the
// running binary when that binary sits somewhere temporary.
func TestTargetBin(t *testing.T) {
	self, err := selfPath()
	if err != nil {
		t.Fatal(err)
	}

	path, copyNeeded, err := targetBin("")
	if err != nil {
		t.Fatal(err)
	}
	if ephemeral(self) {
		if path != defaultBin() || !copyNeeded {
			t.Errorf("from a temporary build: got %s copy=%v, want %s copy=true", path, copyNeeded, defaultBin())
		}
	} else if path != self || copyNeeded {
		t.Errorf("from a durable path: got %s copy=%v, want %s copy=false", path, copyNeeded, self)
	}

	if path, copyNeeded, _ := targetBin("/somewhere/else/ninelives"); path != "/somewhere/else/ninelives" || !copyNeeded {
		t.Errorf("-bin: got %s copy=%v", path, copyNeeded)
	}
	if path, copyNeeded, _ := targetBin(self); path != self || copyNeeded {
		t.Errorf("-bin pointing at itself should not copy: got %s copy=%v", path, copyNeeded)
	}
}
