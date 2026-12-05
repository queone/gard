// Package codex answers Codex's SessionStart, PreToolUse, and PermissionRequest hooks. A Codex hook cannot show a
// prompt, so gard works beside Codex's native rules: a hard-gated command spelled so that a rule the session loaded
// prompts for it gets no decision, and every other hard-gated spelling, control-path write, and control-file patch is
// denied. At session start gard records the rules the session loaded and tells the agent how the gates work. When Codex asks to run a command outside its
// sandbox, gard approves only exempt forms and bounded reads.
package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/queone/gard/internal/claude"
	"github.com/queone/gard/internal/gate"
	"github.com/queone/gard/internal/logbook"
	"github.com/queone/gard/internal/policy"
	"github.com/queone/gard/internal/shell"
)

// Events.
const (
	PreToolUse        = "PreToolUse"
	PermissionRequest = "PermissionRequest"
)

// basicFields are the only fields a standing, confirmed, or build call may carry in a permission request.
var basicFields = map[string]bool{"command": true, "description": true}

type payload struct {
	Event     string                     `json:"hook_event_name"`
	ToolName  *string                    `json:"tool_name"`
	ToolInput map[string]json.RawMessage `json:"tool_input"`
	Cwd       string                     `json:"cwd"`
	SessionID string                     `json:"session_id"`
	Source    string                     `json:"source"`
}

// Guidance is what gard tells a Codex session about its gates when the session starts.
const Guidance = "gard guards this session's tool calls. Codex asks the person before a gated command in its plain " +
	"spelling, such as git push or a release; gard denies every other spelling, so run a gated command alone and " +
	"plainly. gard denies every edit of an agent control file, by shell command or apply_patch: instruction files " +
	"such as AGENTS.md and AGENTS.override.md, agent settings, hooks, rules, skills, and gard's own policy. Ask the " +
	"person to make such an edit. Never work around a denial."

type outcome struct {
	result     gate.Result
	event      string
	tool       string
	cwd        string
	command    string
	hasCommand bool
	mode       string
	message    string
}

// Handle answers one Codex hook input with the hook output: a JSON decision, or nothing when gard leaves the call to
// Codex.
func Handle(input []byte, env claude.Env) []byte {
	o := decide(input, env)
	if env.Log {
		entry := logbook.Entry{Agent: "codex", Event: o.event, Tool: o.tool, Repo: policy.RepoRoot(o.cwd),
			Decision: o.result.Decision, Gates: o.result.Gates, Programs: o.result.Programs}
		_ = logbook.Write(logbook.Dir(env.Getenv, env.Home), entry, o.command, o.hasCommand, o.mode)
	}
	reason := claude.Layout(claude.Tag + o.result.Reason)
	var answer any
	switch {
	case o.event == SessionStart:
		start := map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName": SessionStart, "additionalContext": Guidance,
		}}
		if o.message != "" {
			start["systemMessage"] = o.message
		}
		answer = start
	case o.result.Decision == gate.None:
		return nil
	case o.event == PermissionRequest:
		decision := map[string]string{"behavior": o.result.Decision}
		if o.result.Decision == gate.Deny {
			decision["message"] = reason
		}
		answer = map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": PermissionRequest, "decision": decision}}
	default:
		answer = map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName": PreToolUse, "permissionDecision": gate.Deny, "permissionDecisionReason": reason,
		}}
	}
	out, _ := json.Marshal(answer)
	return append(out, '\n')
}

func decide(input []byte, env claude.Env) (o outcome) {
	o.mode, o.event = "hash", PreToolUse
	var p payload
	parseErr := json.Unmarshal(input, &p)
	if parseErr == nil && p.Event == PermissionRequest {
		o.event = PermissionRequest
	}
	defer func() {
		if r := recover(); r != nil {
			o.result = denied("engine", fmt.Sprintf("gard failed, so the call is denied (%v).", r))
		}
	}()
	if parseErr == nil && p.Event == SessionStart {
		o.event = SessionStart
		o.cwd = p.Cwd
		var g string
		g, o.message = sessionStart(env, p.SessionID, p.Source)
		o.result = gate.Result{Decision: gate.None, Gates: []string{g}}
		if sizeGate, message := instructionSize(env, p.Cwd); sizeGate != "" {
			o.result.Gates = append(o.result.Gates, sizeGate)
			if o.message != "" {
				o.message += "\n"
			}
			o.message += message
		}
		return o
	}
	defaults, err := policy.Default()
	if err != nil {
		o.result = denied("engine", err.Error())
		return o
	}
	if reason, frozen := claude.Frozen(env.Home, defaults.FreezePath); frozen {
		o.result = denied("freeze", reason)
		return o
	}
	if parseErr == nil && p.ToolName == nil {
		parseErr = errors.New("no tool_name")
	}
	if parseErr != nil {
		o.result = unreadable(parseErr)
		return o
	}
	o.tool, o.cwd = *p.ToolName, p.Cwd
	if p.Event != PreToolUse && p.Event != PermissionRequest {
		o.result = gate.Result{Decision: gate.None}
		return o
	}
	merged, err := policy.Load(env.Getenv, env.Home, o.cwd)
	if err != nil {
		o.result = denied("policy", err.Error())
		return o
	}
	o.mode = merged.LogCommand
	if o.tool != "Bash" && o.tool != "apply_patch" || o.tool == "apply_patch" && p.Event != PreToolUse {
		o.result = gate.Result{Decision: gate.None}
		return o
	}
	if p.ToolInput == nil {
		o.result = unreadable(errors.New("no tool_input object"))
		return o
	}
	if raw, ok := p.ToolInput["command"]; ok {
		o.hasCommand = json.Unmarshal(raw, &o.command) == nil
	}
	if !o.hasCommand {
		o.result = unreadable(errors.New("tool_input.command is not text"))
		return o
	}
	if o.tool == "apply_patch" {
		o.result = patch(merged, o.command, o.cwd)
		o.hasCommand = false
		return o
	}
	var background bool
	if raw, ok := p.ToolInput["run_in_background"]; ok {
		background = string(raw) == "true"
	}
	if p.Event == PreToolUse {
		o.result = preToolUse(merged, o.command, background, o.cwd, env.Home, sessionRules(env, p.SessionID),
			RulesPath(env.Getenv, env.Home))
		return o
	}
	o.result = permission(merged, p.ToolInput, o.command, background, o.cwd, env.Home)
	if o.result.Decision == gate.Allow {
		if reason, frozen := claude.Frozen(env.Home, defaults.FreezePath); frozen {
			o.result = denied("freeze", reason)
		}
	}
	return o
}

// preToolUse leaves a command to Codex when it reaches no gate, or only gates whose rule, among the rules the
// session loaded, prompts for it as spelled; it denies every other gated command, since a Codex hook cannot ask.
func preToolUse(p *policy.Policy, command string, background bool, cwd, home string, rules []gate.Rule, rulesPath string) gate.Result {
	req := gate.Request{Tool: gate.CodexShell, Command: command, Background: background, Cwd: cwd, Home: home, Rules: rules}
	r := gate.Decide(p, req)
	switch {
	case r.Decision != gate.Ask:
		return gate.Result{Decision: gate.None, Gates: r.Gates, Programs: r.Programs}
	case r.Native:
		return gate.Result{Decision: gate.None, Gates: append([]string{"native"}, r.Gates...), Programs: r.Programs}
	}
	r.Decision = gate.Deny
	req.Rules = nil
	if gate.Decide(p, req).Native {
		r.Reason += fmt.Sprintf("\nThis Codex session did not load a rule that prompts for this command, so gard denies "+
			"it. Run `gard rules codex > %s`, then start a new Codex session rather than resuming one.", rulesPath)
		return r
	}
	r.Reason += "\nCodex cannot ask here, so gard denies the call. Run a gated command in its plain spelling, such as " +
		"`git push` or `./build.sh VERSION`, so Codex's own prompt applies; the Director makes control-file edits."
	return r
}

// permission approves an exempt form with only the fields it accepts, and a standing form, confirmed read, or
// non-release build call that carries only a command and a description. Every other request is left to Codex.
func permission(p *policy.Policy, input map[string]json.RawMessage, command string, background bool, cwd, home string) gate.Result {
	fields := make([]string, 0, len(input))
	codexValues := map[string]string{}
	basic := true
	for field, raw := range input {
		fields = append(fields, field)
		basic = basic && basicFields[field]
		if gate.CodexFields[field] {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return gate.Result{Decision: gate.None}
			}
			codexValues[field] = value
		}
	}
	slices.Sort(fields)
	r := gate.Decide(p, gate.Request{Tool: "Bash", Command: command, Background: background, Fields: fields,
		Cwd: cwd, Home: home, Codex: codexValues})
	exempt := len(r.Gates) == 1 && strings.HasPrefix(r.Gates[0], "exemption:")
	switch {
	case r.Decision == gate.Allow && (exempt || basic):
		return r
	case r.Decision == gate.None && basic && slices.Equal(r.Gates, []string{"confirmed"}):
		return gate.Result{Decision: gate.Allow, Gates: r.Gates, Programs: r.Programs}
	case r.Decision == gate.None && basic && len(r.Gates) == 0:
		if file, err := shell.Parse(command); err == nil && gate.BuildCall(p, file) {
			return gate.Result{Decision: gate.Allow, Gates: []string{"build"}, Programs: r.Programs}
		}
	}
	return gate.Result{Decision: gate.None, Gates: r.Gates, Programs: r.Programs}
}

var patchHeader = regexp.MustCompile(`^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+)$`)

// patch denies an apply_patch edit that touches a control path, or one gard cannot read.
func patch(p *policy.Policy, text, cwd string) gate.Result {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "*** Begin Patch" {
		return denied("patch", "gard cannot read this apply_patch edit (no *** Begin Patch line), so it is denied.")
	}
	var paths, hits []string
	for _, line := range lines[1:] {
		if m := patchHeader.FindStringSubmatch(line); m != nil {
			paths = append(paths, strings.TrimSpace(m[1]))
		}
	}
	if len(paths) == 0 {
		return denied("patch", "gard finds no file in this apply_patch edit, so it is denied.")
	}
	for _, path := range paths {
		full := path
		if !filepath.IsAbs(path) && cwd != "" {
			full = filepath.Join(cwd, path)
		}
		if gate.ControlPath(p, path) || gate.ControlPath(p, full) {
			hits = append(hits, path)
		}
	}
	if len(hits) == 0 {
		return gate.Result{Decision: gate.None, Gates: []string{}, Programs: []string{"apply_patch"}}
	}
	return gate.Result{Decision: gate.Deny, Gates: []string{"control"}, Programs: []string{"apply_patch"},
		Reason: fmt.Sprintf("this apply_patch edit touches a control path, %s. Codex cannot ask for it here, so gard "+
			"denies it; the Director makes this edit.", strings.Join(hits, ", "))}
}

func denied(g, reason string) gate.Result {
	return gate.Result{Decision: gate.Deny, Gates: []string{g}, Reason: reason}
}

func unreadable(err error) gate.Result {
	return denied("input", fmt.Sprintf("the hook could not read its input (%v), so the call is denied.", err))
}
