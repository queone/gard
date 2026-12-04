package gate

import (
	"os"
	"path/filepath"
	"testing"

	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/policy"
)

func defaults(t *testing.T) *policy.Policy {
	t.Helper()
	p, err := policy.Default()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnknownSyntaxAsks(t *testing.T) {
	for _, node := range []syntax.Node{&syntax.TestDecl{}, &syntax.RepeatClause{}, &syntax.TryClause{}, &syntax.FlagsArithm{}, &syntax.CallArithm{}} {
		if known(node) {
			t.Errorf("%T counts as known", node)
		}
	}
	e := &engine{p: defaults(t)}
	e.walk(&syntax.TestDecl{Description: &syntax.Word{}, Body: &syntax.Stmt{}}, true, false)
	if len(e.found) == 0 || e.found[0].gate != "syntax" {
		t.Errorf("want a syntax finding, got %+v", e.found)
	}
}

func TestDecideReportsGatesAndPrograms(t *testing.T) {
	p := defaults(t)
	r := Decide(p, Request{Tool: "Bash", Command: "timeout 5 git push && cp x AGENTS.md", Fields: []string{"command"}})
	if r.Decision != Ask || len(r.Gates) != 2 || r.Gates[0] != "git" || r.Gates[1] != "control" {
		t.Errorf("got %+v", r)
	}
	if len(r.Programs) != 2 || r.Programs[0] != "git" || r.Programs[1] != "cp" {
		t.Errorf("want the programs past the wrapper, got %v", r.Programs)
	}
	if r := Decide(p, Request{Tool: "Bash", Command: "ls", Fields: []string{"command"}}); r.Decision != None {
		t.Errorf("got %+v", r)
	}
}

func TestMonitorUsesNoConfirmedForm(t *testing.T) {
	p := defaults(t)
	if r := Decide(p, Request{Tool: "Monitor", Command: "gh api repos/o/r", Background: true}); r.Decision != Ask {
		t.Errorf("a Monitor gh api read: want ask, got %+v", r)
	}
	if r := Decide(p, Request{Tool: "Bash", Command: "gh api repos/o/r", Fields: []string{"command"}}); r.Decision != None {
		t.Errorf("a Bash gh api read: want none, got %+v", r)
	}
}

func TestCurlFamilyNeedsThePolicy(t *testing.T) {
	p := defaults(t)
	e := &engine{p: p}
	words := []string{"curl", "-q", "-fsS", "https://example.org/"}
	if e.confirmed(words) {
		t.Errorf("curl is confirmed without its family")
	}
	p.Families["curl-read"] = true
	if !e.confirmed(words) {
		t.Errorf("curl is not confirmed with its family")
	}
}

func TestUnclearWrappersAndGitActionsAsk(t *testing.T) {
	p := defaults(t)
	for _, command := range []string{
		`timeout "$DURATION" git push`, `env -S 'git push'`, `env --split-string='git push'`, `env --split 'git push'`,
		`env -iS 'git push'`, `nice -n 5 env -S 'git push'`, `git stash "$ACTION"`, `git stash -q "$ACTION"`,
		`git remote "$ACTION" origin`, `git branch "$FLAG" main`, `ACTION=drop; git stash "$ACTION"`,
	} {
		if r := Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}}); r.Decision != Ask {
			t.Errorf("%s: want ask, got %+v", command, r)
		}
	}
	for _, command := range []string{"env -uS ls", "command -v git", "git stash list", "git branch --show-current",
		"timeout 5 ls", "env FOO=1 ls", `git log "$REF"`} {
		if r := Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}}); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
}

func TestOwnScriptRefusesASymlinkedFolderAnywhereOnItsPath(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tools/real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tools/real/runner.sh"), []byte("# fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !ownScript(root, "tools/real/runner.sh") {
		t.Errorf("a plain nested script is refused")
	}
	if err := os.Symlink(filepath.Join(root, "tools/real"), filepath.Join(root, "tools/nested")); err != nil {
		t.Fatal(err)
	}
	if ownScript(root, "tools/nested/runner.sh") {
		t.Errorf("a script behind a symlinked middle folder is accepted")
	}
}

func TestControlReadsCountPerChainPart(t *testing.T) {
	p := defaults(t)
	for _, command := range []string{"cat AGENTS.md; govna version", "cat AGENTS.md && git status", "nl -ba AGENTS.md | sed -n '1,9p'",
		"nl -ba AGENTS.md", "rg -n x AGENTS.md || true"} {
		if r := Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}}); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
	for _, command := range []string{"cat AGENTS.md; cp x AGENTS.md", "cat AGENTS.md | sh", "cat AGENTS.md | govna x",
		"f=AGENTS.md; sed -i s/a/b/ \"$f\"", "nl AGENTS.md > AGENTS.md.new && mv AGENTS.md.new AGENTS.md", "unknowncommand; cat AGENTS.md",
		"alias cat=sd; cat AGENTS.md"} {
		if r := Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}}); r.Decision != Ask {
			t.Errorf("%s: want ask, got %+v", command, r)
		}
	}
}
