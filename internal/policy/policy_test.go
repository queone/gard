package policy

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultHoldsTheGenericGateList(t *testing.T) {
	p, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"am", "apply", "checkout", "cherry-pick", "clean", "commit", "config", "merge", "pull",
		"push", "rebase", "reset", "restore", "revert", "rm", "switch", "tag", "update-ref", "worktree"} {
		if !p.GitWrites[sub] {
			t.Errorf("git %s is not gated", sub)
		}
	}
	if len(p.GitWrites) != 19 || len(p.GHWrites) != 10 || len(p.Wrappers) != 7 {
		t.Errorf("want 19 git writes, 10 gh groups, and 7 wrappers, got %d, %d, %d", len(p.GitWrites), len(p.GHWrites), len(p.Wrappers))
	}
	if len(p.Standing) != 0 || len(p.Exemptions) != 0 || len(p.Forms) != 0 {
		t.Errorf("the default policy holds a user grant")
	}
	if !p.ReleaseVersion.MatchString("v26.12.03a") || p.ReleaseVersion.MatchString("prep") {
		t.Errorf("release version pattern is wrong")
	}
	if p.FreezePath != "~/.local/state/agents/freeze" || p.LogCommand != "hash" {
		t.Errorf("freeze path %q, log command %q", p.FreezePath, p.LogCommand)
	}
}

func TestLoadSkipsMissingFiles(t *testing.T) {
	home := t.TempDir()
	p, err := Load(func(string) string { return "" }, home, home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Sources, []string{"default"}) {
		t.Errorf("got sources %v", p.Sources)
	}
}

func TestLoadMergesUserAndRepositoryPolicies(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "config")
	repo := filepath.Join(root, "repo")
	write(t, filepath.Join(config, "gard/policy.json"), `{"schema": "gard-policy-v1",
		"standing": {"tools": [{"name": "syncer", "path_subcommands": ["push"]}]},
		"confirmed": {"forms": [["app", "-v"]]}, "log": {"command": "none"},
		"gates": [{"words": ["deploy"]}]}`)
	write(t, filepath.Join(repo, ".git/config"), "")
	write(t, filepath.Join(repo, ".gard/policy.json"), `{"schema": "gard-policy-v1", "variables": ["APP_"],
		"control": {"patterns": ["secrets/"]}}`)
	sub := filepath.Join(repo, "a/b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}
	p, err := Load(getenv, root, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Standing["syncer"]; !ok || len(p.Forms) != 1 || p.LogCommand != "none" || len(p.Gates) != 1 || len(p.Variables) != 1 {
		t.Errorf("merge lost a part: %+v", p)
	}
	if len(p.Sources) != 3 {
		t.Errorf("want three sources, got %v", p.Sources)
	}
	if !p.Control[len(p.Control)-1].MatchString("SECRETS/x") {
		t.Errorf("an added control pattern does not ignore case")
	}
}

func TestRepositoryPolicyCannotLoosen(t *testing.T) {
	for _, body := range []string{
		`{"schema": "gard-policy-v1", "exemptions": []}`,
		`{"schema": "gard-policy-v1", "standing": {"tools": []}}`,
		`{"schema": "gard-policy-v1", "confirmed": {"forms": []}}`,
		`{"schema": "gard-policy-v1", "log": {"command": "full"}}`,
		`{"schema": "gard-policy-v1", "freeze": {"path": "/x"}}`,
	} {
		repo := t.TempDir()
		write(t, filepath.Join(repo, ".git/config"), "")
		write(t, filepath.Join(repo, ".gard/policy.json"), body)
		_, err := Load(func(string) string { return "" }, t.TempDir(), repo)
		var perr *Error
		if !errors.As(err, &perr) || perr.File != filepath.Join(repo, ".gard/policy.json") {
			t.Errorf("%s: want a policy error naming the file, got %v", body, err)
		}
	}
}

func TestUserPolicyValidation(t *testing.T) {
	for _, body := range []string{
		`{"schema": "gard-policy-v1", "freeze": {"path": "/x"}}`,
		`{"schema": "gard-policy-v1", "standing": {"tools": [{"name": "/bin/x"}]}}`,
		`{"schema": "gard-policy-v1", "confirmed": {"forms": [[]]}}`,
		`{"schema": "gard-policy-v1", "gates": [{"words": []}]}`,
		`{"schema": "gard-policy-v1", "gates": [{"words": [5]}]}`,
		`{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "o", "script": "../x.sh", "forms": [{"args": [], "background": "allowed"}]}]}`,
		`{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "o", "script": "x.sh", "forms": [{"args": [], "background": "sometimes"}]}]}`,
		`{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "o", "script": "x.sh", "forms": [{"args": [{"temp_file": {"roots": ["tmp"]}}], "background": "allowed"}]}]}`,
		`{"schema": "gard-policy-v1", "exemptions": [{"name": "x", "origin": "o", "script": "x.sh", "forms": []}]}`,
	} {
		config := t.TempDir()
		write(t, filepath.Join(config, "gard/policy.json"), body)
		_, err := Load(func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return config
			}
			return ""
		}, t.TempDir(), "")
		if _, ok := errors.AsType[*Error](err); !ok {
			t.Errorf("%s: want a policy error, got %v", body, err)
		}
	}
}

func TestExampleUserPolicyLoads(t *testing.T) {
	data, err := os.ReadFile("../../examples/user-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	write(t, filepath.Join(config, "gard/policy.json"), string(data))
	p, err := Load(func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	}, t.TempDir(), "")
	if err != nil {
		t.Fatalf("examples/user-policy.json does not load: %v", err)
	}
	if len(p.Exemptions) != 1 || len(p.Standing) != 1 || len(p.Gates) != 1 {
		t.Errorf("the example lost a part: %+v", p)
	}
}

func TestUserPathAndRepoRoot(t *testing.T) {
	if got := UserPath(func(string) string { return "" }, "/h"); got != "/h/.config/gard/policy.json" {
		t.Errorf("got %s", got)
	}
	if RepoRoot("relative") != "" || RepoRoot("") != "" {
		t.Errorf("a relative or empty folder has a repository root")
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRelocatedAgentHomesAreProtected(t *testing.T) {
	home := t.TempDir()
	codexHome, claudeDir := filepath.Join(home, "tools/one"), "/opt/agent-two"
	vars := map[string]string{"HOME": home, "CODEX_HOME": codexHome, "CLAUDE_CONFIG_DIR": claudeDir,
		"XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_STATE_HOME": filepath.Join(home, "state")}
	p, err := Load(func(key string) string { return vars[key] }, home, "")
	if err != nil {
		t.Fatal(err)
	}
	matches := func(text string) bool {
		for _, re := range p.Control {
			if re.MatchString(text) {
				return true
			}
		}
		return false
	}
	for _, text := range []string{codexHome + "/prompts/a.md", "~/tools/one/AGENTS.override.md", "\x00/tools/one/config.toml",
		claudeDir + "/CLAUDE.md", claudeDir + "/output-styles/a.md", claudeDir + "/settings.json", "/opt/agent-two/rules/x\x00"} {
		if !matches(text) {
			t.Errorf("%q: want a control path", text)
		}
	}
	for _, text := range []string{codexHome + "/sessions/a.jsonl", claudeDir + "/projects/x/memory/MEMORY.md", "/opt/one/prompts/a.md"} {
		if matches(text) {
			t.Errorf("%q: want no control path", text)
		}
	}
}

func TestPassLastNeedsATempFileCheck(t *testing.T) {
	load := func(body string) (*Policy, error) {
		config := t.TempDir()
		write(t, filepath.Join(config, "gard/policy.json"), body)
		return Load(func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return config
			}
			return ""
		}, t.TempDir(), "")
	}
	for _, body := range []string{
		`{"schema": "gard-policy-v1", "gates": [{"words": ["govna", "render"], "pass_last": {}}]}`,
		`{"schema": "gard-policy-v1", "gates": [{"words": ["govna", "render"], "pass_last": {"temp_file": {"roots": ["tmp"]}}}]}`,
	} {
		if _, err := load(body); err == nil || !strings.Contains(err.Error(), `gate "govna render"`) {
			t.Errorf("%s: want an error naming the gate, got %v", body, err)
		}
	}
	p, err := load(`{"schema": "gard-policy-v1", "gates": [{"words": ["govna", "render"], "pass_last": {"temp_file": {"roots": ["/private/tmp"], "may_be_missing": true}}}]}`)
	if err != nil || len(p.Gates) != 1 || p.Gates[0].PassLast == nil || !p.Gates[0].PassLast.MayBeMissing {
		t.Errorf("want a gate with its pass, got %+v %v", p, err)
	}
}
