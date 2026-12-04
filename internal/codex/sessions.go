package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

var limitInteger = regexp.MustCompile(`^([+-]?(0|[1-9](_?[0-9])*)|0x[0-9a-fA-F](_?[0-9a-fA-F])*|0o[0-7](_?[0-7])*|0b[01](_?[01])*)$`)

const sizeCoverage = "Profiles, launch overrides, and Codex's own loading are not checked."

// instructionSize checks the selected project instruction files without changing any gate decision.
func instructionSize(env claude.Env, cwd string) (string, string) {
	if !filepath.IsAbs(cwd) {
		return "", ""
	}
	unverified := func(err error) (string, string) {
		return "size-unverified", fmt.Sprintf("gard: instruction size check is unverified: %v. %s", err, sizeCoverage)
	}
	limit, err := instructionLimit(env)
	if err != nil {
		return unverified(err)
	}
	root := policy.RepoRoot(cwd)
	var dirs []string
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
		if dir == root || filepath.Dir(dir) == dir {
			break
		}
	}
	var files []string
	var total int64
	for _, dir := range slices.Backward(dirs) {
		for _, name := range []string{"AGENTS.override.md", "AGENTS.md"} {
			path := filepath.Join(dir, name)
			size, err := instructionBytes(path)
			if err != nil {
				return unverified(fmt.Errorf("cannot read %s (%w)", path, err))
			}
			if size == 0 {
				continue
			}
			if size > (1<<63-1)-total {
				return unverified(fmt.Errorf("combined instruction size exceeds the supported integer range"))
			}
			total += size
			files = append(files, fmt.Sprintf("%s: %d bytes", path, size))
			break
		}
	}
	// Subtracting a tenth rounds the threshold up without overflowing at large limits.
	if total < limit-limit/10 {
		return "", ""
	}
	message := "gard: project instructions reach at least 90 percent of the size limit:\n" + strings.Join(files, "\n")
	if len(files) > 1 {
		message += fmt.Sprintf("\nCombined size: %d bytes.", total)
	}
	return "size-warning", message + fmt.Sprintf("\nLimit: %d bytes. Reduce the instruction files to avoid truncation. %s", limit, sizeCoverage)
}

// instructionBytes opens a file to check readability, then measures bytes without loading its contents.
func instructionBytes(path string) (int64, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("not a regular file")
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("not a regular file")
	}
	return info.Size(), nil
}

// instructionLimit reads the bounded top-level integer syntax chosen for the size check.
func instructionLimit(env claude.Env) (int64, error) {
	path := filepath.Join(filepath.Dir(filepath.Dir(RulesPath(env.Getenv, env.Home))), "config.toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 32768, nil
	}
	if err != nil {
		return 0, fmt.Errorf("cannot read %s (%w)", path, err)
	}
	limit := int64(32768)
	found := false
	multiline := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(instructionConfigLine(line, &multiline))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			break
		}
		key, raw, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key != "project_doc_max_bytes" && key != `"project_doc_max_bytes"` && key != "'project_doc_max_bytes'" {
			continue
		}
		value := strings.TrimSpace(raw)
		base := 10
		if strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0o") || strings.HasPrefix(value, "0b") {
			base = 0
		}
		n, parseErr := strconv.ParseInt(strings.ReplaceAll(value, "_", ""), base, 64)
		if !limitInteger.MatchString(value) || parseErr != nil || n <= 0 {
			return 0, fmt.Errorf("%s has an unsupported project_doc_max_bytes value %q; use a positive integer", path, strings.TrimSpace(raw))
		}
		if found {
			return 0, fmt.Errorf("%s repeats project_doc_max_bytes; keep one top-level value", path)
		}
		limit, found = n, true
	}
	return limit, nil
}

// instructionConfigLine hides comments and multiline string contents so they cannot impersonate keys or tables.
func instructionConfigLine(line string, multiline *string) string {
	var out strings.Builder
	var quote byte
	for i := 0; i < len(line); i++ {
		if *multiline != "" {
			if strings.HasPrefix(line[i:], *multiline) {
				i += 2
				*multiline = ""
			} else if *multiline == `"""` && line[i] == '\\' {
				i++
			}
			continue
		}
		ch := line[i]
		if quote == 0 && ch == '#' {
			break
		}
		out.WriteByte(ch)
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(line) {
				i++
				out.WriteByte(line[i])
			} else if ch == quote {
				quote = 0
			}
		} else if ch == '"' || ch == '\'' {
			if marker := strings.Repeat(string(ch), 3); strings.HasPrefix(line[i:], marker) {
				*multiline = marker
				out.WriteString(marker[1:])
				i += 2
			} else {
				quote = ch
			}
		}
	}
	return out.String()
}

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
