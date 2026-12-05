// Command gard guards coding agents' tool calls with hard gates. It answers Claude Code's and Codex's hooks, prints
// Codex's native rules, and prints the decision for one command or the merged policy for a folder.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/queone/gard/internal/claude"
	"github.com/queone/gard/internal/codex"
	"github.com/queone/gard/internal/gate"
	"github.com/queone/gard/internal/policy"
)

const programVersion = "0.5.0"

// maxInput bounds one hook input.
const maxInput = 4 << 20

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run executes one gard invocation and answers its exit status: 0 on success, 1 when the work failed, and 2 for
// bad usage.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	color := colorOutput(stdout, getenv)
	if len(args) == 0 {
		fmt.Fprint(stderr, render(mainPage, false))
		return 2
	}
	switch args[0] {
	case "-h", "-?", "--help":
		fmt.Fprint(stdout, render(mainPage, color))
		return 0
	case "-v", "--version", "version":
		if len(args) > 1 && args[0] == "version" {
			return usage(stderr, "version takes no arguments")
		}
		fmt.Fprintf(stdout, "gard v%s\n", programVersion)
		return 0
	case "help":
		if len(args) == 1 {
			fmt.Fprint(stdout, render(mainPage, color))
			return 0
		}
		page, ok := pages[args[1]]
		if !ok || len(args) > 2 {
			return usage(stderr, fmt.Sprintf("no help for %q; run gard help", strings.Join(args[1:], " ")))
		}
		fmt.Fprint(stdout, render(page, color))
		return 0
	case "hook":
		return hook(args[1:], stdin, stdout, stderr, getenv, color)
	case "rules":
		return rules(args[1:], stdout, stderr, getenv, color)
	case "check":
		return check(args[1:], stdout, stderr, getenv, color)
	case "policy":
		return showPolicy(args[1:], stdout, stderr, getenv, color)
	}
	return usage(stderr, fmt.Sprintf("unknown command %q; run gard help", args[0]))
}

func usage(stderr io.Writer, message string) int {
	fmt.Fprintf(stderr, "gard: %s\n", message)
	return 2
}

func home(getenv func(string) string) string {
	if dir, err := os.UserHomeDir(); err == nil {
		return dir
	}
	return getenv("HOME")
}

func hook(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, color bool) int {
	if len(args) == 1 && isHelp(args[0]) {
		fmt.Fprint(stdout, render(pages["hook"], color))
		return 0
	}
	if len(args) != 1 || (args[0] != "claude" && args[0] != "codex") {
		return usage(stderr, "hook needs one agent name: gard hook claude, or gard hook codex")
	}
	input, err := io.ReadAll(io.LimitReader(stdin, maxInput))
	if err != nil {
		input = nil
	}
	env := claude.Env{Getenv: getenv, Home: home(getenv), Log: true}
	var out []byte
	if args[0] == "codex" {
		out = codex.Handle(input, env)
	} else {
		out = claude.Handle(input, env)
	}
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintf(stderr, "gard: write the hook answer: %v; the agent treats a failed hook by its own settings\n", err)
		return 1
	}
	return 0
}

// rules prints the Codex rules file for the default and user policies; a repository policy has no user-level rule.
func rules(args []string, stdout, stderr io.Writer, getenv func(string) string, color bool) int {
	if len(args) == 1 && isHelp(args[0]) {
		fmt.Fprint(stdout, render(pages["rules"], color))
		return 0
	}
	if len(args) != 1 || args[0] != "codex" {
		return usage(stderr, "rules needs one agent name: gard rules codex")
	}
	p, err := policy.Load(getenv, home(getenv), "")
	if err != nil {
		fmt.Fprintf(stderr, "gard: rules: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, gate.RenderRules(gate.Rules(p), programVersion))
	return 0
}

// options reads -d|--dir DIR and, when allowed, -b|--background, up to `--` or the first other word.
func options(args []string, background bool) (dir string, bg bool, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--":
			return dir, bg, args[i+1:], nil
		case arg == "-d" || arg == "--dir":
			if i+1 >= len(args) {
				return "", false, nil, fmt.Errorf("%s needs a folder", arg)
			}
			dir = args[i+1]
			i++
		case strings.HasPrefix(arg, "--dir="):
			dir = strings.TrimPrefix(arg, "--dir=")
		case background && (arg == "-b" || arg == "--background"):
			bg = true
		case strings.HasPrefix(arg, "-"):
			return "", false, nil, fmt.Errorf("unknown option %s", arg)
		default:
			return dir, bg, args[i:], nil
		}
	}
	return dir, bg, nil, nil
}

func folder(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	if strings.HasPrefix(dir, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			dir = h + dir[1:]
		}
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", dir)
	}
	return absolute(dir)
}

func check(args []string, stdout, stderr io.Writer, getenv func(string) string, color bool) int {
	if len(args) == 1 && isHelp(args[0]) {
		fmt.Fprint(stdout, render(pages["check"], color))
		return 0
	}
	dir, background, rest, err := options(args, true)
	if err != nil {
		return usage(stderr, err.Error()+"; run gard help check")
	}
	if len(rest) == 0 {
		return usage(stderr, "check needs a command; run gard help check")
	}
	cwd, err := folder(dir)
	if err != nil {
		fmt.Fprintf(stderr, "gard: check: read the folder: %v; pass an existing folder with -d\n", err)
		return 1
	}
	p, err := policy.Load(getenv, home(getenv), cwd)
	if err != nil {
		fmt.Fprintf(stderr, "gard: check: %v\n", err)
		return 1
	}
	command := strings.Join(rest, " ")
	result := gate.Decide(p, gate.Request{Tool: "Bash", Command: command, Background: background,
		Fields: []string{"command"}, Cwd: cwd, Home: home(getenv)})
	fmt.Fprintf(stdout, "decision: %s\n", result.Decision)
	fmt.Fprintf(stdout, "gates: %s\n", strings.Join(result.Gates, ", "))
	if result.Reason != "" {
		fmt.Fprintf(stdout, "reason:\n%s\n", indent(claude.Layout(claude.Tag+result.Reason)))
	}
	return 0
}

func indent(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "  " + line
		}
	}
	return strings.Join(lines, "\n")
}

// view is the printed form of a merged policy.
type view struct {
	Sources    []string            `json:"sources"`
	Freeze     string              `json:"freeze"`
	Families   []string            `json:"confirmed_families"`
	Forms      [][]string          `json:"confirmed_forms"`
	Standing   []string            `json:"standing_tools"`
	Control    []string            `json:"control_patterns"`
	Gates      []map[string]any    `json:"gates"`
	Variables  []map[string]any    `json:"variables"`
	Exemptions []map[string]any    `json:"exemptions"`
	LogCommand string              `json:"log_command"`
	GitWrites  []string            `json:"git_writes"`
	GHWrites   map[string][]string `json:"gh_writes"`
}

func showPolicy(args []string, stdout, stderr io.Writer, getenv func(string) string, color bool) int {
	if len(args) == 1 && isHelp(args[0]) {
		fmt.Fprint(stdout, render(pages["policy"], color))
		return 0
	}
	dir, _, rest, err := options(args, false)
	if err != nil {
		return usage(stderr, err.Error()+"; run gard help policy")
	}
	if len(rest) > 0 {
		return usage(stderr, "policy takes no arguments; run gard help policy")
	}
	cwd, err := folder(dir)
	if err != nil {
		fmt.Fprintf(stderr, "gard: policy: read the folder: %v; pass an existing folder with -d\n", err)
		return 1
	}
	p, err := policy.Load(getenv, home(getenv), cwd)
	if err != nil {
		fmt.Fprintf(stderr, "gard: policy: %v\n", err)
		return 1
	}
	v := view{Sources: p.Sources, Freeze: p.FreezePath, Forms: p.Forms, LogCommand: p.LogCommand,
		GHWrites: map[string][]string{}, Gates: []map[string]any{}, Variables: []map[string]any{},
		Exemptions: []map[string]any{}}
	v.Families = keys(p.Families)
	v.GitWrites = keys(p.GitWrites)
	for group, actions := range p.GHWrites {
		v.GHWrites[group] = keys(actions)
	}
	for name := range p.Standing {
		v.Standing = append(v.Standing, name)
	}
	sort.Strings(v.Standing)
	for _, re := range p.Control {
		v.Control = append(v.Control, strings.TrimPrefix(re.String(), "(?i)"))
	}
	for _, g := range p.Gates {
		gate := map[string]any{"words": g.Words, "reason": g.Reason, "source": g.Source}
		if g.PassLast != nil {
			gate["pass_last"] = map[string]any{"temp_file": map[string]any{"roots": g.PassLast.Roots,
				"may_be_missing": g.PassLast.MayBeMissing}}
		}
		v.Gates = append(v.Gates, gate)
	}
	for _, variable := range p.Variables {
		v.Variables = append(v.Variables, map[string]any{"prefix": variable.Prefix, "source": variable.Source})
	}
	for _, e := range p.Exemptions {
		v.Exemptions = append(v.Exemptions, map[string]any{"name": e.Name, "script": e.Script, "forms": len(e.Forms)})
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "gard: policy: encode the policy: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s\n", out)
	return 0
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func isHelp(arg string) bool {
	return arg == "-h" || arg == "-?" || arg == "--help"
}
