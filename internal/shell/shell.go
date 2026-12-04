// Package shell parses a command line with gard's pinned Bash parser and reads the words of its syntax tree.
package shell

import (
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Parse answers the syntax tree of a Bash command line, or the parser's error.
func Parse(command string) (*syntax.File, error) {
	parser := syntax.NewParser(syntax.KeepComments(true), syntax.Variant(syntax.LangBash))
	return parser.Parse(strings.NewReader(command), "")
}

var pattern = regexp.MustCompile(`[*?\[{~]`)

// Plain answers a word's text when it is plain: literals and quotes of literals, with no escape. A command word is
// also not plain when an unquoted part holds a pattern character, since the shell could expand it to another name.
func Plain(word *syntax.Word, command bool) (string, bool) {
	if word == nil {
		return "", false
	}
	return plainParts(word.Parts, command)
}

func plainParts(parts []syntax.WordPart, command bool) (string, bool) {
	var out strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.Contains(p.Value, `\`) || (command && p.Value != "[" && pattern.MatchString(p.Value)) {
				return "", false
			}
			out.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			out.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false
			}
			inner, ok := plainParts(p.Parts, false)
			if !ok {
				return "", false
			}
			out.WriteString(inner)
		default:
			return "", false
		}
	}
	return out.String(), true
}

// Words answers the plain text of each word, and whether each one is plain.
func Words(args []*syntax.Word) ([]string, []bool) {
	words := make([]string, len(args))
	plain := make([]bool, len(args))
	for i, arg := range args {
		words[i], plain[i] = Plain(arg, false)
	}
	return words, plain
}

// Loose answers a word's text to find a path inside it: quotes and escapes removed, and each part the shell expands
// shown as one NUL.
func Loose(word *syntax.Word) string {
	return looseParts(word.Parts)
}

func looseParts(parts []syntax.WordPart) string {
	var out strings.Builder
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			out.WriteString(strings.ReplaceAll(p.Value, `\`, ""))
		case *syntax.SglQuoted:
			out.WriteString(strings.ReplaceAll(p.Value, `\`, ""))
		case *syntax.DblQuoted:
			out.WriteString(looseParts(p.Parts))
		default:
			out.WriteString("\x00")
		}
	}
	return out.String()
}

// Brief answers a word's loose text for a reason: each expansion as three dots, on one line, in 60 characters.
func Brief(text string) string {
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "\x00", "...")), " ")
	return cut(text)
}

// Shown answers a command's words for a reason, on their own line four spaces in, with each word that is not plain
// text shown as three dots. The line holds at most 60 characters of the command, so it never wraps.
func Shown(args []*syntax.Word) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		text, ok := Plain(arg, false)
		if !ok {
			text = "..."
		}
		parts[i] = strings.Join(strings.Fields(text), " ")
	}
	return "\n    " + cut(strings.Join(parts, " "))
}

func cut(text string) string {
	runes := []rune(text)
	if len(runes) <= 60 {
		return text
	}
	return string(runes[:57]) + "..."
}

// Operand answers whether a word can only be an operand, never an option. It can when it starts with a process
// substitution, with unquoted text that is no dash, pattern, brace, or escape, or when it is plain text that starts
// with no dash. A word that starts with an expansion could become an option.
func Operand(word *syntax.Word) bool {
	if len(word.Parts) > 0 {
		switch first := word.Parts[0].(type) {
		case *syntax.ProcSubst:
			return true
		case *syntax.Lit:
			if first.Value == "" {
				return false
			}
			return !strings.ContainsRune("-{*?[\\", rune(first.Value[0]))
		}
	}
	text, ok := Plain(word, false)
	return ok && !strings.HasPrefix(text, "-")
}

// Source answers the exact text of a node in the command line it was parsed from.
func Source(command string, node syntax.Node) string {
	start, end := int(node.Pos().Offset()), int(node.End().Offset())
	if start < 0 || end > len(command) || start > end {
		return ""
	}
	return command[start:end]
}

// Children answers the direct child nodes of a node, in the parser's walk order.
func Children(node syntax.Node) []syntax.Node {
	var out []syntax.Node
	syntax.Walk(node, func(child syntax.Node) bool {
		if child == node {
			return true
		}
		if child != nil {
			out = append(out, child)
		}
		return false
	})
	return out
}
