package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestInstructionFilesAreControlPaths(t *testing.T) {
	p := defaults(t)
	decide := func(command string) Result {
		return Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}, Cwd: "/opt/x/code/app"})
	}
	for _, target := range []string{"AGENTS.md", "AGENTS.override.md", "CLAUDE.md", "CLAUDE.local.md", ".claude/CLAUDE.md",
		".claude/rules/a.md", ".claude/skills/a/SKILL.md", ".claude/agents/a.md", ".claude/commands/a.md",
		".claude/output-styles/a.md", ".agents/skills/a/SKILL.md", "/etc/codex/skills/a/SKILL.md",
		"~/.codex/AGENTS.override.md", "~/.codex/prompts/a.md", ".codex/agents/a.toml", "~/.config/claude/rules/a.md",
		"~/.config/claude/CLAUDE.md", "AGENTS.md$X", `CLAUDE.md"$X"`, "--out=AGENTS.md", `'AGENTS.md\tb'`, `"AGENTS.md\tb"`} {
		if r := decide("cp x " + target); r.Decision != Ask || !slices.Contains(r.Gates, "control") {
			t.Errorf("cp x %s: want a control ask, got %+v", target, r)
		}
	}
	if r := decide("python3 - <<'EOF'\nx = {\"AGENTS.md\\tb\": 1}\nEOF"); r.Decision != Ask {
		t.Errorf("a heredoc naming AGENTS.md before an escape: want ask, got %+v", r)
	}
	for _, command := range []string{"sd a b AGENTS.md.tmpl", "cp x AGENTS.md.bak", "cp x docs/claude.md.txt", "cat CLAUDE.md",
		"rg -n x .claude/rules"} {
		if r := decide(command); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
}

// unsetEnv removes variables from the test's environment and restores them afterward.
func unsetEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Setenv(name, value) })
		}
	}
}

func scratch(t *testing.T, files ...string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(file)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, file), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func decideAt(p *policy.Policy, cwd, home, command string) Result {
	return Decide(p, Request{Tool: "Bash", Command: command, Fields: []string{"command"}, Cwd: cwd, Home: home})
}

var testVariables = []string{"C", "D", "B", "b", "f", "i", "N", "P", "R", "S", "T", "x", "y", "UNSET"}

func TestWriteTargetsBuiltFromPiecesAsk(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	for _, command := range []string{`C=AGENTS; cat > $C.md`, `C=.md; cp x AGENTS$C`, `cp x {AGENTS,x}.md`,
		`if true; then C=AGENTS.md; else C=x; fi; cp y "$C"`, `for C in AGENTS; do cp x "$C.md"; done`,
		`read C <<< AGENTS; cp x "$C.md"`, `C=AGENTSx; cp x "${C%x}.md"`, `D=AGENTS; C=$D.md; cp x "$C"`,
		`C=AGENTS; export E=1; cp x "$C.md"`, `source ./env.sh; cp x "$C.md"`} {
		if r := decideAt(p, "/opt/x/code/app", "", command); r.Decision != Ask || !slices.Contains(r.Gates, "control") {
			t.Errorf("%s: want a control ask, got %+v", command, r)
		}
	}
	for _, command := range []string{`C=x; cp y "$C.md"`, `cp x {a,b}.md`, `C=AGENTS; echo "$C" > notes.txt`,
		`cp x "$UNSET.md"`} {
		if r := decideAt(p, "/opt/x/code/app", "", command); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
}

func TestGlobsMatchTheFilesInEachFolder(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	full := scratch(t, "AGENTS.md", ".claude/rules/a.md")
	empty := scratch(t, "README.md")
	home := scratch(t, ".config/gard/policy.json")
	for _, command := range []string{`cp x A*S.md`, `cp x AGENTS.m[d]`, `P='A*S'; cp x $P.md`, `cp x .cl*/rules/a.md`} {
		if r := decideAt(p, full, "", command); r.Decision != Ask || !slices.Contains(r.Gates, "control") {
			t.Errorf("%s with the files: want a control ask, got %+v", command, r)
		}
		if r := decideAt(p, empty, "", command); r.Decision != None {
			t.Errorf("%s without the files: want none, got %+v", command, r)
		}
	}
	if r := decideAt(p, empty, home, `cp x ~/.config/g*d/policy.json`); r.Decision != Ask {
		t.Errorf("a glob from the home folder: want ask, got %+v", r)
	}
	if r := decideAt(p, empty, home, `cp x "$HOME"/.config/g*d/policy.json`); r.Decision != Ask {
		t.Errorf("a glob from $HOME: want ask, got %+v", r)
	}
	loop := `for f in *.md; do cp x "$f"; done`
	if r := decideAt(p, full, "", loop); r.Decision != Ask || !strings.Contains(r.Reason, "a control path") {
		t.Errorf("a for list glob that matches AGENTS.md: want a control ask, got %+v", r)
	}
	if r := decideAt(p, empty, "", loop); r.Decision != None {
		t.Errorf("a for list glob without the files: want none, got %+v", r)
	}
	for i := range 9 {
		if err := os.WriteFile(filepath.Join(full, fmt.Sprintf("n%d.md", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := decideAt(p, full, "", loop); r.Decision != Ask || !strings.Contains(r.Reason, "cannot resolve") {
		t.Errorf("a for list glob past the value limit: want an unresolved ask, got %+v", r)
	}
	if r := decideAt(p, full, "", `cd "$D" && cp x A*S.md`); r.Decision != None {
		t.Errorf("a glob after an unreadable cd: want none, got %+v", r)
	}
	if r := decideAt(p, "", "", `cp x A*S.md`); r.Decision != None {
		t.Errorf("a glob with no current folder: want none, got %+v", r)
	}
	if r := decideAt(p, full, "", `cp x 'A*S.md' "A*S.md" A\*S.md`); r.Decision != None {
		t.Errorf("quoted glob characters: want none, got %+v", r)
	}
}

func TestUnresolvedValuesAsk(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	for _, command := range []string{`read N; touch "/tmp/result-$N"`, `declare C=x; cp y "$C"`,
		`C=$(cat list); cp x "$C/AGENTS.md"`} {
		r := decideAt(p, "/opt/x/code/app", "", command)
		if r.Decision != Ask || !slices.Contains(r.Gates, "control") {
			t.Errorf("%s: want a control ask, got %+v", command, r)
		}
	}
	for _, command := range []string{`C=$(cat list); cp x "$C"`, `N=$(date +%s); touch "/tmp/result-$N"`,
		`T=$(mktemp -d -t x); cp x "$T/y"`, `x=1; y=$((x+1)); echo $y > "/tmp/$y"`, `i=0; ((i++)); cp x "/tmp/$i"`,
		`for f in $(git ls-files); do echo "$f"; done`, `R=$(pwd); cat "$R/README.md"`, `R=$(pwd); cp x "$R/out"`,
		`cp x "$UNSET"`} {
		if r := decideAt(p, "/opt/x/code/app", "", command); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
	if r := decideAt(p, "/opt/x/.config/gard", "", `R=$(pwd); cp x "$R/policy.json"`); r.Decision != Ask {
		t.Errorf("a $(pwd) value in a control folder: want ask, got %+v", r)
	}
}

func TestSetupStepsBeforeAReadAreQuiet(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	for _, command := range []string{"mkdir -p /tmp/x && cat AGENTS.md", "B=/tmp/x; cat AGENTS.md", "b=1; nl AGENTS.md"} {
		if r := decideAt(p, "/opt/x/code/app", "", command); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
	for _, command := range []string{"PATH=/tmp:$PATH; cat AGENTS.md", "CDPATH=x; cat AGENTS.md", "mkdir -p .claude/hooks",
		"B=AGENTS.md; cat x", "LD_PRELOAD=x; cat AGENTS.md", "path=(/tmp); cat AGENTS.md",
		"for PATH in /tmp; do cat AGENTS.md; done", "for ((i=0; i<1; i++)); do cat AGENTS.md; done"} {
		if r := decideAt(p, "/opt/x/code/app", "", command); r.Decision != Ask {
			t.Errorf("%s: want ask, got %+v", command, r)
		}
	}
	root := scratch(t, "AGENTS.md", "a.md")
	for _, command := range []string{"wc -l *.md", "head -5 *.md", `for f in *.md; do wc -l "$f"; done`} {
		if r := decideAt(p, root, "", command); r.Decision != None {
			t.Errorf("%s: want none, got %+v", command, r)
		}
	}
	for _, command := range []string{`C=-n; wc -l "$C" AGENTS.md`, `C=$(cat list); wc -l "$C" AGENTS.md`} {
		if r := decideAt(p, root, "", command); r.Decision != Ask {
			t.Errorf("%s: a value that may be an option: want ask, got %+v", command, r)
		}
	}
	if r := decideAt(p, root, "", "cp x *.md"); r.Decision != Ask {
		t.Errorf("a glob write beside AGENTS.md: want ask, got %+v", r)
	}
	if err := os.WriteFile(filepath.Join(root, "-n.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := decideAt(p, root, "", "wc -l *.md"); r.Decision != Ask {
		t.Errorf("a glob that matches an option: want ask, got %+v", r)
	}
	t.Setenv("B", "1")
	if r := decideAt(p, "/opt/x/code/app", "", "B=/tmp/x; cat AGENTS.md"); r.Decision != Ask {
		t.Errorf("an inherited name: want ask, got %+v", r)
	}
	unsetEnv(t, "B")
	p.Variables = append(p.Variables, policy.Variable{Prefix: "B", Source: "test"})
	if r := decideAt(p, "/opt/x/code/app", "", "B=/tmp/x; cat AGENTS.md"); r.Decision != Ask {
		t.Errorf("a policy variable prefix: want ask, got %+v", r)
	}
}

func TestPassLastLetsOnlyALiteralTemporaryTargetThrough(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	root := scratch(t, "real/file")
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	p.Gates = append(p.Gates, policy.Gate{Words: [][]string{{"govna"}, {"render"}}, Reason: "govna render writes files",
		Source: "user", PassLast: &policy.TempFile{Roots: []string{root}, MayBeMissing: true}})
	if r := decideAt(p, "/opt/x/code/app", "", "govna render "+root+"/x"); r.Decision != None {
		t.Errorf("a literal temporary target: want none, got %+v", r)
	}
	for _, command := range []string{"govna render .", "govna render " + root + "/../x", "govna render " + root + "/link",
		`S=$(mktemp -d); govna render "$S"`} {
		r := decideAt(p, "/opt/x/code/app", "", command)
		if r.Decision != Ask || !slices.Contains(r.Gates, "gate") || !strings.Contains(r.Reason, "create the temporary folder in one call") {
			t.Errorf("%s: want a gate ask naming the fix, got %+v", command, r)
		}
	}
	if r := decideAt(p, "/opt/x/code/app", "", "govna render "+root+"/x && cp x AGENTS.md"); r.Decision != Ask ||
		!slices.Contains(r.Gates, "control") {
		t.Errorf("a passing target beside a control write: want a control ask, got %+v", r)
	}
	for _, rule := range Rules(p) {
		if slices.Contains(rule.Pattern[0], "govna") {
			t.Errorf("a gate with pass_last has a Codex rule: %+v", rule)
		}
	}
	p.Gates = append(p.Gates, policy.Gate{Words: [][]string{{"govna"}}, Reason: "govna", Source: "user"})
	r := Decide(p, Request{Tool: CodexShell, Command: "govna render .", Cwd: "/opt/x/code/app", Rules: Rules(p)})
	if r.Decision != Ask || r.Native {
		t.Errorf("a failed pass beside a matching rule: want a non-native ask, got %+v", r)
	}
}

func TestExpansionLimits(t *testing.T) {
	unsetEnv(t, testVariables...)
	p := defaults(t)
	eight := "for C in 1 2 3 4 5 6 7 8; do :; done; cp x \"$C.md\""
	nine := "for C in 1 2 3 4 5 6 7 8 9; do :; done; cp x \"$C.md\""
	if r := decideAt(p, "/opt/x/code/app", "", eight); r.Decision != None {
		t.Errorf("8 values: want none, got %+v", r)
	}
	if r := decideAt(p, "/opt/x/code/app", "", nine); r.Decision != Ask || !strings.Contains(r.Reason, "cannot resolve") {
		t.Errorf("9 values: want an unresolved ask, got %+v", r)
	}
	if r := decideAt(p, "/opt/x/code/app", "", `while true; do C=x$C; done; cp y "$C.md"`); r.Decision != Ask ||
		!strings.Contains(r.Reason, "cannot resolve") {
		t.Errorf("a loop that keeps adding values: want an unresolved ask, got %+v", r)
	}
	if r := decideAt(p, "/opt/x/code/app", "", "cp x {1..256}"); r.Decision != None {
		t.Errorf("256 brace results: want none, got %+v", r)
	}
	if r := decideAt(p, "/opt/x/code/app", "", "cp x {1..257}"); r.Decision != Ask || !strings.Contains(r.Reason, "more than 256") {
		t.Errorf("257 brace results: want ask, got %+v", r)
	}
	var files []string
	for i := range 257 {
		files = append(files, fmt.Sprintf("f%03d", i))
	}
	many := scratch(t, files[:256]...)
	if r := decideAt(p, many, "", "cp x f*"); r.Decision != None {
		t.Errorf("256 glob matches: want none, got %+v", r)
	}
	if err := os.WriteFile(filepath.Join(many, files[256]), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := decideAt(p, many, "", "cp x f*"); r.Decision != Ask || !strings.Contains(r.Reason, "more than 256") {
		t.Errorf("257 glob matches: want ask, got %+v", r)
	}
}

func TestAGlobThatEndsInASlashMatchesFoldersOnly(t *testing.T) {
	p := defaults(t)
	root := scratch(t, "AGENTS.md", "src/main.go")
	if r := decideAt(p, root, "", "cp x */"); r.Decision != None {
		t.Errorf("a folder glob beside AGENTS.md: want none, got %+v", r)
	}
}
