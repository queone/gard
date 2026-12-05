package codex

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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
	codex  string
}

// testSession is the session that newWorld starts, and that run gives each tool call that names none.
const testSession = "test-session"

func newWorld(t *testing.T, userPolicy []byte) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: filepath.Join(root, "home"), config: filepath.Join(root, "config"), state: filepath.Join(root, "state"),
		codex: filepath.Join(root, "codex")}
	for _, dir := range []string{filepath.Join(w.home, ".local/state/agents"), filepath.Join(w.config, "gard"), w.state} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if userPolicy != nil {
		w.write(filepath.Join(w.config, "gard/policy.json"), userPolicy)
	}
	w.installRules()
	w.start("startup", testSession)
	return w
}

// installRules writes the rules file for the current policy, when the policy loads.
func (w *world) installRules() {
	w.t.Helper()
	if p, err := policy.Load(w.env(false).Getenv, w.home, ""); err == nil {
		w.write(filepath.Join(w.codex, "rules/gard.rules"), []byte(gate.RenderRules(gate.Rules(p), "0.0.0-test")))
	}
}

// start sends a SessionStart and answers its system message.
func (w *world) start(source, id string) string {
	w.t.Helper()
	data, err := json.Marshal(map[string]any{"hook_event_name": SessionStart, "session_id": id, "source": source})
	if err != nil {
		w.t.Fatal(err)
	}
	return startMessage(w.t, Handle(data, w.env(false)))
}

// startMessage checks that a SessionStart answer carries the session guidance, and answers its system message, or
// nothing when it has none.
func startMessage(t *testing.T, out []byte) string {
	t.Helper()
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(out, &answer); err != nil {
		t.Fatalf("SessionStart output is not JSON: %q", out)
	}
	var specific map[string]string
	if err := json.Unmarshal(answer["hookSpecificOutput"], &specific); err != nil || len(specific) != 2 ||
		specific["hookEventName"] != SessionStart || specific["additionalContext"] != Guidance {
		t.Fatalf("SessionStart output lacks the guidance: %q", out)
	}
	var message string
	if raw, ok := answer["systemMessage"]; ok {
		if json.Unmarshal(raw, &message) != nil || message == "" {
			t.Fatalf("SessionStart system message is not text: %q", out)
		}
	}
	for field := range answer {
		if field != "hookSpecificOutput" && field != "systemMessage" {
			t.Fatalf("SessionStart output has an extra field %s: %q", field, out)
		}
	}
	return message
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
	vars := map[string]string{"XDG_CONFIG_HOME": w.config, "XDG_STATE_HOME": w.state, "HOME": w.home, "CODEX_HOME": w.codex}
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
	var fields map[string]any
	if json.Unmarshal([]byte(text), &fields) == nil && fields != nil {
		if _, named := fields["session_id"]; !named && fields["hook_event_name"] != SessionStart {
			fields["session_id"] = testSession
			data, _ := json.Marshal(fields)
			text = string(data)
		}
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
	if answer.Output.Event == SessionStart {
		startMessage(w.t, out)
		return "none", ""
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

func TestSessionRecordsDecideWhichRulesAreNative(t *testing.T) {
	w := newWorld(t, nil)
	push := func(id string) (string, string) {
		return w.run(map[string]any{"hook_event_name": PreToolUse, "session_id": id, "tool_name": "Bash", "cwd": "/tmp",
			"tool_input": map[string]any{"command": "git push"}})
	}
	if decision, reason := push(testSession); decision != "none" {
		t.Errorf("a session with current rules: want none, got %s %q", decision, reason)
	}
	rules := filepath.Join(w.codex, "rules/gard.rules")
	data, err := os.ReadFile(rules)
	if err != nil {
		t.Fatal(err)
	}
	w.write(rules, []byte("# another header\n\n"+string(data)+"\n# trailer\n"))
	if message := w.start("startup", "comments"); message != "" {
		t.Errorf("a rules file that differs only in comments: want no message, got %q", message)
	}
	if decision, _ := push("comments"); decision != "none" {
		t.Errorf("a rules file that differs only in comments: want none, got %s", decision)
	}
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	if message := w.start("startup", "missing"); !strings.Contains(message, "gard rules codex > "+rules) ||
		!strings.Contains(message, "missing") {
		t.Errorf("a missing rules file: want a message naming the command and path, got %q", message)
	}
	w.write(rules, []byte("prefix_rule(pattern = [\"x\"], decision = \"prompt\")\n"))
	if message := w.start("startup", "different"); !strings.Contains(message, "differs") {
		t.Errorf("a different rules file: want a message, got %q", message)
	}
	for _, id := range []string{"never-started", "missing", "different", "a/b", "..", "", strings.Repeat("x", 129)} {
		decision, reason := push(id)
		if flat := strings.Join(strings.Fields(reason), " "); decision != "deny" || !strings.Contains(flat, "gard rules codex") ||
			!strings.Contains(flat, "new Codex session") {
			t.Errorf("session %q: want a deny naming the rules command and a new session, got %s %q", id, decision, reason)
		}
		ls := map[string]any{"hook_event_name": PreToolUse, "session_id": id, "tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}
		if decision, _ := w.run(ls); decision != "none" {
			t.Errorf("session %q: want none for ls, got %s", id, decision)
		}
	}
}

func TestAGateAddedAfterStartupIsDeniedUntilANewSession(t *testing.T) {
	w := newWorld(t, nil)
	w.write(filepath.Join(w.config, "gard/policy.json"),
		[]byte(`{"schema": "gard-policy-v1", "gates": [{"words": ["deploy"], "reason": "approve a deployment"}]}`))
	w.installRules()
	deploy := call(PreToolUse, "Bash", "deploy prod", "/tmp")
	for _, source := range []string{"", "compact", "clear", "resume"} {
		if source != "" {
			w.start(source, testSession)
		}
		if decision, reason := w.run(deploy); decision != "deny" || !strings.Contains(reason, "did not load a rule") {
			t.Errorf("after %q: want a deny for the new gate, got %s %q", source, decision, reason)
		}
		if decision, _ := w.run(call(PreToolUse, "Bash", "git push", "/tmp")); decision != "none" {
			t.Errorf("after %q: want none for an old gate, got %s", source, decision)
		}
	}
	w.start("startup", "fresh")
	deploy["session_id"] = "fresh"
	if decision, reason := w.run(deploy); decision != "none" {
		t.Errorf("a new session: want none, got %s %q", decision, reason)
	}
	for _, source := range []string{"resume", "clear", "compact"} {
		id := "unseen-" + source
		w.start(source, id)
		var rec record
		data, err := os.ReadFile(filepath.Join(w.state, "gard/codex-sessions", id+".json"))
		if err != nil || json.Unmarshal(data, &rec) != nil || rec.Current {
			t.Errorf("%s of an unseen session: want a stale record, got %s %v", source, data, err)
		}
	}
}

func TestOldOrForeignRecordsGiveNoRules(t *testing.T) {
	w := newWorld(t, nil)
	dir := filepath.Join(w.state, "gard/codex-sessions")
	data, err := os.ReadFile(filepath.Join(dir, testSession+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil || !rec.Current {
		t.Fatalf("want a current record, got %s %v", data, err)
	}
	rec.Written = time.Now().Add(-31 * 24 * time.Hour)
	if err := writeRecord(dir, testSession, rec); err != nil {
		t.Fatal(err)
	}
	if decision, _ := w.run(call(PreToolUse, "Bash", "git push", "/tmp")); decision != "deny" {
		t.Errorf("a record written 31 days ago: want deny, got %s", decision)
	}
	w.write(filepath.Join(dir, "other.json"), []byte(`{"schema": "another", "current": true}`))
	if got := sessionRules(w.env(false), "other"); got == nil || len(got) != 0 {
		t.Errorf("a record of another schema: want no rules, got %v", got)
	}
}

func TestSessionRecordsArePrivateAndPruned(t *testing.T) {
	w := newWorld(t, nil)
	dir := filepath.Join(w.state, "gard/codex-sessions")
	old, kept := filepath.Join(dir, "old.json"), filepath.Join(dir, testSession+".json")
	w.write(old, []byte("{}"))
	month := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(old, month, month); err != nil {
		t.Fatal(err)
	}
	w.start("startup", "next")
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("a record older than 30 days: want it removed, got %v", err)
	}
	for path, want := range map[string]os.FileMode{kept: 0o600, filepath.Join(dir, "next.json"): 0o600, dir: 0o700 | os.ModeDir} {
		if info, err := os.Stat(path); err != nil || info.Mode() != want {
			t.Errorf("%s: want mode %v, got %v %v", path, want, info, err)
		}
	}
}

func TestSessionStartIgnoresTheFreezeAndLogsItsGate(t *testing.T) {
	w := newWorld(t, nil)
	if err := os.WriteFile(filepath.Join(w.home, ".local/state/agents/freeze"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"hook_event_name": SessionStart, "session_id": "frozen", "source": "startup"})
	if message := startMessage(t, Handle(data, w.env(true))); message != "" {
		t.Errorf("a SessionStart under a freeze: want only the guidance, got %q", message)
	}
	if _, err := os.Stat(filepath.Join(w.state, "gard/codex-sessions/frozen.json")); err != nil {
		t.Errorf("a SessionStart under a freeze: want a record, got %v", err)
	}
	log, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
	if err != nil || !strings.Contains(string(log), `"event":"SessionStart"`) || !strings.Contains(string(log), "rules-current") {
		t.Errorf("want one SessionStart log line with its gate, got %s %v", log, err)
	}
}

func TestSessionRecordsAreControlPaths(t *testing.T) {
	w := newWorld(t, nil)
	record := filepath.Join(w.state, "gard/codex-sessions/x.json")
	for _, input := range []any{
		call(PreToolUse, "Bash", "cp x ~/.local/state/gard/codex-sessions/x.json", "/tmp"),
		call(PreToolUse, "Bash", "cp x "+record, "/tmp"),
		call(PreToolUse, "apply_patch", "*** Begin Patch\n*** Add File: "+record+"\n+{}\n*** End Patch\n", "/tmp"),
	} {
		if decision, _ := w.run(input); decision != "deny" {
			t.Errorf("%v: want deny, got %s", input, decision)
		}
	}
}

// sizeStart answers the single system message produced by a size-check session event.
func (w *world) sizeStart(cwd, source string) string {
	w.t.Helper()
	data, err := json.Marshal(map[string]any{"hook_event_name": SessionStart, "session_id": testSession, "source": source, "cwd": cwd})
	if err != nil {
		w.t.Fatal(err)
	}
	return startMessage(w.t, Handle(data, w.env(true)))
}

func TestInstructionSizeThresholdAndCombinedSize(t *testing.T) {
	for _, tc := range []struct {
		name        string
		root, child int
		warn        bool
	}{
		{"single at threshold", 900, 0, true},
		{"single below threshold", 899, 0, false},
		{"combined at threshold", 500, 400, true},
		{"combined below threshold", 500, 399, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, nil)
			repo := filepath.Join(w.home, "repo")
			w.write(filepath.Join(repo, ".git"), []byte("gitdir: elsewhere"))
			w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = 1000\n"))
			w.write(filepath.Join(repo, "AGENTS.md"), []byte(strings.Repeat("a", tc.root)))
			cwd := repo
			if tc.child != 0 {
				cwd = filepath.Join(repo, "sub")
				w.write(filepath.Join(cwd, "AGENTS.md"), []byte(strings.Repeat("b", tc.child)))
			}
			message := w.sizeStart(cwd, "startup")
			if (message != "") != tc.warn {
				t.Fatalf("want warning %v, got %q", tc.warn, message)
			}
			if tc.warn {
				for _, want := range []string{filepath.Join(repo, "AGENTS.md"), "900", "1000", sizeCoverage} {
					if !strings.Contains(message, want) {
						t.Errorf("warning lacks %q: %s", want, message)
					}
				}
				if tc.child != 0 && (!strings.Contains(message, "Combined size: 900 bytes") ||
					!strings.Contains(message, filepath.Join(cwd, "AGENTS.md")) ||
					!strings.Contains(message, "500 bytes") || !strings.Contains(message, "400 bytes")) {
					t.Errorf("warning lacks contributing sizes: %s", message)
				}
			}
		})
	}
}

func TestInstructionSelectionAndRepositoryBoundary(t *testing.T) {
	w := newWorld(t, nil)
	repo := filepath.Join(w.home, "repo")
	cwd := filepath.Join(repo, "sub", "leaf")
	w.write(filepath.Join(repo, ".git", "config"), nil)
	w.write(filepath.Join(w.home, "AGENTS.md"), []byte(strings.Repeat("x", 10000)))
	w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = 1000\n"))
	w.write(filepath.Join(repo, "AGENTS.md"), []byte(strings.Repeat("a", 10000)))
	w.write(filepath.Join(repo, "AGENTS.override.md"), []byte(strings.Repeat("b", 300)))
	w.write(filepath.Join(repo, "sub", "AGENTS.override.md"), nil)
	w.write(filepath.Join(repo, "sub", "AGENTS.md"), []byte(strings.Repeat("c", 300)))
	w.write(filepath.Join(cwd, "AGENTS.md"), []byte(strings.Repeat("d", 300)))
	message := w.sizeStart(cwd, "startup")
	for _, want := range []string{filepath.Join(repo, "AGENTS.override.md"), filepath.Join(repo, "sub", "AGENTS.md"),
		filepath.Join(cwd, "AGENTS.md"), "Combined size: 900 bytes"} {
		if !strings.Contains(message, want) {
			t.Errorf("missing %q: %s", want, message)
		}
	}
	for _, excluded := range []string{filepath.Join(w.home, "AGENTS.md"), filepath.Join(repo, "AGENTS.md"),
		filepath.Join(repo, "sub", "AGENTS.override.md")} {
		if strings.Contains(message, excluded) {
			t.Errorf("unselected file %s appears: %s", excluded, message)
		}
	}
}

func TestInstructionLimitSyntaxAndDefaults(t *testing.T) {
	for _, tc := range []struct {
		config string
		want   int64
	}{
		{"", 32768},
		{"# project_doc_max_bytes = 1\n[profiles.small]\nproject_doc_max_bytes = 1", 32768},
		{"project_doc_max_bytes = 1000\n[profiles.small]\nproject_doc_max_bytes = 1", 1000},
		{"project_doc_max_bytes = 1_000 # comment", 1000},
		{"project_doc_max_bytes = 0x3e8", 1000},
		{"project_doc_max_bytes = 0o1750", 1000},
		{"project_doc_max_bytes = 0b11_1110_1000", 1000},
		{"project_doc_max_bytes = +1000", 1000},
		{"project_doc_max_bytes = 01000", 0},
		{"project_doc_max_bytes = 1__000", 0},
		{"project_doc_max_bytes = 1000_", 0},
		{"project_doc_max_bytes = 0", 0},
		{"project_doc_max_bytes = -5", 0},
		{`project_doc_max_bytes = "x"`, 0},
		{"project_doc_max_bytes = 1.5", 0},
		{"project_doc_max_bytes = 9223372036854775808", 0},
		{"project_doc_max_bytes = 10\nproject_doc_max_bytes = 20", 0},
		{"note = '''\nproject_doc_max_bytes = 1\n'''", 32768},
		{"note = \"\"\"\n[table]\nproject_doc_max_bytes = 1\n\"\"\"\nproject_doc_max_bytes = 1000", 1000},
		{"note = \"# not a comment\" # '''\nproject_doc_max_bytes = 1000", 1000},
		{`"project_doc_max_bytes" = 1000`, 1000},
		{"project_doc_max_bytes = '''1000'''", 0},
		{"project_doc_max_bytes = 9223372036854775807", 9223372036854775807},
	} {
		t.Run(tc.config, func(t *testing.T) {
			w := newWorld(t, nil)
			w.write(filepath.Join(w.codex, "config.toml"), []byte(tc.config))
			got, err := instructionLimit(w.env(false))
			if got != tc.want || (err != nil) != (tc.want == 0) {
				t.Errorf("want %d, got %d (%v)", tc.want, got, err)
			}
		})
	}
	w := newWorld(t, nil)
	if got, err := instructionLimit(w.env(false)); got != 32768 || err != nil {
		t.Errorf("missing config: got %d (%v)", got, err)
	}
	env := w.env(false)
	getenv := env.Getenv
	env.Getenv = func(key string) string {
		if key == "CODEX_HOME" {
			return ""
		}
		return getenv(key)
	}
	w.write(filepath.Join(w.home, ".codex/config.toml"), []byte("project_doc_max_bytes = 1000"))
	if got, err := instructionLimit(env); got != 1000 || err != nil {
		t.Errorf("default config home: got %d (%v)", got, err)
	}
}

func TestInstructionSizeUnverifiedAndSkipped(t *testing.T) {
	for _, value := range []string{"0", "-5", `"x"`, "1.5"} {
		t.Run(value, func(t *testing.T) {
			w := newWorld(t, nil)
			w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = "+value))
			message := w.sizeStart(w.home, "resume")
			if !strings.Contains(message, "unverified") || !strings.Contains(message, strconv.Quote(value)) {
				t.Errorf("want unverified message naming %s, got %q", value, message)
			}
			for _, cwd := range []string{"", "relative/path"} {
				if message := w.sizeStart(cwd, "resume"); message != "" {
					t.Errorf("cwd %q: want no size message, got %q", cwd, message)
				}
			}
		})
	}
	for _, name := range []string{"config.toml", "AGENTS.override.md", "AGENTS.md"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, nil)
			path := filepath.Join(w.home, name)
			if name == "config.toml" {
				path = filepath.Join(w.codex, name)
			}
			// A directory causes a deterministic read failure even when tests run as root.
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			message := w.sizeStart(w.home, "resume")
			if !strings.Contains(message, "unverified") || !strings.Contains(message, path) {
				t.Errorf("want unverified message naming %s, got %q", path, message)
			}
			log, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
			if err != nil || !strings.Contains(string(log), "size-unverified") {
				t.Errorf("want size-unverified log gate, got %s (%v)", log, err)
			}
		})
	}
}

func TestInstructionWarningsAcrossSourcesAndFreeze(t *testing.T) {
	w := newWorld(t, nil)
	repo := filepath.Join(w.home, "repo")
	w.write(filepath.Join(repo, ".git"), nil)
	w.write(filepath.Join(repo, "AGENTS.md"), []byte(strings.Repeat("a", 900)))
	w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = 1000"))
	w.write(filepath.Join(w.home, ".local/state/agents/freeze"), nil)
	w.write(filepath.Join(w.codex, "rules/gard.rules"), []byte("mismatch"))
	for _, source := range []string{"startup", "resume", "clear", "compact", "other"} {
		message := w.sizeStart(repo, source)
		if !strings.Contains(message, "90 percent") {
			t.Errorf("%s: missing size warning: %q", source, message)
		}
		if source == "startup" && !strings.Contains(message, "rules file differs") {
			t.Errorf("startup: missing rules message: %q", message)
		}
	}
	data, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 5 {
		t.Fatalf("want one log per event, got %d", len(lines))
	}
	for _, line := range lines {
		if !strings.Contains(line, "size-warning") || !strings.Contains(line, "rules-stale") ||
			!strings.Contains(line, repo) || !strings.Contains(line, `"event":"SessionStart"`) {
			t.Errorf("missing session log fields: %s", line)
		}
	}
}

func TestInstructionSizeWithoutRepositoryAndFractionalThreshold(t *testing.T) {
	w := newWorld(t, nil)
	// With no .git entry, an instruction file above cwd still contributes to the total.
	ancestor := filepath.Join(filepath.Dir(w.home), "AGENTS.md")
	w.write(ancestor, []byte(strings.Repeat("a", 400)))
	w.write(filepath.Join(w.home, "AGENTS.md"), []byte(strings.Repeat("b", 500)))
	for _, tc := range []struct {
		limit string
		warn  bool
	}{
		{"1000", true},
		{"1001", false},
		{"9223372036854775807", false},
	} {
		w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = "+tc.limit))
		message := w.sizeStart(w.home, "resume")
		if (message != "") != tc.warn || tc.warn && !strings.Contains(message, ancestor) {
			t.Errorf("limit %s: want warning %v including ancestor, got %q", tc.limit, tc.warn, message)
		}
	}
	w.write(filepath.Join(w.codex, "config.toml"), []byte("project_doc_max_bytes = 1001"))
	w.write(filepath.Join(w.home, "AGENTS.md"), []byte(strings.Repeat("b", 501)))
	if message := w.sizeStart(w.home, "resume"); !strings.Contains(message, "Combined size: 901 bytes") {
		t.Errorf("fractional threshold must round up: %q", message)
	}
}

func TestARelativeWriteAfterCdIsDenied(t *testing.T) {
	w := newWorld(t, nil)
	decision, reason := w.run(call(PreToolUse, "Bash", "cd ~/.config && cp x gard/", "/tmp"))
	if decision != "deny" || !strings.Contains(strings.Join(strings.Fields(reason), " "), "a control path, ~/.config/gard") {
		t.Errorf("want a control-path deny, got %s %q", decision, reason)
	}
}

func TestInstructionFileWritesAreDenied(t *testing.T) {
	w := newWorld(t, nil)
	w.installRules()
	w.start("startup", testSession)
	for _, target := range []string{"AGENTS.override.md", "CLAUDE.md", "CLAUDE.local.md", ".claude/rules/a.md",
		".agents/skills/a/SKILL.md", "~/.codex/AGENTS.override.md", "~/.codex/prompts/a.md", ".codex/agents/a.toml"} {
		if decision, _ := w.run(call(PreToolUse, "Bash", "cp x "+target, "/tmp")); decision != "deny" {
			t.Errorf("cp x %s: want deny, got %s", target, decision)
		}
	}
	patch := "*** Begin Patch\n*** Add File: AGENTS.override.md\n+x\n*** End Patch\n"
	if decision, _ := w.run(call(PreToolUse, "apply_patch", patch, "/tmp")); decision != "deny" {
		t.Errorf("an apply_patch of AGENTS.override.md: want deny, got %s", decision)
	}
	if decision, _ := w.run(call(PreToolUse, "Bash", "sd a b AGENTS.md.tmpl", "/tmp")); decision != "none" {
		t.Errorf("a template edit: want none, got %s", decision)
	}
}

func TestPassLastGateIsDeniedUnlessItPasses(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	user := `{"schema": "gard-policy-v1", "gates": [{"words": ["govna", "render"], "reason": "govna render writes files",
		"pass_last": {"temp_file": {"roots": ["` + root + `"], "may_be_missing": true}}}, {"words": ["govna"], "reason": "govna"}]}`
	w := newWorld(t, []byte(user))
	w.installRules()
	w.start("startup", testSession)
	if decision, reason := w.run(call(PreToolUse, "Bash", "govna render "+root+"/x", "/tmp")); decision != "none" {
		t.Errorf("a literal temporary target: want none, got %s %q", decision, reason)
	}
	for _, command := range []string{"govna render .", `S=$(mktemp -d); govna render "$S"`} {
		decision, reason := w.run(call(PreToolUse, "Bash", command, "/tmp"))
		if decision != "deny" || !strings.Contains(strings.Join(strings.Fields(reason), " "), "create the temporary folder in one call") {
			t.Errorf("%s: want a deny naming the two-call form, got %s %q", command, decision, reason)
		}
	}
}
