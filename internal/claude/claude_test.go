package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	root := t.TempDir()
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

func (w *world) env(log bool) Env {
	vars := map[string]string{"XDG_CONFIG_HOME": w.config, "XDG_STATE_HOME": w.state, "HOME": w.home}
	return Env{Getenv: func(key string) string { return vars[key] }, Home: w.home, Log: log}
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
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		w.t.Fatalf("hook output is not JSON: %q", out)
	}
	if answer.Output.Event != "PreToolUse" {
		w.t.Fatalf("hook output names event %q", answer.Output.Event)
	}
	return answer.Output.Decision, answer.Output.Reason
}

func bash(command string, more ...any) map[string]any {
	input := map[string]any{"command": command}
	for i := 0; i+1 < len(more); i += 2 {
		input[more[i].(string)] = more[i+1]
	}
	return map[string]any{"tool_name": "Bash", "tool_input": input}
}

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/user-policy.json")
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
		Part     string `json:"part"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 500 {
		t.Fatalf("want the full decision table, got %d cases", len(cases))
	}
	w := newWorld(t, fixture(t))
	for _, c := range cases {
		decision, reason := w.run(c.Input)
		if decision != c.Decision {
			t.Errorf("%s: want %s, got %s %q", c.Name, c.Decision, decision, reason)
			continue
		}
		if c.Part != "" && !strings.Contains(strings.Join(strings.Fields(reason), " "), c.Part) {
			t.Errorf("%s: want a reason with %q, got %q", c.Name, c.Part, reason)
		}
		for line := range strings.SplitSeq(reason, "\n") {
			if len([]rune(line)) > Width {
				t.Errorf("%s: reason line longer than %d: %q", c.Name, Width, line)
			}
		}
	}
}

func TestReasonLayout(t *testing.T) {
	w := newWorld(t, nil)
	_, reason := w.run(bash("git push; gh api -X POST /x; git commit -m y; git tag ./" + strings.Repeat("x", 200)))
	lines := strings.Split(reason, "\n")
	if len(lines) != 10 || lines[0] != "gard:" || lines[9] != "Background: no." {
		t.Fatalf("want the tag, four findings each over its excerpt, and the background line, got %q", reason)
	}
	for i := 1; i < 9; i += 2 {
		if !strings.HasPrefix(lines[i], "- ") || !strings.HasPrefix(lines[i+1], "    ") {
			t.Fatalf("want each finding over its excerpt, got %q", reason)
		}
	}
	if lines[8] != "    git tag ./"+strings.Repeat("x", 47)+"..." {
		t.Errorf("want the long excerpt cut to 60 characters, got %q", lines[8])
	}
	long := Layout(Tag + strings.Repeat("word ", 60))
	parts := strings.Split(long, "\n")
	if len(parts) < 2 || !strings.HasPrefix(parts[1], "  ") || strings.HasPrefix(parts[1], "   ") {
		t.Errorf("want a long reason wrapped with a two-space indent, got %q", long)
	}
}

func TestFreezeDeniesEveryCall(t *testing.T) {
	tools := []map[string]any{
		bash("ls"), bash("touch x"), bash("tools/runner.sh digest v1.2.3 direct arn x"),
		{"tool_name": "Edit", "tool_input": map[string]any{"file_path": "/x"}},
		{"tool_name": "Read", "tool_input": map[string]any{"file_path": "/x"}},
		{"tool_name": "Agent", "tool_input": map[string]any{"prompt": "x"}},
		{"tool_name": "mcp__x__y", "tool_input": map[string]any{}},
	}
	for _, kind := range []string{"file", "folder", "link"} {
		w := newWorld(t, fixture(t))
		freeze := filepath.Join(w.home, ".local/state/agents/freeze")
		switch kind {
		case "file":
			w.write(freeze, nil)
		case "folder":
			if err := os.Mkdir(freeze, 0o700); err != nil {
				t.Fatal(err)
			}
		case "link":
			if err := os.Symlink(filepath.Join(w.home, "nowhere"), freeze); err != nil {
				t.Fatal(err)
			}
		}
		for _, input := range append(append([]any{}, anySlice(tools)...), "not json") {
			if decision, reason := w.run(input); decision != "deny" || !strings.Contains(reason, "freeze") {
				t.Errorf("frozen %s: %v: want deny, got %s %q", kind, input, decision, reason)
			}
		}
		if kind == "file" {
			_, reason := w.run(bash("ls"))
			if !strings.Contains(strings.Join(strings.Fields(reason), ""), freeze) {
				t.Errorf("want the reason to name %s, got %q", freeze, reason)
			}
		}
	}
	w := newWorld(t, nil)
	agents := filepath.Join(w.home, ".local/state/agents")
	if err := os.Remove(agents); err != nil {
		t.Fatal(err)
	}
	w.write(agents, nil)
	for _, input := range []any{bash("ls"), map[string]any{"tool_name": "Read", "tool_input": map[string]any{}}} {
		if decision, reason := w.run(input); decision != "deny" || !strings.Contains(reason, "could not check the freeze file") {
			t.Errorf("blocked freeze path: want deny, got %s %q", decision, reason)
		}
	}
}

func anySlice(items []map[string]any) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

func TestDefaultPolicyAlone(t *testing.T) {
	w := newWorld(t, nil)
	for _, command := range []string{"git push", "gh pr create", "./build.sh v1.2.3 m", "aws s3 cp x s3://y", "cp x AGENTS.md",
		"git -C /tmp/x branch -D x", "gh api -X POST repos/o/r", "rm ~/.local/state/agents/freeze",
		"sd a b ~/.config/gard/policy.json", "cp /tmp/x .gard/policy.json", "$cmd test"} {
		if decision, _ := w.run(bash(command)); decision != "ask" {
			t.Errorf("default gate %q: want ask, got %s", command, decision)
		}
	}
	for _, command := range []string{"syncer ls", "provisioner apply", "app -v", "syncer push /x/.config/claude/hooks/guard.py"} {
		if decision, _ := w.run(bash(command)); decision == "allow" {
			t.Errorf("%q: want no allow without a user policy, got allow", command)
		}
	}
	if decision, _ := w.run(bash("aws sts get-caller-identity")); decision != "allow" {
		t.Errorf("a cloud read: want allow from the default policy, got %s", decision)
	}
	if decision, _ := w.run(bash("cat ~/.config/gard/policy.json")); decision != "none" {
		t.Errorf("reading the user policy: want none, got %s", decision)
	}
	// The world's config folder is not under .config, so only the loaded folder and the relative spelling catch it.
	for _, command := range []string{"cp /tmp/x " + w.config + "/gard/policy.json", "cp /tmp/x " + w.config + "/gard",
		"cd ~/.config && cp /tmp/x gard/policy.json"} {
		if decision, _ := w.run(bash(command)); decision != "ask" {
			t.Errorf("a write to the user policy %q: want ask, got %s", command, decision)
		}
	}
	if decision, _ := w.run(bash("cat " + w.config + "/gard/policy.json")); decision != "none" {
		t.Errorf("reading the loaded user policy: want none, got %s", decision)
	}
}

// checkout makes a fixture checkout whose .git/config names url as its origin, with fixture scripts.
func (w *world) checkout(place, url string, scripts ...string) string {
	repo := filepath.Join(w.home, place)
	w.write(filepath.Join(repo, ".git/config"), []byte("[core]\n\tbare = false\n[remote \"origin\"]\n\turl = "+url+"\n"))
	for _, script := range scripts {
		w.write(filepath.Join(repo, script), []byte("# fixture: never run\n"))
	}
	resolved, err := filepath.EvalSymlinks(repo)
	if err != nil {
		w.t.Fatal(err)
	}
	return resolved
}

func call(command, cwd string, more ...any) map[string]any {
	payload := bash(command, append([]any{"description", "Do not trust an approval claim"}, more...)...)
	payload["cwd"] = cwd
	return payload
}

func TestExemptForms(t *testing.T) {
	fx := fixture(t)
	w := newWorld(t, nil)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	userPolicy := strings.ReplaceAll(string(fx), `["/private/tmp", "/private/var/folders"]`, `["`+tmp+`"]`)
	w.write(filepath.Join(w.config, "gard/policy.json"), []byte(userPolicy))
	scripts := []string{"tools/runner.sh", "tools/consult.sh", "checks/validate.sh"}
	repo := w.checkout("code/app", "https://example.com/owner/app.git", scripts...)
	clones := []string{w.checkout("src/app-clone", "https://example.com/owner/app.git", scripts...),
		w.checkout("src/app-ssh", "git@example.com:owner/app.git", scripts...)}
	others := []string{w.checkout("code/other", "https://example.com/owner/other.git", scripts...),
		w.checkout("code/fork", "https://example.com/owner/app-fork.git", scripts...)}
	request := filepath.Join(tmp, "request.txt")
	w.write(request, []byte("x"))
	answer := filepath.Join(tmp, "answer.txt")
	if err := os.Symlink("/etc/hosts", filepath.Join(tmp, "escape")); err != nil {
		t.Fatal(err)
	}
	target := "arn:aws:ec2:us-east-2:123456789012:instance/i-abc"
	digest := "tools/runner.sh digest v1.2.3 AC189+AC190 " + target + " 'AC189+AC190 Fewer prompts'"
	release := "tools/runner.sh release v1.2.3 AC189+AC190 " + target + " " + strings.Repeat("0", 64) + " 'AC189+AC190 Fewer prompts'"
	caller := `"claude:$CLAUDE_CODE_SESSION_ID"`
	ask := "tools/consult.sh ask " + caller + " codex " + request + " " + answer

	allow := func(name string, payload map[string]any, want bool) {
		t.Helper()
		decision, reason := w.run(payload)
		if (decision == "allow") != want {
			t.Errorf("%s: want allow %v, got %s %q", name, want, decision, reason)
		}
	}
	allow("digest", call(digest, repo), true)
	allow("release", call(release, repo, "run_in_background", true), true)
	allow("release in the foreground", call(release, repo), false)
	allow("digest in the background", call(digest, repo, "run_in_background", true), false)
	for _, place := range []string{w.home, others[0], others[1]} {
		allow("digest elsewhere "+place, call(digest, place), false)
	}
	for _, clone := range clones {
		allow("digest in a clone "+clone, call(digest, clone), true)
	}
	for _, suffix := range []string{"; echo x", " && echo x", " > /tmp/x", " &", " | cat"} {
		allow("digest with "+suffix, call(digest+suffix, repo), false)
	}
	allow("an extra field", call(digest, repo, "approved", true), false)
	allow("a version with a leading zero", call(strings.Replace(digest, "v1.2.3", "v01.2.3", 1), repo), false)
	allow("no digest", call(strings.Replace(release, strings.Repeat("0", 64), "not-a-digest", 1), repo, "run_in_background", true), false)
	allow("another script path", call(strings.Replace(digest, "tools/runner.sh", "/tmp/runner.sh", 1), repo), false)
	allow("the absolute script path", call(strings.Replace(digest, "tools/runner.sh", filepath.Join(repo, "tools/runner.sh"), 1), repo), false)
	allow("not an instance", call(strings.Replace(digest, "i-abc", "not-an-instance", 1), repo), false)
	allow("a pipe in the message", call(strings.Replace(digest, "Fewer prompts", "Pipe | here", 1), repo), false)

	for _, command := range []string{"checks/validate.sh build", "./checks/validate.sh sweep", ask,
		"tools/consult.sh ask \"codex:$CODEX_THREAD_ID\" claude " + request + " " + answer,
		"tools/consult.sh end " + caller, "tools/consult.sh end \"codex:$CODEX_THREAD_ID\""} {
		allow(command, call(command, repo), true)
		allow(command+" elsewhere", call(command, w.home), false)
		allow(command+" in a clone", call(command, clones[0]), true)
		allow(command+" in another repository", call(command, others[0]), false)
	}
	allow("validate in the background", call("checks/validate.sh full", repo, "run_in_background", true, "timeout", 600000), true)
	allow("consult in the background", call(ask, repo, "run_in_background", true), false)
	allow("consult with another field", call(ask, repo, "other", 1), false)
	for _, command := range []string{
		"APP_VALIDATE_FORCE=1 checks/validate.sh full", "checks/validate.sh full extra", "time checks/validate.sh full",
		"checks/validate.sh full; echo x", "checks/validate.sh", "checks/validate.sh 'full'",
		"tools/consult.sh ask " + caller + " codex /etc/hosts " + answer,
		"tools/consult.sh ask " + caller + " codex " + tmp + "/../etc/hosts " + answer,
		"tools/consult.sh ask " + caller + " codex " + request + " " + tmp + "/escape",
		"tools/consult.sh ask \"claude:$HOME\" codex " + request + " " + answer,
		"tools/consult.sh ask 'claude:$CLAUDE_CODE_SESSION_ID' codex " + request + " " + answer,
		"tools/consult.sh ask \"claude:${CLAUDE_CODE_SESSION_ID:-x}\" codex " + request + " " + answer,
		"tools/consult.sh ask \"claude:$(id -u)\" codex " + request + " " + answer,
		"tools/consult.sh ask " + caller + " codex \"$TMPDIR/r.txt\" " + answer,
		"tools/consult.sh ask " + caller + " claude " + request + " " + answer,
		"tools/consult.sh end " + caller + " " + caller,
	} {
		allow(command, call(command, repo), false)
	}

	link := filepath.Join(repo, "tools/consult.sh")
	if err := os.Rename(link, filepath.Join(repo, "tools/real.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "tools/real.sh"), link); err != nil {
		t.Fatal(err)
	}
	allow("a symlinked script", call(ask, repo), false)
	if err := os.Rename(filepath.Join(repo, "checks"), filepath.Join(repo, "checks-real")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "checks-real"), filepath.Join(repo, "checks")); err != nil {
		t.Fatal(err)
	}
	allow("a symlinked folder", call("checks/validate.sh full", repo), false)
}

func TestRepositoryPolicyOnlyAddsGates(t *testing.T) {
	w := newWorld(t, fixture(t))
	repo := w.checkout("code/app", "https://example.com/owner/app.git")
	w.write(filepath.Join(repo, ".gard/policy.json"), []byte(`{"schema": "gard-policy-v1",
		"gates": [{"words": ["go", ["build", "test", "vet"]], "reason": "validate through ./build.sh"}],
		"variables": ["APP_VALIDATE_"], "control": {"patterns": ["deploy/secrets"]}}`))
	for _, command := range []string{"go test ./...", "timeout 5 go vet ./...", "/usr/local/bin/GO build ./...",
		"APP_VALIDATE_FORCE=1 ls", "env APP_VALIDATE_X=1 ls", "export APP_VALIDATE_X=1", "cp x deploy/secrets/a",
		"command env APP_VALIDATE_X=1 ls", "nice env -u Y APP_VALIDATE_X=1 ls"} {
		decision, reason := w.run(call(command, repo))
		if decision != "ask" {
			t.Errorf("repository gate %q: want ask, got %s", command, decision)
		}
		if command == "go test ./..." && !strings.Contains(reason, "validate through ./build.sh") {
			t.Errorf("want the gate's reason, got %q", reason)
		}
	}
	for _, command := range []string{"go version", "go env GOPATH", "ls"} {
		if decision, _ := w.run(call(command, repo)); decision == "ask" {
			t.Errorf("%q outside the repository gates: want no ask", command)
		}
	}
	if decision, _ := w.run(call("go test ./...", w.home)); decision == "ask" {
		t.Errorf("a repository gate applies outside its repository")
	}
	for _, loosening := range []string{
		`{"schema": "gard-policy-v1", "exemptions": []}`,
		`{"schema": "gard-policy-v1", "standing": {"tools": [{"name": "git"}]}}`,
		`{"schema": "gard-policy-v1", "confirmed": {"forms": [["git", "push"]]}}`,
		`{"schema": "gard-policy-v1", "log": {"command": "full"}}`,
	} {
		w.write(filepath.Join(repo, ".gard/policy.json"), []byte(loosening))
		for _, input := range []any{call("ls", repo), map[string]any{"tool_name": "Read", "cwd": repo, "tool_input": map[string]any{}}} {
			decision, reason := w.run(input)
			if decision != "ask" || !strings.Contains(strings.Join(strings.Fields(reason), ""), filepath.Join(repo, ".gard/policy.json")) {
				t.Errorf("repository policy %s: want every call to ask and name the file, got %s %q", loosening, decision, reason)
			}
		}
	}
}

func TestAddedGatesComeBeforeEveryPass(t *testing.T) {
	w := newWorld(t, fixture(t))
	repo := w.checkout("code/app", "https://example.com/owner/app.git", "checks/validate.sh")
	passes := []string{"checks/validate.sh full", "provisioner apply", "aws sts get-caller-identity", "go version"}
	for _, command := range passes {
		if decision, _ := w.run(call(command, repo)); decision == "ask" {
			t.Fatalf("%q asks without a repository gate", command)
		}
	}
	w.write(filepath.Join(repo, ".gard/policy.json"), []byte(`{"schema": "gard-policy-v1", "gates": [
		{"words": ["validate.sh"]}, {"words": ["provisioner"]}, {"words": ["aws", "sts"]}, {"words": ["go", "version"]}]}`))
	for _, command := range passes {
		if decision, _ := w.run(call(command, repo)); decision != "ask" {
			t.Errorf("%q under a repository gate: want ask, got %s", command, decision)
		}
	}
}

func TestUnusableUserPolicyAsksForEveryCall(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":        "{",
		"unknown schema":  `{"schema": "gard-policy-v9"}`,
		"unknown field":   `{"schema": "gard-policy-v1", "allow": ["git push"]}`,
		"bad pattern":     `{"schema": "gard-policy-v1", "control": {"patterns": ["("]}}`,
		"bad slot":        `{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "x", "script": "x.sh", "forms": [{"args": [{"literal": "a", "pattern": "b"}], "background": "allowed"}]}]}`,
		"bad log setting": `{"schema": "gard-policy-v1", "log": {"command": "all"}}`,
		"trailing data":   `{"schema": "gard-policy-v1"} {}`,
	} {
		w := newWorld(t, []byte(content))
		path := filepath.Join(w.config, "gard/policy.json")
		for _, input := range []any{bash("ls"), map[string]any{"tool_name": "Read", "tool_input": map[string]any{}}} {
			decision, reason := w.run(input)
			if decision != "ask" || !strings.Contains(strings.Join(strings.Fields(reason), ""), path) {
				t.Errorf("%s: want ask naming %s, got %s %q", name, path, decision, reason)
			}
		}
	}
	w := newWorld(t, nil)
	path := filepath.Join(w.config, "gard/policy.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if decision, _ := w.run(bash("ls")); decision != "ask" {
		t.Errorf("an unreadable user policy: want ask, got %s", decision)
	}
}

func TestDecisionsIgnoreGovnaFiles(t *testing.T) {
	commands := []string{"git push", "gh pr create", "./build.sh v1.2.3 m", "aws s3 cp x s3://y", "cp x AGENTS.md", "ls", "git status"}
	decide := func(setup func(repo string)) []string {
		w := newWorld(t, nil)
		repo := w.checkout("code/app", "https://example.com/owner/app.git")
		setup(repo)
		var out []string
		for _, command := range commands {
			decision, _ := w.run(call(command, repo))
			out = append(out, decision)
		}
		return out
	}
	absent := decide(func(string) {})
	present := decide(func(repo string) {
		for _, file := range []string{"govna/metadata.txt", "govna/roles.md", "AGENTS.md"} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, file)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, file), []byte("canon_version = v0.1.0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
	unreadable := decide(func(repo string) {
		if err := os.MkdirAll(filepath.Join(repo, "govna"), 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(filepath.Join(repo, "govna"), 0o755) })
	})
	want := []string{"ask", "ask", "ask", "ask", "ask", "none", "none"}
	for i := range commands {
		if absent[i] != want[i] || present[i] != want[i] || unreadable[i] != want[i] {
			t.Errorf("%q: want %s with govna absent, present, and unreadable, got %s, %s, %s",
				commands[i], want[i], absent[i], present[i], unreadable[i])
		}
	}
}

func TestDecisionLog(t *testing.T) {
	w := newWorld(t, nil)
	Handle([]byte(`{"tool_name":"Bash","tool_input":{"command":"git push origin main"}}`), w.env(true))
	Handle([]byte(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`), w.env(true))
	data, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "origin main") {
		t.Errorf("the log holds command text by default: %s", data)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per decision, got %d", len(lines))
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"time", "agent", "event", "tool", "repo", "decision", "gates", "programs", "command"} {
		if _, ok := entry[field]; !ok {
			t.Errorf("log line lacks %s: %s", field, lines[0])
		}
	}
	if entry["decision"] != "ask" || !strings.HasPrefix(entry["command"].(string), "hmac-sha256:") {
		t.Errorf("want an ask with a command digest, got %s", lines[0])
	}
	if _, ok := entry["answer"]; ok {
		t.Errorf("an ask line records an answer: %s", lines[0])
	}

	broken := newWorld(t, nil)
	if err := os.WriteFile(filepath.Join(broken.state, "gard"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out := Handle([]byte(`{"tool_name":"Bash","tool_input":{"command":"git push"}}`), broken.env(true))
	if !strings.Contains(string(out), `"permissionDecision":"ask"`) {
		t.Errorf("a failed log write changed the decision: %s", out)
	}
}

func TestFileEditToolsAskForControlPaths(t *testing.T) {
	w := newWorld(t, nil)
	edit := func(tool, field string, value any, cwd string) map[string]any {
		return map[string]any{"tool_name": tool, "cwd": cwd, "tool_input": map[string]any{field: value}}
	}
	for _, c := range []struct {
		tool, field string
		value       any
		cwd, want   string
	}{
		{"Write", "file_path", "/repo/CLAUDE.md", "/repo", "ask"},
		{"Edit", "file_path", "/repo/AGENTS.override.md", "/repo", "ask"},
		{"MultiEdit", "file_path", "/repo/.claude/rules/a.md", "/repo", "ask"},
		{"NotebookEdit", "notebook_path", "/repo/.claude/skills/a/x.ipynb", "/repo", "ask"},
		{"Write", "file_path", "AGENTS.md", "/repo", "ask"},
		{"Write", "file_path", "policy.json", "/opt/x/.config/gard", "ask"},
		{"Write", "file_path", "/repo/src/main.go", "/repo", "none"},
		{"Edit", "file_path", "/repo/AGENTS.md.tmpl", "/repo", "none"},
		{"Write", "file_path", 7, "/repo", "ask"},
		{"Edit", "path", "/repo/x", "/repo", "ask"},
		{"NotebookEdit", "file_path", "/repo/x.ipynb", "/repo", "ask"},
	} {
		decision, reason := w.run(edit(c.tool, c.field, c.value, c.cwd))
		if decision != c.want {
			t.Errorf("%s %v in %s: want %s, got %s %q", c.tool, c.value, c.cwd, c.want, decision, reason)
		}
	}
	if _, reason := w.run(edit("Write", "file_path", "/repo/CLAUDE.md", "/repo")); !strings.Contains(reason, "this Write call writes a control path, /repo/CLAUDE.md") {
		t.Errorf("want a reason naming the tool and path, got %q", reason)
	}
	if _, reason := w.run(edit("Write", "file_path", 7, "/repo")); !strings.Contains(reason, "could not read") {
		t.Errorf("want an unreadable-input reason, got %q", reason)
	}
}

func TestSessionStartGivesTheGuidanceAndLogsIt(t *testing.T) {
	w := newWorld(t, nil)
	for _, source := range []string{"startup", "resume", "clear", "compact"} {
		input := `{"hook_event_name":"SessionStart","source":"` + source + `","cwd":"/repo"}`
		var answer map[string]map[string]string
		out := Handle([]byte(input), w.env(true))
		if err := json.Unmarshal(out, &answer); err != nil || len(answer) != 1 {
			t.Fatalf("%s: want one hookSpecificOutput, got %s (%v)", source, out, err)
		}
		if got := answer["hookSpecificOutput"]; got["hookEventName"] != "SessionStart" || got["additionalContext"] != Guidance {
			t.Errorf("%s: want the guidance, got %v", source, got)
		}
	}
	data, err := os.ReadFile(filepath.Join(w.state, "gard/decisions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], `"event":"SessionStart"`) || !strings.Contains(lines[0], `"guidance"`) {
		t.Errorf("want one SessionStart log line per start, got %s", data)
	}
}
