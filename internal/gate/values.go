package gate

import (
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/shell"
)

// maxValues is the most values gard tracks for one variable before it treats the variable as unresolved.
const maxValues = 8

// maxResults is the most words one word may expand to, by braces, values, or a glob, before gard asks.
const maxResults = 256

// vals is what one variable can hold at one point of a command line.
type vals struct {
	// list holds the values the command line gave it, sorted.
	list []string
	// open tells that the command line set it in a way gard cannot resolve.
	open bool
	// inherit tells that the command line may not have set it, so it may hold a value from outside.
	inherit bool
}

// env is what gard knows of the variables a command line sets, at one point of it.
type env struct {
	vars map[string]vals
	// wild tells that a source, dot, or eval ran, so any variable may hold anything.
	wild bool
}

func (v env) set(name string, value vals) env {
	vars := make(map[string]vals, len(v.vars)+1)
	maps.Copy(vars, v.vars)
	if len(value.list) > maxValues {
		value = vals{open: true}
	}
	vars[name] = value
	return env{vars: vars, wild: v.wild}
}

func (v env) key() string {
	names := make([]string, 0, len(v.vars))
	for name := range v.vars {
		names = append(names, name)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, name := range names {
		x := v.vars[name]
		b.WriteString(name + "\x00" + strings.Join(x.list, "\x01"))
		if x.open {
			b.WriteString("\x02")
		}
		if x.inherit {
			b.WriteString("\x03")
		}
		b.WriteString("\x04")
	}
	if v.wild {
		b.WriteString("\x05")
	}
	return b.String()
}

// mergeEnv answers what each variable can hold after either of two paths.
func mergeEnv(a, b env) env {
	out := env{vars: map[string]vals{}, wild: a.wild || b.wild}
	for _, side := range []env{a, b} {
		for name := range side.vars {
			x, inA := a.vars[name]
			y, inB := b.vars[name]
			if !inA {
				x = vals{inherit: true}
			}
			if !inB {
				y = vals{inherit: true}
			}
			list := append(slices.Clone(x.list), y.list...)
			slices.Sort(list)
			merged := vals{list: slices.Compact(list), open: x.open || y.open, inherit: x.inherit || y.inherit}
			if merged.open || len(merged.list) > maxValues {
				merged = vals{open: true}
			}
			out.vars[name] = merged
		}
	}
	return out
}

// spot is what gard knows of one word of a command line: the variables at its point, and whether it is a value
// rather than a path, as an assignment's value or a for list's word is.
type spot struct {
	env   env
	value bool
}

// valueFlow follows a command line's statements in order and records what each word can expand to.
type valueFlow struct {
	e      *engine
	spots  map[*syntax.Word]spot
	budget int
}

// values answers, for each argument and redirection word of a command line, the variables the line set before it.
// A word the map does not hold, such as a command name or a heredoc's word, is checked as written only.
func (e *engine) values(file *syntax.File) map[*syntax.Word]spot {
	f := &valueFlow{e: e, spots: map[*syntax.Word]spot{}, budget: flowBudget}
	f.stmts(file.Stmts, env{})
	return f.spots
}

func (f *valueFlow) mark(word *syntax.Word, at env, value bool) {
	if word == nil {
		return
	}
	if old, ok := f.spots[word]; ok {
		at = mergeEnv(old.env, at)
	}
	f.spots[word] = spot{env: at, value: value}
}

// record gives each word under node the variables at its point, and follows each command substitution from there.
func (f *valueFlow) record(node syntax.Node, at env, value bool) {
	if node == nil || node == (*syntax.Word)(nil) {
		return
	}
	syntax.Walk(node, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Word:
			f.mark(n, at, value)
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

// substs follows each command substitution under node without recording its words.
func (f *valueFlow) substs(node syntax.Node, at env) {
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

func (f *valueFlow) stmts(list []*syntax.Stmt, in env) env {
	for _, stmt := range list {
		in = f.stmt(stmt, in)
	}
	return in
}

func (f *valueFlow) stmt(stmt *syntax.Stmt, in env) env {
	if f.budget--; f.budget < 0 {
		return env{vars: in.vars, wild: true}
	}
	for _, redir := range stmt.Redirs {
		switch {
		case redir.Word == nil:
		case redir.Op == syntax.Hdoc || redir.Op == syntax.DashHdoc || redir.Op == syntax.WordHdoc:
			f.substs(redir.Word, in)
		default:
			f.record(redir.Word, in, false)
		}
		if redir.Hdoc != nil {
			f.substs(redir.Hdoc, in)
		}
	}
	if stmt.Cmd == nil {
		return in
	}
	out := f.command(stmt.Cmd, in)
	if stmt.Background || stmt.Coprocess {
		return in
	}
	return out
}

func (f *valueFlow) command(cmd syntax.Command, in env) env {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		if len(c.Args) == 0 {
			for _, assign := range c.Assigns {
				in = f.assign(in, assign)
			}
			return in
		}
		for _, assign := range c.Assigns {
			f.record(assign.Value, in, true)
		}
		f.args(c.Args, in)
		return f.effects(c, in)
	case *syntax.BinaryCmd:
		if c.Op == syntax.AndStmt || c.Op == syntax.OrStmt {
			x := f.stmt(c.X, in)
			return mergeEnv(x, f.stmt(c.Y, x))
		}
		f.stmt(c.X, in)
		f.stmt(c.Y, in)
		return in
	case *syntax.Subshell:
		f.stmts(c.Stmts, in)
		return in
	case *syntax.Block:
		return f.stmts(c.Stmts, in)
	case *syntax.IfClause:
		return f.branch(c, in)
	case *syntax.WhileClause:
		return f.loop(in, func(at env) env {
			cond := f.stmts(c.Cond, at)
			return mergeEnv(cond, f.stmts(c.Do, cond))
		})
	case *syntax.ForClause:
		if iter, ok := c.Loop.(*syntax.WordIter); ok {
			value := vals{open: !iter.InPos.IsValid()}
			for _, item := range iter.Items {
				f.record(item, in, true)
				texts, ok := f.e.listed(item, in)
				value.open = value.open || !ok
				value.list = append(value.list, texts...)
			}
			if value.open {
				value.list = nil
			}
			slices.Sort(value.list)
			value.list = slices.Compact(value.list)
			name := iter.Name.Value
			return mergeEnv(in, f.loop(in, func(at env) env { return f.stmts(c.Do, at.set(name, value)) }))
		}
		f.record(c.Loop, in, true)
		in = numbers(in, c.Loop)
		return mergeEnv(in, f.loop(in, func(at env) env { return f.stmts(c.Do, at) }))
	case *syntax.CaseClause:
		f.record(c.Word, in, true)
		out := in
		for _, item := range c.Items {
			for _, pattern := range item.Patterns {
				f.record(pattern, in, true)
			}
			out = mergeEnv(out, f.stmts(item.Stmts, in))
		}
		return out
	case *syntax.FuncDecl:
		if c.Body != nil {
			f.stmt(c.Body, in)
			return f.declared(c.Body, in)
		}
		return in
	case *syntax.DeclClause:
		// export and readonly only assign; declare, local, typeset, and nameref take options, such as -n, that change
		// what a name holds, so their names stay unresolved.
		plainAssign := c.Variant.Value == "export" || c.Variant.Value == "readonly"
		for _, assign := range c.Args {
			if assign.Naked || assign.Name == nil {
				f.record(assign.Value, in, true)
				continue
			}
			if !plainAssign {
				f.record(assign.Value, in, true)
				in = in.set(assign.Name.Value, vals{open: true})
				continue
			}
			in = f.assign(in, assign)
		}
		return in
	case *syntax.ArithmCmd, *syntax.LetClause:
		f.record(cmd, in, true)
		return numbers(in, cmd)
	case *syntax.TimeClause:
		if c.Stmt != nil {
			return f.stmt(c.Stmt, in)
		}
		return in
	case *syntax.CoprocClause:
		if c.Stmt != nil {
			f.stmt(c.Stmt, in)
		}
		return in
	}
	f.record(cmd, in, false)
	return in
}

// args records each argument of a call, except the command name and the plain wrappers before it.
func (f *valueFlow) args(args []*syntax.Word, at env) {
	skip := 1
	if start, how := f.e.unwrap(args, nil); how == runs {
		skip = start + 1
	}
	for i, arg := range args {
		if i < skip {
			f.substs(arg, at)
			continue
		}
		f.record(arg, at, false)
	}
}

func (f *valueFlow) branch(c *syntax.IfClause, in env) env {
	if len(c.Cond) == 0 {
		return f.stmts(c.Then, in)
	}
	cond := f.stmts(c.Cond, in)
	then := f.stmts(c.Then, cond)
	other := cond
	if c.Else != nil {
		other = f.branch(c.Else, cond)
	}
	return mergeEnv(then, other)
}

// loop runs a loop body again from every state a pass may leave, until no new value appears. A loop that keeps
// adding values ends with every variable it sets unresolved.
func (f *valueFlow) loop(in env, pass func(env) env) env {
	at := in
	for range maxValues + 2 {
		next := mergeEnv(at, pass(at))
		if next.key() == at.key() {
			return at
		}
		at = next
	}
	out := env{vars: map[string]vals{}, wild: at.wild}
	for name := range at.vars {
		out.vars[name] = vals{open: true}
	}
	return out
}

// assign answers the variables after one plain assignment, and records its value word.
func (f *valueFlow) assign(in env, assign *syntax.Assign) env {
	f.record(assign.Value, in, true)
	if assign.Name == nil {
		return in
	}
	name := assign.Name.Value
	switch {
	case assign.Append || assign.Array != nil || assign.Index != nil:
		return in.set(name, vals{open: true})
	case assign.Value == nil:
		return in.set(name, vals{list: []string{""}})
	}
	if list, ok := f.e.substValue(assign.Value); ok {
		return in.set(name, vals{list: list})
	}
	texts, ok := f.e.assigned(assign.Value, in)
	if !ok {
		return in.set(name, vals{open: true})
	}
	slices.Sort(texts)
	return in.set(name, vals{list: slices.Compact(texts)})
}

// effects answers the variables after a command that may set some by its own work: read, mapfile, readarray,
// getopts, printf -v, and unset set the names they take; source, dot, and eval may set any variable.
func (f *valueFlow) effects(call *syntax.CallExpr, in env) env {
	syntax.Walk(call, func(n syntax.Node) bool {
		if p, ok := n.(*syntax.ParamExp); ok && p.Exp != nil && p.Param != nil &&
			(p.Exp.Op == syntax.AssignUnset || p.Exp.Op == syntax.AssignUnsetOrNull) {
			in = in.set(p.Param.Value, vals{open: true})
		}
		return true
	})
	words, plain := shell.Words(call.Args)
	i := 0
	for i < len(words)-1 && plain[i] && (words[i] == "builtin" || words[i] == "command") {
		i++
	}
	if !plain[i] {
		return in
	}
	rest := words[i+1:]
	switch words[i] {
	case "source", ".", "eval":
		in.wild = true
	case "read", "mapfile", "readarray", "getopts":
		for _, word := range rest {
			if identifier(word) {
				in = in.set(word, vals{open: true})
			}
		}
	case "printf":
		for j, word := range rest {
			if word == "-v" && j+1 < len(rest) {
				in = in.set(rest[j+1], vals{open: true})
			}
		}
	case "unset":
		for _, word := range rest {
			if identifier(word) {
				in = in.set(word, vals{list: []string{""}})
			}
		}
	}
	return in
}

// declared answers the variables after a function declaration: a later call may run its body, so every name the body
// sets is unresolved, and a body that may set any variable makes every variable unknown.
func (f *valueFlow) declared(body *syntax.Stmt, in env) env {
	syntax.Walk(body, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Assign:
			if n.Name != nil {
				in = in.set(n.Name.Value, vals{open: true})
			}
		case *syntax.WordIter:
			in = in.set(n.Name.Value, vals{open: true})
		case *syntax.CallExpr:
			if len(n.Args) > 0 {
				after := f.effects(n, env{})
				for name := range after.vars {
					in = in.set(name, vals{open: true})
				}
				in.wild = in.wild || after.wild
			}
		}
		return true
	})
	return in
}

// numbers answers the variables after arithmetic: each name it assigns or steps holds a number.
func numbers(in env, node syntax.Node) env {
	target := func(x syntax.ArithmExpr) {
		if w, ok := x.(*syntax.Word); ok {
			if text, ok := shell.Plain(w, false); ok && identifier(text) {
				in = in.set(text, vals{list: []string{"0"}})
			}
		}
	}
	syntax.Walk(node, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.BinaryArithm:
			if n.Op >= syntax.Assgn && n.Op <= syntax.PowAssgn {
				target(n.X)
			}
		case *syntax.UnaryArithm:
			if n.Op == syntax.Inc || n.Op == syntax.Dec {
				target(n.X)
			}
		}
		return true
	})
	return in
}

func identifier(name string) bool {
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		return false
	}
	for _, r := range name {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// substValue answers the values of an assignment that is one $(pwd): the folders the command can run in.
func (e *engine) substValue(word *syntax.Word) ([]string, bool) {
	if len(word.Parts) != 1 {
		return nil, false
	}
	subst, ok := word.Parts[0].(*syntax.CmdSubst)
	if !ok || len(subst.Stmts) != 1 || subst.Stmts[0].Cmd == nil || subst.Stmts[0].Background {
		return nil, false
	}
	call, ok := subst.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 || len(call.Args) == 0 {
		return nil, false
	}
	words, plain := shell.Words(call.Args)
	if slices.Contains(plain, false) {
		return nil, false
	}
	if words[0] != "pwd" {
		return nil, false
	}
	for _, word := range words[1:] {
		if word != "-L" && word != "-P" {
			return nil, false
		}
	}
	dirs := e.places[word]
	return dirs, len(dirs) > 0
}

// assigned answers the texts a value word can hold, a NUL standing for each piece from outside the line, or false
// when it uses a value the line left unresolved. A value takes no braces and no glob.
func (e *engine) assigned(word *syntax.Word, in env) ([]string, bool) {
	cands, open, over := e.expandParts(word.Parts, in, false, false)
	if open || over {
		return nil, false
	}
	var texts []string
	for _, c := range cands {
		texts = append(texts, c.text)
	}
	return texts, len(texts) <= maxValues
}

// listed answers the texts a for list's word can hold: a glob holds each path it matches, or itself when it matches
// none, and a glob with a piece from outside the line stands for any text.
func (e *engine) listed(word *syntax.Word, in env) ([]string, bool) {
	cands, open, over := e.expandParts(word.Parts, in, false, false)
	if open || over {
		return nil, false
	}
	var texts []string
	for _, c := range cands {
		switch {
		case c.glob && c.unknown:
			texts = append(texts, "\x00")
		case c.glob:
			matches, ok := e.listGlob(word, c.pattern)
			if !ok {
				return nil, false
			}
			texts = append(texts, matches...)
			if len(matches) == 0 {
				texts = append(texts, c.text)
			}
		default:
			texts = append(texts, c.text)
		}
	}
	return texts, len(texts) <= maxValues
}

// listGlob answers the words a for list's glob expands to in each folder the list can be read in, relative when the
// pattern is, or false past maxResults matches. With no folder known, it answers nothing and the glob stays as written.
func (e *engine) listGlob(word *syntax.Word, pattern string) ([]string, bool) {
	var dirs []string
	if !strings.HasPrefix(pattern, "/") {
		if dirs = e.places[word]; len(dirs) == 0 {
			return nil, true
		}
	}
	matches, over := globPaths(pattern, dirs)
	if over {
		return nil, false
	}
	var words []string
	for _, match := range matches {
		for _, dir := range dirs {
			if rel, ok := strings.CutPrefix(match, strings.TrimSuffix(dir, "/")+"/"); ok {
				match = rel
				break
			}
		}
		words = append(words, match)
	}
	slices.Sort(words)
	return slices.Compact(words), true
}

// cand is one text a word can expand to: its text as written, with each piece gard cannot know as a NUL; its glob
// pattern, where a pattern character from quoted text is escaped; and whether a glob character is active.
type cand struct {
	text    string
	pattern string
	glob    bool
	unknown bool
}

// expandWord answers the texts a word can expand to, through braces, the values the line set, and a leading ~ or
// $HOME. open tells that the word uses a variable the line set and left unresolved; over tells that it expands to
// more than maxResults texts.
func (e *engine) expandWord(word *syntax.Word, in env) (cands []cand, open, over bool) {
	words := []*syntax.Word{word}
	split := &syntax.Word{Parts: slices.Clone(word.Parts)}
	if syntax.SplitBraces(split) {
		words = nil
		for w, err := range expand.BracesSeq(nil, split) {
			if err != nil || len(words) == maxResults {
				return nil, false, true
			}
			words = append(words, w)
		}
	}
	for _, w := range words {
		got, wOpen, wOver := e.expandParts(w.Parts, in, false, true)
		open, over = open || wOpen, over || wOver
		cands = append(cands, got...)
		if len(cands) > maxResults {
			over = true
		}
		if open || over {
			return nil, open, over
		}
	}
	return cands, false, false
}

// expandParts answers the texts of a word's parts. quoted tells that the parts sit in double quotes; atStart tells
// that the first part starts the word, where ~ and $HOME name the home folder.
func (e *engine) expandParts(parts []syntax.WordPart, in env, quoted, atStart bool) (cands []cand, open, over bool) {
	cands = []cand{{}}
	for i, part := range parts {
		var alts []cand
		first := atStart && i == 0
		switch p := part.(type) {
		case *syntax.Lit:
			text := strings.ReplaceAll(p.Value, `\`, "")
			alt := cand{text: text, pattern: escapeGlob(text)}
			if !quoted {
				alt.pattern = p.Value
				alt.glob = hasGlob(p.Value)
				if first && e.home != "" && (p.Value == "~" || strings.HasPrefix(p.Value, "~/")) {
					alt.pattern = escapeGlob(e.home) + p.Value[1:]
				}
			}
			alts = []cand{alt}
		case *syntax.SglQuoted:
			text := strings.ReplaceAll(p.Value, `\`, "")
			alts = []cand{{text: text, pattern: escapeGlob(text)}}
		case *syntax.DblQuoted:
			var inOpen, inOver bool
			alts, inOpen, inOver = e.expandParts(p.Parts, in, true, first)
			if inOpen || inOver {
				return nil, inOpen, inOver
			}
		case *syntax.ParamExp:
			var unresolved bool
			alts, unresolved = e.param(p, in, quoted, first)
			if unresolved {
				return nil, true, false
			}
		case *syntax.ArithmExp:
			alts = []cand{{text: "0", pattern: "0"}}
		default:
			alts = []cand{{text: "\x00", unknown: true}}
		}
		var next []cand
		for _, c := range cands {
			for _, a := range alts {
				next = append(next, cand{text: c.text + a.text, pattern: c.pattern + a.pattern,
					glob: c.glob || a.glob, unknown: c.unknown || a.unknown})
				if len(next) > maxResults {
					return nil, false, true
				}
			}
		}
		cands = next
	}
	return cands, false, false
}

// param answers the texts one parameter expansion can hold, or true when it uses a variable the line set and left
// unresolved. A variable the line did not set keeps today's check: a NUL that stands for any text.
func (e *engine) param(p *syntax.ParamExp, in env, quoted, first bool) ([]cand, bool) {
	if p.Param == nil {
		return []cand{{text: "\x00", unknown: true}}, false
	}
	name := p.Param.Value
	value, set := in.vars[name]
	if set && (value.open || !plainParam(p)) || !set && in.wild && identifier(name) {
		return nil, true
	}
	var alts []cand
	for _, text := range value.list {
		alt := cand{text: text, pattern: escapeGlob(text), unknown: strings.Contains(text, "\x00")}
		if !quoted {
			alt.pattern, alt.glob = text, hasGlob(text)
		}
		alts = append(alts, alt)
	}
	if !set || value.inherit {
		outside := cand{text: "\x00", unknown: true}
		if name == "HOME" && first && e.home != "" && plainParam(p) {
			outside = cand{text: "\x00", pattern: escapeGlob(e.home)}
		}
		alts = append(alts, outside)
	}
	return alts, false
}

// plainParam answers whether a parameter expansion is a plain $name or ${name}.
func plainParam(n *syntax.ParamExp) bool {
	return !n.Excl && !n.Length && !n.Width && !n.IsSet && n.Flags == nil && n.NestedParam == nil && n.Index == nil &&
		len(n.Subscripts) == 0 && len(n.Modifiers) == 0 && n.Slice == nil && n.Repl == nil && n.Names == 0 && n.Exp == nil
}

// hasGlob answers whether a literal holds an unescaped *, ?, or [.
func hasGlob(text string) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '*', '?', '[':
			return true
		}
	}
	return false
}

func escapeGlob(text string) string {
	var b strings.Builder
	for _, r := range text {
		if strings.ContainsRune(`*?[\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// globPaths answers the existing paths a glob pattern matches, from the root for an absolute pattern or from each
// folder for a relative one, one path segment at a time. A segment matches a name that starts with a dot only when
// the segment starts with one, as in the shell. over tells that it matches more than maxResults paths.
func globPaths(pattern string, dirs []string) (matches []string, over bool) {
	starts, rest := dirs, pattern
	if strings.HasPrefix(pattern, "/") {
		starts, rest = []string{"/"}, strings.TrimLeft(pattern, "/")
	}
	paths := slices.Clone(starts)
	for seg := range strings.SplitSeq(rest, "/") {
		if seg == "" {
			continue
		}
		var next []string
		if !hasGlob(seg) {
			name := strings.ReplaceAll(seg, `\`, "")
			for _, p := range paths {
				next = append(next, path.Join(p, name))
			}
		} else {
			seg = strings.ReplaceAll(seg, "[!", "[^")
			for _, p := range paths {
				entries, err := os.ReadDir(p)
				if err != nil {
					continue
				}
				for _, entry := range entries {
					name := entry.Name()
					if strings.HasPrefix(name, ".") && !strings.HasPrefix(seg, ".") {
						continue
					}
					if ok, err := path.Match(seg, name); err == nil && ok {
						next = append(next, path.Join(p, name))
						if len(next) > maxResults {
							return nil, true
						}
					}
				}
			}
		}
		paths = next
	}
	// A pattern that ends in a slash matches folders only, as in the shell.
	folders := strings.HasSuffix(pattern, "/")
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && (!folders || info.IsDir()) {
			matches = append(matches, p)
		} else if _, err := os.Lstat(p); err == nil && !folders {
			matches = append(matches, p)
		}
	}
	return matches, false
}

// expanded checks a word whose text depends on the values the line set, braces, or a glob, beyond the check of its
// text as written: each text it can expand to, and each existing path a glob in it matches.
func (e *engine) expanded(word *syntax.Word) {
	at, ok := e.spots[word]
	if !ok || !e.dynamic(word, at.env) {
		return
	}
	brief := shell.Brief(shell.Loose(word))
	var cands []cand
	var open, over bool
	if at.value {
		cands, open, over = e.expandParts(word.Parts, at.env, false, false)
		if open {
			return
		}
	} else {
		cands, open, over = e.expandWord(word, at.env)
	}
	switch {
	case over:
		e.add("control", "a word expands to more than 256 texts, so gard cannot check them: "+brief)
		return
	case open:
		e.add("control", "a word holds a value this command line sets and gard cannot resolve: "+brief)
		return
	}
	for _, c := range cands {
		hit, over := e.candControl(word, c, at.value)
		if over {
			e.add("control", "a glob matches more than 256 paths, so gard cannot check them: "+brief)
			return
		}
		if hit != "" {
			e.add("control", fmt.Sprintf("a control path, %s, is named outside a command that only reads it", shell.Brief(hit)))
			return
		}
	}
}

// candControl answers the first control path one text of a word names, as written, joined to each folder the word is
// read in, or matched by its glob, or nothing; over tells that its glob matches more than maxResults paths.
func (e *engine) candControl(word *syntax.Word, c cand, value bool) (hit string, over bool) {
	if e.controlPath(c.text) {
		return c.text, false
	}
	if relative(c.text) && !strings.HasPrefix(c.text, "\x00") {
		for _, dir := range e.places[word] {
			if joined := path.Join(dir, c.text); e.controlPath(joined) {
				return joined, false
			}
		}
	}
	if value || !c.glob || c.unknown {
		return "", false
	}
	var dirs []string
	if !strings.HasPrefix(c.pattern, "/") {
		if dirs = e.places[word]; len(dirs) == 0 {
			return "", false
		}
	}
	matches, over := globPaths(c.pattern, dirs)
	if over {
		return "", true
	}
	for _, match := range matches {
		if e.controlPath(match) {
			return match, false
		}
	}
	return "", false
}

// dynamic answers whether a word's text can differ from the text as written: it uses a variable the line set, or any
// variable after a source, dot, or eval, or holds a brace expansion or an active glob character.
func (e *engine) dynamic(word *syntax.Word, at env) bool {
	found := false
	syntax.Walk(word, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.ParamExp:
			if n.Param != nil {
				if _, set := at.vars[n.Param.Value]; set || at.wild && identifier(n.Param.Value) {
					found = true
				}
			}
		case *syntax.CmdSubst, *syntax.ProcSubst:
			return false
		}
		return !found
	})
	if found {
		return true
	}
	for _, part := range word.Parts {
		if lit, ok := part.(*syntax.Lit); ok && (hasGlob(lit.Value) || strings.ContainsAny(lit.Value, "{")) {
			return true
		}
	}
	return false
}
