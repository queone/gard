package gate

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/shell"
)

// maxFolders is the most possible folders gard tracks before it treats the folder as unknown.
const maxFolders = 8

// flowBudget bounds the statements one command line's folder pass visits, so nested loops stay cheap. A word the
// pass never reaches is checked as written only.
const flowBudget = 4096

// world is one folder the shell can be in, with the folders its pushd calls saved, newest last. An empty dir is a
// folder gard cannot read; lost tells that gard cannot say what a popd past the saved folders returns to.
type world struct {
	dir   string
	stack []string
	lost  bool
}

func (w world) key() string {
	key := w.dir + "\x00" + strings.Join(w.stack, "\x01")
	if w.lost {
		key += "\x02"
	}
	return key
}

// place is every world a command can run in, in key order.
type place []world

func (p place) key() string {
	keys := make([]string, len(p))
	for i, w := range p {
		keys[i] = w.key()
	}
	return strings.Join(keys, "\x03")
}

// dirs answers the folders of a place that gard can read.
func (p place) dirs() []string {
	var out []string
	for _, w := range p {
		if w.dir != "" {
			out = append(out, w.dir)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// merge answers the place that holds every world of a and b. Past maxFolders worlds, the folder is unknown.
func merge(a, b place) place {
	out := append(slices.Clone(a), b...)
	slices.SortFunc(out, func(x, y world) int { return strings.Compare(x.key(), y.key()) })
	out = slices.CompactFunc(out, func(x, y world) bool { return x.key() == y.key() })
	if len(out) > maxFolders {
		return unknownPlace()
	}
	return out
}

func unknownPlace() place {
	return place{{lost: true}}
}

// each answers the place of every world that move maps one world to.
func (p place) each(move func(world) (world, bool)) place {
	var out place
	for _, w := range p {
		if next, ok := move(w); ok {
			out = merge(out, place{next})
		}
	}
	return out
}

// folders answers, for each word of a command line, the folders it can be read in: the absolute working folder, as
// changed by cd, pushd, and popd. A cd may fail, so both folders stay possible after it, except on the right side of
// its &&. A word the map does not hold is checked as written only.
func (e *engine) folders(file *syntax.File, cwd string) map[*syntax.Word][]string {
	f := &flow{e: e, places: map[*syntax.Word][]string{}, budget: flowBudget}
	start := place{{}}
	if path.IsAbs(cwd) {
		start = place{{dir: path.Clean(cwd)}}
	}
	f.stmts(file.Stmts, start)
	return f.places
}

type flow struct {
	e      *engine
	places map[*syntax.Word][]string
	budget int
}

func (f *flow) add(word *syntax.Word, at place) {
	if word == nil || len(at.dirs()) == 0 {
		return
	}
	dirs := append(f.places[word], at.dirs()...)
	slices.Sort(dirs)
	f.places[word] = slices.Compact(dirs)
}

// record gives each word under node the place it is read in, and follows each command substitution from there.
func (f *flow) record(node syntax.Node, at place) {
	if node == nil || node == (*syntax.Word)(nil) {
		return
	}
	syntax.Walk(node, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Word:
			f.add(n, at)
		case *syntax.CmdSubst:
			f.stmts(n.Stmts, at)
			return false
		case *syntax.ProcSubst:
			f.stmts(n.Stmts, at)
			return false
		}
		return true
	})
}

// substs follows each command substitution under node without giving its words a place.
func (f *flow) substs(node syntax.Node, at place) {
	syntax.Walk(node, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CmdSubst:
			f.stmts(n.Stmts, at)
			return false
		case *syntax.ProcSubst:
			f.stmts(n.Stmts, at)
			return false
		}
		return true
	})
}

// stmts follows a list of statements; each starts where the one before may have left the shell.
func (f *flow) stmts(list []*syntax.Stmt, in place) (ok, out place) {
	ok, out = in, in
	for _, stmt := range list {
		ok, out = f.stmt(stmt, out)
	}
	return ok, out
}

// stmt follows one statement and answers where the shell is when it succeeded, and where it may be after it.
func (f *flow) stmt(stmt *syntax.Stmt, in place) (ok, out place) {
	if f.budget--; f.budget < 0 {
		return unknownPlace(), unknownPlace()
	}
	for _, redir := range stmt.Redirs {
		switch {
		case redir.Word == nil:
		case redir.Op == syntax.Hdoc || redir.Op == syntax.DashHdoc || redir.Op == syntax.WordHdoc:
			// A heredoc's word ends its text and a here-string's word is its text, so neither names a path.
			f.substs(redir.Word, in)
		default:
			f.record(redir.Word, in)
		}
		if redir.Hdoc != nil {
			f.substs(redir.Hdoc, in)
		}
	}
	if stmt.Cmd == nil {
		return in, in
	}
	ok, out = f.command(stmt.Cmd, in)
	if stmt.Background || stmt.Coprocess {
		return in, in
	}
	if stmt.Negated {
		return out, out
	}
	return ok, out
}

func (f *flow) command(cmd syntax.Command, in place) (ok, out place) {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		for _, assign := range c.Assigns {
			f.record(assign, in)
		}
		f.args(c.Args, in)
		if ok, out, moves := f.navigate(c, in); moves {
			return ok, out
		}
		return in, in
	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.AndStmt:
			xOK, xOut := f.stmt(c.X, in)
			yOK, yOut := f.stmt(c.Y, xOK)
			return yOK, merge(xOut, yOut)
		case syntax.OrStmt:
			xOK, xOut := f.stmt(c.X, in)
			yOK, yOut := f.stmt(c.Y, xOut)
			return merge(xOK, yOK), merge(xOut, yOut)
		}
		f.stmt(c.X, in)
		f.stmt(c.Y, in)
		return in, in
	case *syntax.Subshell:
		f.stmts(c.Stmts, in)
		return in, in
	case *syntax.Block:
		return f.stmts(c.Stmts, in)
	case *syntax.IfClause:
		out := f.branch(c, in)
		return out, out
	case *syntax.WhileClause:
		out := f.loop(in, func(at place) place {
			_, cond := f.stmts(c.Cond, at)
			_, body := f.stmts(c.Do, cond)
			return merge(cond, body)
		})
		return out, out
	case *syntax.ForClause:
		f.record(c.Loop, in)
		out := f.loop(in, func(at place) place {
			_, body := f.stmts(c.Do, at)
			return body
		})
		return out, out
	case *syntax.CaseClause:
		f.record(c.Word, in)
		out := in
		for _, item := range c.Items {
			for _, pattern := range item.Patterns {
				f.record(pattern, in)
			}
			_, after := f.stmts(item.Stmts, in)
			out = merge(out, after)
		}
		return out, out
	case *syntax.FuncDecl:
		if c.Body != nil {
			f.stmt(c.Body, in)
		}
		return in, in
	case *syntax.TimeClause:
		if c.Stmt != nil {
			return f.stmt(c.Stmt, in)
		}
		return in, in
	case *syntax.CoprocClause:
		if c.Stmt != nil {
			f.stmt(c.Stmt, in)
		}
		return in, in
	}
	f.record(cmd, in)
	return in, in
}

// args gives each argument of a call its place, except the command name and the plain wrappers before it, which
// the shell looks up on PATH rather than in the folder.
func (f *flow) args(args []*syntax.Word, at place) {
	skip := 1
	if start, how := f.e.unwrap(args, nil); how == runs {
		skip = start + 1
	}
	for i, arg := range args {
		if i < skip {
			f.substs(arg, at)
			continue
		}
		f.record(arg, at)
	}
}

// branch follows an if clause and its elif and else parts, and answers every place they may leave.
func (f *flow) branch(c *syntax.IfClause, in place) place {
	if len(c.Cond) == 0 {
		_, out := f.stmts(c.Then, in)
		return out
	}
	_, cond := f.stmts(c.Cond, in)
	_, then := f.stmts(c.Then, cond)
	other := cond
	if c.Else != nil {
		other = f.branch(c.Else, cond)
	}
	return merge(then, other)
}

// loop runs a loop body again from every place a pass may leave, until no new folder appears, so a word of a later
// pass is checked in each folder it can be read in.
func (f *flow) loop(in place, pass func(place) place) place {
	at := in
	for range maxFolders + 2 {
		next := merge(at, pass(at))
		if next.key() == at.key() {
			return at
		}
		at = next
	}
	return unknownPlace()
}

// navigation answers the name and arguments of a cd, pushd, or popd call, run directly or through builtin or
// command.
func navigation(call *syntax.CallExpr) (string, []*syntax.Word, bool) {
	args := call.Args
	if len(args) > 1 {
		if first, ok := shell.Plain(args[0], true); ok && (first == "builtin" || first == "command") {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return "", nil, false
	}
	name, ok := shell.Plain(args[0], true)
	if !ok || name != "cd" && name != "pushd" && name != "popd" {
		return "", nil, false
	}
	return name, args[1:], true
}

// navigates answers whether a command is a cd, pushd, or popd call with no assignment before it.
func navigates(cmd syntax.Command) bool {
	call, ok := cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 {
		return false
	}
	_, _, found := navigation(call)
	return found
}

// navigate answers where a cd, pushd, or popd call leaves the shell when it succeeds, and where it may leave it.
// A cd or pushd may fail, so the folder before it stays possible; a popd with a folder to return to does not fail.
func (f *flow) navigate(call *syntax.CallExpr, in place) (ok, out place, moves bool) {
	name, args, found := navigation(call)
	if !found {
		return nil, nil, false
	}
	words, plain := shell.Words(args)
	lose := func(w world) (world, bool) { return world{stack: w.stack, lost: w.lost}, true }
	if slices.Contains(plain, false) {
		ok = in.each(lose)
		return ok, merge(in, ok), true
	}
	switch name {
	case "cd":
		target, readable := cdTarget(words)
		if !readable {
			ok = in.each(lose)
		} else {
			ok = in.each(func(w world) (world, bool) {
				return world{dir: moveTo(w.dir, target), stack: w.stack, lost: w.lost}, true
			})
		}
		return ok, merge(in, ok), true
	case "pushd":
		if len(words) != 1 || strings.HasPrefix(words[0], "-") || strings.HasPrefix(words[0], "+") {
			ok = unknownPlace()
		} else {
			ok = in.each(func(w world) (world, bool) {
				return world{dir: moveTo(w.dir, words[0]), stack: append(slices.Clone(w.stack), w.dir), lost: w.lost}, true
			})
		}
		return ok, merge(in, ok), true
	}
	if len(words) != 0 {
		ok = unknownPlace()
		return ok, merge(in, ok), true
	}
	pop := func(w world) (world, bool) {
		if n := len(w.stack); n > 0 {
			return world{dir: w.stack[n-1], stack: w.stack[:n-1], lost: w.lost}, true
		}
		if w.lost {
			return world{lost: true}, true
		}
		return w, false
	}
	ok = in.each(pop)
	out = in.each(func(w world) (world, bool) {
		if next, popped := pop(w); popped {
			return next, true
		}
		return w, true
	})
	return ok, out, true
}

// cdTarget answers the folder a cd's words name, and false when gard cannot read it.
func cdTarget(words []string) (string, bool) {
	i := 0
	for i < len(words) && strings.HasPrefix(words[i], "-") && words[i] != "-" {
		if words[i] == "--" {
			i++
			break
		}
		if words[i] != "-L" && words[i] != "-P" {
			return "", false
		}
		i++
	}
	switch rest := words[i:]; len(rest) {
	case 0:
		return "~", true
	case 1:
		return rest[0], true
	}
	return "", false
}

// moveTo answers the folder a cd to target leaves from dir: a folder named from the home folder or the root as
// written, or a relative folder joined to dir. From a folder gard cannot read, the relative folder itself stands
// in. An empty answer is a folder gard cannot read.
func moveTo(dir, target string) string {
	switch {
	case target == "-" || strings.HasPrefix(target, "~") && target != "~" && !strings.HasPrefix(target, "~/"):
		return ""
	case target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, "/"):
		return path.Clean(target)
	case dir == "":
		return path.Clean(target)
	}
	return path.Join(dir, target)
}

// relative answers whether a word's text names a path relative to the folder it is read in.
func relative(text string) bool {
	return text != "" && !strings.HasPrefix(text, "-") && !strings.HasPrefix(text, "/") &&
		!strings.HasPrefix(text, "~") && !strings.HasPrefix(text, "$")
}

// joinedControl answers the first control path that a relative word names in one of its folders, or nothing.
func (e *engine) joinedControl(word *syntax.Word, text string) string {
	if !relative(text) {
		return ""
	}
	for _, dir := range e.places[word] {
		if joined := path.Join(dir, text); e.controlPath(joined) {
			return joined
		}
	}
	return ""
}
