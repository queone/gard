package logbook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lines(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestCommandFieldFollowsTheLogSetting(t *testing.T) {
	for mode, check := range map[string]func(string) bool{
		"hash": func(c string) bool { return strings.HasPrefix(c, "hmac-sha256:") && len(c) == len("hmac-sha256:")+64 },
		"full": func(c string) bool { return c == "git push" },
		"none": func(c string) bool { return c == "" },
	} {
		dir := t.TempDir()
		if err := Write(dir, Entry{Agent: "claude", Decision: "ask"}, "git push", true, mode); err != nil {
			t.Fatal(err)
		}
		var entry Entry
		if err := json.Unmarshal([]byte(lines(t, dir)[0]), &entry); err != nil {
			t.Fatal(err)
		}
		if !check(entry.Command) {
			t.Errorf("mode %s: got command field %q", mode, entry.Command)
		}
	}
}

func TestDigestUsesOneLocalKey(t *testing.T) {
	dir := t.TempDir()
	for range 2 {
		if err := Write(dir, Entry{}, "git push", true, "hash"); err != nil {
			t.Fatal(err)
		}
	}
	got := lines(t, dir)
	var a, b Entry
	json.Unmarshal([]byte(got[0]), &a)
	json.Unmarshal([]byte(got[1]), &b)
	if a.Command != b.Command {
		t.Errorf("the same command gave two digests: %s and %s", a.Command, b.Command)
	}
	info, err := os.Stat(filepath.Join(dir, "log.key"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("want the key with mode 0600, got %v", info.Mode().Perm())
	}
	if err := os.WriteFile(filepath.Join(dir, "log.key"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, Entry{}, "git push", true, "hash"); err == nil {
		t.Errorf("want an error for a damaged key")
	}
}

func TestLogKeepsTheNewestLines(t *testing.T) {
	if Keep != 10000 {
		t.Fatalf("want the log to keep 10,000 lines, got %d", Keep)
	}
	keep, at := Keep, trimAt
	Keep, trimAt = 5, 1
	t.Cleanup(func() { Keep, trimAt = keep, at })
	dir := t.TempDir()
	for i := range 12 {
		if err := Write(dir, Entry{Tool: string(rune('a' + i))}, "", false, "hash"); err != nil {
			t.Fatal(err)
		}
	}
	got := lines(t, dir)
	if len(got) != 5 || !strings.Contains(got[4], `"tool":"l"`) || !strings.Contains(got[0], `"tool":"h"`) {
		t.Errorf("want the newest 5 lines, got %q", got)
	}
}

func TestDirFollowsXDGStateHome(t *testing.T) {
	if got := Dir(func(string) string { return "/x/state" }, "/h"); got != "/x/state/gard" {
		t.Errorf("got %s", got)
	}
	if got := Dir(func(string) string { return "" }, "/h"); got != "/h/.local/state/gard" {
		t.Errorf("got %s", got)
	}
}
