package shell

import (
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func firstArgs(t *testing.T, command string) []*syntax.Word {
	t.Helper()
	file, err := Parse(command)
	if err != nil {
		t.Fatal(err)
	}
	return file.Stmts[0].Cmd.(*syntax.CallExpr).Args
}

func TestPlainWords(t *testing.T) {
	cases := []struct {
		command string
		want    string
		plain   bool
	}{
		{"git", "git", true},
		{"'a b'", "a b", true},
		{`"a"'b'c`, "abc", true},
		{`"$x"`, "", false},
		{`a\.md`, "", false},
		{"$'a'", "", false},
		{"g?t", "", false},
		{"~/x", "", false},
		{"[", "[", true},
	}
	for _, c := range cases {
		got, ok := Plain(firstArgs(t, c.command)[0], true)
		if got != c.want || ok != c.plain {
			t.Errorf("%s: want %q %v, got %q %v", c.command, c.want, c.plain, got, ok)
		}
	}
	if got, ok := Plain(firstArgs(t, "x *.md")[1], false); !ok || got != "*.md" {
		t.Errorf("a pattern in an operand is plain text: got %q %v", got, ok)
	}
}

func TestLooseAndBrief(t *testing.T) {
	args := firstArgs(t, `cp "$HOME/.claude/settings.json" AGENTS\.md`)
	if got := Loose(args[1]); got != "\x00/.claude/settings.json" {
		t.Errorf("got %q", got)
	}
	if got := Loose(args[2]); got != "AGENTS.md" {
		t.Errorf("got %q", got)
	}
	if got := Brief("\x00/" + string(make([]byte, 0)) + "x"); got != ".../x" {
		t.Errorf("got %q", got)
	}
}

func TestOperand(t *testing.T) {
	args := firstArgs(t, `rg <(ls) x -n $opts "-x" {a,b}`)
	want := []bool{true, true, true, false, false, false, false}
	for i, arg := range args {
		if Operand(arg) != want[i] {
			t.Errorf("word %d: want operand %v", i, want[i])
		}
	}
}

func TestParseRejectsBrokenSyntax(t *testing.T) {
	for _, command := range []string{"ls (", "if then"} {
		if _, err := Parse(command); err == nil {
			t.Errorf("%q parses", command)
		}
	}
}
