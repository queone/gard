package gate

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The confirmed read-only families. Every word outside these forms takes the pass away, so a new option or another
// subcommand gets a decision.
var (
	confirmedGHFlags  = set("--exit-status", "--log", "--log-failed", "--verbose", "-v", "--compact")
	confirmedGHValues = set("-L", "--limit", "-w", "--workflow", "-b", "--branch", "-c", "--commit", "-e", "--event",
		"-s", "--status", "-u", "--user", "--json", "-q", "--jq", "-t", "--template", "-i", "--interval", "-j", "--job",
		"-a", "--attempt", "-R", "--repo", "--created")
	confirmedGHNumbers  = set("-L", "--limit", "-i", "--interval", "-a", "--attempt")
	confirmedCurlShort  = regexp.MustCompile(`^-[sSfLI]+$`)
	confirmedCurlFlags  = set("--silent", "--show-error", "--fail", "--location", "--head")
	confirmedCurlValues = set("-m", "--max-time", "--connect-timeout")
	confirmedNumber     = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	ghAPIEndpoint       = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*(?:\?[A-Za-z0-9._=&%,-]*)?$`)
	timeoutLength       = regexp.MustCompile(`^[1-9][0-9]*[smhd]?$`)
	upperName           = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	tagSort             = regexp.MustCompile(`^--sort=-?[A-Za-z:()*]+$`)
	cacheLength         = regexp.MustCompile(`^[1-9][0-9]*[smh]$`)
	lineCount           = regexp.MustCompile(`^(?:-n|-[0-9]+|[0-9]+)$`)
	canonicalSafe       = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
	httpsURL            = regexp.MustCompile(`^https://[^\s'"]+$`)
)

// confirmedLine answers whether a whole command line holds only confirmed forms, with head or tail line counts
// after them.
func (e *engine) confirmedLine(stmts []*syntax.Stmt) bool {
	var lines [][]string
	if len(stmts) == 0 {
		return false
	}
	for _, stmt := range stmts {
		if !e.confirmedStatement(stmt, &lines) {
			return false
		}
	}
	anyConfirmed := false
	for _, words := range lines {
		if e.confirmed(words) {
			anyConfirmed = true
		} else if !counter(words) {
			return false
		}
	}
	return anyConfirmed
}

// unconfirmed answers the parts of a statement gard still checks: none when the statement alone is a confirmed
// form, with head or tail line counts after it; else each side of a bare && or || chain, checked the same way; else
// the whole statement. A pipe stays whole, since only a line count may read a confirmed form's output.
func (e *engine) unconfirmed(stmt *syntax.Stmt) []*syntax.Stmt {
	if e.confirmedLine([]*syntax.Stmt{stmt}) {
		return nil
	}
	bare := !stmt.Background && !stmt.Coprocess && !stmt.Negated && len(stmt.Redirs) == 0
	if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && bare {
		if op := bin.Op.String(); op == "&&" || op == "||" {
			return append(e.unconfirmed(bin.X), e.unconfirmed(bin.Y)...)
		}
	}
	return []*syntax.Stmt{stmt}
}

// chain answers each part of a bare && or || chain, or the statement itself.
func chain(stmt *syntax.Stmt) []*syntax.Stmt {
	bare := !stmt.Background && !stmt.Coprocess && !stmt.Negated && len(stmt.Redirs) == 0
	if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && bare {
		if op := bin.Op.String(); op == "&&" || op == "||" {
			return append(chain(bin.X), chain(bin.Y)...)
		}
	}
	return []*syntax.Stmt{stmt}
}

// confirmedStatement collects the words of each simple command in a statement made only of simple commands joined
// by pipes, &&, or ||, with no background mark, redirection, negation, or assignment.
func (e *engine) confirmedStatement(stmt *syntax.Stmt, lines *[][]string) bool {
	if stmt == nil || stmt.Background || stmt.Coprocess || stmt.Negated || len(stmt.Redirs) > 0 {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.BinaryCmd:
		return e.confirmedStatement(cmd.X, lines) && e.confirmedStatement(cmd.Y, lines)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 || len(cmd.Args) == 0 {
			return false
		}
		words := make([]string, len(cmd.Args))
		for i, arg := range cmd.Args {
			word, ok := e.confirmedWord(arg, i == 0)
			if !ok {
				return false
			}
			words[i] = word
		}
		*lines = append(*lines, words)
		return true
	}
	return false
}

// confirmedWord answers a word's text in its canonical spelling: one unquoted literal of safe characters, or one
// single-quoted literal that needs its quotes. The first word may also be the literal first word of a user form.
func (e *engine) confirmedWord(word *syntax.Word, first bool) (string, bool) {
	if len(word.Parts) != 1 {
		return "", false
	}
	switch part := word.Parts[0].(type) {
	case *syntax.Lit:
		if canonicalSafe.MatchString(part.Value) {
			return part.Value, true
		}
		if first {
			for _, form := range e.p.Forms {
				if form[0] == part.Value {
					return part.Value, true
				}
			}
		}
	case *syntax.SglQuoted:
		if !part.Dollar && part.Value != "" && !canonicalSafe.MatchString(part.Value) {
			return part.Value, true
		}
	}
	return "", false
}

// counter answers whether the words are head or tail with only a line count, the reader a confirmed form may pipe
// to.
func counter(words []string) bool {
	if words[0] != "head" && words[0] != "tail" {
		return false
	}
	for _, word := range words[1:] {
		if !lineCount.MatchString(word) {
			return false
		}
	}
	return true
}

// confirmed answers whether one command's words are a confirmed read-only form of the policy, or `timeout N`
// around one.
func (e *engine) confirmed(words []string) bool {
	if len(words) == 0 {
		return false
	}
	families := e.p.Families
	if words[0] == "timeout" {
		return len(words) > 2 && timeoutLength.MatchString(words[1]) && words[2] != "timeout" && e.confirmed(words[2:])
	}
	for _, form := range e.p.Forms {
		if slices.Equal(form, words) {
			return true
		}
	}
	switch {
	case families["go-version"] && slices.Equal(words, []string{"go", "version"}):
		return true
	case families["go-env"] && len(words) >= 2 && words[0] == "go" && words[1] == "env":
		for _, word := range words[2:] {
			if !upperName.MatchString(word) {
				return false
			}
		}
		return true
	case families["git-config-get"] && len(words) >= 3 && slices.Equal(words[:3], []string{"git", "config", "--get"}):
		return len(words) == 4 && words[3] != "" && !strings.HasPrefix(words[3], "-")
	case families["git-tag-list"] && len(words) >= 2 && words[0] == "git" && words[1] == "tag":
		listing := slices.Contains(words[2:], "-l") || slices.Contains(words[2:], "--list")
		for _, word := range words[2:] {
			if word == "-l" || word == "--list" || tagSort.MatchString(word) {
				continue
			}
			if word == "" || strings.HasPrefix(word, "-") || !listing {
				return false
			}
		}
		return true
	case families["gh-api-get"] && len(words) >= 2 && words[0] == "gh" && words[1] == "api":
		return confirmedGHAPI(words[2:])
	case families["gh-run-read"] && len(words) > 2 && words[0] == "gh" && words[1] == "run" &&
		(words[2] == "list" || words[2] == "view" || words[2] == "watch"):
		list := words[2] == "list"
		return confirmedOptions(words[3:], confirmedGHFlags, confirmedGHValues, func(word string) bool {
			return !list && isDigits(word)
		}, nil, confirmedGHNumbers)
	case families["curl-read"] && len(words) > 1 && words[0] == "curl" && words[1] == "-q":
		var urls []string
		for _, word := range words[2:] {
			if strings.HasPrefix(word, "https://") {
				urls = append(urls, word)
			}
		}
		return len(urls) == 1 && httpsURL.MatchString(urls[0]) && confirmedOptions(words[2:], confirmedCurlFlags,
			confirmedCurlValues, func(word string) bool { return word == urls[0] }, confirmedCurlShort, confirmedCurlValues)
	}
	return false
}

func isDigits(word string) bool {
	if word == "" {
		return false
	}
	for _, ch := range word {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

// confirmedGHAPI answers whether `gh api` arguments read one REST endpoint: always a GET, since every option that
// sets a method, a field, or a body fails closed, as does any unknown option or a second endpoint.
func confirmedGHAPI(args []string) bool {
	endpoint := ""
	for i := 0; i < len(args); {
		word := args[i]
		switch {
		case word == "-q" || word == "--jq" || word == "-H" || word == "--header" || word == "--cache":
			value := ""
			if i+1 < len(args) {
				value = args[i+1]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				return false
			}
			if (word == "-H" || word == "--header") && !strings.HasPrefix(value, "Accept:") {
				return false
			}
			if word == "--cache" && !cacheLength.MatchString(value) {
				return false
			}
			i += 2
		case word == "--paginate":
			i++
		case strings.HasPrefix(word, "-") || endpoint != "" || word == "graphql" || !ghAPIEndpoint.MatchString(word):
			return false
		default:
			endpoint = word
			i++
		}
	}
	return endpoint != ""
}

// confirmedOptions answers whether every word is a listed flag, a listed option with its value, or a positional
// word that positional accepts. A value never starts with a dash, and a numeric option takes only a number.
func confirmedOptions(words []string, flags, values map[string]bool, positional func(string) bool, short *regexp.Regexp, numbers map[string]bool) bool {
	for i := 0; i < len(words); {
		word := words[i]
		key, value, eq := strings.Cut(word, "=")
		switch {
		case flags[word] || (short != nil && short.MatchString(word)):
			i++
		case eq && values[key] && value != "" && !strings.HasPrefix(value, "-"):
			if numbers[key] && !confirmedNumber.MatchString(value) {
				return false
			}
			i++
		case values[word]:
			if i+1 >= len(words) || words[i+1] == "" || strings.HasPrefix(words[i+1], "-") {
				return false
			}
			if numbers[word] && !confirmedNumber.MatchString(words[i+1]) {
				return false
			}
			i += 2
		case word != "" && !strings.HasPrefix(word, "-") && positional(word):
			i++
		default:
			return false
		}
	}
	return true
}
