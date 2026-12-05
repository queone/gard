// Package claude answers Claude Code's PreToolUse and SessionStart hooks: it denies every tool call while a freeze
// file exists, sends each hard-gated shell command and each file edit of a control path to the Director's prompt,
// allows exempt and standing forms, and leaves every other call to Claude Code's own rules. At session start it
// tells the agent how the gates work.
package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/queone/gard/internal/gate"
	"github.com/queone/gard/internal/logbook"
	"github.com/queone/gard/internal/policy"
)

// Tag starts every reason, so the prompt shows which hook decided.
const Tag = "gard: "

// Width is the longest line of a reason, so the prompt shows one finding per line.
const Width = 120

// Env is what one hook run reads from its surroundings.
type Env struct {
	Getenv func(string) string
	Home   string
	// Log turns the decision log on.
	Log bool
}

// Guidance is what gard tells a Claude Code session about its gates when the session starts.
const Guidance = "gard guards this session's tool calls. It asks the person before a git or GitHub write, a release, " +
	"a cloud change, or a write to an agent control file: instruction files such as AGENTS.md and CLAUDE.md, agent " +
	"settings, hooks, rules, skills, and gard's own policy. Change a control file only when the person asked for it, " +
	"preferably with the file-edit tool, whose prompt shows a diff. Run a gated command alone, so its prompt shows only " +
	"that command. Treat each prompt as the person's decision, and never work around a refusal."

// fileTools names the field that holds the path each Claude Code file-edit tool writes.
var fileTools = map[string]string{"Write": "file_path", "Edit": "file_path", "MultiEdit": "file_path",
	"NotebookEdit": "notebook_path"}

type payload struct {
	Event     string                     `json:"hook_event_name"`
	ToolName  *string                    `json:"tool_name"`
	ToolInput map[string]json.RawMessage `json:"tool_input"`
	Cwd       string                     `json:"cwd"`
}

// Handle answers one hook input with the hook output: a JSON decision, or nothing when gard makes no decision.
func Handle(input []byte, env Env) (out []byte) {
	var head payload
	if json.Unmarshal(input, &head) == nil && head.Event == "SessionStart" {
		if env.Log {
			entry := logbook.Entry{Agent: "claude", Event: "SessionStart", Repo: policy.RepoRoot(head.Cwd),
				Decision: gate.None, Gates: []string{"guidance"}}
			_ = logbook.Write(logbook.Dir(env.Getenv, env.Home), entry, "", false, "hash")
		}
		out, _ = json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName": "SessionStart", "additionalContext": Guidance,
		}})
		return append(out, '\n')
	}
	result, tool, cwd, command, hasCommand, mode := decide(input, env)
	if env.Log {
		entry := logbook.Entry{Agent: "claude", Event: "PreToolUse", Tool: tool, Repo: policy.RepoRoot(cwd),
			Decision: result.Decision, Gates: result.Gates, Programs: result.Programs}
		_ = logbook.Write(logbook.Dir(env.Getenv, env.Home), entry, command, hasCommand, mode)
	}
	if result.Decision == gate.None {
		return nil
	}
	answer := map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       result.Decision,
		"permissionDecisionReason": Layout(Tag + result.Reason),
	}}
	out, _ = json.Marshal(answer)
	return append(out, '\n')
}

func decide(input []byte, env Env) (result gate.Result, tool, cwd, command string, hasCommand bool, mode string) {
	mode = "hash"
	defer func() {
		if r := recover(); r != nil {
			result = gate.Result{Decision: gate.Ask, Gates: []string{"engine"},
				Reason: fmt.Sprintf("gard failed, so the Director decides (%v).", r)}
		}
	}()
	defaults, err := policy.Default()
	if err != nil {
		return gate.Result{Decision: gate.Ask, Gates: []string{"engine"}, Reason: err.Error()}, "", "", "", false, mode
	}
	if reason, frozen := Frozen(env.Home, defaults.FreezePath); frozen {
		return gate.Result{Decision: gate.Deny, Gates: []string{"freeze"}, Reason: reason}, "", "", "", false, mode
	}
	var p payload
	if err := json.Unmarshal(input, &p); err != nil || p.ToolName == nil {
		if err == nil {
			err = errors.New("no tool_name")
		}
		return unreadable(err), "", "", "", false, mode
	}
	tool, cwd = *p.ToolName, p.Cwd
	merged, err := policy.Load(env.Getenv, env.Home, cwd)
	if err != nil {
		return gate.Result{Decision: gate.Ask, Gates: []string{"policy"}, Reason: err.Error()}, tool, cwd, "", false, mode
	}
	mode = merged.LogCommand
	if field, ok := fileTools[tool]; ok {
		return fileEdit(merged, tool, field, p.ToolInput, cwd), tool, cwd, "", false, mode
	}
	if tool != "Bash" && tool != "Monitor" {
		return gate.Result{Decision: gate.None}, tool, cwd, "", false, mode
	}
	if p.ToolInput == nil {
		return unreadable(errors.New("no tool_input object")), tool, cwd, "", false, mode
	}
	if raw, ok := p.ToolInput["command"]; ok {
		hasCommand = json.Unmarshal(raw, &command) == nil
	}
	if tool == "Bash" && !hasCommand {
		return unreadable(errors.New("tool_input.command is not text")), tool, cwd, "", false, mode
	}
	if !hasCommand {
		return gate.Result{Decision: gate.None}, tool, cwd, "", false, mode
	}
	var background bool
	if raw, ok := p.ToolInput["run_in_background"]; ok {
		background = string(raw) == "true"
	}
	fields := make([]string, 0, len(p.ToolInput))
	for field := range p.ToolInput {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	result = gate.Decide(merged, gate.Request{
		Tool: tool, Command: command, Background: background || tool == "Monitor", Fields: fields, Cwd: cwd, Home: env.Home,
	})
	if result.Decision == gate.Allow {
		if reason, frozen := Frozen(env.Home, defaults.FreezePath); frozen {
			result = gate.Result{Decision: gate.Deny, Gates: []string{"freeze"}, Reason: reason, Programs: result.Programs}
		}
	}
	return result, tool, cwd, command, true, mode
}

// fileEdit asks for a file-edit tool call whose path names a control path, as written or joined to the working
// folder, and for one whose path gard cannot read.
func fileEdit(p *policy.Policy, tool, field string, input map[string]json.RawMessage, cwd string) gate.Result {
	var path string
	raw, ok := input[field]
	if !ok || json.Unmarshal(raw, &path) != nil || path == "" {
		return unreadable(fmt.Errorf("tool_input.%s is not text", field))
	}
	full := path
	if !filepath.IsAbs(path) && filepath.IsAbs(cwd) {
		full = filepath.Join(cwd, path)
	}
	if !gate.ControlPath(p, path) && !gate.ControlPath(p, full) {
		return gate.Result{Decision: gate.None, Gates: []string{}, Programs: []string{tool}}
	}
	return gate.Result{Decision: gate.Ask, Gates: []string{"control"}, Programs: []string{tool},
		Reason: fmt.Sprintf("\n- this %s call writes a control path, %s", tool, path)}
}

func unreadable(err error) gate.Result {
	return gate.Result{Decision: gate.Ask, Gates: []string{"input"},
		Reason: fmt.Sprintf("the hook could not read its input (%v).", err)}
}

// Frozen answers why every call is denied while the freeze path exists, or false when no freeze is set. Any entry at
// the path counts; only "not found" means not frozen, and every other error denies.
func Frozen(home, freezePath string) (string, bool) {
	path := freezePath
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rest)
	}
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		return fmt.Sprintf("gard could not check the freeze file (%v), so every tool call is denied. "+
			"The Director repairs %s from a terminal.", err, filepath.Dir(path)), true
	}
	return fmt.Sprintf("the freeze file %s exists, so every tool call is denied. A freeze does not stop a command "+
		"that already runs. The Director clears it from a terminal: rm %s", path, path), true
}

// Layout answers a reason as lines of at most Width characters: each line of the text wraps at a space, and its
// later lines indent two spaces. A line's own leading indent stays.
func Layout(text string) string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		out = append(out, wrap(line)...)
	}
	return strings.Join(out, "\n")
}

func wrap(line string) []string {
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}
	indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
	var lines []string
	current := indent + words[0]
	for _, word := range words[1:] {
		if utf8.RuneCountInString(current)+1+utf8.RuneCountInString(word) <= Width {
			current += " " + word
			continue
		}
		lines = append(lines, current)
		current = "  " + word
	}
	lines = append(lines, current)
	var out []string
	for _, l := range lines {
		for utf8.RuneCountInString(l) > Width {
			runes := []rune(l)
			out = append(out, string(runes[:Width]))
			l = "  " + string(runes[Width:])
		}
		out = append(out, l)
	}
	return out
}
