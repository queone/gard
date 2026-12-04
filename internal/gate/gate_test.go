package gate

import (
	"os"
	"path/filepath"
	"slices"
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

func TestRelativeWritesCountInTheFolderACommandRunsIn(t *testing.T) {
	p := defaults(t)
	decide := func(cwd, command string) Result {
		return Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}, Cwd: cwd})
	}
	app, gard := "/opt/x/code/app", "/opt/x/.config/gard"
	for _, c := range []struct{ cwd, command string }{
		{app, "cd ~/.config && cp x gard/"}, {app, "cd ~/.config/gard && cp x policy.json"},
		{app, "pushd ~/.config/gard && cp x policy.json"}, {app, "cd ~/.config; cd gard; rm policy.json"},
		{app, "cd ~/.config/claude && echo x > settings.json"}, {app, "cd ~ && cd .config/gard && cp x y"},
		{app, "builtin cd ~/.config/gard && cp x policy.json"}, {app, "command cd ~/.config/gard && cp x policy.json"},
		{app, "if test -n x; then cd ~/.config; fi; cp x gard/"}, {app, "cd /tmp || cd ~/.config/gard; cp x policy.json"},
		{app, "for n in 1 2; do cp x policy.json; cd ~/.config/gard; done"},
		{app, "while true; do cp x policy.json; cd ~/.config/gard; done"},
		{app, "case x in x) cd ~/.config/gard;; esac; cp x policy.json"},
		{app, "cd ~/.config/gard && cp x \"$(echo y)\" policy.json"}, {app, "cd ~/.config/gard && echo \"$(cp x policy.json)\""},
		{app, "cd -P ~/.config/gard && cp x policy.json"}, {app, "cd ~/.config/gard && pushd /tmp && popd && cp x policy.json"},
		{gard, "cp x policy.json"}, {gard, "cd /tmp; cp x policy.json"}, {gard, "cd tmp; cp x ../policy.json"},
		{gard, "touch x"},
	} {
		if r := decide(c.cwd, c.command); r.Decision != Ask || !slices.Contains(r.Gates, "control") {
			t.Errorf("%s in %s: want a control ask, got %+v", c.command, c.cwd, r)
		}
	}
	for _, c := range []struct{ cwd, command string }{
		{app, "cd ~/.config/gard"}, {app, "pushd ~/.config/gard"}, {app, "cd ~/.config && cat gard/policy.json"},
		{app, "cd ~/.config/gard && ls -la"}, {app, "(cd ~/.config/gard); cp x policy.json"},
		{app, "cd ~/.config/gard | true; cp x policy.json"}, {app, "pushd ~/.config/gard; popd; cp x policy.json"},
		{app, "cd \"$D\" && cp x policy.json"}, {app, "cd - && cp x policy.json"}, {app, "cd ~other && cp x policy.json"},
		{app, "cd ~/.config/gard &"},
		{gard, "ls"}, {gard, "cd /tmp && cp x policy.json"}, {gard, "cd /tmp && cp x y"}, {app, "cp x y"},
		{app, "timeout 5 cp x y"}, {"", "cd ~/.config/gard; cat policy.json"},
		{"/opt/x/.config", "python3 <<'gard'\nprint(1)\ngard"}, {"/opt/x/.config", "python3 <<< gard"},
	} {
		if r := decide(c.cwd, c.command); r.Decision != None {
			t.Errorf("%s in %s: want none, got %+v", c.command, c.cwd, r)
		}
	}
}

func TestFolderSetsStayBounded(t *testing.T) {
	p := defaults(t)
	command := "for a in 1; do for b in 1; do for c in 1; do cd x; cd y; cd z; done; done; done; cp a policy.json"
	if r := Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}, Cwd: "/opt/x/code/app"}); r.Decision != None {
		t.Errorf("want none for writes outside every control folder, got %+v", r)
	}
	if got := merge(place{{dir: "/a"}}, place{{dir: "/a"}, {dir: "/b"}}).dirs(); !slices.Equal(got, []string{"/a", "/b"}) {
		t.Errorf("merge: got %v", got)
	}
	var many place
	for i := range maxFolders + 1 {
		many = merge(many, place{{dir: "/" + string(rune('a'+i))}})
	}
	if len(many.dirs()) != 0 {
		t.Errorf("past %d folders, want the folder unknown, got %v", maxFolders, many.dirs())
	}
}
