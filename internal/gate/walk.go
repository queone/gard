package gate

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/shell"
)

// walk checks every node of a syntax tree. covered tells that the words here belong to a command that only reads,
// so a control path among them needs no prompt; every other word that holds a control path asks.
func (e *engine) walk(node syntax.Node, exempt, covered bool) {
	switch n := node.(type) {
	case *syntax.Stmt:
		e.statement(n, exempt)
		return
	case *syntax.Word:
		if !covered {
			text := shell.Loose(n)
			if !e.controlPath(text) {
				text = e.joinedControl(n, text)
			}
			if text != "" {
				e.add("control", fmt.Sprintf("a control path, %s, is named outside a command that only reads it", shell.Brief(text)))
			}
		}
	case *syntax.Assign:
		if n.Name != nil {
			e.variable(n.Name.Value)
		}
	}
	if !known(node) {
		e.add("syntax", fmt.Sprintf("a syntax form gard does not know (%s)", kind(node)))
	} else if call, ok := node.(*syntax.CallExpr); ok {
		e.call(call)
	}
	for _, child := range shell.Children(node) {
		e.walk(child, exempt, covered)
	}
}

// statement checks one statement: its redirections and its command. The words of a command that only reads are
// covered, and so are the folder a cd, pushd, or popd changes to and each file a redirection only reads; the target
// of a writing redirection never is.
func (e *engine) statement(stmt *syntax.Stmt, exempt bool) {
	covered := exempt && stmt.Cmd != nil && (e.reads(stmt.Cmd) || navigates(stmt.Cmd))
	for _, redir := range stmt.Redirs {
		op := redir.Op.String()
		e.walk(redir, exempt, op == "<" || (covered && readOps[op]))
	}
	if stmt.Cmd != nil {
		e.walk(stmt.Cmd, exempt, covered)
	}
}

func (e *engine) controlPath(text string) bool {
	for _, re := range e.p.Control {
		if re.MatchString(text) {
			return true
		}
	}
	return e.p.Folder.MatchString(text)
}

func (e *engine) sensitive(text string) bool {
	for _, re := range e.p.Sensitive {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

func (e *engine) variable(name string) {
	for _, v := range e.p.Variables {
		if strings.HasPrefix(name, v.Prefix) {
			e.add("variable", fmt.Sprintf("the variable %s is a gate of %s", name, v.Source))
		}
	}
}

// known answers whether gard knows a node's type. Any other type asks, since gard cannot tell what it does.
func known(node syntax.Node) bool {
	switch node.(type) {
	case *syntax.File, *syntax.Comment, *syntax.Stmt, *syntax.Assign, *syntax.Redirect, *syntax.CallExpr,
		*syntax.Subshell, *syntax.Block, *syntax.IfClause, *syntax.WhileClause, *syntax.ForClause, *syntax.WordIter,
		*syntax.CStyleLoop, *syntax.BinaryCmd, *syntax.FuncDecl, *syntax.Word, *syntax.Lit, *syntax.SglQuoted,
		*syntax.DblQuoted, *syntax.BraceExp, *syntax.CmdSubst, *syntax.ParamExp, *syntax.ArithmExp,
		*syntax.ArithmCmd, *syntax.BinaryArithm, *syntax.BinaryTest, *syntax.UnaryArithm, *syntax.UnaryTest,
		*syntax.ParenArithm, *syntax.ParenTest, *syntax.CaseClause, *syntax.CaseItem, *syntax.TestClause,
		*syntax.DeclClause, *syntax.ArrayExpr, *syntax.ArrayElem, *syntax.ExtGlob, *syntax.ProcSubst,
		*syntax.TimeClause, *syntax.CoprocClause, *syntax.LetClause:
		return true
	}
	return false
}

func kind(node syntax.Node) string {
	t := reflect.TypeOf(node)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Name()
}

// call checks one simple command by its name, past any plain wrapper. A name counts in any letter case, since a
// volume that ignores case runs `GIT` as `git`.
func (e *engine) call(call *syntax.CallExpr) {
	args := call.Args
	if len(args) == 0 {
		return
	}
	text := shell.Shown(args)
	start, how := e.unwrap(args, e.variable)
	if how == unclear {
		e.add("unreadable", "a wrapper's words are not plain text, so gard cannot tell what runs: "+text)
		return
	}
	if how == runsNothing || start >= len(args) {
		return
	}
	args = args[start:]
	name, ok := shell.Plain(args[0], true)
	if !ok {
		e.add("unreadable", "the command word is not plain text, so gard cannot tell what runs: "+text)
		return
	}
	b := base(name)
	words, plain := shell.Words(args)
	before := len(e.found)
	defer e.markNative(before, start == 0 && len(call.Assigns) == 0, call.Args)
	switch {
	case e.cloud(words, plain):
		e.add("cloud", "a cloud call other than a read, or a standing-tool call that names a sensitive path: "+text)
	case e.release(words, plain):
		e.add("release", "a release command publishes a version: "+text)
	case b == "git":
		e.git(args, text)
	case b == "gh":
		e.gh(args, text)
	}
	e.gates(words, plain, text)
}

// nativeGates names the gates whose command a generated Codex rule can prompt for.
var nativeGates = set("git", "gh", "release", "cloud", "gate")

// markNative marks each finding from index before on as native when its gate has Codex rules and the command, run
// directly with no wrapper or assignment, starts with a rule's words as spelled.
func (e *engine) markNative(before int, direct bool, args []*syntax.Word) {
	if !direct || len(e.rules) == 0 {
		return
	}
	words, plain := shell.Words(args)
	native := Native(e.rules, words, plain)
	for i := before; i < len(e.found); i++ {
		e.found[i].native = native && nativeGates[e.found[i].gate]
	}
}

// gates checks a command against the policy's added command-prefix gates.
func (e *engine) gates(words []string, plain []bool, text string) {
	for _, g := range e.p.Gates {
		if len(words) < len(g.Words) {
			continue
		}
		match := true
		for i, accepted := range g.Words {
			if !plain[i] {
				break
			}
			word := words[i]
			if i == 0 {
				word = base(word)
			}
			if !slices.Contains(accepted, word) {
				match = false
				break
			}
		}
		if match {
			reason := g.Reason
			if reason == "" {
				reason = "a gate of " + g.Source
			}
			e.add("gate", reason+": "+text)
		}
	}
}

// What a command line's wrappers run.
const (
	runs        = iota // the command at the index
	runsNothing        // nothing, such as `command -v` or a bare `env`
	unclear            // gard cannot tell
)

// unwrap answers the index of the command that plain wrappers run, and what they run. A wrapper word that is not
// plain text, or env's split-string option, leaves it unclear. assign, when not nil, gets the NAME of each env
// NAME=value word on the way.
func (e *engine) unwrap(args []*syntax.Word, assign func(string)) (int, int) {
	i := 0
	for i < len(args) {
		word, ok := shell.Plain(args[i], true)
		if !ok {
			return i, runs
		}
		b := base(word)
		values, wrapper := e.p.Wrappers[b]
		if !wrapper {
			return i, runs
		}
		i++
		for i < len(args) {
			option, ok := shell.Plain(args[i], false)
			if !ok {
				return 0, unclear
			}
			if b == "command" && (option == "-v" || option == "-V") {
				return 0, runsNothing
			}
			if b == "env" && splitString(option) {
				return 0, unclear
			}
			if values[option] {
				i += 2
			} else if strings.HasPrefix(option, "-") {
				i++
			} else if name, _, found := strings.Cut(option, "="); b == "env" && found {
				if assign != nil {
					assign(name)
				}
				i++
			} else {
				break
			}
		}
		if b == "timeout" {
			i++
		}
	}
	return 0, runsNothing
}

// splitString answers whether an env option splits a string into a command line: -S, a short-option cluster that
// reaches S, or a prefix of --split-string.
func splitString(option string) bool {
	if long, ok := strings.CutPrefix(option, "--"); ok {
		name, _, _ := strings.Cut(long, "=")
		return name != "" && strings.HasPrefix("split-string", name)
	}
	short, ok := strings.CutPrefix(option, "-")
	if !ok {
		return false
	}
	for _, c := range short {
		switch c {
		case 'S':
			return true
		case 'u', 'C':
			return false
		}
	}
	return false
}

// afterOptions answers the index of the first word that is not an option, past each option in values and its value,
// or false when a word on the way is not plain text.
func afterOptions(words []string, plain []bool, values map[string]bool) (int, bool) {
	i := 0
	for i < len(words) {
		if !plain[i] {
			return 0, false
		}
		if values[words[i]] {
			i += 2
		} else if strings.HasPrefix(words[i], "-") {
			i++
		} else {
			return i, true
		}
	}
	return len(words), true
}

// subcommand answers the words from a tool's subcommand on, or false when there is none or gard cannot tell it.
func (e *engine) subcommand(args []*syntax.Word, values map[string]bool, text, tool string) ([]string, []bool, bool) {
	words, plain := shell.Words(args)
	i, ok := afterOptions(words, plain, values)
	if ok && i < len(words) {
		if _, cmd := shell.Plain(args[i], true); !cmd {
			ok = false
		}
	}
	if !ok {
		e.add("unreadable", fmt.Sprintf("the words of this `%s` command are not plain text, so gard cannot tell its subcommand: %s", tool, text))
		return nil, nil, false
	}
	if i >= len(words) {
		return nil, nil, false
	}
	return words[i:], plain[i:], true
}

// git checks for known git writes after global options, without mistaking operands for actions.
func (e *engine) git(args []*syntax.Word, text string) {
	words, plain, ok := e.subcommand(args[1:], gitValue, text, "git")
	if !ok {
		return
	}
	sub := words[0]
	branchDelete := false
	if sub == "branch" {
		for i, word := range words[1:] {
			if !plain[i+1] {
				e.add("unreadable", "a word of this `git branch` command is not plain text, so gard cannot tell whether it deletes a branch: "+text)
				return
			}
			if word == "--delete" || (strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "--") && strings.ContainsAny(word[1:], "dD")) {
				branchDelete = true
			}
		}
	}
	action, actionPlain := "", false
	i, ok := afterOptions(words[1:], plain[1:], gitValue)
	if ok && i+1 < len(words) {
		action, actionPlain = words[i+1], plain[i+1]
	}
	if (sub == "stash" || sub == "remote") && (!ok || (i+1 < len(words) && !actionPlain)) {
		e.add("unreadable", fmt.Sprintf("the action of this `git %s` command is not plain text, so gard cannot tell whether it writes: %s", sub, text))
		return
	}
	remoteWrite := sub == "remote" && actionPlain && e.p.GitRemote[action]
	stashWrite := sub == "stash" && actionPlain && e.p.GitStash[action]
	if e.p.GitWrites[sub] || branchDelete || remoteWrite || stashWrite {
		e.add("git", fmt.Sprintf("`git %s` can change a repository: %s", sub, text))
	}
}

// gh checks a gh command: the group, then the action inside the group.
func (e *engine) gh(args []*syntax.Word, text string) {
	words, plain, ok := e.subcommand(args[1:], ghValue, text, "gh")
	if !ok {
		return
	}
	if words[0] == "api" {
		e.add("gh", "`gh api` can write to GitHub, and its arguments decide what it does: "+text)
		return
	}
	actions, gated := e.p.GHWrites[words[0]]
	if !gated {
		return
	}
	i, ok := afterOptions(words[1:], plain[1:], ghValue)
	if !ok {
		e.add("unreadable", "the words of this `gh` command are not plain text, so gard cannot tell its action: "+text)
	} else if i+1 < len(words) && actions[words[i+1]] {
		e.add("gh", fmt.Sprintf("`gh %s %s` writes to GitHub: %s", words[0], words[i+1], text))
	}
}

// release answers whether a call's words run a release: a path that ends in the release script, directly or as the
// script of a listed shell, with a version first argument. A word that is not plain text where the script or the
// version stands counts as a release, since gard cannot tell.
func (e *engine) release(words []string, plain []bool) bool {
	i := 0
	if len(words) > 0 && plain[0] && e.p.ReleaseThrough[base(words[0])] {
		i = 1
		for i < len(words) && plain[i] && strings.HasPrefix(words[i], "-") {
			i++
		}
	}
	if i >= len(words) || !plain[i] || base(words[i]) != strings.ToLower(e.p.ReleaseScript) {
		return false
	}
	return i+1 < len(words) && (!plain[i+1] || e.p.ReleaseVersion.MatchString(words[i+1]))
}

// cloud answers whether a cloud or standing-tool call reaches its gate. A word that is not plain asks.
func (e *engine) cloud(words []string, plain []bool) bool {
	if len(words) == 0 || !plain[0] {
		return false
	}
	b := base(words[0])
	standing, isStanding := e.p.Standing[b]
	if !e.p.CloudTools[b] && !isStanding {
		return false
	}
	if slices.Contains(plain, false) {
		return true
	}
	rest := words[1:]
	if isStanding {
		if len(rest) == 2 && standing.PathSubcommands[rest[0]] && strings.HasPrefix(rest[1], "/") {
			return false
		}
		return slices.ContainsFunc(rest, e.sensitive)
	}
	for _, word := range rest {
		key, _, _ := strings.Cut(word, "=")
		if e.p.PromptOptions[key] {
			return true
		}
		value := word
		if _, after, found := strings.Cut(word, "="); found {
			value = after
		}
		for _, prefix := range e.p.FileValues {
			if strings.HasPrefix(value, prefix) {
				return true
			}
		}
	}
	var names []string
	for _, word := range rest {
		if strings.HasPrefix(word, "-") {
			break
		}
		names = append(names, word)
	}
	secret := func(name string) bool {
		for _, part := range e.p.SecretWords {
			if strings.Contains(name, part) {
				return true
			}
		}
		return false
	}
	if b == "aws" {
		if len(names) < 2 {
			return true
		}
		service, operation := names[0], names[1]
		if e.p.SecretReads[[2]string{service, operation}] || secret(operation) {
			return true
		}
		if service == "s3" {
			return !e.p.AWSS3Reads[operation]
		}
		for _, prefix := range e.p.AWSReads {
			if strings.HasPrefix(operation, prefix) {
				return false
			}
		}
		return true
	}
	if b == "az" {
		if len(names) == 0 || !e.p.AZReads[names[len(names)-1]] || slices.ContainsFunc(names, secret) {
			return true
		}
		return false
	}
	return true
}

// reads answers whether a statement's command only reads the files it names. It does when it is a simple command
// that sets no variable, has a bare name in anyWords or safe, or is git with a gitReads subcommand, and holds no
// word that is or could become an option outside its safe list, or is sed printing line ranges under -n. A name with
// a path does not count, since gard cannot tell what that file is.
func (e *engine) reads(cmd syntax.Command) bool {
	call, ok := cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 || len(call.Args) == 0 {
		return false
	}
	name, ok := shell.Plain(call.Args[0], true)
	if !ok {
		return false
	}
	name = strings.ToLower(name)
	if anyWords[name] {
		return true
	}
	rest := call.Args[1:]
	if name == "sed" {
		if len(rest) < 2 {
			return false
		}
		first, ok1 := shell.Plain(rest[0], true)
		script, ok2 := shell.Plain(rest[1], true)
		if !ok1 || first != "-n" || !ok2 || !sedRead.MatchString(script) {
			return false
		}
		for _, arg := range rest[2:] {
			if !shell.Operand(arg) {
				return false
			}
		}
		return true
	}
	if name == "git" {
		i := 0
		for i < len(rest) {
			word, ok := shell.Plain(rest[i], true)
			if !ok || !gitBefore[word] {
				break
			}
			if word == "-C" {
				i += 2
			} else {
				i++
			}
		}
		if i >= len(rest) {
			return false
		}
		if word, ok := shell.Plain(rest[i], true); !ok || !gitReads[word] {
			return false
		}
		rest = rest[i+1:]
	} else if _, listed := safe[name]; !listed {
		return false
	}
	entry := safe[name]
	for _, arg := range rest {
		text, ok := shell.Plain(arg, true)
		if ok && (text == "-" || text == "--") {
			continue
		}
		switch {
		case !ok || !strings.HasPrefix(text, "-"):
			if !shell.Operand(arg) {
				return false
			}
		case strings.HasPrefix(text, "--"):
			key, _, _ := strings.Cut(text, "=")
			if !entry.longs[key] {
				return false
			}
		default:
			for _, ch := range text[1:] {
				if !(ch >= '0' && ch <= '9') && !strings.ContainsRune(entry.letters, ch) {
					return false
				}
			}
		}
	}
	return true
}

// quiet answers whether a command line changes nothing in the shell, so that each command name still runs the
// program it names and no reader gets a new setting. It does when it holds only quiet node types, plain $name
// expansions, and simple commands that set no variable and have a bare name in anyWords, safe, or neutral; a strict
// name must also pass reads. Every other form could write a variable, a function, an alias, or a shell option.
func (e *engine) quiet(node syntax.Node) bool {
	switch n := node.(type) {
	case *syntax.File, *syntax.Stmt, *syntax.Comment, *syntax.Redirect, *syntax.CaseItem, *syntax.Word,
		*syntax.Assign, *syntax.ArrayExpr, *syntax.ArrayElem, *syntax.BinaryCmd, *syntax.Block, *syntax.Subshell,
		*syntax.IfClause, *syntax.WhileClause, *syntax.CaseClause, *syntax.CmdSubst, *syntax.ProcSubst,
		*syntax.DblQuoted, *syntax.SglQuoted, *syntax.Lit:
	case *syntax.ParamExp:
		if n.Excl || n.Length || n.Width || n.IsSet || n.Flags != nil || n.NestedParam != nil || n.Index != nil ||
			len(n.Subscripts) > 0 || len(n.Modifiers) > 0 || n.Slice != nil || n.Repl != nil || n.Names != 0 ||
			n.Exp != nil {
			return false
		}
	case *syntax.CallExpr:
		if len(n.Assigns) > 0 || len(n.Args) == 0 {
			return false
		}
		name, ok := shell.Plain(n.Args[0], true)
		if !ok {
			return false
		}
		name = strings.ToLower(name)
		if strict[name] {
			if !e.reads(n) {
				return false
			}
		} else if _, listed := safe[name]; !anyWords[name] && !listed && !neutral[name] {
			return false
		}
	default:
		return false
	}
	for _, child := range shell.Children(node) {
		if !e.quiet(child) {
			return false
		}
	}
	return true
}
