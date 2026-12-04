package codex

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/queone/gard/internal/claude"
	"github.com/queone/gard/internal/gate"
	"github.com/queone/gard/internal/policy"
)

// world is a test environment: a temporary home, config, and state folder, with an optional user policy.
type world struct {
	t      *testing.T
	home   string
	config string
	state  string
}

func newWorld(t *testing.T, userPolicy []byte) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: filepath.Join(root, "home"), config: filepath.Join(root, "config"), state: filepath.Join(root, "state")}
	for _, dir := range []string{filepath.Join(w.home, ".local/state/agents"), filepath.Join(w.config, "gard"), w.state} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if userPolicy != nil {
		w.write(filepath.Join(w.config, "gard/policy.json"), userPolicy)
	}
	return w
}

func (w *world) write(path string, data []byte) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) env(log bool) claude.Env {
	vars := map[string]string{"XDG_CONFIG_HOME": w.config, "XDG_STATE_HOME": w.state, "HOME": w.home}
	return claude.Env{Getenv: func(key string) string { return vars[key] }, Home: w.home, Log: log}
}

// run answers the decision and reason for one hook input; no output is "none".
func (w *world) run(input any) (string, string) {
	w.t.Helper()
	text, ok := input.(string)
	if !ok {
		data, err := json.Marshal(input)
		if err != nil {
			w.t.Fatal(err)
		}
		text = string(data)
	}
	out := Handle([]byte(text), w.env(false))
	if len(out) == 0 {
		return "none", ""
	}
	var answer struct {
		Output struct {
			Event    string `json:"hookEventName"`
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
			Request  struct {
				Behavior string `json:"behavior"`
				Message  string `json:"message"`
			} `json:"decision"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		w.t.Fatalf("hook output is not JSON: %q", out)
	}
	if answer.Output.Event == PermissionRequest {
		return answer.Output.Request.Behavior, answer.Output.Request.Message
	}
	if answer.Output.Event != PreToolUse {
		w.t.Fatalf("hook output names event %q", answer.Output.Event)
	}
	return answer.Output.Decision, answer.Output.Reason
}

func call(event, tool, command, cwd string, more ...any) map[string]any {
	input := map[string]any{"command": command}
	for i := 0; i+1 < len(more); i += 2 {
		input[more[i].(string)] = more[i+1]
	}
	return map[string]any{"hook_event_name": event, "tool_name": tool, "cwd": cwd, "tool_input": input}
}

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../claude/testdata/user-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDecisionTableMatchesPreviousGuard(t *testing.T) {
	data, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Input    string `json:"input"`
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 500 {
		t.Fatalf("want the ported decision table, got %d cases", len(cases))
	}
	w := newWorld(t, fixture(t))
	for _, c := range cases {
		if got, reason := w.run(c.Input); got != c.Decision {
			t.Errorf("%s: want %s, got %s %q", c.Name, c.Decision, got, reason)
		}
	}
}

func TestFreezeDeniesBothEvents(t *testing.T) {
	w := newWorld(t, fixture(t))
	if err := os.WriteFile(filepath.Join(w.home, ".local/state/agents/freeze"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, input := range []any{
		call(PreToolUse, "Bash", "ls", w.home), call(PermissionRequest, "Bash", "go version", w.home),
		call(PreToolUse, "apply_patch", "*** Begin Patch\n*** Add File: x\n+x\n*** End Patch", w.home),
		call(PreToolUse, "Read", "", w.home), "not json",
	} {
		if decision, reason := w.run(input); decision != "deny" || !strings.Contains(reason, "freeze") {
			t.Errorf("%v: want a freeze deny, got %s %q", input, decision, reason)
		}
	}
}

func TestPatchTouchingAControlPathIsDenied(t *testing.T) {
	w := newWorld(t, nil)
	patch := func(lines ...string) map[string]any {
		return call(PreToolUse, "apply_patch", "*** Begin Patch\n"+strings.Join(lines, "\n")+"\n*** End Patch\n", "/tmp/repo")
	}
	for name, input := range map[string]any{
		"add":            patch("*** Add File: AGENTS.md", "+x"),
		"update":         patch("*** Update File: docs/a.md", "@@", "-a", "+b", "*** Update File: sub/AGENTS.md", "@@", "-a", "+b"),
		"delete":         patch("*** Delete File: .gard/policy.json"),
		"move":           patch("*** Update File: notes.md", "*** Move to: .claude/settings.json", "@@", "-a", "+b"),
		"absolute":       patch("*** Add File: /x/.config/gard/policy.json", "+{}"),
		"unreadable":     call(PreToolUse, "apply_patch", "just text", "/tmp/repo"),
		"no file":        patch("@@", "-a"),
		"not text input": map[string]any{"hook_event_name": PreToolUse, "tool_name": "apply_patch", "tool_input": map[string]any{"command": 1}},
	} {
		if decision, _ := w.run(input); decision != "deny" {
			t.Errorf("%s: want deny, got %s", name, decision)
		}
	}
	if decision, _ := w.run(patch("*** Add File: main.go", "+package main", "*** Update File: README.md", "@@", "-a", "+b")); decision != "none" {
		t.Errorf("a patch of ordinary files: want none, got %s", decision)
	}
	if decision, _ := w.run(call(PermissionRequest, "apply_patch", "*** Begin Patch\n*** Add File: AGENTS.md\n", "/tmp")); decision != "none" {
		t.Errorf("a permission request for a patch: want none, got %s", decision)
	}
}

func TestShellCommandsThatNoNativeRuleCoversAreDenied(t *testing.T) {
	w := newWorld(t, nil)
	for _, command := range []string{"cp x AGENTS.md", "sd a b .gard/policy.json", "git commit -m x AGENTS.md",
		"\"$PY\" x.py", "git stash \"$A\"", "env -S 'git push'", "timeout \"$T\" git push", "X=1 git push",
		"env git push", "git -C /tmp/x push", "/x/build.sh v1.2.3", "command git push", "cat AGENTS.md; cp x AGENTS.md",
		"cat AGENTS.md | python3 x.py"} {
		if decision, reason := w.run(call(PreToolUse, "Bash", command, "/tmp")); decision != "deny" || !strings.Contains(reason, "Codex cannot ask") {
			t.Errorf("%q: want deny, got %s %q", command, decision, reason)
		}
	}
	for _, command := range []string{"git push", "/usr/local/bin/git push", "/bin/git tag v1", "gh pr create", "./build.sh v1.2.3 x",
		"sh build.sh v1.2.3", "aws s3 cp a s3://b", "cat AGENTS.md", "ls", "go test ./...", "cat AGENTS.md; govna version",
		"nl -ba AGENTS.md | sed -n '1,9p'"} {
		if decision, reason := w.run(call(PreToolUse, "Bash", command, "/tmp")); decision != "none" {
			t.Errorf("%q: want none, got %s %q", command, decision, reason)
		}
	}
}

func TestPermissionRequestAllowsOnlyBoundedForms(t *testing.T) {
	user := `{"schema": "gard-policy-v1",
		"standing": {"tools": [{"name": "provisioner"}]},
		"exemptions": [{"name": "app runner", "origin": "https://example\\.com/owner/app\\.git", "script": "tools/runner.sh",
			"forms": [
				{"args": [{"literal": "release"}, {"pattern": "v[0-9]+"}], "background": "required",
				 "codex": {"sandbox_permissions": "require_escalated", "justification": true}},
				{"args": [{"literal": "check"}], "background": "forbidden"}]}]}`
	w := newWorld(t, []byte(user))
	repo := filepath.Join(w.home, "code/app")
	w.write(filepath.Join(repo, ".git/config"), []byte("[remote \"origin\"]\n\turl = https://example.com/owner/app.git\n"))
	w.write(filepath.Join(repo, "tools/runner.sh"), []byte("# fixture: never run\n"))
	request := func(command string, more ...any) string {
		decision, _ := w.run(call(PermissionRequest, "Bash", command, repo, more...))
		return decision
	}
	for name, got := range map[string]string{
		"exempt with codex fields": request("tools/runner.sh release v1", "run_in_background", true,
			"sandbox_permissions", "require_escalated", "justification", "ship"),
		"exempt without codex fields": request("tools/runner.sh release v1", "run_in_background", true),
		"exempt plain form":           request("tools/runner.sh check"),
		"standing form":               request("provisioner plan"),
		"confirmed read":              request("go version", "description", "x"),
		"build call":                  request("./build.sh 2>&1 | tail -20"),
	} {
		if got != "allow" {
			t.Errorf("%s: want allow, got %s", name, got)
		}
	}
	for name, got := range map[string]string{
		"another sandbox value":        request("tools/runner.sh release v1", "run_in_background", true, "sandbox_permissions", "none"),
		"codex fields on a bare form":  request("tools/runner.sh check", "sandbox_permissions", "require_escalated"),
		"justification on a bare form": request("tools/runner.sh check", "justification", "x"),
		"a release":                    request("./build.sh v1.2.3 x"),
		"a git write":                  request("git push"),
		"an extra field":               request("go version", "network", map[string]any{}),
		"a confirmed read escalated":   request("go version", "sandbox_permissions", "require_escalated"),
		"a confirmed read background":  request("go version", "run_in_background", true),
		"a build call escalated":       request("./build.sh", "sandbox_permissions", "require_escalated"),
	} {
		if got != "none" {
			t.Errorf("%s: want none, got %s", name, got)
		}
	}
}

func TestUnreadableInputOrPolicyDenies(t *testing.T) {
	w := newWorld(t, []byte("{"))
	for _, input := range []any{call(PreToolUse, "Bash", "ls", "/tmp"), call(PermissionRequest, "Bash", "go version", "/tmp")} {
		if decision, reason := w.run(input); decision != "deny" || !strings.Contains(strings.Join(strings.Fields(reason), ""), "policy.json") {
			t.Errorf("an unusable user policy: want a deny naming the file, got %s %q", decision, reason)
		}
	}
	w = newWorld(t, nil)
	for _, input := range []string{"not json", `{"hook_event_name":"PreToolUse"}`,
		`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":1}}`,
		`{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`} {
		if decision, reason := w.run(input); decision != "deny" || !strings.Contains(reason, "could not read") {
			t.Errorf("%s: want deny, got %s %q", input, decision, reason)
		}
	}
	if decision, _ := w.run(call("SessionStart", "Bash", "ls", "/tmp")); decision != "none" {
		t.Errorf("another event: want none, got %s", decision)
	}
}

func TestCodexDecisionsAreLogged(t *testing.T) {
	w := newWorld(t, nil)
	for _, input := range []any{call(PreToolUse, "Bash", "env git push", "/tmp"), call(PermissionRequest, "Bash", "go version", "/tmp")} {
		data, _ := json.Marshal(input)
		Handle(data, w.env(true))
	}
	data, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 log lines, got %d", len(lines))
	}
	for i, want := range []string{PreToolUse, PermissionRequest} {
		var entry struct {
			Agent, Event, Decision, Command string
		}
		if err := json.Unmarshal([]byte(lines[i]), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Agent != "codex" || entry.Event != want || strings.Contains(entry.Command, "git") {
			t.Errorf("log line %d: got %+v", i, entry)
		}
	}
}

// parseRules reads the patterns back from a rendered rules file.
func parseRules(t *testing.T, text string) [][][]string {
	t.Helper()
	var out [][][]string
	for line := range strings.SplitSeq(text, "\n") {
		body, ok := strings.CutPrefix(strings.TrimSpace(line), "pattern = ")
		if !ok {
			continue
		}
		var raw []json.RawMessage
		if err := json.Unmarshal([]byte(strings.TrimSuffix(body, ",")), &raw); err != nil {
			t.Fatalf("pattern %s: %v", body, err)
		}
		var pattern [][]string
		for _, position := range raw {
			var one string
			var many []string
			if json.Unmarshal(position, &one) == nil {
				pattern = append(pattern, []string{one})
			} else if err := json.Unmarshal(position, &many); err == nil {
				pattern = append(pattern, many)
			} else {
				t.Fatalf("position %s: %v", position, err)
			}
		}
		out = append(out, pattern)
	}
	return out
}

func TestRulesAgreeWithTheNativeCheck(t *testing.T) {
	w := newWorld(t, fixture(t))
	p, err := policy.Load(w.env(false).Getenv, w.home, "")
	if err != nil {
		t.Fatal(err)
	}
	rules := gate.Rules(p)
	text := gate.RenderRules(rules, "0.0.0")
	parsed := parseRules(t, text)
	if len(parsed) != len(rules) {
		t.Fatalf("want %d rules in the file, got %d", len(rules), len(parsed))
	}
	var back []gate.Rule
	for _, pattern := range parsed {
		back = append(back, gate.Rule{Pattern: pattern})
	}
	spellings := [][]string{{"git", "push"}, {"/usr/bin/git", "commit"}, {"git", "-C", "x", "push"}, {"git", "stash", "drop"},
		{"git", "stash", "list"}, {"git", "branch", "-D", "x"}, {"git", "branch", "x", "-D"}, {"git", "remote", "add", "o", "u"},
		{"gh", "api", "x"}, {"gh", "pr", "create"}, {"gh", "pr", "view"}, {"gh", "-R", "o/r", "pr", "create"},
		{"./build.sh", "v1"}, {"build.sh"}, {"/x/build.sh", "v1"}, {"bash", "build.sh", "v1"}, {"/bin/sh", "./build.sh"},
		{"aws", "s3", "ls"}, {"az", "x"}, {"provisioner", "apply"}, {"syncer", "push"}, {"env", "git", "push"}, {"ls"}}
	for _, words := range spellings {
		plain := make([]bool, len(words))
		for i := range plain {
			plain[i] = true
		}
		if gate.Native(rules, words, plain) != gate.Native(back, words, plain) {
			t.Errorf("%v: the hook and the printed rules disagree", words)
		}
	}
	for _, family := range []string{`"push"`, `"stash"`, `"branch"`, `"remote"`, `"api"`, `"pr"`, `"./build.sh"`, `"aws"`, `"provisioner"`, `"syncer"`} {
		if !strings.Contains(text, family) {
			t.Errorf("the rules lack %s", family)
		}
	}
	if _, err := exec.LookPath("codex"); err == nil {
		file := filepath.Join(t.TempDir(), "gard.rules")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		for i, words := range spellings {
			out, err := exec.Command("codex", append([]string{"execpolicy", "check", "--rules", file}, words...)...).Output()
			if err != nil && i == 0 {
				t.Skipf("codex execpolicy check is unavailable: %v", err)
			}
			if err != nil {
				t.Fatalf("codex execpolicy check %v: %v", words, err)
			}
			plain := make([]bool, len(words))
			for i := range plain {
				plain[i] = true
			}
			prompts := strings.Contains(string(out), `"prompt"`)
			if prompts != gate.Native(rules, words, plain) {
				t.Errorf("%v: codex prompts %v, the hook's native check says %v", words, prompts, !prompts)
			}
		}
	}
	if !slices.ContainsFunc(rules, func(r gate.Rule) bool { return slices.Contains(r.Pattern[0], "/opt/homebrew/bin/git") }) {
		t.Errorf("the git rules lack the Homebrew path")
	}
}

func TestCurlReadsNeedTheirFamily(t *testing.T) {
	curl := "curl -q -fsS -m 15 https://example.org/healthz"
	w := newWorld(t, nil)
	if decision, _ := w.run(call(PermissionRequest, "Bash", curl, "/tmp")); decision != "none" {
		t.Errorf("a curl read without its family: want none, got %s", decision)
	}
	w = newWorld(t, []byte(`{"schema": "gard-policy-v1", "confirmed": {"families": ["curl-read"]}}`))
	if decision, _ := w.run(call(PermissionRequest, "Bash", curl, "/tmp")); decision != "allow" {
		t.Errorf("a curl read with its family: want allow, got %s", decision)
	}
	if decision, _ := w.run(call(PermissionRequest, "Bash", "curl -q -d x https://example.org/", "/tmp")); decision != "none" {
		t.Errorf("a curl post with the read family: want none, got %s", decision)
	}
	w = newWorld(t, []byte(`{"schema": "gard-policy-v1", "confirmed": {"families": ["curl-write"]}}`))
	if decision, reason := w.run(call(PermissionRequest, "Bash", curl, "/tmp")); decision != "deny" ||
		!strings.Contains(strings.Join(strings.Fields(reason), ""), "policy.json") {
		t.Errorf("an unknown family: want a deny naming the file, got %s %q", decision, reason)
	}
}

func TestAnEmptyCodexObjectMakesThePolicyUnusable(t *testing.T) {
	w := newWorld(t, []byte(`{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "x", "script": "x.sh",
		"forms": [{"args": [], "background": "forbidden", "codex": {}}]}]}`))
	if decision, reason := w.run(call(PreToolUse, "Bash", "ls", "/tmp")); decision != "deny" || !strings.Contains(reason, "codex object") {
		t.Errorf("want a deny naming the codex object, got %s %q", decision, reason)
	}
}
