package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func invoke(t *testing.T, stdin string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr, func(key string) string { return env[key] })
	return code, stdout.String(), stderr.String()
}

func emptyEnv(t *testing.T) map[string]string {
	dir := t.TempDir()
	return map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "XDG_STATE_HOME": filepath.Join(dir, "state")}
}

func TestHelpAndVersion(t *testing.T) {
	env := emptyEnv(t)
	_, want, _ := invoke(t, "", env, "-h")
	for _, flag := range []string{"-?", "--help", "help"} {
		code, out, errOut := invoke(t, "", env, flag)
		if code != 0 || out != want || errOut != "" {
			t.Errorf("%s: want the same help with exit 0, got %d %q %q", flag, code, out, errOut)
		}
	}
	lines := strings.Split(want, "\n")
	if lines[0] != "gard v"+programVersion || lines[2] != "github.com/queone/gard" || lines[3] != "" || lines[4] != "Usage" {
		t.Errorf("help header: %q", lines[:5])
	}
	if strings.Contains(want, "\x1b") {
		t.Errorf("help carries an escape sequence without a terminal")
	}
	for _, flag := range []string{"-v", "--version", "version"} {
		code, out, _ := invoke(t, "", env, flag)
		if code != 0 || out != "gard v"+programVersion+"\n" {
			t.Errorf("%s: got %d %q", flag, code, out)
		}
	}
	for _, command := range []string{"hook", "rules", "check", "policy"} {
		_, page, _ := invoke(t, "", env, "help", command)
		for _, flag := range []string{"-h", "-?", "--help"} {
			code, out, _ := invoke(t, "", env, command, flag)
			if code != 0 || out != page || !strings.HasPrefix(out, "gard v"+programVersion+"\n") {
				t.Errorf("%s %s: want the command's help page, got %d %q", command, flag, code, out)
			}
		}
	}
	for _, args := range [][]string{{}, {"nope"}, {"help", "nope"}, {"version", "x"}, {"hook"}, {"hook", "other"}, {"rules"}, {"rules", "claude"}, {"check"}, {"check", "-x", "ls"}, {"policy", "x"}} {
		if code, _, _ := invoke(t, "", env, args...); code != 2 {
			t.Errorf("%v: want exit 2, got %d", args, code)
		}
	}
}

func TestCheckFlagsShortAndLong(t *testing.T) {
	env := emptyEnv(t)
	dir := t.TempDir()
	for _, args := range [][]string{
		{"check", "-d", dir, "-b", "--", "git push"},
		{"check", "--dir", dir, "--background", "--", "git push"},
		{"check", "--dir=" + dir, "-b", "git", "push"},
	} {
		code, out, errOut := invoke(t, "", env, args...)
		if code != 0 || !strings.Contains(out, "decision: ask") || !strings.Contains(out, "Background: yes.") {
			t.Errorf("%v: got %d %q %q", args, code, out, errOut)
		}
	}
	code, out, _ := invoke(t, "", env, "check", "--", "ls")
	if code != 0 || !strings.HasPrefix(out, "decision: none\n") {
		t.Errorf("check ls: got %d %q", code, out)
	}
	if code, _, errOut := invoke(t, "", env, "check", "-d", filepath.Join(dir, "missing"), "ls"); code != 1 || !strings.Contains(errOut, "pass an existing folder") {
		t.Errorf("a missing folder: got %d %q", code, errOut)
	}
}

func TestPolicyFlagsShortAndLong(t *testing.T) {
	env := emptyEnv(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"policy", "-d", dir}, {"policy", "--dir", dir}} {
		code, out, _ := invoke(t, "", env, args...)
		if code != 0 || !strings.Contains(out, `"sources": [`) || !strings.Contains(out, `"default"`) {
			t.Errorf("%v: got %d %q", args, code, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(env["XDG_CONFIG_HOME"], "gard"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env["XDG_CONFIG_HOME"], "gard/policy.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := invoke(t, "", env, "policy", "-d", dir); code != 1 || !strings.Contains(errOut, "fix or remove it") {
		t.Errorf("a broken user policy: got %d %q", code, errOut)
	}
}

func TestBinaryHasNoNetworkPackage(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("list the binary's packages with go list: %v", err)
	}
	for pkg := range strings.SplitSeq(string(out), "\n") {
		if pkg == "net" || strings.HasPrefix(pkg, "net/") {
			t.Errorf("gard depends on %s; gard makes no network call", pkg)
		}
	}
}

func TestLicenseIsMIT(t *testing.T) {
	data, err := os.ReadFile("../../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, "MIT License\n") || !strings.Contains(text, "Copyright (c) 2026 The gard authors\n") ||
		!strings.Contains(text, "Permission is hereby granted, free of charge") {
		t.Errorf("LICENSE is not the MIT License held by The gard authors")
	}
}

func TestExampleSettingsRegisterGard(t *testing.T) {
	data, err := os.ReadFile("../../examples/claude-settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command   string `json:"command"`
					Timeout   int    `json:"timeout"`
					OnFailure string `json:"onFailure"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
			SessionStart []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command   string `json:"command"`
					Timeout   int    `json:"timeout"`
					OnFailure string `json:"onFailure"`
				} `json:"hooks"`
			} `json:"SessionStart"`
		} `json:"hooks"`
		Permissions struct {
			Ask []string `json:"ask"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	entry := settings.Hooks.PreToolUse
	if len(entry) != 1 || entry[0].Matcher != "*" || len(entry[0].Hooks) != 1 {
		t.Fatalf("want one PreToolUse entry for every tool, got %+v", entry)
	}
	h := entry[0].Hooks[0]
	if !strings.HasSuffix(h.Command, "gard\" hook claude") || h.Timeout != 10 || h.OnFailure != "block" {
		t.Errorf("want gard hook claude with timeout 10 and onFailure block, got %+v", h)
	}
	start := settings.Hooks.SessionStart
	if len(start) != 1 || start[0].Matcher != "" || len(start[0].Hooks) != 1 {
		t.Fatalf("want one SessionStart entry for every source, got %+v", start)
	}
	if s := start[0].Hooks[0]; !strings.HasSuffix(s.Command, "gard\" hook claude") || s.Timeout != 10 || s.OnFailure != "" {
		t.Errorf("want gard hook claude at session start with timeout 10 and no onFailure, got %+v", s)
	}
	if !slices.Contains(settings.Permissions.Ask, "Edit(//**/AGENTS.md)") || !slices.Contains(settings.Permissions.Ask, "Edit(~/.config/gard/**)") {
		t.Errorf("the example lacks the control-file edit prompts: %v", settings.Permissions.Ask)
	}
}

func TestRulesCodexPrintsThePromptRules(t *testing.T) {
	env := emptyEnv(t)
	code, out, errOut := invoke(t, "", env, "rules", "codex")
	if code != 0 || !strings.HasPrefix(out, "# Generated by gard v"+programVersion) || !strings.Contains(out, `decision = "prompt"`) ||
		!strings.Contains(out, `"push"`) {
		t.Errorf("got %d %q %q", code, out, errOut)
	}
}

func TestHookCodexDeniesAnEvasiveSpelling(t *testing.T) {
	env := emptyEnv(t)
	t.Setenv("HOME", t.TempDir())
	input := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"env git push"}}`
	code, out, _ := invoke(t, input, env, "hook", "codex")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Errorf("got %d %q", code, out)
	}
	plain := `{"hook_event_name":"PreToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"git push"}}`
	if code, out, _ := invoke(t, plain, env, "hook", "codex"); code != 0 || !strings.Contains(out, "new Codex session") {
		t.Errorf("a plain git push before the session started: want a deny naming a new session, got %d %q", code, out)
	}
	env["CODEX_HOME"] = filepath.Join(t.TempDir(), "codex")
	start := `{"hook_event_name":"SessionStart","session_id":"s1","source":"startup"}`
	if code, out, _ := invoke(t, start, env, "hook", "codex"); code != 0 || !strings.Contains(out, "systemMessage") {
		t.Errorf("a startup without a rules file: want a system message, got %d %q", code, out)
	}
	_, rules, _ := invoke(t, "", env, "rules", "codex")
	if err := os.MkdirAll(filepath.Join(env["CODEX_HOME"], "rules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env["CODEX_HOME"], "rules/gard.rules"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := invoke(t, start, env, "hook", "codex"); code != 0 || strings.Contains(out, "systemMessage") ||
		!strings.Contains(out, "additionalContext") {
		t.Errorf("a startup with matching rules: want only the guidance, got %d %q", code, out)
	}
	if code, out, _ := invoke(t, plain, env, "hook", "codex"); code != 0 || out != "" {
		t.Errorf("a plain git push: want no answer, got %d %q", code, out)
	}
}

func TestExampleCodexHooksRegisterGard(t *testing.T) {
	data, err := os.ReadFile("../../examples/codex-hooks.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	for event, matcher := range map[string]string{"SessionStart": "", "PreToolUse": ".*", "PermissionRequest": "Bash"} {
		entries := file.Hooks[event]
		if len(entries) != 1 || entries[0].Matcher != matcher || len(entries[0].Hooks) != 1 ||
			!strings.HasSuffix(entries[0].Hooks[0].Command, "gard\" hook codex") {
			t.Errorf("%s: want one gard hook codex entry with matcher %q, got %+v", event, matcher, entries)
		}
	}
}

func TestHookClaudeAnswersOnStdout(t *testing.T) {
	env := emptyEnv(t)
	t.Setenv("HOME", t.TempDir())
	code, out, _ := invoke(t, `{"tool_name":"Bash","tool_input":{"command":"git push"}}`, env, "hook", "claude")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"ask"`) {
		t.Errorf("got %d %q", code, out)
	}
	code, out, _ = invoke(t, `{"tool_name":"Bash","tool_input":{"command":"ls"}}`, env, "hook", "claude")
	if code != 0 || out != "" {
		t.Errorf("got %d %q", code, out)
	}
}
