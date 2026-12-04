package gate

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/policy"
	"github.com/queone/gard/internal/shell"
)

// canonical answers the words of a command line that is one simple command in canonical spelling: each word an
// unquoted literal of safe characters, or a single-quoted literal that needs its quotes, joined by single spaces,
// with no assignment, redirection, background mark, negation, comment, or chain. raw holds each word's source text.
func canonical(command string, file *syntax.File) (words, raw []string, args []*syntax.Word, ok bool) {
	if len(file.Stmts) != 1 || len(file.Last) > 0 {
		return nil, nil, nil, false
	}
	stmt := file.Stmts[0]
	if stmt.Background || stmt.Coprocess || stmt.Negated || len(stmt.Redirs) > 0 || len(stmt.Comments) > 0 {
		return nil, nil, nil, false
	}
	call, isCall := stmt.Cmd.(*syntax.CallExpr)
	if !isCall || len(call.Assigns) > 0 || len(call.Args) == 0 {
		return nil, nil, nil, false
	}
	for _, arg := range call.Args {
		raw = append(raw, shell.Source(command, arg))
		words = append(words, canonicalWord(arg))
	}
	if strings.Join(raw, " ") != command {
		return nil, nil, nil, false
	}
	return words, raw, call.Args, true
}

// canonicalWord answers a word's text when the word is in canonical spelling, or "\x00" when it is not.
func canonicalWord(word *syntax.Word) string {
	if len(word.Parts) != 1 {
		return "\x00"
	}
	switch part := word.Parts[0].(type) {
	case *syntax.Lit:
		if canonicalSafe.MatchString(part.Value) {
			return part.Value
		}
	case *syntax.SglQuoted:
		if !part.Dollar && !strings.Contains(part.Value, "'") && (part.Value == "" || !canonicalSafe.MatchString(part.Value)) {
			return part.Value
		}
	}
	return "\x00"
}

// standing answers whether a whole command line is one cloud read or one standing-tool call in canonical spelling
// that reaches no gate.
func (e *engine) standing(command string, file *syntax.File) bool {
	words, _, _, ok := canonical(command, file)
	if !ok || slices.Contains(words, "\x00") {
		return false
	}
	_, isStanding := e.p.Standing[words[0]]
	if !e.p.CloudTools[words[0]] && !isStanding {
		return false
	}
	plain := make([]bool, len(words))
	for i := range plain {
		plain[i] = true
	}
	return !e.cloud(words, plain)
}

// exemption answers the name of the exemption whose exact form a call matches. The working folder must be the root
// of a checkout whose origin URL matches, and neither the script nor its top folder may be a symlink. This
// identifies a checkout; it does not authenticate one, since an agent can edit .git/config.
func (e *engine) exemption(req Request, file *syntax.File) (string, bool) {
	if len(e.p.Exemptions) == 0 || req.Cwd == "" || !filepath.IsAbs(req.Cwd) {
		return "", false
	}
	words, raw, _, ok := canonical(req.Command, file)
	if !ok {
		return "", false
	}
	root, err := filepath.EvalSymlinks(req.Cwd)
	if err != nil {
		return "", false
	}
	origin, ok := originURL(root)
	if !ok {
		return "", false
	}
	for _, ex := range e.p.Exemptions {
		if !ex.Origin.MatchString(origin) || !scriptWord(words[0], ex.Script) || !ownScript(root, ex.Script) {
			continue
		}
		for _, form := range ex.Forms {
			if matchForm(form, words[1:], raw[1:], req.Background) && codexFields(form, req.Codex) {
				return ex.Name, true
			}
		}
	}
	return "", false
}

// scriptWord answers whether a command word names the script relative to the repository root, with or without ./.
func scriptWord(word, script string) bool {
	return word == script || word == "./"+script
}

// ownScript answers whether the script is a regular file of the checkout, and no folder on its path is a symlink.
func ownScript(root, script string) bool {
	info, err := os.Lstat(filepath.Join(root, script))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	for dir := filepath.Dir(script); dir != "." && dir != "/"; dir = filepath.Dir(dir) {
		info, err := os.Lstat(filepath.Join(root, dir))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

// originURL answers the URL of the origin remote in a checkout's .git/config.
func originURL(root string) (string, bool) {
	f, err := os.Open(filepath.Join(root, ".git", "config"))
	if err != nil {
		return "", false
	}
	defer f.Close()
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if section != `[remote "origin"]` {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if found && strings.TrimSpace(key) == "url" {
			return strings.TrimSpace(value), true
		}
	}
	if scanner.Err() != nil {
		return "", false
	}
	return "", false
}

// codexFields answers whether a form accepts the Codex-only fields a request carries: sandbox_permissions only with
// the form's exact value, and a justification only when the form allows one.
func codexFields(form policy.Form, fields map[string]string) bool {
	for field, value := range fields {
		switch {
		case form.Codex == nil:
			return false
		case field == "sandbox_permissions" && (form.Codex.SandboxPermissions == "" || value != form.Codex.SandboxPermissions):
			return false
		case field == "justification" && !form.Codex.Justification:
			return false
		}
	}
	return true
}

func matchForm(form policy.Form, words, raw []string, background bool) bool {
	switch form.Background {
	case "required":
		if !background {
			return false
		}
	case "forbidden":
		if background {
			return false
		}
	}
	if len(words) != len(form.Args) {
		return false
	}
	for i, slot := range form.Args {
		if slot.Source != nil {
			if raw[i] != *slot.Source {
				return false
			}
			continue
		}
		word := words[i]
		if word == "\x00" {
			return false
		}
		switch {
		case slot.Literal != nil:
			if word != *slot.Literal {
				return false
			}
		case slot.OneOf != nil:
			if !slices.Contains(slot.OneOf, word) {
				return false
			}
		case slot.Pattern != nil:
			if !slot.Pattern.MatchString(word) {
				return false
			}
		case slot.TempFile != nil:
			if !tempFile(word, slot.TempFile) {
				return false
			}
		}
	}
	return true
}

// tempFile answers whether a literal absolute path is no symlink and resolves under one of the roots. A missing
// file passes only when the slot allows it and its folder resolves under a root.
func tempFile(path string, slot *policy.TempFile) bool {
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return false
	}
	info, err := os.Lstat(path)
	var target string
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		target, err = filepath.EvalSymlinks(path)
	case os.IsNotExist(err) && slot.MayBeMissing:
		target, err = filepath.EvalSymlinks(filepath.Dir(path))
	}
	if err != nil || target == "" {
		return false
	}
	for _, root := range slot.Roots {
		if target == root || strings.HasPrefix(target, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
