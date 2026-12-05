// Package policy loads gard's three policy layers and merges them into one Policy.
//
// The default policy is built into the binary and holds the generic hard gates. An optional user policy adds
// exemptions, standing tools, confirmed read forms, gates, and log settings. An optional repository policy can only
// add gates. A user or repository policy that cannot be used is an *Error, and the caller asks for every call.
package policy

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Schema is the only policy schema this version of gard reads.
const Schema = "gard-policy-v1"

//go:embed default.json
var defaultJSON []byte

// Families names every confirmed read-only family the engine knows.
var Families = map[string]bool{
	"curl-read": true, "gh-api-get": true, "gh-run-read": true, "git-config-get": true, "git-tag-list": true,
	"go-env": true, "go-version": true,
}

// Policy is the merged policy that the engine applies.
type Policy struct {
	FreezePath     string
	GitWrites      map[string]bool
	GitStash       map[string]bool
	GitRemote      map[string]bool
	GHWrites       map[string]map[string]bool
	ReleaseScript  string
	ReleaseThrough map[string]bool
	ReleaseVersion *regexp.Regexp
	CloudTools     map[string]bool
	AWSReads       []string
	AWSS3Reads     map[string]bool
	AZReads        map[string]bool
	SecretReads    map[[2]string]bool
	SecretWords    []string
	PromptOptions  map[string]bool
	FileValues     []string
	Control        []*regexp.Regexp
	Folder         *regexp.Regexp
	Sensitive      []*regexp.Regexp
	Wrappers       map[string]map[string]bool
	Families       map[string]bool
	Forms          [][]string
	Standing       map[string]Standing
	Gates          []Gate
	Variables      []Variable
	Exemptions     []Exemption
	LogCommand     string
	Sources        []string
}

// Standing is a standing tool: its calls pass unless a word names a sensitive path. A call of exactly
// `TOOL SUBCOMMAND /absolute/path` passes for each listed subcommand even then.
type Standing struct {
	PathSubcommands map[string]bool
}

// Gate is a command prefix that asks. Each position holds the words it accepts; the first word matches by its base
// name in any letter case.
type Gate struct {
	Words  [][]string
	Reason string
	Source string
	// PassLast, when set, lets a call whose last word passes this check through the gate.
	PassLast *TempFile
	// Repo marks a gate of a repository policy, which no user-level Codex rule can express.
	Repo bool
}

// Variable is a variable-name prefix whose assignment asks.
type Variable struct {
	Prefix string
	Source string
}

// Exemption lets one script of one repository run without a decision from gard, in exact forms only.
type Exemption struct {
	Name   string
	Origin *regexp.Regexp
	Script string
	Forms  []Form
}

// Form is one accepted argument list of an exemption's script, after the script word.
type Form struct {
	Args       []Slot
	Background string
	// Codex, when set, names the Codex-only fields the form accepts; a call that carries one needs it.
	Codex *Codex
}

// Codex names the Codex request fields an exempt form accepts: sandbox_permissions with exactly this value when it
// is not empty, and a justification of any text when Justification is set.
type Codex struct {
	SandboxPermissions string
	Justification      bool
}

// Slot is one argument of a form. Exactly one field is set.
type Slot struct {
	Literal  *string
	OneOf    []string
	Pattern  *regexp.Regexp
	TempFile *TempFile
	Source   *string
}

// TempFile accepts a literal absolute path that is no symlink and resolves under one of Roots. With MayBeMissing, a
// missing file passes when its folder resolves under a root.
type TempFile struct {
	Roots        []string
	MayBeMissing bool
}

// Error reports a user or repository policy file that gard cannot use.
type Error struct {
	File string
	Err  error
}

func (e *Error) Error() string {
	return fmt.Sprintf("the policy file %s cannot be used (%v); fix or remove it, so gard can read its gates again",
		e.File, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

type defaultFile struct {
	Schema string `json:"schema"`
	Freeze struct {
		Path string `json:"path"`
	} `json:"freeze"`
	Git struct {
		Subcommands []string `json:"subcommands"`
		Stash       []string `json:"stash"`
		Remote      []string `json:"remote"`
	} `json:"git"`
	GH struct {
		Groups map[string][]string `json:"groups"`
	} `json:"gh"`
	Release struct {
		Script  string   `json:"script"`
		Through []string `json:"through"`
		Version string   `json:"version"`
	} `json:"release"`
	Cloud struct {
		Tools         []string `json:"tools"`
		AWSReads      []string `json:"aws_reads"`
		AWSS3Reads    []string `json:"aws_s3_reads"`
		AZReads       []string `json:"az_reads"`
		SecretReads   []string `json:"secret_reads"`
		SecretWords   []string `json:"secret_words"`
		PromptOptions []string `json:"prompt_options"`
		FileValues    []string `json:"file_values"`
	} `json:"cloud"`
	Control struct {
		Patterns  []string `json:"patterns"`
		Folder    string   `json:"folder"`
		Sensitive []string `json:"sensitive"`
	} `json:"control"`
	Wrappers  map[string][]string `json:"wrappers"`
	Confirmed struct {
		Families []string `json:"families"`
	} `json:"confirmed"`
}

type gateFile struct {
	Words    []json.RawMessage `json:"words"`
	Reason   string            `json:"reason"`
	PassLast *struct {
		TempFile *tempFileFile `json:"temp_file"`
	} `json:"pass_last"`
}

type tempFileFile struct {
	Roots        []string `json:"roots"`
	MayBeMissing bool     `json:"may_be_missing"`
}

type controlFile struct {
	Patterns []string `json:"patterns"`
}

type repoFile struct {
	Schema    string       `json:"schema"`
	Gates     []gateFile   `json:"gates"`
	Variables []string     `json:"variables"`
	Control   *controlFile `json:"control"`
}

type userFile struct {
	Schema    string       `json:"schema"`
	Gates     []gateFile   `json:"gates"`
	Variables []string     `json:"variables"`
	Control   *controlFile `json:"control"`
	Standing  *struct {
		Tools []struct {
			Name            string   `json:"name"`
			PathSubcommands []string `json:"path_subcommands"`
		} `json:"tools"`
	} `json:"standing"`
	Confirmed *struct {
		Forms    [][]string `json:"forms"`
		Families []string   `json:"families"`
	} `json:"confirmed"`
	Exemptions []exemptionFile `json:"exemptions"`
	Log        *struct {
		Command string `json:"command"`
	} `json:"log"`
}

type exemptionFile struct {
	Name   string     `json:"name"`
	Origin string     `json:"origin"`
	Script string     `json:"script"`
	Forms  []formFile `json:"forms"`
}

type formFile struct {
	Args       []slotFile `json:"args"`
	Background string     `json:"background"`
	Codex      *struct {
		SandboxPermissions string `json:"sandbox_permissions"`
		Justification      bool   `json:"justification"`
	} `json:"codex"`
}

type slotFile struct {
	Literal  *string       `json:"literal"`
	OneOf    []string      `json:"one_of"`
	Pattern  *string       `json:"pattern"`
	TempFile *tempFileFile `json:"temp_file"`
	Source   *string       `json:"source"`
}

// decode reads one JSON object strictly: unknown fields and trailing data are errors.
func decode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the policy object")
	}
	return nil
}

func set(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}

func compile(patterns []string, caseless bool) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		if pattern == "" {
			return nil, errors.New("an empty pattern")
		}
		prefix := ""
		if caseless {
			prefix = "(?i)"
		}
		re, err := regexp.Compile(prefix + pattern)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", pattern, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func full(pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("^(?:" + pattern + ")$")
	if err != nil {
		return nil, fmt.Errorf("pattern %q: %w", pattern, err)
	}
	return re, nil
}

// Default answers the built-in default policy.
func Default() (*Policy, error) {
	var f defaultFile
	if err := decode(defaultJSON, &f); err != nil {
		return nil, fmt.Errorf("built-in default policy: %w", err)
	}
	if f.Schema != Schema {
		return nil, fmt.Errorf("built-in default policy: schema %q", f.Schema)
	}
	p := &Policy{
		FreezePath:     f.Freeze.Path,
		GitWrites:      set(f.Git.Subcommands),
		GitStash:       set(f.Git.Stash),
		GitRemote:      set(f.Git.Remote),
		GHWrites:       map[string]map[string]bool{},
		ReleaseScript:  f.Release.Script,
		ReleaseThrough: set(f.Release.Through),
		CloudTools:     set(f.Cloud.Tools),
		AWSReads:       f.Cloud.AWSReads,
		AWSS3Reads:     set(f.Cloud.AWSS3Reads),
		AZReads:        set(f.Cloud.AZReads),
		SecretReads:    map[[2]string]bool{},
		SecretWords:    f.Cloud.SecretWords,
		PromptOptions:  set(f.Cloud.PromptOptions),
		FileValues:     f.Cloud.FileValues,
		Wrappers:       map[string]map[string]bool{},
		Families:       set(f.Confirmed.Families),
		Standing:       map[string]Standing{},
		LogCommand:     "hash",
		Sources:        []string{"default"},
	}
	for group, actions := range f.GH.Groups {
		p.GHWrites[group] = set(actions)
	}
	for _, pair := range f.Cloud.SecretReads {
		parts := strings.Fields(pair)
		if len(parts) != 2 {
			return nil, fmt.Errorf("built-in default policy: secret read %q", pair)
		}
		p.SecretReads[[2]string{parts[0], parts[1]}] = true
	}
	for name, values := range f.Wrappers {
		p.Wrappers[name] = set(values)
	}
	for family := range p.Families {
		if !Families[family] {
			return nil, fmt.Errorf("built-in default policy: unknown confirmed family %q", family)
		}
	}
	var err error
	if p.ReleaseVersion, err = full(f.Release.Version); err != nil {
		return nil, fmt.Errorf("built-in default policy: %w", err)
	}
	if p.Control, err = compile(f.Control.Patterns, true); err != nil {
		return nil, fmt.Errorf("built-in default policy: %w", err)
	}
	if p.Sensitive, err = compile(f.Control.Sensitive, true); err != nil {
		return nil, fmt.Errorf("built-in default policy: %w", err)
	}
	folder, err := compile([]string{f.Control.Folder}, true)
	if err != nil {
		return nil, fmt.Errorf("built-in default policy: %w", err)
	}
	p.Folder = folder[0]
	if p.FreezePath == "" || p.ReleaseScript == "" {
		return nil, errors.New("built-in default policy: an empty freeze path or release script")
	}
	return p, nil
}

// UserPath answers the user policy path: $XDG_CONFIG_HOME/gard/policy.json, or ~/.config/gard/policy.json.
func UserPath(getenv func(string) string, home string) string {
	if dir := getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "gard", "policy.json")
	}
	return filepath.Join(home, ".config", "gard", "policy.json")
}

// RepoRoot answers the nearest folder at or above dir that holds a .git entry, or "" when there is none.
func RepoRoot(dir string) string {
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	dir = filepath.Clean(dir)
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// SessionDir answers the folder of the Codex session records: $XDG_STATE_HOME/gard/codex-sessions, or
// ~/.local/state/gard/codex-sessions.
func SessionDir(getenv func(string) string, home string) string {
	if dir := getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "gard", "codex-sessions")
	}
	return filepath.Join(home, ".local", "state", "gard", "codex-sessions")
}

// RepoPath answers the repository policy path for a repository root.
func RepoPath(root string) string {
	return filepath.Join(root, ".gard", "policy.json")
}

// Load answers the merged policy for a working folder: the default, then the user policy, then the repository
// policy of the repository that holds cwd. A missing optional file is skipped; any other problem is an *Error.
func Load(getenv func(string) string, home, cwd string) (*Policy, error) {
	p, err := Default()
	if err != nil {
		return nil, err
	}
	userPath := UserPath(getenv, home)
	p.protect(filepath.Dir(userPath))
	p.protect(SessionDir(getenv, home))
	p.protectHome(getenv("CODEX_HOME"), home, codexHomeNames)
	p.protectHome(getenv("CLAUDE_CONFIG_DIR"), home, claudeHomeNames)
	if data, ok, err := read(userPath); err != nil {
		return nil, &Error{File: userPath, Err: err}
	} else if ok {
		if err := p.addUser(data, userPath); err != nil {
			return nil, &Error{File: userPath, Err: err}
		}
	}
	if root := RepoRoot(cwd); root != "" {
		repoPath := RepoPath(root)
		if data, ok, err := read(repoPath); err != nil {
			return nil, &Error{File: repoPath, Err: err}
		} else if ok {
			if err := p.addRepo(data, repoPath); err != nil {
				return nil, &Error{File: repoPath, Err: err}
			}
		}
	}
	return p, nil
}

// protect adds a folder that gard loads a policy from to the control and sensitive paths, so an agent cannot
// rewrite its own gates where that folder lies outside the default locations.
func (p *Policy) protect(dir string) {
	re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(filepath.Clean(dir)) + "(/|$)")
	p.Control = append(p.Control, re)
	p.Sensitive = append(p.Sensitive, re)
}

// The instruction files, folders, settings, hooks, and rules an agent loads from its home folder.
const (
	codexHomeNames  = `(agents(\.override)?\.md|rules|prompts|agents|skills|safety|config\.toml|hooks\.json)`
	claudeHomeNames = `(claude(\.local)?\.md|rules|agents|skills|commands|output-styles|hooks|settings(\.local)?\.json)`
)

// protectHome adds the files an agent loads from a home folder that an environment variable moved, so a home whose
// path names neither agent stays protected. A home under the user's home folder matches by its path below it, so
// the spellings with ~ and $HOME match too.
func (p *Policy) protectHome(dir, home, names string) {
	if dir == "" || !filepath.IsAbs(dir) {
		return
	}
	dir = filepath.Clean(dir)
	base := regexp.QuoteMeta(dir)
	if rel, err := filepath.Rel(filepath.Clean(home), dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		base = "(^|/)" + regexp.QuoteMeta(rel)
	}
	re := regexp.MustCompile("(?i)" + base + "/" + names + "($|[^a-z0-9._-])")
	p.Control = append(p.Control, re)
	p.Sensitive = append(p.Sensitive, re)
}

// read answers a file's bytes, false when the file does not exist, or an error.
func read(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func (p *Policy) addRepo(data []byte, source string) error {
	var f repoFile
	if err := decode(data, &f); err != nil {
		return err
	}
	if f.Schema != Schema {
		return fmt.Errorf("schema %q; this gard reads %q", f.Schema, Schema)
	}
	first := len(p.Gates)
	if err := p.addGates(f.Gates, f.Variables, f.Control, source); err != nil {
		return err
	}
	for i := first; i < len(p.Gates); i++ {
		p.Gates[i].Repo = true
	}
	p.Sources = append(p.Sources, source)
	return nil
}

func (p *Policy) addUser(data []byte, source string) error {
	var f userFile
	if err := decode(data, &f); err != nil {
		return err
	}
	if f.Schema != Schema {
		return fmt.Errorf("schema %q; this gard reads %q", f.Schema, Schema)
	}
	if err := p.addGates(f.Gates, f.Variables, f.Control, source); err != nil {
		return err
	}
	if f.Standing != nil {
		for _, tool := range f.Standing.Tools {
			if tool.Name == "" || strings.ContainsAny(tool.Name, "/ ") || tool.Name != strings.ToLower(tool.Name) {
				return fmt.Errorf("standing tool %q: use a lowercase command name without a path", tool.Name)
			}
			p.Standing[tool.Name] = Standing{PathSubcommands: set(tool.PathSubcommands)}
		}
	}
	if f.Confirmed != nil {
		for _, family := range f.Confirmed.Families {
			if !Families[family] {
				return fmt.Errorf("confirmed family %q: gard knows no such family", family)
			}
			p.Families[family] = true
		}
		for _, form := range f.Confirmed.Forms {
			if len(form) == 0 || form[0] == "" {
				return errors.New("a confirmed form needs at least its command word")
			}
			p.Forms = append(p.Forms, form)
		}
	}
	for _, e := range f.Exemptions {
		exemption, err := buildExemption(e)
		if err != nil {
			return err
		}
		p.Exemptions = append(p.Exemptions, exemption)
	}
	if f.Log != nil {
		switch f.Log.Command {
		case "hash", "full", "none":
			p.LogCommand = f.Log.Command
		default:
			return fmt.Errorf("log command %q: use hash, full, or none", f.Log.Command)
		}
	}
	p.Sources = append(p.Sources, source)
	return nil
}

func (p *Policy) addGates(gates []gateFile, variables []string, control *controlFile, source string) error {
	for _, g := range gates {
		if len(g.Words) == 0 {
			return errors.New("a gate needs at least one word")
		}
		gate := Gate{Reason: g.Reason, Source: source}
		for _, raw := range g.Words {
			var one string
			var many []string
			switch {
			case json.Unmarshal(raw, &one) == nil && one != "":
				gate.Words = append(gate.Words, []string{one})
			case json.Unmarshal(raw, &many) == nil && len(many) > 0:
				if slices.Contains(many, "") {
					return errors.New("a gate word is empty")
				}
				gate.Words = append(gate.Words, many)
			default:
				return fmt.Errorf("gate word %s: use a word or a list of words", raw)
			}
		}
		if g.PassLast != nil {
			if g.PassLast.TempFile == nil {
				return fmt.Errorf("gate %s: pass_last needs a temp_file check", gateName(gate.Words))
			}
			var err error
			if gate.PassLast, err = buildTempFile(g.PassLast.TempFile); err != nil {
				return fmt.Errorf("gate %s: pass_last: %w", gateName(gate.Words), err)
			}
		}
		p.Gates = append(p.Gates, gate)
	}
	for _, prefix := range variables {
		if prefix == "" {
			return errors.New("a variable prefix is empty")
		}
		p.Variables = append(p.Variables, Variable{Prefix: prefix, Source: source})
	}
	if control != nil {
		patterns, err := compile(control.Patterns, true)
		if err != nil {
			return err
		}
		p.Control = append(p.Control, patterns...)
		p.Sensitive = append(p.Sensitive, patterns...)
	}
	return nil
}

// gateName answers a gate's words as one line for an error, each position's choices joined by a bar.
func gateName(words [][]string) string {
	parts := make([]string, len(words))
	for i, choices := range words {
		parts[i] = strings.Join(choices, "|")
	}
	return strconv.Quote(strings.Join(parts, " "))
}

// buildTempFile checks a temp_file check's roots: at least one, each a clean absolute path.
func buildTempFile(t *tempFileFile) (*TempFile, error) {
	if len(t.Roots) == 0 {
		return nil, errors.New("a temp_file check needs at least one root")
	}
	for _, root := range t.Roots {
		if !filepath.IsAbs(root) || filepath.Clean(root) != root {
			return nil, fmt.Errorf("temp_file root %q must be a clean absolute path", root)
		}
	}
	return &TempFile{Roots: t.Roots, MayBeMissing: t.MayBeMissing}, nil
}

func buildExemption(e exemptionFile) (Exemption, error) {
	out := Exemption{Name: e.Name, Script: e.Script}
	if e.Name == "" {
		return out, errors.New("an exemption needs a name")
	}
	if e.Origin == "" {
		return out, fmt.Errorf("exemption %q needs an origin pattern", e.Name)
	}
	var err error
	if out.Origin, err = full(e.Origin); err != nil {
		return out, fmt.Errorf("exemption %q: %w", e.Name, err)
	}
	clean := filepath.Clean(e.Script)
	if e.Script == "" || filepath.IsAbs(e.Script) || clean != e.Script || strings.HasPrefix(clean, "..") || strings.HasPrefix(clean, "./") {
		return out, fmt.Errorf("exemption %q: script %q must be a clean path relative to the repository root", e.Name, e.Script)
	}
	if len(e.Forms) == 0 {
		return out, fmt.Errorf("exemption %q needs at least one form", e.Name)
	}
	for _, f := range e.Forms {
		form := Form{Background: f.Background}
		if f.Codex != nil {
			if f.Codex.SandboxPermissions == "" && !f.Codex.Justification {
				return out, fmt.Errorf("exemption %q: a codex object needs sandbox_permissions or justification", e.Name)
			}
			form.Codex = &Codex{SandboxPermissions: f.Codex.SandboxPermissions, Justification: f.Codex.Justification}
		}
		switch f.Background {
		case "required", "allowed", "forbidden":
		default:
			return out, fmt.Errorf("exemption %q: background %q: use required, allowed, or forbidden", e.Name, f.Background)
		}
		for _, s := range f.Args {
			slot, err := buildSlot(s)
			if err != nil {
				return out, fmt.Errorf("exemption %q: %w", e.Name, err)
			}
			form.Args = append(form.Args, slot)
		}
		out.Forms = append(out.Forms, form)
	}
	return out, nil
}

func buildSlot(s slotFile) (Slot, error) {
	var slot Slot
	count := 0
	if s.Literal != nil {
		count++
		slot.Literal = s.Literal
	}
	if s.OneOf != nil {
		count++
		if len(s.OneOf) == 0 {
			return slot, errors.New("an empty one_of list")
		}
		slot.OneOf = s.OneOf
	}
	if s.Pattern != nil {
		count++
		re, err := full(*s.Pattern)
		if err != nil {
			return slot, err
		}
		slot.Pattern = re
	}
	if s.TempFile != nil {
		count++
		var err error
		if slot.TempFile, err = buildTempFile(s.TempFile); err != nil {
			return slot, err
		}
	}
	if s.Source != nil {
		count++
		if *s.Source == "" {
			return slot, errors.New("an empty source spelling")
		}
		slot.Source = s.Source
	}
	if count != 1 {
		return slot, fmt.Errorf("an argument slot sets %d kinds; set exactly one of literal, one_of, pattern, temp_file, or source", count)
	}
	return slot, nil
}
