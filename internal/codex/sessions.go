package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/queone/gard/internal/claude"
	"github.com/queone/gard/internal/gate"
	"github.com/queone/gard/internal/policy"
)

// SessionStart is the Codex event that opens, resumes, clears, or compacts a session.
const SessionStart = "SessionStart"

// recordLife is how long a session record stays usable.
const recordLife = 30 * 24 * time.Hour

const recordSchema = "gard-codex-session-v1"

var sessionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// record is what gard knows of the rules a Codex session loaded: the rules themselves when the installed file matched
// the policy at startup, or none when it did not.
type record struct {
	Schema  string      `json:"schema"`
	Written time.Time   `json:"written"`
	Current bool        `json:"current"`
	Rules   []gate.Rule `json:"rules,omitempty"`
}

// RulesPath answers where Codex loads gard's rules from: $CODEX_HOME/rules/gard.rules, or ~/.codex/rules/gard.rules.
func RulesPath(getenv func(string) string, home string) string {
	dir := getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	return filepath.Join(dir, "rules", "gard.rules")
}

// sessionStart records the rules a Codex session loaded. Only a startup loads them: a resume, clear, or compact keeps
// the record the session has, or records none. It answers the log gate and a message for the person when the
// installed rules do not match the policy.
func sessionStart(env claude.Env, id, source string) (string, string) {
	dir := policy.SessionDir(env.Getenv, env.Home)
	prune(dir, time.Now())
	if !sessionName.MatchString(id) {
		return "rules-stale", ""
	}
	if source != "startup" {
		if rec, ok := readRecord(dir, id); ok {
			return gateFor(rec), ""
		}
		_ = writeRecord(dir, id, record{Schema: recordSchema, Written: time.Now().UTC()})
		return "rules-stale", ""
	}
	rec := record{Schema: recordSchema, Written: time.Now().UTC()}
	path := RulesPath(env.Getenv, env.Home)
	var problem string
	p, err := policy.Load(env.Getenv, env.Home, "")
	if err != nil {
		problem = err.Error()
	} else {
		rules := gate.Rules(p)
		data, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			problem = "the rules file is missing"
		case err != nil:
			problem = fmt.Sprintf("gard cannot read the rules file (%v)", err)
		case ruleLines(string(data)) != ruleLines(gate.RenderRules(rules, "")):
			problem = "the rules file differs from the rules of the current policy"
		default:
			rec.Current, rec.Rules = true, rules
		}
	}
	if err := writeRecord(dir, id, rec); err != nil && problem == "" {
		problem = fmt.Sprintf("gard cannot write its session record (%v)", err)
		rec.Current = false
	}
	if problem == "" {
		return "rules-current", ""
	}
	return "rules-stale", fmt.Sprintf("gard: %s, so gard denies every hard-gated command in this session. Run `gard rules "+
		"codex > %s`, then start a new Codex session.", problem, path)
}

// sessionRules answers the rules a Codex session loaded, or an empty list when gard holds no current record of them.
func sessionRules(env claude.Env, id string) []gate.Rule {
	none := []gate.Rule{}
	if !sessionName.MatchString(id) {
		return none
	}
	rec, ok := readRecord(policy.SessionDir(env.Getenv, env.Home), id)
	if !ok || !rec.Current || time.Since(rec.Written) > recordLife || rec.Rules == nil {
		return none
	}
	return rec.Rules
}

func gateFor(rec record) string {
	if rec.Current && time.Since(rec.Written) <= recordLife {
		return "rules-current"
	}
	return "rules-stale"
}

// ruleLines answers a rules file without its comment and blank lines, so the gard version in its header does not
// count.
func ruleLines(text string) string {
	var out []string
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			out = append(out, strings.TrimRight(line, " \t"))
		}
	}
	return strings.Join(out, "\n")
}

func readRecord(dir, id string) (record, bool) {
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return record{}, false
	}
	var rec record
	if json.Unmarshal(data, &rec) != nil || rec.Schema != recordSchema {
		return record{}, false
	}
	return rec, true
}

// writeRecord writes a record to a temporary file in the folder and renames it into place, so a reader never sees
// part of one.
func writeRecord(dir, id string, rec record) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, id+".json"))
}

// prune removes the records and temporary files older than a record's life.
func prune(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > recordLife {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
