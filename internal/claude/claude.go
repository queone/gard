// Package claude answers Claude Code's PreToolUse hook: it denies every tool call while a freeze file exists, sends
// each hard-gated shell command to the Director's prompt, allows exempt and standing forms, and leaves every other
// call to Claude Code's own rules.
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

type payload struct {
	ToolName  *string                    `json:"tool_name"`
	ToolInput map[string]json.RawMessage `json:"tool_input"`
	Cwd       string                     `json:"cwd"`
}

// Handle answers one hook input with the hook output: a JSON decision, or nothing when gard makes no decision.
func Handle(input []byte, env Env) (out []byte) {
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
		Tool: tool, Command: command, Background: background || tool == "Monitor", Fields: fields, Cwd: cwd,
	})
	if result.Decision == gate.Allow {
		if reason, frozen := Frozen(env.Home, defaults.FreezePath); frozen {
			result = gate.Result{Decision: gate.Deny, Gates: []string{"freeze"}, Reason: reason, Programs: result.Programs}
		}
	}
	return result, tool, cwd, command, true, mode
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
